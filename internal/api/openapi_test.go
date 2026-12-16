package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/events"
	"github.com/ViktorsBaikers/Boxset/internal/interop"
	"github.com/ViktorsBaikers/Boxset/internal/jobs"
)

// committed is the checked-in document, the one contract both the server and
// the SPA's generated types are held to.
func committed(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestOpenAPIDocumentCurrent(t *testing.T) {
	file := committed(t)
	doc, err := Document()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(doc, file) {
		t.Fatal("internal/api/openapi.json is not the document of the registered operations: run `boxset openapi > internal/api/openapi.json` and regenerate the SPA types")
	}
	var head struct{ OpenAPI string }
	if err := json.Unmarshal(file, &head); err != nil || head.OpenAPI != "3.1.0" {
		t.Fatalf("openapi = %q (err %v), want 3.1.0", head.OpenAPI, err)
	}
	var cursorMax int
	var parameters struct {
		Paths map[string]struct {
			Get struct {
				Parameters []struct {
					Name   string
					Schema struct {
						MaxLength int `json:"maxLength"`
					}
				}
			}
		}
	}
	if err := json.Unmarshal(file, &parameters); err != nil {
		t.Fatal(err)
	}
	for _, p := range parameters.Paths["/api/v1/users"].Get.Parameters {
		if p.Name == "cursor" {
			cursorMax = p.Schema.MaxLength
		}
	}
	if cursorMax != 1024 {
		t.Fatalf("users cursor maxLength=%d, want 1024", cursorMax)
	}
	// The route serves exactly the committed bytes.
	mux := http.NewServeMux()
	New(mux, nil)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	resp, err := http.Get(ts.URL + "/api/v1/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	served, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK || !bytes.Equal(served, file) {
		t.Fatalf("GET /api/v1/openapi.json: %d, %d bytes (err %v); want the committed %d bytes", resp.StatusCode, len(served), err, len(file))
	}
	t.Logf("OPENAPI-CURRENT bytes=%d version=%s", len(file), head.OpenAPI)
}

// document is the part of an OpenAPI document these tests read.
type document struct {
	Paths      map[string]map[string]docOperation `json:"paths"`
	Components struct {
		Schemas         map[string]docSchema      `json:"schemas"`
		SecuritySchemes map[string]map[string]any `json:"securitySchemes"`
	} `json:"components"`
}

type docOperation struct {
	Class     string                 `json:"x-boxset-class"`
	Right     string                 `json:"x-boxset-right"`
	Security  []map[string][]string  `json:"security"`
	Responses map[string]docResponse `json:"responses"`
}

type docResponse struct {
	Codes   []string `json:"x-boxset-codes"`
	Content map[string]struct {
		Schema docSchema `json:"schema"`
	} `json:"content"`
}

type docSchema struct {
	Ref        string               `json:"$ref"`
	Type       any                  `json:"type"`
	Properties map[string]docSchema `json:"properties"`
	Items      *docSchema           `json:"items"`
	MaxItems   *int                 `json:"maxItems"`
	Enum       []string             `json:"enum"`
	Pattern    string               `json:"pattern"`
	WriteOnly  bool                 `json:"writeOnly"`
	Required   []string             `json:"required"`
}

func parse(t *testing.T, b []byte) document {
	t.Helper()
	var d document
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	return d
}

// expected is architecture § API contract for the operations this document
// holds: class, right and, per error status, the codes. 500 internal_error is
// Huma's own fallback for an unexpected handler error.
var expected = map[string]struct {
	class, right string
	success      string
	errors       map[string][]string
}{
	"GET /api/v1/settings/profiles": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/files/catalogue": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/libraries/configurations": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"},
		"404": {"resource_not_found"}, "409": {"revision_conflict", "request_conflict", "identity_conflict", "retirement_required"},
		"422": {"validation_failed", "patch_empty"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/libraries": {ClassPrincipal, auth.RightLibraryManage, "201", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"},
		"404": {"resource_not_found"}, "409": {"revision_conflict", "request_conflict", "identity_conflict", "retirement_required"},
		"422": {"validation_failed", "patch_empty"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/libraries/{id}": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"},
		"404": {"resource_not_found"}, "409": {"revision_conflict", "request_conflict", "identity_conflict", "retirement_required"},
		"422": {"validation_failed", "patch_empty"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"PATCH /api/v1/libraries/{id}": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"},
		"404": {"resource_not_found"}, "409": {"revision_conflict", "request_conflict", "identity_conflict", "retirement_required"},
		"422": {"validation_failed", "patch_empty"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/libraries/{id}/memberships": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"},
		"404": {"resource_not_found"}, "409": {"revision_conflict", "request_conflict", "identity_conflict", "retirement_required"},
		"422": {"validation_failed", "patch_empty"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/libraries/{id}/memberships/{titleId}/comparison": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"},
		"404": {"resource_not_found"}, "409": {"revision_conflict", "request_conflict", "identity_conflict", "retirement_required"},
		"422": {"validation_failed", "patch_empty"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"DELETE /api/v1/libraries/{id}/memberships/{titleId}": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"},
		"404": {"resource_not_found"}, "409": {"revision_conflict", "request_conflict", "identity_conflict", "retirement_required"},
		"422": {"validation_failed", "patch_empty"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}}, "POST /api/v1/series/{id}/searches": {ClassPrincipal, auth.RightLibraryManage, "202", map[string][]string{"400": {"body_invalid", "secret_in_url", "cursor_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"}, "404": {"series_not_found", "search_not_found", "release_not_found"}, "409": {"revision_conflict", "request_conflict", "cursor_stale", "grab_conflict", "release_blocked"}, "410": {"rights_unavailable", "release_expired"}, "413": {"body_too_large"}, "422": {"validation_failed", "scope_not_found", "capability_unsupported", "source_unhealthy", "release_out_of_scope"}, "429": {"budget_exhausted"}, "502": {"upstream_unavailable", "client_rejected"}, "503": {"draining", "recovering", "dependency_unavailable"}, "500": {"internal_error"}}},
	"GET /api/v1/series/{id}/searches/{searchId}":                        {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{"400": {"secret_in_url", "cursor_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"series_not_found", "search_not_found"}, "409": {"cursor_stale", "request_conflict", "revision_conflict"}, "410": {"rights_unavailable"}, "422": {"validation_failed", "page_too_large", "scope_not_found"}, "502": {"upstream_unavailable"}, "503": {"draining", "recovering", "dependency_unavailable"}, "500": {"internal_error"}}},
	"POST /api/v1/series/{id}/searches/{searchId}/grabs":                 {ClassPrincipal, auth.RightLibraryManage, "201", map[string][]string{"400": {"body_invalid", "secret_in_url", "cursor_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"}, "404": {"series_not_found", "search_not_found", "release_not_found"}, "409": {"revision_conflict", "request_conflict", "cursor_stale", "grab_conflict", "release_blocked"}, "410": {"rights_unavailable", "release_expired"}, "413": {"body_too_large"}, "422": {"validation_failed", "scope_not_found", "capability_unsupported", "source_unhealthy", "release_out_of_scope"}, "429": {"budget_exhausted"}, "502": {"upstream_unavailable", "client_rejected"}, "503": {"draining", "recovering", "dependency_unavailable"}, "500": {"internal_error"}}},
	"GET /api/v1/series/{id}/episodes/{episodeId}/fulfillment":           {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{"400": {"secret_in_url", "cursor_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"series_not_found", "search_not_found"}, "409": {"cursor_stale", "request_conflict", "revision_conflict"}, "410": {"rights_unavailable"}, "422": {"validation_failed", "page_too_large", "scope_not_found"}, "502": {"upstream_unavailable"}, "503": {"draining", "recovering", "dependency_unavailable"}, "500": {"internal_error"}}},
	"GET /api/v1/series/{id}/selections/{workId}":                        {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{"401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"series_not_found"}, "409": {"selection_conflict"}, "410": {"rights_unavailable"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering", "dependency_unavailable"}}},
	"POST /api/v1/series/{id}/selections/{workId}/complete":              {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"}, "404": {"series_not_found"}, "409": {"selection_conflict", "revision_conflict"}, "410": {"rights_unavailable"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering", "dependency_unavailable"}}},
	"POST /api/v1/series/{id}/selections/{workId}/members/{slotId}/skip": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"}, "404": {"series_not_found"}, "409": {"selection_conflict", "revision_conflict"}, "410": {"rights_unavailable"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering", "dependency_unavailable"}}},
	"GET /api/v1/titles/{id}/versions":                                   {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"}, "404": {"resource_not_found"}, "409": {"revision_conflict", "request_conflict", "identity_conflict", "retirement_required"}, "422": {"validation_failed", "patch_empty"}, "500": {"internal_error"}, "503": {"draining", "recovering"}}},
	"POST /api/v1/titles/{id}/versions":                                  {ClassPrincipal, auth.RightLibraryManage, "201", map[string][]string{"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"}, "404": {"resource_not_found"}, "409": {"revision_conflict", "request_conflict", "identity_conflict", "retirement_required"}, "422": {"validation_failed", "patch_empty"}, "500": {"internal_error"}, "503": {"draining", "recovering"}}},
	"GET /api/v1/versions/{id}":                                          {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"}, "404": {"resource_not_found"}, "409": {"revision_conflict", "request_conflict", "identity_conflict", "retirement_required"}, "422": {"validation_failed", "patch_empty"}, "500": {"internal_error"}, "503": {"draining", "recovering"}}},
	"GET /api/v1/versions/{id}/state":                                    {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"}, "404": {"resource_not_found"}, "409": {"revision_conflict", "request_conflict", "identity_conflict", "retirement_required"}, "422": {"validation_failed", "patch_empty"}, "500": {"internal_error"}, "503": {"draining", "recovering"}}},
	"GET /api/v1/titles/{id}/versions/state":                             {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"}, "404": {"resource_not_found"}, "409": {"revision_conflict", "request_conflict", "identity_conflict", "retirement_required"}, "422": {"validation_failed", "patch_empty"}, "500": {"internal_error"}, "503": {"draining", "recovering"}}},
	"PATCH /api/v1/versions/{id}":                                        {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"}, "404": {"resource_not_found"}, "409": {"revision_conflict", "request_conflict", "identity_conflict", "retirement_required"}, "422": {"validation_failed", "patch_empty"}, "500": {"internal_error"}, "503": {"draining", "recovering"}}},
	"POST /api/v1/versions/patch-batch":                                  {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"}, "404": {"resource_not_found"}, "409": {"revision_conflict", "request_conflict", "identity_conflict", "retirement_required"}, "422": {"validation_failed", "patch_empty"}, "500": {"internal_error"}, "503": {"draining", "recovering"}}},
	"POST /api/v1/versions/assignments":                                  {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"}, "404": {"resource_not_found"}, "409": {"revision_conflict", "request_conflict", "identity_conflict", "retirement_required"}, "422": {"validation_failed", "patch_empty"}, "500": {"internal_error"}, "503": {"draining", "recovering"}}},
	"PATCH /api/v1/movies/{id}":                                          {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"}, "404": {"resource_not_found"}, "409": {"revision_conflict", "request_conflict", "identity_conflict", "retirement_required"}, "413": {"body_too_large"}, "422": {"validation_failed", "patch_empty"}, "500": {"internal_error"}, "503": {"draining", "recovering"}}},
	"GET /api/v1/versions/{id}/destination": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"resource_not_found"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/files/catalogue/scan": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "422": {"validation_failed", "root_unavailable"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/files/path/diagnose": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/files/transfer/preview": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/files/bin/scope": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/files/scan/verify": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "422": {"validation_failed", "root_unavailable"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/files/inspection": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"PATCH /api/v1/settings/profiles/{name}": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"}, "404": {"profile_not_found"}, "409": {"revision_conflict"}, "413": {"body_too_large"}, "422": {"validation_failed", "profile_invalid"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/users": {ClassPrincipal, auth.RightUsersRead, "200", map[string][]string{
		"400": {"cursor_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "409": {"cursor_stale"}, "422": {"validation_failed"}, "500": {"internal_error"},
	}},
	"PATCH /api/v1/users/{id}": {ClassPrincipal, auth.RightAccountsManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"}, "404": {"user_not_found"}, "409": {"revision_conflict", "last_admin"}, "413": {"body_too_large"}, "422": {"validation_failed", "patch_empty"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/session": {ClassLogin, "", "201", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"credentials_invalid"}, "403": {"cross_origin_denied"}, "413": {"body_too_large"}, "421": {"host_not_allowed"}, "422": {"validation_failed"}, "429": {"login_throttled", "hash_busy"}, "500": {"internal_error"}, "503": {"starting", "recovering", "draining"},
	}},
	"GET /api/v1/session":    {ClassPrincipal, "", "200", map[string][]string{"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "500": {"internal_error"}}},
	"DELETE /api/v1/session": {ClassPrincipal, "", "204", map[string][]string{"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"cross_origin_denied", "cookie_required"}, "500": {"internal_error"}, "503": {"recovering", "draining"}}},
	"POST /api/v1/setup": {ClassSetup, auth.RightSetupCreate, "201", map[string][]string{
		"400": {"body_invalid", "secret_in_url"},
		"401": {"setup_credential_invalid"},
		"403": {"cross_origin_denied"},
		"409": {"setup_completed"},
		"413": {"body_too_large"},
		"421": {"host_not_allowed"},
		"422": {"validation_failed"},
		"429": {"setup_throttled", "hash_busy"},
		"500": {"internal_error"},
		"503": {"recovering", "draining"},
	}},
	"GET /api/v1/system/status": {ClassPrincipal, auth.RightStatusRead, "200", map[string][]string{
		"400": {"secret_in_url"},
		"401": {"unauthenticated", "credential_invalid"},
		"403": {"forbidden"},
		"500": {"internal_error"},
	}},
	"GET /api/v1/events": {ClassPrincipal, auth.RightStatusRead, "200", map[string][]string{
		"401": {"unauthenticated", "credential_invalid"},
		"403": {"forbidden"},
		"429": {"stream_cap"},
		"500": {"internal_error"},
		"503": {"draining"},
	}},
	"GET /api/v1/system/jobs": {ClassPrincipal, auth.RightStatusRead, "200", map[string][]string{
		"400": {"cursor_invalid", "secret_in_url"},
		"401": {"unauthenticated", "credential_invalid"},
		"403": {"forbidden"},
		"409": {"cursor_stale"},
		"422": {"validation_failed"},
		"500": {"internal_error"},
	}},
	"GET /api/v1/artwork/{titleId}/{kind}": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"artwork_unavailable"},
		"409": {"artwork_stale"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/artwork/cache": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "422": {"validation_failed", "artwork_corrupt"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/artwork/cache/cap": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "422": {"validation_failed", "artwork_corrupt"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/artwork/cache/clear": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "422": {"validation_failed", "artwork_corrupt"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/artwork/cache/evict": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "422": {"validation_failed", "artwork_corrupt"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/libraries": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/library/titles": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"cursor_invalid", "query_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"409": {"cursor_stale"}, "422": {"validation_failed", "page_too_large"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/library/anchors": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"cursor_invalid", "query_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"409": {"cursor_stale"}, "422": {"validation_failed", "page_too_large"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/library/window": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"cursor_invalid", "query_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"409": {"cursor_stale"}, "422": {"validation_failed", "page_too_large"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/movies": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"cursor_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/movies": {ClassPrincipal, auth.RightLibraryManage, "201", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"},
		"409": {"metadata_key_missing", "metadata_key_unreadable"}, "410": {"rights_unavailable"}, "413": {"body_too_large"},
		"422": {"validation_failed", "metadata_key_invalid", "movie_invalid"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/movies/wanted": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"cursor_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"409": {"cursor_stale"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/movies/{id}/search": {ClassPrincipal, auth.RightLibraryManage, "202", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"},
		"404": {"movie_not_found"}, "409": {"revision_conflict", "request_conflict"}, "413": {"body_too_large"},
		"422": {"validation_failed", "capability_unsupported", "source_unhealthy"}, "429": {"budget_exhausted"}, "500": {"internal_error"}, "503": {"draining", "recovering", "dependency_unavailable"},
	}},
	"GET /api/v1/movies/{id}/searches/{searchId}": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"cursor_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"404": {"movie_not_found", "search_not_found"}, "409": {"cursor_stale"}, "422": {"validation_failed"}, "500": {"internal_error"},
		"503": {"draining", "recovering", "dependency_unavailable"},
	}},
	"GET /api/v1/movies/{id}": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"404": {"movie_not_found"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"recovering"},
	}},
	"POST /api/v1/movies/{id}/refresh": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"},
		"404": {"movie_not_found"}, "409": {"refresh_stale", "metadata_key_missing", "metadata_key_unreadable"},
		"410": {"rights_unavailable"}, "413": {"body_too_large"}, "422": {"validation_failed", "metadata_key_invalid"}, "500": {"internal_error"},
		"502": {"upstream_unavailable"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/movies/{id}/tags": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"},
		"404": {"movie_not_found"}, "413": {"body_too_large"}, "422": {"validation_failed"}, "500": {"internal_error"},
	}},
	"DELETE /api/v1/movies/{id}/tags/{name}": {ClassPrincipal, auth.RightLibraryManage, "204", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"},
		"404": {"movie_not_found", "tag_not_found"}, "422": {"validation_failed"}, "500": {"internal_error"},
	}},
	"DELETE /api/v1/settings/tags/{name}": {ClassPrincipal, auth.RightLibraryManage, "204", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"},
		"404": {"tag_not_found"}, "409": {"tag_in_use"}, "422": {"validation_failed"}, "500": {"internal_error"},
	}},
	"GET /api/v1/indexers": {ClassPrincipal, auth.RightProvidersManage, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/indexers": {ClassPrincipal, auth.RightProvidersManage, "201", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"},
		"409": {"indexer_exists"}, "413": {"body_too_large"}, "422": {"validation_failed", "indexer_test_failed", "provider_auth_failed", "provider_body_rejected", "provider_caps_incomplete", "capability_unsupported"}, "429": {"provider_quota_exceeded"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"PATCH /api/v1/indexers/{id}": {ClassPrincipal, auth.RightProvidersManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"},
		"404": {"indexer_not_found"}, "409": {"revision_conflict"}, "413": {"body_too_large"}, "422": {"validation_failed", "indexer_test_failed", "provider_auth_failed", "provider_body_rejected", "provider_caps_incomplete", "capability_unsupported"},
		"429": {"provider_quota_exceeded"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"DELETE /api/v1/indexers/{id}": {ClassPrincipal, auth.RightProvidersManage, "204", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"},
		"404": {"indexer_not_found"}, "409": {"indexer_in_use"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/indexers/{id}/test": {ClassPrincipal, auth.RightProvidersManage, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"},
		"404": {"indexer_not_found"}, "422": {"indexer_test_failed", "provider_auth_failed", "provider_body_rejected", "provider_caps_incomplete", "capability_unsupported"}, "429": {"provider_quota_exceeded"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/indexers/pull": {ClassPrincipal, auth.RightProvidersManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"},
		"409": {"pull_conflict"}, "413": {"body_too_large"}, "422": {"validation_failed"}, "502": {"indexer_pull_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/indexers/pull/apply": {ClassPrincipal, auth.RightProvidersManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"},
		"409": {"pull_conflict"}, "413": {"body_too_large"}, "422": {"validation_failed"}, "502": {"indexer_pull_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/settings/indexers": {ClassPrincipal, auth.RightProvidersManage, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"PATCH /api/v1/settings/indexers": {ClassPrincipal, auth.RightProvidersManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"},
		"409": {"revision_conflict"}, "413": {"body_too_large"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/settings/metadata": {ClassPrincipal, auth.RightProvidersManage, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"PATCH /api/v1/settings/metadata": {ClassPrincipal, auth.RightProvidersManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"},
		"409": {"metadata_key_unreadable"}, "413": {"body_too_large"}, "422": {"validation_failed", "metadata_key_invalid"},
		"500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/metadata/search": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"409": {"metadata_key_missing", "metadata_key_unreadable"}, "422": {"validation_failed", "metadata_key_invalid"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/releases/search": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"},
		"404": {"member_not_found", "source_not_found"}, "409": {"release_blocked", "grab_conflict", "source_disabled", "source_unhealthy", "grab_unknown_outcome"},
		"410": {"release_expired", "artifact_unavailable"}, "413": {"body_too_large"}, "422": {"validation_failed", "artifact_invalid", "capability_unsupported"},
		"429": {"budget_exhausted"}, "500": {"internal_error"}, "502": {"artifact_redirect_denied", "client_rejected"}, "503": {"draining", "recovering", "queue_full"},
	}},
	"POST /api/v1/grabs": {ClassPrincipal, auth.RightLibraryManage, "201", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"},
		"404": {"member_not_found", "source_not_found"}, "409": {"release_blocked", "grab_conflict", "source_disabled", "source_unhealthy", "grab_unknown_outcome"},
		"410": {"release_expired", "artifact_unavailable"}, "413": {"body_too_large"}, "422": {"validation_failed", "artifact_invalid"},
		"429": {"budget_exhausted"}, "500": {"internal_error"}, "502": {"artifact_redirect_denied", "client_rejected"}, "503": {"draining", "recovering", "queue_full"},
	}},
	"POST /api/v1/grabs/{id}": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"},
		"404": {"member_not_found"}, "409": {"grab_conflict"}, "410": {"release_expired", "artifact_unavailable"},
		"421": {"host_forbidden"}, "422": {"validation_failed"}, "429": {"budget_exhausted"}, "500": {"internal_error"},
		"502": {"client_rejected"}, "503": {"draining", "recovering", "queue_full"},
	}},
	"GET /api/v1/selected-work/{id}": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"404": {"member_not_found"}, "409": {"grab_conflict"}, "410": {"release_expired", "artifact_unavailable"},
		"422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering", "queue_full"},
	}},
	"POST /api/v1/selected-work/removals": {ClassPrincipal, auth.RightLibraryManage, "201", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"},
		"404": {"member_not_found", "source_not_found"}, "409": {"release_blocked", "grab_conflict", "source_disabled", "source_unhealthy", "grab_unknown_outcome", "removal_conflict"},
		"410": {"release_expired", "artifact_unavailable"}, "413": {"body_too_large"}, "422": {"validation_failed", "artifact_invalid"},
		"429": {"budget_exhausted"}, "500": {"internal_error"}, "502": {"artifact_redirect_denied", "client_rejected"}, "503": {"draining", "recovering", "queue_full"},
	}},
	"POST /api/v1/corrections": {ClassPrincipal, auth.RightLibraryManage, "201", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"},
		"404": {"member_not_found", "source_not_found"}, "409": {"release_blocked", "grab_conflict", "source_disabled", "source_unhealthy", "grab_unknown_outcome", "correction_conflict"},
		"410": {"release_expired", "artifact_unavailable"}, "413": {"body_too_large"}, "422": {"validation_failed", "artifact_invalid"},
		"429": {"budget_exhausted"}, "500": {"internal_error"}, "502": {"artifact_redirect_denied", "client_rejected"}, "503": {"draining", "recovering", "queue_full"},
	}},
	"POST /api/v1/acquisitions/read": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"404": {"acquisition_not_found"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/settings/clients/schema": {ClassPrincipal, auth.RightProvidersManage, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"404": {"client_not_found"}, "409": {"client_schema_conflict"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/settings/clients/{id}": {ClassPrincipal, auth.RightProvidersManage, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"404": {"client_not_found"}, "409": {"client_schema_conflict"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/settings/clients": {ClassPrincipal, auth.RightProvidersManage, "201", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"},
		"404": {"client_not_found"}, "409": {"client_conflict", "client_key_unavailable", "client_schema_conflict", "client_pin_mismatch"},
		"413": {"body_too_large"}, "422": {"validation_failed", "client_patch_empty", "client_secret_required", "client_test_failed"},
		"429": {"budget_exhausted"}, "500": {"internal_error"}, "503": {"queue_full", "draining", "recovering"},
	}},
	"PATCH /api/v1/settings/clients/{id}": {ClassPrincipal, auth.RightProvidersManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"},
		"404": {"client_not_found"}, "409": {"client_conflict", "client_key_unavailable", "client_schema_conflict", "client_pin_mismatch"},
		"413": {"body_too_large"}, "422": {"validation_failed", "client_patch_empty", "client_secret_required", "client_test_failed"},
		"429": {"budget_exhausted"}, "500": {"internal_error"}, "503": {"queue_full", "draining", "recovering"},
	}},
	"POST /api/v1/settings/clients/{id}/test": {ClassPrincipal, auth.RightProvidersManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"},
		"404": {"client_not_found"}, "409": {"client_conflict", "client_key_unavailable", "client_schema_conflict", "client_pin_mismatch"},
		"413": {"body_too_large"}, "422": {"validation_failed", "client_patch_empty", "client_secret_required", "client_test_failed"},
		"429": {"budget_exhausted"}, "500": {"internal_error"}, "503": {"queue_full", "draining", "recovering"},
	}},
	"GET /api/v1/movies/{id}/management": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"secret_in_url", "query_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"},
		"404": {"movie_not_found", "resource_not_found"}, "409": {"revision_conflict", "identity_conflict", "effect_conflict", "preview_stale", "root_changed"},
		"413": {"body_too_large"}, "422": {"validation_failed"}, "500": {"internal_error"},
		"503": {"dependency_unavailable", "draining", "recovering"},
	}},
	"GET /api/v1/import": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"secret_in_url", "query_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"},
		"404": {"movie_not_found", "resource_not_found"}, "409": {"revision_conflict", "identity_conflict", "effect_conflict", "preview_stale", "root_changed"},
		"413": {"body_too_large"}, "422": {"validation_failed"}, "500": {"internal_error"},
		"503": {"dependency_unavailable", "draining", "recovering"},
	}},
	"POST /api/v1/movies/{id}/rename": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"secret_in_url", "query_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"},
		"404": {"movie_not_found", "resource_not_found"}, "409": {"revision_conflict", "identity_conflict", "effect_conflict", "preview_stale", "root_changed"},
		"413": {"body_too_large"}, "422": {"validation_failed"}, "500": {"internal_error"},
		"503": {"dependency_unavailable", "draining", "recovering"},
	}},
	"POST /api/v1/import": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"secret_in_url", "query_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"},
		"404": {"movie_not_found", "resource_not_found"}, "409": {"revision_conflict", "identity_conflict", "effect_conflict", "preview_stale", "root_changed"},
		"413": {"body_too_large"}, "422": {"validation_failed"}, "500": {"internal_error"},
		"503": {"dependency_unavailable", "draining", "recovering"},
	}},
	"GET /api/v1/settings/naming": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"secret_in_url", "query_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"},
		"404": {"movie_not_found", "resource_not_found"}, "409": {"revision_conflict", "identity_conflict", "effect_conflict", "preview_stale", "root_changed"},
		"413": {"body_too_large"}, "422": {"validation_failed"}, "500": {"internal_error"},
		"503": {"dependency_unavailable", "draining", "recovering"},
	}},
	"GET /api/v1/activity/queue": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/activity/history": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/activity/blocklist": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/activity/observed": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"secret_in_url", "body_invalid", "query_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/health/observations": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"secret_in_url", "body_invalid", "query_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"404": {"resource_not_found"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/health/causes": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"secret_in_url", "body_invalid", "query_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"404": {"resource_not_found"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/health/causes/{id}/work": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"secret_in_url", "body_invalid", "query_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"404": {"resource_not_found"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/home": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"secret_in_url", "body_invalid", "query_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"404": {"resource_not_found"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering", "dependency_unavailable"},
	}},
	"GET /api/v1/search": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"secret_in_url", "body_invalid", "query_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"404": {"resource_not_found"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering", "dependency_unavailable"},
	}},
	"GET /api/v1/activity/recoveries": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/activity/mapping/preview": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/activity/mapping/verify": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/settings/acquisition-handling": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"PATCH /api/v1/settings/acquisition-handling": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"},
		"409": {"revision_conflict"}, "413": {"body_too_large"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/series": {ClassPrincipal, auth.RightLibraryManage, "202", map[string][]string{
		"400": {"body_invalid", "secret_in_url", "cursor_invalid"}, "401": {"unauthenticated", "credential_invalid"},
		"403": {"forbidden", "cross_origin_denied"},
		"404": {"series_not_found", "preview_not_found", "operation_not_found"},
		"409": {"revision_conflict", "preview_stale", "preview_not_ready", "refresh_stale", "metadata_key_missing", "metadata_key_unreadable", "tvdb_project_key_missing", "request_conflict"},
		"410": {"rights_unavailable"}, "413": {"body_too_large"},
		"422": {"validation_failed", "metadata_key_invalid", "page_too_large"}, "500": {"internal_error"},
		"502": {"upstream_unavailable"}, "503": {"draining", "recovering", "dependency_unavailable", "projection_sync_failed"},
	}},
	"GET /api/v1/series/{id}/operations/{operationId}": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"secret_in_url", "cursor_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"404": {"series_not_found", "preview_not_found", "operation_not_found"},
		"409": {"cursor_stale", "preview_stale", "preview_not_ready"}, "410": {"rights_unavailable"},
		"422": {"validation_failed"}, "500": {"internal_error"}, "502": {"upstream_unavailable"},
		"503": {"draining", "recovering", "dependency_unavailable"},
	}},
	"GET /api/v1/series/{id}": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"secret_in_url", "cursor_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"404": {"series_not_found"},
		"409": {"cursor_stale"}, "410": {"rights_unavailable"},
		"422": {"validation_failed"}, "500": {"internal_error"}, "502": {"upstream_unavailable"},
		"503": {"draining", "recovering", "dependency_unavailable"},
	}},
	"GET /api/v1/series/{id}/episodes": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"secret_in_url", "cursor_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"404": {"series_not_found"},
		"409": {"cursor_stale"}, "410": {"rights_unavailable"},
		"422": {"validation_failed"}, "500": {"internal_error"}, "502": {"upstream_unavailable"},
		"503": {"draining", "recovering", "dependency_unavailable"},
	}},
	"GET /api/v1/series/{id}/authority": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"secret_in_url", "cursor_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"404": {"series_not_found", "preview_not_found", "operation_not_found"},
		"409": {"cursor_stale", "preview_stale", "preview_not_ready"}, "410": {"rights_unavailable"},
		"422": {"validation_failed"}, "500": {"internal_error"}, "502": {"upstream_unavailable"},
		"503": {"draining", "recovering", "dependency_unavailable"},
	}},
	"GET /api/v1/series/{id}/anime": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"cursor_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"404": {"title_not_found", "slot_not_found"}, "409": {"cursor_stale", "revision_conflict"},
		"422": {"validation_failed"}, "500": {"internal_error"},
		"503": {"draining", "recovering", "dependency_unavailable"},
	}},
	"GET /api/v1/anime/sources": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"cursor_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"404": {"title_not_found", "slot_not_found"}, "409": {"cursor_stale", "revision_conflict"},
		"422": {"validation_failed"}, "500": {"internal_error"},
		"503": {"draining", "recovering", "dependency_unavailable"},
	}},
	"PATCH /api/v1/libraries/{id}/anime-defaults": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"404": {"title_not_found"}, "409": {"revision_conflict"}, "413": {"body_too_large"},
		"422": {"validation_failed"}, "500": {"internal_error"},
		"503": {"draining", "recovering", "dependency_unavailable"},
	}},
	"PATCH /api/v1/series/{id}/anime/display": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"404": {"title_not_found"}, "409": {"revision_conflict"}, "413": {"body_too_large"},
		"422": {"validation_failed"}, "500": {"internal_error"},
		"503": {"draining", "recovering", "dependency_unavailable"},
	}},
	"GET /api/v1/series/{id}/wanted": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"secret_in_url", "cursor_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"404": {"series_not_found", "preview_not_found", "operation_not_found"},
		"409": {"cursor_stale", "preview_stale", "preview_not_ready"}, "410": {"rights_unavailable"},
		"422": {"validation_failed"}, "500": {"internal_error"}, "502": {"upstream_unavailable"},
		"503": {"draining", "recovering", "dependency_unavailable"},
	}},
	"POST /api/v1/series/{id}/scope/preview": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url", "cursor_invalid"}, "401": {"unauthenticated", "credential_invalid"},
		"403": {"forbidden", "cross_origin_denied"},
		"404": {"series_not_found", "preview_not_found", "operation_not_found"},
		"409": {"revision_conflict", "preview_stale", "preview_not_ready", "refresh_stale", "metadata_key_missing", "metadata_key_unreadable", "tvdb_project_key_missing", "request_conflict"},
		"410": {"rights_unavailable"}, "413": {"body_too_large"},
		"422": {"validation_failed", "metadata_key_invalid", "page_too_large"}, "500": {"internal_error"},
		"502": {"upstream_unavailable"}, "503": {"draining", "recovering", "dependency_unavailable", "projection_sync_failed"},
	}},
	"POST /api/v1/series/{id}/scope/apply": {ClassPrincipal, auth.RightLibraryManage, "202", map[string][]string{
		"400": {"body_invalid", "secret_in_url", "cursor_invalid"}, "401": {"unauthenticated", "credential_invalid"},
		"403": {"forbidden", "cross_origin_denied"},
		"404": {"series_not_found", "preview_not_found", "operation_not_found"},
		"409": {"revision_conflict", "preview_stale", "preview_not_ready", "refresh_stale", "metadata_key_missing", "metadata_key_unreadable", "tvdb_project_key_missing", "request_conflict"},
		"410": {"rights_unavailable"}, "413": {"body_too_large"},
		"422": {"validation_failed", "metadata_key_invalid", "page_too_large"}, "500": {"internal_error"},
		"502": {"upstream_unavailable"}, "503": {"draining", "recovering", "dependency_unavailable", "projection_sync_failed"},
	}},
	"POST /api/v1/series/{id}/follow": {ClassPrincipal, auth.RightLibraryManage, "202", map[string][]string{
		"400": {"body_invalid", "secret_in_url", "cursor_invalid"}, "401": {"unauthenticated", "credential_invalid"},
		"403": {"forbidden", "cross_origin_denied"},
		"404": {"series_not_found", "preview_not_found", "operation_not_found"},
		"409": {"revision_conflict", "preview_stale", "preview_not_ready", "refresh_stale", "metadata_key_missing", "metadata_key_unreadable", "tvdb_project_key_missing", "request_conflict"},
		"410": {"rights_unavailable"}, "413": {"body_too_large"},
		"422": {"validation_failed", "metadata_key_invalid", "page_too_large"}, "500": {"internal_error"},
		"502": {"upstream_unavailable"}, "503": {"draining", "recovering", "dependency_unavailable", "projection_sync_failed"},
	}},
	"POST /api/v1/series/{id}/mapping/preview": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url", "cursor_invalid"}, "401": {"unauthenticated", "credential_invalid"},
		"403": {"forbidden", "cross_origin_denied"},
		"404": {"series_not_found", "preview_not_found", "operation_not_found"},
		"409": {"revision_conflict", "preview_stale", "preview_not_ready", "refresh_stale", "metadata_key_missing", "metadata_key_unreadable", "tvdb_project_key_missing", "request_conflict"},
		"410": {"rights_unavailable"}, "413": {"body_too_large"},
		"422": {"validation_failed", "metadata_key_invalid", "page_too_large"}, "500": {"internal_error"},
		"502": {"upstream_unavailable"}, "503": {"draining", "recovering", "dependency_unavailable", "projection_sync_failed"},
	}},
	"GET /api/v1/series/{id}/mapping/result": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"secret_in_url", "cursor_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"404": {"series_not_found", "preview_not_found", "operation_not_found"},
		"409": {"cursor_stale", "preview_stale", "preview_not_ready"}, "410": {"rights_unavailable"},
		"422": {"validation_failed"}, "500": {"internal_error"}, "502": {"upstream_unavailable"},
		"503": {"draining", "recovering", "dependency_unavailable"},
	}},
	"GET /api/v1/series/{id}/mapping/{previewId}": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"secret_in_url", "cursor_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"404": {"series_not_found", "preview_not_found", "operation_not_found"},
		"409": {"cursor_stale", "preview_stale", "preview_not_ready"}, "410": {"rights_unavailable"},
		"422": {"validation_failed"}, "500": {"internal_error"}, "502": {"upstream_unavailable"},
		"503": {"draining", "recovering", "dependency_unavailable"},
	}},
	"PATCH /api/v1/series/{id}/mapping/{previewId}": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url", "cursor_invalid"}, "401": {"unauthenticated", "credential_invalid"},
		"403": {"forbidden", "cross_origin_denied"},
		"404": {"series_not_found", "preview_not_found", "operation_not_found"},
		"409": {"revision_conflict", "preview_stale", "preview_not_ready", "refresh_stale", "metadata_key_missing", "metadata_key_unreadable", "tvdb_project_key_missing", "request_conflict"},
		"410": {"rights_unavailable"}, "413": {"body_too_large"},
		"422": {"validation_failed", "metadata_key_invalid", "page_too_large"}, "500": {"internal_error"},
		"502": {"upstream_unavailable"}, "503": {"draining", "recovering", "dependency_unavailable", "projection_sync_failed"},
	}},
	"POST /api/v1/series/{id}/mapping/apply": {ClassPrincipal, auth.RightLibraryManage, "202", map[string][]string{
		"400": {"body_invalid", "secret_in_url", "cursor_invalid"}, "401": {"unauthenticated", "credential_invalid"},
		"403": {"forbidden", "cross_origin_denied"},
		"404": {"series_not_found", "preview_not_found", "operation_not_found"},
		"409": {"revision_conflict", "preview_stale", "preview_not_ready", "refresh_stale", "metadata_key_missing", "metadata_key_unreadable", "tvdb_project_key_missing", "request_conflict"},
		"410": {"rights_unavailable"}, "413": {"body_too_large"},
		"422": {"validation_failed", "metadata_key_invalid", "page_too_large"}, "500": {"internal_error"},
		"502": {"upstream_unavailable"}, "503": {"draining", "recovering", "dependency_unavailable", "projection_sync_failed"},
	}},
	"POST /api/v1/series/{id}/refresh": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url", "cursor_invalid"}, "401": {"unauthenticated", "credential_invalid"},
		"403": {"forbidden", "cross_origin_denied"},
		"404": {"series_not_found", "preview_not_found", "operation_not_found"},
		"409": {"revision_conflict", "preview_stale", "preview_not_ready", "refresh_stale", "metadata_key_missing", "metadata_key_unreadable", "tvdb_project_key_missing", "request_conflict"},
		"410": {"rights_unavailable"}, "413": {"body_too_large"},
		"422": {"validation_failed", "metadata_key_invalid", "page_too_large"}, "500": {"internal_error"},
		"502": {"upstream_unavailable"}, "503": {"draining", "recovering", "dependency_unavailable", "projection_sync_failed"},
	}},
	"GET /api/v1/settings/metadata/tvdb": {ClassPrincipal, auth.RightProvidersManage, "200", map[string][]string{
		"400": {"secret_in_url", "cursor_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"404": {"series_not_found", "preview_not_found", "operation_not_found"},
		"409": {"cursor_stale", "preview_stale", "preview_not_ready"}, "410": {"rights_unavailable"},
		"422": {"validation_failed"}, "500": {"internal_error"}, "502": {"upstream_unavailable"},
		"503": {"draining", "recovering", "dependency_unavailable"},
	}},
	"PATCH /api/v1/settings/metadata/tvdb": {ClassPrincipal, auth.RightProvidersManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url", "cursor_invalid"}, "401": {"unauthenticated", "credential_invalid"},
		"403": {"forbidden", "cross_origin_denied"},
		"404": {"series_not_found", "preview_not_found", "operation_not_found"},
		"409": {"revision_conflict", "preview_stale", "preview_not_ready", "refresh_stale", "metadata_key_missing", "metadata_key_unreadable", "tvdb_project_key_missing", "request_conflict"},
		"410": {"rights_unavailable"}, "413": {"body_too_large"},
		"422": {"validation_failed", "metadata_key_invalid", "page_too_large"}, "500": {"internal_error"},
		"502": {"upstream_unavailable"}, "503": {"draining", "recovering", "dependency_unavailable", "projection_sync_failed"},
	}},
	"GET /api/v1/connections": {ClassPrincipal, auth.RightConnectionsRead, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "500": {"internal_error"}, "503": {"recovering"},
	}},
	"POST /api/v1/connections": {ClassPrincipal, auth.RightConnectionsWrite, "201", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"}, "413": {"body_too_large"}, "422": {"validation_failed", "connection_invalid", "target_invalid", "target_scheme_refused", "target_userinfo_refused", "target_host_refused", "target_host_forbidden", "target_pin_invalid", "target_metadata_refused"}, "500": {"internal_error"}, "503": {"recovering", "draining"},
	}},
	"PATCH /api/v1/connections/{id}": {ClassPrincipal, auth.RightConnectionsWrite, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"}, "404": {"connection_not_found"}, "409": {"revision_conflict"}, "413": {"body_too_large"}, "422": {"validation_failed", "connection_invalid", "target_invalid", "target_scheme_refused", "target_userinfo_refused", "target_host_refused", "target_host_forbidden", "target_pin_invalid", "target_metadata_refused"}, "500": {"internal_error"}, "503": {"recovering", "draining"},
	}},
	"DELETE /api/v1/connections/{id}": {ClassPrincipal, auth.RightConnectionsWrite, "204", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"}, "404": {"connection_not_found"}, "409": {"revision_conflict"}, "413": {"body_too_large"}, "422": {"validation_failed", "connection_invalid", "target_invalid", "target_scheme_refused", "target_userinfo_refused", "target_host_refused", "target_host_forbidden", "target_pin_invalid", "target_metadata_refused"}, "500": {"internal_error"}, "503": {"recovering", "draining"},
	}},
	"POST /api/v1/connections/{id}/test": {ClassPrincipal, auth.RightConnectionsWrite, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"}, "404": {"connection_not_found"}, "409": {"revision_conflict"}, "413": {"body_too_large"}, "422": {"validation_failed", "connection_invalid", "target_invalid", "target_scheme_refused", "target_userinfo_refused", "target_host_refused", "target_host_forbidden", "target_pin_invalid", "target_metadata_refused", "dial_denied", "redirect_denied", "host_forbidden", "rejected", "auth_failed", "connection_disabled"}, "500": {"internal_error"}, "502": {"certificate_pin_changed", "outcome_unknown", "delivery_failed"}, "503": {"recovering", "draining"},
	}},
	"POST /api/v1/interop/connections": {ClassPrincipal, auth.RightProvidersManage, "201", map[string][]string{
		"400": {"body_invalid", "query_invalid", "secret_in_url"}, "401": {"credential_invalid", "source_auth_required", "unauthenticated"}, "403": {"cross_origin_denied", "forbidden"}, "404": {"connection_not_found"}, "409": {"idempotency_conflict", "revision_conflict"}, "413": {"body_too_large"}, "422": {"source_too_large", "source_unsupported", "validation_failed"}, "500": {"internal_error"}, "502": {"source_unavailable"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/interop/connections": {ClassPrincipal, auth.RightProvidersManage, "200", map[string][]string{
		"400": {"body_invalid", "query_invalid", "secret_in_url"}, "401": {"credential_invalid", "source_auth_required", "unauthenticated"}, "403": {"cross_origin_denied", "forbidden"}, "404": {"connection_not_found"}, "409": {"idempotency_conflict", "revision_conflict"}, "413": {"body_too_large"}, "422": {"source_too_large", "source_unsupported", "validation_failed"}, "500": {"internal_error"}, "502": {"source_unavailable"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/interop/imports/preview": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"body_invalid", "query_invalid", "secret_in_url"}, "401": {"credential_invalid", "source_auth_required", "unauthenticated"}, "403": {"cross_origin_denied", "forbidden"}, "404": {"connection_not_found"}, "409": {"idempotency_conflict", "revision_conflict"}, "413": {"body_too_large"}, "422": {"source_too_large", "source_unsupported", "validation_failed"}, "500": {"internal_error"}, "502": {"source_unavailable"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/interop/sync/preview": {ClassPrincipal, auth.RightProvidersManage, "200", map[string][]string{
		"400": {"body_invalid", "query_invalid"}, "401": {"credential_invalid", "unauthenticated"}, "403": {"forbidden"}, "404": {"resource_not_found"}, "409": {"manager_conflict", "preview_stale", "revision_conflict"}, "413": {"body_too_large"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/interop/managers/{id}/reassign": {ClassPrincipal, auth.RightProvidersManage, "200", map[string][]string{
		"400": {"body_invalid", "query_invalid"}, "401": {"credential_invalid", "unauthenticated"}, "403": {"forbidden"}, "404": {"resource_not_found"}, "409": {"manager_conflict", "preview_stale", "revision_conflict"}, "413": {"body_too_large"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"PATCH /api/v1/interop/sync/{id}": {ClassPrincipal, auth.RightProvidersManage, "200", map[string][]string{
		"400": {"body_invalid", "query_invalid"}, "401": {"credential_invalid", "unauthenticated"}, "403": {"forbidden"}, "404": {"resource_not_found"}, "409": {"manager_conflict", "preview_stale", "revision_conflict"}, "413": {"body_too_large"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/interop/sync/membership/preview": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"body_invalid", "query_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"resource_not_found"}, "409": {"preview_stale", "revision_conflict"}, "413": {"body_too_large"}, "422": {"source_unsupported", "validation_failed"}, "500": {"internal_error"}, "503": {"dependency_unavailable", "recovering"},
	}},
	"POST /api/v1/interop/sync/membership": {ClassPrincipal, auth.RightLibraryManage, "202", map[string][]string{
		"400": {"body_invalid", "query_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"resource_not_found"}, "409": {"preview_stale", "revision_conflict"}, "413": {"body_too_large"}, "422": {"source_unsupported", "validation_failed"}, "500": {"internal_error"}, "503": {"dependency_unavailable", "recovering"},
	}},
	"POST /api/v1/interop/sync/tags/preview": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"body_invalid", "query_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"resource_not_found"}, "409": {"preview_stale", "revision_conflict"}, "413": {"body_too_large"}, "422": {"source_unsupported", "validation_failed"}, "500": {"internal_error"}, "503": {"dependency_unavailable", "recovering"},
	}},
	"POST /api/v1/interop/sync/tags": {ClassPrincipal, auth.RightLibraryManage, "202", map[string][]string{
		"400": {"body_invalid", "query_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"resource_not_found"}, "409": {"preview_stale", "revision_conflict"}, "413": {"body_too_large"}, "422": {"source_unsupported", "validation_failed"}, "500": {"internal_error"}, "503": {"dependency_unavailable", "recovering"},
	}},
	"POST /api/v1/interop/sync/profiles/preview": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"body_invalid", "query_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"resource_not_found"}, "409": {"preview_stale", "revision_conflict"}, "413": {"body_too_large"}, "422": {"source_unsupported", "validation_failed"}, "500": {"internal_error"}, "503": {"dependency_unavailable", "recovering"},
	}},
	"POST /api/v1/interop/sync/profiles": {ClassPrincipal, auth.RightLibraryManage, "202", map[string][]string{
		"400": {"body_invalid", "query_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"resource_not_found"}, "409": {"preview_stale", "revision_conflict"}, "413": {"body_too_large"}, "422": {"source_unsupported", "validation_failed"}, "500": {"internal_error"}, "503": {"dependency_unavailable", "recovering"},
	}},
	"POST /api/v1/interop/sync/delay/preview": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"body_invalid", "query_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"resource_not_found"}, "409": {"preview_stale", "revision_conflict"}, "413": {"body_too_large"}, "422": {"source_unsupported", "validation_failed"}, "500": {"internal_error"}, "503": {"dependency_unavailable", "recovering"},
	}},
	"POST /api/v1/interop/sync/delay": {ClassPrincipal, auth.RightLibraryManage, "202", map[string][]string{
		"400": {"body_invalid", "query_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"resource_not_found"}, "409": {"preview_stale", "revision_conflict"}, "413": {"body_too_large"}, "422": {"source_unsupported", "validation_failed"}, "500": {"internal_error"}, "503": {"dependency_unavailable", "recovering"},
	}},
	"POST /api/v1/interop/sync/roots/preview": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"body_invalid", "query_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"resource_not_found"}, "409": {"preview_stale", "revision_conflict"}, "413": {"body_too_large"}, "422": {"source_unsupported", "validation_failed"}, "500": {"internal_error"}, "503": {"dependency_unavailable", "recovering"},
	}},
	"POST /api/v1/interop/sync/roots": {ClassPrincipal, auth.RightLibraryManage, "202", map[string][]string{
		"400": {"body_invalid", "query_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"resource_not_found"}, "409": {"preview_stale", "revision_conflict"}, "413": {"body_too_large"}, "422": {"source_unsupported", "validation_failed"}, "500": {"internal_error"}, "503": {"dependency_unavailable", "recovering"},
	}},
	"POST /api/v1/interop/sync/indexers/preview": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"body_invalid", "query_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"resource_not_found"}, "409": {"preview_stale", "revision_conflict"}, "413": {"body_too_large"}, "422": {"source_unsupported", "validation_failed"}, "500": {"internal_error"}, "503": {"dependency_unavailable", "recovering"},
	}},
	"POST /api/v1/interop/sync/indexers": {ClassPrincipal, auth.RightLibraryManage, "202", map[string][]string{
		"400": {"body_invalid", "query_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"resource_not_found"}, "409": {"preview_stale", "revision_conflict"}, "413": {"body_too_large"}, "422": {"source_unsupported", "validation_failed"}, "500": {"internal_error"}, "503": {"dependency_unavailable", "recovering"},
	}},
	"POST /api/v1/interop/sync/clients/preview": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"body_invalid", "query_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"resource_not_found"}, "409": {"preview_stale", "revision_conflict"}, "413": {"body_too_large"}, "422": {"source_unsupported", "validation_failed"}, "500": {"internal_error"}, "503": {"dependency_unavailable", "recovering"},
	}},
	"POST /api/v1/interop/sync/clients": {ClassPrincipal, auth.RightLibraryManage, "202", map[string][]string{
		"400": {"body_invalid", "query_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"resource_not_found"}, "409": {"preview_stale", "revision_conflict"}, "413": {"body_too_large"}, "422": {"source_unsupported", "validation_failed"}, "500": {"internal_error"}, "503": {"dependency_unavailable", "recovering"},
	}},
	"POST /api/v1/interop/sync/formats/preview": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"body_invalid", "query_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"resource_not_found"}, "409": {"preview_stale", "revision_conflict"}, "413": {"body_too_large"}, "422": {"source_unsupported", "validation_failed"}, "500": {"internal_error"}, "503": {"dependency_unavailable", "recovering"},
	}},
	"POST /api/v1/interop/sync/formats": {ClassPrincipal, auth.RightLibraryManage, "202", map[string][]string{
		"400": {"body_invalid", "query_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"resource_not_found"}, "409": {"preview_stale", "revision_conflict"}, "413": {"body_too_large"}, "422": {"source_unsupported", "validation_failed"}, "500": {"internal_error"}, "503": {"dependency_unavailable", "recovering"},
	}},
	"GET /api/v1/system/updates": {ClassPrincipal, auth.RightStatusRead, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/system/logs": {ClassPrincipal, auth.RightStatusRead, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/system/diagnostics": {ClassPrincipal, auth.RightStatusRead, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "409": {"diagnostics_incomplete"}, "413": {"diagnostics_too_large"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/system/tasks": {ClassPrincipal, auth.RightStatusRead, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/system/tasks/run": {ClassPrincipal, auth.RightProvidersManage, "202", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"cross_origin_denied", "forbidden"}, "413": {"body_too_large"}, "422": {"task_not_runnable", "validation_failed"}, "429": {"task_busy"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/system/updates/check": {ClassPrincipal, auth.RightProvidersManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"}, "409": {"revision_conflict", "idempotency_conflict"}, "410": {"request_retired"}, "413": {"body_too_large"}, "422": {"validation_failed"}, "429": {"update_busy"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/system/backups": {ClassPrincipal, auth.RightStatusRead, "200", map[string][]string{
		"400": {"cursor_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/system/backups": {ClassPrincipal, auth.RightSystemRecover, "200", map[string][]string{
		"401": {"unauthenticated", "credential_invalid"}, "403": {"cross_origin_denied", "forbidden"}, "429": {"backup_busy"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/system/backups/{id}/test": {ClassPrincipal, auth.RightSystemRecover, "200", map[string][]string{
		"401": {"unauthenticated", "credential_invalid"}, "403": {"cross_origin_denied", "forbidden"}, "404": {"backup_not_found"}, "409": {"backup_test_conflict"}, "422": {"backup_test_refused", "validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/system/backup-schedule": {ClassPrincipal, auth.RightStatusRead, "200", map[string][]string{
		"401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"PUT /api/v1/system/backup-schedule": {ClassPrincipal, auth.RightSystemRecover, "200", map[string][]string{
		"401": {"unauthenticated", "credential_invalid"}, "403": {"cross_origin_denied", "forbidden"}, "409": {"revision_conflict"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/system/backup-recovery": {ClassPrincipal, auth.RightStatusRead, "200", map[string][]string{
		"401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/system/recovery": {ClassPrincipal, auth.RightStatusRead, "200", map[string][]string{
		"401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/system/recovery/horizon": {ClassPrincipal, auth.RightSystemRecover, "200", map[string][]string{
		"401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/system/recovery/scope": {ClassPrincipal, auth.RightSystemRecover, "202", map[string][]string{
		"401": {"unauthenticated", "credential_invalid"}, "403": {"cross_origin_denied", "forbidden"}, "409": {"horizon_stale", "scope_changed"}, "422": {"scope_unchecked", "validation_failed"}, "429": {"recovery_scope_busy"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/system/restore-preview": {ClassPrincipal, auth.RightStatusRead, "200", map[string][]string{
		"401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/calendar": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/calendar/zone": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"PATCH /api/v1/calendar/zone": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"409": {"revision_conflict"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/preferences/everyday": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"PATCH /api/v1/preferences/everyday": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"409": {"idempotency_conflict", "revision_conflict"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/preferences/current": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"PATCH /api/v1/preferences/current": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"409": {"bypass_no_preference", "idempotency_conflict", "revision_conflict"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/preferences/locales": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"},
		"500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/calendar/feed-previews": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"body_invalid", "cursor_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"feed_not_found"}, "422": {"feed_too_large", "validation_failed"}, "500": {"internal_error"}, "503": {"dependency_unavailable", "draining", "recovering"},
	}},
	"POST /api/v1/calendar/feeds": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"body_invalid", "cursor_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"feed_not_found"}, "409": {"feed_revoked", "revision_conflict", "token_conflict"}, "422": {"feed_too_large", "validation_failed"}, "500": {"internal_error"}, "503": {"dependency_unavailable", "draining", "recovering"},
	}},
	"GET /api/v1/calendar/feeds": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"body_invalid", "cursor_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"feed_not_found"}, "422": {"feed_too_large", "validation_failed"}, "500": {"internal_error"}, "503": {"dependency_unavailable", "draining", "recovering"},
	}},
	"PATCH /api/v1/calendar/feeds/{id}": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"body_invalid", "cursor_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"feed_not_found"}, "409": {"feed_revoked", "revision_conflict", "token_conflict"}, "422": {"feed_too_large", "validation_failed"}, "500": {"internal_error"}, "503": {"dependency_unavailable", "draining", "recovering"},
	}},
	"DELETE /api/v1/calendar/feeds/{id}": {ClassPrincipal, auth.RightLibraryRead, "204", map[string][]string{
		"400": {"body_invalid", "cursor_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"feed_not_found"}, "409": {"feed_revoked", "revision_conflict", "token_conflict"}, "422": {"feed_too_large", "validation_failed"}, "500": {"internal_error"}, "503": {"dependency_unavailable", "draining", "recovering"},
	}},
	"POST /api/v1/users": {ClassPrincipal, auth.RightAccountsManage, "201", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "409": {"account_create_conflict"}, "413": {"body_too_large"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/requests": {ClassPrincipal, auth.RightRequestsWriteOwn, "201", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"request_not_found"}, "409": {"request_conflict", "request_already_exists"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/requests/join": {ClassPrincipal, auth.RightRequestsWriteOwn, "201", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"request_not_found", "request_no_candidate"}, "409": {"request_conflict"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/requests": {ClassPrincipal, auth.RightRequestsReadOwn, "200", map[string][]string{
		"401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"request_not_found"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/requests/{id}": {ClassPrincipal, auth.RightRequestsReadOwn, "200", map[string][]string{
		"401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"request_not_found"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/requests/{id}/cancel": {ClassPrincipal, auth.RightRequestsWriteOwn, "200", map[string][]string{
		"401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"request_not_found"}, "409": {"request_conflict"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/request-symptoms": {ClassPrincipal, auth.RightRequestsWriteOwn, "201", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"symptom_not_found"}, "409": {"symptom_conflict"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/request-symptoms": {ClassPrincipal, auth.RightRequestsReadOwn, "200", map[string][]string{
		"401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/request-symptoms/{id}": {ClassPrincipal, auth.RightRequestsReadOwn, "200", map[string][]string{
		"401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"symptom_not_found"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/request-symptoms/{id}/history": {ClassPrincipal, auth.RightRequestsReadOwn, "200", map[string][]string{
		"401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"symptom_not_found"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/request-symptoms/{id}/identify": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"symptom_not_found"}, "409": {"symptom_conflict"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/request-symptoms/{id}/resolve": {ClassPrincipal, auth.RightRequestsWriteOwn, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"symptom_not_found"}, "409": {"symptom_conflict"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/request-symptoms/{id}/reopen": {ClassPrincipal, auth.RightRequestsWriteOwn, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"symptom_not_found"}, "409": {"symptom_conflict"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/requests/{id}/decision": {ClassPrincipal, auth.RightRequestsApprove, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"request_not_found"}, "409": {"request_decision_conflict", "request_limit_policy_missing", "request_limit_exceeded"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/settings/request-policy": {ClassPrincipal, auth.RightRequestsApprove, "200", map[string][]string{
		"401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"PATCH /api/v1/settings/request-policy": {ClassPrincipal, auth.RightRequestsApprove, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "409": {"request_policy_conflict"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/compat-keys": {ClassPrincipal, auth.RightKeysManage, "201", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"}, "413": {"body_too_large"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"DELETE /api/v1/compat-keys/{id}": {ClassPrincipal, auth.RightKeysManage, "204", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"}, "404": {"compat_key_not_found"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/system/household-recovery": {ClassPrincipal, auth.RightSystemRecover, "200", map[string][]string{
		"401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/system/household-recovery/choice": {ClassPrincipal, auth.RightSystemRecover, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "409": {"recovery_conflict"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/system/household-module": {ClassPrincipal, "", "200", map[string][]string{
		"401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/system/household-module/stop": {ClassPrincipal, auth.RightSystemRecover, "200", map[string][]string{
		"401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/system/household-module/enable": {ClassPrincipal, auth.RightSystemRecover, "200", map[string][]string{
		"401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/library/selections": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"cursor_invalid", "query_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"}, "404": {"resource_not_found", "selection_not_found"}, "409": {"selection_conflict", "revision_conflict", "request_conflict", "retirement_required", "cursor_stale"}, "422": {"validation_failed", "selection_too_large"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/library/selections/{id}/execute": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"cursor_invalid", "query_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"}, "404": {"resource_not_found", "selection_not_found"}, "409": {"selection_conflict", "revision_conflict", "request_conflict", "retirement_required", "cursor_stale"}, "422": {"validation_failed", "selection_too_large"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/library/selections/{id}/preview": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"cursor_invalid", "query_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"}, "404": {"resource_not_found", "selection_not_found"}, "409": {"selection_conflict", "revision_conflict", "request_conflict", "retirement_required", "cursor_stale"}, "422": {"validation_failed", "selection_too_large"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/library/selections/{id}/receipt": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"400": {"cursor_invalid", "query_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"}, "404": {"resource_not_found", "selection_not_found"}, "409": {"selection_conflict", "revision_conflict", "request_conflict", "retirement_required", "cursor_stale"}, "422": {"validation_failed", "selection_too_large"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/activity/corrections": {ClassPrincipal, auth.RightLibraryManage, "202", map[string][]string{
		"400": {"secret_in_url", "body_invalid", "query_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"resource_not_found"}, "409": {"revision_conflict"}, "422": {"unsupported_action", "validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/activity/corrections/{id}": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"secret_in_url", "body_invalid", "query_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"resource_not_found"}, "409": {"revision_conflict"}, "422": {"unsupported_action", "validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/activity/corrections/matching": {ClassPrincipal, auth.RightLibraryManage, "202", map[string][]string{
		"400": {"secret_in_url", "body_invalid", "query_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"resource_not_found"}, "409": {"revision_conflict"}, "422": {"unsupported_action", "validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/activity/corrections/transfer": {ClassPrincipal, auth.RightLibraryManage, "202", map[string][]string{
		"400": {"secret_in_url", "body_invalid", "query_invalid"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"resource_not_found"}, "409": {"revision_conflict"}, "422": {"unsupported_action", "validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/identity/providers": {ClassPrincipal, auth.RightIdentityManage, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/identity/providers": {ClassPrincipal, auth.RightIdentityManage, "201", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"identity_not_found"}, "409": {"identity_conflict", "revision_conflict", "provider_disabled"}, "413": {"body_too_large"}, "422": {"validation_failed", "secret_required", "user_not_found"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"PATCH /api/v1/identity/providers/{id}": {ClassPrincipal, auth.RightIdentityManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"identity_not_found"}, "409": {"identity_conflict", "revision_conflict", "provider_disabled"}, "413": {"body_too_large"}, "422": {"validation_failed", "secret_required", "user_not_found"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/identity/bindings": {ClassPrincipal, auth.RightIdentityManage, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/identity/bindings": {ClassPrincipal, auth.RightIdentityManage, "201", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"identity_not_found"}, "409": {"identity_conflict", "revision_conflict", "provider_disabled"}, "413": {"body_too_large"}, "422": {"validation_failed", "forward_config_invalid", "secret_required", "user_not_found"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/identity/bindings/{id}/unbind": {ClassPrincipal, auth.RightIdentityManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"identity_not_found"}, "409": {"identity_conflict", "revision_conflict", "provider_disabled"}, "413": {"body_too_large"}, "422": {"validation_failed", "secret_required", "user_not_found"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/identity/bindings/{id}/relink": {ClassPrincipal, auth.RightIdentityManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"identity_not_found"}, "409": {"identity_conflict", "revision_conflict", "provider_disabled"}, "413": {"body_too_large"}, "422": {"validation_failed", "secret_required", "user_not_found"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/identity/bindings/{id}/observation": {ClassPrincipal, auth.RightIdentityManage, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"identity_not_found"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/identity/forward": {ClassPrincipal, auth.RightIdentityManage, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"PUT /api/v1/identity/forward": {ClassPrincipal, auth.RightIdentityManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"identity_not_found"}, "409": {"identity_conflict", "revision_conflict"}, "413": {"body_too_large"}, "422": {"validation_failed", "forward_config_invalid"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/identity/start": {ClassLogin, "", "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"credentials_invalid"}, "403": {"cross_origin_denied"}, "404": {"identity_not_found"}, "409": {"provider_disabled"}, "413": {"body_too_large"}, "422": {"validation_failed"}, "500": {"internal_error"}, "502": {"oidc_unavailable"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/identity/callback": {ClassLogin, "", "302", map[string][]string{
		"400": {"secret_in_url"}, "401": {"credentials_invalid"}, "403": {"cross_origin_denied"}, "404": {"identity_not_found"}, "409": {"provider_disabled"}, "422": {"validation_failed"}, "500": {"internal_error"}, "502": {"oidc_unavailable"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/identity/providers/public": {ClassLogin, "", "200", map[string][]string{
		"400": {"secret_in_url"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/keys": {ClassPrincipal, auth.RightKeysManage, "200", map[string][]string{
		"400": {"body_invalid", "cursor_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"key_not_found"}, "409": {"revision_conflict"}, "413": {"body_too_large"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"recovering"},
	}},
	"PATCH /api/v1/keys/{id}": {ClassPrincipal, auth.RightKeysManage, "200", map[string][]string{
		"400": {"body_invalid", "cursor_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"key_not_found"}, "409": {"revision_conflict"}, "413": {"body_too_large"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"recovering"},
	}},
	"POST /api/v1/keys/{id}/revoke": {ClassPrincipal, auth.RightKeysManage, "200", map[string][]string{
		"400": {"body_invalid", "cursor_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"key_not_found"}, "409": {"revision_conflict"}, "413": {"body_too_large"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"recovering"},
	}},
	"GET /api/v1/onboarding": {ClassPrincipal, auth.RightStatusRead, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "500": {"internal_error"}, "503": {"draining", "recovering", "owner_unavailable"},
	}},
	"GET /api/v1/onboarding/health": {ClassPrincipal, auth.RightLibraryManage, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering", "owner_unavailable"},
	}},
	"GET /api/v1/onboarding/routes/{rootId}": {ClassPrincipal, auth.RightStatusRead, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"root_not_found"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"draining", "recovering", "owner_unavailable"},
	}},
	"POST /api/v1/onboarding/steps/{step}/transition": {ClassPrincipal, auth.RightSystemRecover, "200", map[string][]string{
		"400": {"secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "409": {"progress_conflict", "request_conflict", "operation_pending"}, "422": {"validation_failed", "step_receipt_invalid"}, "500": {"internal_error"}, "503": {"draining", "recovering", "owner_unavailable"},
	}},
	"GET /api/v1/settings/catalog": {ClassPrincipal, auth.RightProvidersManage, "200", map[string][]string{
		"401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"resource_not_found"}, "409": {"schema_changed", "client_key_unavailable"}, "422": {"validation_failed", "schema_unsupported", "field_invalid", "secret_required", "patch_empty"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/settings/resources": {ClassPrincipal, auth.RightProvidersManage, "200", map[string][]string{
		"401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"resource_not_found"}, "409": {"schema_changed", "client_key_unavailable"}, "422": {"validation_failed", "schema_unsupported", "field_invalid", "secret_required", "patch_empty"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/settings/schemas/{kind}/{id}": {ClassPrincipal, auth.RightProvidersManage, "200", map[string][]string{
		"401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"resource_not_found"}, "409": {"schema_changed", "client_key_unavailable"}, "422": {"validation_failed", "schema_unsupported", "field_invalid", "secret_required", "patch_empty"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/settings/resources/{kind}/{id}": {ClassPrincipal, auth.RightProvidersManage, "200", map[string][]string{
		"401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"resource_not_found"}, "409": {"schema_changed", "client_key_unavailable"}, "422": {"validation_failed", "schema_unsupported", "field_invalid", "secret_required", "patch_empty"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"POST /api/v1/settings/resources/{kind}/{id}/save": {ClassPrincipal, auth.RightProvidersManage, "200", map[string][]string{
		"400": {"body_invalid", "secret_in_url"}, "401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden", "cross_origin_denied"}, "404": {"resource_not_found"}, "409": {"revision_conflict", "schema_changed", "client_key_unavailable", "request_conflict"}, "413": {"body_too_large"}, "422": {"validation_failed", "schema_unsupported", "field_invalid", "secret_required", "patch_empty"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/settings/operations/{operationId}": {ClassPrincipal, auth.RightProvidersManage, "200", map[string][]string{
		"401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"resource_not_found"}, "409": {"schema_changed", "client_key_unavailable"}, "422": {"validation_failed", "schema_unsupported", "field_invalid", "secret_required", "patch_empty"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/settings/resources/{kind}/{id}/operations": {ClassPrincipal, auth.RightProvidersManage, "200", map[string][]string{
		"401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"resource_not_found"}, "409": {"schema_changed", "client_key_unavailable"}, "422": {"validation_failed", "schema_unsupported", "field_invalid", "secret_required", "patch_empty"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/discover": {ClassPrincipal, auth.RightLibraryRead, "200", map[string][]string{
		"401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "422": {"validation_failed", "forbidden_filter"}, "500": {"internal_error"}, "503": {"draining", "recovering"},
	}},
	"GET /api/v1/connections/outcomes": {ClassPrincipal, auth.RightConnectionsRead, "200", map[string][]string{
		"401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"outcome_not_found"}, "500": {"internal_error"}, "503": {"recovering"},
	}},
	"GET /api/v1/connections/outcomes/{id}": {ClassPrincipal, auth.RightConnectionsRead, "200", map[string][]string{
		"401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "404": {"outcome_not_found"}, "422": {"validation_failed"}, "500": {"internal_error"}, "503": {"recovering"},
	}},
	"GET /api/v1/connections/health": {ClassPrincipal, auth.RightConnectionsRead, "200", map[string][]string{
		"401": {"unauthenticated", "credential_invalid"}, "403": {"forbidden"}, "500": {"internal_error"}, "503": {"recovering"},
	}},
}

func TestOpenAPISemantics(t *testing.T) {
	d := parse(t, committed(t))
	seen := 0
	for path, item := range d.Paths {
		for method, op := range item {
			key := strings.ToUpper(method) + " " + path
			want, ok := expected[key]
			if !ok {
				t.Errorf("%s is in the document but not in the API contract", key)
				continue
			}
			seen++
			if op.Class != want.class || op.Right != want.right {
				t.Errorf("%s: class %q right %q, want %q %q", key, op.Class, op.Right, want.class, want.right)
			}
			statuses := slices.Sorted(maps.Keys(op.Responses))
			wantStatuses := append(slices.Sorted(maps.Keys(want.errors)), want.success)
			if key == "GET /api/v1/users" {
				wantStatuses = append(wantStatuses, "304")
			}
			slices.Sort(wantStatuses)
			if !slices.Equal(statuses, wantStatuses) {
				t.Errorf("%s: statuses %v, want %v", key, statuses, wantStatuses)
			}
			for status, codes := range want.errors {
				resp := op.Responses[status]
				if got := slices.Sorted(slices.Values(resp.Codes)); !slices.Equal(got, slices.Sorted(slices.Values(codes))) {
					t.Errorf("%s %s: codes %v, want %v", key, status, resp.Codes, codes)
				}
				if s := resp.Content["application/problem+json"].Schema; s.Ref != "#/components/schemas/Problem" {
					t.Errorf("%s %s: error body %q, want the Problem schema", key, status, s.Ref)
				}
			}
			switch op.Class {
			case ClassLogin:
				if len(op.Security) != 0 {
					t.Errorf("%s: login must be reachable without a principal", key)
				}
			case ClassPrincipal:
				if fmt.Sprint(op.Security) != "[map[cookie:[]] map[X-Api-Key:[]]]" {
					t.Errorf("%s: security %v, want cookie or X-Api-Key", key, op.Security)
				}
			case ClassSetup:
				if len(op.Security) != 1 || op.Security[0]["setup"] == nil {
					t.Errorf("%s: security %v, want the setup bearer", key, op.Security)
				}
			}
		}
	}
	if seen != len(expected) {
		t.Errorf("the document holds %d of the %d contract operations", seen, len(expected))
	}
	for _, name := range []string{"cookie", "X-Api-Key", "setup"} {
		if d.Components.SecuritySchemes[name] == nil {
			t.Errorf("security scheme %s is not declared", name)
		}
	}
	if d.Components.SecuritySchemes["X-Api-Key"]["in"] != "header" || d.Components.SecuritySchemes["cookie"]["in"] != "cookie" {
		t.Errorf("security schemes %v", d.Components.SecuritySchemes)
	}

	schemas := d.Components.Schemas
	for name, schema := range schemas {
		for _, key := range []string{"username_key", "usernameKey"} {
			if _, exists := schema.Properties[key]; exists {
				t.Errorf("%s exposes private username key %s", name, key)
			}
		}
	}
	for _, name := range []string{"Problem", "ProblemError"} {
		if _, ok := schemas[name].Properties["value"]; ok {
			t.Errorf("%s has a value member: a problem must never echo input", name)
		}
	}
	if pw := schemas["Credentials"].Properties["password"]; !pw.WriteOnly {
		t.Error("Credentials.password is not writeOnly")
	}
	if got := schemas["Status"].Properties["state"].Enum; !slices.Equal(got, []string{"starting", "recovering", "ready", "draining"}) {
		t.Errorf("Status.state enum %v", got)
	}
	if rights := schemas["Session"].Properties["rights"]; rights.MaxItems == nil || *rights.MaxItems != 14 || rights.Items == nil {
		t.Error("Session.rights must bound the fourteen current rights on each array item")
	}
	// installId is additive: it is present on every real response, and a client
	// that predates it keeps decoding the same document.
	if got := schemas["Session"].Required; !slices.Equal(got, []string{"rights", "credential", "restoreEpoch", "localBypassEnabled", "canLogout"}) {
		t.Errorf("Session required fields %v", got)
	}
	// The installation identity is public and non-secret, and its shape is the
	// one the hello frame carries: 12 lowercase hex digits.
	if got := schemas["Session"].Properties["installId"].Pattern; got != "^[0-9a-f]{12}$" {
		t.Errorf("Session.installId pattern %q", got)
	}
	if got := schemas["EventHello"].Properties["installId"].Pattern; got != "^[0-9a-f]{12}$" {
		t.Errorf("EventHello.installId pattern %q", got)
	}
	for _, name := range []string{"EventHello", "EventResync", "EventJob", "EventUsers", "EventSystem"} {
		if schemas[name].Type == nil {
			t.Errorf("event component %s is not in the document", name)
		}
	}
	if job := schemas["EventJob"].Properties["job"]; job.Ref != "#/components/schemas/Job" {
		t.Errorf("EventJob.job ref %q, want the jobs read model", job.Ref)
	}
	// user is optional so the direct-peer grant can answer without inventing a
	// user; the warning and logout facts are always present.
	session := schemas["Session"]
	if session.Properties["user"].Ref != "#/components/schemas/User" {
		t.Error("Session.user is not a User")
	}
	if got := session.Properties["credential"].Enum; !slices.Contains(got, "local_bypass") {
		t.Errorf("Session.credential enum %v lacks the direct-peer grant", got)
	}
	for _, name := range []string{"localBypassEnabled", "canLogout"} {
		if got := session.Properties[name].Type; got != "boolean" {
			t.Errorf("Session.%s type %v, want boolean", name, got)
		}
	}
	// No response body, at any depth, has a password, token or verifier member.
	for key, item := range d.Paths {
		for method, op := range item {
			for status, resp := range op.Responses {
				for _, media := range resp.Content {
					if leak := secretMember(schemas, media.Schema, map[string]bool{}); leak != "" {
						t.Errorf("%s %s %s: response member %q", strings.ToUpper(method), key, status, leak)
					}
				}
			}
		}
	}
	t.Logf("OPENAPI-SEMANTICS operations=%d", seen)
}

func secretMember(schemas map[string]docSchema, s docSchema, seen map[string]bool) string {
	if s.Ref != "" {
		name := strings.TrimPrefix(s.Ref, "#/components/schemas/")
		if seen[name] {
			return ""
		}
		seen[name] = true
		return secretMember(schemas, schemas[name], seen)
	}
	for prop, p := range s.Properties {
		lower := strings.ToLower(prop)
		for _, w := range []string{"password", "token", "verifier", "phc", "secret"} {
			if strings.Contains(lower, w) {
				return prop
			}
		}
		if leak := secretMember(schemas, p, seen); leak != "" {
			return leak
		}
	}
	if s.Items != nil {
		return secretMember(schemas, *s.Items, seen)
	}
	return ""
}

// fakeService answers the setup operation with a fixed outcome.
type fakeService struct{ err error }

func (f fakeService) ListUsers(_ context.Context, _ auth.UserQuery, visit func(auth.UserCollection) error) error {
	if f.err != nil {
		return f.err
	}
	return visit(auth.UserCollection{Items: []auth.User{}, InstallID: "123456abcdef", RestoreEpoch: 1, SchemaVersion: 2, Revision: 1})
}
func (f fakeService) UpdateUser(context.Context, auth.Actor, int64, auth.UserPatch) (auth.User, error) {
	return auth.User{}, f.err
}
func (f fakeService) CreateAccount(context.Context, auth.Actor, auth.AccountCreate) (auth.AccountCreateResult, error) {
	return auth.AccountCreateResult{}, f.err
}

func (f fakeService) Login(context.Context, string, string) (auth.Session, string, error) {
	return auth.Session{User: auth.User{ID: 1, Username: "admin", Role: auth.RoleAdmin, Revision: 1}}, "boxset=synthetic; Path=/; HttpOnly; Secure; SameSite=Strict", f.err
}
func (f fakeService) Logout(context.Context) (string, error) { return "", f.err }

func (f fakeService) CreateFirstAdmin(context.Context, auth.Principal, string, string) (auth.User, error) {
	return auth.User{ID: 1, Username: "admin", Role: auth.RoleAdmin, Revision: 1}, f.err
}
func (f fakeService) Status(context.Context) (Status, error) { return Status{}, f.err }

func (f fakeService) ListJobs(context.Context, jobs.Query) (jobs.Page, error) {
	return jobs.Page{}, f.err
}

func (f fakeService) Events() *events.Hub { return nil }

func (f fakeService) Installation(context.Context) (string, error) {
	return "123456abcdef", f.err
}
func (f fakeService) InteropConnect(context.Context, auth.Actor, interop.InteropConnectionCreate) (interop.ConnectionMeta, error) {
	return interop.ConnectionMeta{ID: "1", Revision: "1", Label: "source", RedactedOrigin: "http://127.0.0.1:8989", CredentialConfigured: true, State: "supported"}, f.err
}
func (f fakeService) InteropConnections(context.Context, auth.Actor, interop.PageQuery) (interop.ConnectionPage, error) {
	return interop.ConnectionPage{Items: []interop.ConnectionMeta{}, Revision: "0"}, f.err
}
func (f fakeService) InteropPreview(context.Context, auth.Actor, interop.SelectionInput) (interop.ImportReport, error) {
	return interop.ImportReport{ID: "1", Revision: "2", Phase: "preview", Completeness: "complete", Issues: []interop.ImportIssue{}}, f.err
}

func (f fakeService) CreateCompatKey(context.Context, string, string) (CompatKeyCreated, error) {
	return CompatKeyCreated{ID: 1, Username: "owner", Scope: "read", Key: "0123456789abcdef0123456789abcdef"}, f.err
}
func (f fakeService) RevokeCompatKey(context.Context, int64) (bool, error) {
	return true, f.err
}

// Huma's own errors and the domain errors map to their documented problems,
// and none echoes the submitted values.
func TestSetupErrorMapping(t *testing.T) {
	t.Run("unknown property names never leave validation", func(t *testing.T) {
		mux := http.NewServeMux()
		New(mux, fakeService{})
		r := httptest.NewRequest(http.MethodPost, "/api/v1/setup", strings.NewReader(`{"username":"admin","password":"valid-long-password","property-secret-sentinel":true}`))
		r.Header.Set("Content-Type", "application/json")
		r = r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: []string{auth.RightSetupCreate}}))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		var problem Problem
		if err := json.Unmarshal(w.Body.Bytes(), &problem); err != nil {
			t.Fatal(err)
		}
		if w.Code != 422 || strings.Contains(w.Body.String(), "property-secret-sentinel") || strings.Contains(w.Body.String(), `"value"`) {
			t.Fatalf("unknown property must produce a value-free 422 without its name")
		}
		if len(problem.Errors) != 1 || problem.Errors[0].Location != "body" || problem.Errors[0].Message != "invalid value" {
			t.Fatalf("unknown property location/message must be fixed generic values: %+v", problem.Errors)
		}
	})
	t.Run("known field locations survive serialization", func(t *testing.T) {
		for _, field := range []string{"username", "password"} {
			body := map[string]string{"username": "admin", "password": "valid-long-password"}
			if field == "username" {
				body[field] = "name\u202eformat"
			} else {
				body[field] = "short"
			}
			encoded, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			mux := http.NewServeMux()
			New(mux, fakeService{})
			r := httptest.NewRequest(http.MethodPost, "/api/v1/setup", bytes.NewReader(encoded))
			r.Header.Set("Content-Type", "application/json")
			r = r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: []string{auth.RightSetupCreate}}))
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, r)
			var problem Problem
			if err := json.Unmarshal(w.Body.Bytes(), &problem); err != nil {
				t.Fatal(err)
			}
			if w.Code != 422 || len(problem.Errors) != 1 || problem.Errors[0].Location != "body."+field || problem.Errors[0].Message != "invalid value" || strings.Contains(w.Body.String(), body[field]) || strings.Contains(w.Body.String(), `"value"`) {
				t.Fatalf("%s: expected exact safe field location and generic message without submitted value: %s", field, w.Body.String())
			}
		}
	})
	const sentinel = "pw-S3NT1NEL-0451"
	call := func(svc Service, path, body string) (*httptest.ResponseRecorder, map[string]any) {
		mux := http.NewServeMux()
		New(mux, svc)
		h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mux.ServeHTTP(w, r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: []string{auth.RightSetupCreate}})))
		})
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var m map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &m)
		if strings.Contains(w.Body.String(), sentinel) || strings.Contains(w.Body.String(), `"value"`) {
			t.Errorf("body %q echoes input", body)
		}
		return w, m
	}
	valid := `{"username":"admin","password":"` + sentinel + `"}`
	for _, c := range []struct {
		svc    Service
		path   string
		body   string
		status int
		code   string
		retry  string
	}{
		{fakeService{}, "/api/v1/setup", valid, 201, "", ""},
		{fakeService{err: auth.ErrSetupCompleted}, "/api/v1/setup", valid, 409, "setup_completed", ""},
		{fakeService{err: auth.ErrSetupCredential}, "/api/v1/setup", valid, 401, "setup_credential_invalid", ""},
		{fakeService{err: auth.ErrHashBusy}, "/api/v1/setup", valid, 429, "hash_busy", "2"},
		{fakeService{}, "/api/v1/setup", `{"username":"admin","password":"` + sentinel, 400, "body_invalid", ""},
		{fakeService{}, "/api/v1/setup", `{"username":"admin","password":"short"}`, 422, "validation_failed", ""},
		{fakeService{}, "/api/v1/setup", `{"username":"","password":"` + sentinel + `"}`, 422, "validation_failed", ""},
		{fakeService{}, "/api/v1/setup", `{"username":"admin","password":"` + sentinel + `","extra":"` + sentinel + `"}`, 422, "validation_failed", ""},
		{fakeService{}, "/api/v1/setup", `{"username":"admin","password":"` + strings.Repeat("x", 1025) + `"}`, 422, "validation_failed", ""},
		{fakeService{}, "/api/v1/setup", `{"username":"admin","password":"` + strings.Repeat("é", 600) + `"}`, 422, "validation_failed", ""},
		{fakeService{}, "/api/v1/setup", `{"username":"admin","password":"` + strings.Repeat("x", 2<<20) + `"}`, 413, "body_too_large", ""},
		{fakeService{}, "/api/v1/session", valid, 201, "", ""},
		{fakeService{err: auth.ErrCredentialsInvalid}, "/api/v1/session", valid, 401, "credentials_invalid", ""},
		{fakeService{err: auth.ErrHashBusy}, "/api/v1/session", valid, 429, "hash_busy", "2"},
	} {
		w, m := call(c.svc, c.path, c.body)
		if w.Code != c.status || (c.code != "" && m["code"] != c.code) || w.Header().Get("Retry-After") != c.retry {
			t.Errorf("%.60s: %d %v Retry-After %q, want %d %s %q", c.body, w.Code, m["code"], w.Header().Get("Retry-After"), c.status, c.code, c.retry)
		}
		if c.code != "" && !strings.HasPrefix(w.Header().Get("Content-Type"), "application/problem+json") {
			t.Errorf("%.60s: Content-Type %q", c.body, w.Header().Get("Content-Type"))
		}
		if c.status == 422 {
			errs, _ := m["errors"].([]any)
			if len(errs) == 0 {
				t.Errorf("%.60s: 422 without errors[]", c.body)
			}
			for _, e := range errs {
				entry, _ := e.(map[string]any)
				if _, ok := entry["value"]; ok || entry["location"] == nil || entry["code"] == nil {
					t.Errorf("%.60s: error entry %v", c.body, entry)
				}
			}
		}
		if c.status == 201 {
			user, _ := m["user"].(map[string]any)
			if user["username"] != "admin" || user["role"] != "admin" || len(user) != 6 {
				t.Errorf("201 body %v", m)
			}
		}
	}
}
