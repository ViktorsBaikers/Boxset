//go:build !race

package corpus_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/parse"
	"github.com/ViktorsBaikers/Boxset/internal/parse/corpus"
)

const (
	populationsPath = "../../../testdata/parser/populations.json"
	fixtureDir      = "../../../testdata/parser"
)

// acceptedObligations are the accepted figures this repository cannot account:
// each stays a named, unresolved population declaring exactly the figure the
// feature record accepted, never a count reconciled by arithmetic.
var acceptedObligations = map[string]string{
	"accepted-approx2700-cases":   "approximately 2700 cases",
	"accepted-1504-unique-titles": "1504 unique titles",
}

// ownerAccount is the manifest's account of one scope owner of one committed
// corpus: the adapter that consumes it, how many cases and inputs it holds and
// how often every asserted key occurs.
type ownerAccount struct {
	Scope   string         `json:"scope"`
	Owner   string         `json:"owner"`
	Adapter string         `json:"adapter"`
	Cases   int            `json:"cases"`
	Inputs  int            `json:"inputs"`
	Keys    map[string]int `json:"keys"`
}

type labelAccount struct {
	Method      string `json:"method"`
	Labelled    int    `json:"labelled"`
	Unlabelled  int    `json:"unlabelled"`
	Distinct    int    `json:"distinct"`
	Overlapping int    `json:"overlapping"`
}

type appAccount struct {
	File        string         `json:"file"`
	SHA256      string         `json:"sha256"`
	Cases       int            `json:"cases"`
	Inputs      int            `json:"inputs"`
	Owners      []ownerAccount `json:"owners"`
	TitleLabels labelAccount   `json:"titleLabels"`
}

type population struct {
	Name     string `json:"name"`
	Status   string `json:"status"`
	Cases    int    `json:"cases"`
	Inputs   int    `json:"inputs"`
	Declared string `json:"declared"`
	Method   string `json:"method"`
	Source   string `json:"source"`
	Reason   string `json:"reason"`
}

type manifest struct {
	Schema      int                   `json:"schema"`
	Counting    string                `json:"counting"`
	Apps        map[string]appAccount `json:"apps"`
	Populations []population          `json:"populations"`
}

// parserMethods are the methods of parse.Parser a manifest adapter may name,
// held as typed method references: a renamed or removed method fails to
// compile here, so the manifest can never name one that does not exist.
var parserMethods = map[string]any{
	"ParseQuality":     (*parse.Parser).ParseQuality,
	"ParseTitle":       (*parse.Parser).ParseTitle,
	"ParseDirTitle":    (*parse.Parser).ParseDirTitle,
	"CleanSeriesTitle": (*parse.Parser).CleanSeriesTitle,
	"CleanMovieTitle":  (*parse.Parser).CleanMovieTitle,
}

// ownerAdapters is the adapter that consumes each owner's cases in each
// application. An adapter string is bound to its owner, not merely to a
// symbol that exists: rebinding an owner to another real method or another
// real runner must be reported.
var ownerAdapters = map[string]map[string]string{
	"series": {
		"QualityParser.ParseQuality":           "parse.Parser.ParseQuality",
		"Parser.ParseSeriesName":               "parse.Parser.ParseTitle+parse.Parser.CleanSeriesTitle",
		"Parser.ParseTitle":                    "parse.Parser.ParseTitle",
		"Parser.CleanSeriesTitle":              "parse.Parser.CleanSeriesTitle",
		"ReleaseGroupParser.ParseReleaseGroup": "internal/parse shared_parser_test.go runSeriesCorpus",
		"LanguageParser.ParseLanguages":        "internal/parse shared_parser_test.go runSeriesCorpus",
	},
	"movie": {
		"QualityParser.ParseQuality":           "parse.Parser.ParseQuality",
		"Parser.CleanMovieTitle":               "parse.Parser.CleanMovieTitle",
		"Parser.ParseMovieTitle":               "parse.Parser.ParseTitle/parse.Parser.ParseDirTitle",
		"LanguageParser.ParseLanguages":        "internal/parse shared_parser_test.go runTitleCorpus",
		"ReleaseGroupParser.ParseReleaseGroup": "internal/parse shared_parser_test.go runTitleCorpus",
	},
}

// internalOwners are the sub-parsers this package cannot call; the parse
// package's own corpus consumers run them and account every case there.
var internalOwners = map[string]bool{
	"ReleaseGroupParser.ParseReleaseGroup": true,
	"LanguageParser.ParseLanguages":        true,
}

// labelKeys are the asserted keys that carry a case's own title expectation,
// in the order a label is taken from them. An owner that asserts no title has
// no label.
var labelKeys = map[string][]string{
	"Parser.ParseTitle":       {"SeriesTitle", "SeriesTitleInfo.Title"},
	"Parser.ParseSeriesName":  {"SeriesName.CleanSeriesTitle"},
	"Parser.CleanSeriesTitle": {"$result"},
	"Parser.CleanMovieTitle":  {"$result"},
	"Parser.ParseMovieTitle":  {"PrimaryMovieTitle", "MovieTitles[0]", "MovieTitle.CleanMovieTitle"},
}

// parseDir is the package whose own corpus consumers run the sub-parsers this
// package cannot call.
const parseDir = "../../../internal/parse"

func parseSource(t *testing.T, name string) *ast.File {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(parseDir, name), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func declaresFunc(f *ast.File, symbol string) bool {
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if ok && fn.Recv == nil && fn.Name.Name == symbol {
			return true
		}
	}
	return false
}

func calledFuncs(n ast.Node) []string {
	var names []string
	ast.Inspect(n, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		if id, ok := call.Fun.(*ast.Ident); ok {
			names = append(names, id.Name)
		}
		return true
	})
	return names
}

// appLiteral is the application an if condition compares app with.
func appLiteral(expr ast.Expr) (string, bool) {
	bin, ok := expr.(*ast.BinaryExpr)
	if !ok || bin.Op != token.EQL {
		return "", false
	}
	for _, side := range []ast.Expr{bin.X, bin.Y} {
		lit, ok := side.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			continue
		}
		if s, err := strconv.Unquote(lit.Value); err == nil {
			return s, true
		}
	}
	return "", false
}

// coverageCalls is every function coverage_test.go's runCoverage calls for
// app, read from that source instead of restated here.
func coverageCalls(t *testing.T, app string) []string {
	t.Helper()
	for _, d := range parseSource(t, "coverage_test.go").Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "runCoverage" || fn.Body == nil {
			continue
		}
		var names []string
		ast.Inspect(fn.Body, func(node ast.Node) bool {
			stmt, ok := node.(*ast.IfStmt)
			if !ok {
				return true
			}
			literal, ok := appLiteral(stmt.Cond)
			if !ok {
				return true
			}
			var branch ast.Stmt = stmt.Body
			if literal != app {
				branch = stmt.Else
			}
			if branch != nil {
				names = append(names, calledFuncs(branch)...)
			}
			return false
		})
		if names == nil {
			t.Fatalf("coverage_test.go runCoverage has no branch for %s", app)
		}
		return names
	}
	t.Fatal("coverage_test.go declares no runCoverage")
	return nil
}

// ownerConsts are the owner strings internal/parse/shared_parser_test.go
// declares, read from that source.
func ownerConsts(f *ast.File) map[string]string {
	consts := map[string]string{}
	for _, d := range f.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok || len(vs.Names) != 1 || len(vs.Values) != 1 {
				continue
			}
			lit, ok := vs.Values[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING || !strings.HasPrefix(vs.Names[0].Name, "owner") {
				continue
			}
			if s, err := strconv.Unquote(lit.Value); err == nil {
				consts[vs.Names[0].Name] = s
			}
		}
	}
	return consts
}

func funcDecl(f *ast.File, symbol string) *ast.FuncDecl {
	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Name.Name == symbol {
			return fn
		}
	}
	return nil
}

// observedOwners are the owner strings the named observer dispatches: the
// owner constants its switch cases name.
func observedOwners(f *ast.File, consts map[string]string, observer string) map[string]bool {
	owners := map[string]bool{}
	fn := funcDecl(f, observer)
	if fn == nil || fn.Body == nil {
		return owners
	}
	ast.Inspect(fn.Body, func(node ast.Node) bool {
		clause, ok := node.(*ast.CaseClause)
		if !ok {
			return true
		}
		for _, expr := range clause.List {
			if id, ok := expr.(*ast.Ident); ok {
				if owner, ok := consts[id.Name]; ok {
					owners[owner] = true
				}
			}
		}
		return true
	})
	return owners
}

// scopeLiteral is the scope a filter compares cs.Scope with.
func scopeLiteral(expr ast.Expr) (string, bool) {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return "", false
	}
	switch sel.Sel.Name {
	case "ScopeQuality":
		return corpus.ScopeQuality, true
	case "ScopeTitle":
		return corpus.ScopeTitle, true
	}
	return "", false
}

// dispatchesOwner reports whether the named corpus runner of
// internal/parse/shared_parser_test.go consumes cases of scope and dispatches
// owner among them, read from that source: the observer a title runner carries
// decides the owners it dispatches, and a runner that filters cs.Scope to
// another scope consumes no case of scope at all.
func dispatchesOwner(f *ast.File, runner, owner, scope string) bool {
	fn := funcDecl(f, runner)
	if fn == nil || fn.Body == nil {
		return false
	}
	consts := ownerConsts(f)
	owners := map[string]bool{}
	filtered := false
	ast.Inspect(fn.Body, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.CompositeLit:
			id, ok := n.Type.(*ast.Ident)
			if !ok || id.Name != "titleRun" {
				return true
			}
			for _, elt := range n.Elts {
				kv, ok := elt.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				key, ok := kv.Key.(*ast.Ident)
				if !ok || key.Name != "observe" {
					continue
				}
				if observer, ok := kv.Value.(*ast.Ident); ok {
					for o := range observedOwners(f, consts, observer.Name) {
						owners[o] = true
					}
				}
			}
		case *ast.BinaryExpr:
			if n.Op != token.NEQ {
				return true
			}
			field, ok := n.X.(*ast.SelectorExpr)
			if !ok || field.Sel.Name != "Scope" {
				return true
			}
			if other, ok := scopeLiteral(n.Y); ok && other != scope {
				filtered = true
			}
		}
		return true
	})
	return !filtered && owners[owner]
}

// resolveAdapter reports why the adapter the manifest names for owner is not
// the symbol that consumes it. The adapter must be the one ownerAdapters binds
// to that owner in that application; a public adapter must also name methods
// of parse.Parser, an internal one a function the named file declares, that
// coverage_test.go calls for that application, and that dispatches that owner.
func resolveAdapter(t *testing.T, app, owner, scope, adapter string) []string {
	t.Helper()
	var bound []string
	if want, ok := ownerAdapters[app][owner]; !ok {
		bound = append(bound, fmt.Sprintf("names adapter %q, but %s of %s has no bound adapter", adapter, owner, app))
	} else if adapter != want {
		bound = append(bound, fmt.Sprintf("names adapter %q, but %s of %s is consumed by %q", adapter, owner, app, want))
	}
	if internalOwners[owner] {
		fields := strings.Fields(adapter)
		if len(fields) != 3 || fields[0] != "internal/parse" {
			return append(bound, fmt.Sprintf("names adapter %q, not internal/parse <file> <function>", adapter))
		}
		problems := bound
		if !declaresFunc(parseSource(t, fields[1]), fields[2]) {
			problems = append(problems, fmt.Sprintf("names %s, which internal/parse/%s does not declare", fields[2], fields[1]))
		}
		if !slices.Contains(coverageCalls(t, app), fields[2]) {
			problems = append(problems, fmt.Sprintf("names %s, which coverage_test.go does not call for %s", fields[2], app))
		}
		if !dispatchesOwner(parseSource(t, fields[1]), fields[2], owner, scope) {
			problems = append(problems, fmt.Sprintf("names %s, which dispatches no case of %s in scope %s", fields[2], owner, scope))
		}
		return problems
	}
	if adapter == "" {
		return append(bound, "names no adapter")
	}
	problems := bound
	for _, name := range strings.FieldsFunc(adapter, func(r rune) bool { return r == '+' || r == '/' }) {
		parts := strings.Split(name, ".")
		if len(parts) != 3 || parts[0] != "parse" || parts[1] != "Parser" {
			problems = append(problems, fmt.Sprintf("names %q, which is no method of parse.Parser", name))
			continue
		}
		if _, ok := parserMethods[parts[2]]; !ok {
			problems = append(problems, fmt.Sprintf("names parse.Parser.%s, which does not exist", parts[2]))
		}
	}
	return problems
}

func readManifest(t *testing.T) manifest {
	t.Helper()
	data, err := os.ReadFile(populationsPath)
	if err != nil {
		t.Fatal(err)
	}
	var m manifest
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		t.Fatalf("populations: %v", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		t.Fatal("populations: content after the manifest object")
	}
	return m
}

func readFixture(t *testing.T, app string) (*corpus.Corpus, string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(fixtureDir, app+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := corpus.Read(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("%s corpus: %v", app, err)
	}
	sum := sha256.Sum256(data)
	return c, hex.EncodeToString(sum[:])
}

// labelOf is how one title case is labelled: the case's own asserted title
// expectation, never the release name it was parsed from.
type labelOf func(cs corpus.Case, names []string) (string, bool)

// titleLabel is the case's own asserted title, or false when it asserts none.
func titleLabel(cs corpus.Case, _ []string) (string, bool) {
	for _, key := range labelKeys[cs.ScopeOwner] {
		v, ok := cs.Expected[key]
		if !ok {
			continue
		}
		if v.Kind == corpus.KindString || v.Kind == corpus.KindEnum {
			return v.Str, true
		}
	}
	return "", false
}

// fileNameLabel labels a case with its own release name. It is the mutant the
// accounting must reject: a file name is not an asserted title.
func fileNameLabel(_ corpus.Case, names []string) (string, bool) {
	if len(names) == 0 {
		return "", false
	}
	return names[0], true
}

func inputCount(cs corpus.Case, tc corpus.TimeContext) (int, error) {
	names, err := cs.Inputs(tc)
	if err != nil {
		return 0, err
	}
	return len(names), nil
}

// account recomputes the whole manifest from the committed corpora and returns
// every disagreement. It never reads a count from the manifest to compare it
// with itself.
func account(t *testing.T, m manifest, corpora map[string]*corpus.Corpus, hashes map[string]string, label labelOf) []string {
	t.Helper()
	var problems []string
	tc := corpus.TimeContext{Now: time.Unix(0, 0).UTC(), Location: time.UTC}
	if m.Schema != 1 || m.Counting == "" {
		problems = append(problems, fmt.Sprintf("manifest schema %d counting %q", m.Schema, m.Counting))
	}
	if len(m.Apps) != len(corpora) {
		problems = append(problems, fmt.Sprintf("manifest accounts %d applications, the fixtures hold %d", len(m.Apps), len(corpora)))
	}
	totalCases, totalInputs := 0, 0
	for _, app := range corpus.SortedKeys(corpora) {
		c := corpora[app]
		got, ok := m.Apps[app]
		if !ok {
			problems = append(problems, app+": no account")
			continue
		}
		if got.File != app+".jsonl" {
			problems = append(problems, fmt.Sprintf("%s: accounts file %q", app, got.File))
		}
		if got.SHA256 != hashes[app] {
			problems = append(problems, fmt.Sprintf("%s: sha256 %s, fixture %s", app, got.SHA256, hashes[app]))
		}
		perOwner := map[string]ownerAccount{}
		for _, o := range got.Owners {
			id := o.Scope + "|" + o.Owner
			if _, dup := perOwner[id]; dup {
				problems = append(problems, app+": owner "+id+" is credited twice")
			}
			perOwner[id] = o
		}
		seen := map[string]bool{}
		seenOwner := map[string]bool{}
		cases, inputs := 0, 0
		labels := map[string]int{}
		labelled, unlabelled := 0, 0
		for _, cs := range c.Cases {
			id := cs.Scope + "|" + cs.ScopeOwner
			if seen[cs.ID] {
				problems = append(problems, app+": case "+cs.ID+" is credited twice")
			}
			seen[cs.ID] = true
			seenOwner[id] = true
			n, err := inputCount(cs, tc)
			if err != nil {
				problems = append(problems, fmt.Sprintf("%s: %v", cs.ID, err))
				continue
			}
			cases++
			inputs += n
			o, ok := perOwner[id]
			if !ok {
				problems = append(problems, app+": owner "+id+" is not accounted")
				continue
			}
			for _, key := range corpus.SortedKeys(cs.Expected) {
				if _, ok := o.Keys[key]; !ok {
					problems = append(problems, fmt.Sprintf("%s: case %s asserts key %q that owner %s does not account", app, cs.ID, key, id))
				}
			}
			if cs.Scope != corpus.ScopeTitle {
				continue
			}
			names, err := cs.Inputs(tc)
			if err != nil {
				problems = append(problems, fmt.Sprintf("%s: %v", cs.ID, err))
				continue
			}
			text, ok := label(cs, names)
			if !ok {
				unlabelled++
				continue
			}
			labelled++
			labels[text]++
		}
		for id, o := range perOwner {
			for _, problem := range resolveAdapter(t, app, o.Owner, o.Scope, o.Adapter) {
				problems = append(problems, fmt.Sprintf("%s: owner %s %s", app, id, problem))
			}
			if !seenOwner[id] {
				problems = append(problems, app+": accounted owner "+id+" holds no case")
			}
			if o.Cases != countOwner(c, o.Scope, o.Owner) {
				problems = append(problems, fmt.Sprintf("%s: owner %s accounts %d cases, the corpus holds %d", app, id, o.Cases, countOwner(c, o.Scope, o.Owner)))
			}
			if o.Inputs != countOwnerInputs(c, o.Scope, o.Owner, tc) {
				problems = append(problems, fmt.Sprintf("%s: owner %s accounts %d inputs, the corpus holds %d", app, id, o.Inputs, countOwnerInputs(c, o.Scope, o.Owner, tc)))
			}
			for key, n := range o.Keys {
				if want := countOwnerKey(c, o.Scope, o.Owner, key); want != n {
					problems = append(problems, fmt.Sprintf("%s: owner %s key %s accounts %d, the corpus holds %d", app, id, key, n, want))
				}
			}
		}
		if got.Cases != cases {
			problems = append(problems, fmt.Sprintf("%s: accounts %d cases, the corpus holds %d", app, got.Cases, cases))
		}
		if got.Inputs != inputs {
			problems = append(problems, fmt.Sprintf("%s: accounts %d inputs, the corpus holds %d", app, got.Inputs, inputs))
		}
		overlapping := 0
		for _, n := range labels {
			if n > 1 {
				overlapping += n
			}
		}
		want := labelAccount{Labelled: labelled, Unlabelled: unlabelled, Distinct: len(labels), Overlapping: overlapping}
		if got.TitleLabels.Labelled != want.Labelled || got.TitleLabels.Unlabelled != want.Unlabelled ||
			got.TitleLabels.Distinct != want.Distinct || got.TitleLabels.Overlapping != want.Overlapping {
			problems = append(problems, fmt.Sprintf("%s: title labels %+v, the corpus holds %+v", app, got.TitleLabels, want))
		}
		if got.TitleLabels.Method == "" {
			problems = append(problems, app+": title labels have no counting method")
		}
		totalCases += cases
		totalInputs += inputs
	}
	accounted := 0
	seenAccepted := map[string]bool{}
	for _, p := range m.Populations {
		if declared, ok := acceptedObligations[p.Name]; ok {
			seenAccepted[p.Name] = true
			if p.Status != "unresolved" {
				problems = append(problems, "population "+p.Name+" has status "+p.Status+", want unresolved")
			}
			if p.Declared != declared {
				problems = append(problems, fmt.Sprintf("population %s declares %q, want %q", p.Name, p.Declared, declared))
			}
		}
		switch p.Status {
		case "accounted":
			accounted++
			if p.Cases != totalCases || p.Inputs != totalInputs {
				problems = append(problems, fmt.Sprintf("population %s accounts %d cases and %d inputs, the corpora hold %d and %d", p.Name, p.Cases, p.Inputs, totalCases, totalInputs))
			}
			if p.Method == "" || p.Source == "" {
				problems = append(problems, "population "+p.Name+" has no counting method or source")
			}
		case "unresolved":
			if p.Declared == "" || p.Reason == "" {
				problems = append(problems, "population "+p.Name+" has no declared figure or unresolved reason")
			}
			if p.Cases != 0 || p.Inputs != 0 {
				problems = append(problems, "population "+p.Name+" is unresolved and must not carry counted cases or inputs")
			}
		default:
			problems = append(problems, "population "+p.Name+" has status "+p.Status)
		}
	}
	if accounted != 1 {
		problems = append(problems, fmt.Sprintf("%d accounted populations, want exactly the locked one", accounted))
	}
	for _, name := range corpus.SortedKeys(acceptedObligations) {
		if !seenAccepted[name] {
			problems = append(problems, "population "+name+" is not declared")
		}
	}
	return problems
}

func countOwner(c *corpus.Corpus, scope, owner string) int {
	n := 0
	for _, cs := range c.Cases {
		if cs.Scope == scope && cs.ScopeOwner == owner {
			n++
		}
	}
	return n
}

func countOwnerInputs(c *corpus.Corpus, scope, owner string, tc corpus.TimeContext) int {
	n := 0
	for _, cs := range c.Cases {
		if cs.Scope != scope || cs.ScopeOwner != owner {
			continue
		}
		if k, err := inputCount(cs, tc); err == nil {
			n += k
		}
	}
	return n
}

func countOwnerKey(c *corpus.Corpus, scope, owner, key string) int {
	n := 0
	for _, cs := range c.Cases {
		if cs.Scope == scope && cs.ScopeOwner == owner {
			if _, ok := cs.Expected[key]; ok {
				n++
			}
		}
	}
	return n
}

// TestPopulationsAccountEveryLockedCase asserts that the population manifest
// accounts every case, input, asserted key, owner and adapter of both
// committed corpora, that the title labels are the cases' own asserted titles
// and that every accepted figure the repository cannot account stays
// explicitly unresolved instead of being reconciled by arithmetic.
func TestPopulationsAccountEveryLockedCase(t *testing.T) {
	m := readManifest(t)
	corpora := map[string]*corpus.Corpus{}
	hashes := map[string]string{}
	for _, app := range []string{"series", "movie"} {
		corpora[app], hashes[app] = readFixture(t, app)
	}
	problems := account(t, m, corpora, hashes, titleLabel)
	for _, p := range problems {
		t.Error(p)
	}
	if len(problems) != 0 {
		return
	}
	var names []string
	for _, p := range m.Populations {
		names = append(names, p.Name+"="+p.Status)
	}
	sort.Strings(names)
	t.Logf("populations apps=%d cases=%d inputs=%d %v", len(m.Apps), m.Apps["series"].Cases+m.Apps["movie"].Cases,
		m.Apps["series"].Inputs+m.Apps["movie"].Inputs, names)
}

// reachAccount is what one corpus contributed to the adapter run: the
// problems found, the cases whose adapter branch executed here and the cases
// deferred to the parse package's own corpus consumers, per owner.
type reachAccount struct {
	problems []string
	ran      int
	deferred map[string]int
}

// reach runs the public adapter of every case of both corpora on every input,
// so an accounted public adapter is one that actually ran. A bounded
// title_unrecognized answer is a reached adapter, not a failure. A case whose
// sub-parser is not public is deferred, never counted as run.
func reach(p *parse.Parser, app string, c *corpus.Corpus) reachAccount {
	out := reachAccount{deferred: map[string]int{}}
	problems := out.problems
	kind := parse.KindSeries
	if app == "movie" {
		kind = parse.KindMovie
	}
	tc := corpus.TimeContext{Now: time.Unix(0, 0).UTC(), Location: time.UTC}
	ctx := context.Background()
	unrecognized := func(err error) bool {
		var re *parse.ReasonError
		return errors.As(err, &re) && re.Reason.Code == "title_unrecognized"
	}
	for _, cs := range c.Cases {
		names, err := cs.Inputs(tc)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", cs.ID, err))
			continue
		}
		executed, deferred := false, ""
		for _, name := range names {
			switch cs.ScopeOwner {
			case "QualityParser.ParseQuality":
				executed = true
				if _, err := p.ParseQuality(ctx, name, kind); err != nil {
					problems = append(problems, fmt.Sprintf("%s %q: %v", cs.ID, name, err))
				}
			case "Parser.ParseTitle", "Parser.ParseSeriesName":
				executed = true
				if _, err := p.ParseTitle(ctx, name, kind); err != nil && !unrecognized(err) {
					problems = append(problems, fmt.Sprintf("%s %q: %v", cs.ID, name, err))
				} else if err != nil {
					if _, err := p.CleanSeriesTitle(name); err != nil {
						problems = append(problems, fmt.Sprintf("%s %q: %v", cs.ID, name, err))
					}
				}
			case "Parser.CleanSeriesTitle":
				executed = true
				if _, err := p.CleanSeriesTitle(name); err != nil {
					problems = append(problems, fmt.Sprintf("%s %q: %v", cs.ID, name, err))
				}
			case "Parser.CleanMovieTitle":
				executed = true
				if _, err := p.CleanMovieTitle(name); err != nil {
					problems = append(problems, fmt.Sprintf("%s %q: %v", cs.ID, name, err))
				}
			case "Parser.ParseMovieTitle":
				executed = true
				parseTitle := p.ParseTitle
				if cs.Expected["$isDir"].Bool {
					parseTitle = p.ParseDirTitle
				}
				if _, err := parseTitle(ctx, name, kind); err != nil && !unrecognized(err) {
					problems = append(problems, fmt.Sprintf("%s %q: %v", cs.ID, name, err))
				}
			case "ReleaseGroupParser.ParseReleaseGroup", "LanguageParser.ParseLanguages":
				// The sub-parsers are not public; the parse package's own corpus
				// consumers run them and account every case there.
				deferred = cs.ScopeOwner
			default:
				problems = append(problems, fmt.Sprintf("%s: no adapter for owner %q", cs.ID, cs.ScopeOwner))
			}
		}
		if executed {
			out.ran++
		} else if deferred != "" {
			out.deferred[deferred]++
		}
	}
	out.problems = problems
	return out
}

// TestPopulationAdaptersRunEveryCase runs the public adapter of every case
// this package can call on every input, and reports the owners it defers to
// the parse package's own corpus consumers.
func TestPopulationAdaptersRunEveryCase(t *testing.T) {
	p, err := parse.NewParser(parse.Options{Now: func() time.Time { return time.Unix(0, 0).UTC() }, Location: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	ran, deferred := 0, map[string]int{}
	for _, app := range []string{"series", "movie"} {
		c, _ := readFixture(t, app)
		got := reach(p, app, c)
		for _, problem := range got.problems {
			t.Error(problem)
		}
		ran += got.ran
		for owner, n := range got.deferred {
			deferred[owner] += n
		}
	}
	if ran == 0 {
		t.Fatal("no case ran")
	}
	var owners []string
	for owner, n := range deferred {
		owners = append(owners, fmt.Sprintf("%s=%d", owner, n))
	}
	sort.Strings(owners)
	t.Logf("population-adapters cases=%d deferred=%s", ran, strings.Join(owners, " "))
}

// TestPopulationAccountingDiscriminates asserts that the accounting reports
// each way a population account can be wrong: a dropped asserted key, a
// skipped adapter, an adapter that names no real symbol for its owner, an
// adapter bound to another owner, a runner that consumes nothing of its
// owner, a case id credited twice, a case credited twice, a relabelled scope
// and a title label taken from the file name, an owner rebound to a runner
// that dispatches none of its cases, and a removed or rewritten accepted
// obligation.
func TestPopulationAccountingDiscriminates(t *testing.T) {
	m := readManifest(t)
	corpora := map[string]*corpus.Corpus{}
	hashes := map[string]string{}
	for _, app := range []string{"series", "movie"} {
		corpora[app], hashes[app] = readFixture(t, app)
	}
	if problems := account(t, m, corpora, hashes, titleLabel); len(problems) != 0 {
		t.Fatalf("the committed manifest is not accounted: %v", problems)
	}

	clone := func() manifest {
		var out manifest
		data, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	t.Run("dropped key", func(t *testing.T) {
		mutant := clone()
		owner := &mutant.Apps["series"].Owners[0]
		for key := range owner.Keys {
			delete(owner.Keys, key)
			break
		}
		if problems := account(t, mutant, corpora, hashes, titleLabel); len(problems) == 0 {
			t.Fatal("a dropped asserted key is not reported")
		}
	})

	t.Run("skipped adapter", func(t *testing.T) {
		mutant := clone()
		mutant.Apps["movie"].Owners[0].Adapter = ""
		if problems := account(t, mutant, corpora, hashes, titleLabel); len(problems) == 0 {
			t.Fatal("an adapter that is not bound to its owner is not reported")
		}
	})

	t.Run("runner of the other application", func(t *testing.T) {
		mutant := clone()
		for i := range mutant.Apps["series"].Owners {
			if mutant.Apps["series"].Owners[i].Owner == "LanguageParser.ParseLanguages" {
				mutant.Apps["series"].Owners[i].Adapter = "internal/parse shared_parser_test.go runTitleCorpus"
			}
		}
		if problems := account(t, mutant, corpora, hashes, titleLabel); len(problems) == 0 {
			t.Fatal("a runner that consumes the other corpus is not reported")
		}
	})

	t.Run("runner that does not exist", func(t *testing.T) {
		mutant := clone()
		for i := range mutant.Apps["movie"].Owners {
			if mutant.Apps["movie"].Owners[i].Owner == "LanguageParser.ParseLanguages" {
				mutant.Apps["movie"].Owners[i].Adapter = "internal/parse shared_parser_test.go runNoCorpus"
			}
		}
		problems := account(t, mutant, corpora, hashes, titleLabel)
		if !slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, "does not declare") }) {
			t.Fatalf("a runner that no file declares is not reported: %v", problems)
		}
	})

	t.Run("adapter of another owner", func(t *testing.T) {
		mutant := clone()
		for i := range mutant.Apps["movie"].Owners {
			if mutant.Apps["movie"].Owners[i].Owner == "Parser.CleanMovieTitle" {
				mutant.Apps["movie"].Owners[i].Adapter = "parse.Parser.CleanSeriesTitle"
			}
		}
		problems := account(t, mutant, corpora, hashes, titleLabel)
		if !slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, "is consumed by") }) {
			t.Fatalf("an adapter bound to another owner is not reported: %v", problems)
		}
	})

	t.Run("runner that consumes neither release groups nor languages", func(t *testing.T) {
		mutant := clone()
		for i := range mutant.Apps["series"].Owners {
			if mutant.Apps["series"].Owners[i].Owner == "ReleaseGroupParser.ParseReleaseGroup" {
				mutant.Apps["series"].Owners[i].Adapter = "internal/parse shared_parser_test.go runQualityCorpus"
			}
		}
		problems := account(t, mutant, corpora, hashes, titleLabel)
		if !slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, "is consumed by") }) {
			t.Fatalf("a runner that consumes no release group is not reported: %v", problems)
		}
	})

	t.Run("owner rebound on both sides", func(t *testing.T) {
		const owner = "ReleaseGroupParser.ParseReleaseGroup"
		const runner = "internal/parse shared_parser_test.go runQualityCorpus"
		want := ownerAdapters["series"][owner]
		ownerAdapters["series"][owner] = runner
		t.Cleanup(func() { ownerAdapters["series"][owner] = want })
		mutant := clone()
		for i := range mutant.Apps["series"].Owners {
			if mutant.Apps["series"].Owners[i].Owner == owner {
				mutant.Apps["series"].Owners[i].Adapter = runner
			}
		}
		problems := account(t, mutant, corpora, hashes, titleLabel)
		if !slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, "dispatches no case of") }) {
			t.Fatalf("a runner that dispatches no case of its owner is not reported: %v", problems)
		}
	})

	t.Run("owner rebound in the binding alone", func(t *testing.T) {
		const owner = "LanguageParser.ParseLanguages"
		want := ownerAdapters["movie"][owner]
		ownerAdapters["movie"][owner] = "internal/parse shared_parser_test.go runQualityCorpus"
		t.Cleanup(func() { ownerAdapters["movie"][owner] = want })
		if problems := account(t, m, corpora, hashes, titleLabel); len(problems) == 0 {
			t.Fatal("an owner rebound in the binding alone is not reported")
		}
	})

	t.Run("accepted obligation removed", func(t *testing.T) {
		mutant := clone()
		kept := mutant.Populations[:0]
		for _, p := range mutant.Populations {
			if p.Name != "accepted-1504-unique-titles" {
				kept = append(kept, p)
			}
		}
		mutant.Populations = kept
		problems := account(t, mutant, corpora, hashes, titleLabel)
		if !slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, "is not declared") }) {
			t.Fatalf("a removed accepted obligation is not reported: %v", problems)
		}
	})

	t.Run("accepted figure rewritten", func(t *testing.T) {
		mutant := clone()
		for i := range mutant.Populations {
			if mutant.Populations[i].Name == "accepted-approx2700-cases" {
				mutant.Populations[i].Declared = "2700 cases"
			}
		}
		problems := account(t, mutant, corpora, hashes, titleLabel)
		if !slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, "want \"approximately 2700 cases\"") }) {
			t.Fatalf("a rewritten accepted figure is not reported: %v", problems)
		}
	})

	t.Run("method that does not exist", func(t *testing.T) {
		mutant := clone()
		mutant.Apps["movie"].Owners[0].Adapter = "parse.Parser.ParseNothing"
		if problems := account(t, mutant, corpora, hashes, titleLabel); len(problems) == 0 {
			t.Fatal("a method that parse.Parser does not have is not reported")
		}
	})

	t.Run("duplicate case id", func(t *testing.T) {
		duplicated := *corpora["series"]
		duplicated.Cases = append(append([]corpus.Case(nil), duplicated.Cases...), duplicated.Cases[0])
		mutant := map[string]*corpus.Corpus{"series": &duplicated, "movie": corpora["movie"]}
		problems := account(t, m, mutant, hashes, titleLabel)
		if !slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, "is credited twice") }) {
			t.Fatal("a case id credited twice is not reported")
		}
	})

	t.Run("duplicate credit", func(t *testing.T) {
		mutant := clone()
		mutant.Apps["series"].Owners[0].Cases++
		for i := range mutant.Populations {
			if mutant.Populations[i].Status == "accounted" {
				mutant.Populations[i].Cases++
			}
		}
		if problems := account(t, mutant, corpora, hashes, titleLabel); len(problems) == 0 {
			t.Fatal("a case credited twice is not reported")
		}
	})

	t.Run("relabelled scope", func(t *testing.T) {
		mutant := clone()
		for i := range mutant.Apps["movie"].Owners {
			if mutant.Apps["movie"].Owners[i].Scope == corpus.ScopeTitle {
				mutant.Apps["movie"].Owners[i].Scope = corpus.ScopeQuality
				break
			}
		}
		if problems := account(t, mutant, corpora, hashes, titleLabel); len(problems) == 0 {
			t.Fatal("a relabelled scope is not reported")
		}
	})

	t.Run("file name as title label", func(t *testing.T) {
		if problems := account(t, m, corpora, hashes, fileNameLabel); len(problems) == 0 {
			t.Fatal("title labels taken from the file name are not reported")
		}
	})
}
