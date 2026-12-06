package metadata

import (
	"database/sql"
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
