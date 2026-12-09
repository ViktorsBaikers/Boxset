package naming

import (
	"errors"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/metadata"
	"github.com/ViktorsBaikers/Boxset/internal/parse"
)

func known[T any](value T) metadata.Fact[T] {
	return metadata.Fact[T]{State: metadata.FactKnown, Value: value}
}

func movieInput(title string, year int32, quality string) MovieInput {
	return MovieInput{
		NamingLanguage: "en",
		Title:          known(title),
		Year:           known(year),
		Quality:        known(parse.Quality{Code: quality, Revision: parse.Revision{Version: 1}}),
	}
}

func mustCompile(t *testing.T, field MovieField, template string) *Template {
	t.Helper()
	tpl, err := CompileMovie(field, template)
	if err != nil {
		t.Fatalf("CompileMovie(%s, %q): %v", field, template, err)
	}
	return tpl
}

func render(t *testing.T, field MovieField, template string, in MovieInput) string {
	t.Helper()
	out, err := mustCompile(t, field, template).Render(in)
	if err != nil {
		t.Fatalf("Render(%q): %v", template, err)
	}
	return out.Component
}

// TestNamingProducer fixes the seeded defaults and their exact rendered
// components, independent of the compiler under test.
func TestNamingProducer(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.ID != 1 || cfg.Revision != 1 || cfg.Movie.Rename {
		t.Fatalf("default config = %+v", cfg)
	}
	if cfg.Movie.File != "{Movie Title} ({Release Year}) {Quality Full}" {
		t.Fatalf("default file template = %q", cfg.Movie.File)
	}
	if cfg.Movie.Folder != "{Movie Title} ({Release Year})" {
		t.Fatalf("default folder template = %q", cfg.Movie.Folder)
	}
	in := movieInput("Example Movie", 2026, "webdl-1080p")
	if got, want := render(t, MovieFile, cfg.Movie.File, in), "Example Movie (2026) webdl-1080p"; got != want {
		t.Fatalf("default file = %q, want %q", got, want)
	}
	if got, want := render(t, MovieFolder, cfg.Movie.Folder, in), "Example Movie (2026)"; got != want {
		t.Fatalf("default folder = %q, want %q", got, want)
	}
}

// TestNamingGrammar fixes the finite grammar: brace escapes, case spelling,
// value separators, conditional affixes, year padding and signed truncation.
func TestNamingGrammar(t *testing.T) {
	in := movieInput("Example Movie", 2026, "bluray-1080p")
	cases := []struct {
		name     string
		field    MovieField
		template string
		want     string
	}{
		{"escaped braces", MovieFile, "{{Movie Title}}", "{Movie Title}"},
		{"lower", MovieFile, "{movie title}", "example movie"},
		{"upper", MovieFile, "{MOVIE TITLE}", "EXAMPLE MOVIE"},
		{"dot words", MovieFolder, "{Movie.Title}", "Example.Movie"},
		{"underscore words", MovieFolder, "{Movie_Title}", "Example_Movie"},
		{"conditional affix", MovieFolder, "{-Movie Title}", "-Example Movie"},
		{"conditional suffix", MovieFolder, "{Movie Title-}", "Example Movie-"},
		{"year padding", MovieFolder, "{Movie Title} ({Release Year:6})", "Example Movie (002026)"},
		{"positive truncation", MovieFolder, "{Movie Title:4} ({Release Year})", "E... (2026)"},
		{"negative truncation", MovieFolder, "{Movie Title:-4} ({Release Year})", "...e (2026)"},
		{"terminal positive", MovieFolder, "{Movie Title:4}", "E"},
		{"terminal negative", MovieFolder, "{Movie Title:-4}", "...e"},
		{"short value", MovieFolder, "{Movie Title:40}", "Example Movie"},
		{"raw dot run", MovieFolder, "{Movie Title}", "A_B"},
		{"ordinary separators", MovieFolder, "{Movie Title}..({Release Year})", "ABC.(2026)"},
	}
	override := map[string]MovieInput{
		"raw dot run":         movieInput("A..B", 2026, "webdl-1080p"),
		"ordinary separators": movieInput("ABC", 2026, "webdl-1080p"),
		"terminal positive":   movieInput("Example Movie", 2026, "webdl-1080p"),
		"terminal negative":   movieInput("Example Movie", 2026, "webdl-1080p"),
	}
	for _, c := range cases {
		input := in
		if special, ok := override[c.name]; ok {
			input = special
		}
		if got := render(t, c.field, c.template, input); got != c.want {
			t.Errorf("%s: %q = %q, want %q", c.name, c.template, got, c.want)
		}
	}
	// The terminal examples above fix their own shorter expectations through the
	// same truncation rule: a value longer than the width keeps the beginning or
	// the end and the trailing/leading dots are trimmed by the component stage.
	if got := render(t, MovieFolder, "{Movie Title:4}", movieInput("ABCDEFGHIJ", 2026, "webdl-1080p")); got != "A" {
		t.Errorf("terminal positive ABCDEFGHIJ = %q, want A", got)
	}
	if got := render(t, MovieFolder, "{Movie Title:-4}", movieInput("ABCDEFGHIJ", 2026, "webdl-1080p")); got != "...J" {
		t.Errorf("terminal negative ABCDEFGHIJ = %q, want ...J", got)
	}
	if got := render(t, MovieFile, "{Movie Title:4} ({Release Year}) {Quality Full}", movieInput("ABCDEFGHIJ", 2026, "webdl-1080p")); got != "A... (2026) webdl-1080p" {
		t.Errorf("positive truncation = %q", got)
	}
	if got := render(t, MovieFile, "{Movie Title:-4} ({Release Year}) {Quality Full}", movieInput("ABCDEFGHIJ", 2026, "webdl-1080p")); got != "...J (2026) webdl-1080p" {
		t.Errorf("negative truncation = %q", got)
	}
}

// TestNamingFacts fixes unknown, conflicting and known-empty reference rules,
// including folder independence from quality.
func TestNamingFacts(t *testing.T) {
	unknown := MovieInput{Title: metadata.Fact[string]{State: metadata.FactUnknown}, Year: known(int32(2026))}
	if _, err := mustCompile(t, MovieFolder, DefaultConfig().Movie.Folder).Render(unknown); err == nil || !strings.Contains(err.Error(), "naming_fact_unknown") {
		t.Fatalf("unknown title error = %v", err)
	}
	conflict := MovieInput{Title: metadata.Fact[string]{State: metadata.FactConflict}, Year: known(int32(2026))}
	if _, err := mustCompile(t, MovieFolder, DefaultConfig().Movie.Folder).Render(conflict); err == nil || !strings.Contains(err.Error(), "naming_fact_conflict") {
		t.Fatalf("conflict title error = %v", err)
	}
	empty := MovieInput{Title: known(""), Year: known(int32(2026))}
	if _, err := mustCompile(t, MovieFolder, DefaultConfig().Movie.Folder).Render(empty); err == nil {
		t.Fatal("known-empty title must be invalid")
	}
	folder := mustCompile(t, MovieFolder, DefaultConfig().Movie.Folder)
	if _, err := folder.Render(MovieInput{Title: known("Example Movie"), Year: known(int32(2026))}); err != nil {
		t.Fatalf("folder must not require quality: %v", err)
	}
	file := mustCompile(t, MovieFile, DefaultConfig().Movie.File)
	q := parse.Quality{Code: "webdl-1080p", Revision: parse.Revision{Version: 2, Real: 1}}
	got, err := file.Render(MovieInput{Title: known("Example Movie"), Year: known(int32(2026)), Quality: known(q)})
	if err != nil {
		t.Fatal(err)
	}
	if got.Component != "Example Movie (2026) webdl-1080p Proper REAL" {
		t.Fatalf("quality suffix = %q", got.Component)
	}
}

// TestNamingLimits fixes malformed and oversized template refusals.
func TestNamingLimits(t *testing.T) {
	for _, template := range []string{
		"", "{Movie Title", "Movie Title}", "{}", "{Movie Title..}", "{Unknown Token}", "{Movie Title:1}", "{Release Year:0}", "{Quality Full}",
		strings.Repeat("a", maxTemplateBytes+1),
	} {
		field := MovieFile
		if template == "{Quality Full}" {
			field = MovieFolder
		}
		if _, err := CompileMovie(field, template); err == nil {
			t.Errorf("CompileMovie(%q) accepted", template)
		} else {
			var namingErr *Error
			if !errors.As(err, &namingErr) {
				t.Errorf("CompileMovie(%q) error type = %T", template, err)
			}
		}
	}
	if _, err := CompileMovie(MovieFolder, "literal/with/slash"); err == nil {
		t.Error("literal path separator accepted")
	}
	if _, err := CompileMovie(MovieFolder, "literal\\backslash"); err == nil {
		t.Error("literal backslash accepted")
	}
}

// TestNamingHostileValues fixes the exact component each hostile title token
// value renders to: separators, controls and Windows device names never escape
// the one component or survive as a reserved name.
func TestNamingHostileValues(t *testing.T) {
	cases := []struct {
		title string
		want  string
	}{
		{"../x", "_x"},
		{"a/b", "a_b"},
		{`a\b`, "a_b"},
		{"a\x00b", "a_b"},
		{"a\tb", "a_b"},
		{"CON", "_CON"},
		{"NUL.mkv", "_NUL.mkv"},
	}
	for _, c := range cases {
		got := render(t, MovieFolder, "{Movie Title}", movieInput(c.title, 2026, "webdl-1080p"))
		if got != c.want {
			t.Errorf("title %q = %q, want %q", c.title, got, c.want)
		}
	}
}
