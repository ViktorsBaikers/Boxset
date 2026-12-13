package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/requests"
)

type recoveryDouble struct {
	libraryBrowseFake
	scope requests.RecoveryScope
	err   error
	got   requests.RecoveryChoice
}

func (d *recoveryDouble) GetHouseholdRecovery(context.Context, auth.Actor, int64) (requests.RecoveryScope, error) {
	return d.scope, d.err
}

func (d *recoveryDouble) ChooseHouseholdRecovery(_ context.Context, _ auth.Actor, in requests.RecoveryChoice) (requests.RecoveryScope, error) {
	d.got = in
	return d.scope, d.err
}

func recoveryServer(t *testing.T, d *recoveryDouble, rights []string) *httptest.Server {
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

func TestRecoveryRoutes(t *testing.T) {
	d := &recoveryDouble{scope: requests.RecoveryScope{
		RestoreEpoch: 2, Mode: requests.RecoveryHistorical,
		Checked: []requests.RecoveryItem{{ID: 7, TitleID: 3, Status: "requested", Reason: "awaiting_admin_review", Bucket: requests.RecoveryChecked}},
		Unknown: []requests.RecoveryItem{{ID: 8, TitleID: 4, Status: "requested", Bucket: requests.RecoveryUnknown}},
	}}
	ts := recoveryServer(t, d, []string{auth.RightSystemRecover})
	resp, err := http.Get(ts.URL + "/api/v1/system/household-recovery")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get status = %d, want 200 (%s)", resp.StatusCode, body)
	}
	var got RecoveryScope
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.Mode != "historical" || got.RestoreEpoch != 2 || len(got.Checked) != 1 || got.Checked[0].ID != 7 || len(got.Unknown) != 1 {
		t.Fatalf("get body = %+v", got)
	}

	resp2, err := http.Post(ts.URL+"/api/v1/system/household-recovery/choice", "application/json",
		strings.NewReader(`{"restoreEpoch":2,"checkedIds":[7],"excludedIds":[],"unknownIds":[8]}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("choice status = %d, want 200", resp2.StatusCode)
	}
	if d.got.RestoreEpoch != 2 || len(d.got.CheckedIDs) != 1 || d.got.CheckedIDs[0] != 7 {
		t.Fatalf("service saw %+v", d.got)
	}

	// A stale epoch maps to recovery_conflict; an invalid partition
	// to validation_failed.
	d.err = requests.ErrRecoveryConflict
	resp3, err := http.Post(ts.URL+"/api/v1/system/household-recovery/choice", "application/json",
		strings.NewReader(`{"restoreEpoch":1,"checkedIds":[7],"excludedIds":[],"unknownIds":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	body3, _ := io.ReadAll(resp3.Body)
	_ = resp3.Body.Close()
	if resp3.StatusCode != http.StatusConflict || !strings.Contains(string(body3), "recovery_conflict") {
		t.Fatalf("stale status = %d (%s), want 409 recovery_conflict", resp3.StatusCode, body3)
	}
	d.err = requests.ErrRecoveryInvalid
	resp4, err := http.Post(ts.URL+"/api/v1/system/household-recovery/choice", "application/json",
		strings.NewReader(`{"restoreEpoch":2,"checkedIds":[7,8],"excludedIds":[],"unknownIds":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp4.Body.Close()
	if resp4.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("invalid status = %d, want 422", resp4.StatusCode)
	}
	d.err = nil

	// Without system:recover neither route reaches the service.
	ts2 := recoveryServer(t, &recoveryDouble{}, []string{auth.RightRequestsReadOwn})
	resp5, err := http.Get(ts2.URL + "/api/v1/system/household-recovery")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp5.Body.Close()
	if resp5.StatusCode != http.StatusForbidden {
		t.Fatalf("member get status = %d, want 403", resp5.StatusCode)
	}
}
