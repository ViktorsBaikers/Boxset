package server

// The protected operational metrics surface (C09): a finite declared
// registry fed only by real emitters — classified request completion, the
// jobs runtime's post-commit publish, the hub's resync hook, and
// scrape-time store/journal projections. A signal with no producer yet is
// absent from the scrape (no-data), never a healthy zero: series appear
// only after the first real event, and the dashboard reads absence as a
// gap. The complete expanded registry is 727 series, inside the
// 1024-series and 1 MiB response caps; a render that would pass either cap
// (or whose store provider fails) refuses whole before any byte is
// written, never a partial scrape. Scrape starts no work and no GC.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/install"
	"github.com/ViktorsBaikers/Boxset/internal/jobs"
	"github.com/ViktorsBaikers/Boxset/internal/store"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

const (
	metricsMaxSeries = 1024
	metricsMaxBytes  = 1 << 20
)

// The finite C09 label registries. A label value outside its domain drops
// the sample instead of minting a series, so cardinality is bounded by
// construction and no title, path, user or request value can ever become a
// label.
var (
	metricsOperations     = []string{"health", "session", "users", "status", "events", "jobs", "backup", "recovery", "updates", "logs", "diagnostics", "tasks", "metrics", "profile", "other"}
	metricsMethods        = []string{"GET", "HEAD", "POST", "PATCH", "DELETE", "other"}
	metricsStatusClasses  = []string{"1xx", "2xx", "3xx", "4xx", "5xx"}
	metricsClasses        = []string{"interactive", "background", "other"}
	metricsKinds          = []string{"backup", "purge", "prune", "domain", "other"}
	metricsJobStates      = []string{"queued", "running", "reconciling", "succeeded", "failed", "review", "expired"}
	metricsOwners         = []string{"import", "cleanup", "delivery", "acquisition", "bin"}
	metricsRecoveryStates = []string{"reconciling", "review", "safe", "unknown"}
	metricsBackupClasses  = []string{"manual", "scheduled", "pre_migration"}
	metricsResults        = []string{"success", "failure", "unknown", "refused"}
	metricsResyncReasons  = []string{"overflow", "cursor_stale", "boot_changed", "identity_changed"}
)

// metricSpec is one declared C09 family: its name and the finite domains
// its labels draw from. A summary counts twice per label set (sum and
// count) toward the expanded ceiling.
type metricSpec struct {
	name    string
	help    string
	typ     string
	labels  [][]string
	summary bool
}

var metricsSpecs = []metricSpec{
	{name: "boxset_http_requests_total", help: "Classified HTTP request completions, refusals included.", typ: "counter", labels: [][]string{metricsOperations, metricsMethods, metricsStatusClasses}},
	{name: "boxset_http_request_duration_seconds", help: "Classified HTTP request durations in seconds.", typ: "summary", summary: true, labels: [][]string{metricsOperations, metricsMethods}},
	{name: "boxset_http_inflight", help: "HTTP requests currently in flight.", typ: "gauge", labels: [][]string{metricsClasses}},
	{name: "boxset_job_transitions_total", help: "Committed job transitions by kind class and state.", typ: "counter", labels: [][]string{metricsKinds, metricsJobStates}},
	{name: "boxset_jobs", help: "Stored job rows by lane class and state.", typ: "gauge", labels: [][]string{metricsClasses, metricsJobStates}},
	{name: "boxset_recovery_scopes", help: "Recovery scopes by owner and state.", typ: "gauge", labels: [][]string{metricsOwners, metricsRecoveryStates}},
	{name: "boxset_backup_results_total", help: "Final backup results by class and result.", typ: "counter", labels: [][]string{metricsBackupClasses, metricsResults}},
	{name: "boxset_log_streams", help: "Event streams currently held by the shared hub.", typ: "gauge"},
	{name: "boxset_log_resync_total", help: "Stream resyncs by reason.", typ: "counter", labels: [][]string{metricsResyncReasons}},
	{name: "boxset_restore_journal_present", help: "Whether a restore journal is present in the data directory.", typ: "gauge"},
}

// expandedSeriesCeiling computes the complete expanded series count from
// the declared registries: the sum over families of the product of their
// label domains (a summary counts sum and count). It is 727 for the C09
// registry above.
func expandedSeriesCeiling() int {
	total := 0
	for _, spec := range metricsSpecs {
		n := 1
		for _, domain := range spec.labels {
			n *= len(domain)
		}
		if spec.summary {
			n *= 2
		}
		total += n
	}
	return total
}

// DeclaredMetricNames lists the C09 family names in declaration order, for
// the dashboard consumer to join against its queries.
func DeclaredMetricNames() []string {
	names := make([]string, len(metricsSpecs))
	for i, spec := range metricsSpecs {
		names[i] = spec.name
	}
	return names
}

func inDomain(domain []string, v string) bool { return slices.Contains(domain, v) }

type httpSeriesKey struct{ operation, method, statusClass string }
type durationKey struct{ operation, method string }
type jobSeriesKey struct{ kind, state string }
type backupSeriesKey struct{ class, result string }

type jobGaugeKey struct{ class, state string }

// scrapeProviders are the scrape-time projections. A nil provider means the
// producer is not bound in this composition: its series are absent
// (no-data), never zero.
type scrapeProviders struct {
	jobs    func(context.Context) (map[jobGaugeKey]int64, error)
	journal func() (int64, bool)
}

var errMetricsOverflow = errors.New("server: metrics render exceeds its bound")

type metricRegistry struct {
	mu        sync.Mutex
	requests  map[httpSeriesKey]int64
	durations map[durationKey]struct {
		sum   float64
		count int64
	}
	inflight    map[string]int64
	streams     int64
	streamsSeen bool
	transitions map[jobSeriesKey]int64
	backups     map[backupSeriesKey]int64
	resyncs     map[string]int64
	// backupClass, when bound, reads a finished backup job's durable row
	// params at publish time: the schedule marker lives there, never in
	// the published event. Nil (or a missed row) records no backup result
	// rather than guessing its class.
	backupClass func(jobID int64) (string, bool)
}

func newMetricRegistry() *metricRegistry {
	return &metricRegistry{
		requests: map[httpSeriesKey]int64{},
		durations: map[durationKey]struct {
			sum   float64
			count int64
		}{},
		inflight:    map[string]int64{},
		transitions: map[jobSeriesKey]int64{},
		backups:     map[backupSeriesKey]int64{},
		resyncs:     map[string]int64{},
	}
}

// recordHTTP counts one classified completed request.
func (r *metricRegistry) recordHTTP(operation, method string, status int, d time.Duration) {
	if !inDomain(metricsOperations, operation) {
		operation = "other"
	}
	method = metricsMethodLabel(method)
	class := status / 100
	if class < 1 || class > 5 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests[httpSeriesKey{operation, method, metricsStatusClasses[class-1]}]++
	v := r.durations[durationKey{operation, method}]
	v.sum += d.Seconds()
	v.count++
	r.durations[durationKey{operation, method}] = v
}

func metricsMethodLabel(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPatch, http.MethodDelete:
		return method
	}
	return "other"
}

func (r *metricRegistry) inflightInc(class string) {
	if !inDomain(metricsClasses, class) {
		class = "other"
	}
	r.mu.Lock()
	r.inflight[class]++
	r.mu.Unlock()
}

func (r *metricRegistry) inflightDec(class string) {
	if !inDomain(metricsClasses, class) {
		class = "other"
	}
	r.mu.Lock()
	if r.inflight[class] > 0 {
		r.inflight[class]--
	}
	r.mu.Unlock()
}

func (r *metricRegistry) streamInc() {
	r.mu.Lock()
	r.streams++
	r.streamsSeen = true
	r.mu.Unlock()
}

func (r *metricRegistry) streamDec() {
	r.mu.Lock()
	if r.streams > 0 {
		r.streams--
	}
	r.mu.Unlock()
}

// domain job kinds beside the backup/purge/prune classes: every other
// registered production handler is domain work; an unregistered kind is
// other. The set is the effects composition's handler list.
var metricsDomainKinds = map[string]bool{
	"indexer.rss": true, "client.poll": true, "metadata.refresh": true,
	"recovery.scope": true, "client.cleanup": true, "queue.research": true,
}

func metricsKindLabel(kind string) string {
	switch kind {
	case "backup.create", "backup.test":
		return "backup"
	case "alias.purge":
		return "purge"
	case "jobs.prune":
		return "prune"
	}
	if metricsDomainKinds[kind] {
		return "domain"
	}
	return "other"
}

// jobTransition records one committed job transition (the jobs runtime's
// post-commit publish) and, for a finished backup job, its final result.
func (r *metricRegistry) jobTransition(ev jobs.Event) {
	if !inDomain(metricsJobStates, ev.State) {
		return
	}
	kind := metricsKindLabel(ev.Kind)
	r.mu.Lock()
	r.transitions[jobSeriesKey{kind, ev.State}]++
	r.mu.Unlock()
	if kind != "backup" {
		return
	}
	result, final := "", false
	switch ev.State {
	case "succeeded":
		result, final = "success", true
	case "failed", "review":
		result, final = "failure", true
	case "expired":
		result, final = "refused", true
	}
	if !final || r.backupClass == nil {
		return
	}
	class, ok := r.backupClass(ev.JobID)
	if !ok || !inDomain(metricsBackupClasses, class) {
		return
	}
	r.mu.Lock()
	r.backups[backupSeriesKey{class, result}]++
	r.mu.Unlock()
}

// backupClassLookup reads one job row's durable params and names its backup
// class: a schedule occurrence carries {"schedule":"backup.create"}, an
// on-demand run carries no marker. A missed row answers no class.
func backupClassLookup(db *store.DB) func(jobID int64) (string, bool) {
	return func(jobID int64) (string, bool) {
		var params string
		err := db.Read(context.Background(), func(tx *sql.Tx) error {
			row, err := storedb.New(tx).GetJob(context.Background(), jobID)
			if err != nil {
				return err
			}
			params = row.Params
			return nil
		})
		if err != nil {
			return "", false
		}
		var decoded map[string]string
		if params != "" {
			if err := json.Unmarshal([]byte(params), &decoded); err != nil {
				return "", false
			}
		}
		if decoded["schedule"] == "backup.create" {
			return "scheduled", true
		}
		return "manual", true
	}
}

// resync records one hub resync. The hub's hook fires only for overflow;
// the other declared reasons have no producer yet and stay absent.
func (r *metricRegistry) resync(reason string) {
	if !inDomain(metricsResyncReasons, reason) {
		return
	}
	r.mu.Lock()
	r.resyncs[reason]++
	r.mu.Unlock()
}

// storeJobCounts is the bounded store aggregate behind boxset_jobs: one
// grouped count over the job rows, lane mapped onto the class registry.
func storeJobCounts(ctx context.Context, db *store.DB) (map[jobGaugeKey]int64, error) {
	counts := map[jobGaugeKey]int64{}
	err := db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT lane, state, count(*) FROM job GROUP BY lane, state`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var lane, state string
			var n int64
			if err := rows.Scan(&lane, &state, &n); err != nil {
				return err
			}
			if !inDomain(metricsJobStates, state) {
				continue
			}
			class := lane
			if !inDomain(metricsClasses, class) {
				class = "other"
			}
			counts[jobGaugeKey{class, state}] += n
		}
		return rows.Err()
	})
	return counts, err
}

func sortedLines(lines []string) []string {
	sort.Strings(lines)
	return lines
}

// render builds one bounded Prometheus text snapshot. It refuses whole
// (errMetricsOverflow, or the provider's error) before any success when
// the series count or byte size would pass the caps.
func (r *metricRegistry) render(ctx context.Context, prov scrapeProviders, maxSeries, maxBytes int) ([]byte, error) {
	var jobCounts map[jobGaugeKey]int64
	if prov.jobs != nil {
		counts, err := prov.jobs(ctx)
		if err != nil {
			return nil, err
		}
		jobCounts = counts
	}
	journalValue, journalOK := int64(0), false
	if prov.journal != nil {
		journalValue, journalOK = prov.journal()
	}

	r.mu.Lock()
	requests := make(map[httpSeriesKey]int64, len(r.requests))
	for k, v := range r.requests {
		requests[k] = v
	}
	durations := make(map[durationKey]struct {
		sum   float64
		count int64
	}, len(r.durations))
	for k, v := range r.durations {
		durations[k] = v
	}
	inflight := make(map[string]int64, len(r.inflight))
	for k, v := range r.inflight {
		inflight[k] = v
	}
	streams, streamsSeen := r.streams, r.streamsSeen
	transitions := make(map[jobSeriesKey]int64, len(r.transitions))
	for k, v := range r.transitions {
		transitions[k] = v
	}
	backups := make(map[backupSeriesKey]int64, len(r.backups))
	for k, v := range r.backups {
		backups[k] = v
	}
	resyncs := make(map[string]int64, len(r.resyncs))
	for k, v := range r.resyncs {
		resyncs[k] = v
	}
	r.mu.Unlock()

	series := 0
	var b strings.Builder
	family := func(name, help, typ string, lines []string, perLine int) {
		if len(lines) == 0 {
			return
		}
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, typ)
		for _, line := range lines {
			b.WriteString(line)
			b.WriteByte('\n')
		}
		series += len(lines) * perLine
	}

	{
		var lines []string
		for k := range requests {
			lines = append(lines, fmt.Sprintf("boxset_http_requests_total{method=%q,operation=%q,status_class=%q} %d",
				k.method, k.operation, k.statusClass, requests[k]))
		}
		family("boxset_http_requests_total", metricsSpecs[0].help, "counter", sortedLines(lines), 1)
	}
	{
		var lines []string
		for k, v := range durations {
			lines = append(lines,
				fmt.Sprintf("boxset_http_request_duration_seconds_sum{method=%q,operation=%q} %s",
					k.method, k.operation, strconv.FormatFloat(v.sum, 'g', -1, 64)),
				fmt.Sprintf("boxset_http_request_duration_seconds_count{method=%q,operation=%q} %d",
					k.method, k.operation, v.count))
		}
		family("boxset_http_request_duration_seconds", metricsSpecs[1].help, "summary", sortedLines(lines), 1)
	}
	{
		var lines []string
		for k := range inflight {
			lines = append(lines, fmt.Sprintf("boxset_http_inflight{class=%q} %d", k, inflight[k]))
		}
		family("boxset_http_inflight", metricsSpecs[2].help, "gauge", sortedLines(lines), 1)
	}
	{
		var lines []string
		for k := range transitions {
			lines = append(lines, fmt.Sprintf("boxset_job_transitions_total{kind=%q,state=%q} %d", k.kind, k.state, transitions[k]))
		}
		family("boxset_job_transitions_total", metricsSpecs[3].help, "counter", sortedLines(lines), 1)
	}
	if jobCounts != nil {
		var lines []string
		for k := range jobCounts {
			if !inDomain(metricsClasses, k.class) || !inDomain(metricsJobStates, k.state) {
				continue
			}
			lines = append(lines, fmt.Sprintf("boxset_jobs{class=%q,state=%q} %d", k.class, k.state, jobCounts[k]))
		}
		family("boxset_jobs", metricsSpecs[4].help, "gauge", sortedLines(lines), 1)
	}
	// boxset_recovery_scopes is declared (and counted in the ceiling) but
	// has no bound producer in this composition: it stays absent.
	{
		var lines []string
		for k := range backups {
			lines = append(lines, fmt.Sprintf("boxset_backup_results_total{class=%q,result=%q} %d", k.class, k.result, backups[k]))
		}
		family("boxset_backup_results_total", metricsSpecs[6].help, "counter", sortedLines(lines), 1)
	}
	if streamsSeen {
		family("boxset_log_streams", metricsSpecs[7].help, "gauge", []string{fmt.Sprintf("boxset_log_streams %d", streams)}, 1)
	}
	{
		var lines []string
		for k := range resyncs {
			lines = append(lines, fmt.Sprintf("boxset_log_resync_total{reason=%q} %d", k, resyncs[k]))
		}
		family("boxset_log_resync_total", metricsSpecs[8].help, "counter", sortedLines(lines), 1)
	}
	if journalOK {
		family("boxset_restore_journal_present", metricsSpecs[9].help, "gauge",
			[]string{fmt.Sprintf("boxset_restore_journal_present %d", journalValue)}, 1)
	}

	if series > maxSeries {
		return nil, errMetricsOverflow
	}
	body := []byte(b.String())
	if len(body) > maxBytes {
		return nil, errMetricsOverflow
	}
	return body, nil
}

func metricsETag(body []byte) string {
	sum := sha256.Sum256(body)
	return `"` + hex.EncodeToString(sum[:]) + `"`
}

// metricsOperation classifies a stripped request path onto the finite C09
// operation registry. Anything unmapped is other; no path value ever
// becomes a label.
func metricsOperation(path string) string {
	seg := func(prefix string) bool {
		return path == prefix || strings.HasPrefix(path, prefix+"/")
	}
	const sys = "/api/v1/system/"
	switch {
	case seg("/ping"):
		return "health"
	case seg("/metrics"):
		return "metrics"
	case seg("/api/v1/session"):
		return "session"
	case seg("/api/v1/users"):
		return "users"
	case seg(sys + "status"):
		return "status"
	case seg("/api/v1/events"):
		return "events"
	case seg(sys + "jobs"):
		return "jobs"
	case seg(sys + "backups"), seg(sys + "backup-schedule"), seg(sys + "backup-recovery"):
		return "backup"
	case seg(sys + "recovery"):
		return "recovery"
	case seg(sys + "updates"):
		return "updates"
	case seg(sys + "logs"):
		return "logs"
	case seg(sys + "diagnostics"):
		return "diagnostics"
	case seg(sys + "tasks"):
		return "tasks"
	case seg(sys + "profile"), seg("/api/v1/profiles"):
		return "profile"
	}
	return "other"
}

func (s *Server) metricsRegistry() *metricRegistry {
	b := s.backend.Load()
	if b == nil {
		return nil
	}
	return b.Metrics
}

// metricsResponseWriter captures the status while forwarding flush and
// deadline control (ResponseController walks Unwrap).
type metricsResponseWriter struct {
	http.ResponseWriter
	status int
}

func (w *metricsResponseWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *metricsResponseWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *metricsResponseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// metricsMiddleware records one classified completion per request: the
// duration, status class and in-flight span around the whole dispatch
// (refusals included), plus the held-stream count for an events stream.
// With no registry bound (a composition without effects) it passes
// through untouched.
func (s *Server) metricsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reg := s.metricsRegistry()
		if reg == nil {
			next.ServeHTTP(w, r)
			return
		}
		operation := metricsOperation(r.URL.Path)
		class := "other"
		if strings.HasPrefix(r.URL.Path, "/api/v1/") || r.URL.Path == "/metrics" || r.URL.Path == "/ping" {
			class = "interactive"
		}
		reg.inflightInc(class)
		if operation == "events" {
			reg.streamInc()
		}
		start := time.Now()
		rw := &metricsResponseWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rw, r)
		if operation == "events" {
			reg.streamDec()
		}
		reg.inflightDec(class)
		reg.recordHTTP(operation, r.Method, rw.status, time.Since(start))
	})
}

// metrics serves GET /metrics: the guard has required status:read, and
// current private-read authority is rechecked here before any snapshot,
// conditional answer or byte. An unbound registry or a refused render is
// 503 before partial success, never an empty 200 presented as data.
func (s *Server) metrics(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		api.WriteProblem(w, api.NewProblem(http.StatusMethodNotAllowed, "method_not_allowed"), nil)
		return
	}
	b := s.backend.Load()
	if b == nil || b.DB == nil || b.Metrics == nil {
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, "metrics_unavailable"), nil)
		return
	}
	actor, ok := auth.ActorFrom(r.Context())
	if !ok {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, "metrics_forbidden"), nil)
		return
	}
	err := b.DB.Read(r.Context(), func(tx *sql.Tx) error {
		p, err := actor.Recheck(r.Context(), storedb.New(tx), auth.RightStatusRead, time.Now().UTC(), s)
		if err != nil {
			return err
		}
		if !privateReadEligible(actor, p) {
			return auth.ErrForbidden
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, auth.ErrForbidden) || errors.Is(err, auth.ErrSessionInvalid) {
			api.WriteProblem(w, api.NewProblem(http.StatusForbidden, "metrics_forbidden"), nil)
			return
		}
		api.WriteProblem(w, api.NewProblem(http.StatusInternalServerError, "internal_error"), nil)
		return
	}
	prov := scrapeProviders{
		jobs: func(ctx context.Context) (map[jobGaugeKey]int64, error) {
			return storeJobCounts(ctx, b.DB)
		},
	}
	if b.DataDir != "" {
		dir := b.DataDir
		prov.journal = func() (int64, bool) {
			present, err := journalPresent(install.Layout{Dir: dir})
			if err != nil {
				return 0, false
			}
			return metricPresentInt(present), true
		}
	}
	body, err := b.Metrics.render(r.Context(), prov, metricsMaxSeries, metricsMaxBytes)
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, "metrics_unavailable"), nil)
		return
	}
	etag := metricsETag(body)
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "no-store")
	for _, candidate := range strings.Split(r.Header.Get("If-None-Match"), ",") {
		if strings.TrimSpace(candidate) == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(body); err != nil {
		return
	}
}

func metricPresentInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
