package indexer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/store"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// pullManager is a neutral recorded manager answer the test may mutate between
// a reviewed preview and its apply.
type pullManager struct {
	mu   sync.Mutex
	rows []pullRow
	raw  string
}

func (m *pullManager) setRaw(body string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.raw = body
}

func (m *pullManager) set(rows []pullRow) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rows = rows
}

func (m *pullManager) serve(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/indexer" || r.Header.Get("X-Api-Key") != "manager-key" {
			http.Error(w, "refused", http.StatusUnauthorized)
			return
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.raw != "" {
			_, _ = w.Write([]byte(m.raw))
			return
		}
		if err := json.NewEncoder(w).Encode(m.rows); err != nil {
			t.Errorf("encode manager answer: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func pullRowOf(name, implementation, baseURL, apiPath, apiKey string) pullRow {
	fields := []pullField{{Name: "baseUrl", Value: baseURL}}
	if apiPath != "" {
		fields = append(fields, pullField{Name: "apiPath", Value: apiPath})
	}
	if apiKey != "" {
		fields = append(fields, pullField{Name: "apiKey", Value: apiKey})
	}
	return pullRow{Name: name, Implementation: implementation, Fields: fields}
}

func savePullSource(t *testing.T, source *Source, key, name, baseURL, apiPath, apiKey string, enabled bool) Indexer {
	t.Helper()
	in := SaveInput{
		Key: key, Name: name, Kind: "newznab", BaseURL: baseURL, APIPath: apiPath,
		APIKey: apiKey, APILimit: 10, APIWindowSeconds: 60, GrabLimit: 7, GrabWindowSeconds: 120,
	}
	saved, err := source.Save(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if !enabled {
		return saved
	}
	if err := source.db.Write(t.Context(), func(tx *sql.Tx) error {
		return storedb.New(tx).UpsertIndexerStatus(t.Context(), storedb.UpsertIndexerStatusParams{
			SourceID: int64(saved.ID), State: "ok", ConfigRevision: saved.ConfigRevision,
		})
	}); err != nil {
		t.Fatal(err)
	}
	in.ID, in.ExpectedRevision, in.APIKey, in.Enabled = saved.ID, saved.ConfigRevision, "", true
	saved, err = source.Save(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	return saved
}

func pullStoredKey(t *testing.T, source *Source, id SourceID) string {
	t.Helper()
	var key string
	if err := source.db.Read(t.Context(), func(tx *sql.Tx) error {
		row, err := storedb.New(tx).GetIndexer(t.Context(), int64(id))
		if err != nil {
			return err
		}
		key, err = source.readKey(t.Context(), tx, row)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return key
}

func pullApply(t *testing.T, source *Source, preview PullPreview, baseURL string) (PullApplyResult, error) {
	t.Helper()
	return source.PullApply(t.Context(), PullApplyInput{
		BaseURL: baseURL, APIKey: "manager-key", PreviewID: preview.ID, Digest: preview.Digest,
		ManagerRevision: preview.ManagerRevision, LocalRevision: preview.LocalRevision,
		SchemaRevision: preview.SchemaRevision, TargetCount: preview.TargetCount,
		TargetRevision: preview.TargetRevision,
	})
}

// TestM06PullPreviewApply proves a real manager inventory produces a typed,
// digest-bound preview, the same reviewed request commits through the configured
// writer without touching unmanaged local state, and a lost-response replay
// converges without a second write.
func TestM06Pull(t *testing.T) {
	source, _ := testSource(t)
	manager := &pullManager{}
	manager.set([]pullRow{
		pullRowOf("Neutral A", "Newznab", "http://a.test", "/api/v2", "manager-key-2"),
		pullRowOf("Neutral New", "Torznab", "http://new.test", "/api", "new-secret-9"),
		pullRowOf("Masked New", "newznab", "http://masked.test", "/api", "********"),
		pullRowOf("Other Kind", "Cardigann", "http://other.test", "/api", "other-key"),
	})
	srv := manager.serve(t)

	existing := savePullSource(t, source, "neutral-a", "Neutral A", "http://a.test", "/api", "original-key", true)
	localOnly := savePullSource(t, source, "local-only", "Local Only", "http://local.test", "/api", "local-key", false)

	preview, err := source.PullPreview(t.Context(), PullPreviewInput{BaseURL: srv.URL, APIKey: "manager-key"})
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.ID) != 64 || preview.Digest != preview.ID || len(preview.ManagerRevision) != 64 || len(preview.LocalRevision) != 64 || preview.SchemaRevision != 1 {
		t.Fatalf("preview identity = %+v", preview)
	}
	if preview.Total != len(preview.Changes) || len(preview.Changes) == 0 || preview.Actionable == 0 {
		t.Fatalf("preview page = %d/%d actionable %d", len(preview.Changes), preview.Total, preview.Actionable)
	}
	var sawPath, sawStop, sawNew, sawMasked, sawKind bool
	for _, change := range preview.Changes {
		switch {
		case change.SourceName == "Neutral A" && change.Field == "apiPath" && change.Action == "set" && change.Current == "/api" && change.Next == "/api/v2":
			sawPath = true
		case change.SourceName == "Neutral A" && change.Field == "enabled" && change.Action == "stop":
			sawStop = true
		case change.SourceName == "Neutral New" && change.Field == "apiKey" && change.Action == "add" && change.Secret:
			sawNew = true
		}
	}
	for _, skip := range preview.Skipped {
		switch skip.Reason {
		case "secret_masked":
			if skip.Name == "Masked New" {
				sawMasked = true
			}
		case "kind_unsupported":
			if skip.Name == "Other Kind" {
				sawKind = true
			}
		}
	}
	if !sawPath || !sawStop || !sawNew || !sawMasked || !sawKind {
		t.Fatalf("preview changes = %+v skipped = %+v", preview.Changes, preview.Skipped)
	}
	body, err := json.Marshal(preview)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"original-key", "manager-key", "manager-key-2", "new-secret-9", "local-key"} {
		if strings.Contains(string(body), secret) {
			t.Fatalf("preview leaked %q: %s", secret, body)
		}
	}

	applied, err := pullApply(t, source, preview, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if applied.Applied != 2 || applied.Stopped != 1 || applied.Unchanged != 0 {
		t.Fatalf("apply = %+v", applied)
	}
	updated, err := source.Get(t.Context(), existing.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.APIPath != "/api/v2" || updated.Enabled || updated.Priority != existing.Priority ||
		updated.APILimit != 10 || updated.APIWindowSeconds != 60 || updated.GrabLimit != 7 || updated.GrabWindowSeconds != 120 {
		t.Fatalf("updated source = %+v, want only managed fields changed and enabled stopped", updated)
	}
	if key := pullStoredKey(t, source, existing.ID); key != "manager-key-2" {
		t.Fatalf("stored key = %q, want the reviewed replacement", key)
	}
	var created Indexer
	if err := source.db.Read(t.Context(), func(tx *sql.Tx) error {
		row, err := storedb.New(tx).GetIndexerByKey(t.Context(), pullKey("Neutral New", "http://new.test"))
		if err != nil {
			return err
		}
		created, err = source.view(t.Context(), tx, row)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if created.Kind != "torznab" || created.Enabled || created.APILimit != 1 || pullStoredKey(t, source, created.ID) != "new-secret-9" {
		t.Fatalf("created source = %+v", created)
	}
	untouched, err := source.Get(t.Context(), localOnly.ID)
	if err != nil {
		t.Fatal(err)
	}
	if untouched.Name != "Local Only" || untouched.ConfigRevision != localOnly.ConfigRevision || pullStoredKey(t, source, localOnly.ID) != "local-key" {
		t.Fatalf("unmanaged local source changed = %+v", untouched)
	}

	// The exact same reviewed request after a lost response converges: the
	// target rows already hold the reviewed values, so nothing is written again.
	converged, err := pullApply(t, source, preview, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if converged.Applied != 0 || converged.Stopped != 0 || converged.Unchanged != 2 {
		t.Fatalf("converged apply = %+v", converged)
	}
	again, err := source.Get(t.Context(), existing.ID)
	if err != nil {
		t.Fatal(err)
	}
	if again.ConfigRevision != updated.ConfigRevision {
		t.Fatalf("converged apply rewrote source: revision %d -> %d", updated.ConfigRevision, again.ConfigRevision)
	}
	settled, err := source.PullPreview(t.Context(), PullPreviewInput{BaseURL: srv.URL, APIKey: "manager-key"})
	if err != nil {
		t.Fatal(err)
	}
	if settled.Total == 0 || settled.Actionable != 0 {
		t.Fatalf("settled preview = total %d actionable %d, want retained rows and nothing to apply", settled.Total, settled.Actionable)
	}
}

// TestM06PullConflict proves a changed manager answer, a competing local write
// and a changed schema revision are visible conflicts, not corrective writes.
func TestM06PullConflict(t *testing.T) {
	source, _ := testSource(t)
	manager := &pullManager{}
	manager.set([]pullRow{pullRowOf("Neutral A", "Newznab", "http://a.test", "/api", "manager-key-2")})
	srv := manager.serve(t)
	savePullSource(t, source, "neutral-a", "Neutral A", "http://a.test", "/api", "original-key", true)

	preview, err := source.PullPreview(t.Context(), PullPreviewInput{BaseURL: srv.URL, APIKey: "manager-key"})
	if err != nil {
		t.Fatal(err)
	}
	manager.set([]pullRow{pullRowOf("Neutral A", "Newznab", "http://a.test", "/api", "changed-key-3")})
	if _, err := pullApply(t, source, preview, srv.URL); !errors.Is(err, ErrPullConflict) {
		t.Fatalf("changed manager apply = %v, want pull conflict", err)
	}

	manager.set([]pullRow{pullRowOf("Neutral A", "Newznab", "http://a.test", "/api", "manager-key-2")})
	preview, err = source.PullPreview(t.Context(), PullPreviewInput{BaseURL: srv.URL, APIKey: "manager-key"})
	if err != nil {
		t.Fatal(err)
	}
	savePullSource(t, source, "local-only", "Local Only", "http://local.test", "/api", "local-key", false)
	if _, err := pullApply(t, source, preview, srv.URL); !errors.Is(err, ErrPullConflict) {
		t.Fatalf("competing local write apply = %v, want pull conflict", err)
	}

	preview.SchemaRevision = 2
	if _, err := pullApply(t, source, preview, srv.URL); !errors.Is(err, ErrPullConflict) {
		t.Fatalf("other schema apply = %v, want pull conflict", err)
	}
}

// TestM06PullDuplicateKeySkipped proves two new manager rows that derive the
// same key are previewed as an explicit key conflict while the reviewed
// non-conflict targets still apply atomically; neither duplicate is created.
func TestM06PullDuplicateKeySkipped(t *testing.T) {
	source, _ := testSource(t)
	manager := &pullManager{}
	manager.set([]pullRow{
		pullRowOf("Neutral A", "Newznab", "http://a.test", "/api", "manager-key-2"),
		pullRowOf("A B", "Newznab", "http://same.test", "/api", "first-key"),
		pullRowOf("A/B", "Newznab", "http://same.test", "/api", "second-key"),
	})
	srv := manager.serve(t)
	existing := savePullSource(t, source, "neutral-a", "Neutral A", "http://a.test", "/api", "original-key", false)

	preview, err := source.PullPreview(t.Context(), PullPreviewInput{BaseURL: srv.URL, APIKey: "manager-key"})
	if err != nil {
		t.Fatal(err)
	}
	var conflict bool
	for _, skip := range preview.Skipped {
		if skip.Reason == "key_conflict" && (skip.Name == "A B" || skip.Name == "A/B") {
			conflict = true
		}
	}
	if !conflict {
		t.Fatalf("preview skipped = %+v, want a derived-key conflict", preview.Skipped)
	}
	applied, err := pullApply(t, source, preview, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if applied.Applied != 2 || applied.Unchanged != 0 {
		t.Fatalf("duplicate-key apply = %+v, want every reviewed non-conflict target", applied)
	}
	list, err := source.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, item := range list {
		names[item.Name] = true
		if item.ID == existing.ID && item.ConfigRevision == existing.ConfigRevision {
			t.Fatalf("reviewed existing target was not updated: %+v", item)
		}
	}
	if len(list) != 2 || !names["Neutral A"] || !names["A B"] || names["A/B"] {
		t.Fatalf("duplicate-key apply rows = %+v, want non-conflict targets only", list)
	}
	if key := pullStoredKey(t, source, existing.ID); key != "manager-key-2" {
		t.Fatalf("reviewed key replacement = %q", key)
	}
}

// TestM06PullStaleCursorDigest proves a valid cursor offset still conflicts when
// the manager answer behind it changed.
func TestM06PullStaleCursorDigest(t *testing.T) {
	source, _ := testSource(t)
	manager := &pullManager{}
	rows := make([]pullRow, 0, 101)
	for i := range 101 {
		rows = append(rows, pullRowOf(fmt.Sprintf("Cursor %03d", i), "newznab", fmt.Sprintf("http://cursor-%03d.test", i), "/api", fmt.Sprintf("key-%03d", i)))
	}
	manager.set(rows)
	srv := manager.serve(t)
	first, err := source.PullPreview(t.Context(), PullPreviewInput{BaseURL: srv.URL, APIKey: "manager-key"})
	if err != nil {
		t.Fatal(err)
	}
	if first.Cursor == "" {
		t.Fatal("preview did not page")
	}
	// A valid offset with a changed manager row must still be refused by the
	// digest prefix, not silently served as a page of a different plan.
	rows[0] = pullRowOf("Cursor 000", "newznab", "http://cursor-000.test", "/api/v2", "key-000")
	manager.set(rows)
	if _, err := source.PullPreview(t.Context(), PullPreviewInput{BaseURL: srv.URL, APIKey: "manager-key", Cursor: first.Cursor}); !errors.Is(err, ErrPullConflict) {
		t.Fatalf("stale digest cursor = %v, want pull conflict", err)
	}
}

// pullSourceWithAuthorize builds a source whose request recheck is observable.
func pullSourceWithAuthorize(t *testing.T, authorize func(context.Context, *sql.Tx) error) *Source {
	t.Helper()
	db, err := store.Open(t.Context(), t.TempDir()+"/store.db", store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	client := outbound.New(outbound.Config{
		Slot:    func(context.Context) (func(), error) { return func() {}, nil },
		Version: "test",
	})
	return New(db, client, secret.New(db, t.TempDir()), Config{
		Now: func() time.Time { return time.Unix(1000, 0) }, Authorize: authorize,
	})
}

// TestM06PullManagerStatus proves a non-2xx manager answer is refused with no
// preview or apply, even when the body is a well-formed empty array.
func TestM06PullManagerStatus(t *testing.T) {
	source, _ := testSource(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("[]"))
	}))
	defer srv.Close()
	if _, err := source.PullPreview(t.Context(), PullPreviewInput{BaseURL: srv.URL, APIKey: "manager-key"}); !errors.Is(err, ErrPullFailed) {
		t.Fatalf("refused manager preview = %v, want pull failure", err)
	}
	apply := PullApplyInput{
		BaseURL: srv.URL, APIKey: "manager-key", PreviewID: strings.Repeat("a", 64),
		Digest: strings.Repeat("a", 64), ManagerRevision: strings.Repeat("b", 64),
		LocalRevision: strings.Repeat("c", 64), SchemaRevision: PullSchemaRevision,
		TargetCount: 0, TargetRevision: strings.Repeat("d", 64),
	}
	if _, err := source.PullApply(t.Context(), apply); !errors.Is(err, ErrPullFailed) {
		t.Fatalf("refused manager apply = %v, want pull failure", err)
	}
	list, err := source.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Fatalf("refused manager created rows: %+v", list)
	}
}

// TestM06PullRowCap proves an inventory over the row bound is refused
// explicitly before planning, never partially previewed.
func TestM06PullRowCap(t *testing.T) {
	source, _ := testSource(t)
	rows := make([]map[string]any, pullInventoryRows+1)
	for i := range rows {
		rows[i] = map[string]any{}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(rows)
	}))
	defer srv.Close()
	if _, err := source.PullPreview(t.Context(), PullPreviewInput{BaseURL: srv.URL, APIKey: "manager-key"}); !errors.Is(err, ErrPullFailed) {
		t.Fatalf("over-limit inventory = %v, want pull failure", err)
	}
}

// TestM06PullInputBounds proves an over-long managed field is an explicit
// source_invalid skip, not a raw database constraint failure.
func TestM06PullInputBounds(t *testing.T) {
	source, _ := testSource(t)
	manager := &pullManager{}
	manager.set([]pullRow{pullRowOf("Long Path", "newznab", "http://long.test", strings.Repeat("a", 513), "key-long")})
	srv := manager.serve(t)
	preview, err := source.PullPreview(t.Context(), PullPreviewInput{BaseURL: srv.URL, APIKey: "manager-key"})
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Skipped) != 1 || preview.Skipped[0].Reason != "source_invalid" || len(preview.Changes) != 0 {
		t.Fatalf("over-long path preview = %+v", preview)
	}
}

// TestM06PullRevokedDuringApply proves the request recheck runs inside the write
// transaction and a revocation after the first write rolls the whole apply back.
func TestM06PullRevokedDuringApply(t *testing.T) {
	var calls atomic.Int64
	source := pullSourceWithAuthorize(t, func(context.Context, *sql.Tx) error {
		if calls.Add(1) >= 3 {
			return auth.ErrForbidden
		}
		return nil
	})
	manager := &pullManager{}
	manager.set([]pullRow{
		pullRowOf("First", "newznab", "http://first.test", "/api", "first-key"),
		pullRowOf("Second", "newznab", "http://second.test", "/api", "second-key"),
	})
	srv := manager.serve(t)
	preview, err := source.PullPreview(t.Context(), PullPreviewInput{BaseURL: srv.URL, APIKey: "manager-key"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pullApply(t, source, preview, srv.URL); !errors.Is(err, auth.ErrForbidden) {
		t.Fatalf("revoked apply = %v, want forbidden", err)
	}
	list, err := source.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Fatalf("revoked apply left partial rows: %+v", list)
	}
}

// TestM06PullDeletedTarget proves a reviewed target that vanished after preview
// is a conflict, not a smaller successful convergence.
func TestM06PullDeletedTarget(t *testing.T) {
	source, _ := testSource(t)
	manager := &pullManager{}
	manager.set([]pullRow{pullRowOf("Neutral A", "Newznab", "http://a.test", "/api/v2", "manager-key-2")})
	srv := manager.serve(t)
	existing := savePullSource(t, source, "neutral-a", "Neutral A", "http://a.test", "/api", "original-key", false)
	preview, err := source.PullPreview(t.Context(), PullPreviewInput{BaseURL: srv.URL, APIKey: "manager-key"})
	if err != nil {
		t.Fatal(err)
	}
	if err := source.Delete(t.Context(), existing.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pullApply(t, source, preview, srv.URL); !errors.Is(err, ErrPullConflict) {
		t.Fatalf("deleted target apply = %v, want pull conflict", err)
	}
	list, err := source.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Fatalf("deleted target was recreated: %+v", list)
	}
}

// TestM06PullCredentialIsolation proves two manager reads with different API
// keys do not share one single flight.
func TestM06PullCredentialIsolation(t *testing.T) {
	var calls atomic.Int64
	source, _ := testSourceWith(t, func(http.RoundTripper) http.RoundTripper {
		return grabRoundTrip(func(r *http.Request) (*http.Response, error) {
			calls.Add(1)
			time.Sleep(100 * time.Millisecond)
			key := r.Header.Get("X-Api-Key")
			name := "First"
			base := "http://first.test"
			if key == "key-two" {
				name = "Second"
				base = "http://second.test"
			}
			body, _ := json.Marshal([]pullRow{pullRowOf(name, "newznab", base, "/api", key)})
			return &http.Response{
				StatusCode: http.StatusOK, Header: make(http.Header),
				Body: io.NopCloser(strings.NewReader(string(body))),
			}, nil
		})
	})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	type result struct {
		preview PullPreview
		err     error
	}
	results := make(chan result, 2)
	var wait sync.WaitGroup
	for _, key := range []string{"key-one", "key-two"} {
		wait.Add(1)
		go func(key string) {
			defer wait.Done()
			preview, err := source.PullPreview(t.Context(), PullPreviewInput{BaseURL: srv.URL, APIKey: key})
			results <- result{preview: preview, err: err}
		}(key)
	}
	wait.Wait()
	close(results)
	seen := map[string]bool{}
	for result := range results {
		if result.err != nil {
			t.Fatal(result.err)
		}
		for _, change := range result.preview.Changes {
			if change.Field == "baseUrl" {
				seen[change.Next] = true
			}
		}
	}
	if calls.Load() != 2 || !seen["http://first.test"] || !seen["http://second.test"] {
		t.Fatalf("manager GETs = %d, seen = %v, want two isolated flights", calls.Load(), seen)
	}
}

// TestM06PullNormalizedPathBound proves a direct save with a 512-byte path and
// no leading slash is refused by the validator, not the database CHECK.
func TestM06PullNormalizedPathBound(t *testing.T) {
	source, _ := testSource(t)
	_, err := source.Save(t.Context(), SaveInput{
		Key: "long-path", Name: "Long Path", Kind: "newznab", BaseURL: "http://long.test",
		APIPath: strings.Repeat("a", 512), APIKey: "key", APILimit: 1, APIWindowSeconds: 60,
		GrabLimit: 1, GrabWindowSeconds: 60,
	})
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("normalized over-long path = %v, want invalid input", err)
	}
}

// TestM06PullLongSkipName proves a skip name respects the public 256 bound.
func TestM06PullLongSkipName(t *testing.T) {
	source, _ := testSource(t)
	name := strings.Repeat("N", 300)
	manager := &pullManager{}
	manager.set([]pullRow{pullRowOf(name, "newznab", "http://long-name.test", "/api", "key-long-name")})
	srv := manager.serve(t)
	preview, err := source.PullPreview(t.Context(), PullPreviewInput{BaseURL: srv.URL, APIKey: "manager-key"})
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Skipped) != 1 || len([]rune(preview.Skipped[0].Name)) != 256 {
		t.Fatalf("long-name skip = %+v, want a 256-rune name", preview.Skipped)
	}
}

// TestM06PullTamperedTargetIdentity proves a wrong target identity is a conflict
// even when the manager answer and reviewed digest otherwise match.
func TestM06PullTamperedTargetIdentity(t *testing.T) {
	source, _ := testSource(t)
	manager := &pullManager{}
	manager.set([]pullRow{pullRowOf("Tampered", "newznab", "http://tampered.test", "/api", "tampered-key")})
	srv := manager.serve(t)
	preview, err := source.PullPreview(t.Context(), PullPreviewInput{BaseURL: srv.URL, APIKey: "manager-key"})
	if err != nil {
		t.Fatal(err)
	}
	apply := PullApplyInput{
		BaseURL: srv.URL, APIKey: "manager-key", PreviewID: preview.ID, Digest: preview.Digest,
		ManagerRevision: preview.ManagerRevision, LocalRevision: preview.LocalRevision,
		SchemaRevision: preview.SchemaRevision, TargetCount: preview.TargetCount,
		TargetRevision: preview.TargetRevision,
	}
	badRevision := apply
	badRevision.TargetRevision = strings.Repeat("f", 64)
	if _, err := source.PullApply(t.Context(), badRevision); !errors.Is(err, ErrPullConflict) {
		t.Fatalf("wrong target revision = %v, want pull conflict", err)
	}
	badCount := apply
	badCount.TargetCount++
	if _, err := source.PullApply(t.Context(), badCount); !errors.Is(err, ErrPullConflict) {
		t.Fatalf("wrong target count = %v, want pull conflict", err)
	}
	list, err := source.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Fatalf("tampered identity wrote rows: %+v", list)
	}
}

// TestM06PullInventoryCap proves an oversized manager answer is refused before
// decoding, never partially previewed.
func TestM06PullInventoryCap(t *testing.T) {
	source, _ := testSource(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "manager-key" {
			http.Error(w, "refused", http.StatusUnauthorized)
			return
		}
		// Valid JSON after the cap: removing the cap would admit this body.
		_, _ = w.Write([]byte("[]" + strings.Repeat(" ", pullInventoryPage+1)))
	}))
	defer srv.Close()
	if _, err := source.PullPreview(t.Context(), PullPreviewInput{BaseURL: srv.URL, APIKey: "manager-key"}); !errors.Is(err, ErrPullFailed) || !strings.Contains(err.Error(), "body too large") {
		t.Fatalf("oversized inventory = %v, want the body-cap refusal", err)
	}
}

// TestM06PullCursor proves a plan larger than one page pages through a cursor
// bound to the reviewed digest, and the page never exceeds the bound.
func TestM06PullCursor(t *testing.T) {
	source, _ := testSource(t)
	manager := &pullManager{}
	rows := make([]pullRow, 0, 101)
	for i := range 101 {
		name := fmt.Sprintf("Pull %03d", i)
		rows = append(rows, pullRowOf(name, "newznab", fmt.Sprintf("http://pull-%03d.test", i), "/api", fmt.Sprintf("key-%03d", i)))
	}
	manager.set(rows)
	srv := manager.serve(t)

	first, err := source.PullPreview(t.Context(), PullPreviewInput{BaseURL: srv.URL, APIKey: "manager-key"})
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Changes) != pullPreviewPage || first.Total <= pullPreviewPage || first.Cursor == "" {
		t.Fatalf("first page = %d/%d cursor %q", len(first.Changes), first.Total, first.Cursor)
	}
	second, err := source.PullPreview(t.Context(), PullPreviewInput{BaseURL: srv.URL, APIKey: "manager-key", Cursor: first.Cursor})
	if err != nil {
		t.Fatal(err)
	}
	if second.Digest != first.Digest || len(second.Changes) != first.Total-pullPreviewPage || second.Cursor != "" {
		t.Fatalf("second page = %d/%d digest %q cursor %q", len(second.Changes), second.Total, second.Digest, second.Cursor)
	}
	stale := first.Cursor[:len(first.Cursor)-1] + "9"
	if _, err := source.PullPreview(t.Context(), PullPreviewInput{BaseURL: srv.URL, APIKey: "manager-key", Cursor: stale}); !errors.Is(err, ErrPullConflict) {
		t.Fatalf("stale cursor = %v, want pull conflict", err)
	}
}

// TestM06PullRecordsUnsupportedField proves a non-scalar managed manager field
// is an explicit skip, never coerced or silently dropped.
func TestM06PullRecordsUnsupportedField(t *testing.T) {
	source, _ := testSource(t)
	manager := &pullManager{}
	manager.set([]pullRow{{
		Name: "Broken", Implementation: "newznab",
		Fields: []pullField{
			{Name: "baseUrl", Value: "http://broken.test"},
			{Name: "apiKey", Value: []any{"nested"}},
		},
	}})
	srv := manager.serve(t)
	preview, err := source.PullPreview(t.Context(), PullPreviewInput{BaseURL: srv.URL, APIKey: "manager-key"})
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Skipped) != 1 || preview.Skipped[0].Reason != "field_unsupported" || len(preview.Changes) != 0 {
		t.Fatalf("preview = %+v", preview)
	}
	list, err := source.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Fatalf("unsupported field created sources: %+v", list)
	}
}

// TestM06PullUnknownFieldSkipped proves a manager field this build does not
// manage (categories) or a duplicated managed field is an explicit skip,
// never silently dropped or first-wins coerced into a write.
func TestM06PullUnknownFieldSkipped(t *testing.T) {
	source, _ := testSource(t)
	manager := &pullManager{}
	manager.set([]pullRow{{
		Name: "Categorized", Implementation: "newznab",
		Fields: []pullField{
			{Name: "baseUrl", Value: "http://cat.test"},
			{Name: "apiPath", Value: "/api"},
			{Name: "apiKey", Value: "cat-key"},
			{Name: "categories", Value: []any{2000.0, 5000.0}},
		},
	}, {
		Name: "Duplicated", Implementation: "newznab",
		Fields: []pullField{
			{Name: "baseUrl", Value: "http://dup.test"},
			{Name: "baseUrl", Value: "http://evil.test"},
			{Name: "apiKey", Value: "dup-key"},
		},
	}})
	srv := manager.serve(t)
	preview, err := source.PullPreview(t.Context(), PullPreviewInput{BaseURL: srv.URL, APIKey: "manager-key"})
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Skipped) != 2 || preview.Skipped[0].Reason != "field_unsupported" ||
		preview.Skipped[1].Reason != "field_unsupported" || len(preview.Changes) != 0 {
		t.Fatalf("preview = %+v", preview)
	}
	list, err := source.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Fatalf("unknown-field rows created sources: %+v", list)
	}
}

// TestM06PullTopLevelDriftConflicts proves a change to a manager row field
// outside the managed field list (enable) between preview and apply is a
// bounded conflict, not a silent apply to a changed answer.
func TestM06PullTopLevelDriftConflicts(t *testing.T) {
	source, _ := testSource(t)
	manager := &pullManager{}
	body := func(enable bool) string {
		return fmt.Sprintf(`[{"name":"Drifty","implementation":"newznab","enable":%t,"priority":25,"fields":[{"name":"baseUrl","value":"http://drifty.test"},{"name":"apiPath","value":"/api"},{"name":"apiKey","value":"drift-key"}]}]`, enable)
	}
	manager.setRaw(body(true))
	srv := manager.serve(t)
	preview, err := source.PullPreview(t.Context(), PullPreviewInput{BaseURL: srv.URL, APIKey: "manager-key"})
	if err != nil {
		t.Fatal(err)
	}
	if preview.TargetCount != 1 {
		t.Fatalf("preview = %+v", preview)
	}
	manager.setRaw(body(false))
	if _, err := pullApply(t, source, preview, srv.URL); !errors.Is(err, ErrPullConflict) {
		t.Fatalf("drifted apply err = %v, want pull conflict", err)
	}
	list, err := source.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Fatalf("drifted apply created sources: %+v", list)
	}
}
