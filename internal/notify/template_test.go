package notify_test

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/notify"
)

type templateFixture struct {
	Valid struct {
		Source string         `json:"Source"`
		Data   map[string]any `json:"Data"`
		Want   string         `json:"Want"`
	} `json:"Valid"`
	RefusedAtSave []struct {
		Source string `json:"Source"`
		Reason string `json:"Reason"`
	} `json:"RefusedAtSave"`
}

func loadTemplateFixture(t *testing.T) templateFixture {
	t.Helper()
	raw, err := os.ReadFile("testdata/templates.json")
	if err != nil {
		t.Fatal(err)
	}
	var fx templateFixture
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	return fx
}

func reasonOf(t *testing.T, err error) string {
	t.Helper()
	var inv *notify.ErrInvalid
	if !errors.As(err, &inv) {
		t.Fatalf("error %v is not ErrInvalid", err)
	}
	return inv.Reason
}

// TestTemplateSaveValidation proves a template is refused at save when
// it names a secret, a non-allowlisted field, a method or a hook, and
// that a missing key fails at render (missingkey=error) before dispatch.
func TestTemplateSaveValidation(t *testing.T) {
	fx := loadTemplateFixture(t)

	tmpl, err := notify.ParseTemplate(fx.Valid.Source)
	if err != nil {
		t.Fatalf("valid template refused at save: %v", err)
	}
	out, err := tmpl.Render(fx.Valid.Data)
	if err != nil {
		t.Fatalf("valid render: %v", err)
	}
	if out.Text != fx.Valid.Want || out.Truncated {
		t.Fatalf("render = %q truncated=%v, want %q", out.Text, out.Truncated, fx.Valid.Want)
	}
	if got := strings.Join(tmpl.Fields(), ","); got != "Completed,Selected,Title" {
		t.Fatalf("referenced fields = %s", got)
	}

	for _, tc := range fx.RefusedAtSave {
		if _, err := notify.ParseTemplate(tc.Source); err == nil {
			t.Errorf("save accepted %q, want refusal %q", tc.Source, tc.Reason)
		} else if !strings.HasPrefix(reasonOf(t, err), tc.Reason) {
			t.Errorf("save %q reason = %q, want prefix %q", tc.Source, reasonOf(t, err), tc.Reason)
		}
	}

	if err := notify.ValidateTemplate(strings.Repeat("x", notify.MaxTemplateSourceBytes+1)); err == nil {
		t.Error("oversize source accepted at save")
	} else if reasonOf(t, err) != "template_too_large" {
		t.Errorf("oversize reason = %q", reasonOf(t, err))
	}

	// Missing key: render fails naming the field, no output.
	got, err := notify.RenderTemplate("{{.Title}} {{.Season}}", map[string]any{"Title": "Film"})
	if err == nil {
		t.Fatal("missing key rendered without error")
	}
	if reasonOf(t, err) != "missing_key:Season" {
		t.Errorf("missing key reason = %q", reasonOf(t, err))
	}
	if got.Text != "" {
		t.Errorf("missing key produced output %q", got.Text)
	}

	// Message data omits genuinely absent fields, so referencing them
	// is refused instead of silently blank.
	msg := notify.Message{Kind: notify.MessageEvent, EventKind: "downloaded",
		Destination: notify.Destination{ID: 7, Kind: "webhook"}, Completed: 1, Selected: 1}
	data := notify.MessageTemplateData(msg)
	if _, err := notify.RenderTemplate("S{{.Season}}", data); err == nil {
		t.Error("absent season rendered instead of refused")
	}
}

// TestTemplateRenderCap proves rendered output never exceeds 16 KiB,
// the excess carries a truthful truncation marker, and exactly-at-cap
// output is not marked.
func TestTemplateRenderCap(t *testing.T) {
	big := strings.Repeat("a", notify.MaxRenderedBytes*2)
	out, err := notify.RenderTemplate("{{.Title}}", map[string]any{"Title": big})
	if err != nil {
		t.Fatalf("oversize render: %v", err)
	}
	if len(out.Text) > notify.MaxRenderedBytes {
		t.Fatalf("rendered %d bytes exceeds cap %d", len(out.Text), notify.MaxRenderedBytes)
	}
	if !out.Truncated || !strings.HasSuffix(out.Text, notify.TruncationMarker) {
		t.Fatalf("truncated=%v suffix=%q, want marker %q", out.Truncated, out.Text[max(0, len(out.Text)-60):], notify.TruncationMarker)
	}
	payload := strings.TrimSuffix(out.Text, notify.TruncationMarker)
	if strings.Count(payload, "a") != notify.MaxRenderedBytes-len(notify.TruncationMarker) {
		t.Fatalf("retained payload = %d bytes, want cap minus marker", strings.Count(payload, "a"))
	}

	exact := strings.Repeat("b", notify.MaxRenderedBytes)
	out, err = notify.RenderTemplate("{{.Title}}", map[string]any{"Title": exact})
	if err != nil {
		t.Fatalf("exact-cap render: %v", err)
	}
	if out.Truncated || len(out.Text) != notify.MaxRenderedBytes {
		t.Fatalf("exact-cap truncated=%v len=%d", out.Truncated, len(out.Text))
	}

	// A multi-byte rune straddling the cap is cut cleanly, never split.
	wide := strings.Repeat("é", notify.MaxRenderedBytes)
	out, err = notify.RenderTemplate("{{.Title}}", map[string]any{"Title": wide})
	if err != nil {
		t.Fatalf("utf8 render: %v", err)
	}
	if len(out.Text) > notify.MaxRenderedBytes {
		t.Fatalf("utf8 render %d bytes exceeds cap", len(out.Text))
	}
}

// TestTemplateSecretRefusal proves secret-named fields are refused at
// save and render, and no refusal ever carries a secret value.
func TestTemplateSecretRefusal(t *testing.T) {
	const secret = "s3cr3t-value-must-not-leak"

	for _, src := range []string{"{{.Token}}", "{{.Password}}", "{{.ApiKey}}", "{{.Credentials}}", "{{.Title}} {{.Secret}}"} {
		err := notify.ValidateTemplate(src)
		if err == nil {
			t.Errorf("save accepted secret template %q", src)
			continue
		}
		if !strings.HasPrefix(reasonOf(t, err), "secret_field:") {
			t.Errorf("save %q reason = %q, want secret_field", src, reasonOf(t, err))
		}
		if strings.Contains(err.Error(), secret) {
			t.Errorf("save refusal for %q leaked secret bytes", src)
		}
	}

	// Render-side: a secret-smuggling map is refused before dispatch,
	// even when the template never references the secret key.
	_, err := notify.RenderTemplate("{{.Title}}", map[string]any{"Title": "Film", "Token": secret})
	if err == nil {
		t.Fatal("render accepted map carrying a secret key")
	}
	if reasonOf(t, err) != "secret_field:Token" {
		t.Errorf("render reason = %q", reasonOf(t, err))
	}
	if strings.Contains(err.Error(), secret) {
		t.Error("render refusal leaked secret bytes")
	}

	// Non-scalar values (structs, funcs, nested maps) are refused by
	// key name only: the renderer touches allowlisted plain maps.
	type holder struct{ Secret string }
	for key, val := range map[string]any{
		"Title":  holder{Secret: secret},
		"Season": func() string { return secret },
	} {
		_, err := notify.RenderTemplate("{{.Title}}", map[string]any{key: val})
		if err == nil {
			t.Errorf("render accepted non-plain value for %s", key)
			continue
		}
		if strings.Contains(err.Error(), secret) {
			t.Errorf("refusal for %s leaked secret bytes", key)
		}
	}

	// A struct value hiding behind an allowlisted key cannot smuggle
	// a method call either, because save refuses method syntax.
	if err := notify.ValidateTemplate("{{.Title.Secret}}"); err == nil {
		t.Error("save accepted method access on allowlisted field")
	}
}
