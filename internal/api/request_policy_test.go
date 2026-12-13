package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/requests"
)

type policyDouble struct {
	fakeService
	policy  requests.LimitPolicy
	err     error
	got     requests.ConfigurePolicyInput
	updates int
}

func (d *policyDouble) GetRequestPolicy(context.Context, auth.Actor) (requests.LimitPolicy, error) {
	return d.policy, d.err
}

func (d *policyDouble) ConfigurePolicy(_ context.Context, _ auth.Actor, in requests.ConfigurePolicyInput) (requests.LimitPolicy, error) {
	d.got = in
	d.updates++
	return d.policy, d.err
}

func policyRequest(t *testing.T, d *policyDouble, method, body string, rights []string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	New(mux, d)
	r := httptest.NewRequest(method, Prefix+"/settings/request-policy", strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	ctx := auth.WithActor(r.Context(), auth.Actor{})
	ctx = auth.WithPrincipal(ctx, auth.Principal{Rights: rights})
	ctx = auth.WithSession(ctx, auth.Session{Credential: "cookie"})
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r.WithContext(ctx))
	return w
}

// TestRequestPolicyContract proves the settings surface: an unknown
// (unconfigured) policy reads as such, only the approve right may
// read or write, and invalid/conflicting writes map to their
// documented problems.
func TestRequestPolicyContract(t *testing.T) {
	approve := []string{auth.RightRequestsApprove}

	d := &policyDouble{policy: requests.LimitPolicy{}}
	w := policyRequest(t, d, http.MethodGet, "", approve)
	if w.Code != http.StatusOK {
		t.Fatalf("get unknown policy = %d %s", w.Code, w.Body.String())
	}
	var pol RequestLimitPolicy
	if err := json.Unmarshal(w.Body.Bytes(), &pol); err != nil {
		t.Fatal(err)
	}
	if pol.Configured || pol.Enabled {
		t.Fatalf("unknown policy read as %+v", pol)
	}

	w = policyRequest(t, d, http.MethodGet, "", []string{auth.RightRequestsReadOwn})
	if w.Code != http.StatusForbidden || problemCode(t, w) != "forbidden" {
		t.Fatalf("member read = %d %s", w.Code, w.Body.String())
	}

	d = &policyDouble{
		policy: requests.LimitPolicy{Configured: true, Revision: 2, Enabled: true, MaxAdmissions: 3, WindowSeconds: 3600},
	}
	w = policyRequest(t, d, http.MethodPatch, `{"expectedRevision":1,"enabled":true,"maxAdmissions":3,"windowSeconds":3600}`, approve)
	if w.Code != http.StatusOK {
		t.Fatalf("configure = %d %s", w.Code, w.Body.String())
	}
	if d.updates != 1 || d.got.ExpectedRevision != 1 || !d.got.Enabled || d.got.MaxAdmissions != 3 || d.got.WindowSeconds != 3600 {
		t.Fatalf("configure input = %+v updates=%d", d.got, d.updates)
	}

	d = &policyDouble{err: requests.ErrPolicyInvalid}
	w = policyRequest(t, d, http.MethodPatch, `{"expectedRevision":0,"enabled":true,"maxAdmissions":0,"windowSeconds":3600}`, approve)
	if w.Code != 422 || problemCode(t, w) != "validation_failed" {
		t.Fatalf("invalid configure = %d %s", w.Code, w.Body.String())
	}

	d = &policyDouble{err: requests.ErrPolicyConflict}
	w = policyRequest(t, d, http.MethodPatch, `{"expectedRevision":0,"enabled":false,"maxAdmissions":0,"windowSeconds":3600}`, approve)
	if w.Code != http.StatusConflict || problemCode(t, w) != "request_policy_conflict" {
		t.Fatalf("stale configure = %d %s", w.Code, w.Body.String())
	}
}
