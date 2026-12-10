package library

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/searchtext"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// The search oracle reads title, title_alias and alias_generation with its own
// SQL and decides a hit in Go: normalize the query and each source with the
// sole helper, then match a short query as a prefix and a longer query as a
// literal substring. It calls nothing from search.go and never reads the term
// index. The fixtures use ASCII and composed accents, so the independent
// expectation does not depend on the index implementation.

type searchSource struct {
	title int64
	text  string
}

// searchSources returns every text a search may match, from the base tables.
func searchSources(ctx context.Context, q oracleQueryer) ([]searchSource, error) {
	var out []searchSource
	scan := func(rows *sql.Rows) error {
		var s searchSource
		if err := rows.Scan(&s.title, &s.text); err != nil {
			return err
		}
		out = append(out, s)
		return nil
	}
	if err := oracleCollect(ctx, q, `SELECT id, name FROM title ORDER BY id`, scan); err != nil {
		return nil, err
	}
	err := oracleCollect(ctx, q, `SELECT title_id, alias FROM title_alias
		WHERE generation_id IS NULL OR generation_id IN (SELECT id FROM alias_generation WHERE state = 'active') ORDER BY id`, scan)
	return out, err
}

func oracleSearch(sources []searchSource, raw string) []TitleID {
	term, err := searchtext.NormalizeQuery(raw)
	if err != nil {
		return nil
	}
	short := searchtext.Short(term)
	var out []TitleID
	for _, s := range sources {
		text, err := searchtext.SourceTerm(s.text)
		if err != nil {
			continue
		}
		hit := strings.Contains(text, term)
		if short {
			hit = strings.HasPrefix(text, term)
		}
		if hit && !slices.Contains(out, TitleID(s.title)) {
			out = append(out, TitleID(s.title))
		}
	}
	slices.Sort(out)
	return out
}

// minTerm is the shortest probe the random run generates; shorter input is
// covered by its own prefix cases.
const minTerm = 3

type searchWorld struct {
	t    *testing.T
	db   *store.DB
	lib  *Library
	libr LibraryID
	next int
}

func newSearchWorld(t *testing.T) *searchWorld {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "store.db"), store.Options{})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	w := &searchWorld{t: t, db: db, lib: New(db)}
	w.libr, err = w.lib.AddLibrary(t.Context(), LibrarySpec{Name: "Movies",
		Defaults: LibraryDefaults{NamingLanguage: "en", SearchLanguage: "en", Profile: "p"}, Template: []TemplateSlot{{Key: "hd", Primary: true}}})
	if err != nil {
		t.Fatalf("AddLibrary: %v", err)
	}
	return w
}

func (w *searchWorld) addTitle(name string) TitleID {
	w.t.Helper()
	w.next++
	r, err := w.lib.AddMembership(w.t.Context(), MembershipRequest{LibraryID: w.libr, MetadataID: "tmdb:" + strconv.Itoa(w.next), Kind: "movie", Name: name})
	if err != nil {
		w.t.Fatalf("AddMembership %q: %v", name, err)
	}
	return r.TitleID
}

func (w *searchWorld) aliases(id TitleID, gen *GenerationID, aliases ...string) {
	w.t.Helper()
	if err := w.lib.SetAliases(w.t.Context(), id, gen, aliases); err != nil {
		w.t.Fatalf("SetAliases %d %q: %v", id, aliases, err)
	}
}

func (w *searchWorld) stage(dataset string) GenerationID {
	w.t.Helper()
	g, err := w.lib.StageGeneration(w.t.Context(), dataset)
	if err != nil {
		w.t.Fatalf("StageGeneration: %v", err)
	}
	return g
}

// want fails unless Search(term) is exactly ids and the oracle agrees.
func (w *searchWorld) want(term string, ids ...TitleID) {
	w.t.Helper()
	got, err := w.lib.Search(w.t.Context(), term, 1000)
	if err != nil {
		w.t.Fatalf("Search %q: %v", term, err)
	}
	if !slices.Equal(got, slices.Sorted(slices.Values(ids))) {
		w.t.Fatalf("Search %q = %v, want %v", term, got, ids)
	}
	w.oracle(term)
}

// oracle fails unless Search(term) equals the oracle's answer from the base rows.
func (w *searchWorld) oracle(terms ...string) {
	w.t.Helper()
	ctx := w.t.Context()
	var src []searchSource
	if err := w.db.Read(ctx, func(tx *sql.Tx) (err error) { src, err = searchSources(ctx, tx); return }); err != nil {
		w.t.Fatalf("oracle sources: %v", err)
	}
	for _, term := range terms {
		got, err := w.lib.Search(ctx, term, 1_000_000)
		if err != nil {
			w.t.Fatalf("Search %q: %v", term, err)
		}
		if want := oracleSearch(src, term); !slices.Equal(got, want) {
			w.t.Fatalf("Search %q = %v, oracle = %v", term, got, want)
		}
	}
}

// integrityRank1 asks FTS5 to compare the index with the content rows. Without
// the rank, an external-content table checks only its own structures and
// never reads the content, so a missing posting goes unseen.
const (
	integrityRank1 = `INSERT INTO title_search_fts (title_search_fts, rank) VALUES ('integrity-check', 1)`
	integrityOwn   = `INSERT INTO title_search_fts (title_search_fts) VALUES ('integrity-check')`
)

func (w *searchWorld) integrityErr(stmt string) error {
	ctx := w.t.Context()
	return w.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, stmt)
		return err
	})
}

// integrity fails unless every normalized title and active-alias term is in
// the index, no extra term is, a stale or missing index row is an error, and
// every generation's alias_count equals the aliases it holds.
func (w *searchWorld) integrity() {
	w.t.Helper()
	w.documents()
	if err := w.integrityErr(integrityRank1); err != nil {
		w.t.Fatalf("title_search_fts integrity-check against content: %v", err)
	}
	if n := queryInt(w.t, w.db, `SELECT count(*) FROM alias_generation g
		WHERE g.alias_count <> (SELECT count(*) FROM title_alias a WHERE a.generation_id = g.id)`); n != 0 {
		w.t.Fatalf("%d generations whose alias_count differs from their aliases", n)
	}
}

func (w *searchWorld) documents() map[string]bool {
	w.t.Helper()
	want, got := map[string]bool{}, map[string]bool{}
	key := func(id int64, term string) string { return strconv.FormatInt(id, 10) + "\x00" + term }
	ctx := w.t.Context()
	if err := w.db.Read(ctx, func(tx *sql.Tx) error {
		src, err := searchSources(ctx, tx)
		if err != nil {
			return err
		}
		for _, s := range src {
			term, err := searchtext.SourceTerm(s.text)
			if err != nil {
				return err
			}
			if term != "" {
				want[key(s.title, term)] = true
			}
		}
		return oracleCollect(ctx, tx, `SELECT title_id, term FROM title_search_term`, func(rows *sql.Rows) error {
			var id int64
			var term string
			if err := rows.Scan(&id, &term); err != nil {
				return err
			}
			got[key(id, term)] = true
			return nil
		})
	}); err != nil {
		w.t.Fatal(err)
	}
	if !maps.Equal(got, want) {
		w.t.Fatalf("title terms = %#v, base-table oracle = %#v", got, want)
	}
	return want
}

// TestSearchConsistency: after each rename, alias change, deletion, activation
// and purge batch the answer equals the oracle, with no stale hit; then seeded
// random sequences of the same operations.
func TestSearchConsistency(t *testing.T) {
	t.Run("edits", func(t *testing.T) {
		w := newSearchWorld(t)
		ctx := t.Context()
		a, b := w.addTitle("Alpha Show"), w.addTitle("Bravo Show")
		w.want("alpha", a)
		w.want("show", a, b)
		w.want("ALPHA SHOW", a) // case is ignored
		w.want("lpha sho", a)   // a substring, not a prefix

		if err := w.lib.RenameTitle(ctx, a, "Charlie Film"); err != nil {
			t.Fatal(err)
		}
		w.want("alpha")
		w.want("charlie", a)
		w.want("show", b)

		w.aliases(a, nil, "nickname one", "second name")
		w.want("nickname", a)
		w.aliases(a, nil, "second name") // the first alias is gone
		w.want("nickname")
		w.want("second", a)
		w.aliases(a, nil, "second name", "second name") // duplicates collapse
		if n := queryInt(t, w.db, `SELECT count(*) FROM title_alias WHERE title_id = ?`, int64(a)); n != 1 {
			t.Fatalf("duplicate aliases stored %d rows, want 1", n)
		}
		w.aliases(a, nil) // an empty set clears it
		w.want("second")

		w.aliases(b, nil, "bee alias")
		if err := w.lib.DeleteTitle(ctx, b); err != nil {
			t.Fatal(err)
		}
		w.want("bravo")
		w.want("bee alias")
		w.want("show")
		if n := queryInt(t, w.db, `SELECT count(*) FROM title_alias`); n != 0 {
			t.Fatalf("title_alias rows after deletion = %d, want 0", n)
		}
		w.integrity()

		if err := w.lib.RenameTitle(ctx, 9999, "Unknown Title"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("RenameTitle of an unknown title = %v, want ErrNotFound", err)
		}
		if err := w.lib.SetAliases(ctx, 9999, nil, []string{"unknown"}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("SetAliases of an unknown title = %v, want ErrNotFound", err)
		}
		for _, bad := range []string{"", strings.Repeat("n", maxName+1), "bad\nname"} {
			if err := w.lib.RenameTitle(ctx, a, bad); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("RenameTitle %q = %v, want ErrInvalidInput", bad, err)
			}
		}
		for _, bad := range []string{"", strings.Repeat("a", maxAlias+1), "bad\talias"} {
			if err := w.lib.SetAliases(ctx, a, nil, []string{"good alias", bad}); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("SetAliases with %q = %v, want ErrInvalidInput", bad, err)
			}
		}
		w.want("good alias") // a rejected set wrote nothing
		w.want("charlie", a)
	})

	t.Run("limit", func(t *testing.T) {
		w := newSearchWorld(t)
		ids := []TitleID{w.addTitle("Same One"), w.addTitle("Same Two"), w.addTitle("Same Three")}
		w.aliases(ids[0], nil, "same alias") // one title reached by name and alias is one hit
		got, err := w.lib.Search(t.Context(), "same", 2)
		if err != nil || !slices.Equal(got, ids[:2]) {
			t.Fatalf("Search limit 2 = %v, %v; want %v", got, err, ids[:2])
		}
		w.want("same", ids...)
	})

	seeds := []uint64{1, 2, 3}
	if s := os.Getenv(oracleSeedEnv); s != "" {
		v, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			t.Fatalf("%s=%q: %v", oracleSeedEnv, s, err)
		}
		seeds = []uint64{v}
	}
	ops := 250
	if testing.Short() {
		ops = 80
	}
	for _, seed := range seeds {
		t.Run("random/seed"+strconv.FormatUint(seed, 10), func(t *testing.T) { searchRandomRun(t, seed, ops) })
	}
}

// searchWords is the vocabulary of random names, aliases and probe terms. It
// holds FTS syntax, so a hit that treated a term as a query would differ from
// the oracle.
var searchWords = []string{"alpha", "bravo", "charlie", "delta", "echo", "foxtrot", "golf", "hotel",
	"ab*cd", `x"yz`, "OR", "-neo", "col:on", "NEAR(a b", "AND", "(x)"}

type genModel struct{ dataset, state string }

func searchRandomRun(t *testing.T, seed uint64, ops int) {
	w := newSearchWorld(t)
	ctx := t.Context()
	rng := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	t.Logf("seed %d (replay with %s=%d), %d operations", seed, oracleSeedEnv, seed, ops)

	words := func() string {
		parts := make([]string, 1+rng.IntN(3))
		for i := range parts {
			parts[i] = searchWords[rng.IntN(len(searchWords))]
			if rng.IntN(4) == 0 {
				parts[i] = strings.ToUpper(parts[i])
			}
		}
		return strings.Join(parts, " ")
	}
	pad := func(s string) string { // an alias needs 3 bytes
		for len(s) < minTerm {
			s += "_"
		}
		return s
	}
	aliasSet := func() []string {
		set := make([]string, rng.IntN(4))
		for i := range set {
			set[i] = pad(words())
		}
		return set
	}

	var titles []TitleID
	gens := map[GenerationID]*genModel{}
	var genIDs []GenerationID
	for range 4 {
		titles = append(titles, w.addTitle(words()))
	}
	counts := map[string]int{}

	// The probes never change: every word, an upper-cased and a clipped form of
	// it, and the FTS-syntax shapes a query parser would act on.
	probes := []string{"alpha bravo", "alpha OR bravo", `"alpha"`, "alp*", "-alp", "NEAR(alpha bravo)", "alpha AND bravo", `a"b`, "OR OR", "col:on", "x*y"}
	for _, word := range searchWords {
		for _, p := range []string{word, strings.ToUpper(word), word[:min(3, len(word))], word[min(1, len(word)-1):]} {
			if len(p) >= minTerm {
				probes = append(probes, p)
			}
		}
	}
	pick := func() GenerationID { return genIDs[rng.IntN(len(genIDs))] }
	staging := func() *GenerationID { // a generation the model calls staging, else any
		var cand []GenerationID
		for _, g := range genIDs {
			if gens[g].state == "staging" {
				cand = append(cand, g)
			}
		}
		if len(cand) == 0 || rng.IntN(8) == 0 {
			g := pick()
			return &g
		}
		return &cand[rng.IntN(len(cand))]
	}
	rejected := func(err error, valid bool, what string) {
		t.Helper()
		switch {
		case valid && err != nil:
			t.Fatalf("seed %d: %s failed: %v", seed, what, err)
		case !valid && !errors.Is(err, ErrInvalidInput):
			t.Fatalf("seed %d: %s = %v, want ErrInvalidInput", seed, what, err)
		}
	}

	for i := 1; i <= ops; i++ {
		var name string
		switch roll := rng.IntN(100); {
		case roll < 12:
			name = "add title"
			titles = append(titles, w.addTitle(words()))
		case roll < 27 && len(titles) > 0:
			name = "rename"
			if err := w.lib.RenameTitle(ctx, titles[rng.IntN(len(titles))], words()); err != nil {
				t.Fatalf("seed %d op %d rename: %v", seed, i, err)
			}
		case roll < 42 && len(titles) > 0:
			name = "set manual aliases"
			if err := w.lib.SetAliases(ctx, titles[rng.IntN(len(titles))], nil, aliasSet()); err != nil {
				t.Fatalf("seed %d op %d set manual aliases: %v", seed, i, err)
			}
		case roll < 57 && len(titles) > 0 && len(genIDs) > 0:
			name = "set generation aliases"
			g := staging()
			err := w.lib.SetAliases(ctx, titles[rng.IntN(len(titles))], g, aliasSet())
			rejected(err, gens[*g].state == "staging", name)
		case roll < 64 && len(gens) < 12:
			name = "stage generation"
			ds := "ds" + strconv.Itoa(rng.IntN(2))
			g := w.stage(ds)
			gens[g] = &genModel{ds, "staging"}
			genIDs = append(genIDs, g)
		case roll < 76 && len(genIDs) > 0:
			name = "activate generation"
			g := *staging()
			m := gens[g]
			err := w.lib.ActivateGeneration(ctx, g)
			rejected(err, m.state == "staging", name)
			if err == nil {
				for _, o := range gens {
					if o.dataset == m.dataset && o.state == "active" {
						o.state = "retired"
					}
				}
				m.state = "active"
			}
		case roll < 90 && len(genIDs) > 0:
			name = "purge batch"
			g := pick()
			m := gens[g]
			left, err := w.lib.PurgeGeneration(ctx, g, 1+rng.IntN(3))
			rejected(err, m.state != "active", name)
			if err == nil {
				m.state = "retired"
				if n := queryInt(t, w.db, `SELECT count(*) FROM title_alias WHERE generation_id = ?`, int64(g)); n != left {
					t.Fatalf("seed %d op %d: purge reported %d remaining, table has %d", seed, i, left, n)
				}
			}
		case len(titles) > 1:
			name = "delete title"
			j := rng.IntN(len(titles))
			if err := w.lib.DeleteTitle(ctx, titles[j]); err != nil {
				t.Fatalf("seed %d op %d delete title: %v", seed, i, err)
			}
			titles = slices.Delete(titles, j, j+1)
		default:
			name = "add title"
			titles = append(titles, w.addTitle(words()))
		}
		counts[name]++

		// Every commit is followed by the full comparison, plus probes cut from the live texts.
		var live []searchSource
		if err := w.db.Read(ctx, func(tx *sql.Tx) (err error) { live, err = searchSources(ctx, tx); return }); err != nil {
			t.Fatal(err)
		}
		terms := slices.Clone(probes)
		for range 3 {
			if len(live) == 0 {
				break
			}
			s := live[rng.IntN(len(live))].text
			if from := rng.IntN(len(s)); len(s)-from >= minTerm {
				terms = append(terms, s[from:from+minTerm+rng.IntN(len(s)-from-minTerm+1)])
			}
		}
		func() {
			defer func() {
				if t.Failed() {
					t.Logf("seed %d failed after operation %d (%s)", seed, i, name)
				}
			}()
			w.oracle(terms...)
			w.integrity()
		}()
	}
	t.Logf("seed %d: %d operations each followed by the oracle comparison and an FTS integrity check, %d titles left, %d generations, mix %v",
		seed, ops, len(titles), len(gens), counts)
}

// TestGenerationActivation: staged aliases are invisible until activation,
// which switches atomically; a purge leaves every answer as it was; a
// generation that is not staging or not active is refused.
func TestGenerationActivation(t *testing.T) {
	w := newSearchWorld(t)
	ctx := t.Context()
	a, b := w.addTitle("Alpha Show"), w.addTitle("Bravo Show")
	w.aliases(a, nil, "manual alias")

	g1 := w.stage("titles")
	w.aliases(b, &g1, "zulu one", "zulu two")
	w.want("zulu") // staged: invisible
	w.want("manual alias", a)

	if err := w.lib.ActivateGeneration(ctx, g1); err != nil {
		t.Fatal(err)
	}
	w.want("zulu", b)

	g2 := w.stage("titles")
	w.aliases(a, &g2, "yankee one")
	w.aliases(b, &g2, "yankee two", "zulu three")
	w.want("yankee") // g2 staged: still invisible
	w.want("zulu one", b)
	w.want("zulu three")

	// A failure after the old generation is retired rolls the switch back whole.
	probe := func(sqlText string) {
		t.Helper()
		if err := w.db.Write(ctx, func(tx *sql.Tx) error { _, err := tx.ExecContext(ctx, sqlText); return err }); err != nil {
			t.Fatalf("%s: %v", sqlText, err)
		}
	}
	probe(`CREATE TRIGGER activation_probe BEFORE UPDATE ON alias_generation WHEN NEW.state = 'active' BEGIN SELECT RAISE(ABORT, 'probe'); END`)
	if err := w.lib.ActivateGeneration(ctx, g2); err == nil || !strings.Contains(err.Error(), "probe") {
		t.Fatalf("ActivateGeneration with a failing second step = %v, want the probe failure", err)
	}
	w.want("zulu one", b)
	w.want("yankee")
	if n := queryInt(t, w.db, `SELECT count(*) FROM alias_generation WHERE state = 'active'`); n != 1 {
		t.Fatalf("%d active generations after a failed activation, want 1", n)
	}
	probe(`DROP TRIGGER activation_probe`)

	if err := w.lib.ActivateGeneration(ctx, g2); err != nil {
		t.Fatal(err)
	}
	w.want("yankee", a, b)
	w.want("zulu one") // g1 retired in the same commit
	w.want("zulu three", b)
	w.want("manual alias", a)
	if n := queryInt(t, w.db, `SELECT count(*) FROM alias_generation WHERE dataset = 'titles' AND state = 'active'`); n != 1 {
		t.Fatalf("%d active generations, want 1", n)
	}

	// Purge in batches: g1's two aliases leave one batch at a time, answers unchanged.
	for _, wantLeft := range []int{1, 0, 0} {
		left, err := w.lib.PurgeGeneration(ctx, g1, 1)
		if err != nil || left != wantLeft {
			t.Fatalf("PurgeGeneration g1 = %d, %v; want %d remaining", left, err, wantLeft)
		}
		w.want("zulu three", b)
		w.want("zulu one")
		w.want("yankee", a, b)
		w.integrity()
	}

	// Refused: a generation in the wrong state, an unknown one, a bad batch.
	if err := w.lib.SetAliases(ctx, a, &g2, []string{"late alias"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("SetAliases on an active generation = %v, want ErrInvalidInput", err)
	}
	if err := w.lib.SetAliases(ctx, a, &g1, []string{"late alias"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("SetAliases on a retired generation = %v, want ErrInvalidInput", err)
	}
	if err := w.lib.ActivateGeneration(ctx, g2); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("ActivateGeneration of an active generation = %v, want ErrInvalidInput", err)
	}
	if err := w.lib.ActivateGeneration(ctx, g1); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("ActivateGeneration of a retired generation = %v, want ErrInvalidInput", err)
	}
	if _, err := w.lib.PurgeGeneration(ctx, g2, 5); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("PurgeGeneration of an active generation = %v, want ErrInvalidInput", err)
	}
	if _, err := w.lib.PurgeGeneration(ctx, g1, 0); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("PurgeGeneration batch 0 = %v, want ErrInvalidInput", err)
	}
	if _, err := w.lib.PurgeGeneration(ctx, 999, 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("PurgeGeneration of an unknown generation = %v, want ErrNotFound", err)
	}
	if err := w.lib.ActivateGeneration(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ActivateGeneration of an unknown generation = %v, want ErrNotFound", err)
	}
	if err := w.lib.SetAliases(ctx, a, new(GenerationID), []string{"late alias"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("SetAliases on an unknown generation = %v, want ErrNotFound", err)
	}
	if _, err := w.lib.StageGeneration(ctx, ""); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("StageGeneration of an empty dataset = %v, want ErrInvalidInput", err)
	}

	// An abandoned staging generation is purged and retired; its aliases never show.
	g3 := w.stage("titles")
	w.aliases(a, &g3, "abandoned one")
	if left, err := w.lib.PurgeGeneration(ctx, g3, 10); err != nil || left != 0 {
		t.Fatalf("PurgeGeneration of a staging generation = %d, %v", left, err)
	}
	if err := w.lib.SetAliases(ctx, a, &g3, []string{"after purge"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("SetAliases on a purged generation = %v, want ErrInvalidInput", err)
	}
	w.want("abandoned")

	// A second dataset keeps its own active generation.
	h := w.stage("other")
	w.aliases(a, &h, "other alias")
	if err := w.lib.ActivateGeneration(ctx, h); err != nil {
		t.Fatal(err)
	}
	w.want("other alias", a)
	w.want("yankee", a, b)
	if n := queryInt(t, w.db, `SELECT count(*) FROM alias_generation WHERE state = 'active'`); n != 2 {
		t.Fatalf("%d active generations over two datasets, want 2", n)
	}

	// A deleted title takes its generation aliases with it.
	if err := w.lib.DeleteTitle(ctx, b); err != nil {
		t.Fatal(err)
	}
	w.want("zulu three")
	w.want("yankee", a)
	w.integrity()
}

// TestSearchConsistencyIntegrityCheck: with a posting missing from the index,
// the check that compares content fails while the table's own check passes.
func TestSearchConsistencyIntegrityCheck(t *testing.T) {
	w := newSearchWorld(t)
	w.aliases(w.addTitle("Alpha Show"), nil, "manual alias")
	w.integrity()
	if err := w.integrityErr(`INSERT INTO title_search_fts (title_search_fts, rowid, text) SELECT 'delete', title_id, text FROM title_search_text`); err != nil {
		t.Fatalf("plant a missing posting: %v", err)
	}
	if err := w.integrityErr(integrityOwn); err != nil {
		t.Fatalf("the table's own integrity-check = %v, want it to pass", err)
	}
	if err := w.integrityErr(integrityRank1); err == nil {
		t.Fatal("integrity-check against content passed with a posting missing")
	}
}

// TestGenerationActivationPurgeCount: alias_count follows replacement, purge
// and title deletion, and a purge batch reports it instead of counting the
// aliases that remain.
func TestGenerationActivationPurgeCount(t *testing.T) {
	w := newSearchWorld(t)
	ctx := t.Context()
	const perTitle = 100
	var titles []TitleID
	for i := range 30 {
		titles = append(titles, w.addTitle("Title "+strconv.Itoa(i)))
	}
	big := w.stage("big")
	for i, id := range titles {
		var as []string
		for j := range perTitle {
			as = append(as, "term "+strconv.Itoa(i)+"-"+strconv.Itoa(j))
		}
		w.aliases(id, &big, as...)
	}
	count := func(g GenerationID) int {
		return queryInt(t, w.db, `SELECT alias_count FROM alias_generation WHERE id = ?`, int64(g))
	}
	if n := count(big); n != 30*perTitle {
		t.Fatalf("alias_count after staging = %d, want %d", n, 30*perTitle)
	}
	w.aliases(titles[0], &big, "term 0-0", "term 0-1") // replacement: 100 become 2
	if n := count(big); n != 29*perTitle+2 {
		t.Fatalf("alias_count after a replacement = %d, want %d", n, 29*perTitle+2)
	}
	w.integrity()
	if err := w.lib.ActivateGeneration(ctx, big); err != nil {
		t.Fatal(err)
	}
	w.want("term 5-7", titles[5])

	next := w.stage("big")
	w.aliases(titles[1], &next, "next one")
	if err := w.lib.ActivateGeneration(ctx, next); err != nil { // big is retired
		t.Fatal(err)
	}
	w.want("term 5-7")
	w.want("next one", titles[1])
	if err := w.lib.DeleteTitle(ctx, titles[29]); err != nil { // its 100 aliases go with it
		t.Fatal(err)
	}
	left := 28*perTitle + 2
	if n := count(big); n != left {
		t.Fatalf("alias_count after a title deletion = %d, want %d", n, left)
	}
	w.integrity()

	for left > 0 {
		left = max(left-700, 0)
		got, err := w.lib.PurgeGeneration(ctx, big, 700)
		if err != nil || got != left {
			t.Fatalf("PurgeGeneration big = %d, %v; want %d remaining", got, err, left)
		}
		w.want("term 5-7")
		w.want("next one", titles[1])
		w.integrity()
	}
	if n := queryInt(t, w.db, `SELECT count(*) FROM title_alias WHERE generation_id = ?`, int64(big)); n != 0 {
		t.Fatalf("%d aliases left after the purge", n)
	}

	// The remaining count comes from the maintained value: plant 1000 extra
	// on a small generation and the purge reports them, which a scan of the
	// remaining aliases could not.
	small := w.stage("small")
	w.aliases(titles[2], &small, "small one", "small two", "small three")
	if err := w.integrityErr(`UPDATE alias_generation SET alias_count = alias_count + 1000 WHERE id = ` + strconv.Itoa(int(small))); err != nil {
		t.Fatal(err)
	}
	if got, err := w.lib.PurgeGeneration(ctx, small, 1); err != nil || got != 1002 {
		t.Fatalf("PurgeGeneration small = %d, %v; want 1002 from the maintained count", got, err)
	}
}

// TestGenerationActivationSetAliasesFault: a failure after SetAliases deleted
// the old aliases, inside the same write, leaves the old aliases and their
// hits; with the fault gone the same call replaces them.
func TestGenerationActivationSetAliasesFault(t *testing.T) {
	w := newSearchWorld(t)
	ctx := t.Context()
	a := w.addTitle("Alpha Show")
	w.aliases(a, nil, "old one", "old two")
	if err := w.integrityErr(`CREATE TRIGGER alias_fault BEFORE INSERT ON title_alias WHEN NEW.alias = 'fault now'
		BEGIN SELECT RAISE(ABORT, 'fault'); END`); err != nil {
		t.Fatal(err)
	}
	replacement := []string{"new one", "fault now"} // the first insert succeeds, the second fails
	if err := w.lib.SetAliases(ctx, a, nil, replacement); err == nil || !strings.Contains(err.Error(), "fault") {
		t.Fatalf("SetAliases with a failing insert = %v, want the fault", err)
	}
	w.want("old one", a)
	w.want("old two", a)
	w.want("new one")
	if n := queryInt(t, w.db, `SELECT count(*) FROM title_alias WHERE title_id = ?`, int64(a)); n != 2 {
		t.Fatalf("%d aliases after the failed replacement, want the 2 old ones", n)
	}
	w.integrity()

	if err := w.integrityErr(`DROP TRIGGER alias_fault`); err != nil {
		t.Fatal(err)
	}
	if err := w.lib.SetAliases(ctx, a, nil, replacement); err != nil {
		t.Fatalf("SetAliases after the fault is removed: %v", err)
	}
	w.want("old one")
	w.want("old two")
	w.want("new one", a)
	w.want("fault now", a)
	w.integrity()
}

// TestSearchTermQuoted: a term holding FTS syntax is matched as text, and a
// term outside 3-128 bytes is rejected.
func TestSearchTermQuoted(t *testing.T) {
	w := newSearchWorld(t)
	ctx := t.Context()
	plain := w.addTitle("plain foo bar")
	or := w.addTitle("foo OR bar")
	quote := w.addTitle(`say "b" now`)
	star := w.addTitle("star* wars")
	near := w.addTitle("NEAR(foo bar) film")
	col := w.addTitle("col:umn one")
	dash := w.addTitle("dash -neo end")
	w.aliases(plain, nil, "foo AND bar")

	w.want("foo OR bar", or)       // not "foo or bar" as a query: plain foo bar is no hit
	w.want("foo AND bar", plain)   // an alias
	w.want(`"b"`, quote)           // the quotes are text
	w.want(`y "b" n`, quote)       // inner quotes doubled, not closing the string
	w.want("star*", star)          // not a prefix query
	w.want("sta*")                 // would match star under prefix syntax
	w.want("NEAR(foo bar)", near)  // not a NEAR query
	w.want("col:umn", col)         // not a column filter
	w.want("-neo", dash)           // not a negation
	w.want("foo bar", plain, near) // case is ignored, terms are phrases
	w.want("(foo", near)
	w.want("^foo")
	w.oracle("foo", "bar", "OR ", `"""`, `x"""`, "*** ", "a*b", "title_search:foo", "term:foo", "foo -bar")

	ok := func(term string) {
		t.Helper()
		if _, err := w.lib.Search(ctx, term, 10); err != nil {
			t.Fatalf("Search %q (%d bytes) = %v, want accepted", term, len(term), err)
		}
	}
	bad := func(term string) {
		t.Helper()
		if got, err := w.lib.Search(ctx, term, 10); !errors.Is(err, ErrInvalidInput) || got != nil {
			t.Fatalf("Search %q (%d bytes) = %v, %v; want ErrInvalidInput", term, len(term), got, err)
		}
	}
	ok("foo")
	unicodeTitle := w.addTitle("ééé cinema")
	manual := w.addTitle("manual owner")
	active := w.addTitle("active owner")
	hidden := w.addTitle("hidden owner")
	w.aliases(unicodeTitle, nil, "ééé duplicate")
	w.aliases(manual, nil, "ééé manual")
	retired := w.stage("unicode")
	w.aliases(hidden, &retired, "ééé retired")
	if err := w.lib.ActivateGeneration(ctx, retired); err != nil {
		t.Fatal(err)
	}
	visible := w.stage("unicode")
	w.aliases(active, &visible, "ééé active")
	if err := w.lib.ActivateGeneration(ctx, visible); err != nil {
		t.Fatal(err)
	}
	staging := w.stage("unicode")
	w.aliases(hidden, &staging, "ééé staging")
	wantUnicode := func(term string, limit int, want ...TitleID) {
		t.Helper()
		if got, err := w.lib.Search(ctx, term, limit); err != nil || !slices.Equal(got, want) {
			t.Fatalf("Unicode Search(%q,%d) = %v, %v; want %v", term, limit, got, err, want)
		}
	}
	wantUnicode("ééé", 10, unicodeTitle, manual, active)
	wantUnicode("ééé", 2, unicodeTitle, manual)
	wantUnicode("ééé retired", 10)
	wantUnicode("ééé staging", 10)
	wantUnicode("eee", 10)
	edge := strings.Repeat("o", 128)
	w.want(edge, w.addTitle(edge)) // 128 bytes: accepted, finds its title
	unicodeEdge := strings.Repeat("é", 64)
	unicodeLong := w.addTitle(unicodeEdge)
	wantUnicode(unicodeEdge, 10, unicodeLong)
	wantUnicode("éé", 10, unicodeTitle, manual, active, unicodeLong) // two codepoints: prefix
	bad(unicodeEdge + "x")
	ok("foo\nbar")
	ok("foo\tbar")
	w.want("foo\nbar")
	w.want("foo\tbar")
	bad("foo\x01bar")
	for _, term := range []string{"", strings.Repeat("o", 129), "foo\x00bar", "\xff\xfe\xfd\xfc"} {
		bad(term)
	}
	if _, err := w.lib.Search(ctx, "foo", 0); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("Search limit 0 = %v, want ErrInvalidInput", err)
	}
}

// TestSearchQueryPlan: Search reads through the FTS index and scans neither the
// title nor the alias table.
// TestSearchBenchQueryControl is the same production call in both builds: the
// ordinary build answers directly, the benchqueryslow build answers through the
// one tagged 25 ms delay. Results, visibility, limits, validation and
// cancellation are asserted identically; only the recorded mode differs.
func TestSearchBenchQueryControl(t *testing.T) {
	mode := "healthy"
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, s := range bi.Settings {
			if s.Key == "-tags" && strings.Contains(s.Value, "benchqueryslow") {
				mode = "query-slow"
			}
		}
	}
	w := newSearchWorld(t)
	ctx := t.Context()
	alpha := w.addTitle("search control alpha")
	beta := w.addTitle("search control beta")
	gen := w.stage("control")
	w.aliases(beta, &gen, "shared-target alias")
	if err := w.lib.ActivateGeneration(ctx, gen); err != nil {
		t.Fatalf("ActivateGeneration: %v", err)
	}
	if got, err := w.lib.Search(ctx, "search control alpha", 50); err != nil || !slices.Equal(got, []TitleID{alpha}) {
		t.Fatalf("Search alpha = %v, %v; want [%d]", got, err, alpha)
	}
	if got, err := w.lib.Search(ctx, "shared-target", 50); err != nil || !slices.Equal(got, []TitleID{beta}) {
		t.Fatalf("Search alias = %v, %v; want [%d]", got, err, beta)
	}
	if got, err := w.lib.Search(ctx, "search control", 1); err != nil || !slices.Equal(got, []TitleID{alpha}) {
		t.Fatalf("Search limit = %v, %v; want [%d]", got, err, alpha)
	}
	for _, call := range []struct {
		term  string
		limit int
	}{
		{"", 10}, {strings.Repeat("o", 129), 10}, {"foo\x00bar", 10}, {"foo\x01bar", 10}, {"foo", 0},
	} {
		if got, err := w.lib.Search(ctx, call.term, call.limit); !errors.Is(err, ErrInvalidInput) || got != nil {
			t.Fatalf("Search(%q,%d) = %v, %v; want ErrInvalidInput", call.term, call.limit, got, err)
		}
	}
	_, tagged := any(w.lib).(interface{ benchQueryDelay(context.Context) error })
	if tagged != (mode == "query-slow") {
		t.Fatalf("build mode %q disagrees with tagged helper presence %t", mode, tagged)
	}
	if tagged {
		testSearchBenchQueryWait(t)
		testMediaListBenchQueryControl(t)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if got, err := w.lib.Search(canceled, "search control", 10); !errors.Is(err, context.Canceled) || got != nil {
		t.Fatalf("Search canceled = %v, %v; want context.Canceled and no result", got, err)
	}
	expired, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer cancel()
	if got, err := w.lib.Search(expired, "search control", 10); !errors.Is(err, context.DeadlineExceeded) || got != nil {
		t.Fatalf("Search expired = %v, %v; want DeadlineExceeded and no result", got, err)
	}
	w.oracle("search control", "shared-target")
	t.Run("failed reads", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newSearchWorld(t)
			if err := w.db.Close(); err != nil {
				t.Fatal(err)
			}
			closed := w.db.Read(t.Context(), func(*sql.Tx) error { return nil })
			if closed == nil {
				t.Fatal("fixture: a store read after Close succeeded")
			}
			started := time.Now()
			if got, err := w.lib.Search(t.Context(), "search control", 10); err != closed || got != nil {
				t.Fatalf("Search closed = %v, %v; want %v and no result", got, err, closed)
			}
			if got, err := w.lib.List(t.Context(), ListQuery{}); err != closed || got.Items != nil || got.Total != 0 || got.Next != nil || got.CollectionRevision != 0 || got.Changed {
				t.Fatalf("List closed = %+v, %v; want %v and no page", got, err, closed)
			}
			if elapsed := time.Since(started); elapsed != 0 {
				t.Fatalf("failed reads paid %s of query delay, want none", elapsed)
			}
		})
	})
	t.Logf("SEARCH-CONTROL-MODE %s", mode)
}

func testSearchBenchQueryWait(t *testing.T) {
	t.Helper()
	for _, event := range []string{"snapshot", "cancel", "deadline"} {
		t.Run("Search "+event, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newSearchWorld(t)
				alpha := w.addTitle("read control alpha")
				w.addTitle("read control beta")
				ctx, cancel := context.WithCancel(t.Context())
				if event == "deadline" {
					cancel()
					ctx, cancel = context.WithTimeout(t.Context(), 10*time.Millisecond)
				}
				defer cancel()
				type answer struct {
					ids []TitleID
					err error
				}
				done := make(chan answer, 1)
				go func() {
					ids, err := w.lib.Search(ctx, "read control", 1)
					done <- answer{ids, err}
				}()
				synctest.Wait()
				select {
				case got := <-done:
					t.Fatalf("Search returned before its post-read wait: %+v", got)
				default:
				}
				if stats := w.db.Stats(); stats.Reader.InUse != 0 || stats.Writer.InUse != 0 {
					t.Fatalf("Search delay holds store resources: reader=%d writer=%d", stats.Reader.InUse, stats.Writer.InUse)
				}
				if err := w.lib.RenameTitle(t.Context(), alpha, "changed title"); err != nil {
					t.Fatal(err)
				}
				var wantErr error
				switch event {
				case "snapshot":
					time.Sleep(24 * time.Millisecond)
					synctest.Wait()
					select {
					case got := <-done:
						t.Fatalf("Search returned before 25ms: %+v", got)
					default:
					}
					time.Sleep(time.Millisecond)
				case "cancel":
					cancel()
					wantErr = context.Canceled
				case "deadline":
					time.Sleep(10 * time.Millisecond)
					wantErr = context.DeadlineExceeded
				}
				synctest.Wait()
				select {
				case got := <-done:
					if wantErr != nil {
						if got.err != wantErr || got.ids != nil {
							t.Fatalf("Search during-wait %s = %v, %v; want nil, %v", event, got.ids, got.err, wantErr)
						}
					} else if got.err != nil || !slices.Equal(got.ids, []TitleID{alpha}) {
						t.Fatalf("Search captured result = %v, %v; want [%d]", got.ids, got.err, alpha)
					}
				default:
					t.Fatalf("Search still waiting after %s event", event)
				}
			})
		})
	}
}

func TestSearchQueryPlan(t *testing.T) {
	w := newSearchWorld(t)
	alpha := w.addTitle("Plan Title")
	w.aliases(alpha, nil, "plan alias")
	beta := w.addTitle("Other Title")
	w.aliases(beta, nil, "plan second alias")

	check := func(name string, plan []string) {
		t.Helper()
		all := strings.Join(plan, "\n")
		t.Logf("%s plan:\n%s", name, all)
		if strings.Contains(all, "TEMP B-TREE") {
			t.Fatalf("%s sorts in a temp B-tree:\n%s", name, all)
		}
		for _, line := range plan {
			f := strings.Fields(line)
			if len(f) == 0 || (f[0] != "SCAN" && f[0] != "SEARCH") {
				continue
			}
			if f[1] == "title" || f[1] == "title_alias" {
				t.Fatalf("%s scans a base table: %s", name, line)
			}
		}
	}

	shortPlan := planLines(t, w.db, qSearchShort, "pl", 10)
	check("short", shortPlan)
	if !strings.Contains(strings.Join(shortPlan, "\n"), "SEARCH title_search_short USING PRIMARY KEY (prefix=?)") {
		t.Fatalf("short search does not read the prefix key:\n%s", strings.Join(shortPlan, "\n"))
	}
	short, err := searchInWorld(t, w, qSearchShort, "pl", 10)
	if err != nil || !slices.Equal(short, []TitleID{alpha, beta}) {
		t.Fatalf("short plan result = %v, %v; want [%d %d]", short, err, alpha, beta)
	}

	literalPlan := planLines(t, w.db, qSearchLiteral, `"plan"`, 10)
	check("literal", literalPlan)
	if !strings.Contains(strings.Join(literalPlan, "\n"), "VIRTUAL TABLE INDEX") {
		t.Fatalf("literal search does not read the FTS index:\n%s", strings.Join(literalPlan, "\n"))
	}
	literal, err := searchInWorld(t, w, qSearchLiteral, `"plan"`, 10)
	if err != nil || !slices.Equal(literal, []TitleID{alpha, beta}) {
		t.Fatalf("literal plan result = %v, %v; want [%d %d]", literal, err, alpha, beta)
	}

	// The gate is sensitive: a query that has to dedupe and sort fails it.
	bad := planLines(t, w.db, `SELECT DISTINCT title_id FROM title_search_term ORDER BY term`, 10)
	if !strings.Contains(strings.Join(bad, "\n"), "TEMP B-TREE") {
		t.Fatalf("plan failure fixture no longer sorts:\n%s", strings.Join(bad, "\n"))
	}
}

func searchInWorld(t *testing.T, w *searchWorld, query string, args ...any) ([]TitleID, error) {
	t.Helper()
	var out []TitleID
	err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(t.Context(), query, args...)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id TitleID
			if err := rows.Scan(&id); err != nil {
				return err
			}
			out = append(out, id)
		}
		return rows.Err()
	})
	return out, err
}

// TestLibrarySearch: one/two-codepoint input is a normalized prefix match,
// longer input is literal, aliases participate, and every invalid input is
// refused with ErrInvalidInput before SQL.
func TestLibrarySearch(t *testing.T) {
	w := newSearchWorld(t)
	up := w.addTitle("Up")
	it := w.addTitle("Other Film")
	w.aliases(it, nil, "It")
	cafe := w.addTitle("Café Noir")
	decomposed := w.addTitle("Cafe\u0301 Light")
	tokyo := w.addTitle("東京物語")
	operator := w.addTitle(`Star* "Wars" OR`)

	w.want("up", up)
	w.want("UP", up)
	w.want("it", it)
	w.want("東", tokyo)
	w.want("café", cafe, decomposed)
	w.want("cafe\u0301", cafe, decomposed)
	w.want("star*", operator)
	w.want(`"wars" or`, operator)

	// Prefix is over the normalized term: "Upper Room" joins "up", while a
	// longer literal only matches a term that contains it.
	upper := w.addTitle("Upper Room")
	w.want("up", up, upper)
	w.want("u", up, upper)
	w.want("up ", up, upper)
	w.want("upper", upper)

	for _, bad := range []string{"", "  ", "\x00", "a\x01b", "\xff", strings.Repeat("x", 129)} {
		if got, err := w.lib.Search(t.Context(), bad, 10); !errors.Is(err, ErrInvalidInput) || got != nil {
			t.Fatalf("Search(%q) = %v, %v; want nil, ErrInvalidInput", bad, got, err)
		}
	}
}

// TestLibraryBrowseSearch: the page query carries the same normalized search
// as Search, the total is the searched total, and a cursor belongs to exactly
// one normalized query.
func TestLibraryBrowseSearch(t *testing.T) {
	w := newListWorld(t, 5)
	alpha := w.titles["tmdb:101"]
	beta := w.titles["tmdb:102"]
	if err := w.lib.SetAliases(t.Context(), beta, nil, []string{"Be"}); err != nil {
		t.Fatal(err)
	}

	page, err := w.lib.Browse(t.Context(), BrowseQuery{Language: "en", Q: "al", Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 || len(page.Items) != 1 || page.Items[0].ID != alpha {
		t.Fatalf("short browse = total %d items %+v, want Alpha only", page.Total, page.Items)
	}
	page, err = w.lib.Browse(t.Context(), BrowseQuery{Language: "en", Q: "lph", Limit: 50})
	if err != nil || page.Total != 1 || page.Items[0].ID != alpha {
		t.Fatalf("literal browse = %+v, %v", page, err)
	}
	page, err = w.lib.Browse(t.Context(), BrowseQuery{Language: "en", Q: "be", Limit: 50})
	if err != nil || page.Total != 1 || page.Items[0].ID != beta {
		t.Fatalf("alias browse = %+v, %v; want Beta", page, err)
	}
	if _, err := w.lib.Browse(t.Context(), BrowseQuery{Language: "en", Q: "\x01"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("separator browse = %v, want ErrInvalidInput", err)
	}

	first, err := w.lib.Browse(t.Context(), BrowseQuery{Language: "en", Q: "filler", Limit: 2})
	if err != nil || first.Total != 5 || len(first.Items) != 2 || first.Next == nil {
		t.Fatalf("paged search = %+v, %v", first, err)
	}
	if _, err := w.lib.Browse(t.Context(), BrowseQuery{Language: "en", Q: "fille", Limit: 2, After: first.Next}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("cursor under another query = %v, want ErrInvalidInput", err)
	}
	seen := 0
	q := BrowseQuery{Language: "en", Q: "filler", Limit: 2}
	for {
		p, err := w.lib.Browse(t.Context(), q)
		if err != nil {
			t.Fatal(err)
		}
		seen += len(p.Items)
		if p.Next == nil {
			break
		}
		q.After = p.Next
	}
	if seen != 5 {
		t.Fatalf("search walk returned %d rows, want 5", seen)
	}
}

// TestSearchAliasesUnique: equal normalized aliases collapse to one term row,
// including simple case and NFC/NFD forms, and the verifier accepts what the
// schema creates.
func TestSearchAliasesUnique(t *testing.T) {
	w := newSearchWorld(t)
	title := w.addTitle("Dup Title")
	w.aliases(title, nil, "Up", "UP", "Café", "Cafe\u0301")
	rows := dump(t, w.db, `SELECT term FROM title_search_term WHERE title_id = ? ORDER BY term`, int64(title))
	if want := []string{`["café"]`, `["dup title"]`, `["up"]`}; !slices.Equal(rows, want) {
		t.Fatalf("terms = %v, want %v", rows, want)
	}
	w.want("up", title)
	w.want("café", title)
	w.integrity()

	// The same term from a title and an alias is still one row.
	if err := w.lib.RenameTitle(t.Context(), title, "Up"); err != nil {
		t.Fatal(err)
	}
	if n := queryInt(t, w.db, `SELECT count(*) FROM title_search_term WHERE title_id = ? AND term = 'up'`, int64(title)); n != 1 {
		t.Fatalf("%d rows for a shared term, want 1", n)
	}
	w.integrity()
}

// TestSearchAliasMoveVisibility: moving an alias between titles rebuilds both
// sides, and a move into a non-visible generation removes it from search.
func TestSearchAliasMoveVisibility(t *testing.T) {
	w := newSearchWorld(t)
	ctx := t.Context()
	a, b := w.addTitle("Alpha Move"), w.addTitle("Bravo Move")
	active := w.stage("move")
	w.aliases(a, &active, "moving alias")
	if err := w.lib.ActivateGeneration(ctx, active); err != nil {
		t.Fatal(err)
	}
	hidden := w.stage("hidden")
	w.aliases(b, &hidden, "retired only")
	w.want("moving alias", a)

	// Move the active alias onto b into a staging generation: neither title shows it.
	if err := w.db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE title_alias SET title_id = ?, generation_id = ? WHERE alias = 'moving alias'`, int64(b), int64(hidden))
		return needRow(res, err, "move alias")
	}); err != nil {
		t.Fatal(err)
	}
	w.want("moving alias")
	w.integrity()

	// Make it manual: only b shows it.
	if err := w.db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE title_alias SET generation_id = NULL WHERE alias = 'moving alias'`)
		return needRow(res, err, "make manual")
	}); err != nil {
		t.Fatal(err)
	}
	w.want("moving alias", b)
	w.want("alpha move", a)
	w.want("bravo move", b)
	w.integrity()
}

// TestSearchNoOpRename: an unchanged name writes no term row, whether the
// update is `name = name` or the same value.
func TestSearchNoOpRename(t *testing.T) {
	w := newSearchWorld(t)
	ctx := t.Context()
	a := w.addTitle("Stable Name")
	if err := w.db.Write(ctx, func(tx *sql.Tx) error {
		for _, stmt := range []string{
			`CREATE TABLE rename_write (operation TEXT NOT NULL) STRICT`,
			`CREATE TRIGGER rename_write_i AFTER INSERT ON title_search_term BEGIN INSERT INTO rename_write VALUES ('insert'); END`,
			`CREATE TRIGGER rename_write_d AFTER DELETE ON title_search_term BEGIN INSERT INTO rename_write VALUES ('delete'); END`,
		} {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`UPDATE title SET name = name WHERE id = ?`,
		`UPDATE title SET name = 'Stable Name' WHERE id = ?`,
	} {
		if err := w.db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `DELETE FROM rename_write`)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := w.db.Write(ctx, func(tx *sql.Tx) error {
			res, err := tx.ExecContext(ctx, stmt, int64(a))
			return needRow(res, err, "rename")
		}); err != nil {
			t.Fatal(err)
		}
		if n := queryInt(t, w.db, `SELECT count(*) FROM rename_write`); n != 0 {
			t.Fatalf("%s wrote %d term rows, want none", stmt, n)
		}
	}
	w.want("stable name", a)
	w.integrity()
}

// TestActivationEnqueuesPurge: the activation that retires a generation writes
// the required purge of exactly that row in the same transaction. A dataset
// with no active row to retire, and a refused activation, write none.
func TestActivationEnqueuesPurge(t *testing.T) {
	w := newSearchWorld(t)
	ctx := t.Context()
	title := w.addTitle("Alpha Show")

	first := w.stage("titles")
	w.aliases(title, &first, "alpha one")
	if err := w.lib.ActivateGeneration(ctx, first); err != nil {
		t.Fatal(err)
	}
	if n := queryInt(t, w.db, `SELECT count(*) FROM job`); n != 0 {
		t.Fatalf("the first activation wrote %d intents, want none: it retires nothing", n)
	}

	second := w.stage("titles")
	w.aliases(title, &second, "bravo two")
	if err := w.lib.ActivateGeneration(ctx, second); err != nil {
		t.Fatal(err)
	}
	if n := queryInt(t, w.db, `SELECT count(*) FROM job`); n != 1 {
		t.Fatalf("%d intents after the activation, want the one purge", n)
	}
	intent := func() map[string]any {
		t.Helper()
		var kind, class, lane, state, params, dedupe, key string
		var maxAttempts int
		err := w.db.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRow(`SELECT kind, class, lane, state, params, dedupe_key, concurrency_key, max_attempts FROM job`).
				Scan(&kind, &class, &lane, &state, &params, &dedupe, &key, &maxAttempts)
		})
		if err != nil {
			t.Fatal(err)
		}
		return map[string]any{"kind": kind, "class": class, "lane": lane, "state": state, "params": params, "dedupe": dedupe, "key": key, "max": maxAttempts}
	}()
	retired := "alias-generation:" + strconv.FormatInt(int64(first), 10)
	if intent["kind"] != "alias.purge" || intent["class"] != "required" || intent["lane"] != "background" ||
		intent["state"] != "queued" || intent["dedupe"] != retired || intent["key"] != retired || intent["max"] != 5 {
		t.Fatalf("the intent = %v, want the required purge of the retired generation %s", intent, retired)
	}
	if want := `{"generation":"` + strconv.FormatInt(int64(first), 10) + `"}`; intent["params"] != want {
		t.Fatalf("intent params = %v, want %s", intent["params"], want)
	}
	// The retired row is the one it names, and the new aliases are the ones that search.
	if n := queryInt(t, w.db, `SELECT count(*) FROM alias_generation WHERE state = 'retired' AND id = ?`, int64(first)); n != 1 {
		t.Fatalf("the named generation is not the retired one")
	}
	w.want("bravo two", title)
	w.want("alpha one")
	w.integrity()

	// A refused activation writes no second intent and moves nothing.
	if err := w.lib.ActivateGeneration(ctx, second); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("activating the active generation = %v, want ErrInvalidInput", err)
	}
	if n := queryInt(t, w.db, `SELECT count(*) FROM job`); n != 1 {
		t.Fatalf("%d intents after the refusal, want the one purge", n)
	}

}

func TestTitleSearchDocRebuild(t *testing.T) {
	w := newSearchWorld(t)
	ctx := t.Context()
	a, b := w.addTitle("Alpha Film"), w.addTitle("Bravo Film")
	w.aliases(a, nil, "manual one", "manual two")
	old := w.stage("rebuild")
	w.aliases(b, &old, "retired alias")
	if err := w.lib.ActivateGeneration(ctx, old); err != nil {
		t.Fatal(err)
	}
	active := w.stage("rebuild")
	w.aliases(b, &active, "active alias")
	if err := w.lib.ActivateGeneration(ctx, active); err != nil {
		t.Fatal(err)
	}
	staging := w.stage("rebuild")
	w.aliases(a, &staging, "hidden alias")
	want := w.documents()
	terms := []string{"alpha", "bravo", "film", "manual", "active", "retired", "hidden", "Filmmanual", "Film manual", "one manual"}
	w.oracle(terms...)
	w.integrity()
	if err := w.integrityErr(`INSERT INTO title_search_fts (title_search_fts) VALUES ('rebuild')`); err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(w.documents(), want) {
		t.Fatal("rebuild changed the persisted term rows")
	}
	w.oracle(terms...)
	w.integrity()
}

func TestTitleSearchDocAliasMoves(t *testing.T) {
	w := newSearchWorld(t)
	ctx := t.Context()
	a, b := w.addTitle("Alpha Film"), w.addTitle("Bravo Film")
	g := w.stage("moves")
	w.aliases(a, &g, "active alias")
	if err := w.lib.ActivateGeneration(ctx, g); err != nil {
		t.Fatal(err)
	}
	hidden := w.stage("moves")
	w.aliases(a, nil, "manual alias")
	for _, c := range []struct {
		name string
		sql  string
		args []any
	}{
		{"rename", `UPDATE title_alias SET alias = 'renamed alias' WHERE generation_id IS NULL`, nil},
		{"move visible title", `UPDATE title_alias SET title_id = ? WHERE generation_id IS NULL`, []any{int64(b)}},
		{"hide", `UPDATE title_alias SET generation_id = ? WHERE alias = 'renamed alias'`, []any{int64(hidden)}},
		{"move hidden title", `UPDATE title_alias SET title_id = ? WHERE alias = 'renamed alias'`, []any{int64(a)}},
		{"show in active generation", `UPDATE title_alias SET generation_id = ? WHERE alias = 'renamed alias'`, []any{int64(g)}},
		{"move active title", `UPDATE title_alias SET title_id = ? WHERE alias = 'renamed alias'`, []any{int64(b)}},
		{"make manual", `UPDATE title_alias SET generation_id = NULL WHERE alias = 'renamed alias'`, nil},
	} {
		t.Log(c.name)
		if err := w.db.Write(ctx, func(tx *sql.Tx) error {
			res, err := tx.ExecContext(ctx, c.sql, c.args...)
			return needRow(res, err, "alias move")
		}); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		w.oracle("alpha", "bravo", "manual", "active alias", "renamed alias", "Film renamed")
		w.integrity()
	}
	if err := w.lib.DeleteTitle(ctx, b); err != nil {
		t.Fatal(err)
	}
	w.documents()
	w.want("bravo")
	w.want("renamed alias")
	w.integrity()
}

func TestTitleSearchDocWriteAccounting(t *testing.T) {
	w := newSearchWorld(t)
	ctx := t.Context()
	a := w.addTitle("Alpha Film")
	retired := w.stage("accounting")
	w.aliases(a, &retired, "retired one", "retired two")
	if err := w.lib.ActivateGeneration(ctx, retired); err != nil {
		t.Fatal(err)
	}
	active := w.stage("accounting")
	w.aliases(a, &active, "active one", "active two")
	if err := w.lib.ActivateGeneration(ctx, active); err != nil {
		t.Fatal(err)
	}
	staging := w.stage("accounting")
	if err := w.db.Write(ctx, func(tx *sql.Tx) error {
		for _, stmt := range []string{
			`CREATE TABLE doc_write (operation TEXT NOT NULL) STRICT`,
			`CREATE TRIGGER doc_write_insert AFTER INSERT ON title_search_term BEGIN INSERT INTO doc_write VALUES ('insert'); END`,
			`CREATE TRIGGER doc_write_delete AFTER DELETE ON title_search_term BEGIN INSERT INTO doc_write VALUES ('delete'); END`,
		} {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	step := func(name string, changed bool, act func() error) {
		t.Helper()
		if err := w.db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `DELETE FROM doc_write`)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := act(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		inserts := queryInt(t, w.db, `SELECT count(*) FROM doc_write WHERE operation = 'insert'`)
		deletes := queryInt(t, w.db, `SELECT count(*) FROM doc_write WHERE operation = 'delete'`)
		if changed && (inserts == 0 || deletes == 0) || !changed && (inserts != 0 || deletes != 0) {
			t.Fatalf("%s doc inserts=%d deletes=%d, want changed=%t", name, inserts, deletes, changed)
		}
		w.documents()
		w.oracle("alpha", "manual", "active", "retired", "hidden")
		w.integrity()
		t.Logf("%s: inserts=%d deletes=%d", name, inserts, deletes)
	}
	for _, g := range []GenerationID{staging, retired} {
		for _, stmt := range []string{
			`INSERT INTO title_alias (title_id, generation_id, alias) VALUES (?, ?, 'hidden new')`,
			`UPDATE title_alias SET alias = 'hidden changed' WHERE title_id = ? AND generation_id = ? AND alias = 'hidden new'`,
			`DELETE FROM title_alias WHERE title_id = ? AND generation_id = ? AND alias = 'hidden changed'`,
		} {
			step(stmt+" generation="+strconv.FormatInt(int64(g), 10), false, func() error {
				return w.db.Write(ctx, func(tx *sql.Tx) error {
					res, err := tx.ExecContext(ctx, stmt, int64(a), int64(g))
					return needRow(res, err, "hidden alias write")
				})
			})
		}
	}
	step("manual alias", true, func() error { return w.lib.SetAliases(ctx, a, nil, []string{"manual one"}) })
	step("manual replace", true, func() error { return w.lib.SetAliases(ctx, a, nil, []string{"manual two"}) })
	step("manual clear", true, func() error { return w.lib.SetAliases(ctx, a, nil, nil) })
	step("staging aliases", false, func() error { return w.lib.SetAliases(ctx, a, &staging, []string{"hidden one", "hidden two"}) })
	step("activation", true, func() error { return w.lib.ActivateGeneration(ctx, staging) })
	purge := func(g GenerationID) {
		t.Helper()
		for remaining := 1; remaining > 0; {
			step("purge "+strconv.FormatInt(int64(g), 10), false, func() (err error) {
				remaining, err = w.lib.PurgeGeneration(ctx, g, 1)
				return err
			})
		}
	}
	purge(retired)
	purge(active)
	unused := w.stage("unused")
	step("unused staging aliases", false, func() error { return w.lib.SetAliases(ctx, a, &unused, []string{"hidden three", "hidden four"}) })
	purge(unused)
}

// TestSearchAliasSetCap: a set holds at most 128 distinct aliases, manual or
// staging; the cap applies after dedup, and a refused set writes nothing. The
// cap counts each set on its own: one title may hold a full manual set and a
// full staging set at once.
func TestSearchAliasSetCap(t *testing.T) {
	aliasSet := func(prefix string, n int) []string {
		set := make([]string, n)
		for i := range set {
			set[i] = fmt.Sprintf("%s %02d", prefix, i)
		}
		return set
	}
	docTerm := func(t *testing.T, w *searchWorld, id TitleID) string {
		t.Helper()
		var term string
		if err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRow(`SELECT text FROM title_search_text WHERE title_id = ?`, int64(id)).Scan(&term)
		}); err != nil {
			t.Fatalf("title_search_term terms: %v", err)
		}
		return term
	}
	sorted := func(in []string) string {
		c := slices.Clone(in)
		slices.Sort(c)
		return strings.Join(c, "\x01")
	}
	aliasRows := func(t *testing.T, w *searchWorld, id TitleID) []string {
		t.Helper()
		return dump(t, w.db, `SELECT id, alias FROM title_alias WHERE title_id = ? ORDER BY id`, int64(id))
	}
	refused := func(t *testing.T, err error) {
		t.Helper()
		if !errors.Is(err, ErrInvalidInput) || !strings.Contains(err.Error(), "at most 128") {
			t.Fatalf("SetAliases over the cap = %v, want ErrInvalidInput naming the 128 cap", err)
		}
	}

	t.Run("manual", func(t *testing.T) {
		w := newSearchWorld(t)
		ctx := t.Context()
		a := w.addTitle("Cap Film")
		w.aliases(a, nil, "old one", "old two")

		full := aliasSet("cap alias", 128)
		w.aliases(a, nil, full...)
		if n := queryInt(t, w.db, `SELECT count(*) FROM title_alias WHERE title_id = ?`, int64(a)); n != 128 {
			t.Fatalf("%d aliases stored, want 128", n)
		}
		wantTerm := sorted(full) + "\x01cap film"
		if got := docTerm(t, w, a); got != wantTerm {
			t.Fatalf("doc term = %q, want %q", got, wantTerm)
		}
		w.want("cap alias 00", a)
		w.want("cap alias 127", a)
		w.want("old one")
		w.integrity()

		rows, doc := aliasRows(t, w, a), docTerm(t, w, a)
		refused(t, w.lib.SetAliases(ctx, a, nil, aliasSet("over alias", 129)))
		if after := aliasRows(t, w, a); !slices.Equal(after, rows) {
			t.Fatalf("alias rows after the refusal = %v, want %v", after, rows)
		}
		if after := docTerm(t, w, a); after != doc {
			t.Fatalf("doc term after the refusal = %q, want %q", after, doc)
		}
		w.want("cap alias 00", a)
		w.want("over alias")
		w.integrity()

		w.aliases(a, nil, append(aliasSet("dedup alias", 128), "dedup alias 00")...) // 129 raw, 128 distinct
		if n := queryInt(t, w.db, `SELECT count(*) FROM title_alias WHERE title_id = ?`, int64(a)); n != 128 {
			t.Fatalf("%d aliases after dedup, want 128", n)
		}
		if got, want := docTerm(t, w, a), "cap film\x01"+sorted(aliasSet("dedup alias", 128)); got != want {
			t.Fatalf("doc term after dedup = %q, want %q", got, want)
		}
		w.aliases(a, nil, slices.Repeat([]string{"same alias"}, 129)...) // 129 raw, 1 distinct
		if n := queryInt(t, w.db, `SELECT count(*) FROM title_alias WHERE title_id = ?`, int64(a)); n != 1 {
			t.Fatalf("%d aliases after full dedup, want 1", n)
		}
		w.want("same alias", a)
		w.integrity()
	})

	t.Run("staging", func(t *testing.T) {
		w := newSearchWorld(t)
		ctx := t.Context()
		a := w.addTitle("Cap Film")
		g := w.stage("cap")
		w.aliases(a, &g, "staged one", "staged two")
		rows, doc := aliasRows(t, w, a), docTerm(t, w, a)
		refused(t, w.lib.SetAliases(ctx, a, &g, aliasSet("over alias", 129)))
		if after := aliasRows(t, w, a); !slices.Equal(after, rows) {
			t.Fatalf("staging alias rows after the refusal = %v, want %v", after, rows)
		}
		if after := docTerm(t, w, a); after != doc {
			t.Fatalf("doc term after the staging refusal = %q, want %q", after, doc)
		}
		w.want("over alias")
		w.integrity()

		w.aliases(a, &g, aliasSet("cap alias", 128)...)
		if n := queryInt(t, w.db, `SELECT count(*) FROM title_alias WHERE generation_id = ?`, int64(g)); n != 128 {
			t.Fatalf("%d staging aliases stored, want 128", n)
		}
		if got := docTerm(t, w, a); got != "cap film" {
			t.Fatalf("doc term with 128 staging aliases = %q, want the name alone", got)
		}
		w.want("cap alias")
		w.integrity()
	})

	t.Run("manual and staging", func(t *testing.T) {
		w := newSearchWorld(t)
		a := w.addTitle("Cap Film")
		g := w.stage("cap")
		manual := aliasSet("manual alias", 128)
		staged := aliasSet("staging alias", 128)
		w.aliases(a, nil, manual...)
		w.aliases(a, &g, staged...)
		if n := queryInt(t, w.db, `SELECT count(*) FROM title_alias WHERE title_id = ? AND generation_id IS NULL`, int64(a)); n != 128 {
			t.Fatalf("%d manual aliases stored, want 128", n)
		}
		if n := queryInt(t, w.db, `SELECT count(*) FROM title_alias WHERE generation_id = ?`, int64(g)); n != 128 {
			t.Fatalf("%d staging aliases stored, want 128", n)
		}
		wantTerm := "cap film\x01" + sorted(manual)
		if got := docTerm(t, w, a); got != wantTerm {
			t.Fatalf("doc term = %q, want %q", got, wantTerm)
		}
		w.want("manual alias 00", a)
		w.want("manual alias 127", a)
		w.want("staging alias")
		w.integrity()
	})
}
