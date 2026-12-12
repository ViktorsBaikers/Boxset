package files

// Bounded complete verification scans. Every pass enumerates and stats
// the whole rooted tree — a parent directory's mtime is never evidence
// that a subtree is unchanged — and advances in bounded chunks whose
// staging rows commit per chunk, so an interrupted pass resumes the same
// generation instead of starting over. Missing files are inferred only
// from a complete pass; a partial or interrupted pass stops that
// inference and keeps the last complete inventory active. Technical
// re-probes run only for entries whose stat identity changed since the
// active generation; identical stats skip the probe, never the stat.

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"sort"

	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// ScanChunkSize bounds one persisted chunk of a verification pass.
const ScanChunkSize = 500

// Generation states a verification pass can report.
const (
	ScanStateComplete = "complete"
	ScanStatePartial  = "partial"
	ScanStateResuming = "resuming"
)

// ScanDelta is the verified coverage truth of one pass: what was
// enumerated and statted, what needed a technical re-probe, and — only
// when the pass completed — what was added, changed or went missing
// since the previously active generation.
type ScanDelta struct {
	Generation       Generation `json:"generation"`
	State            string     `json:"state"`
	Enumerated       int64      `json:"enumerated"`
	Statted          int64      `json:"statted"`
	Probed           int64      `json:"probed"`
	ProbeSkipped     int64      `json:"probeSkippedUnchanged"`
	Unchanged        int64      `json:"unchanged"`
	Added            []string   `json:"added"`
	Changed          []string   `json:"changed"`
	Missing          []string   `json:"missing"`
	CoverageComplete bool       `json:"coverageComplete"`
}

// Verify runs (or resumes) one bounded complete scan of rootPath and
// returns its verified delta against the previously active generation.
// An interrupted pass leaves a resume checkpoint (staging generation)
// and reports state resuming with no missing inference; the next call
// continues the same generation under current root evidence.
func (s *Service) Verify(ctx context.Context, rootPath string) (ScanDelta, error) {
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return ScanDelta{}, ErrRootUnavailable
	}
	defer func() { _ = root.Close() }()

	inputs, complete, _ := collect(root)
	now := s.now().Unix()

	var generationID int64
	err = s.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx,
			`SELECT id FROM file_catalogue_generation WHERE root_path = ? AND state = 'staging' ORDER BY id DESC LIMIT 1`,
			rootPath).Scan(&generationID)
	})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return ScanDelta{}, err
	}
	resumed := generationID > 0
	if !resumed {
		err = s.db.Write(ctx, func(tx *sql.Tx) error {
			id, err := storedb.New(tx).InsertCatalogueGeneration(ctx, storedb.InsertCatalogueGenerationParams{
				RootPath: rootPath, CreatedAt: now,
			})
			generationID = id
			return err
		})
		if err != nil {
			return ScanDelta{}, err
		}
	}

	// Previous active observations for probe/delta accounting. Read before
	// this pass seals, so the comparison is against the prior inventory.
	previous := s.activeObservations(ctx)

	// Chunked persistence: each chunk commits its staging rows before the
	// next begins; a cancellation between chunks leaves a resumable
	// staging generation with exactly the committed prefix.
	for start := 0; start < len(inputs); start += ScanChunkSize {
		if err := ctx.Err(); err != nil {
			return s.resumeDelta(generationID, inputs, previous)
		}
		end := min(start+ScanChunkSize, len(inputs))
		chunk := inputs[start:end]
		if err := s.db.Write(ctx, func(tx *sql.Tx) error {
			for _, in := range chunk {
				if _, _, err := InsertObservationTx(ctx, tx, generationID, in, now); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return ScanDelta{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return s.resumeDelta(generationID, inputs, previous)
	}

	statted := int64(len(inputs))
	delta := s.compare(previous, inputs)
	delta.Enumerated = statted
	delta.Statted = statted

	if !complete {
		// Sealed partial: visible interruption, no missing inference, the
		// previous complete inventory stays active untouched.
		if err := s.sealPartial(ctx, generationID, inputs, now); err != nil {
			return ScanDelta{}, err
		}
		delta.State = ScanStatePartial
		delta.Missing = nil
		delta.CoverageComplete = false
		gen, err := s.generation(ctx, generationID)
		delta.Generation = gen
		return delta, err
	}

	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		var candidates, unknowns int64
		for _, in := range inputs {
			if in.Classification == ClassCandidate {
				candidates++
			} else {
				unknowns++
			}
		}
		rows, err := q.CompleteCatalogueGeneration(ctx, storedb.CompleteCatalogueGenerationParams{
			CompletedAt: now, EntryCount: int64(len(inputs)),
			CandidateCount: candidates, UnknownCount: unknowns, ID: generationID,
		})
		if err != nil {
			return err
		}
		if rows != 1 {
			return errors.New("files: generation seal refused")
		}
		return ActivateGenerationTx(ctx, tx, generationID, nil, now)
	})
	if err != nil {
		return ScanDelta{}, err
	}
	delta.State = ScanStateComplete
	delta.CoverageComplete = true
	delta.Missing = delta.missingPaths(previous, inputs)
	gen, err := s.generation(ctx, generationID)
	delta.Generation = gen
	return delta, err
}

// compare derives probe accounting and the added/changed sets. Unchanged
// entries skip the technical probe; new or stat-changed entries count as
// probed. Missing is derived separately and only for complete passes.
func (s *Service) compare(previous map[string]Observation, inputs []ObservationInput) ScanDelta {
	d := ScanDelta{Added: []string{}, Changed: []string{}}
	for _, in := range inputs {
		old, seen := previous[in.RawRelativePath]
		switch {
		case !seen:
			d.Added = append(d.Added, in.RawRelativePath)
			d.Probed++
		case old.SizeBytes != in.SizeBytes || old.MtimeNs != in.MtimeNs ||
			old.Kind != in.Kind || old.Classification != in.Classification:
			d.Changed = append(d.Changed, in.RawRelativePath)
			d.Probed++
		default:
			d.Unchanged++
			d.ProbeSkipped++
		}
	}
	return d
}

func (d *ScanDelta) missingPaths(previous map[string]Observation, inputs []ObservationInput) []string {
	present := make(map[string]bool, len(inputs))
	for _, in := range inputs {
		present[in.RawRelativePath] = true
	}
	missing := []string{}
	for path := range previous {
		if !present[path] {
			missing = append(missing, path)
		}
	}
	sort.Strings(missing)
	return missing
}

func (s *Service) activeObservations(ctx context.Context) map[string]Observation {
	out := map[string]Observation{}
	_ = s.db.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		active, err := q.GetActiveCatalogueGeneration(ctx)
		if err != nil {
			return nil // no active generation: everything is added
		}
		rows, err := q.ListFileObservations(ctx, storedb.ListFileObservationsParams{
			GenerationID: active.ID, Limit: maxScanEntries, Offset: 0,
		})
		if err != nil {
			return err
		}
		for _, r := range rows {
			o := observationView(r)
			out[o.RawRelativePath] = o
		}
		return nil
	})
	return out
}

func (s *Service) sealPartial(ctx context.Context, generationID int64, inputs []ObservationInput, now int64) error {
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		var candidates, unknowns int64
		for _, in := range inputs {
			if in.Classification == ClassCandidate {
				candidates++
			} else {
				unknowns++
			}
		}
		_, err := storedb.New(tx).FailCatalogueGeneration(ctx, storedb.FailCatalogueGenerationParams{
			State: StatePartial, CompletedAt: now, EntryCount: int64(len(inputs)),
			CandidateCount: candidates, UnknownCount: unknowns, ID: generationID,
		})
		return err
	})
}

func (s *Service) resumeDelta(generationID int64, inputs []ObservationInput, previous map[string]Observation) (ScanDelta, error) {
	d := s.compare(previous, inputs)
	d.State = ScanStateResuming
	d.Enumerated = int64(len(inputs))
	d.Statted = int64(len(inputs))
	d.Missing = nil
	d.CoverageComplete = false
	gen, err := s.generation(context.Background(), generationID)
	d.Generation = gen
	return d, err
}
