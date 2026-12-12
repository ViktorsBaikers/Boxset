package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// opsTestDDL mirrors the conditional38(next-free) C03 ops_update/ops_request
// tables until that migration lands in this tree; the queries and their
// consumers are proven against the exact declared shape.
const opsTestDDL = `
CREATE TABLE ops_update (
  channel TEXT PRIMARY KEY CHECK (channel IN ('stable','edge')),
  revision INTEGER NOT NULL CHECK (revision >= 1),
  state TEXT NOT NULL CHECK (state IN ('unchecked','checking','current','available','stale','unavailable','error')),
  current_version TEXT NOT NULL CHECK (length(current_version) <= 64),
  available_version TEXT CHECK (available_version IS NULL OR length(available_version) <= 64),
  source TEXT NOT NULL CHECK (source IN ('github_releases','main_image')),
  checked_at INTEGER,
  source_revision TEXT CHECK (source_revision IS NULL OR length(source_revision) <= 128),
  reason_code TEXT,
  request_id TEXT
);
CREATE TABLE ops_request (
  installation_epoch INTEGER NOT NULL CHECK (installation_epoch > 0),
  principal_ref TEXT NOT NULL CHECK (length(principal_ref) BETWEEN 1 AND 128),
  operation TEXT NOT NULL CHECK (operation IN ('backup_create','task_run','update_check','recovery_scope')),
  request_id TEXT NOT NULL CHECK (length(request_id) = 32),
  payload_sha256 TEXT NOT NULL CHECK (length(payload_sha256) = 64),
  state TEXT NOT NULL CHECK (state IN ('accepted','completed','review','retired')),
  job_id INTEGER REFERENCES job(id) ON DELETE SET NULL,
  resource_id INTEGER CHECK (resource_id IS NULL OR resource_id > 0),
  created_at INTEGER NOT NULL,
  revision INTEGER NOT NULL CHECK (revision >= 1),
  UNIQUE (installation_epoch, principal_ref, operation, request_id)
);`

func opsSeed(t *testing.T, db *DB) {
	t.Helper()
	err := db.Write(context.Background(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(opsTestDDL); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO ops_update (channel, revision, state, current_version, source)
			VALUES ('stable', 1, 'unchecked', '1.2.3', 'github_releases'),
			       ('edge', 1, 'unchecked', '1.2.3', 'main_image')`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestOpsSchema(t *testing.T) {
	t.Run("apply_reopen", func(t *testing.T) {
		path := newPath(t)
		db := openStore(t, path, Options{})
		opsSeed(t, db)
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		reopened := openStore(t, path, Options{})
		err := reopened.Read(context.Background(), func(tx *sql.Tx) error {
			row, err := storedb.New(tx).GetOpsUpdate(context.Background(), "stable")
			if err != nil {
				return err
			}
			if row.Channel != "stable" || row.Revision != 1 || row.CurrentVersion != "1.2.3" {
				t.Fatalf("row = %+v", row)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	t.Run("constraints", func(t *testing.T) {
		db := openStore(t, newPath(t), Options{})
		opsSeed(t, db)
		err := db.Write(context.Background(), func(tx *sql.Tx) error {
			_, err := tx.Exec(`INSERT INTO ops_update (channel, revision, state, current_version, source)
				VALUES ('beta', 1, 'current', '1', 'github_releases')`)
			return err
		})
		if err == nil {
			t.Fatal("unknown channel accepted")
		}
		err = db.Write(context.Background(), func(tx *sql.Tx) error {
			_, err := tx.Exec(`INSERT INTO ops_update (channel, revision, state, current_version, source)
				VALUES ('stable', 1, 'current', '1', 'github_releases')`)
			return err
		})
		if err == nil {
			t.Fatal("duplicate channel accepted")
		}
	})

	t.Run("query_consumers", func(t *testing.T) {
		db := openStore(t, newPath(t), Options{})
		opsSeed(t, db)
		ctx := context.Background()
		err := db.Write(ctx, func(tx *sql.Tx) error {
			q := storedb.New(tx)
			reqID := "0123456789abcdef0123456789abcdef"
			if err := q.InsertOpsRequest(ctx, storedb.InsertOpsRequestParams{
				InstallationEpoch: 1, PrincipalRef: "principal-a", Operation: "update_check",
				RequestID: reqID, PayloadSha256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
				CreatedAt: 100,
			}); err != nil {
				return err
			}
			n, err := q.CASOpsUpdate(ctx, storedb.CasOpsUpdateParams{
				State: "checking", Channel: "stable", Revision: 1, OldState: "unchecked",
				RequestID: sql.NullString{String: reqID, Valid: true},
			})
			if err != nil || n != 1 {
				return errors.New("checking CAS failed")
			}
			// A late result against the pre-check revision must lose.
			n, err = q.CASOpsUpdate(ctx, storedb.CasOpsUpdateParams{
				State: "current", Channel: "stable", Revision: 1, OldState: "checking",
			})
			if err != nil || n != 0 {
				return errors.New("stale CAS won")
			}
			n, err = q.CASOpsUpdate(ctx, storedb.CasOpsUpdateParams{
				State: "current", Channel: "stable", Revision: 2, OldState: "checking",
				CheckedAt:      sql.NullInt64{Int64: 200, Valid: true},
				SourceRevision: sql.NullString{String: "v1.2.3", Valid: true},
			})
			if err != nil || n != 1 {
				return errors.New("result CAS failed")
			}
			n, err = q.CompleteOpsRequest(ctx, storedb.CompleteOpsRequestParams{
				InstallationEpoch: 1, PrincipalRef: "principal-a", Operation: "update_check", RequestID: reqID,
			})
			if err != nil || n != 1 {
				return errors.New("complete failed")
			}
			found, err := q.FindOpsRequest(ctx, storedb.FindOpsRequestParams{
				InstallationEpoch: 1, PrincipalRef: "principal-a", Operation: "update_check", RequestID: reqID,
			})
			if err != nil || found.State != "completed" {
				return errors.New("completed request not found")
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	t.Run("request_tuple_pin", func(t *testing.T) {
		db := openStore(t, newPath(t), Options{})
		opsSeed(t, db)
		ctx := context.Background()
		reqID := "0123456789abcdef0123456789abcdef"
		insert := func(tx *sql.Tx) error {
			return storedb.New(tx).InsertOpsRequest(ctx, storedb.InsertOpsRequestParams{
				InstallationEpoch: 1, PrincipalRef: "principal-a", Operation: "update_check",
				RequestID: reqID, PayloadSha256: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
				CreatedAt: 100,
			})
		}
		if err := db.Write(ctx, insert); err != nil {
			t.Fatal(err)
		}
		// The composite tuple is the identity: the same request id under a
		// different principal is a different claim; the same tuple twice
		// is a uniqueness refusal, never a second accepted claim.
		if err := db.Write(ctx, insert); err == nil {
			t.Fatal("duplicate request tuple accepted")
		}
		err := db.Write(ctx, func(tx *sql.Tx) error {
			q := storedb.New(tx)
			n, err := q.CompleteOpsRequest(ctx, storedb.CompleteOpsRequestParams{
				InstallationEpoch: 1, PrincipalRef: "principal-a", Operation: "update_check", RequestID: reqID,
			})
			if err != nil || n != 1 {
				return errors.New("complete failed")
			}
			n, err = q.RetireOpsRequest(ctx, storedb.RetireOpsRequestParams{
				InstallationEpoch: 1, PrincipalRef: "principal-a", Operation: "update_check", RequestID: reqID,
			})
			if err != nil || n != 1 {
				return errors.New("retire failed")
			}
			found, err := q.FindOpsRequest(ctx, storedb.FindOpsRequestParams{
				InstallationEpoch: 1, PrincipalRef: "principal-a", Operation: "update_check", RequestID: reqID,
			})
			if err != nil || found.State != "retired" {
				return errors.New("retired tombstone lost")
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})
}
