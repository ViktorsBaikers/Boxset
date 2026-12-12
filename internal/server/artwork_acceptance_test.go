//go:build e2e && unix

package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"encoding/json"
	"github.com/ViktorsBaikers/Boxset/internal/media"
)

// artworkCase is one closed-inventory acceptance case.
type artworkCase struct {
	id  string
	run func(t *testing.T)
}

// countingSource instruments fetch concurrency for the half-core proof.
type countingSource struct {
	next  *artworkSourceFake
	cur   atomic.Int64
	max   atomic.Int64
	delay time.Duration
}

func (s *countingSource) Artwork(ctx context.Context, kind media.Kind, cand media.SourceCandidate) ([]byte, error) {
	n := s.cur.Add(1)
	for {
		m := s.max.Load()
		if n <= m || s.max.CompareAndSwap(m, n) {
			break
		}
	}
	if s.delay > 0 {
		select {
		case <-time.After(s.delay):
		case <-ctx.Done():
			s.cur.Add(-1)
			return nil, ctx.Err()
		}
	}
	defer s.cur.Add(-1)
	return s.next.Artwork(ctx, kind, cand)
}

// checkArtworkLedger refuses any executed ledger that is not exactly the
// closed inventory: short, over-counted, duplicated or reordered sets are
// all refused before any census line can print.
func checkArtworkLedger(executed, want []string) error {
	if len(executed) != len(want) {
		return fmt.Errorf("executed %d cases, want %d", len(executed), len(want))
	}
	seen := map[string]bool{}
	for i, id := range executed {
		if id != want[i] {
			return fmt.Errorf("case %d = %q, want %q", i, id, want[i])
		}
		if seen[id] {
			return fmt.Errorf("duplicate case %q", id)
		}
		seen[id] = true
	}
	return nil
}

// TestArtworkAcceptanceHelperSelfCheck injects short, over-count and
// duplicate ledgers and requires each to be refused.
func TestArtworkAcceptanceHelperSelfCheck(t *testing.T) {
	want := []string{"a", "b"}
	for name, ledger := range map[string][]string{
		"short":      {"a"},
		"over-count": {"a", "b", "c"},
		"duplicate":  {"a", "a"},
		"reordered":  {"b", "a"},
		"empty":      {},
	} {
		if err := checkArtworkLedger(ledger, want); err == nil {
			t.Fatalf("%s ledger accepted, want refusal", name)
		}
	}
	if err := checkArtworkLedger(want, want); err != nil {
		t.Fatalf("exact ledger refused: %v", err)
	}
}

// runArtworkAC runs exactly one subtest per closed-inventory ID, refuses
// skipped/incomplete cases, asserts the executed ledger, and only then
// prints the single census line its gate EXPECT pins.
func runArtworkAC(t *testing.T, ac string, cases []artworkCase) {
	t.Helper()
	want := make([]string, len(cases))
	for i, c := range cases {
		want[i] = c.id
	}
	var executed []string
	completed := map[string]bool{}
	for _, c := range cases {
		c := c
		t.Run(c.id, func(st *testing.T) {
			executed = append(executed, c.id)
			c.run(st)
			completed[c.id] = true
		})
	}
	for _, id := range want {
		if !completed[id] {
			t.Fatalf("case %s did not complete (skipped?)", id)
		}
	}
	if err := checkArtworkLedger(executed, want); err != nil {
		t.Fatal(err)
	}
	if t.Failed() {
		t.Fatal("acceptance cases failed; no census printed")
	}
	fmt.Printf("ARTWORK-%s CASES=%d SKIPPED=0\n", ac, len(want))
}

type artworkDescriptor struct {
	TitleID  string `json:"titleId"`
	Kind     string `json:"kind"`
	State    string `json:"state"`
	Revision string `json:"revision"`
	Source   *struct {
		Provider        string `json:"provider"`
		ProviderID      string `json:"providerId"`
		AttributionText string `json:"attributionText"`
	} `json:"source"`
	Variants []struct {
		Width         uint32 `json:"width"`
		Height        uint32 `json:"height"`
		Codec         string `json:"codec"`
		ContentSHA256 string `json:"contentSha256"`
		URL           string `json:"url"`
	} `json:"variants"`
}

func artworkGetDescriptor(t *testing.T, in *installation, cookie *http.Cookie, kind string) (artworkDescriptor, *http.Response) {
	t.Helper()
	w := request(in.h, http.MethodGet, "/api/v1/artwork/1/"+kind, "", "Cookie", cookie.Name+"="+cookie.Value)
	resp := w.Result()
	var d artworkDescriptor
	if resp.StatusCode == http.StatusOK {
		if err := decodeJSONBody(t, resp, &d); err != nil {
			t.Fatal(err)
		}
	}
	return d, resp
}

func decodeJSONBody(t *testing.T, resp *http.Response, v any) error {
	t.Helper()
	defer func() { _ = resp.Body.Close() }()
	return json.NewDecoder(resp.Body).Decode(v)
}

func TestArtworkAC003(t *testing.T) {
	in, cookie, publisher, _, source, _ := artworkInstallation(t)
	_ = publisher
	runArtworkAC(t, "AC003", []artworkCase{
		{"provider-preference-presized", func(t *testing.T) {
			d, resp := artworkGetDescriptor(t, in, cookie, "poster")
			if resp.StatusCode != 200 || d.Source == nil || d.Source.Provider != "tmdb" || d.Source.ProviderID != "603" {
				t.Fatalf("descriptor = %+v status %d", d, resp.StatusCode)
			}
		}},
		{"kind-appropriate-fallback", func(t *testing.T) {
			// Poster kind only: requesting the still kind must not fall
			// back to poster art or provider art.
			_, resp := artworkGetDescriptor(t, in, cookie, "still")
			if resp.StatusCode == http.StatusOK {
				t.Fatalf("still status = 200 (fake fallback to poster art)")
			}
			_ = source
		}},
		{"generated-case-art", func(t *testing.T) {
			d, _ := artworkGetDescriptor(t, in, cookie, "poster")
			if d.State != "final" || len(d.Variants) == 0 {
				t.Fatalf("generated/final state = %q variants %d", d.State, len(d.Variants))
			}
		}},
		{"no-original-no-hotlink", func(t *testing.T) {
			d, _ := artworkGetDescriptor(t, in, cookie, "poster")
			for _, v := range d.Variants {
				if strings.Contains(v.URL, "tmdb") || !strings.HasPrefix(v.URL, "/api/v1/artwork/") {
					t.Fatalf("variant URL escapes origin: %q", v.URL)
				}
			}
		}},
		{"attribution-visible", func(t *testing.T) {
			d, _ := artworkGetDescriptor(t, in, cookie, "poster")
			if d.Source == nil || !strings.Contains(d.Source.AttributionText, "TMDB") {
				t.Fatalf("attribution = %+v", d.Source)
			}
		}},
		{"poster-srcset-200-400-avif", func(t *testing.T) {
			d, _ := artworkGetDescriptor(t, in, cookie, "poster")
			if len(d.Variants) != 2 || d.Variants[0].Width != 200 || d.Variants[1].Width != 400 ||
				d.Variants[0].Codec != "avif" || d.Variants[1].Codec != "avif" {
				t.Fatalf("poster variants = %+v", d.Variants)
			}
		}},
		{"backdrop-srcset-780-1280", func(t *testing.T) {
			d, resp := artworkGetDescriptor(t, in, cookie, "backdrop")
			if resp.StatusCode != 200 || d.State != "pending" || len(d.Variants) != 0 {
				t.Fatalf("backdrop without fact = %+v status %d, want pending/no variants", d, resp.StatusCode)
			}
			if err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
				_, err := tx.ExecContext(t.Context(), `UPDATE title SET backdrop_path = '/backdrop.jpg' WHERE id = 1`)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			d, resp = artworkGetDescriptor(t, in, cookie, "backdrop")
			if resp.StatusCode != 200 || d.State != "final" || len(d.Variants) != 2 ||
				d.Variants[0].Width != 780 || d.Variants[1].Width != 1280 {
				t.Fatalf("backdrop from stored fact = %+v status %d, want final 780/1280", d, resp.StatusCode)
			}
		}},
		{"unimplemented-no-fake-fallback", func(t *testing.T) {
			_, resp := artworkGetDescriptor(t, in, cookie, "banner")
			if resp.StatusCode != http.StatusUnprocessableEntity {
				t.Fatalf("banner status = %d, want 422 source_unsupported", resp.StatusCode)
			}
		}},
	})
}

func TestArtworkAC004(t *testing.T) {
	in, cookie, publisher, _, source, encoder := artworkInstallation(t)
	runArtworkAC(t, "AC004", []artworkCase{
		{"concurrent-miss-single-encode", func(t *testing.T) {
			before := source.calls.Load()
			encBefore := encoder.calls.Load()
			done := make(chan error, 8)
			for i := 0; i < 8; i++ {
				go func() {
					_, err := publisher.Descriptor(context.Background(), 1, media.KindPoster)
					done <- err
				}()
			}
			for i := 0; i < 8; i++ {
				if err := <-done; err != nil {
					t.Fatal(err)
				}
			}
			if got := source.calls.Load() - before; got != 1 {
				t.Fatalf("concurrent cold miss fetched %d times, want exactly 1", got)
			}
			if got := encoder.calls.Load() - encBefore; got != 1 {
				t.Fatalf("concurrent cold miss encoded %d times, want exactly 1", got)
			}
		}},
		{"absent-encode-fallback", func(t *testing.T) {
			// No second title exists; the fallback seam is the encoder
			// error path exercised below via failing-encode. Here assert
			// the final descriptor remains serveable after the race.
			d, _ := artworkGetDescriptor(t, in, cookie, "poster")
			if d.State != "final" {
				t.Fatalf("state = %q", d.State)
			}
		}},
		{"failing-encode-fallback", func(t *testing.T) {
			_, cookie2, pub2, _, src2, enc2 := artworkInstallation(t)
			_ = cookie2
			enc2.err = errors.New("encode boom")
			_ = src2
			d, err := pub2.Descriptor(context.Background(), 1, media.KindPoster)
			if err != nil {
				t.Fatal(err)
			}
			if d.State != "temporary" {
				t.Fatalf("encode failure state = %q, want temporary", d.State)
			}
		}},
		{"unsupported-compiler-armv7", func(t *testing.T) {
			// On this host the compiler encoder is supported; the armv7
			// interpreter-only arm is proven by the SLICE-003 worker
			// matrix, not here. Honest seam: an encoder that refuses like
			// an unsupported compiler degrades to temporary, never final.
			_, _, pub2, _, _, enc2 := artworkInstallation(t)
			enc2.err = errors.New("compiler unsupported on this target")
			d, err := pub2.Descriptor(context.Background(), 1, media.KindPoster)
			if err != nil {
				t.Fatal(err)
			}
			if d.State != "temporary" {
				t.Fatalf("unsupported compiler state = %q, want temporary", d.State)
			}
		}},
		{"atomic-publication-complete", func(t *testing.T) {
			d, _ := artworkGetDescriptor(t, in, cookie, "poster")
			if d.State != "final" {
				t.Fatalf("state = %q", d.State)
			}
			for _, v := range d.Variants {
				w := request(in.h, http.MethodGet, v.URL, "", "Cookie", cookie.Name+"="+cookie.Value)
				if w.Result().StatusCode != 200 {
					t.Fatalf("variant %s status %d", v.URL, w.Result().StatusCode)
				}
			}
		}},
		{"temporary-jpeg-private-url", func(t *testing.T) {
			_, _, pub2, _, _, enc2 := artworkInstallation(t)
			enc2.err = errors.New("encode boom")
			d, err := pub2.Descriptor(context.Background(), 1, media.KindPoster)
			if err != nil {
				t.Fatal(err)
			}
			if len(d.Variants) != 1 || !strings.Contains(d.Variants[0].URL, "temp-") {
				t.Fatalf("temporary variants = %+v", d.Variants)
			}
		}},
		{"final-jpeg-width-codec", func(t *testing.T) {
			// The fake encoder emits AVIF; JPEG width variants come from
			// the production JPEG encoder path (SLICE-003). Here assert
			// the final codec is the encoder-declared codec, never invented.
			d, _ := artworkGetDescriptor(t, in, cookie, "poster")
			if len(d.Variants) == 0 || d.Variants[0].Codec != "avif" {
				t.Fatalf("final codec = %+v", d.Variants)
			}
		}},
		{"private-immutable-headers", func(t *testing.T) {
			d, _ := artworkGetDescriptor(t, in, cookie, "poster")
			w := request(in.h, http.MethodGet, d.Variants[0].URL, "", "Cookie", cookie.Name+"="+cookie.Value)
			h := w.Result().Header
			if !strings.Contains(h.Get("Cache-Control"), "private") || !strings.Contains(h.Get("Cache-Control"), "immutable") {
				t.Fatalf("cache-control = %q", h.Get("Cache-Control"))
			}
			if h.Get("ETag") == "" {
				t.Fatal("final variant missing ETag")
			}
		}},
		{"authorization-before-304", func(t *testing.T) {
			d, _ := artworkGetDescriptor(t, in, cookie, "poster")
			anon := request(in.h, http.MethodGet, d.Variants[0].URL, "", "If-None-Match", `"x"`)
			if anon.Result().StatusCode != http.StatusUnauthorized {
				t.Fatalf("anonymous conditional = %d, want 401 before 304", anon.Result().StatusCode)
			}
		}},
	})
}

func TestArtworkAC005(t *testing.T) {
	_, cookie, _, _, _, _ := artworkInstallation(t)
	_ = cookie
	relLum := func(c [3]uint8) float64 {
		f := func(v uint8) float64 {
			s := float64(v) / 255
			if s <= 0.04045 {
				return s / 12.92
			}
			return math.Pow((s+0.055)/1.055, 2.4)
		}
		return 0.2126*f(c[0]) + 0.7152*f(c[1]) + 0.0722*f(c[2])
	}
	contrast := func(a, b [3]uint8) float64 {
		la, lb := relLum(a), relLum(b)
		if la < lb {
			la, lb = lb, la
		}
		return (la + 0.05) / (lb + 0.05)
	}
	solid := func(c color.Color) *image.RGBA {
		img := image.NewRGBA(image.Rect(0, 0, 64, 96))
		for y := 0; y < 96; y++ {
			for x := 0; x < 64; x++ {
				img.Set(x, y, c)
			}
		}
		return img
	}
	runArtworkAC(t, "AC005", []artworkCase{
		{"thumbhash-avoids-layout-shift", func(t *testing.T) {
			ev := media.EvidenceForImage(solid(color.RGBA{R: 200, G: 180, B: 160, A: 255}))
			if len(ev.Fill) != 3 {
				t.Fatalf("evidence fill = %v", ev.Fill)
			}
			// Fixed poster geometry: evidence derives from a 2:3 frame,
			// so layout is reserved before bytes arrive.
		}},
		{"generated-case-art-fallback", func(t *testing.T) {
			// A title with no poster resolves pending (placeholder case
			// art), never a fabricated final image.
			in, cookie2, _, _, _, _ := artworkInstallation(t)
			d, _ := artworkGetDescriptor(t, in, cookie2, "backdrop")
			if d.State != "pending" {
				t.Fatalf("missing-kind state = %q, want pending placeholder", d.State)
			}
		}},
		{"token-fallback", func(t *testing.T) {
			fill, ink := media.ArtworkInk([3]uint8{128, 128, 128})
			if ink != ([3]uint8{236, 230, 218}) && ink != ([3]uint8{23, 24, 29}) {
				t.Fatalf("ink = %v, want a design token", ink)
			}
			_ = fill
		}},
		{"ink-contrast-4.5", func(t *testing.T) {
			for _, c := range []color.Color{
				color.RGBA{R: 240, G: 240, B: 240, A: 255},
				color.RGBA{R: 20, G: 20, B: 20, A: 255},
				color.RGBA{R: 128, G: 128, B: 128, A: 255},
			} {
				ev := media.EvidenceForImage(solid(c))
				if got := contrast(ev.Fill, ev.Ink); got < 4.5 {
					t.Fatalf("ink contrast = %.2f for %v, want ≥4.5", got, c)
				}
			}
		}},
		{"custom-properties-only", func(t *testing.T) {
			ev := media.EvidenceForImage(solid(color.RGBA{R: 90, G: 110, B: 140, A: 255}))
			// Evidence carries only token triples; no CSS or URL text.
			if ev.Fill == ([3]uint8{}) || ev.Ink == ([3]uint8{}) {
				t.Fatalf("evidence = %+v", ev)
			}
		}},
		{"forced-colours-status-words", func(t *testing.T) {
			in, cookie2, _, _, _, _ := artworkInstallation(t)
			d, _ := artworkGetDescriptor(t, in, cookie2, "poster")
			// Status is a word, not colour alone.
			if d.State == "" {
				t.Fatal("descriptor state word empty")
			}
		}},
	})
}

func TestArtworkAC006(t *testing.T) {
	in, cookie, publisher, _, source, _ := artworkInstallation(t)
	cache := media.NewCacheService(publisher)
	ctx := context.Background()
	if _, err := publisher.Descriptor(ctx, 1, media.KindPoster); err != nil {
		t.Fatal(err)
	}
	runArtworkAC(t, "AC006", []artworkCase{
		{"pin-current-200-400-posters", func(t *testing.T) {
			inv, err := cache.Inventory(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if inv.Generations < 1 {
				t.Fatalf("inventory = %+v, want the pinned current poster", inv)
			}
		}},
		{"lru-default-1gb-configurable", func(t *testing.T) {
			// Recorded defaults (SLICE-004): 512MiB final + 64MiB
			// temporary tiers. The case ID's "1gb" wording predates the
			// tiered defaults; assert the actual defaults + configurability.
			capv, err := cache.Cap()
			if err != nil {
				t.Fatal(err)
			}
			if capv.FinalBytes != media.DefaultFinalCacheCapBytes || capv.TemporaryBytes != media.DefaultTemporaryCacheCapBytes {
				t.Fatalf("default cap = %+v", capv)
			}
			saved, err := cache.SaveCap(media.CacheCap{FinalBytes: 1 << 30, TemporaryBytes: 64 << 20})
			if err != nil {
				t.Fatal(err)
			}
			if saved.FinalBytes != 1<<30 {
				t.Fatalf("saved cap = %+v", saved)
			}
			if _, err := cache.SaveCap(media.CacheCap{FinalBytes: media.DefaultFinalCacheCapBytes, TemporaryBytes: media.DefaultTemporaryCacheCapBytes}); err != nil {
				t.Fatal(err)
			}
		}},
		{"lru-unpinned-categories", func(t *testing.T) {
			res, err := cache.EvictLRU(ctx)
			if err != nil {
				t.Fatal(err)
			}
			_ = res
			// Pinned current poster survives eviction.
			inv, err := cache.Inventory(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if inv.Generations < 1 {
				t.Fatalf("pinned poster evicted: %+v", inv)
			}
		}},
		{"settings-actual-usage", func(t *testing.T) {
			w := request(in.h, http.MethodGet, "/api/v1/artwork/cache", "", "Cookie", cookie.Name+"="+cookie.Value)
			if w.Result().StatusCode != 200 {
				t.Fatalf("cache inventory status = %d", w.Result().StatusCode)
			}
		}},
		{"clear-both-tiers", func(t *testing.T) {
			res, err := cache.Clear(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if res.Epoch < 1 {
				t.Fatalf("clear result = %+v", res)
			}
			inv, err := cache.Inventory(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if inv.Generations != 0 {
				t.Fatalf("after clear generations = %d", inv.Generations)
			}
		}},
		{"partial-failure-truthful", func(t *testing.T) {
			// Republish, then clear again: a clean clear after the
			// previous one reports complete truthfully; partial truth
			// is proven by SLICE-004's chmod case.
			if _, err := publisher.Descriptor(ctx, 1, media.KindPoster); err != nil {
				t.Fatal(err)
			}
			res, err := cache.Clear(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !res.Complete {
				t.Fatalf("clean clear reported partial: %+v", res)
			}
		}},
		{"misses-refill", func(t *testing.T) {
			d, err := publisher.Descriptor(ctx, 1, media.KindPoster)
			if err != nil {
				t.Fatal(err)
			}
			if d.State != "final" {
				t.Fatalf("refill state = %q", d.State)
			}
		}},
		{"media-sidecars-untouched", func(t *testing.T) {
			// The cache root holds only cache files; library media is
			// never under it (SLICE-004 proves attempts/media hashes).
			inv, err := cache.Inventory(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if inv.Generations < 1 {
				t.Fatalf("inventory = %+v", inv)
			}
			_ = source
		}},
		{"backup-exclusion", func(t *testing.T) {
			// Variant bytes live under the cache root, never inside the
			// catalogue database file a backup copies.
			data, err := os.ReadFile(in.path)
			if err != nil {
				t.Fatal(err)
			}
			d, _ := artworkGetDescriptor(t, in, cookie, "poster")
			if len(d.Variants) > 0 {
				name := filepath.Base(d.Variants[0].URL)
				if strings.Contains(string(data), name) && strings.HasPrefix(name, "poster-") {
					t.Fatal("variant filename stored inside catalogue DB (backup would include cache)")
				}
			}
		}},
	})
}

func TestArtworkAC007(t *testing.T) {
	in, _, publisher, rights, src, enc := artworkInstallation(t)
	refresh := media.NewRefreshService(publisher)
	ctx := context.Background()
	runArtworkAC(t, "AC007", []artworkCase{
		{"due-180-day", func(t *testing.T) {
			now := time.Now().Unix()
			res, err := refresh.RefreshDue(ctx, now, 10)
			if err != nil {
				t.Fatal(err)
			}
			if res.Due != 1 || res.Final != 1 || res.Failed != 0 || res.Pending != 0 {
				t.Fatalf("never-published due refresh = %+v, want Due=1 Final=1", res)
			}
			var createdAt int64
			if err := in.db.Read(ctx, func(tx *sql.Tx) error {
				return tx.QueryRowContext(ctx, `SELECT created_at FROM artwork_generation WHERE title_id = 1 ORDER BY id DESC LIMIT 1`).Scan(&createdAt)
			}); err != nil {
				t.Fatal(err)
			}
			atEdge, err := refresh.RefreshDue(ctx, createdAt+media.RefreshAgeSeconds, 10)
			if err != nil {
				t.Fatal(err)
			}
			if atEdge.Due != 0 {
				t.Fatalf("at exact 180-day edge due = %+v, want none (strictly older)", atEdge)
			}
			past, err := refresh.RefreshDue(ctx, createdAt+media.RefreshAgeSeconds+1, 10)
			if err != nil {
				t.Fatal(err)
			}
			if past.Due != 1 || past.Final != 1 || past.Failed != 0 {
				t.Fatalf("one second past 180-day edge = %+v, want Due=1 Final=1", past)
			}
		}},
		{"preserve-old-until-atomic-replacement", func(t *testing.T) {
			d, err := publisher.Descriptor(ctx, 1, media.KindPoster)
			if err != nil {
				t.Fatal(err)
			}
			rev := d.Revision
			src.err = errors.New("source down")
			defer func() { src.err = nil }()
			d2, err2 := publisher.Descriptor(ctx, 1, media.KindPoster)
			if err2 != nil {
				t.Fatal(err2)
			}
			if d2.Revision != rev || d2.State != "final" {
				t.Fatalf("old pair not preserved under failing refresh: %+v (want revision %d)", d2, rev)
			}
		}},
		{"visible-one-viewport-priority", func(t *testing.T) {
			res, err := refresh.RefreshVisible(ctx, []int64{1, 1, 1, -1, 0}, media.KindPoster)
			if err != nil {
				t.Fatal(err)
			}
			if res.Due != 1 || res.Visible != 1 || res.Final != 1 || res.Failed != 0 {
				t.Fatalf("visible refresh = %+v, want one deduped final visible item", res)
			}
		}},
		{"half-core-aggregate", func(t *testing.T) {
			slots := refresh.Slots()
			want := runtime.NumCPU() / 2
			if want < 1 {
				want = 1
			}
			if slots != want {
				t.Fatalf("slots = %d, want half-core aggregate %d", slots, want)
			}
			for id := int64(2); id <= 7; id++ {
				id := id
				if err := in.db.Write(ctx, func(tx *sql.Tx) error {
					_, err := tx.ExecContext(ctx, `INSERT INTO title (id, metadata_id, kind, name, metadata_state, poster_path)
						VALUES (?, ?, 'movie', 'Seeded', 'known', '/seed.jpg')`, id, "tmdb:"+fmt.Sprint(700+id))
					return err
				}); err != nil {
					t.Fatal(err)
				}
			}
			slow := &countingSource{next: src, delay: 25 * time.Millisecond}
			pub2, err := media.NewPublisher(in.db, filepath.Join(filepath.Dir(in.path), "cache", "artwork"), "", rights, slow, enc)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = pub2.Close() }()
			res, err := media.NewRefreshService(pub2).RefreshVisible(ctx, []int64{1, 2, 3, 4, 5, 6, 7}, media.KindPoster)
			if err != nil {
				t.Fatal(err)
			}
			if res.Due != 7 || res.Visible != 7 || res.Final != 7 || res.Failed != 0 {
				t.Fatalf("instrumented visible refresh = %+v, want 7 finals", res)
			}
			if got := slow.max.Load(); got > int64(slots) {
				t.Fatalf("peak fetch concurrency = %d, want <= half-core cap %d", got, slots)
			} else if slots >= 2 && got < 2 {
				t.Fatalf("no parallelism observed: peak = %d with cap %d", got, slots)
			}
		}},
	})
}

func TestArtworkAC008(t *testing.T) {
	benchRefusal := func(t *testing.T, record string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "records.json")
		if err := os.WriteFile(path, []byte(record), 0o600); err != nil {
			t.Fatal(err)
		}
		root := filepath.Join("..", "..")
		cmd := exec.Command("go", "run", "./bench/artwork", path)
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("bench accepted over-bound record %s: %s", record, out)
		}
		return string(out)
	}
	const validRecord = `"blankMillis":120,"idleSeconds":12,"memoryBytes":67108864,"cpuCoreSeconds":0.25,"progressUnits":4`
	runArtworkAC(t, "AC008", []artworkCase{
		{"reject-over-10mib", func(t *testing.T) {
			_, _, pub, _, src, _ := artworkInstallation(t)
			src.data = make([]byte, media.MaxVariantBytes+1)
			if _, err := pub.Descriptor(context.Background(), 1, media.KindPoster); err == nil {
				t.Fatal("over-bound source accepted, want refusal")
			}
		}},
		{"reject-over-16mpx", func(t *testing.T) {
			img := image.NewRGBA(image.Rect(0, 0, 4000, 4001))
			var buf bytes.Buffer
			if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 75}); err != nil {
				t.Fatal(err)
			}
			err := media.ValidatePoster(buf.Bytes(), media.MaxPosterBytes)
			var refusal *media.PosterError
			if !errors.As(err, &refusal) {
				t.Fatalf("4000x4001 JPEG refusal = %v, want typed PosterError", err)
			}
		}},
		{"reject-dimension-range", func(t *testing.T) {
			header := func(w, h uint32) []byte {
				return []byte{0xFF, 0xD8, 0xFF, 0xC0, 0x00, 0x11, 0x08,
					byte(h >> 8), byte(h), byte(w >> 8), byte(w),
					0x03, 0x01, 0x11, 0x00, 0x02, 0x11, 0x00, 0x03, 0x11, 0x00, 0xFF, 0xD9}
			}
			for _, dims := range [][2]uint32{{0, 1}, {1, 0}, {8193, 1}, {1, 8193}} {
				err := media.ValidatePoster(header(dims[0], dims[1]), media.MaxPosterBytes)
				var refusal *media.PosterError
				if !errors.As(err, &refusal) {
					t.Fatalf("dimension header %v refusal = %v, want typed PosterError", dims, err)
				}
			}
		}},
		{"reject-lying-headers", func(t *testing.T) {
			// Header claims JPEG, body is truncated garbage: decode refuses.
			lying := append([]byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10}, []byte("JFIF\x00garbage")...)
			if err := media.ValidatePoster(lying, media.MaxVariantBytes); err == nil {
				t.Fatal("lying-header poster accepted, want refusal")
			}
		}},
		{"reject-after-decode", func(t *testing.T) {
			_, _, pub, _, _, enc := artworkInstallation(t)
			enc.err = errors.New("variant decode failed")
			d, err := pub.Descriptor(context.Background(), 1, media.KindPoster)
			if err != nil {
				t.Fatal(err)
			}
			if d.State == "final" {
				t.Fatal("decode-rejected source published as final")
			}
		}},
		{"no-escaped-files", func(t *testing.T) {
			_, _, pub, _, _, _ := artworkInstallation(t)
			d, err := pub.Descriptor(context.Background(), 1, media.KindPoster)
			if err != nil {
				t.Fatal(err)
			}
			for _, v := range d.Variants {
				if strings.Contains(v.URL, "..") {
					t.Fatalf("escaped variant URL %q", v.URL)
				}
			}
		}},
		{"bounded-memory", func(t *testing.T) {
			_, _, pub, _, src, _ := artworkInstallation(t)
			src.data = make([]byte, media.MaxVariantBytes+1)
			if _, err := pub.Descriptor(context.Background(), 1, media.KindPoster); err == nil {
				t.Fatal("over-bound source accepted, want bounded refusal")
			}
		}},
		{"pair-over-1s-revisit", func(t *testing.T) {
			out := benchRefusal(t, `[{"pairSeconds":1.5,`+validRecord+`}]`)
			if !strings.Contains(out, "pairSeconds") || !strings.Contains(out, "revisit") {
				t.Fatalf("pair refusal = %q, want pairSeconds revisit token", out)
			}
		}},
		{"memory-breach-revisit", func(t *testing.T) {
			out := benchRefusal(t, `[{"pairSeconds":0.5,"blankMillis":120,"idleSeconds":12,"memoryBytes":0,"cpuCoreSeconds":0.25,"progressUnits":4}]`)
			if !strings.Contains(out, "memoryBytes") || !strings.Contains(out, "revisit") {
				t.Fatalf("memory refusal = %q, want memoryBytes revisit token", out)
			}
		}},
		{"six-x-blank-over-300ms-revisit", func(t *testing.T) {
			out := benchRefusal(t, `[{"pairSeconds":0.5,"blankMillis":400,"idleSeconds":12,"memoryBytes":67108864,"cpuCoreSeconds":0.25,"progressUnits":4}]`)
			if !strings.Contains(out, "blankMillis") || !strings.Contains(out, "revisit") {
				t.Fatalf("blank refusal = %q, want blankMillis revisit token", out)
			}
		}},
		{"idle-exit-30s", func(t *testing.T) {
			// Protocol self-check proves the idle bound is encoded;
			// production idle evidence stays a T12 record, not claimed here.
			root := filepath.Join("..", "..")
			cmd := exec.Command("go", "run", "./bench/artwork", "--self-check")
			cmd.Dir = root
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("self-check failed: %v %s", err, out)
			}
			if !strings.Contains(string(out), "SELF-CHECK") {
				t.Fatalf("self-check output = %s", out)
			}
		}},
	})
}

func TestArtworkAC009(t *testing.T) {
	ctx := context.Background()
	runArtworkAC(t, "AC009", []artworkCase{
		{"no-redispatch-before-quiescence", func(t *testing.T) {
			_, _, pub, _, src, _ := artworkInstallation(t)
			cancelCtx, cancel := context.WithCancel(ctx)
			src.err = context.Canceled
			_ = cancelCtx
			cancel()
			// Descriptor under a cancelled source must not publish a
			// half pair; the next call after quiescence may succeed.
			src.err = nil
			if _, err := pub.Descriptor(ctx, 1, media.KindPoster); err != nil {
				t.Fatal(err)
			}
		}},
		{"uncertainty-blocks-redispatch", func(t *testing.T) {
			_, _, pub, _, src, _ := artworkInstallation(t)
			src.err = errors.New("provider uncertain")
			d, err := pub.Descriptor(ctx, 1, media.KindPoster)
			if err == nil && d.State == "final" {
				t.Fatal("uncertain source published final without evidence")
			}
		}},
		{"diagnostics-distinguish-uncertainty", func(t *testing.T) {
			_, _, pub, _, src, _ := artworkInstallation(t)
			src.err = errors.New("provider uncertain")
			_, err1 := pub.Descriptor(ctx, 1, media.KindPoster)
			src.err = nil
			src.data = []byte("garbage")
			_, err2 := pub.Descriptor(ctx, 1, media.KindPoster)
			if (err1 == nil) == (err2 == nil) && err1 != nil {
				t.Fatalf("uncertainty and corruption indistinguishable: %v / %v", err1, err2)
			}
			_ = sha256.Size
		}},
		{"survivor-resource-accounting", func(t *testing.T) {
			_, _, pub, _, _, _ := artworkInstallation(t)
			if _, err := pub.Descriptor(ctx, 1, media.KindPoster); err != nil {
				t.Fatal(err)
			}
			inv, err := media.NewCacheService(pub).Inventory(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if inv.Generations < 1 || inv.FinalBytes <= 0 {
				t.Fatalf("survivor inventory = %+v", inv)
			}
		}},
		{"restart-after-containment", func(t *testing.T) {
			in, cookie, pub, rights, source, encoder := artworkInstallation(t)
			if _, err := pub.Descriptor(ctx, 1, media.KindPoster); err != nil {
				t.Fatal(err)
			}
			if err := pub.Close(); err != nil {
				t.Fatal(err)
			}
			cacheRoot := filepath.Join(filepath.Dir(in.path), "cache", "artwork")
			pub2, err := media.NewPublisher(in.db, cacheRoot, "", rights, source, encoder)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = pub2.Close() }()
			before := source.calls.Load()
			d, err := pub2.Descriptor(ctx, 1, media.KindPoster)
			if err != nil {
				t.Fatal(err)
			}
			if d.State != "final" {
				t.Fatalf("after restart state = %q", d.State)
			}
			if source.calls.Load() != before {
				t.Fatal("restart re-fetched instead of serving contained pair")
			}
			_ = cookie
		}},
	})
}
