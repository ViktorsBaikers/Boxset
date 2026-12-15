package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"log/slog"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/client"
	"github.com/ViktorsBaikers/Boxset/internal/decision"
	"github.com/ViktorsBaikers/Boxset/internal/events"
	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
	"github.com/ViktorsBaikers/Boxset/internal/grab"
	"github.com/ViktorsBaikers/Boxset/internal/identify"
	"github.com/ViktorsBaikers/Boxset/internal/indexer"
	"github.com/ViktorsBaikers/Boxset/internal/jobs"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/media"
	"github.com/ViktorsBaikers/Boxset/internal/metadata"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/parse"
	"github.com/ViktorsBaikers/Boxset/internal/queue"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/store"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

type testCurrent struct{}

func (testCurrent) CurrentBypass() (auth.BypassConfig, bool) {
	return auth.BypassConfig{Revision: 1, ValidatedConfigDigest: "0000000000000000000000000000000000000000000000000000000000000000"}, true
}
func (testCurrent) RecheckSlotAutomation(context.Context, *sql.Tx, auth.AutomationSlotRef, auth.ExecutionBinding, time.Time) error {
	return auth.ErrAutomationUnavailable
}

// fixedResolver answers one table of names, so an approved Private origin is reached
// on loopback without the host resolver.
type fixedResolver map[string][]netip.Addr

func (r fixedResolver) LookupNetIP(_ context.Context, network, host string) ([]netip.Addr, error) {
	if network != "ip" {
		return nil, &net.DNSError{Err: "unsupported network", Name: host}
	}
	answer, ok := r[host]
	if !ok {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	return answer, nil
}

// TestEffectsOutboundComposition proves the one composition client: NewEffects
// builds Effects.Outbound on the jobs runtime's own slot, so a send spends the
// background ceiling the attempts share, and the slot the config named is never
// called.
func TestEffectsOutboundComposition(t *testing.T) {
	ctx := t.Context()
	// One background slot, so holding it is observable: the runtime derives its
	// ceiling from the available cores.
	cores := runtime.GOMAXPROCS(1)
	t.Cleanup(func() { runtime.GOMAXPROCS(cores) })
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	setup := auth.NewSetup(db, auth.NewHasher(), dir)
	if _, err := setup.Arm(ctx, ""); err != nil {
		t.Fatalf("Arm: %v", err)
	}

	held := make(chan struct{})
	releasePeer := sync.OnceFunc(func() { close(held) })
	var served atomic.Int64
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		served.Add(1)
		<-held
	}))
	defer peer.Close()
	defer releasePeer()
	peerURL, err := url.Parse(peer.URL)
	if err != nil {
		t.Fatalf("peer URL: %v", err)
	}
	port, err := strconv.Atoi(peerURL.Port())
	if err != nil {
		t.Fatalf("peer port: %v", err)
	}
	target := &outbound.Target{
		ID:      "peer",
		Origin:  outbound.Origin{Scheme: "http", Host: "peer.test", Port: port},
		Private: true,
	}

	var callerSlot atomic.Int64
	effects, err := NewEffects(db, setup, ServeConfig{
		DataDir: dir,
		Version: "test",
		Outbound: outbound.Config{
			Resolver: fixedResolver{"peer.test": {netip.MustParseAddr("127.0.0.1")}},
			Slot: func(context.Context) (func(), error) {
				callerSlot.Add(1)
				return func() {}, nil
			},
		},
	}, slog.New(slog.DiscardHandler), testCurrent{})
	if err != nil {
		t.Fatalf("NewEffects: %v", err)
	}
	if effects.Outbound == nil || effects.Jobs == nil {
		t.Fatalf("the composition = %+v, want the one runtime and the one client", effects)
	}
	opURL, err := url.Parse("http://peer.test:" + strconv.Itoa(port) + "/items")
	if err != nil {
		t.Fatalf("op URL: %v", err)
	}
	op := outbound.Op{Target: target, Method: http.MethodGet, URL: opURL, Safe: true}

	// A read holds the runtime's only background slot while the peer holds it.
	done := make(chan error, 1)
	go func() {
		_, err := effects.Outbound.Do(context.Background(), op, nil)
		done <- err
	}()
	deadline := time.Now().Add(30 * time.Second)
	for served.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the read never reached the peer")
		}
		time.Sleep(time.Millisecond)
	}
	heldCtx, cancelHeld := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancelHeld()
	if release, err := effects.Jobs.Slot(heldCtx); err == nil {
		release()
		t.Fatal("the runtime still had a background slot while the client was sending")
	}
	releasePeer()
	if err := <-done; err != nil {
		t.Fatalf("the read: %v", err)
	}
	// The runtime hands its slot back after the send and the caller's own slot
	// function was never used: the client's slot is the runtime's.
	release, err := effects.Jobs.Slot(ctx)
	if err != nil {
		t.Fatalf("the runtime slot after the send: %v", err)
	}
	release()
	if got := callerSlot.Load(); got != 0 {
		t.Fatalf("the config slot was called %d times, want the composition's runtime slot", got)
	}
}

// TestEffectsRequireDataDir proves the composition refuses an empty data
// directory instead of creating a relative spool.
func TestEffectsRequireDataDir(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	setup := auth.NewSetup(db, auth.NewHasher(), dir)
	t.Chdir(t.TempDir())
	if _, err := NewEffects(db, setup, ServeConfig{Version: "test"}, slog.New(slog.DiscardHandler), testCurrent{}); err == nil {
		t.Fatal("effects accepted an empty data directory")
	}
	if _, err := os.Stat("spool"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("empty data directory left a relative spool: %v", err)
	}
}

// TestEffectsMutationSendsFromAnAttempt proves the one permit a write needs is the
// attempt's own: the attempt hands its slot back while it waits, and the send takes
// that same slot for its exchange. On a one-slot runtime the send therefore reaches
// the peer instead of waiting for the permit the attempt would otherwise still
// hold.
func TestEffectsMutationSendsFromAnAttempt(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "boxset.db"), store.Options{})
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	var served atomic.Int64
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		served.Add(1)
		w.WriteHeader(http.StatusCreated)
	}))
	defer peer.Close()
	peerURL, err := url.Parse(peer.URL)
	if err != nil {
		t.Fatalf("peer URL: %v", err)
	}
	port, err := strconv.Atoi(peerURL.Port())
	if err != nil {
		t.Fatalf("peer port: %v", err)
	}
	op := outbound.Op{
		Name:   "test.mutation",
		Target: &outbound.Target{ID: "peer", Origin: outbound.Origin{Scheme: "http", Host: "peer.test", Port: port}, Private: true},
		Method: http.MethodPost,
		URL:    &url.URL{Scheme: "http", Host: "peer.test:" + strconv.Itoa(port), Path: "/items"},
		Body:   `{"title":"synthetic"}`,
	}

	// The handler sends through the client the composition builds, and the client
	// needs the runtime's slot, so it is bound after the runtime exists.
	var client *outbound.Client
	sent := make(chan error, 1)
	runtime, err := jobs.New(db, jobs.Config{
		BackgroundSlots: 1,
		Log:             func(string, ...any) {},
	}, []jobs.Handler{{
		Kind:        "test.mutation",
		Class:       jobs.ClassRequired,
		Lane:        jobs.LaneBackground,
		MaxAttempts: 1,
		Deadline:    10 * time.Second,
		Run: func(ctx context.Context, attempt *jobs.Attempt) jobs.Outcome {
			_, err := client.Do(ctx, op, attempt.Wait)
			sent <- err
			if err != nil {
				return jobs.Outcome{Result: jobs.Retry, Reason: "send_failed"}
			}
			return jobs.Outcome{Result: jobs.Succeeded, Reason: "sent"}
		},
	}})
	if err != nil {
		t.Fatalf("jobs.New: %v", err)
	}
	client = outbound.New(outbound.Config{
		Resolver: fixedResolver{"peer.test": {netip.MustParseAddr("127.0.0.1")}},
		Slot:     runtime.Slot,
		Version:  "test",
	})
	if err := runtime.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		if err := client.Close(context.Background()); err != nil {
			t.Errorf("Close: %v", err)
		}
		stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = runtime.Stop(stopCtx)
	})

	var id int64
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		created, _, err := store.EnqueueJob(ctx, tx, store.JobIntent{
			Kind:           "test.mutation",
			Class:          store.JobRequired,
			Lane:           store.JobBackground,
			DedupeKey:      "one",
			ConcurrencyKey: "one",
			MaxAttempts:    1,
			DueAt:          time.Now().Unix(),
		})
		id = created
		return err
	}); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	runtime.Wake()

	// The send is the first thing that can go wrong: on a one-slot runtime it must
	// reach the peer instead of waiting for the permit the attempt holds.
	select {
	case err := <-sent:
		if err != nil {
			t.Fatalf("the attempt's send with %d peer requests: %v", served.Load(), err)
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("the attempt's send never returned with %d peer requests", served.Load())
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		row, err := db.ReadJob(ctx, id)
		if err != nil {
			t.Fatalf("ReadJob: %v", err)
		}
		if row.State == store.JobSucceeded {
			break
		}
		if row.State == store.JobReview || row.State == store.JobFailed {
			t.Fatalf("the attempt's row ended %s/%s with %d peer requests, want the one send recorded as done",
				row.State, row.ReasonCode, served.Load())
		}
		if time.Now().After(deadline) {
			t.Fatalf("the row stayed %s with %d peer requests, want the completed send recorded", row.State, served.Load())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := served.Load(); got != 1 {
		t.Fatalf("the peer served %d requests, want the attempt's one send", got)
	}
}

// TestMovieDecisionWireFromStore reads the persisted decision through the real
// store and the HTTP projection: every mapped field, trace order, and the
// no-decision omission.
func TestMovieDecisionWireFromStore(t *testing.T) {
	in, cookie := signedIn(t, "")
	b := *in.s.backend.Load()
	b.Library = library.New(in.db)
	b.Metadata = metadata.NewClient(in.db, nil, secret.New(in.db, t.TempDir()), metadata.Config{})
	in.s.Attach(b)
	var withDecision, withoutDecision, slotID int64
	if err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(t.Context(), `INSERT INTO title (metadata_id, kind, name) VALUES ('tmdb:1','movie','One')`)
		if err != nil {
			return err
		}
		if withDecision, err = res.LastInsertId(); err != nil {
			return err
		}
		res, err = tx.ExecContext(t.Context(), `INSERT INTO slot (title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			VALUES (?, 'movie', 'movie', 'any', 1, 'local', 1, 'en', 'en', 'missing', 0)`, withDecision)
		if err != nil {
			return err
		}
		if slotID, err = res.LastInsertId(); err != nil {
			return err
		}
		res, err = tx.ExecContext(t.Context(), `INSERT INTO title (metadata_id, kind, name) VALUES ('tmdb:2','movie','Two')`)
		if err != nil {
			return err
		}
		if withoutDecision, err = res.LastInsertId(); err != nil {
			return err
		}
		if _, err = tx.ExecContext(t.Context(), `INSERT INTO slot (title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			VALUES (?, 'movie', 'movie', 'any', 1, 'local', 1, 'en', 'en', 'missing', 0)`, withoutDecision); err != nil {
			return err
		}
		const digest = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		if _, err = tx.ExecContext(t.Context(), `INSERT INTO decision_pass (id,kind,title_id,slot_id,profile_revision,input_digest,candidate_count,committed_at)
			VALUES (1,'release',?,?,1,?,2,123)`, withDecision, slotID, digest); err != nil {
			return err
		}
		for _, candidate := range []struct {
			ref  string
			rank int
		}{{"ref-late", 2}, {"ref-first", 1}} {
			if _, err = tx.ExecContext(t.Context(), `INSERT INTO decision_candidate (pass_id,rank,outcome,decision_type,decision_code,release_ref,rank_input)
				VALUES (1,?, 'accepted','allowed','accepted',?,'{}')`, candidate.rank, candidate.ref); err != nil {
				return err
			}
		}
		for _, trace := range []struct {
			ordinal  int
			ref      string
			specType string
			outcome  string
			code     string
			detail   string
		}{
			{2, "ref-first", "size", "accept", "size_in_bounds", `{"size":8589934592}`},
			{1, "ref-first", "allowed", "accept", "quality_allowed", `{"quality":"bluray-1080p"}`},
		} {
			if _, err = tx.ExecContext(t.Context(), `INSERT INTO decision_trace (pass_id,candidate_id,ordinal,spec_type,outcome,code,detail,created_at)
				VALUES (1,(SELECT id FROM decision_candidate WHERE pass_id=1 AND release_ref=?),?,?,?,?,?,1)`,
				trace.ref, trace.ordinal, trace.specType, trace.outcome, trace.code, trace.detail); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	header := cookie.Name + "=" + cookie.Value
	w := request(in.h, "GET", "/api/v1/movies/"+strconv.FormatInt(withDecision, 10), "", "Cookie", header)
	if w.Code != http.StatusOK {
		t.Fatalf("detail = %d %s", w.Code, w.Body.String())
	}
	var detail api.MovieDetail
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	decision := detail.Decision
	if decision == nil || decision.PassID != 1 || decision.Kind != "release" || decision.TitleID != withDecision ||
		decision.SlotID != slotID || decision.CommittedAt != 123 {
		t.Fatalf("decision = %+v", decision)
	}
	if len(decision.Candidates) != 2 || decision.Candidates[0].ReleaseRef != "ref-first" ||
		decision.Candidates[0].Rank == nil || *decision.Candidates[0].Rank != 1 ||
		decision.Candidates[0].Outcome != "accepted" || decision.Candidates[0].DecisionType != "allowed" ||
		decision.Candidates[0].DecisionCode != "accepted" ||
		decision.Candidates[1].ReleaseRef != "ref-late" || decision.Candidates[1].Rank == nil ||
		*decision.Candidates[1].Rank != 2 {
		t.Fatalf("candidates = %+v", decision.Candidates)
	}
	if len(decision.Traces) != 2 || decision.Traces[0].Ordinal != 1 || decision.Traces[1].Ordinal != 2 ||
		decision.Traces[0].Subject != "ref-first" || decision.Traces[0].SpecType != "allowed" ||
		decision.Traces[0].Outcome != "accept" || decision.Traces[0].Code != "quality_allowed" ||
		decision.Traces[0].Detail != `{"quality":"bluray-1080p"}` ||
		decision.Traces[1].SpecType != "size" || decision.Traces[1].Code != "size_in_bounds" {
		t.Fatalf("traces = %+v", decision.Traces)
	}

	w = request(in.h, "GET", "/api/v1/movies/"+strconv.FormatInt(withoutDecision, 10), "", "Cookie", header)
	if w.Code != http.StatusOK {
		t.Fatalf("no-decision detail = %d %s", w.Code, w.Body.String())
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	if _, present := raw["decision"]; present {
		t.Fatalf("no-decision body carried a decision: %s", w.Body.String())
	}
}

// TestRSSDecidesRetainedReleases runs the real scheduled RSS handler over a
// configured source and the production decision engine: good items are decided,
// a malformed item is skipped, and the persisted decision joins the exact
// retained release ref.
func TestRSSDecidesRetainedReleases(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	client := outbound.New(outbound.Config{
		Slot:    func(context.Context) (func(), error) { return func() {}, nil },
		Version: "test",
	})
	source := indexer.New(db, client, secret.New(db, dir), indexer.Config{Now: func() time.Time { return time.Unix(1000, 0) }})
	feed := `<rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel>
<item><title>Good.Movie.2024.1080p</title><link>https://peer/1</link><guid>g-1</guid>
<newznab:attr name="size" value="1000"/><newznab:attr name="tmdbid" value="603"/></item>
<item><title>Bad Item</title></item>
</channel></rss>`
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, feed)
	}))
	defer peer.Close()
	in := indexer.SaveInput{
		Key: "news", Name: "News", Kind: "newznab", BaseURL: peer.URL, APIPath: "/api",
		APIKey: "secret-key", APILimit: 10, APIWindowSeconds: 60, GrabLimit: 5, GrabWindowSeconds: 60,
	}
	saved, err := source.Save(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		return storedb.New(tx).UpsertIndexerStatus(ctx, storedb.UpsertIndexerStatusParams{
			SourceID: int64(saved.ID), State: "ok", ConfigRevision: saved.ConfigRevision,
		})
	}); err != nil {
		t.Fatal(err)
	}
	in.ID, in.ExpectedRevision, in.APIKey, in.Enabled = saved.ID, saved.ConfigRevision, "", true
	if saved, err = source.Save(ctx, in); err != nil {
		t.Fatal(err)
	}
	var titleID int64
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO title (metadata_id, kind, name) VALUES ('tmdb:603','movie','Good Movie')`)
		if err != nil {
			return err
		}
		if titleID, err = res.LastInsertId(); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO slot (title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			VALUES (?, 'movie', 'movie', 'any', 1, 'local', 1, 'en', 'en', 'missing', 0)`, titleID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	parser, err := parse.NewParser(parse.Options{Now: func() time.Time { return time.Unix(1000, 0) }})
	if err != nil {
		t.Fatal(err)
	}
	engine := decision.NewEngine(parser, func() time.Time { return time.Unix(1000, 0) })
	outcome := rssHandler(func() *indexer.Source { return source }, db, engine, parser).Run(ctx, nil)
	if outcome.Result != jobs.Succeeded || outcome.Reason != "rss_complete" {
		t.Fatalf("rss outcome = %+v, want the one good source decided", outcome)
	}
	var passID, candidates, traces, releases int
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT id FROM decision_pass WHERE title_id = ?`, titleID).Scan(&passID); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM decision_candidate WHERE pass_id = ? AND release_ref = ?`, passID, "g-1").Scan(&candidates); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM decision_trace WHERE pass_id = ? AND candidate_id IN (SELECT id FROM decision_candidate WHERE pass_id = ?)`, passID, passID).Scan(&traces); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM release_cache WHERE source_id = ?`, saved.ID).Scan(&releases)
	}); err != nil {
		t.Fatal(err)
	}
	if candidates != 1 || traces == 0 || releases != 1 {
		t.Fatalf("pass=%d candidates=%d traces=%d releases=%d, want the one retained ref decided", passID, candidates, traces, releases)
	}
}

// TestRSSScheduleComposition proves composition seeds the RSS schedule for a
// source configured before this build, and a restart keeps the stored instant.
func TestRSSScheduleComposition(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	setup := auth.NewSetup(db, auth.NewHasher(), dir)
	client := outbound.New(outbound.Config{Slot: func(context.Context) (func(), error) { return func() {}, nil }, Version: "test"})
	source := indexer.New(db, client, secret.New(db, dir), indexer.Config{})
	if _, err := source.Save(ctx, indexer.SaveInput{
		Key: "news", Name: "News", Kind: "newznab", BaseURL: "http://indexer.test", APIPath: "/api",
		APIKey: "secret-key", APILimit: 10, APIWindowSeconds: 60, GrabLimit: 5, GrabWindowSeconds: 60,
	}); err != nil {
		t.Fatal(err)
	}
	// Model the upgrade: the configured source exists but no schedule row does.
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM schedule WHERE name = ?`, KindIndexerRSS)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	first, err := NewEffects(db, setup, ServeConfig{DataDir: dir, Version: "test", Now: func() time.Time { return time.Unix(1234, 0) }}, slog.New(slog.DiscardHandler), testCurrent{})
	if err != nil {
		t.Fatalf("first composition: %v", err)
	}
	if first.Jobs == nil {
		t.Fatal("the first composition has no runtime")
	}
	var seeded storedb.Schedule
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		seeded, err = storedb.New(tx).GetScheduleByName(ctx, KindIndexerRSS)
		return err
	}); err != nil {
		t.Fatalf("seeded schedule: %v", err)
	}
	if seeded.Kind != KindIndexerRSS || seeded.Rule != "interval" || !seeded.IntervalS.Valid ||
		seeded.IntervalS.Int64 != 1800 || seeded.NextDueAt != 1234 {
		t.Fatalf("seeded schedule = %+v, want the spec default 1800s", seeded)
	}
	// A restart seeds nothing new: the stored instant is kept, not rewritten.
	if _, err := NewEffects(db, setup, ServeConfig{DataDir: dir, Version: "test", Now: func() time.Time { return time.Unix(9999, 0) }}, slog.New(slog.DiscardHandler), testCurrent{}); err != nil {
		t.Fatalf("restart composition: %v", err)
	}
	var restarted storedb.Schedule
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		restarted, err = storedb.New(tx).GetScheduleByName(ctx, KindIndexerRSS)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if restarted.NextDueAt != seeded.NextDueAt || restarted.Revision != seeded.Revision {
		t.Fatalf("restart rewrote the schedule: %+v, want %+v", restarted, seeded)
	}
}

func TestCurrentAuthorityRevisionSources(t *testing.T) {
	in, _ := signedIn(t, "")
	first, ok := in.s.CurrentBypass()
	if !ok || first.Revision != 1 || len(first.ValidatedConfigDigest) != 64 {
		t.Fatalf("first published config = %+v, %v", first, ok)
	}
	b := *in.s.backend.Load()
	in.s.Attach(b)
	unchanged, ok := in.s.CurrentBypass()
	if !ok || unchanged.Revision != first.Revision || unchanged.ValidatedConfigDigest != first.ValidatedConfigDigest {
		t.Fatalf("unchanged restart = %+v, %v", unchanged, ok)
	}
	b.LocalBypass = []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}
	in.s.Attach(b)
	changed, ok := in.s.CurrentBypass()
	if !ok || changed.Revision != first.Revision+1 || changed.ValidatedConfigDigest == first.ValidatedConfigDigest {
		t.Fatalf("changed config = %+v, %v", changed, ok)
	}
	// A direct-peer grant minted at the published revision is current, then a
	// narrowed configuration ends it without rotating any credential.
	epoch, err := in.s.backend.Load().Setup.Sessions().Epoch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	actor := auth.BypassActor(epoch, changed)
	if err := in.db.Read(t.Context(), func(tx *sql.Tx) error {
		_, err := actor.Recheck(t.Context(), storedb.New(tx), auth.RightStatusRead, time.Now().UTC(), in.s)
		return err
	}); err != nil {
		t.Fatalf("current bypass grant = %v", err)
	}
	b.AllowedHosts = []string{"narrowed.example"}
	in.s.Attach(b)
	if err := in.db.Read(t.Context(), func(tx *sql.Tx) error {
		_, err := actor.Recheck(t.Context(), storedb.New(tx), auth.RightStatusRead, time.Now().UTC(), in.s)
		return err
	}); !errors.Is(err, auth.ErrSessionInvalid) {
		t.Fatalf("narrowed bypass grant = %v, want ErrSessionInvalid", err)
	}
	// A snapshot that did not publish denies every protected request instead of
	// serving the previous grant.
	in.s.current.Store(nil)
	w := request(in.h, "GET", "/api/v1/system/status", "")
	if w.Code != 401 || code(t, w) != "credential_invalid" {
		t.Fatalf("unpublished authority status=%d body=%s", w.Code, w.Body.String())
	}
}

// eventWorld is one real server whose stream hub revalidates to a fixed right
// set, so the frame's right predicate is proved without a second user account.
func eventWorld(t *testing.T, rights []string) (*installation, *http.Cookie, *httptest.Server, *events.Hub) {
	t.Helper()
	in, cookie := signedIn(t, "")
	hub := events.New(events.Config{
		Boot: "boot", InstallID: "0123456789ab", RestoreEpoch: 1, Now: time.Now,
		Revalidate: func(context.Context, auth.CredentialRef) (auth.Principal, time.Time, error) {
			return auth.Principal{Rights: rights}, time.Time{}, nil
		},
		Log: func(string, ...any) {},
	})
	b := *in.s.backend.Load()
	b.Hub = hub
	b.Indexer = indexer.New(in.db, outbound.New(outbound.Config{
		Slot: func(context.Context) (func(), error) { return func() {}, nil }, Version: "test",
	}), secret.New(in.db, filepath.Dir(in.path)), indexer.Config{})
	in.s.Attach(b)
	ts := httptest.NewServer(in.h)
	t.Cleanup(ts.Close)
	return in, cookie, ts, hub
}

type eventStream struct {
	body   io.ReadCloser
	reader *bufio.Reader
}

func openEventStream(t *testing.T, ts *httptest.Server, cookie *http.Cookie, lastID string) *eventStream {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, ts.URL+"/api/v1/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Cookie", cookie.Name+"="+cookie.Value)
	if lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("open stream: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		t.Fatalf("stream status = %d", resp.StatusCode)
	}
	stream := &eventStream{body: resp.Body, reader: bufio.NewReaderSize(resp.Body, 1<<16)}
	t.Cleanup(func() { _ = stream.body.Close() })
	return stream
}

func (s *eventStream) next(t *testing.T) (id, event, data string) {
	t.Helper()
	for {
		line, err := s.reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read stream: %v", err)
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if event != "" {
				return id, event, data
			}
			continue
		}
		switch {
		case strings.HasPrefix(line, "id: "):
			id = strings.TrimPrefix(line, "id: ")
		case strings.HasPrefix(line, "event: "):
			event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			data = strings.TrimPrefix(line, "data: ")
		}
	}
}

func createIndexer(t *testing.T, ts *httptest.Server, cookie *http.Cookie, key, name string) {
	t.Helper()
	body := `{"key":"` + key + `","name":"` + name + `","kind":"newznab","baseUrl":"http://indexer.test","apiPath":"/api","apiKey":"secret-key","enabled":false,"apiLimit":10,"apiWindowSeconds":60,"grabLimit":5,"grabWindowSeconds":60}`
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, ts.URL+"/api/v1/indexers", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Cookie", cookie.Name+"="+cookie.Value)
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create indexer status = %d", resp.StatusCode)
	}
}

// TestIndexerEventFrame proves the committed source change is published to a
// provider-management stream live, replayed from the ring after reconnect, and
// never delivered to a stream whose accepted rights do not reach it.
func TestIndexerEventFrame(t *testing.T) {
	_, cookie, ts, _ := eventWorld(t, []string{auth.RightStatusRead, auth.RightProvidersManage})
	stream := openEventStream(t, ts, cookie, "")
	helloID, hello, _ := stream.next(t)
	if hello != "hello" {
		t.Fatalf("first frame = %q, want hello", hello)
	}
	createIndexer(t, ts, cookie, "news", "News")
	_, event, data := stream.next(t)
	if event != events.NameIndexers || !strings.Contains(data, `"indexerId":1`) || !strings.Contains(data, `"change":"created"`) {
		t.Fatalf("live frame = %q %s, want the created source", event, data)
	}
	_ = stream.body.Close()

	createIndexer(t, ts, cookie, "other", "Other")
	replay := openEventStream(t, ts, cookie, helloID)
	if _, event, _ := replay.next(t); event != "hello" {
		t.Fatalf("replay first frame = %q, want hello", event)
	}
	seen := 0
	for seen < 2 {
		_, event, data := replay.next(t)
		if event != events.NameIndexers {
			t.Fatalf("replay frame = %q %s, want only the missed source changes", event, data)
		}
		seen++
	}
	_ = replay.body.Close()

	_, viewerCookie, viewerTS, viewerHub := eventWorld(t, []string{auth.RightStatusRead, auth.RightLibraryRead})
	viewer := openEventStream(t, viewerTS, viewerCookie, "")
	if _, event, _ := viewer.next(t); event != "hello" {
		t.Fatalf("viewer first frame = %q, want hello", event)
	}
	createIndexer(t, viewerTS, viewerCookie, "viewer", "Viewer")
	viewerHub.Publish(events.Event{Name: events.NameSystem, Payload: api.EventSystem{State: "draining"}})
	_, event, data = viewer.next(t)
	if event != events.NameSystem || strings.Contains(data, "indexer") {
		t.Fatalf("viewer frame = %q %s, want the system frame and no source change", event, data)
	}
}

// TestStartupToleratesCorruptKey proves seeding does not decrypt keys and a
// corrupt key surfaces as unreadable instead of blocking composition.
func TestStartupToleratesCorruptKey(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	setup := auth.NewSetup(db, auth.NewHasher(), dir)
	source := indexer.New(db, outbound.New(outbound.Config{Slot: func(context.Context) (func(), error) { return func() {}, nil }, Version: "test"}),
		secret.New(db, dir), indexer.Config{})
	saved, err := source.Save(ctx, indexer.SaveInput{
		Key: "news", Name: "News", Kind: "newznab", BaseURL: "http://indexer.test", APIPath: "/api",
		APIKey: "secret-key", APILimit: 1, APIWindowSeconds: 60, GrabLimit: 1, GrabWindowSeconds: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE secret SET nonce = X'000000000000000000000000' WHERE is_current = 1`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	effects, err := NewEffects(db, setup, ServeConfig{DataDir: dir, Version: "test"}, slog.New(slog.DiscardHandler), testCurrent{})
	if err != nil {
		t.Fatalf("composition with a corrupt key: %v", err)
	}
	list, err := effects.Indexer.List(ctx)
	if err != nil || len(list) != 1 || list[0].ID != saved.ID || !list[0].Unreadable {
		t.Fatalf("list = %+v, %v, want the source marked unreadable", list, err)
	}
}

// attachIndexerSource mounts a real configured-source owner on a signed-in
// installation, so the settings route reads the store rather than a fixture.
func attachIndexerSource(t *testing.T, in *installation) *indexer.Source {
	t.Helper()
	b := *in.s.backend.Load()
	b.Indexer = indexer.New(in.db, outbound.New(outbound.Config{
		Slot: func(context.Context) (func(), error) { return func() {}, nil }, Version: "test",
	}), secret.New(in.db, filepath.Dir(in.path)), indexer.Config{})
	in.s.Attach(b)
	return b.Indexer
}

// TestIndexerSettingsClampFromStore drives the real settings route: a stored 5 is
// served clamped to 10 and a stored 0 is disabled, with no fabricated value.
func TestIndexerSettingsClampFromStore(t *testing.T) {
	in, cookie := signedIn(t, "")
	attachIndexerSource(t, in)
	header := cookie.Name + "=" + cookie.Value
	for _, tc := range []struct {
		stored, clamped int
		enabled         bool
	}{
		{5, 10, true},
		{0, 0, false},
	} {
		if err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `UPDATE indexer_settings SET rss_limit = ?, revision = 1 WHERE id = 1`, tc.stored)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		w := request(in.h, "GET", "/api/v1/settings/indexers", "", "Cookie", header)
		if w.Code != http.StatusOK {
			t.Fatalf("stored %d settings = %d %s", tc.stored, w.Code, w.Body.String())
		}
		var settings api.IndexerSettings
		if err := json.Unmarshal(w.Body.Bytes(), &settings); err != nil {
			t.Fatal(err)
		}
		if settings.RSS.Minutes != tc.stored || settings.RSS.Clamped != tc.clamped || settings.RSS.Enabled != tc.enabled {
			t.Fatalf("stored %d settings = %+v, want clamped %d enabled %v", tc.stored, settings.RSS, tc.clamped, tc.enabled)
		}
	}
}

// TestIndexerSettingsStaleSaveConflict proves a stale RSS save is a revision
// conflict through the real API, not a missing source.
func TestIndexerSettingsStaleSaveConflict(t *testing.T) {
	in, cookie := signedIn(t, "")
	attachIndexerSource(t, in)
	header := cookie.Name + "=" + cookie.Value
	w := request(in.h, "PATCH", "/api/v1/settings/indexers", `{"rssMinutes":10,"expectedRevision":99}`, "Cookie", header)
	if w.Code != http.StatusConflict || code(t, w) != "revision_conflict" {
		t.Fatalf("stale settings save = %d %s, want 409 revision_conflict", w.Code, w.Body.String())
	}
}

// TestIndexerSettingsSaveDrivesRSSSchedule proves the configured interval, not
// the feed page size, rewrites the schedule row: five minutes is 600 seconds, a
// zero disables it, and the default is the recorded 1800 seconds.
func TestIndexerSettingsSaveDrivesRSSSchedule(t *testing.T) {
	in, cookie := signedIn(t, "")
	attachIndexerSource(t, in)
	header := cookie.Name + "=" + cookie.Value
	read := func() storedb.Schedule {
		t.Helper()
		var row storedb.Schedule
		if err := in.db.Read(t.Context(), func(tx *sql.Tx) error {
			var err error
			row, err = storedb.New(tx).GetScheduleByName(t.Context(), KindIndexerRSS)
			return err
		}); err != nil {
			t.Fatalf("read schedule: %v", err)
		}
		return row
	}
	for i, tc := range []struct {
		minutes  int
		interval int64
	}{
		{5, 600},
		{30, 1800},
	} {
		w := request(in.h, "PATCH", "/api/v1/settings/indexers",
			fmt.Sprintf(`{"rssMinutes":%d,"expectedRevision":%d}`, tc.minutes, i+1), "Cookie", header)
		if w.Code != http.StatusOK {
			t.Fatalf("save %d minutes = %d %s", tc.minutes, w.Code, w.Body.String())
		}
		row := read()
		if !row.IntervalS.Valid || row.IntervalS.Int64 != tc.interval {
			t.Fatalf("save %d minutes interval = %+v, want %d", tc.minutes, row.IntervalS, tc.interval)
		}
		want := time.Now().Unix() + tc.interval
		if row.NextDueAt < want-60 || row.NextDueAt > want+60 {
			t.Fatalf("save %d minutes next due = %d, want about %d", tc.minutes, row.NextDueAt, want)
		}
	}
	w := request(in.h, "PATCH", "/api/v1/settings/indexers", `{"rssMinutes":0,"expectedRevision":3}`, "Cookie", header)
	if w.Code != http.StatusOK {
		t.Fatalf("disable = %d %s", w.Code, w.Body.String())
	}
	if row := read(); row.NextDueAt < 1<<61 {
		t.Fatalf("disabled schedule = %+v, want it parked out of the due sweep", row)
	}
}

// TestRSSScheduleSeedsOnCreateAfterComposition proves a source created after the
// composition seeds the RSS schedule row at the spec default interval.
func TestRSSScheduleSeedsOnCreateAfterComposition(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	setup := auth.NewSetup(db, auth.NewHasher(), dir)
	if _, err := setup.Arm(ctx, "effects-save-setup"); err != nil {
		t.Fatal(err)
	}
	if _, err := setup.Create(ctx, auth.Verifier("effects-save-setup"), "owner", "correct horse battery staple"); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		return storedb.New(tx).InsertCurrentAuthConfiguration(ctx, storedb.InsertCurrentAuthConfigurationParams{
			ValidatedConfigDigest:  strings.Repeat("0", 64),
			PermissionConfigDigest: strings.Repeat("0", 64),
			IdentityConfigDigest:   strings.Repeat("0", 64),
			BypassConfigDigest:     strings.Repeat("0", 64),
		})
	}); err != nil {
		t.Fatal(err)
	}
	effects, err := NewEffects(db, setup, ServeConfig{DataDir: dir, Version: "test", Now: func() time.Time { return time.Unix(1234, 0) }}, slog.New(slog.DiscardHandler), testCurrent{})
	if err != nil {
		t.Fatalf("composition: %v", err)
	}
	session, _, _, err := setup.Sessions().Login(ctx, "owner", "correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	ctx = auth.WithActor(ctx, auth.ActorOf(session))
	if _, err := effects.Indexer.Save(ctx, indexer.SaveInput{
		Key: "news", Name: "News", Kind: "newznab", BaseURL: "http://indexer.test", APIPath: "/api",
		APIKey: "secret-key", APILimit: 10, APIWindowSeconds: 60, GrabLimit: 5, GrabWindowSeconds: 60,
	}); err != nil {
		t.Fatalf("create after composition: %v", err)
	}
	var seeded storedb.Schedule
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		seeded, err = storedb.New(tx).GetScheduleByName(ctx, KindIndexerRSS)
		return err
	}); err != nil {
		t.Fatalf("seeded schedule: %v", err)
	}
	if seeded.Kind != KindIndexerRSS || !seeded.IntervalS.Valid || seeded.IntervalS.Int64 != 1800 {
		t.Fatalf("seeded schedule = %+v, want interval 1800", seeded)
	}
}

// TestRSSSiblingIsolation proves one failing source beside a healthy one does not
// fail the whole pass: the healthy source is decided and the result is
// rss_incomplete.
func TestRSSSiblingIsolation(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	client := outbound.New(outbound.Config{
		Slot: func(context.Context) (func(), error) { return func() {}, nil }, Version: "test",
	})
	source := indexer.New(db, client, secret.New(db, dir), indexer.Config{Now: func() time.Time { return time.Unix(1000, 0) }})
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("apikey") == "good-key" {
			_, _ = fmt.Fprint(w, `<rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel>
<item><title>Good.Movie.2024.1080p</title><link>https://peer/1</link><guid>g-1</guid>
<newznab:attr name="tmdbid" value="603"/></item></channel></rss>`)
			return
		}
		_, _ = fmt.Fprint(w, `<rss><channel><item><title>unclosed`)
	}))
	defer peer.Close()
	enable := func(key, name, apiKey string) indexer.Indexer {
		t.Helper()
		in := indexer.SaveInput{Key: key, Name: name, Kind: "newznab", BaseURL: peer.URL, APIPath: "/api",
			APIKey: apiKey, APILimit: 10, APIWindowSeconds: 60, GrabLimit: 5, GrabWindowSeconds: 60}
		saved, err := source.Save(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			return storedb.New(tx).UpsertIndexerStatus(ctx, storedb.UpsertIndexerStatusParams{
				SourceID: int64(saved.ID), State: "ok", ConfigRevision: saved.ConfigRevision,
			})
		}); err != nil {
			t.Fatal(err)
		}
		in.ID, in.ExpectedRevision, in.APIKey, in.Enabled = saved.ID, saved.ConfigRevision, "", true
		saved, err = source.Save(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		return saved
	}
	enable("bad", "Bad", "bad-key")
	enable("good", "Good", "good-key")
	var titleID int64
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO title (metadata_id, kind, name) VALUES ('tmdb:603','movie','Good Movie')`)
		if err != nil {
			return err
		}
		if titleID, err = res.LastInsertId(); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO slot (title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			VALUES (?, 'movie', 'movie', 'any', 1, 'local', 1, 'en', 'en', 'missing', 0)`, titleID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	parser, err := parse.NewParser(parse.Options{Now: func() time.Time { return time.Unix(1000, 0) }})
	if err != nil {
		t.Fatal(err)
	}
	engine := decision.NewEngine(parser, func() time.Time { return time.Unix(1000, 0) })
	outcome := rssHandler(func() *indexer.Source { return source }, db, engine, parser).Run(ctx, nil)
	if outcome.Result != jobs.Retry || outcome.Reason != "rss_incomplete" {
		t.Fatalf("outcome = %+v, want rss_incomplete from the sibling failure", outcome)
	}
	var passes int
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM decision_pass WHERE title_id = ?`, titleID).Scan(&passes)
	}); err != nil {
		t.Fatal(err)
	}
	if passes != 1 {
		t.Fatalf("decision passes = %d, want the healthy source's one", passes)
	}
}

// TestBudgetSurvivesRealStoreRestart charges a configured policy through the
// composition client, closes it, reopens on the same store and proves the retained
// debt still waits.
func TestBudgetSurvivesRealStoreRestart(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	setup := auth.NewSetup(db, auth.NewHasher(), dir)
	var waits []time.Duration
	now := time.Unix(1000, 0)
	cfg := ServeConfig{
		DataDir: dir, Version: "test",
		Now: func() time.Time { return now },
		After: func(d time.Duration) <-chan time.Time {
			waits = append(waits, d)
			now = now.Add(d)
			ready := make(chan time.Time, 1)
			ready <- now
			return ready
		},
		Outbound: outbound.Config{Resolver: fixedResolver{"peer.test": {netip.MustParseAddr("127.0.0.1")}}},
	}
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer peer.Close()
	peerURL, err := url.Parse(peer.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(peerURL.Port())
	if err != nil {
		t.Fatal(err)
	}
	op := outbound.Op{
		Name:   "budget.proof",
		Target: &outbound.Target{ID: "peer", Origin: outbound.Origin{Scheme: "http", Host: "peer.test", Port: port}, Private: true},
		Method: http.MethodGet,
		URL:    &url.URL{Scheme: "http", Host: "peer.test:" + strconv.Itoa(port), Path: "/items"},
		Safe:   true,
		Budget: outbound.Budget{Indexer: "idx", Policy: &outbound.Policy{Kind: outbound.BudgetAPI, Limit: 1, WindowSeconds: 2, Revision: 1}},
	}
	first, err := NewEffects(db, setup, cfg, slog.New(slog.DiscardHandler), testCurrent{})
	if err != nil {
		t.Fatalf("first composition: %v", err)
	}
	if _, err := first.Outbound.Do(ctx, op, nil); err != nil {
		t.Fatalf("first charge: %v", err)
	}
	if err := first.Outbound.Close(ctx); err != nil {
		t.Fatalf("close: %v", err)
	}
	now = now.Add(time.Second)
	reopened, err := NewEffects(db, setup, cfg, slog.New(slog.DiscardHandler), testCurrent{})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if _, err := reopened.Outbound.Do(ctx, op, nil); err != nil {
		t.Fatalf("restarted charge: %v", err)
	}
	if len(waits) == 0 || waits[len(waits)-1] < time.Second {
		t.Fatalf("restarted waits = %v, want the retained debt to delay the send", waits)
	}
	var rows int
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM outbound_budget`).Scan(&rows)
	}); err != nil || rows == 0 {
		t.Fatalf("outbound_budget rows = %d, %v, want the retained entry", rows, err)
	}
}

// TestBudgetSurvivesRealStoreRestartFractional charges a burst at a fractional
// instant through the real store, reopens at the same instant and proves the
// retained debt still delays the next send.
func TestBudgetSurvivesRealStoreRestartFractional(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	setup := auth.NewSetup(db, auth.NewHasher(), dir)
	var waits []time.Duration
	now := time.Unix(1000, 0)
	cfg := ServeConfig{
		DataDir: dir, Version: "test",
		Now: func() time.Time { return now },
		After: func(d time.Duration) <-chan time.Time {
			waits = append(waits, d)
			now = now.Add(d)
			ready := make(chan time.Time, 1)
			ready <- now
			return ready
		},
		Outbound: outbound.Config{Resolver: fixedResolver{"peer.test": {netip.MustParseAddr("127.0.0.1")}}},
	}
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer peer.Close()
	peerURL, err := url.Parse(peer.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(peerURL.Port())
	if err != nil {
		t.Fatal(err)
	}
	op := outbound.Op{
		Name:   "budget.fraction",
		Target: &outbound.Target{ID: "peer", Origin: outbound.Origin{Scheme: "http", Host: "peer.test", Port: port}, Private: true},
		Method: http.MethodGet,
		URL:    &url.URL{Scheme: "http", Host: "peer.test:" + strconv.Itoa(port), Path: "/items"},
		Safe:   true,
		Budget: outbound.Budget{Indexer: "fraction", Policy: &outbound.Policy{Kind: outbound.BudgetAPI, Limit: 40, WindowSeconds: 1, Revision: 1}},
	}
	first, err := NewEffects(db, setup, cfg, slog.New(slog.DiscardHandler), testCurrent{})
	if err != nil {
		t.Fatalf("first composition: %v", err)
	}
	now = now.Add(900 * time.Millisecond)
	for range 40 {
		if _, err := first.Outbound.Do(ctx, op, nil); err != nil {
			t.Fatalf("burst charge: %v", err)
		}
	}
	if err := first.Outbound.Close(ctx); err != nil {
		t.Fatalf("close: %v", err)
	}
	reopened, err := NewEffects(db, setup, cfg, slog.New(slog.DiscardHandler), testCurrent{})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if _, err := reopened.Outbound.Do(ctx, op, nil); err != nil {
		t.Fatalf("restarted charge: %v", err)
	}
	if len(waits) == 0 || waits[len(waits)-1] <= 0 {
		t.Fatalf("restarted waits = %v, want the fractional debt to delay the send", waits)
	}
}

// TestRSSDecisionCommitFailureRecordsStatus proves a good item that cannot be
// decided does not report a clean pass and records the source failure.
func TestRSSDecisionCommitFailureRecordsStatus(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	client := outbound.New(outbound.Config{Slot: func(context.Context) (func(), error) { return func() {}, nil }, Version: "test"})
	source := indexer.New(db, client, secret.New(db, dir), indexer.Config{Now: func() time.Time { return time.Unix(1000, 0) }})
	feed := `<rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel>
<item><title>Good.Movie.2024.1080p</title><link>https://peer/1</link><guid>g-1</guid>
<newznab:attr name="tmdbid" value="603"/></item></channel></rss>`
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, feed)
	}))
	defer peer.Close()
	in := indexer.SaveInput{Key: "news", Name: "News", Kind: "newznab", BaseURL: peer.URL, APIPath: "/api",
		APIKey: "secret-key", APILimit: 10, APIWindowSeconds: 60, GrabLimit: 5, GrabWindowSeconds: 60}
	saved, err := source.Save(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if err := storedb.New(tx).UpsertIndexerStatus(ctx, storedb.UpsertIndexerStatusParams{
			SourceID: int64(saved.ID), State: "ok", ConfigRevision: saved.ConfigRevision,
		}); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO title (metadata_id, kind, name) VALUES ('tmdb:603','movie','Good Movie')`); err != nil {
			return err
		}
		var titleID int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM title WHERE metadata_id = 'tmdb:603'`).Scan(&titleID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO slot (title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			VALUES (?, 'movie', 'movie', 'missing-profile', 1, 'local', 1, 'en', 'en', 'missing', 0)`, titleID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	in.ID, in.ExpectedRevision, in.APIKey, in.Enabled = saved.ID, saved.ConfigRevision, "", true
	if saved, err = source.Save(ctx, in); err != nil {
		t.Fatal(err)
	}
	parser, err := parse.NewParser(parse.Options{Now: func() time.Time { return time.Unix(1000, 0) }})
	if err != nil {
		t.Fatal(err)
	}
	engine := decision.NewEngine(parser, func() time.Time { return time.Unix(1000, 0) })
	outcome := rssHandler(func() *indexer.Source { return source }, db, engine, parser).Run(ctx, nil)
	if outcome.Result != jobs.Retry || outcome.Reason != "rss_incomplete" {
		t.Fatalf("outcome = %+v, want a retry because the good item was not decided", outcome)
	}
	status, err := source.Status(ctx, saved.ID)
	if err != nil || status.State != "failed" || status.Reason != "decision_commit_failed" {
		t.Fatalf("status = %+v, %v, want failed decision_commit_failed", status, err)
	}
	// A later scheduled attempt must not report the recorded failure as a clean
	// pass: the failed source is counted and the pass stays incomplete.
	again := rssHandler(func() *indexer.Source { return source }, db, engine, parser).Run(ctx, nil)
	if again.Result != jobs.Retry || again.Reason != "rss_incomplete" {
		t.Fatalf("second attempt = %+v, want a non-success outcome for the failed source", again)
	}
	if again.Params["failed"] != "1" {
		t.Fatalf("second attempt params = %v, want exactly one failed source", again.Params)
	}
}

// TestRSSDecisionReadErrorIsFailure proves a target read error is counted as a
// failure with a recorded reason, not treated as identity absence.
func TestRSSDecisionReadErrorIsFailure(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	client := outbound.New(outbound.Config{Slot: func(context.Context) (func(), error) { return func() {}, nil }, Version: "test"})
	source := indexer.New(db, client, secret.New(db, dir), indexer.Config{Now: func() time.Time { return time.Unix(1000, 0) }})
	saved, err := source.Save(ctx, indexer.SaveInput{
		Key: "news", Name: "News", Kind: "newznab", BaseURL: "http://peer.test", APIPath: "/api",
		APIKey: "secret-key", APILimit: 10, APIWindowSeconds: 60, GrabLimit: 5, GrabWindowSeconds: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	parser, err := parse.NewParser(parse.Options{Now: func() time.Time { return time.Unix(1000, 0) }})
	if err != nil {
		t.Fatal(err)
	}
	// Removing the target table makes the identity read fail while the status
	// write still succeeds, so the recorded reason is observable.
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `ALTER TABLE title RENAME TO title_offline`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	releases := []indexer.Release{{
		Ref: indexer.ReleaseRef{Key: "g-1"}, Title: "Good.Movie.2024.1080p",
		ProviderIdentities: indexer.ProviderTitleIdentities{
			Movie: &indexer.Fact[int64]{State: indexer.FactKnown, Value: 603, Source: "newznab"},
		},
	}}
	decided, failed := decideRSS(ctx, db, source, decision.NewEngine(parser, func() time.Time { return time.Unix(1000, 0) }), parser, saved.ID, releases)
	if decided != 0 || failed != 1 {
		t.Fatalf("decided=%d failed=%d, want the read error counted as one failure", decided, failed)
	}
	status, err := source.Status(ctx, saved.ID)
	if err != nil || status.State != "failed" || status.Reason != "decision_read_failed" {
		t.Fatalf("status = %+v, %v, want failed decision_read_failed", status, err)
	}
}

// TestScheduledRSSOnOneSlotRuntime proves the scheduled RSS pass reaches the peer
// and commits decisions on a one-slot runtime: the attempt parks its slot for the
// send and retakes it, so the send never waits for the attempt's own permit.
func TestScheduledRSSOnOneSlotRuntime(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	feed := `<rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel>
<item><title>The.Matrix.1999.1080p</title><link>https://peer/1</link><guid>g-1</guid>
<newznab:attr name="tmdbid" value="603"/></item></channel></rss>`
	var served atomic.Int64
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		served.Add(1)
		_, _ = fmt.Fprint(w, feed)
	}))
	defer peer.Close()
	peerURL, err := url.Parse(peer.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(peerURL.Port())
	if err != nil {
		t.Fatal(err)
	}
	var source *indexer.Source
	parser, err := parse.NewParser(parse.Options{Now: func() time.Time { return time.Unix(1000, 0) }})
	if err != nil {
		t.Fatal(err)
	}
	engine := decision.NewEngine(parser, func() time.Time { return time.Unix(1000, 0) })
	runtime, err := jobs.New(db, jobs.Config{
		BackgroundSlots: 1,
		Log:             func(string, ...any) {},
	}, []jobs.Handler{rssHandler(func() *indexer.Source { return source }, db, engine, parser)})
	if err != nil {
		t.Fatalf("jobs.New: %v", err)
	}
	client := outbound.New(outbound.Config{
		Resolver: fixedResolver{"127.0.0.1": {netip.MustParseAddr("127.0.0.1")}},
		Slot:     runtime.Slot,
		Version:  "test",
		Now:      func() time.Time { return time.Unix(1000, 0) },
	})
	source = indexer.New(db, client, secret.New(db, dir), indexer.Config{Now: func() time.Time { return time.Unix(1000, 0) }})
	saved, err := source.Save(ctx, indexer.SaveInput{
		Key: "news", Name: "News", Kind: "newznab", BaseURL: "http://127.0.0.1:" + strconv.Itoa(port),
		APIPath: "/api", APIKey: "secret-key", APILimit: 10, APIWindowSeconds: 60,
		GrabLimit: 5, GrabWindowSeconds: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if err := storedb.New(tx).UpsertIndexerStatus(ctx, storedb.UpsertIndexerStatusParams{
			SourceID: int64(saved.ID), State: "ok", ConfigRevision: saved.ConfigRevision,
		}); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE indexer_config SET enabled = 1 WHERE id = ?`, int64(saved.ID)); err != nil {
			return err
		}
		// The runtime's own due sweep would fire this source again; this proof
		// drives exactly the one scheduled attempt it claims.
		if _, err := tx.ExecContext(ctx, `DELETE FROM schedule WHERE name = ?`, KindIndexerRSS); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO title (metadata_id, kind, name) VALUES ('tmdb:603','movie','The Matrix')`); err != nil {
			return err
		}
		var titleID int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM title WHERE metadata_id = 'tmdb:603'`).Scan(&titleID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO slot (title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			VALUES (?, 'movie', 'movie', 'any', 1, 'local', 1, 'en', 'en', 'missing', 0)`, titleID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		created, _, err := store.EnqueueJob(ctx, tx, store.JobIntent{
			Kind:           KindIndexerRSS,
			Class:          store.JobOptional,
			Lane:           store.JobBackground,
			DedupeKey:      "scheduled-rss-proof",
			ConcurrencyKey: "scheduled-rss-proof",
			MaxAttempts:    rssMaxAttempts,
			DueAt:          time.Now().Add(-time.Minute).Unix(),
		})
		id = created
		return err
	}); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if err := runtime.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		_ = client.Close(context.Background())
		stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = runtime.Stop(stopCtx)
	})

	deadline := time.Now().Add(30 * time.Second)
	for {
		row, err := db.ReadJob(ctx, id)
		if err != nil {
			t.Fatalf("ReadJob: %v", err)
		}
		if row.State == store.JobSucceeded {
			break
		}
		if row.State == store.JobReview || row.State == store.JobFailed {
			t.Fatalf("scheduled RSS ended %s/%s with %d peer requests", row.State, row.ReasonCode, served.Load())
		}
		if time.Now().After(deadline) {
			t.Fatalf("scheduled RSS stayed %s/%s attempts=%d with %d peer requests", row.State, row.ReasonCode, row.Attempts, served.Load())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if served.Load() == 0 {
		t.Fatal("the scheduled RSS pass never reached the peer")
	}
	var passes int
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM decision_pass WHERE title_id = (SELECT id FROM title WHERE metadata_id = 'tmdb:603')`).Scan(&passes)
	}); err != nil {
		t.Fatal(err)
	}
	if passes != 1 {
		t.Fatalf("decision passes = %d, want the scheduled pass's one", passes)
	}
}

// TestScheduledRSSSkipsDisabledSource proves a source whose recorded health no
// longer permits use is skipped once instead of failing the whole campaign.
func TestScheduledRSSSkipsDisabledSource(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	source := indexer.New(db, outbound.New(outbound.Config{Slot: func(context.Context) (func(), error) { return func() {}, nil }, Version: "test"}),
		secret.New(db, dir), indexer.Config{Now: func() time.Time { return time.Unix(1000, 0) }})
	saved, err := source.Save(ctx, indexer.SaveInput{
		Key: "news", Name: "News", Kind: "newznab", BaseURL: "http://peer.test", APIPath: "/api",
		APIKey: "secret-key", APILimit: 10, APIWindowSeconds: 60, GrabLimit: 5, GrabWindowSeconds: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE indexer_config SET enabled = 1 WHERE id = ?`, int64(saved.ID))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	parser, err := parse.NewParser(parse.Options{Now: func() time.Time { return time.Unix(1000, 0) }})
	if err != nil {
		t.Fatal(err)
	}
	outcome := rssHandler(func() *indexer.Source { return source }, db, decision.NewEngine(parser, func() time.Time { return time.Unix(1000, 0) }), parser).Run(ctx, nil)
	if outcome.Result != jobs.Succeeded || outcome.Reason != "rss_complete" {
		t.Fatalf("outcome = %+v, want the disabled source skipped", outcome)
	}
}

// TestDecisionCandidateReleaseJoin proves each committed decision candidate names
// the retained release_cache row of its pass.
func TestDecisionCandidateReleaseJoin(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	feed := `<rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel>
<item><title>The.Matrix.1999.1080p</title><link>https://peer/1</link><guid>g-1</guid>
<newznab:attr name="tmdbid" value="603"/></item></channel></rss>`
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, feed)
	}))
	defer peer.Close()
	client := outbound.New(outbound.Config{Slot: func(context.Context) (func(), error) { return func() {}, nil }, Version: "test"})
	source := indexer.New(db, client, secret.New(db, dir), indexer.Config{Now: func() time.Time { return time.Unix(1000, 0) }})
	saved, err := source.Save(ctx, indexer.SaveInput{
		Key: "news", Name: "News", Kind: "newznab", BaseURL: peer.URL, APIPath: "/api",
		APIKey: "secret-key", APILimit: 10, APIWindowSeconds: 60, GrabLimit: 5, GrabWindowSeconds: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if err := storedb.New(tx).UpsertIndexerStatus(ctx, storedb.UpsertIndexerStatusParams{
			SourceID: int64(saved.ID), State: "ok", ConfigRevision: saved.ConfigRevision,
		}); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE indexer_config SET enabled = 1 WHERE id = ?`, int64(saved.ID)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO title (metadata_id, kind, name) VALUES ('tmdb:603','movie','The Matrix')`); err != nil {
			return err
		}
		var titleID int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM title WHERE metadata_id = 'tmdb:603'`).Scan(&titleID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO slot (title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			VALUES (?, 'movie', 'movie', 'any', 1, 'local', 1, 'en', 'en', 'missing', 0)`, titleID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	parser, err := parse.NewParser(parse.Options{Now: func() time.Time { return time.Unix(1000, 0) }})
	if err != nil {
		t.Fatal(err)
	}
	outcome := rssHandler(func() *indexer.Source { return source }, db, decision.NewEngine(parser, func() time.Time { return time.Unix(1000, 0) }), parser).Run(ctx, nil)
	if outcome.Result != jobs.Succeeded {
		t.Fatalf("outcome = %+v", outcome)
	}
	var joined, candidates int
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM decision_candidate`).Scan(&candidates); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM decision_candidate c
			JOIN release_cache r ON r.key = c.release_ref AND r.source_id = ?`, int64(saved.ID)).Scan(&joined)
	}); err != nil {
		t.Fatal(err)
	}
	if candidates == 0 || joined != candidates {
		t.Fatalf("candidates=%d joined=%d, want every candidate joined to its retained release", candidates, joined)
	}
}

// TestBudgetHoldSurvivesRealStoreRestart proves a stored Retry-After hold and its
// millisecond instant survive a restart and still delay the next send.
func TestBudgetHoldSurvivesRealStoreRestart(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var waits []time.Duration
	now := time.Unix(1000, 0)
	after := func(d time.Duration) <-chan time.Time {
		waits = append(waits, d)
		now = now.Add(d)
		ready := make(chan time.Time, 1)
		ready <- now
		return ready
	}
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
	}))
	defer peer.Close()
	peerURL, err := url.Parse(peer.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(peerURL.Port())
	if err != nil {
		t.Fatal(err)
	}
	op := outbound.Op{
		Name:   "budget.hold",
		Target: &outbound.Target{ID: "peer", Origin: outbound.Origin{Scheme: "http", Host: "peer.test", Port: port}, Private: true},
		Method: http.MethodPost,
		URL:    &url.URL{Scheme: "http", Host: "peer.test:" + strconv.Itoa(port), Path: "/items"},
		Body:   `{"synthetic":true}`,
		Budget: outbound.Budget{Indexer: "hold", Policy: &outbound.Policy{Kind: outbound.BudgetAPI, Limit: 1, WindowSeconds: 60, Revision: 1}},
	}
	first := outbound.New(outbound.Config{
		Resolver: fixedResolver{"peer.test": {netip.MustParseAddr("127.0.0.1")}},
		Slot:     func(context.Context) (func(), error) { return func() {}, nil },
		Now:      func() time.Time { return now }, After: after, Version: "test", Budget: budgetStore{db: db},
	})
	if err := first.RestoreBudget(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := first.Do(ctx, op, nil); err != nil {
		t.Fatalf("first send: %v", err)
	}
	if err := first.Close(ctx); err != nil {
		t.Fatal(err)
	}
	holdUntil := now.Add(3600 * time.Second).UnixMilli()
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE outbound_budget SET hold_until_ms = ?`, holdUntil)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	reopened := outbound.New(outbound.Config{
		Resolver: fixedResolver{"peer.test": {netip.MustParseAddr("127.0.0.1")}},
		Slot:     func(context.Context) (func(), error) { return func() {}, nil },
		Now:      func() time.Time { return now }, After: after, Version: "test", Budget: budgetStore{db: db},
	})
	if err := reopened.RestoreBudget(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close(context.Background()) }()
	if _, err := reopened.Do(ctx, op, nil); err != nil {
		t.Fatalf("restarted send: %v", err)
	}
	if len(waits) == 0 || waits[len(waits)-1] < 3600*time.Second {
		t.Fatalf("restarted waits = %v, want the retained hold", waits)
	}
}

// pinOfCertificate is the SPKI pin the composition stores for one TLS peer.
func pinOfCertificate(t *testing.T, server *httptest.Server) string {
	t.Helper()
	sum := sha256.Sum256(server.Certificate().RawSubjectPublicKeyInfo)
	return base64.StdEncoding.EncodeToString(sum[:])
}

func TestClientConfigComposition(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	setup := auth.NewSetup(db, auth.NewHasher(), dir)
	if _, err := setup.Arm(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if reason, err := secret.New(db, dir).Check(ctx); err != nil || reason != "" {
		t.Fatalf("key check = %q, %v", reason, err)
	}
	log := slog.New(slog.DiscardHandler)
	srv, err := newServer(fakeDist(t), "")
	if err != nil {
		t.Fatal(err)
	}
	effects, err := NewEffects(db, setup, ServeConfig{DataDir: dir, Version: "test"}, log, srv)
	if err != nil {
		t.Fatal(err)
	}
	attach := func() http.Handler {
		srv.Attach(Backend{
			Setup: setup, DB: db, Log: log, Version: "test",
			Library: effects.Library, Metadata: effects.Metadata, Indexer: effects.Indexer,
			Grab: effects.Grab, GrabDrivers: effects.Drivers,
			Clients: effects.Clients, Secrets: effects.Secrets,
		})
		srv.SetState(Ready)
		return srv.http.Handler
	}
	h := attach()
	if _, err := auth.CreateUser(ctx, db, auth.NewHasher(), "owner", password, auth.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	login := request(h, "POST", "/api/v1/session", credentials("owner"))
	if login.Code != http.StatusCreated {
		t.Fatalf("login = %d %s", login.Code, login.Body.String())
	}
	cookie := login.Result().Cookies()[0]
	cookieHeader := cookie.Name + "=" + cookie.Value

	peer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/auth/login":
			http.SetCookie(w, &http.Cookie{Name: "SID", Value: "synthetic"})
			_, _ = io.WriteString(w, "Ok.")
		case "/api/v2/app/version":
			_, _ = io.WriteString(w, "v5.0.0")
		case "/api":
			if r.URL.Query().Get("mode") != "version" {
				http.NotFound(w, r)
				return
			}
			_, _ = io.WriteString(w, `{"version":"4.0.0"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(peer.Close)
	peerURL, err := url.Parse(peer.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(peerURL.Port())
	if err != nil {
		t.Fatal(err)
	}
	pin := pinOfCertificate(t, peer)

	schemaBody := request(h, "GET", "/api/v1/settings/clients/schema?kind=qbittorrent", "", "Cookie", cookieHeader)
	if schemaBody.Code != http.StatusOK {
		t.Fatalf("schema = %d %s", schemaBody.Code, schemaBody.Body.String())
	}
	var schema api.ClientSchema
	if err := json.Unmarshal(schemaBody.Body.Bytes(), &schema); err != nil {
		t.Fatal(err)
	}
	if schema.Implementation != "qbittorrent" || schema.Version == "" || schema.APIVersion == "" {
		t.Fatalf("schema = %+v", schema)
	}
	// The Decypharr qBit profile is an explicit configured triple on the same
	// kind: its schema carries only the supported subset, never startPaused
	// or the remove fields the bridge cannot honour.
	bridgeBody := request(h, "GET", "/api/v1/settings/clients/schema?kind=qbittorrent&implementation=decypharr_qbit&version=2.7&apiVersion=2.7", "", "Cookie", cookieHeader)
	if bridgeBody.Code != http.StatusOK {
		t.Fatalf("bridge schema = %d %s", bridgeBody.Code, bridgeBody.Body.String())
	}
	var bridgeSchema api.ClientSchema
	if err := json.Unmarshal(bridgeBody.Body.Bytes(), &bridgeSchema); err != nil {
		t.Fatal(err)
	}
	if bridgeSchema.Implementation != "decypharr_qbit" || bridgeSchema.Version != "2.7" || bridgeSchema.APIVersion != "2.7" {
		t.Fatalf("bridge schema = %+v", bridgeSchema)
	}
	for _, field := range bridgeSchema.Fields {
		if field.Field == "startPaused" || field.Field == "removeCompletedDownloads" || field.Field == "removeFailedDownloads" {
			t.Fatalf("bridge schema offers unsupported field %q: %+v", field.Field, bridgeSchema.Fields)
		}
	}
	if len(bridgeSchema.Fields) != 3 {
		t.Fatalf("bridge schema fields = %+v, want username/password/category", bridgeSchema.Fields)
	}
	// The rdt-client qBit profile is its own explicit triple on the same
	// kind, with the same unsupported subset absent.
	rdtBody := request(h, "GET", "/api/v1/settings/clients/schema?kind=qbittorrent&implementation=rdt_qbit&version=2.0.142&apiVersion=2.7", "", "Cookie", cookieHeader)
	if rdtBody.Code != http.StatusOK {
		t.Fatalf("rdt schema = %d %s", rdtBody.Code, rdtBody.Body.String())
	}
	var rdtSchema api.ClientSchema
	if err := json.Unmarshal(rdtBody.Body.Bytes(), &rdtSchema); err != nil {
		t.Fatal(err)
	}
	if rdtSchema.Implementation != "rdt_qbit" || rdtSchema.Version != "2.0.142" || rdtSchema.APIVersion != "2.7" || len(rdtSchema.Fields) != 3 {
		t.Fatalf("rdt schema = %+v, want rdt_qbit 2.0.142/2.7 with username/password/category", rdtSchema)
	}
	// The Decypharr SAB profile is an explicit configured triple on the SAB
	// kind: its schema carries only apiKey/category, never the remove fields
	// its forced-payload delete cannot honour.
	sabBridgeBody := request(h, "GET", "/api/v1/settings/clients/schema?kind=sabnzbd&implementation=decypharr_sab&version=2.7&apiVersion=4.5.0", "", "Cookie", cookieHeader)
	if sabBridgeBody.Code != http.StatusOK {
		t.Fatalf("sab bridge schema = %d %s", sabBridgeBody.Code, sabBridgeBody.Body.String())
	}
	var sabBridgeSchema api.ClientSchema
	if err := json.Unmarshal(sabBridgeBody.Body.Bytes(), &sabBridgeSchema); err != nil {
		t.Fatal(err)
	}
	if sabBridgeSchema.Implementation != "decypharr_sab" || sabBridgeSchema.Version != "2.7" || sabBridgeSchema.APIVersion != "4.5.0" {
		t.Fatalf("sab bridge schema = %+v", sabBridgeSchema)
	}
	if len(sabBridgeSchema.Fields) != 2 {
		t.Fatalf("sab bridge schema fields = %+v, want apiKey/category", sabBridgeSchema.Fields)
	}
	for _, field := range sabBridgeSchema.Fields {
		if field.Field == "removeCompletedDownloads" || field.Field == "removeFailedDownloads" {
			t.Fatalf("sab bridge schema offers unsupported field %q: %+v", field.Field, sabBridgeSchema.Fields)
		}
	}
	// The rdt-client SAB profile is its own explicit triple on the SAB
	// kind: apiKey/category only, never the remove fields its
	// FinishedAction=None acknowledgement cannot honour.
	rdtSABBody := request(h, "GET", "/api/v1/settings/clients/schema?kind=sabnzbd&implementation=rdt_sab&version=2.0.142&apiVersion=4.4.0", "", "Cookie", cookieHeader)
	if rdtSABBody.Code != http.StatusOK {
		t.Fatalf("rdt sab schema = %d %s", rdtSABBody.Code, rdtSABBody.Body.String())
	}
	var rdtSABSchema api.ClientSchema
	if err := json.Unmarshal(rdtSABBody.Body.Bytes(), &rdtSABSchema); err != nil {
		t.Fatal(err)
	}
	if rdtSABSchema.Implementation != "rdt_sab" || rdtSABSchema.Version != "2.0.142" || rdtSABSchema.APIVersion != "4.4.0" {
		t.Fatalf("rdt sab schema = %+v", rdtSABSchema)
	}
	if len(rdtSABSchema.Fields) != 2 {
		t.Fatalf("rdt sab schema fields = %+v, want apiKey/category", rdtSABSchema.Fields)
	}
	for _, field := range rdtSABSchema.Fields {
		if field.Field == "removeCompletedDownloads" || field.Field == "removeFailedDownloads" {
			t.Fatalf("rdt sab schema offers unsupported field %q: %+v", field.Field, rdtSABSchema.Fields)
		}
	}

	create := func(req, pinValue string) *httptest.ResponseRecorder {
		body, err := json.Marshal(map[string]any{
			"clientId": "cinema", "requestId": req, "kind": "qbittorrent",
			"implementation": schema.Implementation, "version": schema.Version, "apiVersion": schema.APIVersion,
			"schemaRevision": schema.Revision, "schemaDigest": schema.Digest,
			"fields": []string{"name", "originScheme", "originHost", "originPort", "tlsPin", "category"},
			"values": map[string]any{
				"name": "Cinema", "originScheme": "https", "originHost": "127.0.0.1",
				"originPort": port, "tlsPinSPKI": pinValue, "category": "movies",
			},
			"secrets": []map[string]any{
				{"field": "username", "action": "replace", "value": "admin"},
				{"field": "password", "action": "replace", "value": "correct horse battery"},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		return request(h, "POST", "/api/v1/settings/clients", string(body), "Cookie", cookieHeader)
	}
	created := create(strings.Repeat("a", 32), pin)
	if created.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", created.Code, created.Body.String())
	}
	for _, sentinel := range []string{pin, "correct horse battery"} {
		if strings.Contains(created.Body.String(), sentinel) {
			t.Fatal("create response echoed a pin or credential")
		}
	}
	var view api.ClientView
	if err := json.Unmarshal(created.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if !view.PinConfigured || view.ID != "cinema" || !slices.Equal(view.Credentials, []string{"password", "username"}) {
		t.Fatalf("view = %+v", view)
	}

	testRoute := "/api/v1/settings/clients/cinema/test"
	if w := request(h, "POST", testRoute, "", "Cookie", cookieHeader); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"state":"ok"`) {
		t.Fatalf("test = %d %s", w.Code, w.Body.String())
	}

	// A rotated certificate stops on the stored pin until the owner saves the
	// confirmed replacement pin.
	other := strings.Repeat("A", 43) + "="
	patch := func(req string, revision int64, pinValue string) *httptest.ResponseRecorder {
		body, err := json.Marshal(map[string]any{
			"requestId": req, "expectedRevision": revision,
			"schemaRevision": schema.Revision, "schemaDigest": schema.Digest,
			"fields":  []string{"tlsPin"},
			"values":  map[string]any{"tlsPinSPKI": pinValue},
			"secrets": []map[string]any{},
		})
		if err != nil {
			t.Fatal(err)
		}
		return request(h, "PATCH", "/api/v1/settings/clients/cinema", string(body), "Cookie", cookieHeader)
	}
	repinned := patch(strings.Repeat("b", 32), view.Revision, other)
	if repinned.Code != http.StatusOK {
		t.Fatalf("re-pin = %d %s", repinned.Code, repinned.Body.String())
	}
	if w := request(h, "POST", testRoute, "", "Cookie", cookieHeader); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "client_pin_mismatch") {
		t.Fatalf("rotated pin test = %d %s", w.Code, w.Body.String())
	}
	if w := patch(strings.Repeat("c", 32), view.Revision+1, pin); w.Code != http.StatusOK {
		t.Fatalf("restore pin = %d %s", w.Code, w.Body.String())
	}
	if w := request(h, "POST", testRoute, "", "Cookie", cookieHeader); w.Code != http.StatusOK {
		t.Fatalf("re-pinned test = %d %s", w.Code, w.Body.String())
	}

	// Switching the kind refetches the other inventory and creates with that kind.
	sabSchemaBody := request(h, "GET", "/api/v1/settings/clients/schema?kind=sabnzbd", "", "Cookie", cookieHeader)
	if sabSchemaBody.Code != http.StatusOK {
		t.Fatalf("sab schema = %d %s", sabSchemaBody.Code, sabSchemaBody.Body.String())
	}
	var sabSchema api.ClientSchema
	if err := json.Unmarshal(sabSchemaBody.Body.Bytes(), &sabSchema); err != nil {
		t.Fatal(err)
	}
	maskedKey := false
	for _, field := range sabSchema.Fields {
		maskedKey = maskedKey || (field.Field == "apiKey" && field.Masked)
	}
	if sabSchema.Implementation != "sabnzbd" || sabSchema.Version != "4.0.0" || !maskedKey {
		t.Fatalf("sab schema = %+v, want the refetched SABnzbd inventory", sabSchema)
	}
	sabBody, err := json.Marshal(map[string]any{
		"clientId": "usenet", "requestId": strings.Repeat("d", 32), "kind": "sabnzbd",
		"implementation": sabSchema.Implementation, "version": sabSchema.Version, "apiVersion": sabSchema.APIVersion,
		"schemaRevision": sabSchema.Revision, "schemaDigest": sabSchema.Digest,
		"fields": []string{"name", "originScheme", "originHost", "originPort", "tlsPin", "category"},
		"values": map[string]any{
			"name": "Usenet", "originScheme": "https", "originHost": "127.0.0.1",
			"originPort": port, "tlsPinSPKI": pin, "category": "tv",
		},
		"secrets": []map[string]any{
			{"field": "apiKey", "action": "replace", "value": "sab-key"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	createdSAB := request(h, "POST", "/api/v1/settings/clients", string(sabBody), "Cookie", cookieHeader)
	if createdSAB.Code != http.StatusCreated {
		t.Fatalf("sab create = %d %s", createdSAB.Code, createdSAB.Body.String())
	}
	if strings.Contains(createdSAB.Body.String(), "sab-key") {
		t.Fatal("sab create response echoed its credential")
	}
	var sabView api.ClientView
	if err := json.Unmarshal(createdSAB.Body.Bytes(), &sabView); err != nil {
		t.Fatal(err)
	}
	if sabView.ID != "usenet" || sabView.Kind != "sabnzbd" {
		t.Fatalf("sab view = %+v, want the kind the body named", sabView)
	}

	// Restart: the same data directory recomposes the client and its Test runs.
	if err := effects.Spool.Close(); err != nil {
		t.Fatal(err)
	}
	if err := effects.Outbound.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(ctx, filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	restartedSetup := auth.NewSetup(reopened, auth.NewHasher(), dir)
	restarted, err := newServer(fakeDist(t), "")
	if err != nil {
		t.Fatal(err)
	}
	restartedEffects, err := NewEffects(reopened, restartedSetup, ServeConfig{DataDir: dir, Version: "test"}, log, restarted)
	if err != nil {
		t.Fatal(err)
	}
	restarted.Attach(Backend{
		Setup: restartedSetup, DB: reopened, Log: log, Version: "test",
		Library: restartedEffects.Library, Metadata: restartedEffects.Metadata, Indexer: restartedEffects.Indexer,
		Grab: restartedEffects.Grab, GrabDrivers: restartedEffects.Drivers,
		Clients: restartedEffects.Clients, Secrets: restartedEffects.Secrets,
	})
	restarted.SetState(Ready)
	restartedHandler := restarted.http.Handler
	again := request(restartedHandler, "POST", "/api/v1/session", credentials("owner"))
	if again.Code != http.StatusCreated {
		t.Fatalf("restart login = %d %s", again.Code, again.Body.String())
	}
	againCookie := again.Result().Cookies()[0]
	againHeader := againCookie.Name + "=" + againCookie.Value
	if w := request(restartedHandler, "GET", "/api/v1/settings/clients/cinema", "", "Cookie", againHeader); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"pinConfigured":true`) {
		t.Fatalf("restart read = %d %s", w.Code, w.Body.String())
	}
	if w := request(restartedHandler, "POST", testRoute, "", "Cookie", againHeader); w.Code != http.StatusOK {
		t.Fatalf("restart test = %d %s", w.Code, w.Body.String())
	}
	if w := request(restartedHandler, "GET", "/api/v1/settings/clients/usenet", "", "Cookie", againHeader); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"kind":"sabnzbd"`) {
		t.Fatalf("restart sab read = %d %s", w.Code, w.Body.String())
	}
	if w := request(restartedHandler, "POST", "/api/v1/settings/clients/usenet/test", "", "Cookie", againHeader); w.Code != http.StatusOK {
		t.Fatalf("restart sab test = %d %s", w.Code, w.Body.String())
	}
}

// TestSearchBudgetIsRefused proves a spent search budget answers the documented
// 429 instead of a 200 "unavailable" the SPA cannot tell from a quiet source.
func TestSearchBudgetIsRefused(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer peer.Close()
	client := outbound.New(outbound.Config{
		Slot: func(context.Context) (func(), error) { return func() {}, nil },
		After: func(time.Duration) <-chan time.Time {
			ready := make(chan time.Time, 1)
			ready <- time.Now()
			return ready
		},
		Version: "test",
	})
	source := indexer.New(db, client, secret.New(db, dir), indexer.Config{Now: func() time.Time { return time.Unix(1000, 0) }})
	saved, err := source.Save(ctx, indexer.SaveInput{
		Key: "news", Name: "News", Kind: "newznab", BaseURL: peer.URL, APIPath: "/api",
		APIKey: "secret-key", APILimit: 10, APIWindowSeconds: 60, GrabLimit: 5, GrabWindowSeconds: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if err := storedb.New(tx).UpsertIndexerStatus(ctx, storedb.UpsertIndexerStatusParams{
			SourceID: int64(saved.ID), State: "ok", ConfigRevision: saved.ConfigRevision,
		}); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE indexer_config SET enabled = 1 WHERE id = ?`, int64(saved.ID))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	srv, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	srv.Attach(Backend{Indexer: source})
	_, err = srv.SearchIndexer(ctx, int64(saved.ID), "Dune")
	var problem *api.Problem
	if !errors.As(err, &problem) || problem.Status != http.StatusTooManyRequests || problem.Code != "budget_exhausted" {
		t.Fatalf("search = %v, want 429 budget_exhausted", err)
	}
}

// TestSearchCapabilityUnsupported proves a mode the stored caps declare
// unavailable is refused as the documented 422 before any provider send.
func TestSearchCapabilityUnsupported(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var searches atomic.Int64
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		searches.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer peer.Close()
	client := outbound.New(outbound.Config{
		Slot:    func(context.Context) (func(), error) { return func() {}, nil },
		Version: "test",
	})
	source := indexer.New(db, client, secret.New(db, dir), indexer.Config{Now: func() time.Time { return time.Unix(1000, 0) }})
	saved, err := source.Save(ctx, indexer.SaveInput{
		Key: "news", Name: "News", Kind: "newznab", BaseURL: peer.URL, APIPath: "/api",
		APIKey: "secret-key", APILimit: 10, APIWindowSeconds: 60, GrabLimit: 5, GrabWindowSeconds: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(indexer.Capabilities{
		Protocol: "usenet", Representation: "newznab",
		SearchModes: []indexer.Mode{{Mode: "movie", State: "unsupported"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		if err := q.UpsertIndexerCapability(ctx, storedb.UpsertIndexerCapabilityParams{
			SourceID: int64(saved.ID), Revision: 1, ConfigRevision: saved.ConfigRevision,
			Protocol: "usenet", Representation: "newznab", Payload: string(payload), TestedAt: 1000,
		}); err != nil {
			return err
		}
		if err := q.UpsertIndexerStatus(ctx, storedb.UpsertIndexerStatusParams{
			SourceID: int64(saved.ID), State: "ok", ConfigRevision: saved.ConfigRevision, CapabilityRevision: 1,
		}); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE indexer_config SET enabled = 1 WHERE id = ?`, int64(saved.ID))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	srv, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	srv.Attach(Backend{Indexer: source})
	_, err = srv.SearchIndexer(ctx, int64(saved.ID), "Dune")
	var problem *api.Problem
	if !errors.As(err, &problem) || problem.Status != http.StatusUnprocessableEntity || problem.Code != "capability_unsupported" {
		t.Fatalf("search = %v, want 422 capability_unsupported", err)
	}
	if searches.Load() != 0 {
		t.Fatalf("provider got %d calls, want none", searches.Load())
	}
}

// repeatBytes yields one unit repeatedly for a fixed byte count.
type repeatBytes struct {
	unit []byte
	left int64
	off  int
}

func (r *repeatBytes) Read(p []byte) (int, error) {
	if r.left <= 0 {
		return 0, io.EOF
	}
	n := copy(p, r.unit[r.off:])
	r.off += n
	if r.off == len(r.unit) {
		r.off = 0
	}
	if int64(n) > r.left {
		n = int(r.left)
	}
	r.left -= int64(n)
	return n, nil
}

// heapSampler records the largest heap in use while one stream is read, so a
// whole-file buffer is a visible oracle rather than a timing guess.
type heapSampler struct {
	r        io.Reader
	read     int64
	sampleAt int64
	peak     uint64
}

func (h *heapSampler) Read(p []byte) (int, error) {
	n, err := h.r.Read(p)
	h.read += int64(n)
	if h.read >= h.sampleAt {
		h.sampleAt += 256 << 10
		var stats runtime.MemStats
		runtime.ReadMemStats(&stats)
		if stats.HeapAlloc > h.peak {
			h.peak = stats.HeapAlloc
		}
	}
	return n, err
}

func TestGrabStreamComposition(t *testing.T) {
	const size = grabStreamTestSize
	const tail = `</segments></file></nzb>`
	const prefix = `<?xml version="1.0" encoding="UTF-8"?><nzb><file subject="x" poster="y" date="1"><segments>`
	unit := []byte("<segment bytes=\"1\" number=\"1\">" + strings.Repeat("a", 60<<10) + "</segment>")
	repeats := (size - int64(len(prefix)) - int64(len(tail))) / int64(len(unit))
	pad := size - int64(len(prefix)) - int64(len(tail)) - repeats*int64(len(unit))
	stream := io.MultiReader(
		strings.NewReader(prefix),
		&repeatBytes{unit: unit, left: repeats * int64(len(unit))},
		strings.NewReader(strings.Repeat(" ", int(pad))+tail),
	)

	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	download := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/get/1" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.Copy(w, stream)
	}))
	defer download.Close()
	source := indexer.New(db, outbound.New(outbound.Config{
		Slot: func(context.Context) (func(), error) { return func() {}, nil }, Version: "test",
	}), secret.New(db, dir), indexer.Config{Now: func() time.Time { return time.Unix(1000, 0) }})
	saved, err := source.Save(ctx, indexer.SaveInput{
		Key: "news", Name: "News", Kind: "newznab", BaseURL: download.URL, APIPath: "/api",
		APIKey: "secret-key", APILimit: 10, APIWindowSeconds: 60, GrabLimit: 5, GrabWindowSeconds: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	var releaseID int64
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if err := storedb.New(tx).UpsertIndexerStatus(ctx, storedb.UpsertIndexerStatusParams{
			SourceID: int64(saved.ID), State: "ok", ConfigRevision: saved.ConfigRevision,
		}); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE indexer_config SET enabled = 1 WHERE id = ?`, int64(saved.ID)); err != nil {
			return err
		}
		artifactID, err := storedb.New(tx).InsertReleaseArtifact(ctx, storedb.InsertReleaseArtifactParams{
			Kind: "nzb", Staging: "unknown", Locator: download.URL + "/get/1", CreatedAt: 1,
		})
		if err != nil {
			return err
		}
		releaseID, err = storedb.New(tx).InsertRelease(ctx, storedb.InsertReleaseParams{
			SourceID: int64(saved.ID), Key: "rel-11", Revision: 1, Protocol: "usenet", Name: "Dune 2021 1080p",
			ArtifactID: sql.NullInt64{Int64: artifactID, Valid: true}, Body: `{}`, CreatedAt: 1,
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}

	spool, err := grab.OpenSpool(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = spool.Close() }()
	writer, err := spool.Begin("nzb")
	if err != nil {
		t.Fatal(err)
	}
	runtime.GC()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)
	sampler := &heapSampler{}
	sink := &outbound.BodySink{MaxDecodedBytes: writer.Max(), Consume: func(ctx context.Context, r io.Reader) error {
		sampler.r = r
		return writer.Consume(ctx, sampler)
	}}
	fetched, err := grab.NewSourceFetcher(source).FetchArtifact(ctx, indexer.ReleaseRef{
		ID: indexer.ReleaseID(releaseID), Revision: 1,
	}, sink)
	if err != nil {
		t.Fatalf("%d MiB fetch: %v", size>>20, err)
	}
	if fetched.Magnet != "" {
		t.Fatalf("fetch = %+v, want the streamed artifact", fetched)
	}
	artifact, manifest, err := writer.Finish()
	if err != nil {
		t.Fatal(err)
	}
	if manifest.SizeBytes != size || manifest.Kind != "nzb" {
		t.Fatalf("manifest = %+v", manifest)
	}
	if sampler.peak == 0 {
		t.Fatal("the heap oracle never sampled the download")
	}
	if sampler.peak > before.HeapAlloc && sampler.peak-before.HeapAlloc > 64<<20 {
		t.Fatalf("the download grew the heap by %d bytes, want a bounded stream", sampler.peak-before.HeapAlloc)
	}

	received := sha256.New()
	var uploaded int64
	var mu sync.Mutex
	peer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/auth/login":
			http.SetCookie(w, &http.Cookie{Name: "SID", Value: "synthetic"})
			_, _ = io.WriteString(w, "Ok.")
		case "/api/v2/torrents/add":
			buffered := bufio.NewReader(r.Body)
			line, err := buffered.ReadString('\n')
			if err != nil {
				t.Errorf("boundary: %v", err)
				return
			}
			boundary := strings.TrimSuffix(strings.TrimSpace(line), "--")
			boundary = strings.TrimPrefix(boundary, "--")
			reader := multipart.NewReader(io.MultiReader(strings.NewReader(line), buffered), boundary)
			for {
				part, err := reader.NextPart()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Errorf("part: %v", err)
					return
				}
				if part.FormName() == "torrents" {
					n, err := io.Copy(received, part)
					if err != nil {
						t.Errorf("copy: %v", err)
					}
					mu.Lock()
					uploaded = n
					mu.Unlock()
				}
			}
			_, _ = io.WriteString(w, "Ok.")
		default:
			http.NotFound(w, r)
		}
	}))
	defer peer.Close()
	peerURL, err := url.Parse(peer.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(peerURL.Port())
	if err != nil {
		t.Fatal(err)
	}
	pin := pinOfCertificate(t, peer)
	httpClient := outbound.New(outbound.Config{
		Slot:      func(context.Context) (func(), error) { return func() {}, nil },
		Version:   "test",
		Transport: client.PinnedTransport(pin),
	})
	cfg := client.ClientConfig{
		ID: "cinema", Kind: client.ClientQBittorrent, Name: "Cinema", Enabled: true, Protocol: client.ProtocolTorrent,
		Priority: 5, Implementation: "qbittorrent", Version: "5.0.0", APIVersion: "2",
		OriginScheme: "https", OriginHost: "127.0.0.1", OriginPort: port, TLSPinSPKI: pin,
		ScopeRevision: 1, Settings: map[string]string{},
	}
	driver, err := client.NewQBittorrent(cfg, httpClient, map[string][]byte{"username": []byte("admin"), "password": []byte("secret")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := driver.Add(t.Context(), client.Submission{ReleaseKey: "rel-11", Title: "Dune", Protocol: client.ProtocolTorrent, ClientID: "cinema"}, artifact); err != nil {
		t.Fatalf("upload: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if uploaded != size {
		t.Fatalf("receiver bytes = %d, want %d", uploaded, size)
	}
	if got := hex.EncodeToString(received.Sum(nil)); got != manifest.SHA256 {
		t.Fatalf("receiver digest = %s, want %s", got, manifest.SHA256)
	}
}

// TestMovieManagementComposition proves the production start attaches the
// rooted registry and placer to the backend: the management and naming reads
// answer from served state on the initial and the restarted composition
// instead of refusing recovering.
func TestMovieManagementComposition(t *testing.T) {
	media := t.TempDir()
	t.Setenv("BOXSET_MEDIA_ROOT", media)
	dir := t.TempDir()
	start := func() *Serving {
		t.Helper()
		serving, err := Start(t.Context(), ServeConfig{
			DataDir:      dir,
			Port:         "0",
			Version:      "test",
			SetupHint:    "boxset setup-token",
			Log:          testLog,
			CrashMonitor: func(string) (func(), error) { return func() {}, nil },
			Boot:         "this-boot",
		})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		return serving
	}
	check := func(serving *Serving) {
		t.Helper()
		backend := serving.srv.backend.Load()
		if backend == nil || backend.Roots == nil || backend.Placer == nil {
			t.Fatalf("backend attachment = %+v", backend)
		}
		view, err := serving.srv.NamingSettings(t.Context(), auth.Actor{}, api.NamingQuery{RootID: "media"})
		if err != nil {
			t.Fatalf("NamingSettings: %v", err)
		}
		if !view.ReadOnly || view.UnavailableReason != nil || len(view.Examples) != 2 {
			t.Fatalf("naming view = %+v", view)
		}
		if view.Examples[0].Basis != "synthetic" || view.Examples[0].RelativePath != nil {
			t.Fatalf("synthetic example = %+v", view.Examples[0])
		}
		_, err = serving.srv.GetMovieManagement(t.Context(), auth.Actor{}, 99, api.MovieReadQuery{})
		var problem *api.Problem
		if !errors.As(err, &problem) || problem.Code != "movie_not_found" {
			t.Fatalf("management read = %v, want the attached owner's not-found", err)
		}
	}
	for round := range 2 {
		serving := start()
		if serving.State != Ready {
			t.Fatalf("round %d state = %q", round, serving.State)
		}
		check(serving)
		ctx, cancel := context.WithTimeout(context.Background(), DrainTimeout)
		if err := serving.Stop(ctx); err != nil {
			cancel()
			t.Fatalf("round %d Stop: %v", round, err)
		}
		cancel()
	}
}

// restoredLocatingDriver resolves the client identity it is asked about and
// reports every other item as no longer held.
type restoredLocatingDriver struct {
	completedDriver
	located *[]string
}

func (d restoredLocatingDriver) Locate(_ context.Context, ref client.ItemRef) (client.SelectedMember, error) {
	*d.located = append(*d.located, ref.ClientID+"/"+ref.ItemID)
	if ref.ItemID != "restored-9" {
		return client.SelectedMember{}, client.ErrItemNotFound
	}
	return client.SelectedMember{ItemRef: ref, Name: "Restored"}, nil
}

// TestRestoredItemsReconcileBeforeAutomation proves the restored unknown items
// are resolved through their client before any automation start, that a
// missing item stays review-only, and that a transport refusal is returned.
func TestRestoredItemsReconcileBeforeAutomation(t *testing.T) {
	ctx := t.Context()
	w := newManagementWorld(t)
	if err := w.in.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO client_config
			(id, revision, kind, name, enabled, protocol, priority, implementation, version, api_version,
			 origin_scheme, origin_host, origin_port, scope_revision, settings, created_at, updated_at)
			VALUES ('cinema', 1, 'qbittorrent', 'Cinema', 1, 'torrent', 5, 'qbittorrent', '5.0', '2.8',
			 'http', '127.0.0.1', 8080, 1, '{}', 1, 1)`); err != nil {
			return err
		}
		for sequence, item := range []string{"restored-9", "gone-9"} {
			if _, err := tx.ExecContext(ctx, `INSERT INTO download_observation
				(client_id, item_id, generation, sequence, state, reason, observed_at)
				VALUES ('cinema', ?, 1, ?, 'completed', '', 1)`, item, sequence+1); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	machine := queue.NewMachine(w.in.db)
	machine.Now = func() time.Time { return time.Unix(1000, 0) }
	var located []string
	source := grab.DriverFunc(func(_ context.Context, clientID string) (client.Driver, error) {
		if clientID != "cinema" {
			return nil, client.ErrConfigNotFound
		}
		return restoredLocatingDriver{located: &located}, nil
	})
	if err := reconcileRestored(ctx, machine, source); err != nil {
		t.Fatalf("restored reconcile: %v", err)
	}
	if !slices.Equal(located, []string{"cinema/restored-9", "cinema/gone-9"}) {
		t.Fatalf("located = %v", located)
	}

	// A transport failure is not a missing item: automation must not start over
	// an unresolved restore.
	sentinel := errors.New("client unavailable")
	source = grab.DriverFunc(func(context.Context, string) (client.Driver, error) {
		return nil, sentinel
	})
	if err := reconcileRestored(ctx, machine, source); !errors.Is(err, sentinel) {
		t.Fatalf("transport refusal = %v", err)
	}
}

// TestReconcileRestoredSkipsDisabledClientsAndPagesObservations proves the
// startup reconcile never builds a driver for a disabled client and drains
// every observation page past the first bounded read.
func TestReconcileRestoredSkipsDisabledClientsAndPagesObservations(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		for _, client := range []struct {
			id      string
			name    string
			enabled int
		}{{"online", "Online", 1}, {"paused", "Paused", 0}} {
			if _, err := tx.ExecContext(ctx, `INSERT INTO client_config
				(id, revision, kind, name, enabled, protocol, priority, implementation, version, api_version,
				 origin_scheme, origin_host, origin_port, scope_revision, settings, created_at, updated_at)
				VALUES (?, 1, 'qbittorrent', ?, ?, 'torrent', 5, 'qbittorrent', '5.0', '2.8',
				 'http', '127.0.0.1', 8080, 1, '{}', 1, 1)`, client.id, client.name, client.enabled); err != nil {
				return err
			}
		}
		for sequence := range 60 {
			if _, err := tx.ExecContext(ctx, `INSERT INTO download_observation
				(client_id, item_id, generation, sequence, state, reason, observed_at)
				VALUES ('online', ?, 1, ?, 'completed', '', 1)`, fmt.Sprintf("item-%03d", sequence), sequence); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO download_observation
			(client_id, item_id, generation, sequence, state, reason, observed_at)
			VALUES ('paused', 'paused-item', 1, 0, 'completed', '', 1)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	machine := queue.NewMachine(db)
	machine.Now = func() time.Time { return time.Unix(1000, 0) }
	var located []string
	source := grab.DriverFunc(func(_ context.Context, clientID string) (client.Driver, error) {
		if clientID != "online" {
			t.Fatalf("driver built for client %q", clientID)
		}
		return restoredLocatingDriver{located: &located}, nil
	})
	if err := reconcileRestored(ctx, machine, source); err != nil {
		t.Fatalf("restored reconcile: %v", err)
	}
	if len(located) != 60 {
		t.Fatalf("located %d observations, want 60", len(located))
	}
	for _, ref := range located {
		if !strings.HasPrefix(ref, "online/") {
			t.Fatalf("disabled client item reached its driver: %q", ref)
		}
	}
}

// TestReconcileRestoredOverBoundConverges proves a restored population past the
// reconcile bound no longer fails startup: the reconciled prefix runs, the
// remainder stays the retained unknown review, and every later boot repeats the
// same bounded pass instead of refusing.
func TestReconcileRestoredOverBoundConverges(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO client_config
			(id, revision, kind, name, enabled, protocol, priority, implementation, version, api_version,
			 origin_scheme, origin_host, origin_port, scope_revision, settings, created_at, updated_at)
			VALUES ('cinema', 1, 'qbittorrent', 'Cinema', 1, 'torrent', 5, 'qbittorrent', '5.0', '2.8',
			 'http', '127.0.0.1', 8080, 1, '{}', 1, 1)`); err != nil {
			return err
		}
		for sequence := range maxRestoredObservations + 1 {
			if _, err := tx.ExecContext(ctx, `INSERT INTO download_observation
				(client_id, item_id, generation, sequence, state, reason, observed_at)
				VALUES ('cinema', ?, 1, ?, 'completed', 'no_tracked_work', 1)`,
				fmt.Sprintf("item-%04d", sequence), sequence); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	machine := queue.NewMachine(db)
	machine.Now = func() time.Time { return time.Unix(1000, 0) }
	var located []string
	source := grab.DriverFunc(func(_ context.Context, clientID string) (client.Driver, error) {
		if clientID != "cinema" {
			return nil, client.ErrConfigNotFound
		}
		return restoredLocatingDriver{located: &located}, nil
	})
	for boot := range 2 {
		if err := reconcileRestored(ctx, machine, source); err != nil {
			t.Fatalf("boot %d reconcile = %v, want the over-bound remainder left as review", boot, err)
		}
	}
	// Only the bounded prefix reached its driver; the remainder still surfaces
	// as the retained unknown review instead of disappearing.
	if len(located) != maxRestoredObservations*2 {
		t.Fatalf("located %d observations over two boots, want %d", len(located), maxRestoredObservations*2)
	}
	observations, err := machine.UntrackedObservations(ctx, 0, 500)
	if err != nil {
		t.Fatal(err)
	}
	if observations.Total != maxRestoredObservations+1 || !observations.More ||
		len(observations.Observations) != 500 {
		t.Fatalf("retained review = %d rows of %d total, more %v",
			len(observations.Observations), observations.Total, observations.More)
	}
}

// TestRestoreQueueReviewRowsOverHTTP proves the activity queue HTTP surface
// carries the restored unknown items as review rows with no invented title,
// slot or client assignment.
func TestRestoreQueueReviewRowsOverHTTP(t *testing.T) {
	in, cookie := signedIn(t, "")
	ctx := t.Context()
	if err := in.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO client_config
			(id, revision, kind, name, enabled, protocol, priority, implementation, version, api_version,
			 origin_scheme, origin_host, origin_port, scope_revision, settings, created_at, updated_at)
			VALUES ('cinema', 1, 'qbittorrent', 'Cinema', 1, 'torrent', 5, 'qbittorrent', '5.0', '2.8',
			 'http', '127.0.0.1', 8080, 1, '{}', 1, 1)`); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO download_observation
			(client_id, item_id, generation, sequence, state, reason, observed_at)
			VALUES ('cinema', 'restored-9', 1, 1, 'completed', 'no_tracked_work', 1)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	backend := *in.s.backend.Load()
	backend.Queue = queue.NewMachine(in.db)
	in.s.Attach(backend)

	w := request(in.h, "GET", "/api/v1/activity/queue", "", "Cookie", cookie.Name+"="+cookie.Value)
	if w.Code != http.StatusOK {
		t.Fatalf("queue status = %d: %s", w.Code, w.Body.String())
	}
	var page struct {
		Queue *struct {
			Review []struct {
				ClientID  string `json:"clientId"`
				ItemID    string `json:"itemId"`
				State     string `json:"state"`
				Code      string `json:"code"`
				Review    bool   `json:"review"`
				Reconcile bool   `json:"reconcile"`
			} `json:"review"`
		} `json:"queue"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.Queue == nil || len(page.Queue.Review) != 1 {
		t.Fatalf("review rows = %+v", page)
	}
	row := page.Queue.Review[0]
	if row.ClientID != "cinema" || row.ItemID != "restored-9" || row.State != "completed" ||
		row.Code != identify.CodeUnknownAfterRestore || !row.Review || !row.Reconcile {
		t.Fatalf("review row = %+v", row)
	}
}

// TestRestoreQueueReviewRowsPageOverHTTP proves the review rows page through
// their own cursor: items past the first bounded read reach the activity surface
// with the full total and a more flag.
func TestRestoreQueueReviewRowsPageOverHTTP(t *testing.T) {
	in, cookie := signedIn(t, "")
	ctx := t.Context()
	if err := in.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO client_config
			(id, revision, kind, name, enabled, protocol, priority, implementation, version, api_version,
			 origin_scheme, origin_host, origin_port, scope_revision, settings, created_at, updated_at)
			VALUES ('cinema', 1, 'qbittorrent', 'Cinema', 1, 'torrent', 5, 'qbittorrent', '5.0', '2.8',
			 'http', '127.0.0.1', 8080, 1, '{}', 1, 1)`); err != nil {
			return err
		}
		for sequence := range 60 {
			if _, err := tx.ExecContext(ctx, `INSERT INTO download_observation
				(client_id, item_id, generation, sequence, state, reason, observed_at)
				VALUES ('cinema', ?, 1, ?, 'completed', 'no_tracked_work', 1)`,
				fmt.Sprintf("restored-%02d", sequence), sequence); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	backend := *in.s.backend.Load()
	backend.Queue = queue.NewMachine(in.db)
	in.s.Attach(backend)

	type reviewPage struct {
		Queue *struct {
			Review []struct {
				ItemID string `json:"itemId"`
			} `json:"review"`
			ReviewTotal int64 `json:"reviewTotal"`
			ReviewMore  bool  `json:"reviewMore"`
			ReviewNext  int64 `json:"reviewNext"`
		} `json:"queue"`
	}
	get := func(query string) reviewPage {
		t.Helper()
		w := request(in.h, "GET", "/api/v1/activity/queue"+query, "", "Cookie", cookie.Name+"="+cookie.Value)
		if w.Code != http.StatusOK {
			t.Fatalf("queue status = %d: %s", w.Code, w.Body.String())
		}
		var page reviewPage
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		if page.Queue == nil {
			t.Fatalf("queue arm missing: %s", w.Body.String())
		}
		return page
	}
	first := get("?reviewLimit=50").Queue
	if len(first.Review) != 50 || first.ReviewTotal != 60 || !first.ReviewMore || first.ReviewNext == 0 {
		t.Fatalf("first review page = %d rows, total %d, more %v, next %d",
			len(first.Review), first.ReviewTotal, first.ReviewMore, first.ReviewNext)
	}
	second := get(fmt.Sprintf("?reviewLimit=50&reviewAfter=%d", first.ReviewNext)).Queue
	if len(second.Review) != 10 || second.ReviewTotal != 60 || second.ReviewMore {
		t.Fatalf("second review page = %d rows, total %d, more %v",
			len(second.Review), second.ReviewTotal, second.ReviewMore)
	}
	if second.Review[0].ItemID == first.Review[0].ItemID {
		t.Fatalf("review pages overlap at %q", second.Review[0].ItemID)
	}
}

// managementWorld is one real store, one configured media root and one movie
// whose file is registered under a non-current name, so the management surface
// runs its real preview, placement and read paths.
type managementWorld struct {
	in     *installation
	cookie *http.Cookie
	title  int64
	slot   int64
	fileID int64
	media  string
	reg    *fileplace.Registry
	lib    *library.Library
}

func newManagementWorld(t *testing.T) *managementWorld {
	t.Helper()
	ctx := t.Context()
	in, cookie := signedIn(t, "")
	media := t.TempDir()
	oldPath := "Incoming (2026)/Old Name.mkv"
	if err := os.MkdirAll(filepath.Join(media, filepath.Dir(oldPath)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(media, oldPath), []byte("media bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	lib := library.New(in.db)
	libraryID, err := lib.AddLibrary(ctx, library.LibrarySpec{
		Name: "Movies",
		Defaults: library.LibraryDefaults{
			Monitored: true, NamingLanguage: "en", SearchLanguage: "en", Profile: "HD-1080p",
		},
		Template: []library.TemplateSlot{{Key: "movie", Primary: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	year := 1999
	detail, err := lib.AddMovie(ctx, library.AddMovieRequest{
		LibraryID: libraryID, Profile: "HD-1080p", Monitored: true,
		Facts: metadata.MovieFacts{TMDBID: 603, Title: "The Matrix", Year: &year},
	})
	if err != nil {
		t.Fatal(err)
	}
	reg := fileplace.NewRegistry()
	if err := reg.Register("media", media); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.ObserveRoot(ctx, "media"); err != nil {
		t.Fatal(err)
	}
	var fileID int64
	if err := in.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE movie_policy
			SET root_id = 'media', root_revision = 1, naming_revision = 1 WHERE title_id = ?`, int64(detail.ID)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE file_naming_config SET movie_rename = 1`); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO file (slot_id, root_key, relative_path, size_bytes, quality)
			VALUES (?, 'media', ?, 11, 'webdl-1080p')`, int64(detail.SlotID), oldPath)
		if err != nil {
			return err
		}
		fileID, err = res.LastInsertId()
		return err
	}); err != nil {
		t.Fatal(err)
	}
	b := *in.s.backend.Load()
	b.Library = lib
	b.Roots = reg
	b.Placer = fileplace.NewPlacer(reg, in.db)
	in.s.Attach(b)
	return &managementWorld{in: in, cookie: cookie, title: int64(detail.ID), slot: int64(detail.SlotID),
		fileID: fileID, media: media, reg: reg, lib: lib}
}

func (w *managementWorld) post(t *testing.T, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	return request(w.in.h, "POST", path, body, "Cookie", w.cookie.Name+"="+w.cookie.Value)
}

// TestManagementRenameRealStore proves the HTTP rename flow over the real
// store: the destination bytes move, the registered path and the management
// read follow, and the publication link carries the file with no selection.
func TestManagementRenameRealStore(t *testing.T) {
	ctx := t.Context()
	w := newManagementWorld(t)
	base := "/api/v1/movies/" + strconv.FormatInt(w.title, 10) + "/rename"

	previewed := w.post(t, base, `{"action":"preview"}`)
	if previewed.Code != http.StatusOK {
		t.Fatalf("preview status = %d, body = %s", previewed.Code, previewed.Body.String())
	}
	var preview api.RenameResult
	if err := json.Unmarshal(previewed.Body.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	if preview.Preview == nil || preview.Preview.ChangedCount != 1 || len(preview.Preview.Items) != 1 {
		t.Fatalf("preview = %+v", preview.Preview)
	}
	item := preview.Preview.Items[0]
	applied := w.post(t, base, fmt.Sprintf(`{"action":"apply","previewId":%d,"slotId":%d,"expectedRevision":%d,"requestId":"rename-1"}`,
		preview.Preview.ID, w.slot, preview.Preview.Revision))
	if applied.Code != http.StatusOK {
		t.Fatalf("apply status = %d, body = %s", applied.Code, applied.Body.String())
	}
	var operation api.RenameResult
	if err := json.Unmarshal(applied.Body.Bytes(), &operation); err != nil {
		t.Fatal(err)
	}
	if operation.Operation == nil || operation.Operation.State != "succeeded" || operation.Operation.Applied != 1 {
		t.Fatalf("operation = %+v", operation.Operation)
	}
	if body, err := os.ReadFile(filepath.Join(w.media, item.To.RelativePath)); err != nil || string(body) != "media bytes" {
		t.Fatalf("destination = %q, %v", body, err)
	}
	if _, err := os.Stat(filepath.Join(w.media, item.From.RelativePath)); !os.IsNotExist(err) {
		t.Fatalf("source still present: %v", err)
	}
	var stored string
	if err := w.in.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT relative_path FROM file WHERE id = ?`, w.fileID).Scan(&stored)
	}); err != nil {
		t.Fatal(err)
	}
	if stored != item.To.RelativePath {
		t.Fatalf("stored path = %q, want %q", stored, item.To.RelativePath)
	}
	var linked, selection sql.NullInt64
	if err := w.in.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT file_id, selection_id FROM library_publication_link WHERE file_id = ?`, w.fileID).
			Scan(&linked, &selection)
	}); err != nil {
		t.Fatal(err)
	}
	if !linked.Valid || linked.Int64 != w.fileID || selection.Valid {
		t.Fatalf("publication link = file %+v selection %+v", linked, selection)
	}
	read := request(w.in.h, "GET", "/api/v1/movies/"+strconv.FormatInt(w.title, 10)+"/management", "",
		"Cookie", w.cookie.Name+"="+w.cookie.Value)
	if read.Code != http.StatusOK {
		t.Fatalf("management status = %d, body = %s", read.Code, read.Body.String())
	}
	var management api.MovieManagement
	if err := json.Unmarshal(read.Body.Bytes(), &management); err != nil {
		t.Fatal(err)
	}
	if management.Destination == nil || management.Destination.RelativePath != item.To.RelativePath {
		t.Fatalf("management destination = %+v", management.Destination)
	}
	next := w.post(t, base, `{"action":"preview"}`)
	var after api.RenameResult
	if err := json.Unmarshal(next.Body.Bytes(), &after); err != nil {
		t.Fatal(err)
	}
	if after.Preview == nil || after.Preview.ChangedCount != 0 {
		t.Fatalf("next preview = %+v", after.Preview)
	}
}

// TestManagementNamingAndRootStates proves the naming read defaults to the one
// configured root, re-probes it on every read and reports a vanished root
// instead of serving the cached semantics.
func TestManagementNamingAndRootStates(t *testing.T) {
	t.Run("no root query uses the configured root", func(t *testing.T) {
		w := newManagementWorld(t)
		wrote := request(w.in.h, "GET", "/api/v1/settings/naming", "",
			"Cookie", w.cookie.Name+"="+w.cookie.Value)
		if wrote.Code != http.StatusOK {
			t.Fatalf("naming status = %d, body = %s", wrote.Code, wrote.Body.String())
		}
		var view api.NamingView
		if err := json.Unmarshal(wrote.Body.Bytes(), &view); err != nil {
			t.Fatal(err)
		}
		if view.UnavailableReason != nil || len(view.Examples) == 0 || view.RootID == nil || *view.RootID != "media" {
			t.Fatalf("naming view = %+v", view)
		}
	})
	t.Run("a vanished root is reported fresh", func(t *testing.T) {
		w := newManagementWorld(t)
		if err := os.RemoveAll(w.media); err != nil {
			t.Fatal(err)
		}
		wrote := w.post(t, "/api/v1/movies/"+strconv.FormatInt(w.title, 10)+"/rename", `{"action":"preview"}`)
		var preview api.RenameResult
		if err := json.Unmarshal(wrote.Body.Bytes(), &preview); err != nil {
			t.Fatal(err)
		}
		if preview.Preview == nil || preview.Preview.UnavailableReason == nil || *preview.Preview.UnavailableReason != "root_unavailable" {
			t.Fatalf("preview after root removal = %+v", preview.Preview)
		}
	})
	t.Run("a hardlinked destination is not a change", func(t *testing.T) {
		w := newManagementWorld(t)
		source := "Incoming (2026)/Old Name.mkv"
		target := "Incoming (2026)/The Matrix (1999) webdl-1080p.mkv"
		if err := os.Link(filepath.Join(w.media, source), filepath.Join(w.media, target)); err != nil {
			t.Fatal(err)
		}
		wrote := w.post(t, "/api/v1/movies/"+strconv.FormatInt(w.title, 10)+"/rename", `{"action":"preview"}`)
		var preview api.RenameResult
		if err := json.Unmarshal(wrote.Body.Bytes(), &preview); err != nil {
			t.Fatal(err)
		}
		if preview.Preview == nil || preview.Preview.ChangedCount != 0 {
			t.Fatalf("hardlinked preview = %+v", preview.Preview)
		}
	})
}

// TestManagementRenameRefusesInvalidItem proves a preview row that is not a
// real change or collision never reaches Place and no file changes.
func TestManagementRenameRefusesInvalidItem(t *testing.T) {
	ctx := t.Context()
	w := newManagementWorld(t)
	if err := w.in.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE file SET quality = '' WHERE id = ?`, w.fileID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	base := "/api/v1/movies/" + strconv.FormatInt(w.title, 10) + "/rename"
	previewed := w.post(t, base, `{"action":"preview"}`)
	var preview api.RenameResult
	if err := json.Unmarshal(previewed.Body.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	if preview.Preview == nil || len(preview.Preview.Items) != 1 || preview.Preview.Items[0].Reason == nil ||
		*preview.Preview.Items[0].Reason != "path_invalid" {
		t.Fatalf("preview = %+v", preview.Preview)
	}
	applied := w.post(t, base, fmt.Sprintf(`{"action":"apply","previewId":%d,"slotId":%d,"expectedRevision":%d,"requestId":"rename-invalid"}`,
		preview.Preview.ID, w.slot, preview.Preview.Revision))
	if applied.Code != http.StatusUnprocessableEntity {
		t.Fatalf("apply status = %d, body = %s", applied.Code, applied.Body.String())
	}
	if _, err := os.Stat(filepath.Join(w.media, "Incoming (2026)/Old Name.mkv")); err != nil {
		t.Fatalf("source moved on refusal: %v", err)
	}
	var operations int
	if err := w.in.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM fileplace_file_operation`).Scan(&operations)
	}); err != nil {
		t.Fatal(err)
	}
	if operations != 0 {
		t.Fatalf("refused apply wrote %d operations", operations)
	}
}

// TestManagementImportRealStore proves the real ApplyImport path records one
// selected stage per member, and a later placement under the same operation
// keeps distinct ordinals while linking the selected-file provenance.
func TestManagementImportRealStore(t *testing.T) {
	ctx := t.Context()
	w := newManagementWorld(t)
	if err := seedImportSelection(t, w.in.db, w.slot); err != nil {
		t.Fatal(err)
	}
	source := "Incoming (2026)/Downloaded.mkv"
	if err := os.WriteFile(filepath.Join(w.media, filepath.Dir(source), "Downloaded.mkv"), []byte("bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	wrote := request(w.in.h, "POST", "/api/v1/import", `{"action":"apply","operationId":1,"selectionId":1,"selectionRevision":1,"expectedRevision":1,"requestId":"import-1"}`,
		"Cookie", w.cookie.Name+"="+w.cookie.Value)
	if wrote.Code != http.StatusOK {
		t.Fatalf("apply status = %d, body = %s", wrote.Code, wrote.Body.String())
	}
	var result api.ImportResult
	if err := json.Unmarshal(wrote.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Operation == nil || result.Operation.State != "running" || result.Operation.Total != 1 {
		t.Fatalf("operation = %+v", result.Operation)
	}
	operationID := result.Operation.ID
	fileID := w.fileID
	if _, err := fileplace.NewPlacer(w.reg, w.in.db).Place(ctx, fileplace.Request{
		OperationID: operationID, WorkKind: fileplace.WorkImport, FileID: &fileID,
		Selection:   &fileplace.SelectionBinding{SelectionID: 1, SelectionRevision: 1, SelectedFileID: fileID},
		Source:      fileplace.PathRef{RootID: "media", RootRevision: 1, RelativePath: source},
		Destination: fileplace.PathRef{RootID: "media", RootRevision: 1, RelativePath: "Imported (2026)/Downloaded.mkv"},
		Mode:        fileplace.ModeCopy,
	}); err != nil {
		t.Fatal(err)
	}
	var stages, steps int
	if err := w.in.db.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM fileplace_effect_step WHERE operation_id = ? AND kind = 'stage'`, operationID).Scan(&stages); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM fileplace_effect_step WHERE operation_id = ?`, operationID).Scan(&steps)
	}); err != nil {
		t.Fatal(err)
	}
	if stages != 1 || steps != 2 {
		t.Fatalf("stage rows = %d of %d, want 1 of 2", stages, steps)
	}
	var selectionID, selectionRevision, selectedFileID int64
	if err := w.in.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT selection_id, selection_revision, selected_file_id
			FROM library_publication_link WHERE file_id = ?`, fileID).
			Scan(&selectionID, &selectionRevision, &selectedFileID)
	}); err != nil {
		t.Fatal(err)
	}
	if selectionID != 1 || selectionRevision != 1 || selectedFileID != fileID {
		t.Fatalf("selection provenance = %d/%d/%d", selectionID, selectionRevision, selectedFileID)
	}
}

// TestRetryPendingImports proves every enabled client is asked to resume its
// pending imports, and one client's failure never stops the next.
func TestRetryPendingImports(t *testing.T) {
	w := newManagementWorld(t)
	if err := seedImportSelection(t, w.in.db, w.slot); err != nil {
		t.Fatal(err)
	}
	if err := w.in.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `INSERT INTO client_config
			(id, revision, kind, name, enabled, protocol, priority, implementation, version, api_version,
			 origin_scheme, origin_host, origin_port, scope_revision, settings, created_at, updated_at)
			VALUES ('usenet', 1, 'sabnzbd', 'Usenet', 1, 'usenet', 2, 'sabnzbd', '4.0', '2.0',
			 'http', '127.0.0.1', 8082, 1, '{}', 1, 1)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var seen []string
	retryPendingImports(t.Context(), w.in.db, nil, func(_ context.Context, clientID string) error {
		seen = append(seen, clientID)
		if clientID == "cinema" {
			return errors.New("import pass failed")
		}
		return nil
	})
	if !slices.Equal(seen, []string{"cinema", "usenet"}) {
		t.Fatalf("retried clients = %v, want both enabled clients", seen)
	}
	// The poll handler starts the same import pass even when it observes no
	// new completion, so a crash-left import_pending row is resumed.
	seen = nil
	handler := pollHandler(queue.NewMachine(w.in.db), func() grab.DriverSource { return nil },
		w.in.db, nil, func(_ context.Context, clientID string) error {
			seen = append(seen, clientID)
			return nil
		})
	handler.Run(t.Context(), nil)
	if !slices.Equal(seen, []string{"cinema", "usenet"}) {
		t.Fatalf("poll-triggered import clients = %v, want both enabled clients", seen)
	}
	retryPendingImports(t.Context(), w.in.db, nil, nil)
}

// completedDriver is a configured client that observes one fixed completion,
// so a poll handler test drives the real queue poll without an external client.
type completedDriver struct {
	items []client.ItemObservation
}

func (completedDriver) Test(context.Context) error { return nil }

func (completedDriver) Add(context.Context, client.Submission, client.Artifact) (client.ItemRef, error) {
	return client.ItemRef{}, nil
}

func (completedDriver) Locate(context.Context, client.ItemRef) (client.SelectedMember, error) {
	return client.SelectedMember{}, nil
}

func (completedDriver) Sync(context.Context) ([]client.SelectedMember, error) { return nil, nil }

func (completedDriver) Remove(context.Context, client.ItemRef) error { return nil }

func (d completedDriver) Observe(context.Context) ([]client.ItemObservation, error) {
	return d.items, nil
}

// TestPollStartsCompletedImport proves a completion observed in one poll pass
// starts that client's import before the pass ends: the queue poll records the
// completed item as import_pending, and the same pass advances it to Importing
// with its start instant. The direct cohort keeps the p95 arithmetic.
func TestPollStartsCompletedImport(t *testing.T) {
	ctx := t.Context()
	w := newManagementWorld(t)
	if err := seedImportSelection(t, w.in.db, w.slot); err != nil {
		t.Fatal(err)
	}
	if err := w.in.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE selected_member SET state = 'admitted' WHERE selected_work_id = 1`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	machine := queue.NewMachine(w.in.db)
	clock := time.Unix(1000, 0)
	machine.Now = func() time.Time { return clock }
	if _, err := machine.TrackItem(ctx, "cinema", 1, "item-1", "torrent", "Dune 2021", 100); err != nil {
		t.Fatal(err)
	}
	var starts []string
	startImport := func(ctx context.Context, clientID string) error {
		starts = append(starts, clientID)
		return w.in.db.Write(ctx, func(tx *sql.Tx) error {
			var pending int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM download_item
				WHERE client_id = ? AND state = 'import_pending'`, clientID).Scan(&pending); err != nil {
				return err
			}
			if pending == 0 {
				return nil
			}
			_, err := queue.AdvanceOutcome(ctx, tx, 1, w.slot, queue.OutcomeImporting, "", queue.Placement{}, clock.Unix())
			return err
		})
	}
	source := grab.DriverFunc(func(context.Context, string) (client.Driver, error) {
		return completedDriver{items: []client.ItemObservation{{
			ItemRef: client.ItemRef{ClientID: "cinema", ItemID: "item-1"},
			Name:    "Dune 2021", SizeBytes: 100, State: client.ItemCompleted,
		}}}, nil
	})
	outcome := pollHandler(machine, func() grab.DriverSource { return source }, w.in.db, nil, startImport).Run(ctx, nil)
	if outcome.Result != jobs.Succeeded {
		t.Fatalf("poll outcome = %+v", outcome)
	}
	var state string
	var started sql.NullInt64
	if err := w.in.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT state, import_started_at FROM download_item WHERE item_id = 'item-1'`).
			Scan(&state, &started)
	}); err != nil {
		t.Fatal(err)
	}
	if state != "importing" || !started.Valid {
		t.Fatalf("completed item = %q start %+v, want importing with a start instant", state, started)
	}
	if !slices.Contains(starts, "cinema") {
		t.Fatalf("import starts = %v, want the polled client", starts)
	}
}

// TestApplyImportPagesFullPreview proves an apply stages the complete selected
// denominator, not only the default review page of 50 members.
func TestApplyImportPagesFullPreview(t *testing.T) {
	ctx := t.Context()
	w := newManagementWorld(t)
	if err := seedImportSelection(t, w.in.db, w.slot); err != nil {
		t.Fatal(err)
	}
	const members = 60
	if err := w.in.db.Write(ctx, func(tx *sql.Tx) error {
		for i := 2; i <= members; i++ {
			slot := int64(100 + i)
			if _, err := tx.ExecContext(ctx, `INSERT INTO slot
				(id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language)
				VALUES (?, ?, ?, 'member', 'HD-1080p', 0, 'local', 1, 'en', 'en')`,
				slot, w.title, "member-"+fmt.Sprint(i)); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO selected_member
				(selected_work_id, slot_id, ordinal, state) VALUES (1, ?, ?, 'pending')`, slot, i); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	wrote := request(w.in.h, "POST", "/api/v1/import", `{"action":"apply","operationId":1,"selectionId":1,"selectionRevision":1,"expectedRevision":1,"requestId":"import-full"}`,
		"Cookie", w.cookie.Name+"="+w.cookie.Value)
	if wrote.Code != http.StatusOK {
		t.Fatalf("apply status = %d, body = %s", wrote.Code, wrote.Body.String())
	}
	var result api.ImportResult
	if err := json.Unmarshal(wrote.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Operation == nil || result.Operation.Total != members {
		t.Fatalf("operation = %+v, want total %d", result.Operation, members)
	}
	var steps int
	if err := w.in.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM fileplace_effect_step
			WHERE operation_id = ? AND kind = 'stage'`, result.Operation.ID).Scan(&steps)
	}); err != nil {
		t.Fatal(err)
	}
	if steps != members {
		t.Fatalf("stage rows = %d, want %d", steps, members)
	}
}

// TestCorrectionProjection proves the GET verifier returns the exact accepted
// correction named by its unique id after a later correction exists, rejects a
// namespace/operation mismatch, and carries no cursor.
func TestCorrectionProjection(t *testing.T) {
	ctx := t.Context()
	w := newManagementWorld(t)
	if err := seedImportSelection(t, w.in.db, w.slot); err != nil {
		t.Fatal(err)
	}
	digest := strings.Repeat("a", 64)
	evidence := strings.Repeat("b", 64)
	if err := w.in.db.Write(ctx, func(tx *sql.Tx) error {
		statements := []string{
			`INSERT INTO indexer_search (id, source_id, mode, state, accepted_at, completed_queries, total_queries,
				physical_reserved, physical_finished, revision)
			 VALUES (1, 1, 'interactive', 'complete', 1, 1, 1, 1, 1, 1)`,
			`INSERT INTO indexer_query (id, search_id, mode, query, state, physical_used, result_count, reason, revision)
			 VALUES (1, 1, 'movie', 'Dune', 'complete', 1, 1, '', 1)`,
			`INSERT INTO release_cache (id, source_id, search_id, query_id, key, revision, protocol, name, body, created_at)
			 VALUES (2, 1, 1, 1, 'release-2', 1, 'torrent', 'Release 2', '{}', 1)`,
			`INSERT INTO release_artifact (id, kind, sha256, infohash_v1, infohash_v2, size_bytes, expires_at, staging, locator, decoded_length, created_at)
			 VALUES (1, 'torrent', NULL, NULL, NULL, NULL, NULL, 'unknown', '', NULL, 1)`,
			`INSERT INTO selected_work (id, client_id, release_id, execution_id, installation_id, subject_kind, subject_key,
				protocol, release_key, state, revision, created_at, updated_at)
			 SELECT 2, client_id, 2, execution_id, installation_id, subject_kind, subject_key,
				protocol, 'release-2', state, revision, created_at, updated_at FROM selected_work WHERE id = 1`,
			fmt.Sprintf(`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (2, %d, 1, 'admitted')`, w.slot),
			fmt.Sprintf(`INSERT INTO grab_intent (id, selected_work_id, client_id, release_id, release_revision, search_id, query_id,
				artifact_id, execution_id, protocol, kind, title, manifest_sha256, intent_sha256, state, revision, created_at, updated_at)
			 VALUES (1, 1, 'cinema', 1, 1, 1, 1, 1, 1, 'torrent', 'torrent', 'Release 1', '%[1]s', '%[1]s', 'submitted', 1, 1, 1)`, digest),
			fmt.Sprintf(`INSERT INTO grab_intent (id, selected_work_id, client_id, release_id, release_revision, search_id, query_id,
				artifact_id, execution_id, protocol, kind, title, manifest_sha256, intent_sha256, state, revision, created_at, updated_at)
			 VALUES (2, 2, 'cinema', 2, 1, 1, 1, 1, 1, 'torrent', 'torrent', 'Release 2', '%[1]s', '%[1]s', 'submitted', 1, 1, 1)`, digest),
			fmt.Sprintf(`INSERT INTO grab_correction (id, namespace, operation_id, execution_id, subject_key, member_denominator,
				payload_sha256, binding_sha256, state, created_at)
			 VALUES (1, 'grab', 1, 1, '%s', 1, '%s', '%s', 'accepted', 1)`, digest, evidence, evidence),
			fmt.Sprintf(`INSERT INTO grab_correction (id, namespace, operation_id, execution_id, subject_key, member_denominator,
				payload_sha256, binding_sha256, state, created_at)
			 VALUES (2, 'grab', 2, 1, '%s', 1, '%s', '%s', 'accepted', 2)`, digest, evidence, evidence),
			fmt.Sprintf(`INSERT INTO grab_correction_member (correction_id, ordinal, slot_id, outcome, check_evidence)
			 VALUES (1, 1, %d, 'succeeded', 'checked')`, w.slot),
			fmt.Sprintf(`INSERT INTO grab_correction_member (correction_id, ordinal, slot_id, outcome, check_evidence)
			 VALUES (2, 1, %d, 'remaining_fault', 'checked')`, w.slot),
		}
		for _, statement := range statements {
			if _, err := tx.ExecContext(ctx, statement); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	request := func(target string) *httptest.ResponseRecorder {
		return managementWorldRequest(t, w, target)
	}
	first := request("/api/v1/import?operationId=1&namespace=grab&correctionId=1")
	if first.Code != http.StatusOK {
		t.Fatalf("Q1 status = %d, body = %s", first.Code, first.Body.String())
	}
	var q1 api.ImportReviewPage
	if err := json.Unmarshal(first.Body.Bytes(), &q1); err != nil {
		t.Fatal(err)
	}
	if q1.Correction == nil || q1.Correction.ID != 1 || q1.Correction.Members[0].Outcome != "succeeded" || q1.NextCursor != nil {
		t.Fatalf("Q1 = %+v", q1.Correction)
	}
	second := request("/api/v1/import?operationId=2&namespace=grab&correctionId=2")
	if second.Code != http.StatusOK {
		t.Fatalf("Q2 status = %d", second.Code)
	}
	mismatch := request("/api/v1/import?operationId=2&namespace=grab&correctionId=1")
	if mismatch.Code != http.StatusNotFound {
		t.Fatalf("mismatch status = %d, want 404", mismatch.Code)
	}
	// Same operation, different payload: a second accepted correction (Q2
	// for operation 1) is stored alongside Q1.
	if err := w.in.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO grab_correction
			(id, namespace, operation_id, execution_id, subject_key, member_denominator,
			 payload_sha256, binding_sha256, state, created_at)
			VALUES (3, 'grab', 1, 1, ?, 1, ?, ?, 'accepted', 3)`, digest, digest, evidence); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO grab_correction_member (correction_id, ordinal, slot_id, outcome, check_evidence)
			VALUES (3, 1, ?, 'failed', 'checked')`, w.slot)
		return err
	}); err != nil {
		t.Fatalf("a payload-distinct correction for one operation was refused: %v", err)
	}
	q2resp := request("/api/v1/import?operationId=1&namespace=grab&correctionId=3")
	if q2resp.Code != http.StatusOK {
		t.Fatalf("Q2 status = %d, body = %s", q2resp.Code, q2resp.Body.String())
	}
	var q2 api.ImportReviewPage
	if err := json.Unmarshal(q2resp.Body.Bytes(), &q2); err != nil {
		t.Fatal(err)
	}
	if q2.Correction == nil || q2.Correction.ID != 3 || q2.Correction.Members[0].Outcome != "failed" {
		t.Fatalf("Q2 = %+v", q2.Correction)
	}
	// The later Q2 exists; Q1 still resolves to its own record.
	again := request("/api/v1/import?operationId=1&namespace=grab&correctionId=1")
	if again.Code != http.StatusOK {
		t.Fatalf("Q1 after Q2 status = %d", again.Code)
	}
	var replay api.ImportReviewPage
	if err := json.Unmarshal(again.Body.Bytes(), &replay); err != nil {
		t.Fatal(err)
	}
	if replay.Correction == nil || replay.Correction.ID != 1 || replay.Correction.State != "accepted" {
		t.Fatalf("Q1 after Q2 = %+v", replay.Correction)
	}
}

func managementWorldRequest(t *testing.T, w *managementWorld, target string) *httptest.ResponseRecorder {
	t.Helper()
	return request(w.in.h, "GET", target, "", "Cookie", w.cookie.Name+"="+w.cookie.Value)
}

func seedImportSelection(t *testing.T, db *store.DB, slotID int64) error {
	t.Helper()
	return db.Write(t.Context(), func(tx *sql.Tx) error {
		installation := strings.Repeat("a", 12)
		digest := strings.Repeat("b", 64)
		statements := []string{
			`INSERT INTO indexer_config (id, key, name, kind, base_url, secret_id, enabled, config_revision,
			 api_limit, api_window_s, grab_limit, grab_window_s, created_at, updated_at)
			 VALUES (1, 'indexer', 'Indexer', 'newznab', 'http://127.0.0.1', 1, 1, 1, 10, 60, 10, 60, 1, 1)`,
			`INSERT INTO release_cache (id, source_id, key, revision, protocol, name, body, created_at)
			 VALUES (1, 1, 'release', 1, 'torrent', 'Release', '{}', 1)`,
			`INSERT INTO client_config (id, revision, kind, name, enabled, protocol, priority, implementation,
			 version, api_version, origin_scheme, origin_host, origin_port, scope_revision, settings,
			 created_at, updated_at)
			 VALUES ('cinema', 1, 'qbittorrent', 'Cinema', 1, 'torrent', 1, 'qbittorrent', '5.0', '2.8',
			 'http', '127.0.0.1', 8081, 1, '{}', 1, 1)`,
			`INSERT INTO auth_execution (id, installation_id, origin, operation_kind, operation_id, resource_kind,
			 resource_id, subject_kind, subject_key, subject_bypass_digest, credential_kind, credential_revision,
			 permission_revision, identity_config_revision, restore_epoch, accepted_rights, payload_sha256,
			 binding_sha256, expires_at, created_at)
			 VALUES (1, '` + installation + `', 'user_execution', 'grab', 1, 'release', 1, 'local_bypass',
			 '` + digest + `', '` + digest + `', 'local_bypass', 1, 1, 1, 1, '["library.manage"]',
			 '` + digest + `', '` + digest + `', 4102444800, 1)`,
			`INSERT INTO selected_work (id, client_id, release_id, execution_id, installation_id, subject_kind,
			 subject_key, protocol, release_key, state, revision, created_at, updated_at)
			 VALUES (1, 'cinema', 1, 1, '` + installation + `', 'local_bypass', '` + digest + `',
			 'torrent', 'release', 'accepted', 1, 1, 1)`,
			fmt.Sprintf(`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state)
			 VALUES (1, %d, 1, 'pending')`, slotID),
		}
		for _, statement := range statements {
			if _, err := tx.ExecContext(t.Context(), statement); err != nil {
				return err
			}
		}
		return nil
	})
}

type posterSourceFixture struct {
	calls atomic.Int64
	data  []byte
}

func (f *posterSourceFixture) Poster(context.Context, string, media.PosterSize) ([]byte, error) {
	f.calls.Add(1)
	return f.data, nil
}

type posterRightsFixture struct {
	eligible atomic.Bool
}

func (f *posterRightsFixture) ObservePoster(context.Context, int64) (media.PosterObservation, error) {
	if f.eligible.Load() {
		return media.PosterObservation{Eligible: true, PosterPath: "/poster.jpg"}, nil
	}
	return media.PosterObservation{Reason: "rights_unavailable", PosterPath: "/poster.jpg"}, nil
}

func testServerJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{G: 180, A: 255})
	var out bytes.Buffer
	if err := jpeg.Encode(&out, img, nil); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// TestMovieAuthority proves the image route authorizes before cache bytes or a
// conditional answer: no credential never reaches the cache, a repeat view is
// served once, and an expiry cannot be revived by a 304 or a cache restart.
func TestMovieAuthority(t *testing.T) {
	in, cookie := signedIn(t, "")
	data := testServerJPEG(t)
	source := &posterSourceFixture{data: data}
	rights := &posterRightsFixture{}
	rights.eligible.Store(true)
	cache := media.NewPosterCache(source, rights, 1<<20, media.MaxPosterBytes)
	backend := *in.s.backend.Load()
	backend.Metadata = metadata.NewClient(in.db, nil, secret.New(in.db, t.TempDir()), metadata.Config{})
	backend.Posters = cache
	in.s.Attach(backend)
	if err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `INSERT INTO title (metadata_id, kind, name, metadata_state, poster_path)
			VALUES ('tmdb:603', 'movie', 'The Matrix', 'known', '/poster.jpg')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	serve := func(header ...string) *httptest.ResponseRecorder {
		return request(in.h, "GET", "/img/1?size=342", "", header...)
	}
	signed := func(header ...string) *httptest.ResponseRecorder {
		return serve(append([]string{"Cookie", cookie.Name + "=" + cookie.Value}, header...)...)
	}

	t.Run("no_credential_reads_no_cache", func(t *testing.T) {
		if w := serve(); w.Code != http.StatusUnauthorized {
			t.Fatalf("anonymous image = %d, want 401", w.Code)
		}
		if source.calls.Load() != 0 {
			t.Fatalf("anonymous request reached the source %d times", source.calls.Load())
		}
	})

	t.Run("principal_without_library_read_is_forbidden", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/img/1?size=342", nil)
		r.SetPathValue("id", "1")
		r = r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: []string{auth.RightStatusRead}}))
		w := httptest.NewRecorder()
		in.s.poster(w, r)
		if w.Code != http.StatusForbidden || code(t, w) != "forbidden" {
			t.Fatalf("denied image = %d %s", w.Code, w.Body.String())
		}
		if source.calls.Load() != 0 {
			t.Fatalf("forbidden request reached the source %d times", source.calls.Load())
		}
	})

	t.Run("repeat_and_conditional_are_authorized_first", func(t *testing.T) {
		w := signed()
		if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), data) {
			t.Fatalf("first image = %d %d bytes", w.Code, w.Body.Len())
		}
		etag := w.Header().Get("ETag")
		if etag == "" || w.Header().Get("Content-Type") != "image/jpeg" {
			t.Fatalf("image headers ETag=%q type=%q", etag, w.Header().Get("Content-Type"))
		}
		if got := w.Header().Get("Cache-Control"); got != "private, no-cache" {
			t.Fatalf("Cache-Control = %q, want private, no-cache", got)
		}
		if w := signed(); w.Code != http.StatusOK || source.calls.Load() != 1 {
			t.Fatalf("repeat image = %d calls=%d", w.Code, source.calls.Load())
		}
		if w := signed("If-None-Match", etag); w.Code != http.StatusNotModified {
			t.Fatalf("conditional image = %d, want 304", w.Code)
		}
		if source.calls.Load() != 1 {
			t.Fatalf("304 refetched the poster: calls=%d", source.calls.Load())
		}
		if w := serveWithoutCookie(in, "If-None-Match", etag); w.Code != http.StatusUnauthorized {
			t.Fatalf("anonymous conditional = %d, want 401", w.Code)
		}
	})

	t.Run("expired_rights_deny_bytes_and_304", func(t *testing.T) {
		etag := signed().Header().Get("ETag")
		rights.eligible.Store(false)
		calls := source.calls.Load()
		for _, header := range [][]string{nil, {"If-None-Match", etag}} {
			w := signed(header...)
			if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "rights_unavailable") {
				t.Fatalf("expired image = %d %s", w.Code, w.Body.String())
			}
		}
		if source.calls.Load() != calls {
			t.Fatalf("expired request fetched %d times", source.calls.Load()-calls)
		}
		restarted := media.NewPosterCache(source, rights, 1<<20, media.MaxPosterBytes)
		next := *in.s.backend.Load()
		next.Posters = restarted
		in.s.Attach(next)
		if w := signed("If-None-Match", etag); w.Code != http.StatusNotFound {
			t.Fatalf("restart revived expired image = %d", w.Code)
		}
		t.Logf("AUTHORITY-PASS denied_before_bytes=true calls=%d", source.calls.Load())
	})

	t.Run("invalid_size_and_path_refuse_before_source", func(t *testing.T) {
		calls := source.calls.Load()
		for _, target := range []string{"/img/1?size=780", "/img/1?size=abc", "/img/not-a-number?size=342"} {
			w := request(in.h, "GET", target, "", "Cookie", cookie.Name+"="+cookie.Value)
			if w.Code != http.StatusBadRequest || code(t, w) != "validation_failed" {
				t.Fatalf("%s = %d %s", target, w.Code, w.Body.String())
			}
		}
		if source.calls.Load() != calls {
			t.Fatalf("invalid image parameters reached the source: %d -> %d", calls, source.calls.Load())
		}
	})

	t.Run("corrupt_and_oversize_map_to_422_without_bytes", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			data   []byte
			reason string
		}{
			{"corrupt", []byte("not a jpeg"), "poster_corrupt"},
			{"oversize", make([]byte, media.MaxPosterBytes+1), "poster_oversize"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				source := &posterSourceFixture{data: tc.data}
				rights := &posterRightsFixture{}
				rights.eligible.Store(true)
				cache := media.NewPosterCache(source, rights, 1<<30, media.MaxPosterBytes)
				next := *in.s.backend.Load()
				next.Posters = cache
				in.s.Attach(next)
				w := signed()
				if w.Code != http.StatusUnprocessableEntity {
					t.Fatalf("%s status = %d, want 422", tc.name, w.Code)
				}
				var problem map[string]any
				if err := json.Unmarshal(w.Body.Bytes(), &problem); err != nil {
					t.Fatal(err)
				}
				if problem["code"] != tc.reason {
					t.Fatalf("%s code = %v, want %s", tc.name, problem["code"], tc.reason)
				}
				if w.Header().Get("ETag") != "" || w.Header().Get("Content-Type") == "image/jpeg" {
					t.Fatalf("%s carried image headers", tc.name)
				}
			})
		}
	})
}

func serveWithoutCookie(in *installation, header ...string) *httptest.ResponseRecorder {
	return request(in.h, "GET", "/img/1?size=342", "", header...)
}

// TestWantedComposition proves the mounted Wanted operation answers from the
// concrete Server and the canonical store, and that losing the database refuses
// instead of serving an empty success.
func TestWantedComposition(t *testing.T) {
	in, cookie := signedIn(t, "")
	const libraryID int64 = 1
	if err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO library (id, name, default_monitored, default_naming_language, default_search_language, default_profile)
			VALUES (?, 'Movies', 1, 'en', 'en', 'HD-1080p')`, libraryID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO title (id, metadata_id, kind, name) VALUES (1, 'tmdb:603', 'movie', 'The Matrix')`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			VALUES (9, 1, 'movie', 'movie', 'HD-1080p', 1, 'local', 1, 'en', 'en', 'missing', 0)`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO library_title (library_id, title_id) VALUES (?, 1)`, libraryID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO movie_membership (library_id, title_id, added_at) VALUES (?, 1, 0)`, libraryID); err != nil {
			return err
		}
		_, err := tx.ExecContext(t.Context(), `INSERT INTO movie_policy (title_id, profile, monitored, minimum_availability, revision, created_at)
			VALUES (1, 'HD-1080p', 1, 'released', 1, 0)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	backend := *in.s.backend.Load()
	backend.Metadata = metadata.NewClient(in.db, nil, secret.New(in.db, t.TempDir()), metadata.Config{})
	in.s.Attach(backend)
	resp := request(in.h, "GET", "/api/v1/movies/wanted?libraryId=1&kind=missing", "", "Cookie", cookie.Name+"="+cookie.Value)
	if resp.Code != http.StatusOK {
		t.Fatalf("wanted composition = %d %s", resp.Code, resp.Body.String())
	}
	var page struct {
		Items              []struct{ ID, SlotID int64 } `json:"items"`
		Total              int64                        `json:"total"`
		CollectionRevision int64                        `json:"collectionRevision"`
		NextCursor         string                       `json:"nextCursor"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].ID != 1 || page.Items[0].SlotID != 9 || page.Total != 1 || page.CollectionRevision <= 0 || page.NextCursor != "" {
		t.Fatalf("wanted composition page = %+v", page)
	}

	backend = *in.s.backend.Load()
	backend.DB = nil
	in.s.Attach(backend)
	if resp := request(in.h, "GET", "/api/v1/movies/wanted?libraryId=1&kind=missing", "", "Cookie", cookie.Name+"="+cookie.Value); resp.Code != http.StatusServiceUnavailable {
		t.Fatalf("wanted without its database = %d, want 503", resp.Code)
	}
}

// TestMetadataRefreshDueSet proves the due sweep renews a current window before
// its boundary, selects stale rows, and never retries expired, terminated,
// unavailable or far-future observations.
func TestMetadataRefreshDueSet(t *testing.T) {
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	now := time.Unix(1_800_000_000, 0)
	insert := func(id int64, state string) {
		if err := db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `INSERT INTO title (id, metadata_id, kind, name, metadata_state)
				VALUES (?, ?, 'movie', ?, ?)`, id, fmt.Sprintf("tmdb:%d", id), fmt.Sprintf("Movie %d", id), state)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	observe := func(id int64, eligibility string, expires int64, origin string) {
		if err := db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `INSERT INTO metadata_title_observation
				(revision, title_id, field, fact, source_context, eligibility, eligibility_revision,
				 acquired_at, expires_at, origin, admission_ref)
				VALUES (1, ?, 'metadata_id', '{"state":"known","value":"tmdb:1","source":"tmdb"}',
				 '{"provider":"tmdb","endpoint":"movie","representation":"tmdb.movie.v1","configurationRevision":1}',
				 ?, 1, ?, ?, ?, 'tmdb.movie')`, id, eligibility, now.Unix(), expires, origin)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	insert(1, "known")
	observe(1, "current", now.Unix()+int64(24*time.Hour)/int64(time.Second), "source")
	insert(2, "known")
	observe(2, "current", now.Unix()+int64(60*24*time.Hour)/int64(time.Second), "source")
	insert(3, "known")
	observe(3, "expired", now.Unix()+int64(24*time.Hour)/int64(time.Second), "source")
	insert(4, "known")
	observe(4, "terminated", now.Unix()+int64(24*time.Hour)/int64(time.Second), "source")
	insert(5, "stale")
	observe(5, "current", now.Unix()+int64(60*24*time.Hour)/int64(time.Second), "source")
	insert(6, "known")
	insert(7, "unavailable")
	observe(7, "current", now.Unix()+int64(24*time.Hour)/int64(time.Second), "source")
	insert(8, "known")
	observe(8, "expired", now.Unix()+int64(24*time.Hour)/int64(time.Second), "independent")

	due, err := dueMetadataTitles(t.Context(), db, now.Unix(), 20, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	want := []int64{1, 5, 6}
	if !slices.Equal(due, want) {
		t.Fatalf("due titles = %v, want %v", due, want)
	}
	due, err = dueMetadataTitles(t.Context(), db, now.Unix(), 20, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	want = []int64{1, 3, 5, 6}
	if !slices.Equal(due, want) {
		t.Fatalf("due titles with valid access = %v, want %v", due, want)
	}
	t.Logf("REFRESH-DUE normal=%v with_valid_access=%v", []int64{1, 5, 6}, want)
}

// TestMetadataRefreshDrainsPastBatch proves one sweep run reaches a due cohort
// larger than its read batch instead of leaving the remainder for tomorrow.
func TestMetadataRefreshDrainsPastBatch(t *testing.T) {
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	now := time.Unix(1_800_000_000, 0)
	const cohort = metadataRefreshBatch + 3
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		for id := int64(1); id <= cohort; id++ {
			if _, err := tx.ExecContext(t.Context(), `INSERT INTO title (id, metadata_id, kind, name, metadata_state)
				VALUES (?, ?, 'movie', ?, 'stale')`, id, fmt.Sprintf("tmdb:%d", id), fmt.Sprintf("Movie %d", id)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	client := &refreshClientFixture{}
	handler := metadataRefreshHandler(func() movieRefreshClient { return client }, func() *media.PosterCache { return nil }, db, func() time.Time { return now })
	outcome := handler.Run(t.Context(), &jobs.Attempt{})
	if outcome.Result != jobs.Succeeded {
		t.Fatalf("sweep outcome = %+v", outcome)
	}
	if len(client.calls) != cohort {
		t.Fatalf("sweep refreshed %d titles, want the whole %d cohort", len(client.calls), cohort)
	}
	if client.calls[len(client.calls)-1].TitleID != cohort {
		t.Fatalf("sweep stopped at title %d", client.calls[len(client.calls)-1].TitleID)
	}
	t.Logf("REFRESH-SWEEP-PASS cohort=%d batch=%d", cohort, metadataRefreshBatch)
}

type refreshClientFixture struct {
	calls []metadata.MovieRefreshRequest
}

func (f *refreshClientFixture) Status(context.Context) (metadata.KeyStatus, error) {
	return metadata.KeyStatus{Configured: true}, nil
}

func (f *refreshClientFixture) RefreshMovie(_ context.Context, req metadata.MovieRefreshRequest) (metadata.MovieRefreshResult, error) {
	f.calls = append(f.calls, req)
	return metadata.MovieRefreshResult{TitleID: req.TitleID, State: "known", Revision: 2}, nil
}

// TestPosterCacheSurvivesStaleRevision proves an outage that only flags a
// title stale keeps its eligible cached bytes: the cache is keyed by the stored
// representation, not by the revision that stale marking increments.
func TestPosterCacheSurvivesStaleRevision(t *testing.T) {
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	now := time.Unix(1_800_000_000, 0)
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(t.Context(), `INSERT INTO title (metadata_id, kind, name, metadata_state, poster_path)
			VALUES ('tmdb:1', 'movie', 'Movie 1', 'known', '/poster.jpg')`)
		if err != nil {
			return err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(t.Context(), `INSERT INTO metadata_title_observation
			(revision, title_id, field, fact, source_context, eligibility, eligibility_revision,
			 acquired_at, expires_at, origin, admission_ref)
			VALUES (1, ?, 'metadata_id', '{"state":"known","value":"tmdb:1","source":"tmdb"}',
			 '{"provider":"tmdb","endpoint":"movie","representation":"tmdb.movie.v1","configurationRevision":1}',
			 'current', 1, ?, ?, 'source', 'tmdb.movie')`, id, now.Unix(), now.Unix()+3600)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(t.Context(), `UPDATE title SET metadata_observation_id = last_insert_rowid() WHERE id = ?`, id)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	client := metadata.NewClient(db, nil, nil, metadata.Config{Now: func() time.Time { return now }})
	source := &posterSourceFixture{data: testServerJPEG(t)}
	cache := media.NewPosterCache(source, posterRights{metadata: client}, 1<<20, media.MaxPosterBytes)
	if _, err := cache.Get(t.Context(), 1, media.PosterGrid); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		return metadata.SetMetadataState(t.Context(), tx, 1, "stale")
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := cache.Get(t.Context(), 1, media.PosterGrid); err != nil {
		t.Fatalf("eligible poster after stale marking = %v", err)
	}
	if source.calls.Load() != 1 {
		t.Fatalf("stale marking refetched eligible bytes: calls=%d", source.calls.Load())
	}
}

// TestMetadataRefreshInvalidatesPosters proves the scheduled path drops cached
// bytes through the same cache the image route serves.
func TestMetadataRefreshInvalidatesPosters(t *testing.T) {
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	now := time.Unix(1_800_000_000, 0)
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO title (id, metadata_id, kind, name, metadata_state)
			VALUES (1, 'tmdb:1', 'movie', 'Movie 1', 'known')`); err != nil {
			return err
		}
		_, err := tx.ExecContext(t.Context(), `INSERT INTO metadata_title_observation
			(revision, title_id, field, fact, source_context, eligibility, eligibility_revision,
			 acquired_at, expires_at, origin, admission_ref)
			VALUES (1, 1, 'metadata_id', '{"state":"known","value":"tmdb:1","source":"tmdb"}',
			 '{"provider":"tmdb","endpoint":"movie","representation":"tmdb.movie.v1","configurationRevision":1}',
			 'current', 1, ?, ?, 'source', 'tmdb.movie')`, now.Unix(), now.Unix()+3600)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	source := &posterSourceFixture{data: testServerJPEG(t)}
	rights := &posterRightsFixture{}
	rights.eligible.Store(true)
	cache := media.NewPosterCache(source, rights, 1<<20, media.MaxPosterBytes)
	if _, err := cache.Get(t.Context(), 1, media.PosterGrid); err != nil {
		t.Fatal(err)
	}
	if source.calls.Load() != 1 {
		t.Fatalf("prime calls = %d", source.calls.Load())
	}
	client := &refreshClientFixture{}
	handler := metadataRefreshHandler(func() movieRefreshClient { return client }, func() *media.PosterCache { return cache }, db, func() time.Time { return now })
	outcome := handler.Run(t.Context(), &jobs.Attempt{})
	if outcome.Result != jobs.Succeeded || len(client.calls) != 1 || client.calls[0].TitleID != 1 {
		t.Fatalf("sweep outcome=%+v calls=%+v", outcome, client.calls)
	}
	if _, err := cache.Get(t.Context(), 1, media.PosterGrid); err != nil {
		t.Fatal(err)
	}
	if source.calls.Load() != 2 {
		t.Fatalf("scheduled refresh left cached bytes: calls=%d", source.calls.Load())
	}
}

// metadataFixtureResponse is one recorded provider answer for the composed
// client, so a scheduled refresh runs without a live call.
func metadataFixtureResponse(request *http.Request) *http.Response {
	body := `{"id":603,"title":"The Matrix","overview":"A hacker.","poster_path":"/p.jpg","release_date":"1999-03-30"}`
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    request,
	}
}

// TestMetadataRefreshScheduleComposition proves the composition seeds the
// refresh schedule, attaches the real metadata client and poster cache, and the
// scheduled handler can drive one due title end to end over the same store.
func TestMetadataRefreshScheduleComposition(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	setup := auth.NewSetup(db, auth.NewHasher(), dir)
	now := time.Unix(1_800_000_000, 0)
	cfg := ServeConfig{
		DataDir: dir, Version: "test", MetadataEnvKey: "0123456789abcdef0123456789abcdef",
		Now: func() time.Time { return now },
		Outbound: outbound.Config{Transport: func(http.RoundTripper) http.RoundTripper {
			return roundTripFunc(func(request *http.Request) (*http.Response, error) {
				return metadataFixtureResponse(request), nil
			})
		}},
	}
	effects, err := NewEffects(db, setup, cfg, slog.New(slog.DiscardHandler), testCurrent{})
	if err != nil {
		t.Fatalf("composition: %v", err)
	}
	if effects.Metadata == nil || effects.Posters == nil {
		t.Fatalf("composition metadata=%v posters=%v", effects.Metadata, effects.Posters)
	}
	var schedule storedb.Schedule
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		schedule, err = storedb.New(tx).GetScheduleByName(ctx, KindMetadataRefresh)
		return err
	}); err != nil {
		t.Fatalf("metadata.refresh schedule: %v", err)
	}
	if schedule.Kind != KindMetadataRefresh || schedule.Rule != "interval" || !schedule.IntervalS.Valid {
		t.Fatalf("schedule = %+v", schedule)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO title (id, metadata_id, kind, name, metadata_state)
			VALUES (1, 'tmdb:603', 'movie', 'Old name', 'stale')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	handler := metadataRefreshHandler(
		func() movieRefreshClient { return effects.Metadata },
		func() *media.PosterCache { return effects.Posters },
		db, cfg.Now)
	outcome := handler.Run(ctx, &jobs.Attempt{})
	if outcome.Result != jobs.Succeeded || outcome.Reason != "metadata_refresh_complete" {
		t.Fatalf("scheduled outcome = %+v", outcome)
	}
	var name, eligibility string
	var acquired, expires int64
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT name FROM title WHERE id = 1`).Scan(&name); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT eligibility, acquired_at, expires_at FROM metadata_title_observation
			WHERE title_id = 1 AND field = 'metadata_id' ORDER BY id DESC LIMIT 1`).
			Scan(&eligibility, &acquired, &expires)
	}); err != nil {
		t.Fatal(err)
	}
	if name != "The Matrix" || eligibility != "current" {
		t.Fatalf("scheduled refresh name=%q eligibility=%q", name, eligibility)
	}
	const wantWindow = int64(180 * 24 * 60 * 60)
	if expires-acquired != wantWindow {
		t.Fatalf("scheduled window = %d, want %d", expires-acquired, wantWindow)
	}
}

// refreshOutcomeFixture is one scheduled client with a scripted status and one
// per-refresh failure.
type refreshOutcomeFixture struct {
	status     metadata.KeyStatus
	statusErr  error
	refreshErr error
	calls      []metadata.MovieRefreshRequest
}

func (f *refreshOutcomeFixture) Status(context.Context) (metadata.KeyStatus, error) {
	return f.status, f.statusErr
}

func (f *refreshOutcomeFixture) RefreshMovie(_ context.Context, req metadata.MovieRefreshRequest) (metadata.MovieRefreshResult, error) {
	f.calls = append(f.calls, req)
	if f.refreshErr != nil {
		return metadata.MovieRefreshResult{}, f.refreshErr
	}
	return metadata.MovieRefreshResult{TitleID: req.TitleID, State: "known", Revision: 2}, nil
}

func seedStaleTitles(t *testing.T, db *store.DB, count int) {
	t.Helper()
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		for id := 1; id <= count; id++ {
			if _, err := tx.ExecContext(t.Context(), `INSERT INTO title (id, metadata_id, kind, name, metadata_state)
				VALUES (?, ?, 'movie', ?, 'stale')`, id, fmt.Sprintf("tmdb:%d", id), fmt.Sprintf("Movie %d", id)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestMetadataRefreshOutcomes proves each scheduled refusal keeps its own
// outcome and that one run never exceeds its per-run cap.
func TestMetadataRefreshOutcomes(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	clock := func() time.Time { return now }
	t.Run("client_unavailable", func(t *testing.T) {
		db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "boxset.db"), store.Options{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		handler := metadataRefreshHandler(func() movieRefreshClient { return nil }, func() *media.PosterCache { return nil }, db, clock)
		if outcome := handler.Run(t.Context(), &jobs.Attempt{}); outcome.Result != jobs.Failed || outcome.Reason != "metadata_unavailable" {
			t.Fatalf("outcome = %+v", outcome)
		}
	})
	t.Run("status_error", func(t *testing.T) {
		db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "boxset.db"), store.Options{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		client := &refreshOutcomeFixture{statusErr: errors.New("status failed")}
		handler := metadataRefreshHandler(func() movieRefreshClient { return client }, func() *media.PosterCache { return nil }, db, clock)
		if outcome := handler.Run(t.Context(), &jobs.Attempt{}); outcome.Result != jobs.Retry || outcome.Reason != "metadata_status_unavailable" {
			t.Fatalf("outcome = %+v", outcome)
		}
	})
	for _, tc := range []struct {
		name   string
		status metadata.KeyStatus
		reason string
	}{
		{"key_missing", metadata.KeyStatus{}, "metadata_key_missing"},
		{"key_unreadable", metadata.KeyStatus{Configured: true, Unreadable: true}, "metadata_key_unreadable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "boxset.db"), store.Options{})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })
			client := &refreshOutcomeFixture{status: tc.status}
			handler := metadataRefreshHandler(func() movieRefreshClient { return client }, func() *media.PosterCache { return nil }, db, clock)
			if outcome := handler.Run(t.Context(), &jobs.Attempt{}); outcome.Result != jobs.Succeeded || outcome.Reason != tc.reason {
				t.Fatalf("outcome = %+v", outcome)
			}
		})
	}
	t.Run("refresh_failure_retries", func(t *testing.T) {
		db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "boxset.db"), store.Options{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		seedStaleTitles(t, db, 1)
		client := &refreshOutcomeFixture{status: metadata.KeyStatus{Configured: true}, refreshErr: errors.New("provider down")}
		handler := metadataRefreshHandler(func() movieRefreshClient { return client }, func() *media.PosterCache { return nil }, db, clock)
		outcome := handler.Run(t.Context(), &jobs.Attempt{})
		if outcome.Result != jobs.Retry || outcome.Reason != "metadata_refresh_incomplete" {
			t.Fatalf("outcome = %+v", outcome)
		}
	})
	t.Run("per_run_cap", func(t *testing.T) {
		db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "boxset.db"), store.Options{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		seedStaleTitles(t, db, metadataRefreshMaxPerRun+2)
		client := &refreshOutcomeFixture{status: metadata.KeyStatus{Configured: true}}
		handler := metadataRefreshHandler(func() movieRefreshClient { return client }, func() *media.PosterCache { return nil }, db, clock)
		outcome := handler.Run(t.Context(), &jobs.Attempt{})
		if outcome.Result != jobs.Succeeded {
			t.Fatalf("outcome = %+v", outcome)
		}
		if len(client.calls) != metadataRefreshMaxPerRun {
			t.Fatalf("per-run calls = %d, want %d", len(client.calls), metadataRefreshMaxPerRun)
		}
	})
}

func countingMetadataTransport(calls *atomic.Int64, image []byte) outbound.Config {
	return outbound.Config{
		Slot:    func(context.Context) (func(), error) { return func() {}, nil },
		Version: "test",
		Transport: func(http.RoundTripper) http.RoundTripper {
			return roundTripFunc(func(request *http.Request) (*http.Response, error) {
				calls.Add(1)
				if strings.Contains(request.URL.Path, "/t/p/") {
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": {"image/jpeg"}},
						Body:       io.NopCloser(bytes.NewReader(image)),
						Request:    request,
					}, nil
				}
				return metadataFixtureResponse(request), nil
			})
		},
	}
}

func seedTerminatedMovie(t *testing.T, db *store.DB) int64 {
	t.Helper()
	var id int64
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(t.Context(), `INSERT INTO title (metadata_id, kind, name, metadata_state, poster_path, overview)
			VALUES ('tmdb:603', 'movie', 'The Matrix', 'known', '/poster.jpg', 'A hacker.')`)
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(t.Context(), `INSERT INTO metadata_title_observation
			(revision, title_id, field, fact, source_context, eligibility, eligibility_revision,
			 acquired_at, expires_at, origin, admission_ref, configuration_revision)
			VALUES (1, ?, 'metadata_id', '{"state":"known","value":"tmdb:603","source":"tmdb"}',
			 '{"provider":"tmdb","endpoint":"movie","representation":"tmdb.movie.v1","configurationRevision":1}',
			 'terminated', 1, 1, 1815552000, 'source', 'tmdb.movie', 1)`, id)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

// TestTerminatedProviderFieldsAreWithheld proves a terminated source window is
// unavailable through the API, the client and the image route, makes no
// provider call, and stays closed after the store is reopened.
func TestTerminatedProviderFieldsAreWithheld(t *testing.T) {
	ctx := t.Context()
	in, cookie := signedIn(t, "")
	id := seedTerminatedMovie(t, in.db)
	var calls atomic.Int64
	httpClient := outbound.New(countingMetadataTransport(&calls, testServerJPEG(t)))
	client := metadata.NewClient(in.db, httpClient, secret.New(in.db, filepath.Dir(in.path)), metadata.Config{EnvKey: "0123456789abcdef0123456789abcdef"})
	cache := media.NewPosterCache(posterSource{metadata: client}, posterRights{metadata: client}, 1<<20, media.MaxPosterBytes)
	backend := *in.s.backend.Load()
	backend.Metadata = client
	backend.Posters = cache
	in.s.Attach(backend)
	cookieHeader := cookie.Name + "=" + cookie.Value
	signed := func(extra ...string) *httptest.ResponseRecorder {
		return request(in.h, "GET", "/img/"+strconv.FormatInt(id, 10)+"?size=342", "", append([]string{"Cookie", cookieHeader}, extra...)...)
	}

	observation, err := client.ObserveMovie(ctx, id)
	eligible, reason := observation.Eligible, observation.Reason
	if err != nil || eligible || reason != "rights_unavailable" {
		t.Fatalf("terminated eligibility = %v %q %v", eligible, reason, err)
	}
	page, err := client.MovieEligibility(ctx, []int64{id})
	if err != nil || page[id] != "rights_unavailable" {
		t.Fatalf("terminated page = %v %v", page, err)
	}
	if _, err := client.RefreshMovie(ctx, metadata.MovieRefreshRequest{TitleID: id}); !errors.Is(err, metadata.ErrRightsUnavailable) {
		t.Fatalf("terminated refresh = %v, want rights_unavailable", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("terminated refresh reached the provider %d times", calls.Load())
	}
	var eligibility string
	if err := in.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT eligibility FROM metadata_title_observation WHERE title_id = ?`, id).Scan(&eligibility)
	}); err != nil {
		t.Fatal(err)
	}
	if eligibility != "terminated" {
		t.Fatalf("terminated refresh changed eligibility to %q", eligibility)
	}
	for _, extra := range [][]string{nil, {"If-None-Match", `"deadbeef"`}} {
		w := signed(extra...)
		if w.Code != http.StatusNotFound || code(t, w) != "poster_unavailable" || !strings.Contains(w.Body.String(), "rights_unavailable") {
			t.Fatalf("terminated image headers=%v = %d %s", extra, w.Code, w.Body.String())
		}
	}

	restarted, err := store.Open(ctx, in.path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restarted.Close() })
	reopened := metadata.NewClient(restarted, httpClient, secret.New(restarted, filepath.Dir(in.path)), metadata.Config{EnvKey: "0123456789abcdef0123456789abcdef"})
	if obs, err := reopened.ObserveMovie(ctx, id); err != nil || obs.Eligible || obs.Reason != "rights_unavailable" {
		t.Fatalf("reopened terminated eligibility = %v %q %v", obs.Eligible, obs.Reason, err)
	}
	if err := restarted.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT eligibility FROM metadata_title_observation WHERE title_id = ?`, id).Scan(&eligibility)
	}); err != nil {
		t.Fatal(err)
	}
	if eligibility != "terminated" {
		t.Fatalf("reopened observation eligibility = %q", eligibility)
	}
	next := *in.s.backend.Load()
	next.Metadata = reopened
	next.Posters = media.NewPosterCache(posterSource{metadata: reopened}, posterRights{metadata: reopened}, 1<<20, media.MaxPosterBytes)
	in.s.Attach(next)
	if w := signed("If-None-Match", `"deadbeef"`); w.Code != http.StatusNotFound {
		t.Fatalf("reopened terminated image = %d, want 404", w.Code)
	}
	if calls.Load() != 0 {
		t.Fatalf("terminated reads reached the provider %d times", calls.Load())
	}
}

// TestExpiredProviderFieldsAreWithheldByServedServer proves the wired Server
// with a real metadata client withholds an expired observation through the
// list and detail operations, not only through the client API.
func TestExpiredProviderFieldsAreWithheldByServedServer(t *testing.T) {
	ctx := t.Context()
	in, cookie := signedIn(t, "")
	var id int64
	if err := in.db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO title (metadata_id, kind, name, year, overview, poster_path, metadata_state)
			VALUES ('tmdb:603', 'movie', 'The Matrix', 1999, 'A hacker.', '/poster.jpg', 'known')`)
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO slot (title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			VALUES (?, 'movie', 'movie', 'any', 1, 'local', 1, 'en', 'en', 'on_disk', 1000)`, id); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO metadata_title_observation
			(revision, title_id, field, fact, source_context, eligibility, eligibility_revision,
			 acquired_at, expires_at, origin, admission_ref, configuration_revision)
			VALUES (1, ?, 'metadata_id', '{"state":"known","value":"tmdb:603","source":"tmdb"}',
			 '{"provider":"tmdb","endpoint":"movie","representation":"tmdb.movie.v1","configurationRevision":1}',
			 'current', 1, 1799999000, 1799999999, 'source', 'tmdb.movie', 1)`, id)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	client := metadata.NewClient(in.db, nil, secret.New(in.db, filepath.Dir(in.path)), metadata.Config{Now: func() time.Time { return now }})
	backend := *in.s.backend.Load()
	backend.Library = library.New(in.db)
	backend.Metadata = client
	in.s.Attach(backend)
	header := cookie.Name + "=" + cookie.Value

	var page api.MoviePage
	w := request(in.h, "GET", "/api/v1/movies", "", "Cookie", header)
	if w.Code != http.StatusOK {
		t.Fatalf("list = %d %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 {
		t.Fatalf("list items = %+v", page.Items)
	}
	got := page.Items[0]
	if got.Name != "" || got.NameUnavailableReason != "rights_unavailable" || got.Year != nil ||
		got.Overview != "" || got.PosterPath != "" || got.MetadataState != "unavailable" {
		t.Fatalf("expired list row = %+v", got)
	}
	var detail api.MovieDetail
	w = request(in.h, "GET", "/api/v1/movies/"+strconv.FormatInt(id, 10), "", "Cookie", header)
	if w.Code != http.StatusOK {
		t.Fatalf("detail = %d %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Name != "" || detail.PosterPath != "" || detail.MetadataState != "unavailable" ||
		!slices.Contains(detail.Reasons, api.MovieReasonRightsUnavailable) {
		t.Fatalf("expired detail = %+v reasons %+v", detail.Movie, detail.Reasons)
	}
}

// TestMovieReadFailsClosedWithoutMetadata proves a composition with no provider
// owner answers recovering instead of serving unchecked provider fields.
func TestMovieReadFailsClosedWithoutMetadata(t *testing.T) {
	in, cookie := signedIn(t, "")
	backend := *in.s.backend.Load()
	backend.Library = library.New(in.db)
	in.s.Attach(backend)
	w := request(in.h, "GET", "/api/v1/movies", "", "Cookie", cookie.Name+"="+cookie.Value)
	if w.Code != http.StatusServiceUnavailable || code(t, w) != "recovering" {
		t.Fatalf("list without metadata = %d %s", w.Code, w.Body.String())
	}
	// The image route needs the provider owner even when a cache is attached.
	rights := &posterRightsFixture{}
	rights.eligible.Store(true)
	backend = *in.s.backend.Load()
	backend.Posters = media.NewPosterCache(&posterSourceFixture{data: testServerJPEG(t)}, rights, 1<<20, media.MaxPosterBytes)
	in.s.Attach(backend)
	w = request(in.h, "GET", "/img/1?size=342", "", "Cookie", cookie.Name+"="+cookie.Value)
	if w.Code != http.StatusServiceUnavailable || code(t, w) != "recovering" {
		t.Fatalf("image without metadata = %d %s", w.Code, w.Body.String())
	}
}

// TestManualRefreshInvalidatesServedPoster proves a manual refresh through the
// wired Server drops the cached tier, so the next image request refetches the
// accepted representation.
func TestManualRefreshInvalidatesServedPoster(t *testing.T) {
	ctx := t.Context()
	in, cookie := signedIn(t, "")
	var calls atomic.Int64
	httpClient := outbound.New(countingMetadataTransport(&calls, testServerJPEG(t)))
	client := metadata.NewClient(in.db, httpClient, secret.New(in.db, filepath.Dir(in.path)),
		metadata.Config{EnvKey: "0123456789abcdef0123456789abcdef"})
	cache := media.NewPosterCache(posterSource{metadata: client}, posterRights{metadata: client}, 1<<20, media.MaxPosterBytes)
	backend := *in.s.backend.Load()
	backend.Metadata = client
	backend.Posters = cache
	in.s.Attach(backend)
	if err := in.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO title (id, metadata_id, kind, name, metadata_state, poster_path)
			VALUES (1, 'tmdb:603', 'movie', 'The Matrix', 'known', '/poster.jpg')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	header := cookie.Name + "=" + cookie.Value
	if w := request(in.h, "GET", "/img/1?size=342", "", "Cookie", header); w.Code != http.StatusOK {
		t.Fatalf("prime image = %d %s", w.Code, w.Body.String())
	}
	if calls.Load() != 1 {
		t.Fatalf("prime calls = %d", calls.Load())
	}
	if w := request(in.h, "POST", "/api/v1/movies/1/refresh", `{}`, "Cookie", header); w.Code != http.StatusOK {
		t.Fatalf("manual refresh = %d %s", w.Code, w.Body.String())
	}
	afterRefresh := calls.Load()
	if w := request(in.h, "GET", "/img/1?size=342", "", "Cookie", header); w.Code != http.StatusOK {
		t.Fatalf("refreshed image = %d %s", w.Code, w.Body.String())
	}
	if calls.Load() != afterRefresh+1 {
		t.Fatalf("invalidation left cached bytes: calls %d -> %d", afterRefresh, calls.Load())
	}
}

// TestSeriesMappingProviderIdentities proves the server composition projects the
// SAME retained canonical Release.ProviderIdentities into the reviewed mapping
// input, keeping the namespace, value and provenance of each fact. A
// namespace-inverted release cannot borrow another namespace's link.
func TestSeriesMappingProviderIdentities(t *testing.T) {
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO title (id, metadata_id, kind, name)
			VALUES (1, 'tmdb:101', 'series', 'Night Court')`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO series_authority
			(title_id, revision, state, selected_provider, selected_order, mapping_revision, source_health)
			VALUES (1, 1, 'active', 'tmdb', 'tmdb_default', 1, '{"state":"current"}')`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO series_provider_link
			(revision, title_id, provider, provider_id, verified_at, payload, origin,
			 admission_ref, admission_revision, configuration_revision, eligibility, eligibility_revision)
			VALUES (1, 1, 'tmdb', '101', 1700000000, '{}', 'source', 'fixture', 1, 7, 'current', 1)`); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	known := func(value int64) *indexer.Fact[int64] {
		fact := indexer.KnownFact(value, "newznab")
		return &fact
	}
	release := indexer.Release{
		Ref:   indexer.ReleaseRef{ID: 16, SourceID: 2, SearchID: 3, QueryID: 4, Key: "release-16", Revision: 1},
		Key:   "release-16",
		Title: "Night.Court.S02.1080p",
		ProviderIdentities: indexer.ProviderTitleIdentities{
			Movie: known(101),
			IMDB: &indexer.Fact[string]{
				State: indexer.FactKnown, Value: "tt1234567", Source: "newznab",
			},
			TVDB:   known(900),
			Source: "newznab",
		},
	}

	projected, err := MappingRelease(release)
	if err != nil {
		t.Fatal(err)
	}
	if projected.Ref != "release-16" || projected.Title != release.Title {
		t.Fatalf("projected release = %+v", projected)
	}
	values := make(map[string]string)
	for _, identity := range projected.Identities {
		if identity.Source != "newznab" {
			t.Fatalf("%s lost provenance: %+v", identity.Namespace, identity)
		}
		values[identity.Namespace] = identity.Value
	}
	if values["tmdb"] != "101" || values["imdb"] != "tt1234567" || values["tvdb"] != "900" {
		t.Fatalf("projected identities = %+v", values)
	}

	evidence := library.SourceEvidence{
		Provider: "tmdb", APIVersion: "3", SourceRef: "fixture",
		InputSHA256: strings.Repeat("a", 64), FetchedAt: 1700000000,
		ConfigurationRevision: 7, Language: "en", Representation: "season_details",
		CacheState: string(metadata.CacheNetwork),
	}
	observation := library.CatalogueObservation{
		Series:         library.ProviderRef{Provider: "tmdb", ID: "101"},
		RequestedOrder: "tmdb_default",
		Enumeration:    library.EnumerationPartial,
		Evidence:       evidence,
		Episodes: []library.EpisodeObservation{{
			ProviderID: "201", Season: 2, Number: 3,
			Air: library.Air{Precision: library.AirUnknown, Evidence: evidence},
		}},
	}
	libraryOwner := library.New(db)
	prep, err := libraryOwner.PrepareMapping(t.Context(), library.PrepareMappingRequest{
		TitleID: 1, Release: projected, Observation: observation, RequestID: "server-release",
	})
	if err != nil {
		t.Fatalf("prepare from the projected release: %v", err)
	}
	if prep.Preview.New != 1 || len(prep.Preview.Items) != 1 || prep.Preview.Items[0].ProviderID != "201" {
		t.Fatalf("preview = %+v", prep.Preview)
	}

	mixed := release
	mixed.ProviderIdentities.TVDB = &indexer.Fact[int64]{State: indexer.FactUnknown}
	mixedRelease, err := MappingRelease(mixed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := libraryOwner.PrepareMapping(t.Context(), library.PrepareMappingRequest{
		TitleID: 1, Release: mixedRelease, Observation: observation, RequestID: "server-mixed",
	}); err != nil {
		t.Fatalf("known with unknown namespace: %v", err)
	}

	inverted := release
	inverted.ProviderIdentities.Movie = nil
	inverted.ProviderIdentities.TVDB = known(101)
	projected, err = MappingRelease(inverted)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := libraryOwner.PrepareMapping(t.Context(), library.PrepareMappingRequest{
		TitleID: 1, Release: projected, Observation: observation, RequestID: "server-inverted",
	}); !errors.Is(err, library.ErrMappingConflict) {
		t.Fatalf("namespace inversion error = %v", err)
	}
}

// TestSeriesFollow proves the concrete Server delegate runs the real Library
// validator on the persisted additive automation owner, survives restart and
// refuses a missing delegate, a changed policy, a foreign epoch or a wrong
// binding.
func TestSeriesFollow(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "follow.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ref, binding, searchID := seedServerFollow(t, db, dir)
	now := time.Unix(1_700_000_000, 0)

	srv, err := newServer(fakeDist(t), "")
	if err != nil {
		t.Fatal(err)
	}
	owner := library.New(db)
	srv.Attach(Backend{DB: db, Library: owner})
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		return srv.RecheckSlotAutomation(ctx, tx, ref, binding, now)
	}); err != nil {
		t.Fatalf("delegate: %v", err)
	}
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		wrong := binding
		wrong.ResourceID++
		return srv.RecheckSlotAutomation(ctx, tx, ref, wrong, now)
	}); !errors.Is(err, library.ErrFollowForbidden) && !errors.Is(err, library.ErrFollowStale) {
		t.Fatalf("wrong binding = %v, want refusal", err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE series_scope_policy SET follow = 'paused' WHERE title_id = 1`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		return srv.RecheckSlotAutomation(ctx, tx, ref, binding, now)
	}); !errors.Is(err, library.ErrFollowForbidden) {
		t.Fatalf("paused delegate = %v, want forbidden", err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE series_scope_policy SET follow = 'enabled' WHERE title_id = 1`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		return (&Server{}).RecheckSlotAutomation(ctx, tx, ref, binding, now)
	}); !errors.Is(err, auth.ErrAutomationUnavailable) {
		t.Fatalf("unattached delegate = %v, want dependency_unavailable", err)
	}
	if searchID <= 0 {
		t.Fatalf("search id = %d", searchID)
	}

	// Restart keeps the same persisted owner; a changed restore epoch denies.
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(ctx, filepath.Join(dir, "follow.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close() }()
	restarted, err := newServer(fakeDist(t), "")
	if err != nil {
		t.Fatal(err)
	}
	restarted.Attach(Backend{DB: reopened, Library: library.New(reopened)})
	if err := reopened.Read(ctx, func(tx *sql.Tx) error {
		return restarted.RecheckSlotAutomation(ctx, tx, ref, binding, now)
	}); err != nil {
		t.Fatalf("restart delegate: %v", err)
	}
	if err := reopened.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE installation SET restore_epoch = restore_epoch + 1 WHERE id = 1`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := reopened.Read(ctx, func(tx *sql.Tx) error {
		return restarted.RecheckSlotAutomation(ctx, tx, ref, binding, now)
	}); err == nil {
		t.Fatal("a foreign restore epoch was accepted")
	}
}

func seedServerFollow(t *testing.T, db *store.DB, dir string) (auth.AutomationSlotRef, auth.ExecutionBinding, int64) {
	t.Helper()
	ctx := t.Context()
	var epoch int64
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT restore_epoch FROM installation WHERE id = 1`).Scan(&epoch)
	}); err != nil {
		t.Fatal(err)
	}
	var searchID int64 = 50
	ref := auth.AutomationSlotRef{
		ScopeNamespace: auth.AutomationScopeNamespace, ScopeID: 5, ScopeRevision: 1,
		TitleID: 1, SlotID: 10, RestoreEpoch: epoch,
	}
	occurrence := strings.Repeat("a", 32)
	binding := auth.ExecutionBinding{
		OperationKind: "search", OperationID: searchID, ResourceKind: "indexer.search_campaign", ResourceID: searchID,
		PayloadSHA256: followServerPayload(occurrence),
		BindingSHA256: followServerBinding(ref, occurrence, searchID),
	}
	memberDigest := sha256.Sum256([]byte("1\n"))
	payload := `{"change":{"slotId":10,"target":{"kind":"series","mappingRevision":1},` +
		`"preset":"all","futureRule":{"kind":"none"},"evaluationZone":"UTC","expectedRevision":1},` +
		`"evaluatedAt":1000,"expiresAt":2000,"evaluationZone":"UTC","baseMappingRevision":1,` +
		`"baseCoverageRevision":1,"targetDigest":"` + strings.Repeat("c", 64) + `"}`
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		stmts := []string{
			`INSERT INTO title (id, metadata_id, kind, name) VALUES (1, 'tvdb:101', 'series', 'Follow Show')`,
			`INSERT INTO series_authority (title_id, revision, state, selected_provider, selected_order, mapping_revision, source_health)
				VALUES (1, 3, 'active', 'tvdb', 'tvdb_aired', 1, '{"state":"current"}')`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language)
				VALUES (10, 1, 'hd', 'HD', 'HD-1080p', 1, 'local', 1, 'en', 'en')`,
			`INSERT INTO episode (id, title_id, ord, season, number, air_precision) VALUES (1, 1, 1, 1, 1, 'date')`,
			`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state, size_bytes) VALUES (10, 1, 1, 1, 1, 'missing', 0)`,
			`INSERT INTO series_scope_policy (title_id, slot_id, revision, preset, desired_set_revision, future_rule, follow, stop_reason)
				VALUES (1, 10, 2, 'all', 2, '{"kind":"none"}', 'enabled', NULL)`,
			`INSERT INTO indexer_config (id, key, name, kind, base_url, api_path, secret_id, enabled, priority, config_revision,
				capability_revision, api_limit, api_window_s, grab_limit, grab_window_s, created_at, updated_at)
				VALUES (1, 'follow', 'Follow', 'newznab', 'http://127.0.0.1', '/api', 1, 1, 5, 1, 1, 10, 60, 5, 60, 0, 0)`,
			`INSERT INTO indexer_status (source_id, state, config_revision, revision) VALUES (1, 'ok', 1, 1)`,
			`INSERT INTO slot_indexer (slot_id, indexer_key) VALUES (10, 'follow')`,
			`INSERT INTO indexer_search (id, source_id, mode, state, accepted_at, completed_queries, total_queries, revision)
				VALUES (50, 1, 'automatic', 'accepted', 10, 0, 1, 1)`,
			`INSERT INTO indexer_query (id, search_id, campaign_id, mode, query, state, revision)
				VALUES (60, 50, NULL, 'series', 'Follow Show', 'pending', 1)`,
		}
		for _, stmt := range stmts {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO scope_operation
			(id, revision, title_id, slot_id, payload, selected_count, selected_digest, sealed)
			VALUES (5, 1, 1, 10, ?, 1, ?, 0)`, payload, hex.EncodeToString(memberDigest[:])); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO scope_operation_item
			(operation_id, operation_revision, title_id, slot_id, ordinal, episode_id) VALUES (5, 1, 1, 10, 0, 1)`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE scope_operation SET sealed = 1 WHERE id = 5`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO series_follow_work
			(id, revision, scope_id, scope_revision, title_id, slot_id, mapping_revision, occurrence, search_id, state)
			VALUES (1, 2, 5, 1, 1, 10, 1, ?, 50, 'accepted')`, occurrence); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO auth_automation_slot
			(revision, title_id, slot_id, restore_epoch, scope_namespace, scope_id, scope_revision, state, expires_at, created_at, revoked_at)
			VALUES (1, 1, 10, ?, 'library.series_scope_policy', 5, 1, 'active', NULL, 10, NULL)`, epoch)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return ref, binding, searchID
}

func followServerPayload(occurrence string) string {
	sum := sha256.Sum256([]byte("boxset.series-follow-payload/1\n" + occurrence))
	return hex.EncodeToString(sum[:])
}

func followServerBinding(ref auth.AutomationSlotRef, occurrence string, searchID int64) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("boxset.series-follow-binding/1\n%s\n%d\n%d\n%d\n%d\n%d\n%d\n%s",
		ref.ScopeNamespace, ref.ScopeID, ref.ScopeRevision, ref.TitleID, ref.SlotID, ref.RestoreEpoch, searchID, occurrence)))
	return hex.EncodeToString(sum[:])
}

// TestBTNConsumerDispatch drives every btn consumer arm (interactive
// SearchIndexer, the queue machine re-search closure, TestBTNIndexer and
// the RSS pass) to one BTN stub and proves the feed GET path is never
// reached; caps-absent and stale-capability sources refuse typed without
// a send.
func TestBTNConsumerDispatch(t *testing.T) {
	ctx := t.Context()
	var gets, posts int
	var lastSearch string
	entry := `{"GroupName":"Neutral Series","GroupID":"55","TorrentID":"7","SeriesID":"66","Series":"Neutral Show","Category":"Episode","Snatched":"0","Seeders":"7","Leechers":"3","Source":"Internal","Container":"MKV","Codec":"x264","Resolution":"1080p","Origin":"Internal","ReleaseName":"Neutral.Show.S01E01.1080p","Size":"1000","Time":"1704153600","TvdbID":"274835","TvrageID":null,"ImdbID":"tt0000100","InfoHash":"0123456789abcdef0123456789abcdef01234567","Tags":[],"Genres":[],"DownloadURL":"https://peer.test/dl/7"}`
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Method == http.MethodGet {
			gets++
		} else {
			posts++
		}
		var req struct {
			ID     int64 `json:"id"`
			Params struct {
				Search json.RawMessage `json:"search"`
			} `json:"params"`
		}
		_ = json.Unmarshal(body, &req)
		lastSearch = string(req.Params.Search)
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(string(body), `"results":1,`) {
			_, _ = fmt.Fprintf(w, `{"id":%d,"result":{"results":"0"}}`, req.ID)
			return
		}
		_, _ = fmt.Fprintf(w, `{"id":%d,"result":{"results":"1","torrents":{"7":%s}}}`, req.ID, entry)
	}))
	defer stub.Close()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	source := indexer.New(db, outbound.New(outbound.Config{
		Slot:    func(context.Context) (func(), error) { return func() {}, nil },
		Version: "test",
	}), secret.New(db, dir), indexer.Config{})
	server, err := newServer(fakeDist(t), "")
	if err != nil {
		t.Fatal(err)
	}
	server.Attach(Backend{DB: db, Indexer: source})
	saved, err := source.Save(ctx, indexer.SaveInput{
		Key: "btn", Name: "BTN Tracker", Kind: "btn", BaseURL: stub.URL, APIPath: "/api",
		APIKey: "secret-key", APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 10, GrabWindowSeconds: 3600,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := source.Test(ctx, saved.ID); err != nil {
		t.Fatal(err)
	}
	got, err := source.Get(ctx, saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	enabled, err := source.Save(ctx, indexer.SaveInput{
		ID: got.ID, Key: got.Key, Name: got.Name, Kind: got.Kind, BaseURL: got.BaseURL,
		APIPath: got.APIPath, Enabled: true,
		APILimit: got.APILimit, APIWindowSeconds: got.APIWindowSeconds,
		GrabLimit: got.GrabLimit, GrabWindowSeconds: got.GrabWindowSeconds,
		ExpectedRevision: got.ConfigRevision,
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := server.SearchIndexer(ctx, int64(enabled.ID), "neutral")
	if err != nil || len(result.Releases) != 1 {
		t.Fatalf("SearchIndexer = %+v err %v, want one BTN release", result, err)
	}
	if err := indexerSearch(source)(ctx, int64(enabled.ID), "neutral"); err != nil {
		t.Fatalf("machine re-search err = %v", err)
	}
	caps, _, err := server.TestBTNIndexer(ctx, int64(enabled.ID))
	if err != nil || caps.Representation != "btn" {
		t.Fatalf("TestBTNIndexer caps = %+v err %v, want btn", caps, err)
	}
	parser, err := parse.NewParser(parse.Options{Now: func() time.Time { return time.Unix(1705028645, 0) }})
	if err != nil {
		t.Fatal(err)
	}
	engine := decision.NewEngine(parser, func() time.Time { return time.Unix(1705028645, 0) })
	outcome := rssHandler(func() *indexer.Source { return source }, db, engine, parser).Run(ctx, nil)
	if outcome.Result != jobs.Succeeded {
		t.Fatalf("rss outcome = %+v, want succeeded", outcome)
	}
	if !strings.Contains(lastSearch, "86400") {
		t.Fatalf("rss search = %s, want the recent age criterion", lastSearch)
	}
	if gets != 0 {
		t.Fatalf("feed GET sends = %d, want zero across every btn arm", gets)
	}
	postsBefore := posts
	raw, err := source.Save(ctx, indexer.SaveInput{
		Key: "btnraw", Name: "BTN Raw", Kind: "btn", BaseURL: stub.URL, APIPath: "/api",
		APIKey: "secret-key", APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 10, GrabWindowSeconds: 3600,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := source.Search(ctx, raw.ID, "neutral"); !errors.Is(err, indexer.ErrSourceDisabled) {
		t.Fatalf("caps-absent btn search err = %v, want ErrSourceDisabled", err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE indexer_status SET config_revision = config_revision + 1 WHERE source_id = ?`, int64(enabled.ID))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := server.SearchIndexer(ctx, int64(enabled.ID), "neutral"); !errors.Is(err, indexer.ErrSourceDisabled) {
		t.Fatalf("stale-capability btn search err = %v, want ErrSourceDisabled", err)
	}
	if posts != postsBefore || gets != 0 {
		t.Fatalf("refused btn searches sent: posts %d->%d gets %d", postsBefore, posts, gets)
	}
	// Get-error cell: a failed configuration read refuses on every BTN arm
	// before dispatch — no feed GET, no JSON-RPC POST, no key anywhere.
	if _, _, err := server.TestBTNIndexer(ctx, 999999); err == nil {
		t.Fatal("TestBTNIndexer on a missing source = nil error, want refusal")
	}
	if _, err := server.SearchIndexer(ctx, 999999, "neutral"); err == nil {
		t.Fatal("SearchIndexer on a missing source = nil error, want refusal")
	}
	if err := indexerSearch(source)(ctx, 999999, "neutral"); err == nil {
		t.Fatal("machine re-search on a missing source = nil error, want refusal")
	}
	if posts != postsBefore || gets != 0 {
		t.Fatalf("Get-error arms sent: posts %d->%d gets %d, want unchanged and zero GETs", postsBefore, posts, gets)
	}
}

// TestFileListConsumerDispatch proves one FileList source reaches every
// consumer arm (SearchIndexer, the queue machine re-search closure,
// TestFileListIndexer and the RSS pass) over Basic-auth api.php GETs only,
// and that a stale-capability source refuses typed without a send.
func TestFileListConsumerDispatch(t *testing.T) {
	ctx := t.Context()
	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("filelist-user:secret-pass"))
	var sends int
	var lastAction, lastPath string
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sends++
		lastPath = r.URL.Path
		lastAction = r.URL.Query().Get("action")
		if r.Header.Get("Authorization") != wantAuth || strings.Contains(r.URL.RawQuery, "secret-pass") || strings.Contains(r.URL.RawQuery, "apikey") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if lastAction == "latest-torrents" {
			_, _ = fmt.Fprint(w, `[]`)
			return
		}
		_, _ = fmt.Fprint(w, `[{"id":7,"name":"Neutral.Show.S01E01.1080p","size":1000,"seeders":7,"leechers":3,"imdb":"tt0000100","upload_date":"2024-01-02 03:04:05","freeleech":0,"internal":0}]`)
	}))
	defer stub.Close()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	source := indexer.New(db, outbound.New(outbound.Config{
		Slot:    func(context.Context) (func(), error) { return func() {}, nil },
		Version: "test",
	}), secret.New(db, dir), indexer.Config{})
	server, err := newServer(fakeDist(t), "")
	if err != nil {
		t.Fatal(err)
	}
	server.Attach(Backend{DB: db, Indexer: source})
	saved, err := source.Save(ctx, indexer.SaveInput{
		Key: "filelist", Name: "FileList Tracker", Kind: "filelist", BaseURL: stub.URL, APIPath: "/api",
		Username: "filelist-user", Passkey: "secret-pass", APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 10, GrabWindowSeconds: 3600,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := source.Test(ctx, saved.ID); err != nil {
		t.Fatal(err)
	}
	got, err := source.Get(ctx, saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	enabled, err := source.Save(ctx, indexer.SaveInput{
		ID: got.ID, Key: got.Key, Name: got.Name, Kind: got.Kind, BaseURL: got.BaseURL,
		APIPath: got.APIPath, Enabled: true,
		APILimit: got.APILimit, APIWindowSeconds: got.APIWindowSeconds,
		GrabLimit: got.GrabLimit, GrabWindowSeconds: got.GrabWindowSeconds,
		ExpectedRevision: got.ConfigRevision,
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := server.SearchIndexer(ctx, int64(enabled.ID), "neutral")
	if err != nil || len(result.Releases) != 1 {
		t.Fatalf("SearchIndexer = %+v err %v, want one FileList release", result, err)
	}
	if err := indexerSearch(source)(ctx, int64(enabled.ID), "neutral"); err != nil {
		t.Fatalf("machine re-search err = %v", err)
	}
	caps, _, err := server.TestFileListIndexer(ctx, int64(enabled.ID))
	if err != nil || caps.Representation != "filelist" {
		t.Fatalf("TestFileListIndexer caps = %+v err %v, want filelist", caps, err)
	}
	parser, err := parse.NewParser(parse.Options{Now: func() time.Time { return time.Unix(1705028645, 0) }})
	if err != nil {
		t.Fatal(err)
	}
	engine := decision.NewEngine(parser, func() time.Time { return time.Unix(1705028645, 0) })
	outcome := rssHandler(func() *indexer.Source { return source }, db, engine, parser).Run(ctx, nil)
	if outcome.Result != jobs.Succeeded {
		t.Fatalf("rss outcome = %+v, want succeeded", outcome)
	}
	if lastPath != "/api.php" || lastAction != "latest-torrents" {
		t.Fatalf("rss wire = %s action %s, want api.php latest-torrents", lastPath, lastAction)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE indexer_status SET config_revision = config_revision + 1 WHERE source_id = ?`, int64(enabled.ID))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	before := sends
	if _, err := server.SearchIndexer(ctx, int64(enabled.ID), "neutral"); !errors.Is(err, indexer.ErrSourceDisabled) {
		t.Fatalf("stale-capability filelist search err = %v, want ErrSourceDisabled", err)
	}
	if sends != before {
		t.Fatalf("refused filelist search sent: %d->%d", before, sends)
	}
}

// TestHDBitsConsumerDispatch proves one HDBits source reaches every
// consumer arm (SearchIndexer, the queue machine re-search closure,
// TestHDBitsIndexer and the RSS pass) over Basic-auth JSON POSTs only,
// and that a stale-capability source refuses typed without a send.
func TestHDBitsConsumerDispatch(t *testing.T) {
	ctx := t.Context()
	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("hdbit-user:secret-pass"))
	var sends int
	var lastMethod, lastPath string
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sends++
		lastMethod, lastPath = r.Method, r.URL.Path
		if r.Header.Get("Authorization") != wantAuth || strings.Contains(r.URL.RawQuery, "secret-pass") || strings.Contains(r.URL.RawQuery, "apikey") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"status":0,"data":[{"id":7,"name":"Neutral.Show.S01E01.1080p","size":1000,"seeders":7,"leechers":3,"imdb":100,"tvdb":"700100","uploaded":"2024-01-02 03:04:05","freeleech":"yes"}]}`)
	}))
	defer stub.Close()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	source := indexer.New(db, outbound.New(outbound.Config{
		Slot:    func(context.Context) (func(), error) { return func() {}, nil },
		Version: "test",
	}), secret.New(db, dir), indexer.Config{})
	server, err := newServer(fakeDist(t), "")
	if err != nil {
		t.Fatal(err)
	}
	server.Attach(Backend{DB: db, Indexer: source})
	saved, err := source.Save(ctx, indexer.SaveInput{
		Key: "hdbit", Name: "HDBits Tracker", Kind: "hdbit", BaseURL: stub.URL, APIPath: "/api",
		Username: "hdbit-user", Passkey: "secret-pass", APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 10, GrabWindowSeconds: 3600,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := source.Test(ctx, saved.ID); err != nil {
		t.Fatal(err)
	}
	got, err := source.Get(ctx, saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	enabled, err := source.Save(ctx, indexer.SaveInput{
		ID: got.ID, Key: got.Key, Name: got.Name, Kind: got.Kind, BaseURL: got.BaseURL,
		APIPath: got.APIPath, Enabled: true,
		APILimit: got.APILimit, APIWindowSeconds: got.APIWindowSeconds,
		GrabLimit: got.GrabLimit, GrabWindowSeconds: got.GrabWindowSeconds,
		ExpectedRevision: got.ConfigRevision,
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := server.SearchIndexer(ctx, int64(enabled.ID), "neutral")
	if err != nil || len(result.Releases) != 1 {
		t.Fatalf("SearchIndexer = %+v err %v, want one HDBits release", result, err)
	}
	if err := indexerSearch(source)(ctx, int64(enabled.ID), "neutral"); err != nil {
		t.Fatalf("machine re-search err = %v", err)
	}
	caps, _, err := server.TestHDBitsIndexer(ctx, int64(enabled.ID))
	if err != nil || caps.Representation != "hdbit" {
		t.Fatalf("TestHDBitsIndexer caps = %+v err %v, want hdbit", caps, err)
	}
	parser, err := parse.NewParser(parse.Options{Now: func() time.Time { return time.Unix(1705028645, 0) }})
	if err != nil {
		t.Fatal(err)
	}
	engine := decision.NewEngine(parser, func() time.Time { return time.Unix(1705028645, 0) })
	outcome := rssHandler(func() *indexer.Source { return source }, db, engine, parser).Run(ctx, nil)
	if outcome.Result != jobs.Succeeded {
		t.Fatalf("rss outcome = %+v, want succeeded", outcome)
	}
	if lastMethod != "POST" || lastPath != "/api/torrents" {
		t.Fatalf("rss wire = %s %s, want POST /api/torrents", lastMethod, lastPath)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE indexer_status SET config_revision = config_revision + 1 WHERE source_id = ?`, int64(enabled.ID))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	before := sends
	if _, err := server.SearchIndexer(ctx, int64(enabled.ID), "neutral"); !errors.Is(err, indexer.ErrSourceDisabled) {
		t.Fatalf("stale-capability hdbit search err = %v, want ErrSourceDisabled", err)
	}
	if sends != before {
		t.Fatalf("refused hdbit search sent: %d->%d", before, sends)
	}
}

// TestPTPConsumerDispatch proves one PTP source reaches every consumer arm
// (SearchIndexer, the queue machine re-search closure, TestPTPIndexer and the
// RSS pass) over Basic-auth torrents.php GETs only with zero feed GETs, and
// that a caps-absent or stale-capability source refuses typed without a send.
func TestPTPConsumerDispatch(t *testing.T) {
	ctx := t.Context()
	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("ptp-user:secret-pass"))
	var sends, feedGets int
	var lastMethod, lastPath string
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sends++
		lastMethod, lastPath = r.Method, r.URL.Path
		if r.URL.Query().Get("action") != "advanced" {
			feedGets++
		}
		if r.Header.Get("Authorization") != wantAuth || strings.Contains(r.URL.RawQuery, "secret-pass") || strings.Contains(r.URL.RawQuery, "apikey") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"TotalResults":1,"Movies":[{"imdb":"tt0000100","Torrents":[{"id":7,"name":"Neutral.Movie.7.1080p","size":1000,"seeders":7,"uploaded":"2024-01-02 03:04:05","golden":1}]}]}`)
	}))
	defer stub.Close()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	source := indexer.New(db, outbound.New(outbound.Config{
		Slot:    func(context.Context) (func(), error) { return func() {}, nil },
		Version: "test",
	}), secret.New(db, dir), indexer.Config{})
	server, err := newServer(fakeDist(t), "")
	if err != nil {
		t.Fatal(err)
	}
	server.Attach(Backend{DB: db, Indexer: source})
	saved, err := source.Save(ctx, indexer.SaveInput{
		Key: "ptp", Name: "PassThePopcorn Tracker", Kind: "ptp", BaseURL: stub.URL, APIPath: "/api",
		Username: "ptp-user", Passkey: "secret-pass", APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 10, GrabWindowSeconds: 3600,
	})
	if err != nil {
		t.Fatal(err)
	}
	before := sends
	if _, err := server.SearchIndexer(ctx, int64(saved.ID), "neutral"); !errors.Is(err, indexer.ErrSourceDisabled) {
		t.Fatalf("caps-absent ptp search err = %v, want ErrSourceDisabled", err)
	}
	if sends != before {
		t.Fatalf("caps-absent ptp search sent: %d->%d", before, sends)
	}
	if _, _, err := source.Test(ctx, saved.ID); err != nil {
		t.Fatal(err)
	}
	got, err := source.Get(ctx, saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	enabled, err := source.Save(ctx, indexer.SaveInput{
		ID: got.ID, Key: got.Key, Name: got.Name, Kind: got.Kind, BaseURL: got.BaseURL,
		APIPath: got.APIPath, Enabled: true,
		APILimit: got.APILimit, APIWindowSeconds: got.APIWindowSeconds,
		GrabLimit: got.GrabLimit, GrabWindowSeconds: got.GrabWindowSeconds,
		ExpectedRevision: got.ConfigRevision,
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := server.SearchIndexer(ctx, int64(enabled.ID), "neutral")
	if err != nil || len(result.Releases) != 1 {
		t.Fatalf("SearchIndexer = %+v err %v, want one PTP release", result, err)
	}
	if err := indexerSearch(source)(ctx, int64(enabled.ID), "neutral"); err != nil {
		t.Fatalf("machine re-search err = %v", err)
	}
	caps, _, err := server.TestPTPIndexer(ctx, int64(enabled.ID))
	if err != nil || caps.Representation != "ptp" {
		t.Fatalf("TestPTPIndexer caps = %+v err %v, want ptp", caps, err)
	}
	parser, err := parse.NewParser(parse.Options{Now: func() time.Time { return time.Unix(1705028645, 0) }})
	if err != nil {
		t.Fatal(err)
	}
	engine := decision.NewEngine(parser, func() time.Time { return time.Unix(1705028645, 0) })
	outcome := rssHandler(func() *indexer.Source { return source }, db, engine, parser).Run(ctx, nil)
	if outcome.Result != jobs.Succeeded {
		t.Fatalf("rss outcome = %+v, want succeeded", outcome)
	}
	if lastMethod != "GET" || lastPath != "/torrents.php" {
		t.Fatalf("rss wire = %s %s, want GET /torrents.php", lastMethod, lastPath)
	}
	if feedGets != 0 {
		t.Fatalf("ptp consumer made %d non-advanced feed GETs, want 0", feedGets)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE indexer_status SET config_revision = config_revision + 1 WHERE source_id = ?`, int64(enabled.ID))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	before = sends
	if _, err := server.SearchIndexer(ctx, int64(enabled.ID), "neutral"); !errors.Is(err, indexer.ErrSourceDisabled) {
		t.Fatalf("stale-capability ptp search err = %v, want ErrSourceDisabled", err)
	}
	if sends != before {
		t.Fatalf("refused ptp search sent: %d->%d", before, sends)
	}
}

// TestTorrentPotatoConsumerDispatch proves one TorrentPotato source reaches
// every consumer arm (SearchIndexer, the queue machine re-search closure,
// TestTorrentPotatoIndexer and the RSS pass) over Basic-auth search GETs only
// with zero feed GETs, and that a caps-absent or stale-capability source
// refuses typed without a send.
func TestTorrentPotatoConsumerDispatch(t *testing.T) {
	ctx := t.Context()
	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("potato-user:secret-pass"))
	var sends, feedGets int
	var lastMethod, lastPath string
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sends++
		lastMethod, lastPath = r.Method, r.URL.Path
		if r.URL.Query().Get("search") == "" && r.URL.Query().Get("imdbid") == "" {
			feedGets++
		}
		if r.Header.Get("Authorization") != wantAuth || strings.Contains(r.URL.RawQuery, "secret-pass") || strings.Contains(r.URL.RawQuery, "apikey") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"results":[{"release_name":"Neutral.Movie.7.1080p","download_url":"magnet:?xt=urn:btih:ABCDEF0123","details_url":"https://peer.test/details/7","size":2,"publish_date":"2024-01-02 03:04:05","seeders":7,"leechers":3}]}`)
	}))
	defer stub.Close()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	source := indexer.New(db, outbound.New(outbound.Config{
		Slot:    func(context.Context) (func(), error) { return func() {}, nil },
		Version: "test",
	}), secret.New(db, dir), indexer.Config{})
	server, err := newServer(fakeDist(t), "")
	if err != nil {
		t.Fatal(err)
	}
	server.Attach(Backend{DB: db, Indexer: source})
	saved, err := source.Save(ctx, indexer.SaveInput{
		Key: "torrentpotato", Name: "TorrentPotato Tracker", Kind: "torrentpotato", BaseURL: stub.URL, APIPath: "/api",
		Username: "potato-user", Passkey: "secret-pass",
		SizeUnit: "binary_mebibytes", SourceContractDigest: "4c02087e22a490117ef9862b1a8342e87b7c9978",
		APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 10, GrabWindowSeconds: 3600,
	})
	if err != nil {
		t.Fatal(err)
	}
	before := sends
	if _, err := server.SearchIndexer(ctx, int64(saved.ID), "neutral"); !errors.Is(err, indexer.ErrSourceDisabled) {
		t.Fatalf("caps-absent torrentpotato search err = %v, want ErrSourceDisabled", err)
	}
	if sends != before {
		t.Fatalf("caps-absent torrentpotato search sent: %d->%d", before, sends)
	}
	if _, _, err := source.Test(ctx, saved.ID); err != nil {
		t.Fatal(err)
	}
	got, err := source.Get(ctx, saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	enabled, err := source.Save(ctx, indexer.SaveInput{
		ID: got.ID, Key: got.Key, Name: got.Name, Kind: got.Kind, BaseURL: got.BaseURL,
		APIPath: got.APIPath, Enabled: true, SizeUnit: got.SizeUnit, SourceContractDigest: got.SourceContractDigest,
		APILimit: got.APILimit, APIWindowSeconds: got.APIWindowSeconds,
		GrabLimit: got.GrabLimit, GrabWindowSeconds: got.GrabWindowSeconds,
		ExpectedRevision: got.ConfigRevision,
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := server.SearchIndexer(ctx, int64(enabled.ID), "neutral")
	if err != nil || len(result.Releases) != 1 {
		t.Fatalf("SearchIndexer = %+v err %v, want one TorrentPotato release", result, err)
	}
	if result.Releases[0].SizeBytes != 2097152 {
		t.Fatalf("converted size = %d, want exact binary mebibytes", result.Releases[0].SizeBytes)
	}
	if err := indexerSearch(source)(ctx, int64(enabled.ID), "neutral"); err != nil {
		t.Fatalf("machine re-search err = %v", err)
	}
	caps, _, err := server.TestTorrentPotatoIndexer(ctx, int64(enabled.ID))
	if err != nil || caps.Representation != "torrentpotato" || caps.SizeUnit != "binary_mebibytes" {
		t.Fatalf("TestTorrentPotatoIndexer caps = %+v err %v, want torrentpotato binary profile", caps, err)
	}
	parser, err := parse.NewParser(parse.Options{Now: func() time.Time { return time.Unix(1705028645, 0) }})
	if err != nil {
		t.Fatal(err)
	}
	engine := decision.NewEngine(parser, func() time.Time { return time.Unix(1705028645, 0) })
	outcome := rssHandler(func() *indexer.Source { return source }, db, engine, parser).Run(ctx, nil)
	if outcome.Result != jobs.Succeeded {
		t.Fatalf("rss outcome = %+v, want succeeded", outcome)
	}
	if lastMethod != "GET" || lastPath != "/" {
		t.Fatalf("rss wire = %s %s, want GET /", lastMethod, lastPath)
	}
	if feedGets != 0 {
		t.Fatalf("torrentpotato consumer made %d feed GETs without a search form, want 0", feedGets)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE indexer_status SET config_revision = config_revision + 1 WHERE source_id = ?`, int64(enabled.ID))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	before = sends
	if _, err := server.SearchIndexer(ctx, int64(enabled.ID), "neutral"); !errors.Is(err, indexer.ErrSourceDisabled) {
		t.Fatalf("stale-capability torrentpotato search err = %v, want ErrSourceDisabled", err)
	}
	if sends != before {
		t.Fatalf("refused torrentpotato search sent: %d->%d", before, sends)
	}
}

// automaticSearchFixture builds one monitored missing movie and one tested
// indexer whose feed the test counts. It returns the installation, the owner
// cookie and the physical send counter.
func automaticSearchFixture(t *testing.T) (*installation, *http.Cookie, *atomic.Int64) {
	t.Helper()
	in, cookie := signedIn(t, "")
	if err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO library (id, name, default_monitored, default_naming_language, default_search_language, default_profile)
			VALUES (1, 'Movies', 1, 'en', 'en', 'HD-1080p')`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO title (id, metadata_id, kind, name) VALUES (1, 'tmdb:603', 'movie', 'The Matrix')`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			VALUES (9, 1, 'movie', 'movie', 'HD-1080p', 1, 'local', 1, 'en', 'en', 'missing', 0)`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO library_title (library_id, title_id) VALUES (1, 1)`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO movie_membership (library_id, title_id, added_at) VALUES (1, 1, 0)`); err != nil {
			return err
		}
		_, err := tx.ExecContext(t.Context(), `INSERT INTO movie_policy (title_id, profile, monitored, minimum_availability, revision, created_at)
			VALUES (1, 'HD-1080p', 1, 'released', 1, 0)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int64
	feed := `<rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel>
<item><title>Good.Movie.2024.1080p.WEB-DL</title><link>https://peer/1</link><guid>g-1</guid>
<newznab:attr name="size" value="1000"/><newznab:attr name="tmdbid" value="603"/></item>
<item><title>Bad Item</title></item>
</channel></rss>`
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = fmt.Fprint(w, feed)
	}))
	t.Cleanup(peer.Close)
	client := outbound.New(outbound.Config{
		Slot:    func(context.Context) (func(), error) { return func() {}, nil },
		Version: "test",
		Now:     func() time.Time { return time.Unix(1000, 0) },
		After: func(time.Duration) <-chan time.Time {
			ready := make(chan time.Time, 1)
			ready <- time.Unix(1000, 0)
			return ready
		},
	})
	source := indexer.New(in.db, client, secret.New(in.db, t.TempDir()), indexer.Config{Now: func() time.Time { return time.Unix(1000, 0) }})
	inInput := indexer.SaveInput{
		Key: "news", Name: "News", Kind: "newznab", BaseURL: peer.URL, APIPath: "/api",
		APIKey: "secret-key", APILimit: 10, APIWindowSeconds: 60, GrabLimit: 5, GrabWindowSeconds: 60,
	}
	saved, err := source.Save(t.Context(), inInput)
	if err != nil {
		t.Fatal(err)
	}
	if err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
		return storedb.New(tx).UpsertIndexerStatus(t.Context(), storedb.UpsertIndexerStatusParams{
			SourceID: int64(saved.ID), State: "ok", ConfigRevision: saved.ConfigRevision,
		})
	}); err != nil {
		t.Fatal(err)
	}
	inInput.ID, inInput.ExpectedRevision, inInput.APIKey, inInput.Enabled = saved.ID, saved.ConfigRevision, "", true
	if _, err := source.Save(t.Context(), inInput); err != nil {
		t.Fatal(err)
	}
	parser, err := parse.NewParser(parse.Options{Now: func() time.Time { return time.Unix(1000, 0) }})
	if err != nil {
		t.Fatal(err)
	}
	backend := *in.s.backend.Load()
	backend.Indexer = source
	backend.Decision = decision.NewEngine(parser, func() time.Time { return time.Unix(1000, 0) })
	in.s.Attach(backend)
	return in, cookie, &calls
}

func automaticSearchBody(t *testing.T, in *installation, cookie *http.Cookie, body string) *httptest.ResponseRecorder {
	t.Helper()
	return request(in.h, "POST", "/api/v1/movies/1/search", body, "Cookie", cookie.Name+"="+cookie.Value)
}

// TestAutomaticSearch proves the automatic leg end to end: acceptance runs
// the frozen query, the decision engine decides the retained releases, the
// result page joins the exact search, and an unmonitored slot refuses with
// no physical send.
func TestAutomaticSearch(t *testing.T) {
	in, cookie, calls := automaticSearchFixture(t)
	resp := automaticSearchBody(t, in, cookie, `{"slotId":9,"mode":"automatic","requestId":"0123456789abcdef0123456789abcdef"}`)
	if resp.Code != http.StatusAccepted {
		t.Fatalf("automatic search = %d %s, want 202", resp.Code, resp.Body.String())
	}
	var checkpoint struct {
		ID      int64  `json:"id"`
		State   string `json:"state"`
		Outcome string `json:"outcome"`
		Queries []struct {
			State       string `json:"state"`
			ResultCount int    `json:"resultCount"`
		} `json:"queries"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &checkpoint); err != nil {
		t.Fatal(err)
	}
	if checkpoint.State != "complete" || checkpoint.Outcome != "results" || len(checkpoint.Queries) != 1 || checkpoint.Queries[0].State != "complete" || checkpoint.Queries[0].ResultCount != 1 {
		t.Fatalf("checkpoint = %+v", checkpoint)
	}
	if calls.Load() != 1 {
		t.Fatalf("physical sends = %d, want 1", calls.Load())
	}
	var passes int
	if err := in.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM decision_pass WHERE title_id = 1`).Scan(&passes)
	}); err != nil {
		t.Fatal(err)
	}
	if passes != 1 {
		t.Fatalf("decision passes = %d, want the engine pass over the retained release", passes)
	}
	page := request(in.h, "GET", fmt.Sprintf("/api/v1/movies/1/searches/%d", checkpoint.ID), "", "Cookie", cookie.Name+"="+cookie.Value)
	if page.Code != http.StatusOK {
		t.Fatalf("search page = %d %s, want 200", page.Code, page.Body.String())
	}
	var resultPage struct {
		Total      int                     `json:"total"`
		Items      []struct{ Name string } `json:"items"`
		Checkpoint struct{ State string }  `json:"checkpoint"`
	}
	if err := json.Unmarshal(page.Body.Bytes(), &resultPage); err != nil {
		t.Fatal(err)
	}
	if resultPage.Total != 1 || len(resultPage.Items) != 1 || resultPage.Items[0].Name != "Good.Movie.2024.1080p.WEB-DL" || resultPage.Checkpoint.State != "complete" {
		t.Fatalf("result page = %+v", resultPage)
	}
	// Cross-title and unknown searches stay undisclosed 404s.
	if got := request(in.h, "GET", fmt.Sprintf("/api/v1/movies/2/searches/%d", checkpoint.ID), "", "Cookie", cookie.Name+"="+cookie.Value); got.Code != http.StatusNotFound {
		t.Fatalf("cross-title search page = %d, want 404", got.Code)
	}
	// Unmonitoring the slot refuses a fresh acceptance before any send.
	if err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE slot SET monitored = 0 WHERE id = 9`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if got := automaticSearchBody(t, in, cookie, `{"slotId":9,"mode":"automatic","requestId":"fedcba9876543210fedcba9876543210"}`); got.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unmonitored automatic search = %d %s, want 422", got.Code, got.Body.String())
	}
	if calls.Load() != 1 {
		t.Fatalf("physical sends after refusal = %d, want still 1", calls.Load())
	}
}

// TestSearchCampaignReplay proves the durable replay claim: the same
// requestId returns the original checkpoint with zero additional physical
// sends across a source restart, and a changed payload conflicts.
func TestSearchCampaignReplay(t *testing.T) {
	in, cookie, calls := automaticSearchFixture(t)
	body := `{"slotId":9,"mode":"automatic","requestId":"0123456789abcdef0123456789abcdef"}`
	first := automaticSearchBody(t, in, cookie, body)
	if first.Code != http.StatusAccepted {
		t.Fatalf("first search = %d %s, want 202", first.Code, first.Body.String())
	}
	if calls.Load() != 1 {
		t.Fatalf("physical sends = %d, want 1", calls.Load())
	}
	second := automaticSearchBody(t, in, cookie, body)
	if second.Code != http.StatusAccepted || second.Body.String() != first.Body.String() {
		t.Fatalf("replay = %d %s, want the original checkpoint", second.Code, second.Body.String())
	}
	if calls.Load() != 1 {
		t.Fatalf("physical sends after replay = %d, want zero refill", calls.Load())
	}
	// A restarted source owner over the same store replays the same receipt.
	client := outbound.New(outbound.Config{
		Slot:    func(context.Context) (func(), error) { return func() {}, nil },
		Version: "test",
		Now:     func() time.Time { return time.Unix(1000, 0) },
	})
	backend := *in.s.backend.Load()
	backend.Indexer = indexer.New(in.db, client, secret.New(in.db, t.TempDir()), indexer.Config{Now: func() time.Time { return time.Unix(1000, 0) }})
	in.s.Attach(backend)
	restarted := automaticSearchBody(t, in, cookie, body)
	if restarted.Code != http.StatusAccepted || restarted.Body.String() != first.Body.String() {
		t.Fatalf("restart replay = %d %s, want the original checkpoint", restarted.Code, restarted.Body.String())
	}
	if calls.Load() != 1 {
		t.Fatalf("physical sends after restart replay = %d, want zero refill", calls.Load())
	}
	changed := automaticSearchBody(t, in, cookie, `{"slotId":9,"mode":"automatic","expectedRevision":99,"requestId":"0123456789abcdef0123456789abcdef"}`)
	if changed.Code != http.StatusConflict {
		t.Fatalf("changed-payload replay = %d %s, want 409", changed.Code, changed.Body.String())
	}
	var changedProblem struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(changed.Body.Bytes(), &changedProblem); err != nil || changedProblem.Code != "request_conflict" {
		t.Fatalf("changed-payload code = %+v, %v, want request_conflict", changedProblem, err)
	}
	if calls.Load() != 1 {
		t.Fatalf("physical sends after conflict = %d, want still 1", calls.Load())
	}
}

// addAutomaticSource registers one more tested, enabled indexer on the
// fixture installation, served at url.
func addAutomaticSource(t *testing.T, in *installation, key, name, url string) indexer.Indexer {
	t.Helper()
	source := in.s.backend.Load().Indexer
	inInput := indexer.SaveInput{
		Key: key, Name: name, Kind: "newznab", BaseURL: url, APIPath: "/api",
		APIKey: "secret-key", APILimit: 10, APIWindowSeconds: 60, GrabLimit: 5, GrabWindowSeconds: 60,
	}
	saved, err := source.Save(t.Context(), inInput)
	if err != nil {
		t.Fatal(err)
	}
	if err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
		return storedb.New(tx).UpsertIndexerStatus(t.Context(), storedb.UpsertIndexerStatusParams{
			SourceID: int64(saved.ID), State: "ok", ConfigRevision: saved.ConfigRevision,
		})
	}); err != nil {
		t.Fatal(err)
	}
	inInput.ID, inInput.ExpectedRevision, inInput.APIKey, inInput.Enabled = saved.ID, saved.ConfigRevision, "", true
	enabled, err := source.Save(t.Context(), inInput)
	if err != nil {
		t.Fatal(err)
	}
	return enabled
}

func automaticExec(t *testing.T, in *installation, query string, args ...any) {
	t.Helper()
	if err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), query, args...)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

type automaticCheckpointBody struct {
	ID      int64  `json:"id"`
	State   string `json:"state"`
	Outcome string `json:"outcome"`
	Queries []struct {
		State       string `json:"state"`
		ResultCount int    `json:"resultCount"`
		Reason      string `json:"reason"`
	} `json:"queries"`
}

// TestAutomaticSearchCutoffAndRevision proves a cutoff-unmet slot runs the
// decision pass, a current title revision accepts, and a stale one conflicts
// with zero sends.
func TestAutomaticSearchCutoffAndRevision(t *testing.T) {
	in, cookie, calls := automaticSearchFixture(t)
	automaticExec(t, in, `UPDATE slot SET media_state = 'upgrade' WHERE id = 9`)
	automaticExec(t, in, `UPDATE title SET revision = 7 WHERE id = 1`)
	resp := automaticSearchBody(t, in, cookie, `{"slotId":9,"mode":"automatic","expectedRevision":7,"requestId":"0123456789abcdef0123456789abcdef"}`)
	if resp.Code != http.StatusAccepted {
		t.Fatalf("cutoff automatic search = %d %s, want 202", resp.Code, resp.Body.String())
	}
	var passes int
	if err := in.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM decision_pass WHERE title_id = 1`).Scan(&passes)
	}); err != nil {
		t.Fatal(err)
	}
	if passes != 1 {
		t.Fatalf("decision passes = %d, want 1 for the cutoff cell", passes)
	}
	if calls.Load() != 1 {
		t.Fatalf("physical sends = %d, want 1", calls.Load())
	}
	stale := automaticSearchBody(t, in, cookie, `{"slotId":9,"mode":"automatic","expectedRevision":6,"requestId":"fedcba9876543210fedcba9876543210"}`)
	if stale.Code != http.StatusConflict {
		t.Fatalf("stale revision search = %d %s, want 409", stale.Code, stale.Body.String())
	}
	var problem struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(stale.Body.Bytes(), &problem); err != nil || problem.Code != "revision_conflict" {
		t.Fatalf("stale revision problem = %+v, %v, want revision_conflict", problem, err)
	}
	if calls.Load() != 1 {
		t.Fatalf("physical sends after stale conflict = %d, want still 1", calls.Load())
	}
}

// TestAutomaticSearchResumeAfterInterrupt proves a replayed requestId after
// an interrupted run (one query still pending, slot since unmonitored)
// resumes only the unfinished query with zero sends to the finished peer and
// resolves the original receipt.
func TestAutomaticSearchResumeAfterInterrupt(t *testing.T) {
	in, cookie, calls := automaticSearchFixture(t)
	var calls2 atomic.Int64
	feed2 := `<rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel>
<item><title>Second.Movie.2024.1080p.WEB-DL</title><link>https://peer/2</link><guid>g-2</guid>
<newznab:attr name="size" value="1000"/><newznab:attr name="tmdbid" value="603"/></item>
</channel></rss>`
	peer2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls2.Add(1)
		_, _ = fmt.Fprint(w, feed2)
	}))
	t.Cleanup(peer2.Close)
	addAutomaticSource(t, in, "second", "Second", peer2.URL)
	body := `{"slotId":9,"mode":"automatic","requestId":"0123456789abcdef0123456789abcdef"}`
	first := automaticSearchBody(t, in, cookie, body)
	if first.Code != http.StatusAccepted {
		t.Fatalf("first search = %d %s, want 202", first.Code, first.Body.String())
	}
	if calls.Load() != 1 || calls2.Load() != 1 {
		t.Fatalf("sends = %d/%d, want 1/1", calls.Load(), calls2.Load())
	}
	var secondQuery int64
	if err := in.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT id FROM indexer_query ORDER BY id LIMIT 1 OFFSET 1`).Scan(&secondQuery)
	}); err != nil {
		t.Fatal(err)
	}
	automaticExec(t, in, `UPDATE indexer_query SET state = 'pending', result_count = 0, physical_used = 0 WHERE id = ?`, secondQuery)
	automaticExec(t, in, `DELETE FROM indexer_physical_attempt WHERE query_id = ?`, secondQuery)
	automaticExec(t, in, `UPDATE slot SET monitored = 0 WHERE id = 9`)
	resumed := automaticSearchBody(t, in, cookie, body)
	if resumed.Code != http.StatusAccepted {
		t.Fatalf("resume replay = %d %s, want 202 original receipt", resumed.Code, resumed.Body.String())
	}
	var checkpoint automaticCheckpointBody
	if err := json.Unmarshal(resumed.Body.Bytes(), &checkpoint); err != nil {
		t.Fatal(err)
	}
	if checkpoint.State != "complete" || checkpoint.Outcome != "results" || len(checkpoint.Queries) != 2 {
		t.Fatalf("resumed checkpoint = %+v, want complete/results over both queries", checkpoint)
	}
	if calls.Load() != 1 {
		t.Fatalf("finished peer sends after resume = %d, want unchanged 1", calls.Load())
	}
	if calls2.Load() != 2 {
		t.Fatalf("pending peer sends after resume = %d, want 2 (original + resumed)", calls2.Load())
	}
	var decided int
	if err := in.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM decision_candidate WHERE pass_id = (SELECT max(id) FROM decision_pass WHERE title_id = 1)`).Scan(&decided)
	}); err != nil {
		t.Fatal(err)
	}
	if decided != 2 {
		t.Fatalf("resumed decision candidates = %d, want 2 (both peers' releases)", decided)
	}
}

// TestAutomaticSearchDecisionFailure proves a missing decision engine is
// surfaced as decision_failed on the checkpoint, never a silent complete.
func TestAutomaticSearchDecisionFailure(t *testing.T) {
	in, cookie, calls := automaticSearchFixture(t)
	backend := *in.s.backend.Load()
	backend.Decision = nil
	in.s.Attach(backend)
	resp := automaticSearchBody(t, in, cookie, `{"slotId":9,"mode":"automatic","requestId":"0123456789abcdef0123456789abcdef"}`)
	if resp.Code != http.StatusAccepted {
		t.Fatalf("decision-failed search = %d %s, want 202", resp.Code, resp.Body.String())
	}
	var checkpoint automaticCheckpointBody
	if err := json.Unmarshal(resp.Body.Bytes(), &checkpoint); err != nil {
		t.Fatal(err)
	}
	if checkpoint.State != "decision_failed" || checkpoint.Outcome != "decision_failed" {
		t.Fatalf("checkpoint = %+v, want decision_failed state and outcome, never complete", checkpoint)
	}
	if len(checkpoint.Queries) != 1 || checkpoint.Queries[0].State != "decision_failed" || checkpoint.Queries[0].Reason != "decision_failed" {
		t.Fatalf("queries = %+v, want decision_failed with reason present", checkpoint.Queries)
	}
	// GET live recompute and same-requestId replay must both keep reading
	// decision_failed (persisted reason), never a silent complete.
	page := request(in.h, "GET", fmt.Sprintf("/api/v1/movies/1/searches/%d", checkpoint.ID), "", "Cookie", cookie.Name+"="+cookie.Value)
	if page.Code != http.StatusOK {
		t.Fatalf("decision-failed page = %d %s, want 200", page.Code, page.Body.String())
	}
	var resultPage struct {
		Checkpoint automaticCheckpointBody `json:"checkpoint"`
	}
	if err := json.Unmarshal(page.Body.Bytes(), &resultPage); err != nil {
		t.Fatal(err)
	}
	if resultPage.Checkpoint.State != "decision_failed" || resultPage.Checkpoint.Outcome != "decision_failed" {
		t.Fatalf("GET checkpoint = %+v, want decision_failed, never complete", resultPage.Checkpoint)
	}
	replay := automaticSearchBody(t, in, cookie, `{"slotId":9,"mode":"automatic","requestId":"0123456789abcdef0123456789abcdef"}`)
	if replay.Code != http.StatusAccepted {
		t.Fatalf("decision-failed replay = %d %s, want 202", replay.Code, replay.Body.String())
	}
	var replayed automaticCheckpointBody
	if err := json.Unmarshal(replay.Body.Bytes(), &replayed); err != nil {
		t.Fatal(err)
	}
	if replayed.State != "decision_failed" || replayed.Outcome != "decision_failed" {
		t.Fatalf("replay checkpoint = %+v, want decision_failed, never complete", replayed)
	}
	if calls.Load() != 1 {
		t.Fatalf("physical sends after GET+replay = %d, want zero refill beyond the first", calls.Load())
	}
}

// TestAutomaticSearchReceiptFailureSurfaces proves a failed final receipt
// write surfaces as an error instead of a swallowed checkpoint.
func TestAutomaticSearchReceiptFailureSurfaces(t *testing.T) {
	in, cookie, calls := automaticSearchFixture(t)
	peer2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		automaticExec(t, in, `DELETE FROM library_movie_action WHERE operation_kind = 'movie_search'`)
		_, _ = fmt.Fprint(w, `<rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel></channel></rss>`)
	}))
	t.Cleanup(peer2.Close)
	addAutomaticSource(t, in, "second", "Second", peer2.URL)
	resp := automaticSearchBody(t, in, cookie, `{"slotId":9,"mode":"automatic","requestId":"0123456789abcdef0123456789abcdef"}`)
	if resp.Code == http.StatusAccepted {
		t.Fatalf("receipt-failed search = %d %s, want a surfaced error, not a checkpoint", resp.Code, resp.Body.String())
	}
	if calls.Load() != 1 {
		t.Fatalf("first peer sends = %d, want 1", calls.Load())
	}
}

// TestAutomaticSearchExhaustedBudget proves a persistently failing peer ends
// exhausted within the physical budget, never no_result.
func TestAutomaticSearchExhaustedBudget(t *testing.T) {
	in, cookie, _ := automaticSearchFixture(t)
	var badCalls atomic.Int64
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		badCalls.Add(1)
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	t.Cleanup(bad.Close)
	automaticExec(t, in, `UPDATE indexer_config SET base_url = ? WHERE key = 'news'`, bad.URL)
	resp := automaticSearchBody(t, in, cookie, `{"slotId":9,"mode":"automatic","requestId":"0123456789abcdef0123456789abcdef"}`)
	if resp.Code != http.StatusAccepted {
		t.Fatalf("exhausted search = %d %s, want 202", resp.Code, resp.Body.String())
	}
	var checkpoint automaticCheckpointBody
	if err := json.Unmarshal(resp.Body.Bytes(), &checkpoint); err != nil {
		t.Fatal(err)
	}
	if checkpoint.State != "exhausted" || checkpoint.Outcome == "no_result" {
		t.Fatalf("checkpoint = %+v, want exhausted and never no_result", checkpoint)
	}
	if badCalls.Load() != 3 {
		t.Fatalf("physical sends = %d, want exactly the 3-per-query budget", badCalls.Load())
	}
}

// TestAutomaticSearchMultiSourceGetJoin proves the GET page for the first
// search id joins every source's retained items with the full checkpoint.
func TestAutomaticSearchMultiSourceGetJoin(t *testing.T) {
	in, cookie, _ := automaticSearchFixture(t)
	feed2 := `<rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel>
<item><title>Second.Movie.2024.1080p.WEB-DL</title><link>https://peer/2</link><guid>g-2</guid>
<newznab:attr name="size" value="1000"/><newznab:attr name="tmdbid" value="603"/></item>
</channel></rss>`
	peer2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, feed2)
	}))
	t.Cleanup(peer2.Close)
	addAutomaticSource(t, in, "second", "Second", peer2.URL)
	resp := automaticSearchBody(t, in, cookie, `{"slotId":9,"mode":"automatic","requestId":"0123456789abcdef0123456789abcdef"}`)
	if resp.Code != http.StatusAccepted {
		t.Fatalf("multi-source search = %d %s, want 202", resp.Code, resp.Body.String())
	}
	var checkpoint automaticCheckpointBody
	if err := json.Unmarshal(resp.Body.Bytes(), &checkpoint); err != nil {
		t.Fatal(err)
	}
	if len(checkpoint.Queries) != 2 {
		t.Fatalf("checkpoint queries = %+v, want both sources", checkpoint.Queries)
	}
	page := request(in.h, "GET", fmt.Sprintf("/api/v1/movies/1/searches/%d", checkpoint.ID), "", "Cookie", cookie.Name+"="+cookie.Value)
	if page.Code != http.StatusOK {
		t.Fatalf("joined page = %d %s, want 200", page.Code, page.Body.String())
	}
	var joined struct {
		Total int `json:"total"`
		Items []struct {
			Name string `json:"name"`
		} `json:"items"`
		Checkpoint automaticCheckpointBody `json:"checkpoint"`
	}
	if err := json.Unmarshal(page.Body.Bytes(), &joined); err != nil {
		t.Fatal(err)
	}
	if joined.Total != 2 || len(joined.Items) != 2 {
		t.Fatalf("joined page = %+v, want both sources' items", joined)
	}
	names := map[string]bool{}
	for _, item := range joined.Items {
		names[item.Name] = true
	}
	if !names["Good.Movie.2024.1080p.WEB-DL"] || !names["Second.Movie.2024.1080p.WEB-DL"] {
		t.Fatalf("joined items = %v, want both peers' releases", names)
	}
	if len(joined.Checkpoint.Queries) != 2 {
		t.Fatalf("joined checkpoint queries = %+v, want both sources", joined.Checkpoint.Queries)
	}
}

// TestAutomaticSearchPendingSourceVanished proves an already-accepted
// campaign whose second source is disabled mid-run returns its live
// aggregate checkpoint with zero sends to the vanished source instead of
// 422 source_unhealthy, and the same-requestId replay does the same.
func TestAutomaticSearchPendingSourceVanished(t *testing.T) {
	in, cookie, calls := automaticSearchFixture(t)
	var calls2 atomic.Int64
	peer2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls2.Add(1)
		_, _ = fmt.Fprint(w, `<rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel></channel></rss>`)
	}))
	t.Cleanup(peer2.Close)
	addAutomaticSource(t, in, "second", "Second", peer2.URL)
	body := `{"slotId":9,"mode":"automatic","requestId":"0123456789abcdef0123456789abcdef"}`
	first := automaticSearchBody(t, in, cookie, body)
	if first.Code != http.StatusAccepted {
		t.Fatalf("accepted search = %d %s, want 202", first.Code, first.Body.String())
	}
	// Reset the second query to pending and vanish its source, then replay.
	var secondQuery int64
	if err := in.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT id FROM indexer_query ORDER BY id LIMIT 1 OFFSET 1`).Scan(&secondQuery)
	}); err != nil {
		t.Fatal(err)
	}
	automaticExec(t, in, `UPDATE indexer_query SET state = 'pending', result_count = 0, physical_used = 0 WHERE id = ?`, secondQuery)
	automaticExec(t, in, `DELETE FROM indexer_physical_attempt WHERE query_id = ?`, secondQuery)
	automaticExec(t, in, `UPDATE indexer_config SET enabled = 0 WHERE key = 'second'`)
	before1, before2 := calls.Load(), calls2.Load()
	replay := automaticSearchBody(t, in, cookie, body)
	if replay.Code != http.StatusAccepted {
		t.Fatalf("pending replay after source vanished = %d %s, want 202 live aggregate, not 422", replay.Code, replay.Body.String())
	}
	var checkpoint automaticCheckpointBody
	if err := json.Unmarshal(replay.Body.Bytes(), &checkpoint); err != nil {
		t.Fatal(err)
	}
	if len(checkpoint.Queries) != 2 {
		t.Fatalf("replay checkpoint queries = %+v, want both queries in the live aggregate", checkpoint.Queries)
	}
	if calls.Load() != before1 || calls2.Load() != before2 {
		t.Fatalf("sends after vanished-source replay = %d/%d, want unchanged %d/%d", calls.Load(), calls2.Load(), before1, before2)
	}
}

// TestAutomaticSearchDecisionFailedBeatsPendingVanished proves a campaign
// with one decision_failed peer and one pending peer whose source vanished
// reads decision_failed on GET and on replay, with zero refill sends.
func TestAutomaticSearchDecisionFailedBeatsPendingVanished(t *testing.T) {
	in, cookie, calls := automaticSearchFixture(t)
	backend := *in.s.backend.Load()
	backend.Decision = nil
	in.s.Attach(backend)
	var calls2 atomic.Int64
	peer2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls2.Add(1)
		_, _ = fmt.Fprint(w, `<rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel></channel></rss>`)
	}))
	t.Cleanup(peer2.Close)
	addAutomaticSource(t, in, "second", "Second", peer2.URL)
	body := `{"slotId":9,"mode":"automatic","requestId":"0123456789abcdef0123456789abcdef"}`
	first := automaticSearchBody(t, in, cookie, body)
	if first.Code != http.StatusAccepted {
		t.Fatalf("accepted search = %d %s, want 202 decision_failed", first.Code, first.Body.String())
	}
	var firstID int64
	var firstCheckpoint automaticCheckpointBody
	if err := json.Unmarshal(first.Body.Bytes(), &firstCheckpoint); err != nil {
		t.Fatal(err)
	}
	firstID = firstCheckpoint.ID
	var secondQuery int64
	if err := in.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT id FROM indexer_query ORDER BY id LIMIT 1 OFFSET 1`).Scan(&secondQuery)
	}); err != nil {
		t.Fatal(err)
	}
	automaticExec(t, in, `UPDATE indexer_query SET state = 'pending', result_count = 0, physical_used = 0, reason = '' WHERE id = ?`, secondQuery)
	automaticExec(t, in, `DELETE FROM indexer_physical_attempt WHERE query_id = ?`, secondQuery)
	automaticExec(t, in, `UPDATE indexer_config SET enabled = 0 WHERE key = 'second'`)
	before1, before2 := calls.Load(), calls2.Load()
	page := request(in.h, "GET", fmt.Sprintf("/api/v1/movies/1/searches/%d", firstID), "", "Cookie", cookie.Name+"="+cookie.Value)
	if page.Code != http.StatusOK {
		t.Fatalf("decision-failed mixed page = %d %s, want 200", page.Code, page.Body.String())
	}
	var resultPage struct {
		Checkpoint automaticCheckpointBody `json:"checkpoint"`
	}
	if err := json.Unmarshal(page.Body.Bytes(), &resultPage); err != nil {
		t.Fatal(err)
	}
	if resultPage.Checkpoint.State != "decision_failed" || resultPage.Checkpoint.Outcome != "decision_failed" {
		t.Fatalf("GET checkpoint = %+v, want decision_failed despite pending peer", resultPage.Checkpoint)
	}
	replay := automaticSearchBody(t, in, cookie, body)
	if replay.Code != http.StatusAccepted {
		t.Fatalf("decision-failed mixed replay = %d %s, want 202", replay.Code, replay.Body.String())
	}
	var replayed automaticCheckpointBody
	if err := json.Unmarshal(replay.Body.Bytes(), &replayed); err != nil {
		t.Fatal(err)
	}
	if replayed.State != "decision_failed" || replayed.Outcome != "decision_failed" {
		t.Fatalf("replay checkpoint = %+v, want decision_failed, never running/pending", replayed)
	}
	if calls.Load() != before1 || calls2.Load() != before2 {
		t.Fatalf("sends after GET+replay = %d/%d, want unchanged %d/%d (zero refill)", calls.Load(), calls2.Load(), before1, before2)
	}
}

// TestAutomaticSearchPendingSourceConfigRevisionLost is the
// config-revision-loss variant: bumping config_revision (not disabling)
// between acceptance and replay returns the live aggregate, no 422, zero sends.
func TestAutomaticSearchPendingSourceConfigRevisionLost(t *testing.T) {
	in, cookie, calls := automaticSearchFixture(t)
	var calls2 atomic.Int64
	peer2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls2.Add(1)
		_, _ = fmt.Fprint(w, `<rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel></channel></rss>`)
	}))
	t.Cleanup(peer2.Close)
	addAutomaticSource(t, in, "second", "Second", peer2.URL)
	body := `{"slotId":9,"mode":"automatic","requestId":"0123456789abcdef0123456789abcdef"}`
	first := automaticSearchBody(t, in, cookie, body)
	if first.Code != http.StatusAccepted {
		t.Fatalf("accepted search = %d %s, want 202", first.Code, first.Body.String())
	}
	var secondQuery int64
	if err := in.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT id FROM indexer_query ORDER BY id LIMIT 1 OFFSET 1`).Scan(&secondQuery)
	}); err != nil {
		t.Fatal(err)
	}
	automaticExec(t, in, `UPDATE indexer_query SET state = 'pending', result_count = 0, physical_used = 0 WHERE id = ?`, secondQuery)
	automaticExec(t, in, `DELETE FROM indexer_physical_attempt WHERE query_id = ?`, secondQuery)
	automaticExec(t, in, `UPDATE indexer_config SET config_revision = config_revision + 1 WHERE key = 'second'`)
	before1, before2 := calls.Load(), calls2.Load()
	replay := automaticSearchBody(t, in, cookie, body)
	if replay.Code != http.StatusAccepted {
		t.Fatalf("config-revision-loss replay = %d %s, want 202 live aggregate, not 422", replay.Code, replay.Body.String())
	}
	var checkpoint automaticCheckpointBody
	if err := json.Unmarshal(replay.Body.Bytes(), &checkpoint); err != nil {
		t.Fatal(err)
	}
	if len(checkpoint.Queries) != 2 {
		t.Fatalf("replay checkpoint queries = %+v, want both queries in the live aggregate", checkpoint.Queries)
	}
	if calls.Load() != before1 || calls2.Load() != before2 {
		t.Fatalf("sends after config-revision-loss replay = %d/%d, want unchanged %d/%d", calls.Load(), calls2.Load(), before1, before2)
	}
}

// TestSearchCampaignReplayAfterSourceDisabled proves the probe path: a
// completed campaign replays its original checkpoint under the same
// requestId even after its source is disabled, with zero new sends.
func TestSearchCampaignReplayAfterSourceDisabled(t *testing.T) {
	in, cookie, calls := automaticSearchFixture(t)
	body := `{"slotId":9,"mode":"automatic","requestId":"0123456789abcdef0123456789abcdef"}`
	first := automaticSearchBody(t, in, cookie, body)
	if first.Code != http.StatusAccepted {
		t.Fatalf("first search = %d %s, want 202", first.Code, first.Body.String())
	}
	if calls.Load() != 1 {
		t.Fatalf("physical sends = %d, want 1", calls.Load())
	}
	automaticExec(t, in, `UPDATE indexer_config SET enabled = 0 WHERE key = 'news'`)
	replay := automaticSearchBody(t, in, cookie, body)
	if replay.Code != http.StatusAccepted {
		t.Fatalf("replay after disable = %d %s, want 202 original checkpoint", replay.Code, replay.Body.String())
	}
	if replay.Body.String() != first.Body.String() {
		t.Fatalf("replay = %s, want the original checkpoint %s", replay.Body.String(), first.Body.String())
	}
	if calls.Load() != 1 {
		t.Fatalf("physical sends after replay = %d, want zero refill", calls.Load())
	}
}
