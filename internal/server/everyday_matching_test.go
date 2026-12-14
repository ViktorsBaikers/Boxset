package server

import (
	"errors"
	"net/http"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

func TestEverydayA002(t *testing.T) {
	// A002's reached server seam: an unattached backend refuses
	// recovering rather than charging or inventing a resumed wait.
	// The charged/deduped/exhausted and stale-evidence behavior is
	// proved at the library ledger and its handler above.
	s := &Server{}
	_, err := s.CorrectEverydayMatching(t.Context(), auth.Actor{}, library.EverydayCorrectionRequest{
		RequestID: "0123456789abcdef0123456789abcdef", RemedyID: "retry_matching",
		OperationNamespace: "fileplace.file_operation", OperationID: 42,
		ExpectedEvidenceRevision: 8, ExpectedEnvironmentRevision: 10,
	})
	var problem *api.Problem
	if !errors.As(err, &problem) || problem.Status != http.StatusServiceUnavailable || problem.Code != "recovering" {
		t.Fatalf("unattached matching correct err = %v, want 503 recovering", err)
	}
}
