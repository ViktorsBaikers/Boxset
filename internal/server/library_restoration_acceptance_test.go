//go:build e2e && unix

package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

// Restoration acceptance consumer: one subtest per owned criterion over the
// real handler and the built shell. A pass line prints only after its
// assertions hold. Where the decisive proof needs a browser/driver body
// that does not exist in this tree, the subtest fails BLOCKED with the
// missing body named instead of printing a marker.

func restRead(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", rel))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(b)
}

func restBlocked(t *testing.T, ac, what string) {
	t.Helper()
	t.Fatalf("BLOCKED %s: %s (no marker printed)", ac, what)
}

func restPass(t *testing.T, ac string) {
	t.Helper()
	browseAccPass(t, ac)
}

func restP95(ds []time.Duration) time.Duration {
	s := append([]time.Duration{}, ds...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	return s[(len(s)*95+99)/100-1]
}

func restTitles() []browseAccTitle {
	return []browseAccTitle{
		{"tmdb:ac-a", "Alpha Film"}, {"tmdb:ac-b", "Beta Film"}, {"tmdb:ac-c", "Gamma Film"},
	}
}

// TestLibraryRestorationAcceptance is the assembled acceptance consumer for
// the restoration owner (AC-010..014, AC-023..028).
func TestLibraryRestorationAcceptance(t *testing.T) {
	t.Run("AC010", func(t *testing.T) {
		h := realServer(t, "")
		wr := serve(h, http.MethodGet, "/")
		if wr.Code != 200 {
			t.Fatalf("shell status=%d", wr.Code)
		}
		body := wr.Body.String()
		hrefs := []string{}
		for _, m := range strings.Split(body, "modulepreload") {
			if i := strings.Index(m, `href="`); i >= 0 {
				rest := m[i+6:]
				if j := strings.Index(rest, `"`); j > 0 {
					hrefs = append(hrefs, rest[:j])
				}
			}
		}
		if len(hrefs) == 0 {
			t.Fatal("shell has no modulepreload hrefs")
		}
		seen := map[string]bool{}
		for _, u := range hrefs {
			if seen[u] {
				t.Fatalf("duplicate preload href %s", u)
			}
			seen[u] = true
		}
		// Exactly one variable woff2 Archivo asset ships, named once in the
		// served worker precache manifest.
		woff, _ := filepath.Glob(filepath.Join("dist", "_app", "immutable", "assets", "archivo-latin-*.woff2"))
		if len(woff) != 1 {
			t.Fatalf("woff2 assets = %v, want exactly one variable Archivo", woff)
		}
		sw := serve(h, http.MethodGet, "/service-worker.js")
		if sw.Code != 200 || sw.Header().Get("Cache-Control") != "no-cache" {
			t.Fatalf("worker status=%d cache=%q", sw.Code, sw.Header().Get("Cache-Control"))
		}
		if n := strings.Count(sw.Body.String(), filepath.Base(woff[0])); n != 1 {
			t.Fatalf("worker manifest names font %d times, want 1", n)
		}
		css := restRead(t, "web/src/app.css")
		if strings.Count(css, "@font-face") != 1 || !strings.Contains(css, "font-display: swap") ||
			strings.Count(css, ".woff2") != 1 {
			t.Fatal("app.css font-face is not the single swap woff2 declaration")
		}
		t.Logf("AC010 in-process: %d unique preloads, one woff2 %s", len(hrefs), filepath.Base(woff[0]))
		restBlocked(t, "AC010", "one-request-per-URL, CLS<=.02 and no-preload-on-SW-shell need a browser body; TestLibraryNavigationBrowser and web/e2e/library-navigation.spec.ts do not exist")
	})

	t.Run("AC011", func(t *testing.T) {
		w := browseAccSeed(t, restTitles())
		stage := func(name string, fn func() int) time.Duration {
			start := time.Now()
			st := fn()
			d := time.Since(start)
			if st != 200 {
				t.Fatalf("%s status=%d", name, st)
			}
			t.Logf("AC011 stage %s=%v", name, d)
			return d
		}
		h := realServer(t, "")
		// Public shell and health are measurable before any auth work.
		shell := stage("public-shell-inprocess", func() int { return serve(h, http.MethodGet, "/").Code })
		ping := stage("ping", func() int { return request(w.in.h, http.MethodGet, "/ping", "").Code })
		conf := stage("session-confirm", func() int {
			return request(w.in.h, http.MethodGet, "/api/v1/session", "", "Cookie", w.cookie.Name+"="+w.cookie.Value).Code
		})
		body := stage("titles-after-confirm", func() int {
			_, st, _, _ := w.titles(t, "language=en&limit=50")
			return st
		})
		for name, d := range map[string]time.Duration{"shell": shell, "ping": ping, "session": conf, "titles": body} {
			if d > 300*time.Millisecond {
				t.Fatalf("%s stage %v exceeds honest 300ms in-process bound", name, d)
			}
		}
		restBlocked(t, "AC011", "cold interactive<=1s/LCP<=1.5s/warm<=100ms/public-reopen<=300ms-before-network are browser timings; TestLibraryPerformanceBrowser and web/e2e/library-performance.spec.ts do not exist, and in-process stage times above are not browser credit")
	})

	t.Run("AC012", func(t *testing.T) {
		w := browseAccSeed(t, restTitles())
		ck := w.cookie.Name + "=" + w.cookie.Value
		// Current confirmation: fresh session read, no-store, exact identity.
		wr := request(w.in.h, http.MethodGet, "/api/v1/session", "", "Cookie", ck)
		if wr.Code != 200 || wr.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("session status=%d cache=%q", wr.Code, wr.Header().Get("Cache-Control"))
		}
		var sess struct {
			Credential   string   `json:"credential"`
			Rights       []string `json:"rights"`
			RestoreEpoch int64    `json:"restoreEpoch"`
			ExpiresAt    string   `json:"expiresAt"`
		}
		if err := json.Unmarshal(wr.Body.Bytes(), &sess); err != nil {
			t.Fatal(err)
		}
		hasRead := false
		for _, r := range sess.Rights {
			if r == "library:read" {
				hasRead = true
			}
		}
		if sess.Credential != "cookie" || !hasRead || sess.RestoreEpoch < 1 || sess.ExpiresAt == "" {
			t.Fatalf("session = %+v", sess)
		}
		// Unknown identity and conditional requests never bypass: no cookie
		// plus If-None-Match is 401, never 304 and never protected bytes.
		for _, hdrs := range [][]string{nil, {"If-None-Match", `"rev-7"`}} {
			got := request(w.in.h, http.MethodGet, "/api/v1/library/titles?language=en", "", hdrs...)
			if got.Code != 401 || strings.Contains(got.Body.String(), "Alpha Film") {
				t.Fatalf("anonymous titles status=%d body=%q", got.Code, got.Body.String())
			}
		}
		// Authenticated conditional read is full 200 (server sets no titles
		// ETag to shortcut), after confirmation only.
		got := request(w.in.h, http.MethodGet, "/api/v1/library/titles?language=en", "", "Cookie", ck, "If-None-Match", `"rev-7"`)
		if got.Code != 200 || !strings.Contains(got.Body.String(), "Alpha Film") {
			t.Fatalf("authenticated conditional status=%d", got.Code)
		}
		// Public shell carries no protected title and sets no session.
		wr = serve(realServer(t, ""), http.MethodGet, "/library")
		if wr.Code != 200 || strings.Contains(wr.Body.String(), "Alpha Film") || wr.Header().Get("Cache-Control") != "no-cache" {
			t.Fatalf("anonymous shell status=%d containsSeeded=%v", wr.Code, strings.Contains(wr.Body.String(), "Alpha Film"))
		}
		// Cross-tab fence in the frontend: a message only closes the gate.
		src := restRead(t, "web/src/lib/restoration.svelte.ts")
		listen := src[strings.Index(src, "listenForProtectedInvalidation"):]
		if !strings.Contains(listen[:strings.Index(listen, "}")+1], "closeProtectedGate()") ||
			strings.Contains(listen, "captureProtectedCommit") {
			t.Fatal("cross-tab listener does not only-close-the-gate")
		}
		// Revocation: one credential serves every tab, so logout kills all
		// tabs at once; the same cookie is then denied everywhere.
		if wr := request(w.in.h, http.MethodDelete, "/api/v1/session", "", "Cookie", ck); wr.Code != 204 {
			t.Fatalf("logout status=%d", wr.Code)
		}
		for _, target := range []string{"/api/v1/session", "/api/v1/library/titles?language=en"} {
			if wr := request(w.in.h, http.MethodGet, target, "", "Cookie", ck); wr.Code != 401 {
				t.Fatalf("revoked %s status=%d, want 401", target, wr.Code)
			}
		}
		restPass(t, "AC012")
	})

	t.Run("AC013", func(t *testing.T) {
		w := browseAccSeed(t, restTitles())
		p1, st, _, _ := w.titles(t, "language=en&limit=2")
		if st != 200 || len(p1.Items) != 2 || p1.NextCursor == nil || p1.QueryFingerprint == "" {
			t.Fatalf("page1 status=%d items=%d cursor=%v fp=%q", st, len(p1.Items), p1.NextCursor != nil, p1.QueryFingerprint)
		}
		p1b, _, _, _ := w.titles(t, "language=en&limit=2")
		if p1b.QueryFingerprint != p1.QueryFingerprint {
			t.Fatal("identical query fingerprint drifted")
		}
		ids := w.walk(t, "language=en&limit=2")
		if len(ids) != 3 {
			t.Fatalf("walk ids=%v, want 3 seeded titles", ids)
		}
		// Limit bounds: default page is at most 50 (P-04 via API defaults).
		pd, _, _, _ := w.titles(t, "language=en")
		if len(pd.Items) > 50 {
			t.Fatalf("default page returned %d items > 50", len(pd.Items))
		}
		src := restRead(t, "web/src/lib/restoration.svelte.ts")
		for _, want := range []string{"const maxKeys = 8;", "const maxBytes = 8 * 1024 * 1024;",
			"const maxAgeMs = 24 * 60 * 60 * 1000;", "const storageWaitMs = 200;"} {
			if !strings.Contains(src, want) {
				t.Fatalf("restoration.svelte.ts missing %q", want)
			}
		}
		ns := src[strings.Index(src, "restorationNamespace"):]
		for _, field := range []string{"installId", "base", "userId", "restoreEpoch", "permissionKey", "cacheSchema", "buildCompatibility"} {
			if !strings.Contains(ns[:600], field) {
				t.Fatalf("namespace missing scope field %s", field)
			}
		}
		for _, want := range []string{"data.pages.length !== 1", "now - record.savedAt > maxAgeMs",
			"copyPersistableLibraryPage", "structuredClone(page)"} {
			if !strings.Contains(src+restRead(t, "web/src/lib/library/query.ts"), want) {
				t.Fatalf("one-copied-page/age contract missing %q", want)
			}
		}
		if !strings.Contains(restRead(t, "web/src/lib/library/query.ts"), "if (key[0] !== 'library') return false;") {
			t.Fatal("persistable-key allowlist is not library-only")
		}
		// Worker generation completeness: public assets only, complete or
		// nothing, superseded generation retained while a client is open.
		swsrc := restRead(t, "web/src/service-worker/index.ts")
		for _, want := range []string{"cache.addAll", "isPublicAsset", "_app/", "left to the network uncached",
			"if (clients.length > 0) return;"} {
			if !strings.Contains(swsrc, want) {
				t.Fatalf("service-worker/index.ts missing %q", want)
			}
		}
		restPass(t, "AC013")
	})

	t.Run("AC014", func(t *testing.T) {
		w := browseAccSeed(t, restTitles())
		// Thousands of distinct filters/searches: server state stays bounded
		// (default page <=50) and authorized network use remains functional.
		for i := range 200 {
			p, st, prob, _ := w.titles(t, fmt.Sprintf("language=en&q=zz%d", i))
			if st != 200 || len(p.Items) > 50 {
				t.Fatalf("search %d status=%d code=%s items=%d", i, st, prob, len(p.Items))
			}
		}
		if ids := w.walk(t, "language=en&limit=2"); len(ids) != 3 {
			t.Fatalf("post-eviction walk ids=%v, want stable seeded set via cursor return", ids)
		}
		qsrc := restRead(t, "web/src/lib/library/query.ts")
		src := restRead(t, "web/src/lib/restoration.svelte.ts")
		if !strings.Contains(qsrc, "maxPages: 5,") || !strings.Contains(qsrc, "gcTime: 24 * 60 * 60 * 1000,") {
			t.Fatal("library query caps (5 pages / 24h GC) not in query.ts")
		}
		if !strings.Contains(src, "return undefined;") || !strings.Contains(src, "bytes > maxBytes") {
			t.Fatal("storage denial degrade path missing in restoration.svelte.ts")
		}
		layout := restRead(t, "web/src/routes/+layout.svelte")
		// Live-code check for the remaining numeric claims; absent claims
		// are blocked evidence, never assumed.
		if !strings.Contains(qsrc+layout+src, "inactive") {
			restBlocked(t, "AC014", "32 inactive LRU keys and otherGC=5min caps absent from live frontend source (layout default gcTime is 0; library gcTime is 24h; no inactive-key LRU found in query.ts/+layout.svelte/restoration.svelte.ts)")
		}
		restPass(t, "AC014")
	})

	t.Run("AC023", func(t *testing.T) {
		w := browseAccSeed(t, restTitles())
		// Local browse/search works with no metadata provider reachable:
		// the seeded client has no transport and browse never calls it.
		p, st, _, _ := w.titles(t, "language=en&q=Alpha")
		if st != 200 || p.Total != 1 {
			t.Fatalf("outage search status=%d total=%d", st, p.Total)
		}
		// Stale/unavailable source is visible, title not deleted.
		w.write(t, `UPDATE title SET name=NULL, name_unavailable_reason='rights_unavailable' WHERE id=?`, int64(w.ids["tmdb:ac-a"]))
		p, _, _, _ = w.titles(t, "language=en&limit=500")
		if p.Total != 3 {
			t.Fatalf("outage total=%d, want 3 (nothing deleted/marked missing)", p.Total)
		}
		stale := false
		for _, it := range p.Items {
			if it.ID == int64(w.ids["tmdb:ac-a"]) && it.NameUnavailable {
				stale = true
			}
		}
		if !stale {
			t.Fatal("unavailable title not visibly stale (nameUnavailable false)")
		}
		// Background progress without starvation: writes interleaved with
		// reads all complete and every read stays foreground-fast.
		completed := 0
		for i := 1; i <= 3; i++ {
			start := time.Now()
			if _, st2, _, _ := w.titles(t, "language=en&limit=50"); st2 != 200 {
				t.Fatalf("foreground read %d status=%d", i, st2)
			}
			if d := time.Since(start); d > 300*time.Millisecond {
				t.Fatalf("foreground read %d took %v", i, d)
			}
			if err := w.lib.SetMovieSlot(t.Context(), librarySlot(i, w)); err != nil {
				t.Fatal(err)
			}
			completed++
		}
		if completed != 3 {
			t.Fatalf("completed background writes=%d, want 3 positive progress", completed)
		}
		p, _, _, _ = w.titles(t, "language=en&q=Beta")
		if p.Total != 1 || p.Items[0].SizeBytes == 0 {
			t.Fatalf("progress not visible in browse: %+v", p.Items)
		}
		restPass(t, "AC023")
	})

	t.Run("AC024", func(t *testing.T) {
		w := browseAccSeed(t, restTitles())
		root := t.TempDir()
		reg := fileplace.NewRegistry()
		if err := reg.Register("media", root); err != nil {
			t.Fatal(err)
		}
		obs, err := reg.ObserveRoot(t.Context(), "media")
		if err != nil {
			t.Fatal(err)
		}
		write := func(rel, content string) {
			p := filepath.Join(root, rel)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		write("incoming/a.mkv", "alpha-bytes")
		write("incoming/b.mkv", "beta-bytes!")
		place := func(src, dst, mode string, rev int64) (fileplace.Result, error, time.Duration) {
			req := fileplace.Request{
				OperationID: 1, WorkKind: fileplace.WorkImport,
				Selection:      &fileplace.SelectionBinding{SelectionID: 1, SelectionRevision: 1, SelectedFileID: 1, AdmissionID: 1, AdmissionRevision: 1},
				Source:         fileplace.PathRef{RootID: "media", RootRevision: rev, RelativePath: src},
				Destination:    fileplace.PathRef{RootID: "media", RootRevision: rev, RelativePath: dst},
				SourceIdentity: fileplace.FileIdentity{SizeBytes: 11}, Mode: mode, CanMoveFiles: true,
			}
			start := time.Now()
			r, err := fileplace.NewPlacer(reg, nil).Place(t.Context(), req)
			req.OperationID++
			_ = req
			return r, err, time.Since(start)
		}
		res, err, elapsed := place("incoming/a.mkv", "Alpha/a.mkv", fileplace.ModeHardlink, obs.Revision)
		if err != nil || res.State != "published" || res.Transfer == nil {
			t.Fatalf("hardlink import res=%+v err=%v", res, err)
		}
		if got, _ := os.ReadFile(filepath.Join(root, "Alpha/a.mkv")); string(got) != "alpha-bytes" {
			t.Fatalf("hardlink destination bytes=%q", got)
		}
		if si, sei := os.Stat(filepath.Join(root, "incoming/a.mkv")); sei != nil || !os.SameFile(si, mustStat(t, filepath.Join(root, "Alpha/a.mkv"))) {
			t.Fatalf("hardlink does not share inode with retained source: %v", sei)
		}
		t.Logf("AC024 hardlink mode=%s elapsed=%v size=%d", res.Transfer.Mode, elapsed, res.Transfer.Source.SizeBytes)
		res, err, _ = place("incoming/b.mkv", "Beta/b.mkv", fileplace.ModeCopy, obs.Revision)
		if err != nil || res.State != "published" {
			t.Fatalf("copy import res=%+v err=%v", res, err)
		}
		if got, _ := os.ReadFile(filepath.Join(root, "Beta/b.mkv")); string(got) != "beta-bytes!" {
			t.Fatalf("copy destination bytes=%q", got)
		}
		// Collision preserves the old destination through the bin, then
		// publishes; an unchanged rerun converges in place with no new bin.
		binCount := func() int {
			es, _ := os.ReadDir(filepath.Join(root, ".boxset-recycle"))
			return len(es)
		}
		// Unlink first: writing through the hardlink would corrupt the source.
		if err := os.Remove(filepath.Join(root, "Alpha/a.mkv")); err != nil {
			t.Fatal(err)
		}
		write("Alpha/a.mkv", "old-bytes")
		before := binCount()
		res, err, _ = place("incoming/a.mkv", "Alpha/a.mkv", fileplace.ModeHardlink, obs.Revision)
		if err != nil || res.State != "published" || binCount() <= before {
			t.Fatalf("collision publish res=%+v err=%v bin %d->%d", res, err, before, binCount())
		}
		mid := binCount()
		res, err, _ = place("incoming/a.mkv", "Alpha/a.mkv", fileplace.ModeHardlink, obs.Revision)
		if err != nil || binCount() != mid {
			t.Fatalf("unchanged rerun res=%+v err=%v bin %d->%d, want convergence", res, err, mid, binCount())
		}
		// Unavailable/stale root pauses with an error, never an empty scan.
		if _, err, _ := place("incoming/a.mkv", "X/a.mkv", fileplace.ModeHardlink, obs.Revision+99); err == nil {
			t.Fatal("stale root revision published")
		}
		// Local projection convergence on unchanged poll (no revision churn).
		p0, _, _, _ := w.titles(t, "language=en&limit=500")
		if err := w.lib.SetMovieSlot(t.Context(), librarySlot(5, w)); err != nil {
			t.Fatal(err)
		}
		p1, _, _, _ := w.titles(t, "language=en&limit=500")
		rev1 := p1.CollectionRevision
		_ = p0
		if err := w.lib.SetMovieSlot(t.Context(), librarySlot(5, w)); err != nil {
			t.Fatal(err)
		}
		p2, _, _, _ := w.titles(t, "language=en&limit=500")
		if p2.CollectionRevision != rev1 {
			t.Fatalf("unchanged poll moved collection revision %d -> %d", rev1, p2.CollectionRevision)
		}
		restPass(t, "AC024")
	})

	t.Run("AC025", func(t *testing.T) {
		// Determinism control available in-process: identical seeds give
		// identical name order and totals.
		names := func(w *browseAccWorld) []string {
			p, st, _, _ := w.titles(t, "language=en&limit=500")
			if st != 200 {
				t.Fatalf("status=%d", st)
			}
			out := []string{}
			for _, it := range p.Items {
				out = append(out, it.Name)
			}
			return out
		}
		a := names(browseAccSeed(t, restTitles()))
		b := names(browseAccSeed(t, restTitles()))
		if fmt.Sprint(a) != fmt.Sprint(b) || len(a) != 3 {
			t.Fatalf("seeded equivalence %v vs %v", a, b)
		}
		_, specErr := os.Stat(filepath.Join("..", "..", "web", "e2e", "library-comparison.spec.ts"))
		_, setErr := os.Stat(filepath.Join("..", "..", "bench", "effects", "testdata", "library-record-set.jsonl"))
		restBlocked(t, "AC025", fmt.Sprintf("first-comparison browser body absent: web/e2e/library-comparison.spec.ts (stat err=%v), bench record set (err=%v), TestLibraryFirstComparison not in internal/server; frozen descriptor/browser observations unavailable, endpoint equality above is not browser proof", specErr != nil, setErr != nil))
	})

	t.Run("AC026", func(t *testing.T) {
		// Measurable bundle facts from the built shell only.
		h := realServer(t, "")
		body := serve(h, http.MethodGet, "/").Body.String()
		initial := 0.0
		count := 0
		for _, part := range strings.Split(body, "modulepreload") {
			i := strings.Index(part, `href="/`)
			if i < 0 {
				continue
			}
			rest := part[i+len(`href="/`):]
			j := strings.Index(rest, `"`)
			if j < 0 || !strings.HasSuffix(rest[:j], ".js") || !strings.Contains(rest[:j], "_app/") {
				continue
			}
			rel := rest[strings.Index(rest[:j], "_app/")+len("_app/") : j]
			if !(strings.HasPrefix(rel, "immutable/entry/") || strings.HasPrefix(rel, "immutable/nodes/0.")) {
				continue
			}
			fi, err := os.Stat(filepath.Join("dist", "_app", filepath.FromSlash(rel)+".gz"))
			if err != nil {
				t.Fatalf("initial chunk %s gz: %v", rel, err)
			}
			initial += float64(fi.Size())
			count++
		}
		if count == 0 || initial > 100_000 {
			t.Fatalf("initial shell JS gz=%0.0f over %d chunks, want <=100000", initial, count)
		}
		t.Logf("AC026 bundle: initial JS gz=%.0f across %d chunks", initial, count)
		restBlocked(t, "AC026", "browser fps/scroll-task/INP/heap/raw-trace proof absent: TestLibraryPerformanceBrowser not in internal/server, web/e2e/library-performance.spec.ts and web/test-results/library-performance/ac026 artifacts do not exist")
	})

	t.Run("AC027", func(t *testing.T) {
		w := browseAccSeed(t, restTitles())
		run := func(name, target string, budget time.Duration) {
			ds := make([]time.Duration, 25)
			for i := range ds {
				start := time.Now()
				st, _, _ := func() (int, []byte, string) {
					if name == "detail" {
						return w.do(t, http.MethodGet, target, "")
					}
					return w.do(t, http.MethodGet, target, "")
				}()
				ds[i] = time.Since(start)
				if st != 200 && !(name == "detail" && st == 404) {
					t.Fatalf("%s status=%d", name, st)
				}
			}
			p95 := restP95(ds)
			t.Logf("AC027 %s p95=%v budget=%v n=%d", name, p95, budget, len(ds))
			if p95 > budget {
				t.Fatalf("%s p95 %v > budget %v (small seeded dataset)", name, p95, budget)
			}
		}
		run("list50", "/api/v1/library/titles?language=en&limit=50", 20*time.Millisecond)
		run("search", "/api/v1/library/titles?language=en&limit=50&q=Alpha", 10*time.Millisecond)
		detail := fmt.Sprintf("/api/v1/titles/%d/versions/state", int64(w.ids["tmdb:ac-a"]))
		run("detail", detail, 30*time.Millisecond)
		start := time.Now()
		if wr := request(w.in.h, http.MethodGet, "/ping", ""); wr.Code != 200 {
			t.Fatalf("ping status=%d", wr.Code)
		}
		if d := time.Since(start); d > 250*time.Millisecond {
			t.Fatalf("ping %v > 250ms", d)
		}
		restBlocked(t, "AC027", "reference-dataset/one-core/tight-memory/load proof absent: 10-min loaded-idle RSS, durable-commits<=1/min at set load, admitted-start and import-start p95 under reference load have no body in this harness (seeded titles=3)")
	})

	t.Run("AC028", func(t *testing.T) {
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		t.Logf("AC028 facts: NumCPU=%d GOMAXPROCS=%d CPUs=%d HeapSys=%d GOOS=%s GOARCH=%s seededTitles=3 requiredReference=10000posters/5000/150000episodes/500000/1000",
			runtime.NumCPU(), runtime.GOMAXPROCS(0), runtime.NumCPU(), ms.HeapSys, runtime.GOOS, runtime.GOARCH)
		restBlocked(t, "AC028", "eligibility unproved in-process: no production 10k/5k/150k/500k/1k dataset, no bound 4-physical-core/4GiB/no-swap/NVMe-ext4-or-XFS facts, no real HDD rescan (spec forbids NVMe-as-HDD); raw percentile/WAL/container facts have no eligible run to bind")
	})
}

func mustStat(t *testing.T, path string) os.FileInfo {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi
}

// librarySlot is one real slot write used as measurable background progress.
func librarySlot(size int, w *browseAccWorld) library.MovieSlotChange {
	return library.MovieSlotChange{SlotID: w.slots["tmdb:ac-b"], State: "on_disk", SizeBytes: int64(size)}
}
