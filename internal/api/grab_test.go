package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/client"
	"github.com/ViktorsBaikers/Boxset/internal/grab"
	"github.com/ViktorsBaikers/Boxset/internal/indexer"
	"github.com/ViktorsBaikers/Boxset/internal/ingest"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
)

type grabFake struct {
	fakeService
	receipt grab.Receipt
	err     error
	request grab.Request
	view    grab.WorkView
	corr    grab.CorrectionBinding
	members []grab.CorrectionMember
}

func (f *grabFake) Grab(_ context.Context, _ auth.Actor, req grab.Request) (grab.Receipt, error) {
	f.request = req
	return f.receipt, f.err
}
func (f *grabFake) Reconcile(context.Context, auth.Actor, int64) (grab.Receipt, error) {
	return f.receipt, f.err
}
func (f *grabFake) SelectedWork(context.Context, int64) (grab.WorkView, error) {
	return f.view, f.err
}
func (f *grabFake) Remove(_ context.Context, _ auth.Actor, req grab.RemovalRequest) (grab.Receipt, error) {
	f.request = grab.Request{Execution: req.Execution, ClientID: "cinema"}
	return f.receipt, f.err
}
func (f *grabFake) RecordCorrection(_ context.Context, _ auth.Actor, binding grab.CorrectionBinding, members []grab.CorrectionMember) (int64, error) {
	f.corr, f.members = binding, members
	return 9, f.err
}
func (f *grabFake) Correction(context.Context, string, int64) (grab.CorrectionView, error) {
	return grab.CorrectionView{}, f.err
}

func TestGrab(t *testing.T) {
	ctx := auth.WithActor(t.Context(), auth.Actor{})
	input := GrabInput{
		ClientID: "cinema", ReleaseID: 1, ReleaseRevision: 1, SearchID: 2, QueryID: 3,
		ArtifactID: 4, ArtifactKind: "nzb", ReleaseKey: "rel-1", Title: "Dune 2021 1080p",
		Protocol: "usenet", Slots: []int64{1, 2}, ExecutionID: 5,
	}
	fake := &grabFake{receipt: grab.Receipt{SelectedWorkID: 7, IntentID: 8, SubmissionID: 9, State: "submitted"}}
	h := &handlers{svc: fake}
	out, err := h.grabRelease(ctx, &struct{ Body GrabInput }{Body: input})
	if err != nil || out.Body.Receipt.State != "submitted" {
		t.Fatalf("grab = %+v, %v", out, err)
	}
	if fake.request.ClientID != "cinema" || fake.request.Release.Protocol != client.ProtocolUsenet ||
		fake.request.Release.ID != 1 || len(fake.request.Slots) != 2 || fake.request.Execution.ID != 5 {
		t.Fatalf("request = %+v", fake.request)
	}

	fake.err = &grab.ReleaseExpiredError{Title: "Dune 2021 1080p (retained)"}
	input.Title = "Rewritten 2160p"
	_, err = h.grabRelease(ctx, &struct{ Body GrabInput }{Body: input})
	var problem *Problem
	if !errors.As(err, &problem) || problem.Status != http.StatusGone || problem.Code != "release_expired" {
		t.Fatalf("expired = %v", err)
	}
	if problem.Params["query"] != "Dune 2021 1080p (retained)" {
		t.Fatalf("expired params = %v, want the durable retained title", problem.Params)
	}

	fake.err = grab.ErrUnknownOutcome
	fake.receipt = grab.Receipt{SelectedWorkID: 7, State: "unknown"}
	out, err = h.grabRelease(ctx, &struct{ Body GrabInput }{Body: input})
	if err != nil || !out.Body.Reconciling || out.Body.Receipt.State != "unknown" {
		t.Fatalf("unknown = %+v, %v", out, err)
	}

	t.Run("refusals keep their typed status and code", func(t *testing.T) {
		cases := []struct {
			err    error
			status int
			code   string
			retry  string
		}{
			{grab.ErrArtifactUnavailable, http.StatusGone, "artifact_unavailable", ""},
			{indexer.ErrArtifactUnavailable, http.StatusGone, "artifact_unavailable", ""},
			{indexer.ErrReleaseRevisionGone, http.StatusGone, "artifact_unavailable", ""},
			{indexer.ErrArtifactInvalid, http.StatusUnprocessableEntity, "artifact_invalid", ""},
			{grab.ErrSpoolKind, http.StatusUnprocessableEntity, "artifact_invalid", ""},
			{&ingest.Error{Reason: "nzb_malformed"}, http.StatusUnprocessableEntity, "artifact_invalid", ""},
			{indexer.ErrArtifactRedirect, http.StatusBadGateway, "artifact_redirect_denied", ""},
			{indexer.ErrSourceNotFound, http.StatusNotFound, "source_not_found", ""},
			{indexer.ErrSourceDisabled, http.StatusConflict, "source_disabled", ""},
			{indexer.ErrSourceUnhealthy, http.StatusConflict, "source_unhealthy", ""},
			{client.ErrClientRejected, http.StatusBadGateway, "client_rejected", ""},
			{client.ErrSABRefused, http.StatusBadGateway, "client_rejected", ""},
			{auth.ErrSessionInvalid, http.StatusUnauthorized, "credential_invalid", ""},
			{auth.ErrForbidden, http.StatusForbidden, "forbidden", ""},
			{&outbound.Error{Reason: outbound.ReasonBudgetExhausted, Params: map[string]string{"retry_after_s": "3"}}, http.StatusTooManyRequests, "budget_exhausted", "3"},
			{&outbound.Error{Reason: outbound.ReasonQueueFull}, http.StatusServiceUnavailable, "queue_full", ""},
			{&outbound.Error{Reason: outbound.ReasonHostForbidden}, http.StatusMisdirectedRequest, "host_forbidden", ""},
		}
		for _, tc := range cases {
			err := grabProblem(tc.err)
			if !errors.As(err, &problem) || problem.Status != tc.status || problem.Code != tc.code {
				t.Fatalf("%v mapped to %v, want %d %s", tc.err, err, tc.status, tc.code)
			}
			var headers interface{ GetHeaders() http.Header }
			if tc.retry == "" {
				continue
			}
			if !errors.As(err, &headers) || headers.GetHeaders().Get("Retry-After") != tc.retry {
				t.Fatalf("%v carried no Retry-After %q: %v", tc.err, tc.retry, err)
			}
		}
	})

	t.Run("reconcile and remove reach their services", func(t *testing.T) {
		fake := &grabFake{receipt: grab.Receipt{SelectedWorkID: 7, State: "submitted"}}
		h := &handlers{svc: fake}
		reconciled, err := h.reconcileGrab(ctx, &struct {
			ID int64 `path:"id" minimum:"1"`
		}{ID: 7})
		if err != nil || reconciled.Body.Receipt.State != "submitted" {
			t.Fatalf("reconcile = %+v, %v", reconciled, err)
		}
		fake.err = grab.ErrIntentConflict
		if _, err := h.reconcileGrab(ctx, &struct {
			ID int64 `path:"id" minimum:"1"`
		}{ID: 7}); !errors.As(err, &problem) || problem.Status != http.StatusConflict || problem.Code != "grab_conflict" {
			t.Fatalf("reconcile conflict = %v", err)
		}
		if _, err := h.reconcileGrab(context.Background(), &struct {
			ID int64 `path:"id" minimum:"1"`
		}{ID: 7}); !errors.As(err, &problem) || problem.Status != http.StatusUnauthorized || problem.Code != "credential_invalid" {
			t.Fatalf("reconcile without an actor = %v", err)
		}
		fake.err = nil
		removed, err := h.removeSelected(ctx, &struct{ Body RemovalInput }{Body: RemovalInput{
			SelectedWorkID: 7, SlotID: 2, Effect: "record_only", ExecutionID: 5,
		}})
		if err != nil || removed.Body.Receipt.SelectedWorkID != 7 || fake.request.Execution.ID != 5 {
			t.Fatalf("remove = %+v request=%+v err=%v", removed, fake.request, err)
		}
		fake.err = grab.ErrRemovalConflict
		if _, err := h.removeSelected(ctx, &struct{ Body RemovalInput }{Body: RemovalInput{
			SelectedWorkID: 7, SlotID: 2, Effect: "record_and_payload", ExecutionID: 5,
		}}); !errors.As(err, &problem) || problem.Status != http.StatusConflict || problem.Code != "removal_conflict" {
			t.Fatalf("remove conflict = %v", err)
		}
		fake.err = grab.ErrMemberNotFound
		if _, err := h.removeSelected(ctx, &struct{ Body RemovalInput }{Body: RemovalInput{
			SelectedWorkID: 7, SlotID: 99, Effect: "record_only", ExecutionID: 5,
		}}); !errors.As(err, &problem) || problem.Status != http.StatusNotFound || problem.Code != "member_not_found" {
			t.Fatalf("missing removal member = %v", err)
		}
	})
}

func TestGrabCorrection(t *testing.T) {
	ctx := auth.WithActor(t.Context(), auth.Actor{})
	fake := &grabFake{}
	h := &handlers{svc: fake}
	in := CorrectionInput{
		Namespace: "removal", OperationID: 3, ExecutionID: 1, MemberDenominator: 2,
		PayloadSHA256: strings.Repeat("c", 64),
		Members: []CorrectionMember{
			{SlotID: 1, Outcome: "succeeded"},
			{SlotID: 2, Outcome: "remaining_fault", Evidence: "pending"},
		},
	}
	out, err := h.recordCorrection(ctx, &struct{ Body CorrectionInput }{Body: in})
	if err != nil || out.Body.ID != 9 {
		t.Fatalf("correction = %+v, %v", out, err)
	}
	if fake.corr.Namespace != "removal" || fake.corr.MemberDenominator != 2 || fake.corr.Execution.ID != 1 || len(fake.members) != 2 || fake.members[1].Outcome != "remaining_fault" {
		t.Fatalf("binding = %+v members = %+v", fake.corr, fake.members)
	}
}

func TestSelectedWork(t *testing.T) {
	fake := &grabFake{view: grab.WorkView{ID: 7, State: "submitted", Members: []grab.MemberView{{SlotID: 1, State: "admitted"}, {SlotID: 2, State: "pending"}}}}
	h := &handlers{svc: fake}
	out, err := h.selectedWork(t.Context(), &struct {
		ID int64 `path:"id" minimum:"1"`
	}{ID: 7})
	if err != nil || out.Body.State != "submitted" || len(out.Body.Members) != 2 {
		t.Fatalf("selected work = %+v, %v", out, err)
	}
}
