package server

import (
	"errors"
	"net/http"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

func TestEverydayA001(t *testing.T) {
	// A001's reached server seam: an unattached backend refuses
	// recovering rather than charging or inventing a root recheck.
	// The charged/deduped/exhausted and stale-evidence behavior is
	// proved at the library ledger above.
	s := &Server{}
	_, err := s.CorrectEveryday(t.Context(), auth.Actor{}, library.EverydayCorrectionRequest{
		RequestID: "0123456789abcdef0123456789abcdef", RemedyID: "recheck_root",
		OperationNamespace: "fileplace.file_operation", OperationID: 42,
		ExpectedEvidenceRevision: 8, ExpectedEnvironmentRevision: 10,
	})
	var problem *api.Problem
	if !errors.As(err, &problem) || problem.Status != http.StatusServiceUnavailable || problem.Code != "recovering" {
		t.Fatalf("unattached root correct err = %v, want 503 recovering", err)
	}
	if _, err := s.EverydayCorrection(t.Context(), auth.Actor{}, "fileplace.file_operation", 42, 1); !errors.As(err, &problem) || problem.Code != "recovering" {
		t.Fatalf("unattached correction inspect err = %v, want 503 recovering", err)
	}
}
