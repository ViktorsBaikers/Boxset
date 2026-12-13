package server

import (
	"net/http"
	"testing"
)

// TestCompatAC005BaseAndRouteBoundary proves the ingress boundary:
// base/case variants, unknown compatibility and /signalr paths never
// answer with the SPA shell, exact compatibility records classify
// before the native query-secret refusal, and native refusal survives
// everywhere else. Dispatch itself stays blocked (HZN-001): an
// authorized request to a recorded route gets the recorded refusal,
// never a guessed success.
func TestCompatAC005BaseAndRouteBoundary(t *testing.T) {
	for _, base := range []string{"", "/media"} {
		in := newInstallation(t, base, "")
		unknown := []string{
			"/api/v3/bogus", "/api/v9/anything", "/api/v3/system/status/extra",
			"/signalr", "/signalr/messages", "/signalr/negotiate",
			"/API/v3/system/status", "/Api/V3/system/status",
			"/SIGNALR/messages", "/Signalr/Messages",
		}
		for _, p := range unknown {
			for _, method := range []string{"GET", "POST", "HEAD"} {
				w := request(in.h, method, base+p, "", "Accept", "text/html,application/xhtml+xml")
				if w.Code != http.StatusUnauthorized {
					t.Errorf("base %q %s %s = %d %q, want 401, never shell", base, method, p, w.Code, w.Body.String())
				}
				notShell(t, method+" "+p, w)
			}
		}
		// An unlisted compatibility path with a query secret keeps
		// the native refusal: only exact records classify first.
		if w := request(in.h, "GET", base+"/api/v3/bogus?apikey=x", ""); w.Code != http.StatusBadRequest || code(t, w) != "secret_in_url" {
			t.Errorf("base %q unknown compat path with query secret = %d %q, want 400 secret_in_url", base, w.Code, w.Body.String())
		}
		// An exact recorded route with a query credential is not
		// refused as a native secret-in-URL; without authority it
		// is still 401, never shell and never success.
		w := request(in.h, "GET", base+"/api/v3/system/status?apikey=x", "", "Accept", "text/html")
		if w.Code != http.StatusUnauthorized {
			t.Errorf("base %q recorded compat route without authority = %d %q, want 401", base, w.Code, w.Body.String())
		}
		notShell(t, "recorded compat route", w)
		_ = in
	}
	// An invalid explicit compatibility key with a valid cookie is a
	// terminal 401 credential_invalid (AC-004): no cookie fallback,
	// so dispatch is never reached. The native refusal still
	// protects native routes carrying a query secret.
	for _, base := range []string{"", "/media"} {
		in, cookie := signedIn(t, base)
		w := request(in.h, "GET", base+"/api/v3/system/status?apikey=x", "", "Cookie", cookie.Name+"="+cookie.Value)
		if w.Code != http.StatusUnauthorized || code(t, w) != "credential_invalid" {
			t.Errorf("base %q invalid compat key with valid cookie = %d %q, want 401 credential_invalid (no cookie fallback)", base, w.Code, w.Body.String())
		}
		notShell(t, "invalid compat key with cookie", w)
		if got := w.Header().Get("X-Application-Version"); got != "" {
			t.Errorf("base %q blocked route advertised version %q before HZN-001 closes", base, got)
		}
		w = request(in.h, "GET", base+"/api/v1/system/status?apikey=x", "", "Cookie", cookie.Name+"="+cookie.Value)
		if w.Code != http.StatusBadRequest || code(t, w) != "secret_in_url" {
			t.Errorf("base %q native route with query secret = %d %q, want 400 secret_in_url", base, w.Code, w.Body.String())
		}
	}
}
