package library

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/store/db"
)

const m05Digest = "aaaa0000aaaa0000aaaa0000aaaa0000aaaa0000aaaa0000aaaa0000aaaa0000"

func TestM05Backfill(t *testing.T) {
	lib, sdb, slotID := m05World(t)
	if err := lib.RecordFile(t.Context(), FileRecord{SlotID: slotID, RootKey: "media", RelativePath: "Movies/Film/Film.mkv", SizeBytes: 3}); err != nil {
		t.Fatalf("RecordFile: %v", err)
	}
	processed, rejected, err := lib.BackfillVersions(t.Context())
	if err != nil {
		t.Fatalf("BackfillVersions: %v", err)
	}
	if processed != 1 || rejected != 0 {
		t.Fatalf("processed/rejected = %d/%d, want 1/0", processed, rejected)
	}
	var policies, destinations, phase string
	var lastSlot int64
	err = sdb.Read(t.Context(), func(tx *sql.Tx) error {
		q := db.New(tx)
		p, err := q.GetVersionPolicy(t.Context(), int64(slotID))
		if err != nil {
			return err
		}
		if p.WantedKind != "movie" || p.WantedExisting != 1 || p.WantedFuture != 0 || p.EditionState != "unknown" {
			t.Fatalf("policy = %+v, want movie unknown-edition existing-only", p)
		}
		d, err := q.GetVersionDestination(t.Context(), int64(slotID))
		if err != nil {
			return err
		}
		if d.RootID != "media" || d.TitleRelativeFolder != "Movies/Film" || d.State != "review" {
			t.Fatalf("destination = %+v, want media Movies/Film in review", d)
		}
		bf, err := q.GetVersionBackfill(t.Context())
		if err != nil {
			return err
		}
		phase = bf.Phase
		lastSlot = bf.LastSlotID
		policies, destinations = "ok", "ok"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if policies != "ok" || destinations != "ok" || phase != "complete" || lastSlot != int64(slotID) {
		t.Fatalf("phase=%q lastSlot=%d policies=%q destinations=%q", phase, lastSlot, policies, destinations)
	}

	// Rerun is a no-op: no duplicate policy rows, cursor stays complete.
	processed, rejected, err = lib.BackfillVersions(t.Context())
	if err != nil {
		t.Fatalf("BackfillVersions rerun: %v", err)
	}
	if processed != 0 || rejected != 0 {
		t.Fatalf("rerun processed/rejected = %d/%d, want 0/0", processed, rejected)
	}
	count := 0
	if err := sdb.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM version_policy`).Scan(&count)
	}); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("version_policy rows = %d, want 1", count)
	}

}

// TestM05Schema exercises the applied 00030 schema through the generated
// queries: ordinal identity 0/1 and the inactive 999999 boundary are
// accepted unchanged, while -1 and 1000000 refuse atomically.
func TestM05Schema(t *testing.T) {
	lib, sdb, slotID := m05World(t)
	type slotRef struct{ slotID, titleID int64 }
	slots := []slotRef{}
	var libraryID int64
	if err := sdb.Read(t.Context(), func(tx *sql.Tx) error {
		var tid int64
		if err := tx.QueryRowContext(t.Context(), `SELECT title_id FROM slot WHERE id=?`, slotID).Scan(&tid); err != nil {
			return err
		}
		if err := tx.QueryRowContext(t.Context(), `SELECT library_id FROM library_title WHERE title_id=?`, tid).Scan(&libraryID); err != nil {
			return err
		}
		slots = append(slots, slotRef{int64(slotID), tid})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, meta := range []string{"tmdb:2", "tmdb:3"} {
		res, err := lib.AddMembership(t.Context(), MembershipRequest{LibraryID: LibraryID(libraryID), MetadataID: meta, Kind: "movie", Name: meta})
		if err != nil {
			t.Fatalf("AddMembership %s: %v", meta, err)
		}
		slots = append(slots, slotRef{int64(res.SlotIDs[0]), int64(res.TitleID)})
	}
	titleID := slots[0].titleID
	if _, _, err := lib.BackfillVersions(t.Context()); err != nil {
		t.Fatalf("BackfillVersions: %v", err)
	}

	write := func(fn func(tx *sql.Tx, q *db.Queries) error) error {
		return sdb.Write(t.Context(), func(tx *sql.Tx) error { return fn(tx, db.New(tx)) })
	}
	acceptedParams := func(ordinal, targetID int64, ref slotRef) db.InsertVersionAcceptedPolicyParams {
		return db.InsertVersionAcceptedPolicyParams{
			SelectionID: 1, SelectionRevision: 1, Ordinal: ordinal, TargetID: targetID,
			SlotID: ref.slotID, TitleID: ref.titleID, PolicyRevision: 1, OwnershipRevision: 1,
			RootRevision: 1, EvidenceRevision: 1, NeedsRevision: 1, KeepsRevision: 1,
			PayloadDigest: m05Digest, Consequence: "existing",
		}
	}
	ordinals := []int64{0, 1, 999999}

	err := write(func(tx *sql.Tx, q *db.Queries) error {
		if err := q.InsertLibrarySelection(t.Context(), db.InsertLibrarySelectionParams{ID: 1, Revision: 1, Mode: "versions", State: "inactive"}); err != nil {
			return err
		}
		if _, err := tx.ExecContext(t.Context(),
			`INSERT INTO library_target_set (id, revision, count, encoded_bytes, sha256, state) VALUES (1, 1, 3, 10, ?, 'inactive')`, m05Digest); err != nil {
			return err
		}
		for i, ordinal := range ordinals {
			ref := slots[i]
			targetID := int64(i + 1)
			if _, err := tx.ExecContext(t.Context(),
				`INSERT INTO library_target (id, target_set_id, target_set_revision, ordinal, title_id, slot_id) VALUES (?, 1, 1, ?, ?, ?)`,
				targetID, ordinal, ref.titleID, ref.slotID); err != nil {
				return err
			}
			if err := q.InsertLibrarySelectionItem(t.Context(), db.InsertLibrarySelectionItemParams{
				SelectionID: 1, SelectionRevision: 1, Ordinal: ordinal, TitleID: ref.titleID, SlotID: ref.slotID,
			}); err != nil {
				return err
			}
			if err := q.InsertLibrarySelectionItemTarget(t.Context(), db.InsertLibrarySelectionItemTargetParams{
				SelectionID: 1, SelectionRevision: 1, Ordinal: ordinal, TargetID: targetID,
			}); err != nil {
				return err
			}
			if _, err := q.InsertVersionAcceptedPolicy(t.Context(), acceptedParams(ordinal, targetID, ref)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("ordinal 0/1/999999 insert: %v", err)
	}
	for i, ordinal := range ordinals {
		var got db.VersionAcceptedPolicy
		err := sdb.Read(t.Context(), func(tx *sql.Tx) error {
			var err error
			got, err = db.New(tx).GetVersionAcceptedPolicy(t.Context(), db.GetVersionAcceptedPolicyParams{
				SelectionID: 1, SelectionRevision: 1, Ordinal: ordinal, TargetID: int64(i + 1),
			})
			return err
		})
		if err != nil {
			t.Fatalf("get ordinal %d: %v", ordinal, err)
		}
		if got.Ordinal != ordinal || got.SlotID != slots[i].slotID {
			t.Fatalf("accepted policy = %+v, want ordinal %d unchanged", got, ordinal)
		}
	}

	for _, ordinal := range []int64{-1, 1000000} {
		err := write(func(tx *sql.Tx, q *db.Queries) error {
			_, err := q.InsertVersionAcceptedPolicy(t.Context(), acceptedParams(ordinal, 1, slots[0]))
			return err
		})
		if err == nil {
			t.Fatalf("ordinal %d insert succeeded, want CHECK refusal", ordinal)
		}
		if !strings.Contains(err.Error(), "CHECK") && !strings.Contains(err.Error(), "constraint") {
			t.Fatalf("ordinal %d err = %v, want constraint refusal", ordinal, err)
		}
	}

	// STRICT shapes: a wrong-typed edition value on version_policy refuses.
	err = sdb.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE version_policy SET edition_state = x'00' WHERE slot_id = ?`, slotID)
		return err
	})
	if err == nil {
		t.Fatal("blob edition_state update succeeded, want STRICT refusal")
	}

	// Sealed retirement preview and scope are immutable.
	err = write(func(tx *sql.Tx, q *db.Queries) error {
		if _, err := q.InsertVersionRetirementPreview(t.Context(), db.InsertVersionRetirementPreviewParams{
			ID: 1, Revision: 1, SelectionID: 1, SelectionRevision: 1, OperationNamespace: "library.movie_action",
			OperationID: 1, SlotID: sql.NullInt64{Int64: int64(slotID), Valid: true}, ScopeKind: "entire_version",
			ScopeDigest: m05Digest, ConsequenceDigest: m05Digest, AcceptedWork: 0, RemainingWanted: 1,
			ExpiresAt: 4102444800, Sealed: 0,
		}); err != nil {
			return err
		}
		if _, err := q.InsertVersionRetirementScope(t.Context(), db.InsertVersionRetirementScopeParams{
			PreviewID: 1, PreviewRevision: 1, SelectionID: 1, SelectionRevision: 1, Ordinal: 0,
			ScopeKind: "entire_version", TitleID: titleID, SlotID: int64(slotID),
			Existing: sql.NullInt64{Int64: 1, Valid: true}, Future: sql.NullInt64{Int64: 0, Valid: true}, EntireVersion: 1,
		}); err != nil {
			return err
		}
		_, err := q.SealVersionRetirementPreview(t.Context(), db.SealVersionRetirementPreviewParams{ID: 1, Revision: 1})
		return err
	})
	if err != nil {
		t.Fatalf("seal preview: %v", err)
	}
	err = sdb.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `DELETE FROM version_retirement_scope WHERE preview_id = 1`)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "immutable") {
		t.Fatalf("sealed scope delete err = %v, want immutability refusal", err)
	}
}
