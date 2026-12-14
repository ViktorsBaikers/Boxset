package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/preferences"
)

type prefFake struct {
	fakeService
	snap    PreferenceSnapshot
	err     error
	gotExp  int64
	gotReq  string
	gotBody PreferencePatchBody
}

func (f *prefFake) CurrentPreferences(context.Context, auth.Actor) (PreferenceSnapshot, error) {
	return f.snap, f.err
}

func (f *prefFake) PatchCurrentPreferences(_ context.Context, _ auth.Actor, body PreferencePatchBody, expected int64, requestID string) (PreferenceSnapshot, error) {
	if f.err != nil {
		return PreferenceSnapshot{}, f.err
	}
	f.gotExp, f.gotReq, f.gotBody = expected, requestID, body
	return f.snap, nil
}

func (f *prefFake) PreferenceLocales(context.Context) (LocaleManifest, error) {
	return LocaleManifest{
		Subject:  f.snap.Subject,
		Locales:  []PreferenceLocale{{Tag: "en", Fallback: "en"}},
		Fallback: "en",
	}, nil
}

func prefServer(t *testing.T, f *prefFake) (*http.ServeMux, context.Context) {
	t.Helper()
	m := http.NewServeMux()
	New(m, f)
	ctx := auth.WithActor(t.Context(), auth.Actor{})
	ctx = auth.WithPrincipal(ctx, auth.Principal{Rights: []string{auth.RightLibraryRead}})
	return m, ctx
}

func TestCurrentPreferencesAPI(t *testing.T) {
	subject := SettingsSubject{Kind: "user", PermissionKey: strings.Repeat("a", 64), InstallID: "0123456789ab", RestoreEpoch: "1", SubjectID: "9007199254740993"}
	f := &prefFake{snap: PreferenceSnapshot{
		Subject: subject, State: "absent", Revision: "0",
		Theme: "dark", Density: "comfortable", Language: "en",
	}}
	mux, ctx := prefServer(t, f)
	req := httptest.NewRequest(http.MethodGet, Prefix+"/preferences/current", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status=%d body=%s", rec.Code, rec.Body)
	}
	var snap PreferenceSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if snap.Revision != "0" || snap.State != "absent" || snap.Theme != "dark" || snap.Subject.SubjectID != "9007199254740993" {
		t.Fatalf("snapshot=%+v", snap)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("cache-control=%q, want no-store", cc)
	}

	// PATCH with expectedRevision "0" reaches the service exactly.
	f.snap.Revision = "1"
	f.snap.State = "configured"
	body := `{"requestId":"0123456789abcdef0123456789abcdef","expectedRevision":"0","theme":"light","advanced":true}`
	req = httptest.NewRequest(http.MethodPatch, Prefix+"/preferences/current", strings.NewReader(body)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH status=%d body=%s", rec.Code, rec.Body)
	}
	if f.gotExp != 0 || f.gotReq != "0123456789abcdef0123456789abcdef" || f.gotBody.Theme == nil || *f.gotBody.Theme != "light" {
		t.Fatalf("patch got exp=%d req=%s body=%+v", f.gotExp, f.gotReq, f.gotBody)
	}

	// Domain refusals keep their wire codes.
	for _, tc := range []struct {
		err  error
		code int
	}{
		{preferences.ErrForbidden, http.StatusForbidden},
		{preferences.ErrBypassConflict, http.StatusConflict},
		{preferences.ErrConflict, http.StatusConflict},
		{preferences.ErrValidation, http.StatusUnprocessableEntity},
		{preferences.ErrUnavailable, http.StatusServiceUnavailable},
	} {
		f.err = tc.err
		req = httptest.NewRequest(http.MethodGet, Prefix+"/preferences/current", nil).WithContext(ctx)
		rec = httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != tc.code {
			t.Fatalf("%v: status=%d, want %d (body %s)", tc.err, rec.Code, tc.code, rec.Body)
		}
	}
	f.err = nil

	// Locale manifest is the compiled inventory with truthful fallback.
	req = httptest.NewRequest(http.MethodGet, Prefix+"/preferences/locales", nil).WithContext(ctx)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("locales status=%d body=%s", rec.Code, rec.Body)
	}
	var man LocaleManifest
	if err := json.Unmarshal(rec.Body.Bytes(), &man); err != nil {
		t.Fatal(err)
	}
	if len(man.Locales) != 1 || man.Locales[0].Tag != "en" || man.Fallback != "en" {
		t.Fatalf("manifest=%+v", man)
	}
}
