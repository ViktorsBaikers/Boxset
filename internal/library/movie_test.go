package library

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/metadata"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

func testLibrary(t *testing.T) (*Library, *store.DB) {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return New(db), db
}

func seedLibrary(t *testing.T, l *Library) LibraryID {
	t.Helper()
	id, err := l.AddLibrary(t.Context(), LibrarySpec{
		Name: "Movies",
		Defaults: LibraryDefaults{
			Monitored: true, NamingLanguage: "en", SearchLanguage: "en", Profile: "HD-1080p",
		},
		Template: []TemplateSlot{{Key: "movie", Primary: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func facts() metadata.MovieFacts {
	year := 1999
	return metadata.MovieFacts{TMDBID: 603, Title: "The Matrix", Year: &year, Overview: "A hacker learns the truth.", PosterPath: "/matrix.jpg"}
}

// TestListLibraries proves the add flow reads the real configured libraries.
func TestListLibraries(t *testing.T) {
	l, _ := testLibrary(t)
	lib := seedLibrary(t, l)
	infos, err := l.ListLibraries(t.Context())
	if err != nil || len(infos) != 1 || infos[0].ID != lib || infos[0].Name != "Movies" {
		t.Fatalf("libraries = %+v, %v", infos, err)
	}
}

func TestAddMovie(t *testing.T) {
	l, db := testLibrary(t)
	lib := seedLibrary(t, l)
	detail, err := l.AddMovie(t.Context(), AddMovieRequest{LibraryID: lib, Profile: "HD-1080p", Monitored: true, Facts: facts()})
	if err != nil {
		t.Fatal(err)
	}
	if detail.ID == 0 || detail.Name != "The Matrix" || detail.Year == nil || *detail.Year != 1999 {
		t.Fatalf("detail = %+v", detail.MovieSummary)
	}
	if detail.MediaState != "missing" || detail.Monitored != true || detail.Profile != "HD-1080p" {
		t.Fatalf("slot state = %+v", detail.MovieSummary)
	}
	if len(detail.History) != 1 || detail.History[0].Kind != "added" {
		t.Fatalf("history = %+v", detail.History)
	}
	items, total, more, err := l.ListMovies(t.Context(), MovieQuery{LibraryID: lib})
	if err != nil || total != 1 || len(items) != 1 || more || items[0].ID != detail.ID {
		t.Fatalf("list = %+v total=%d more=%v err=%v", items, total, more, err)
	}
	// A repeated add reuses the canonical identity; it never makes a second row.
	again, err := l.AddMovie(t.Context(), AddMovieRequest{LibraryID: lib, Profile: "HD-1080p", Monitored: true, Facts: facts()})
	if err != nil || again.ID != detail.ID {
		t.Fatalf("idempotent add = %+v, %v", again.MovieSummary, err)
	}
	var policyRevision int64
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT revision FROM movie_policy WHERE title_id = ?`, detail.ID).Scan(&policyRevision)
	}); err != nil || policyRevision != 1 {
		t.Fatalf("policy revision after a repeat add = %d, %v; want 1", policyRevision, err)
	}
}

// TestImportedMovieMembershipIsManageable proves enrollment writes the same
// management rows the add flow reads, so an imported movie answers management.
func TestImportedMovieMembershipIsManageable(t *testing.T) {
	l, db := testLibrary(t)
	lib := seedLibrary(t, l)
	var titleID int64
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		res, _, err := enroll(t.Context(), tx, lib, LibraryDefaults{
			Monitored: true, NamingLanguage: "en", SearchLanguage: "en", Profile: "HD-1080p",
		}, "tmdb:777", kindMovie, "Imported Movie", []string{"movie"}, OwnerLocal)
		titleID = int64(res.TitleID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	record, err := l.ReadMovieManagement(t.Context(), titleID, lib)
	if err != nil {
		t.Fatalf("imported movie management: %v", err)
	}
	if record.LibraryID != lib || record.AddedAt == 0 || record.Policy.Profile != "HD-1080p" {
		t.Fatalf("imported management = %+v", record)
	}
}

func TestMovieReadProjection(t *testing.T) {
	l, db := testLibrary(t)
	lib := seedLibrary(t, l)
	detail, err := l.AddMovie(t.Context(), AddMovieRequest{LibraryID: lib, Profile: "HD-1080p", Monitored: true, Facts: facts()})
	if err != nil {
		t.Fatal(err)
	}
	// Put one file on the primary slot and read the material facts back.
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `INSERT INTO file (slot_id, root_key, relative_path, size_bytes, quality)
			VALUES (?, 'movies', 'The Matrix (1999)/The Matrix.mkv', 1234, 'bluray-1080p')`, detail.SlotID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	read, err := l.MovieDetail(t.Context(), detail.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(read.Files) != 1 || read.Files[0].Quality != "bluray-1080p" || read.Files[0].SizeBytes != 1234 {
		t.Fatalf("files = %+v", read.Files)
	}
	// An unavailable provider projection keeps the independent local state.
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		return metadata.SetMetadataState(t.Context(), tx, detail.ID, "unavailable")
	}); err != nil {
		t.Fatal(err)
	}
	preserved, err := l.MovieDetail(t.Context(), detail.ID)
	if err != nil {
		t.Fatal(err)
	}
	if preserved.MetadataState != "unavailable" || preserved.Monitored != true || len(preserved.Files) != 1 ||
		len(preserved.History) < 1 {
		t.Fatalf("preserved = %+v", preserved)
	}
	// A present name never reports a stale stored cause: scanMovie clears it.
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE title SET name_unavailable_reason = 'rights_unavailable' WHERE id = ?`, detail.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	presentName, err := l.MovieDetail(t.Context(), detail.ID)
	if err != nil {
		t.Fatal(err)
	}
	if presentName.Name != "The Matrix" || presentName.NameUnavailableReason != "" {
		t.Fatalf("present name kept a stale cause = %+v", presentName.MovieSummary)
	}
}

// TestMovieReadProjectionWithheldName proves a movie whose provider name was
// withheld (name NULL, metadata_id retained) still lists and reads with an empty
// name and the fixed unavailable reason, and a repeated add reuses the canonical
// title instead of failing or inserting a second row.
func TestMovieReadProjectionWithheldName(t *testing.T) {
	l, db := testLibrary(t)
	lib := seedLibrary(t, l)
	detail, err := l.AddMovie(t.Context(), AddMovieRequest{LibraryID: lib, Profile: "HD-1080p", Monitored: true, Facts: facts()})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE title SET name = NULL, name_unavailable_reason = '' WHERE id = ?`, detail.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	page, total, _, err := l.ListMovies(t.Context(), MovieQuery{LibraryID: lib})
	if err != nil || total != 1 || len(page) != 1 {
		t.Fatalf("withheld list = %+v total=%d err=%v", page, total, err)
	}
	if page[0].Name != "" || page[0].NameUnavailableReason != "source_unavailable" {
		t.Fatalf("withheld summary = %+v, want empty name and fixed reason", page[0])
	}
	read, err := l.MovieDetail(t.Context(), detail.ID)
	if err != nil {
		t.Fatalf("withheld detail: %v", err)
	}
	if read.Name != "" || read.NameUnavailableReason != "source_unavailable" || read.Monitored != true {
		t.Fatalf("withheld detail = %+v", read.MovieSummary)
	}
	// The row now carries an explicit withheld cause. A repeat add reuses the
	// canonical identity and must leave the name, reason, metadata state,
	// revision and history untouched.
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE title SET name_unavailable_reason = 'rights_unavailable' WHERE id = ?`, detail.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	before, err := l.MovieDetail(t.Context(), detail.ID)
	if err != nil {
		t.Fatalf("withheld detail with cause: %v", err)
	}
	if before.Name != "" || before.NameUnavailableReason != "rights_unavailable" {
		t.Fatalf("withheld detail with cause = %+v", before.MovieSummary)
	}
	again, err := l.AddMovie(t.Context(), AddMovieRequest{LibraryID: lib, Profile: "HD-1080p", Monitored: true, Facts: facts()})
	if err != nil {
		t.Fatalf("repeat withheld add: %v", err)
	}
	if again.ID != detail.ID {
		t.Fatalf("repeat withheld add id = %d, want %d", again.ID, detail.ID)
	}
	if again.Revision != before.Revision || again.MetadataState != before.MetadataState ||
		again.Name != before.Name || again.NameUnavailableReason != before.NameUnavailableReason ||
		len(again.History) != len(before.History) {
		t.Fatalf("repeat withheld add changed the row: before = %+v, after = %+v", before.MovieSummary, again.MovieSummary)
	}
	var titles int
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM title`).Scan(&titles)
	}); err != nil || titles != 1 {
		t.Fatalf("titles after repeat withheld add = %d, %v; want 1", titles, err)
	}
}

// TestMovieFilters proves the REQ-006 monitored/missing/on-disk/downloading
// filters select the matching rows on the real store.
func TestMovieFilters(t *testing.T) {
	l, db := testLibrary(t)
	lib := seedLibrary(t, l)
	monitored, err := l.AddMovie(t.Context(), AddMovieRequest{LibraryID: lib, Profile: "HD-1080p", Monitored: true, Facts: facts()})
	if err != nil {
		t.Fatal(err)
	}
	unmonitored, err := l.AddMovie(t.Context(), AddMovieRequest{LibraryID: lib, Profile: "HD-1080p", Facts: metadata.MovieFacts{TMDBID: 604, Title: "The Matrix Reloaded"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(t.Context(), `UPDATE title_rollup SET on_disk = 1, missing = 0 WHERE slot_id = ?`, monitored.SlotID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(t.Context(), `UPDATE title_rollup SET on_disk = 0, missing = 1 WHERE slot_id = ?`, unmonitored.SlotID); err != nil {
			return err
		}
		res, err := tx.ExecContext(t.Context(), `INSERT INTO acquisition (client_id, release_key) VALUES ('client', 'release-1')`)
		if err != nil {
			return err
		}
		acquisition, err := res.LastInsertId()
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(t.Context(), `INSERT INTO download_slot (acquisition_id, slot_id) VALUES (?, ?)`, acquisition, unmonitored.SlotID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	yes := true
	cases := []struct {
		name  string
		query MovieQuery
		want  int64
	}{
		{"monitored", MovieQuery{LibraryID: lib, Monitored: &yes}, monitored.ID},
		{"missing", MovieQuery{LibraryID: lib, Missing: true}, unmonitored.ID},
		{"on_disk", MovieQuery{LibraryID: lib, OnDisk: true}, monitored.ID},
		{"downloading", MovieQuery{LibraryID: lib, Downloading: true}, unmonitored.ID},
	}
	for _, tc := range cases {
		page, total, _, err := l.ListMovies(t.Context(), tc.query)
		if err != nil || total != 1 || len(page) != 1 || page[0].ID != tc.want {
			t.Fatalf("%s filter = %+v total=%d err=%v, want id %d", tc.name, page, total, err, tc.want)
		}
	}
}

func TestMovieTags(t *testing.T) {
	l, _ := testLibrary(t)
	lib := seedLibrary(t, l)
	detail, err := l.AddMovie(t.Context(), AddMovieRequest{LibraryID: lib, Profile: "HD-1080p", Monitored: true, Facts: facts()})
	if err != nil {
		t.Fatal(err)
	}
	tag, err := l.TagMovie(t.Context(), detail.ID, "rewatch")
	if err != nil || tag.Name != "rewatch" {
		t.Fatalf("tag = %+v, %v", tag, err)
	}
	// The same label on a second movie is the same tag.
	second, err := l.AddMovie(t.Context(), AddMovieRequest{LibraryID: lib, Profile: "HD-1080p", Monitored: true,
		Facts: metadata.MovieFacts{TMDBID: 604, Title: "The Matrix Reloaded"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.TagMovie(t.Context(), second.ID, "rewatch"); err != nil {
		t.Fatal(err)
	}
	read, err := l.MovieDetail(t.Context(), detail.ID)
	if err != nil || len(read.Tags) != 1 || read.Tags[0].ID != tag.ID {
		t.Fatalf("tags = %+v, %v", read.Tags, err)
	}
	if err := l.DeleteUnusedTag(t.Context(), "rewatch"); !errors.Is(err, ErrIdentityConflict) {
		t.Fatalf("used tag delete = %v, want identity conflict", err)
	}
	if err := l.UntagMovie(t.Context(), second.ID, "rewatch"); err != nil {
		t.Fatal(err)
	}
	if err := l.UntagMovie(t.Context(), detail.ID, "rewatch"); err != nil {
		t.Fatal(err)
	}
	if err := l.DeleteUnusedTag(t.Context(), "rewatch"); err != nil {
		t.Fatalf("unused tag delete = %v", err)
	}
}

// TestMovieActions proves the local policy actions on the useful movie flow.
func TestMovieActions(t *testing.T) {
	l, _ := testLibrary(t)
	lib := seedLibrary(t, l)
	detail, err := l.AddMovie(t.Context(), AddMovieRequest{LibraryID: lib, Profile: "HD-1080p", Monitored: false, Facts: facts()})
	if err != nil {
		t.Fatal(err)
	}
	if detail.Monitored {
		t.Fatal("unmonitored add reports monitored")
	}
	if _, err := l.TagMovie(t.Context(), detail.ID, "favourite"); err != nil {
		t.Fatal(err)
	}
	read, err := l.MovieDetail(t.Context(), detail.ID)
	if err != nil || len(read.Tags) != 1 || read.Tags[0].Name != "favourite" {
		t.Fatalf("action tags = %+v, %v", read.Tags, err)
	}
}

// TestAddMovieIsIdempotent proves a repeated identical add writes no history
// row and advances no revision: the facts, slot and membership already match.
func TestAddMovieIsIdempotent(t *testing.T) {
	l, _ := testLibrary(t)
	lib := seedLibrary(t, l)
	req := AddMovieRequest{LibraryID: lib, Profile: "HD-1080p", Monitored: true, Facts: facts()}
	first, err := l.AddMovie(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	second, err := l.AddMovie(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if second.ID != first.ID || second.Revision != first.Revision {
		t.Fatalf("repeat add = id %d revision %d, want id %d revision %d", second.ID, second.Revision, first.ID, first.Revision)
	}
	if len(second.History) != 1 {
		t.Fatalf("history = %+v, want the one added row", second.History)
	}
	_, total, _, err := l.ListMovies(t.Context(), MovieQuery{LibraryID: lib})
	if err != nil || total != 1 {
		t.Fatalf("list total = %d, %v; want 1", total, err)
	}
}

// TestMovieFactsSparseAndStaleState proves a sparse first add still marks the
// provider projection known, and a repeat add after the projection goes stale
// restores known and advances the revision: a row no provider write reached is
// never left unavailable or stale.
func TestMovieFactsSparseAndStaleState(t *testing.T) {
	l, db := testLibrary(t)
	lib := seedLibrary(t, l)
	sparse := metadata.MovieFacts{TMDBID: 605, Title: "Sparse Movie"}
	first, err := l.AddMovie(t.Context(), AddMovieRequest{LibraryID: lib, Profile: "HD-1080p", Facts: sparse})
	if err != nil {
		t.Fatal(err)
	}
	if first.MetadataState != "known" {
		t.Fatalf("sparse first add metadata state = %q, want known", first.MetadataState)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		return metadata.SetMetadataState(t.Context(), tx, first.ID, "stale")
	}); err != nil {
		t.Fatal(err)
	}
	stale, err := l.MovieDetail(t.Context(), first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stale.MetadataState != "stale" {
		t.Fatalf("post-stale state = %q, want stale", stale.MetadataState)
	}
	again, err := l.AddMovie(t.Context(), AddMovieRequest{LibraryID: lib, Profile: "HD-1080p", Facts: sparse})
	if err != nil {
		t.Fatal(err)
	}
	if again.MetadataState != "known" {
		t.Fatalf("post-stale repeat metadata state = %q, want known", again.MetadataState)
	}
	if again.Revision != stale.Revision+1 {
		t.Fatalf("post-stale repeat revision = %d, want %d", again.Revision, stale.Revision+1)
	}
}

// TestListMoviesTotalWithoutAfterAndNext proves the page total is the whole
// filtered set, not the remaining rows after the cursor, and Next is set only
// when a further row exists.
func TestListMoviesTotalWithoutAfterAndNext(t *testing.T) {
	l, _ := testLibrary(t)
	lib := seedLibrary(t, l)
	var ids []int64
	for i := int64(1); i <= 3; i++ {
		f := facts()
		f.TMDBID, f.Title = 600+i, "Movie "+strconv.FormatInt(i, 10)
		d, err := l.AddMovie(t.Context(), AddMovieRequest{LibraryID: lib, Profile: "HD-1080p", Facts: f})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, d.ID)
	}
	page, total, more, err := l.ListMovies(t.Context(), MovieQuery{LibraryID: lib, Limit: 2})
	if err != nil || total != 3 || len(page) != 2 || !more {
		t.Fatalf("first page = %+v total=%d more=%v err=%v", page, total, more, err)
	}
	page, total, more, err = l.ListMovies(t.Context(), MovieQuery{LibraryID: lib, Limit: 2, After: ids[1]})
	if err != nil || total != 3 || len(page) != 1 || more || page[0].ID != ids[2] {
		t.Fatalf("last page = %+v total=%d more=%v err=%v", page, total, more, err)
	}
}

// TestAddMovieRejectsUnknownProfileOrLibrary proves an add never invents a
// library or profile: an unknown one is invalid input.
func TestAddMovieRejectsUnknownProfileOrLibrary(t *testing.T) {
	l, _ := testLibrary(t)
	lib := seedLibrary(t, l)
	if _, err := l.AddMovie(t.Context(), AddMovieRequest{LibraryID: 999, Profile: "HD-1080p", Facts: facts()}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("unknown library = %v, want invalid input", err)
	}
	if _, err := l.AddMovie(t.Context(), AddMovieRequest{LibraryID: lib, Profile: "no-such-profile", Facts: facts()}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("unknown profile = %v, want invalid input", err)
	}
	var titles int
	if err := l.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM title`).Scan(&titles)
	}); err != nil || titles != 0 {
		t.Fatalf("titles after refused adds = %d, %v", titles, err)
	}
}

// TestAddMovieRechecksAuthority proves the use-time check runs inside the write
// transaction: a refused check writes nothing.
func TestAddMovieRechecksAuthority(t *testing.T) {
	l, _ := testLibrary(t)
	lib := seedLibrary(t, l)
	sentinel := errors.New("revoked")
	l.Authorize = func(context.Context, *sql.Tx) error { return sentinel }
	if _, err := l.AddMovie(t.Context(), AddMovieRequest{LibraryID: lib, Profile: "HD-1080p", Facts: facts()}); !errors.Is(err, sentinel) {
		t.Fatalf("add under a refused check = %v", err)
	}
	var titles int
	if err := l.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM title`).Scan(&titles)
	}); err != nil || titles != 0 {
		t.Fatalf("titles after a refused check = %d, %v", titles, err)
	}
	if _, err := l.TagMovie(t.Context(), 1, "rewatch"); !errors.Is(err, sentinel) {
		t.Fatalf("tag under a refused check = %v", err)
	}
	if err := l.UntagMovie(t.Context(), 1, "rewatch"); !errors.Is(err, sentinel) {
		t.Fatalf("untag under a refused check = %v", err)
	}
	if err := l.DeleteUnusedTag(t.Context(), "rewatch"); !errors.Is(err, sentinel) {
		t.Fatalf("delete tag under a refused check = %v", err)
	}
}

// TestMovieReleaseEvents proves three accepted release classifications go
// through the real observation writer and SQL read: presence, status, premiere
// and finale keep their own facts, an equal accepted input is a no-op that keeps
// the event revision, and a changed channel advances only that channel. The
// cinema, digital and physical rows cover instant, date-only and unknown
// precision, and every fact survives a store reopen.
func TestMovieReleaseEvents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "boxset.db")
	db, err := store.Open(t.Context(), path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	l := New(db)
	lib := seedLibrary(t, l)
	detail, err := l.AddMovie(t.Context(), AddMovieRequest{LibraryID: lib, Profile: "HD-1080p", Facts: facts()})
	if err != nil {
		t.Fatal(err)
	}
	knownBool := func(v bool) *metadata.Fact[bool] {
		return &metadata.Fact[bool]{State: metadata.FactKnown, Value: v, Source: "tmdb"}
	}
	knownText := func(v string) *metadata.Fact[string] {
		return &metadata.Fact[string]{State: metadata.FactKnown, Value: v, Source: "tmdb"}
	}
	conflictText := func(v string) *metadata.Fact[string] {
		return &metadata.Fact[string]{State: metadata.FactConflict, Value: v, Source: "tmdb"}
	}
	obs := metadata.MovieObservation{
		TitleID: detail.ID, ProviderID: "603", ConfigurationRevision: 1, RequestedLanguage: "en",
		Representation: "tmdb.movie.v1", AccessPartitionDigest: strings.Repeat("a", 64),
		EndpointRef: "movie", AdmissionRef: "admission-1", InputSHA256: strings.Repeat("b", 64),
		ObservedAt: 100, AcceptedAt: 101, EvidenceOwner: "metadata", Source: "tmdb",
		ReleaseClassifications: []metadata.MovieReleaseObservation{
			{Type: metadata.ReleaseCinema, Moment: metadata.ReleaseFact{Type: metadata.ReleaseCinema, Known: true, Date: "1999-03-31", Premiere: 922752000}, Presence: knownBool(true), Status: knownText("confirmed"), Premiere: knownBool(true), Finale: nil},
			{Type: metadata.ReleaseDigital, Moment: metadata.ReleaseFact{Type: metadata.ReleaseDigital, Known: true, Date: "1999-09-21"}, Presence: knownBool(true), Status: conflictText("tentative"), Premiere: nil, Finale: knownBool(false)},
			{Type: metadata.ReleasePhysical, Moment: metadata.ReleaseFact{Type: metadata.ReleasePhysical}, Presence: &metadata.Fact[bool]{State: metadata.FactUnknown}, Status: nil, Premiere: nil, Finale: nil},
		},
	}
	for range 2 {
		if err := db.Write(t.Context(), func(tx *sql.Tx) error {
			return metadata.ApplyMovieObservation(t.Context(), tx, obs)
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Two identical accepted inputs are one observation: the second apply adds
	// no observation row.
	var observations int
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM metadata_movie_observation WHERE title_id = ?`, detail.ID).Scan(&observations)
	}); err != nil || observations != 1 {
		t.Fatalf("observations after two identical applies = %d, %v; want 1", observations, err)
	}
	read := func() []metadata.MovieReleaseEvent {
		t.Helper()
		var stored []metadata.MovieReleaseEvent
		if err := db.Read(t.Context(), func(tx *sql.Tx) error {
			var err error
			stored, err = metadata.ReadMovieReleaseEvents(t.Context(), tx, []int64{detail.ID})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return stored
	}
	stored := read()
	if len(stored) != 3 {
		t.Fatalf("releases = %+v, want three channels", stored)
	}
	type wantRelease struct {
		precise, date, utc                 string
		presence, status, premiere, finale string
	}
	want := map[metadata.ReleaseType]wantRelease{
		metadata.ReleaseCinema: {
			precise: "instant", utc: "922752000",
			presence: `{"state":"known","value":true,"source":"tmdb"}`,
			status:   `{"state":"known","value":"confirmed","source":"tmdb"}`,
			premiere: `{"state":"known","value":true,"source":"tmdb"}`,
			finale:   `{"state":"unobserved"}`,
		},
		metadata.ReleaseDigital: {
			precise: "date", date: "1999-09-21",
			presence: `{"state":"known","value":true,"source":"tmdb"}`,
			status:   `{"state":"conflict","value":"tentative","source":"tmdb"}`,
			premiere: `{"state":"unobserved"}`,
			finale:   `{"state":"known","source":"tmdb"}`,
		},
		metadata.ReleasePhysical: {
			precise:  "unknown",
			presence: `{"state":"unknown"}`,
			status:   `{"state":"unobserved"}`,
			premiere: `{"state":"unobserved"}`,
			finale:   `{"state":"unobserved"}`,
		},
	}
	for _, e := range stored {
		w := want[e.Type]
		utc := ""
		if e.UTC != nil {
			utc = strconv.FormatInt(*e.UTC, 10)
		}
		if e.Precision != w.precise || e.Date != w.date || utc != w.utc || e.Status != w.status ||
			e.Presence != w.presence || e.Premiere != w.premiere || e.Finale != w.finale || e.Revision != 1 {
			t.Fatalf("release %s = %+v, want precision %q utc %q presence %q status %q premiere %q finale %q",
				e.Type, e, w.precise, w.utc, w.presence, w.status, w.premiere, w.finale)
		}
	}
	// A changed digital classification advances only that row.
	before := map[metadata.ReleaseType]int64{}
	for _, e := range stored {
		before[e.Type] = e.Revision
	}
	obs.ReleaseClassifications[1].Status = knownText("confirmed")
	obs.AcceptedAt = 102
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		return metadata.ApplyMovieObservation(t.Context(), tx, obs)
	}); err != nil {
		t.Fatal(err)
	}
	for _, e := range read() {
		if e.Type == metadata.ReleaseDigital {
			if e.Revision != before[e.Type]+1 || e.Status != `{"state":"known","value":"confirmed","source":"tmdb"}` {
				t.Fatalf("changed digital = %+v", e)
			}
		} else if e.Revision != before[e.Type] {
			t.Fatalf("unchanged %s revision = %d, want %d", e.Type, e.Revision, before[e.Type])
		}
	}
	// A reopened store keeps every channel's precision and facts, not only the
	// unknown-precision row.
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = store.Open(t.Context(), path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	reopened := read()
	if len(reopened) != 3 {
		t.Fatalf("releases after reopen = %+v, want three channels", reopened)
	}
	for _, e := range reopened {
		w := want[e.Type]
		if e.Type == metadata.ReleaseDigital {
			w.status = `{"state":"known","value":"confirmed","source":"tmdb"}`
		}
		utc := ""
		if e.UTC != nil {
			utc = strconv.FormatInt(*e.UTC, 10)
		}
		if e.Precision != w.precise || e.Date != w.date || utc != w.utc || e.Status != w.status ||
			e.Presence != w.presence || e.Premiere != w.premiere || e.Finale != w.finale {
			t.Fatalf("reopened release %s = %+v, want precision %q utc %q presence %q status %q premiere %q finale %q",
				e.Type, e, w.precise, w.utc, w.presence, w.status, w.premiere, w.finale)
		}
	}
	// The orphan release-event FK is closed: an observation id/title mismatch
	// cannot be written.
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `INSERT INTO metadata_movie_release_event
			(title_id, release_type, revision, precision, evidence_owner, source, source_id, input_sha256, observed_at,
			 source_observation_id, source_observation_revision, committed_at, presence_fact)
			VALUES (?, 'cinema', 99, 'unknown', 'metadata', 'tmdb', '603', ?, 1, 999, 1, 1, '{"state":"unknown"}')`,
			detail.ID, strings.Repeat("b", 64))
		return err
	}); err == nil {
		t.Fatal("a release event without its observation was accepted")
	}
}

// TestMovieSQLClosure executes the hand-written movie SQL closure against the
// real migrated store: insert, detail read, filtered count, page and keyset seek.
func TestMovieSQLClosure(t *testing.T) {
	l, db := testLibrary(t)
	lib := seedLibrary(t, l)
	var ids []int64
	for i := 1; i <= 3; i++ {
		f := facts()
		f.TMDBID = int64(600 + i)
		f.Title = "Closure " + strconv.Itoa(i)
		detail, err := l.AddMovie(t.Context(), AddMovieRequest{LibraryID: lib, Profile: "HD-1080p", Monitored: true, Facts: f})
		if err != nil {
			t.Fatalf("add closure movie %d: %v", i, err)
		}
		ids = append(ids, detail.ID)
	}
	detail, err := l.MovieDetail(t.Context(), ids[1])
	if err != nil {
		t.Fatalf("read closure movie: %v", err)
	}
	if detail.ID != ids[1] || detail.Name != "Closure 2" || detail.MetadataState != "known" || detail.SlotID == 0 {
		t.Fatalf("detail = %+v", detail.MovieSummary)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `INSERT INTO file (slot_id, root_key, relative_path, size_bytes, quality)
			VALUES (?, 'movies', 'Closure 2/Closure 2.mkv', 2048, 'bluray-1080p')`, detail.SlotID)
		return err
	}); err != nil {
		t.Fatalf("insert closure file: %v", err)
	}
	if _, err := l.TagMovie(t.Context(), ids[1], "closure"); err != nil {
		t.Fatalf("tag closure movie: %v", err)
	}
	detail, err = l.MovieDetail(t.Context(), ids[1])
	if err != nil || len(detail.Files) != 1 || len(detail.Tags) != 1 || len(detail.History) != 1 {
		t.Fatalf("detail closure = %+v, %v", detail, err)
	}
	page, total, more, err := l.ListMovies(t.Context(), MovieQuery{LibraryID: lib, Limit: 2})
	if err != nil || total != 3 || len(page) != 2 || !more || page[0].ID != ids[0] || page[1].ID != ids[1] {
		t.Fatalf("first page = %+v total=%d more=%v err=%v", page, total, more, err)
	}
	page, total, more, err = l.ListMovies(t.Context(), MovieQuery{LibraryID: lib, Limit: 2, After: ids[1]})
	if err != nil || total != 3 || len(page) != 1 || more || page[0].ID != ids[2] {
		t.Fatalf("seek page = %+v total=%d more=%v err=%v", page, total, more, err)
	}
}

// TestMoviePolicyActions proves Movie and M05 version writers share one slot
// policy revision: a patch through either path is visible through the
// other, stale CAS refuses in both directions, the movie_policy mirror
// follows, and ordinary unmonitor refuses as retirement_required.
func TestMoviePolicyActions(t *testing.T) {
	ctx := t.Context()
	l, db := testLibrary(t)
	lib := seedLibrary(t, l)
	detail, err := l.AddMovie(ctx, AddMovieRequest{LibraryID: lib, Profile: "HD-1080p", Monitored: true, Facts: facts()})
	if err != nil {
		t.Fatal(err)
	}
	titleID := detail.ID
	slotID := detail.SlotID
	if slotID == 0 {
		t.Fatal("primary slot id = 0")
	}

	patched, status, err := l.PatchMovie(ctx, titleID, MoviePatch{
		RequestID: versionReq(40), ExpectedRevision: 1, ProfileName: new("any"),
	})
	if err != nil {
		t.Fatalf("PatchMovie: %v", err)
	}
	if status != "created" || patched.Policy.Revision != 2 || patched.Policy.ProfileName != "any" || patched.Policy.SlotID != slotID {
		t.Fatalf("PatchMovie = %+v %q", patched.Policy, status)
	}
	cur, err := l.ReadVersion(ctx, slotID)
	if err != nil || cur.Policy.ProfileName != "any" || cur.Policy.Revision != 2 {
		t.Fatalf("ReadVersion after PatchMovie = %+v %v", cur.Policy, err)
	}
	var mp MoviePolicy
	if err := db.Read(ctx, func(tx *sql.Tx) error { var e error; mp, e = ReadMoviePolicy(ctx, tx, titleID); return e }); err != nil {
		t.Fatal(err)
	}
	if mp.Profile != "any" || !mp.Monitored {
		t.Fatalf("movie_policy mirror = %+v, want profile any monitored", mp)
	}

	if _, _, err := l.PatchVersion(ctx, slotID, VersionPatch{
		RequestID: versionReq(41), ExpectedRevision: 1, Label: new("Stale"),
	}); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("stale version patch err = %v, want ErrRevisionConflict", err)
	}
	if _, _, err := l.PatchVersion(ctx, slotID, VersionPatch{
		RequestID: versionReq(42), ExpectedRevision: 2, Label: new("ver label"),
	}); err != nil {
		t.Fatalf("PatchVersion current: %v", err)
	}
	if _, _, err := l.PatchMovie(ctx, titleID, MoviePatch{
		RequestID: versionReq(43), ExpectedRevision: 2, Label: new("Stale movie"),
	}); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("stale movie patch err = %v, want ErrRevisionConflict", err)
	}

	if _, _, err := l.PatchMovie(ctx, titleID, MoviePatch{
		RequestID: versionReq(44), ExpectedRevision: 3, Monitored: new(false),
	}); !errors.Is(err, ErrRetirementRequired) {
		t.Fatalf("movie unmonitor err = %v, want ErrRetirementRequired", err)
	}
	cur, err = l.ReadVersion(ctx, slotID)
	if err != nil || cur.Policy.Revision != 3 || !cur.Policy.Monitored || cur.Policy.Label != "ver label" {
		t.Fatalf("after refusals = %+v %v, want revision 3 monitored ver label", cur.Policy, err)
	}

	replay, status, err := l.PatchMovie(ctx, titleID, MoviePatch{
		RequestID: versionReq(40), ExpectedRevision: 1, ProfileName: new("any"),
	})
	if err != nil {
		t.Fatalf("PatchMovie replay: %v", err)
	}
	if status != "replayed" || replay.Policy.Revision != 2 {
		t.Fatalf("replay = %+v %q, want revision 2 replayed", replay.Policy, status)
	}
}
