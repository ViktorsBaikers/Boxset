// The catalogue store helpers: the only writers of catalogue generations
// and observations. Every helper runs inside the caller's transaction, so a
// scan's generation, its observations and its activation commit together or
// not at all. An exact replay of one observation returns the retained row;
// a changed payload for the same generation+path is a conflict that aborts
// the caller's transaction, never a silent overwrite.
package files

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// ErrObservationConflict is a changed payload competing for one
// generation+path identity. The caller aborts; nothing is overwritten.
var ErrObservationConflict = errors.New("files: observation_conflict")

// ErrGenerationNotComplete is an activation attempted on a generation that
// was never sealed complete. A partial or staging generation can never
// become the active inventory.
var ErrGenerationNotComplete = errors.New("files: generation_not_complete")

// ErrActivationConflict is a stale activation: another generation was
// already activated after the caller's read. The caller re-reads before
// any new activation instead of overwriting the winner.
var ErrActivationConflict = errors.New("files: activation_conflict")

// ErrGenerationNotFound names a generation id no row holds.
var ErrGenerationNotFound = errors.New("files: generation_not_found")

// ObservationInput is one rooted file fact to store.
type ObservationInput struct {
	RawRelativePath string
	SizeBytes       int64
	MtimeNs         int64
	Kind            string
	Classification  string
}

// PathKeyOf is the catalogue's case-folded path identity for one raw
// relative path. The raw spelling is retained beside it for display.
func PathKeyOf(rawRelativePath string) string {
	return strings.ToLower(rawRelativePath)
}

// InsertObservationTx allocates the observation's real id inside the
// caller's transaction (RETURNING), or resolves an exact replay: the same
// generation+path with the complete same payload returns the retained id
// with replay=true and writes nothing. A changed payload is
// ErrObservationConflict.
func InsertObservationTx(ctx context.Context, tx *sql.Tx, generationID int64, in ObservationInput, observedAt int64) (id int64, replay bool, err error) {
	q := storedb.New(tx)
	pathKey := PathKeyOf(in.RawRelativePath)
	id, err = q.InsertFileObservation(ctx, storedb.InsertFileObservationParams{
		GenerationID: generationID, RawRelativePath: in.RawRelativePath, PathKey: pathKey,
		SizeBytes: in.SizeBytes, MtimeNs: in.MtimeNs, Kind: in.Kind,
		Classification: in.Classification, ObservedAt: observedAt,
	})
	if err == nil {
		return id, false, nil
	}
	existing, getErr := q.GetFileObservationByGenerationPath(ctx, storedb.GetFileObservationByGenerationPathParams{
		GenerationID: generationID, RawRelativePath: in.RawRelativePath,
	})
	if getErr != nil {
		return 0, false, err
	}
	if existing.PathKey == pathKey && existing.SizeBytes == in.SizeBytes &&
		existing.MtimeNs == in.MtimeNs && existing.Kind == in.Kind &&
		existing.Classification == in.Classification {
		return existing.ID, true, nil
	}
	return 0, false, ErrObservationConflict
}

// ActivateGenerationTx activates one sealed-complete generation with a
// compare-and-swap on its activation stamp. expectedActivatedAt nil means
// "not yet activated". Re-activating the generation that is already the
// active one is an exact replay (no write). Any other stale expectation
// is ErrActivationConflict; a non-complete generation is
// ErrGenerationNotComplete.
func ActivateGenerationTx(ctx context.Context, tx *sql.Tx, generationID int64, expectedActivatedAt *int64, at int64) error {
	q := storedb.New(tx)
	row, err := q.GetCatalogueGeneration(ctx, generationID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrGenerationNotFound
		}
		return err
	}
	if row.State != "complete" {
		return ErrGenerationNotComplete
	}
	if row.ActivatedAt.Valid && expectedActivatedAt != nil && row.ActivatedAt.Int64 == *expectedActivatedAt {
		// Exact replay of the winning activation: no new write.
		active, err := q.GetActiveCatalogueGeneration(ctx)
		if err == nil && active.ID == generationID {
			return nil
		}
	}
	if expectedActivatedAt == nil && row.ActivatedAt.Valid {
		return ErrActivationConflict
	}
	if expectedActivatedAt != nil && (!row.ActivatedAt.Valid || row.ActivatedAt.Int64 != *expectedActivatedAt) {
		return ErrActivationConflict
	}
	rows, err := q.ActivateCatalogueGeneration(ctx, storedb.ActivateCatalogueGenerationParams{
		ActivatedAt: at, ID: generationID,
	})
	if err != nil {
		return err
	}
	if rows != 1 {
		return ErrActivationConflict
	}
	return nil
}
