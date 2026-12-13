package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCalendarFeedDeliveryPathAndCredentials(t *testing.T) {
	for _, p := range []string{
		"/api/v1/calendar/feeds/7/events.ics",
	} {
		if !isCalendarFeedDeliveryPath(p) {
			t.Fatalf("delivery path %q not matched", p)
		}
	}
	for _, p := range []string{
		"/api/v1/calendar/feeds",
		"/api/v1/calendar/feeds/7",
		"/api/v1/calendar/feeds/7/events.ics/extra",
		"/api/v1/calendar/zone",
	} {
		if isCalendarFeedDeliveryPath(p) {
			t.Fatalf("non-delivery path %q matched", p)
		}
	}
	token := strings.Repeat("a", 64)
	bearerReq := func(query string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/calendar/feeds/7/events.ics?"+query, nil)
		return r
	}
	// Query-only and bearer-only presentations are admitted; both together,
	// duplicates, and other parameters are not.
	r := bearerReq("token=" + token)
	if got, ok := feedTokenPresentation(r); !ok || got != token {
		t.Fatalf("query presentation = %q %v", got, ok)
	}
	r = bearerReq("")
	r.Header.Set("Authorization", "Bearer "+token)
	if got, ok := feedTokenPresentation(r); !ok || got != token {
		t.Fatalf("bearer presentation = %q %v", got, ok)
	}
	r = bearerReq("token=" + token)
	r.Header.Set("Authorization", "Bearer "+token)
	if _, ok := feedTokenPresentation(r); ok {
		t.Fatal("conflicting presentations admitted")
	}
	r = bearerReq("token=" + token + "&token=" + token)
	if _, ok := feedTokenPresentation(r); ok {
		t.Fatal("duplicate query token admitted")
	}
	r = bearerReq("token=" + token + "&other=1")
	if _, ok := feedTokenPresentation(r); ok {
		t.Fatal("extra query parameter admitted")
	}
	r = bearerReq("")
	if _, ok := feedTokenPresentation(r); ok {
		t.Fatal("credential-free presentation admitted")
	}
}
