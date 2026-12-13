package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/interop"
)

// IndexersSyncService is the indexer reconcile capability. A service
// without it answers 503 recovering on these routes instead of a
// fabricated success (RootsSyncService precedent).

func indexersProblem(err error) error {
	var problem *Problem
	if errors.As(err, &problem) {
		return err
	}
	switch {
	case errors.Is(err, interop.ErrNotFound):
		return NewProblem(http.StatusNotFound, "resource_not_found")
	case errors.Is(err, interop.ErrConflict):
		return NewProblem(http.StatusConflict, "revision_conflict")
	case errors.Is(err, interop.ErrInvalid):
		return NewProblem(http.StatusBadRequest, "body_invalid")
	case errors.Is(err, interop.ErrUnsupported):
		return NewProblem(http.StatusUnprocessableEntity, "source_unsupported")
	}
	return interopProblem(err)
}

func (h *handlers) indexersSvc() (IndexersSyncService, error) {
	svc, ok := h.svc.(IndexersSyncService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return svc, nil
}

// indexersPreviewDTO is the wire preview: credential state is named
// as credential state, never as a secret member, and the planned row
// is not echoed (field changes carry the non-secret differences).
type indexersPreviewDTO struct {
	ID             string            `json:"id"`
	Revision       string            `json:"revision"`
	InstanceID     string            `json:"instanceId"`
	Mode           string            `json:"mode"`
	SnapshotDigest string            `json:"snapshotDigest"`
	Diffs          []indexersDiffDTO `json:"diffs"`
	ExpiresAt      string            `json:"expiresAt"`
	Complete       bool              `json:"complete"`
}

type indexersDiffDTO struct {
	SourceID              string                       `json:"sourceId"`
	Name                  string                       `json:"name"`
	IndexerKey            string                       `json:"indexerKey"`
	PolicyKey             string                       `json:"policyKey"`
	Baseline              *string                      `json:"baseline"`
	Local                 *string                      `json:"local"`
	Remote                *string                      `json:"remote"`
	Change                string                       `json:"change"`
	Action                string                       `json:"action"`
	Mapped                bool                         `json:"mapped"`
	Unmanaged             bool                         `json:"unmanaged"`
	LocalID               int64                        `json:"localId,omitempty"`
	LocalRevision         int64                        `json:"localRevision,omitempty"`
	CredentialRequired    bool                         `json:"credentialRequired,omitempty"`
	LocalCredentialState  string                       `json:"localCredentialState,omitempty"`
	RemoteCredentialState string                       `json:"remoteCredentialState,omitempty"`
	Unsupported           []string                     `json:"unsupported,omitempty"`
	Fields                []interop.IndexerFieldChange `json:"fields,omitempty"`
}

func indexersPreviewWire(p interop.IndexerPreview) indexersPreviewDTO {
	out := indexersPreviewDTO{ID: p.ID, Revision: p.Revision, InstanceID: p.InstanceID, Mode: p.Mode, SnapshotDigest: p.SnapshotDigest, ExpiresAt: p.ExpiresAt, Complete: p.Complete}
	for _, d := range p.Diffs {
		out.Diffs = append(out.Diffs, indexersDiffDTO{
			SourceID: d.SourceID, Name: d.Name, IndexerKey: d.IndexerKey, PolicyKey: d.PolicyKey,
			Baseline: d.Baseline, Local: d.Local, Remote: d.Remote, Change: d.Change, Action: d.Action,
			Mapped: d.Mapped, Unmanaged: d.Unmanaged, LocalID: d.LocalID, LocalRevision: d.LocalRevision,
			CredentialRequired: d.SecretRequired, LocalCredentialState: d.LocalSecretState,
			RemoteCredentialState: d.RemoteSecretState, Unsupported: d.Unsupported, Fields: d.Fields,
		})
	}
	return out
}

type previewInteropIndexersInput struct {
	Body interop.IndexerPreviewInput
}

type previewInteropIndexersOutput struct {
	Body indexersPreviewDTO
}

type executeInteropIndexersInput struct {
	Body interop.IndexerExecuteInput
}

type executeInteropIndexersOutput struct {
	Body interop.IndexerOperation
}

func (h *handlers) previewInteropIndexers(ctx context.Context, in *previewInteropIndexersInput) (*previewInteropIndexersOutput, error) {
	if _, err := interopActor(ctx); err != nil {
		return nil, err
	}
	svc, err := h.indexersSvc()
	if err != nil {
		return nil, err
	}
	preview, err := svc.InteropPreviewIndexersSync(ctx, actorFrom(ctx), in.Body)
	if err != nil {
		return nil, indexersProblem(err)
	}
	return &previewInteropIndexersOutput{Body: indexersPreviewWire(preview)}, nil
}

func (h *handlers) executeInteropIndexers(ctx context.Context, in *executeInteropIndexersInput) (*executeInteropIndexersOutput, error) {
	if _, err := interopActor(ctx); err != nil {
		return nil, err
	}
	svc, err := h.indexersSvc()
	if err != nil {
		return nil, err
	}
	op, err := svc.InteropExecuteIndexersSync(ctx, actorFrom(ctx), in.Body)
	if err != nil {
		return nil, indexersProblem(err)
	}
	return &executeInteropIndexersOutput{Body: op}, nil
}

func interopSyncIndexersOperations(h *handlers) []operation {
	base := map[int][]string{
		http.StatusBadRequest:            {"body_invalid", "query_invalid"},
		http.StatusUnauthorized:          {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:             {"forbidden"},
		http.StatusNotFound:              {"resource_not_found"},
		http.StatusConflict:              {"revision_conflict", "preview_stale"},
		http.StatusRequestEntityTooLarge: {"body_too_large"},
		http.StatusUnprocessableEntity:   {"validation_failed", "source_unsupported"},
		http.StatusServiceUnavailable:    {"recovering", "dependency_unavailable"},
	}
	return []operation{
		{
			op:       huma.Operation{OperationID: "previewInteropIndexers", Method: http.MethodPost, Path: Prefix + "/interop/sync/indexers/preview", Summary: "Preview indexer sync", Tags: []string{"interop"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.previewInteropIndexers) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: base,
		},
		{
			op:       huma.Operation{OperationID: "executeInteropIndexers", Method: http.MethodPost, Path: Prefix + "/interop/sync/indexers", Summary: "Execute indexer sync", Tags: []string{"interop"}, DefaultStatus: http.StatusAccepted, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.executeInteropIndexers) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: base,
		},
	}
}
