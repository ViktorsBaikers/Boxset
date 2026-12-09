package metadata

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// TestMovieReadFactsWithheldName proves a movie whose name is NULL but whose
// metadata_id is retained reads as an empty name with the canonical TMDB
// identity, never a scan error.
func TestMovieReadFactsWithheldName(t *testing.T) {
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var titleID int64
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(t.Context(), `INSERT INTO title (metadata_id, kind, name) VALUES ('tmdb:603', 'movie', NULL)`)
		if err != nil {
			return err
		}
		titleID, err = res.LastInsertId()
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var facts MovieFacts
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		var err error
		facts, err = ReadMovieFacts(t.Context(), tx, titleID)
		return err
	}); err != nil {
		t.Fatalf("ReadMovieFacts on withheld name: %v", err)
	}
	if facts.Title != "" || facts.TMDBID != 603 {
		t.Fatalf("withheld facts = %+v, want empty title and TMDB id 603", facts)
	}
}

// TestMovieReleaseDecode proves the three release channels decode from one
// bounded provider payload: cinema, digital and physical, each known with its
// UTC day, and an unobserved channel stays absent.
func TestMovieReleaseDecode(t *testing.T) {
	body := []byte(`{"results":[
		{"release_dates":[{"type":2,"release_date":"1999-03-31T00:00:00.000Z"}]},
		{"release_dates":[{"type":4,"release_date":"1999-09-21T00:00:00.000Z"}]},
		{"release_dates":[{"type":5,"release_date":"2000-01-11T00:00:00.000Z"}]}
	]}`)
	facts, err := DecodeReleaseDates(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(facts) != 3 {
		t.Fatalf("facts = %+v, want cinema, digital and physical", facts)
	}
	want := map[ReleaseType]string{
		ReleaseCinema:   "1999-03-31",
		ReleaseDigital:  "1999-09-21",
		ReleasePhysical: "2000-01-11",
	}
	for _, fact := range facts {
		if !fact.Known || fact.Date != want[fact.Type] || fact.Premiere == 0 {
			t.Fatalf("fact = %+v, want %q on %q", fact, want[fact.Type], fact.Type)
		}
	}
}

// TestMovieReleaseUnknown proves a malformed or absent provider date stays
// unknown instead of becoming a fabricated instant.
func TestMovieReleaseUnknown(t *testing.T) {
	for _, body := range []string{
		`{"results":[{"release_dates":[{"type":4,"release_date":""}]}]}`,
		`{"results":[{"release_dates":[{"type":4,"release_date":"soon"}]}]}`,
		`{"results":[]}`,
	} {
		facts, err := DecodeReleaseDates([]byte(body))
		if err != nil {
			t.Fatalf("%s: %v", body, err)
		}
		for _, fact := range facts {
			if fact.Known || fact.Date != "" || fact.Premiere != 0 {
				t.Fatalf("%s: unknown fact = %+v", body, fact)
			}
		}
	}
}

func TestMovieReleaseRejectsMalformedPayload(t *testing.T) {
	if _, err := DecodeReleaseDates([]byte(`{"results":`)); err == nil {
		t.Fatal("a truncated release payload decoded")
	}
}

// TestApplyMovieFactsRefusesTerminatedAndIndependent proves a repeat add obeys
// the same source-authority rule as a refresh: a terminated window never
// reopens, an independent observation never becomes source-owned, and an
// expired window is reacquired only through fresh provider facts.
func TestApplyMovieFactsRefusesTerminatedAndIndependent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "boxset.db")
	db, err := store.Open(t.Context(), path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var titleID int64
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(t.Context(), `INSERT INTO title (metadata_id, kind, name, poster_path, overview)
			VALUES ('tmdb:603', 'movie', 'The Matrix', '/old.jpg', 'Old.')`)
		if err != nil {
			return err
		}
		titleID, err = res.LastInsertId()
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(t.Context(), `INSERT INTO metadata_title_observation
			(revision, title_id, field, fact, source_context, eligibility, eligibility_revision,
			 acquired_at, expires_at, origin, admission_ref, configuration_revision)
			VALUES (1, ?, 'metadata_id', '{"state":"known","value":"tmdb:603","source":"tmdb"}',
			 '{"provider":"tmdb","endpoint":"movie","representation":"tmdb.movie.v1","configurationRevision":1}',
			 'terminated', 1, 1, 2, 'source', 'tmdb.movie', 1)`, titleID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	facts := MovieFacts{TMDBID: 603, Title: "The Matrix Reloaded", PosterPath: "/new.jpg", Overview: "New."}
	assertRefused := func(label string) {
		t.Helper()
		if err := db.Write(t.Context(), func(tx *sql.Tx) error {
			return ApplyMovieFacts(t.Context(), tx, titleID, facts)
		}); !errors.Is(err, ErrRightsUnavailable) {
			t.Fatalf("%s repeat add = %v, want rights_unavailable", label, err)
		}
		var name, poster, overview string
		if err := db.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(t.Context(), `SELECT name, poster_path, overview FROM title WHERE id = ?`, titleID).
				Scan(&name, &poster, &overview)
		}); err != nil {
			t.Fatal(err)
		}
		if name != "The Matrix" || poster != "/old.jpg" || overview != "Old." {
			t.Fatalf("%s repeat add overwrote the row: name=%q poster=%q overview=%q", label, name, poster, overview)
		}
	}
	assertRefused("terminated")
	var terminated string
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT eligibility FROM metadata_title_observation WHERE title_id = ?`, titleID).Scan(&terminated)
	}); err != nil {
		t.Fatal(err)
	}
	if terminated != "terminated" {
		t.Fatalf("repeat add changed eligibility to %q", terminated)
	}
	restarted, err := store.Open(t.Context(), path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restarted.Close() })
	var reopenedName, reopenedEligibility string
	if err := restarted.Read(t.Context(), func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(t.Context(), `SELECT name FROM title WHERE id = ?`, titleID).Scan(&reopenedName); err != nil {
			return err
		}
		return tx.QueryRowContext(t.Context(), `SELECT eligibility FROM metadata_title_observation WHERE title_id = ?`, titleID).Scan(&reopenedEligibility)
	}); err != nil {
		t.Fatal(err)
	}
	if reopenedName != "The Matrix" || reopenedEligibility != "terminated" {
		t.Fatalf("reopen state name=%q eligibility=%q", reopenedName, reopenedEligibility)
	}

	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE metadata_title_observation
			SET eligibility = 'current', origin = 'independent' WHERE title_id = ?`, titleID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	assertRefused("independent")

	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE metadata_title_observation
			SET eligibility = 'expired', origin = 'source' WHERE title_id = ?`, titleID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		return ApplyMovieFacts(t.Context(), tx, titleID, facts)
	}); err != nil {
		t.Fatalf("expired reacquisition = %v", err)
	}
	var eligibility string
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT eligibility FROM metadata_title_observation WHERE title_id = ?`, titleID).Scan(&eligibility)
	}); err != nil {
		t.Fatal(err)
	}
	if eligibility != "current" {
		t.Fatalf("reacquisition eligibility = %q", eligibility)
	}
}

func TestMetadataIDRoundTrip(t *testing.T) {
	if got := MetadataID(603); got != "tmdb:603" {
		t.Fatalf("MetadataID = %q", got)
	}
	if id, ok := ParseTMDBID("tmdb:603"); !ok || id != 603 {
		t.Fatalf("ParseTMDBID = %d, %v", id, ok)
	}
	for _, bad := range []string{"", "tmdb:", "imdb:603", "tmdb:0", "tmdb:x"} {
		if _, ok := ParseTMDBID(bad); ok {
			t.Fatalf("ParseTMDBID(%q) accepted", bad)
		}
	}
}
