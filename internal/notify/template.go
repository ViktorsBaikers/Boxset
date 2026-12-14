package notify

import (
	"bytes"
	"errors"
	"fmt"
	"sort"
	"strings"
	"text/template"
	"text/template/parse"
	"unicode"
	"unicode/utf8"
)

// MaxRenderedBytes caps rendered template output (REQ-003). The cap is
// on bytes after rendering; a truncated render still fits the cap,
// marker included.
const MaxRenderedBytes = 16 * 1024

// MaxTemplateSourceBytes bounds a stored template. Rendering is the
// authoritative cap; this only refuses unbounded stored input.
const MaxTemplateSourceBytes = 64 * 1024

// TruncationMarker ends an over-cap render. It records only the cap,
// never any truncated bytes.
const TruncationMarker = "\n[truncated: template output exceeded 16384 bytes]"

// TemplateFields is the fixed allowlist of plain-map keys a template
// may reference. Values are scalars or string lists (Identities) only.
var TemplateFields = []string{
	"Kind", "EventKind", "DestinationID", "DestinationKind",
	"Title", "TitleID", "Season", "WantedVersion", "Subject", "Identities",
	"Selected", "Completed", "Skipped", "Remaining",
}

var templateFieldSet = func() map[string]bool {
	m := make(map[string]bool, len(TemplateFields))
	for _, f := range TemplateFields {
		m[f] = true
	}
	return m
}()

// allowedFuncs are the text/template builtins a template may use. The
// data is a plain map of scalars, so these cannot reach methods;
// `call` and friends are refused at save.
var allowedFuncs = map[string]bool{
	"and": true, "or": true, "not": true, "len": true, "index": true,
	"print": true, "printf": true, "println": true,
	"eq": true, "ne": true, "lt": true, "le": true, "gt": true, "ge": true,
}

// Template is a save-validated template. Render re-validates its data
// on every call, so a stored template can never render what save
// would refuse.
type Template struct {
	source string
	parsed *template.Template
	fields []string
}

// Rendered is capped render output.
type Rendered struct {
	Text      string
	Truncated bool
}

// ParseTemplate validates source for saving: bounded size, no hooks,
// no methods, allowlisted scalar fields only.
func ParseTemplate(source string) (*Template, error) {
	if len(source) > MaxTemplateSourceBytes {
		return nil, errInvalid("template_too_large")
	}
	parsed, err := template.New("notify").Option("missingkey=error").Parse(source)
	if err != nil {
		return nil, errInvalid("invalid_template")
	}
	for _, extra := range parsed.Templates() {
		if extra.Name() != "notify" {
			return nil, errInvalid("unsupported_template_hook:" + extra.Name())
		}
	}
	fields := map[string]bool{}
	if err := validateNode(parsed.Root, fields); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(fields))
	for f := range fields {
		names = append(names, f)
	}
	sort.Strings(names)
	return &Template{source: source, parsed: parsed, fields: names}, nil
}

// ValidateTemplate is ParseTemplate without retaining the template.
func ValidateTemplate(source string) error {
	_, err := ParseTemplate(source)
	return err
}

// Source returns the validated template text.
func (t *Template) Source() string { return t.source }

// Fields returns the allowlisted fields the template references.
func (t *Template) Fields() []string { return append([]string(nil), t.fields...) }

// MessageTemplateData builds the allowlisted plain map for one
// message. Genuinely absent dimensions are omitted, so referencing
// them fails missingkey=error instead of rendering a blank.
func MessageTemplateData(m Message) map[string]any {
	data := map[string]any{
		"Kind":            m.Kind,
		"EventKind":       m.EventKind,
		"DestinationID":   m.Destination.ID,
		"DestinationKind": m.Destination.Kind,
		"Identities":      append([]string(nil), m.Identities...),
		"Selected":        m.Selected,
		"Completed":       m.Completed,
		"Skipped":         m.Skipped,
		"Remaining":       m.Remaining,
	}
	if m.TitleKnown {
		data["TitleID"] = m.TitleID
	}
	if m.SeasonPresent {
		data["Season"] = m.Season
	}
	if m.WantedPresent {
		data["WantedVersion"] = m.WantedVersion
	}
	if m.SubjectKnown {
		data["Subject"] = m.Subject
		data["Title"] = m.Subject
	}
	return data
}

// AllowTemplateData copies data only if every key is allowlisted and
// every value is a plain scalar (or string list). Refusals name the
// key, never the value.
func AllowTemplateData(data map[string]any) (map[string]any, error) {
	out := make(map[string]any, len(data))
	for key, val := range data {
		if isSecretField(key) {
			return nil, errInvalid("secret_field:" + key)
		}
		if !templateFieldSet[key] {
			return nil, errInvalid("unknown_field:" + key)
		}
		switch val.(type) {
		case string, bool, int, int64, float64, []string:
		default:
			return nil, errInvalid("unsupported_value:" + key)
		}
		out[key] = val
	}
	return out, nil
}

// Render renders over the allowlisted plain map with
// missingkey=error, capped at MaxRenderedBytes. A missing key fails
// before any output is returned.
func (t *Template) Render(data map[string]any) (Rendered, error) {
	clean, err := AllowTemplateData(data)
	if err != nil {
		return Rendered{}, err
	}
	w := &cappedWriter{limit: MaxRenderedBytes}
	err = t.parsed.Execute(w, clean)
	if w.truncated {
		body := w.buf.Bytes()
		if keep := MaxRenderedBytes - len(TruncationMarker); len(body) > keep {
			body = body[:keep]
		}
		for len(body) > 0 && !utf8.Valid(body) {
			body = body[:len(body)-1]
		}
		return Rendered{Text: string(body) + TruncationMarker, Truncated: true}, nil
	}
	if err != nil {
		return Rendered{}, renderError(err)
	}
	return Rendered{Text: w.buf.String()}, nil
}

// RenderTemplate parses (validates) and renders in one call, for
// stored templates whose validity is never trusted.
func RenderTemplate(source string, data map[string]any) (Rendered, error) {
	t, err := ParseTemplate(source)
	if err != nil {
		return Rendered{}, err
	}
	return t.Render(data)
}

// renderError classifies an execution failure without echoing data
// values: missing-key errors name the field, everything else is a
// bare refusal.
func renderError(err error) error {
	msg := err.Error()
	if i := strings.Index(msg, `key "`); i >= 0 {
		rest := msg[i+len(`key "`):]
		if j := strings.Index(rest, `"`); j >= 0 {
			return errInvalid("missing_key:" + rest[:j])
		}
	}
	return errInvalid("render_failed")
}

var errOverflow = errors.New("template output overflow")

// cappedWriter retains at most limit bytes, then refuses further
// writes so execution stops instead of buffering unbounded output.
type cappedWriter struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (w *cappedWriter) Write(p []byte) (int, error) {
	room := w.limit - w.buf.Len()
	if len(p) > room {
		if room > 0 {
			w.buf.Write(p[:room])
		}
		w.truncated = true
		return 0, errOverflow
	}
	return w.buf.Write(p)
}

func validateNode(node parse.Node, fields map[string]bool) error {
	switch n := node.(type) {
	case nil, *parse.TextNode, *parse.BoolNode, *parse.NumberNode,
		*parse.StringNode, *parse.NilNode:
		return nil
	case *parse.ListNode:
		for _, child := range n.Nodes {
			if err := validateNode(child, fields); err != nil {
				return err
			}
		}
		return nil
	case *parse.ActionNode:
		return validateNode(n.Pipe, fields)
	case *parse.IfNode:
		if err := validateNode(n.Pipe, fields); err != nil {
			return err
		}
		if err := validateNode(n.List, fields); err != nil {
			return err
		}
		return validateNode(n.ElseList, fields)
	case *parse.RangeNode:
		return errInvalid("unsupported_syntax:range")
	case *parse.WithNode:
		return errInvalid("unsupported_syntax:with")
	case *parse.TemplateNode:
		return errInvalid("unsupported_template_hook:" + n.Name)
	case *parse.PipeNode:
		for _, decl := range n.Decl {
			return errInvalid("unsupported_variable:" + strings.Join(decl.Ident, "."))
		}
		for _, cmd := range n.Cmds {
			if err := validateNode(cmd, fields); err != nil {
				return err
			}
		}
		return nil
	case *parse.CommandNode:
		for _, arg := range n.Args {
			if err := validateNode(arg, fields); err != nil {
				return err
			}
		}
		return nil
	case *parse.FieldNode:
		if len(n.Ident) != 1 {
			return errInvalid("method_not_allowed:" + strings.Join(n.Ident, "."))
		}
		field := n.Ident[0]
		if isSecretField(field) {
			return errInvalid("secret_field:" + field)
		}
		if !templateFieldSet[field] {
			return errInvalid("unknown_field:" + field)
		}
		fields[field] = true
		return nil
	case *parse.ChainNode:
		return errInvalid("method_not_allowed:" + strings.Join(n.Field, "."))
	case *parse.VariableNode:
		return errInvalid("unsupported_variable:" + strings.Join(n.Ident, "."))
	case *parse.IdentifierNode:
		if !allowedFuncs[n.Ident] {
			return errInvalid("unsupported_function:" + n.Ident)
		}
		return nil
	case *parse.DotNode:
		return errInvalid("unsupported_field:.")
	default:
		return errInvalid(fmt.Sprintf("unsupported_syntax:%T", node))
	}
}

var secretSegments = map[string]bool{
	"secret": true, "token": true, "password": true, "passwd": true,
	"credential": true, "credentials": true, "apikey": true, "auth": true,
	"cookie": true, "private": true, "key": true,
}

var secretSubstrings = []string{"secret", "password", "passwd", "credential", "apikey", "privatekey"}

// isSecretField reports whether a key names credential material, by
// camelCase/underscore segment or by an embedded secret word. It
// only ever inspects the key name, never a value.
func isSecretField(key string) bool {
	var segments []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			segments = append(segments, strings.ToLower(cur.String()))
			cur.Reset()
		}
	}
	prevLower := false
	for _, r := range key {
		switch {
		case r == '_' || r == '-':
			flush()
			prevLower = false
		case unicode.IsUpper(r):
			if prevLower {
				flush()
			}
			cur.WriteRune(unicode.ToLower(r))
			prevLower = false
		default:
			cur.WriteRune(unicode.ToLower(r))
			prevLower = unicode.IsLower(r) || unicode.IsDigit(r)
		}
	}
	flush()
	for _, seg := range segments {
		if secretSegments[seg] {
			return true
		}
	}
	joined := strings.Join(segments, "")
	for _, sub := range secretSubstrings {
		if strings.Contains(joined, sub) {
			return true
		}
	}
	return false
}
