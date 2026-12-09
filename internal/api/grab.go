package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/client"
	"github.com/ViktorsBaikers/Boxset/internal/grab"
	"github.com/ViktorsBaikers/Boxset/internal/indexer"
	"github.com/ViktorsBaikers/Boxset/internal/ingest"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
)

// The grab surface: interactive search, the grab that commits its intent before
// any client add, the selected work a queue reader inspects, removal and
// correction. The operations are registered by the milestone that publishes the
// generated contract; these handlers are the typed domain boundary it reuses.

// ReleaseSearchInput is one finite per-indexer interactive search.
type ReleaseSearchInput struct {
	IndexerID int64  `json:"indexerId" minimum:"1"`
	Query     string `json:"query" minLength:"1" maxLength:"512"`
}

// ReleaseSearchResult is one source's admitted search answer. The releases are
// the canonical retained values; a per-indexer failure never hides another source.
type ReleaseSearchResult struct {
	IndexerID int64             `json:"indexerId" minimum:"1"`
	State     string            `json:"state" enum:"complete,unavailable"`
	Releases  []indexer.Release `json:"releases" maxItems:"500"`
}

// releaseSearchLimit is the P-04 page maximum: one answer carries at most the
// first 500 releases in the source's ranked order.
const releaseSearchLimit = 500

func rankedReleases(releases []indexer.Release) []indexer.Release {
	if len(releases) > releaseSearchLimit {
		return releases[:releaseSearchLimit]
	}
	return releases
}

// SearchService is the configured-source search capability.
type SearchService interface {
	SearchIndexer(context.Context, int64, string) (indexer.RSSResult, error)
}

// GrabInput is one accepted grab request. Identity comes from the request's
// authenticated actor, never from the body; executionId only names the durable
// operation the server rechecks.
type GrabInput struct {
	ClientID        string  `json:"clientId" minLength:"1" maxLength:"128"`
	ReleaseID       int64   `json:"releaseId" minimum:"1"`
	ReleaseRevision int64   `json:"releaseRevision" minimum:"1"`
	SearchID        int64   `json:"searchId" minimum:"1"`
	QueryID         int64   `json:"queryId" minimum:"1"`
	ArtifactID      int64   `json:"artifactId" minimum:"1"`
	ArtifactKind    string  `json:"artifactKind" enum:"torrent,nzb,magnet"`
	ReleaseKey      string  `json:"releaseKey" minLength:"1" maxLength:"256"`
	Title           string  `json:"title" minLength:"1" maxLength:"4096"`
	Protocol        string  `json:"protocol" enum:"torrent,usenet"`
	Slots           []int64 `json:"slots" minItems:"1" maxItems:"64"`
	ExecutionID     int64   `json:"executionId" minimum:"1"`
}

func (in GrabInput) request() grab.Request {
	protocol := client.Protocol(in.Protocol)
	return grab.Request{
		Execution: grab.Execution{ID: in.ExecutionID},
		ClientID:  in.ClientID,
		Release: grab.Release{
			ID: indexer.ReleaseID(in.ReleaseID), Revision: in.ReleaseRevision,
			SearchID: indexer.SearchID(in.SearchID), QueryID: indexer.QueryID(in.QueryID),
			ArtifactID: in.ArtifactID, ArtifactKind: in.ArtifactKind, Key: in.ReleaseKey,
			Title: in.Title, Protocol: protocol,
		},
		Slots: in.Slots,
	}
}

// GrabResult is the accepted receipt. Reconciling marks an unknown client
// outcome whose submission is reconciled by Locate, never resent.
type GrabResult struct {
	Receipt     grab.Receipt `json:"receipt"`
	Reconciling bool         `json:"reconciling,omitempty"`
	ReSearch    string       `json:"reSearch,omitempty"`
}

type GrabOutput struct {
	Body GrabResult
}

// GrabService is the grab capability the composition attaches.
type GrabService interface {
	Grab(context.Context, auth.Actor, grab.Request) (grab.Receipt, error)
	Reconcile(context.Context, auth.Actor, int64) (grab.Receipt, error)
	SelectedWork(context.Context, int64) (grab.WorkView, error)
	Remove(context.Context, auth.Actor, grab.RemovalRequest) (grab.Receipt, error)
	RecordCorrection(context.Context, auth.Actor, grab.CorrectionBinding, []grab.CorrectionMember) (int64, error)
	Correction(context.Context, string, int64) (grab.CorrectionView, error)
}

func (h *handlers) searchReleases(ctx context.Context, in *struct{ Body ReleaseSearchInput }) (*struct{ Body ReleaseSearchResult }, error) {
	svc, ok := h.svc.(SearchService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	result, err := svc.SearchIndexer(ctx, in.Body.IndexerID, in.Body.Query)
	if err != nil {
		// A refused budget or a full queue is the query's answer, not this
		// source's own unavailability: it keeps the route's published status.
		var refusal *outbound.Error
		if errors.As(err, &refusal) && (refusal.Reason == outbound.ReasonBudgetExhausted || refusal.Reason == outbound.ReasonQueueFull) {
			return nil, grabProblem(err)
		}
		// A malformed feed is this source's own unavailable state; another
		// source's search still answers.
		if result.State == "unavailable" || sourceUnavailable(err) {
			return &struct{ Body ReleaseSearchResult }{Body: ReleaseSearchResult{IndexerID: in.Body.IndexerID, State: "unavailable", Releases: rankedReleases(result.Releases)}}, nil
		}
		return nil, grabProblem(err)
	}
	return &struct{ Body ReleaseSearchResult }{Body: ReleaseSearchResult{IndexerID: in.Body.IndexerID, State: result.State, Releases: rankedReleases(result.Releases)}}, nil
}

// sourceUnavailable reports one source's own refusal: a feed that decoded to
// nothing usable. A spent budget or full queue is refused by the route instead.
func sourceUnavailable(err error) bool {
	return errors.Is(err, indexer.ErrTestFailed)
}

func (h *handlers) grabRelease(ctx context.Context, in *struct{ Body GrabInput }) (*GrabOutput, error) {
	svc, ok := h.svc.(GrabService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return nil, NewProblem(http.StatusUnauthorized, "credential_invalid")
	}
	receipt, err := svc.Grab(ctx, actor, in.Body.request())
	if err != nil {
		var expired *grab.ReleaseExpiredError
		if errors.As(err, &expired) {
			problem := NewProblem(http.StatusGone, "release_expired")
			// The targeted re-search names the durable retained title, never a
			// request field a caller could rewrite.
			problem.Params = ProblemParams{"query": expired.Title}
			return nil, problem
		}
		if errors.Is(err, grab.ErrUnknownOutcome) {
			return &GrabOutput{Body: GrabResult{Receipt: receipt, Reconciling: true}}, nil
		}
		return nil, grabProblem(err)
	}
	return &GrabOutput{Body: GrabResult{Receipt: receipt}}, nil
}

func (h *handlers) reconcileGrab(ctx context.Context, in *struct {
	ID int64 `path:"id" minimum:"1"`
}) (*GrabOutput, error) {
	svc, ok := h.svc.(GrabService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return nil, NewProblem(http.StatusUnauthorized, "credential_invalid")
	}
	receipt, err := svc.Reconcile(ctx, actor, in.ID)
	if err != nil {
		return nil, grabProblem(err)
	}
	return &GrabOutput{Body: GrabResult{Receipt: receipt}}, nil
}

func (h *handlers) selectedWork(ctx context.Context, in *struct {
	ID int64 `path:"id" minimum:"1"`
}) (*struct{ Body grab.WorkView }, error) {
	svc, ok := h.svc.(GrabService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	view, err := svc.SelectedWork(ctx, in.ID)
	if err != nil {
		return nil, grabProblem(err)
	}
	return &struct{ Body grab.WorkView }{Body: view}, nil
}

// RemovalInput is one explicit removal of one selected member. Identity is the
// request's authenticated actor; executionId names the durable operation only.
type RemovalInput struct {
	SelectedWorkID int64  `json:"selectedWorkId" minimum:"1"`
	SlotID         int64  `json:"slotId" minimum:"1"`
	Effect         string `json:"effect" enum:"record_only,record_and_payload"`
	ExecutionID    int64  `json:"executionId" minimum:"1"`
}

func (h *handlers) removeSelected(ctx context.Context, in *struct{ Body RemovalInput }) (*GrabOutput, error) {
	svc, ok := h.svc.(GrabService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return nil, NewProblem(http.StatusUnauthorized, "credential_invalid")
	}
	receipt, err := svc.Remove(ctx, actor, grab.RemovalRequest{
		SelectedWorkID: in.Body.SelectedWorkID, SlotID: in.Body.SlotID, Effect: in.Body.Effect,
		Execution: grab.Execution{ID: in.Body.ExecutionID},
	})
	if err != nil {
		return nil, grabProblem(err)
	}
	return &GrabOutput{Body: GrabResult{Receipt: receipt}}, nil
}

// CorrectionInput is one accepted correction of a grab or removal operation.
// Identity is the request's authenticated actor; executionId names the durable
// operation only.
type CorrectionInput struct {
	Namespace         string             `json:"namespace" enum:"grab,removal"`
	OperationID       int64              `json:"operationId" minimum:"1"`
	ExecutionID       int64              `json:"executionId" minimum:"1"`
	MemberDenominator int64              `json:"memberDenominator" minimum:"1"`
	PayloadSHA256     string             `json:"payloadSha256" pattern:"^[0-9a-f]{64}$"`
	Members           []CorrectionMember `json:"members" minItems:"1" maxItems:"500"`
}

// CorrectionMember is one member's observed correction outcome.
type CorrectionMember struct {
	SlotID   int64  `json:"slotId" minimum:"1"`
	Outcome  string `json:"outcome" enum:"succeeded,failed,remaining_fault,reconciling"`
	Evidence string `json:"evidence" maxLength:"4096"`
}

func (h *handlers) recordCorrection(ctx context.Context, in *struct{ Body CorrectionInput }) (*struct {
	Body struct {
		ID int64 `json:"id" minimum:"1"`
	}
}, error) {
	svc, ok := h.svc.(GrabService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return nil, NewProblem(http.StatusUnauthorized, "credential_invalid")
	}
	members := make([]grab.CorrectionMember, 0, len(in.Body.Members))
	for _, member := range in.Body.Members {
		members = append(members, grab.CorrectionMember{SlotID: member.SlotID, Outcome: member.Outcome, Evidence: member.Evidence})
	}
	id, err := svc.RecordCorrection(ctx, actor, grab.CorrectionBinding{
		Namespace: in.Body.Namespace, OperationID: in.Body.OperationID,
		Execution:         grab.Execution{ID: in.Body.ExecutionID},
		MemberDenominator: in.Body.MemberDenominator, PayloadSHA256: in.Body.PayloadSHA256,
	}, members)
	if err != nil {
		return nil, grabProblem(err)
	}
	out := &struct {
		Body struct {
			ID int64 `json:"id" minimum:"1"`
		}
	}{}
	out.Body.ID = id
	return out, nil
}

// grabProblem maps the grab owner's refusals to their documented problems.
func grabProblem(err error) error {
	var problem *Problem
	if errors.As(err, &problem) {
		return err
	}
	switch {
	case errors.Is(err, auth.ErrSessionInvalid):
		return NewProblem(http.StatusUnauthorized, "credential_invalid")
	case errors.Is(err, auth.ErrForbidden):
		return NewProblem(http.StatusForbidden, "forbidden")
	case errors.Is(err, grab.ErrReleaseExpired):
		return NewProblem(http.StatusGone, "release_expired")
	case errors.Is(err, grab.ErrReleaseBlocked):
		return NewProblem(http.StatusConflict, "release_blocked")
	case errors.Is(err, grab.ErrInvalidRequest):
		return NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	case errors.Is(err, grab.ErrIntentConflict):
		return NewProblem(http.StatusConflict, "grab_conflict")
	case errors.Is(err, grab.ErrRemovalConflict):
		return NewProblem(http.StatusConflict, "removal_conflict")
	case errors.Is(err, grab.ErrCorrectionConflict):
		return NewProblem(http.StatusConflict, "correction_conflict")
	case errors.Is(err, grab.ErrUnknownOutcome):
		return NewProblem(http.StatusConflict, "grab_unknown_outcome")
	case errors.Is(err, grab.ErrMemberNotFound):
		return NewProblem(http.StatusNotFound, "member_not_found")
	case errors.Is(err, grab.ErrArtifactUnavailable),
		errors.Is(err, indexer.ErrArtifactUnavailable),
		errors.Is(err, indexer.ErrReleaseRevisionGone):
		return NewProblem(http.StatusGone, "artifact_unavailable")
	case errors.Is(err, indexer.ErrArtifactInvalid), errors.Is(err, indexer.ErrArtifactSinkRequired),
		errors.Is(err, grab.ErrSpoolKind), errors.Is(err, grab.ErrSpoolChanged):
		return NewProblem(http.StatusUnprocessableEntity, "artifact_invalid")
	case errors.Is(err, indexer.ErrArtifactRedirect):
		return NewProblem(http.StatusBadGateway, "artifact_redirect_denied")
	case errors.Is(err, indexer.ErrSourceNotFound):
		return NewProblem(http.StatusNotFound, "source_not_found")
	case errors.Is(err, indexer.ErrSourceDisabled):
		return NewProblem(http.StatusConflict, "source_disabled")
	case errors.Is(err, indexer.ErrSourceUnhealthy):
		return NewProblem(http.StatusConflict, "source_unhealthy")
	case errors.Is(err, client.ErrClientRejected), errors.Is(err, client.ErrSABRefused),
		errors.Is(err, client.ErrArtifactBoundary):
		return NewProblem(http.StatusBadGateway, "client_rejected")
	}
	var transport *outbound.Error
	if errors.As(err, &transport) {
		switch transport.Reason {
		case outbound.ReasonBudgetExhausted:
			return WithRetryAfter(NewProblem(http.StatusTooManyRequests, transport.Reason), transportRetryAfter(transport))
		case outbound.ReasonQueueFull:
			return NewProblem(http.StatusServiceUnavailable, transport.Reason)
		case outbound.ReasonHostForbidden:
			return NewProblem(http.StatusMisdirectedRequest, transport.Reason)
		}
	}
	var refused *ingest.Error
	if errors.As(err, &refused) {
		return NewProblem(http.StatusUnprocessableEntity, "artifact_invalid")
	}
	return NewProblem(http.StatusInternalServerError, "internal_error")
}

// transportRetryAfter is the wait an outbound refusal asks for: the peer's own
// guidance when its parameters carry it, one second otherwise.
func transportRetryAfter(refused *outbound.Error) int {
	if seconds, err := strconv.Atoi(refused.Params["retry_after_s"]); err == nil && seconds >= 1 {
		return seconds
	}
	return 1
}
