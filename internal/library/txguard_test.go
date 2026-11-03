package library

import (
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The writer transaction holds no network, filesystem, regex or worker wait.
// The guard parses the non-test files of internal/library and internal/store
// and rejects the packages that would let a Write closure wait on one, and in
// the library any goroutine or channel operation except the tagged post-read wait.

// forbiddenImport reports whether an import path is net, os, regexp, a regexp2
// module, sync, or the parser package, including their sub-packages.
func forbiddenImport(path string) bool {
	switch strings.SplitN(path, "/", 2)[0] {
	case "net", "os", "regexp", "sync":
		return true
	}
	return strings.Contains(path, "regexp2") ||
		strings.HasSuffix(path, "/internal/parse") || strings.Contains(path, "/internal/parse/")
}

// storeSyncUse is the store's existing use of sync outside any transaction:
// store.go guards the reader-pool resize with a Mutex and conn.go counts
// connects with atomics. Neither runs inside a Write closure. Any other file or
// any other sync import in the store fails the guard.
var storeSyncUse = map[string]string{"store.go": "sync", "conn.go": "sync/atomic"}

// guardViolations lists the rule breaks in one parsed file. concurrency also
// forbids goroutines and channel operations; exempt names one import to allow.
func guardViolations(fset *token.FileSet, f *ast.File, concurrency bool, exempt string) []string {
	var out []string
	at := func(p token.Pos, what string) {
		out = append(out, fset.Position(p).String()+": "+what)
	}
	for _, imp := range f.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err == nil && path != exempt && forbiddenImport(path) {
			at(imp.Pos(), "imports "+path)
		}
	}
	if !concurrency {
		return out
	}
	allowed := benchWaitNodes(f)
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.GoStmt:
			at(n.Pos(), "go statement")
		case *ast.ChanType:
			at(n.Pos(), "channel type")
		case *ast.SendStmt:
			at(n.Pos(), "channel send")
		case *ast.SelectStmt:
			if !allowed[n] {
				at(n.Pos(), "select statement")
			}
		case *ast.UnaryExpr:
			if n.Op == token.ARROW && !allowed[n] {
				at(n.Pos(), "channel receive")
			}
		}
		return true
	})
	return out
}

// Only the tagged post-read method may wait; node identity keeps its branches scanned.
func benchWaitNodes(f *ast.File) map[ast.Node]bool {
	tags := 0
	for _, group := range f.Comments {
		for _, comment := range group.List {
			if comment.Pos() >= f.Package || !constraint.IsGoBuild(comment.Text) {
				continue
			}
			expr, err := constraint.Parse(comment.Text)
			tag, ok := expr.(*constraint.TagExpr)
			if err != nil || !ok || tag.Tag != "benchqueryslow" {
				return nil
			}
			tags++
		}
	}
	if tags != 1 {
		return nil
	}
	importName := func(path string) string {
		name, matches := "", 0
		aliases := map[string]int{}
		for _, imp := range f.Imports {
			p, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				return ""
			}
			alias := filepath.Base(p)
			if imp.Name != nil {
				alias = imp.Name.Name
			}
			aliases[alias]++
			if p == path {
				name = alias
				matches++
			}
		}
		if matches != 1 || aliases[name] != 1 || name == "." || name == "_" {
			return ""
		}
		return name
	}
	packageSelector := func(expr ast.Expr, path, member string) bool {
		sel, ok := expr.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != member {
			return false
		}
		id, ok := sel.X.(*ast.Ident)
		return ok && id.Obj == nil && id.Name == importName(path)
	}
	var method *ast.FuncDecl
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "benchQueryDelay" || fn.Recv == nil || len(fn.Recv.List) != 1 {
			continue
		}
		ptr, ok := fn.Recv.List[0].Type.(*ast.StarExpr)
		if !ok {
			continue
		}
		receiver, ok := ptr.X.(*ast.Ident)
		if !ok || receiver.Name != "Library" {
			continue
		}
		if method != nil {
			return nil
		}
		method = fn
	}
	if method == nil || method.Body == nil || len(method.Type.Params.List) != 1 ||
		method.Type.Results == nil || method.Type.Results.NumFields() != 1 {
		return nil
	}
	param := method.Type.Params.List[0]
	result, ok := method.Type.Results.List[0].Type.(*ast.Ident)
	if len(param.Names) != 1 || !packageSelector(param.Type, "context", "Context") ||
		!ok || result.Name != "error" || result.Obj != nil {
		return nil
	}
	ctx := param.Names[0]
	if ctx.Obj == nil || ctx.Obj.Decl != param {
		return nil
	}
	var timer *ast.Ident
	var wait *ast.SelectStmt
	for _, stmt := range method.Body.List {
		if sel, ok := stmt.(*ast.SelectStmt); ok {
			if wait != nil {
				return nil
			}
			wait = sel
		}
		assign, ok := stmt.(*ast.AssignStmt)
		if !ok || assign.Tok != token.DEFINE || len(assign.Lhs) != 1 || len(assign.Rhs) != 1 {
			continue
		}
		call, ok := assign.Rhs[0].(*ast.CallExpr)
		if !ok || !packageSelector(call.Fun, "time", "NewTimer") || len(call.Args) != 1 || call.Ellipsis.IsValid() {
			continue
		}
		id, ok := assign.Lhs[0].(*ast.Ident)
		if !ok || id.Obj == nil || id.Obj.Decl != assign || timer != nil {
			return nil
		}
		timer = id
	}
	if timer == nil || wait == nil || timer.Pos() >= wait.Pos() || len(wait.Body.List) != 2 {
		return nil
	}
	boundSelector := func(expr ast.Expr, binding *ast.Ident, member string) *ast.Ident {
		if sel, ok := expr.(*ast.SelectorExpr); ok && sel.Sel.Name == member {
			if id, ok := sel.X.(*ast.Ident); ok && id.Obj == binding.Obj {
				return id
			}
		}
		return nil
	}
	allowed := map[ast.Node]bool{wait: true}
	uses := map[*ast.Ident]bool{timer: true}
	canceled, elapsed := false, false
	for _, branch := range wait.Body.List {
		clause, ok := branch.(*ast.CommClause)
		if !ok {
			return nil
		}
		stmt, ok := clause.Comm.(*ast.ExprStmt)
		if !ok {
			return nil
		}
		receive, ok := stmt.X.(*ast.UnaryExpr)
		if !ok || receive.Op != token.ARROW {
			return nil
		}
		if call, ok := receive.X.(*ast.CallExpr); ok && len(call.Args) == 0 &&
			!call.Ellipsis.IsValid() && boundSelector(call.Fun, ctx, "Done") != nil && !canceled {
			canceled = true
		} else if id := boundSelector(receive.X, timer, "C"); id != nil && !elapsed {
			uses[id] = true
			elapsed = true
		} else {
			return nil
		}
		allowed[receive] = true
	}
	if !canceled || !elapsed {
		return nil
	}
	ast.Inspect(method.Body, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok && len(call.Args) == 0 && !call.Ellipsis.IsValid() {
			for _, member := range []string{"Done", "Err"} {
				if id := boundSelector(call.Fun, ctx, member); id != nil {
					uses[id] = true
				}
			}
			if id := boundSelector(call.Fun, timer, "Stop"); id != nil {
				uses[id] = true
			}
		}
		return true
	})
	valid := true
	ast.Inspect(method.Body, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && (id.Obj == ctx.Obj || id.Obj == timer.Obj) && !uses[id] {
			valid = false
		}
		return true
	})
	if !valid {
		return nil
	}
	return allowed
}

// scanDir applies the guard to every non-test .go file of dir and returns the file names scanned.
func scanDir(t *testing.T, dir string, concurrency bool, exempt map[string]string) (files, violations []string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	fset := token.NewFileSet()
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, parser.ParseComments)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		files = append(files, name)
		violations = append(violations, guardViolations(fset, f, concurrency, exempt[name])...)
	}
	return files, violations
}

func TestWriterTxHoldsNoExternalWait(t *testing.T) {
	files, bad := scanDir(t, ".", true, nil)
	if !slices.Contains(files, "acquisition.go") || !slices.Contains(files, "review.go") {
		t.Fatalf("library files scanned = %v, want acquisition.go and review.go among them", files)
	}
	if len(bad) != 0 {
		t.Errorf("internal/library production code breaks the writer-transaction rule:\n%s", strings.Join(bad, "\n"))
	}

	files, bad = scanDir(t, filepath.Join("..", "store"), false, storeSyncUse)
	if !slices.Contains(files, "store.go") || !slices.Contains(files, "conn.go") {
		t.Fatalf("store files scanned = %v, want store.go and conn.go among them", files)
	}
	if len(bad) != 0 {
		t.Errorf("internal/store production code breaks the writer-transaction rule:\n%s", strings.Join(bad, "\n"))
	}
}

// The guard itself: each forbidden construct is found, clean code is not.
func TestWriterTxGuardDetects(t *testing.T) {
	check := func(src string, concurrency bool, want int) {
		t.Helper()
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, "x.go", src, parser.ParseComments)
		if err != nil {
			t.Fatalf("parse: %v\n%s", err, src)
		}
		if got := guardViolations(fset, f, concurrency, ""); len(got) != want {
			t.Errorf("violations = %v, want %d for:\n%s", got, want, src)
		}
	}
	for _, imp := range []string{"net", "net/http", "os", "os/exec", "regexp", "sync", "sync/atomic",
		"github.com/dlclark/regexp2/v2", "github.com/ViktorsBaikers/Boxset/internal/parse"} {
		check("package x\nimport _ \""+imp+"\"\n", true, 1)
		check("package x\nimport _ \""+imp+"\"\n", false, 1)
	}
	for _, imp := range []string{"context", "database/sql", "path", "strings", "encoding/json", "github.com/ViktorsBaikers/Boxset/internal/store"} {
		check("package x\nimport _ \""+imp+"\"\n", true, 0)
	}
	check("package x\nfunc f(c int) { go f(c) }\n", true, 1)
	check("package x\nvar c chan int\n", true, 1)
	check("package x\nfunc f(c chan<- int) { c <- 1 }\n", true, 2)
	check("package x\nfunc f(c <-chan int) int { return <-c }\n", true, 2)
	check("package x\nfunc f(c <-chan int) { select { case <-c: } }\n", true, 3)
	check("package x\nfunc f(c int) { go f(c) }\n", false, 0) // the store is checked for imports only
	check("package x\nfunc f(a, b int) int { return a + b }\n", true, 0)

	const wait = `package library
import ("context"; "time")
func (l *Library) benchQueryDelay(ctx context.Context) error {
	if err := ctx.Err(); err != nil { return err }
	timer := time.NewTimer(25 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done(): return ctx.Err()
	case <-timer.C: return ctx.Err()
	}
}
`
	tagged := "//go:build benchqueryslow\n\n" + wait
	for _, c := range []struct {
		name, src string
		want      int
	}{
		{"tagged wait", tagged, 0},
		{"named error result", strings.Replace(tagged, ") error {", ") (result error) {", 1), 0},
		{"renamed bindings", strings.NewReplacer("ctx", "request", "timer", "pause").Replace(tagged), 0},
		{"aliased imports", strings.NewReplacer(`"context"`, `cx "context"`, `"time"`, `clock "time"`, "context.", "cx.", "time.", "clock.").Replace(tagged), 0},
		{"no tag", wait, 3},
		{"wrong tag", "//go:build linux\n\n" + wait, 3},
		{"negative tag", "//go:build !benchqueryslow\n\n" + wait, 3},
		{"alternative tag", "//go:build benchqueryslow || linux\n\n" + wait, 3},
		{"combined tag", "//go:build benchqueryslow && linux\n\n" + wait, 3},
		{"duplicate tag", "//go:build benchqueryslow\n" + tagged, 3},
		{"other method", strings.Replace(tagged, "benchQueryDelay(", "other(", 1), 3},
		{"other receiver", strings.Replace(tagged, "*Library", "*Other", 1), 3},
		{"free function", strings.Replace(tagged, "(l *Library) ", "", 1), 3},
		{"wrong parameter type", strings.Replace(tagged, "ctx context.Context", "ctx other.Context", 1), 3},
		{"wrong result type", strings.Replace(tagged, ") error {", ") other {", 1), 3},
		{"grouped_two_results", strings.NewReplacer(") error {", ") (first, second error) {", "return err }", "return err, err }", "return ctx.Err()", "return ctx.Err(), ctx.Err()").Replace(tagged), 3},
		{"missing context binding", strings.Replace(tagged, "ctx context.Context", "context.Context", 1), 3},
		{"extra context binding", strings.Replace(tagged, "ctx context.Context", "ctx, other context.Context", 1), 3},
		{"duplicate declaration", tagged + strings.TrimPrefix(wait, "package library\nimport (\"context\"; \"time\")\n"), 6},
		{"unrelated timer", strings.Replace(tagged, "time.NewTimer(25 * time.Millisecond)", "other.NewTimer(25 * time.Millisecond)", 1), 3},
		{"shadowed time import", strings.Replace(tagged, "timer := ", "time := other\n\ttimer := ", 1), 3},
		{"wrong context import", strings.Replace(tagged, `"context"`, `"example.invalid/context"`, 1), 3},
		{"duplicate import alias", strings.Replace(tagged, `"time"`, `"time"; time "other"`, 1), 3},
		{"wrong receive context", strings.Replace(tagged, "<-ctx.Done()", "<-other.Done()", 1), 3},
		{"wrong receive timer", strings.Replace(tagged, "<-timer.C", "<-other.C", 1), 3},
		{"rebound context", strings.Replace(tagged, "\tselect {", "\tctx = other\n\tselect {", 1), 3},
		{"rebound timer", strings.Replace(tagged, "\tselect {", "\ttimer = other\n\tselect {", 1), 3},
		{"rebound timer channel", strings.Replace(tagged, "\tselect {", "\ttimer.C = other\n\tselect {", 1), 3},
		{"escaped timer", strings.Replace(tagged, "\tselect {", "\tother(&timer)\n\tselect {", 1), 3},
		{"branch rebound timer", strings.Replace(tagged, "\tselect {", "\tif flag { timer = other }\n\tselect {", 1), 3},
		{"shadowed timer", strings.Replace(tagged, "\tselect {", "\t{ timer := other; _ = <-timer.C }\n\tselect {", 1), 1},
		{"shadowed context", strings.Replace(tagged, "\tselect {", "\t{ ctx := other; _ = <-ctx.Done() }\n\tselect {", 1), 1},
		{"aliased timer", strings.Replace(tagged, "\tselect {", "\talias := timer; _ = alias\n\tselect {", 1), 3},
		{"ambiguous timer", strings.Replace(tagged, "\tselect {", "\tother := time.NewTimer(time.Second); defer other.Stop()\n\tselect {", 1), 3},
		{"nonlocal timer", strings.Replace(tagged, "timer :=", "timer =", 1), 3},
		{"duplicate context receive", strings.Replace(tagged, "<-timer.C", "<-ctx.Done()", 1), 3},
		{"nested wait", strings.Replace(tagged, "\tselect {", "\tf := func() error { select {", 1) + "return nil }\n", 3},
		{"extra select", strings.Replace(tagged, "\tselect {", "\tselect { default: }\n\tselect {", 1), 4},
		{"extra branch receive", strings.Replace(tagged, "case <-ctx.Done():", "case <-ctx.Done(): <-other;", 1), 1},
		{"nested branch receive", strings.Replace(tagged, "case <-ctx.Done():", "case <-ctx.Done(): f := func() { <-other }; f();", 1), 1},
		{"nested branch go", strings.Replace(tagged, "case <-ctx.Done():", "case <-ctx.Done(): go f();", 1), 1},
		{"nested branch channel", strings.Replace(tagged, "case <-ctx.Done():", "case <-ctx.Done(): var ch chan int; _ = ch;", 1), 1},
		{"nested branch send", strings.Replace(tagged, "case <-ctx.Done():", "case <-ctx.Done(): ch <- 1;", 1), 1},
		{"sibling receive", tagged + "func other() { <-ch }\n", 1},
		{"sibling go", tagged + "func other() { go f() }\n", 1},
		{"sibling channel", tagged + "var ch chan int\n", 1},
		{"sibling send", tagged + "func other() { ch <- 1 }\n", 1},
		{"forbidden import", strings.Replace(tagged, `"context"`, `"context"; _ "net/http"`, 1), 1},
		{"sibling wait", tagged + "func other() { select { case <-ch: } }\n", 2},
	} {
		t.Run(c.name, func(t *testing.T) { check(c.src, true, c.want) })
	}

	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "x.go", "package x\nimport _ \"sync\"\nimport _ \"os\"\n", 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := guardViolations(fset, f, false, "sync"); len(got) != 1 || !strings.Contains(got[0], "os") {
		t.Errorf("an exemption must cover only the named import: %v", got)
	}
}
