package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/child"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/media"
	"github.com/ViktorsBaikers/Boxset/internal/metadata"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

type artworkSourceFake struct {
	calls atomic.Int64
	data  []byte
	err   error
}

func (f *artworkSourceFake) Artwork(context.Context, media.Kind, media.SourceCandidate) ([]byte, error) {
	f.calls.Add(1)
	return f.data, f.err
}

type artworkEncoderFake struct {
	calls atomic.Int64
	err   error
}

func (f *artworkEncoderFake) Encode(_ context.Context, source io.Reader, kind media.Kind, attempt child.AttemptID) (media.Batch, error) {
	f.calls.Add(1)
	data, err := io.ReadAll(source)
	if err != nil {
		return media.Batch{}, err
	}
	if f.err != nil {
		return media.Batch{}, f.err
	}
	batch := media.Batch{AttemptID: attempt, Kind: kind, SourceSHA256: sha256.Sum256(data)}
	widths := []uint32{200, 400}
	if kind == media.KindBackdrop {
		widths = []uint32{780, 1280}
	}
	for _, width := range widths {
		bytes := []byte{byte(width >> 8), byte(width)}
		bytes = append(bytes, data...)
		sum := sha256.Sum256(bytes)
		batch.Variants = append(batch.Variants, media.Variant{
			Width: width, Height: width, Codec: media.CodecAVIF, Bytes: bytes, SHA256: sum,
		})
	}
	return batch, nil
}

// artworkInstallation composes a private publisher over the signed-in store.
func artworkInstallation(t *testing.T) (*installation, *http.Cookie, *media.Publisher, *posterRightsFixture, *artworkSourceFake, *artworkEncoderFake) {
	t.Helper()
	in, cookie := signedIn(t, "")
	if err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `INSERT INTO title
			(id, metadata_id, kind, name, metadata_state, poster_path)
			VALUES (1, 'tmdb:603', 'movie', 'The Matrix', 'known', '/matrix.jpg')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	rights := &posterRightsFixture{}
	rights.eligible.Store(true)
	source := &artworkSourceFake{data: testServerJPEG(t)}
	encoder := &artworkEncoderFake{}
	cacheRoot := filepath.Join(filepath.Dir(in.path), "cache", "artwork")
	publisher, err := media.NewPublisher(in.db, cacheRoot, "", rights, source, encoder)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = publisher.Close() })
	backend := *in.s.backend.Load()
	backend.Artwork = publisher
	in.s.Attach(backend)
	return in, cookie, publisher, rights, source, encoder
}

func TestArtworkHTTP(t *testing.T) {
	in, cookie, _, rights, source, encoder := artworkInstallation(t)
	signed := func(method, target string, header ...string) *http.Response {
		t.Helper()
		w := request(in.h, method, target, "", append([]string{"Cookie", cookie.Name + "=" + cookie.Value}, header...)...)
		return w.Result()
	}
	descriptor := signed(http.MethodGet, "/api/v1/artwork/1/poster")
	if descriptor.StatusCode != http.StatusOK {
		t.Fatalf("descriptor = %d", descriptor.StatusCode)
	}
	var body struct {
		TitleID   string   `json:"titleId"`
		Kind      string   `json:"kind"`
		State     string   `json:"state"`
		Revision  string   `json:"revision"`
		Thumbhash string   `json:"thumbhash"`
		Fill      []uint32 `json:"fill"`
		Ink       []uint32 `json:"ink"`
		Variants  []struct {
			Width         uint32 `json:"width"`
			Codec         string `json:"codec"`
			ContentSHA256 string `json:"contentSha256"`
			URL           string `json:"url"`
		} `json:"variants"`
	}
	if err := json.NewDecoder(descriptor.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body.State != "final" || body.TitleID != "1" || body.Kind != "poster" || len(body.Variants) != 2 ||
		body.Variants[0].Codec != "avif" || body.Variants[0].Width != 200 || body.Variants[1].Width != 400 {
		t.Fatalf("descriptor = %+v", body)
	}
	if body.Thumbhash == "" || len(body.Fill) != 3 || len(body.Ink) != 3 {
		t.Fatalf("descriptor evidence = thumbhash %q fill %v ink %v", body.Thumbhash, body.Fill, body.Ink)
	}
	if source.calls.Load() != 1 || encoder.calls.Load() != 1 {
		t.Fatalf("descriptor fetch=%d encode=%d, want one", source.calls.Load(), encoder.calls.Load())
	}

	final := signed(http.MethodGet, body.Variants[0].URL)
	if final.StatusCode != http.StatusOK || final.Header.Get("Content-Type") != "image/avif" {
		t.Fatalf("final image = %d %q", final.StatusCode, final.Header.Get("Content-Type"))
	}
	if got := final.Header.Get("Cache-Control"); got != "private, max-age=31536000, immutable" {
		t.Fatalf("final Cache-Control = %q", got)
	}
	etag := final.Header.Get("ETag")
	if etag != `"`+body.Variants[0].ContentSHA256+`"` {
		t.Fatalf("final ETag = %q", etag)
	}
	head := signed(http.MethodHead, body.Variants[0].URL)
	if head.StatusCode != http.StatusOK || head.Header.Get("Content-Type") != "image/avif" {
		t.Fatalf("HEAD image = %d %q", head.StatusCode, head.Header.Get("Content-Type"))
	}
	conditional := signed(http.MethodGet, body.Variants[0].URL, "If-None-Match", etag)
	if conditional.StatusCode != http.StatusNotModified {
		t.Fatalf("conditional image = %d, want 304", conditional.StatusCode)
	}
	if source.calls.Load() != 1 || encoder.calls.Load() != 1 {
		t.Fatalf("conditional refetched: fetch=%d encode=%d", source.calls.Load(), encoder.calls.Load())
	}

	anonymous := request(in.h, http.MethodGet, body.Variants[0].URL, "")
	if anonymous.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous image = %d, want 401", anonymous.Code)
	}
	if source.calls.Load() != 1 {
		t.Fatalf("anonymous request reached the source: %d", source.calls.Load())
	}

	backdrop := signed(http.MethodGet, "/api/v1/artwork/1/backdrop")
	if backdrop.StatusCode != http.StatusOK {
		t.Fatalf("backdrop descriptor = %d, want the pending truth", backdrop.StatusCode)
	}
	var backdropBody struct {
		Kind     string `json:"kind"`
		State    string `json:"state"`
		Variants []struct {
			Width uint32 `json:"width"`
		} `json:"variants"`
	}
	if err := json.NewDecoder(backdrop.Body).Decode(&backdropBody); err != nil {
		t.Fatal(err)
	}
	// No stored backdrop fact exists in this schema, so the descriptor is
	// pending with no variants — never a poster-derived fabrication.
	if backdropBody.State != "pending" || backdropBody.Kind != "backdrop" || len(backdropBody.Variants) != 0 {
		t.Fatalf("backdrop descriptor = %+v, want pending with no variants", backdropBody)
	}
	// Expiry blocks both a plain read and a conditional answer; the 304 path
	// never runs on an unauthorized representation.
	rights.eligible.Store(false)
	for _, header := range [][]string{nil, {"If-None-Match", etag}} {
		expired := signed(http.MethodGet, body.Variants[0].URL, header...)
		if expired.StatusCode != http.StatusNotFound {
			t.Fatalf("expired image = %d, want 404", expired.StatusCode)
		}
	}
	bad := signed(http.MethodGet, "/api/v1/artwork/1/nope/1-200.avif")
	if bad.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid kind = %d, want 400", bad.StatusCode)
	}
}

func TestArtworkSourceRefusal(t *testing.T) {
	var adapter artworkSource
	if _, err := adapter.Artwork(t.Context(), media.KindBackdrop, media.SourceCandidate{Provider: "tmdb"}); err == nil {
		t.Fatal("the poster-only provider admitted a backdrop")
	}
	if _, err := adapter.Artwork(t.Context(), media.KindPoster, media.SourceCandidate{Provider: "tvdb"}); err == nil {
		t.Fatal("the TMDB adapter admitted an unimplemented provider")
	}
}

func TestArtworkComposition(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	setup := auth.NewSetup(db, auth.NewHasher(), dir)
	if _, err := setup.Arm(ctx, ""); err != nil {
		t.Fatal(err)
	}
	effects, err := NewEffects(db, setup, ServeConfig{DataDir: dir, Version: "test"}, nil, testCurrent{})
	if err != nil {
		t.Fatalf("NewEffects: %v", err)
	}
	if effects.Artwork == nil {
		t.Fatal("the composition did not attach private artwork publication")
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO title (id, kind, name, metadata_state)
			VALUES (1, 'movie', 'No Source', 'known')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	desc, err := effects.Artwork.Descriptor(ctx, 1, media.KindPoster)
	if err != nil {
		t.Fatalf("descriptor over the real composition: %v", err)
	}
	if desc.TitleID != 1 || desc.State != media.StatePending || len(desc.Variants) != 0 {
		t.Fatalf("composition descriptor = %+v", desc)
	}
	if _, err := os.Stat(filepath.Join(dir, "cache", "artwork")); err != nil {
		t.Fatalf("owned artwork cache root missing: %v", err)
	}
}

func TestArtworkImageCacheControlTemporary(t *testing.T) {
	// The temporary JPEG is a different identity and a shorter cache window; it
	// is never labelled final.
	in, cookie, publisher, _, _, encoder := artworkInstallation(t)
	publisher.Now = func() time.Time { return time.Unix(3000, 0) }
	encoder.err = io.ErrUnexpectedEOF
	descriptor := request(in.h, http.MethodGet, "/api/v1/artwork/1/poster", "",
		"Cookie", cookie.Name+"="+cookie.Value)
	if descriptor.Code != http.StatusOK {
		t.Fatalf("temporary descriptor = %d", descriptor.Code)
	}
	var body struct {
		State    string `json:"state"`
		Variants []struct {
			Codec string `json:"codec"`
			URL   string `json:"url"`
		} `json:"variants"`
	}
	if err := json.NewDecoder(descriptor.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body.State != "temporary" || len(body.Variants) != 1 || body.Variants[0].Codec != "jpeg" ||
		!strings.Contains(body.Variants[0].URL, "temp-") {
		t.Fatalf("temporary descriptor = %+v", body)
	}
	image := request(in.h, http.MethodGet, body.Variants[0].URL, "",
		"Cookie", cookie.Name+"="+cookie.Value)
	if image.Code != http.StatusOK || image.Header().Get("Content-Type") != "image/jpeg" ||
		image.Header().Get("Cache-Control") != "private, max-age=60, must-revalidate" {
		t.Fatalf("temporary image = %d type=%q cache=%q", image.Code,
			image.Header().Get("Content-Type"), image.Header().Get("Cache-Control"))
	}
	if len(image.Body.Bytes()) == 0 {
		t.Fatal("temporary image has no bytes")
	}
}

// jpegEncoderFake encodes one real JPEG variant so browser proof paints
// decodable pixels (the shared fake's AVIF-prefix bytes are not images).
type jpegEncoderFake struct{ data []byte }

func (f jpegEncoderFake) Encode(_ context.Context, source io.Reader, kind media.Kind, attempt child.AttemptID) (media.Batch, error) {
	data, err := io.ReadAll(source)
	if err != nil {
		return media.Batch{}, err
	}
	sum := sha256.Sum256(f.data)
	return media.Batch{
		AttemptID: attempt, Kind: kind, SourceSHA256: sha256.Sum256(data),
		Variants: []media.Variant{
			{Width: 200, Height: 200, Codec: media.CodecJPEG, Bytes: f.data, SHA256: sum},
			{Width: 400, Height: 400, Codec: media.CodecJPEG, Bytes: f.data, SHA256: sum},
		},
	}, nil
}

// TestArtworkBrowser is the T10 selector for AC-003/AC-005/AC-006 browser
// proof: the real production server and built SPA in Chromium. It runs
// only under BOXSET_ARTWORK_BROWSER=1 (the dev-run browser environment),
// so the ordinary suite stays hermetic; the inline Playwright script
// needs no spec file. It proves a final poster paints with visible TMDB
// attribution at fixed 2:3 geometry with no layout shift.
func TestArtworkBrowser(t *testing.T) {
	if os.Getenv("BOXSET_ARTWORK_BROWSER") != "1" {
		t.Skip("set BOXSET_ARTWORK_BROWSER=1 in the browser-proof environment")
	}
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	setup := auth.NewSetup(db, auth.NewHasher(), dir)
	if _, err := setup.Arm(ctx, "synthetic-artwork-browser-token"); err != nil {
		t.Fatal(err)
	}
	if _, err := setup.Create(ctx, auth.Verifier("synthetic-artwork-browser-token"), "owner", "correct horse battery staple"); err != nil {
		t.Fatal(err)
	}
	owner := library.New(db)
	libraryID, err := owner.AddLibrary(ctx, library.LibrarySpec{
		Name:     "Movies",
		Defaults: library.LibraryDefaults{NamingLanguage: "en", SearchLanguage: "en", Profile: "HD-1080p"},
		Template: []library.TemplateSlot{{Key: "movie", Primary: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := owner.AddMembership(ctx, library.MembershipRequest{
		LibraryID: libraryID, MetadataID: "tmdb:603", Kind: "movie", Name: "The Matrix",
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE title SET poster_path = '/matrix.jpg' WHERE metadata_id = 'tmdb:603'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	rights := &posterRightsFixture{}
	rights.eligible.Store(true)
	publisher, err := media.NewPublisher(db, filepath.Join(dir, "cache", "artwork"), "", rights, &artworkSourceFake{data: testServerJPEG(t)}, jpegEncoderFake{data: testServerJPEG(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = publisher.Close() })
	s, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	s.Attach(Backend{
		Setup: setup, DB: db, Library: owner, Artwork: publisher,
		Metadata:      metadata.NewClient(db, nil, secret.New(db, dir), metadata.Config{}),
		SchemaVersion: store.SchemaVersion, RestoreEpoch: 1,
		Version: "test", LocalBypass: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")},
	})
	s.SetState(Ready)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = s.Serve(ln) }()
	t.Cleanup(func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.Shutdown(shutdownCtx)
	})

	runCtx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "bun", "-e", `
import assert from 'node:assert/strict';
import { chromium } from 'playwright';
const browser = await chromium.launch({ headless: true });
try {
  const page = await browser.newPage();
  await page.goto(process.env.S5_DEV_URL + 'library');
  const img = page.locator('img[src*="/artwork/1/poster/"]').first();
  await page.waitForFunction((sel) => { const el = document.querySelector(sel); return el && el.complete && el.naturalWidth > 0; }, 'img[src*="/artwork/1/poster/"]', { timeout: 30000 });
  const natural = await img.evaluate((el) => el.naturalWidth);
  assert.ok(natural > 0, 'final poster did not paint');
  const box = await img.boundingBox();
  assert.ok(box && box.width > 0, 'poster has no geometry');
  const ratio = box.height / box.width;
  assert.ok(ratio > 1.4 && ratio < 1.6, 'poster geometry shifted: ratio ' + ratio);
  const caption = await page.locator('figcaption').first().innerText();
  assert.ok(caption.includes('TMDB'), 'attribution missing: ' + caption);
  console.log('ARTWORK-BROWSER-PASS natural=' + natural + ' ratio=' + ratio.toFixed(2));
} finally {
  await browser.close();
}
`)
	cmd.Dir = filepath.Join("..", "..", "web")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	cmd.Env = append(os.Environ(), "S5_DEV_URL=http://"+ln.Addr().String()+"/")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("artwork browser: %v\n%s", err, output)
	}
	if !strings.Contains(string(output), "ARTWORK-BROWSER-PASS") {
		t.Fatalf("artwork browser output lacks pass marker:\n%s", output)
	}
	t.Logf("ARTWORK-BROWSER-PASS %s", strings.TrimSpace(strings.Split(string(output), "ARTWORK-BROWSER-PASS")[1]))
}
