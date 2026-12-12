package queue

import "strings"

// originalIdentityPrefix namespaces decision-owned original acquisition rows
// inside download_history. It must stay identical to
// decision.OriginalIdentityPrefix; queue/original_test.go pins the equality.
const originalIdentityPrefix = "quality-original:"

// IsOriginalRow reports whether a download_history imported identity names a
// retained original acquisition record rather than a user history event.
// Original rows are evidence for decisions, never activity surface rows.
func IsOriginalRow(importedIdentity string) bool {
	return strings.HasPrefix(importedIdentity, originalIdentityPrefix)
}
