package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/onboarding"
)

type onboardingFake struct {
	fakeService
	snap      onboarding.Snapshot
	err       error
	gotStep   onboarding.Step
	gotTrans  onboarding.Transition
	transErr  error
	route     onboarding.RouteCapability
	routeErr  error
	health    HealthPage
	healthErr error
	gotHealth HealthQuery
}

func (f *onboardingFake) ReadOnboardingRoute(_ context.Context, _ auth.Actor, rootID string) (onboarding.RouteCapability, error) {
	if f.routeErr != nil {
		return onboarding.RouteCapability{}, f.routeErr
	}
	if rootID != "media" {
		return onboarding.RouteCapability{}, onboarding.ErrRouteNotFound
	}
	return f.route, nil
}

func (f *onboardingFake) OnboardingProgress(context.Context, auth.Actor) (onboarding.Snapshot, error) {
	return f.snap, f.err
}

func (f *onboardingFake) OnboardingTransition(_ context.Context, _ auth.Actor, step onboarding.Step, tr onboarding.Transition) (onboarding.Snapshot, error) {
	f.gotStep = step
	f.gotTrans = tr
	if f.transErr != nil {
		return onboarding.Snapshot{}, f.transErr
	}
	return f.snap, nil
}

func (f *onboardingFake) OnboardingHealth(_ context.Context, _ auth.Actor, q HealthQuery) (HealthPage, error) {
	f.gotHealth = q
	if f.healthErr != nil {
		return HealthPage{}, f.healthErr
	}
	return f.health, nil
}

func onboardingServer(t *testing.T, f *onboardingFake, rights ...string) (*http.ServeMux, context.Context) {
	t.Helper()
	m := http.NewServeMux()
	New(m, f)
	ctx := auth.WithActor(t.Context(), auth.Actor{})
	ctx = auth.WithPrincipal(ctx, auth.Principal{Rights: rights})
	return m, ctx
}

func TestOnboardingAPI(t *testing.T) {
	snap := onboarding.NewState().Project(onboarding.Observed{})
	fake := &onboardingFake{snap: snap}
	mux, ctx := onboardingServer(t, fake, auth.RightStatusRead, auth.RightSystemRecover)

	// GET is effect-free, no-store, and projects all seven steps in order.
	r := httptest.NewRequest(http.MethodGet, "/api/v1/onboarding", nil).WithContext(ctx)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("get status = %d cache=%q body=%s", w.Code, w.Header().Get("Cache-Control"), w.Body.String())
	}
	var dto ProgressSnapshotDTO
	if err := json.Unmarshal(w.Body.Bytes(), &dto); err != nil {
		t.Fatal(err)
	}
	if dto.Contract != "onboarding.1" || len(dto.Steps) != 7 || dto.ResumeStep != "folders" || dto.Configured || dto.Completed {
		t.Fatalf("dto = %+v", dto)
	}
	for i, want := range []string{"folders", "downloader", "indexers", "quality", "media_server", "library_import", "health"} {
		if dto.Steps[i].Step != want || dto.Steps[i].Capability != "unchecked" {
			t.Fatalf("step %d = %+v", i, dto.Steps[i])
		}
	}

	// Skip forwards step, action and expected revision; acknowledge leaves
	// operation state for the server to load (never client-asserted).
	body := strings.NewReader(`{"requestId":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","expectedRevision":"1","action":"skip"}`)
	r2 := httptest.NewRequest(http.MethodPost, "/api/v1/onboarding/steps/folders/transition", body).WithContext(ctx)
	r2.Header.Set("Content-Type", "application/json")
	w2 := httptest.NewRecorder()
	mux.ServeHTTP(w2, r2)
	if w2.Code != http.StatusOK {
		t.Fatalf("skip status = %d body=%s", w2.Code, w2.Body.String())
	}
	if fake.gotStep != onboarding.StepFolders || fake.gotTrans.Action != "skip" || fake.gotTrans.ExpectedRevision != 1 || fake.gotTrans.Operation != nil {
		t.Fatalf("forwarded = %s %+v", fake.gotStep, fake.gotTrans)
	}

	body3 := strings.NewReader(`{"requestId":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","expectedRevision":"2","action":"acknowledge","operationOwner":"roots","operationId":"7","operationRevision":"3"}`)
	r3 := httptest.NewRequest(http.MethodPost, "/api/v1/onboarding/steps/folders/transition", body3).WithContext(ctx)
	r3.Header.Set("Content-Type", "application/json")
	w3 := httptest.NewRecorder()
	mux.ServeHTTP(w3, r3)
	if w3.Code != http.StatusOK {
		t.Fatalf("ack status = %d body=%s", w3.Code, w3.Body.String())
	}
	if fake.gotTrans.Operation == nil || fake.gotTrans.Operation.State != "" {
		t.Fatalf("operation state client-asserted: %+v", fake.gotTrans.Operation)
	}

	// Unknown step refuses 422 before the service.
	body4 := strings.NewReader(`{"requestId":"cccccccccccccccccccccccccccccccc","expectedRevision":"1","action":"skip"}`)
	r4 := httptest.NewRequest(http.MethodPost, "/api/v1/onboarding/steps/bogus/transition", body4).WithContext(ctx)
	r4.Header.Set("Content-Type", "application/json")
	w4 := httptest.NewRecorder()
	mux.ServeHTTP(w4, r4)
	if w4.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bogus step status = %d, want 422 body=%s", w4.Code, w4.Body.String())
	}

	// Domain conflicts map to their fixed codes.
	for _, tc := range []struct {
		err  error
		code string
	}{
		{onboarding.ErrProgressConflict, "progress_conflict"},
		{onboarding.ErrRequestConflict, "request_conflict"},
		{onboarding.ErrOperationPending, "operation_pending"},
	} {
		bad := &onboardingFake{snap: snap, transErr: tc.err}
		m2, ctx2 := onboardingServer(t, bad, auth.RightSystemRecover)
		b := strings.NewReader(`{"requestId":"dddddddddddddddddddddddddddddddd","expectedRevision":"1","action":"skip"}`)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/onboarding/steps/folders/transition", b).WithContext(ctx2)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		m2.ServeHTTP(rec, req)
		var prob Problem
		_ = json.Unmarshal(rec.Body.Bytes(), &prob)
		if rec.Code != http.StatusConflict || prob.Code != tc.code {
			t.Fatalf("conflict = %d %q, want 409 %s body=%s", rec.Code, prob.Code, tc.code, rec.Body.String())
		}
	}

	// A composition without the capability refuses 503, never invents progress.
	plain := &onboardingPlainFake{}
	m3 := http.NewServeMux()
	New(m3, plain)
	ctx3 := auth.WithActor(t.Context(), auth.Actor{})
	ctx3 = auth.WithPrincipal(ctx3, auth.Principal{Rights: []string{auth.RightStatusRead}})
	r5 := httptest.NewRequest(http.MethodGet, "/api/v1/onboarding", nil).WithContext(ctx3)
	w5 := httptest.NewRecorder()
	m3.ServeHTTP(w5, r5)
	var prob Problem
	_ = json.Unmarshal(w5.Body.Bytes(), &prob)
	if w5.Code != http.StatusServiceUnavailable || prob.Code != "owner_unavailable" {
		t.Fatalf("absent service = %d %q body=%s", w5.Code, prob.Code, w5.Body.String())
	}
}

func TestOnboardingRouteAPI(t *testing.T) {
	route := onboarding.RouteCapability{
		RootID: "media", Revision: 3, ObservedRevision: 3, State: "read_only",
		Capability: onboarding.CapabilityPartial, Writable: false,
		Hardlink: "unknown", BinRename: "unknown", Case: "unknown", Normalize: "unknown",
		Reasons: []onboarding.Reason{{Code: "route_read_only"}},
	}
	fake := &onboardingFake{route: route}
	mux, ctx := onboardingServer(t, fake, auth.RightStatusRead)
	r := httptest.NewRequest(http.MethodGet, "/api/v1/onboarding/routes/media", nil).WithContext(ctx)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("route status = %d cache=%q body=%s", w.Code, w.Header().Get("Cache-Control"), w.Body.String())
	}
	if strings.Contains(w.Body.String(), "rootPath") {
		t.Fatalf("route leaks a filesystem path: %s", w.Body.String())
	}
	var dto OnboardingRouteDTO
	if err := json.Unmarshal(w.Body.Bytes(), &dto); err != nil {
		t.Fatal(err)
	}
	if dto.RootID != "media" || dto.Revision != "3" || dto.State != "read_only" || dto.Capability != "partial" || dto.Writable {
		t.Fatalf("dto = %+v", dto)
	}
	if len(dto.Reasons) != 1 || dto.Reasons[0].Code != "route_read_only" {
		t.Fatalf("dto reasons = %+v", dto.Reasons)
	}
	for _, id := range []string{"media2", "missing"} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/onboarding/routes/"+id, nil).WithContext(ctx)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		var prob Problem
		_ = json.Unmarshal(rec.Body.Bytes(), &prob)
		if rec.Code != http.StatusNotFound || prob.Code != "root_not_found" {
			t.Fatalf("route %s = %d %q body=%s", id, rec.Code, prob.Code, rec.Body.String())
		}
	}
	m2, ctx2 := onboardingServer(t, fake)
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/onboarding/routes/media", nil).WithContext(ctx2)
	rec2 := httptest.NewRecorder()
	m2.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusForbidden {
		t.Fatalf("unprivileged route status = %d body=%s", rec2.Code, rec2.Body.String())
	}
	plain := &onboardingPlainFake{}
	m3 := http.NewServeMux()
	New(m3, plain)
	ctx3 := auth.WithActor(t.Context(), auth.Actor{})
	ctx3 = auth.WithPrincipal(ctx3, auth.Principal{Rights: []string{auth.RightStatusRead}})
	req3 := httptest.NewRequest(http.MethodGet, "/api/v1/onboarding/routes/media", nil).WithContext(ctx3)
	rec3 := httptest.NewRecorder()
	m3.ServeHTTP(rec3, req3)
	var prob3 Problem
	_ = json.Unmarshal(rec3.Body.Bytes(), &prob3)
	if rec3.Code != http.StatusServiceUnavailable || prob3.Code != "owner_unavailable" {
		t.Fatalf("absent route service = %d %q body=%s", rec3.Code, prob3.Code, rec3.Body.String())
	}
	m14Marker(t, "M14-R1-PASS")
}

// TestM14HealthContract proves the step-7 wire contract: the page
// carries its current-delivery subject and the observations' refs
// verbatim (no completion boolean), a caller without library:manage
// is refused before the reader, and a composition without the
// capability refuses 503 instead of inventing checks.
func TestM14HealthContract(t *testing.T) {
	page := HealthPage{
		Subject: SettingsSubject{Kind: "user", PermissionKey: strings.Repeat("a", 64), InstallID: "0123456789ab", RestoreEpoch: "1", SubjectID: "7"},
		Items: []library.EverydayHealthObservation{{
			CheckID: "root", Producer: "fileplace.file_operation",
			ResourceID: "fileplace.file_operation:42", ResourceRevision: 10, EvidenceRevision: 8,
			State: "failed", ReasonCode: "root",
			Cause:     &library.EverydayCause{ID: "root:fileplace.file_operation:8", AffectedCount: 2},
			Remedies:  []library.EverydayAttentionRemedy{{Kind: "recheck_root", State: "supported"}},
			Operation: &library.EverydayAttentionWorkRef{OperationNamespace: "fileplace.file_operation", OperationID: 42},
		}},
		NextCursor: "cursor-1",
	}
	fake := &onboardingFake{health: page}
	mux, ctx := onboardingServer(t, fake, auth.RightLibraryManage)
	r := httptest.NewRequest(http.MethodGet, "/api/v1/onboarding/health?limit=7&cursor=cursor-1", nil).WithContext(ctx)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("health status = %d cache=%q body=%s", w.Code, w.Header().Get("Cache-Control"), w.Body.String())
	}
	var got HealthPage
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Subject.PermissionKey != page.Subject.PermissionKey || len(got.Items) != 1 ||
		got.Items[0].Operation == nil || got.Items[0].Operation.OperationID != 42 ||
		got.Items[0].EvidenceRevision != 8 || got.NextCursor != "cursor-1" {
		t.Fatalf("page = %+v", got)
	}
	if fake.gotHealth.Limit != 7 || fake.gotHealth.Cursor != "cursor-1" {
		t.Fatalf("query forwarded = %+v", fake.gotHealth)
	}
	m2, ctx2 := onboardingServer(t, fake)
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/onboarding/health", nil).WithContext(ctx2)
	rec2 := httptest.NewRecorder()
	m2.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusForbidden {
		t.Fatalf("unprivileged health status = %d body=%s", rec2.Code, rec2.Body.String())
	}
	plain := &onboardingPlainFake{}
	m3 := http.NewServeMux()
	New(m3, plain)
	ctx3 := auth.WithActor(t.Context(), auth.Actor{})
	ctx3 = auth.WithPrincipal(ctx3, auth.Principal{Rights: []string{auth.RightLibraryManage}})
	req3 := httptest.NewRequest(http.MethodGet, "/api/v1/onboarding/health", nil).WithContext(ctx3)
	rec3 := httptest.NewRecorder()
	m3.ServeHTTP(rec3, req3)
	var prob Problem
	_ = json.Unmarshal(rec3.Body.Bytes(), &prob)
	if rec3.Code != http.StatusServiceUnavailable || prob.Code != "owner_unavailable" {
		t.Fatalf("absent health service = %d %q body=%s", rec3.Code, prob.Code, rec3.Body.String())
	}
	m14Marker(t, "M14-R4-PASS")
}

type onboardingPlainFake struct{ fakeService }
