// Package files owns the read-only catalogue of existing media: a bounded
// rooted inventory that records what is present without adopting it. A
// scan writes one staging generation, seals it complete, and only then
// activates it; a partial or unavailable scan never replaces the last
// complete inventory. Scanning never mutates the media it observes.
package files

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/store"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// ErrRootUnavailable is a scan root that cannot be opened or read. The last
// complete inventory stays active and readable; absence is never inferred
// from an unavailable root.
var ErrRootUnavailable = errors.New("files: root_unavailable")

// Scan bounds. The inventory is one bounded pass: at most maxScanEntries
// files, at most maxScanDepth directories deep.
const (
	maxScanEntries = 5000
	maxScanDepth   = 8
)

// Generation states, as stored.
const (
	StateStaging  = "staging"
	StateComplete = "complete"
	StatePartial  = "partial"
	StateFailed   = "failed"
)

// Observation kinds and classifications, as stored.
const (
	KindMedia      = "media"
	KindSubtitle   = "subtitle"
	KindImage      = "image"
	KindMetadata   = "metadata"
	KindExtra      = "extra"
	KindUnknown    = "unknown"
	ClassCandidate = "candidate"
	ClassUnmatched = "unmatched"
	ClassUnknown   = "unknown"
)

// Generation is the public view of one catalogue scan.
type Generation struct {
	ID             int64  `json:"id"`
	RootPath       string `json:"rootPath"`
	State          string `json:"state"`
	EntryCount     int64  `json:"entryCount"`
	CandidateCount int64  `json:"candidateCount"`
	UnknownCount   int64  `json:"unknownCount"`
	CreatedAt      int64  `json:"createdAt"`
	CompletedAt    *int64 `json:"completedAt,omitempty"`
	ActivatedAt    *int64 `json:"activatedAt,omitempty"`
}

// Observation is one public file fact of one generation.
type Observation struct {
	ID              int64  `json:"id"`
	GenerationID    int64  `json:"generationId"`
	RawRelativePath string `json:"rawRelativePath"`
	SizeBytes       int64  `json:"sizeBytes"`
	MtimeNs         int64  `json:"mtimeNs"`
	Kind            string `json:"kind"`
	Classification  string `json:"classification"`
	ObservedAt      int64  `json:"observedAt"`
}

// Catalogue is the active inventory view: the last complete generation and
// its observations. Generation is nil when no complete scan ever ran.
type Catalogue struct {
	Generation   *Generation   `json:"generation,omitempty"`
	Observations []Observation `json:"observations"`
}

// Service is the catalogue owner over the one store.
type Service struct {
	db  *store.DB
	now func() time.Time
}

// Config injects the service clock; nil means the wall clock.
type Config struct {
	Now func() time.Time
}

// New builds the catalogue service.
func New(db *store.DB, cfg Config) *Service {
	s := &Service{db: db, now: time.Now}
	if cfg.Now != nil {
		s.now = cfg.Now
	}
	return s
}

var mediaExts = map[string]bool{
	".mkv": true, ".mp4": true, ".m4v": true, ".avi": true, ".mov": true,
	".webm": true, ".ts": true, ".m2ts": true, ".wmv": true, ".mpg": true,
	".mpeg": true, ".iso": true,
}

var subtitleExts = map[string]bool{".srt": true, ".ass": true, ".ssa": true, ".vtt": true, ".sub": true}
var imageExts = map[string]bool{".jpg": true, ".jpeg": true, ".png": true, ".webp": true}
var metadataExts = map[string]bool{".nfo": true, ".xml": true, ".json": true}

// Classify names one observed file by its extension only. Media and its
// sidecar subtitles are adoption candidates; anything else is present but
// unmatched — recorded honestly, never adopted.
func Classify(name string) (kind, classification string) {
	switch ext := strings.ToLower(filepath.Ext(name)); {
	case mediaExts[ext]:
		return KindMedia, ClassCandidate
	case subtitleExts[ext]:
		return KindSubtitle, ClassCandidate
	case imageExts[ext]:
		return KindImage, ClassUnmatched
	case metadataExts[ext]:
		return KindMetadata, ClassUnmatched
	default:
		return KindUnknown, ClassUnmatched
	}
}

// Scan inventories one rooted tree read-only and, only on a complete pass,
// activates the new generation. A pass that hits the entry bound or a read
// error seals partial and leaves the previous active inventory untouched.
// The root itself is opened with os.OpenRoot and never followed outside it.
func (s *Service) Scan(ctx context.Context, rootPath string) (Generation, error) {
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return Generation{}, fmt.Errorf("%w: %s", ErrRootUnavailable, rootPath)
	}
	defer func() { _ = root.Close() }()

	now := s.now().Unix()
	var generationID int64
	inputs, complete, walkErr := collect(root)
	if walkErr != nil && !errors.Is(walkErr, errEntryBound) {
		// The walk itself failed (unreadable root mid-pass): seal what was
		// collected as partial so the interruption stays visible.
		complete = false
	}
	var candidates, unknowns int64
	for _, in := range inputs {
		if in.Classification == ClassCandidate {
			candidates++
		} else {
			unknowns++
		}
	}
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		id, err := q.InsertCatalogueGeneration(ctx, storedb.InsertCatalogueGenerationParams{
			RootPath: rootPath, CreatedAt: now,
		})
		if err != nil {
			return err
		}
		generationID = id
		for _, in := range inputs {
			if _, _, err := InsertObservationTx(ctx, tx, id, in, now); err != nil {
				return err
			}
		}
		if complete {
			rows, err := q.CompleteCatalogueGeneration(ctx, storedb.CompleteCatalogueGenerationParams{
				CompletedAt: now, EntryCount: int64(len(inputs)),
				CandidateCount: candidates, UnknownCount: unknowns, ID: id,
			})
			if err != nil {
				return err
			}
			if rows != 1 {
				return errors.New("files: generation seal refused")
			}
			return ActivateGenerationTx(ctx, tx, id, nil, now)
		}
		_, err = q.FailCatalogueGeneration(ctx, storedb.FailCatalogueGenerationParams{
			State: StatePartial, CompletedAt: now, EntryCount: int64(len(inputs)),
			CandidateCount: candidates, UnknownCount: unknowns, ID: id,
		})
		return err
	})
	if err != nil {
		return Generation{}, err
	}
	return s.generation(ctx, generationID)
}

var errEntryBound = errors.New("files: entry bound")

// errWalkIncomplete marks entries the walk deliberately did not inventory
// (past the depth bound, or a symlink it refuses to follow). Such a pass
// seals partial: omitting entries while sealing complete would present a
// truncated inventory as the whole tree.
var errWalkIncomplete = errors.New("files: walk incomplete")

// collect walks the rooted tree read-only in deterministic order. It
// returns at most maxScanEntries inputs; hitting the bound reports
// errEntryBound with the collected prefix.
func collect(root *os.Root) ([]ObservationInput, bool, error) {
	var inputs []ObservationInput
	var walkErr error
	err := fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			walkErr = err
			return err
		}
		if path == "." {
			return nil
		}
		if d.IsDir() {
			if depthOf(path) > maxScanDepth {
				walkErr = errWalkIncomplete
				return filepath.SkipDir
			}
			if d.Name() == ".boxset-recycle" {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			walkErr = errWalkIncomplete
			return nil // never follow a link out of the rooted tree; the omission seals partial
		}
		if len(inputs) >= maxScanEntries {
			walkErr = errEntryBound
			return errEntryBound
		}
		info, err := d.Info()
		if err != nil {
			walkErr = err
			return nil // one unreadable entry is skipped, the pass continues
		}
		kind, classification := Classify(d.Name())
		inputs = append(inputs, ObservationInput{
			RawRelativePath: filepath.ToSlash(path),
			SizeBytes:       info.Size(),
			MtimeNs:         info.ModTime().UnixNano(),
			Kind:            kind,
			Classification:  classification,
		})
		return nil
	})
	complete := err == nil && walkErr == nil
	sort.Slice(inputs, func(i, j int) bool { return inputs[i].RawRelativePath < inputs[j].RawRelativePath })
	return inputs, complete, walkErr
}

func depthOf(slashPath string) int {
	return strings.Count(slashPath, "/") + 1
}

// Catalogue returns the active (last complete, activated) inventory. With
// no complete scan yet it returns an empty view, never an error.
func (s *Service) Catalogue(ctx context.Context) (Catalogue, error) {
	var out Catalogue
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		row, err := q.GetActiveCatalogueGeneration(ctx)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				out.Observations = []Observation{}
				return nil
			}
			return err
		}
		gen := generationView(row)
		out.Generation = &gen
		rows, err := q.ListFileObservations(ctx, storedb.ListFileObservationsParams{
			GenerationID: row.ID, Limit: maxScanEntries, Offset: 0,
		})
		if err != nil {
			return err
		}
		out.Observations = make([]Observation, 0, len(rows))
		for _, r := range rows {
			out.Observations = append(out.Observations, observationView(r))
		}
		return nil
	})
	if err != nil {
		return Catalogue{}, err
	}
	if out.Observations == nil {
		out.Observations = []Observation{}
	}
	return out, nil
}

func (s *Service) generation(ctx context.Context, id int64) (Generation, error) {
	var gen Generation
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		row, err := storedb.New(tx).GetCatalogueGeneration(ctx, id)
		if err != nil {
			return err
		}
		gen = generationView(row)
		return nil
	})
	return gen, err
}

func generationView(row storedb.FileCatalogueGeneration) Generation {
	g := Generation{
		ID: row.ID, RootPath: row.RootPath, State: row.State,
		EntryCount: row.EntryCount, CandidateCount: row.CandidateCount,
		UnknownCount: row.UnknownCount, CreatedAt: row.CreatedAt,
	}
	if row.CompletedAt.Valid {
		v := row.CompletedAt.Int64
		g.CompletedAt = &v
	}
	if row.ActivatedAt.Valid {
		v := row.ActivatedAt.Int64
		g.ActivatedAt = &v
	}
	return g
}

func observationView(row storedb.FileObservation) Observation {
	return Observation{
		ID: row.ID, GenerationID: row.GenerationID, RawRelativePath: row.RawRelativePath,
		SizeBytes: row.SizeBytes, MtimeNs: row.MtimeNs, Kind: row.Kind,
		Classification: row.Classification, ObservedAt: row.ObservedAt,
	}
}
