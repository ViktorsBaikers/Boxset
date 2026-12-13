package compat_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/compat"
	"github.com/ViktorsBaikers/Boxset/internal/compat/collection"
	"github.com/ViktorsBaikers/Boxset/internal/compat/spool"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

const spoolRepresentation = "represented-collection-v1"

func spoolKeyFor(t *testing.T, w personaWorld, persona, scope string) spool.Key {
	t.Helper()
	var revision, epoch int64
	if err := w.run(t.Context(), func(q *storedb.Queries) error {
		var err error
		revision, epoch, err = collection.ReadRepresentedRevision(t.Context(), q)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	query, err := spool.NormalizeQuery("sort=id")
	if err != nil {
		t.Fatal(err)
	}
	return spool.Key{
		Persona: persona, Route: "/api/v3/movie", Query: query, Scope: scope,
		Revision: revision, Representation: spoolRepresentation, Epoch: epoch,
	}
}

// spoolBuildFunc builds one collection from a fresh short
// transaction and streams its encoding as the plain body.
func spoolBuildFunc(w personaWorld, persona string, builds *atomic.Int64) spool.BuildFunc {
	return func(ctx context.Context, out io.Writer) error {
		builds.Add(1)
		titles, _, err := collection.Build(ctx, w.tx, compat.AllocateWireID, persona)
		if err != nil {
			return err
		}
		return collection.Encode(out, titles)
	}
}

func freshSpoolBytes(t *testing.T, w personaWorld, persona string) []byte {
	t.Helper()
	titles, _, err := collection.Build(t.Context(), w.tx, compat.AllocateWireID, persona)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := collection.Encode(&buf, titles); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func serveSpoolAll(t *testing.T, s *spool.Store, meta spool.Meta) []byte {
	t.Helper()
	var buf bytes.Buffer
	if _, _, err := s.Serve(t.Context(), meta, false, "", &buf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestCompatAC016SpoolIdentity(t *testing.T) {
	w := newPersonaWorld(t)
	movie := w.add(t, "movie-4k", "tmdb:603", "movie", "Example")
	w.add(t, "movie-1080p", "tmdb:603", "movie", "Example")
	w.seedFile(t, movie.Slot.ID, "Example.2160p.mkv", 100)

	s, err := spool.NewStore(t.TempDir(), 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	scope := compat.SpoolScope(streamAuthority(1, 7))
	key := spoolKeyFor(t, w, "movie-4k", scope)
	key.Epoch = 1 // store epoch; revision row epoch is 1 by ensure

	var builds atomic.Int64
	build := spoolBuildFunc(w, "movie-4k", &builds)

	// Concurrent equivalent misses share exactly one build.
	const callers = 8
	var wg sync.WaitGroup
	metas := make([]spool.Meta, callers)
	errs := make([]error, callers)
	for i := range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			metas[i], errs[i] = s.GetOrBuild(t.Context(), key, build)
		}()
	}
	wg.Wait()
	for i := range callers {
		if errs[i] != nil {
			t.Fatalf("caller %d err = %v", i, errs[i])
		}
		if metas[i].ETag != metas[0].ETag {
			t.Fatalf("caller %d etag differs from shared build", i)
		}
	}
	if got := builds.Load(); got != 1 {
		t.Fatalf("builds = %d, want 1 shared build", got)
	}
	// Repeat poll: revision-lookup-only hit, no new build.
	again := spoolKeyFor(t, w, "movie-4k", scope)
	again.Epoch = 1
	if _, err := s.GetOrBuild(t.Context(), again, build); err != nil {
		t.Fatal(err)
	}
	if got := builds.Load(); got != 1 {
		t.Fatalf("repeat builds = %d, want still 1", got)
	}
	if got, want := serveSpoolAll(t, s, metas[0]), freshSpoolBytes(t, w, "movie-4k"); !bytes.Equal(got, want) {
		t.Fatalf("spooled body != fresh build\n%s\nvs\n%s", got, want)
	}
	// A different persona (permission/slot scope) never shares.
	sibKey := spoolKeyFor(t, w, "movie-1080p", scope)
	sibKey.Epoch = 1
	sibMeta, err := s.GetOrBuild(t.Context(), sibKey, spoolBuildFunc(w, "movie-1080p", &builds))
	if err != nil {
		t.Fatal(err)
	}
	if sibMeta.Hash == metas[0].Hash {
		t.Fatal("persona change kept the same spool key")
	}
	if got := serveSpoolAll(t, s, sibMeta); bytes.Contains(got, []byte("Example.2160p.mkv")) {
		t.Fatalf("1080p spool leaked the 4k slot file: %s", got)
	}
	// Strong validator + conditional serve.
	if !strings.HasPrefix(metas[0].ETag, `"`) || strings.HasPrefix(metas[0].ETag, "W/") {
		t.Fatalf("etag = %q, want strong", metas[0].ETag)
	}
	var sink bytes.Buffer
	notModified, _, err := s.Serve(t.Context(), metas[0], true, metas[0].ETag, &sink)
	if err != nil || !notModified || sink.Len() != 0 {
		t.Fatalf("conditional serve = %v %v bytes %d, want clean 304", notModified, err, sink.Len())
	}
}

func TestCompatAC017SpoolRevision(t *testing.T) {
	w := newPersonaWorld(t)
	movie := w.add(t, "movie-4k", "tmdb:603", "movie", "Example")
	scope := compat.SpoolScope(streamAuthority(1, 7))

	s, err := spool.NewStore(t.TempDir(), 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	var builds atomic.Int64
	build := spoolBuildFunc(w, "movie-4k", &builds)
	key := spoolKeyFor(t, w, "movie-4k", scope)
	key.Epoch = 1
	meta, err := s.GetOrBuild(t.Context(), key, build)
	if err != nil {
		t.Fatal(err)
	}
	rev0 := key.Revision
	if got := serveSpoolAll(t, s, meta); !bytes.Equal(got, freshSpoolBytes(t, w, "movie-4k")) {
		t.Fatal("initial spool != fresh build")
	}

	// Progress-only change: a job row appears and advances. It is
	// execution state, not represented: no bump, revision holds,
	// the spool still hits and still equals a fresh build.
	if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(t.Context(),
			`INSERT INTO job (kind, class, lane, dedupe_key, concurrency_key, state, max_attempts, due_at, created_at, updated_at)
			 VALUES ('probe', 'required', 'background', 'probe-1', 'probe-1', 'queued', 1, 1, 1, 1)`); err != nil {
			return err
		}
		_, err := tx.ExecContext(t.Context(), `UPDATE job SET state = 'running', attempts = 1, updated_at = 2 WHERE dedupe_key = 'probe-1'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	key = spoolKeyFor(t, w, "movie-4k", scope)
	key.Epoch = 1
	if key.Revision != rev0 {
		t.Fatalf("progress-only write churned revision %d -> %d", rev0, key.Revision)
	}
	if _, err := s.GetOrBuild(t.Context(), key, build); err != nil {
		t.Fatal(err)
	}
	if got := builds.Load(); got != 1 {
		t.Fatalf("progress-only repeat rebuilt: builds = %d, want 1", got)
	}

	// Represented mutations, each bumped in the same transaction
	// as the canonical contract requires: spooled output must
	// equal an independent fresh build at every new revision.
	mutations := []struct {
		name string
		sql  string
		args []any
	}{
		{"relabel", `UPDATE slot SET label = ? WHERE id = ?`, []any{"FourKay", movie.Slot.ID}},
		{"rename", `UPDATE title SET name = ? WHERE id = ?`, []any{"Example II", movie.TitleID}},
		{"monitored", `UPDATE slot SET monitored = 1 WHERE id = ?`, []any{movie.Slot.ID}},
		{"file", `INSERT INTO file (slot_id, root_key, relative_path, size_bytes) VALUES (?, 'root1', 'Example.2160p.mkv', 42)`, []any{movie.Slot.ID}},
	}
	prev := serveSpoolAll(t, s, meta)
	for step, m := range mutations {
		err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(t.Context(), m.sql, m.args...); err != nil {
				return err
			}
			return collection.BumpRepresentedRevision(t.Context(), storedb.New(tx))
		})
		if err != nil {
			t.Fatalf("%s: %v", m.name, err)
		}
		key = spoolKeyFor(t, w, "movie-4k", scope)
		key.Epoch = 1
		if want := rev0 + int64(step) + 1; key.Revision != want {
			t.Fatalf("%s: revision = %d, want %d (bump in mutation tx)", m.name, key.Revision, want)
		}
		meta, err := s.GetOrBuild(t.Context(), key, build)
		if err != nil {
			t.Fatalf("%s: %v", m.name, err)
		}
		got := serveSpoolAll(t, s, meta)
		if want := freshSpoolBytes(t, w, "movie-4k"); !bytes.Equal(got, want) {
			t.Fatalf("%s: spool != fresh build\n%s\nvs\n%s", m.name, got, want)
		}
		if bytes.Equal(got, prev) {
			t.Fatalf("%s: spool unchanged after represented mutation", m.name)
		}
		prev = got
	}
}

func TestCompatAC018PollingBudget(t *testing.T) {
	// Service-level budget path at 10k rows. Production-profile
	// eligibility (reserved host, loaded background/artwork cache)
	// is HZN-010 and stays blocked; this proves the mechanism the
	// budgets measure: one build, then revision-only repeats with
	// streamed first bytes and bounded serve chunks.
	const n = 10000
	titles := make([]collection.RepresentedTitle, 0, n)
	for i := 1; i <= n; i++ {
		titles = append(titles, collection.RepresentedTitle{
			WireID: int64(i), MetadataID: "tmdb:x", Kind: "movie", Name: "Movie",
			Slot: collection.RepresentedSlot{
				WireID: int64(i) + n, Key: "uhd", Label: "4K", Profile: "any",
				Monitored: true, MediaState: "on_disk", SizeBytes: 100, HasFile: true,
				Files: []collection.RepresentedFile{
					{WireID: int64(i) + 2*n, RootKey: "r", RelativePath: "m.mkv", SizeBytes: 100},
				},
			},
		})
	}
	s, err := spool.NewStore(t.TempDir(), 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	var builds atomic.Int64
	build := func(_ context.Context, out io.Writer) error {
		builds.Add(1)
		return collection.Encode(out, titles)
	}
	key := spool.Key{
		Persona: "movie-4k", Route: "/api/v3/movie", Query: "sort=id",
		Scope: "user:1", Revision: 1, Representation: spoolRepresentation, Epoch: 1,
	}
	runtime.GC()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	meta, err := s.GetOrBuild(t.Context(), key, build)
	if err != nil {
		t.Fatal(err)
	}
	first := time.Since(start)
	runtime.GC()
	var after runtime.MemStats
	runtime.ReadMemStats(&after)
	if first > 1500*time.Millisecond {
		t.Fatalf("first 10k dump = %v, want <=1.5s", first)
	}
	if heap := int64(after.HeapAlloc) - int64(before.HeapAlloc); heap > 50<<20 {
		t.Fatalf("first dump extra heap = %d bytes, want <=50MiB", heap)
	}
	// Repeat poll 10s later in spirit: revision key hits, no build,
	// first byte fast, chunks bounded by the serve buffer.
	var firstByte atomic.Int64
	maxChunk := 0
	var mu sync.Mutex
	writer := &probeWriter{onFirst: func() { firstByte.Store(int64(time.Since(start))) }, mu: &mu, maxChunk: &maxChunk}
	start = time.Now()
	if _, err := s.GetOrBuild(t.Context(), key, build); err != nil {
		t.Fatal(err)
	}
	if got := builds.Load(); got != 1 {
		t.Fatalf("repeat poll rebuilt: builds = %d, want 1 (revision lookup only)", got)
	}
	var buf bytes.Buffer
	if _, _, err := s.Serve(t.Context(), meta, false, "", writer); err != nil {
		t.Fatal(err)
	}
	_ = buf
	if d := time.Duration(firstByte.Load()); d == 0 || d > 10*time.Millisecond {
		t.Fatalf("repeat first byte = %v, want <=10ms", d)
	}
	mu.Lock()
	mc := maxChunk
	mu.Unlock()
	if mc > spool.ServeBufferBytes {
		t.Fatalf("serve chunk = %d bytes, over the %d-byte streaming bound", mc, spool.ServeBufferBytes)
	}
}

type probeWriter struct {
	onFirst  func()
	mu       *sync.Mutex
	maxChunk *int
	once     sync.Once
}

func (w *probeWriter) Write(p []byte) (int, error) {
	w.once.Do(w.onFirst)
	w.mu.Lock()
	if len(p) > *w.maxChunk {
		*w.maxChunk = len(p)
	}
	w.mu.Unlock()
	return len(p), nil
}

func TestCompatAC019ThrottledCollection(t *testing.T) {
	// Evidenced partial: writer/WAL/checkpoint measurements under
	// real imports on the eligible production profile are HZN-010
	// and remain blocked. Reachable here: a throttled/disconnected
	// serve holds no snapshot — real writes complete while the
	// socket is stalled, and cancellation releases the serve.
	w := newPersonaWorld(t)
	movie := w.add(t, "movie-4k", "tmdb:603", "movie", "Example")
	for i := range 40 {
		w.seedFile(t, movie.Slot.ID, strings.Repeat("f", 3)+string(rune('a'+i%26))+fileSuffix(i), int64(100+i))
	}
	s, err := spool.NewStore(t.TempDir(), 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	scope := compat.SpoolScope(streamAuthority(1, 7))
	key := spoolKeyFor(t, w, "movie-4k", scope)
	key.Epoch = 1
	var builds atomic.Int64
	meta, err := s.GetOrBuild(t.Context(), key, spoolBuildFunc(w, "movie-4k", &builds))
	if err != nil {
		t.Fatal(err)
	}

	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	writer := &stallWriter{entered: entered, release: release}
	ctx, cancel := context.WithCancel(t.Context())
	serveErr := make(chan error, 1)
	go func() {
		_, _, err := s.Serve(ctx, meta, false, "", writer)
		serveErr <- err
	}()
	<-entered // socket stalled mid-body

	// Real write progress while the response is stalled: a bumped
	// represented write completes; the stalled serve held neither
	// the writer lock nor a snapshot.
	writeDone := make(chan error, 1)
	go func() {
		writeDone <- w.run(t.Context(), func(q *storedb.Queries) error {
			return collection.BumpRepresentedRevision(t.Context(), q)
		})
	}()
	select {
	case err := <-writeDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("writer blocked behind stalled collection serve")
	}

	cancel()
	close(release)
	if err := <-serveErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled serve err = %v, want context.canceled", err)
	}
	if writer.bytes == 0 {
		t.Fatal("stalled serve wrote nothing before stalling")
	}
	// Snapshot consistency: the pre-bump spool still serves its own
	// revision's body whole; the new revision builds separately.
	if got := serveSpoolAll(t, s, meta); !bytes.Contains(got, []byte("Example")) {
		t.Fatalf("post-cancel serve of snapshot revision = %q", got[:min(len(got), 80)])
	}
}

func fileSuffix(i int) string {
	return string(rune('0'+i/10)) + string(rune('0'+i%10)) + ".mkv"
}

type stallWriter struct {
	entered chan struct{}
	release chan struct{}
	bytes   int64
	once    sync.Once
}

func (w *stallWriter) Write(p []byte) (int, error) {
	w.once.Do(func() { w.entered <- struct{}{} })
	<-w.release
	w.bytes += int64(len(p))
	return len(p), nil
}

func TestCompatSpoolWireRefusalAfterAuth(t *testing.T) {
	w := newPersonaWorld(t)
	svc, err := compat.NewService()
	if err != nil {
		t.Fatal(err)
	}
	// Evidenced blocker: no manifest record is a settled
	// collection record (HZN-001); dispatch refuses at 503 rather
	// than guessing a collection DTO/route/validator. The spool
	// core above is the service-level implementation.
	for _, rec := range svc.Records() {
		if rec.Collection {
			t.Fatalf("manifest unexpectedly settles a collection record: %s %s", rec.Method, rec.Path)
		}
		if rec.AdvertisedVersion != "" {
			t.Fatalf("record %s/%s advertises %q while HZN-001 is open", rec.Method, rec.Path, rec.AdvertisedVersion)
		}
	}
	_, raw := issue(t, w.db, "owner", "admin")
	a, err := verify(t, w.db, raw)
	if err != nil {
		t.Fatal(err)
	}
	records := svc.Resolve("GET", "/api/v3/movie")
	var refusal error
	if err := w.run(t.Context(), func(q *storedb.Queries) error {
		refusal = svc.SpoolWireRefusal(t.Context(), q, a, records)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(refusal, compat.ErrWireBlocked) {
		t.Fatalf("valid authority refusal = %v, want wire-blocked (HZN-001)", refusal)
	}
}
