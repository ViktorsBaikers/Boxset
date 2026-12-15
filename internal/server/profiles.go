package server

// The bounded current-Admin runtime profiles (C10): fixed snapshot routes
// (heap, allocs, goroutine, block, mutex) with an empty query, and one fixed
// CPU route (profile) carrying exactly one canonical seconds value in 1..30.
// One global collector owns every collection: a second request is refused
// busy, and a timed-out or cancelled request never frees the slot early —
// the worker releases it only when the collection has actually joined. The
// route deadline the guard armed cannot cover a 30s CPU collection plus its
// delivery, so the handler re-arms a 10s write deadline at delivery. Current
// Admin authority is rechecked before admission, during CPU collection at
// bounded intervals, and again before any byte is delivered; revocation or
// draining withholds the profile whole. No DefaultServeMux handler, index,
// cmdline, trace, symbol, debug or custom profile is reachable, sampling
// rates are never touched, and argv/env/secrets never enter the response.

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"runtime/pprof"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

const (
	profileMaxBytes       = 16 << 20
	profileSnapshotWait   = 2 * time.Second
	profileWriteWait      = 10 * time.Second
	profileRevalidateWait = time.Second
)

var (
	errProfileBusy     = errors.New("server: profile collector busy")
	errProfileTooLarge = errors.New("server: profile exceeds its bound")
	errProfileRevoked  = errors.New("server: profile authority revoked")
)

// profileRouteNames are the fixed C10 route segments, in declaration order.
var profileRouteNames = []string{"heap", "allocs", "goroutine", "block", "mutex", "profile"}

func profileRouteName(pattern string) string {
	if i := strings.LastIndex(pattern, "/"); i >= 0 {
		return pattern[i+1:]
	}
	return pattern
}

// boundedProfileWriter refuses a write that would pass the response cap, so
// an oversize collection is discarded whole instead of truncated into a
// misleading partial profile.
type boundedProfileWriter struct {
	buf bytes.Buffer
	err error
}

func (w *boundedProfileWriter) Write(p []byte) (int, error) {
	if w.buf.Len()+len(p) > profileMaxBytes {
		w.err = errProfileTooLarge
		return 0, w.err
	}
	return w.buf.Write(p)
}

// profileCollector is the one collection slot. snapshot and cpu are seams:
// the defaults drive runtime/pprof, and a test may substitute a collector
// that blocks so the slot-retention proof can observe a timed-out request.
type profileCollector struct {
	mu       sync.Mutex
	busy     bool
	snapshot func(name string) ([]byte, error)
	cpu      func(ctx context.Context, seconds int, stillValid func() bool) ([]byte, error)
}

func newProfileCollector() *profileCollector {
	return &profileCollector{snapshot: collectSnapshotProfile, cpu: collectCPUProfile}
}

type profileResult struct {
	body []byte
	err  error
}

// acquire takes the one slot and starts the worker. The worker runs on a
// context the request does not own: cancelling it asks a CPU collection to
// stop, but the slot is released only when the worker has joined, never by
// the handler that gave up waiting.
func (c *profileCollector) acquire(ctx context.Context, name string, seconds int, stillValid func() bool) (<-chan profileResult, context.CancelFunc, bool) {
	c.mu.Lock()
	if c.busy {
		c.mu.Unlock()
		return nil, nil, false
	}
	c.busy = true
	c.mu.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan profileResult, 1)
	go func() {
		var body []byte
		var err error
		if name == "profile" {
			body, err = c.cpu(ctx, seconds, stillValid)
		} else {
			body, err = c.snapshot(name)
		}
		if err == nil && ctx.Err() != nil {
			err = errProfileRevoked
		}
		// The collection has joined: release the slot, then hand the
		// result to whoever is still waiting for it.
		c.mu.Lock()
		c.busy = false
		c.mu.Unlock()
		done <- profileResult{body: body, err: err}
	}()
	return done, cancel, true
}

func (c *profileCollector) inUse() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.busy
}

func collectSnapshotProfile(name string) ([]byte, error) {
	lookup := pprof.Lookup(name)
	if lookup == nil {
		return nil, errors.New("server: unknown profile")
	}
	w := &boundedProfileWriter{}
	if err := lookup.WriteTo(w, 0); err != nil {
		return nil, err
	}
	return w.buf.Bytes(), nil
}

func collectCPUProfile(ctx context.Context, seconds int, stillValid func() bool) ([]byte, error) {
	w := &boundedProfileWriter{}
	if err := pprof.StartCPUProfile(w); err != nil {
		return nil, errProfileBusy
	}
	deadline := time.NewTimer(time.Duration(seconds) * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(profileRevalidateWait)
	defer tick.Stop()
	var err error
loop:
	for {
		select {
		case <-ctx.Done():
			err = ctx.Err()
			break loop
		case <-deadline.C:
			break loop
		case <-tick.C:
			if stillValid != nil && !stillValid() {
				err = errProfileRevoked
				break loop
			}
		}
	}
	// Stop flushes the final profile bytes into the buffer; read them only
	// after the collection has joined, never through a deferred stop.
	pprof.StopCPUProfile()
	if w.err != nil {
		return nil, w.err
	}
	if err != nil {
		return nil, err
	}
	return w.buf.Bytes(), nil
}

// profileAdmin is the current-Admin predicate the tasks surface established:
// the actor rechecked in a read snapshot must hold both the management floor
// and the accounts right. A read key holds neither accounts:manage nor a
// persistent subject, so it never profiles.
func (s *Server) profileAdmin(ctx context.Context, b *Backend) error {
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return auth.ErrForbidden
	}
	return b.DB.Read(ctx, func(tx *sql.Tx) error {
		p, err := actor.Recheck(ctx, storedb.New(tx), auth.RightProvidersManage, time.Now().UTC(), s)
		if err != nil {
			return err
		}
		if !p.Has(auth.RightAccountsManage) {
			return auth.ErrForbidden
		}
		return nil
	})
}

func profileProblem(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, auth.ErrForbidden), errors.Is(err, auth.ErrSessionInvalid), errors.Is(err, errProfileRevoked):
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, "profile_forbidden"), nil)
	case errors.Is(err, errProfileTooLarge):
		api.WriteProblem(w, api.NewProblem(http.StatusRequestEntityTooLarge, "profile_too_large"), nil)
	case errors.Is(err, errProfileBusy):
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, "profile_busy"), retryAfter(2))
	default:
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, "profile_unavailable"), nil)
	}
}

// runtimeProfile serves one fixed profile route. The guard required
// accounts:manage; this handler rechecks current Admin authority before
// admission, during CPU collection and before delivery, and refuses HEAD
// and every other method before any collection starts.
func (s *Server) runtimeProfile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		api.WriteProblem(w, api.NewProblem(http.StatusMethodNotAllowed, "method_not_allowed"), nil)
		return
	}
	name := profileRouteName(r.Pattern)
	seconds := 0
	if name == "profile" {
		query, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil || len(query) != 1 || len(query["seconds"]) != 1 {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, "profile_invalid"), nil)
			return
		}
		n, err := strconv.Atoi(query.Get("seconds"))
		if err != nil || n < 1 || n > 30 || r.URL.RawQuery != "seconds="+strconv.Itoa(n) {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, "profile_invalid"), nil)
			return
		}
		seconds = n
	} else if r.URL.RawQuery != "" {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, "profile_invalid"), nil)
		return
	}
	b := s.backend.Load()
	if b == nil || b.DB == nil || s.profiles == nil {
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, "profile_unavailable"), nil)
		return
	}
	if s.currentState() != Ready {
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, "draining"), retryAfter(5))
		return
	}
	if err := s.profileAdmin(r.Context(), b); err != nil {
		if errors.Is(err, auth.ErrForbidden) || errors.Is(err, auth.ErrSessionInvalid) {
			api.WriteProblem(w, api.NewProblem(http.StatusForbidden, "profile_forbidden"), nil)
			return
		}
		api.WriteProblem(w, api.NewProblem(http.StatusInternalServerError, "internal_error"), nil)
		return
	}
	stillValid := func() bool {
		if s.currentState() != Ready {
			return false
		}
		ctx, cancel := context.WithTimeout(context.Background(), profileRevalidateWait)
		defer cancel()
		return s.profileAdmin(ctx, b) == nil
	}
	workerCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done, stop, ok := s.profiles.acquire(workerCtx, name, seconds, stillValid)
	if !ok {
		profileProblem(w, errProfileBusy)
		return
	}
	defer stop()
	deliver := func(result profileResult) {
		if result.err != nil {
			if errors.Is(result.err, context.Canceled) {
				profileProblem(w, errProfileRevoked)
				return
			}
			profileProblem(w, result.err)
			return
		}
		if s.currentState() != Ready {
			api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, "draining"), retryAfter(5))
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), profileRevalidateWait)
		err := s.profileAdmin(ctx, b)
		cancel()
		if err != nil {
			profileProblem(w, err)
			return
		}
		if len(result.body) == 0 || len(result.body) > profileMaxBytes {
			profileProblem(w, errProfileTooLarge)
			return
		}
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(profileWriteWait))
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", `attachment; filename="boxset-`+name+`-profile.pprof"`)
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Length", strconv.Itoa(len(result.body)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(result.body)
	}
	var timeout <-chan time.Time
	if name != "profile" {
		timeout = time.After(profileSnapshotWait)
	}
	select {
	case <-r.Context().Done():
		stop()
		return
	case result := <-done:
		deliver(result)
	case <-timeout:
		profileProblem(w, errProfileBusy)
		return
	}
}
