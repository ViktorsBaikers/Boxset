// Generated-adjacent closure for the Browse selection/collation storage.
// The collation function itself is hand-maintained: sqlc has no expression for
// a Go collator, and the browse migration calls it by SQL name.

package db

import (
	"database/sql/driver"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"
	"modernc.org/sqlite"
)

// boxsetCollationKey is the SQL function the browse migration uses to store
// one language-specific collation key per title. It is registered on the
// process driver before any migration runs, so a fresh schema and a restored
// one produce the same keys. A language outside the installed set collates as
// the root locale; the caller already resolved it to a supported context.
func boxsetCollationKey(language, text string) []byte {
	c := collate.New(languageTag(language))
	var buf collate.Buffer
	return c.Key(&buf, []byte(text))
}

func languageTag(raw string) language.Tag {
	if raw == "" {
		return language.Und
	}
	tag, err := language.Parse(raw)
	if err != nil {
		return language.Und
	}
	return tag
}

func init() {
	if err := sqlite.RegisterDeterministicScalarFunction("boxset_collation_key", 2,
		func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			language, _ := args[0].(string)
			text, _ := args[1].(string)
			return boxsetCollationKey(language, text), nil
		}); err != nil {
		panic(err)
	}
}
