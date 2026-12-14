package api

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

type everydayTransferFake struct {
	fakeService
	result library.EverydayCorrectionResult
	err    error
	gotReq library.EverydayCorrectionRequest
}

func (f *everydayTransferFake) CorrectEverydayTransfer(_ context.Context, _ auth.Actor, req library.EverydayCorrectionRequest) (library.EverydayCorrectionResult, error) {
	f.gotReq = req
	return f.result, f.err
}

func TestEverydayTransferHandler(t *testing.T) {
	svc := &everydayTransferFake{result: library.EverydayCorrectionResult{
		OperationNamespace: "client.removal", OperationID: 905, CorrectionID: 1,
		BlockerKind: "incomplete", EvidenceRevision: 7, State: "reserved", DueAt: 1001, Charged: true, NextAction: "retry_affected",
	}}
	h := &handlers{svc: svc}
	req := library.EverydayCorrectionRequest{
		RequestID: "0123456789abcdef0123456789abcdef", RemedyID: "reconcile_client",
		OperationNamespace: "client.removal", OperationID: 905,
		ExpectedEvidenceRevision: 7, ExpectedEnvironmentRevision: 10,
	}
	ctx := auth.WithActor(t.Context(), auth.Actor{})
	ctx = auth.WithPrincipal(ctx, auth.Principal{Rights: []string{auth.RightLibraryRead, auth.RightLibraryManage}})

	out, err := h.correctEverydayTransfer(ctx, &CorrectEverydayTransferInput{Body: req})
	if err != nil || !out.Body.Charged || out.Body.BlockerKind != "incomplete" || svc.gotReq.OperationID != 905 {
		t.Fatalf("correct transfer = %+v err=%v", out, err)
	}

	// Custody-held and obsolete evidence conflict; absent receipt is
	// not found; unsupported remedies stay visible.
	svc.err = library.ErrEverydayConflict
	_, err = h.correctEverydayTransfer(ctx, &CorrectEverydayTransferInput{Body: req})
	var problem *Problem
	if !errors.As(err, &problem) || problem.Status != http.StatusConflict || problem.Code != "revision_conflict" {
		t.Fatalf("held err = %v, want 409 revision_conflict", err)
	}
	svc.err = library.ErrEverydayCorrectionNotFound
	_, err = h.correctEverydayTransfer(ctx, &CorrectEverydayTransferInput{Body: req})
	if !errors.As(err, &problem) || problem.Status != http.StatusNotFound || problem.Code != "resource_not_found" {
		t.Fatalf("absent receipt err = %v, want 404 resource_not_found", err)
	}
	svc.err = library.ErrEverydayUnsupported
	_, err = h.correctEverydayTransfer(ctx, &CorrectEverydayTransferInput{Body: req})
	if !errors.As(err, &problem) || problem.Status != http.StatusUnprocessableEntity || problem.Code != "unsupported_action" {
		t.Fatalf("unsupported err = %v, want 422 unsupported_action", err)
	}
	// Missing composition refuses recovering, never empty success.
	h = &handlers{svc: fakeService{}}
	_, err = h.correctEverydayTransfer(ctx, &CorrectEverydayTransferInput{Body: req})
	if !errors.As(err, &problem) || problem.Status != http.StatusServiceUnavailable {
		t.Fatalf("missing service err = %v, want 503", err)
	}
	// No principal refuses before the service is called.
	h = &handlers{svc: svc}
	svc.err = nil
	if _, err := h.correctEverydayTransfer(t.Context(), &CorrectEverydayTransferInput{Body: req}); err == nil {
		t.Fatal("unauthenticated transfer correct answered")
	}
}
