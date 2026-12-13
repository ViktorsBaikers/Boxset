package requests

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/text/language"
)

// ErrScopeInvalid reports a scope the selection kind cannot carry; the
// API maps it to 422 validation_failed.
var ErrScopeInvalid = errors.New("request_scope_invalid")

// ErrScopeConflict reports a join whose exact scope differs from the
// open request it resolves to; the API maps it to 409 request_conflict.
var ErrScopeConflict = errors.New("request_scope_conflict")

// Scope is the exact demand inside one selection: which season and
// episode (series only), which edition, and which audio and subtitle
// languages. A nil Season or Episode names no boundary on that axis; a
// set Episode always carries its Season, so a reviewer never sees a
// widened or floating target. The client names only these public
// choices: never a canonical title, slot, target set or need.
type Scope struct {
	Season           *int
	Episode          *int
	Edition          string
	AudioLanguage    string
	SubtitleLanguage string
}

func (s Scope) empty() bool {
	return s.Season == nil && s.Episode == nil && s.Edition == "" &&
		s.AudioLanguage == "" && s.SubtitleLanguage == ""
}

// normalize validates sc against the selection kind, returning the
// canonical copy stored and replayed. Languages are canonical BCP47
// tags; the edition is a trimmed token of at most 64 bytes with no
// control characters and no '=' (the canonical text uses '=' pairs).
func (s Scope) normalize(kind string) (Scope, error) {
	out := s
	out.Edition = strings.TrimSpace(s.Edition)
	if len(out.Edition) > 64 || strings.ContainsAny(out.Edition, "=\n\r\t") {
		return Scope{}, fmt.Errorf("%w: edition", ErrScopeInvalid)
	}
	for _, c := range out.Edition {
		if c < 0x20 {
			return Scope{}, fmt.Errorf("%w: edition", ErrScopeInvalid)
		}
	}
	if out.Season != nil {
		if *out.Season < 0 || *out.Season > 10000 {
			return Scope{}, fmt.Errorf("%w: season", ErrScopeInvalid)
		}
		if kind != "series" {
			return Scope{}, fmt.Errorf("%w: season on %s", ErrScopeInvalid, kind)
		}
	}
	if out.Episode != nil {
		if *out.Episode < 1 || *out.Episode > 100000 {
			return Scope{}, fmt.Errorf("%w: episode", ErrScopeInvalid)
		}
		if kind != "series" || out.Season == nil {
			return Scope{}, fmt.Errorf("%w: episode without season", ErrScopeInvalid)
		}
	}
	var err error
	if out.AudioLanguage, err = normalizeLanguage(out.AudioLanguage); err != nil {
		return Scope{}, err
	}
	if out.SubtitleLanguage, err = normalizeLanguage(out.SubtitleLanguage); err != nil {
		return Scope{}, err
	}
	return out, nil
}

func normalizeLanguage(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if len(raw) > 64 {
		return "", fmt.Errorf("%w: language", ErrScopeInvalid)
	}
	tag, err := language.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("%w: language", ErrScopeInvalid)
	}
	return tag.String(), nil
}

const scopePrefix = "exact "

// canonicalText renders the immutable stored scope: the structured
// fields when any is set, else the caller's legacy free text. The
// edition is last because it may itself contain spaces.
func canonicalText(kind string, sc Scope, legacy string) (string, error) {
	if sc.empty() {
		text := strings.TrimSpace(legacy)
		if text == "" || len(text) > 256 || strings.HasPrefix(text, scopePrefix) {
			return "", fmt.Errorf("%w: scope text", ErrScopeInvalid)
		}
		return text, nil
	}
	var b strings.Builder
	b.WriteString(scopePrefix)
	b.WriteString("kind=" + kind)
	if sc.Season != nil {
		fmt.Fprintf(&b, " season=%d", *sc.Season)
	}
	if sc.Episode != nil {
		fmt.Fprintf(&b, " episode=%d", *sc.Episode)
	}
	if sc.AudioLanguage != "" {
		b.WriteString(" audio=" + sc.AudioLanguage)
	}
	if sc.SubtitleLanguage != "" {
		b.WriteString(" subtitle=" + sc.SubtitleLanguage)
	}
	if sc.Edition != "" {
		b.WriteString(" edition=" + sc.Edition)
	}
	text := b.String()
	if len(text) > 256 {
		return "", fmt.Errorf("%w: scope text", ErrScopeInvalid)
	}
	return text, nil
}

// parseScope reads a stored scope back. ok is false for legacy free
// text, which carries no structured fields.
func parseScope(text string) (sc Scope, ok bool) {
	if !strings.HasPrefix(text, scopePrefix) {
		return Scope{}, false
	}
	head := text[len(scopePrefix):]
	if i := strings.Index(head, " edition="); i >= 0 {
		sc.Edition = head[i+len(" edition="):]
		head = head[:i]
	}
	for _, pair := range strings.Split(head, " ") {
		key, value, found := strings.Cut(pair, "=")
		if !found {
			continue
		}
		switch key {
		case "season":
			if n, err := strconv.Atoi(value); err == nil {
				sc.Season = new(n)
			}
		case "episode":
			if n, err := strconv.Atoi(value); err == nil {
				sc.Episode = new(n)
			}
		case "audio":
			sc.AudioLanguage = value
		case "subtitle":
			sc.SubtitleLanguage = value
		}
	}
	return sc, true
}
