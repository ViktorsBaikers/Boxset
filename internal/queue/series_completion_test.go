// SPDX-License-Identifier: GPL-3.0

package queue

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
)

// TestSeriesImportMembershipAtomicity proves accepting a series selection
// retains every admitted member and its pending outcome atomically: a
// wrong-title acceptance rolls back wholly, the correct acceptance keeps
// the complete A+B set, and an exact replay invents no new member.
func TestSeriesImportMembershipAtomicity(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()

	counts := func() (members, outcomes int) {
		if err := f.db.Read(ctx, func(tx *sql.Tx) error {
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM series_import_member WHERE selected_work_id = 1`).Scan(&members); err != nil {
				return err
			}
			return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM download_outcome WHERE selected_work_id = 1`).Scan(&outcomes)
		}); err != nil {
			t.Fatal(err)
		}
		return members, outcomes
	}

	// Wrong title: the whole acceptance refuses and leaves nothing behind.
	err := f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := AcceptSeriesSelection(ctx, tx, 1, 999, 1000)
		return err
	})
	if !errors.Is(err, ErrSeriesSelectionInvalid) {
		t.Fatalf("wrong-title accept = %v, want ErrSeriesSelectionInvalid", err)
	}
	if m, o := counts(); m != 0 || o != 0 {
		t.Fatalf("after refusal members=%d outcomes=%d, want 0/0", m, o)
	}

	// Correct acceptance retains both members pending with outcomes.
	var accepted int
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		var err error
		accepted, err = AcceptSeriesSelection(ctx, tx, 1, 1, 1000)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if accepted != 2 {
		t.Fatalf("accepted = %d, want complete 2", accepted)
	}
	if m, o := counts(); m != 2 || o != 2 {
		t.Fatalf("after accept members=%d outcomes=%d, want 2/2", m, o)
	}
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT state FROM series_import_member ORDER BY ordinal`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var state string
			if err := rows.Scan(&state); err != nil {
				return err
			}
			if state != "pending" {
				t.Fatalf("member state = %q, want pending (no target invented)", state)
			}
		}
		outcomes, err := ListOutcomes(ctx, tx, 1)
		if err != nil {
			return err
		}
		if len(outcomes) != 2 || outcomes[0].State != OutcomePending || outcomes[1].State != OutcomePending {
			t.Fatalf("outcomes = %+v, want both pending", outcomes)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Exact replay converges on the retained set.
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		n, err := AcceptSeriesSelection(ctx, tx, 1, 1, 1001)
		if err != nil {
			return err
		}
		if n != 2 {
			t.Fatalf("replay = %d, want 2", n)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if m, o := counts(); m != 2 || o != 2 {
		t.Fatalf("after replay members=%d outcomes=%d, want 2/2", m, o)
	}

	// Attestation without an assigned target refuses.
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		return AttestSeriesOutcome(ctx, tx, 1, 1, 1, 101, 1001, nil, strings.Repeat("a", 64), 1002)
	}); !errors.Is(err, ErrSeriesSelectionInvalid) {
		t.Fatalf("unassigned attestation = %v, want refusal", err)
	}
}
