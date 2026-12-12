package indexer

import (
	"errors"
	"strings"
	"unicode/utf8"
)

// CleanFeedXML bounds one feed document and removes the constructs a
// streaming XML parser must never expand: input over the cap, a DOCTYPE
// (internal entities / XXE), and control bytes XML 1.0 forbids. The result
// stays feed-shaped text; callers still parse and admit it item by item.
const MaxFeedXMLBytes = 268435456

var ErrFeedXMLTooLarge = errors.New("indexer: feed document over byte cap")
var ErrFeedXMLDoctype = errors.New("indexer: feed document declares a doctype")

func CleanFeedXML(body string) (string, error) {
	if len(body) > MaxFeedXMLBytes {
		return "", ErrFeedXMLTooLarge
	}
	if i := strings.Index(strings.ToUpper(body), "<!DOCTYPE"); i >= 0 {
		return "", ErrFeedXMLDoctype
	}
	var b strings.Builder
	b.Grow(len(body))
	for _, r := range body {
		if r == utf8.RuneError {
			b.WriteRune('?')
			continue
		}
		if (r < 0x20 && r != '\t' && r != '\n' && r != '\r') || r == 0xFFFE || r == 0xFFFF {
			continue
		}
		b.WriteRune(r)
	}
	return b.String(), nil
}
