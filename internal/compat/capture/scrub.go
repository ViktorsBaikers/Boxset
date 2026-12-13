package capture

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"

	"github.com/ViktorsBaikers/Boxset/internal/redact"
)

// ScrubExchange returns a copy of e with every credential-bearing
// field masked through the shared redactor: secret-named headers are
// replaced whole, and query and body text pass through redact.String
// so credentials in any spelling are masked. The input is not mutated.
func ScrubExchange(e Exchange) Exchange {
	out := e
	out.Request.Path = redact.String(e.Request.Path)
	out.Request.Query = redact.String(e.Request.Query)
	out.Request.Body = redact.String(e.Request.Body)
	out.Request.Headers = scrubHeaders(e.Request.Headers)
	out.Response.Headers = scrubHeaders(e.Response.Headers)
	out.Response.Body = redact.String(e.Response.Body)
	return out
}

func scrubHeaders(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for name, value := range in {
		if redact.SecretKey(name) {
			out[name] = redact.Marker
		} else {
			out[name] = redact.String(value)
		}
	}
	return out
}

var (
	credPairRE = regexp.MustCompile(`(?i)\b(apikey|api_key|access_token|token|password)\s*[:=]\s*"?([^\s"',;>&\\]+)"?`)
	bearerRE   = regexp.MustCompile(`(?i)\b(bearer|basic)\s+([^\s"',;\\]+)`)
	apiKeyRE   = regexp.MustCompile(`(?i)\b(X-Api-Key\s*:\s*)([^\s"',;\\]+)`)
	jsonSecRE  = regexp.MustCompile(`(?i)("[a-z0-9_.-]*(?:apikey|api_key|api-key|token|password|passwd|secret|authorization|cookie)"\s*:\s*)"((?:[^"\\]|\\.)*)"`)
)

// CheckScrubbed re-reads saved bytes and refuses them while any known
// secret survives in any spelling (raw, percent-encoded, or JSON
// escaped), or while any credential pattern holds a value other than
// the redaction marker. Masking rules can miss a field they do not
// know; this check is what catches it before a set is published.
func CheckScrubbed(data []byte, secrets ...string) error {
	for _, secret := range secrets {
		if len(secret) < 4 {
			continue
		}
		for _, spelling := range spellings(secret) {
			if bytes.Contains(data, []byte(spelling)) {
				return fmt.Errorf("capture scrub check: unscrubbed secret survives")
			}
		}
	}
	if m := credPairRE.FindSubmatch(data); m != nil && !masked(string(m[2])) {
		return fmt.Errorf("capture scrub check: credential pair %q holds a value", m[1])
	}
	if m := bearerRE.FindSubmatch(data); m != nil && !masked(string(m[2])) {
		return fmt.Errorf("capture scrub check: %s credential holds a value", m[1])
	}
	if m := apiKeyRE.FindSubmatch(data); m != nil && !masked(string(m[2])) {
		return fmt.Errorf("capture scrub check: X-Api-Key header holds a value")
	}
	if m := jsonSecRE.FindSubmatch(data); m != nil && !masked(string(m[2])) {
		return fmt.Errorf("capture scrub check: a secret JSON member holds a value")
	}
	return nil
}

func masked(value string) bool {
	return value == redact.Marker || value == url.QueryEscape(redact.Marker)
}

// spellings is every form of a secret the check rewrites: the value as
// written, its percent-encoded form, and its JSON string escape.
func spellings(secret string) []string {
	out := []string{secret}
	if enc := url.QueryEscape(secret); enc != secret {
		out = append(out, enc)
	}
	if raw, err := json.Marshal(secret); err == nil && len(raw) >= 2 {
		if esc := string(raw[1 : len(raw)-1]); esc != secret {
			out = append(out, esc)
		}
	}
	return out
}
