package queue

// Removal admission: the ledger step between a waiting cleanup intent
// (014/016, removal NULL) and any actual client removal (017, G-ACTION
// gated). AcceptRemoval binds one waiting intent to its exact client item
// and the currently saved removal policy in the caller's transaction and
// records the client_policy execution; it never calls a driver, never
// sends a removal and never disposes payload. RecordRemoval records only
// the truth an already-admitted effect later reports: record absence is
// never labelled payload disposal, and an unknown outcome keeps the same
// operation for reconciliation.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
)

// Removal effects. Record-only needs no title, root or verified mapping;
// record-and-payload is the stronger protected effect.
const (
	RemovalRecordOnly       = "record_only"
	RemovalRecordAndPayload = "record_and_payload"
)

// Removal intent states admission can consume and produce.
const (
	RemovalStateWaiting     = "waiting_eligibility"
	RemovalStatePending     = "pending"
	RemovalStateUnknown     = "unknown"
	RemovalStateReconciling = "reconciling"
	RemovalStateComplete    = "complete"
)

var (
	// ErrRemovalInvalid refuses a malformed admission or observation.
	ErrRemovalInvalid = errors.New("queue: invalid removal")
	// ErrRemovalAuthority refuses a new effect without the exact current
	// saved policy: absent, withdrawn, changed or weaker than requested.
	ErrRemovalAuthority = errors.New("queue: removal authority refused")
	// ErrRemovalConflict refuses a stale or already-decided scope.
	ErrRemovalConflict = errors.New("queue: removal conflict")
	// ErrRemovalHeld holds an effect whose identity or protection
	// evidence is incomplete. The intent stays waiting, removal NULL.
	ErrRemovalHeld = errors.New("queue: removal held")
)

// RemovalRequest is one admission attempt over one waiting cleanup intent.
type RemovalRequest struct {
	CleanupIntentID int64
	Effect          string
	Now             int64
}

// RemovalResult is the admitted ledger state. Admitted is false only on a
// replay, where Replayed names the earlier acceptance.
type RemovalResult struct {
	CleanupIntentID    int64  `json:"cleanupIntentId"`
	RemovalOperationID int64  `json:"removalOperationId"`
	Effect             string `json:"effect"`
	State              string `json:"state"`
	Reason             string `json:"reason,omitempty"`
	Replayed           bool   `json:"replayed,omitempty"`
}

type removalIntent struct {
	revision           int64
	removalOperationID sql.NullInt64
	itemRecordID       int64
	itemRevision       int64
	branch             string
	effect             sql.NullString
	configRevision     int64
	policyState        string
	policyConfigRev    sql.NullInt64
	policyRevision     sql.NullInt64
	policyEpoch        sql.NullInt64
	dependencyDigest   sql.NullString
	state              string
}

func loadRemovalIntent(ctx context.Context, tx *sql.Tx, id int64) (removalIntent, error) {
	var in removalIntent
	err := tx.QueryRowContext(ctx, `SELECT revision, removal_operation_id, item_record_id, item_revision,
		branch, effect, config_revision, policy_state, policy_config_revision, policy_revision,
		policy_restore_epoch, dependency_digest, state
		FROM client_cleanup_intent WHERE id = ?`, id).
		Scan(&in.revision, &in.removalOperationID, &in.itemRecordID, &in.itemRevision, &in.branch,
			&in.effect, &in.configRevision, &in.policyState, &in.policyConfigRev, &in.policyRevision,
			&in.policyEpoch, &in.dependencyDigest, &in.state)
	return in, err
}

// AcceptRemoval admits one waiting cleanup intent for removal. It loads
// the actual tracked item and rechecks the complete current saved-policy
// tuple against the intent, then writes the client_policy execution and
// links it as the intent's removal_operation_id, with the intent moving
// to pending. Replaying the same effect returns that same acceptance.
// Record-and-payload is always held here: the verified mapping owner
// (SLICE-013) is not built, so no payload disposal can be admitted.
func AcceptRemoval(ctx context.Context, tx *sql.Tx, req RemovalRequest) (RemovalResult, error) {
	if req.CleanupIntentID < 1 || req.Now < 0 ||
		(req.Effect != RemovalRecordOnly && req.Effect != RemovalRecordAndPayload) {
		return RemovalResult{}, fmt.Errorf("%w: intent, effect, now", ErrRemovalInvalid)
	}
	in, err := loadRemovalIntent(ctx, tx, req.CleanupIntentID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return RemovalResult{}, fmt.Errorf("%w: intent %d", ErrRemovalInvalid, req.CleanupIntentID)
		}
		return RemovalResult{}, err
	}
	if in.removalOperationID.Valid {
		if !in.effect.Valid || in.effect.String != req.Effect {
			return RemovalResult{}, fmt.Errorf("%w: intent %d already admitted under another effect", ErrRemovalConflict, req.CleanupIntentID)
		}
		return RemovalResult{CleanupIntentID: req.CleanupIntentID, RemovalOperationID: in.removalOperationID.Int64,
			Effect: req.Effect, State: in.state, Replayed: true}, nil
	}
	if in.state != RemovalStateWaiting {
		return RemovalResult{}, fmt.Errorf("%w: intent %d is %s", ErrRemovalConflict, req.CleanupIntentID, in.state)
	}
	if in.effect.Valid && in.effect.String != req.Effect {
		return RemovalResult{}, fmt.Errorf("%w: intent %d effect is %s", ErrRemovalConflict, req.CleanupIntentID, in.effect.String)
	}

	// Actual item identity. Record-only needs no title or root, but the
	// tracked item row and its client item id must exist and not predate
	// the intent's item revision.
	var clientID, itemID, kind string
	var itemRevision int64
	if err := tx.QueryRowContext(ctx, `SELECT i.client_id, i.item_id, i.revision, c.kind
		FROM download_item i JOIN client_config c ON c.id = i.client_id WHERE i.id = ?`, in.itemRecordID).
		Scan(&clientID, &itemID, &itemRevision, &kind); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return RemovalResult{}, fmt.Errorf("%w: item_missing intent %d", ErrRemovalHeld, req.CleanupIntentID)
		}
		return RemovalResult{}, err
	}
	if itemID == "" {
		return RemovalResult{}, fmt.Errorf("%w: item identity incomplete intent %d", ErrRemovalHeld, req.CleanupIntentID)
	}
	if itemRevision < in.itemRevision {
		return RemovalResult{}, fmt.Errorf("%w: item revision stale intent %d", ErrRemovalConflict, req.CleanupIntentID)
	}
	if kind == "torrent_blackhole" {
		// A blackhole keeps no item namespace: there is no record to
		// remove, and unsupported record-only never escalates.
		return RemovalResult{}, fmt.Errorf("%w: unsupported_record_only intent %d", ErrRemovalHeld, req.CleanupIntentID)
	}

	// Current saved-policy recheck: the tuple frozen on the intent must
	// still be the saved policy for this branch, and a saved record-only
	// policy can never admit the stronger payload effect.
	if in.policyState != "configured" || !in.policyConfigRev.Valid || !in.policyRevision.Valid || !in.policyEpoch.Valid {
		return RemovalResult{}, fmt.Errorf("%w: policy_%s intent %d", ErrRemovalAuthority, in.policyState, req.CleanupIntentID)
	}
	var polRevision, polConfigRev, polEpoch int64
	var polEffect string
	if err := tx.QueryRowContext(ctx, `SELECT revision, config_revision, restore_epoch, effect
		FROM client_config_saved_policy WHERE client_id = ? AND branch = ?`, clientID, in.branch).
		Scan(&polRevision, &polConfigRev, &polEpoch, &polEffect); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return RemovalResult{}, fmt.Errorf("%w: saved policy absent intent %d", ErrRemovalAuthority, req.CleanupIntentID)
		}
		return RemovalResult{}, err
	}
	if polRevision != in.policyRevision.Int64 || polConfigRev != in.policyConfigRev.Int64 || polEpoch != in.policyEpoch.Int64 {
		return RemovalResult{}, fmt.Errorf("%w: saved policy changed intent %d", ErrRemovalAuthority, req.CleanupIntentID)
	}
	if req.Effect == RemovalRecordAndPayload && polEffect != RemovalRecordAndPayload {
		return RemovalResult{}, fmt.Errorf("%w: effect_escalation intent %d", ErrRemovalAuthority, req.CleanupIntentID)
	}

	if req.Effect == RemovalRecordAndPayload {
		// Payload disposal needs the verified mapping decision and the
		// complete known dependency/protection set. Neither exists yet:
		// SLICE-013 mapping is unbuilt and producers leave the
		// dependency columns NULL. Hold, admitting nothing.
		return RemovalResult{}, fmt.Errorf("%w: payload_mapping_absent intent %d", ErrRemovalHeld, req.CleanupIntentID)
	}

	var installation string
	if err := tx.QueryRowContext(ctx, `SELECT install_id FROM installation WHERE id = 1`).Scan(&installation); err != nil {
		return RemovalResult{}, err
	}
	payload := sha256.Sum256([]byte(fmt.Sprintf("client_remove|%d|%s|%s|%d|%d|%s",
		req.CleanupIntentID, clientID, itemID, in.itemRecordID, itemRevision, req.Effect)))
	binding := sha256.Sum256([]byte(fmt.Sprintf("client_policy|%s|%s|%d|%d|%d|%s",
		clientID, in.branch, polConfigRev, polRevision, polEpoch, hex.EncodeToString(payload[:]))))
	subject := sha256.Sum256([]byte(fmt.Sprintf("client_policy_subject|%s|%s", clientID, in.branch)))
	expires := req.Now + 3600
	if expires <= 0 {
		expires = 3600
	}
	var operationID int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO auth_execution
		(installation_id, origin, parent_execution_id, operation_kind, operation_id, resource_kind, resource_id,
		 subject_kind, subject_key, subject_user_id, subject_bypass_digest, credential_kind, credential_revision,
		 permission_revision, identity_config_revision, restore_epoch, accepted_rights, payload_sha256, binding_sha256,
		 expires_at, created_at, client_policy_client_id, client_policy_config_revision, client_policy_revision, client_policy_branch)
		VALUES (?, 'client_policy', NULL, 'client_remove', ?, 'client_item', ?, 'client_policy', ?, NULL, NULL, NULL, NULL,
		 NULL, NULL, ?, '[]', ?, ?, ?, ?, ?, ?, ?, ?)
		RETURNING id`, installation, req.CleanupIntentID, in.itemRecordID, hex.EncodeToString(subject[:]),
		polEpoch, hex.EncodeToString(payload[:]), hex.EncodeToString(binding[:]), expires, req.Now,
		clientID, polConfigRev, polRevision, in.branch).Scan(&operationID); err != nil {
		return RemovalResult{}, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE client_cleanup_intent
		SET removal_operation_id = ?, effect = ?, state = 'pending', reason = 'removal_admitted',
		revision = revision + 1
		WHERE id = ? AND removal_operation_id IS NULL AND revision = ? AND state = 'waiting_eligibility'`,
		operationID, req.Effect, req.CleanupIntentID, in.revision)
	if err != nil {
		return RemovalResult{}, err
	}
	if moved, err := res.RowsAffected(); err != nil {
		return RemovalResult{}, err
	} else if moved != 1 {
		return RemovalResult{}, fmt.Errorf("%w: intent %d changed under admission", ErrRemovalConflict, req.CleanupIntentID)
	}
	return RemovalResult{CleanupIntentID: req.CleanupIntentID, RemovalOperationID: operationID,
		Effect: req.Effect, State: RemovalStatePending, Reason: "removal_admitted"}, nil
}

// RemovalObservation is the truth one admitted effect later reports. No
// failed outcome is invented: a caller that does not know sets Unknown.
type RemovalObservation struct {
	CleanupIntentID int64
	RecordAbsent    bool
	PayloadDisposed bool
	Unknown         bool
	Now             int64
}

// RecordRemoval records that truth on the admitted intent. Record-only
// completion is record_absent, never payload disposal; an unknown (lost
// ack) outcome keeps the same operation in unknown for reconciliation.
func RecordRemoval(ctx context.Context, tx *sql.Tx, obs RemovalObservation) (RemovalResult, error) {
	if obs.CleanupIntentID < 1 || obs.Now < 0 ||
		(obs.RecordAbsent && obs.Unknown) || (obs.PayloadDisposed && (obs.Unknown || obs.RecordAbsent)) ||
		(!obs.RecordAbsent && !obs.PayloadDisposed && !obs.Unknown) {
		return RemovalResult{}, fmt.Errorf("%w: observation shape", ErrRemovalInvalid)
	}
	in, err := loadRemovalIntent(ctx, tx, obs.CleanupIntentID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return RemovalResult{}, fmt.Errorf("%w: intent %d", ErrRemovalInvalid, obs.CleanupIntentID)
		}
		return RemovalResult{}, err
	}
	if !in.removalOperationID.Valid || !in.effect.Valid {
		return RemovalResult{}, fmt.Errorf("%w: intent %d has no admitted removal", ErrRemovalConflict, obs.CleanupIntentID)
	}
	if in.state != RemovalStatePending && in.state != RemovalStateUnknown && in.state != RemovalStateReconciling {
		return RemovalResult{}, fmt.Errorf("%w: intent %d is %s", ErrRemovalConflict, obs.CleanupIntentID, in.state)
	}
	effect := in.effect.String
	var state, reason string
	switch {
	case obs.Unknown:
		state, reason = RemovalStateUnknown, "removal_unknown"
	case obs.PayloadDisposed:
		if effect != RemovalRecordAndPayload {
			return RemovalResult{}, fmt.Errorf("%w: record_absent is not payload disposal intent %d", ErrRemovalConflict, obs.CleanupIntentID)
		}
		state, reason = RemovalStateComplete, "payload_disposed"
	case obs.RecordAbsent:
		if effect == RemovalRecordAndPayload {
			return RemovalResult{}, fmt.Errorf("%w: payload not disposed intent %d", ErrRemovalHeld, obs.CleanupIntentID)
		}
		state, reason = RemovalStateComplete, "record_absent"
	}
	res, err := tx.ExecContext(ctx, `UPDATE client_cleanup_intent
		SET state = ?, reason = ?, revision = revision + 1
		WHERE id = ? AND revision = ? AND removal_operation_id = ?`,
		state, reason, obs.CleanupIntentID, in.revision, in.removalOperationID.Int64)
	if err != nil {
		return RemovalResult{}, err
	}
	if moved, err := res.RowsAffected(); err != nil {
		return RemovalResult{}, err
	} else if moved != 1 {
		return RemovalResult{}, fmt.Errorf("%w: intent %d changed under recording", ErrRemovalConflict, obs.CleanupIntentID)
	}
	return RemovalResult{CleanupIntentID: obs.CleanupIntentID, RemovalOperationID: in.removalOperationID.Int64,
		Effect: effect, State: state, Reason: reason}, nil
}
