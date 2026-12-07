// Package server is Boxset's HTTP surface. It answers the public liveness
// route from the moment its listener starts, in every lifecycle state, the
// public web shell under the runtime base and, once the store is attached,
// the native API behind the route guard.
package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"runtime/debug"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/bounded"
	"github.com/ViktorsBaikers/Boxset/internal/decision"
	"github.com/ViktorsBaikers/Boxset/internal/events"
	"github.com/ViktorsBaikers/Boxset/internal/indexer"
	"github.com/ViktorsBaikers/Boxset/internal/jobs"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/metadata"
	"github.com/ViktorsBaikers/Boxset/internal/profile"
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
	// Hub is the installation's one event hub. Nil until the effects composition
	// attaches it.
	Hub *events.Hub
	// Library is the canonical title/slot owner the movie operations call.
	Library *library.Library
	// Metadata is the installation's one provider client.
	Metadata *metadata.Client
	// Indexer is the installation's configured source owner.
	Indexer *indexer.Source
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
	routeDeadline time.Duration
	// retainedLog, retainedCache and retainedReplay are the benchfill fixture's
	// own full-cap collections, kept here so they stay reachable for the process
	// lifetime; every other build leaves them nil. No status or metrics reader may
	// touch them while they are held: reading a bounded collection drops what has
	// aged out, so the replay ring would report 0 B at a sample taken after its
	// five-minute age while its whole cap is still retained.
	retainedLog    *bounded.Ring
	retainedCache  *bounded.Cache
	retainedReplay *bounded.Ring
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
	s := &Server{started: time.Now(), throttle: newThrottle(), loginThrottle: newThrottle(), base: sh.base, cop: http.NewCrossOriginProtection(), admission: newAdmission(), routeDeadline: routeDeadline}
	s.state.Store(Starting)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ping", s.ping)
	routes := map[string]api.Route{"GET /ping": {Pattern: "GET /ping", Class: api.ClassPublicDoc}}
	for _, p := range sh.register(mux) {
		routes[p] = api.Route{Pattern: p, Class: api.ClassPublicDoc}
	}
	_, apiRoutes := api.New(mux, s)
	for _, r := range apiRoutes {
		routes[r.Pattern] = r
	}
	s.http = &http.Server{
		Handler:           withSecurityHeaders(stripBase(sh.base, compress(s.guard(mux, routes)))),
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

// ListJobs is the jobs read model behind GET /api/v1/system/jobs: it reads the
// rows the runtime owns and decides nothing, because the guard already required
// the route's right.
func (s *Server) ListJobs(ctx context.Context, q jobs.Query) (jobs.Page, error) {
	b := s.backend.Load()
	if b == nil || b.Jobs == nil {
		return jobs.Page{}, errors.New("server: not attached")
	}
	return b.Jobs.List(ctx, q)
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
		APIPath: in.APIPath, APIKey: in.APIKey, Enabled: in.Enabled,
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
	out := api.IndexerCapability{Protocol: caps.Protocol, Representation: caps.Representation, PageLimit: caps.PageLimit}
	for _, mode := range caps.SearchModes {
		if mode.State == "supported" {
			out.SearchModes = append(out.SearchModes, mode.Mode)
		}
	}
	return out, apiIndexerStatus(status), nil
}

// PullIndexers imports one Prowlarr answer.
func (s *Server) PullIndexers(ctx context.Context, in api.IndexerPull) (api.IndexerPullResult, error) {
	b := s.backend.Load()
	if b == nil || b.Indexer == nil {
		return api.IndexerPullResult{}, api.NewProblem(503, "recovering")
	}
	pulled, err := b.Indexer.Pull(ctx, indexer.PullRequest{BaseURL: in.BaseURL, APIKey: in.APIKey})
	if err != nil {
		return api.IndexerPullResult{}, err
	}
	out := api.IndexerPullResult{Added: pulled.Added, Skipped: pulled.Skipped}
	for _, item := range pulled.Sources {
		out.Sources = append(out.Sources, apiIndexer(item))
		b.publishIndexers(int64(item.ID), "created")
	}
	return out, nil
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

func apiIndexer(item indexer.Indexer) api.Indexer {
	return api.Indexer{
		ID: int64(item.ID), Key: item.Key, Name: item.Name, Kind: item.Kind, BaseURL: item.BaseURL,
		APIPath: item.APIPath, Masked: item.Masked, Unreadable: item.Unreadable, Enabled: item.Enabled, Priority: item.Priority,
		ConfigRevision: item.ConfigRevision, CapabilityRevision: item.CapabilityRevision,
		APILimit: item.APILimit, APIWindowSeconds: item.APIWindowSeconds,
		GrabLimit: item.GrabLimit, GrabWindowSeconds: item.GrabWindowSeconds,
	}
}

func apiIndexerStatus(status indexer.Status) api.IndexerStatus {
	return api.IndexerStatus{
		State: status.State, Reason: status.Reason, ConfigRevision: status.ConfigRevision,
		CapabilityRevision: status.CapabilityRevision, LastTestAt: status.LastTestAt, Revision: status.Revision,
	}
}

func apiIndexerSettings(setting indexer.RSSSetting) api.IndexerSettings {
	clamped, enabled := indexer.RSSMinutes(setting.Minutes)
	return api.IndexerSettings{
		Fields: []api.IndexerField{
			{Name: "key", Label: "Key", Kind: "text", Required: true},
			{Name: "name", Label: "Name", Kind: "text", Required: true},
			{Name: "kind", Label: "Kind", Kind: "text", Required: true},
			{Name: "baseUrl", Label: "Base URL", Kind: "text", Required: true},
			{Name: "apiPath", Label: "API path", Kind: "text"},
			{Name: "apiKey", Label: "API key", Kind: "secret"},
			{Name: "enabled", Label: "Enabled", Kind: "boolean"},
			{Name: "apiLimit", Label: "API limit", Kind: "number", Required: true},
			{Name: "apiWindowSeconds", Label: "API window", Kind: "number", Required: true},
			{Name: "grabLimit", Label: "Grab limit", Kind: "number", Required: true},
			{Name: "grabWindowSeconds", Label: "Grab window", Kind: "number", Required: true},
		},
		RSS: api.IndexerRSS{Minutes: setting.Minutes, Clamped: clamped, Enabled: enabled, Revision: setting.Revision},
	}
}
