// SPDX-License-Identifier: GPL-3.0

package library

import (
	"database/sql"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// TestSeriesImportMigration proves the complete five-table series import
// schema (plus the naming wait_for_title flag) is applied by the public
// Store.Open before any dependent query runs, with FKs rejecting a member
// that no accepted selected work owns.
func TestSeriesImportMigration(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "store.db")
	db, err := store.Open(ctx, path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}

	wantTables := []string{
		"series_import_member", "series_member_outcome_attestation",
		"series_member_target", "series_selection_carry", "series_skip_member",
	}
	wantIndexes := []string{
		"series_import_member_operation", "series_member_outcome_attestation_outcome",
		"series_member_target_episode_slot", "series_selection_carry_to_member",
		"series_skip_member_receipt",
	}
	var waitForTitle int
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT wait_for_title FROM file_naming_config WHERE id = 1`).Scan(&waitForTitle); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if waitForTitle != 0 {
		t.Fatalf("wait_for_title = %d, want seeded 0", waitForTitle)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	names := schemaNames(t, path)
	for _, table := range wantTables {
		if !slices.Contains(names, "table "+table) {
			t.Fatalf("table %s missing after open: %v", table, names)
		}
	}
	indexes := rawStrings(t, path, `SELECT name FROM sqlite_schema WHERE type = 'index' AND name IN ('series_import_member_operation','series_member_outcome_attestation_outcome','series_member_target_episode_slot','series_selection_carry_to_member','series_skip_member_receipt') ORDER BY name`)
	// Exact index inventory (any extra series_* index fails the check).
	if !slices.Equal(indexes, wantIndexes) {
		t.Fatalf("series indexes = %v, want %v", indexes, wantIndexes)
	}
	if fk := rawStrings(t, path, `SELECT 'violation' FROM pragma_foreign_key_check LIMIT 1`); len(fk) != 0 {
		t.Fatalf("fresh store has FK violations: %v", fk)
	}

	// A member row naming no accepted selected work is refused by the FK.
	db, err = store.Open(ctx, path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	err = db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO series_import_member (selected_work_id, slot_id, title_id, ordinal, state, reason, revision, created_at, updated_at)
			VALUES (999, 999, 999, 1, 'pending', '', 1, 1, 1)`)
		return err
	})
	if err == nil {
		t.Fatal("orphan series_import_member accepted, want FK refusal")
	}
}
