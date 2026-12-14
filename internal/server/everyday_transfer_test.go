package server

import (
	"errors"
	"net/http"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

func TestEverydayA003(t *testing.T) {
	// A003's reached server seam: an unattached backend refuses
	// recovering rather than charging or inventing a reconciled
	// transfer. The charged/deduped/exhausted, custody-fence and
	// stale-evidence behavior is proved at the library ledger above.
	s := &Server{}
	_, err := s.CorrectEverydayTransfer(t.Context(), auth.Actor{}, library.EverydayCorrectionRequest{
		RequestID: "0123456789abcdef0123456789abcdef", RemedyID: "reconcile_client",
		OperationNamespace: "client.removal", OperationID: 905,
		ExpectedEvidenceRevision: 7, ExpectedEnvironmentRevision: 10,
	})
	var problem *api.Problem
	if !errors.As(err, &problem) || problem.Status != http.StatusServiceUnavailable || problem.Code != "recovering" {
		t.Fatalf("unattached transfer correct err = %v, want 503 recovering", err)
	}
}
