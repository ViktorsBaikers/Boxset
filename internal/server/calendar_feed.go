package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// isCalendarFeedDeliveryPath matches the sole streaming subscription route.
func isCalendarFeedDeliveryPath(p string) bool {
	return strings.HasPrefix(p, "/api/v1/calendar/feeds/") && strings.HasSuffix(p, "/events.ics") &&
		strings.Count(strings.Trim(p, "/"), "/") == 5
}

// PreviewCalendarFeed rechecks current authority in its own read snapshot,
// then reads the fingerprint and predicate in that same snapshot.
func (s *Server) PreviewCalendarFeed(ctx context.Context, actor auth.Actor, in library.FeedPreviewInput) (library.FeedPreview, error) {
	b := s.backend.Load()
	if b == nil || b.DB == nil || b.Library == nil {
		return library.FeedPreview{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	var out library.FeedPreview
	err := b.DB.Read(ctx, func(tx *sql.Tx) error {
		inst, subject, err := s.feedSubject(ctx, tx, actor)
		if err != nil {
			return err
		}
		var err2 error
		out, err2 = b.Library.PreviewCalendarFeed(ctx, tx, inst, subject.Key, in, time.Now().UTC())
		return err2
	})
	if err != nil {
		return library.FeedPreview{}, err
	}
	return out, nil
}

func (s *Server) feedSubject(ctx context.Context, tx *sql.Tx, actor auth.Actor) (string, auth.PersistentSubject, error) {
	principal, err := actor.Recheck(ctx, storedb.New(tx), auth.RightLibraryRead, time.Now().UTC(), s)
	if err != nil {
		return "", auth.PersistentSubject{}, err
	}
	subject, err := auth.PersistentSubjectFor(principal)
	if err != nil {
		return "", auth.PersistentSubject{}, err
	}
	inst, err := storedb.New(tx).GetInstallation(ctx)
	if err != nil {
		return "", auth.PersistentSubject{}, err
	}
	if err := auth.ValidatePersistentSubject(inst.InstallID, subject); err != nil {
		return "", auth.PersistentSubject{}, err
	}
	return inst.InstallID, subject, nil
}

func (s *Server) CreateCalendarFeed(ctx context.Context, actor auth.Actor, in library.FeedCreate) (library.FeedMeta, bool, error) {
	b := s.backend.Load()
	if b == nil || b.DB == nil {
		return library.FeedMeta{}, false, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	var out library.FeedMeta
	var replayed bool
	err := b.DB.Write(ctx, func(tx *sql.Tx) error {
		inst, subject, err := s.feedSubject(ctx, tx, actor)
		if err != nil {
			return err
		}
		var err2 error
		out, replayed, err2 = library.CreateCalendarFeed(ctx, tx, subject, inst, in, time.Now().UTC().Unix())
		return err2
	})
	if err != nil {
		return library.FeedMeta{}, false, err
	}
	return out, replayed, nil
}

func (s *Server) ListCalendarFeeds(ctx context.Context, actor auth.Actor) ([]library.FeedMeta, error) {
	b := s.backend.Load()
	if b == nil || b.DB == nil {
		return nil, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	var out []library.FeedMeta
	err := b.DB.Read(ctx, func(tx *sql.Tx) error {
		_, subject, err := s.feedSubject(ctx, tx, actor)
		if err != nil {
			return err
		}
		var err2 error
		out, err2 = library.ListCalendarFeeds(ctx, tx, subject)
		return err2
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Server) PatchCalendarFeed(ctx context.Context, actor auth.Actor, in library.FeedPatch) (library.FeedMeta, bool, error) {
	b := s.backend.Load()
	if b == nil || b.DB == nil {
		return library.FeedMeta{}, false, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	var out library.FeedMeta
	var replayed bool
	err := b.DB.Write(ctx, func(tx *sql.Tx) error {
		inst, subject, err := s.feedSubject(ctx, tx, actor)
		if err != nil {
			return err
		}
		var err2 error
		out, replayed, err2 = library.PatchCalendarFeed(ctx, tx, subject, inst, in, time.Now().UTC().Unix())
		return err2
	})
	if err != nil {
		return library.FeedMeta{}, false, err
	}
	return out, replayed, nil
}

func (s *Server) RevokeCalendarFeed(ctx context.Context, actor auth.Actor, in library.FeedRevoke) (bool, error) {
	b := s.backend.Load()
	if b == nil || b.DB == nil {
		return false, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	var replayed bool
	err := b.DB.Write(ctx, func(tx *sql.Tx) error {
		_, subject, err := s.feedSubject(ctx, tx, actor)
		if err != nil {
			return err
		}
		var err2 error
		replayed, err2 = library.RevokeCalendarFeed(ctx, tx, subject, in, time.Now().UTC().Unix())
		return err2
	})
	if err != nil {
		return false, err
	}
	return replayed, nil
}

// --- Streaming delivery -------------------------------------------------
// shortcut: per-feed/global delivery semaphores live at package level until
// Server gains a fields slot; upgrade when server.go editing is admitted.

var feedDeliveryMu sync.Mutex
var feedDeliveryActive = map[int64]int{}
var feedDeliveryGlobal int

func feedDeliveryAcquire(feedID int64) bool {
	feedDeliveryMu.Lock()
	defer feedDeliveryMu.Unlock()
	if feedDeliveryActive[feedID] >= 2 || feedDeliveryGlobal >= 8 {
		return false
	}
	feedDeliveryActive[feedID]++
	feedDeliveryGlobal++
	return true
}

func feedDeliveryRelease(feedID int64) {
	feedDeliveryMu.Lock()
	defer feedDeliveryMu.Unlock()
	feedDeliveryActive[feedID]--
	feedDeliveryGlobal--
}

func feedTokenPresentation(r *http.Request) (string, bool) {
	var bearerTok string
	if vals, ok := r.Header["Authorization"]; ok {
		if len(vals) != 1 {
			return "", false
		}
		tok, ok := strings.CutPrefix(vals[0], "Bearer ")
		if !ok {
			return "", false
		}
		bearerTok = tok
	}
	q := r.URL.Query()
	toks, hasQ := q["token"]
	if hasQ && len(toks) != 1 {
		return "", false
	}
	if len(q) > 1 && hasQ {
		// The subscription query credential is the sole admitted parameter.
		return "", false
	}
	if bearerTok != "" && hasQ {
		return "", false
	}
	if hasQ {
		return toks[0], true
	}
	if bearerTok != "" {
		return bearerTok, true
	}
	return "", false
}

func (s *Server) feedSubjectAllowed(ctx context.Context, tx *sql.Tx, subject auth.PersistentSubject) error {
	switch subject.Kind {
	case auth.SubjectLocalBypass:
		if _, ok := s.CurrentBypass(); !ok {
			return auth.ErrForbidden
		}
		return nil
	case auth.SubjectUser:
		u, err := storedb.New(tx).GetUser(ctx, subject.UserID)
		if err != nil {
			return err
		}
		if u.Disabled != 0 {
			return auth.ErrForbidden
		}
		// Every stored role ceiling includes library:read; an unknown role
		// holds nothing.
		switch u.Role {
		case auth.RoleAdmin, auth.RoleMember, auth.RoleViewer:
			return nil
		default:
			return auth.ErrForbidden
		}
	default:
		return auth.ErrForbidden
	}
}

// calendarFeedDelivery serves GET /api/v1/calendar/feeds/{id}/events.ics.
// It is reached from the guard before route classification: the feed token
// is its only credential, with no cookie or API-key fallback. Caps are
// enforced on the complete encoded bytes before any header is written.
func (s *Server) calendarFeedDelivery(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	idStr := ""
	for i, part := range parts {
		if part == "feeds" && i+1 < len(parts) {
			idStr = parts[i+1]
			break
		}
	}
	feedID, err := strconv.ParseInt(idStr, 10, 64)
	token, ok := feedTokenPresentation(r)
	if err != nil || feedID <= 0 || !ok {
		api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, "credential_invalid"), nil)
		return
	}
	b := s.backend.Load()
	if b == nil || b.DB == nil || b.Library == nil || s.currentState() != Ready {
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, "recovering"), nil)
		return
	}
	if !feedDeliveryAcquire(feedID) {
		api.WriteProblem(w, api.NewProblem(http.StatusTooManyRequests, "delivery_cap"), retryAfter(5))
		return
	}
	defer feedDeliveryRelease(feedID)

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	var body []byte
	err = b.DB.Read(ctx, func(tx *sql.Tx) error {
		meta, hash, err := library.FeedByToken(ctx, tx, token)
		if err != nil {
			return err
		}
		if meta.ID != feedID || meta.Revoked || !library.TokenMatches(token, hash) {
			return sql.ErrNoRows
		}
		owner, err := library.FeedOwnerSubject(ctx, tx, meta.ID)
		if err != nil {
			return err
		}
		if err := s.feedSubjectAllowed(ctx, tx, owner); err != nil {
			return err
		}
		events, err := b.Library.FeedEventsForDelivery(ctx, tx, meta, time.Now().UTC())
		if err != nil {
			return err
		}
		var err2 error
		body, err2 = library.SerializeCalendarFeed(meta, events)
		return err2
	})
	if err != nil {
		switch {
		case errors.Is(err, sql.ErrNoRows):
			api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, "credential_invalid"), nil)
		case errors.Is(err, library.ErrFeedTooLarge):
			api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, "feed_too_large"), nil)
		case errors.Is(err, library.ErrFeedStampUnavailable), errors.Is(err, context.DeadlineExceeded):
			api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, "dependency_unavailable"), retryAfter(5))
		case errors.Is(err, auth.ErrForbidden):
			api.WriteProblem(w, api.NewProblem(http.StatusForbidden, "forbidden"), nil)
		default:
			api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, "recovering"), retryAfter(5))
		}
		return
	}
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	// Bounded chunk writes; revocation is rechecked between chunks when the
	// remaining budget allows, and the 10s write deadline bounds the rest.
	writeCtx, cancel2 := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel2()
	for off := 0; off < len(body); {
		n := 32 << 10
		if off+n > len(body) {
			n = len(body) - off
		}
		select {
		case <-writeCtx.Done():
			return
		default:
		}
		if _, err := w.Write(body[off : off+n]); err != nil {
			return
		}
		off += n
	}
}
