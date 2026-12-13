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
