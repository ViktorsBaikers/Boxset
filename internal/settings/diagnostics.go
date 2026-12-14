package settings

import (
	"errors"
	"strconv"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/client"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// Decision is one bounded step of a settings save outcome. It never carries
// a field value, credential, URL or exception text.
type Decision struct {
	Sequence   int
	Origin     string
	Phase      string // validate|refuse|commit|reconcile
	ReasonCode string
	Outcome    string // committed|refused|unknown|reconciled
	ObservedAt int64
	JobID      int64
	BoundaryID string
}

// Operation is the reconstructed outcome of one settings save request.
type Operation struct {
	ID             string
	Revision       int64
	ResourceKind   string
	ResourceID     string
	RequestID      string
	State          string // pending|committed|reconciling|refused|failed
	Effect         string // not_started|accepted|applied|unknown|reconciled
	ConfigRevision int64
	JobID          int64
	Origin         string
	Replayed       bool
	Decisions      []Decision
	CreatedAt      int64
	UpdatedAt      int64
}

const maxDecisions = 32

// reasonCode maps an owner refusal to its fixed safe code. Unknown errors
// collapse to internal_error; no owner text crosses this boundary.
func reasonCode(err error) string {
	switch {
	case errors.Is(err, auth.ErrSessionInvalid):
		return "credential_invalid"
	case errors.Is(err, auth.ErrForbidden):
		return "forbidden"
	case errors.Is(err, client.ErrConfigNotFound), errors.Is(err, ErrNotFound):
		return "resource_not_found"
	case errors.Is(err, client.ErrConfigConflict):
		return "revision_conflict"
	case errors.Is(err, client.ErrConfigSchema):
		return "schema_changed"
	case errors.Is(err, client.ErrConfigRequired):
		return "secret_required"
	case errors.Is(err, client.ErrConfigEmptyPatch):
		return "patch_empty"
	case errors.Is(err, ErrFieldInvalid):
		return "field_invalid"
	case errors.Is(err, ErrUnsupported):
		return "schema_unsupported"
	case errors.Is(err, client.ErrConfigRequest):
		return "body_invalid"
	}
	return "internal_error"
}

func refusedOperation(req SaveRequest, id, resourceID string, code string, at int64) Operation {
	decisions := []Decision{
		{Sequence: 1, Origin: req.Origin, Phase: "validate", ReasonCode: "request_accepted", Outcome: "committed", ObservedAt: at, BoundaryID: "settings.client_save"},
		{Sequence: 2, Origin: req.Origin, Phase: "refuse", ReasonCode: code, Outcome: "refused", ObservedAt: at, BoundaryID: "settings.client_save"},
	}
	return Operation{
		ID: id, Revision: 1, ResourceKind: KindClient, ResourceID: resourceID,
		RequestID: req.RequestID, State: "refused", Effect: "not_started",
		Origin: req.Origin, Decisions: decisions, CreatedAt: at, UpdatedAt: at,
	}
}

func committedOperation(receipt client.ConfigReceipt, origin string, replayed bool) Operation {
	decisions := []Decision{
		{Sequence: 1, Origin: origin, Phase: "validate", ReasonCode: "request_accepted", Outcome: "committed", ObservedAt: receipt.CommittedAt, JobID: receipt.ID, BoundaryID: "settings.client_save"},
		{Sequence: 2, Origin: origin, Phase: "commit", ReasonCode: "config_committed", Outcome: "committed", ObservedAt: receipt.CommittedAt, JobID: receipt.ID, BoundaryID: "settings.client_save"},
	}
	if replayed {
		decisions = append(decisions, Decision{Sequence: 3, Origin: origin, Phase: "reconcile", ReasonCode: "request_replayed", Outcome: "reconciled", ObservedAt: receipt.CommittedAt, JobID: receipt.ID, BoundaryID: "settings.client_save"})
	}
	return Operation{
		ID: strconv.FormatInt(receipt.ID, 10), Revision: 1,
		ResourceKind: KindClient, ResourceID: receipt.ClientID,
		RequestID: receipt.RequestID, State: "committed", Effect: "accepted",
		ConfigRevision: receipt.ConfigRevision, JobID: receipt.ID,
		Origin: origin, Replayed: replayed, Decisions: decisions,
		CreatedAt: receipt.CommittedAt, UpdatedAt: receipt.CommittedAt,
	}
}

// operationFromJob projects one durable client.config receipt row. The
// receipt params carry no secret material; digests stay unexposed.
func operationFromJob(row storedb.ListSettingsClientOperationsRow) (Operation, error) {
	params, err := storedb.DecodeClientConfigReceiptParams(row.Params)
	if err != nil {
		return Operation{}, err
	}
	receipt := client.ConfigReceipt{
		ID: row.ID, Revision: 1, RequestID: params.Scope.RequestID,
		ClientID: params.Scope.ClientID, ConfigRevision: params.ConfigRevision,
		CommittedAt: params.CommittedAt,
	}
	op := committedOperation(receipt, OriginSettingsDownloaders, false)
	// A receipt row exists only after the owner transaction committed, so
	// the job lifecycle state never downgrades an accepted save.
	switch row.State {
	case "reconciling":
		op.State, op.Effect = "reconciling", "unknown"
	case "failed", "review", "expired":
		op.State, op.Effect = "failed", "not_started"
	}
	op.Revision = row.Revision
	op.UpdatedAt = row.UpdatedAt
	return op, nil
}
