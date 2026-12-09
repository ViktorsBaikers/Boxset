package library

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
)

// TestMovieManagementRead proves the real policy and immutable AddedAt read
// behind the management projection.
func TestMovieManagementRead(t *testing.T) {
	l, _ := testLibrary(t)
	lib := seedLibrary(t, l)
	detail, err := l.AddMovie(t.Context(), AddMovieRequest{LibraryID: lib, Profile: "HD-1080p", Monitored: true, Facts: facts()})
	if err != nil {
		t.Fatal(err)
	}
	record, err := l.ReadMovieManagement(t.Context(), detail.ID, lib)
	if err != nil {
		t.Fatal(err)
	}
	if record.TitleID != detail.ID || record.LibraryID != lib || record.SlotID != detail.SlotID {
		t.Fatalf("management identity = %+v", record)
	}
	if record.AddedAt <= 0 {
		t.Fatalf("AddedAt = %d", record.AddedAt)
	}
	if record.Policy.Profile != "HD-1080p" || !record.Policy.Monitored || record.Policy.Revision <= 0 {
		t.Fatalf("policy = %+v", record.Policy)
	}
	// A repeat add keeps AddedAt; it is creation evidence, not a refresh field.
	before := record.AddedAt
	if _, err := l.AddMovie(t.Context(), AddMovieRequest{LibraryID: lib, Profile: "HD-1080p", Monitored: true, Facts: facts()}); err != nil {
		t.Fatal(err)
	}
	again, err := l.ReadMovieManagement(t.Context(), detail.ID, lib)
	if err != nil {
		t.Fatal(err)
	}
	if again.AddedAt != before {
		t.Fatalf("AddedAt moved from %d to %d", before, again.AddedAt)
	}
}

// TestMutationFence proves a conflicting accepted effect blocks another writer,
// while the owning operation/step is exempt.
func TestMutationFence(t *testing.T) {
	_, db := testLibrary(t)
	write := func(statements ...string) {
		t.Helper()
		if err := db.Write(t.Context(), func(tx *sql.Tx) error {
			for _, statement := range statements {
				if _, err := tx.ExecContext(t.Context(), statement); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	write(
		`INSERT INTO library_fence_set (id, revision, count, encoded_bytes, sha256, state)
		 VALUES (1, 1, 1, 1, '`+strings.Repeat("a", 64)+`', 'sealed')`,
		`INSERT INTO library_fence_entry (id, fence_set_id, fence_set_revision, ordinal, resource_kind, local_id, expected_revision)
		 VALUES (1, 1, 1, 0, 'title', 5, 2)`,
		`INSERT INTO library_effect_fence (fence_entry_id, operation_namespace, operation_id, step_id, state)
		 VALUES (1, 'library.movie_action', 10, 20, 'accepted')`,
	)
	local := int64(5)
	scope := MutationScope{Keys: []ResourceKey{{Kind: "title", LocalID: &local, ExpectedRevision: 2}}}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		return CheckMutationFence(t.Context(), tx, scope)
	}); !errors.Is(err, ErrEffectConflict) {
		t.Fatalf("conflicting writer = %v", err)
	}
	operation, step := int64(10), int64(20)
	scope.OperationID, scope.StepID = &operation, &step
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		return CheckMutationFence(t.Context(), tx, scope)
	}); err != nil {
		t.Fatalf("owning writer refused: %v", err)
	}
	// An unrelated key is unaffected.
	other := int64(6)
	scope.Keys = []ResourceKey{{Kind: "title", LocalID: &other, ExpectedRevision: 2}}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		return CheckMutationFence(t.Context(), tx, scope)
	}); err != nil {
		t.Fatalf("unrelated key refused: %v", err)
	}
	// Releasing the accepted effect admits the next writer.
	write(`UPDATE library_effect_fence SET state = 'unknown'`)
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		return CheckMutationFence(t.Context(), tx, MutationScope{Keys: []ResourceKey{{Kind: "title", LocalID: &local, ExpectedRevision: 2}}})
	}); !errors.Is(err, ErrEffectConflict) {
		t.Fatalf("unknown effect admitted: %v", err)
	}
}

// TestCommitPublicationVerifiesLink proves the caller's root, path, size and
// evidence must match the retained receipt before a link commits.
func TestCommitPublicationVerifiesLink(t *testing.T) {
	l, db := testLibrary(t)
	lib := seedLibrary(t, l)
	detail, err := l.AddMovie(t.Context(), AddMovieRequest{LibraryID: lib, Profile: "HD-1080p", Monitored: true, Facts: facts()})
	if err != nil {
		t.Fatal(err)
	}
	evidence := strings.Repeat("a", 64)
	var receiptID, operationID, fileID int64
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(t.Context(), `INSERT INTO fileplace_file_operation
			(id, revision, work_kind, state, authority_id, source_root, source_path, destination_root, destination_path, created_at, updated_at)
			VALUES (1, 1, 'import', 'committed', 0, 'movies', 'incoming/a.mkv', 'movies', 'A (2026)/a.mkv', 1, 1)`)
		if err != nil {
			return err
		}
		operationID, err = res.LastInsertId()
		if err != nil {
			return err
		}
		res, err = tx.ExecContext(t.Context(), `INSERT INTO fileplace_publication_receipt
			(operation_id, work_kind, source_root, source_path, destination_root, destination_path, transfer_mode,
			 bytes_read, bytes_written, sha256, state, verified_at, committed_at)
			VALUES (?, 'import', 'movies', 'incoming/a.mkv', 'movies', 'A (2026)/a.mkv', 'copy', 4, 4, ?, 'verified', 1, 1)`, operationID, evidence)
		if err != nil {
			return err
		}
		receiptID, err = res.LastInsertId()
		if err != nil {
			return err
		}
		res, err = tx.ExecContext(t.Context(), `INSERT INTO file (slot_id, root_key, relative_path, size_bytes)
			VALUES (?, 'movies', 'A (2026)/a.mkv', 4)`, detail.SlotID)
		if err != nil {
			return err
		}
		fileID, err = res.LastInsertId()
		return err
	}); err != nil {
		t.Fatal(err)
	}
	link := PublicationLink{
		ReceiptID: receiptID, OperationID: operationID, FileID: fileID, SlotID: detail.SlotID,
		RootKey: "movies", RelativePath: "A (2026)/a.mkv", SizeBytes: 4, EvidenceSHA256: evidence,
	}
	for _, mismatched := range []PublicationLink{
		{ReceiptID: receiptID, OperationID: operationID, FileID: fileID, RootKey: "other"},
		{ReceiptID: receiptID, OperationID: operationID, FileID: fileID, RelativePath: "B (2026)/b.mkv"},
		{ReceiptID: receiptID, OperationID: operationID, FileID: fileID, SizeBytes: 9},
		{ReceiptID: receiptID, OperationID: operationID, FileID: fileID, EvidenceSHA256: strings.Repeat("b", 64)},
	} {
		if err := db.Write(t.Context(), func(tx *sql.Tx) error {
			return CommitPublication(t.Context(), tx, mismatched)
		}); !errors.Is(err, ErrIdentityConflict) {
			t.Fatalf("mismatched link %+v = %v", mismatched, err)
		}
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		return CommitPublication(t.Context(), tx, link)
	}); err != nil {
		t.Fatalf("matching link refused: %v", err)
	}
}
