// Package api is Boxset's native HTTP API: thin Huma operations over the
// domain services, the problem model every error uses and the operation table
// the server's route guard classifies requests by. The OpenAPI 3.1 document is
// generated from the registered operations (`boxset openapi`) and committed as
// openapi.json; it is never edited by hand.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/events"
	"github.com/ViktorsBaikers/Boxset/internal/ingest"
	"github.com/ViktorsBaikers/Boxset/internal/interop"
	"github.com/ViktorsBaikers/Boxset/internal/jobs"
)

// Prefix is the path every native API route starts with.
const Prefix = "/api/v1"

// nativeJSONBodyBytes is the transport bound of the native JSON request cap. The
// decoder admits ingest.MaxJSONBytes inclusive, while huma refuses a body that
// reaches its MaxBodyBytes, so the transport bound is one byte above the cap:
// exactly ingest.MaxJSONBytes is admitted and its successor is 413 body_too_large.
const nativeJSONBodyBytes = ingest.MaxJSONBytes + 1

// openAPIPath is where Huma serves the document (".json", "-3.0.json",
// ".yaml" and "-3.0.yaml"); those four routes need a principal of any right.
const openAPIPath = Prefix + "/openapi"

// Credential classes of the route guard (architecture § Route guard order).
const (
	ClassPublicDoc = "public-doc"
	ClassLogin     = "login"
	ClassSetup     = "setup"
	ClassPrincipal = "principal"
)

// Route is one native API route as the guard sees it: its ServeMux pattern,
// credential class, the right a principal needs ("" = any right) and whether its
// response outlives the request read.
type Route struct {
	Pattern string
	Class   string
	Right   string
	// Stream marks a route whose response outlives its request read: the stream
	// serves one connection for as long as the client keeps it, so it is answered
	// outside the read budget the request's own read was charged to.
	Stream bool
}

// Service is the domain behind the operations.
type Service interface {
	ListUsers(context.Context, auth.UserQuery, func(auth.UserCollection) error) error
	UpdateUser(context.Context, auth.Actor, int64, auth.UserPatch) (auth.User, error)
	CreateAccount(context.Context, auth.Actor, auth.AccountCreate) (auth.AccountCreateResult, error)
	Login(context.Context, string, string) (auth.Session, string, error)
	Logout(context.Context) (string, error)
	// CreateFirstAdmin creates the first admin for the setup principal p.
	CreateFirstAdmin(ctx context.Context, p auth.Principal, username, password string) (auth.User, error)
	// Status is the current lifecycle snapshot.
	Status(ctx context.Context) (Status, error)
	// ListJobs is one page of durable work the caller may read.
	ListJobs(ctx context.Context, q jobs.Query) (jobs.Page, error)
	// Events is the installation's one event hub the stream operation serves.
	Events() *events.Hub
	// Installation is the ready-time installation identity the session reports.
	Installation(ctx context.Context) (string, error)
	InteropConnect(ctx context.Context, actor auth.Actor, in interop.InteropConnectionCreate) (interop.ConnectionMeta, error)
	InteropConnections(ctx context.Context, actor auth.Actor, q interop.PageQuery) (interop.ConnectionPage, error)
	InteropPreview(ctx context.Context, actor auth.Actor, in interop.SelectionInput) (interop.ImportReport, error)
	// CreateCompatKey issues one 32-hex compatibility key for username
	// at scope; the raw key is returned once and only its verifier stored.
	CreateCompatKey(ctx context.Context, username, scope string) (CompatKeyCreated, error)
	// RevokeCompatKey revokes one issued compatibility key by id;
	// false means no live key carried that id.
	RevokeCompatKey(ctx context.Context, id int64) (bool, error)
}

// ProfileService is the settings-profile capability. The composition supplies it
// when the profile owner is attached; a test double that does not need it still
// satisfies the smaller Service surface.
type ProfileService interface {
	ListProfiles(ctx context.Context) ([]Profile, error)
	UpdateProfile(ctx context.Context, name string, patch ProfilePatch) (Profile, error)
}

// ManagerService is the declared-manager capability. The composition supplies
// it when the manager owner is attached; a service without it answers 503
// recovering on manager routes instead of a fabricated success.
type ManagerService interface {
	InteropPreviewSync(ctx context.Context, actor auth.Actor, in interop.SyncInput) (interop.SyncPreview, error)
	InteropReassignManager(ctx context.Context, actor auth.Actor, in interop.ManagerReassignment) (interop.ManagerScope, error)
	InteropSyncConfig(ctx context.Context, actor auth.Actor, id string, patch interop.SyncConfigPatch) (interop.ManagerScope, error)
}

// MembershipSyncService is the membership/monitoring reconcile capability.
type MembershipSyncService interface {
	InteropPreviewMembershipSync(ctx context.Context, actor auth.Actor, in interop.MembershipPreviewInput) (interop.MembershipPreview, error)
	InteropExecuteMembershipSync(ctx context.Context, actor auth.Actor, in interop.MembershipExecuteInput) (interop.MembershipOperation, error)
}

// TagsSyncService is the tag reconcile capability.
type TagsSyncService interface {
	InteropPreviewTagsSync(ctx context.Context, actor auth.Actor, in interop.TagsPreviewInput) (interop.TagsPreview, error)
	InteropExecuteTagsSync(ctx context.Context, actor auth.Actor, in interop.TagsExecuteInput) (interop.TagsOperation, error)
}

// ProfilesSyncService is the quality-profile reconcile capability.
type ProfilesSyncService interface {
	InteropPreviewProfilesSync(ctx context.Context, actor auth.Actor, in interop.ProfilesPreviewInput) (interop.ProfilesPreview, error)
	InteropExecuteProfilesSync(ctx context.Context, actor auth.Actor, in interop.ProfilesExecuteInput) (interop.ProfilesOperation, error)
}

// DelaySyncService is the delay/release profile reconcile capability.
type DelaySyncService interface {
	InteropPreviewDelayReleaseSync(ctx context.Context, actor auth.Actor, in interop.DelayReleasePreviewInput) (interop.DelayReleasePreview, error)
	InteropExecuteDelayReleaseSync(ctx context.Context, actor auth.Actor, in interop.DelayReleaseExecuteInput) (interop.DelayReleaseOperation, error)
}

// RootsSyncService is the root-configuration reconcile capability.
type RootsSyncService interface {
	InteropPreviewRootSync(ctx context.Context, actor auth.Actor, in interop.RootPreviewInput) (interop.RootPreview, error)
	InteropExecuteRootSync(ctx context.Context, actor auth.Actor, in interop.RootExecuteInput) (interop.RootOperation, error)
}

// IndexersSyncService is the indexer reconcile capability.
type IndexersSyncService interface {
	InteropPreviewIndexersSync(ctx context.Context, actor auth.Actor, in interop.IndexerPreviewInput) (interop.IndexerPreview, error)
	InteropExecuteIndexersSync(ctx context.Context, actor auth.Actor, in interop.IndexerExecuteInput) (interop.IndexerOperation, error)
}

// ClientsSyncService is the download-client reconcile capability.
type ClientsSyncService interface {
	InteropPreviewClientsSync(ctx context.Context, actor auth.Actor, in interop.ClientPreviewInput) (interop.ClientPreview, error)
	InteropExecuteClientsSync(ctx context.Context, actor auth.Actor, in interop.ClientExecuteInput) (interop.ClientOperation, error)
}

// FormatsSyncService is the custom-format reconcile capability.
type FormatsSyncService interface {
	InteropPreviewFormatsSync(ctx context.Context, actor auth.Actor, in interop.FormatsPreviewInput) (interop.FormatsPreview, error)
	InteropExecuteFormatsSync(ctx context.Context, actor auth.Actor, in interop.FormatsExecuteInput) (interop.FormatsOperation, error)
}

// operation is the documented contract of one operation: its guard class and
// right, the error codes each status may carry, whether its response outlives the
// request read and its typed registration.
type operation struct {
	op       huma.Operation
	class    string
	right    string
	stream   bool
	errors   map[int][]string
	register func(huma.API, huma.Operation)
}

// New registers every operation on mux, over svc, and returns the guard's
// routes for them, the four document routes included.
func New(mux *http.ServeMux, svc Service) (huma.API, []Route) {
	config := huma.DefaultConfig("Boxset", "1")
	config.OpenAPIPath = openAPIPath
	config.DocsPath = ""
	config.SchemasPath = ""
	config.CreateHooks = nil // no $schema links: there is no schemas route
	config.Components.SecuritySchemes = map[string]*huma.SecurityScheme{
		"cookie":    {Type: "apiKey", In: "cookie", Name: "boxset", Description: "Session cookie boxset-INSTALLATION_ID, or __Host-boxset-INSTALLATION_ID over TLS."},
		"X-Api-Key": {Type: "apiKey", In: "header", Name: "X-Api-Key"},
		"setup":     {Type: "http", Scheme: "bearer", Description: "The one-time setup token from `boxset setup-token` or BOXSET_SETUP_TOKEN."},
	}
	a := humago.New(mux, config)
	h := &handlers{svc: svc}

	routes := []Route{}
	for _, suffix := range []string{".json", "-3.0.json", ".yaml", "-3.0.yaml"} {
		routes = append(routes, Route{Pattern: http.MethodGet + " " + openAPIPath + suffix, Class: ClassPrincipal})
	}
	for _, o := range h.operations() {
		routes = append(routes, register(a, o))
	}
	registerEvents(a)
	return a, routes
}

// registerEvents puts every event component in the document explicitly: a
// stream response has no JSON body to derive them from, so the frame payloads
// are registered by name and referenced from the stream's own 200 response,
// which is what keeps them in the document. The media type is the union of
// those payloads and carries no type of its own, so the generated client types
// a frame as one of the components instead of an impossible intersection.
func registerEvents(a huma.API) {
	registry := a.OpenAPI().Components.Schemas
	refs := make([]*huma.Schema, 0, 6)
	for _, payload := range []any{events.EventHello{}, events.EventResync{}, EventJob{}, EventUsers{}, EventSystem{}, EventMovie{}, EventIndexers{}, EventConnections{}, EventInterop{}, EventRequest{}, LogEntry{}} {
		refs = append(refs, registry.Schema(reflect.TypeOf(payload), true, ""))
	}
	op := a.OpenAPI().Paths[Prefix+"/events"].Get
	op.Responses["200"].Content = map[string]*huma.MediaType{
		"text/event-stream": {
			Schema: &huma.Schema{
				Description: "One server-sent frame at a time; the data line is one of these components.",
				OneOf:       refs,
			},
		},
	}
	// huma documents 422 beside any declared error whose operation has an input, and
	// this operation's only input is the unbounded cursor header: a cursor it cannot
	// parse is the stream's own resync{invalid_id}, and an over-long one is refused
	// by the server's header bound before the handler. No validation refusal is
	// reachable, so the recorded errors stay 401, 403, 429 stream_cap and 503 draining.
	delete(op.Responses, "422")
}

// Document is the OpenAPI document exactly as GET /api/v1/openapi.json serves it.
func Document() ([]byte, error) {
	a, _ := New(http.NewServeMux(), nil)
	return json.Marshal(a.OpenAPI())
}

var principalSecurity = []map[string][]string{{"cookie": {}}, {"X-Api-Key": {}}}

func register(a huma.API, o operation) Route {
	codes := map[int][]string{http.StatusInternalServerError: {"internal_error"}}
	for status, c := range o.errors {
		codes[status] = c
		o.op.Errors = append(o.op.Errors, status)
	}
	o.op.Extensions = map[string]any{"x-boxset-class": o.class}
	if o.right != "" {
		o.op.Extensions["x-boxset-right"] = o.right
	}
	switch o.class {
	case ClassPrincipal:
		o.op.Security = principalSecurity
	case ClassSetup:
		o.op.Security = []map[string][]string{{"setup": {}}}
	}
	o.register(a, o.op)
	item := a.OpenAPI().Paths[o.op.Path]
	doc := item.Get
	if o.op.Method == http.MethodPost {
		doc = item.Post
	}
	if o.op.Method == http.MethodDelete {
		doc = item.Delete
	}
	if o.op.Method == http.MethodPatch {
		doc = item.Patch
	}
	if o.op.Method == http.MethodPut {
		doc = item.Put
	}
	for status, resp := range doc.Responses {
		n, err := strconv.Atoi(status)
		if err != nil || n < 400 {
			continue
		}
		c, ok := codes[n]
		if !ok {
			c = []string{defaultCode(n)}
		}
		resp.Extensions = map[string]any{"x-boxset-codes": c}
	}
	return Route{Pattern: o.op.Method + " " + o.op.Path, Class: o.class, Right: o.right, Stream: o.stream}
}

type handlers struct{ svc Service }

func (h *handlers) operations() []operation {
	ops := h.operationsBase()
	ops = append(ops, profileOperations(h)...)
	ops = append(ops, indexerOperations(h)...)
	ops = append(ops, movieOperations(h)...)
	ops = append(ops, seriesOperations(h)...)
	ops = append(ops, seriesDetailOperations(h)...)
	ops = append(ops, seriesCalendarOperations(h)...)
	ops = append(ops, libraryOperations(h)...)
	ops = append(ops, libraryNavigationOperations(h)...)
	ops = append(ops, artworkOperations(h)...)
	ops = append(ops, seriesImportOperations(h)...)
	ops = append(ops, seriesSelectionOperations(h)...)
	ops = append(ops, versionsOperations(h)...)
	ops = append(ops, librarySelectionOperations(h)...)
	ops = append(ops, grabOperations(h)...)
	ops = append(ops, acquisitionOperations(h)...)
	ops = append(ops, clientOperations(h)...)
	ops = append(ops, settingsGenericOperations(h)...)
	ops = append(ops, managementOperations(h)...)
	ops = append(ops, activityOperations(h)...)
	ops = append(ops, filesOperations(h)...)
	ops = append(ops, connectionsOperations(h)...)
	ops = append(ops, interopSourceOperations(h)...)
	ops = append(ops, interopManagerOperations(h)...)
	ops = append(ops, interopSyncMembershipOperations(h)...)
	ops = append(ops, interopSyncTagsOperations(h)...)
	ops = append(ops, interopSyncProfilesOperations(h)...)
	ops = append(ops, interopSyncDelayOperations(h)...)
	ops = append(ops, interopSyncRootsOperations(h)...)
	ops = append(ops, interopSyncIndexersOperations(h)...)
	ops = append(ops, interopSyncClientsOperations(h)...)
	ops = append(ops, interopSyncFormatsOperations(h)...)
	ops = append(ops, updateOperations(h)...)
	ops = append(ops, backupOperations(h)...)
	ops = append(ops, backupScheduleOperations(h)...)
	ops = append(ops, backupRecoveryOperations(h)...)
	ops = append(ops, scopedRecoveryOperations(h)...)
	ops = append(ops, recoveryScopeOperations(h)...)
	ops = append(ops, restorePreviewOperations(h)...)
	ops = append(ops, requestOperations(h)...)
	ops = append(ops, householdModuleOperations(h)...)
	ops = append(ops, symptomOperations(h)...)
	ops = append(ops, recoveryOperations(h)...)
	ops = append(ops, approvalOperations(h)...)
	ops = append(ops, requestPolicyOperations(h)...)
	ops = append(ops, everydayOperations(h)...)
	ops = append(ops, everydayRecoveryOperations(h)...)
	ops = append(ops, everydayMatchingOperations(h)...)
	ops = append(ops, everydayTransferOperations(h)...)
	ops = append(ops, everydayObservedOperations(h)...)
	ops = append(ops, everydayAttentionOperations(h)...)
	ops = append(ops, everydayHomeOperations(h)...)
	ops = append(ops, everydaySearchOperations(h)...)
	ops = append(ops, everydayPreferencesOperations(h)...)
	ops = append(ops, preferencesOperations(h)...)
	ops = append(ops, compatKeyOperations(h)...)
	ops = append(ops, onboardingOperations(h)...)
	ops = append(ops, keyOperations(h)...)
	ops = append(ops, calendarFeedOperations(h)...)
	ops = append(ops, identityOperations(h)...)
	ops = append(ops, forwardOperations(h)...)
	ops = append(ops, animeOperations(h)...)
	ops = append(ops, discoverOperations(h)...)
	ops = append(ops, outcomeOperations(h)...)
	ops = append(ops, healthOperations(h)...)
	ops = append(ops, logOperations(h)...)
	ops = append(ops, diagnosticsOperations(h)...)
	ops = append(ops, taskOperations(h)...)
	return ops
}

// operationErrors merges extra refusal codes into a base map without mutating
// whatever map the base shares with another operation.
func operationErrors(base map[int][]string, extras map[int][]string) map[int][]string {
	out := make(map[int][]string, len(base)+len(extras))
	for status, codes := range base {
		out[status] = append([]string(nil), codes...)
	}
	for status, codes := range extras {
		out[status] = append(out[status], codes...)
	}
	return out
}

// grabOperations registers the interactive search, grab, selected work,
// removal and correction surface.
func grabOperations(h *handlers) []operation {
	unavailable := map[int][]string{http.StatusServiceUnavailable: {"draining", "recovering", "queue_full"}}
	refusals := map[int][]string{
		http.StatusBadRequest:            {"body_invalid", "secret_in_url"},
		http.StatusUnauthorized:          {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:             {"forbidden", "cross_origin_denied"},
		http.StatusNotFound:              {"member_not_found", "source_not_found"},
		http.StatusConflict:              {"release_blocked", "grab_conflict", "source_disabled", "source_unhealthy", "grab_unknown_outcome"},
		http.StatusGone:                  {"release_expired", "artifact_unavailable"},
		http.StatusRequestEntityTooLarge: {"body_too_large"},
		http.StatusUnprocessableEntity:   {"validation_failed", "artifact_invalid"},
		http.StatusTooManyRequests:       {"budget_exhausted"},
		http.StatusBadGateway:            {"artifact_redirect_denied", "client_rejected"},
	}
	for status, codes := range unavailable {
		refusals[status] = codes
	}
	read := map[int][]string{
		http.StatusBadRequest:          {"secret_in_url"},
		http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:           {"forbidden"},
		http.StatusNotFound:            {"member_not_found"},
		http.StatusConflict:            {"grab_conflict"},
		http.StatusGone:                {"release_expired", "artifact_unavailable"},
		http.StatusUnprocessableEntity: {"validation_failed"},
	}
	for status, codes := range unavailable {
		read[status] = codes
	}
	return []operation{
		{
			op:       huma.Operation{OperationID: "searchReleases", Method: http.MethodPost, Path: Prefix + "/releases/search", Summary: "Search one indexer for releases", Tags: []string{"releases"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.searchReleases) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: operationErrors(refusals, map[int][]string{http.StatusUnprocessableEntity: {"capability_unsupported"}}),
		},
		{
			op:       huma.Operation{OperationID: "grabRelease", Method: http.MethodPost, Path: Prefix + "/grabs", Summary: "Grab one release", Tags: []string{"releases"}, DefaultStatus: http.StatusCreated, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.grabRelease) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: refusals,
		},
		{
			op:       huma.Operation{OperationID: "reconcileGrab", Method: http.MethodPost, Path: Prefix + "/grabs/{id}", Summary: "Reconcile one grab", Tags: []string{"releases"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.reconcileGrab) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: operationErrors(read, map[int][]string{
				http.StatusForbidden:          {"cross_origin_denied"},
				http.StatusMisdirectedRequest: {"host_forbidden"},
				http.StatusTooManyRequests:    {"budget_exhausted"},
				http.StatusBadGateway:         {"client_rejected"},
			}),
		},
		{
			op:       huma.Operation{OperationID: "getSelectedWork", Method: http.MethodGet, Path: Prefix + "/selected-work/{id}", Summary: "Read one selected download", Tags: []string{"releases"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.selectedWork) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: read,
		},
		{
			op:       huma.Operation{OperationID: "removeSelected", Method: http.MethodPost, Path: Prefix + "/selected-work/removals", Summary: "Remove one selected member", Tags: []string{"releases"}, DefaultStatus: http.StatusCreated, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.removeSelected) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: operationErrors(refusals, map[int][]string{http.StatusConflict: {"removal_conflict"}}),
		},
		{
			op:       huma.Operation{OperationID: "recordCorrection", Method: http.MethodPost, Path: Prefix + "/corrections", Summary: "Record one accepted correction", Tags: []string{"releases"}, DefaultStatus: http.StatusCreated, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.recordCorrection) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: operationErrors(refusals, map[int][]string{http.StatusConflict: {"correction_conflict"}}),
		},
	}
}

// acquisitionOperations registers the durable acquisition read. The member
// admission and custody writers stay unpublished until they bind an execution
// identity: an execution-less write names its subject in the body.
func acquisitionOperations(h *handlers) []operation {
	read := map[int][]string{
		http.StatusBadRequest:          {"body_invalid", "secret_in_url"},
		http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:           {"forbidden"},
		http.StatusNotFound:            {"acquisition_not_found"},
		http.StatusUnprocessableEntity: {"validation_failed"},
		http.StatusServiceUnavailable:  {"draining", "recovering"},
	}
	return []operation{
		{
			op:       huma.Operation{OperationID: "readAcquisition", Method: http.MethodPost, Path: Prefix + "/acquisitions/read", Summary: "Read the acquisition a client and release own", Tags: []string{"releases"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.acquisitionScope) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: read,
		},
	}
}

func (h *handlers) operationsBase() []operation {
	return []operation{
		{
			op:       huma.Operation{OperationID: "listUsers", Method: http.MethodGet, Path: Prefix + "/users", Summary: "List users", Tags: []string{"users"}, Responses: map[string]*huma.Response{"304": {Description: "Representation unchanged"}}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.listUsers) }, class: ClassPrincipal, right: auth.RightUsersRead,
			errors: map[int][]string{400: {"cursor_invalid", "secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden"}, 409: {"cursor_stale"}, 422: {"validation_failed"}},
		},
		{
			op:       huma.Operation{OperationID: "createUser", Method: http.MethodPost, Path: Prefix + "/users", Summary: "Create user", Tags: []string{"users"}, DefaultStatus: 201, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.createUser) }, class: ClassPrincipal, right: auth.RightAccountsManage,
			errors: map[int][]string{400: {"body_invalid", "secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden"}, 409: {"account_create_conflict"}, 413: {"body_too_large"}, 422: {"validation_failed"}, 503: {"draining", "recovering"}},
		},
		{
			op:       huma.Operation{OperationID: "updateUser", Method: http.MethodPatch, Path: Prefix + "/users/{id}", Summary: "Edit user", Tags: []string{"users"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.patchUser) }, class: ClassPrincipal, right: auth.RightAccountsManage,
			errors: map[int][]string{400: {"body_invalid", "secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden", "cross_origin_denied"}, 404: {"user_not_found"}, 409: {"revision_conflict", "last_admin"}, 413: {"body_too_large"}, 422: {"validation_failed", "patch_empty"}, 503: {"draining", "recovering"}},
		},
		{
			op:       huma.Operation{OperationID: "login", Method: http.MethodPost, Path: Prefix + "/session", Summary: "Sign in", Tags: []string{"session"}, DefaultStatus: 201, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.login) }, class: ClassLogin,
			errors: map[int][]string{400: {"body_invalid", "secret_in_url"}, 401: {"credentials_invalid"}, 403: {"cross_origin_denied"}, 413: {"body_too_large"}, 421: {"host_not_allowed"}, 422: {"validation_failed"}, 429: {"login_throttled", "hash_busy"}, 503: {"starting", "recovering", "draining"}},
		},
		{
			op:       huma.Operation{OperationID: "getSession", Method: http.MethodGet, Path: Prefix + "/session", Summary: "Read current session", Tags: []string{"session"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.session) }, class: ClassPrincipal,
			errors: map[int][]string{400: {"secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}},
		},
		{
			op:       huma.Operation{OperationID: "logout", Method: http.MethodDelete, Path: Prefix + "/session", Summary: "Sign out", Tags: []string{"session"}, DefaultStatus: 204},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.logout) }, class: ClassPrincipal,
			errors: map[int][]string{400: {"secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"cross_origin_denied", "cookie_required"}, 503: {"recovering", "draining"}},
		},
		{
			op: huma.Operation{
				OperationID:   "createFirstAdmin",
				Method:        http.MethodPost,
				Path:          Prefix + "/setup",
				Summary:       "Create the first admin with the setup token",
				Tags:          []string{"setup"},
				DefaultStatus: http.StatusCreated,
				MaxBodyBytes:  nativeJSONBodyBytes,
			},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.setup) },
			class:    ClassSetup,
			right:    auth.RightSetupCreate,
			errors: map[int][]string{
				http.StatusBadRequest:            {"body_invalid", "secret_in_url"},
				http.StatusUnauthorized:          {"setup_credential_invalid"},
				http.StatusForbidden:             {"cross_origin_denied"},
				http.StatusConflict:              {"setup_completed"},
				http.StatusRequestEntityTooLarge: {"body_too_large"},
				http.StatusMisdirectedRequest:    {"host_not_allowed"},
				http.StatusUnprocessableEntity:   {"validation_failed"},
				http.StatusTooManyRequests:       {"setup_throttled", "hash_busy"},
				http.StatusServiceUnavailable:    {"recovering", "draining"},
			},
		},
		{
			op:       huma.Operation{OperationID: "streamEvents", Method: http.MethodGet, Path: Prefix + "/events", Summary: "Stream committed events", Tags: []string{"events"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.streamEvents) }, class: ClassPrincipal, right: auth.RightStatusRead, stream: true,
			errors: map[int][]string{
				http.StatusUnauthorized:       {"unauthenticated", "credential_invalid"},
				http.StatusForbidden:          {"forbidden"},
				http.StatusTooManyRequests:    {"stream_cap"},
				http.StatusServiceUnavailable: {"draining"},
			},
		},
		{
			op:       huma.Operation{OperationID: "listJobs", Method: http.MethodGet, Path: Prefix + "/system/jobs", Summary: "List jobs", Tags: []string{"system"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.listJobs) }, class: ClassPrincipal, right: auth.RightStatusRead,
			errors: map[int][]string{
				http.StatusBadRequest:          {"cursor_invalid", "secret_in_url"},
				http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
				http.StatusForbidden:           {"forbidden"},
				http.StatusConflict:            {"cursor_stale"},
				http.StatusUnprocessableEntity: {"validation_failed"},
			},
		},
		{
			op: huma.Operation{
				OperationID: "getSystemStatus",
				Method:      http.MethodGet,
				Path:        Prefix + "/system/status",
				Summary:     "Lifecycle state, versions and startup timings",
				Tags:        []string{"system"},
			},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.status) },
			class:    ClassPrincipal,
			right:    auth.RightStatusRead,
			errors: map[int][]string{
				http.StatusBadRequest:   {"secret_in_url"},
				http.StatusUnauthorized: {"unauthenticated", "credential_invalid"},
				http.StatusForbidden:    {"forbidden"},
			},
		},
	}
}

// Problem is every error response (application/problem+json). It never
// carries an input value: validation entries name a location, a code and a
// message only.
type Problem struct {
	Status          int            `json:"status" minimum:"100" maximum:"599"`
	Title           string         `json:"title" maxLength:"200"`
	Code            string         `json:"code" pattern:"^[a-z_]{1,64}$"`
	Detail          string         `json:"detail,omitempty" maxLength:"500"`
	Params          ProblemParams  `json:"params,omitempty"`
	Errors          []ProblemError `json:"errors,omitempty" maxItems:"32" nullable:"false"`
	CurrentRevision int64          `json:"currentRevision,omitempty" minimum:"1"`
	// CurrentResourceRevision is the additive decimal-string revision of a
	// new resource conflict. It is set only after current resource
	// authorization; legacy numeric currentRevision stays for old shapes.
	CurrentResourceRevision string `json:"currentResourceRevision,omitempty" pattern:"^[1-9][0-9]{0,18}$"`
}

// ProblemError is one validation failure.
type ProblemError struct {
	Location string `json:"location" maxLength:"128"`
	Code     string `json:"code" pattern:"^[a-z_]{1,64}$"`
	Message  string `json:"message" maxLength:"200"`
}

// ProblemParams are at most 8 non-secret parameters of a reason code, each a
// string of at most 200 characters or an integer.
type ProblemParams map[string]any

// Schema documents ProblemParams.
func (ProblemParams) Schema(huma.Registry) *huma.Schema {
	maxProps, maxLen := 8, 200
	return &huma.Schema{
		Type:          huma.TypeObject,
		MaxProperties: &maxProps,
		AdditionalProperties: &huma.Schema{OneOf: []*huma.Schema{
			{Type: huma.TypeString, MaxLength: &maxLen},
			{Type: huma.TypeInteger, Format: "int64"},
		}},
	}
}

func (p *Problem) Error() string             { return p.Code }
func (p *Problem) GetStatus() int            { return p.Status }
func (p *Problem) ContentType(string) string { return "application/problem+json" }

// NewProblem is the problem for status with code.
func NewProblem(status int, code string) *Problem {
	return &Problem{Status: status, Title: http.StatusText(status), Code: code}
}

// WithRetryAfter returns p carrying a Retry-After header of seconds.
func WithRetryAfter(p *Problem, seconds int) error {
	return huma.ErrorWithHeaders(p, http.Header{"Retry-After": {strconv.Itoa(seconds)}})
}

// WriteProblem writes p outside Huma (the route guard), with any extra headers.
func WriteProblem(w http.ResponseWriter, p *Problem, header http.Header) {
	for k, v := range header {
		w.Header()[k] = v
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(p.Status)
	_ = json.NewEncoder(w).Encode(p)
}

func init() {
	// Every error Huma itself raises (body parsing, validation, limits) becomes
	// a Problem with a stable code and never echoes the offending value (F25).
	huma.NewError = newError
}

func newError(status int, _ string, errs ...error) huma.StatusError {
	p := NewProblem(status, defaultCode(status))
	if status != http.StatusUnprocessableEntity {
		return p
	}
	for _, err := range errs {
		if len(p.Errors) == 32 {
			break
		}
		e := ProblemError{Location: "body", Code: "invalid", Message: "invalid value"}
		var d huma.ErrorDetailer
		if errors.As(err, &d) {
			detail := d.ErrorDetail()
			switch detail.Location {
			case "body.username", "body.password":
				e.Location = detail.Location
			}
		}
		p.Errors = append(p.Errors, e)
	}
	return p
}

// defaultCode is the code of a status that has no more specific reason.
func defaultCode(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "body_invalid"
	case http.StatusRequestEntityTooLarge:
		return "body_too_large"
	case http.StatusUnprocessableEntity:
		return "validation_failed"
	case http.StatusInternalServerError:
		return "internal_error"
	}
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z':
			return r
		case r >= 'A' && r <= 'Z':
			return r + 'a' - 'A'
		}
		return '_'
	}, http.StatusText(status))
}
