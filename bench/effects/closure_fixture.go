package main

// The closure fixture: one deterministic synthetic installation of the
// accepted AC-038 shape, built through the canonical Library and store owners,
// verified while open, closed, snapshotted, and reconciled again from the
// closed snapshot. The benchmark-only history and release rows are competing
// load; no production list or FTS answer is derived from them.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

const (
	closureSchema = 1
	closureSeed   = int64(20261029)

	closureMovies       = 10_000
	closureSeries       = 5_000
	closureTitles       = closureMovies + closureSeries
	closureEpisodes     = 150_000
	closureSlotPerTitle = 2
	closureSlotEpisodes = 2 * closureEpisodes
	closureHistory      = 500_000
	closureReleases     = 1_000
	closureAliases      = 2 * closureTitles
	closureMemberships  = closureTitles + closureTitles/2

	closureSharedAlias = "closure shared alias"
	closureDataset     = "closure-dataset"
	closureAllLibrary  = "closure-all"
	closureEvenLibrary = "closure-even"

	closureReplayEvery = 10

	closureSeedBudget      = 480 * time.Second
	closureSeedMemoryBytes = 2 << 30

	closureSeedDB     = "closure-fixture.seed.db"
	closureSnapshotDB = "closure-fixture.db"
	closureManifest   = "fixture.json"

	closureHistoryBatch = 5_000
	closureReleaseBatch = 250
	closureBoundsEvery  = 64
)

var (
	errClosureFixtureNotEmpty = errors.New("closure fixture: directory is not empty")
	errClosureSeedExpired     = errors.New("closure fixture: seed budget expired")
)

// closureTitle is one expected canonical title of the fixture recipe: the
// identity a real List or Search must return.
type closureTitle struct {
	ID         library.TitleID
	MetadataID string
	Kind       string
	Name       string
	Episodes   int
	Slots      []library.SlotID
}

// closureFixture is the verified recipe and snapshot one seed produced. Titles
// are in insertion order, which is also their immutable id order.
type closureFixture struct {
	Dir         string
	AllLibrary  library.LibraryID
	EvenLibrary library.LibraryID
	Titles      []closureTitle
	Replays     int
	Digest      string
	Bytes       int64
	Elapsed     time.Duration
	PeakBytes   uint64
}

// closureFixtureManifest is the only readiness record: a snapshot without one
// is synthetic work that never became admissible.
type closureFixtureManifest struct {
	Schema       int    `json:"schema"`
	Seed         int64  `json:"seed"`
	Movies       int    `json:"movies"`
	Series       int    `json:"series"`
	Episodes     int    `json:"episodes"`
	SlotEpisodes int    `json:"slot_episodes"`
	Aliases      int    `json:"aliases"`
	Memberships  int    `json:"memberships"`
	History      int    `json:"history"`
	Releases     int    `json:"releases"`
	Digest       string `json:"digest"`
	Database     string `json:"database"`
}

type closureSeedOptions struct {
	budget      time.Duration
	memoryBytes uint64
	// afterTitle is a test seam that stops the seed between bounded
	// operations; a nil hook never stops it.
	afterTitle func(index int) error
}

// closureBounds enforces the seed's whole-run deadline and synthetic-work
// ceiling between bounded operations.
type closureBounds struct {
	ctx         context.Context
	memoryBytes uint64
	peakBytes   uint64
	ops         int
}

func newClosureBounds(ctx context.Context, opts closureSeedOptions) (*closureBounds, context.CancelFunc) {
	budget := opts.budget
	if budget <= 0 {
		budget = closureSeedBudget
	}
	memory := opts.memoryBytes
	if memory == 0 {
		memory = closureSeedMemoryBytes
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	return &closureBounds{ctx: ctx, memoryBytes: memory}, cancel
}

func (b *closureBounds) check() error {
	if err := b.ctx.Err(); err != nil {
		return fmt.Errorf("%w: %w", errClosureSeedExpired, err)
	}
	b.ops++
	if b.ops%closureBoundsEvery == 0 {
		b.sample()
	}
	if b.peakBytes > b.memoryBytes {
		return fmt.Errorf("closure fixture: seed used %d bytes, over the %d byte ceiling", b.peakBytes, b.memoryBytes)
	}
	return nil
}

func (b *closureBounds) sample() {
	n := closureProcessBytes()
	if n > b.peakBytes {
		b.peakBytes = n
	}
}

// closureProcessBytes reports the process resident set where the kernel exposes
// it, and the Go heap elsewhere. It is a witness, not a quota mechanism.
func closureProcessBytes() uint64 {
	if data, err := os.ReadFile("/proc/self/statm"); err == nil {
		fields := strings.Fields(string(data))
		if len(fields) > 1 {
			if pages, err := strconv.ParseUint(fields[1], 10, 64); err == nil {
				return pages * uint64(os.Getpagesize())
			}
		}
	}
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapAlloc
}

// seedClosureFixture builds the accepted full-scale fixture under dir and
// writes its verified closed snapshot. dir must be empty; a failed seed keeps
// its partial files and never writes a readiness manifest.
func seedClosureFixture(ctx context.Context, dir string) (closureFixture, error) {
	return seedClosureFixtureWith(ctx, dir, closureSeedOptions{})
}

func seedClosureFixtureWith(ctx context.Context, dir string, opts closureSeedOptions) (f closureFixture, err error) {
	start := time.Now()
	bounds, cancel := newClosureBounds(ctx, opts)
	defer cancel()
	if err := closureRequireEmptyDir(dir); err != nil {
		return closureFixture{}, err
	}
	seedPath := filepath.Join(dir, closureSeedDB)
	db, err := store.Open(bounds.ctx, seedPath, store.Options{})
	if err != nil {
		return closureFixture{}, fmt.Errorf("closure fixture: open seed store: %w", err)
	}
	seeder := &closureSeeder{bounds: bounds, db: db, lib: library.New(db)}
	seeder.fixture.Dir = dir
	seedErr := seeder.seed(bounds.ctx, opts)
	if closeErr := db.Close(); seedErr == nil {
		seedErr = closeErr
	}
	if seedErr != nil {
		return closureFixture{}, seedErr
	}
	if err := closureRequireClosedStore(seedPath); err != nil {
		return closureFixture{}, err
	}
	f = seeder.fixture
	snapshotPath := filepath.Join(dir, closureSnapshotDB)
	if err := copyClosureFile(seedPath, snapshotPath); err != nil {
		return closureFixture{}, err
	}
	snapshot, err := store.Open(bounds.ctx, snapshotPath, store.Options{})
	if err != nil {
		return closureFixture{}, fmt.Errorf("closure fixture: reopen snapshot: %w", err)
	}
	reconcileErr := reconcileClosureFixture(bounds.ctx, snapshot, f)
	if closeErr := snapshot.Close(); reconcileErr == nil {
		reconcileErr = closeErr
	}
	if reconcileErr != nil {
		return closureFixture{}, fmt.Errorf("closure fixture: reopened snapshot: %w", reconcileErr)
	}
	if err := closureRequireClosedStore(snapshotPath); err != nil {
		return closureFixture{}, err
	}
	info, err := os.Stat(snapshotPath)
	if err != nil {
		return closureFixture{}, fmt.Errorf("closure fixture: snapshot stat: %w", err)
	}
	bounds.sample()
	f.Bytes = info.Size()
	f.Elapsed = time.Since(start)
	f.PeakBytes = bounds.peakBytes
	if err := removeClosureFile(seedPath); err != nil {
		return closureFixture{}, err
	}
	if err := writeClosureManifest(dir, f); err != nil {
		return closureFixture{}, err
	}
	return f, nil
}

// closureSeeder builds one recipe in bounded steps.
type closureSeeder struct {
	bounds  *closureBounds
	db      *store.DB
	lib     *library.Library
	fixture closureFixture
}

func (s *closureSeeder) seed(ctx context.Context, opts closureSeedOptions) error {
	if err := s.createBenchTables(ctx); err != nil {
		return err
	}
	all, err := s.lib.AddLibrary(ctx, library.LibrarySpec{
		Name:     closureAllLibrary,
		Defaults: library.LibraryDefaults{Monitored: true, NamingLanguage: "en", SearchLanguage: "en", Profile: "hd"},
		Template: []library.TemplateSlot{{Key: "hd", Primary: true}, {Key: "uhd"}},
	})
	if err != nil {
		return fmt.Errorf("closure fixture: add all library: %w", err)
	}
	even, err := s.lib.AddLibrary(ctx, library.LibrarySpec{
		Name:     closureEvenLibrary,
		Defaults: library.LibraryDefaults{Monitored: true, NamingLanguage: "en", SearchLanguage: "en", Profile: "hd"},
		Template: []library.TemplateSlot{{Key: "hd", Primary: true}, {Key: "uhd"}},
	})
	if err != nil {
		return fmt.Errorf("closure fixture: add even library: %w", err)
	}
	s.fixture.AllLibrary, s.fixture.EvenLibrary = all, even

	generation, err := s.lib.StageGeneration(ctx, closureDataset)
	if err != nil {
		return fmt.Errorf("closure fixture: stage aliases: %w", err)
	}
	for i := range closureTitles {
		if err := s.bounds.check(); err != nil {
			return err
		}
		title, err := s.addTitle(ctx, i, all, even)
		if err != nil {
			return err
		}
		if err := s.addAliases(ctx, i, title.ID, generation); err != nil {
			return err
		}
		s.fixture.Titles = append(s.fixture.Titles, title)
		if opts.afterTitle != nil {
			if err := opts.afterTitle(i); err != nil {
				return err
			}
		}
	}
	if err := s.replayMemberships(ctx, all, even); err != nil {
		return err
	}
	if err := s.lib.ActivateGeneration(ctx, generation); err != nil {
		return fmt.Errorf("closure fixture: activate aliases: %w", err)
	}
	if err := s.seedHistory(ctx); err != nil {
		return err
	}
	if err := s.seedReleases(ctx); err != nil {
		return err
	}
	if err := s.bounds.check(); err != nil {
		return err
	}
	s.fixture.Digest, err = closureFixtureDigest(ctx, s.db)
	if err != nil {
		return err
	}
	if err := reconcileClosureFixture(ctx, s.db, s.fixture); err != nil {
		return fmt.Errorf("closure fixture: reconcile after seed: %w", err)
	}
	s.bounds.sample()
	return nil
}

func (s *closureSeeder) addTitle(ctx context.Context, i int, all, even library.LibraryID) (closureTitle, error) {
	movie := i < closureMovies
	kind, metadata := "movie", fmt.Sprintf("tvdb:closure-movie-%05d", i)
	series := 0
	if !movie {
		series = i - closureMovies
		kind, metadata = "series", fmt.Sprintf("tvdb:closure-series-%05d", series)
	}
	title := closureTitle{
		MetadataID: metadata,
		Kind:       kind,
		Name:       fmt.Sprintf("Closure title %04d", i%7_500),
	}
	if !movie {
		title.Episodes = closureSeriesEpisodes(series)
	}
	res, err := s.lib.AddMembership(ctx, library.MembershipRequest{
		LibraryID: all, MetadataID: metadata, Kind: kind, Name: title.Name,
	})
	if err != nil {
		return closureTitle{}, fmt.Errorf("closure fixture: add title %d: %w", i, err)
	}
	if !res.Created {
		return closureTitle{}, fmt.Errorf("closure fixture: title %d already existed", i)
	}
	if len(res.SlotIDs) != closureSlotPerTitle {
		return closureTitle{}, fmt.Errorf("closure fixture: title %d has %d slots, want %d", i, len(res.SlotIDs), closureSlotPerTitle)
	}
	title.ID, title.Slots = res.TitleID, res.SlotIDs
	if i%2 == 0 {
		again, err := s.lib.AddMembership(ctx, library.MembershipRequest{
			LibraryID: even, MetadataID: metadata, Kind: kind, Name: title.Name,
		})
		if err != nil {
			return closureTitle{}, fmt.Errorf("closure fixture: add even membership %d: %w", i, err)
		}
		if again.Created || again.TitleID != title.ID || !slices.Equal(again.SlotIDs, title.Slots) {
			return closureTitle{}, fmt.Errorf("closure fixture: even membership %d diverged", i)
		}
	}
	if !movie {
		specs := make([]library.EpisodeSpec, title.Episodes)
		for e := range specs {
			specs[e] = closureEpisodeSpec(1, e+1)
		}
		if _, err := s.lib.AddEpisodes(ctx, title.ID, specs); err != nil {
			return closureTitle{}, fmt.Errorf("closure fixture: add episodes %d: %w", i, err)
		}
	}
	return title, nil
}

func closureEvidence() library.SourceEvidence {
	digest := sha256.Sum256([]byte("closure-series"))
	return library.SourceEvidence{
		Provider: "tmdb", APIVersion: "3", SourceRef: "closure_series",
		InputSHA256: hex.EncodeToString(digest[:]), FetchedAt: 1_700_000_000,
		ConfigurationRevision: 1, Language: "en-US", Representation: "json", CacheState: "network",
	}
}

func closureEpisodeSpec(season, number int) library.EpisodeSpec {
	evidence := closureEvidence()
	return library.EpisodeSpec{
		Season: season, Number: number, Air: library.Air{Precision: library.AirUnknown, Evidence: evidence},
		Provider: library.ProviderRef{Provider: "tmdb", ID: strconv.Itoa(season*1000 + number)}, Evidence: evidence,
	}
}

func (s *closureSeeder) addAliases(ctx context.Context, i int, id library.TitleID, generation library.GenerationID) error {
	if err := s.lib.SetAliases(ctx, id, nil, []string{closureSharedAlias}); err != nil {
		return fmt.Errorf("closure fixture: shared alias %d: %w", i, err)
	}
	if err := s.lib.SetAliases(ctx, id, &generation, []string{closureUniqueAlias(i)}); err != nil {
		return fmt.Errorf("closure fixture: unique alias %d: %w", i, err)
	}
	return nil
}

func (s *closureSeeder) replayMemberships(ctx context.Context, all, even library.LibraryID) error {
	requests := 0
	for i, title := range s.fixture.Titles {
		requests++ // the all-library addition
		if requests%closureReplayEvery == 0 {
			if err := s.bounds.check(); err != nil {
				return err
			}
			if err := s.replayMembership(ctx, all, title); err != nil {
				return err
			}
			s.fixture.Replays++
		}
		if i%2 != 0 {
			continue
		}
		requests++ // the even-library addition
		if requests%closureReplayEvery != 0 {
			continue
		}
		if err := s.bounds.check(); err != nil {
			return err
		}
		if err := s.replayMembership(ctx, even, title); err != nil {
			return err
		}
		s.fixture.Replays++
	}
	return nil
}

func (s *closureSeeder) replayMembership(ctx context.Context, lib library.LibraryID, title closureTitle) error {
	res, err := s.lib.AddMembership(ctx, library.MembershipRequest{
		LibraryID: lib, MetadataID: title.MetadataID, Kind: title.Kind, Name: title.Name,
	})
	if err != nil {
		return fmt.Errorf("closure fixture: replay %s: %w", title.MetadataID, err)
	}
	if res.Created || res.TitleID != title.ID || !slices.Equal(res.SlotIDs, title.Slots) {
		return fmt.Errorf("closure fixture: replay of %s diverged", title.MetadataID)
	}
	return nil
}

func (s *closureSeeder) createBenchTables(ctx context.Context) error {
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `CREATE TABLE bench_history (
			id       INTEGER PRIMARY KEY,
			title_id INTEGER NOT NULL REFERENCES title (id) ON DELETE CASCADE,
			kind     TEXT NOT NULL,
			at       INTEGER NOT NULL,
			bytes    INTEGER NOT NULL
		) STRICT`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `CREATE INDEX bench_history_by_title ON bench_history (title_id)`); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `CREATE TABLE bench_release (
			id          INTEGER PRIMARY KEY,
			title_id    INTEGER NOT NULL REFERENCES title (id) ON DELETE CASCADE,
			release_key TEXT NOT NULL UNIQUE,
			size_bytes  INTEGER NOT NULL
		) STRICT`)
		return err
	})
}

func (s *closureSeeder) seedHistory(ctx context.Context) error {
	for start := 1; start <= closureHistory; start += closureHistoryBatch {
		if err := s.bounds.check(); err != nil {
			return err
		}
		end := min(start+closureHistoryBatch-1, closureHistory)
		if err := s.db.Write(ctx, func(tx *sql.Tx) error {
			for n := start; n <= end; n++ {
				title := s.fixture.Titles[(n-1)%len(s.fixture.Titles)]
				if _, err := tx.ExecContext(ctx, `INSERT INTO bench_history (id, title_id, kind, at, bytes) VALUES (?, ?, ?, ?, ?)`,
					n, title.ID, title.Kind, closureSeed+int64(n), int64(n%4096)*1024+512); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return fmt.Errorf("closure fixture: history rows %d-%d: %w", start, end, err)
		}
	}
	return nil
}

func (s *closureSeeder) seedReleases(ctx context.Context) error {
	for start := 1; start <= closureReleases; start += closureReleaseBatch {
		if err := s.bounds.check(); err != nil {
			return err
		}
		end := min(start+closureReleaseBatch-1, closureReleases)
		if err := s.db.Write(ctx, func(tx *sql.Tx) error {
			for n := start; n <= end; n++ {
				title := s.fixture.Titles[(n-1)%len(s.fixture.Titles)]
				releaseKey := fmt.Sprintf("closure.release.%04d", n)
				if _, err := tx.ExecContext(ctx, `INSERT INTO bench_release (id, title_id, release_key, size_bytes) VALUES (?, ?, ?, ?)`,
					n, title.ID, releaseKey, int64(n)*1024); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return fmt.Errorf("closure fixture: release rows %d-%d: %w", start, end, err)
		}
	}
	return nil
}

// closureSeriesEpisodes is the accepted skew: the first series carries one
// substantial season, the next 28 one episode more than the rest.
func closureSeriesEpisodes(series int) int {
	switch {
	case series == 0:
		return 10_000
	case series < 29:
		return 29
	default:
		return 28
	}
}

func closureUniqueAlias(i int) string {
	return fmt.Sprintf("closure unique alias %05d", i)
}

// closureDigestTable is one ordered logical relation of the fixture.
type closureDigestTable struct {
	name  string
	query string
}

// closureDigestTables is the fixed logical digest domain. Generated
// installation identity, user/credential values and their timestamps are
// absent; fixture data such as air_utc and bench_history.at is hashed.
// alias_generation.alias_count is intentionally excluded because it is
// derivable from title_alias. The applied schema hashes and collection
// revisions are included so a later migration or collection move changes the
// digest.
var closureDigestTables = []closureDigestTable{
	{"boxset_schema_hash", `SELECT version, sha256 FROM boxset_schema_hash ORDER BY version`},
	{"collection_revision", `SELECT name, revision FROM collection_revision ORDER BY name`},
	{"title", `SELECT id, metadata_id, kind, name FROM title ORDER BY id`},
	{"library", `SELECT id, name, default_monitored, default_naming_language, default_search_language, default_profile FROM library ORDER BY id`},
	{"library_template", `SELECT library_id, slot_key, is_primary FROM library_template ORDER BY library_id, slot_key`},
	{"library_title", `SELECT library_id, title_id FROM library_title ORDER BY library_id, title_id`},
	{"slot", `SELECT id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes FROM slot ORDER BY id`},
	{"episode", `SELECT id, title_id, ord, season, number, air_utc, air_precision FROM episode ORDER BY id`},
	{"slot_episode", `SELECT slot_id, episode_id, title_id, ord, monitored, state, size_bytes, air_utc FROM slot_episode ORDER BY slot_id, episode_id`},
	{"alias_generation", `SELECT id, dataset, state FROM alias_generation ORDER BY id`},
	{"title_alias", `SELECT id, title_id, generation_id, alias FROM title_alias ORDER BY id`},
	{"title_rollup", `SELECT title_id, slot_id, episodes, monitored, on_disk, missing, size_bytes, next_air_utc, spine, spine_full, spine_omitted, revision FROM title_rollup ORDER BY title_id, slot_id`},
	{"bench_history", `SELECT id, title_id, kind, at, bytes FROM bench_history ORDER BY id`},
	{"bench_release", `SELECT id, title_id, release_key, size_bytes FROM bench_release ORDER BY id`},
}

// closureFixtureDigest hashes the fixture's logical rows in a fixed order. The
// recipe constants are part of the digest, so a different population or seed
// cannot produce the same value.
func closureFixtureDigest(ctx context.Context, db *store.DB) (string, error) {
	h := sha256.New()
	writeDigestString(h, "boxset-closure-fixture")
	writeDigestString(h, strconv.Itoa(store.SchemaVersion))
	writeDigestString(h, strconv.FormatInt(closureSeed, 10))
	for _, n := range []int{closureMovies, closureSeries, closureEpisodes, closureSlotEpisodes, closureHistory, closureReleases, closureAliases, closureMemberships} {
		writeDigestString(h, strconv.Itoa(n))
	}
	err := db.Read(ctx, func(tx *sql.Tx) error {
		for _, table := range closureDigestTables {
			rows, err := tx.QueryContext(ctx, table.query)
			if err != nil {
				return err
			}
			if err := hashClosureRows(h, table.name, rows); err != nil {
				_ = rows.Close()
				return err
			}
			if err := rows.Close(); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("closure fixture: digest: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func writeDigestString(h hash.Hash, s string) {
	var b [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(b[:], uint64(len(s)))
	_, _ = h.Write(b[:n])
	_, _ = h.Write([]byte(s))
}

func hashClosureRows(h hash.Hash, table string, rows *sql.Rows) error {
	writeDigestString(h, table)
	cols, err := rows.Columns()
	if err != nil {
		return err
	}
	values := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range values {
		ptrs[i] = &values[i]
	}
	buf := make([]byte, 0, 128)
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		buf = append(buf[:0], 0x1e)
		for _, v := range values {
			buf = appendClosureValue(buf, v)
		}
		_, _ = h.Write(buf)
	}
	return rows.Err()
}

// appendClosureValue tags each SQLite scalar with its storage class and length
// so no two row shapes can hash alike.
func appendClosureValue(dst []byte, v any) []byte {
	switch x := v.(type) {
	case nil:
		return append(dst, 'n')
	case int64:
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], uint64(x))
		return append(append(dst, 'i'), b[:]...)
	case float64:
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], math.Float64bits(x))
		return append(append(dst, 'f'), b[:]...)
	case string:
		dst = append(dst, 's')
		var b [binary.MaxVarintLen64]byte
		n := binary.PutUvarint(b[:], uint64(len(x)))
		dst = append(dst, b[:n]...)
		return append(dst, x...)
	case []byte:
		dst = append(dst, 'b')
		var b [binary.MaxVarintLen64]byte
		n := binary.PutUvarint(b[:], uint64(len(x)))
		dst = append(dst, b[:n]...)
		return append(dst, x...)
	default:
		text := fmt.Sprint(x)
		dst = append(dst, '?')
		var b [binary.MaxVarintLen64]byte
		n := binary.PutUvarint(b[:], uint64(len(text)))
		dst = append(dst, b[:n]...)
		return append(dst, text...)
	}
}

// reconcileClosureFixture compares one open fixture against its recipe with
// independent counts and structural checks, then re-derives the digest and the
// real Library search witness.
func reconcileClosureFixture(ctx context.Context, db *store.DB, f closureFixture) error {
	if len(f.Titles) != closureTitles {
		return fmt.Errorf("recipe has %d titles, want %d", len(f.Titles), closureTitles)
	}
	counts, err := closureCounts(ctx, db)
	if err != nil {
		return err
	}
	if counts.movies != closureMovies || counts.series != closureSeries ||
		counts.episodes != closureEpisodes || counts.slotEpisodes != closureSlotEpisodes ||
		counts.aliases != closureAliases || counts.memberships != closureMemberships ||
		counts.history != closureHistory || counts.releases != closureReleases ||
		counts.titles != closureTitles || counts.slots != closureTitles*closureSlotPerTitle {
		return fmt.Errorf("counts differ: %+v", counts)
	}
	if counts.allMembers != closureTitles || counts.evenMembers != closureTitles/2 {
		return fmt.Errorf("membership counts all=%d even=%d", counts.allMembers, counts.evenMembers)
	}
	if counts.libraries != 2 {
		return fmt.Errorf("library count %d, want 2", counts.libraries)
	}
	if counts.distinctNames != 7_500 || counts.maxName != 2 {
		return fmt.Errorf("names distinct=%d max=%d", counts.distinctNames, counts.maxName)
	}
	if err := closureCheckEpisodeSkew(ctx, db, f); err != nil {
		return err
	}
	if err := closureCheckRollups(ctx, db, f); err != nil {
		return err
	}
	if err := closureCheckAliases(ctx, db); err != nil {
		return err
	}
	shared, err := library.New(db).Search(ctx, closureSharedAlias, closureTitles+1)
	if err != nil {
		return fmt.Errorf("search shared alias: %w", err)
	}
	if len(shared) != closureTitles {
		return fmt.Errorf("search shared alias returned %d ids, want %d", len(shared), closureTitles)
	}
	for i := range shared {
		if shared[i] != f.Titles[i].ID {
			return fmt.Errorf("search result %d = %d, want %d", i, shared[i], f.Titles[i].ID)
		}
	}
	unique, err := library.New(db).Search(ctx, closureUniqueAlias(1_234), 2)
	if err != nil {
		return fmt.Errorf("search unique alias: %w", err)
	}
	if len(unique) != 1 || unique[0] != f.Titles[1_234].ID {
		return fmt.Errorf("unique alias returned %v, want %d", unique, f.Titles[1_234].ID)
	}
	digest, err := closureFixtureDigest(ctx, db)
	if err != nil {
		return err
	}
	if digest != f.Digest {
		return fmt.Errorf("logical digest %s, want %s", digest, f.Digest)
	}
	return nil
}

type closureCountRecord struct {
	titles, movies, series, episodes, slots, slotEpisodes, aliases, memberships, history, releases int64
	allMembers, evenMembers                                                                        int64
	distinctNames, maxName, libraries                                                              int64
}

func closureCounts(ctx context.Context, db *store.DB) (closureCountRecord, error) {
	var c closureCountRecord
	err := db.Read(ctx, func(tx *sql.Tx) error {
		one := func(query string, dst *int64) error {
			return tx.QueryRowContext(ctx, query).Scan(dst)
		}
		checks := []struct {
			query string
			dst   *int64
		}{
			{`SELECT count(*) FROM title`, &c.titles},
			{`SELECT count(*) FROM title WHERE kind = 'movie'`, &c.movies},
			{`SELECT count(*) FROM title WHERE kind = 'series'`, &c.series},
			{`SELECT count(*) FROM episode`, &c.episodes},
			{`SELECT count(*) FROM slot`, &c.slots},
			{`SELECT count(*) FROM slot_episode`, &c.slotEpisodes},
			{`SELECT count(*) FROM title_alias a LEFT JOIN alias_generation g ON g.id = a.generation_id WHERE a.generation_id IS NULL OR g.state = 'active'`, &c.aliases},
			{`SELECT count(*) FROM library_title`, &c.memberships},
			{`SELECT count(*) FROM bench_history`, &c.history},
			{`SELECT count(*) FROM bench_release`, &c.releases},
			{`SELECT count(*) FROM library_title WHERE library_id = (SELECT id FROM library WHERE name = 'closure-all')`, &c.allMembers},
			{`SELECT count(*) FROM library_title WHERE library_id = (SELECT id FROM library WHERE name = 'closure-even')`, &c.evenMembers},
			{`SELECT count(*) FROM library`, &c.libraries},
			{`SELECT count(*) FROM (SELECT name FROM title GROUP BY name)`, &c.distinctNames},
			{`SELECT COALESCE(max(n), 0) FROM (SELECT count(*) n FROM title GROUP BY name)`, &c.maxName},
		}
		for _, check := range checks {
			if err := one(check.query, check.dst); err != nil {
				return err
			}
		}
		rows, err := tx.QueryContext(ctx, `PRAGMA foreign_key_check`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		if rows.Next() {
			return errors.New("foreign_key_check reported a violation")
		}
		return rows.Err()
	})
	if err != nil {
		return closureCountRecord{}, fmt.Errorf("closure fixture: counts: %w", err)
	}
	return c, nil
}

func closureCheckEpisodeSkew(ctx context.Context, db *store.DB, f closureFixture) error {
	want := make(map[int64]int, closureSeries)
	for i, title := range f.Titles {
		if title.Kind == "series" {
			want[int64(title.ID)] = closureSeriesEpisodes(i - closureMovies)
		}
	}
	return db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT title_id, count(*) FROM episode GROUP BY title_id`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		seen := 0
		for rows.Next() {
			var id int64
			var n int
			if err := rows.Scan(&id, &n); err != nil {
				return err
			}
			if want[id] != n {
				return fmt.Errorf("series %d has %d episodes, want %d", id, n, want[id])
			}
			delete(want, id)
			seen++
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if seen != closureSeries || len(want) != 0 {
			return fmt.Errorf("episode groups %d, unmatched %d", seen, len(want))
		}
		return nil
	})
}

func closureCheckRollups(ctx context.Context, db *store.DB, f closureFixture) error {
	want := make(map[int64][2]int64, closureTitles)
	for _, title := range f.Titles {
		n := int64(1) // a movie slot is one mark
		if title.Kind == "series" {
			n = int64(title.Episodes)
		}
		want[int64(title.ID)] = [2]int64{n, n}
	}
	return db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT title_id, episodes, monitored, on_disk, missing, size_bytes FROM title_rollup ORDER BY title_id, slot_id`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		perTitle := make(map[int64]int, closureTitles)
		seen := 0
		for rows.Next() {
			var id, episodes, monitored, onDisk, missing, size int64
			if err := rows.Scan(&id, &episodes, &monitored, &onDisk, &missing, &size); err != nil {
				return err
			}
			w, ok := want[id]
			if !ok {
				return fmt.Errorf("rollup for unknown title %d", id)
			}
			if episodes != w[0] || monitored != w[1] || onDisk != 0 || missing != episodes || size != 0 {
				return fmt.Errorf("rollup of title %d = episodes %d monitored %d on_disk %d missing %d size %d", id, episodes, monitored, onDisk, missing, size)
			}
			perTitle[id]++
			seen++
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if seen != closureTitles*closureSlotPerTitle || len(perTitle) != closureTitles {
			return fmt.Errorf("rollup rows %d over %d titles, want %d over %d", seen, len(perTitle), closureTitles*closureSlotPerTitle, closureTitles)
		}
		for id, n := range perTitle {
			if n != closureSlotPerTitle {
				return fmt.Errorf("title %d has %d rollups, want %d", id, n, closureSlotPerTitle)
			}
		}
		return nil
	})
}

func closureCheckAliases(ctx context.Context, db *store.DB) error {
	return db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT title_id, count(*) FROM title_alias a
			LEFT JOIN alias_generation g ON g.id = a.generation_id
			WHERE a.generation_id IS NULL OR g.state = 'active'
			GROUP BY title_id ORDER BY title_id`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		n := 0
		for rows.Next() {
			var id int64
			var count int
			if err := rows.Scan(&id, &count); err != nil {
				return err
			}
			if count != 2 {
				return fmt.Errorf("title %d has %d visible aliases, want 2", id, count)
			}
			n++
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if n != closureTitles {
			return fmt.Errorf("visible alias titles %d, want %d", n, closureTitles)
		}
		return nil
	})
}

func closureRequireEmptyDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("closure fixture: create directory: %w", err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("closure fixture: read directory: %w", err)
	}
	if len(entries) != 0 {
		return errClosureFixtureNotEmpty
	}
	return nil
}

// closureRequireClosedStore refuses to snapshot a store whose WAL still holds
// bytes: a copy without them would lose the committed fixture.
func closureRequireClosedStore(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("closure fixture: closed store: %w", err)
	}
	if info.Size() == 0 {
		return errors.New("closure fixture: closed store is empty")
	}
	if wal, err := os.Stat(path + "-wal"); err == nil && wal.Size() > 0 {
		return fmt.Errorf("closure fixture: closed store retains a %d byte WAL", wal.Size())
	}
	return nil
}

func copyClosureFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("closure fixture: open seed snapshot: %w", err)
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("closure fixture: create snapshot: %w", err)
	}
	_, copyErr := io.Copy(out, in)
	if syncErr := out.Sync(); copyErr == nil {
		copyErr = syncErr
	}
	if closeErr := out.Close(); copyErr == nil {
		copyErr = closeErr
	}
	if copyErr != nil {
		return fmt.Errorf("closure fixture: copy snapshot: %w", copyErr)
	}
	return nil
}

func removeClosureFile(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("closure fixture: remove seed store: %w", err)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.Remove(path + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("closure fixture: remove seed %s: %w", suffix, err)
		}
	}
	return nil
}

func writeClosureManifest(dir string, f closureFixture) error {
	manifest := closureFixtureManifest{
		Schema: closureSchema, Seed: closureSeed,
		Movies: closureMovies, Series: closureSeries, Episodes: closureEpisodes,
		SlotEpisodes: closureSlotEpisodes, Aliases: closureAliases,
		Memberships: closureMemberships, History: closureHistory, Releases: closureReleases,
		Digest: f.Digest, Database: closureSnapshotDB,
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		return fmt.Errorf("closure fixture: manifest: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".fixture-*.tmp")
	if err != nil {
		return fmt.Errorf("closure fixture: manifest temp: %w", err)
	}
	name := tmp.Name()
	_, writeErr := tmp.Write(append(data, '\n'))
	if writeErr == nil {
		writeErr = tmp.Sync()
	}
	if closeErr := tmp.Close(); writeErr == nil {
		writeErr = closeErr
	}
	if writeErr == nil {
		writeErr = os.Rename(name, filepath.Join(dir, closureManifest))
	}
	if writeErr != nil {
		_ = os.Remove(name)
		return fmt.Errorf("closure fixture: write manifest: %w", writeErr)
	}
	return nil
}

// closureFixtureReady reports whether dir holds this fixture's recipe manifest
// and whether the snapshot reproduces its digest. The witness is exactly the
// hashed digest domain: applied migration hashes, collection revisions and the
// fixture relations. It is not a total snapshot witness: tables the seed never
// populates, FTS/derived values, and installation/user/secret rows are outside
// the comparison. A partial seed, a foreign manifest or a changed hashed
// relation is never ready.
func closureFixtureReady(dir string) bool {
	data, err := os.ReadFile(filepath.Join(dir, closureManifest))
	if err != nil {
		return false
	}
	var manifest closureFixtureManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return false
	}
	if !closureManifestIsRecipe(manifest) {
		return false
	}
	sum, err := hex.DecodeString(manifest.Digest)
	if err != nil || len(sum) != sha256.Size {
		return false
	}
	path := filepath.Join(dir, manifest.Database)
	info, err := os.Stat(path)
	if err != nil || info.Size() == 0 {
		return false
	}
	db, err := store.Open(context.Background(), path, store.Options{})
	if err != nil {
		return false
	}
	digest, digestErr := closureFixtureDigest(context.Background(), db)
	closeErr := db.Close()
	return digestErr == nil && closeErr == nil && digest == manifest.Digest
}

func closureManifestIsRecipe(m closureFixtureManifest) bool {
	return m.Schema == closureSchema &&
		m.Seed == closureSeed &&
		m.Movies == closureMovies &&
		m.Series == closureSeries &&
		m.Episodes == closureEpisodes &&
		m.SlotEpisodes == closureSlotEpisodes &&
		m.Aliases == closureAliases &&
		m.Memberships == closureMemberships &&
		m.History == closureHistory &&
		m.Releases == closureReleases &&
		m.Database == closureSnapshotDB
}
