package library

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"path"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
	"github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// DestinationBinding is the current rooted title-folder admission for one
// slot. Raw path bytes stay with the root owner; PathKeyDigest is a
// comparison-only digest under the root's probed case/normalization
// semantics, never an identity. An unavailable or changed root keeps the
// last stored folder and revision: root loss is never an empty library.
type DestinationBinding struct {
	SlotID              SlotID  `json:"slotId"`
	TitleID             TitleID `json:"titleId"`
	RootID              string  `json:"rootId,omitempty"`
	RootRevision        int64   `json:"rootRevision,omitempty"`
	TitleRelativeFolder string  `json:"titleRelativeFolder,omitempty"`
	PathKeyDigest       string  `json:"pathKeyDigest,omitempty"`
	ReservationID       int64   `json:"reservationId,omitempty"`
	Revision            int64   `json:"revision"`
	State               string  `json:"state" enum:"resolved,unavailable,changed,review"`
	Reason              string  `json:"reason,omitempty" enum:"root_unavailable,root_changed,destination_collision,destination_unknown"`
}

// destinationReason codes are the bounded refusal vocabulary for admission.
const (
	destinationReasonRootUnavailable = "root_unavailable"
	destinationReasonRootChanged     = "root_changed"
	destinationReasonCollision       = "destination_collision"
	destinationReasonUnknown         = "destination_unknown"
)

// pathKeyDigestOf computes the comparison digest of folder under the root
// observation the registry currently holds.
func pathKeyDigestOf(roots *fileplace.Registry, rootID, folder string) (string, bool) {
	if roots == nil {
		return "", false
	}
	key, ok := roots.PathKey(fileplace.RootID(rootID), folder)
	if !ok {
		return "", false
	}
	sum := sha256.Sum256(key)
	return hex.EncodeToString(sum[:]), true
}

// rawDigestOf is the comparison-only digest used before any root
// observation exists. It decides nothing; state stays unavailable.
func rawDigestOf(rootID, folder string) string {
	sum := sha256.Sum256([]byte(rootID + "\x00" + folder))
	return hex.EncodeToString(sum[:])
}

// VersionDestination resolves the current destination admission for slotID
// against the actual root registry. It performs no filesystem write and no
// media mutation: an equivalent managed pathname already owned by another
// slot is reported as review/destination_collision, distinct hardlink paths
// stay resolved, and a slot whose own file already sits in its folder is
// resolved rather than a self-collision.
func (l *Library) VersionDestination(ctx context.Context, roots *fileplace.Registry, slotID SlotID) (DestinationBinding, error) {
	var binding DestinationBinding
	err := l.db.Read(ctx, func(tx *sql.Tx) error {
		var titleID int64
		err := tx.QueryRowContext(ctx, `SELECT title_id FROM slot WHERE id = ?`, slotID).Scan(&titleID)
		if err == sql.ErrNoRows {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		binding = DestinationBinding{SlotID: slotID, TitleID: TitleID(titleID), Revision: 1}

		var storedRootID, storedFolder, storedDigest, storedState string
		var storedRootRevision sql.NullInt64
		var storedRevision, storedReservation sql.NullInt64
		err = tx.QueryRowContext(ctx,
			`SELECT revision, root_id, root_revision, title_relative_folder, path_key_digest, reservation_id, state
			 FROM version_destination WHERE slot_id = ?`, slotID).
			Scan(&storedRevision, &storedRootID, &storedRootRevision, &storedFolder, &storedDigest, &storedReservation, &storedState)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if err == nil {
			binding.RootID = storedRootID
			binding.TitleRelativeFolder = storedFolder
			binding.PathKeyDigest = storedDigest
			binding.Revision = storedRevision.Int64
			if storedRootRevision.Valid {
				binding.RootRevision = storedRootRevision.Int64
			}
			if storedReservation.Valid {
				binding.ReservationID = storedReservation.Int64
			}
		} else {
			// No stored row: derive the raw folder from the earliest file
			// record. RecordFile stores raw ownership only, so this is a
			// candidate to verify against the root, never proof by itself.
			var rootKey, relPath string
			err = tx.QueryRowContext(ctx,
				`SELECT root_key, relative_path FROM file WHERE slot_id = ? ORDER BY id LIMIT 1`, slotID).
				Scan(&rootKey, &relPath)
			if err == sql.ErrNoRows {
				binding.State = "review"
				binding.Reason = destinationReasonUnknown
				return nil
			}
			if err != nil {
				return err
			}
			binding.RootID = rootKey
			binding.TitleRelativeFolder = path.Dir(relPath)
			if binding.TitleRelativeFolder == "" {
				binding.TitleRelativeFolder = "."
			}
			binding.PathKeyDigest = rawDigestOf(rootKey, binding.TitleRelativeFolder)
		}
		_ = storedState

		obs, observed := fileplace.RootObservation{}, false
		if roots != nil {
			obs, observed = roots.Observation(fileplace.RootID(binding.RootID))
		}
		if !observed {
			binding.State = "unavailable"
			binding.Reason = destinationReasonRootUnavailable
			return nil
		}
		if binding.RootRevision != 0 && binding.RootRevision != obs.Revision {
			binding.State = "changed"
			binding.Reason = destinationReasonRootChanged
			return nil
		}
		binding.RootRevision = obs.Revision
		if digest, ok := pathKeyDigestOf(roots, binding.RootID, binding.TitleRelativeFolder); ok {
			binding.PathKeyDigest = digest
		}

		// One mutable managed destination, one owner: another slot whose
		// folder compares equal under this root's semantics collides.
		// Distinct paths keep distinct keys even when they hardlink-share
		// an inode, and the slot's own row is excluded above, so an
		// already-in-place file never self-collides.
		rows, err := tx.QueryContext(ctx,
			`SELECT slot_id, title_relative_folder FROM version_destination
			 WHERE root_id = ? AND slot_id != ? ORDER BY slot_id LIMIT 500`,
			binding.RootID, slotID)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var otherSlot int64
			var otherFolder string
			if err := rows.Scan(&otherSlot, &otherFolder); err != nil {
				return err
			}
			otherDigest, ok := pathKeyDigestOf(roots, binding.RootID, otherFolder)
			if ok && otherDigest == binding.PathKeyDigest {
				binding.State = "review"
				binding.Reason = destinationReasonCollision
				return rows.Err()
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		binding.State = "resolved"
		return nil
	})
	return binding, err
}

// BackfillVersions materializes version_policy and, where a file record
// exists, version_destination rows for slots that have none, in bounded
// keyset batches under the resumable version_backfill cursor. It reads
// retained slot/file facts only, never current library defaults, and is a
// no-op rerun once complete. Cutoff references stay at the unbound 1/1
// until the profile owner binds real cutoff policies; destination rows are
// stored in review state with no reservation until a root resolves them.
func (l *Library) BackfillVersions(ctx context.Context) (int64, int64, error) {
	var processed, rejected int64
	for {
		var cursor int64
		var batch []struct {
			slotID, titleID int64
			kind            string
		}
		err := l.db.Write(ctx, func(tx *sql.Tx) error {
			q := db.New(tx)
			bf, err := q.GetVersionBackfill(ctx)
			if err != nil {
				return err
			}
			cursor = bf.LastSlotID
			rows, err := tx.QueryContext(ctx,
				`SELECT s.id, s.title_id, t.kind FROM slot s JOIN title t ON t.id = s.title_id
				 WHERE s.id > ? ORDER BY s.id LIMIT 500`, cursor)
			if err != nil {
				return err
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var b struct {
					slotID, titleID int64
					kind            string
				}
				if err := rows.Scan(&b.slotID, &b.titleID, &b.kind); err != nil {
					return err
				}
				batch = append(batch, b)
			}
			if err := rows.Err(); err != nil {
				return err
			}
			now := time.Now().UTC().Unix()
			for _, b := range batch {
				if b.kind != kindMovie && b.kind != kindSeries {
					if _, err := q.InsertVersionBackfillReject(ctx, db.InsertVersionBackfillRejectParams{
						Kind: "slot", SourceID: b.slotID, ReasonCode: "title_kind_unknown", InputDigest: bf.InputDigest,
					}); err != nil {
						return err
					}
					rejected++
					cursor = b.slotID
					continue
				}
				existing := 0
				if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM version_policy WHERE slot_id = ?`, b.slotID).Scan(&existing); err != nil {
					return err
				}
				if existing == 0 {
					wantedKind, existingFlag, futureFlag := kindMovie, int64(1), int64(0)
					if b.kind == kindSeries {
						wantedKind = "episodes"
						futureFlag = 1
					}
					if _, err := q.InsertVersionPolicy(ctx, db.InsertVersionPolicyParams{
						SlotID: b.slotID, TitleID: b.titleID, EditionState: "unknown",
						WantedKind: wantedKind, WantedExisting: existingFlag, WantedFuture: futureFlag,
						UpgradesAllowed: 1, CutoffPolicyID: 1, CutoffRevision: 1, FiniteState: "none",
						OwnershipRevision: 1, RestrictionRevision: 1, RetirementRevision: 1,
						CoverageRevision: 1, NeedsRevision: 1, KeepsRevision: 1,
					}); err != nil {
						return err
					}
					var rootKey, relPath sql.NullString
					err := tx.QueryRowContext(ctx,
						`SELECT root_key, relative_path FROM file WHERE slot_id = ? ORDER BY id LIMIT 1`, b.slotID).
						Scan(&rootKey, &relPath)
					if err == nil && rootKey.Valid {
						folder := path.Dir(relPath.String)
						if folder == "" {
							folder = "."
						}
						if _, err := q.InsertVersionDestination(ctx, db.InsertVersionDestinationParams{
							SlotID: b.slotID, Revision: 1, RootID: rootKey.String,
							TitleRelativeFolder: folder, PathKeyDigest: rawDigestOf(rootKey.String, folder),
							State: "review",
						}); err != nil {
							return err
						}
					} else if err != nil && err != sql.ErrNoRows {
						return err
					}
				}
				processed++
				cursor = b.slotID
			}
			phase := "verify"
			var completedAt sql.NullInt64
			if len(batch) < 500 {
				phase = "complete"
				completedAt = sql.NullInt64{Int64: now, Valid: true}
			}
			_, err = q.PutVersionBackfill(ctx, db.PutVersionBackfillParams{
				Revision: bf.Revision + 1, Phase: phase, LastSlotID: cursor,
				LastLibraryID: bf.LastLibraryID, SourceEpoch: bf.SourceEpoch, InputDigest: bf.InputDigest,
				Processed: processed, Rejected: rejected, StartedAt: bf.StartedAt, CompletedAt: completedAt,
			})
			return err
		})
		if err != nil {
			return processed, rejected, err
		}
		if len(batch) < 500 {
			return processed, rejected, nil
		}
	}
}
