package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
)

// UpdateProblem codes the update operations map domain refusals onto.
var (
	ErrUpdateConflict    = errors.New("update revision conflict")
	ErrUpdateRequest     = errors.New("update request conflict")
	ErrUpdateBusy        = errors.New("update check busy")
	ErrUpdateRetired     = errors.New("update request retired")
	ErrUpdateInvalid     = errors.New("update input invalid")
	ErrUpdateUnavailable = errors.New("update unavailable")
	ErrUpdateForbidden   = errors.New("update forbidden")
	ErrUpdateNoService   = errors.New("update service unavailable")
)

// UpdateConflictError is a revision conflict carrying the resource's
// current decimal revision, disclosed only after authorization.
type UpdateConflictError struct{ CurrentRevision string }

func (e *UpdateConflictError) Error() string        { return ErrUpdateConflict.Error() }
func (e *UpdateConflictError) Is(target error) bool { return target == ErrUpdateConflict }

// UpdateStatus is the attributed, durable state of one update channel. New
// 64-bit values travel as canonical decimal strings, never numbers.
type UpdateStatus struct {
	InstallationID     string     `json:"installationId" doc:"The installation the status belongs to."`
	RestoreEpoch       string     `json:"restoreEpoch" pattern:"^[1-9][0-9]{0,18}$" doc:"Current restore epoch as a decimal string."`
	PermissionRevision string     `json:"permissionRevision" pattern:"^[1-9][0-9]{0,18}$" doc:"Current permission revision as a decimal string."`
	Revision           string     `json:"revision" pattern:"^[1-9][0-9]{0,18}$" doc:"Channel revision as a decimal string."`
	CurrentVersion     string     `json:"currentVersion" maxLength:"64" doc:"The running version."`
	Channel            string     `json:"channel" enum:"stable,edge"`
	State              string     `json:"state" enum:"unchecked,checking,current,available,stale,unavailable,error"`
	Source             string     `json:"source" enum:"github_releases,main_image"`
	AvailableVersion   string     `json:"availableVersion,omitempty" maxLength:"64"`
	CheckedAt          *time.Time `json:"checkedAt,omitempty" format:"date-time" doc:"When the last completed check finished, UTC."`
	SourceRevision     string     `json:"sourceRevision,omitempty" maxLength:"128" doc:"Opaque provider revision or digest reference."`
	ReasonCode         string     `json:"reasonCode,omitempty" pattern:"^[a-z_]{1,64}$"`
}

// UpdateCheck is the check mutation body. Authority never travels in it:
// the actor, installation and epoch come from the current credential.
type UpdateCheck struct {
	Channel          string `json:"channel" enum:"stable,edge"`
	RequestID        string `json:"requestId" pattern:"^[0-9a-f]{32}$"`
	RestoreEpoch     string `json:"restoreEpoch" pattern:"^[1-9][0-9]{0,18}$"`
	ExpectedRevision string `json:"expectedRevision" pattern:"^[1-9][0-9]{0,18}$"`
}

// UpdateService is the update-check capability. A composition without it
// answers recovering, never a fabricated version.
type UpdateService interface {
	ReadUpdate(ctx context.Context, channel string) (UpdateStatus, error)
	CheckUpdate(ctx context.Context, check UpdateCheck) (UpdateStatus, error)
}

type updateReadInput struct {
	Channel string `query:"channel" enum:"stable,edge" doc:"Update channel; stable when omitted."`
}
type updateReadOutput struct {
	Body UpdateStatus
}
type updateCheckInput struct {
	Body UpdateCheck
}
type updateCheckOutput struct {
	Body UpdateStatus
}

func updateProblem(err error) error {
	var conflict *UpdateConflictError
	if errors.As(err, &conflict) {
		p := NewProblem(http.StatusConflict, "revision_conflict")
		p.CurrentResourceRevision = conflict.CurrentRevision
		return p
	}
	switch {
	case errors.Is(err, ErrUpdateForbidden), errors.Is(err, auth.ErrForbidden):
		return NewProblem(http.StatusForbidden, "forbidden")
	case errors.Is(err, ErrUpdateConflict):
		return NewProblem(http.StatusConflict, "revision_conflict")
	case errors.Is(err, ErrUpdateRequest):
		return NewProblem(http.StatusConflict, "idempotency_conflict")
	case errors.Is(err, ErrUpdateBusy):
		return NewProblem(http.StatusTooManyRequests, "update_busy")
	case errors.Is(err, ErrUpdateRetired):
		return NewProblem(http.StatusGone, "request_retired")
	case errors.Is(err, ErrUpdateInvalid):
		return NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	case errors.Is(err, ErrUpdateNoService):
		return NewProblem(http.StatusServiceUnavailable, "recovering")
	default:
		return NewProblem(http.StatusInternalServerError, "internal_error")
	}
}

func (h *handlers) readUpdate(ctx context.Context, in *updateReadInput) (*updateReadOutput, error) {
	svc, ok := h.svc.(UpdateService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	channel := in.Channel
	if channel == "" {
		channel = "stable"
	}
	st, err := svc.ReadUpdate(ctx, channel)
	if err != nil {
		return nil, updateProblem(err)
	}
	return &updateReadOutput{Body: st}, nil
}

func (h *handlers) checkUpdate(ctx context.Context, in *updateCheckInput) (*updateCheckOutput, error) {
	svc, ok := h.svc.(UpdateService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	st, err := svc.CheckUpdate(ctx, in.Body)
	if err != nil {
		return nil, updateProblem(err)
	}
	return &updateCheckOutput{Body: st}, nil
}

func updateOperations(h *handlers) []operation {
	readErrors := map[int][]string{
		http.StatusBadRequest:          {"secret_in_url"},
		http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:           {"forbidden"},
		http.StatusUnprocessableEntity: {"validation_failed"},
		http.StatusServiceUnavailable:  {"draining", "recovering"},
	}
	checkErrors := operationErrors(readErrors, map[int][]string{
		http.StatusBadRequest:            {"body_invalid"},
		http.StatusForbidden:             {"cross_origin_denied"},
		http.StatusConflict:              {"revision_conflict", "idempotency_conflict"},
		http.StatusGone:                  {"request_retired"},
		http.StatusRequestEntityTooLarge: {"body_too_large"},
		http.StatusTooManyRequests:       {"update_busy"},
	})
	return []operation{
		{
			op:       huma.Operation{OperationID: "getUpdate", Method: http.MethodGet, Path: Prefix + "/system/updates", Summary: "Read one update channel status", Tags: []string{"system"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.readUpdate) }, class: ClassPrincipal, right: auth.RightStatusRead,
			errors: readErrors,
		},
		{
			op:       huma.Operation{OperationID: "checkUpdate", Method: http.MethodPost, Path: Prefix + "/system/updates/check", Summary: "Run one attributed update check", Tags: []string{"system"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.checkUpdate) }, class: ClassPrincipal, right: auth.RightProvidersManage,
			errors: checkErrors,
		},
	}
}
