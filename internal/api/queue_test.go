package api

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/queue"
)

type recoveryService struct {
	fakeService
	err  error
	page queue.RecoveryPage
}

func (s recoveryService) Recoveries(context.Context, int) (queue.RecoveryPage, error) {
	return s.page, s.err
}

func TestListRecoveries(t *testing.T) {
	svc := recoveryService{page: queue.RecoveryPage{Items: []queue.RecoveryAttempt{{
		RecoveryKey:  queue.RecoveryKey{OperationNamespace: "fileplace.file_operation", OperationID: 42, BlockerKind: queue.RecoveryRoot, EvidenceRevision: 7, EnvironmentRevision: 10},
		Ordinal:      1,
		State:        queue.RecoveryReserved,
		DueAt:        1001,
		BlockerClass: "local",
		NextAction:   "retry_affected",
	}}}}
	h := &handlers{svc: svc}

	// No principal: refused before the ledger is read.
	if _, err := h.listRecoveries(t.Context(), &RecoveryListInput{Limit: 50}); err == nil {
		t.Fatal("unauthenticated listRecoveries answered")
	}
	ctx := auth.WithPrincipal(t.Context(), auth.Principal{Rights: []string{auth.RightLibraryRead}})
	if _, err := h.listRecoveries(ctx, &RecoveryListInput{Limit: 50}); err == nil {
		t.Fatal("read-only principal listed recoveries")
	}
	ctx = auth.WithPrincipal(t.Context(), auth.Principal{Rights: []string{auth.RightLibraryManage}})
	out, err := h.listRecoveries(ctx, &RecoveryListInput{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if out.CacheControl != "no-store" || len(out.Body.Items) != 1 ||
		out.Body.Items[0].NextAction != "retry_affected" || out.Body.Items[0].BlockerClass != "local" {
		t.Fatalf("recoveries = %+v", out)
	}

	// A service without the ledger reports recovering, never an empty success.
	h = &handlers{svc: fakeService{}}
	_, err = h.listRecoveries(ctx, &RecoveryListInput{Limit: 50})
	var problem *Problem
	if !errors.As(err, &problem) || problem.Status != http.StatusServiceUnavailable || problem.Code != "recovering" {
		t.Fatalf("missing ledger err = %v, want 503 recovering", err)
	}
}
