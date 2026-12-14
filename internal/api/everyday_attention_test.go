package api

import (
	"context"
	"errors"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

type attentionServiceDouble struct {
	fakeService
}

func (attentionServiceDouble) EverydayHealthObservations(context.Context, auth.Actor, library.EverydayHealthObservationQuery) (library.EverydayHealthObservationPage, error) {
	op := library.EverydayAttentionWorkRef{OperationNamespace: "fileplace.file_operation", OperationID: 42, OperationRevision: 1}
	cause := library.EverydayCause{ID: "root:fileplace.file_operation:7", Revision: 1, Verification: "verified", Producer: "root", ResourceID: "fileplace.file_operation", EvidenceRevision: 7, ConditionCode: "root", ObservedAt: 1000, AffectedCount: 2}
	return library.EverydayHealthObservationPage{Items: []library.EverydayHealthObservation{{
		CheckID: "root", Producer: "fileplace.file_operation",
		ResourceID: "fileplace.file_operation:42", ResourceRevision: 10,
		EvidenceRevision: 7, State: "pending", ReasonCode: "root", Attempts: 1,
		Cause: &cause, Operation: &op,
		Remedies: []library.EverydayAttentionRemedy{{ID: "recheck_root", Kind: "recheck_root", State: "supported", CauseID: cause.ID, CauseRevision: 1, EvidenceRevision: 7}},
	}}}, nil
}

func (attentionServiceDouble) EverydayCauses(context.Context, auth.Actor, library.EverydayCauseQuery) (library.EverydayCausePage, error) {
	return library.EverydayCausePage{Items: []library.EverydayCause{{
		ID: "root:fileplace.file_operation:7", Producer: "root",
		AffectedCount: 2, Verification: "verified",
	}}}, nil
}

func (attentionServiceDouble) EverydayCauseWork(_ context.Context, _ auth.Actor, q library.EverydayCauseWorkQuery) (library.EverydayCauseWorkPage, error) {
	return library.EverydayCauseWorkPage{
		Cause: library.EverydayCause{ID: q.CauseID, AffectedCount: 2},
		Items: []library.EverydayCauseWorkRow{{
			Operation:           library.EverydayAttentionWorkRef{OperationNamespace: "fileplace.file_operation", OperationID: 42},
			EvidenceRevision:    7,
			EnvironmentRevision: 10,
			State:               "pending",
		}},
	}, nil
}

func everydayAttentionContext() context.Context {
	return auth.WithActor(auth.WithPrincipal(context.Background(), auth.Principal{Rights: []string{auth.RightLibraryRead, auth.RightLibraryManage}}), auth.Actor{})
}

func TestListEverydayAttentionThroughService(t *testing.T) {
	h := &handlers{svc: attentionServiceDouble{}}
	ctx := everydayAttentionContext()
	out, err := h.listEverydayHealthObservations(ctx, &EverydayHealthObservationsInput{Limit: 50})
	if err != nil {
		t.Fatalf("observations: %v", err)
	}
	if len(out.Body.Items) != 1 || out.Body.Items[0].Cause == nil || out.Body.Items[0].Cause.AffectedCount != 2 {
		t.Fatalf("observation body = %+v", out.Body)
	}
	causes, err := h.listEverydayCauses(ctx, &EverydayCausesInput{Limit: 50})
	if err != nil || len(causes.Body.Items) != 1 {
		t.Fatalf("causes = %+v err=%v", causes, err)
	}
	work, err := h.listEverydayCauseWork(ctx, &EverydayCauseWorkInput{ID: "root:fileplace.file_operation:7", Limit: 50})
	if err != nil || len(work.Body.Items) != 1 || work.Body.Items[0].Operation.OperationID != 42 {
		t.Fatalf("cause work = %+v err=%v", work, err)
	}
}

func TestListEverydayAttentionWithoutServiceRefuses(t *testing.T) {
	h := &handlers{svc: fakeService{}}
	ctx := everydayAttentionContext()
	_, err := h.listEverydayHealthObservations(ctx, &EverydayHealthObservationsInput{Limit: 50})
	var problem *Problem
	if !errors.As(err, &problem) || problem.Code != "recovering" {
		t.Fatalf("unattached attention err = %v, want 503 recovering", err)
	}
}
