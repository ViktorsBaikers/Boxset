// Package spool is the disk-backed collection spool: one capped
// gzip body per equivalent key, shared concurrent builds, strong
// validators, a 256 MiB LRU and restore/epoch invalidation. A build
// runs to disk under a short snapshot; serving holds only a file
// descriptor, never a store snapshot or row.
package spool

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
)

// Spool refusals; each names one boundary in compat/proof/reasons.json.
var (
	ErrInvalidKey    = errors.New("compat_spool_invalid")
	ErrEntryTooLarge = errors.New("compat_spool_too_large")
	ErrStaleEpoch    = errors.New("compat_spool_stale_epoch")
	ErrSpoolCorrupt  = errors.New("compat_spool_corrupt")
)

// Bounds keep key material finite: a giant persona/query/scope can
// never become a filename or a hash input of unbounded size.
const (
	maxKeyPartBytes = 4096
	maxQueryBytes   = 4096
	maxScopeBytes   = 512
	maxPersonaBytes = 32
	maxRouteBytes   = 256
	maxReprBytes    = 64
)

// Key is the full spool identity: persona, route, normalized query,
// permission scope, collection revision, representation version and
// restore epoch. Encoding (gzip vs identity) is deliberately NOT
// part of the key: one spooled gzip body serves both, decompressing
// as a stream for non-gzip callers. Raw persona/query/scope bytes
// never reach a filename; only the SHA-256 hex of the framed parts.
type Key struct {
	Persona        string
	Route          string
	Query          string // normalized by NormalizeQuery
	Scope          string // permission scope, hashed opaque
	Revision       int64
	Representation string
	Epoch          int64
}

// FoldPersona mirrors the persona table's own format (1-32 bytes of
// [a-z0-9-] after case folding). Duplicated here because spool must
// not import compat (compat wires spool).
func FoldPersona(persona string) (string, error) {
	key := strings.ToLower(persona)
	if len(key) < 1 || len(key) > maxPersonaBytes {
		return "", fmt.Errorf("spool persona length: %w", ErrInvalidKey)
	}
	for _, r := range key {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return "", fmt.Errorf("spool persona character %q: %w", r, ErrInvalidKey)
		}
	}
	return key, nil
}

// NormalizeQuery canonicalizes a raw query: keys sorted, repeated
// values sorted, percent-encoding normalized by re-encoding. Two
// raw queries that differ only in order share one spool entry;
// malformed or oversize input refuses instead of hashing a guess.
func NormalizeQuery(raw string) (string, error) {
	if len(raw) > maxQueryBytes {
		return "", fmt.Errorf("spool query length: %w", ErrInvalidKey)
	}
	if raw == "" {
		return "", nil
	}
	values, err := url.ParseQuery(raw)
	if err != nil {
		return "", fmt.Errorf("spool query %q: %w", raw, ErrInvalidKey)
	}
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		vals := values[k]
		sort.Strings(vals)
		for _, v := range vals {
			if b.Len() > 0 {
				b.WriteByte('&')
			}
			b.WriteString(url.QueryEscape(k))
			b.WriteByte('=')
			b.WriteString(url.QueryEscape(v))
		}
	}
	if b.Len() > maxQueryBytes {
		return "", fmt.Errorf("spool normalized query length: %w", ErrInvalidKey)
	}
	return b.String(), nil
}

// Validate checks every key part before hashing or building.
func (k Key) Validate() (Key, error) {
	persona, err := FoldPersona(k.Persona)
	if err != nil {
		return Key{}, err
	}
	k.Persona = persona
	if len(k.Route) < 1 || len(k.Route) > maxRouteBytes {
		return Key{}, fmt.Errorf("spool route length: %w", ErrInvalidKey)
	}
	normalized, err := NormalizeQuery(k.Query)
	if err != nil {
		return Key{}, err
	}
	k.Query = normalized
	if len(k.Scope) < 1 || len(k.Scope) > maxScopeBytes {
		return Key{}, fmt.Errorf("spool scope length: %w", ErrInvalidKey)
	}
	if len(k.Representation) < 1 || len(k.Representation) > maxReprBytes {
		return Key{}, fmt.Errorf("spool representation length: %w", ErrInvalidKey)
	}
	if k.Revision < 1 || k.Epoch < 0 {
		return Key{}, fmt.Errorf("spool revision/epoch %d/%d: %w", k.Revision, k.Epoch, ErrInvalidKey)
	}
	return k, nil
}

// Hash is the spool filename stem: SHA-256 over length-framed parts,
// so no separator byte inside a part can shift a boundary.
func (k Key) Hash() string {
	h := sha256.New()
	for _, part := range []string{k.Persona, k.Route, k.Query, k.Scope, k.Representation} {
		var lenBuf [binary.MaxVarintLen64]byte
		n := binary.PutUvarint(lenBuf[:], uint64(len(part))) //nolint:gosec // len is bounded above
		h.Write(lenBuf[:n])
		h.Write([]byte(part))
	}
	var numBuf [binary.MaxVarintLen64]byte
	for _, v := range []uint64{uint64(k.Revision), uint64(k.Epoch)} { //nolint:gosec // validated >= bounds above
		n := binary.PutUvarint(numBuf[:], v)
		h.Write(numBuf[:n])
	}
	return hex.EncodeToString(h.Sum(nil))
}
