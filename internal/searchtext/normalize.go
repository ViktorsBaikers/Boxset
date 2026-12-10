// Package searchtext owns the one locale-independent text transform used by
// the Library title search. The transform is deliberately narrow: trim outer
// Unicode space, NFC, Unicode lowercase, NFC. It keeps internal whitespace,
// punctuation, separators, diacritics, marks and digits, and never
// transliterates or strips accents.
package searchtext

import (
	"database/sql/driver"
	"errors"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
	"modernc.org/sqlite"
)

const (
	// MaxSourceBytes bounds one canonical name or alias after normalization.
	MaxSourceBytes = 4096
	// MaxQueryBytes bounds one search query, raw and normalized.
	MaxQueryBytes = 128
	// Recipe names the persisted search key recipe.
	Recipe = "browse.search.nfc-lower-nfc.1"
)

var (
	// ErrInvalid is the structured refusal of text the search transform cannot
	// accept: invalid UTF-8, NUL, the document separator, or a normalized value
	// over the source bound.
	ErrInvalid = errors.New("searchtext: invalid text")
)

// Normalize applies the search transform to one source value. It accepts a
// value that normalizes to empty; the caller decides whether empty is usable.
// Invalid UTF-8, NUL and U+0001 are refused, and so is a normalized value over
// MaxSourceBytes.
func Normalize(s string) (string, error) {
	if !utf8.ValidString(s) || strings.IndexByte(s, 0) >= 0 || strings.IndexByte(s, 1) >= 0 {
		return "", ErrInvalid
	}
	n := strings.TrimSpace(s)
	n = norm.NFC.String(n)
	n = strings.ToLower(n)
	n = norm.NFC.String(n)
	if len(n) > MaxSourceBytes {
		return "", ErrInvalid
	}
	return n, nil
}

// NormalizeQuery validates and normalizes one search query. The raw and the
// normalized value must both stay within MaxQueryBytes, and the normalized
// value must be nonempty.
func NormalizeQuery(s string) (string, error) {
	if len(s) > MaxQueryBytes {
		return "", ErrInvalid
	}
	n, err := Normalize(s)
	if err != nil {
		return "", err
	}
	if n == "" || len(n) > MaxQueryBytes {
		return "", ErrInvalid
	}
	return n, nil
}

// Short reports whether a normalized query is one or two Unicode codepoints.
// A short query uses the indexed exact/prefix lookup; a longer one answers
// from the literal term index.
func Short(normalized string) bool {
	return utf8.RuneCountInString(normalized) <= 2
}

// Prefix returns the first n Unicode codepoints of a normalized term, or the
// empty string when the term is shorter. The SQL prefix table stores the one-
// and two-codepoint forms.
func Prefix(normalized string, n int) string {
	if n < 1 {
		return ""
	}
	runes := []rune(normalized)
	if len(runes) < n {
		return ""
	}
	return string(runes[:n])
}

// SourceTerm is the normalized term for one source value, or the empty string
// when the value carries no searchable text. A source value over the bound is
// an invalid input, never truncated.
func SourceTerm(s string) (string, error) {
	n, err := Normalize(s)
	if err != nil {
		return "", err
	}
	return n, nil
}

func init() {
	// SQLite cannot lowercase or NFC-normalize in SQL, so the migration and the
	// maintenance triggers call this Go function instead of a SQL approximation.
	if err := sqlite.RegisterDeterministicScalarFunction("boxset_search_prefix", 2,
		func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			term, _ := args[0].(string)
			n, _ := args[1].(int64)
			return Prefix(term, int(n)), nil
		}); err != nil {
		panic(err)
	}
	if err := sqlite.RegisterDeterministicScalarFunction("boxset_search_normalize", 1,
		func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			s, _ := args[0].(string)
			// A canonical row over the source bound keeps its bytes and simply
			// contributes no search term; the migration and maintenance triggers
			// must never abort on unrelated legacy data.
			n, err := Normalize(s)
			if err != nil {
				return "", nil
			}
			return n, nil
		}); err != nil {
		panic(err)
	}
}
