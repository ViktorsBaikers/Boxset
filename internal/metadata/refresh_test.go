package metadata

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// TestRefreshRefusesMissingIdentity proves refresh reads a NULL metadata_id as
// an absent TMDB identity and refuses without a scan error or a provider call.
func TestRefreshRefusesMissingIdentity(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(t.Context(), filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var titleID int64
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(t.Context(), `INSERT INTO title (metadata_id, kind, name) VALUES (NULL, 'movie', 'The Matrix')`)
		if err != nil {
			return err
		}
		titleID, err = res.LastInsertId()
		return err
	}); err != nil {
		t.Fatal(err)
	}
	c := NewClient(db, nil, secret.New(db, dir), Config{})
	if err := c.Refresh(t.Context(), titleID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("refresh of a NULL identity = %v, want ErrNotFound", err)
	}
}
