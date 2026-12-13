package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/requests"
)

type cancelDouble struct {
	libraryBrowseFake
	detail requests.Detail
	err    error
	gotID  int64
}

func (d *cancelDouble) CreateRequest(context.Context, auth.Actor, requests.CreateInput) (requests.Detail, error) {
	return requests.Detail{}, d.err
}
func (d *cancelDouble) JoinRequest(context.Context, auth.Actor, requests.CreateInput) (requests.Detail, error) {
	return requests.Detail{}, d.err
}
func (d *cancelDouble) GetRequest(context.Context, auth.Actor, int64) (requests.Detail, error) {
	return requests.Detail{}, d.err
}
func (d *cancelDouble) ListRequests(context.Context, auth.Actor, int64) ([]requests.Detail, error) {
	return nil, d.err
}
func (d *cancelDouble) DecideRequest(context.Context, auth.Actor, requests.DecideInput) (requests.Detail, error) {
	return requests.Detail{}, d.err
}
func (d *cancelDouble) CancelRequest(_ context.Context, _ auth.Actor, id int64) (requests.Detail, error) {
	d.gotID = id
	return d.detail, d.err
}

func cancelServer(t *testing.T, d *cancelDouble, rights []string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	New(mux, d)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := auth.WithPrincipal(r.Context(), auth.Principal{Rights: rights})
		ctx = auth.WithActor(ctx, auth.Actor{})
		mux.ServeHTTP(w, r.WithContext(ctx))
	}))
	t.Cleanup(ts.Close)
	return ts
}

func TestCancelRequestRoute(t *testing.T) {
	d := &cancelDouble{detail: requests.Detail{ID: 7, Revision: 3, Status: requests.StatusCancelled, Reason: requests.ReasonCancelled}}
	ts := cancelServer(t, d, []string{auth.RightRequestsWriteOwn})
	resp, err := http.Post(ts.URL+"/api/v1/requests/7/cancel", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("cancel status = %d, want 200 (%s)", resp.StatusCode, body)
	}
	var got Request
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.ID != 7 || got.Status != requests.StatusCancelled || got.Reason != requests.ReasonCancelled {
		t.Fatalf("cancel body = %+v, want cancelled request 7", got)
	}
	if d.gotID != 7 {
		t.Fatalf("service saw id %d, want 7", d.gotID)
	}

	// Foreign or already-cancelled: the service's not-found maps to 404.
	d.err = requests.ErrRequestNotFound
	resp2, err := http.Post(ts.URL+"/api/v1/requests/7/cancel", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp2.Body.Close() }()
	if resp2.StatusCode != http.StatusNotFound {
		t.Fatalf("repeat cancel status = %d, want 404", resp2.StatusCode)
	}

	// Without the write-own right the route refuses before the service.
	ts2 := cancelServer(t, &cancelDouble{}, []string{auth.RightRequestsReadOwn})
	resp3, err := http.Post(ts2.URL+"/api/v1/requests/7/cancel", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp3.Body.Close() }()
	if resp3.StatusCode != http.StatusForbidden {
		t.Fatalf("read-only cancel status = %d, want 403", resp3.StatusCode)
	}
}

// moduleDouble is a cancel double that also carries the household
// module stop and the recovery scope, so one server proves ordinary
// 404s while System recovery stays reachable.
type moduleDouble struct {
	cancelDouble
	lc *requests.Lifecycle
}

func (d *moduleDouble) HouseholdModuleState() requests.ModuleState { return d.lc.State() }
func (d *moduleDouble) StopHousehold() requests.ModuleState        { return d.lc.StopHousehold() }
func (d *moduleDouble) EnableHousehold() requests.ModuleState      { return d.lc.EnableHousehold() }

func (d *moduleDouble) GetHouseholdRecovery(context.Context, auth.Actor, int64) (requests.RecoveryScope, error) {
	return requests.RecoveryScope{
		RestoreEpoch: 1, Mode: requests.RecoveryCurrent,
		Checked:  []requests.RecoveryItem{{ID: 7, Status: requests.StatusRequested, Bucket: requests.RecoveryChecked}},
		Excluded: []requests.RecoveryItem{}, Unknown: []requests.RecoveryItem{},
	}, nil
}

func (d *moduleDouble) ChooseHouseholdRecovery(_ context.Context, _ auth.Actor, in requests.RecoveryChoice) (requests.RecoveryScope, error) {
	return d.GetHouseholdRecovery(context.Background(), auth.Actor{}, 500)
}

func moduleServer(t *testing.T, d *moduleDouble, rights []string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	New(mux, d)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := auth.WithPrincipal(r.Context(), auth.Principal{Rights: rights})
		ctx = auth.WithActor(ctx, auth.Actor{})
		mux.ServeHTTP(w, r.WithContext(ctx))
	}))
	t.Cleanup(ts.Close)
	return ts
}

func TestHouseholdModuleStopRoute(t *testing.T) {
	d := &moduleDouble{
		cancelDouble: cancelDouble{detail: requests.Detail{ID: 7, Revision: 3, Status: requests.StatusCancelled, Reason: requests.ReasonCancelled}},
		lc:           requests.NewLifecycle(),
	}
	all := []string{auth.RightRequestsWriteOwn, auth.RightRequestsReadOwn, auth.RightSystemRecover}
	ts := moduleServer(t, d, all)
	post := func(path string) int {
		t.Helper()
		resp, err := http.Post(ts.URL+path, "application/json", nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		return resp.StatusCode
	}
	get := func(path string) int {
		t.Helper()
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		return resp.StatusCode
	}

	if code := post("/api/v1/requests/7/cancel"); code != http.StatusOK {
		t.Fatalf("enabled cancel = %d, want 200", code)
	}
	if code := post("/api/v1/system/household-module/stop"); code != http.StatusOK {
		t.Fatalf("stop = %d, want 200", code)
	}
	if got := d.lc.State(); got.State != "disabled" {
		t.Fatalf("module after stop = %+v, want disabled", got)
	}
	// Ordinary household routes answer 404 while stopped...
	if code := post("/api/v1/requests/7/cancel"); code != http.StatusNotFound {
		t.Fatalf("disabled cancel = %d, want 404", code)
	}
	if code := get("/api/v1/requests"); code != http.StatusNotFound {
		t.Fatalf("disabled list = %d, want 404", code)
	}
	if code := get("/api/v1/requests/7"); code != http.StatusNotFound {
		t.Fatalf("disabled get = %d, want 404", code)
	}
	// ...but System recovery and the module read stay reachable.
	if code := get("/api/v1/system/household-recovery"); code != http.StatusOK {
		t.Fatalf("recovery while disabled = %d, want 200", code)
	}
	if code := get("/api/v1/system/household-module"); code != http.StatusOK {
		t.Fatalf("module read while disabled = %d, want 200", code)
	}
	if code := post("/api/v1/system/household-module/enable"); code != http.StatusOK {
		t.Fatalf("enable = %d, want 200", code)
	}
	if code := post("/api/v1/requests/7/cancel"); code != http.StatusOK {
		t.Fatalf("re-enabled cancel = %d, want 200", code)
	}

	// Stop/enable need system:recover; a member alone refuses.
	member := moduleServer(t, d, []string{auth.RightRequestsWriteOwn})
	resp, err := http.Post(member.URL+"/api/v1/system/household-module/stop", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("member stop = %d, want 403", resp.StatusCode)
	}
}
