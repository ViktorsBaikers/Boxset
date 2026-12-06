package decision

import (
	"database/sql"
	"path/filepath"
	"testing"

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
