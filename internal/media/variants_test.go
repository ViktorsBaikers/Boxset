package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/child"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

type artworkSourceFixture struct {
	calls atomic.Int64
	data  []byte
	err   error
	after func()
}

func (f *artworkSourceFixture) Artwork(context.Context, Kind, SourceCandidate) ([]byte, error) {
	f.calls.Add(1)
	if f.after != nil {
		f.after()
	}
	return f.data, f.err
}

type batchFixture struct {
	calls   atomic.Int64
	err     error
	codec   Codec
	after   func()
	attempt child.AttemptID
	encode  func(kind Kind, widths []uint32) Batch
}

func (f *batchFixture) Encode(_ context.Context, source io.Reader, kind Kind, attempt child.AttemptID) (Batch, error) {
	f.calls.Add(1)
	f.attempt = attempt
	data, err := io.ReadAll(source)
	if err != nil {
		return Batch{}, err
	}
	if f.after != nil {
		f.after()
	}
	if f.err != nil {
		return Batch{}, f.err
	}
	if f.encode != nil {
		return f.encode(kind, kind.widths()), nil
	}
	batch := Batch{AttemptID: attempt, Kind: kind, SourceSHA256: sha256.Sum256(data)}
	for _, width := range kind.widths() {
		codec := f.codec
		if codec == 0 {
			codec = CodecAVIF
		}
		bytes := []byte{byte(codec), byte(width >> 8), byte(width)}
		bytes = append(bytes, data...)
		sum := sha256.Sum256(bytes)
		batch.Variants = append(batch.Variants, Variant{
			Width: width, Height: width + 1, Codec: codec, Bytes: bytes, SHA256: sum,
		})
	}
	return batch, nil
}

type artworkWorld struct {
	t       *testing.T
	dir     string
	dbPath  string
	db      *store.DB
	pub     *Publisher
	source  *artworkSourceFixture
	encoder *batchFixture
	rights  *rightsFixture
}

func newArtworkWorld(t *testing.T, data []byte) *artworkWorld {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "boxset.db")
	db, err := store.Open(t.Context(), dbPath, store.Options{})
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `INSERT INTO title
			(id, metadata_id, kind, name, metadata_state, poster_path)
			VALUES (1, 'tmdb:603', 'movie', 'The Matrix', 'known', '/matrix.jpg')`)
		return err
	}); err != nil {
		t.Fatalf("title: %v", err)
	}
	rights := &rightsFixture{eligible: true, posterPath: "/matrix.jpg"}
	source := &artworkSourceFixture{data: data}
	encoder := &batchFixture{}
	pub, err := NewPublisher(db, filepath.Join(dir, "cache", "artwork"), "", rights, source, encoder)
	if err != nil {
		t.Fatalf("publisher: %v", err)
	}
	t.Cleanup(func() { _ = pub.Close() })
	return &artworkWorld{t: t, dir: dir, dbPath: dbPath, db: db, pub: pub, source: source, encoder: encoder, rights: rights}
}

func TestArtworkSourceIdentity(t *testing.T) {
	for _, tc := range []struct {
		kind  Kind
		width int
	}{
		{KindPoster, 500}, {KindBackdrop, 1280}, {KindStill, 300}, {KindProfile, 185}, {KindLogo, 400},
	} {
		if got := sourceWidth(tc.kind); got != tc.width {
			t.Errorf("%s source width = %d, want %d", KindName(tc.kind), got, tc.width)
		}
	}
	candidates := []SourceCandidate{
		{Provider: "anilist", ID: "anilist:1", Path: "/anilist.jpg", Width: 500},
		{Provider: "tvdb", ID: "tvdb:1", Path: "/tvdb.jpg", Width: 500},
		{Provider: "tmdb", ID: "tmdb:603", Path: "/matrix.jpg", Width: 500},
	}
	chosen, ok := chooseSource(KindPoster, candidates)
	if !ok || chosen.Provider != "tmdb" || chosen.Path != "/matrix.jpg" {
		t.Fatalf("preferred source = %+v, want the TMDB pre-sized poster", chosen)
	}
	if _, ok := chooseSource(KindPoster, []SourceCandidate{{Provider: "tmdb", ID: "tmdb:603", Path: "/original.jpg", Width: 2000}}); ok {
		t.Fatal("an unapproved provider width was selected")
	}
	if _, ok := chooseSource(KindPoster, []SourceCandidate{{Provider: "tmdb", ID: "tmdb:603", Path: "", Width: 500}}); ok {
		t.Fatal("an absent provider path was selected")
	}
	widths := KindBackdrop.widths()
	if len(widths) != 2 || widths[0] != 780 || widths[1] != 1280 {
		t.Fatalf("backdrop widths = %v, want 780 and 1280", widths)
	}
}

func TestArtworkPublication(t *testing.T) {
	w := newArtworkWorld(t, testJPEG(t))
	first, err := w.pub.Descriptor(t.Context(), 1, KindPoster)
	if err != nil {
		t.Fatalf("descriptor: %v", err)
	}
	if first.State != StateFinal || len(first.Variants) != 2 {
		t.Fatalf("descriptor = %+v, want two complete final variants", first)
	}
	if first.Source == nil || first.Source.Provider != "tmdb" || first.Source.ProviderID != "603" ||
		first.Source.AttributionText != "The Movie Database (TMDB)" {
		t.Fatalf("descriptor source = %+v", first.Source)
	}
	wantWidths := []uint32{200, 400}
	for i, variant := range first.Variants {
		if variant.Width != wantWidths[i] || variant.Codec != CodecAVIF || variant.RecipeVersion != RecipeVersion {
			t.Fatalf("variant %d = %+v", i, variant)
		}
		if len(variant.ContentSHA256) != 64 {
			t.Fatalf("variant %d digest = %q", i, variant.ContentSHA256)
		}
		image, err := w.pub.Serve(t.Context(), 1, KindPoster, variant.URL[len("/api/v1/artwork/1/poster/"):])
		if err != nil {
			t.Fatalf("serve variant %d: %v", i, err)
		}
		if image.ETag != `"`+variant.ContentSHA256+`"` || image.CacheControl != "private, max-age=31536000, immutable" {
			t.Fatalf("variant %d headers = %+v", i, image)
		}
		if image.ContentType != "image/avif" || len(image.Bytes) == 0 {
			t.Fatalf("variant %d type=%q bytes=%d", i, image.ContentType, len(image.Bytes))
		}
		sum := sha256.Sum256(image.Bytes)
		if got := hexDigest(sum); got != variant.ContentSHA256 {
			t.Fatalf("variant %d served digest %s, want %s", i, got, variant.ContentSHA256)
		}
	}
	oldURL := first.Variants[0].URL
	fetches, encodes := w.source.calls.Load(), w.encoder.calls.Load()
	second, err := w.pub.Descriptor(t.Context(), 1, KindPoster)
	if err != nil || second.Variants[0].URL != first.Variants[0].URL {
		t.Fatalf("repeat descriptor = %+v %v", second, err)
	}
	if w.source.calls.Load() != fetches || w.encoder.calls.Load() != encodes {
		t.Fatalf("repeat descriptor refetched or re-encoded: fetch %d->%d encode %d->%d",
			fetches, w.source.calls.Load(), encodes, w.encoder.calls.Load())
	}

	// A changed stored representation publishes a new immutable generation; the
	// old URL keeps its exact bytes.
	w.rights.posterPath = "/matrix-2.jpg"
	w.source.data = altJPEG(t)
	if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE title SET poster_path = '/matrix-2.jpg' WHERE id = 1`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	third, err := w.pub.Descriptor(t.Context(), 1, KindPoster)
	if err != nil {
		t.Fatalf("republished descriptor: %v", err)
	}
	if third.Variants[0].URL == oldURL {
		t.Fatalf("replacement reused the old URL %s", oldURL)
	}
	if _, err := w.pub.Serve(t.Context(), 1, KindPoster, oldURL[len("/api/v1/artwork/1/poster/"):]); err != nil {
		t.Fatalf("old immutable generation stopped serving: %v", err)
	}
	if third.Revision <= first.Revision || third.ClearEpoch != first.ClearEpoch {
		t.Fatalf("replacement revision %d/%d clear %d/%d", third.Revision, first.Revision, third.ClearEpoch, first.ClearEpoch)
	}
}

func TestArtworkFinalJPEGAndBackdropSizes(t *testing.T) {
	t.Run("final_jpeg_preserves_width_and_codec", func(t *testing.T) {
		w := newArtworkWorld(t, testJPEG(t))
		w.encoder.codec = CodecJPEG
		desc, err := w.pub.Descriptor(t.Context(), 1, KindPoster)
		if err != nil {
			t.Fatal(err)
		}
		if desc.State != StateFinal || len(desc.Variants) != 2 {
			t.Fatalf("jpeg descriptor = %+v", desc)
		}
		for i, variant := range desc.Variants {
			want := []uint32{200, 400}[i]
			if variant.Width != want || variant.Codec != CodecJPEG || !strings.HasSuffix(variant.URL, ".jpg") {
				t.Fatalf("jpeg variant %d = %+v", i, variant)
			}
			image, err := w.pub.Serve(t.Context(), 1, KindPoster, variant.URL[len("/api/v1/artwork/1/poster/"):])
			if err != nil || image.ContentType != "image/jpeg" {
				t.Fatalf("jpeg image %d = %+v %v", i, image, err)
			}
		}
	})

	t.Run("backdrop_not_fabricated_from_poster_path", func(t *testing.T) {
		w := newArtworkWorld(t, testJPEG(t))
		desc, err := w.pub.Descriptor(t.Context(), 1, KindBackdrop)
		if err != nil || desc.State != StatePending || len(desc.Variants) != 0 {
			t.Fatalf("backdrop descriptor = %+v %v", desc, err)
		}
		if w.source.calls.Load() != 0 || w.encoder.calls.Load() != 0 {
			t.Fatalf("a backdrop was fabricated: fetch=%d encode=%d", w.source.calls.Load(), w.encoder.calls.Load())
		}
	})

	t.Run("backdrop_publishes_from_its_own_fact", func(t *testing.T) {
		w := newArtworkWorld(t, testJPEG(t))
		facts, err := w.pub.readSourceFacts(t.Context(), 1)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := sourceCandidate(KindBackdrop, facts); ok {
			t.Fatal("backdrop admitted without its own stored fact")
		}
		facts.BackdropPath = "/backdrop.jpg"
		candidate, ok := sourceCandidate(KindBackdrop, facts)
		if !ok || candidate.Provider != "tmdb" || candidate.Width != 1280 || candidate.Path != "/backdrop.jpg" {
			t.Fatalf("backdrop candidate = %+v ok %v", candidate, ok)
		}
		if _, ok := sourceCandidate(KindStill, facts); ok {
			t.Fatal("still admitted without any stored fact or tier")
		}
		desc, err := w.pub.publish(t.Context(), 1, KindBackdrop, facts, candidate)
		if err != nil {
			t.Fatal(err)
		}
		if desc.State != StateFinal || desc.Kind != KindBackdrop || desc.Source == nil || desc.Source.Provider != "tmdb" {
			t.Fatalf("backdrop descriptor = %+v", desc)
		}
		if len(desc.Variants) != 2 || desc.Variants[0].Width != 780 || desc.Variants[1].Width != 1280 {
			t.Fatalf("backdrop variants = %+v, want 780+1280", desc.Variants)
		}
		image, err := w.pub.Serve(t.Context(), 1, KindBackdrop, desc.Variants[1].URL[len("/api/v1/artwork/1/backdrop/"):])
		if err != nil || len(image.Bytes) == 0 {
			t.Fatalf("backdrop serve = %d bytes err %v", len(image.Bytes), err)
		}
		// Boundary: descriptor re-reads stay pending until a stored
		// backdrop fact exists — the published generation is withheld
		// rather than served as current-source proof, while its
		// immutable bytes above remain servable by exact URL.
		again, err := w.pub.Descriptor(t.Context(), 1, KindBackdrop)
		if err != nil || again.State != StatePending {
			t.Fatalf("backdrop re-read = %+v %v, want pending (no stored fact column yet)", again, err)
		}
	})
}

func TestArtworkConcurrentMiss(t *testing.T) {
	w := newArtworkWorld(t, testJPEG(t))
	const callers = 8
	var wg sync.WaitGroup
	results := make([]Descriptor, callers)
	errs := make([]error, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			results[index], errs[index] = w.pub.Descriptor(context.Background(), 1, KindPoster)
		}(i)
	}
	wg.Wait()
	if w.source.calls.Load() != 1 || w.encoder.calls.Load() != 1 {
		t.Fatalf("concurrent misses fetched %d and encoded %d times, want one each", w.source.calls.Load(), w.encoder.calls.Load())
	}
	for i := range results {
		if errs[i] != nil {
			t.Fatalf("caller %d: %v", i, errs[i])
		}
		if results[i].Variants[0].URL != results[0].Variants[0].URL {
			t.Fatalf("caller %d got a different generation: %s vs %s", i, results[i].Variants[0].URL, results[0].Variants[0].URL)
		}
	}
}

func TestArtworkTemporaryIdentity(t *testing.T) {
	w := newArtworkWorld(t, testJPEG(t))
	w.pub.Now = func() time.Time { return time.Unix(2000, 0) }
	w.pub.TemporaryTTL = time.Minute
	w.encoder.err = errors.New("encode unavailable")
	desc, err := w.pub.Descriptor(t.Context(), 1, KindPoster)
	if err != nil {
		t.Fatalf("descriptor: %v", err)
	}
	if desc.State != StateTemporary || len(desc.Variants) != 1 || desc.Variants[0].Codec != CodecJPEG {
		t.Fatalf("temporary descriptor = %+v", desc)
	}
	variant := desc.Variants[0]
	if !strings.Contains(variant.URL, "temp-") {
		t.Fatalf("temporary URL = %q", variant.URL)
	}
	image, err := w.pub.Serve(t.Context(), 1, KindPoster, variant.URL[len("/api/v1/artwork/1/poster/"):])
	if err != nil {
		t.Fatalf("serve temporary: %v", err)
	}
	if image.ContentType != "image/jpeg" || image.CacheControl != "private, max-age=60, must-revalidate" {
		t.Fatalf("temporary headers = %+v", image)
	}
	if len(image.Bytes) == 0 {
		t.Fatal("temporary JPEG has no bytes")
	}
	if image.ETag != `"`+variant.ContentSHA256+`"` {
		t.Fatalf("temporary ETag = %q, want its byte digest", image.ETag)
	}
	if got := hexDigest(sha256.Sum256(image.Bytes)); got != variant.ContentSHA256 {
		t.Fatalf("temporary digest = %s, want %s", got, variant.ContentSHA256)
	}
	// A missing temporary file is never reused without its bytes.
	relative := "temporary/1/poster/" + variant.ContentSHA256 + ".jpg"
	if err := os.Remove(filepath.Join(w.dir, "cache", "artwork", relative)); err != nil {
		t.Fatal(err)
	}
	calls := w.source.calls.Load()
	if _, err := w.pub.Descriptor(t.Context(), 1, KindPoster); err != nil {
		t.Fatalf("reissued temporary: %v", err)
	}
	if w.source.calls.Load() != calls+1 {
		t.Fatalf("a missing temporary was reused: source calls %d->%d", calls, w.source.calls.Load())
	}
	if _, err := os.Stat(filepath.Join(w.dir, "cache", "artwork", relative)); err != nil {
		t.Fatalf("reissued temporary file missing: %v", err)
	}
}

func TestArtworkCorruptBatch(t *testing.T) {
	sourceSum := func(data []byte) [32]byte { return sha256.Sum256(data) }
	for _, tc := range []struct {
		name  string
		stage string
		batch func(t *testing.T, w *artworkWorld) Batch
	}{
		{"wrong_count", "variant_count", func(t *testing.T, w *artworkWorld) Batch {
			return Batch{AttemptID: w.encoder.attempt, Kind: KindPoster, SourceSHA256: sourceSum(w.source.data),
				Variants: []Variant{{Width: 200, Height: 300, Codec: CodecAVIF, Bytes: []byte("x"), SHA256: sha256.Sum256([]byte("x"))}}}
		}},
		{"wrong_source_digest", "source_digest", func(t *testing.T, w *artworkWorld) Batch {
			return Batch{AttemptID: w.encoder.attempt, Kind: KindPoster, SourceSHA256: [32]byte{},
				Variants: []Variant{
					{Width: 200, Height: 300, Codec: CodecAVIF, Bytes: []byte("a"), SHA256: sha256.Sum256([]byte("a"))},
					{Width: 400, Height: 600, Codec: CodecAVIF, Bytes: []byte("b"), SHA256: sha256.Sum256([]byte("b"))},
				}}
		}},
		{"wrong_variant_digest", "variant_digest", func(t *testing.T, w *artworkWorld) Batch {
			sum := sha256.Sum256(w.source.data)
			return Batch{AttemptID: w.encoder.attempt, Kind: KindPoster, SourceSHA256: sourceSum(w.source.data),
				Variants: []Variant{
					{Width: 200, Height: 300, Codec: CodecAVIF, Bytes: []byte("a"), SHA256: sum},
					{Width: 400, Height: 600, Codec: CodecAVIF, Bytes: []byte("b"), SHA256: sum},
				}}
		}},
		{"wrong_kind", "batch_kind", func(t *testing.T, w *artworkWorld) Batch {
			sum := sha256.Sum256(w.source.data)
			return Batch{AttemptID: w.encoder.attempt, Kind: KindBackdrop, SourceSHA256: sourceSum(w.source.data),
				Variants: []Variant{{Width: 200, Height: 300, Codec: CodecAVIF, Bytes: []byte("a"), SHA256: sum}}}
		}},
		{"wrong_attempt", "batch_attempt", func(t *testing.T, w *artworkWorld) Batch {
			sum := sha256.Sum256(w.source.data)
			other := w.encoder.attempt
			other[0] ^= 0xff
			return Batch{AttemptID: other, Kind: KindPoster, SourceSHA256: sourceSum(w.source.data),
				Variants: []Variant{
					{Width: 200, Height: 300, Codec: CodecAVIF, Bytes: []byte("a"), SHA256: sum},
					{Width: 400, Height: 600, Codec: CodecAVIF, Bytes: []byte("b"), SHA256: sum},
				}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newArtworkWorld(t, testJPEG(t))
			w.encoder.encode = func(_ Kind, _ []uint32) Batch {
				return tc.batch(t, w)
			}
			_, err := w.pub.Descriptor(t.Context(), 1, KindPoster)
			var refusal *ArtworkError
			if !errors.As(err, &refusal) || refusal.Params["stage"] != tc.stage {
				t.Fatalf("corrupt batch error = %v, want stage %s", err, tc.stage)
			}
			if _, ok, readErr := w.pub.readCurrent(t.Context(), 1, KindPoster); readErr != nil || ok {
				t.Fatalf("corrupt batch became current: ok=%v err=%v", ok, readErr)
			}
		})
	}
}

func TestArtworkSameSourceReencode(t *testing.T) {
	w := newArtworkWorld(t, testJPEG(t))
	first, err := w.pub.Descriptor(t.Context(), 1, KindPoster)
	if err != nil {
		t.Fatal(err)
	}
	firstName := first.Variants[0].URL[len("/api/v1/artwork/1/poster/"):]
	firstImage, err := w.pub.Serve(t.Context(), 1, KindPoster, firstName)
	if err != nil {
		t.Fatal(err)
	}
	// A recipe/encoder change re-runs the same source bytes and produces
	// different output under a different immutable identity.
	w.encoder.encode = func(kind Kind, widths []uint32) Batch {
		batch := Batch{AttemptID: w.encoder.attempt, Kind: kind, SourceSHA256: sha256.Sum256(w.source.data)}
		for _, width := range widths {
			bytes := []byte{0xde, 0xad, byte(width >> 8), byte(width)}
			batch.Variants = append(batch.Variants, Variant{Width: width, Height: width,
				Codec: CodecAVIF, Bytes: bytes, SHA256: sha256.Sum256(bytes)})
		}
		return batch
	}
	if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `DELETE FROM artwork_current`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	second, err := w.pub.Descriptor(t.Context(), 1, KindPoster)
	if err != nil {
		t.Fatal(err)
	}
	if second.Variants[0].URL == first.Variants[0].URL || second.Variants[0].ContentSHA256 == first.Variants[0].ContentSHA256 {
		t.Fatalf("re-encode reused the old identity: %s vs %s", second.Variants[0].URL, first.Variants[0].URL)
	}
	old, err := w.pub.Serve(t.Context(), 1, KindPoster, first.Variants[0].URL[len("/api/v1/artwork/1/poster/"):])
	if err != nil || string(old.Bytes) != string(firstImage.Bytes) {
		t.Fatalf("old immutable URL changed bytes: %v", err)
	}
	secondImage, err := w.pub.Serve(t.Context(), 1, KindPoster, second.Variants[0].URL[len("/api/v1/artwork/1/poster/"):])
	if err != nil || string(secondImage.Bytes) == string(firstImage.Bytes) {
		t.Fatalf("new immutable URL did not serve new bytes: %v", err)
	}
}

func TestArtworkTemporaryExpiryAndPurge(t *testing.T) {
	w := newArtworkWorld(t, testJPEG(t))
	now := time.Unix(1000, 0)
	w.pub.Now = func() time.Time { return now }
	w.pub.TemporaryTTL = time.Second
	w.encoder.err = errors.New("encode unavailable")
	first, err := w.pub.Descriptor(t.Context(), 1, KindPoster)
	if err != nil || first.State != StateTemporary {
		t.Fatalf("first temporary = %+v %v", first, err)
	}
	firstDigest := first.Variants[0].ContentSHA256
	firstFile := filepath.Join(w.dir, "cache", "artwork", "temporary", "1", "poster", firstDigest+".jpg")
	if _, err := os.Stat(firstFile); err != nil {
		t.Fatalf("first temporary file: %v", err)
	}
	now = now.Add(2 * time.Second)
	w.source.data = altJPEG(t)
	second, err := w.pub.Descriptor(t.Context(), 1, KindPoster)
	if err != nil || second.State != StateTemporary {
		t.Fatalf("second temporary = %+v %v", second, err)
	}
	if second.Variants[0].ContentSHA256 == firstDigest {
		t.Fatal("the expired temporary was reused")
	}
	if _, err := os.Stat(firstFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired temporary file still exists: %v", err)
	}
	var rows int64
	if err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM artwork_temporary`).Scan(&rows)
	}); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("temporary rows = %d, want the one live identity", rows)
	}
	calls := w.source.calls.Load()
	if reused, err := w.pub.Descriptor(t.Context(), 1, KindPoster); err != nil || reused.Variants[0].ContentSHA256 != second.Variants[0].ContentSHA256 || w.source.calls.Load() != calls {
		t.Fatalf("live temporary was not reused: %+v %v calls %d->%d", reused, err, calls, w.source.calls.Load())
	}
	// Re-publishing the same bytes past the window refreshes one identity
	// instead of wedging on the primary key or deleting its own file.
	now = now.Add(2 * time.Second)
	reissued, err := w.pub.Descriptor(t.Context(), 1, KindPoster)
	if err != nil || reissued.State != StateTemporary || reissued.Variants[0].ContentSHA256 != second.Variants[0].ContentSHA256 {
		t.Fatalf("reissued temporary = %+v %v", reissued, err)
	}
	if _, err := w.pub.Serve(t.Context(), 1, KindPoster,
		reissued.Variants[0].URL[len("/api/v1/artwork/1/poster/"):]); err != nil {
		t.Fatalf("reissued temporary bytes missing: %v", err)
	}
}

func TestArtworkTransientReadError(t *testing.T) {
	w := newArtworkWorld(t, testJPEG(t))
	desc, err := w.pub.Descriptor(t.Context(), 1, KindPoster)
	if err != nil {
		t.Fatal(err)
	}
	relative := variantRelativePath(t, w, desc.Variants[0].ContentSHA256, 200)
	absolute := filepath.Join(w.dir, "cache", "artwork", relative)
	if err := os.Remove(absolute); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(absolute, 0o700); err != nil {
		t.Fatal(err)
	}
	calls := w.encoder.calls.Load()
	if _, err := w.pub.Descriptor(t.Context(), 1, KindPoster); err == nil {
		t.Fatal("a transient read failure was treated as a republishable miss")
	}
	if w.encoder.calls.Load() != calls {
		t.Fatalf("transient read error refetched: encode %d->%d", calls, w.encoder.calls.Load())
	}
}

func TestArtworkProviderRefusal(t *testing.T) {
	w := newArtworkWorld(t, testJPEG(t))
	if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE title SET metadata_id = 'tvdb:1' WHERE id = 1`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	desc, err := w.pub.Descriptor(t.Context(), 1, KindPoster)
	if err != nil {
		t.Fatal(err)
	}
	if desc.State != StatePending || len(desc.Variants) != 0 || desc.Source != nil {
		t.Fatalf("unimplemented provider descriptor = %+v", desc)
	}
	if w.source.calls.Load() != 0 || w.encoder.calls.Load() != 0 {
		t.Fatalf("unimplemented provider fetched=%d encoded=%d", w.source.calls.Load(), w.encoder.calls.Load())
	}
}

func TestArtworkServeClearEpoch(t *testing.T) {
	w := newArtworkWorld(t, testJPEG(t))
	final, err := w.pub.Descriptor(t.Context(), 1, KindPoster)
	if err != nil {
		t.Fatal(err)
	}
	finalName := final.Variants[0].URL[len("/api/v1/artwork/1/poster/"):]
	if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE artwork_clear_epoch SET epoch = epoch + 1 WHERE id = 1`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.pub.Serve(t.Context(), 1, KindPoster, finalName); err == nil {
		t.Fatal("a final URL served after its clear epoch advanced")
	}

	w.encoder.err = errors.New("encode unavailable")
	temp, err := w.pub.Descriptor(t.Context(), 1, KindPoster)
	if err != nil || temp.State != StateTemporary {
		t.Fatalf("temporary = %+v %v", temp, err)
	}
	tempName := temp.Variants[0].URL[len("/api/v1/artwork/1/poster/"):]
	if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE artwork_clear_epoch SET epoch = epoch + 1 WHERE id = 1`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.pub.Serve(t.Context(), 1, KindPoster, tempName); err == nil {
		t.Fatal("a temporary URL served after its clear epoch advanced")
	}
}

func TestArtworkClearThenRepublish(t *testing.T) {
	w := newArtworkWorld(t, testJPEG(t))
	first, err := w.pub.Descriptor(t.Context(), 1, KindPoster)
	if err != nil {
		t.Fatal(err)
	}
	// Clear removes the index and bytes, then advances the epoch.
	if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
		for _, statement := range []string{
			`DELETE FROM artwork_current`,
			`DELETE FROM artwork_variant`,
			`DELETE FROM artwork_generation`,
			`UPDATE artwork_clear_epoch SET epoch = epoch + 1, revision = revision + 1 WHERE id = 1`,
		} {
			if _, err := tx.ExecContext(t.Context(), statement); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(w.dir, "cache", "artwork", "generations")); err != nil {
		t.Fatal(err)
	}
	second, err := w.pub.Descriptor(t.Context(), 1, KindPoster)
	if err != nil || second.State != StateFinal {
		t.Fatalf("republished = %+v %v", second, err)
	}
	if second.Variants[0].URL == first.Variants[0].URL {
		t.Fatalf("clear reused the old immutable URL %s", first.Variants[0].URL)
	}
	if _, err := w.pub.Serve(t.Context(), 1, KindPoster,
		first.Variants[0].URL[len("/api/v1/artwork/1/poster/"):]); err == nil {
		t.Fatal("the pre-clear URL served after clear")
	}
	if _, err := w.pub.Serve(t.Context(), 1, KindPoster,
		second.Variants[0].URL[len("/api/v1/artwork/1/poster/"):]); err != nil {
		t.Fatalf("the republished URL did not serve: %v", err)
	}
}

func TestArtworkTamperedFinalBytes(t *testing.T) {
	w := newArtworkWorld(t, testJPEG(t))
	first, err := w.pub.Descriptor(t.Context(), 1, KindPoster)
	if err != nil {
		t.Fatal(err)
	}
	relative := variantRelativePath(t, w, first.Variants[0].ContentSHA256, 200)
	absolute := filepath.Join(w.dir, "cache", "artwork", relative)
	if err := os.WriteFile(absolute, []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := w.pub.Serve(t.Context(), 1, KindPoster,
		first.Variants[0].URL[len("/api/v1/artwork/1/poster/"):]); err == nil {
		t.Fatal("tampered bytes were served")
	}
	if _, err := w.pub.Descriptor(t.Context(), 1, KindPoster); err != nil {
		t.Fatalf("repair publication: %v", err)
	}
	if w.encoder.calls.Load() != 2 {
		t.Fatalf("tampered bytes were not republished: encodes=%d", w.encoder.calls.Load())
	}
	if data, err := os.ReadFile(absolute); err != nil || string(data) == "tampered" {
		t.Fatalf("tampered owned bytes were not repaired: %v", err)
	}
}

func variantRelativePath(t *testing.T, w *artworkWorld, digest string, width uint32) string {
	t.Helper()
	var relative string
	if err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT relative_path FROM artwork_variant
			WHERE content_sha256 = ? AND width = ?`, digest, width).Scan(&relative)
	}); err != nil {
		t.Fatal(err)
	}
	return relative
}

func altJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 3, 3))
	img.Set(1, 1, color.RGBA{B: 220, A: 255})
	var out bytes.Buffer
	if err := jpeg.Encode(&out, img, nil); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func hexDigest(sum [32]byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, 64)
	for i, b := range sum {
		out[i*2] = digits[b>>4]
		out[i*2+1] = digits[b&0x0f]
	}
	return string(out)
}
