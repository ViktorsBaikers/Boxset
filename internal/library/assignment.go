package library

import (
	"context"
	"database/sql"
	"errors"
	"path"
	"strconv"

	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
)

// Same-folder version assignment (M05 SLICE-007). A candidate is assigned
// only on a verified selected correspondence, never on a filename token,
// ordering or guessed slot. Assignment records file ownership through
// RecordFile after the caller has verified publication; it never moves,
// copies, renames or deletes media, so a destination collision refuses
// instead of overwriting a sibling and a path already owned by another
// slot is never stolen. Physical placement stays with the importer that
// owns Place; row-only outcomes here are never claimed as publication.
const maxAssignmentCandidates = 64

// Assignment reasons are the bounded vocabulary of a non-assigned outcome.
const (
	assignmentAmbiguousCorrespondence = "correspondence_unverified"
	assignmentDuplicateClaim          = "duplicate_claim"
	assignmentDuplicateCorrespondence = "duplicate_correspondence"
	assignmentOwnershipConflict       = "ownership_conflict"
	assignmentUnsupportedTarget       = "compound_target_outside_slot"
	assignmentDuplicateTarget         = "duplicate_target"
	assignmentFileIdentityChanged     = "file_identity_changed"
	assignmentDestinationMismatch     = "destination_mismatch"
)

// AssignmentTarget is one compound-file claim: a canonical episode and
// required part the file must cover. EpisodeID/PartID are canonical
// identities here, never parsed from a filename token or list position.
type AssignmentTarget struct {
	EpisodeID      int64 `json:"episodeId"`
	RequiredPartID int64 `json:"requiredPartId"`
}

// AssignmentCandidate is one proposed per-file version assignment. The
// CorrespondenceRef is the caller's verified selected correspondence for
// this exact file and slot; an empty ref is a guess and stays in review.
type AssignmentCandidate struct {
	SlotID            SlotID             `json:"slotId"`
	RootKey           string             `json:"rootKey"`
	RelativePath      string             `json:"relativePath"`
	SizeBytes         int64              `json:"sizeBytes"`
	CorrespondenceRef string             `json:"correspondenceRef"`
	Targets           []AssignmentTarget `json:"targets,omitempty"`
}

// AssignmentOutcome is one candidate's durable result. FileID and Receipt
// are set only when the assignment was recorded (or already recorded for
// the same slot and size); a refused candidate carries no receipt.
type AssignmentOutcome struct {
	State        string `json:"state" enum:"assigned,ambiguous,unsupported,blocked"`
	Reason       string `json:"reason,omitempty"`
	SlotID       SlotID `json:"slotId"`
	RelativePath string `json:"relativePath,omitempty"`
	FileID       int64  `json:"fileId,omitempty"`
	Receipt      string `json:"receipt,omitempty"`
}

func (c AssignmentCandidate) record() FileRecord {
	return FileRecord{SlotID: c.SlotID, RootKey: c.RootKey, RelativePath: c.RelativePath, SizeBytes: c.SizeBytes}
}

func assignmentPathKey(roots *fileplace.Registry, rootKey, relPath string) string {
	if digest, ok := pathKeyDigestOf(roots, rootKey, relPath); ok {
		return rootKey + "\x00" + digest
	}
	return rootKey + "\x00" + relPath
}

// AssignVersions resolves each candidate independently, in input order: an
// assigned candidate persists its file record and returns the real receipt,
// while siblings that are ambiguous, unsupported or blocked write nothing
// and never disturb an existing owner. A rerun of an assigned candidate is
// a no-op returning the same receipt.
func (l *Library) AssignVersions(ctx context.Context, roots *fileplace.Registry, candidates []AssignmentCandidate) ([]AssignmentOutcome, error) {
	if len(candidates) == 0 || len(candidates) > maxAssignmentCandidates {
		return nil, invalid("candidates", "must be 1-64")
	}
	for _, c := range candidates {
		if err := c.record().validate(); err != nil {
			return nil, err
		}
		if len(c.Targets) > maxAssignmentCandidates {
			return nil, invalid("targets", "must be at most 64")
		}
	}
	out := make([]AssignmentOutcome, len(candidates))
	for i, c := range candidates {
		out[i] = AssignmentOutcome{SlotID: c.SlotID, RelativePath: c.RelativePath}
	}
	// In-batch duplicates: two claims on one destination path key, or one
	// correspondence claimed by two files, are ambiguous for both sides.
	claimByPath := map[string]int{}
	refByCorrespondence := map[string]int{}
	for i, c := range candidates {
		key := assignmentPathKey(roots, c.RootKey, c.RelativePath)
		if j, dup := claimByPath[key]; dup {
			out[i].State, out[i].Reason = "ambiguous", assignmentDuplicateClaim
			out[j].State, out[j].Reason = "ambiguous", assignmentDuplicateClaim
		} else {
			claimByPath[key] = i
		}
		if c.CorrespondenceRef != "" {
			if j, dup := refByCorrespondence[c.CorrespondenceRef]; dup {
				out[i].State, out[i].Reason = "ambiguous", assignmentDuplicateCorrespondence
				out[j].State, out[j].Reason = "ambiguous", assignmentDuplicateCorrespondence
			} else {
				refByCorrespondence[c.CorrespondenceRef] = i
			}
		}
	}

	bindings := map[SlotID]DestinationBinding{}
	bindingErr := map[SlotID]error{}
	for i, c := range candidates {
		if out[i].State != "" {
			continue
		}
		if c.CorrespondenceRef == "" {
			out[i].State, out[i].Reason = "ambiguous", assignmentAmbiguousCorrespondence
			continue
		}
		state, reason, fileID, err := l.assignOne(ctx, roots, c, bindings, bindingErr)
		if err != nil {
			return nil, err
		}
		out[i].State, out[i].Reason, out[i].FileID = state, reason, fileID
		if state == "assigned" {
			out[i].Receipt = fileReceiptRef(c.record())
		}
	}
	return out, nil
}

func (l *Library) assignOne(ctx context.Context, roots *fileplace.Registry, c AssignmentCandidate, bindings map[SlotID]DestinationBinding, bindingErr map[SlotID]error) (string, string, int64, error) {
	rec := c.record()
	var fileID int64
	var owner SlotID
	var ownerSize int64
	var titleID int64
	err := l.db.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT title_id FROM slot WHERE id = ?`, c.SlotID).Scan(&titleID); err != nil {
			return notFound(err, "slot "+strconv.FormatInt(int64(c.SlotID), 10))
		}
		err := tx.QueryRowContext(ctx, `SELECT id, slot_id, size_bytes FROM file WHERE root_key = ? AND relative_path = ?`,
			rec.RootKey, rec.RelativePath).Scan(&fileID, &owner, &ownerSize)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		// Compound claims resolve completely against this slot's canonical
		// episodes/parts before anything is recorded: one claim outside
		// the slot refuses the whole file, with no partial targets.
		seen := map[AssignmentTarget]bool{}
		for _, t := range c.Targets {
			if seen[t] {
				return errAssignmentState("unsupported", assignmentDuplicateTarget)
			}
			seen[t] = true
			var one int
			err := tx.QueryRowContext(ctx, `
				SELECT 1 FROM slot_episode se
				JOIN episode_required_part p ON p.episode_id = se.episode_id AND p.title_id = se.title_id
				WHERE se.slot_id = ? AND se.title_id = ? AND se.episode_id = ? AND p.id = ?`,
				c.SlotID, titleID, t.EpisodeID, t.RequiredPartID).Scan(&one)
			if errors.Is(err, sql.ErrNoRows) {
				return errAssignmentState("unsupported", assignmentUnsupportedTarget)
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		var refused *assignmentRefusal
		if errors.As(err, &refused) {
			return refused.state, refused.reason, 0, nil
		}
		return "", "", 0, err
	}
	if fileID != 0 {
		switch {
		case owner != c.SlotID:
			return "ambiguous", assignmentOwnershipConflict, 0, nil
		case ownerSize != rec.SizeBytes:
			// A same-path replacement is never an overwrite here: removal
			// (bin-first, protection-evaluated) belongs to the effect
			// owner, so the changed identity stays blocked for review.
			return "blocked", assignmentFileIdentityChanged, 0, nil
		default:
			return "assigned", "", fileID, nil
		}
	}

	binding, seen := bindings[c.SlotID]
	if !seen {
		var err error
		binding, err = l.VersionDestination(ctx, roots, c.SlotID)
		bindings[c.SlotID], bindingErr[c.SlotID] = binding, err
	}
	if err := bindingErr[c.SlotID]; err != nil {
		return "", "", 0, err
	}
	if binding.State != "resolved" {
		// Two versions of one title legitimately share the title folder:
		// a destination collision with a same-title sibling is the
		// same-folder case this assignment serves, not a rival claim.
		// A collision with another title, an unavailable or changed
		// root, or an unknown destination still blocks.
		shared := false
		rival := false
		if binding.State == "review" && binding.Reason == destinationReasonCollision {
			err := l.db.Read(ctx, func(tx *sql.Tx) error {
				rows, err := tx.QueryContext(ctx,
					`SELECT s.id, s.title_id, d.title_relative_folder FROM version_destination d JOIN slot s ON s.id = d.slot_id
					 WHERE d.root_id = ? AND d.slot_id != ? ORDER BY d.slot_id LIMIT 500`, binding.RootID, c.SlotID)
				if err != nil {
					return err
				}
				defer func() { _ = rows.Close() }()
				for rows.Next() {
					var otherSlot, otherTitle int64
					var otherFolder string
					if err := rows.Scan(&otherSlot, &otherTitle, &otherFolder); err != nil {
						return err
					}
					digest, ok := pathKeyDigestOf(roots, binding.RootID, otherFolder)
					if !ok || digest != binding.PathKeyDigest {
						continue
					}
					if otherTitle != int64(titleID) {
						rival = true
					} else {
						shared = true
					}
				}
				return rows.Err()
			})
			if err != nil {
				return "", "", 0, err
			}
		}
		if !shared || rival {
			reason := binding.Reason
			if reason == "" {
				reason = destinationReasonUnknown
			}
			return "blocked", reason, 0, nil
		}
	}
	if digest, ok := pathKeyDigestOf(roots, rec.RootKey, path.Dir(rec.RelativePath)); ok && digest != binding.PathKeyDigest {
		return "blocked", assignmentDestinationMismatch, 0, nil
	}

	if err := l.RecordFile(ctx, rec); err != nil {
		if errors.Is(err, ErrIdentityConflict) {
			return "ambiguous", assignmentOwnershipConflict, 0, nil
		}
		return "", "", 0, err
	}
	err = l.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT id FROM file WHERE root_key = ? AND relative_path = ?`,
			rec.RootKey, rec.RelativePath).Scan(&fileID)
	})
	if err != nil {
		return "", "", 0, err
	}
	return "assigned", "", fileID, nil
}

type assignmentRefusal struct{ state, reason string }

func (e *assignmentRefusal) Error() string { return e.reason }

func errAssignmentState(state, reason string) error {
	return &assignmentRefusal{state: state, reason: reason}
}
