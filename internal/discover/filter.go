package discover

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

// allowedFilterKeys is the whole technical-filter allowlist. Any other
// key — above all any identity-shaped key — refuses before the
// catalogue read, so a filter can never name another member.
var allowedFilterKeys = map[string]bool{
	"mode": true, "scope": true, "seed": true,
	"hide_owned": true, "hide_requested": true,
	"limit": true, "cursor": true,
}

// forbiddenKeyParts refuse identity- or query-shaped keys even when a
// caller invents a spelling outside the allowlist entries above.
var forbiddenKeyParts = []string{
	"actor", "user", "owner", "requester", "created_by", "createdby",
	"slot", "sql", "where", "select", "token", "secret", "password", "credential",
}

// ValidateFilters refuses any raw filter token outside the allowlist.
// Callers run it before any catalogue read.
func ValidateFilters(tokens []string) error {
	for _, tok := range tokens {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		key := tok
		if i := strings.IndexByte(tok, '='); i >= 0 {
			key = tok[:i]
		}
		key = strings.ToLower(strings.TrimSpace(key))
		if !allowedFilterKeys[key] {
			return fmt.Errorf("%w: %q", ErrForbiddenFilter, key)
		}
		for _, part := range forbiddenKeyParts {
			if strings.Contains(key, part) {
				return fmt.Errorf("%w: %q", ErrForbiddenFilter, key)
			}
		}
	}
	return nil
}

type cursorBind struct {
	actorKey      string
	mode          string
	scope         string
	seed          string
	hideOwned     bool
	hideRequested bool
}

type cursorBody struct {
	V           int    `json:"v"`
	Off         int    `json:"off"`
	ActorDigest string `json:"a"`
	Mode        string `json:"m"`
	Scope       string `json:"s"`
	Seed        string `json:"e"`
	HideOwned   bool   `json:"ho"`
	HideReq     bool   `json:"hr"`
}

func actorDigest(actorKey string) string {
	sum := sha256.Sum256([]byte("discover-cursor\x00" + actorKey))
	return hex.EncodeToString(sum[:])[:16]
}

func encodeCursor(offset int, bind cursorBind) string {
	body, _ := json.Marshal(cursorBody{
		V: 1, Off: offset, ActorDigest: actorDigest(bind.actorKey),
		Mode: bind.mode, Scope: bind.scope, Seed: bind.seed,
		HideOwned: bind.hideOwned, HideReq: bind.hideRequested,
	})
	return base64.RawURLEncoding.EncodeToString(body)
}

func decodeCursor(cursor string, bind cursorBind) (int, error) {
	if strings.TrimSpace(cursor) == "" {
		return 0, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return 0, fmt.Errorf("%w: encoding", ErrInvalidCursor)
	}
	var body cursorBody
	if err := json.Unmarshal(raw, &body); err != nil {
		return 0, fmt.Errorf("%w: shape", ErrInvalidCursor)
	}
	if body.V != 1 || body.Off < 0 ||
		body.ActorDigest != actorDigest(bind.actorKey) ||
		body.Mode != bind.mode || body.Scope != bind.scope || body.Seed != bind.seed ||
		body.HideOwned != bind.hideOwned || body.HideReq != bind.hideRequested {
		return 0, fmt.Errorf("%w: binding", ErrInvalidCursor)
	}
	return body.Off, nil
}
