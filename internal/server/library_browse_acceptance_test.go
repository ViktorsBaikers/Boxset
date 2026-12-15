//go:build e2e && unix

package server

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	api "github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/events"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/metadata"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
)

// browseAccWorld is one signed-in installation with the real Library owner
// attached, seeded through AddMembership. Every request goes through the
// production handler with the session cookie.
type browseAccWorld struct {
	in      *installation
	cookie  *http.Cookie
	lib     *library.Library
	libID   library.LibraryID
	ids     map[string]library.TitleID
	slots   map[string]library.SlotID
	metaIDs map[string]string
}

type browseAccTitle struct {
	meta string
	name string
}

func browseAccSeed(t *testing.T, titles []browseAccTitle) *browseAccWorld {
	t.Helper()
	w := &browseAccWorld{ids: map[string]library.TitleID{}, slots: map[string]library.SlotID{}}
	w.metaIDs = map[string]string{}
	w.in, w.cookie = signedIn(t, "")
	w.lib = library.New(w.in.db)
	id, err := w.lib.AddLibrary(t.Context(), library.LibrarySpec{
		Name:     "Movies",
		Defaults: library.LibraryDefaults{Monitored: false, NamingLanguage: "en", SearchLanguage: "en", Profile: "HD-1080p"},
		Template: []library.TemplateSlot{{Key: "movie", Primary: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	w.libID = id
	for i, title := range titles {
		// Logical seed keys stay readable; the stored provider identity must
		// parse as a numeric TMDB id or eligibility withholds every name.
		meta := title.meta
		if _, ok := metadata.ParseTMDBID(meta); !ok {
			meta = fmt.Sprintf("tmdb:%d", 900000+i)
		}
		res, err := w.lib.AddMembership(t.Context(), library.MembershipRequest{
			LibraryID: id, MetadataID: meta, Kind: "movie", Name: title.name,
		})
		if err != nil {
			t.Fatalf("seed %s: %v", title.meta, err)
		}
		w.ids[title.meta] = res.TitleID
		w.metaIDs[title.meta] = meta
		if len(res.SlotIDs) == 1 {
			w.slots[title.meta] = res.SlotIDs[0]
		}
	}
	b := *w.in.s.backend.Load()
	b.Library = w.lib
	b.Metadata = metadata.NewClient(w.in.db, nil, secret.New(w.in.db, filepath.Dir(w.in.path)), metadata.Config{})
	w.in.s.Attach(b)
	return w
}

func (w *browseAccWorld) write(t *testing.T, stmt string, args ...any) {
	t.Helper()
	if err := w.in.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), stmt, args...)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

type browseAccItem struct {
	ID                    int64  `json:"id"`
	Name                  string `json:"name"`
	NameUnavailable       bool   `json:"nameUnavailable"`
	NameUnavailableReason string `json:"nameUnavailableReason"`
	Profile               string `json:"profile"`
	Monitored             bool   `json:"monitored"`
	MediaState            string `json:"mediaState"`
	SizeBytes             int64  `json:"sizeBytes"`
	Revision              int64  `json:"revision"`
	Spine                 struct {
		Marks []struct {
			ID    string `json:"id"`
			State string `json:"state"`
		} `json:"marks"`
		FullCount    int64 `json:"fullCount"`
		OmittedCount int64 `json:"omittedCount"`
	} `json:"spine"`
}

type browseAccPage struct {
	Items              []browseAccItem `json:"items"`
	Total              int64           `json:"total"`
	CollectionRevision int64           `json:"collectionRevision"`
	Changed            bool            `json:"changed"`
	ProjectionVersion  int64           `json:"projectionVersion"`
	QueryFingerprint   string          `json:"queryFingerprint"`
	ResolvedLanguage   string          `json:"resolvedLanguage"`
	NextCursor         *string         `json:"nextCursor"`
}

func (w *browseAccWorld) do(t *testing.T, method, target, body string) (int, []byte, string) {
	t.Helper()
	wr := request(w.in.h, method, target, body, "Cookie", w.cookie.Name+"="+w.cookie.Value)
	raw := wr.Body.Bytes()
	return wr.Code, raw, code(t, wr)
}

func (w *browseAccWorld) titles(t *testing.T, query string) (browseAccPage, int, string, int) {
	t.Helper()
	st, raw, prob := w.do(t, http.MethodGet, "/api/v1/library/titles?"+query, "")
	if st != http.StatusOK {
		return browseAccPage{}, st, prob, len(raw)
	}
	var page browseAccPage
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatalf("decode page: %v", err)
	}
	return page, st, prob, len(raw)
}

func browseAccIDs(items []browseAccItem) []int64 {
	out := make([]int64, len(items))
	for i, it := range items {
		out[i] = it.ID
	}
	return out
}

// browseAccWalk follows cursors to exhaustion and returns every id in order.
func (w *browseAccWorld) walk(t *testing.T, base string) []int64 {
	t.Helper()
	var out []int64
	cursor := ""
	for i := 0; i < 100; i++ {
		q := base
		if cursor != "" {
			sep := "&"
			if q == "" {
				sep = "?"
			}
			q += sep + "cursor=" + url.QueryEscape(cursor)
		}
		page, st, prob, _ := w.titles(t, q)
		if st != http.StatusOK {
			t.Fatalf("walk status=%d code=%s q=%s", st, prob, q)
		}
		out = append(out, browseAccIDs(page.Items)...)
		if page.NextCursor == nil {
			return out
		}
		cursor = *page.NextCursor
	}
	t.Fatal("walk did not terminate")
	return nil
}

func browseAccContains(ids []int64, id int64) bool {
	for _, v := range ids {
		if v == id {
			return true
		}
	}
	return false
}

func browseAccPass(t *testing.T, ac string) {
	t.Helper()
	if t.Failed() {
		t.Fatalf("%s assertions failed; no pass line", ac)
	}
	fmt.Printf("LIBRARY-%s-PASS\n", ac)
}

func browseAccFilter(property, operator string, value any) string {
	raw, _ := json.Marshal(value)
	doc, _ := json.Marshal(map[string]any{"predicates": []map[string]any{
		{"property": property, "operator": operator, "value": json.RawMessage(raw)},
	}})
	return string(doc)
}

// TestLibraryBrowseAcceptance is the assembled acceptance consumer for the
// browse owner: one non-parallel subtest per accepted criterion, each over
// the real handler, printing its pass line only after its assertions hold.
func TestLibraryBrowseAcceptance(t *testing.T) {
	t.Run("AC001", func(t *testing.T) {
		if len(library.MovieSorts) != 26 || len(library.MovieFilterProperties) != 33 {
			t.Fatalf("closed matrix = %d sorts, %d properties; want 26/33",
				len(library.MovieSorts), len(library.MovieFilterProperties))
		}
		w := browseAccSeed(t, []browseAccTitle{
			{"tmdb:ac1-a", "Alpha Film"}, {"tmdb:ac1-b", "Beta Film"}, {"tmdb:ac1-c", "Gamma Film"},
		})
		// Profile sort must order by the profile NAME string.
		w.write(t, `UPDATE slot SET profile='ZZZ-profile' WHERE id=?`, int64(w.slots["tmdb:ac1-a"]))
		w.write(t, `UPDATE slot SET profile='AAA-profile' WHERE id=?`, int64(w.slots["tmdb:ac1-b"]))
		w.write(t, `UPDATE slot SET monitored=1 WHERE id=?`, int64(w.slots["tmdb:ac1-c"]))
		page, st, _, _ := w.titles(t, "language=en&sort=quality-profile&direction=asc")
		if st != 200 || len(page.Items) != 3 {
			t.Fatalf("profile sort status=%d items=%d", st, len(page.Items))
		}
		if got := []string{page.Items[0].Profile, page.Items[1].Profile, page.Items[2].Profile}; !reflect.DeepEqual(got, []string{"AAA-profile", "HD-1080p", "ZZZ-profile"}) {
			t.Fatalf("profile order = %v, want name order AAA,HD,ZZZ", got)
		}
		// Rating predicates bind displayed units; unavailable stays UNKNOWN,
		// so even eq 0 / neq match nothing rather than every row.
		for _, tc := range []struct {
			property, operator string
			value              any
			want               int
		}{
			{"tmdb-rating", "gte", 11, 400},
			{"tmdb-rating", "gte", 8, 200},
			{"tmdb-rating", "eq", 0, 200},
			{"tmdb-rating", "neq", 0, 200},
			{"rotten-tomatoes-rating", "gte", 101, 400},
			{"rotten-tomatoes-rating", "gte", 80, 200},
			{"bogus-property", "eq", 1, 400},
		} {
			f := browseAccFilter(tc.property, tc.operator, tc.value)
			p, st, prob, _ := w.titles(t, "language=en&filter="+url.QueryEscape(f))
			if st != tc.want {
				t.Fatalf("%s %s %v status=%d code=%s, want %d", tc.property, tc.operator, tc.value, st, prob, tc.want)
			}
			if st == 200 && tc.property == "tmdb-rating" && p.Total != 0 {
				t.Fatalf("%s %s matched %d rows; unavailable must stay unknown", tc.property, tc.operator, p.Total)
			}
		}
		// Monitored predicate over the real slot fact.
		f := browseAccFilter("monitored", "is", true)
		p, st, _, _ := w.titles(t, "language=en&filter="+url.QueryEscape(f))
		if st != 200 || p.Total != 1 || p.Items[0].ID != int64(w.ids["tmdb:ac1-c"]) {
			t.Fatalf("monitored filter = %+v status=%d", p, st)
		}
		// Unavailable name is a typed absence, never an empty-string value.
		w.write(t, `UPDATE title SET name=NULL, name_unavailable_reason='rights_unavailable' WHERE id=?`, int64(w.ids["tmdb:ac1-a"]))
		p, _, _, _ = w.titles(t, "language=en&limit=500")
		found := false
		for _, it := range p.Items {
			if it.ID == int64(w.ids["tmdb:ac1-a"]) {
				found = true
				if !it.NameUnavailable || it.Name != "" || it.NameUnavailableReason != "rights_unavailable" {
					t.Fatalf("withheld row = %+v", it)
				}
			}
		}
		if !found {
			t.Fatal("withheld title missing from page")
		}
		// Series stays a later owner: refused, never a fake empty page.
		if _, st, prob, _ := w.titles(t, "language=en&kind=series"); st != 400 || prob != "query_invalid" {
			t.Fatalf("series kind status=%d code=%q, want 400 query_invalid", st, prob)
		}
		// A real available title action (monitor, explicit arm) keeps identity.
		tru := true
		st, raw, prob := w.do(t, http.MethodPost, "/api/v1/library/selections", fmt.Sprintf(
			`{"requestId":"%032x","operation":"monitor","monitored":true,"explicit":[{"titleId":%d,"slotId":%d}]}`,
			0xa1, int64(w.ids["tmdb:ac1-b"]), int64(w.slots["tmdb:ac1-b"])))
		if st != 200 {
			t.Fatalf("preview status=%d code=%s body=%s", st, prob, raw)
		}
		var preview library.SelectionPreview
		if err := json.Unmarshal(raw, &preview); err != nil {
			t.Fatal(err)
		}
		st, raw, prob = w.do(t, http.MethodPost, fmt.Sprintf("/api/v1/library/selections/%d/execute", preview.SelectionID), fmt.Sprintf(
			`{"expectedRevision":%d,"requestId":"%032x","payloadDigest":"%s","operation":"monitor","monitored":true}`,
			preview.Revision, 0xa2, preview.PayloadDigest))
		_ = tru
		if st != 200 {
			t.Fatalf("execute status=%d code=%s body=%s", st, prob, raw)
		}
		var receipt library.SelectionReceipt
		if err := json.Unmarshal(raw, &receipt); err != nil {
			t.Fatal(err)
		}
		if receipt.State != "complete" || receipt.AppliedCount != 1 || len(receipt.Items) != 1 ||
			int64(receipt.Items[0].TitleID) != int64(w.ids["tmdb:ac1-b"]) {
			t.Fatalf("receipt = %+v", receipt)
		}
		p, _, _, _ = w.titles(t, "language=en&sort=title")
		for _, it := range p.Items {
			if it.ID == int64(w.ids["tmdb:ac1-b"]) && !it.Monitored {
				t.Fatal("executed title not monitored on next page")
			}
		}
		browseAccPass(t, "AC001")
	})

	t.Run("AC002", func(t *testing.T) {
		w := browseAccSeed(t, []browseAccTitle{{"tmdb:ac2-a", "Alpha"}})
		if _, st, _, _ := w.titles(t, "language=en"); st != 200 {
			t.Fatalf("titles status=%d", st)
		}
		// Served shell: the real embedded build answers /library, carries a
		// lang attribute, and its CSP pins hashes, never unsafe-inline.
		h := realServer(t, "")
		wr := serve(h, http.MethodGet, "/library")
		if wr.Code != 200 {
			t.Fatalf("shell status=%d", wr.Code)
		}
		body := wr.Body.String()
		if !strings.Contains(body, "<html lang=") {
			t.Fatal("served shell has no lang attribute")
		}
		csp := wr.Header().Get("Content-Security-Policy")
		if !strings.Contains(csp, "sha256-") || strings.Contains(csp, "'unsafe-inline'") {
			t.Fatalf("shell CSP = %q", csp)
		}
		// Light live ink meets 3:1 on the light ground (and dark on dark):
		// the tokens are parsed from app.css, not re-typed here.
		css, err := os.ReadFile(filepath.Join("..", "..", "web", "src", "app.css"))
		if err != nil {
			t.Fatal(err)
		}
		token := func(name string) (light, dark string) {
			m := regexp.MustCompile(`--color-` + name + `: light-dark\((#[0-9a-fA-F]{6}), (#[0-9a-fA-F]{6})\)`).FindSubmatch(css)
			if m == nil {
				t.Fatalf("token %s not found", name)
			}
			return string(m[1]), string(m[2])
		}
		contrast := func(a, b string) float64 {
			lum := func(hex string) float64 {
				f := func(i int) float64 {
					v, _ := strconv.ParseInt(hex[i:i+2], 16, 32)
					s := float64(v) / 255
					if s <= 0.03928 {
						return s / 12.92
					}
					return math.Pow((s+0.055)/1.055, 2.4)
				}
				return 0.2126*f(1) + 0.7152*f(3) + 0.0722*f(5)
			}
			la, lb := lum(a), lum(b)
			if la < lb {
				la, lb = lb, la
			}
			return (la + 0.05) / (lb + 0.05)
		}
		liveL, liveD := token("live-ink")
		grL, grD := token("ground")
		if c := contrast(liveL, grL); c < 3.0 {
			t.Fatalf("light live-ink contrast %.2f < 3:1", c)
		}
		if c := contrast(liveD, grD); c < 3.0 {
			t.Fatalf("dark live-ink contrast %.2f < 3:1", c)
		}
		if !strings.Contains(string(css), "@media (prefers-reduced-motion: reduce)") {
			t.Fatal("app.css has no reduced-motion rule")
		}
		// Component facts available to Go: three real renderers wired by
		// Views, density control, and state words (not colour alone).
		read := func(rel string) string {
			b, err := os.ReadFile(filepath.Join("..", "..", rel))
			if err != nil {
				t.Fatal(err)
			}
			return string(b)
		}
		views := read("web/src/lib/library/Views.svelte")
		for _, want := range []string{"<Poster ", "<Shelf ", "<Table "} {
			if !strings.Contains(views, want) {
				t.Fatalf("Views.svelte missing %q renderer", want)
			}
		}
		if !strings.Contains(read("web/src/lib/library/display.svelte"), "library_display_density") {
			t.Fatal("display.svelte missing density control")
		}
		if !strings.Contains(read("web/src/lib/library/Poster.svelte"), "libraryMediaLabel(row.mediaState)") {
			t.Fatal("Poster.svelte has no media state word")
		}
		if !strings.Contains(read("web/src/lib/library/Library.svelte"), "<Views ") {
			t.Fatal("Library.svelte does not mount Views")
		}
		browseAccPass(t, "AC002")
	})

	t.Run("AC015", func(t *testing.T) {
		ctx := t.Context()
		w := browseAccSeed(t, []browseAccTitle{{"tmdb:ac15-a", "Alpha"}, {"tmdb:ac15-b", "Beta"}})
		slotA, slotB := w.slots["tmdb:ac15-a"], w.slots["tmdb:ac15-b"]
		idA, idB := w.ids["tmdb:ac15-a"], w.ids["tmdb:ac15-b"]
		roll := func(id library.TitleID) library.Rollup {
			rs, err := w.lib.Rollups(ctx, id)
			if err != nil || len(rs) != 1 {
				t.Fatalf("rollups = %v %v", rs, err)
			}
			return rs[0]
		}
		beforeA := roll(idA)
		beforeB := roll(idB)
		page0, _, _, _ := w.titles(t, "language=en&limit=500")
		// No-op replay (progress/unchanged poll): no revision movement, no
		// collection-revision churn, rollup byte-identical.
		for range 2 {
			if err := w.lib.SetMovieSlot(ctx, library.MovieSlotChange{SlotID: slotA, State: "missing", SizeBytes: 0}); err != nil {
				t.Fatal(err)
			}
		}
		page1, _, _, _ := w.titles(t, "language=en&limit=500")
		if page1.CollectionRevision != page0.CollectionRevision {
			t.Fatalf("no-op moved collection revision %d -> %d", page0.CollectionRevision, page1.CollectionRevision)
		}
		if got := roll(idA); !reflect.DeepEqual(got, beforeA) {
			t.Fatalf("no-op moved rollup A: %+v -> %+v", beforeA, got)
		}
		// Unrelated real write touches only its own title/slot projection.
		if err := w.lib.SetMovieSlot(ctx, library.MovieSlotChange{SlotID: slotB, State: "on_disk", SizeBytes: 4242}); err != nil {
			t.Fatal(err)
		}
		if got := roll(idA); !reflect.DeepEqual(got, beforeA) {
			t.Fatalf("unrelated write moved rollup A: %+v -> %+v", beforeA, got)
		}
		afterB := roll(idB)
		if afterB.OnDisk != 1 || afterB.SizeBytes != 4242 || afterB.Spine != "F" {
			t.Fatalf("rollup B after write = %+v, want on_disk 4242 spine F", afterB)
		}
		if afterB.Revision <= beforeB.Revision {
			t.Fatalf("real write did not move B revision %d -> %d", beforeB.Revision, afterB.Revision)
		}
		// Rename follows the search index in the same transaction family:
		// the old long literal is gone, the new one resolves to the same id.
		if err := w.lib.RenameTitle(ctx, idA, "Alpha Renamed"); err != nil {
			t.Fatal(err)
		}
		p, _, _, _ := w.titles(t, "language=en&q="+url.QueryEscape("Alpha Renamed"))
		if p.Total != 1 || p.Items[0].ID != int64(idA) {
			t.Fatalf("renamed search = %+v", p)
		}
		// Positive control: a second real change still moves only its slot.
		if err := w.lib.SetMovieSlot(ctx, library.MovieSlotChange{SlotID: slotA, State: "upgrade", SizeBytes: 7}); err != nil {
			t.Fatal(err)
		}
		if got := roll(idA); got.Spine != "U" || got.SizeBytes != 7 {
			t.Fatalf("rollup A after upgrade = %+v", got)
		}
		browseAccPass(t, "AC015")
	})

	t.Run("AC016", func(t *testing.T) {
		titles := []browseAccTitle{
			{"tmdb:ac16-1", "Zebra"}, {"tmdb:ac16-2", "apple"}, {"tmdb:ac16-3", "Álvaro"},
			{"tmdb:ac16-4", "東京物語"}, {"tmdb:ac16-5", "Ялта"}, {"tmdb:ac16-6", "한국 영화"},
		}
		w := browseAccSeed(t, titles)
		want := map[int64]bool{}
		byID := map[int64]string{}
		for _, tl := range titles {
			want[int64(w.ids[tl.meta])] = true
			byID[int64(w.ids[tl.meta])] = tl.name
		}
		byteOrder := make([]int64, 0, len(titles))
		sorted := append([]browseAccTitle{}, titles...)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i].name < sorted[j].name })
		for _, tl := range sorted {
			byteOrder = append(byteOrder, int64(w.ids[tl.meta]))
		}
		for _, lang := range []string{"en", "ja"} {
			first := w.walk(t, "language="+lang+"&limit=2")
			second := w.walk(t, "language="+lang+"&limit=2")
			if !reflect.DeepEqual(first, second) {
				t.Fatalf("%s walk not deterministic: %v vs %v", lang, first, second)
			}
			if len(first) != len(titles) {
				t.Fatalf("%s walk ids = %v, want %d canonical ids", lang, first, len(titles))
			}
			for _, id := range first {
				if !want[id] {
					t.Fatalf("%s walk invented id %d", lang, id)
				}
				delete(want, id)
			}
			if len(want) != 0 {
				t.Fatalf("%s walk lost ids %v", lang, want)
			}
			for _, tl := range titles {
				want[int64(w.ids[tl.meta])] = true
			}
			if reflect.DeepEqual(first, byteOrder) {
				t.Fatalf("%s order is raw byte order %v; want collation keys + stableID", lang, first)
			}
			_ = byID
		}
		// Overlapping membership: same canonical title, second library view.
		other, err := w.lib.AddLibrary(t.Context(), library.LibrarySpec{
			Name:     "Kids",
			Defaults: library.LibraryDefaults{NamingLanguage: "en", SearchLanguage: "en", Profile: "HD-1080p"},
			Template: []library.TemplateSlot{{Key: "movie", Primary: true}},
		})
		if err != nil {
			t.Fatal(err)
		}
		res, err := w.lib.AddMembership(t.Context(), library.MembershipRequest{
			LibraryID: other, MetadataID: w.metaIDs["tmdb:ac16-4"], Kind: "movie", Name: "東京物語",
		})
		if err != nil {
			t.Fatal(err)
		}
		if res.TitleID != w.ids["tmdb:ac16-4"] {
			t.Fatalf("second membership title = %d, want canonical %d", res.TitleID, w.ids["tmdb:ac16-4"])
		}
		p2, st, _, _ := w.titles(t, fmt.Sprintf("language=en&libraryId=%d", int64(other)))
		if st != 200 || p2.Total != 1 || p2.Items[0].ID != int64(res.TitleID) {
			t.Fatalf("second library page = %+v status=%d", p2, st)
		}
		p1, _, _, _ := w.titles(t, "language=en&limit=500")
		if p1.Total != int64(len(titles)) {
			t.Fatalf("first library total = %d, want %d (no duplication)", p1.Total, len(titles))
		}
		browseAccPass(t, "AC016")
	})

	t.Run("AC017", func(t *testing.T) {
		titles := []browseAccTitle{
			{"tmdb:ac17-ja", "東京物語"}, {"tmdb:ac17-ko", "한국 영화"}, {"tmdb:ac17-zh", "北京爱情故事"},
			{"tmdb:ac17-ru", "Ялта"}, {"tmdb:ac17-la", "Amélie"}, {"tmdb:ac17-none", "No Artwork Film"},
		}
		w := browseAccSeed(t, titles)
		for _, lang := range []string{"ja", "ko", "zh", "ru", "en"} {
			p, st, _, _ := w.titles(t, "language="+lang+"&limit=500")
			if st != 200 || p.ResolvedLanguage != lang {
				t.Fatalf("lang=%s status=%d resolved=%q", lang, st, p.ResolvedLanguage)
			}
			if p.Total != int64(len(titles)) || len(p.Items) != len(titles) {
				t.Fatalf("lang=%s total=%d items=%d, want assistive total %d", lang, p.Total, len(p.Items), len(titles))
			}
			seen := map[int64]bool{}
			for _, it := range p.Items {
				seen[it.ID] = true
			}
			for _, tl := range titles {
				if !seen[int64(w.ids[tl.meta])] {
					t.Fatalf("lang=%s lost %q", lang, tl.name)
				}
			}
		}
		// Names are served verbatim: no transliteration, no condensed rewrite.
		p, _, _, _ := w.titles(t, "language=ja&limit=500")
		byName := map[string]bool{}
		for _, it := range p.Items {
			byName[it.Name] = true
		}
		for _, tl := range titles {
			if !byName[tl.name] {
				t.Fatalf("served names %v missing %q verbatim", byName, tl.name)
			}
		}
		// Component-level facts: every renderer binds the resolved language,
		// wrappers expose setsize/posinset over the loaded window.
		read := func(rel string) string {
			b, err := os.ReadFile(filepath.Join("..", "..", rel))
			if err != nil {
				t.Fatal(err)
			}
			return string(b)
		}
		for _, rel := range []string{
			"web/src/lib/library/Poster.svelte", "web/src/lib/library/Shelf.svelte", "web/src/lib/library/Table.svelte",
		} {
			if !strings.Contains(read(rel), "lang={resolvedLanguage}") {
				t.Fatalf("%s missing lang={resolvedLanguage}", rel)
			}
		}
		for _, rel := range []string{"web/src/lib/ui/VirtualList.svelte", "web/src/lib/ui/PosterGrid.svelte"} {
			s := read(rel)
			if !strings.Contains(s, "aria-setsize") || !strings.Contains(s, "aria-posinset") {
				t.Fatalf("%s missing assistive position attributes", rel)
			}
		}
		browseAccPass(t, "AC017")
	})

	t.Run("AC018", func(t *testing.T) {
		w := browseAccSeed(t, []browseAccTitle{
			{"tmdb:ac18-up", "Up"}, {"tmdb:ac18-upper", "Upper Room"},
			{"tmdb:ac18-tokyo", "東京物語"}, {"tmdb:ac18-emile", "Émile"}, {"tmdb:ac18-et", "E.T."},
		})
		if err := w.lib.SetAliases(t.Context(), w.ids["tmdb:ac18-upper"], nil, []string{"It"}); err != nil {
			t.Fatal(err)
		}
		id := func(meta string) int64 { return int64(w.ids[meta]) }
		search := func(q string) browseAccPage {
			p, st, prob, _ := w.titles(t, "language=en&q="+url.QueryEscape(q))
			if st != 200 {
				t.Fatalf("q=%q status=%d code=%s", q, st, prob)
			}
			return p
		}
		assertIDs := func(q string, want ...int64) {
			p := search(q)
			got := browseAccIDs(p.Items)
			sort.Slice(got, func(i, j int) bool { return got[i] < got[j] })
			sort.Slice(want, func(i, j int) bool { return want[i] < want[j] })
			if len(got) != len(want) {
				t.Fatalf("q=%q ids=%v, want %v", q, got, want)
			}
			for i := range got {
				if got[i] != want[i] {
					t.Fatalf("q=%q ids=%v, want %v", q, got, want)
				}
			}
		}
		assertIDs("Up", id("tmdb:ac18-up"), id("tmdb:ac18-upper"))
		assertIDs("up", id("tmdb:ac18-up"), id("tmdb:ac18-upper"))
		assertIDs("  Up  ", id("tmdb:ac18-up"), id("tmdb:ac18-upper"))
		assertIDs("It", id("tmdb:ac18-upper"))
		assertIDs("東京", id("tmdb:ac18-tokyo"))
		assertIDs("E.T.", id("tmdb:ac18-et"))
		assertIDs("Émile", id("tmdb:ac18-emile"))
		assertIDs("e\u0301mile", id("tmdb:ac18-emile")) // decomposed == composed (NFC)
		assertIDs("emile")                              // diacritic preserved: no accent-fold match
		assertIDs("Up OR It")                           // operator-like input is one literal phrase
		assertIDs("Upper*")
		// Structured rejection: control byte, NUL, over-128-byte input.
		for _, q := range []string{"%01", "a%00b", strings.Repeat("x", 129)} {
			if _, st, prob, _ := w.titles(t, "language=en&q="+q); st != 400 || prob != "query_invalid" {
				t.Fatalf("q=%q status=%d code=%q, want 400 query_invalid", q, st, prob)
			}
		}
		// Budget: warm runs, then 22 observations; p95 within 10ms.
		for range 3 {
			search("Up")
		}
		var durs []time.Duration
		for range 22 {
			start := time.Now()
			search("Up")
			durs = append(durs, time.Since(start))
		}
		sort.Slice(durs, func(i, j int) bool { return durs[i] < durs[j] })
		p95 := durs[int(math.Ceil(0.95*float64(len(durs))))-1]
		if p95 > 10*time.Millisecond {
			t.Fatalf("search p95 = %v, want <=10ms", p95)
		}
		browseAccPass(t, "AC018")
	})

	t.Run("AC019", func(t *testing.T) {
		var titles []browseAccTitle
		for i := range 60 {
			titles = append(titles, browseAccTitle{fmt.Sprintf("tmdb:ac19-a%02d", i), fmt.Sprintf("Alpha %03d", i)})
			titles = append(titles, browseAccTitle{fmt.Sprintf("tmdb:ac19-m%02d", i), fmt.Sprintf("Mike %03d", i)})
		}
		w := browseAccSeed(t, titles)
		filter := url.QueryEscape(browseAccFilter("title", "contains", "Mike"))
		start := time.Now()
		st, raw, prob := w.do(t, http.MethodGet, "/api/v1/library/anchors?language=en&filter="+filter, "")
		anchorDur := time.Since(start)
		if st != 200 {
			t.Fatalf("anchors status=%d code=%s", st, prob)
		}
		if len(raw) >= 32<<10 {
			t.Fatalf("anchors body = %d bytes, want <32KiB", len(raw))
		}
		var anchors struct {
			Anchors []struct {
				Rank    int64  `json:"rank"`
				TitleID int64  `json:"titleId"`
				Seek    string `json:"seek"`
			} `json:"anchors"`
			Total              int64 `json:"total"`
			CollectionRevision int64 `json:"collectionRevision"`
		}
		if err := json.Unmarshal(raw, &anchors); err != nil {
			t.Fatal(err)
		}
		if anchors.Total != 60 || len(anchors.Anchors) == 0 || len(anchors.Anchors) > 500 {
			t.Fatalf("anchors total=%d count=%d", anchors.Total, len(anchors.Anchors))
		}
		if anchorDur > 100*time.Millisecond {
			t.Fatalf("anchors took %v, want <=100ms", anchorDur)
		}
		// Independent oracle: the filtered walk in title order.
		oracle := w.walk(t, "language=en&limit=500&filter="+filter)
		if len(oracle) != 60 {
			t.Fatalf("oracle walk = %d ids, want 60", len(oracle))
		}
		// 60% rank jump lands on the oracle row in one window request.
		rank := int64(36)
		start = time.Now()
		st, raw, prob = w.do(t, http.MethodGet, fmt.Sprintf(
			"/api/v1/library/window?language=en&limit=5&filter=%s&mode=rank&rank=%d&expectedCollectionRevision=%d",
			filter, rank, anchors.CollectionRevision), "")
		winDur := time.Since(start)
		if st != 200 {
			t.Fatalf("window status=%d code=%s", st, prob)
		}
		if winDur > 100*time.Millisecond {
			t.Fatalf("window took %v, want <=100ms", winDur)
		}
		var win struct {
			Page struct {
				Items []browseAccItem `json:"items"`
				Total int64           `json:"total"`
			} `json:"page"`
			StartRank    int64  `json:"startRank"`
			TargetStatus string `json:"targetStatus"`
			TargetID     *int64 `json:"targetId"`
		}
		if err := json.Unmarshal(raw, &win); err != nil {
			t.Fatal(err)
		}
		if win.TargetStatus != "found" || win.StartRank != rank || win.Page.Total != 60 ||
			len(win.Page.Items) == 0 || win.Page.Items[0].ID != oracle[rank] ||
			win.TargetID == nil || *win.TargetID != oracle[rank] {
			t.Fatalf("window = %+v, want oracle[%d]=%d first", win, rank, oracle[rank])
		}
		if !reflect.DeepEqual(browseAccIDs(win.Page.Items), oracle[rank:rank+5]) {
			t.Fatalf("window ids = %v, want %v", browseAccIDs(win.Page.Items), oracle[rank:rank+5])
		}
		// Letter jump over the unfiltered order lands on the first Mike.
		all := w.walk(t, "language=en&limit=500")
		firstMike := int64(-1)
		for i, got := range all {
			name := ""
			for _, tl := range titles {
				if int64(w.ids[tl.meta]) == got {
					name = tl.name
				}
			}
			if strings.HasPrefix(name, "Mike") {
				firstMike = int64(i)
				break
			}
		}
		st, raw, prob = w.do(t, http.MethodGet, fmt.Sprintf(
			"/api/v1/library/window?language=en&limit=5&mode=letter&letter=M&expectedCollectionRevision=%d",
			anchors.CollectionRevision), "")
		if st != 200 {
			t.Fatalf("letter window status=%d code=%s", st, prob)
		}
		if err := json.Unmarshal(raw, &win); err != nil {
			t.Fatal(err)
		}
		if win.StartRank != firstMike || len(win.Page.Items) == 0 || win.Page.Items[0].ID != all[firstMike] {
			t.Fatalf("letter window start=%d first=%d, want %d", win.StartRank, win.Page.Items[0].ID, firstMike)
		}
		// Stale revision is refused, never a stale rank read on a new total.
		st, _, prob = w.do(t, http.MethodGet, fmt.Sprintf(
			"/api/v1/library/window?language=en&mode=rank&rank=1&expectedCollectionRevision=%d",
			anchors.CollectionRevision-1), "")
		if st != 409 || prob != "cursor_stale" {
			t.Fatalf("stale window status=%d code=%q, want 409 cursor_stale", st, prob)
		}
		// Concurrent addition: old revision refusals stay honest, a fresh
		// read sees the new total with no duplicate ids.
		if _, err := w.lib.AddMembership(t.Context(), library.MembershipRequest{
			LibraryID: w.libID, MetadataID: "tmdb:ac19-new", Kind: "movie", Name: "Mike 999",
		}); err != nil {
			t.Fatal(err)
		}
		st, _, prob = w.do(t, http.MethodGet, fmt.Sprintf(
			"/api/v1/library/window?language=en&mode=rank&rank=1&expectedCollectionRevision=%d",
			anchors.CollectionRevision), "")
		if st != 409 {
			t.Fatalf("post-add stale window status=%d code=%s, want 409", st, prob)
		}
		grown := w.walk(t, "language=en&limit=500&filter="+filter)
		if len(grown) != 61 {
			t.Fatalf("grown walk = %d ids, want 61", len(grown))
		}
		seen := map[int64]bool{}
		for _, got := range grown {
			if seen[got] {
				t.Fatalf("duplicate id %d after concurrent addition", got)
			}
			seen[got] = true
		}
		browseAccPass(t, "AC019")
	})

	t.Run("AC020", func(t *testing.T) {
		var titles []browseAccTitle
		for i := range 80 {
			titles = append(titles, browseAccTitle{fmt.Sprintf("tmdb:ac20-%d", i), fmt.Sprintf("Title %03d", i)})
		}
		w := browseAccSeed(t, titles)
		// Default page is 50; the hard maximum is 500.
		p, st, _, _ := w.titles(t, "language=en")
		if st != 200 || len(p.Items) != 50 || p.Total != 80 || p.NextCursor == nil {
			t.Fatalf("default page items=%d total=%d status=%d", len(p.Items), p.Total, st)
		}
		if _, st, _, _ := w.titles(t, "language=en&limit=501"); st != 422 {
			t.Fatalf("limit=501 status=%d, want 422", st)
		}
		if _, st, _, _ := w.titles(t, "language=en&limit=0"); st != 422 {
			t.Fatalf("limit=0 status=%d, want 422", st)
		}
		if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(p.QueryFingerprint) {
			t.Fatalf("fingerprint = %q", p.QueryFingerprint)
		}
		// Spine projection bound on every row.
		for _, it := range p.Items {
			if len(it.Spine.Marks) > 24 || int64(len(it.Spine.Marks))+it.Spine.OmittedCount != it.Spine.FullCount {
				t.Fatalf("spine = %+v, want <=24 marks and full=marks+omitted", it.Spine)
			}
		}
		// Cursor binds query/sort: reuse under a different query is invalid.
		cursor := *p.NextCursor
		if _, st, prob, _ := w.titles(t, "language=en&cursor="+url.QueryEscape(cursor)); st != 200 {
			t.Fatalf("same-query continuation status=%d code=%s", st, prob)
		}
		for _, q := range []string{
			"language=en&sort=year&cursor=" + url.QueryEscape(cursor),
			"language=en&q=Title&cursor=" + url.QueryEscape(cursor),
			"language=en&cursor=bad",
		} {
			if _, st, prob, _ := w.titles(t, q); st != 400 || prob != "cursor_invalid" {
				t.Fatalf("%s status=%d code=%q, want 400 cursor_invalid", q, st, prob)
			}
		}
		// Keyset walk has no duplicates and covers the total exactly.
		all := w.walk(t, "language=en&limit=7")
		if len(all) != 80 {
			t.Fatalf("walk7 = %d ids, want 80", len(all))
		}
		seen := map[int64]bool{}
		for _, got := range all {
			if seen[got] {
				t.Fatalf("duplicate id %d in keyset walk", got)
			}
			seen[got] = true
		}
		// Payload target: long names force a continuation inside 128 KiB.
		var long []browseAccTitle
		for i := range 300 {
			long = append(long, browseAccTitle{fmt.Sprintf("tmdb:ac20L-%d", 1000+i), fmt.Sprintf("%0256d", i)})
		}
		w2 := browseAccSeed(t, long)
		p2, st, _, bodyLen := w2.titles(t, "language=en&limit=500")
		if st != 200 || bodyLen > 128<<10 {
			t.Fatalf("long page status=%d bytes=%d, want 200 within 128KiB", st, bodyLen)
		}
		if len(p2.Items) == 0 || len(p2.Items) >= 300 || p2.NextCursor == nil {
			t.Fatalf("long page rows=%d cursor=%v, want partial page with continuation", len(p2.Items), p2.NextCursor != nil)
		}
		browseAccPass(t, "AC020")
	})

	t.Run("AC021", func(t *testing.T) {
		w := browseAccSeed(t, []browseAccTitle{
			{"tmdb:ac21-a", "Film Alpha"}, {"tmdb:ac21-b", "Film Beta"}, {"tmdb:ac21-c", "Other Gamma"},
		})
		// Unauthenticated preview is refused before any resolution.
		wr := request(w.in.h, http.MethodPost, "/api/v1/library/selections",
			`{"requestId":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","operation":"monitor","monitored":true}`)
		if wr.Code == 200 {
			t.Fatal("unauthenticated preview succeeded")
		}
		st, raw, prob := w.do(t, http.MethodPost, "/api/v1/library/selections",
			`{"requestId":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","operation":"monitor","monitored":true,"query":{"language":"en","q":"Film"}}`)
		if st != 200 {
			t.Fatalf("preview status=%d code=%s body=%s", st, prob, raw)
		}
		var preview library.SelectionPreview
		if err := json.Unmarshal(raw, &preview); err != nil {
			t.Fatal(err)
		}
		if preview.ResolvedCount != 2 || len(preview.Items) != 2 {
			t.Fatalf("preview = %+v, want the two Film titles", preview)
		}
		wantSlots := map[int64]bool{int64(w.slots["tmdb:ac21-a"]): true, int64(w.slots["tmdb:ac21-b"]): true}
		for _, it := range preview.Items {
			if !wantSlots[int64(it.SlotID)] {
				t.Fatalf("preview item slot %d outside stored membership", it.SlotID)
			}
		}
		exec := func(reqID, digest string, rev int64) (int, []byte, string) {
			return w.do(t, http.MethodPost, fmt.Sprintf("/api/v1/library/selections/%d/execute", preview.SelectionID),
				fmt.Sprintf(`{"expectedRevision":%d,"requestId":"%s","payloadDigest":"%s","operation":"monitor","monitored":true}`,
					rev, reqID, digest))
		}
		// Digest mismatch is a structured conflict, never a partial apply.
		st, raw, prob = exec("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", strings.Repeat("c", 64), preview.Revision)
		if st != 409 || prob != "request_conflict" {
			t.Fatalf("bad digest status=%d code=%q body=%s, want 409 request_conflict", st, prob, raw)
		}
		// Malformed preview continuation cursor is a structured 400.
		st, _, prob = w.do(t, http.MethodGet, fmt.Sprintf(
			"/api/v1/library/selections/%d/preview?expectedRevision=%d&cursor=bad", preview.SelectionID, preview.Revision), "")
		if st != 400 || prob != "cursor_invalid" {
			t.Fatalf("bad preview cursor status=%d code=%q, want 400 cursor_invalid", st, prob)
		}
		// Own-side rename leaves the preview filter; execution must still
		// apply to the stored membership, never re-evaluate the filter.
		if err := w.lib.RenameTitle(t.Context(), w.ids["tmdb:ac21-b"], "Zeta Renamed"); err != nil {
			t.Fatal(err)
		}
		st, raw, prob = exec("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", preview.PayloadDigest, preview.Revision)
		if st != 200 {
			t.Fatalf("execute status=%d code=%s body=%s", st, prob, raw)
		}
		var receipt library.SelectionReceipt
		if err := json.Unmarshal(raw, &receipt); err != nil {
			t.Fatal(err)
		}
		if receipt.State != "complete" || receipt.ReviewedCount != 2 || receipt.AppliedCount != 2 {
			t.Fatalf("receipt = %+v, want stored membership of 2 applied", receipt)
		}
		p, _, _, _ := w.titles(t, "language=en&q=Zeta")
		if p.Total != 1 || !p.Items[0].Monitored {
			t.Fatalf("renamed stored member after execute = %+v, want monitored", p)
		}
		revAfter := p.Items[0].Revision
		// Exact replay converges without a second effect.
		st, raw, prob = exec("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", preview.PayloadDigest, preview.Revision)
		if st != 200 {
			t.Fatalf("replay status=%d code=%s body=%s", st, prob, raw)
		}
		p, _, _, _ = w.titles(t, "language=en&q=Zeta")
		if len(p.Items) != 1 || p.Items[0].Revision != revAfter {
			t.Fatalf("replay moved member revision %d -> %+v", revAfter, p.Items)
		}
		browseAccPass(t, "AC021")
	})

	t.Run("AC022", func(t *testing.T) {
		in, cookie, ts, hub := eventWorld(t, []string{auth.RightStatusRead, auth.RightLibraryRead})
		lib := library.New(in.db)
		libID, err := lib.AddLibrary(t.Context(), library.LibrarySpec{
			Name:     "Movies",
			Defaults: library.LibraryDefaults{Monitored: false, NamingLanguage: "en", SearchLanguage: "en", Profile: "HD-1080p"},
			Template: []library.TemplateSlot{{Key: "movie", Primary: true}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := lib.AddMembership(t.Context(), library.MembershipRequest{
			LibraryID: libID, MetadataID: "tmdb:ac22-a", Kind: "movie", Name: "Alpha",
		}); err != nil {
			t.Fatal(err)
		}
		b := *in.s.backend.Load()
		b.Library = lib
		in.s.Attach(b)

		seqOf := func(frameID string) int64 {
			parts := strings.Split(frameID, ".")
			n, err := strconv.ParseInt(parts[len(parts)-1], 10, 64)
			if err != nil {
				t.Fatalf("frame id %q unparseable: %v", frameID, err)
			}
			return n
		}
		publish := func(from, count int) {
			for i := range count {
				hub.Publish(events.Event{Name: events.NameMovie,
					Payload: api.EventMovie{ID: 1, CollectionRevision: int64(from + i)}})
			}
		}
		stream := openEventStream(t, ts, cookie, "")
		helloID, hello, _ := stream.next(t)
		if hello != "hello" {
			t.Fatalf("first frame = %q, want hello", hello)
		}
		// Burst: 1000 revision frames in ten batches arrive in order, none
		// duplicated (publishing ahead of the reader overflows the stream
		// queue and resyncs instead of silently dropping frames).
		prev := seqOf(helloID)
		lastID := helloID
		seen := 0
		for batch := range 10 {
			publish(batch*100+1, 100)
			for range 100 {
				id, ev, data := stream.next(t)
				if ev != events.NameMovie {
					t.Fatalf("burst frame %d event=%q data=%s, want movie", seen, ev, data)
				}
				if seq := seqOf(id); seq <= prev {
					t.Fatalf("burst frame %d id seq %d not strictly after %d (duplicate/stale)", seen, seq, prev)
				} else {
					prev = seq
				}
				lastID = id
				var payload api.EventMovie
				if err := json.Unmarshal([]byte(data), &payload); err != nil {
					t.Fatalf("burst frame %d data %q: %v", seen, data, err)
				}
				if payload.CollectionRevision != int64(seen+1) {
					t.Fatalf("burst frame %d revision=%d, want %d", seen, payload.CollectionRevision, seen+1)
				}
				seen++
			}
		}
		_ = stream.body.Close()
		// Reconnect from the last seen id: only the missed frames replay.
		publish(1001, 3)
		replay := openEventStream(t, ts, cookie, lastID)
		if _, ev, _ := replay.next(t); ev != "hello" {
			t.Fatalf("replay first frame = %q, want hello", ev)
		}
		for i := range 3 {
			id, ev, data := replay.next(t)
			if ev != events.NameMovie || seqOf(id) <= seqOf(lastID) {
				t.Fatalf("replay frame %d = %q id=%s data=%s, want missed movie only", i, ev, id, data)
			}
			var payload api.EventMovie
			if err := json.Unmarshal([]byte(data), &payload); err != nil {
				t.Fatal(err)
			}
			if payload.CollectionRevision != int64(1001+i) {
				t.Fatalf("replay frame %d revision=%d, want %d", i, payload.CollectionRevision, 1001+i)
			}
		}
		_ = replay.body.Close()
		// An unparseable cursor is an explicit resync, never a silent gap.
		stale := openEventStream(t, ts, cookie, "bogus")
		if _, ev, _ := stale.next(t); ev != "hello" {
			t.Fatalf("stale-cursor first frame = %q, want hello", ev)
		}
		if _, ev, data := stale.next(t); ev != "resync" || !strings.Contains(data, "invalid_id") {
			t.Fatalf("stale-cursor frame = %q %s, want resync invalid_id", ev, data)
		}
		_ = stale.body.Close()
		// Revoked credential: the stream route refuses after logout.
		if wr := request(in.h, http.MethodDelete, "/api/v1/session", "", "Cookie", cookie.Name+"="+cookie.Value); wr.Code != 204 {
			t.Fatalf("logout status=%d", wr.Code)
		}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, ts.URL+"/api/v1/events", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Cookie", cookie.Name+"="+cookie.Value)
		resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode == 200 {
			t.Fatal("revoked credential opened a stream")
		}
		browseAccPass(t, "AC022")
	})
}
