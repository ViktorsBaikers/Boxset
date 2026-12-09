package queue

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
)

func validPlacement() Placement {
	operation := int64(1)
	return Placement{OperationID: &operation, EvidenceSHA256: strings.Repeat("a", 64), CheckState: "verified"}
}

func TestSelectedCompletion(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	// A real fileplace operation row is the placement reference.
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO fileplace_file_operation
			(id, revision, work_kind, state, authority_id, source_root, source_path, destination_root, destination_path, created_at, updated_at)
			VALUES (1, 1, 'import', 'committed', 1, 'media', 'in/one.mkv', 'media', 'Movies/Dune (2021)/one.mkv', 1, 1)`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO download_item
			(client_id, selected_work_id, item_id, protocol, name, size_bytes, state, reason, revision, created_at, updated_at)
			VALUES ('cinema', 1, 'item-1', 'torrent', 'Dune 2021 1080p', 100, 'import_pending', 'completed', 1, 100, 100)`); err != nil {
			return err
		}
		return EnsureOutcomes(ctx, tx, 1, 100)
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := AdvanceOutcome(ctx, tx, 1, 1, OutcomeImporting, "", Placement{}, 110); err != nil {
			return err
		}
		_, err := AdvanceOutcome(ctx, tx, 1, 1, OutcomeImported, "imported", validPlacement(), 120)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		a, err := GetOutcome(ctx, tx, 1, 1)
		if err != nil {
			return err
		}
		b, err := GetOutcome(ctx, tx, 1, 2)
		if err != nil {
			return err
		}
		if a.State != OutcomeImported || b.State != OutcomePending {
			t.Fatalf("A=%q B=%q, want imported/pending", a.State, b.State)
		}
		var itemState string
		var started sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT state, import_started_at FROM download_item WHERE selected_work_id = 1`).
			Scan(&itemState, &started); err != nil {
			return err
		}
		if itemState != ItemImporting || !started.Valid || started.Int64 != 110 {
			t.Fatalf("item = %q started=%+v; one imported member must not complete the work", itemState, started)
		}
		complete, err := CompleteSelectedWork(ctx, tx, 1, 130)
		if err != nil {
			return err
		}
		if complete {
			t.Fatal("work completed with a pending member")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// B is truthfully skipped; only then does the exact all-member completion
	// mark the work and the item imported.
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := AdvanceOutcome(ctx, tx, 1, 2, OutcomeIgnored, "non_media", Placement{}, 140); err != nil {
			return err
		}
		complete, err := CompleteSelectedWork(ctx, tx, 1, 150)
		if err != nil {
			return err
		}
		if !complete {
			t.Fatal("all members final did not complete the work")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		var workState, itemState string
		if err := tx.QueryRowContext(ctx, `SELECT state FROM selected_work WHERE id = 1`).Scan(&workState); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT state FROM download_item WHERE selected_work_id = 1`).Scan(&itemState); err != nil {
			return err
		}
		if workState != "completed" || itemState != ItemImported {
			t.Fatalf("work=%q item=%q, want completed/imported", workState, itemState)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSelectedCarry(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO fileplace_file_operation
			(id, revision, work_kind, state, authority_id, source_root, source_path, destination_root, destination_path, created_at, updated_at)
			VALUES (1, 1, 'import', 'committed', 1, 'media', 'in/one.mkv', 'media', 'Movies/Dune (2021)/one.mkv', 1, 1)`); err != nil {
			return err
		}
		if err := EnsureOutcomes(ctx, tx, 1, 100); err != nil {
			return err
		}
		if _, err := AdvanceOutcome(ctx, tx, 1, 1, OutcomeImporting, "", Placement{}, 110); err != nil {
			return err
		}
		_, err := AdvanceOutcome(ctx, tx, 1, 1, OutcomeImported, "imported", validPlacement(), 120)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// A later scope read and a repeated ensure append nothing and never mutate
	// the pending B key.
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		return EnsureOutcomes(ctx, tx, 1, 200)
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		b, err := GetOutcome(ctx, tx, 1, 2)
		if err != nil {
			return err
		}
		if b.State != OutcomePending || b.Ordinal != 2 || b.SelectedWorkID != 1 {
			t.Fatalf("carried B = %+v", b)
		}
		// The immutable key columns refuse a rewrite even through raw SQL.
		if _, err := tx.ExecContext(ctx, `UPDATE download_outcome SET imported_identity = 'other' WHERE selected_work_id = 1 AND slot_id = 2`); err == nil {
			t.Fatal("an immutable outcome key was rewritten")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestCorrectionOutcomes(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO fileplace_file_operation
			(id, revision, work_kind, state, authority_id, source_root, source_path, destination_root, destination_path, created_at, updated_at)
			VALUES (1, 1, 'import', 'committed', 1, 'media', 'in/one.mkv', 'media', 'Movies/Dune (2021)/one.mkv', 1, 1)`); err != nil {
			return err
		}
		if err := EnsureOutcomes(ctx, tx, 1, 100); err != nil {
			return err
		}
		// Imported without a verified placement is refused.
		if _, err := AdvanceOutcome(ctx, tx, 1, 1, OutcomeImporting, "", Placement{}, 110); err != nil {
			return err
		}
		if _, err := AdvanceOutcome(ctx, tx, 1, 1, OutcomeImported, "", Placement{CheckState: "pending"}, 120); !errors.Is(err, ErrOutcomeInvalid) {
			t.Fatalf("imported without evidence = %v, want invalid", err)
		}
		// A final member never transitions again.
		if _, err := AdvanceOutcome(ctx, tx, 1, 1, OutcomeImported, "imported", validPlacement(), 130); err != nil {
			return err
		}
		if _, err := AdvanceOutcome(ctx, tx, 1, 1, OutcomeFailed, "late", Placement{}, 140); !errors.Is(err, ErrOutcomeInvalid) {
			t.Fatalf("final member transition = %v, want invalid", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestCompletionScope proves completion counts the retained keys EnsureOutcomes
// created: a member removed after admission does not block it, and a member
// admitted late adds a pending key that does.
func TestCompletionScope(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO fileplace_file_operation
			(id, revision, work_kind, state, authority_id, source_root, source_path, destination_root, destination_path, created_at, updated_at)
			VALUES (1, 1, 'import', 'committed', 1, 'media', 'in/one.mkv', 'media', 'Movies/Dune (2021)/one.mkv', 1, 1)`); err != nil {
			return err
		}
		if err := EnsureOutcomes(ctx, tx, 1, 100); err != nil {
			return err
		}
		if _, err := AdvanceOutcome(ctx, tx, 1, 1, OutcomeImporting, "", Placement{}, 110); err != nil {
			return err
		}
		if _, err := AdvanceOutcome(ctx, tx, 1, 1, OutcomeImported, "imported", validPlacement(), 120); err != nil {
			return err
		}
		// The second member is removed from the selected scope after its pending
		// key was frozen; the retained key is truthfully skipped.
		if _, err := tx.ExecContext(ctx, `UPDATE selected_member SET state = 'removed' WHERE selected_work_id = 1 AND slot_id = 2`); err != nil {
			return err
		}
		if _, err := AdvanceOutcome(ctx, tx, 1, 2, OutcomeIgnored, "client_removed", Placement{}, 130); err != nil {
			return err
		}
		complete, err := CompleteSelectedWork(ctx, tx, 1, 140)
		if err != nil {
			return err
		}
		if !complete {
			t.Fatal("a removed member's retained final key blocked completion")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// A late admission gets its pending key at the completion attempt and blocks
	// it until the member is resolved.
	late := newQueueFixture(t)
	if err := late.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			VALUES (3, 1, 'late', 'Dune', 'any', 0, 'local', 1, 'en', 'en', 'missing', NULL)`); err != nil {
			return err
		}
		if err := EnsureOutcomes(ctx, tx, 1, 100); err != nil {
			return err
		}
		if _, err := AdvanceOutcome(ctx, tx, 1, 1, OutcomeIgnored, "skipped", Placement{}, 110); err != nil {
			return err
		}
		if _, err := AdvanceOutcome(ctx, tx, 1, 2, OutcomeIgnored, "skipped", Placement{}, 110); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (1, 3, 3, 'admitted')`); err != nil {
			return err
		}
		complete, err := CompleteSelectedWork(ctx, tx, 1, 120)
		if err != nil {
			return err
		}
		if complete {
			t.Fatal("a late admitted member did not block completion")
		}
		lateOutcome, err := GetOutcome(ctx, tx, 1, 3)
		if err != nil {
			return err
		}
		if lateOutcome.State != OutcomePending {
			t.Fatalf("late member outcome = %q, want pending", lateOutcome.State)
		}
		if _, err := AdvanceOutcome(ctx, tx, 1, 3, OutcomeIgnored, "skipped", Placement{}, 130); err != nil {
			return err
		}
		complete, err = CompleteSelectedWork(ctx, tx, 1, 140)
		if err != nil {
			return err
		}
		if !complete {
			t.Fatal("a resolved late member kept blocking completion")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestCompletionRefusesTerminalWork proves the completion CAS alone may mark the
// item imported: a work already removed or failed is left alone.
func TestCompletionRefusesTerminalWork(t *testing.T) {
	for _, state := range []string{"removed", "failed"} {
		t.Run(state, func(t *testing.T) {
			f := newQueueFixture(t)
			ctx := t.Context()
			if err := f.db.Write(ctx, func(tx *sql.Tx) error {
				if err := EnsureOutcomes(ctx, tx, 1, 100); err != nil {
					return err
				}
				if _, err := AdvanceOutcome(ctx, tx, 1, 1, OutcomeIgnored, "skipped", Placement{}, 110); err != nil {
					return err
				}
				if _, err := AdvanceOutcome(ctx, tx, 1, 2, OutcomeIgnored, "skipped", Placement{}, 110); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `UPDATE selected_work SET state = ? WHERE id = 1`, state); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO download_item
					(client_id, selected_work_id, item_id, protocol, name, size_bytes, state, reason, revision, created_at, updated_at)
					VALUES ('cinema', 1, 'item-1', 'torrent', 'Dune', 10, 'import_pending', 'completed', 1, 1, 1)`); err != nil {
					return err
				}
				complete, err := CompleteSelectedWork(ctx, tx, 1, 120)
				if err != nil {
					return err
				}
				if complete {
					t.Fatalf("a %s work reported completion", state)
				}
				var itemState string
				if err := tx.QueryRowContext(ctx, `SELECT state FROM download_item WHERE selected_work_id = 1`).Scan(&itemState); err != nil {
					return err
				}
				if itemState != "import_pending" {
					t.Fatalf("item state = %q, want import_pending", itemState)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCorrectionSchema(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		if err := EnsureOutcomes(ctx, tx, 1, 100); err != nil {
			return err
		}
		// A native-negative column check: an outcome that names no member is
		// refused by the composite foreign key.
		if _, err := tx.ExecContext(ctx, `INSERT INTO download_outcome
			(selected_work_id, slot_id, ordinal, state, revision, created_at, updated_at)
			VALUES (1, 99, 3, 'pending', 1, 1, 1)`); err == nil {
			t.Fatal("an outcome for an absent member was accepted")
		}
		var columns int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('download_outcome') WHERE name IN
			('observation_id','admission_id','intent_id','submission_id','execution_id','imported_identity',
			 'imported_material','source_profile_binding','source_header','release_key','evidence_sha256',
			 'binding_sha256','operation_id','publication_receipt_id','bin_entry_id')`).Scan(&columns); err != nil {
			return err
		}
		if columns != 15 {
			t.Fatalf("outcome key columns = %d, want 15", columns)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
