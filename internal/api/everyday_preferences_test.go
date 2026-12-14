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
)

type everydayPrefFake struct {
	fakeService
	pref       library.EverydayPreference
	configured bool
	err        error
	gotPatch   library.EverydayPreferencePatch
	gotExpect  *int64
}

func (f *everydayPrefFake) EverydayPreferences(context.Context, auth.Actor) (library.EverydayPreference, bool, error) {
	return f.pref, f.configured, f.err
}

func (f *everydayPrefFake) PatchEverydayPreferences(_ context.Context, _ auth.Actor, patch library.EverydayPreferencePatch, expected *int64, _ string) (library.EverydayPreference, bool, error) {
	if f.err != nil {
		return library.EverydayPreference{}, false, f.err
	}
	f.gotPatch = patch
	f.gotExpect = expected
	p := f.pref
	if p.Revision == 0 {
		p.Revision = 1
	} else {
		p.Revision++
	}
	if patch.Shortcuts != nil {
		p.Shortcuts = &library.EverydayShortcutPreference{
			Revision: p.Revision, SingleKeyEnabled: patch.Shortcuts.SingleKeyEnabled, Bindings: patch.Shortcuts.Bindings,
		}
	}
	return p, false, nil
}

func everydayPrefServer(t *testing.T, f *everydayPrefFake) (*http.ServeMux, context.Context) {
	m := http.NewServeMux()
	New(m, f)
	ctx := auth.WithActor(t.Context(), auth.Actor{})
	ctx = auth.WithPrincipal(ctx, auth.Principal{Rights: []string{auth.RightLibraryRead}})
	return m, ctx
}

func TestEverydayPreferencesAPI(t *testing.T) {
	// Absent GET: state absent, no revision, cache no-store.
	fake := &everydayPrefFake{}
	mux, ctx := everydayPrefServer(t, fake)
	r := httptest.NewRequest(http.MethodGet, "/api/v1/preferences/everyday", nil).WithContext(ctx)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("absent status = %d cache=%q body=%s", w.Code, w.Header().Get("Cache-Control"), w.Body.String())
	}
	var dto UserPreferenceDTO
	if err := json.Unmarshal(w.Body.Bytes(), &dto); err != nil || dto.State != "absent" || dto.Revision != nil || dto.Shortcuts != nil {
		t.Fatalf("absent dto = %+v err=%v", dto, err)
	}
	// First patch with explicit null absence forwards nil expected and the
	// shortcut slice; the configured response carries parent revision.
	body := strings.NewReader(`{"requestId":"r1","expectedRevision":null,"shortcuts":{"singleKeyEnabled":true,"bindings":[{"command":"library","key":"l","modifiers":[],"enabled":true}]}}`)
	r2 := httptest.NewRequest(http.MethodPatch, "/api/v1/preferences/everyday", body).WithContext(ctx)
	r2.Header.Set("Content-Type", "application/json")
	w2 := httptest.NewRecorder()
	mux.ServeHTTP(w2, r2)
	if w2.Code != http.StatusOK {
		t.Fatalf("patch status = %d body=%s", w2.Code, w2.Body.String())
	}
	var out UserPreferenceDTO
	if err := json.Unmarshal(w2.Body.Bytes(), &out); err != nil || out.State != "configured" || out.Revision == nil || *out.Revision != "1" ||
		out.Shortcuts == nil || out.Shortcuts.Revision != "1" || len(out.Shortcuts.Bindings) != 1 {
		t.Fatalf("patch dto = %+v err=%v", out, err)
	}
	if fake.gotExpect != nil || fake.gotPatch.Shortcuts == nil || !fake.gotPatch.Shortcuts.SingleKeyEnabled {
		t.Fatalf("forwarded patch = %+v expected=%v", fake.gotPatch, fake.gotExpect)
	}
	// Malformed expected revision refuses 422 before the service.
	body3 := strings.NewReader(`{"requestId":"r2","expectedRevision":"0","displayLanguage":"de"}`)
	r3 := httptest.NewRequest(http.MethodPatch, "/api/v1/preferences/everyday", body3).WithContext(ctx)
	r3.Header.Set("Content-Type", "application/json")
	w3 := httptest.NewRecorder()
	mux.ServeHTTP(w3, r3)
	if w3.Code != http.StatusUnprocessableEntity {
		t.Fatalf("zero expected status = %d, want 422 body=%s", w3.Code, w3.Body.String())
	}
	// Replay conflict maps to 409 idempotency_conflict; stale to revision_conflict.
	for _, tc := range []struct {
		err  error
		code string
	}{
		{library.ErrEverydayReplayConflict, "idempotency_conflict"},
		{library.ErrEverydayConflict, "revision_conflict"},
	} {
		bad := &everydayPrefFake{err: tc.err}
		m2, ctx2 := everydayPrefServer(t, bad)
		b := strings.NewReader(`{"requestId":"r3","expectedRevision":"9","displayLanguage":"de"}`)
		req := httptest.NewRequest(http.MethodPatch, "/api/v1/preferences/everyday", b).WithContext(ctx2)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		m2.ServeHTTP(rec, req)
		var prob Problem
		_ = json.Unmarshal(rec.Body.Bytes(), &prob)
		if rec.Code != http.StatusConflict || prob.Code != tc.code {
			t.Fatalf("conflict status = %d code=%q, want 409 %s", rec.Code, prob.Code, tc.code)
		}
	}
}
