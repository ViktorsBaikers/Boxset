package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/compat"
	"github.com/ViktorsBaikers/Boxset/internal/compat/capture"
)

// TestCompatAC001WireMatrix replays the finite wire matrix: every
// manifest operation, under its required compatibility right, against
// the production handler. While HZN-001 is open no record advertises
// a version, so the recorded expectation for each operation is the
// fail-closed 503 compat_wire_blocked with no X-Application-Version;
// the matrix itself is proved to be exactly the manifest, so a
// settled version later flips expectations from the same file. An
// operation outside the matrix never gains a version or the shell.
func TestCompatAC001WireMatrix(t *testing.T) {
	data, err := os.ReadFile("../compat/testdata/wire-matrix/exchanges.json")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := capture.LoadMatrix(data)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := compat.NewService()
	if err != nil {
		t.Fatal(err)
	}
	if err := capture.ValidateMatrix(svc.Records(), doc); err != nil {
		t.Fatalf("wire matrix is not the finite manifest: %v", err)
	}
	in, _ := signedIn(t, "")
	readKey := issueCompatKey(t, in, "owner", "read")
	writeKey := issueCompatKey(t, in, "owner", "write")
	replayErr := capture.ReplayMatrix(in.h, doc, func(ex capture.MatrixExchange) *http.Request {
		key := readKey
		if ex.RequiredRight == "write" {
			key = writeKey
		}
		r := httptest.NewRequest(ex.Method, ex.Path, strings.NewReader(ex.RequestBody))
		r.Header.Set("X-Api-Key", key)
		return r
	})
	if replayErr != nil {
		t.Fatal(replayErr)
	}
	// The blocked expectation, stated once directly: no advertised
	// version before HZN-001 closes, and never the shell.
	w := request(in.h, "GET", "/api/v3/system/status", "", "X-Api-Key", readKey)
	if w.Code != http.StatusServiceUnavailable || code(t, w) != "compat_wire_blocked" {
		t.Fatalf("blocked record = %d %q, want 503 compat_wire_blocked", w.Code, w.Body.String())
	}
	if got := w.Header().Get(compat.ApplicationVersionHeader); got != "" {
		t.Errorf("blocked record advertised %q before HZN-001 closes", got)
	}
	notShell(t, "blocked compat record", w)
	// An operation in no manifest record resolves to nothing: no
	// version, no success, no shell.
	w = request(in.h, "GET", "/api/v3/bogus", "", "X-Api-Key", readKey)
	if w.Code < 400 {
		t.Fatalf("unknown compat operation = %d, want a refusal", w.Code)
	}
	if got := w.Header().Get(compat.ApplicationVersionHeader); got != "" {
		t.Errorf("unknown compat operation advertised %q", got)
	}
	notShell(t, "unknown compat operation", w)
}
