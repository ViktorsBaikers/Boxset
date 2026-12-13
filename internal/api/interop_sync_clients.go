package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/interop"
)

// ClientsSyncService is the download-client reconcile capability. A
// service without it answers 503 recovering on these routes instead
// of a fabricated success (IndexersSyncService precedent).

func clientsProblem(err error) error {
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

func (h *handlers) clientsSvc() (ClientsSyncService, error) {
	svc, ok := h.svc.(ClientsSyncService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return svc, nil
}

// clientsPreviewDTO is the wire preview: credential state is named
// as credential state, never as a secret member, the category is
// never present as a field, and the planned row is not echoed (field
// changes carry the non-secret differences).
type clientsPreviewDTO struct {
	ID             string           `json:"id"`
	Revision       string           `json:"revision"`
	InstanceID     string           `json:"instanceId"`
	Mode           string           `json:"mode"`
	SnapshotDigest string           `json:"snapshotDigest"`
	Diffs          []clientsDiffDTO `json:"diffs"`
	ExpiresAt      string           `json:"expiresAt"`
	Complete       bool             `json:"complete"`
}

type clientsDiffDTO struct {
	SourceID           string                      `json:"sourceId"`
	Name               string                      `json:"name"`
	ClientKey          string                      `json:"clientKey"`
	PolicyKey          string                      `json:"policyKey"`
	Baseline           *string                     `json:"baseline"`
	Local              *string                     `json:"local"`
	Remote             *string                     `json:"remote"`
	Change             string                      `json:"change"`
	Action             string                      `json:"action"`
	Mapped             bool                        `json:"mapped"`
	Unmanaged          bool                        `json:"unmanaged"`
	LocalID            string                      `json:"localId,omitempty"`
	LocalRevision      int64                       `json:"localRevision,omitempty"`
	CategoryBearing    bool                        `json:"categoryBearing,omitempty"`
	CategoryBlock      string                      `json:"categoryBlock,omitempty"`
	CredentialRequired bool                        `json:"credentialRequired,omitempty"`
	LocalCredentials   []interop.ClientSecretState `json:"localCredentials,omitempty"`
	RemoteCredentials  []interop.ClientSecretState `json:"remoteCredentials,omitempty"`
	Unsupported        []string                    `json:"unsupported,omitempty"`
	Fields             []interop.ClientFieldChange `json:"fields,omitempty"`
}

func clientsPreviewWire(p interop.ClientPreview) clientsPreviewDTO {
	out := clientsPreviewDTO{ID: p.ID, Revision: p.Revision, InstanceID: p.InstanceID, Mode: p.Mode, SnapshotDigest: p.SnapshotDigest, ExpiresAt: p.ExpiresAt, Complete: p.Complete}
	for _, d := range p.Diffs {
		out.Diffs = append(out.Diffs, clientsDiffDTO{
			SourceID: d.SourceID, Name: d.Name, ClientKey: d.ClientKey, PolicyKey: d.PolicyKey,
			Baseline: d.Baseline, Local: d.Local, Remote: d.Remote, Change: d.Change, Action: d.Action,
			Mapped: d.Mapped, Unmanaged: d.Unmanaged, LocalID: d.LocalID, LocalRevision: d.LocalRevision,
			CategoryBearing: d.CategoryBearing, CategoryBlock: d.CategoryBlock,
			CredentialRequired: d.SecretRequired, LocalCredentials: d.LocalSecrets, RemoteCredentials: d.RemoteSecrets,
			Unsupported: d.Unsupported, Fields: d.Fields,
		})
	}
	return out
}

type previewInteropClientsInput struct {
	Body interop.ClientPreviewInput
}

type previewInteropClientsOutput struct {
	Body clientsPreviewDTO
}

type executeInteropClientsInput struct {
	Body interop.ClientExecuteInput
}

type executeInteropClientsOutput struct {
	Body interop.ClientOperation
}

func (h *handlers) previewInteropClients(ctx context.Context, in *previewInteropClientsInput) (*previewInteropClientsOutput, error) {
	if _, err := interopActor(ctx); err != nil {
		return nil, err
	}
	svc, err := h.clientsSvc()
	if err != nil {
		return nil, err
	}
	preview, err := svc.InteropPreviewClientsSync(ctx, actorFrom(ctx), in.Body)
	if err != nil {
		return nil, clientsProblem(err)
	}
	return &previewInteropClientsOutput{Body: clientsPreviewWire(preview)}, nil
}

func (h *handlers) executeInteropClients(ctx context.Context, in *executeInteropClientsInput) (*executeInteropClientsOutput, error) {
	if _, err := interopActor(ctx); err != nil {
		return nil, err
	}
	svc, err := h.clientsSvc()
	if err != nil {
		return nil, err
	}
	op, err := svc.InteropExecuteClientsSync(ctx, actorFrom(ctx), in.Body)
	if err != nil {
		return nil, clientsProblem(err)
	}
	return &executeInteropClientsOutput{Body: op}, nil
}

func interopSyncClientsOperations(h *handlers) []operation {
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
			op:       huma.Operation{OperationID: "previewInteropClients", Method: http.MethodPost, Path: Prefix + "/interop/sync/clients/preview", Summary: "Preview download-client sync", Tags: []string{"interop"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.previewInteropClients) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: base,
		},
		{
			op:       huma.Operation{OperationID: "executeInteropClients", Method: http.MethodPost, Path: Prefix + "/interop/sync/clients", Summary: "Execute download-client sync", Tags: []string{"interop"}, DefaultStatus: http.StatusAccepted, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.executeInteropClients) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: base,
		},
	}
}
