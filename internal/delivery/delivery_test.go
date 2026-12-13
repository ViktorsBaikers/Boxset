package delivery

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

func TestAcceptLogicalOneIntentTwoHandoffs(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(t.Context(), filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	setup := auth.NewSetup(db, auth.NewHasher(), dir)
	if _, err := setup.Arm(t.Context(), "synthetic-delivery-setup"); err != nil {
		t.Fatal(err)
	}
	admin, err := setup.Create(t.Context(), auth.Verifier("synthetic-delivery-setup"), "owner", "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	second, err := auth.CreateUser(t.Context(), db, auth.NewHasher(), "owner-two", "second-admin-pass", auth.RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	err = db.Write(t.Context(), func(tx *sql.Tx) error {
		var opID, reqID int64
		digest := string(bytes64(1))
		if _, err := tx.Exec(`INSERT INTO household_operation (id, revision, installation_ref, subject_kind, subject_user_id, operation_code, resource_namespace, resource_id, request_id, payload_digest, state, created_at) VALUES (1,1,'inst','user',?, 'request_create','household_request',1,'r1',?, 'completed', ?)`, admin.ID, digest, now.Unix()); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO title (id, metadata_id, kind, name) VALUES (1,'tmdb:1','movie','T')`); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language) VALUES (1,1,'default','default','default',1,'local',0,'en','en')`); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO household_request (id, revision, title_id, slot_id, status, reason_code, scope_text, created_by, created_at, updated_at) VALUES (1,1,1,1,'requested','awaiting_admin_review','movie',?, ?, ?)`, admin.ID, now.Unix(), now.Unix()); err != nil {
			return err
		}
		opID, reqID = 1, 1
		ref, err := AcceptLogical(t.Context(), tx, reqID, opID, now)
		if err != nil {
			return err
		}
		if ref.Handoffs != 2 {
			t.Fatalf("handoffs = %d, want 2 (one per active admin)", ref.Handoffs)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = second
}

func bytes64(b byte) []byte {
	out := make([]byte, 64)
	for i := range out {
		out[i] = 'a'
	}
	return out
}
