package library

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
)

// MoviePolicy is the current per-title management policy.
type MoviePolicy struct {
	Profile             string
	Monitored           bool
	MinimumAvailability string
	RootID              *string
	RootRevision        *int64
	NamingRevision      int64
	Revision            int64
	CreatedAt           int64
}

// MovieMembership is one library membership and its immutable creation time.
type MovieMembership struct {
	LibraryID LibraryID
	TitleID   int64
	AddedAt   int64
}

// MovieManagementRecord is the management read: the canonical membership,
// policy and destination of one movie.
type MovieManagementRecord struct {
	LibraryID   LibraryID
	TitleID     int64
	SlotID      SlotID
	Revision    int64
	Policy      MoviePolicy
	AddedAt     int64
	Destination *fileplace.Destination
}

// MutationScope names the resource keys one writer expects to hold.
type MutationScope struct {
	Keys        []ResourceKey
	OperationID *int64
	StepID      *int64
}

// ErrEffectConflict means another accepted effect still owns a fenced key.
var ErrEffectConflict = errors.New("library: effect conflict")

// ReadMoviePolicy reads the current policy of one canonical movie.
func ReadMoviePolicy(ctx context.Context, tx *sql.Tx, titleID int64) (MoviePolicy, error) {
	var p MoviePolicy
	var monitored int64
	var rootID sql.NullString
	var rootRevision sql.NullInt64
	err := tx.QueryRowContext(ctx, `SELECT profile, monitored, minimum_availability, root_id, root_revision,
		naming_revision, revision, created_at FROM movie_policy WHERE title_id = ?`, titleID).
		Scan(&p.Profile, &monitored, &p.MinimumAvailability, &rootID, &rootRevision, &p.NamingRevision, &p.Revision, &p.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return MoviePolicy{}, ErrNotFound
	}
	if err != nil {
		return MoviePolicy{}, err
	}
	p.Monitored = monitored == 1
	if rootID.Valid {
		p.RootID = &rootID.String
	}
	if rootRevision.Valid {
		p.RootRevision = &rootRevision.Int64
	}
	return p, nil
}

// ReadMembership reads one library membership and its immutable AddedAt.
func ReadMembership(ctx context.Context, tx *sql.Tx, libraryID LibraryID, titleID int64) (MovieMembership, error) {
	var m MovieMembership
	err := tx.QueryRowContext(ctx, `SELECT library_id, title_id, added_at FROM movie_membership
		WHERE library_id = ? AND title_id = ?`, libraryID, titleID).
		Scan(&m.LibraryID, &m.TitleID, &m.AddedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return MovieMembership{}, ErrNotFound
	}
	return m, err
}

// ReadMovieManagement reads the management projection of one movie. The caller
// has already resolved current authority; this read touches no private field.
func (l *Library) ReadMovieManagement(ctx context.Context, titleID int64, libraryID LibraryID) (MovieManagementRecord, error) {
	var out MovieManagementRecord
	err := l.db.Read(ctx, func(tx *sql.Tx) error {
		var slotID int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM slot WHERE title_id = ? AND is_primary = 1`, titleID).Scan(&slotID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		out.TitleID, out.SlotID = titleID, SlotID(slotID)
		if libraryID == 0 {
			var id int64
			if err := tx.QueryRowContext(ctx, `SELECT library_id FROM movie_membership WHERE title_id = ? ORDER BY added_at, library_id LIMIT 1`, titleID).Scan(&id); err != nil {
				return ErrNotFound
			}
			libraryID = LibraryID(id)
		}
		membership, err := ReadMembership(ctx, tx, libraryID, titleID)
		if err != nil {
			return err
		}
		out.LibraryID, out.AddedAt = membership.LibraryID, membership.AddedAt
		policy, err := ReadMoviePolicy(ctx, tx, titleID)
		if err != nil {
			return err
		}
		out.Policy = policy
		out.Revision = policy.Revision
		if policy.RootID != nil && policy.RootRevision != nil {
			var relative string
			err := tx.QueryRowContext(ctx, `SELECT relative_path FROM file WHERE slot_id = ? ORDER BY id LIMIT 1`, slotID).Scan(&relative)
			if err == nil {
				out.Destination = &fileplace.Destination{RootID: fileplace.RootID(*policy.RootID), RelativePath: relative,
					RootRevision: *policy.RootRevision, NamingRevision: policy.NamingRevision}
			}
		}
		return nil
	})
	return out, err
}

// PublicationLink is the verified relationship one receipt commits to a
// registered file and its assignment.
type PublicationLink struct {
	ReceiptID         int64
	OperationID       int64
	FileID            int64
	SelectionID       *int64
	SelectionRevision *int64
	SelectedFileID    *int64
	EvidenceSHA256    string
	SlotID            SlotID
	RootKey           string
	RelativePath      string
	SizeBytes         int64
}

// CommitPublication verifies the retained receipt and links it to the file and
// slot in the caller's transaction. A missing or mismatched receipt is refused;
// no fallback receipt is invented.
func CommitPublication(ctx context.Context, tx *sql.Tx, link PublicationLink) error {
	var operationID, fileID int64
	var evidence, rootKey, relative string
	var size int64
	err := tx.QueryRowContext(ctx, `SELECT r.operation_id, COALESCE(r.file_id, 0), r.sha256, r.destination_root, r.destination_path,
		COALESCE(r.bytes_written, 0) FROM fileplace_publication_receipt r
		WHERE r.id = ? AND r.state = 'verified'`, link.ReceiptID).
		Scan(&operationID, &fileID, &evidence, &rootKey, &relative, &size)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: publication receipt %d", ErrNotFound, link.ReceiptID)
	}
	if err != nil {
		return err
	}
	if operationID != link.OperationID || (fileID != 0 && fileID != link.FileID) {
		return fmt.Errorf("%w: publication receipt relationship", ErrIdentityConflict)
	}
	if link.RootKey != "" && rootKey != link.RootKey {
		return fmt.Errorf("%w: publication receipt root", ErrIdentityConflict)
	}
	if link.RelativePath != "" && relative != link.RelativePath {
		return fmt.Errorf("%w: publication receipt path", ErrIdentityConflict)
	}
	if link.SizeBytes != 0 && size != link.SizeBytes {
		return fmt.Errorf("%w: publication receipt size", ErrIdentityConflict)
	}
	if link.EvidenceSHA256 == "" {
		link.EvidenceSHA256 = evidence
	} else if link.EvidenceSHA256 != evidence {
		return fmt.Errorf("%w: publication receipt evidence", ErrIdentityConflict)
	}
	var slotID int64
	if err := tx.QueryRowContext(ctx, `SELECT slot_id FROM file WHERE id = ?`, link.FileID).Scan(&slotID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: file %d", ErrNotFound, link.FileID)
		}
		return err
	}
	if link.SlotID != 0 && int64(link.SlotID) != slotID {
		return fmt.Errorf("%w: file belongs to another slot", ErrIdentityConflict)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO library_publication_link
		(receipt_id, operation_id, file_id, selection_id, selection_revision, selected_file_id, evidence_sha256, committed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, strftime('%s','now'))
		ON CONFLICT (receipt_id) DO NOTHING`,
		link.ReceiptID, link.OperationID, link.FileID, link.SelectionID, link.SelectionRevision, link.SelectedFileID, evidence); err != nil {
		return err
	}
	return nil
}

// CheckMutationFence refuses a mutation when another accepted or unknown effect
// still owns one of the same resource keys. Auth revocation never passes here.
func CheckMutationFence(ctx context.Context, tx *sql.Tx, scope MutationScope) error {
	if len(scope.Keys) == 0 {
		return nil
	}
	if len(scope.Keys) > 500 {
		return fmt.Errorf("%w: fence scope too large", ErrInvalidInput)
	}
	for _, key := range scope.Keys {
		var entry int64
		var operationID, stepID int64
		var state string
		var err error
		if key.LocalID != nil {
			err = tx.QueryRowContext(ctx, `SELECT e.id, f.operation_id, f.step_id, f.state
				FROM library_fence_entry e JOIN library_effect_fence f ON f.fence_entry_id = e.id
				WHERE e.resource_kind = ? AND e.local_id = ? AND e.expected_revision = ? AND f.state IN ('accepted','unknown')
				LIMIT 1`, string(key.Kind), *key.LocalID, key.ExpectedRevision).
				Scan(&entry, &operationID, &stepID, &state)
		} else if key.TokenID != nil {
			err = tx.QueryRowContext(ctx, `SELECT e.id, f.operation_id, f.step_id, f.state
				FROM library_fence_entry e JOIN library_effect_fence f ON f.fence_entry_id = e.id
				WHERE e.resource_kind = ? AND e.token_id = ? AND e.expected_revision = ? AND f.state IN ('accepted','unknown')
				LIMIT 1`, string(key.Kind), string(*key.TokenID), key.ExpectedRevision).
				Scan(&entry, &operationID, &stepID, &state)
		}
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if scope.OperationID != nil && scope.StepID != nil && *scope.OperationID == operationID && *scope.StepID == stepID {
			continue
		}
		return fmt.Errorf("%w: %s", ErrEffectConflict, key.Kind)
	}
	return nil
}
