package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

type everydayFake struct {
	fakeService
	page       library.EverydayCalendarPage
	pref       library.EverydayPreference
	configured bool
	err        error
}

func (f everydayFake) EverydayCalendar(context.Context, auth.Actor, library.EverydayCalendarQuery) (library.EverydayCalendarPage, error) {
	return f.page, f.err
}
func (f everydayFake) EverydayZone(context.Context, auth.Actor) (library.EverydayPreference, bool, error) {
	return f.pref, f.configured, f.err
}
func (f everydayFake) PatchEverydayZone(_ context.Context, _ auth.Actor, zone string, _ *int64, _ string) (library.EverydayPreference, bool, error) {
	if f.err != nil {
		return library.EverydayPreference{}, false, f.err
	}
	p := f.pref
	p.CalendarZone = &zone
	p.Revision++
	return p, false, nil
}

func everydayServer(t *testing.T, f everydayFake, rights ...string) (*http.ServeMux, context.Context) {
	t.Helper()
	mux := http.NewServeMux()
	New(mux, f)
	ctx := auth.WithActor(t.Context(), auth.Actor{})
	ctx = auth.WithPrincipal(ctx, auth.Principal{Rights: rights})
	return mux, ctx
}

func TestEverydayCalendarAPI(t *testing.T) {
	zone := "America/New_York"
	fake := everydayFake{page: library.EverydayCalendarPage{
		Zone: zone, From: "2026-03-01", To: "2026-03-31", Total: 1, UnknownTotal: 1,
		DayCounts: map[string]int64{"2026-03-07": 1},
		Events: []library.EverydayEvent{
			{Kind: "movie", TitleID: 5, TitleName: "M", ReleaseType: "cinema", Precision: "instant", CivilDate: "2026-03-07"},
			{Kind: "movie", TitleID: 5, TitleName: "M", ReleaseType: "physical", Precision: "unknown"},
		},
	}}
	mux, ctx := everydayServer(t, fake, auth.RightLibraryRead)
	r := httptest.NewRequest(http.MethodGet, "/api/v1/calendar?from=2026-03-01&to=2026-03-31&zone=America/New_York", nil).WithContext(ctx)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("calendar status = %d body=%s", w.Code, w.Body.String())
	}
	var page library.EverydayCalendarPage
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 || page.UnknownTotal != 1 || len(page.Events) != 2 || page.Events[1].CivilDate != "" {
		t.Fatalf("page = %+v", page)
	}
	// Denied without the read right.
	mux2, ctx2 := everydayServer(t, fake)
	r2 := httptest.NewRequest(http.MethodGet, "/api/v1/calendar?from=2026-03-01&to=2026-03-31&zone=America/New_York", nil).WithContext(ctx2)
	w2 := httptest.NewRecorder()
	mux2.ServeHTTP(w2, r2)
	if w2.Code != http.StatusForbidden {
		t.Fatalf("denied status = %d, want 403", w2.Code)
	}
	// Absent zone projects absent with no revision.
	mux3, ctx3 := everydayServer(t, fake, auth.RightLibraryRead)
	r3 := httptest.NewRequest(http.MethodGet, "/api/v1/calendar/zone", nil).WithContext(ctx3)
	w3 := httptest.NewRecorder()
	mux3.ServeHTTP(w3, r3)
	var pref CalendarZonePreference
	if err := json.Unmarshal(w3.Body.Bytes(), &pref); err != nil || pref.State != "absent" || pref.Revision != nil {
		t.Fatalf("absent zone = %+v err=%v", pref, err)
	}
	// Conflict maps to 409 revision_conflict; invalid zone to 422.
	conflict := everydayFake{err: library.ErrEverydayConflict}
	mux4, ctx4 := everydayServer(t, conflict, auth.RightLibraryRead)
	body := strings.NewReader(`{"zone":"Asia/Tokyo","expectedRevision":"9","requestId":"r1"}`)
	r4 := httptest.NewRequest(http.MethodPatch, "/api/v1/calendar/zone", body).WithContext(ctx4)
	r4.Header.Set("Content-Type", "application/json")
	w4 := httptest.NewRecorder()
	mux4.ServeHTTP(w4, r4)
	if w4.Code != http.StatusConflict {
		t.Fatalf("conflict status = %d body=%s, want 409", w4.Code, w4.Body.String())
	}
	invalid := everydayFake{err: library.ErrInvalidInput}
	mux5, ctx5 := everydayServer(t, invalid, auth.RightLibraryRead)
	body5 := strings.NewReader(`{"zone":"Mars/Olympus","expectedRevision":null,"requestId":"r2"}`)
	r5 := httptest.NewRequest(http.MethodPatch, "/api/v1/calendar/zone", body5).WithContext(ctx5)
	r5.Header.Set("Content-Type", "application/json")
	w5 := httptest.NewRecorder()
	mux5.ServeHTTP(w5, r5)
	if w5.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid zone status = %d body=%s, want 422", w5.Code, w5.Body.String())
	}
	if errors.Is(nil, library.ErrEverydayConflict) {
		t.Fatal("unreachable")
	}
}
