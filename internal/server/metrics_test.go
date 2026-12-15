package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/jobs"
)

// opsObservabilityCohorts is the shared TestOpsObservability cohort seam:
// a later observability slice registers its cohort here (from its own test
// file's init) instead of declaring a second TestOpsObservability.
var opsObservabilityCohorts []struct {
	name string
	fn   func(t *testing.T)
}

func TestOpsObservability(t *testing.T) {
	t.Run("metrics_bounds", testOpsMetricsBounds)
	for _, cohort := range opsObservabilityCohorts {
		cohort := cohort
		t.Run(cohort.name, cohort.fn)
	}
}

func scrapeLine(t *testing.T, body, prefix string) string {
	t.Helper()
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, prefix) {
			return line
		}
	}
	t.Fatalf("no scrape line %q in:\n%s", prefix, body)
	return ""
}

func attachMetrics(t *testing.T, in *installation) *metricRegistry {
	t.Helper()
	reg := newMetricRegistry()
	reg.backupClass = backupClassLookup(in.db)
	b := *in.s.backend.Load()
	b.Metrics = reg
	in.s.Attach(b)
	return reg
}

func testOpsMetricsBounds(t *testing.T) {
	if got := expandedSeriesCeiling(); got != 727 {
		t.Fatalf("expanded ceiling = %d, want the C09 computed 727", got)
	}
	if expandedSeriesCeiling() > 1024 {
		t.Fatal("expanded ceiling exceeds the 1024-series cap")
	}

	fresh := newMetricRegistry()
	body, err := fresh.render(context.Background(), scrapeProviders{}, metricsMaxSeries, metricsMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "boxset_") {
		t.Fatalf("a fresh registry emitted series before any producer fired:\n%s", body)
	}
	fresh.resync("overflow")
	if _, err := fresh.render(context.Background(), scrapeProviders{}, metricsMaxSeries, 8); !errors.Is(err, errMetricsOverflow) {
		t.Fatalf("tiny render limit err = %v, want overflow refusal before success", err)
	}

	// Unknown label values never mint series: a hostile kind or state, and an
	// undeclared resync reason, are dropped rather than widening cardinality.
	fresh.jobTransition(jobs.Event{Kind: "sentinel-title-x", State: "queued"})
	fresh.jobTransition(jobs.Event{Kind: "backup.create", State: "sentinel-state"})
	fresh.resync("bogus")
	body, _ = fresh.render(context.Background(), scrapeProviders{}, metricsMaxSeries, metricsMaxBytes)
	if strings.Contains(string(body), "sentinel") {
		t.Fatalf("private/hostile label value reached the scrape:\n%s", body)
	}
	if strings.Contains(string(body), "bogus") {
		t.Fatalf("undeclared resync reason reached the scrape:\n%s", body)
	}

	in, cookie := signedIn(t, "")
	reg := attachMetrics(t, in)
	cookieHeader := cookie.Name + "=" + cookie.Value

	// Auth precedes conditional handling and body: no credential is 401 even
	// with a matching-looking If-None-Match.
	if w := request(in.h, "GET", "/metrics", "", "If-None-Match", `"anything"`); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated scrape = %d, want 401", w.Code)
	}
	// A Member cookie holds status:read but is not a private reader.
	if _, err := auth.CreateUser(t.Context(), in.db, auth.NewHasher(), "member1", password, auth.RoleMember); err != nil {
		t.Fatal(err)
	}
	w := request(in.h, "POST", "/api/v1/session", credentials("member1"))
	if w.Code != http.StatusCreated {
		t.Fatalf("member login = %d", w.Code)
	}
	memberCookie := w.Result().Cookies()[0]
	if w := request(in.h, "GET", "/metrics", "", "Cookie", memberCookie.Name+"="+memberCookie.Value); w.Code != http.StatusForbidden {
		t.Fatalf("member scrape = %d, want 403", w.Code)
	}
	// An ordinary write-scope key of the Admin never qualifies as a private read.
	_, writeKey := keyFor(t, in, "write")
	if w := request(in.h, "GET", "/metrics", "", "X-Api-Key", writeKey); w.Code != http.StatusForbidden {
		t.Fatalf("write-key scrape = %d, want 403", w.Code)
	}

	// One real classified request, then an Admin read-key scrape reads it back.
	if w := request(in.h, "GET", "/api/v1/system/status", "", "Cookie", cookieHeader); w.Code != http.StatusOK {
		t.Fatalf("status control = %d", w.Code)
	}
	_, readKey := keyFor(t, in, "read")
	w = request(in.h, "GET", "/metrics", "", "X-Api-Key", readKey)
	if w.Code != http.StatusOK {
		t.Fatalf("admin read-key scrape = %d %s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Fatalf("scrape content type = %q, want Prometheus text", ct)
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("scrape cache control = %q, want no-store", w.Header().Get("Cache-Control"))
	}
	scrape := w.Body.String()
	if line := scrapeLine(t, scrape, `boxset_http_requests_total{method="GET",operation="status",status_class="2xx"}`); !strings.HasSuffix(line, " 1") {
		t.Fatalf("status request count line = %q, want one classified completion", line)
	}
	if !strings.Contains(scrape, `boxset_http_request_duration_seconds_count{method="GET",operation="status"}`) {
		t.Fatal("status duration summary absent after a real request")
	}
	for _, leak := range []string{"owner", cookie.Value, readKey, writeKey} {
		if strings.Contains(scrape, leak) {
			t.Fatalf("scrape leaked %q", leak)
		}
	}

	// HEAD and POST never return a scrape.
	if w := request(in.h, "HEAD", "/metrics", "", "Cookie", cookieHeader); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("HEAD scrape = %d, want 405", w.Code)
	}
	if w := request(in.h, "POST", "/metrics", "", "Cookie", cookieHeader); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST scrape = %d, want 405", w.Code)
	}

	// Conditional: a snapshot taken with no intervening recording answers 304
	// to its own ETag, and an unmatched tag answers the full body. Auth still
	// precedes the conditional answer.
	reg.inflightInc("interactive")
	reg.inflightInc("interactive")
	snapshot, err := reg.render(t.Context(), scrapeProviders{jobs: func(ctx context.Context) (map[jobGaugeKey]int64, error) {
		return storeJobCounts(ctx, in.db)
	}}, metricsMaxSeries, metricsMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	etag := metricsETag(snapshot)
	reg.inflightDec("interactive")
	if w := request(in.h, "GET", "/metrics", "", "Cookie", cookieHeader, "If-None-Match", etag); w.Code != http.StatusNotModified || w.Body.Len() != 0 {
		t.Fatalf("conditional scrape = %d body=%q, want empty 304", w.Code, w.Body.String())
	}
	reg.inflightDec("interactive")
	reg.inflightDec("interactive")
	if w := request(in.h, "GET", "/metrics", "", "If-None-Match", etag); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated conditional scrape = %d, want 401 before 304", w.Code)
	}

	// Real job transitions through the runtime's post-commit publish seam fill
	// the transition and backup-result series; kinds map onto the finite
	// registry (backup/purge/prune/domain/other) and recovery work rides the
	// domain kind.
	driveJobTransitions(t, in, reg)
	scrape = request(in.h, "GET", "/metrics", "", "Cookie", cookieHeader).Body.String()
	for _, want := range []string{
		`boxset_job_transitions_total{kind="backup",state="queued"}`,
		`boxset_job_transitions_total{kind="backup",state="succeeded"}`,
		`boxset_job_transitions_total{kind="purge",state="succeeded"}`,
		`boxset_job_transitions_total{kind="prune",state="succeeded"}`,
		`boxset_job_transitions_total{kind="domain",state="succeeded"}`,
		`boxset_backup_results_total{class="manual",result="success"}`,
		`boxset_backup_results_total{class="scheduled",result="success"}`,
	} {
		scrapeLine(t, scrape, want)
	}
	if strings.Contains(scrape, "sentinel") {
		t.Fatalf("scrape leaked a hostile label:\n%s", scrape)
	}

	// The resync seam counts only the hub's overflow word.
	reg.resync("overflow")
	scrape = request(in.h, "GET", "/metrics", "", "Cookie", cookieHeader).Body.String()
	scrapeLine(t, scrape, `boxset_log_resync_total{reason="overflow"}`)

	// The scrape-time gauge providers read the real store aggregate; a
	// provider error refuses the whole render rather than a partial success.
	counts, err := storeJobCounts(t.Context(), in.db)
	if err != nil {
		t.Fatal(err)
	}
	if counts[jobGaugeKey{class: "background", state: "succeeded"}] < 1 {
		t.Fatalf("store job counts = %v, want the succeeded rows the runtime committed", counts)
	}
	if _, err := reg.render(t.Context(), scrapeProviders{jobs: func(context.Context) (map[jobGaugeKey]int64, error) {
		return nil, errors.New("store down")
	}}, metricsMaxSeries, metricsMaxBytes); err == nil {
		t.Fatal("provider error rendered a partial scrape, want refusal before success")
	}
	rendered, err := reg.render(t.Context(), scrapeProviders{journal: func() (int64, bool) { return 1, true }}, metricsMaxSeries, metricsMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	scrapeLine(t, string(rendered), "boxset_restore_journal_present 1")

	// Expired credential: a fresh login expired before its first use is
	// refused before any conditional or body answer (a session validated
	// earlier in this test is served from the session cache, as anywhere).
	w = request(in.h, "POST", "/api/v1/session", credentials("owner"))
	if w.Code != http.StatusCreated {
		t.Fatalf("fresh login = %d", w.Code)
	}
	freshCookie := w.Result().Cookies()[0]
	if err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE session SET expires_at=0")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if w := request(in.h, "GET", "/metrics", "", "Cookie", freshCookie.Name+"="+freshCookie.Value, "If-None-Match", etag); w.Code != http.StatusUnauthorized {
		t.Fatalf("expired-session scrape = %d, want 401", w.Code)
	}
}

func driveJobTransitions(t *testing.T, in *installation, reg *metricRegistry) {
	t.Helper()
	done := func(kind string) jobs.Handler {
		return jobs.Handler{
			Kind: kind, Class: jobs.ClassRequired, Lane: jobs.LaneBackground,
			RunNow: true, MaxAttempts: 1, Deadline: 30 * time.Second,
			Run: func(context.Context, *jobs.Attempt) jobs.Outcome {
				params := map[string]string{"backup": "tok"}
				return jobs.Outcome{Result: jobs.Succeeded, Reason: "done", Params: params}
			},
		}
	}
	rt, err := jobs.New(in.db, jobs.Config{
		Boot: "metrics-test", BackgroundSlots: 1, Publish: reg.jobTransition,
		Log: func(string, ...any) {},
	}, []jobs.Handler{
		done("backup.create"), done("alias.purge"), done("jobs.prune"),
		done("indexer.rss"), done("recovery.scope"), done("test.other"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rt.Stop(t.Context()) }()

	job, err := rt.Accept(t.Context(), jobs.Caller{UserID: 1}, "backup.create")
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, rt, job.ID, "succeeded")
	// A scheduled backup.create: the durable row carries the schedule marker
	// the class lookup reads back at publish time.
	if err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `INSERT INTO job(kind,class,lane,dedupe_key,concurrency_key,params,state,max_attempts,due_at,created_at,updated_at,revision)
			VALUES('backup.create','required','background','metrics-scheduled-1','metrics-scheduled-1','{"schedule":"backup.create"}','queued',1,0,1,1,1)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"alias.purge", "jobs.prune", "indexer.rss", "recovery.scope", "test.other"} {
		j, err := rt.Accept(t.Context(), jobs.Caller{UserID: 1}, kind)
		if err != nil {
			t.Fatal(err)
		}
		waitState(t, rt, j.ID, "succeeded")
	}
	waitFor(t, func() bool {
		page, err := rt.List(t.Context(), jobs.Query{Limit: 20})
		if err != nil {
			return false
		}
		scheduled := 0
		for _, j := range page.Items {
			if j.Kind == "backup.create" && j.State == "succeeded" {
				scheduled++
			}
		}
		return scheduled >= 2
	})
}

func waitState(t *testing.T, rt *jobs.Runtime, id int64, state string) {
	t.Helper()
	waitFor(t, func() bool {
		page, err := rt.List(t.Context(), jobs.Query{Limit: 20})
		if err != nil {
			return false
		}
		for _, j := range page.Items {
			if j.ID == id {
				if j.State == "failed" {
					t.Fatalf("job %d failed instead of %s", id, state)
				}
				return j.State == state
			}
		}
		return false
	})
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for the runtime transition")
}

// The inflight and log-stream gauges are the middleware's own acquire/release
// around a blocked stream request: present while it runs, zero after it ends,
// and absent (no-data) before the first request.
func TestOpsMetricsMiddlewareInflight(t *testing.T) {
	reg := newMetricRegistry()
	s := &Server{}
	s.backend.Store(&Backend{Metrics: reg})
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	h := s.metricsMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
		w.WriteHeader(http.StatusOK)
	}))
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/events", nil))
	}()
	waitFor(t, func() bool {
		body, err := reg.render(context.Background(), scrapeProviders{}, metricsMaxSeries, metricsMaxBytes)
		return err == nil && strings.Contains(string(body), `boxset_http_inflight{class="interactive"} 1`) &&
			strings.Contains(string(body), "boxset_log_streams 1")
	})
	unblock()
	wg.Wait()
	body, err := reg.render(context.Background(), scrapeProviders{}, metricsMaxSeries, metricsMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	scrapeLine(t, string(body), `boxset_http_inflight{class="interactive"}`)
	if !strings.Contains(string(body), "boxset_log_streams 0") {
		t.Fatalf("log streams after release:\n%s", body)
	}
}
