package spool_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/compat/spool"
)

func testKey() spool.Key {
	return spool.Key{
		Persona: "movie-4k", Route: "/api/v3/movie", Query: "b=2&a=1",
		Scope: "user:1:key:1:role:admin:scope:admin:perm:3", Revision: 7,
		Representation: "movie-v3-collection-1", Epoch: 1,
	}
}

func buildBody(body string) spool.BuildFunc {
	return func(_ context.Context, w io.Writer) error {
		_, err := io.WriteString(w, body)
		return err
	}
}

func serveAll(t *testing.T, s *spool.Store, meta spool.Meta, gzipOK bool) []byte {
	t.Helper()
	var buf bytes.Buffer
	notModified, _, err := s.Serve(t.Context(), meta, gzipOK, "", &buf)
	if err != nil {
		t.Fatal(err)
	}
	if notModified {
		t.Fatal("unexpected 304 on unconditional serve")
	}
	return buf.Bytes()
}

func TestSpoolKeyIdentity(t *testing.T) {
	// Equivalent keys share one build: persona case and query order
	// normalize away; filename is a hash, never raw input.
	a := testKey()
	b := testKey()
	b.Persona = "MOVIE-4K"
	norm, err := spool.NormalizeQuery("a=1&b=2")
	if err != nil {
		t.Fatal(err)
	}
	b.Query = norm
	av, err := a.Validate()
	if err != nil {
		t.Fatal(err)
	}
	bv, err := b.Validate()
	if err != nil {
		t.Fatal(err)
	}
	if av.Hash() != bv.Hash() {
		t.Fatalf("equivalent keys hash differs: %s vs %s", av.Hash(), bv.Hash())
	}
	if strings.Contains(av.Hash(), "movie") {
		t.Fatalf("hash leaks raw persona: %s", av.Hash())
	}
	// Any identity component changing changes the key.
	for name, mutate := range map[string]func(*spool.Key){
		"persona":        func(k *spool.Key) { k.Persona = "movie-1080p" },
		"route":          func(k *spool.Key) { k.Route = "/api/v3/series" },
		"query":          func(k *spool.Key) { k.Query = "a=1" },
		"scope":          func(k *spool.Key) { k.Scope = "user:2" },
		"revision":       func(k *spool.Key) { k.Revision++ },
		"representation": func(k *spool.Key) { k.Representation = "other-2" },
		"epoch":          func(k *spool.Key) { k.Epoch++ },
	} {
		c := testKey()
		mutate(&c)
		cv, err := c.Validate()
		if err != nil {
			t.Fatal(err)
		}
		if cv.Hash() == av.Hash() {
			t.Fatalf("%s change kept the same key", name)
		}
	}
	// Invalid parts refuse before any build.
	for name, mutate := range map[string]func(*spool.Key){
		"badpersona": func(k *spool.Key) { k.Persona = "bad persona!" },
		"emptyscope": func(k *spool.Key) { k.Scope = "" },
		"badquery":   func(k *spool.Key) { k.Query = "%zz" },
		"revzero":    func(k *spool.Key) { k.Revision = 0 },
	} {
		c := testKey()
		mutate(&c)
		if _, err := c.Validate(); !errors.Is(err, spool.ErrInvalidKey) {
			t.Fatalf("%s err = %v, want spool_invalid", name, err)
		}
	}
}

func TestSpoolServeEncodingsAndETag(t *testing.T) {
	dir := t.TempDir()
	s, err := spool.NewStore(dir, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	meta, err := s.GetOrBuild(t.Context(), testKey(), buildBody(`{"titles":[1,2,3]}`))
	if err != nil {
		t.Fatal(err)
	}
	if meta.ETag == "" || strings.HasPrefix(meta.ETag, "W/") {
		t.Fatalf("etag = %q, want strong validator", meta.ETag)
	}
	if plain := serveAll(t, s, meta, false); string(plain) != `{"titles":[1,2,3]}` {
		t.Fatalf("identity serve = %q", plain)
	}
	gz := serveAll(t, s, meta, true)
	if len(gz) == 0 || gz[0] != 0x1f {
		t.Fatalf("gzip serve = %d bytes, want gzip stream", len(gz))
	}
	// Conditional serve: matching strong ETag is a 304 with no body;
	// a stale one serves the body.
	var buf bytes.Buffer
	notModified, written, err := s.Serve(t.Context(), meta, true, meta.ETag, &buf)
	if err != nil || !notModified || written != 0 || buf.Len() != 0 {
		t.Fatalf("matching etag serve = %v %d %v bytes %d, want clean 304", notModified, written, err, buf.Len())
	}
	notModified, _, err = s.Serve(t.Context(), meta, true, `"stale"`, &buf)
	if err != nil || notModified {
		t.Fatalf("stale etag serve = %v %v, want body", notModified, err)
	}
	// Metadata is atomic on disk beside the payload, hash-named.
	onDisk, err := s.ReadMeta(meta.Hash)
	if err != nil {
		t.Fatal(err)
	}
	if onDisk.ETag != meta.ETag || onDisk.PlainBytes != meta.PlainBytes {
		t.Fatalf("disk meta = %+v, want %+v", onDisk, meta)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.Contains(e.Name(), "movie") || strings.Contains(e.Name(), "tmp") {
			t.Fatalf("spool dir holds raw/temp entry %q", e.Name())
		}
	}
	// Corrupt: payload removed under live metadata refuses.
	if err := os.Remove(filepath.Join(dir, meta.Hash+".gz")); err != nil {
		t.Fatal(err)
	}
	var sink bytes.Buffer
	if _, _, err := s.Serve(t.Context(), meta, true, "", &sink); !errors.Is(err, spool.ErrSpoolCorrupt) {
		t.Fatalf("corrupt serve err = %v, want spool_corrupt", err)
	}
}

func TestSpoolConcurrentMissSingleflight(t *testing.T) {
	s, err := spool.NewStore(t.TempDir(), 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	var builds atomic.Int64
	release := make(chan struct{})
	build := func(ctx context.Context, w io.Writer) error {
		builds.Add(1)
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
		_, err := io.WriteString(w, "shared-body")
		return err
	}
	const callers = 16
	var wg sync.WaitGroup
	metas := make([]spool.Meta, callers)
	errs := make([]error, callers)
	for i := range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			metas[i], errs[i] = s.GetOrBuild(t.Context(), testKey(), build)
		}()
	}
	deadline := time.Now().Add(5 * time.Second)
	for builds.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond) // let every caller join the flight
	close(release)
	wg.Wait()
	for i := range callers {
		if errs[i] != nil {
			t.Fatalf("caller %d err = %v", i, errs[i])
		}
		if metas[i].Hash != metas[0].Hash || metas[i].ETag != metas[0].ETag {
			t.Fatalf("caller %d meta = %+v, want shared %+v", i, metas[i], metas[0])
		}
	}
	if got := builds.Load(); got != 1 {
		t.Fatalf("builds = %d, want exactly 1 shared build", got)
	}
	// A distinct key builds independently, exactly once more.
	other := testKey()
	other.Revision++
	if _, err := s.GetOrBuild(t.Context(), other, buildBody("other-body")); err != nil {
		t.Fatal(err)
	}
	if got := s.Len(); got != 2 {
		t.Fatalf("entries = %d, want 2", got)
	}
}

func TestSpoolLRUCapAndOversize(t *testing.T) {
	s, err := spool.NewStore(t.TempDir(), 1024, 1)
	if err != nil {
		t.Fatal(err)
	}
	// Random-ish incompressible bodies so gzip size tracks input.
	body := func(seed int64) string {
		r := rand.New(rand.NewPCG(uint64(seed), uint64(seed)^0x9e3779b9))
		buf := make([]byte, 400)
		for i := range buf {
			buf[i] = byte(r.IntN(256))
		}
		return string(buf)
	}
	for i := int64(1); i <= 4; i++ {
		k := testKey()
		k.Revision = i
		if _, err := s.GetOrBuild(t.Context(), k, buildBody(body(i))); err != nil {
			t.Fatal(err)
		}
	}
	if got := s.TotalBytes(); got > 1024 {
		t.Fatalf("spool total = %d, over the 1024-byte cap", got)
	}
	if _, ok, err := s.Lookup(firstKey(1)); err != nil || ok {
		t.Fatalf("least-recent entry rev1 lookup ok=%v err=%v, want evicted", ok, err)
	}
	// One entry larger than the whole cap refuses, publishes nothing.
	big := testKey()
	big.Revision = 99
	before := s.Len()
	r := rand.New(rand.NewPCG(99, 7))
	bigBody := make([]byte, 4096)
	for i := range bigBody {
		bigBody[i] = byte(r.IntN(256))
	}
	if _, err := s.GetOrBuild(t.Context(), big, buildBody(string(bigBody))); !errors.Is(err, spool.ErrEntryTooLarge) {
		t.Fatalf("oversize err = %v, want spool_too_large", err)
	}
	if s.Len() != before {
		t.Fatalf("oversize published an entry: len %d -> %d", before, s.Len())
	}
}

func firstKey(rev int64) spool.Key {
	k := testKey()
	k.Revision = rev
	return k
}

func TestSpoolEpochClearDiscardsInFlight(t *testing.T) {
	dir := t.TempDir()
	s, err := spool.NewStore(dir, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	meta, err := s.GetOrBuild(t.Context(), testKey(), buildBody("epoch-one"))
	if err != nil {
		t.Fatal(err)
	}
	// A build still running when the epoch advances discards.
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	done := make(chan error, 1)
	next := testKey()
	next.Epoch = 1
	next.Revision = 8
	go func() {
		_, err := s.GetOrBuild(t.Context(), next, func(ctx context.Context, w io.Writer) error {
			started <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
			_, err := io.WriteString(w, "stale-build")
			return err
		})
		done <- err
	}()
	<-started
	s.ClearEpoch(2)
	close(release)
	if err := <-done; !errors.Is(err, spool.ErrStaleEpoch) {
		t.Fatalf("in-flight stale build err = %v, want spool_stale_epoch", err)
	}
	// Nothing from epoch 1 survives: lookup misses, files gone.
	if _, ok, _ := s.Lookup(testKey()); ok {
		t.Fatal("epoch-1 entry still lookup-able after clear")
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".gz") || strings.HasSuffix(e.Name(), ".json") {
			t.Fatalf("cleared spool left %q on disk", e.Name())
		}
	}
	if _, err := s.ReadMeta(meta.Hash); err == nil {
		t.Fatal("cleared meta still readable")
	}
	// The same key under the new epoch builds and serves fresh.
	k2 := testKey()
	k2.Epoch = 2
	fresh, err := s.GetOrBuild(t.Context(), k2, buildBody("epoch-two"))
	if err != nil {
		t.Fatal(err)
	}
	if got := serveAll(t, s, fresh, false); string(got) != "epoch-two" {
		t.Fatalf("post-restore serve = %q", got)
	}
}
