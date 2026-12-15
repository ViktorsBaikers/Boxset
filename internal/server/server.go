// Package server is Boxset's HTTP surface. It answers the public liveness
// route from the moment its listener starts, in every lifecycle state, the
// public web shell under the runtime base and, once the store is attached,
// the native API behind the route guard.
package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/bounded"
	"github.com/ViktorsBaikers/Boxset/internal/client"
	"github.com/ViktorsBaikers/Boxset/internal/compat"
	"github.com/ViktorsBaikers/Boxset/internal/connections"
	"github.com/ViktorsBaikers/Boxset/internal/decision"
	"github.com/ViktorsBaikers/Boxset/internal/delivery"
	"github.com/ViktorsBaikers/Boxset/internal/discover"
	"github.com/ViktorsBaikers/Boxset/internal/events"
	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
	"github.com/ViktorsBaikers/Boxset/internal/files"
	"github.com/ViktorsBaikers/Boxset/internal/grab"
	"github.com/ViktorsBaikers/Boxset/internal/identify"
	"github.com/ViktorsBaikers/Boxset/internal/indexer"
	"github.com/ViktorsBaikers/Boxset/internal/interop"
	"github.com/ViktorsBaikers/Boxset/internal/jobs"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/logs"
	"github.com/ViktorsBaikers/Boxset/internal/media"
	"github.com/ViktorsBaikers/Boxset/internal/metadata"
	"github.com/ViktorsBaikers/Boxset/internal/naming"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/parse"
	"github.com/ViktorsBaikers/Boxset/internal/profile"
	"github.com/ViktorsBaikers/Boxset/internal/queue"
	"github.com/ViktorsBaikers/Boxset/internal/requests"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/settings"
	"github.com/ViktorsBaikers/Boxset/internal/store"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// State is the lifecycle state /ping reports. The values are the only text the
// public route ever carries besides its fixed body.
type State string

const (
	Starting   State = "starting"
	Recovering State = "recovering"
	Ready      State = "ready"
	Draining   State = "draining"
)

// Backend is what the API needs once the store is open: the setup flow, the
// facts the status route reports and the hosts the Host guard admits.
type Backend struct {
	Setup          *auth.Setup
	Sessions       *auth.Sessions
	Keys           *auth.Keys
	TrustedProxies []netip.Prefix
	LocalBypass    []netip.Prefix
	// Log receives one structured line per setup decision; it must be a
	// redacting logger (redact.NewHandler).
	Log *slog.Logger
	// LogRing is the retained-log handler the live tail reads and publishes
	// from. Nil until the composition attaches the ring its logger retains
	// in: the read then refuses recovering, never an empty page.
	LogRing *logs.RingHandler
	// AllowedHosts (BOXSET_ALLOWED_HOSTS) are host names, besides IP literals
	// and localhost, that may reach setup while it is open.
	AllowedHosts  []string
	Version       string
	SchemaVersion int64
	RestoreEpoch  int64
	MigrationMs   int64
	SetupMs       int64
	// Recovering names why the installation is not ready: key_missing,
	// key_mismatch or restore_in_progress. Empty in every other state.
	Recovering string
	// Jobs is the installation's one runtime, which the jobs read model reads
	// from. Nil until the effects composition attaches it.
	Jobs *jobs.Runtime
	// DB is the one store the composition owns: the users event's revision is
	// read from it after an edit commits.
	DB *store.DB
	// DataDir is the resolved data directory, so the backup catalogue reads
	// the backups directory of this installation and no other.
	DataDir string
	// Hub is the installation's one event hub. Nil until the effects composition
	// attaches it.
	Hub *events.Hub
	// Library is the canonical title/slot owner the movie operations call.
	Library *library.Library
	// Requests is the private-request owner. Nil builds it from DB on Attach.
	Requests *requests.Service
	// Metadata is the installation's one provider client.
	Metadata *metadata.Client
	// Posters is the one bounded same-origin poster cache the image route
	// serves. Nil builds it from Metadata and DB on Attach.
	Posters *media.PosterCache
	// Artwork is the private publication owner the descriptor and image routes
	// serve.
	Artwork *media.Publisher
	// Indexer is the installation's configured source owner.
	Indexer *indexer.Source
	// Files is the read-only media catalogue owner. Nil builds it from DB on Attach.
	Files *files.Service
	// Refresh is the rolling artwork refresh owner. Nil builds it from
	// Artwork on Attach.
	Refresh *media.RefreshService
	// Inspector is the bound complete-evidence producer consumer. Nil
	// means no producer is wired: inspections report unsupported.
	Inspector *files.Inspector
	// Grab is the selected-work owner; GrabDrivers builds one configured
	// download client participant.
	Grab        *grab.Service
	GrabDrivers grab.DriverSource
	// Clients is the canonical download-client configuration participant and
	// Secrets reads the installation key a fresh acceptance seals under.
	Clients *client.ConfigService
	Secrets *secret.Store
	// Queue is the tracked queue and activity reader.
	Queue *queue.Machine
	// Roots is the configured media-root table and Placer the physical
	// placement protocol over it.
	Roots  *fileplace.Registry
	Placer *fileplace.Placer
	// Decision is the release decision engine the automatic search runs after
	// its sources answer. Nil skips the pass; the search truth is unaffected.
	Decision *decision.Engine
	// Connections is the destination registry the connections operations
	// call. Nil builds it from DB and Secrets on Attach.
	// ManagerSender is the bound declared-manager corrective writer. Nil
	// means no writer is bound: manager correction stops truthfully.
	ManagerSender interop.CorrectionSender
	// MembershipSender is the bound remote membership writer. Nil means
	// no sender is bound: membership push stops truthfully, sending 0.
	MembershipSender interop.MembershipRemoteSender
	Connections      *connections.Service
	Interop          *interop.Service
	// Outbound is the shared outbound client the update checker spends.
	// Nil means honest unavailable, never a direct fetch.
	Outbound *outbound.Client
	// UpdateFetch replaces the provider exchange (tests only); nil builds
	// the shared-outbound fetcher from the URLs below.
	UpdateFetch func(ctx context.Context, channel string) (version, sourceRevision string, err error)
	// Identity is the federated identity owner (providers, bindings and
	// the OIDC relying party). Nil builds it from DB, Secrets and Outbound
	// on Attach.
	Identity *auth.IdentityStore
	// StableUpdateURL and EdgeUpdateURL override the qualified metadata
	// sources. Empty edge means no qualified producer: unavailable.
	StableUpdateURL string
	EdgeUpdateURL   string
	// DiscoverCatalogue is the shared catalogue the Discover modes
	// project. Nil means no catalogue producer is attached: Discover
	// refuses as unavailable, never an invented empty page.
	DiscoverCatalogue discover.Catalogue
	// Metrics is the installation's bounded operational registry, fed by
	// the effects composition's publish and hub seams. Nil means the
	// scrape answers unavailable, never an empty 200.
	Metrics *metricRegistry
}

// Server is one http.Server with the recorded runtime bounds and a lifecycle state.
type Server struct {
	http          *http.Server
	state         atomic.Value // State
	backend       atomic.Pointer[Backend]
	started       time.Time
	readyAt       atomic.Int64 // unix nanoseconds of the first Ready, 0 before
	throttle      *throttle
	loginThrottle *throttle
	base          string
	current       atomic.Pointer[auth.BypassConfig]
	cop           *http.CrossOriginProtection
	admission     *admission
	compat        *compat.Service
	routeDeadline time.Duration
	// retainedLog, retainedCache and retainedReplay are the benchfill fixture's
	// own full-cap collections, kept here so they stay reachable for the process
	// lifetime; every other build leaves them nil. No status or metrics reader may
	// touch them while they are held: reading a bounded collection drops what has
	// aged out, so the replay ring would report 0 B at a sample taken after its
	// five-minute age while its whole cap is still retained.
	retainedLog     *bounded.Ring
	retainedCache   *bounded.Cache
	retainedReplay  *bounded.Ring
	householdModule atomic.Pointer[requests.Lifecycle]
	// settingsMu guards settingsSvc, the one backend-schema settings service
	// bound to settingsBackend (its refused-decision ledger is process state).
	settingsMu      sync.Mutex
	settingsSvc     *settings.Service
	settingsBackend *Backend
	// profiles is the one bounded runtime-profile collector for this
	// process; it is never replaced, so a restarted Server collects afresh.
	profiles *profileCollector
}

// benchSlowHooks is the slow control's seam: the benchslow build defines the
// three recorded delays on *Server, and every other build declares no method at
// all, so each hook site's assertion fails and the site does nothing.
type benchSlowHooks interface {
	benchStartDelay()
	benchKeyDelay()
	benchListDelay()
}

// benchFillHooks is the fill fixture's seam: the benchfill build fills three
// collections of its own to their recorded caps and hands them back, and every
// other build declares no method at all, so the hook site keeps nothing. The
// return is typed, so a fill that hands back the wrong collections, or none,
// cannot compile.
type benchFillHooks interface {
	benchFill() (*bounded.Ring, *bounded.Cache, *bounded.Ring)
}

// New returns a server in the Starting state that serves the embedded web build under
// base (BOXSET_URL_BASE: "" or an absolute path such as "/media"). An invalid base
// (ErrBaseInvalid) or an unusable embedded build (ErrShellMissing, ErrShellInconsistent) is an
// error: there is no headless or fallback mode. Every API route is registered here and
// answers 401 until Attach supplies the store-backed services and the state is Ready.
func New(base string) (*Server, error) {
	dist, err := fs.Sub(embedded, "dist")
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrShellMissing, err)
	}
	return newServer(dist, base)
}

func newServer(dist fs.FS, base string) (*Server, error) {
	sh, err := loadShell(dist, base, hostEnv())
	if err != nil {
		return nil, err
	}
	compatSvc, err := compat.NewService()
	if err != nil {
		return nil, err
	}
	s := &Server{started: time.Now(), throttle: newThrottle(), loginThrottle: newThrottle(), base: sh.base, cop: http.NewCrossOriginProtection(), admission: newAdmission(), compat: compatSvc, routeDeadline: routeDeadline, profiles: newProfileCollector()}
	s.state.Store(Starting)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ping", s.ping)
	routes := map[string]api.Route{"GET /ping": {Pattern: "GET /ping", Class: api.ClassPublicDoc}}
	for _, p := range sh.register(mux) {
		routes[p] = api.Route{Pattern: p, Class: api.ClassPublicDoc}
	}
	for _, r := range s.registerCompat(mux) {
		routes[r.Pattern] = r
	}
	_, apiRoutes := api.New(mux, s)
	mux.HandleFunc("GET /img/{id}", s.poster)
	apiRoutes = append(apiRoutes, api.Route{Pattern: "GET /img/{id}", Class: api.ClassPrincipal, Right: auth.RightLibraryRead})
	mux.HandleFunc("GET /api/v1/artwork/{titleId}/{kind}/{name}", s.artworkImage)
	apiRoutes = append(apiRoutes, api.Route{Pattern: "GET /api/v1/artwork/{titleId}/{kind}/{name}", Class: api.ClassPrincipal, Right: auth.RightLibraryRead})
	mux.HandleFunc("GET /metrics", s.metrics)
	apiRoutes = append(apiRoutes, api.Route{Pattern: "GET /metrics", Class: api.ClassPrincipal, Right: auth.RightStatusRead})
	for _, name := range profileRouteNames {
		pattern := "GET /api/v1/system/profiles/" + name
		mux.HandleFunc(pattern, s.runtimeProfile)
		apiRoutes = append(apiRoutes, api.Route{Pattern: pattern, Class: api.ClassPrincipal, Right: auth.RightAccountsManage})
	}
	for _, r := range apiRoutes {
		routes[r.Pattern] = r
	}
	s.http = &http.Server{
		Handler:           withSecurityHeaders(stripBase(sh.base, s.metricsMiddleware(compress(s.guard(mux, routes))))),
		ReadHeaderTimeout: 10 * time.Second,
		// ReadTimeout bounds the whole request head and body on every path, so a client
		// that sends a Content-Length and never sends the body ends inside the route
		// deadline instead of holding its reader slot. There is no WriteTimeout: an SSE
		// stream is legitimately long-lived, and the guard arms its own write deadline
		// per route (ADR 0008 I03).
		ReadTimeout:    routeDeadline,
		IdleTimeout:    120 * time.Second,
		MaxHeaderBytes: 64 << 10,
	}
	// The fill fixture hands back the collections it filled to their caps, so the
	// fields hold them for the process lifetime. Only the tagged build has
	// anything to hand back, and its own check runs inside the fill.
	if f, ok := any(s).(benchFillHooks); ok {
		s.retainedLog, s.retainedCache, s.retainedReplay = f.benchFill()
	}
	return s, nil
}

// Attach supplies the store-backed services after store.Open. Until it is
// called no credential is read and every gated route answers 401.
func (s *Server) Attach(b Backend) {
	b.TrustedProxies = slices.Clone(b.TrustedProxies)
	b.LocalBypass = slices.Clone(b.LocalBypass)
	b.AllowedHosts = slices.Clone(b.AllowedHosts)
	if b.Sessions == nil && b.Setup != nil {
		b.Sessions = b.Setup.Sessions()
	}
	if b.Sessions != nil {
		b.Keys = b.Sessions.Keys()
	}
	if b.Posters == nil && b.Metadata != nil && b.DB != nil {
		b.Posters = media.NewPosterCache(posterSource{metadata: b.Metadata}, posterRights{metadata: b.Metadata}, 64<<20, media.MaxPosterBytes)
	}
	if b.Files == nil && b.DB != nil {
		b.Files = files.New(b.DB, files.Config{})
	}
	if b.Identity == nil && b.DB != nil {
		b.Identity = auth.NewIdentityStore(b.DB, b.Secrets)
		if b.Outbound != nil {
			b.Identity.RP = auth.NewOIDC(oidcHTTPClient(b.Outbound))
		}
	}
	if b.Requests == nil && b.DB != nil {
		b.Requests = requests.New(b.DB, s)
	}
	if b.Refresh == nil && b.Artwork != nil {
		b.Refresh = media.NewRefreshService(b.Artwork)
	}
	if b.DB != nil {
		lc := requests.NewDurableLifecycle(b.DB)
		if err := lc.Install(context.Background()); err != nil {
			if b.Log != nil {
				b.Log.Warn("household module not installed", "reason", "household_module_install_failed")
			}
		} else {
			s.householdModule.Store(lc)
		}
	}
	input := auth.BypassConfig{
		Enabled:        len(b.LocalBypass) > 0,
		LocalBypass:    b.LocalBypass,
		TrustedProxies: b.TrustedProxies,
		AllowedHosts:   b.AllowedHosts,
		URLBase:        s.base,
	}
	if b.DB == nil {
		// A test composition without a store still has a coherent published
		// snapshot; a production Attach always reconciles the real singleton.
		input.Revision = 1
		input.ValidatedConfigDigest = strings.Repeat("0", 64)
		s.current.Store(&input)
	} else {
		var published auth.BypassConfig
		if err := b.DB.Write(context.Background(), func(tx *sql.Tx) error {
			cfg, err := auth.ReconcileCurrentConfiguration(context.Background(), tx, input)
			published = cfg
			return err
		}); err != nil {
			// A configuration this installation cannot reconcile publishes nothing:
			// every gated route refuses rather than serving the previous snapshot.
			s.current.Store(nil)
			if b.Log != nil {
				b.Log.Warn("current authority not published", "reason", "config_reconcile_failed")
			}
		} else {
			s.current.Store(&published)
		}
	}
	b.Connections = defaultConnections(b, s.connectionsAuthorize())
	b.Interop = defaultInterop(b, s.connectionsAuthorize())
	// The live tail publishes its safe entries through the one hub, so it
	// shares that hub's stream quota, queue bounds and per-frame current
	// revalidation. A backend without a hub keeps retention and snapshot
	// reads, and simply has no live tail to publish to.
	if b.LogRing != nil && b.Hub != nil {
		hub := b.Hub
		b.LogRing.SetOnRecord(func(e logs.Entry) {
			hub.Publish(events.Event{Name: events.NameLog, Payload: apiLogEntry(e)})
		})
	}
	s.backend.Store(&b)
}

// CurrentBypass is the one current configuration snapshot the guard and the
// current-authority rechecks read. Its bool names a published snapshot, not a
// bypass grant.
func (s *Server) CurrentBypass() (auth.BypassConfig, bool) {
	cfg := s.current.Load()
	if cfg == nil {
		return auth.BypassConfig{}, false
	}
	return *cfg, true
}

// RecheckSlotAutomation is the concrete current-authority delegate for one
// persisted Follow owner. It runs the domain validator in the caller's
// transaction; a server without an attached Library refuses dependency_unavailable.
func (s *Server) RecheckSlotAutomation(ctx context.Context, tx *sql.Tx, ref auth.AutomationSlotRef, binding auth.ExecutionBinding, now time.Time) error {
	b := s.backend.Load()
	if b == nil || b.Library == nil {
		return fmt.Errorf("dependency_unavailable: %w", auth.ErrAutomationUnavailable)
	}
	return b.Library.RecheckFollowAuthority(ctx, tx, ref, binding, now)
}

// SetState records the lifecycle state the next /ping reports.
func (s *Server) SetState(st State) {
	if st == Ready {
		s.readyAt.CompareAndSwap(0, time.Now().UnixNano())
	}
	s.state.Store(st)
}

func (s *Server) currentState() State { return s.state.Load().(State) }

func (s *Server) ListUsers(ctx context.Context, query auth.UserQuery, visit func(auth.UserCollection) error) error {
	b := s.backend.Load()
	if b == nil || b.Sessions == nil {
		return errors.New("server: not attached")
	}
	// The slow control's list delay sits on this one list response path.
	if h, ok := any(s).(benchSlowHooks); ok {
		h.benchListDelay()
	}
	return b.Sessions.ListUsers(ctx, query, func(collection auth.UserCollection) error {
		collection.SchemaVersion = b.SchemaVersion
		return visit(collection)
	})
}

// Events is the installation's one hub behind GET /api/v1/events.
func (s *Server) Events() *events.Hub {
	b := s.backend.Load()
	if b == nil {
		return nil
	}
	return b.Hub
}

// Installation is the installation identity the session response reports: the
// same ready-time read the cookie name and the stream's hello carry.
func (s *Server) Installation(ctx context.Context) (string, error) {
	b := s.backend.Load()
	if b == nil || b.Sessions == nil {
		return "", errors.New("server: not attached")
	}
	return b.Sessions.Installation(ctx)
}

// ListJobs is the jobs read model behind GET /api/v1/system/jobs: the
// household provenance predicate runs in the scoped read before filter,
// page and cursor, so foreign private work never shapes a member's page
// and private reason parameters never leave for own or admin rows. The
// actor the guard attached decides linkage; no actor degrades to generic.
func (s *Server) ListJobs(ctx context.Context, q jobs.Query) (jobs.Page, error) {
	b := s.backend.Load()
	if b == nil || b.Jobs == nil {
		return jobs.Page{}, errors.New("server: not attached")
	}
	svc := b.Requests
	if svc == nil && b.DB != nil {
		svc = requests.New(b.DB, s)
	}
	if svc == nil {
		return jobs.Page{}, errors.New("server: not attached")
	}
	actor, _ := auth.ActorFrom(ctx)
	return svc.ListVisibleJobs(ctx, actor, q)
}

// UpdateUser runs one authorized user edit and records its audit event: the
// credential kind, action, result and reason only, never the verifier, a name,
// the request or the target's payload.
func (s *Server) UpdateUser(ctx context.Context, actor auth.Actor, id int64, patch auth.UserPatch) (auth.User, error) {
	b := s.backend.Load()
	if b == nil || b.Sessions == nil {
		return auth.User{}, errors.New("server: not attached")
	}
	u, err := b.Sessions.UpdateUser(ctx, actor, id, patch, s)
	if err == nil && b.Hub != nil {
		// The edit committed, so its users frame carries the revision the trigger
		// wrote: a reader invalidates against it instead of refetching blind. The
		// affected principal's idle streams close before another frame.
		if revision, err := b.collectionRevision(ctx); err == nil {
			b.Hub.Publish(events.Event{Name: events.NameUsers, Payload: api.EventUsers{CollectionRevision: revision}})
		} else if b.Log != nil {
			b.Log.Warn("users frame dropped", "reason", "collection_revision_unavailable")
		}
		b.Hub.PrincipalChanged(u.ID)
	}
	if b.Log != nil {
		result, reason := "edited", "none"
		var conflict *auth.RevisionConflict
		switch {
		case err == nil:
		case errors.Is(err, auth.ErrForbidden):
			result, reason = "refused", "forbidden"
		case errors.Is(err, auth.ErrSessionInvalid):
			result, reason = "refused", "credential_invalid"
		case errors.As(err, &conflict):
			result, reason = "refused", "revision_conflict"
		case errors.Is(err, auth.ErrLastAdmin):
			result, reason = "refused", "last_admin"
		case errors.Is(err, auth.ErrUserNotFound):
			result, reason = "refused", "user_not_found"
		default:
			result, reason = "refused", "internal_error"
		}
		b.Log.Info("user edit", "credential", actor.Credential(), "action", "user.update", "result", result, "reason", reason)
	}
	return u, err
}

// collectionRevision reads the users collection revision the edit's trigger
// wrote, in its own snapshot and without deciding anything.
func (b *Backend) collectionRevision(ctx context.Context) (int64, error) {
	var revision int64
	err := b.DB.Read(ctx, func(tx *sql.Tx) error {
		var err error
		revision, err = storedb.New(tx).UsersCollectionRevision(ctx)
		return err
	})
	return revision, err
}

// CreateAccount is the create-user operation's service delegate.
func (s *Server) CreateAccount(ctx context.Context, actor auth.Actor, in auth.AccountCreate) (auth.AccountCreateResult, error) {
	b := s.backend.Load()
	if b == nil || b.Sessions == nil {
		return auth.AccountCreateResult{}, errors.New("server: not attached")
	}
	res, err := b.Sessions.CreateAccount(ctx, actor, in, s)
	if err == nil && b.Hub != nil {
		if revision, err := b.collectionRevision(ctx); err == nil {
			b.Hub.Publish(events.Event{Name: events.NameUsers, Payload: api.EventUsers{CollectionRevision: revision}})
		}
	}
	return res, err
}

// ListKeyMetadata is the key-metadata list delegate. The auth layer
// rechecks keys:manage inside the read snapshot; metadata carries no
// token or verifier material.
func (s *Server) ListKeyMetadata(ctx context.Context, actor auth.Actor, q auth.KeyQuery) ([]auth.KeyMetadata, error) {
	b := s.backend.Load()
	if b == nil || b.Keys == nil {
		return nil, errors.New("server: not attached")
	}
	return b.Keys.ListMetadata(ctx, actor, s, q)
}

// UpdateKeyMetadata is the key-metadata patch delegate. A committed
// scope change fences the owner's streams so a live frame cannot keep
// painting the old effective rights.
func (s *Server) UpdateKeyMetadata(ctx context.Context, actor auth.Actor, id int64, patch auth.KeyPatch) (auth.KeyMetadata, error) {
	b := s.backend.Load()
	if b == nil || b.Keys == nil {
		return auth.KeyMetadata{}, errors.New("server: not attached")
	}
	m, err := b.Keys.UpdateMetadata(ctx, actor, id, patch, s)
	if err == nil && b.Hub != nil {
		b.Hub.PrincipalChanged(m.UserID)
	}
	if b.Log != nil {
		result, reason := "edited", "none"
		if err != nil {
			result, reason = "refused", keyAuditReason(err)
		}
		b.Log.Info("key edit", "credential", actor.Credential(), "action", "key.update", "result", result, "reason", reason)
	}
	return m, err
}

// RevokeKeyAuthorized is the key-revoke delegate. The verifier leaves
// runtime memory inside the auth layer after commit; the owner's
// streams close here so a held frame cannot outlive the revocation.
func (s *Server) RevokeKeyAuthorized(ctx context.Context, actor auth.Actor, id int64, in auth.KeyRevoke) (auth.KeyMetadata, error) {
	b := s.backend.Load()
	if b == nil || b.Keys == nil {
		return auth.KeyMetadata{}, errors.New("server: not attached")
	}
	m, err := b.Keys.RevokeAuthorized(ctx, actor, id, in, s)
	if err == nil && b.Hub != nil {
		b.Hub.PrincipalChanged(m.UserID)
	}
	if b.Log != nil {
		result, reason := "revoked", "none"
		if err != nil {
			result, reason = "refused", keyAuditReason(err)
		}
		b.Log.Info("key revoke", "credential", actor.Credential(), "action", "key.revoke", "result", result, "reason", reason)
	}
	return m, err
}

func keyAuditReason(err error) string {
	var conflict *auth.RevisionConflict
	switch {
	case err == nil:
		return "none"
	case errors.As(err, &conflict):
		return "revision_conflict"
	case errors.Is(err, auth.ErrKeyNotFound):
		return "key_not_found"
	case errors.Is(err, auth.ErrForbidden):
		return "forbidden"
	case errors.Is(err, auth.ErrSessionInvalid):
		return "credential_invalid"
	case errors.Is(err, auth.ErrKeyInput):
		return "validation_failed"
	default:
		return "internal_error"
	}
}
func (s *Server) requests() (*requests.Service, error) {
	b := s.backend.Load()
	if b == nil || b.Requests == nil {
		return nil, errors.New("server: not attached")
	}
	return b.Requests, nil
}

// CreateRequest is the create-request operation's service delegate.
func (s *Server) CreateRequest(ctx context.Context, actor auth.Actor, in requests.CreateInput) (requests.Detail, error) {
	svc, err := s.requests()
	if err != nil {
		return requests.Detail{}, err
	}
	return svc.Create(ctx, actor, in)
}

// JoinRequest is the join-request operation's service delegate.
func (s *Server) JoinRequest(ctx context.Context, actor auth.Actor, in requests.CreateInput) (requests.Detail, error) {
	svc, err := s.requests()
	if err != nil {
		return requests.Detail{}, err
	}
	return svc.Join(ctx, actor, in)
}

// GetRequest is the get-request operation's service delegate.
func (s *Server) GetRequest(ctx context.Context, actor auth.Actor, id int64) (requests.Detail, error) {
	svc, err := s.requests()
	if err != nil {
		return requests.Detail{}, err
	}
	return svc.Get(ctx, actor, id)
}

// ListRequests is the list-requests operation's service delegate.
func (s *Server) ListRequests(ctx context.Context, actor auth.Actor, limit int64) ([]requests.Detail, error) {
	svc, err := s.requests()
	if err != nil {
		return nil, err
	}
	return svc.List(ctx, actor, limit)
}

// CancelRequest is the cancel-request operation's service delegate.
func (s *Server) CancelRequest(ctx context.Context, actor auth.Actor, id int64) (requests.Detail, error) {
	svc, err := s.requests()
	if err != nil {
		return requests.Detail{}, err
	}
	return svc.Cancel(ctx, actor, id)
}

// ReportSymptom is the report-symptom operation's service delegate.
func (s *Server) ReportSymptom(ctx context.Context, actor auth.Actor, in requests.ReportSymptomInput) (requests.Symptom, error) {
	svc, err := s.requests()
	if err != nil {
		return requests.Symptom{}, err
	}
	return svc.ReportSymptom(ctx, actor, in)
}

// GetSymptom is the get-symptom operation's service delegate.
func (s *Server) GetSymptom(ctx context.Context, actor auth.Actor, id int64) (requests.Symptom, error) {
	svc, err := s.requests()
	if err != nil {
		return requests.Symptom{}, err
	}
	return svc.GetSymptom(ctx, actor, id)
}

// ListSymptoms is the list-symptoms operation's service delegate.
func (s *Server) ListSymptoms(ctx context.Context, actor auth.Actor, limit int64) ([]requests.Symptom, error) {
	svc, err := s.requests()
	if err != nil {
		return nil, err
	}
	return svc.ListSymptoms(ctx, actor, limit)
}

// SymptomHistory is the symptom-history operation's service delegate.
func (s *Server) SymptomHistory(ctx context.Context, actor auth.Actor, id int64) ([]requests.SymptomHistoryEntry, error) {
	svc, err := s.requests()
	if err != nil {
		return nil, err
	}
	return svc.SymptomHistory(ctx, actor, id)
}

// IdentifySymptom is the identify-symptom operation's delegate.
func (s *Server) IdentifySymptom(ctx context.Context, actor auth.Actor, in requests.SymptomTransitionInput) (requests.Symptom, error) {
	svc, err := s.requests()
	if err != nil {
		return requests.Symptom{}, err
	}
	return svc.IdentifySymptom(ctx, actor, in)
}

// ResolveSymptom is the resolve-symptom operation's delegate.
func (s *Server) ResolveSymptom(ctx context.Context, actor auth.Actor, in requests.SymptomTransitionInput) (requests.Symptom, error) {
	svc, err := s.requests()
	if err != nil {
		return requests.Symptom{}, err
	}
	return svc.ResolveSymptom(ctx, actor, in)
}

// ReopenSymptom is the reopen-symptom operation's delegate.
func (s *Server) ReopenSymptom(ctx context.Context, actor auth.Actor, in requests.SymptomTransitionInput) (requests.Symptom, error) {
	svc, err := s.requests()
	if err != nil {
		return requests.Symptom{}, err
	}
	return svc.ReopenSymptom(ctx, actor, in)
}

// GetHouseholdRecovery is the household-recovery read delegate.
func (s *Server) GetHouseholdRecovery(ctx context.Context, actor auth.Actor, limit int64) (requests.RecoveryScope, error) {
	svc, err := s.requests()
	if err != nil {
		return requests.RecoveryScope{}, err
	}
	return svc.GetHouseholdRecovery(ctx, actor, limit)
}

// ChooseHouseholdRecovery is the household-recovery choice delegate.
func (s *Server) ChooseHouseholdRecovery(ctx context.Context, actor auth.Actor, in requests.RecoveryChoice) (requests.RecoveryScope, error) {
	svc, err := s.requests()
	if err != nil {
		return requests.RecoveryScope{}, err
	}
	return svc.ChooseHouseholdRecovery(ctx, actor, in)
}

// HouseholdModuleState is the household stop delegate.
func (s *Server) HouseholdModuleState() requests.ModuleState {
	return s.householdLifecycle().State()
}

// StopHousehold stops new ordinary household scheduling. Accepted
// work and System recovery stay reachable.
func (s *Server) StopHousehold() requests.ModuleState {
	return s.householdLifecycle().StopHousehold()
}

// EnableHousehold re-enables household scheduling. It grants
// nothing: later acceptances recheck current authority.
func (s *Server) EnableHousehold() requests.ModuleState {
	return s.householdLifecycle().EnableHousehold()
}

// householdLifecycle is the one installed household participant.
// Attach installs the durable participant when a store is attached;
// this lazy path covers a Server used before Attach completes. With
// no store it stays in-memory, as before persistence existed; with a
// store a failed Install returns the uninstalled durable participant
// (its transitions still persist) rather than an enabled in-memory one.
func (s *Server) householdLifecycle() *requests.Lifecycle {
	if l := s.householdModule.Load(); l != nil {
		return l
	}
	var l *requests.Lifecycle
	if b := s.backend.Load(); b != nil && b.DB != nil {
		l = requests.NewDurableLifecycle(b.DB)
		if err := l.Install(context.Background()); err != nil {
			return l
		}
	} else {
		l = requests.NewLifecycle()
	}
	if s.householdModule.CompareAndSwap(nil, l) {
		return l
	}
	return s.householdModule.Load()
}

// DecideRequest is the manual-decision operation's service delegate.
func (s *Server) DecideRequest(ctx context.Context, actor auth.Actor, in requests.DecideInput) (requests.Detail, error) {
	svc, err := s.requests()
	if err != nil {
		return requests.Detail{}, err
	}
	return svc.DecideRequest(ctx, actor, in)
}

// FulfillmentFor is the fulfillment-view delegate behind the
// request detail overlay.
func (s *Server) FulfillmentFor(ctx context.Context, actor auth.Actor, id int64) (requests.FulfillmentView, error) {
	svc, err := s.requests()
	if err != nil {
		return requests.FulfillmentView{}, err
	}
	return svc.FulfillmentFor(ctx, actor, id)
}

// NotificationOutcome is the notification-outcome delegate behind
// the request detail overlay.
func (s *Server) NotificationOutcome(ctx context.Context, actor auth.Actor, id int64) (string, error) {
	svc, err := s.requests()
	if err != nil {
		return "", err
	}
	return svc.NotificationOutcome(ctx, actor, id)
}

// requestRecipientCurrent is the concrete Server current-recipient
// callback for the delivery owner: it delegates to the requests
// owner's saved-state read in the caller's transaction, so delivery
// never imports requests.
func (s *Server) requestRecipientCurrent(ctx context.Context, tx *sql.Tx, requestID, recipientUserID int64) (bool, error) {
	svc, err := s.requests()
	if err != nil {
		return false, err
	}
	return svc.RecipientCurrent(ctx, tx, requestID, recipientUserID)
}

// DeliverRequestNotification drives one request's logical delivery
// intent through the delivery owner. No M10 physical provider
// sender is bound in-tree yet, so the sender stays nil: every
// handoff remains pending and no ack is faked.
func (s *Server) DeliverRequestNotification(ctx context.Context, requestID int64) ([]delivery.DeliveryResult, error) {
	svc, err := s.requests()
	if err != nil {
		return nil, err
	}
	return svc.DeliverNotification(ctx, requestID, nil, s.requestRecipientCurrent)
}

// RecheckRequestRoot is the concrete current-authority delegate for
// one retained request root. It runs the requests owner's validator
// in the caller's transaction; a server without an attached
// requests service refuses dependency_unavailable.
func (s *Server) RecheckRequestRoot(ctx context.Context, tx *sql.Tx, ref auth.RequestRootRef, binding auth.ExecutionBinding, now time.Time) error {
	svc, err := s.requests()
	if err != nil {
		return fmt.Errorf("dependency_unavailable: %w", auth.ErrRequestRootUnavailable)
	}
	return svc.RecheckRequestAuthority(ctx, tx, ref, binding, now)
}

// OverlayForSlots is the shared-catalogue request-overlay delegate.
func (s *Server) OverlayForSlots(ctx context.Context, actor auth.Actor, slotIDs []int64) (map[int64]requests.Detail, error) {
	svc, err := s.requests()
	if err != nil {
		return nil, err
	}
	return svc.OverlayForSlots(ctx, actor, slotIDs)
}

// GetRequestPolicy is the request-policy read operation's delegate.
func (s *Server) GetRequestPolicy(ctx context.Context, actor auth.Actor) (requests.LimitPolicy, error) {
	svc, err := s.requests()
	if err != nil {
		return requests.LimitPolicy{}, err
	}
	return svc.GetRequestPolicy(ctx, actor)
}

// ConfigurePolicy is the request-policy configure operation's delegate.
func (s *Server) ConfigurePolicy(ctx context.Context, actor auth.Actor, in requests.ConfigurePolicyInput) (requests.LimitPolicy, error) {
	svc, err := s.requests()
	if err != nil {
		return requests.LimitPolicy{}, err
	}
	return svc.ConfigurePolicy(ctx, actor, in)
}

// ping is public: 200 "ok" with the lifecycle enum, never cached, in every state.
func (s *Server) ping(w http.ResponseWriter, _ *http.Request) {
	h := w.Header()
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Boxset-State", string(s.state.Load().(State)))
	_, _ = w.Write([]byte("ok"))
}

// CreateFirstAdmin is the setup operation's service: the guard has verified
// the setup credential, so p holds its verifier.
func (s *Server) CreateFirstAdmin(ctx context.Context, p auth.Principal, username, password string) (auth.User, error) {
	b := s.backend.Load()
	if b == nil {
		return auth.User{}, auth.ErrSetupCredential
	}
	u, err := b.Setup.Create(ctx, p.SetupVerifier, username, password)
	reason := "setup_created"
	switch {
	case errors.Is(err, auth.ErrSetupCompleted):
		reason = "setup_completed"
	case errors.Is(err, auth.ErrSetupCredential):
		reason = "setup_credential_invalid"
	case errors.Is(err, auth.ErrHashBusy):
		reason = "hash_busy"
	case err != nil:
		reason = "setup_failed"
	}
	if b.Log != nil {
		if err == nil {
			b.Log.Info("first admin created", "reason", reason, "user_id", u.ID)
		} else {
			b.Log.Info("first admin not created", "reason", reason)
		}
	}
	return u, err
}

// Status is the status operation's service.
func (s *Server) Status(context.Context) (api.Status, error) {
	b := s.backend.Load()
	if b == nil {
		return api.Status{}, errors.New("server: not attached")
	}
	st := api.Status{
		State:           string(s.currentState()),
		Version:         b.Version,
		SchemaVersion:   b.SchemaVersion,
		RestoreEpoch:    b.RestoreEpoch,
		StartedAt:       s.started.UTC().Truncate(time.Second),
		Timings:         api.Timings{MigrationMs: b.MigrationMs, SetupMs: b.SetupMs},
		GoMemLimitBytes: debug.SetMemoryLimit(-1),
	}
	if st.State == string(Recovering) {
		st.Reason = b.Recovering
	}
	if ns := s.readyAt.Load(); ns != 0 {
		st.ReadyAt = time.Unix(0, ns).UTC().Truncate(time.Second)
	}
	return st, nil
}

// ReadLogs is the retained-log read behind GET /api/v1/system/logs: the
// guard has required status:read, and this projects the attached ring
// through the one safe-record owner. Without a ring it refuses recovering,
// never an empty page presented as success.
func (s *Server) ReadLogs(_ context.Context, f api.LogFilter) (api.LogPage, error) {
	b := s.backend.Load()
	if b == nil || b.LogRing == nil {
		return api.LogPage{}, api.ErrLogNoService
	}
	page := b.LogRing.Read(logs.Filter{MinLevel: f.MinLevel, Query: f.Query, Limit: f.Limit})
	out := api.LogPage{Boot: page.Boot, Watermark: page.Watermark, Gap: page.Gap}
	for _, e := range page.Entries {
		out.Entries = append(out.Entries, apiLogEntry(e))
	}
	return out, nil
}

func apiLogEntry(e logs.Entry) api.LogEntry {
	return api.LogEntry{Seq: e.Seq, Time: e.Time, Level: e.Level, Message: e.Message, Attrs: e.Attrs}
}

// ExportDiagnostics is the complete diagnostics export behind
// GET /api/v1/system/diagnostics: the guard has required status:read for
// this request, and the whole fixed archive is assembled through the one
// safe-record owner before any byte is written. A refusal stays a
// refusal; no partial archive is ever presented as complete.
func (s *Server) ExportDiagnostics(ctx context.Context) ([]byte, error) {
	b := s.backend.Load()
	if b == nil || b.LogRing == nil {
		return nil, api.ErrDiagnosticsNoService
	}
	st, err := s.Status(ctx)
	if err != nil {
		return nil, api.ErrDiagnosticsUnavailable
	}
	statusBody, err := json.Marshal(st)
	if err != nil {
		return nil, api.ErrDiagnosticsUnavailable
	}
	raw, err := b.LogRing.Diagnostics(ctx, b.DataDir, statusBody)
	if err != nil {
		switch {
		case errors.Is(err, logs.ErrDiagnosticsTooLarge):
			return nil, api.ErrDiagnosticsTooLarge
		case errors.Is(err, logs.ErrDiagnosticsIncomplete):
			return nil, api.ErrDiagnosticsIncomplete
		case errors.Is(err, logs.ErrDiagnosticsUnsafe), errors.Is(err, logs.ErrDiagnosticsUnavailable):
			return nil, api.ErrDiagnosticsUnavailable
		default:
			return nil, err
		}
	}
	return raw, nil
}

// Serve accepts connections on l until Shutdown or a listener failure.
func (s *Server) Serve(l net.Listener) error {
	// The slow control's start delay runs before the first Accept, so a client
	// measures it as start latency.
	if h, ok := any(s).(benchSlowHooks); ok {
		h.benchStartDelay()
	}
	return s.http.Serve(l)
}

// Shutdown stops accepting connections and waits for requests in flight, until ctx ends.
func (s *Server) Shutdown(ctx context.Context) error { return s.http.Shutdown(ctx) }

func (s *Server) ListProfiles(ctx context.Context) ([]api.Profile, error) {
	b := s.backend.Load()
	if b == nil || b.DB == nil {
		return nil, api.NewProblem(503, "recovering")
	}
	var out []api.Profile
	err := b.DB.Read(ctx, func(tx *sql.Tx) error {
		profiles, err := profile.List(ctx, tx)
		if err != nil {
			return err
		}
		out = make([]api.Profile, 0, len(profiles))
		for _, p := range profiles {
			out = append(out, apiProfile(p))
		}
		return nil
	})
	return out, err
}

func (s *Server) UpdateProfile(ctx context.Context, name string, patch api.ProfilePatch) (api.Profile, error) {
	b := s.backend.Load()
	if b == nil || b.DB == nil {
		return api.Profile{}, api.NewProblem(503, "recovering")
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return api.Profile{}, api.NewProblem(401, "credential_invalid")
	}
	var out api.Profile
	err := b.DB.Write(ctx, func(tx *sql.Tx) error {
		if _, err := actor.Recheck(ctx, storedb.New(tx), auth.RightLibraryManage, time.Now().UTC(), s); err != nil {
			return err
		}
		updated, err := profile.Update(ctx, tx, name, profile.Patch{
			ExpectedRevision: patch.ExpectedRevision,
			Cutoff:           patch.Cutoff,
			SizeMinMiB:       patch.SizeMinMiB,
			SizeMaxMiB:       patch.SizeMaxMiB,
			Items:            profileItems(patch.Items),
		})
		if err != nil {
			return err
		}
		out = apiProfile(updated)
		return nil
	})
	if err != nil {
		return api.Profile{}, err
	}
	return out, nil
}

func apiProfile(p profile.Profile) api.Profile {
	out := api.Profile{Name: p.Name, Cutoff: p.Cutoff, SizeMinMiB: p.SizeMinMiB, SizeMaxMiB: p.SizeMaxMiB, Revision: p.Revision}
	for _, item := range p.Items {
		out.Items = append(out.Items, api.ProfileQuality{Quality: item.Quality, Allowed: item.Allowed, CustomFormatScore: item.CustomFormatScore})
	}
	return out
}

func profileItems(items []api.ProfileQuality) []profile.Item {
	out := make([]profile.Item, 0, len(items))
	for _, item := range items {
		out = append(out, profile.Item{Quality: item.Quality, Allowed: item.Allowed, CustomFormatScore: item.CustomFormatScore})
	}
	return out
}

// SearchIndexer runs one finite interactive search on a configured source.
func (s *Server) SearchIndexer(ctx context.Context, id int64, query string) (indexer.RSSResult, error) {
	b := s.backend.Load()
	if b == nil || b.Indexer == nil {
		return indexer.RSSResult{}, api.NewProblem(503, "recovering")
	}
	configured, err := b.Indexer.Get(ctx, indexer.SourceID(id))
	if err != nil {
		return indexer.RSSResult{}, err
	}
	var result indexer.RSSResult
	switch configured.Kind {
	case "btn":
		result, err = b.Indexer.BTNQuery(ctx, indexer.SourceID(id), indexer.BTNFilter{Text: query})
	case "filelist":
		result, err = b.Indexer.FileListQuery(ctx, indexer.SourceID(id), indexer.FileListFilter{Text: query})
	case "hdbit":
		result, err = b.Indexer.HDBitsQuery(ctx, indexer.SourceID(id), indexer.HDBitsFilter{Text: query})
	case "ptp":
		result, err = b.Indexer.PTPQuery(ctx, indexer.SourceID(id), indexer.PTPFilter{Text: query})
	case "torrentpotato":
		result, err = b.Indexer.TorrentPotatoQuery(ctx, indexer.SourceID(id), indexer.TorrentPotatoFilter{Text: query})
	default:
		result, err = b.Indexer.Search(ctx, indexer.SourceID(id), query)
	}
	// A spent budget or a full queue is the query's refusal, not this source's
	// unavailable state: the documented answer keeps its status and wait.
	var refused *outbound.Error
	if err != nil && errors.As(err, &refused) {
		switch refused.Reason {
		case outbound.ReasonBudgetExhausted:
			seconds := 1
			if wait, conv := strconv.Atoi(refused.Params["retry_after_s"]); conv == nil && wait >= 1 {
				seconds = wait
			}
			return indexer.RSSResult{}, api.WithRetryAfter(api.NewProblem(http.StatusTooManyRequests, refused.Reason), seconds)
		case outbound.ReasonQueueFull:
			return indexer.RSSResult{}, api.NewProblem(http.StatusServiceUnavailable, refused.Reason)
		}
	}
	// A mode the provider declared unavailable is an explicit refusal, never an
	// empty successful answer.
	if errors.Is(err, indexer.ErrCapabilityUnsupported) {
		return indexer.RSSResult{}, api.NewProblem(http.StatusUnprocessableEntity, "capability_unsupported")
	}
	return result, err
}

// Grab hands one selected release to its client after durable intent.
func (s *Server) Grab(ctx context.Context, actor auth.Actor, req grab.Request) (grab.Receipt, error) {
	b := s.backend.Load()
	if b == nil || b.Grab == nil {
		return grab.Receipt{}, api.NewProblem(503, "recovering")
	}
	return b.Grab.Grab(ctx, actor, req)
}

// Reconcile resolves one unknown grab outcome through the client's own item.
func (s *Server) Reconcile(ctx context.Context, actor auth.Actor, id int64) (grab.Receipt, error) {
	b := s.backend.Load()
	if b == nil || b.Grab == nil {
		return grab.Receipt{}, api.NewProblem(503, "recovering")
	}
	return b.Grab.Reconcile(ctx, actor, id)
}

// SelectedWork reads one selected download and its members.
func (s *Server) SelectedWork(ctx context.Context, id int64) (grab.WorkView, error) {
	b := s.backend.Load()
	if b == nil || b.Grab == nil {
		return grab.WorkView{}, api.NewProblem(503, "recovering")
	}
	return b.Grab.SelectedWork(ctx, id)
}

// Remove removes one selected member under its recorded effect.
func (s *Server) Remove(ctx context.Context, actor auth.Actor, req grab.RemovalRequest) (grab.Receipt, error) {
	b := s.backend.Load()
	if b == nil || b.Grab == nil {
		return grab.Receipt{}, api.NewProblem(503, "recovering")
	}
	return b.Grab.Remove(ctx, actor, req)
}

// RecordCorrection records one accepted correction against its operation.
func (s *Server) RecordCorrection(ctx context.Context, actor auth.Actor, binding grab.CorrectionBinding, members []grab.CorrectionMember) (int64, error) {
	b := s.backend.Load()
	if b == nil || b.Grab == nil {
		return 0, api.NewProblem(503, "recovering")
	}
	return b.Grab.RecordCorrection(ctx, actor, binding, members)
}

// Correction reads one recorded correction.
func (s *Server) Correction(ctx context.Context, namespace string, id int64) (grab.CorrectionView, error) {
	b := s.backend.Load()
	if b == nil || b.Grab == nil {
		return grab.CorrectionView{}, api.NewProblem(503, "recovering")
	}
	return b.Grab.Correction(ctx, namespace, id)
}

// Recoveries reads the bounded affected-recovery ledger: one row per
// charged attempt with its durable next action.
func (s *Server) Recoveries(ctx context.Context, limit int) (queue.RecoveryPage, error) {
	b := s.backend.Load()
	if b == nil || b.Queue == nil {
		return queue.RecoveryPage{}, api.NewProblem(503, "recovering")
	}
	return b.Queue.Recoveries(ctx, limit)
}

// SuggestMapping shapes one claimed remote prefix/path into a relative path.
// It performs no I/O and can never authorize a transfer.
func (s *Server) SuggestMapping(req queue.MappingRequest) queue.MappingDecision {
	return queue.SuggestMapping(req)
}

// VerifyMapping probes both roots through the registry behind Backend.Roots
// and prices the transfer against observed headroom. Without the registry
// it refuses recovering instead of answering an empty success.
func (s *Server) VerifyMapping(ctx context.Context, req queue.MappingRequest) (queue.MappingDecision, error) {
	b := s.backend.Load()
	if b == nil || b.Roots == nil {
		return queue.MappingDecision{}, api.NewProblem(503, "recovering")
	}
	return queue.VerifyMapping(ctx, b.Roots, req)
}

// ReadAcquisitionHandling reads the one acquisition-handling row through
// the queue machine's store. Unconfigured answers revision 0 with no
// choices set; it never invents a default.
func (s *Server) ReadAcquisitionHandling(ctx context.Context) (queue.AcquisitionHandlingSettings, error) {
	b := s.backend.Load()
	if b == nil || b.Queue == nil || b.Queue.DB == nil {
		return queue.AcquisitionHandlingSettings{}, api.NewProblem(503, "recovering")
	}
	var out queue.AcquisitionHandlingSettings
	err := b.Queue.DB.Read(ctx, func(tx *sql.Tx) error {
		settings, _, err := queue.ReadAcquisitionHandling(ctx, tx)
		out = settings
		return err
	})
	return out, err
}

// SaveAcquisitionHandling compare-and-swaps one handling patch through the
// queue machine's store. The queue owner computes the provenance digest;
// this delegate only supplies its clock.
func (s *Server) SaveAcquisitionHandling(ctx context.Context, expectedRevision int64, patch queue.AcquisitionHandlingPatch) (queue.AcquisitionHandlingSettings, error) {
	b := s.backend.Load()
	if b == nil || b.Queue == nil || b.Queue.DB == nil {
		return queue.AcquisitionHandlingSettings{}, api.NewProblem(503, "recovering")
	}
	now := time.Now().UTC()
	if b.Queue.Now != nil {
		now = b.Queue.Now()
	}
	var out queue.AcquisitionHandlingSettings
	err := b.Queue.DB.Write(ctx, func(tx *sql.Tx) error {
		settings, err := queue.SaveAcquisitionHandling(ctx, tx, expectedRevision, patch, now.Unix())
		out = settings
		return err
	})
	return out, err
}

// Queue reads one tracked activity page plus one cursor page of the restored
// items the queue never tracked, so the activity surface can show "unknown after
// restore" without inventing a title, slot or client assignment.
func (s *Server) Queue(ctx context.Context, after int64, limit int, reviewAfter int64, reviewLimit int) (queue.QueuePage, error) {
	b := s.backend.Load()
	if b == nil || b.Queue == nil {
		return queue.QueuePage{}, api.NewProblem(503, "recovering")
	}
	page, err := b.Queue.Queue(ctx, after, limit)
	if err != nil {
		return page, err
	}
	review, err := b.Queue.UntrackedObservations(ctx, reviewAfter, reviewLimit)
	if err != nil {
		return page, err
	}
	page.ReviewTotal = review.Total
	page.ReviewMore = review.More
	if review.More {
		page.ReviewNext = review.Cursor
	}
	restored := make([]identify.RestoredObservation, 0, len(review.Observations))
	for _, observation := range review.Observations {
		restored = append(restored, identify.RestoredObservation{
			ClientID: observation.ClientID, ItemID: observation.ItemID, Name: observation.Name,
			State: observation.State, Reason: observation.Reason,
		})
	}
	items := identify.ReviewRestored(restored, nil)
	for _, item := range items {
		if !item.Review {
			continue
		}
		page.Review = append(page.Review, queue.QueueReview{
			ClientID: item.ClientID, ItemID: item.ItemID, State: item.State,
			Code: item.Code, Reason: item.Reason, Review: item.Review, Reconcile: item.Reconcile,
		})
	}
	return page, nil
}

// History reads one durable activity history page.
func (s *Server) History(ctx context.Context, q queue.HistoryQuery) (queue.HistoryPage, error) {
	b := s.backend.Load()
	if b == nil || b.Queue == nil {
		return queue.HistoryPage{}, api.NewProblem(503, "recovering")
	}
	return b.Queue.History(ctx, q)
}

// Blocklist reads one active blocklist page.
func (s *Server) Blocklist(ctx context.Context, after int64, limit int) (queue.BlocklistPage, error) {
	b := s.backend.Load()
	if b == nil || b.Queue == nil {
		return queue.BlocklistPage{}, api.NewProblem(503, "recovering")
	}
	return b.Queue.Blocklist(ctx, after, limit)
}

// Acquisition reads the durable acquisition a client and release pair own.
func (s *Server) Acquisition(ctx context.Context, clientID, releaseKey string) (library.AcquisitionScope, error) {
	b := s.backend.Load()
	if b == nil || b.Library == nil {
		return library.AcquisitionScope{}, api.NewProblem(503, "recovering")
	}
	return b.Library.Acquisition(ctx, clientID, releaseKey)
}

// Admit records one corroborated member admission.
func (s *Server) Admit(ctx context.Context, workID, slotID, observationID int64, decision, reason string) error {
	b := s.backend.Load()
	if b == nil || b.Grab == nil {
		return api.NewProblem(503, "recovering")
	}
	return b.Grab.Admit(ctx, workID, slotID, observationID, decision, reason)
}

// Custody records one member's placed custody state.
func (s *Server) Custody(ctx context.Context, workID, slotID int64, rootKey, relativePath, state string) error {
	b := s.backend.Load()
	if b == nil || b.Grab == nil {
		return api.NewProblem(503, "recovering")
	}
	return b.Grab.Custody(ctx, workID, slotID, rootKey, relativePath, state)
}

// ClientSchema reads the admitted field inventory of one configured client, or
// the server-owned inventory of an explicit create profile.
func (s *Server) ClientSchema(ctx context.Context, query client.ConfigSchemaQuery) (api.ClientSchema, error) {
	b := s.backend.Load()
	if b == nil || b.Clients == nil {
		return api.ClientSchema{}, api.NewProblem(503, "recovering")
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return api.ClientSchema{}, api.NewProblem(401, "credential_invalid")
	}
	// A create inventory carries the same recorded protocol versions the client
	// participant declares; the caller reads them back in the response.
	if query.ClientID == "" {
		switch query.Kind {
		case client.ClientQBittorrent:
			if query.Implementation == "" {
				query.Implementation = string(client.ClientQBittorrent)
			}
			if query.Version == "" {
				query.Version = "5.0.0"
			}
		case client.ClientSABnzbd:
			if query.Implementation == "" {
				query.Implementation = string(client.ClientSABnzbd)
			}
			if query.Version == "" {
				query.Version = "4.0.0"
			}
		default:
			return api.ClientSchema{}, api.NewProblem(422, "validation_failed")
		}
		if query.APIVersion == "" {
			query.APIVersion = "2"
		}
	}
	schema, err := b.Clients.ReadSchema(ctx, actor, query, s)
	if err != nil {
		return api.ClientSchema{}, err
	}
	return clientSchema(schema), nil
}

func clientSchema(schema client.ConfigSchema) api.ClientSchema {
	out := api.ClientSchema{
		ID: schema.ID, Revision: schema.Revision, Digest: schema.Digest,
		Implementation: schema.Implementation, Version: schema.Version, APIVersion: schema.APIVersion,
		Fields: make([]api.ClientField, 0, len(schema.Fields)),
	}
	for _, field := range schema.Fields {
		out.Fields = append(out.Fields, api.ClientField{
			Field: field.Field, Type: field.Type, Required: field.Required, Masked: field.Secret,
			ReadOnly: field.ReadOnly, Nullable: field.Nullable, MaxLength: field.MaxLength,
		})
	}
	return out
}

// SaveClientConfig accepts one create or patch under the installation's current
// key and the caller's rechecked providers:manage right.
func (s *Server) SaveClientConfig(ctx context.Context, save client.ConfigSave) (api.ClientView, error) {
	b := s.backend.Load()
	if b == nil || b.Clients == nil || b.Secrets == nil {
		return api.ClientView{}, api.NewProblem(503, "recovering")
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return api.ClientView{}, api.NewProblem(401, "credential_invalid")
	}
	keyID, ok, err := b.Secrets.CurrentKeyID(ctx)
	if err != nil {
		return api.ClientView{}, err
	}
	if !ok {
		return api.ClientView{}, api.NewProblem(503, "recovering")
	}
	key, err := b.Secrets.ReadKey(keyID)
	if err != nil {
		return api.ClientView{}, err
	}
	result, err := b.Clients.Save(ctx, actor, save, client.ConfigKey{ID: keyID, Bytes: key}, s)
	if err != nil {
		return api.ClientView{}, err
	}
	return clientView(result.Config), nil
}

// ClientConfig reads one configured client after the same current-authority
// recheck a fresh write performs.
func (s *Server) ClientConfig(ctx context.Context, id string) (api.ClientView, error) {
	b := s.backend.Load()
	if b == nil || b.Clients == nil {
		return api.ClientView{}, api.NewProblem(503, "recovering")
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return api.ClientView{}, api.NewProblem(401, "credential_invalid")
	}
	if _, err := b.Clients.ReadSchema(ctx, actor, client.ConfigSchemaQuery{ClientID: id}, s); err != nil {
		return api.ClientView{}, err
	}
	cfg, _, err := b.Clients.LoadConfig(ctx, id)
	if err != nil {
		return api.ClientView{}, err
	}
	return clientView(cfg), nil
}

// TestClientConfig constructs the real protocol participant and runs its Test.
func (s *Server) TestClientConfig(ctx context.Context, id string) (api.ClientTest, error) {
	b := s.backend.Load()
	if b == nil || b.Clients == nil || b.GrabDrivers == nil {
		return api.ClientTest{}, api.NewProblem(503, "recovering")
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return api.ClientTest{}, api.NewProblem(401, "credential_invalid")
	}
	if _, err := b.Clients.ReadSchema(ctx, actor, client.ConfigSchemaQuery{ClientID: id}, s); err != nil {
		return api.ClientTest{}, err
	}
	driver, err := b.GrabDrivers.Driver(ctx, id)
	if err != nil {
		return api.ClientTest{}, err
	}
	if err := driver.Test(ctx); err != nil {
		return api.ClientTest{}, err
	}
	return api.ClientTest{State: "ok"}, nil
}

// clientView reports only the presence of a pin and credential fields; neither
// value is ever part of the response.
func clientView(cfg client.ClientConfig) api.ClientView {
	view := api.ClientView{
		ID: cfg.ID, Revision: cfg.Revision, Kind: cfg.Kind.String(), Name: cfg.Name,
		Enabled: cfg.Enabled, Protocol: string(cfg.Protocol), Priority: cfg.Priority,
		Implementation: cfg.Implementation, Version: cfg.Version, APIVersion: cfg.APIVersion,
		OriginScheme: cfg.OriginScheme, OriginHost: cfg.OriginHost, OriginPort: cfg.OriginPort,
		Category: cfg.Category, PinConfigured: cfg.TLSPinSPKI != "",
		Settings: cfg.Settings, RemoveCompletedDownloads: cfg.RemoveCompletedDownloads,
		RemoveFailedDownloads: cfg.RemoveFailedDownloads, Credentials: make([]string, 0, len(cfg.Credentials)),
	}
	for _, binding := range cfg.Credentials {
		view.Credentials = append(view.Credentials, binding.Field)
	}
	slices.Sort(view.Credentials)
	return view
}

// ListLibraries is the add flow's library choice: the configured libraries a
// canonical movie can be added to.
func (s *Server) ListLibraries(ctx context.Context) ([]library.LibraryInfo, error) {
	b := s.backend.Load()
	if b == nil || b.Library == nil {
		return nil, api.NewProblem(503, "recovering")
	}
	return b.Library.ListLibraries(ctx)
}

// ListMovies is the Library list operation: the guard has required
// library:read and this reads the canonical owner.
func (s *Server) ListMovies(ctx context.Context, q library.MovieQuery) ([]library.MovieSummary, int64, bool, error) {
	b := s.backend.Load()
	if b == nil || b.Library == nil {
		return nil, 0, false, api.NewProblem(503, "recovering")
	}
	return b.Library.ListMovies(ctx, q)
}

// Browse is the language-ordered Poster page: the guard has required
// library:read and this reads the canonical owner.
func (s *Server) Browse(ctx context.Context, q library.BrowseQuery) (library.BrowsePage, error) {
	b := s.backend.Load()
	if b == nil || b.Library == nil {
		return library.BrowsePage{}, api.NewProblem(503, "recovering")
	}
	return b.Library.Browse(ctx, q)
}

// Anchors is the filtered random-access anchor set over the canonical
// library; unattached refuses recovering, never a fabricated position.
func (s *Server) Anchors(ctx context.Context, q library.BrowseQuery) (library.AnchorPage, error) {
	b := s.backend.Load()
	if b == nil || b.Library == nil {
		return library.AnchorPage{}, api.NewProblem(503, "recovering")
	}
	return b.Library.Anchors(ctx, q)
}

// Window lands one filtered window by id, rank, or letter over the
// canonical library; unattached refuses recovering.
func (s *Server) Window(ctx context.Context, q library.WindowQuery) (library.WindowPage, error) {
	b := s.backend.Load()
	if b == nil || b.Library == nil {
		return library.WindowPage{}, api.NewProblem(503, "recovering")
	}
	return b.Library.Window(ctx, q)
}

// ListWantedMovies pages one wanted kind from the canonical lower reader. An
// unattached database refuses instead of answering an empty page.
func (s *Server) ListWantedMovies(ctx context.Context, _ auth.Actor, q api.MovieWantedQuery) (api.MoviePage, error) {
	b := s.backend.Load()
	if b == nil || b.DB == nil {
		return api.MoviePage{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	var page decision.MovieWantedPage
	err := b.DB.Read(ctx, func(tx *sql.Tx) error {
		var err error
		page, err = decision.ReadWantedMovieStates(ctx, tx, decision.MovieWantedQuery{
			LibraryID: q.LibraryID, Kind: decision.MovieWantedKind(q.Kind), Limit: uint16(q.Limit), After: q.After,
		})
		return err
	})
	if err != nil {
		return api.MoviePage{}, err
	}
	changed := q.After != nil && q.AfterRevision > 0 && q.AfterRevision != page.CollectionRevision
	out := api.MoviePage{
		Items: make([]api.Movie, 0, len(page.Items)), Total: page.Total,
		CollectionRevision: page.CollectionRevision, Changed: changed,
	}
	for _, state := range page.Items {
		out.Items = append(out.Items, api.Movie{
			ID: state.TitleID, Name: state.Name, NameUnavailableReason: state.NameUnavailableReason,
			Year: state.Year, MetadataState: state.MetadataState, Revision: state.Revision,
			SlotID: state.SlotID, Profile: state.Profile, Monitored: state.Monitored,
			MediaState: state.MediaState, SizeBytes: state.SizeBytes, OnDisk: state.OnDisk, Missing: state.Missing,
		})
	}
	if page.Next != nil {
		cursor := api.EncodeWantedCursorRevision(q.LibraryID, q.Kind, q.Limit, *page.Next, page.CollectionRevision)
		out.NextCursor = &cursor
	}
	return out, nil
}

// SearchMovieReleases accepts one automatic wanted search, runs its frozen
// queries and decides the retained releases. Acceptance commits the replay
// claim, the campaign rows and the original checkpoint in one transaction
// before any physical send; a replayed requestId returns that checkpoint
// with zero additional sends, and a changed payload is a conflict.
func (s *Server) SearchMovieReleases(ctx context.Context, actor auth.Actor, titleID int64, req api.SearchMovieRequest) (api.SearchCheckpoint, error) {
	b := s.backend.Load()
	if b == nil || b.DB == nil || b.Indexer == nil {
		return api.SearchCheckpoint{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	if titleID <= 0 || req.Mode != "automatic" || len(req.RequestID) != 32 {
		return api.SearchCheckpoint{}, api.NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	payload, _ := json.Marshal(struct {
		TitleID          int64  `json:"titleId"`
		SlotID           int64  `json:"slotId"`
		Mode             string `json:"mode"`
		ExpectedRevision int64  `json:"expectedRevision"`
	}{titleID, req.SlotID, req.Mode, req.ExpectedRevision})
	// Replay first: an accepted campaign resolves from its durable receipt
	// before any title, configuration or state gate can refuse it.
	if stored, err := s.probeMovieSearch(ctx, b, actor, titleID, req, string(payload)); err != nil {
		return api.SearchCheckpoint{}, err
	} else if stored != nil {
		searches := stored.Searches
		if len(searches) == 0 {
			searches = []int64{stored.ID}
		}
		ids := make([]indexer.SearchID, 0, len(searches))
		for _, id := range searches {
			ids = append(ids, indexer.SearchID(id))
		}
		aggregate, err := s.aggregateSearch(ctx, b, ids)
		if err != nil {
			return api.SearchCheckpoint{}, err
		}
		return s.runAcceptedQueries(ctx, b, actor, titleID, req, aggregate, true)
	}
	// The frozen query text needs the current title name; read it before the
	// writer so the plan is built from one snapshot and rechecked inside it.
	var queryText string
	if err := b.DB.Read(ctx, func(tx *sql.Tx) error {
		var name string
		if err := tx.QueryRowContext(ctx, `SELECT name FROM title WHERE id = ?`, titleID).Scan(&name); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return api.NewProblem(http.StatusNotFound, "movie_not_found")
			}
			return err
		}
		queryText = name
		for len(queryText) > 480 {
			_, size := utf8.DecodeLastRuneInString(queryText)
			queryText = queryText[:len(queryText)-size]
		}
		return nil
	}); err != nil {
		return api.SearchCheckpoint{}, err
	}
	if strings.TrimSpace(queryText) == "" {
		return api.SearchCheckpoint{}, api.NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	steps, err := b.Indexer.AutomaticQueries(ctx, queryText)
	if err != nil {
		if errors.Is(err, indexer.ErrCapabilityUnsupported) {
			return api.SearchCheckpoint{}, api.NewProblem(http.StatusUnprocessableEntity, "capability_unsupported")
		}
		return api.SearchCheckpoint{}, err
	}
	if len(steps) == 0 {
		return api.SearchCheckpoint{}, api.NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	var accepted indexer.SearchCheckpoint
	var replay *api.SearchCheckpoint
	if err := b.DB.Write(ctx, func(tx *sql.Tx) error {
		installation, requestKey, stored, err := s.beginMovieSearch(ctx, tx, actor, titleID, req, string(payload))
		if err != nil {
			return err
		}
		if stored != nil {
			replay = stored
			_ = installation
			_ = requestKey
			return nil
		}
		// Writer-current recheck: the read cursor is not authority. The
		// selected slot must still be monitored, missing or below cutoff,
		// and still a member somewhere.
		states, err := decision.ReadMovieStates(ctx, tx, []int64{titleID})
		if err != nil {
			return err
		}
		if len(states) != 1 {
			return api.NewProblem(http.StatusNotFound, "movie_not_found")
		}
		state := states[0]
		if req.SlotID > 0 && req.SlotID != state.SlotID {
			return api.NewProblem(http.StatusUnprocessableEntity, "validation_failed")
		}
		// Title revision and name are re-read inside this writer: a rename
		// after the plan snapshot re-freezes the query text here, and a
		// stale expected revision conflicts before any acceptance.
		var txName string
		var txRevision int64
		if err := tx.QueryRowContext(ctx, `SELECT name, revision FROM title WHERE id = ?`, titleID).Scan(&txName, &txRevision); err != nil {
			return err
		}
		if req.ExpectedRevision > 0 && req.ExpectedRevision != txRevision {
			return api.NewProblem(http.StatusConflict, "revision_conflict")
		}
		for len(txName) > 480 {
			_, size := utf8.DecodeLastRuneInString(txName)
			txName = txName[:len(txName)-size]
		}
		if strings.TrimSpace(txName) == "" {
			return api.NewProblem(http.StatusUnprocessableEntity, "validation_failed")
		}
		if txName != queryText {
			for i := range steps {
				steps[i].Query = txName
			}
		}
		if !state.Monitored || (state.MediaState != "missing" && state.MediaState != "upgrade") {
			return api.NewProblem(http.StatusUnprocessableEntity, "validation_failed")
		}
		var member int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM movie_membership WHERE title_id = ?`, titleID).Scan(&member); err != nil {
			return err
		}
		if member == 0 {
			return api.NewProblem(http.StatusUnprocessableEntity, "validation_failed")
		}
		accepted, err = b.Indexer.AcceptSearch(ctx, tx, indexer.SearchPlan{
			RequestID: req.RequestID, Mode: "automatic", Queries: steps,
		})
		if err != nil {
			return err
		}
		body, _ := json.Marshal(apiSearchCheckpoint(accepted))
		_, err = tx.ExecContext(ctx, `UPDATE library_movie_action
			SET result_kind = 'search_checkpoint', result_body = ?, result_revision = 1, updated_at = strftime('%s','now')
			WHERE installation_id = ? AND operation_kind = 'movie_search' AND request_id = ?`,
			string(body), installation, requestKey)
		return err
	}); err != nil {
		if errors.Is(err, indexer.ErrCapabilityUnsupported) {
			return api.SearchCheckpoint{}, api.NewProblem(http.StatusUnprocessableEntity, "capability_unsupported")
		}
		if errors.Is(err, indexer.ErrSourceUnhealthy) {
			return api.SearchCheckpoint{}, api.NewProblem(http.StatusUnprocessableEntity, "source_unhealthy")
		}
		return api.SearchCheckpoint{}, err
	}
	if replay != nil {
		searches := replay.Searches
		if len(searches) == 0 {
			searches = []int64{replay.ID}
		}
		ids := make([]indexer.SearchID, 0, len(searches))
		for _, id := range searches {
			ids = append(ids, indexer.SearchID(id))
		}
		aggregate, err := s.aggregateSearch(ctx, b, ids)
		if err != nil {
			return api.SearchCheckpoint{}, err
		}
		return s.runAcceptedQueries(ctx, b, actor, titleID, req, aggregate, true)
	}
	return s.runAcceptedQueries(ctx, b, actor, titleID, req, accepted, false)
}

// probeMovieSearch resolves an already-accepted campaign by request key and
// payload digest before any acceptance gate. A changed payload conflicts; no
// row means a fresh acceptance may proceed.
func (s *Server) probeMovieSearch(ctx context.Context, b *Backend, actor auth.Actor, titleID int64, req api.SearchMovieRequest, payload string) (*api.SearchCheckpoint, error) {
	var stored *api.SearchCheckpoint
	err := b.DB.Read(ctx, func(tx *sql.Tx) error {
		if _, err := actor.Recheck(ctx, storedb.New(tx), auth.RightLibraryManage, time.Now().UTC(), s); err != nil {
			return err
		}
		var installation string
		if err := tx.QueryRowContext(ctx, `SELECT install_id FROM installation WHERE id = 1`).Scan(&installation); err != nil {
			return err
		}
		principal, _ := auth.PrincipalFrom(ctx)
		requestKey := actionRequestKey(actor.Credential(), principal.Key(), req.RequestID)
		var digest, body string
		err := tx.QueryRowContext(ctx, `SELECT payload_digest, COALESCE(result_body, '')
			FROM library_movie_action WHERE installation_id = ? AND operation_kind = 'movie_search' AND request_id = ?`,
			installation, requestKey).Scan(&digest, &body)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if digest != sha256Hex(payload) {
			return api.NewProblem(http.StatusConflict, "request_conflict")
		}
		if body == "" {
			return nil
		}
		var checkpoint api.SearchCheckpoint
		if err := json.Unmarshal([]byte(body), &checkpoint); err != nil {
			return err
		}
		stored = &checkpoint
		return nil
	})
	return stored, err
}

func terminalMovieQuery(state string) bool {
	switch state {
	case "complete", "unavailable", "exhausted", "cancelled", "decision_failed":
		return true
	}
	return false
}

func (s *Server) sourceUsable(ctx context.Context, b *Backend, sourceID int64) bool {
	usableNow := false
	_ = b.DB.Read(ctx, func(tx *sql.Tx) error {
		row, err := storedb.New(tx).GetIndexer(ctx, sourceID)
		if err != nil {
			return err
		}
		status, err := storedb.New(tx).GetIndexerStatus(ctx, sourceID)
		if err != nil {
			return err
		}
		usableNow = row.Enabled == 1 && status.State == "ok" && status.ConfigRevision == row.ConfigRevision
		return nil
	})
	return usableNow
}

// runAcceptedQueries executes only the unfinished queries of one accepted
// campaign, rechecking actor authority and source currency before every
// send, then decides the retained releases and records the final receipt.
// A guard refusal stops the loop typed; a decision failure is persisted as
// decision_failed on the queries that produced releases.
// queryAttempts counts spent physical attempts of one query.
func (s *Server) queryAttempts(ctx context.Context, b *Backend, queryID int64) int64 {
	var spent int64
	_ = b.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM indexer_physical_attempt WHERE query_id = ?`, queryID).Scan(&spent)
	})
	return spent
}

func (s *Server) runAcceptedQueries(ctx context.Context, b *Backend, actor auth.Actor, titleID int64, req api.SearchMovieRequest, initial indexer.SearchCheckpoint, resume bool) (api.SearchCheckpoint, error) {
	var guardErr error
	guard := func(gctx context.Context) error {
		if guardErr != nil {
			return guardErr
		}
		err := b.DB.Read(gctx, func(tx *sql.Tx) error {
			_, err := actor.Recheck(gctx, storedb.New(tx), auth.RightLibraryManage, time.Now().UTC(), s)
			return err
		})
		if err != nil {
			guardErr = err
		}
		return err
	}
	var releases []indexer.Release
	releaseQueries := map[int64]bool{}
	ranAny := false
	for _, query := range initial.Queries {
		if terminalMovieQuery(query.State) {
			if resume && query.State == "complete" {
				if retained, err := b.Indexer.SearchAccepted(ctx, query.SearchID, query.QueryID); err == nil && len(retained.Releases) > 0 {
					releases = append(releases, retained.Releases...)
					releaseQueries[int64(query.QueryID)] = true
				}
			}
			continue
		}
		if !s.sourceUsable(ctx, b, int64(query.SourceID)) {
			// The campaign is already accepted: a source that vanished or was
			// disabled since acceptance sends nothing and the live aggregate
			// checkpoint is returned below. Only pre-acceptance refusal 422s.
			continue
		}
		ranAny = true
		for range 4 {
			result, runErr := b.Indexer.SearchAcceptedGuard(ctx, query.SearchID, query.QueryID, guard)
			releases = append(releases, result.Releases...)
			if len(result.Releases) > 0 {
				releaseQueries[int64(query.QueryID)] = true
			}
			if guardErr != nil {
				break
			}
			if errors.Is(runErr, indexer.ErrSourceUnhealthy) {
				break
			}
			if result.State != "unavailable" || s.queryAttempts(ctx, b, int64(query.QueryID)) > 3 {
				break
			}
		}
		if guardErr != nil {
			break
		}
	}
	if guardErr != nil {
		return api.SearchCheckpoint{}, guardErr
	}
	decideFailed := false
	if ranAny && len(releases) > 0 {
		if b.Decision == nil {
			decideFailed = true
		} else {
			candidates := make([]decision.Release, 0, len(releases))
			for _, release := range releases {
				candidates = append(candidates, decision.Release{
					Ref: release.Ref.Key, Title: release.Title, Protocol: release.Protocol,
					IndexerPriority: release.IndexerPriority,
					Seeders:         release.Seeders.Value, Peers: release.Peers.Value,
					AgeDays: release.AgeDays, SizeBytes: release.SizeBytes,
				})
			}
			if err := b.DB.Write(ctx, func(tx *sql.Tx) error {
				_, err := b.Decision.Decide(ctx, tx, decision.DecideRequest{TitleID: titleID, Releases: candidates})
				return err
			}); err != nil {
				decideFailed = true
				if b.Log != nil {
					b.Log.Warn("automatic search decision failed", "reason", "decision_failed")
				}
			}
		}
	}
	if decideFailed {
		if err := b.DB.Write(ctx, func(tx *sql.Tx) error {
			for queryID := range releaseQueries {
				if _, err := tx.ExecContext(ctx, `UPDATE indexer_query SET reason = 'decision_failed' WHERE id = ? AND state = 'complete'`, queryID); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return api.SearchCheckpoint{}, err
		}
	}
	aggregate, err := s.aggregateSearch(ctx, b, initial.Searches)
	if err != nil {
		return api.SearchCheckpoint{}, err
	}
	out := apiSearchCheckpoint(aggregate)
	// A replay whose live aggregate already reads decision_failed (persisted
	// reason from the deciding run) must keep that body, never running/pending.
	if decideFailed || aggregate.State == "decision_failed" {
		out.State = "decision_failed"
		out.Outcome = "decision_failed"
		for i := range out.Queries {
			if releaseQueries[out.Queries[i].QueryID] || out.Queries[i].Reason == "decision_failed" {
				out.Queries[i].State = "decision_failed"
				out.Queries[i].Reason = "decision_failed"
			}
		}
	}
	body, _ := json.Marshal(out)
	if err := b.DB.Write(ctx, func(tx *sql.Tx) error {
		principal, _ := auth.PrincipalFrom(ctx)
		requestKey := actionRequestKey(actor.Credential(), principal.Key(), req.RequestID)
		var installation string
		if err := tx.QueryRowContext(ctx, `SELECT install_id FROM installation WHERE id = 1`).Scan(&installation); err != nil {
			return err
		}
		state := "pending"
		if aggregate.Outcome != "" || decideFailed || aggregate.State == "decision_failed" {
			state = "complete"
		}
		res, err := tx.ExecContext(ctx, `UPDATE library_movie_action
			SET state = ?, result_body = ?, updated_at = strftime('%s','now')
			WHERE installation_id = ? AND operation_kind = 'movie_search' AND request_id = ?`,
			state, string(body), installation, requestKey)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n != 1 {
			return fmt.Errorf("automatic search receipt update matched %d rows", n)
		}
		return nil
	}); err != nil {
		return api.SearchCheckpoint{}, err
	}
	return out, nil
}

// GetMovieSearch reads one retained search page joined to its exact title and
// the live aggregate checkpoint of every source query in the campaign.
func (s *Server) GetMovieSearch(ctx context.Context, actor auth.Actor, titleID, searchID int64, q api.SearchPageQuery) (api.SearchResultPage, error) {
	b := s.backend.Load()
	if b == nil || b.DB == nil || b.Indexer == nil {
		return api.SearchResultPage{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	if titleID <= 0 || searchID <= 0 || q.Limit <= 0 || q.Limit > 500 || q.Offset < 0 {
		return api.SearchResultPage{}, api.NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	var stored api.SearchCheckpoint
	err := b.DB.Read(ctx, func(tx *sql.Tx) error {
		if _, err := actor.Recheck(ctx, storedb.New(tx), auth.RightLibraryManage, time.Now().UTC(), s); err != nil {
			return err
		}
		var body string
		var rowTitle sql.NullInt64
		err := tx.QueryRowContext(ctx, `SELECT title_id, COALESCE(result_body, '')
			FROM library_movie_action
			WHERE operation_kind = 'movie_search' AND state IN ('pending', 'complete')
			  AND CAST(json_extract(result_body, '$.id') AS INTEGER) = ?`, searchID).Scan(&rowTitle, &body)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return api.NewProblem(http.StatusNotFound, "search_not_found")
			}
			return err
		}
		if !rowTitle.Valid || rowTitle.Int64 != titleID || body == "" {
			return api.NewProblem(http.StatusNotFound, "search_not_found")
		}
		return json.Unmarshal([]byte(body), &stored)
	})
	if err != nil {
		return api.SearchResultPage{}, err
	}
	searchIDs := make([]indexer.SearchID, 0, len(stored.Searches))
	for _, id := range stored.Searches {
		searchIDs = append(searchIDs, indexer.SearchID(id))
	}
	if len(searchIDs) == 0 {
		searchIDs = []indexer.SearchID{indexer.SearchID(searchID)}
	}
	page, err := b.Indexer.SearchResults(ctx, searchIDs, q.Offset, int64(q.Limit))
	if err != nil {
		return api.SearchResultPage{}, err
	}
	aggregate, err := s.aggregateSearch(ctx, b, searchIDs)
	if err != nil {
		return api.SearchResultPage{}, err
	}
	if q.Revision > 0 && q.Revision != aggregate.Revision {
		return api.SearchResultPage{}, api.NewProblem(http.StatusConflict, "cursor_stale")
	}
	out := api.SearchResultPage{
		SearchID: searchID, Revision: aggregate.Revision, Total: page.Total,
		Checkpoint: apiSearchCheckpoint(aggregate), Items: make([]api.ReleaseSummary, 0, len(page.Items)),
	}
	for _, release := range page.Items {
		out.Items = append(out.Items, api.ReleaseSummary{
			ID: int64(release.Ref.ID), SourceID: int64(release.Ref.SourceID),
			SearchID: int64(release.Ref.SearchID), QueryID: int64(release.Ref.QueryID),
			Key: release.Ref.Key, Revision: release.Ref.Revision, Name: release.Title,
			Protocol: release.Protocol, SizeBytes: release.SizeBytes,
			IndexerName: release.RetainedIndexerName(),
		})
	}
	if page.NextCursor != nil {
		out.NextCursor = api.EncodeSearchCursor(searchID, titleID, aggregate.Revision, *page.NextCursor)
	}
	return out, nil
}

func (s *Server) aggregateSearch(ctx context.Context, b *Backend, ids []indexer.SearchID) (indexer.SearchCheckpoint, error) {
	parts := make([]indexer.SearchCheckpoint, 0, len(ids))
	for _, id := range ids {
		part, err := b.Indexer.Checkpoint(ctx, id)
		if err != nil {
			return indexer.SearchCheckpoint{}, err
		}
		parts = append(parts, part)
	}
	return indexer.AggregateCheckpoint(parts), nil
}

func apiSearchCheckpoint(in indexer.SearchCheckpoint) api.SearchCheckpoint {
	out := api.SearchCheckpoint{
		ID: int64(in.ID), Revision: in.Revision, State: in.State, Outcome: in.Outcome,
		CompletedQueries: in.CompletedQueries, TotalQueries: in.TotalQueries,
		PhysicalReserved: in.PhysicalReserved, PhysicalFinished: in.PhysicalFinished,
		Queries: make([]api.QueryCheckpoint, 0, len(in.Queries)),
	}
	for _, id := range in.Searches {
		out.Searches = append(out.Searches, int64(id))
	}
	for _, query := range in.Queries {
		out.Queries = append(out.Queries, api.QueryCheckpoint{
			QueryID: int64(query.QueryID), SearchID: int64(query.SearchID), SourceID: int64(query.SourceID),
			State: query.State, ResultCount: query.ResultCount, PhysicalUsed: query.PhysicalUsed, Reason: query.Reason,
		})
	}
	return out
}

// beginMovieSearch is beginMovieAction's replay claim for an automatic
// search: the same request id with the same payload returns the retained
// checkpoint, and a changed payload conflicts before any state recheck.
func (s *Server) beginMovieSearch(ctx context.Context, tx *sql.Tx, actor auth.Actor, titleID int64, req api.SearchMovieRequest, payload string) (string, string, *api.SearchCheckpoint, error) {
	if _, err := actor.Recheck(ctx, storedb.New(tx), auth.RightLibraryManage, time.Now().UTC(), s); err != nil {
		return "", "", nil, err
	}
	var installation string
	if err := tx.QueryRowContext(ctx, `SELECT install_id FROM installation WHERE id = 1`).Scan(&installation); err != nil {
		return "", "", nil, err
	}
	principal, _ := auth.PrincipalFrom(ctx)
	requestKey := actionRequestKey(actor.Credential(), principal.Key(), req.RequestID)
	digest := sha256Hex(payload)
	subjectKind := "credential"
	if actor.Credential() == auth.CredentialLocalBypass {
		subjectKind = "local_bypass"
	}
	var slot any
	if req.SlotID > 0 {
		slot = req.SlotID
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO library_movie_action
		(installation_id, subject_kind, subject_id, operation_kind, request_id, payload_digest,
		 title_id, slot_id, revision, state, created_at, updated_at)
		VALUES (?, ?, NULL, 'movie_search', ?, ?, ?, ?, 1, 'pending', strftime('%s','now'), strftime('%s','now'))
		ON CONFLICT (installation_id, operation_kind, request_id) DO NOTHING`,
		installation, subjectKind, requestKey, digest, titleID, slot)
	if err != nil {
		return "", "", nil, err
	}
	rows, err := res.RowsAffected()
	if err != nil || rows == 1 {
		return installation, requestKey, nil, err
	}
	var storedDigest, body string
	if err := tx.QueryRowContext(ctx, `SELECT payload_digest, COALESCE(result_body, '')
		FROM library_movie_action WHERE installation_id = ? AND operation_kind = 'movie_search' AND request_id = ?`,
		installation, requestKey).Scan(&storedDigest, &body); err != nil {
		return "", "", nil, err
	}
	if storedDigest != digest {
		return "", "", nil, api.NewProblem(http.StatusConflict, "request_conflict")
	}
	if body == "" {
		return "", "", nil, library.ErrEffectConflict
	}
	var checkpoint api.SearchCheckpoint
	if err := json.Unmarshal([]byte(body), &checkpoint); err != nil {
		return "", "", nil, err
	}
	return installation, requestKey, &checkpoint, nil
}

// AddMovie adds one canonical movie and publishes its committed change.
func (s *Server) AddMovie(ctx context.Context, req library.AddMovieRequest) (library.MovieDetail, error) {
	b := s.backend.Load()
	if b == nil || b.Library == nil {
		return library.MovieDetail{}, api.NewProblem(503, "recovering")
	}
	detail, err := b.Library.AddMovie(ctx, req)
	if err != nil {
		return library.MovieDetail{}, err
	}
	if b.Hub != nil {
		if revision, err := b.mediaListRevision(ctx); err == nil {
			b.Hub.Publish(events.Event{Name: events.NameMovie, Payload: api.EventMovie{ID: detail.ID, CollectionRevision: revision}})
		} else if b.Log != nil {
			b.Log.Warn("movie frame dropped", "reason", "collection_revision_unavailable")
		}
	}
	return detail, nil
}

// MovieDetail reads one movie's complete detail.
func (s *Server) MovieDetail(ctx context.Context, id int64) (library.MovieDetail, error) {
	b := s.backend.Load()
	if b == nil || b.Library == nil {
		return library.MovieDetail{}, api.NewProblem(503, "recovering")
	}
	return b.Library.MovieDetail(ctx, id)
}

// MovieDecision reads the latest persisted decision pass beside one movie.
func (s *Server) MovieDecision(ctx context.Context, id int64) (decision.MovieDecision, error) {
	b := s.backend.Load()
	if b == nil || b.DB == nil {
		return decision.MovieDecision{}, api.NewProblem(503, "recovering")
	}
	var out decision.MovieDecision
	err := b.DB.Read(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = decision.ReadLatestMovieDecision(ctx, tx, id)
		return err
	})
	return out, err
}

// TagMovie attaches one local tag.
func (s *Server) TagMovie(ctx context.Context, id int64, name string) (library.MovieTag, error) {
	b := s.backend.Load()
	if b == nil || b.Library == nil {
		return library.MovieTag{}, api.NewProblem(503, "recovering")
	}
	return b.Library.TagMovie(ctx, id, name)
}

// UntagMovie removes one local tag from a movie.
func (s *Server) UntagMovie(ctx context.Context, id int64, name string) error {
	b := s.backend.Load()
	if b == nil || b.Library == nil {
		return api.NewProblem(503, "recovering")
	}
	return b.Library.UntagMovie(ctx, id, name)
}

// DeleteUnusedTag removes a tag no reference holds.
func (s *Server) DeleteUnusedTag(ctx context.Context, name string) error {
	b := s.backend.Load()
	if b == nil || b.Library == nil {
		return api.NewProblem(503, "recovering")
	}
	return b.Library.DeleteUnusedTag(ctx, name)
}

// MetadataStatus reports the masked provider credential.
func (s *Server) MetadataStatus(ctx context.Context) (metadata.KeyStatus, error) {
	b := s.backend.Load()
	if b == nil || b.Metadata == nil {
		return metadata.KeyStatus{}, api.NewProblem(503, "recovering")
	}
	return b.Metadata.Status(ctx)
}

// SaveMetadataKey validates and stores the provider credential.
func (s *Server) SaveMetadataKey(ctx context.Context, key string) (metadata.KeyStatus, error) {
	b := s.backend.Load()
	if b == nil || b.Metadata == nil {
		return metadata.KeyStatus{}, api.NewProblem(503, "recovering")
	}
	return b.Metadata.SaveKey(ctx, key)
}

// SearchMovies searches the provider.
func (s *Server) SearchMovies(ctx context.Context, query string) ([]metadata.SearchResult, error) {
	b := s.backend.Load()
	if b == nil || b.Metadata == nil {
		return nil, api.NewProblem(503, "recovering")
	}
	return b.Metadata.Search(ctx, query)
}

// MovieFacts reads one provider movie's facts for a canonical add.
func (s *Server) MovieFacts(ctx context.Context, tmdbID int64) (metadata.MovieFacts, error) {
	b := s.backend.Load()
	if b == nil || b.Metadata == nil {
		return metadata.MovieFacts{}, api.NewProblem(503, "recovering")
	}
	return b.Metadata.GetMovie(ctx, tmdbID)
}

// RefreshMovie runs one manual refresh, including its captured revision, and
// drops its cached poster bytes after the accepted write. The next poster
// request re-reads the current eligibility.
func (s *Server) RefreshMovie(ctx context.Context, req metadata.MovieRefreshRequest) (metadata.MovieRefreshResult, error) {
	b := s.backend.Load()
	if b == nil || b.Metadata == nil {
		return metadata.MovieRefreshResult{}, api.NewProblem(503, "recovering")
	}
	result, err := b.Metadata.RefreshMovie(ctx, req)
	if err != nil {
		return metadata.MovieRefreshResult{}, err
	}
	if b.Posters != nil {
		b.Posters.Invalidate(req.TitleID)
	}
	return result, nil
}

// MovieEligibility reports which listed titles may still expose provider
// fields at this read. The API withholds the rest without touching local rows.
func (s *Server) MovieEligibility(ctx context.Context, titleIDs []int64) (map[int64]string, error) {
	b := s.backend.Load()
	if b == nil || b.Metadata == nil {
		return nil, api.NewProblem(503, "recovering")
	}
	return b.Metadata.MovieEligibility(ctx, titleIDs)
}

// artworkSource is the one provider adapter private publication fetches
// through. Only a kind the stored projection actually states is requested; the
// original size is never a member of the set.
type artworkSource struct{ metadata *metadata.Client }

func (a artworkSource) Artwork(ctx context.Context, kind media.Kind, source media.SourceCandidate) ([]byte, error) {
	unsupported := &media.ArtworkError{Reason: media.ReasonArtworkNotFound, Params: map[string]string{"reason": "source_unsupported"}}
	switch {
	case kind == media.KindPoster && source.Provider == "tmdb" && source.Path != "":
		return a.metadata.Artwork(ctx, source.Path, 500)
	case kind == media.KindBackdrop && source.Provider == "tmdb" && source.Path != "" && source.Width == 1280:
		return a.metadata.ArtworkBackdrop(ctx, source.Path)
	default:
		return nil, unsupported
	}
}

// ArtworkDescriptor reads one title's current private publication. The API
// operation is thin; publication, encoding and the current pointer belong to
// the media owner.
func (s *Server) ArtworkDescriptor(ctx context.Context, titleID int64, kind media.Kind) (media.Descriptor, error) {
	b := s.backend.Load()
	if b == nil || b.Artwork == nil {
		return media.Descriptor{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	if kind != media.KindPoster && kind != media.KindBackdrop {
		return media.Descriptor{}, &media.ArtworkError{Reason: media.ReasonArtworkNotFound,
			Params: map[string]string{"reason": "source_unsupported"}}
	}
	// Backdrop descriptors flow to the publisher: with no stored backdrop
	// fact they answer pending (never a poster-derived fabrication); with
	// one they publish complete generations from that fact.
	return b.Artwork.Descriptor(ctx, titleID, kind)
}

// artworkImage serves one immutable final representation or one separate
// short-lived provider JPEG. The guard resolved the current principal first;
// this handler re-checks the read right, and the publisher checks applicable
// source rights before any byte or conditional identity.
func (s *Server) artworkImage(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, "unauthenticated"), nil)
		return
	}
	if !principal.Has(auth.RightLibraryRead) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, "forbidden"), nil)
		return
	}
	titleID, err := strconv.ParseInt(r.PathValue("titleId"), 10, 64)
	if err != nil || titleID < 1 {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, "validation_failed"), nil)
		return
	}
	kind, ok := media.ParseKind(r.PathValue("kind"))
	if !ok {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, "validation_failed"), nil)
		return
	}
	name := r.PathValue("name")
	if len(name) < 1 || len(name) > 128 {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, "validation_failed"), nil)
		return
	}
	b := s.backend.Load()
	if b == nil || b.Artwork == nil {
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, "recovering"), nil)
		return
	}
	image, err := b.Artwork.Serve(r.Context(), titleID, kind, name)
	if err != nil {
		writeArtworkProblem(w, err)
		return
	}
	w.Header().Set("ETag", image.ETag)
	w.Header().Set("Cache-Control", image.CacheControl)
	if r.Header.Get("If-None-Match") == image.ETag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", image.ContentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(image.Bytes)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(image.Bytes)
}

func writeArtworkProblem(w http.ResponseWriter, err error) {
	api.WriteArtworkProblem(w, err)
}

// posterSource asks the provider for one admitted pre-sized tier of the exact
// stored representation the rights read selected.
type posterSource struct{ metadata *metadata.Client }

func (p posterSource) Poster(ctx context.Context, posterPath string, size media.PosterSize) ([]byte, error) {
	if posterPath == "" {
		return nil, &media.PosterError{Reason: media.ReasonPosterUnavailable}
	}
	return p.metadata.Artwork(ctx, posterPath, int(size))
}

type posterRights struct{ metadata *metadata.Client }

func (p posterRights) ObservePoster(ctx context.Context, titleID int64) (media.PosterObservation, error) {
	observation, err := p.metadata.ObserveMovie(ctx, titleID)
	if err != nil {
		return media.PosterObservation{}, err
	}
	return media.PosterObservation{
		Eligible: observation.Eligible, Reason: observation.Reason, PosterPath: observation.PosterPath,
	}, nil
}

// poster serves GET /img/{id}?size=342|500. The guard has already resolved the
// current principal and its library:read right; the cache is consulted only
// after this second read of the same request, and eligibility is rechecked
// before cached bytes or a 304 answer.
func (s *Server) poster(w http.ResponseWriter, r *http.Request) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, "unauthenticated"), nil)
		return
	}
	if !principal.Has(auth.RightLibraryRead) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, "forbidden"), nil)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, "validation_failed"), nil)
		return
	}
	size := media.PosterGrid
	if written := r.URL.Query().Get("size"); written != "" {
		value, err := strconv.Atoi(written)
		if err != nil || (media.PosterSize(value) != media.PosterGrid && media.PosterSize(value) != media.PosterDetail) {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, "validation_failed"), nil)
			return
		}
		size = media.PosterSize(value)
	}
	b := s.backend.Load()
	if b == nil || b.Metadata == nil || b.Posters == nil {
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, "recovering"), nil)
		return
	}
	poster, err := b.Posters.Get(r.Context(), id, size)
	if err != nil {
		writePosterProblem(w, err)
		return
	}
	w.Header().Set("ETag", poster.ETag)
	w.Header().Set("Cache-Control", "private, no-cache")
	if r.Header.Get("If-None-Match") == poster.ETag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Content-Length", strconv.Itoa(len(poster.Bytes)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(poster.Bytes)
}

func writePosterProblem(w http.ResponseWriter, err error) {
	var refusal *media.PosterError
	if errors.As(err, &refusal) {
		switch refusal.Reason {
		case media.ReasonPosterCorrupt, media.ReasonPosterOversize:
			api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, refusal.Reason), nil)
			return
		case media.ReasonPosterRights, media.ReasonPosterUnavailable:
			problem := api.NewProblem(http.StatusNotFound, "poster_unavailable")
			problem.Params = api.ProblemParams{}
			for key, value := range refusal.Params {
				problem.Params[key] = value
			}
			api.WriteProblem(w, problem, nil)
			return
		}
	}
	if errors.Is(err, metadata.ErrNotFound) {
		problem := api.NewProblem(http.StatusNotFound, "poster_unavailable")
		problem.Params = api.ProblemParams{"reason": "source_unavailable"}
		api.WriteProblem(w, problem, nil)
		return
	}
	if errors.Is(err, metadata.ErrProvider) {
		api.WriteProblem(w, api.NewProblem(http.StatusBadGateway, "metadata_provider_error"), nil)
		return
	}
	api.WriteProblem(w, api.NewProblem(http.StatusInternalServerError, "internal_error"), nil)
}

// mediaListRevision reads the committed Library collection revision.
func (b *Backend) mediaListRevision(ctx context.Context) (int64, error) {
	var revision int64
	err := b.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT revision FROM collection_revision WHERE name = 'media-list'`).Scan(&revision)
	})
	return revision, err
}

// ListIndexers reads the configured sources.
func (s *Server) ListIndexers(ctx context.Context) ([]api.Indexer, error) {
	b := s.backend.Load()
	if b == nil || b.Indexer == nil {
		return nil, api.NewProblem(503, "recovering")
	}
	list, err := b.Indexer.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]api.Indexer, 0, len(list))
	for _, item := range list {
		out = append(out, apiIndexer(item))
	}
	return out, nil
}

// SaveIndexer creates or CAS-edits one source.
func (s *Server) SaveIndexer(ctx context.Context, in api.IndexerInput, id int64) (api.Indexer, error) {
	b := s.backend.Load()
	if b == nil || b.Indexer == nil {
		return api.Indexer{}, api.NewProblem(503, "recovering")
	}
	saved, err := b.Indexer.Save(ctx, indexer.SaveInput{
		ID: indexer.SourceID(id), Key: in.Key, Name: in.Name, Kind: in.Kind, BaseURL: in.BaseURL,
		APIPath: in.APIPath, APIKey: in.APIKey, Username: in.Username, Passkey: in.Passkey, Enabled: in.Enabled,
		SizeUnit: in.SizeUnit, SourceContractDigest: in.SourceContractDigest,
		APILimit: in.APILimit, APIWindowSeconds: in.APIWindowSeconds,
		GrabLimit: in.GrabLimit, GrabWindowSeconds: in.GrabWindowSeconds, ExpectedRevision: in.ExpectedRevision,
	})
	if err != nil {
		return api.Indexer{}, err
	}
	change := "created"
	if id != 0 {
		change = "updated"
	}
	b.publishIndexers(int64(saved.ID), change)
	return apiIndexer(saved), nil
}

// DeleteIndexer removes one configured source.
func (s *Server) DeleteIndexer(ctx context.Context, id int64) error {
	b := s.backend.Load()
	if b == nil || b.Indexer == nil {
		return api.NewProblem(503, "recovering")
	}
	if err := b.Indexer.Delete(ctx, indexer.SourceID(id)); err != nil {
		return err
	}
	b.publishIndexers(id, "deleted")
	return nil
}

// TestIndexer runs one caps exchange and returns the recorded knowledge.
func (s *Server) TestIndexer(ctx context.Context, id int64) (api.IndexerCapability, api.IndexerStatus, error) {
	b := s.backend.Load()
	if b == nil || b.Indexer == nil {
		return api.IndexerCapability{}, api.IndexerStatus{}, api.NewProblem(503, "recovering")
	}
	caps, status, err := b.Indexer.Test(ctx, indexer.SourceID(id))
	if err != nil {
		return api.IndexerCapability{}, api.IndexerStatus{}, err
	}
	return api.IndexerCapabilityView(caps), apiIndexerStatus(status), nil
}

// PreviewIndexerPull returns the reviewed plan for one bounded Prowlarr read.
func (s *Server) PreviewIndexerPull(ctx context.Context, in api.IndexerPull) (api.IndexerPullPreview, error) {
	b := s.backend.Load()
	if b == nil || b.Indexer == nil {
		return api.IndexerPullPreview{}, api.NewProblem(503, "recovering")
	}
	preview, err := b.Indexer.PullPreview(ctx, indexer.PullPreviewInput{
		BaseURL: in.BaseURL, APIKey: in.APIKey, Cursor: in.Cursor,
	})
	if err != nil {
		return api.IndexerPullPreview{}, err
	}
	return api.IndexerPullPreviewView(preview), nil
}

// ApplyIndexerPull commits the exact reviewed plan through the configured-source
// writer and publishes every source it created or changed.
func (s *Server) ApplyIndexerPull(ctx context.Context, in api.IndexerPullApply) (api.IndexerPullApplyResult, error) {
	b := s.backend.Load()
	if b == nil || b.Indexer == nil {
		return api.IndexerPullApplyResult{}, api.NewProblem(503, "recovering")
	}
	applied, err := b.Indexer.PullApply(ctx, indexer.PullApplyInput{
		BaseURL: in.BaseURL, APIKey: in.APIKey, PreviewID: in.PreviewID,
		Digest: in.Digest, ManagerRevision: in.ManagerRevision,
		LocalRevision: in.LocalRevision, SchemaRevision: in.SchemaRevision,
		TargetCount: in.TargetCount, TargetRevision: in.TargetRevision,
	})
	if err != nil {
		return api.IndexerPullApplyResult{}, err
	}
	created := make(map[indexer.SourceID]bool, len(applied.Created))
	for _, id := range applied.Created {
		created[id] = true
	}
	for _, id := range applied.Written {
		change := "updated"
		if created[id] {
			change = "created"
		}
		b.publishIndexers(int64(id), change)
	}
	return api.IndexerPullApplyView(applied), nil
}

// IndexerSettings returns the generated fields and the clamped RSS value.
func (s *Server) IndexerSettings(ctx context.Context) (api.IndexerSettings, error) {
	b := s.backend.Load()
	if b == nil || b.Indexer == nil {
		return api.IndexerSettings{}, api.NewProblem(503, "recovering")
	}
	setting, err := b.Indexer.Settings(ctx)
	if err != nil {
		return api.IndexerSettings{}, err
	}
	return apiIndexerSettings(setting), nil
}

// SaveIndexerSettings compare-and-swaps the RSS setting.
func (s *Server) SaveIndexerSettings(ctx context.Context, limit, expected int64) (api.IndexerSettings, error) {
	b := s.backend.Load()
	if b == nil || b.Indexer == nil {
		return api.IndexerSettings{}, api.NewProblem(503, "recovering")
	}
	setting, err := b.Indexer.SaveSettings(ctx, int(limit), expected)
	if err != nil {
		return api.IndexerSettings{}, err
	}
	b.publishIndexers(0, "settings")
	return apiIndexerSettings(setting), nil
}

// publishIndexers publishes one committed source or RSS-setting change to the
// existing hub. A save that did not commit never reaches this call, and a pull
// that added nothing publishes nothing.
func (b *Backend) publishIndexers(id int64, change string) {
	if b.Hub == nil {
		return
	}
	b.Hub.Publish(events.Event{Name: events.NameIndexers, Payload: api.EventIndexers{IndexerID: id, Change: change}})
}

func apiIndexer(item indexer.Indexer) api.Indexer { return api.IndexerView(item) }

func apiIndexerStatus(status indexer.Status) api.IndexerStatus { return api.IndexerStatusView(status) }

// GetMovieManagement composes the canonical management read. The guard has
// already required library:manage; this reads no private field before the
// membership resolves.
func (s *Server) GetMovieManagement(ctx context.Context, _ auth.Actor, id library.TitleID, query api.MovieReadQuery) (api.MovieManagement, error) {
	b := s.backend.Load()
	if b == nil || b.Library == nil {
		return api.MovieManagement{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	record, err := b.Library.ReadMovieManagement(ctx, int64(id), library.LibraryID(query.LibraryID))
	if err != nil {
		if errors.Is(err, library.ErrNotFound) {
			return api.MovieManagement{}, api.NewProblem(http.StatusNotFound, "movie_not_found")
		}
		return api.MovieManagement{}, err
	}
	out := api.MovieManagement{
		LibraryID: int64(record.LibraryID), TitleID: record.TitleID, SlotID: int64(record.SlotID),
		Revision: record.Revision, AddedAt: record.AddedAt,
		Policy: api.MoviePolicy{
			Profile: record.Policy.Profile, Monitored: record.Policy.Monitored,
			MinimumAvailability: record.Policy.MinimumAvailability,
			RootID:              record.Policy.RootID, RootRevision: record.Policy.RootRevision,
			NamingRevision: record.Policy.NamingRevision,
		},
	}
	if record.Destination != nil {
		out.Destination = &api.Destination{
			RootID: string(record.Destination.RootID), RelativePath: record.Destination.RelativePath,
			RootRevision: record.Destination.RootRevision, NamingRevision: record.Destination.NamingRevision,
		}
	}
	return out, nil
}

// PreviewRename renders the current naming configuration over one bounded
// snapshot of the movie's registered files. RenameMovies off and a missing
// root are reported as their own signal instead of an empty "no changes".
func (s *Server) PreviewRename(ctx context.Context, actor auth.Actor, id library.TitleID, _ api.RenameQuery) (api.RenamePreview, error) {
	b := s.backend.Load()
	if b == nil || b.Library == nil || b.Roots == nil || b.DB == nil {
		return api.RenamePreview{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	var cfg naming.NamingConfig
	var slotLanguage, titleName, rootID string
	var year sql.NullInt64
	var rootRevision int64
	var files []library.MovieFile
	if err := b.DB.Read(ctx, func(tx *sql.Tx) error {
		if _, err := actor.Recheck(ctx, storedb.New(tx), auth.RightLibraryManage, time.Now().UTC(), s); err != nil {
			return err
		}
		var err error
		cfg, err = naming.ReadConfig(ctx, tx)
		if err != nil {
			return err
		}
		var slotID int64
		if err := tx.QueryRowContext(ctx, `SELECT id, naming_language FROM slot WHERE title_id = ? AND is_primary = 1`, int64(id)).
			Scan(&slotID, &slotLanguage); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return library.ErrNotFound
			}
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT name, year FROM title WHERE id = ? AND kind = 'movie'`, int64(id)).
			Scan(&titleName, &year); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return library.ErrNotFound
			}
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(root_id, ''), COALESCE(root_revision, 0)
			FROM movie_policy WHERE title_id = ?`, int64(id)).Scan(&rootID, &rootRevision); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return library.ErrNotFound
			}
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT id, root_key, relative_path, size_bytes, quality
			FROM file WHERE slot_id = ? ORDER BY id LIMIT 500`, slotID)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var file library.MovieFile
			var quality sql.NullString
			if err := rows.Scan(&file.ID, &file.RootKey, &file.RelativePath, &file.SizeBytes, &quality); err != nil {
				return err
			}
			file.Quality = quality.String
			files = append(files, file)
		}
		return rows.Err()
	}); err != nil {
		if errors.Is(err, library.ErrNotFound) {
			return api.RenamePreview{}, api.NewProblem(http.StatusNotFound, "movie_not_found")
		}
		return api.RenamePreview{}, err
	}
	preview := api.RenamePreview{ID: cfg.Revision, Revision: cfg.Revision, RenameEnabled: cfg.Movie.Rename, Items: []api.RenameItem{}}
	if !cfg.Movie.Rename {
		reason := "rename_disabled"
		preview.UnavailableReason = &reason
		return preview, nil
	}
	if rootID == "" {
		reason := "root_required"
		preview.UnavailableReason = &reason
		return preview, nil
	}
	tpl, err := naming.CompileMovie(naming.MovieFile, cfg.Movie.File)
	if err != nil {
		return api.RenamePreview{}, err
	}
	observation, err := b.Roots.ObserveRoot(ctx, fileplace.RootID(rootID))
	if err != nil || observation.State != "available" {
		reason := "root_unavailable"
		preview.UnavailableReason = &reason
		return preview, nil
	}
	if observation.Revision != rootRevision {
		reason := "root_changed"
		preview.UnavailableReason = &reason
		return preview, nil
	}
	titleFact := metadata.Fact[string]{State: metadata.FactKnown, Value: titleName}
	yearFact := metadata.Fact[int32]{State: metadata.FactUnknown}
	if year.Valid {
		yearFact = metadata.Fact[int32]{State: metadata.FactKnown, Value: int32(year.Int64)}
	}
	for _, file := range files {
		if file.RootKey != rootID {
			continue
		}
		ext := filepath.Ext(file.RelativePath)
		if !validExtension(ext) {
			preview.Items = append(preview.Items, api.RenameItem{FileID: file.ID,
				From: api.PathRef{RootID: rootID, RelativePath: file.RelativePath}, To: api.PathRef{RootID: rootID, RelativePath: file.RelativePath},
				Reason: new("path_unsupported")})
			continue
		}
		qualityCode := parse.Quality{Code: file.Quality, Revision: parse.Revision{Version: 1}}
		rendered, err := tpl.Render(naming.MovieInput{NamingLanguage: slotLanguage, Title: titleFact, Year: yearFact,
			Quality: metadata.Fact[parse.Quality]{State: metadata.FactKnown, Value: qualityCode}})
		if err != nil {
			preview.Items = append(preview.Items, api.RenameItem{FileID: file.ID,
				From: api.PathRef{RootID: rootID, RelativePath: file.RelativePath}, To: api.PathRef{RootID: rootID, RelativePath: file.RelativePath},
				Reason: new("path_invalid")})
			continue
		}
		folder := filepath.ToSlash(filepath.Dir(file.RelativePath))
		attempted := filepath.ToSlash(filepath.Join(folder, rendered.Component+ext))
		destination, err := b.Roots.ResolveMovieDestination(ctx, fileplace.RootID(rootID), rootRevision,
			folder, rendered.Component+ext, cfg.Revision)
		if err != nil {
			preview.Items = append(preview.Items, api.RenameItem{FileID: file.ID,
				From: api.PathRef{RootID: rootID, RelativePath: file.RelativePath}, To: api.PathRef{RootID: rootID, RelativePath: attempted},
				Reason: new(placementReason(err))})
			continue
		}
		if sourceKey, ok := b.Roots.PathKey(fileplace.RootID(rootID), file.RelativePath); ok &&
			string(sourceKey) == string(destination.PathKey) {
			continue
		}
		item := api.RenameItem{
			FileID: file.ID,
			From:   api.PathRef{RootID: rootID, RelativePath: file.RelativePath},
			To:     api.PathRef{RootID: rootID, RelativePath: destination.RelativePath},
		}
		if exists, err := b.Roots.DestinationExists(fileplace.RootID(rootID), rootRevision, destination.RelativePath); err == nil && exists {
			if same, sameErr := b.Roots.SameFile(fileplace.RootID(rootID), rootRevision, file.RelativePath, destination.RelativePath); sameErr == nil && same {
				continue
			}
			item.Reason = new("destination_collision")
		} else if err != nil {
			item.Reason = new(placementReason(err))
		}
		preview.Items = append(preview.Items, item)
	}
	preview.ChangedCount = len(preview.Items)
	// Bind the preview identity to the root revision and file count so an
	// apply against a moved root or a changed snapshot is refused.
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%d|%d|%d", rootID, rootRevision, cfg.Revision, len(preview.Items))))
	preview.ID = int64(binary.BigEndian.Uint64(sum[:8]) >> 11)
	if preview.ID == 0 {
		preview.ID = 1
	}
	return preview, nil
}

func placementReason(err error) string {
	if reason, ok := fileplace.ReasonOf(err); ok {
		return reason.Code
	}
	return "path_unavailable"
}

// ApplyRename rechecks the actor, records the replay key and performs the
// accepted physical rename in this request. A stale preview or a revision that
// moved refuses before any file changes.
func (s *Server) ApplyRename(ctx context.Context, actor auth.Actor, id library.TitleID, apply api.RenameApply) (api.Operation, error) {
	if apply.PreviewID <= 0 || apply.SlotID <= 0 || apply.ExpectedRevision <= 0 || apply.RequestID == "" {
		return api.Operation{}, api.NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	b := s.backend.Load()
	if b == nil || b.Library == nil || b.DB == nil || b.Placer == nil || b.Roots == nil {
		return api.Operation{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	preview, err := s.PreviewRename(ctx, actor, id, api.RenameQuery{Action: "preview"})
	if err != nil {
		return api.Operation{}, err
	}
	if apply.PreviewID != preview.ID || apply.ExpectedRevision != preview.Revision {
		return api.Operation{}, api.NewProblem(http.StatusConflict, "preview_stale")
	}
	if !preview.RenameEnabled {
		return api.Operation{}, api.NewProblem(http.StatusConflict, "preview_stale")
	}
	// A preview row that is not a real change or collision is never passed to
	// Place: its attempted destination is not a valid placement target.
	for _, item := range preview.Items {
		if item.Reason == nil || *item.Reason == "destination_collision" {
			continue
		}
		switch *item.Reason {
		case "root_unavailable", "root_changed":
			return api.Operation{}, api.NewProblem(http.StatusServiceUnavailable, "dependency_unavailable")
		default:
			return api.Operation{}, api.NewProblem(http.StatusUnprocessableEntity, *item.Reason)
		}
	}
	var primarySlot int64
	if err := b.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT id FROM slot WHERE title_id = ? AND is_primary = 1`, int64(id)).Scan(&primarySlot)
	}); err != nil || primarySlot != apply.SlotID {
		return api.Operation{}, api.NewProblem(http.StatusConflict, "preview_stale")
	}
	sourceRoot, sourcePath, destRoot, destPath := "media", "pending", "media", "pending"
	if len(preview.Items) > 0 {
		sourceRoot, sourcePath = preview.Items[0].From.RootID, preview.Items[0].From.RelativePath
		destRoot, destPath = preview.Items[0].To.RootID, preview.Items[0].To.RelativePath
	}
	payload := fmt.Sprintf("rename|%d|%d|%d|%d", id, apply.PreviewID, apply.ExpectedRevision, apply.SlotID)
	var operationID int64
	var installation, requestKey string
	var replay *api.Operation
	if err := b.DB.Write(ctx, func(tx *sql.Tx) error {
		inst, key, existing, err := s.beginMovieAction(ctx, tx, actor, "movie_rename", apply.RequestID, int64(id), apply.SlotID, payload)
		if err != nil {
			return err
		}
		if existing != nil {
			replay = existing
			return nil
		}
		installation, requestKey = inst, key
		res, err := tx.ExecContext(ctx, `INSERT INTO fileplace_file_operation
			(revision, work_kind, state, authority_id, source_root, source_path, destination_root, destination_path, created_at, updated_at)
			VALUES (1, 'rename', 'accepted', 0, ?, ?, ?, ?, strftime('%s','now'), strftime('%s','now'))`,
			sourceRoot, sourcePath, destRoot, destPath)
		if err != nil {
			return err
		}
		operationID, err = res.LastInsertId()
		return err
	}); err != nil {
		return api.Operation{}, err
	}
	if replay != nil {
		return *replay, nil
	}
	applied := 0
	var failure error
	for _, item := range preview.Items {
		var size int64
		if err := b.DB.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT size_bytes FROM file WHERE id = ?`, item.FileID).Scan(&size)
		}); err != nil {
			failure = err
			break
		}
		_, revision, ok := b.Roots.Lookup(fileplace.RootID(item.To.RootID))
		if !ok {
			failure = api.NewProblem(http.StatusServiceUnavailable, "dependency_unavailable")
			break
		}
		placed, err := b.Placer.Place(ctx, fileplace.Request{
			OperationID: operationID,
			WorkKind:    fileplace.WorkRename,
			FileID:      &item.FileID,
			Source: fileplace.PathRef{RootID: fileplace.RootID(item.From.RootID), RootRevision: revision,
				RelativePath: item.From.RelativePath},
			Destination: fileplace.PathRef{RootID: fileplace.RootID(item.To.RootID), RootRevision: revision,
				RelativePath: item.To.RelativePath},
			SourceIdentity: fileplace.FileIdentity{SizeBytes: size},
			Mode:           fileplace.ModeAuto,
			CanMoveFiles:   true,
		})
		if err != nil {
			failure = err
			break
		}
		if placed.Publication == nil || placed.Publication.ID == 0 {
			failure = api.NewProblem(http.StatusServiceUnavailable, "dependency_unavailable")
			break
		}
		if err := b.DB.Write(ctx, func(tx *sql.Tx) error {
			return library.CommitPublication(ctx, tx, library.PublicationLink{
				ReceiptID: placed.Publication.ID, OperationID: operationID, FileID: item.FileID,
				SlotID: library.SlotID(apply.SlotID), RootKey: item.To.RootID,
				RelativePath: item.To.RelativePath, SizeBytes: size,
			})
		}); err != nil {
			failure = err
			break
		}
		applied++
	}
	state := "succeeded"
	if failure != nil {
		state = "failed"
	}
	op := api.Operation{ID: operationID, Revision: 1, State: state, Applied: applied, Total: len(preview.Items)}
	if failure != nil {
		op.Reason = new(placementReason(failure))
	}
	body, _ := json.Marshal(op)
	if err := b.DB.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE library_movie_action
			SET state = ?, result_kind = 'operation', result_body = ?, result_revision = 1, updated_at = strftime('%s','now')
			WHERE installation_id = ? AND operation_kind = 'movie_rename' AND request_id = ?`,
			actionState(state), string(body), installation, requestKey); err != nil {
			return err
		}
		opState := "committed"
		if failure != nil {
			opState = "blocked"
		}
		_, err := tx.ExecContext(ctx, `UPDATE fileplace_file_operation
			SET revision = revision + 1, state = ?, updated_at = strftime('%s','now') WHERE id = ?`, opState, operationID)
		return err
	}); err != nil {
		return api.Operation{}, err
	}
	return op, nil
}

// beginMovieAction rechecks the actor and records the request replay key in the
// caller's transaction. A replay of a completed request returns its retained
// operation instead of running again.
func (s *Server) beginMovieAction(ctx context.Context, tx *sql.Tx, actor auth.Actor, kind, requestID string, titleID, slotID int64, payload string) (string, string, *api.Operation, error) {
	if _, err := actor.Recheck(ctx, storedb.New(tx), auth.RightLibraryManage, time.Now().UTC(), s); err != nil {
		return "", "", nil, err
	}
	var installation string
	if err := tx.QueryRowContext(ctx, `SELECT install_id FROM installation WHERE id = 1`).Scan(&installation); err != nil {
		return "", "", nil, err
	}
	principal, _ := auth.PrincipalFrom(ctx)
	requestKey := actionRequestKey(actor.Credential(), principal.Key(), requestID)
	digest := sha256Hex(payload)
	subjectKind := "credential"
	if actor.Credential() == auth.CredentialLocalBypass {
		subjectKind = "local_bypass"
	}
	var title, slot any
	if titleID > 0 {
		title = titleID
	}
	if slotID > 0 {
		slot = slotID
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO library_movie_action
		(installation_id, subject_kind, subject_id, operation_kind, request_id, payload_digest,
		 title_id, slot_id, revision, state, created_at, updated_at)
		VALUES (?, ?, NULL, ?, ?, ?, ?, ?, 1, 'pending', strftime('%s','now'), strftime('%s','now'))
		ON CONFLICT (installation_id, operation_kind, request_id) DO NOTHING`,
		installation, subjectKind, kind, requestKey, digest, title, slot)
	if err != nil {
		return "", "", nil, err
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return "", "", nil, err
	}
	if rows == 1 {
		return installation, requestKey, nil, nil
	}
	var state, body string
	if err := tx.QueryRowContext(ctx, `SELECT state, COALESCE(result_body, '')
		FROM library_movie_action WHERE installation_id = ? AND operation_kind = ? AND request_id = ?`,
		installation, kind, requestKey).Scan(&state, &body); err != nil {
		return "", "", nil, err
	}
	if state != "complete" || body == "" {
		return "", "", nil, library.ErrEffectConflict
	}
	var op api.Operation
	if err := json.Unmarshal([]byte(body), &op); err != nil {
		return "", "", nil, err
	}
	return installation, requestKey, &op, nil
}

func actionRequestKey(credential, subject, requestID string) string {
	sum := sha256.Sum256([]byte(credential + "|" + subject + "|" + requestID))
	return hex.EncodeToString(sum[:])[:32]
}

func sha256Hex(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func actionState(state string) string {
	if state == "succeeded" {
		return "complete"
	}
	return "failed"
}

// PreviewImport reads the retained selected members of one selection. The
// review denominator is complete and pageable; an identity decision that has
// not started importing is its own review kind, never an accepted import.
func (s *Server) PreviewImport(ctx context.Context, actor auth.Actor, query api.ImportQuery) (api.ImportReviewPage, error) {
	if query.OperationID <= 0 {
		return api.ImportReviewPage{}, api.NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	b := s.backend.Load()
	if b == nil || b.DB == nil {
		return api.ImportReviewPage{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	limit := query.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		return api.ImportReviewPage{}, api.NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	page := api.ImportReviewPage{OperationID: query.OperationID, Revision: 1, Items: []api.ImportReviewItem{}}
	err := b.DB.Read(ctx, func(tx *sql.Tx) error {
		if _, err := actor.Recheck(ctx, storedb.New(tx), auth.RightLibraryManage, time.Now().UTC(), s); err != nil {
			return err
		}
		var one int
		if err := tx.QueryRowContext(ctx, `SELECT 1 FROM selected_work WHERE id = ?`, query.OperationID).Scan(&one); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return api.NewProblem(http.StatusNotFound, "resource_not_found")
			}
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM selected_member WHERE selected_work_id = ?`,
			query.OperationID).Scan(&page.Total); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT m.slot_id, m.ordinal, m.state,
				COALESCE(o.state, ''), COALESCE(o.reason, '')
			FROM selected_member m
			LEFT JOIN download_outcome o ON o.selected_work_id = m.selected_work_id AND o.slot_id = m.slot_id
			WHERE m.selected_work_id = ? AND m.ordinal > ? ORDER BY m.ordinal LIMIT ?`,
			query.OperationID, query.After, limit+1)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var item api.ImportReviewItem
			var outcomeState, reason string
			if err := rows.Scan(&item.SlotID, &item.Ordinal, &item.State, &outcomeState, &reason); err != nil {
				return err
			}
			item.Kind = importReviewKind(outcomeState, reason)
			if reason != "" {
				item.Reason = &reason
			}
			page.Items = append(page.Items, item)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(page.Items) > limit {
			page.Items = page.Items[:limit]
			next := strconv.FormatInt(int64(page.Items[len(page.Items)-1].Ordinal), 10)
			page.NextCursor = &next
		}
		if page.Total > 0 {
			page.Selection = &api.SelectionRef{ID: query.OperationID, Revision: 1, Count: page.Total}
		}
		return nil
	})
	if err != nil {
		return api.ImportReviewPage{}, err
	}
	return page, nil
}

// fullImportReview collects the complete selected denominator so an apply
// never stages only the default page. The cursor is the last ordinal, so a
// non-advancing page ends the loop instead of repeating members.
func (s *Server) fullImportReview(ctx context.Context, actor auth.Actor, operationID int64) (api.ImportReviewPage, error) {
	page, err := s.PreviewImport(ctx, actor, api.ImportQuery{Action: "preview", OperationID: operationID, Limit: 500})
	if err != nil {
		return api.ImportReviewPage{}, err
	}
	items := page.Items
	for page.NextCursor != nil && len(items) < page.Total {
		after, err := strconv.ParseInt(*page.NextCursor, 10, 64)
		if err != nil {
			return api.ImportReviewPage{}, api.NewProblem(http.StatusUnprocessableEntity, "validation_failed")
		}
		next, err := s.PreviewImport(ctx, actor, api.ImportQuery{Action: "preview", OperationID: operationID, After: after, Limit: 500})
		if err != nil {
			return api.ImportReviewPage{}, err
		}
		if len(next.Items) == 0 {
			break
		}
		items = append(items, next.Items...)
		page.NextCursor = next.NextCursor
	}
	if len(items) > page.Total {
		items = items[:page.Total]
	}
	page.Items = items
	page.NextCursor = nil
	return page, nil
}

func importReviewKind(outcomeState, reason string) string {
	switch outcomeState {
	case "imported", "importing":
		return "matched"
	case "removed", "ignored":
		return "removed"
	case "blocked", "failed":
		switch reason {
		case "technical_unknown", "probe_admission_missing", "probe_failed", "file_quality_unknown":
			return "technical_unknown"
		case "multiple_features", "identity_conflict", "target_stale", "fence_conflict", "ordinal_ambiguous", "wrong_client_observation":
			return "conflicting"
		case "orphan_file":
			return "unmatched"
		}
		return "blocked"
	}
	return "unmatched"
}

// ImportCorrection reads exactly one accepted correction by its unique id.
// The original namespace and operation must match; an omission is inspection
// only and never selects a different record.
func (s *Server) ImportCorrection(ctx context.Context, actor auth.Actor, query api.ImportCorrectionQuery) (api.AcceptedCorrection, error) {
	if query.CorrectionID <= 0 || query.OperationID <= 0 || (query.Namespace != "grab" && query.Namespace != "removal") {
		return api.AcceptedCorrection{}, api.NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	b := s.backend.Load()
	if b == nil || b.DB == nil {
		return api.AcceptedCorrection{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	var out api.AcceptedCorrection
	err := b.DB.Read(ctx, func(tx *sql.Tx) error {
		if _, err := actor.Recheck(ctx, storedb.New(tx), auth.RightLibraryManage, time.Now().UTC(), s); err != nil {
			return err
		}
		if err := operationExists(ctx, tx, query.Namespace, query.OperationID); err != nil {
			return err
		}
		var namespace, state string
		if err := tx.QueryRowContext(ctx, `SELECT id, namespace, operation_id, member_denominator, state
			FROM grab_correction WHERE id = ?`, query.CorrectionID).
			Scan(&out.ID, &namespace, &out.OperationID, &out.MemberDenominator, &state); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return api.NewProblem(http.StatusNotFound, "resource_not_found")
			}
			return err
		}
		if namespace != query.Namespace || out.OperationID != query.OperationID {
			return api.NewProblem(http.StatusNotFound, "resource_not_found")
		}
		out.Namespace, out.State = namespace, state
		rows, err := tx.QueryContext(ctx, `SELECT slot_id, outcome, check_evidence
			FROM grab_correction_member WHERE correction_id = ? ORDER BY ordinal`, out.ID)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		out.Members = []api.ImportCorrectionMember{}
		for rows.Next() {
			var member api.ImportCorrectionMember
			if err := rows.Scan(&member.SlotID, &member.Outcome, &member.Evidence); err != nil {
				return err
			}
			out.Members = append(out.Members, member)
		}
		return rows.Err()
	})
	if err != nil {
		return api.AcceptedCorrection{}, err
	}
	return out, nil
}

func operationExists(ctx context.Context, tx *sql.Tx, namespace string, id int64) error {
	var one int
	var table string
	switch namespace {
	case "grab":
		table = "grab_intent"
	case "removal":
		table = "grab_removal"
	default:
		return api.NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM `+table+` WHERE id = ?`, id).Scan(&one); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return api.NewProblem(http.StatusNotFound, "resource_not_found")
		}
		return err
	}
	return nil
}

// ApplyImport rechecks the actor, records the replay key and persists one
// accepted step per selected member. Physical delivery of the downloaded
// artifact remains the queue owner's effect; no pending operation is the only
// recorded outcome.
func (s *Server) ApplyImport(ctx context.Context, actor auth.Actor, apply api.ImportApply) (api.Operation, error) {
	if apply.SelectionID <= 0 || apply.SelectionRevision <= 0 || apply.ExpectedRevision <= 0 || apply.RequestID == "" {
		return api.Operation{}, api.NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	b := s.backend.Load()
	if b == nil || b.DB == nil {
		return api.Operation{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	page, err := s.fullImportReview(ctx, actor, apply.OperationID)
	if err != nil {
		return api.Operation{}, err
	}
	if page.Selection == nil || page.Selection.ID != apply.SelectionID || page.Selection.Revision != apply.SelectionRevision ||
		apply.ExpectedRevision != page.Revision {
		return api.Operation{}, api.NewProblem(http.StatusConflict, "preview_stale")
	}
	payload := fmt.Sprintf("import|%d|%d|%d|%d", apply.OperationID, apply.SelectionID, apply.SelectionRevision, apply.ExpectedRevision)
	var operationID int64
	var installation, requestKey string
	var accepted api.Operation
	var replay *api.Operation
	if err := b.DB.Write(ctx, func(tx *sql.Tx) error {
		inst, key, existing, err := s.beginMovieAction(ctx, tx, actor, "movie_import", apply.RequestID, 0, 0, payload)
		if err != nil {
			return err
		}
		if existing != nil {
			replay = existing
			return nil
		}
		installation, requestKey = inst, key
		res, err := tx.ExecContext(ctx, `INSERT INTO fileplace_file_operation
			(revision, work_kind, state, authority_id, source_root, source_path, destination_root, destination_path, created_at, updated_at)
			VALUES (1, 'import', 'accepted', 0, 'selected', ?, '', 'pending', strftime('%s','now'), strftime('%s','now'))`,
			strconv.FormatInt(apply.SelectionID, 10))
		if err != nil {
			return err
		}
		operationID, err = res.LastInsertId()
		if err != nil {
			return err
		}
		for i, item := range page.Items {
			input := sha256Hex(fmt.Sprintf("selected|%d|%d|%d", apply.SelectionID, item.SlotID, item.Ordinal))
			if _, err := tx.ExecContext(ctx, `INSERT INTO fileplace_effect_step
				(operation_id, ordinal, revision, kind, state, authority_id, source_path, input_sha256)
				VALUES (?, ?, 1, 'stage', 'accepted', 0, ?, ?)`,
				operationID, i+1, fmt.Sprintf("selected/%d/%d", apply.SelectionID, item.SlotID), input); err != nil {
				return err
			}
		}
		accepted = api.Operation{ID: operationID, Revision: 1, State: "running", Total: page.Total}
		body, _ := json.Marshal(accepted)
		_, err = tx.ExecContext(ctx, `UPDATE library_movie_action
			SET state = 'complete', result_kind = 'operation', result_body = ?, result_revision = 1, updated_at = strftime('%s','now')
			WHERE installation_id = ? AND operation_kind = 'movie_import' AND request_id = ?`,
			string(body), installation, requestKey)
		return err
	}); err != nil {
		return api.Operation{}, err
	}
	if replay != nil {
		return *replay, nil
	}
	return accepted, nil
}

// NamingSettings composes the read-only naming view. Synthetic examples copy no
// source path or extension; a current folder example requires the real
// association and never invents a child filename.
func (s *Server) NamingSettings(ctx context.Context, _ auth.Actor, query api.NamingQuery) (api.NamingView, error) {
	b := s.backend.Load()
	if b == nil || b.DB == nil {
		return api.NamingView{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	var cfg naming.NamingConfig
	var slotLanguage string
	var titleName sql.NullString
	var year sql.NullInt64
	var titleRevision int64
	var quality string
	var folder string
	pairingValid := query.TitleID >= 0 && query.SlotID >= 0 && (query.TitleID == 0) == (query.SlotID == 0)
	factsRequested := pairingValid && query.TitleID != 0
	if query.RootID == "" && b.Roots != nil {
		if root, ok := b.Roots.Default(); ok {
			query.RootID = string(root)
		}
	}
	if query.RootID == "" {
		factsRequested = false
	}
	cfgFailed := false
	if err := b.DB.Read(ctx, func(tx *sql.Tx) error {
		var err error
		cfg, err = naming.ReadConfig(ctx, tx)
		if err != nil {
			cfgFailed = true
			return err
		}
		if !factsRequested {
			return nil
		}
		if err := tx.QueryRowContext(ctx, `SELECT naming_language FROM slot WHERE id = ? AND title_id = ?`,
			query.SlotID, query.TitleID).Scan(&slotLanguage); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT name, year, revision FROM title WHERE id = ? AND kind = 'movie'`, query.TitleID).
			Scan(&titleName, &year, &titleRevision); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(quality, '') FROM file WHERE slot_id = ? ORDER BY id LIMIT 1`,
			query.SlotID).Scan(&quality); err != nil {
			return err
		}
		var relative string
		if err := tx.QueryRowContext(ctx, `SELECT relative_path FROM file WHERE slot_id = ? AND root_key = ? ORDER BY id LIMIT 1`,
			query.SlotID, query.RootID).Scan(&relative); err == nil {
			folder = filepath.ToSlash(filepath.Dir(relative))
		}
		return nil
	}); err != nil {
		if cfgFailed {
			return api.NamingView{}, api.NewProblem(http.StatusServiceUnavailable, "dependency_unavailable")
		}
		if errors.Is(err, sql.ErrNoRows) {
			return api.NamingView{}, api.NewProblem(http.StatusNotFound, "resource_not_found")
		}
		return api.NamingView{}, err
	}
	out := api.NamingView{Config: cfg, ReadOnly: true, Examples: []api.NamingExample{}}
	if b.Roots == nil {
		return api.NamingView{}, api.NewProblem(http.StatusServiceUnavailable, "dependency_unavailable")
	}
	if query.RootID == "" {
		root, ok := b.Roots.Default()
		if !ok {
			reason := "root_required"
			out.UnavailableReason = &reason
			return out, nil
		}
		query.RootID = string(root)
	}
	_, revision, ok := b.Roots.Lookup(fileplace.RootID(query.RootID))
	if !ok {
		return api.NamingView{}, api.NewProblem(http.StatusNotFound, "resource_not_found")
	}
	observation, err := b.Roots.ObserveRoot(ctx, fileplace.RootID(query.RootID))
	if err != nil || observation.State != "available" || observation.Revision != revision {
		reason := "root_unavailable"
		out.UnavailableReason = &reason
		return out, nil
	}
	rootID := query.RootID
	out.RootID, out.RootRevision = &rootID, &revision
	if query.TitleID < 0 || query.SlotID < 0 || (query.TitleID == 0) != (query.SlotID == 0) {
		return api.NamingView{}, api.NewProblem(http.StatusBadRequest, "query_invalid")
	}
	if query.TitleID != 0 {
		titleID, slotID := query.TitleID, query.SlotID
		out.TitleID, out.SlotID, out.NamingLanguage = &titleID, &slotID, &slotLanguage
		factsRevision := titleRevision
		if factsRevision < 1 {
			factsRevision = 1
		}
		out.FactsRevision = &factsRevision
		input := naming.MovieInput{NamingLanguage: slotLanguage}
		if titleName.Valid {
			input.Title = metadata.Fact[string]{State: metadata.FactKnown, Value: titleName.String}
		}
		if year.Valid {
			input.Year = metadata.Fact[int32]{State: metadata.FactKnown, Value: int32(year.Int64)}
		}
		if quality != "" {
			input.Quality = metadata.Fact[parse.Quality]{State: metadata.FactKnown,
				Value: parse.Quality{Code: quality, Revision: parse.Revision{Version: 1}}}
		}
		if folder != "" {
			// The contextual path is the real current association, validated
			// folder-only; it is never joined to the rendered component.
			if relative, err := b.Roots.ResolveMovieFolderPreview(ctx, fileplace.RootID(query.RootID), revision, folder, cfg.Revision); err == nil {
				folder = relative
			} else {
				folder = ""
			}
		}
		if tpl, err := naming.CompileMovie(naming.MovieFolder, cfg.Movie.Folder); err == nil {
			if rendered, err := tpl.Render(input); err == nil {
				example := api.NamingExample{Field: naming.MovieFolder, Basis: "current",
					ConfigRevision: cfg.Revision, RootRevision: observation.Revision, Component: rendered.Component}
				if folder != "" {
					example.RelativePath = &folder
				}
				out.Examples = append(out.Examples, example)
			}
		}
		if tpl, err := naming.CompileMovie(naming.MovieFile, cfg.Movie.File); err == nil {
			if rendered, err := tpl.Render(input); err == nil {
				out.Examples = append(out.Examples, api.NamingExample{Field: naming.MovieFile, Basis: "current",
					ConfigRevision: cfg.Revision, RootRevision: observation.Revision, Component: rendered.Component})
			}
		}
		return out, nil
	}
	synthetic := naming.MovieInput{
		NamingLanguage: "en",
		Title:          metadata.Fact[string]{State: metadata.FactKnown, Value: "Example Movie"},
		Year:           metadata.Fact[int32]{State: metadata.FactKnown, Value: 2026},
		Quality:        metadata.Fact[parse.Quality]{State: metadata.FactKnown, Value: parse.Quality{Code: "webdl-1080p", Revision: parse.Revision{Version: 1}}},
	}
	for _, entry := range []struct {
		field naming.MovieField
		text  string
	}{{naming.MovieFile, cfg.Movie.File}, {naming.MovieFolder, cfg.Movie.Folder}} {
		tpl, err := naming.CompileMovie(entry.field, entry.text)
		if err != nil {
			continue
		}
		rendered, err := tpl.Render(synthetic)
		if err != nil {
			continue
		}
		out.Examples = append(out.Examples, api.NamingExample{Field: entry.field, Basis: "synthetic",
			ConfigRevision: cfg.Revision, RootRevision: observation.Revision, Component: rendered.Component})
	}
	return out, nil
}

func validExtension(ext string) bool {
	if len(ext) < 2 || len(ext) > 17 {
		return false
	}
	for _, r := range ext[1:] {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}

func apiIndexerSettings(setting indexer.RSSSetting) api.IndexerSettings {
	return api.IndexerSettingsOf(setting)
}

// RelinkIdentity replaces the account of one retained binding, or
// reactivates it, through the same identity writer UnbindIdentity uses.
func (s *Server) RelinkIdentity(ctx context.Context, actor auth.Actor, id int64, in auth.ProviderRelink) (auth.Binding, error) {
	store, err := s.identityStore()
	if err != nil {
		return auth.Binding{}, err
	}
	binding, _, err := store.Relink(ctx, actor, id, in, s)
	return binding, err
}

// ObserveIdentity reads the bounded current observation of one binding.
func (s *Server) ObserveIdentity(ctx context.Context, bindingID int64, limit int) (auth.BindingObservation, error) {
	store, err := s.identityStore()
	if err != nil {
		return auth.BindingObservation{}, err
	}
	return store.Observe(ctx, bindingID, limit)
}

// GetIdentityForward reads the saved forward-trust row, if one exists.
func (s *Server) GetIdentityForward(ctx context.Context) (auth.ForwardConfig, bool, error) {
	store, err := s.identityStore()
	if err != nil {
		return auth.ForwardConfig{}, false, err
	}
	return store.GetForwardConfig(ctx)
}

// ConfigureIdentityForward saves the forward-trust row through the same
// identity writer the providers use.
func (s *Server) ConfigureIdentityForward(ctx context.Context, actor auth.Actor, in auth.ForwardConfigure) (auth.ForwardConfig, error) {
	store, err := s.identityStore()
	if err != nil {
		return auth.ForwardConfig{}, err
	}
	cfg, _, err := store.ConfigureForward(ctx, actor, in, s)
	return cfg, err
}

// BindForwardIdentity creates one explicit forward-only binding.
func (s *Server) BindForwardIdentity(ctx context.Context, actor auth.Actor, in auth.ForwardBind) (auth.Binding, error) {
	store, err := s.identityStore()
	if err != nil {
		return auth.Binding{}, err
	}
	binding, _, err := store.BindForward(ctx, actor, in, s)
	return binding, err
}
