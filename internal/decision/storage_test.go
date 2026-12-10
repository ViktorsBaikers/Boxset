package decision

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/indexer"
	"github.com/ViktorsBaikers/Boxset/internal/parse"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

func openStore(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func seedMovie(t *testing.T, db *store.DB) int64 {
	t.Helper()
	var titleID int64
	err := db.Write(t.Context(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(t.Context(), `INSERT INTO title (metadata_id, kind, name) VALUES ('tmdb:603','movie','The Matrix')`)
		if err != nil {
			return err
		}
		if titleID, err = res.LastInsertId(); err != nil {
			return err
		}
		res, err = tx.ExecContext(t.Context(), `INSERT INTO slot (title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			VALUES (?, 'movie', 'movie', 'HD-1080p', 1, 'local', 1, 'en', 'en', 'missing', 0)`, titleID)
		if err != nil {
			return err
		}
		slotID, err := res.LastInsertId()
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(t.Context(), `UPDATE slot SET media_state = 'missing', size_bytes = 0 WHERE id = ?`, slotID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return titleID
}

func TestMovieState(t *testing.T) {
	db := openStore(t)
	titleID := seedMovie(t, db)
	var states []MovieState
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		var err error
		states, err = ReadMovieStates(t.Context(), tx, []int64{titleID})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(states) != 1 || states[0].TitleID != titleID || states[0].MediaState != "missing" || states[0].Profile != "HD-1080p" {
		t.Fatalf("states = %+v", states)
	}
	if len(states[0].FileFacts) != 0 {
		t.Fatalf("missing file manufactured facts: %+v", states[0].FileFacts)
	}
}

func TestMovieStateWithheldName(t *testing.T) {
	db := openStore(t)
	titleID := seedMovie(t, db)
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE title SET name = NULL WHERE id = ?`, titleID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var states []MovieState
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		var err error
		states, err = ReadMovieStates(t.Context(), tx, []int64{titleID})
		return err
	}); err != nil {
		t.Fatalf("ReadMovieStates on withheld name: %v", err)
	}
	if len(states) != 1 || states[0].Name != "" || states[0].MediaState != "missing" {
		t.Fatalf("withheld state = %+v, want empty name and independent media state", states)
	}
}

func TestFileFacts(t *testing.T) {
	db := openStore(t)
	titleID := seedMovie(t, db)
	var slotID int64
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT id FROM slot WHERE title_id = ?`, titleID).Scan(&slotID)
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `INSERT INTO file (slot_id, root_key, relative_path, size_bytes, quality)
			VALUES (?, 'movies', 'The Matrix.mkv', 10, 'bluray-1080p')`, slotID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var facts []FileFacts
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		var err error
		facts, err = ReadFileFacts(t.Context(), tx, slotID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(facts) != 1 || facts[0].Quality != "bluray-1080p" || facts[0].SizeBytes != 10 {
		t.Fatalf("facts = %+v", facts)
	}
}

// seedIdentityTitle writes one canonical movie or series row with its exact
// metadata id, so a resolution proves which namespace and kind it matched.
func seedIdentityTitle(t *testing.T, db *store.DB, metadataID, kind, name string) int64 {
	t.Helper()
	var id int64
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(t.Context(), `INSERT INTO title (metadata_id, kind, name) VALUES (?, ?, ?)`,
			metadataID, kind, name)
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func identityRelease(key, title string, movie *indexer.Fact[int64], imdb *indexer.Fact[string], tvdb *indexer.Fact[int64]) indexer.Release {
	return indexer.Release{
		Ref:   indexer.ReleaseRef{Key: key},
		Key:   key,
		Title: title,
		ProviderIdentities: indexer.ProviderTitleIdentities{
			Movie: movie, IMDB: imdb, TVDB: tvdb, Source: "newznab",
		},
	}
}

// TestReleaseIdentityConsumer consumes the exact canonical Release body the
// source owner persists and discriminates same-name titles by namespace and ID,
// keeps movie and series rows separate, and sends missing, invalid, duplicated
// and conflicting evidence to review with no title.
func TestReleaseIdentityConsumer(t *testing.T) {
	db := openStore(t)
	matrix := seedIdentityTitle(t, db, "tmdb:603", "movie", "The Matrix")
	sameName := seedIdentityTitle(t, db, "tmdb:604", "movie", "The Matrix")
	seedIdentityTitle(t, db, "tmdb:777", "series", "The Matrix")
	seedIdentityTitle(t, db, "imdb:tt0133093", "movie", "The Matrix Reloaded")

	parser, err := parse.NewParser(parse.Options{Now: func() time.Time { return time.Unix(1000, 0) }})
	if err != nil {
		t.Fatal(err)
	}
	known := func(value int64) *indexer.Fact[int64] {
		return &indexer.Fact[int64]{State: indexer.FactKnown, Value: value, Source: "newznab"}
	}
	unknown := &indexer.Fact[int64]{State: indexer.FactUnknown}
	knownIMDB := &indexer.Fact[string]{State: indexer.FactKnown, Value: "tt0133093", Source: "newznab"}

	cases := []struct {
		name    string
		release indexer.Release
		titleID int64
		reason  string
	}{
		{
			name:    "same name resolved by its own title id",
			release: identityRelease("same-604", "The.Matrix.1999.1080p.BluRay.x264-GRP", known(604), nil, nil),
			titleID: sameName,
		},
		{
			name:    "same name keeps the other title id",
			release: identityRelease("same-603", "The.Matrix.1999.1080p.BluRay.x264-GRP", known(603), nil, nil),
			titleID: matrix,
		},
		{
			name:    "a series row with the same numeric id is never a movie",
			release: identityRelease("series", "The.Matrix.1999.1080p.BluRay.x264-GRP", known(777), nil, nil),
			reason:  "identity_missing",
		},
		{
			name:    "namespace inversion stays unresolved",
			release: identityRelease("tvdb", "The.Matrix.1999.1080p.BluRay.x264-GRP", nil, nil, known(603)),
			reason:  "identity_missing",
		},
		{
			name:    "title versus id conflict stays review",
			release: identityRelease("title-conflict", "Another.Movie.2020.1080p.BluRay.x264-GRP", known(603), nil, nil),
			reason:  "title_conflict",
		},
		{
			name:    "two ids that disagree stay review",
			release: identityRelease("two-ids", "The.Matrix.1999.1080p.BluRay.x264-GRP", known(603), knownIMDB, nil),
			reason:  "identity_conflict",
		},
		{
			name:    "missing identity stays review",
			release: identityRelease("missing", "The.Matrix.1999.1080p.BluRay.x264-GRP", nil, nil, nil),
			reason:  "identity_missing",
		},
		{
			name:    "partial unknown identity stays review",
			release: identityRelease("partial", "The.Matrix.1999.1080p.BluRay.x264-GRP", unknown, nil, nil),
			reason:  "identity_missing",
		},
		{
			name:    "zero identity is invalid",
			release: identityRelease("zero", "The.Matrix.1999.1080p.BluRay.x264-GRP", known(0), nil, nil),
			reason:  "identity_invalid",
		},
		{
			name:    "bare state is invalid",
			release: identityRelease("bare", "The.Matrix.1999.1080p.BluRay.x264-GRP", &indexer.Fact[int64]{Value: 603}, nil, nil),
			reason:  "identity_invalid",
		},
		{
			name:    "conflict fact stays review",
			release: identityRelease("conflict", "The.Matrix.1999.1080p.BluRay.x264-GRP", &indexer.Fact[int64]{State: indexer.FactConflict, Value: 603}, nil, nil),
			reason:  "identity_conflict",
		},
		{
			name:    "imdb grammar is enforced",
			release: identityRelease("imdb-bad", "The.Matrix.1999.1080p.BluRay.x264-GRP", nil, &indexer.Fact[string]{State: indexer.FactKnown, Value: "0133093"}, nil),
			reason:  "identity_invalid",
		},
		{
			name:    "unparsed title stays review",
			release: identityRelease("unparsed", "----", known(603), nil, nil),
			reason:  "title_unparsed",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body, err := json.Marshal(tc.release)
			if err != nil {
				t.Fatal(err)
			}
			decoded, err := DecodeRetainedRelease(string(body))
			if err != nil {
				t.Fatalf("decode the canonical body: %v", err)
			}
			if decoded.Ref != tc.release.Ref.Key || decoded.Title != tc.release.Title {
				t.Fatalf("decoded identity = %+v, want ref %q title %q", decoded, tc.release.Ref.Key, tc.release.Title)
			}
			if decoded.Movie != nil && tc.release.ProviderIdentities.Movie != nil &&
				decoded.Movie.Source != tc.release.ProviderIdentities.Movie.Source {
				t.Fatalf("decoded provenance = %q, want %q", decoded.Movie.Source, tc.release.ProviderIdentities.Movie.Source)
			}
			var target ReleaseTarget
			if err := db.Read(t.Context(), func(tx *sql.Tx) error {
				var err error
				target, err = ResolveReleaseTarget(t.Context(), tx, parser, decoded)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			if target.Reason != tc.reason || target.TitleID != tc.titleID {
				t.Fatalf("target = %+v, want title %d reason %q", target, tc.titleID, tc.reason)
			}
		})
	}

	// Two equal observations of one identity converge on the same title; a
	// conflicting second fact is already covered above.
	var first, second ReleaseTarget
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		var err error
		if first, err = ResolveReleaseTarget(t.Context(), tx, parser, RetainedRelease{Ref: "a", Title: "The.Matrix.1999.1080p", Movie: &IdentityFact{State: "known", Value: "603"}}); err != nil {
			return err
		}
		second, err = ResolveReleaseTarget(t.Context(), tx, parser, RetainedRelease{Ref: "b", Title: "The.Matrix.1999.1080p", Movie: &IdentityFact{State: "known", Value: "603"}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if first.TitleID != matrix || second.TitleID != matrix || first.Reason != "" {
		t.Fatalf("equal duplicate observations = %+v / %+v, want the one title", first, second)
	}

	// The neutral projection keeps each fact's own namespace, state, exact value
	// and provenance, in stable order. A missing fact is absent, never zero.
	projected := RetainedRelease{
		Ref:   "projected",
		Title: "The.Matrix.1999.1080p",
		Movie: &IdentityFact{State: "known", Value: "9007199254740993", Source: "newznab"},
		IMDB:  &IdentityFact{State: "known", Value: "tt0133093", Source: "newznab"},
		TVDB:  &IdentityFact{State: "unknown"},
	}.ProviderIdentities()
	if len(projected) != 3 {
		t.Fatalf("projected identities = %+v", projected)
	}
	want := []ProviderIdentity{
		{Namespace: "tmdb", State: "known", Value: "9007199254740993", Source: "newznab"},
		{Namespace: "imdb", State: "known", Value: "tt0133093", Source: "newznab"},
		{Namespace: "tvdb", State: "unknown"},
	}
	for i, identity := range want {
		if projected[i] != identity {
			t.Fatalf("identity %d = %+v, want %+v", i, projected[i], identity)
		}
	}
	if got := (RetainedRelease{Ref: "empty"}).ProviderIdentities(); len(got) != 0 {
		t.Fatalf("missing facts became identities: %+v", got)
	}
}

// seedWantedMovie writes one canonical movie membership with an explicit id so
// ordering and large numeric keys are independently chosen by the test.
func seedWantedMovie(t *testing.T, db *store.DB, id, libraryID int64, name, profile string, mediaState sql.NullString, slotMonitored, policyMonitored bool) int64 {
	t.Helper()
	var slotID int64
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO title (id, metadata_id, kind, name) VALUES (?, ?, 'movie', ?)`,
			id, "tmdb:"+strconv.FormatInt(id, 10), name); err != nil {
			return err
		}
		res, err := tx.ExecContext(t.Context(), `INSERT INTO slot (title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			VALUES (?, 'movie', 'movie', ?, 1, 'local', ?, 'en', 'en', ?, 0)`,
			id, profile, slotMonitored, mediaState)
		if err != nil {
			return err
		}
		if slotID, err = res.LastInsertId(); err != nil {
			return err
		}
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO library_title (library_id, title_id) VALUES (?, ?)`, libraryID, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO movie_membership (library_id, title_id, added_at) VALUES (?, ?, 0)`, libraryID, id); err != nil {
			return err
		}
		_, err = tx.ExecContext(t.Context(), `INSERT INTO movie_policy (title_id, profile, monitored, minimum_availability, revision, created_at)
			VALUES (?, ?, ?, 'released', 1, 0)`, id, profile, policyMonitored)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return slotID
}

func TestWantedMovieState(t *testing.T) {
	db := openStore(t)
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `INSERT INTO library (id, name, default_monitored, default_naming_language, default_search_language, default_profile)
			VALUES (1, 'Movies', 1, 'en', 'en', 'HD-1080p')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	missing := sql.NullString{String: "missing", Valid: true}
	upgrade := sql.NullString{String: "upgrade", Valid: true}
	unknown := sql.NullString{}
	first := seedWantedMovie(t, db, 1, 1, "The Matrix", "HD-1080p", missing, true, true)
	second := seedWantedMovie(t, db, 2, 1, "The Matrix Reloaded", "HD-1080p", upgrade, true, true)
	seedWantedMovie(t, db, 3, 1, "Unmonitored", "HD-1080p", missing, true, false)
	seedWantedMovie(t, db, 4, 1, "Unknown state", "HD-1080p", unknown, true, true)
	huge := seedWantedMovie(t, db, int64(1)<<53, 1, "Large id", "HD-1080p", missing, true, true)
	var secondSlot int64
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(t.Context(), `INSERT INTO slot (title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			VALUES (1, '4k', '4K', 'HD-1080p', 0, 'local', 1, 'en', 'en', 'upgrade', 0)`)
		if err != nil {
			return err
		}
		if secondSlot, err = res.LastInsertId(); err != nil {
			return err
		}
		_, err = tx.ExecContext(t.Context(), `INSERT INTO file (slot_id, root_key, relative_path, size_bytes, quality)
			VALUES (?, 'movies', 'upgrade.mkv', 10, 'web-dl-720p')`, secondSlot)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	read := func(kind MovieWantedKind, limit uint16, after *MovieWantedTarget) MovieWantedPage {
		t.Helper()
		var out MovieWantedPage
		if err := db.Read(t.Context(), func(tx *sql.Tx) error {
			var err error
			out, err = ReadWantedMovieStates(t.Context(), tx, MovieWantedQuery{LibraryID: 1, Kind: kind, Limit: limit, After: after})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}

	missingPage := read(MovieWantedMissing, 50, nil)
	if missingPage.Total != 2 || len(missingPage.Items) != 2 || missingPage.CollectionRevision <= 0 {
		t.Fatalf("missing page = %+v, want the two monitored missing movies", missingPage)
	}
	if missingPage.Items[0].TitleID != 1 || missingPage.Items[1].TitleID != int64(1)<<53 {
		t.Fatalf("missing ids = %d, %d, want ascending canonical ids", missingPage.Items[0].TitleID, missingPage.Items[1].TitleID)
	}
	if missingPage.Items[0].SlotID != first || missingPage.Items[0].Profile != "HD-1080p" || missingPage.Items[0].MediaState != "missing" {
		t.Fatalf("missing state = %+v", missingPage.Items[0])
	}
	cutoffPage := read(MovieWantedCutoffUnmet, 50, nil)
	if cutoffPage.Total != 2 || len(cutoffPage.Items) != 2 ||
		cutoffPage.Items[0].TitleID != 1 || cutoffPage.Items[0].SlotID != secondSlot ||
		cutoffPage.Items[1].TitleID != 2 || cutoffPage.Items[1].SlotID != second {
		t.Fatalf("cutoff page = %+v, want both distinct upgrade slots in tuple order", cutoffPage)
	}
	for _, state := range append(missingPage.Items, cutoffPage.Items...) {
		if state.TitleID == 3 || state.TitleID == 4 {
			t.Fatalf("unmonitored or unknown state became wanted: %+v", state)
		}
	}

	one := read(MovieWantedMissing, 1, nil)
	if len(one.Items) != 1 || one.Next == nil || one.Next.TitleID != 1 || one.Next.SlotID != first {
		t.Fatalf("first page = %+v, want a continuation from the emitted tuple", one)
	}
	rest := read(MovieWantedMissing, 1, one.Next)
	if len(rest.Items) != 1 || rest.Items[0].TitleID != int64(1)<<53 || rest.Next != nil || rest.Total != 2 {
		t.Fatalf("continuation = %+v, want the remaining row and the same total", rest)
	}
	empty := read(MovieWantedMissing, 50, &MovieWantedTarget{TitleID: int64(1) << 53, SlotID: huge})
	if empty.Total != 2 || len(empty.Items) != 0 || empty.Next != nil || empty.CollectionRevision <= 0 {
		t.Fatalf("terminal page = %+v, want empty rows with the full total and revision", empty)
	}

	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(t.Context(), `UPDATE slot SET profile = 'HD-720p/SD' WHERE title_id = 1`); err != nil {
			return err
		}
		_, err := tx.ExecContext(t.Context(), `UPDATE movie_policy SET revision = revision + 1 WHERE title_id = 1`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	edited := read(MovieWantedMissing, 50, nil)
	if edited.Items[0].Profile != "HD-720p/SD" || edited.CollectionRevision == missingPage.CollectionRevision {
		t.Fatalf("profile edit = %+v, want the edited profile and a moved collection revision", edited)
	}
}

func TestWantedMovieStateRefusesBadQuery(t *testing.T) {
	db := openStore(t)
	bad := []MovieWantedQuery{
		{LibraryID: 0, Kind: MovieWantedMissing, Limit: 50},
		{LibraryID: 1, Kind: "other", Limit: 50},
		{LibraryID: 1, Kind: MovieWantedMissing, Limit: 0},
		{LibraryID: 1, Kind: MovieWantedMissing, Limit: 501},
		{LibraryID: 1, Kind: MovieWantedMissing, Limit: 50, After: &MovieWantedTarget{}},
	}
	for _, q := range bad {
		if err := db.Read(t.Context(), func(tx *sql.Tx) error {
			_, err := ReadWantedMovieStates(t.Context(), tx, q)
			return err
		}); err == nil {
			t.Fatalf("query %+v was admitted", q)
		}
	}
}
