package server

import (
	"net/http"
	"strings"

	"github.com/ViktorsBaikers/Boxset/internal/api"
)

// registerCompat mounts the exact compatibility route registry beside
// the native API. It never enters the native Huma document, and every
// pattern is classified principal: no compatibility route serves
// without current authority (P-02). Authentication by compatibility
// transport is a later slice; this slice classifies and refuses.
func (s *Server) registerCompat(mux *http.ServeMux) []api.Route {
	if s.compat == nil {
		return nil
	}
	var routes []api.Route
	for _, route := range s.compat.Routes() {
		mux.HandleFunc(route.Pattern(), s.compatDispatch)
		routes = append(routes, api.Route{Pattern: route.Pattern(), Class: api.ClassPrincipal})
	}
	return routes
}

// compatDispatch is the fail-closed compatibility entry. Every
// current manifest record lacks a settled advertised version
// (HZN-001), so dispatch refuses with the recorded reason instead of
// guessing a DTO, status or version. A future record with a settled
// version is dispatched by its owning slice handler, never here.
func (s *Server) compatDispatch(w http.ResponseWriter, _ *http.Request) {
	api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, "compat_wire_blocked"), nil)
}

// compatQuerySecretAllowed reports whether the exact resolved
// compatibility route/method permits a query credential. The guard
// calls it before the native query-secret refusal; unknown
// compatibility paths never qualify, so native refusal survives
// everywhere else.
func (s *Server) compatQuerySecretAllowed(r *http.Request) bool {
	if s.compat == nil {
		return false
	}
	return s.compat.QuerySecretAllowed(r.Method, r.URL.Path)
}

// compatProtocolPath reports whether p is an API-class path that must
// never reach the SPA fallback: under /api or /signalr, in any case.
// Route matching elsewhere stays case-sensitive; this only widens
// refusal of unknown variants.
func compatProtocolPath(p string) bool {
	lower := strings.ToLower(p)
	return lower == "/api" || strings.HasPrefix(lower, "/api/") ||
		lower == "/signalr" || strings.HasPrefix(lower, "/signalr/")
}
