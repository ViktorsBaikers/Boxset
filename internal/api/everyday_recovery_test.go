package api

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

type everydayCorrectionFake struct {
	fakeService
	result library.EverydayCorrectionResult
	err    error
	gotReq library.EverydayCorrectionRequest
}

func (f *everydayCorrectionFake) CorrectEveryday(_ context.Context, _ auth.Actor, req library.EverydayCorrectionRequest) (library.EverydayCorrectionResult, error) {
	f.gotReq = req
	return f.result, f.err
}

func (f *everydayCorrectionFake) EverydayCorrection(_ context.Context, _ auth.Actor, namespace string, operationID, correctionID int64) (library.EverydayCorrectionInspection, error) {
	if f.err != nil {
		return library.EverydayCorrectionInspection{}, f.err
	}
	latest := f.result
	return library.EverydayCorrectionInspection{
		OperationNamespace: namespace, OperationID: operationID,
		LatestAcceptedCorrection: &latest,
		Attempts:                 []library.EverydayCorrectionResult{f.result},
	}, nil
}

func TestEverydayCorrectionHandlers(t *testing.T) {
	svc := &everydayCorrectionFake{result: library.EverydayCorrectionResult{
		OperationNamespace: "fileplace.file_operation", OperationID: 42, CorrectionID: 1,
		BlockerKind: "root", State: "reserved", DueAt: 1001, Charged: true, NextAction: "retry_affected",
	}}
	h := &handlers{svc: svc}
	req := library.EverydayCorrectionRequest{
		RequestID: "0123456789abcdef0123456789abcdef", RemedyID: "recheck_root",
		OperationNamespace: "fileplace.file_operation", OperationID: 42,
		ExpectedEvidenceRevision: 7, ExpectedEnvironmentRevision: 10,
	}
	ctx := auth.WithActor(t.Context(), auth.Actor{})
	ctx = auth.WithPrincipal(ctx, auth.Principal{Rights: []string{auth.RightLibraryRead, auth.RightLibraryManage}})

	out, err := h.correctEverydayWork(ctx, &CorrectEverydayInput{Body: req})
	if err != nil || !out.Body.Charged || svc.gotReq.OperationID != 42 {
		t.Fatalf("correct = %+v err=%v", out, err)
	}
	insp, err := h.getEverydayCorrection(ctx, &EverydayCorrectionInput{ID: 42, OperationNamespace: "fileplace.file_operation"})
	if err != nil || insp.Body.LatestAcceptedCorrection == nil || insp.Body.LatestAcceptedCorrection.CorrectionID != 1 {
		t.Fatalf("inspect = %+v err=%v", insp, err)
	}

	// Unsupported remedy is visible, never routed to success.
	svc.err = library.ErrEverydayUnsupported
	_, err = h.correctEverydayWork(ctx, &CorrectEverydayInput{Body: req})
	var problem *Problem
	if !errors.As(err, &problem) || problem.Status != http.StatusUnprocessableEntity || problem.Code != "unsupported_action" {
		t.Fatalf("unsupported err = %v, want 422 unsupported_action", err)
	}
	// Missing composition refuses recovering, never empty success.
	h = &handlers{svc: fakeService{}}
	_, err = h.correctEverydayWork(ctx, &CorrectEverydayInput{Body: req})
	if !errors.As(err, &problem) || problem.Status != http.StatusServiceUnavailable {
		t.Fatalf("missing service err = %v, want 503", err)
	}
	// No principal refuses before the service is called.
	h = &handlers{svc: svc}
	svc.err = nil
	if _, err := h.correctEverydayWork(t.Context(), &CorrectEverydayInput{Body: req}); err == nil {
		t.Fatal("unauthenticated correct answered")
	}
}
