package requests

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
)

// ErrRequestRootDenied: the retained request root moved, expired or
// no longer matches current authority. Accepted work the root names
// is never discarded by a refusal; only new effects stop.
var ErrRequestRootDenied = errors.New("request_root_denied")

// requestBindingDigest is the accepted-payload identity of one
// request root: the exact ten durable fields, so a changed scope,
// need, decision or epoch breaks the binding.
func requestBindingDigest(ref auth.RequestRootRef) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s\x00%d\x00%d\x00%d\x00%d\x00%d\x00%d\x00%d\x00%d\x00%d",
		ref.ScopeNamespace, ref.RequestID, ref.RequestRevision, ref.UserID,
		ref.NeedID, ref.NeedRevision, ref.TitleID, ref.SlotID,
		ref.DecisionID, ref.RestoreEpoch)
	return hex.EncodeToString(h.Sum(nil))
}

// RequestBindingFor renders the execution binding an accepted
// request fulfillment carries for ref.
func RequestBindingFor(ref auth.RequestRootRef, operationID int64) auth.ExecutionBinding {
	return auth.ExecutionBinding{
		OperationKind: "request_fulfillment",
		OperationID:   operationID,
		ResourceKind:  "household_request",
		ResourceID:    ref.RequestID,
		PayloadSHA256: requestBindingDigest(ref),
		BindingSHA256: requestBindingDigest(ref),
	}
}

// RecheckRequestAuthority is the domain validator behind the
// concrete Server.RecheckRequestRoot delegate. Every new physical
// fulfillment step runs it in the caller's transaction after the
// writer wait. It reloads the retained root from durable rows and
// refuses a moved revision, a withdrawn or disabled member, a
// non-approved or superseded decision, a retired need or a foreign
// restore epoch. It never trusts a caller-supplied existence claim.
func (s *Service) RecheckRequestAuthority(ctx context.Context, tx *sql.Tx, ref auth.RequestRootRef, binding auth.ExecutionBinding, now time.Time) error {
	if tx == nil {
		return fmt.Errorf("%w: transaction", ErrRequestRootDenied)
	}
	if err := ref.Validate(); err != nil {
		return fmt.Errorf("%w: reference", ErrRequestRootDenied)
	}
	if binding.OperationKind != "request_fulfillment" || binding.ResourceKind != "household_request" ||
		binding.OperationID <= 0 || binding.ResourceID != ref.RequestID {
		return fmt.Errorf("%w: binding", ErrRequestRootDenied)
	}
	want := requestBindingDigest(ref)
	if binding.PayloadSHA256 != want || binding.BindingSHA256 != want {
		return fmt.Errorf("%w: binding digest", ErrRequestRootDenied)
	}
	var epoch int64
	if err := tx.QueryRowContext(ctx, `SELECT restore_epoch FROM installation WHERE id = 1`).Scan(&epoch); err != nil {
		return fmt.Errorf("%w: restore epoch", ErrRequestRootDenied)
	}
	if epoch != ref.RestoreEpoch {
		return fmt.Errorf("%w: restore epoch", ErrRequestRootDenied)
	}
	// The linked member must still be a live account: a disabled or
	// deleted member's accepted root grants no new effect.
	var disabled int64
	if err := tx.QueryRowContext(ctx, `SELECT disabled FROM "user" WHERE id = ?`, ref.UserID).Scan(&disabled); err != nil {
		return fmt.Errorf("%w: member", ErrRequestRootDenied)
	}
	if disabled != 0 {
		return fmt.Errorf("%w: member disabled", ErrRequestRootDenied)
	}
	var reqRevision, titleID, slotID int64
	var status string
	if err := tx.QueryRowContext(ctx, `
		SELECT revision, title_id, slot_id, status FROM household_request WHERE id = ?`,
		ref.RequestID).Scan(&reqRevision, &titleID, &slotID, &status); err != nil {
		return fmt.Errorf("%w: request", ErrRequestRootDenied)
	}
	if reqRevision != ref.RequestRevision || titleID != ref.TitleID || slotID != ref.SlotID || status != StatusApproved {
		return fmt.Errorf("%w: request moved", ErrRequestRootDenied)
	}
	var decision string
	var decReq int64
	if err := tx.QueryRowContext(ctx, `
		SELECT decision, request_id FROM request_decision WHERE id = ?`,
		ref.DecisionID).Scan(&decision, &decReq); err != nil {
		return fmt.Errorf("%w: decision", ErrRequestRootDenied)
	}
	if decision != DecisionApproved || decReq != ref.RequestID {
		return fmt.Errorf("%w: decision", ErrRequestRootDenied)
	}
	var linkNeed int64
	if err := tx.QueryRowContext(ctx, `
		SELECT need_id FROM request_need_link WHERE request_id = ? AND user_id = ?`,
		ref.RequestID, ref.UserID).Scan(&linkNeed); err != nil {
		return fmt.Errorf("%w: link", ErrRequestRootDenied)
	}
	if linkNeed != ref.NeedID {
		return fmt.Errorf("%w: link", ErrRequestRootDenied)
	}
	var needRevision, needSlot, needTitle int64
	var needState, sourceKind string
	if err := tx.QueryRowContext(ctx, `
		SELECT revision, slot_id, title_id, state, source_kind FROM version_need WHERE id = ?`,
		ref.NeedID).Scan(&needRevision, &needSlot, &needTitle, &needState, &sourceKind); err != nil {
		return fmt.Errorf("%w: need", ErrRequestRootDenied)
	}
	if needRevision != ref.NeedRevision || needSlot != ref.SlotID || needTitle != ref.TitleID ||
		needState != "active" || sourceKind != "accepted_request" {
		return fmt.Errorf("%w: need moved", ErrRequestRootDenied)
	}
	return nil
}
