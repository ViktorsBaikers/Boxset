package api

import (
	"net/http"
	"testing"
)

// The session read that precedes any protected restore is no-store, and a
// conditional request to a protected list never becomes a 304 for a caller
// the current rights refuse: authorization is redecided on every request.
func TestRestorationSessionNoStoreAndConditionalDenial(t *testing.T) {
	_, mux := usersFixture(t, "restoration-user")

	w := usersRequest(t, mux, "GET", "/session", "", `W/"stale"`, userRights, "cookie")
	if w.Code != http.StatusOK {
		t.Fatalf("session status=%d body=%s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("session Cache-Control = %q, want no-store", got)
	}

	allowed := usersRequest(t, mux, "GET", "/users", "", "", userRights, "cookie")
	if allowed.Code != http.StatusOK {
		t.Fatalf("allowed list status=%d body=%s", allowed.Code, allowed.Body.String())
	}
	tag := allowed.Header().Get("ETag")
	if tag == "" {
		t.Fatalf("allowed list sent no ETag: %v", allowed.Header())
	}

	conditional := usersRequest(t, mux, "GET", "/users", "", tag, userRights, "cookie")
	if conditional.Code != http.StatusNotModified {
		t.Fatalf("matching conditional status=%d, want 304; body=%s", conditional.Code, conditional.Body.String())
	}

	denied := usersRequest(t, mux, "GET", "/users", "", tag, []string{"library:read"}, "cookie")
	if denied.Code != http.StatusForbidden {
		t.Fatalf("refused conditional status=%d, want 403 (never 304); body=%s", denied.Code, denied.Body.String())
	}
}
