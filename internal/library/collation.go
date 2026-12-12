package library

import (
	"errors"
	"fmt"
	"strings"

	"golang.org/x/text/language"
)

// Browse sorting. A title page orders by the stored collation key of the
// resolved language and then the canonical numeric id, so equal names keep a
// total order and every page is deterministic. The supported contexts are the
// finite set the schema stores keys for; any other language resolves to the
// root locale instead of creating an unbounded context.
const (
	browseSortTitle = "title"

	browseDefaultLimit = 50
	browseMaxLimit     = 500

	browseTargetBytes = 128 << 10
	browseHardBytes   = 1 << 20
)

// ErrPageTooLarge is returned when one row cannot fit the hard page bound; the
// caller never receives a silently truncated row.
var ErrPageTooLarge = errors.New("library: page row exceeds the hard bound")

// collationLanguages is the installed finite context set. The schema migration
// stores one key per context; the browse query resolves a caller language into
// one of these.
var collationLanguages = map[string]bool{
	"en": true, "de": true, "es": true, "fr": true, "it": true,
	"ja": true, "ko": true, "pt": true, "ru": true, "zh": true, "und": true,
}

// resolveLanguage validates a canonical BCP47 language and maps it to the
// installed collation context. The empty value is the root context.
func resolveLanguage(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.EqualFold(raw, "und") {
		return "und", nil
	}
	if len(raw) > 64 {
		return "", invalid("language", "must be at most 64 bytes")
	}
	tag, err := language.Parse(raw)
	if err != nil {
		return "", invalid("language", "must be a BCP47 language tag")
	}
	base, _ := tag.Base()
	code := base.String()
	if collationLanguages[code] {
		return code, nil
	}
	return "und", nil
}

// BrowseQuery selects one language-ordered page of canonical titles. A zero
// value means 50 rows, every library, both kinds, ascending title order. Q is
// the raw search input; it is normalized and validated before any SQL.
type BrowseQuery struct {
	Limit     int
	LibraryID LibraryID
	Kind      string
	Language  string
	Sort      string
	Desc      bool
	Q         string
	After     *BrowseCursor
	// Filter is the bounded JSON predicate document (see filters.go).
	Filter string
}

// BrowseItem is one canonical title of a Poster page. MetadataID or Name is
// empty only when its unavailable flag is set; empty never stands for a value
// withheld by current source eligibility.
type BrowseItem struct {
	ID                    TitleID
	MetadataID            string
	MetadataUnavailable   bool
	Kind                  string
	SlotID                SlotID
	Revision              int64
	Monitored             bool
	Profile               string
	MediaState            string
	SizeBytes             int64
	Name                  string
	NameUnavailable       bool
	NameUnavailableReason string
	Spine                 Spine
}

// Spine is the bounded mark window of one slot: at most 24 marks in order, the
// full mark count and the number left out of the window.
type Spine struct {
	Marks        []SpineMark
	FullCount    int64
	OmittedCount int64
}

// SpineMark is one stable mark of a slot. ID names the producer row the mark
// came from; State is the closed stored state.
type SpineMark struct {
	ID    string
	State string
}

// BrowsePage is one page and the snapshot it came from. Total counts the
// current filter, not the page. Next is nil on the last page.
type BrowsePage struct {
	Items              []BrowseItem
	Total              int64
	CollectionRevision int64
	Changed            bool
	ProjectionVersion  uint32
	QueryFingerprint   string
	ResolvedLanguage   string
	Next               *BrowseCursor
}

// spineStates maps the stored rollup letters to the browse state words. O is an
// unmonitored episode; it is kept distinct rather than rewritten as missing.
var spineStates = map[byte]string{
	'F': "on_disk",
	'U': "upgrade",
	'M': "missing",
	'L': "live",
	'S': "unaired",
	'O': "unmonitored",
}

// browseSpine decodes one rollup spine. The series projection is deferred, so
// only a movie slot carries a mark and its id is the canonical slot id, never a
// positional index. A multi-mark row is left without marks rather than given
// invented producer identities.
func browseSpine(slotID SlotID, kind, raw string, full, omitted int64) Spine {
	spine := Spine{FullCount: full, OmittedCount: omitted}
	if kind != kindMovie || len(raw) == 0 || len(raw) > 1 {
		return spine
	}
	state, ok := spineStates[raw[0]]
	if !ok {
		return spine
	}
	spine.Marks = []SpineMark{{ID: fmt.Sprintf("slot:%d", int64(slotID)), State: state}}
	return spine
}
