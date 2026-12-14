// Package naming renders the installation's movie naming templates. Rendering is
// pure: it reads no filesystem, database, provider or process state and returns
// one extensionless path component. Callers own the current facts, the rooted
// destination and every physical effect.
package naming

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ViktorsBaikers/Boxset/internal/metadata"
	"github.com/ViktorsBaikers/Boxset/internal/parse"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// NamingConfig is the persisted movie naming configuration. ID is the singleton
// row identity; Revision is its write token.
type NamingConfig struct {
	ID       int64       `json:"id"`
	Revision int64       `json:"revision"`
	Movie    MovieConfig `json:"movie"`
	// WaitForTitle is the revision flag on this same row: when set, a
	// series import whose episode has no truthful descriptive title is
	// retained waiting instead of publishing under the safe fallback.
	WaitForTitle bool `json:"wait_for_title"`
}

// MovieConfig is the movie naming policy. Rename stays off until a later owner
// enables it.
type MovieConfig struct {
	Rename bool   `json:"rename"`
	File   string `json:"file"`
	Folder string `json:"folder"`
}

// MovieField names one of the two compiled movie templates.
type MovieField string

const (
	MovieFile   MovieField = "movie.file"
	MovieFolder MovieField = "movie.folder"
)

// MovieInput is the resolved, attributed input one render consumes. A zero Go
// fact is unobserved, not a known empty value.
type MovieInput struct {
	NamingLanguage string
	Title          metadata.Fact[string]
	Year           metadata.Fact[int32]
	Quality        metadata.Fact[parse.Quality]
}

// Template is one immutable compiled template.
type Template struct {
	field MovieField
	nodes []node
}

// Rendered is one extensionless component: a file stem for MovieFile, a folder
// component for MovieFolder.
type Rendered struct {
	Component string
}

// Error is one bounded rendering refusal. It never carries a template value or
// a path.
type Error struct {
	Code   string
	Field  MovieField
	Offset int
	Reason parse.Reason
}

func (e *Error) Error() string {
	return fmt.Sprintf("%s: %s at %d", e.Code, e.Field, e.Offset)
}

// Reason exposes the bounded non-secret reason.
func (e *Error) ReasonCode() parse.Reason { return e.Reason }

// DefaultConfig is the initialization data a fresh installation seeds. It is
// never a fallback after a failed or missing persisted read.
func DefaultConfig() NamingConfig {
	return NamingConfig{ID: 1, Revision: 1, Movie: MovieConfig{
		Rename: false,
		File:   "{Movie Title} ({Release Year}) {Quality Full}",
		Folder: "{Movie Title} ({Release Year})",
	}}
}

// ReadConfig reads the one persisted naming row in the caller's transaction.
// A missing row is an error, never a default.
func ReadConfig(ctx context.Context, tx *sql.Tx) (NamingConfig, error) {
	row, err := storedb.New(tx).ReadNamingConfig(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return NamingConfig{}, &Error{Code: "naming_config_missing", Offset: -1, Reason: parse.Reason{Code: "dependency_unavailable"}}
	}
	if err != nil {
		return NamingConfig{}, err
	}
	wait, err := storedb.New(tx).GetNamingWaitForTitle(ctx)
	if err != nil {
		return NamingConfig{}, err
	}
	return NamingConfig{
		ID:       row.ID,
		Revision: row.Revision,
		Movie: MovieConfig{
			Rename: row.MovieRename == 1,
			File:   row.MovieFile,
			Folder: row.MovieFolder,
		},
		WaitForTitle: wait == 1,
	}, nil
}

const (
	maxTemplateBytes  = 4096
	maxNodes          = 256
	maxRenderBytes    = 1024
	maxComponentBytes = 255
)

// CompileMovie compiles one movie template. Compilation is deterministic and
// performs no I/O.
func CompileMovie(field MovieField, template string) (*Template, error) {
	if field != MovieFile && field != MovieFolder {
		return nil, &Error{Code: "naming_field_invalid", Field: field, Offset: -1}
	}
	if len(template) == 0 || len(template) > maxTemplateBytes || !utf8.ValidString(template) {
		return nil, &Error{Code: "naming_template_invalid", Field: field, Offset: -1}
	}
	parser := templateParser{field: field, src: template}
	nodes, err := parser.parse()
	if err != nil {
		return nil, err
	}
	if len(nodes) > maxNodes {
		return nil, &Error{Code: "naming_limit_exceeded", Field: field, Offset: -1}
	}
	return &Template{field: field, nodes: nodes}, nil
}

// node is one literal or token piece of a compiled template.
type node struct {
	kind     nodeKind
	text     string // literal text, token spelling or affixes
	token    token
	affix    affix
	operand  operand
	spelling spelling
	seps     byte // '.' or '_' replacing the token's ASCII spaces
}

type nodeKind int

const (
	nodeLiteral nodeKind = iota
	nodeToken
)

type affix struct {
	left, right bool
}

type operand struct {
	present bool
	value   int64
}

type spelling int

const (
	spellCanonical spelling = iota
	spellLower
	spellUpper
)

type token int

const (
	tokenTitle token = iota
	tokenYear
	tokenQuality
)

type templateParser struct {
	field  MovieField
	src    string
	pos    int
	nodes  []node
	offset int
}

func (p *templateParser) parse() ([]node, error) {
	var literal strings.Builder
	flush := func() {
		if literal.Len() > 0 {
			p.nodes = append(p.nodes, node{kind: nodeLiteral, text: literal.String()})
			literal.Reset()
		}
	}
	for p.pos < len(p.src) {
		if strings.HasPrefix(p.src[p.pos:], "{{") {
			literal.WriteString("{")
			p.pos += 2
			continue
		}
		if strings.HasPrefix(p.src[p.pos:], "}}") {
			literal.WriteString("}")
			p.pos += 2
			continue
		}
		if p.src[p.pos] == '}' {
			return nil, p.invalid()
		}
		if p.src[p.pos] != '{' {
			if p.src[p.pos] == '/' || p.src[p.pos] == '\\' || p.src[p.pos] < 0x20 {
				p.offset = p.pos
				return nil, p.invalid()
			}
			literal.WriteByte(p.src[p.pos])
			p.pos++
			continue
		}
		flush()
		if err := p.expression(); err != nil {
			return nil, err
		}
	}
	flush()
	return p.nodes, nil
}

func (p *templateParser) invalid() error {
	return &Error{Code: "naming_template_invalid", Field: p.field, Offset: p.offset}
}

func (p *templateParser) expression() error {
	start := p.pos
	p.pos++ // '{'
	end := strings.IndexByte(p.src[p.pos:], '}')
	if end < 0 {
		p.offset = start
		return p.invalid()
	}
	body := p.src[p.pos : p.pos+end]
	p.pos += end + 1
	if strings.ContainsAny(body, "{}") {
		p.offset = start
		return p.invalid()
	}
	n, err := p.parseBody(body)
	if err != nil {
		return err
	}
	p.nodes = append(p.nodes, n)
	return nil
}

func (p *templateParser) parseBody(body string) (node, error) {
	n := node{kind: nodeToken, spelling: spellCanonical}
	inner := body
	if left, ok := strings.CutPrefix(inner, "-"); ok {
		n.affix.left = true
		inner = left
	}
	if right, ok := strings.CutSuffix(inner, "-"); ok {
		n.affix.right = true
		inner = right
	}
	// A prefix/suffix affix may be any of the admitted punctuation runs.
	inner = trimAffixes(inner)
	if inner == "" {
		p.offset = p.pos - len(body) - 1
		return node{}, p.invalid()
	}
	name, operandText, hasOperand := strings.Cut(inner, ":")
	if hasOperand {
		value, err := strconv.ParseInt(operandText, 10, 64)
		if err != nil {
			p.offset = p.pos - len(body) - 1
			return node{}, p.invalid()
		}
		n.operand = operand{present: true, value: value}
	}
	words, seps, ok := splitTokenName(name)
	if !ok {
		p.offset = p.pos - len(body) - 1
		return node{}, p.invalid()
	}
	canonical := strings.Join(words, " ")
	lower := strings.ToLower(canonical)
	switch {
	case canonical == lower:
		n.spelling = spellLower
	case canonical == strings.ToUpper(canonical):
		n.spelling = spellUpper
	}
	switch lower {
	case "movie title":
		n.token = tokenTitle
	case "release year":
		n.token = tokenYear
	case "quality full":
		n.token = tokenQuality
	default:
		p.offset = p.pos - len(body) - 1
		return node{}, p.invalid()
	}
	if n.token == tokenQuality && p.field == MovieFolder {
		p.offset = p.pos - len(body) - 1
		return node{}, p.invalid()
	}
	if n.token != tokenTitle && n.token != tokenYear && n.operand.present {
		p.offset = p.pos - len(body) - 1
		return node{}, p.invalid()
	}
	if n.operand.present {
		abs := n.operand.value
		if abs < 0 {
			abs = -abs
		}
		switch n.token {
		case tokenTitle:
			if abs < 4 || abs > 4096 || n.operand.value == 0 {
				p.offset = p.pos - len(body) - 1
				return node{}, p.invalid()
			}
		case tokenYear:
			if n.operand.value < 1 || n.operand.value > 9 {
				p.offset = p.pos - len(body) - 1
				return node{}, p.invalid()
			}
		}
	}
	n.seps = seps
	return n, nil
}

func trimAffixes(s string) string {
	for len(s) > 0 {
		r, size := utf8.DecodeRuneInString(s)
		if !strings.ContainsRune("- []()", r) {
			break
		}
		s = s[size:]
	}
	for len(s) > 0 {
		r, size := utf8.DecodeLastRuneInString(s)
		if !strings.ContainsRune("- []()", r) {
			break
		}
		s = s[:len(s)-size]
	}
	return s
}

// splitTokenName splits the canonical token words and derives the value-space
// separator the spelling selects. Mixed separators are invalid.
func splitTokenName(name string) ([]string, byte, bool) {
	if name == "" {
		return nil, 0, false
	}
	var sep byte
	words := []string{name}
	for _, candidate := range []byte{'.', '_'} {
		if strings.ContainsRune(name, rune(candidate)) {
			if sep != 0 {
				return nil, 0, false
			}
			sep = candidate
			words = strings.Split(name, string(candidate))
		}
	}
	if sep == 0 {
		words = strings.Split(name, " ")
	}
	for _, word := range words {
		if word == "" || strings.ContainsAny(word, " \t") {
			return nil, 0, false
		}
	}
	return words, sep, true
}

// Render renders one compiled template from resolved input.
func (t *Template) Render(in MovieInput) (Rendered, error) {
	if t == nil {
		return Rendered{}, &Error{Code: "naming_template_invalid", Offset: -1}
	}
	var out strings.Builder
	for _, n := range t.nodes {
		if n.kind == nodeLiteral {
			out.WriteString(n.text)
			continue
		}
		value, err := t.value(n, in)
		if err != nil {
			return Rendered{}, err
		}
		if n.affix.left {
			out.WriteByte('-')
		}
		out.WriteString(value)
		if n.affix.right {
			out.WriteByte('-')
		}
		if out.Len() > maxRenderBytes {
			return Rendered{}, &Error{Code: "naming_limit_exceeded", Field: t.field, Offset: -1}
		}
	}
	component, err := finishComponent(t.field, out.String())
	if err != nil {
		return Rendered{}, err
	}
	return Rendered{Component: component}, nil
}

func (t *Template) value(n node, in MovieInput) (string, error) {
	var raw string
	switch n.token {
	case tokenTitle:
		if err := requireFact(t.field, in.Title.State); err != nil {
			return "", err
		}
		raw = in.Title.Value
		if raw == "" {
			return "", &Error{Code: "naming_fact_invalid", Field: t.field, Offset: -1}
		}
	case tokenYear:
		if err := requireFact(t.field, in.Year.State); err != nil {
			return "", err
		}
		raw = strconv.FormatInt(int64(in.Year.Value), 10)
	case tokenQuality:
		if err := requireFact(t.field, in.Quality.State); err != nil {
			return "", err
		}
		q, err := quality(in.Quality.Value)
		if err != nil {
			return "", &Error{Code: "naming_fact_invalid", Field: t.field, Offset: -1}
		}
		raw = q
	}
	value := sanitizeToken(raw)
	if n.seps != 0 {
		value = strings.ReplaceAll(value, " ", string(n.seps))
	}
	switch n.spelling {
	case spellLower:
		value = strings.ToLower(value)
	case spellUpper:
		value = strings.ToUpper(value)
	}
	if n.operand.present {
		switch n.token {
		case tokenTitle:
			value = truncate(value, int(n.operand.value))
		case tokenYear:
			value = padYear(value, int(n.operand.value))
		}
	}
	return value, nil
}

func requireFact(field MovieField, state string) error {
	switch state {
	case metadata.FactKnown:
		return nil
	case metadata.FactConflict:
		return &Error{Code: "naming_fact_conflict", Field: field, Offset: -1, Reason: parse.Reason{Code: "identity_conflict"}}
	case metadata.FactUnknown, "":
		return &Error{Code: "naming_fact_unknown", Field: field, Offset: -1, Reason: parse.Reason{Code: "source_unavailable"}}
	default:
		return &Error{Code: "naming_fact_invalid", Field: field, Offset: -1}
	}
}

// sanitizeToken applies the raw-token stage only: path separators, controls,
// Windows-invalid characters and raw dot runs are replaced. Formatting stages
// run afterwards.
func sanitizeToken(value string) string {
	var b strings.Builder
	b.Grow(len(value))
	dots := 0
	for _, r := range value {
		switch {
		case r == '/' || r == '\\' || r == 0 || r < 0x20 || r == 0x7f,
			strings.ContainsRune(`<>:"|?*`, r):
			b.WriteByte('_')
			dots = 0
		case r >= 0xE000 && r <= 0xF8FF:
			b.WriteByte('_')
			dots = 0
		case r == '.':
			dots++
			if dots >= 2 {
				// Replace the whole run; the first dot already written is swapped for
				// one underscore.
				s := b.String()
				b.Reset()
				b.WriteString(strings.TrimSuffix(s, "."))
				b.WriteByte('_')
			} else {
				b.WriteRune(r)
			}
		default:
			dots = 0
			b.WriteRune(r)
		}
	}
	return b.String()
}

// truncate keeps the beginning (positive width) or the end (negative width) of a
// value inside the requested scalar width, emitting a formatter ellipsis.
func truncate(value string, width int) string {
	runes := []rune(value)
	if width > 0 {
		if len(runes) <= width {
			return value
		}
		return string(runes[:width-3]) + ellipsisMarker
	}
	limit := -width
	if len(runes) <= limit {
		return value
	}
	return ellipsisMarker + string(runes[len(runes)-(limit-3):])
}

func padYear(value string, width int) string {
	for len(value) < width {
		value = "0" + value
	}
	return value
}

// quality renders the canonical quality code plus its proper and real version
// suffixes.
func quality(q parse.Quality) (string, error) {
	code := q.Code
	if code == "" || code == "unknown" || !validQualityCode(code) {
		return "", errQuality
	}
	out := code
	version, real := q.Revision.Version, q.Revision.Real
	if version < 0 || real < 0 {
		return "", errQuality
	}
	switch {
	case version == 1 && real == 0:
	case version == 2 && real == 0:
		out += " Proper"
	case version > 2 && real == 0:
		out += " Proper" + strconv.Itoa(version)
	case version == 1 && real == 1:
		out += " REAL"
	case version == 1 && real > 1:
		out += " REAL" + strconv.Itoa(real)
	case version == 2 && real == 1:
		out += " Proper REAL"
	case version == 2 && real > 1:
		out += " Proper REAL" + strconv.Itoa(real)
	case version > 2 && real == 1:
		out += " Proper" + strconv.Itoa(version) + " REAL"
	case version > 2 && real > 1:
		out += " Proper" + strconv.Itoa(version) + " REAL" + strconv.Itoa(real)
	default:
		return "", errQuality
	}
	if len(out) > 128 {
		return "", errQuality
	}
	return out, nil
}

var errQuality = errors.New("naming: quality invalid")

func validQualityCode(code string) bool {
	if len(code) < 1 || len(code) > 64 {
		return false
	}
	for _, r := range code {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return false
		}
	}
	return true
}

// finishComponent applies the ordered ordinary-separator cleanup and the final
// component safety rules. Formatter ellipses are preserved as authority while
// ordinary dot runs collapse.
func finishComponent(field MovieField, s string) (string, error) {
	if !utf8.ValidString(s) {
		return "", &Error{Code: "naming_component_invalid", Field: field, Offset: -1}
	}
	s = strings.ReplaceAll(collapseSeparators(s), ellipsisMarker, "...")
	s = strings.TrimRight(s, " .")
	for _, r := range s {
		if r < 0x20 || r == 0x7f || strings.ContainsRune(`<>:"|?*`, r) {
			s = strings.ReplaceAll(s, string(r), "_")
		}
	}
	if s == "" || s == "." || s == ".." {
		return "", &Error{Code: "naming_component_invalid", Field: field, Offset: -1, Reason: parse.Reason{Code: "naming_invalid"}}
	}
	if reserved(s) {
		s = "_" + s
	}
	if len(s) > maxComponentBytes {
		return "", &Error{Code: "naming_component_invalid", Field: field, Offset: -1}
	}
	return s, nil
}

const ellipsisMarker = "\uE000"

func collapseSeparators(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	var prev rune
	for _, r := range s {
		if r == prev && (r == ' ' || r == '.' || r == '_' || r == '-') {
			continue
		}
		b.WriteRune(r)
		prev = r
	}
	return b.String()
}

func reserved(s string) bool {
	base, _, _ := strings.Cut(strings.ToUpper(s), ".")
	switch base {
	case "CON", "PRN", "AUX", "NUL":
		return true
	}
	if len(base) == 4 {
		switch base[:3] {
		case "COM", "LPT":
			return base[3] >= '1' && base[3] <= '9'
		}
	}
	return false
}
