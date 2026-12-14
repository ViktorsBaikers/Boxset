package api

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

type everydayMatchingFake struct {
	fakeService
	result library.EverydayCorrectionResult
	err    error
	gotReq library.EverydayCorrectionRequest
}

func (f *everydayMatchingFake) CorrectEverydayMatching(_ context.Context, _ auth.Actor, req library.EverydayCorrectionRequest) (library.EverydayCorrectionResult, error) {
	f.gotReq = req
	return f.result, f.err
}

func TestEverydayMatchingHandler(t *testing.T) {
	svc := &everydayMatchingFake{result: library.EverydayCorrectionResult{
		OperationNamespace: "fileplace.file_operation", OperationID: 42, CorrectionID: 1,
		BlockerKind: "identity", EvidenceRevision: 8, State: "reserved", DueAt: 1001, Charged: true, NextAction: "retry_affected",
	}}
	h := &handlers{svc: svc}
	req := library.EverydayCorrectionRequest{
		RequestID: "0123456789abcdef0123456789abcdef", RemedyID: "retry_matching",
		OperationNamespace: "fileplace.file_operation", OperationID: 42,
		ExpectedEvidenceRevision: 8, ExpectedEnvironmentRevision: 10,
	}
	ctx := auth.WithActor(t.Context(), auth.Actor{})
	ctx = auth.WithPrincipal(ctx, auth.Principal{Rights: []string{auth.RightLibraryRead, auth.RightLibraryManage}})

	out, err := h.correctEverydayMatching(ctx, &CorrectEverydayMatchingInput{Body: req})
	if err != nil || !out.Body.Charged || out.Body.BlockerKind != "identity" || svc.gotReq.ExpectedEvidenceRevision != 8 {
		t.Fatalf("correct matching = %+v err=%v", out, err)
	}

	// Obsolete evidence conflicts; unsupported remedies stay visible.
	svc.err = library.ErrEverydayConflict
	_, err = h.correctEverydayMatching(ctx, &CorrectEverydayMatchingInput{Body: req})
	var problem *Problem
	if !errors.As(err, &problem) || problem.Status != http.StatusConflict || problem.Code != "revision_conflict" {
		t.Fatalf("obsolete err = %v, want 409 revision_conflict", err)
	}
	svc.err = library.ErrEverydayUnsupported
	_, err = h.correctEverydayMatching(ctx, &CorrectEverydayMatchingInput{Body: req})
	if !errors.As(err, &problem) || problem.Status != http.StatusUnprocessableEntity || problem.Code != "unsupported_action" {
		t.Fatalf("unsupported err = %v, want 422 unsupported_action", err)
	}
	// Missing composition refuses recovering, never empty success.
	h = &handlers{svc: fakeService{}}
	_, err = h.correctEverydayMatching(ctx, &CorrectEverydayMatchingInput{Body: req})
	if !errors.As(err, &problem) || problem.Status != http.StatusServiceUnavailable {
		t.Fatalf("missing service err = %v, want 503", err)
	}
	// No principal refuses before the service is called.
	h = &handlers{svc: svc}
	svc.err = nil
	if _, err := h.correctEverydayMatching(t.Context(), &CorrectEverydayMatchingInput{Body: req}); err == nil {
		t.Fatal("unauthenticated matching correct answered")
	}
}
