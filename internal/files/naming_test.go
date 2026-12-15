package files

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
	"github.com/ViktorsBaikers/Boxset/internal/metadata"
	"github.com/ViktorsBaikers/Boxset/internal/naming"
	"github.com/ViktorsBaikers/Boxset/internal/parse"
)

func namingKnown[T any](value T) metadata.Fact[T] {
	return metadata.Fact[T]{State: metadata.FactKnown, Value: value}
}

func namingInput(title string, year int32) naming.MovieInput {
	return naming.MovieInput{
		NamingLanguage: "en",
		Title:          namingKnown(title),
		Year:           namingKnown(year),
		Quality:        namingKnown(parse.Quality{Code: "webdl-1080p", Revision: parse.Revision{Version: 1}}),
	}
}

func mustRender(t *testing.T, field naming.MovieField, template string, in naming.MovieInput) string {
	t.Helper()
	tpl, err := naming.CompileMovie(field, template)
	if err != nil {
		t.Fatalf("CompileMovie(%s, %q): %v", field, template, err)
	}
	out, err := tpl.Render(in)
	if err != nil {
		t.Fatalf("Render(%q): %v", template, err)
	}
	return out.Component
}

// TestM07AC011Complete proves the files consumer's naming bindings over the
// sole naming producer and the sole fileplace producer: the registry
// defaults compile and render exactly, hostile tokens are sanitized inside
// one component, examples stay bounded, a rooted placement refuses escape,
// and an external edit at the destination is preserved in the bin instead
// of being overwritten. Sidecar ownership subtests are absent: no producer
// moves or preserves proven sidecars yet.
func TestM07AC011Complete(t *testing.T) {
	t.Run("NamingRegistry", func(t *testing.T) {
		cfg := naming.DefaultConfig()
		if cfg.ID != 1 || cfg.Revision != 1 || cfg.Movie.Rename {
			t.Fatalf("default config = %+v", cfg)
		}
		if cfg.Movie.File != "{Movie Title} ({Release Year}) {Quality Full}" {
			t.Fatalf("default file template = %q", cfg.Movie.File)
		}
		if cfg.Movie.Folder != "{Movie Title} ({Release Year})" {
			t.Fatalf("default folder template = %q", cfg.Movie.Folder)
		}
		in := namingInput("Example Movie", 2026)
		if got, want := mustRender(t, naming.MovieFile, cfg.Movie.File, in), "Example Movie (2026) webdl-1080p"; got != want {
			t.Fatalf("default file render = %q, want %q", got, want)
		}
		if got, want := mustRender(t, naming.MovieFolder, cfg.Movie.Folder, in), "Example Movie (2026)"; got != want {
			t.Fatalf("default folder render = %q, want %q", got, want)
		}
		if _, err := naming.CompileMovie("movie.unknown", "{Movie Title}"); err == nil {
			t.Fatal("unknown naming field compiled")
		}
	})

	t.Run("token_sanitization", func(t *testing.T) {
		cases := []struct{ title, want string }{
			{"../x", "_x"},
			{"a/b", "a_b"},
			{`a\b`, "a_b"},
			{"a\x00b", "a_b"},
			{"a\tb", "a_b"},
			{`a:b*c?d"e<f>g|h`, "a_b_c_d_e_f_g_h"},
			{"CON", "_CON"},
			{"A..B", "A_B"},
		}
		for _, c := range cases {
			got := mustRender(t, naming.MovieFolder, "{Movie Title}", namingInput(c.title, 2026))
			if got != c.want {
				t.Errorf("title %q = %q, want %q", c.title, got, c.want)
			}
		}
	})

	t.Run("bounded_examples", func(t *testing.T) {
		in := namingInput("ABCDEFGHIJ", 2026)
		if got, want := mustRender(t, naming.MovieFolder, "{Movie Title:4}", in), "A"; got != want {
			t.Fatalf("positive truncation = %q, want %q", got, want)
		}
		if got, want := mustRender(t, naming.MovieFolder, "{Movie Title:-4}", in), "...J"; got != want {
			t.Fatalf("negative truncation = %q, want %q", got, want)
		}
		if got, want := mustRender(t, naming.MovieFolder, "{Movie Title:40}", in), "ABCDEFGHIJ"; got != want {
			t.Fatalf("short value = %q, want %q", got, want)
		}
		if _, err := naming.CompileMovie(naming.MovieFolder, strings.Repeat("a", 4097)); err == nil {
			t.Fatal("oversized template compiled")
		}
	})

	t.Run("collision_external_edit", func(t *testing.T) {
		svc, reg, root, revision := publicationFixture(t)
		ctx := t.Context()
		putRooted(t, root, "incoming/rename.mkv", "renamed bytes")
		putRooted(t, root, "Movie (2026)/movie.mkv", "external edit")
		fileID := int64(7)
		req := publicationRequest(revision, "incoming/rename.mkv", "Movie (2026)/movie.mkv", "renamed bytes")
		req.WorkKind = fileplace.WorkRename
		req.Selection = nil
		req.FileID = &fileID
		req.CanMoveFiles = true
		result, err := svc.Publish(ctx, fileplace.NewPlacer(reg, nil), req)
		if err != nil {
			t.Fatal(err)
		}
		if result.State != "published" {
			t.Fatalf("rename state = %q", result.State)
		}
		if got := rootedBody(t, root, "Movie (2026)/movie.mkv"); got != "renamed bytes" {
			t.Fatalf("destination = %q, want renamed bytes", got)
		}
		binPreserved := false
		binEntries, err := os.ReadDir(filepath.Join(root, ".boxset-recycle"))
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range binEntries {
			if rootedBody(t, root, filepath.Join(".boxset-recycle", entry.Name())) == "external edit" {
				binPreserved = true
			}
		}
		if !binPreserved {
			t.Fatalf("external edit not preserved in bin, entries = %d", len(binEntries))
		}
	})

	t.Run("containment_refusal", func(t *testing.T) {
		component := mustRender(t, naming.MovieFolder, "{Movie Title}", namingInput("../../escape", 2026))
		if strings.ContainsAny(component, `/\`) || component == ".." || component == "." {
			t.Fatalf("rendered component escapes: %q", component)
		}
		svc, reg, root, revision := publicationFixture(t)
		putRooted(t, root, "incoming/escape.mkv", "escape bytes")
		req := publicationRequest(revision, "incoming/escape.mkv", "../escape.mkv", "escape bytes")
		if _, err := svc.Publish(t.Context(), fileplace.NewPlacer(reg, nil), req); !errors.Is(err, fileplace.ErrInvalid) {
			t.Fatalf("escaping destination error = %v, want ErrInvalid", err)
		}
		if got := rootedBody(t, root, "incoming/escape.mkv"); got != "escape bytes" {
			t.Fatalf("source changed on containment refusal: %q", got)
		}
	})
}
