package indexer

// The Newznab/Torznab wire arm: the caps discovery document, the body-level
// error vocabulary and the query parameters a search carries. The configured
// Source owns transport, credentials, persistence and retry policy; this file
// owns only the protocol shape both kinds share.

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// Provider refusals are explicit Test outcomes. Each wraps ErrTestFailed so a
// caller that only knows the owner-level failure keeps working, while a caller
// that needs the exact refusal can match the narrower value.
var (
	// ErrProviderAuth is a caps answer that refused the stored credential:
	// Newznab reports this with HTTP 200 and an error code in the body.
	ErrProviderAuth = fmt.Errorf("%w: provider refused the credential", ErrTestFailed)
	// ErrProviderBody is an unparseable or semantically invalid caps answer.
	ErrProviderBody = fmt.Errorf("%w: provider body refused", ErrTestFailed)
	// ErrProviderPartial is a caps answer that omitted the identifying version
	// or the page limit this source must know before it is usable.
	ErrProviderPartial = fmt.Errorf("%w: provider caps incomplete", ErrTestFailed)
)

// Newznab reports a refused credential or suspended account inside a successful
// HTTP answer. Only these codes name the credential; every other body error is
// a malformed answer.
const (
	newznabCodeIncorrectCredentials  = "100"
	newznabCodeInsufficientPrivilege = "101"
	newznabCodeAccountSuspended      = "102"
)

// capsDocument is the Newznab/Torznab caps answer. A missing element stays
// empty; it never becomes an advertised capability.
type capsDocument struct {
	XMLName         xml.Name
	RootCode        string `xml:"code,attr"`
	RootDescription string `xml:"description,attr"`
	Error           struct {
		Code        string `xml:"code,attr"`
		Description string `xml:"description,attr"`
	} `xml:"error"`
	Server struct {
		Version string `xml:"version,attr"`
		Title   string `xml:"title,attr"`
	} `xml:"server"`
	Limits struct {
		Max     int `xml:"max,attr"`
		Default int `xml:"default,attr"`
	} `xml:"limits"`
	Searching  capsSearching `xml:"searching"`
	Categories struct {
		Category []struct {
			ID          int    `xml:"id,attr"`
			Name        string `xml:"name,attr"`
			Subcategory []struct {
				ID   int    `xml:"id,attr"`
				Name string `xml:"name,attr"`
			} `xml:"subcat"`
		} `xml:"category"`
	} `xml:"categories"`
}

// capsSearching is the searching capset of one caps answer.
type capsSearching struct {
	Search      searchingElement `xml:"search"`
	TVSearch    searchingElement `xml:"tv-search"`
	MovieSearch searchingElement `xml:"movie-search"`
	AudioSearch searchingElement `xml:"audio-search"`
	BookSearch  searchingElement `xml:"book-search"`
}

// searchingElement is one Newznab search capability declaration.
type searchingElement struct {
	Available       string `xml:"available,attr"`
	SupportedParams string `xml:"supportedParams,attr"`
}

// state is the declared capability state: available yes means supported, no
// means unsupported and an absent element stays unknown.
func (e searchingElement) state() string {
	switch strings.ToLower(strings.TrimSpace(e.Available)) {
	case "yes":
		return "supported"
	case "no":
		return "unsupported"
	}
	return ""
}

// Bounds every provider answer this arm parses before the decoder sees it, and
// the version string a caps answer may advertise.
const (
	maxCapsBodyBytes        = 1 << 20
	maxProviderVersionBytes = 64
)

// newznabCapabilities admits one caps answer into the stored capability value.
// The protocol and representation come from the configured kind, never from
// provider text; modes come only from what the answer advertised.
func newznabCapabilities(row storedb.IndexerConfig, body string) (Capabilities, error) {
	if len(body) > maxCapsBodyBytes {
		return Capabilities{}, ErrProviderBody
	}
	var document capsDocument
	if err := xml.Unmarshal([]byte(body), &document); err != nil {
		return Capabilities{}, ErrProviderBody
	}
	// A provider can answer a failed request with the error element as the
	// whole document, not only as a child of caps.
	code, description := document.Error.Code, document.Error.Description
	switch document.XMLName.Local {
	case "error":
		code, description = document.RootCode, document.RootDescription
	case "caps":
	default:
		return Capabilities{}, ErrProviderBody
	}
	if code != "" || description != "" {
		return Capabilities{}, newznabRefusal(code)
	}
	version := strings.TrimSpace(document.Server.Version)
	if len(version) > maxProviderVersionBytes {
		return Capabilities{}, ErrProviderBody
	}
	if version == "" || document.Limits.Max < 1 {
		return Capabilities{}, ErrProviderPartial
	}
	protocol := "usenet"
	if row.Kind == "torznab" {
		protocol = "torrent"
	}
	caps := Capabilities{
		SourceID:       SourceID(row.ID),
		ConfigRevision: row.ConfigRevision,
		Protocol:       protocol,
		Representation: row.Kind,
		Version:        version,
	}
	if max := document.Limits.Max; max >= 1 && max <= 1000 {
		limit := uint16(max)
		caps.PageLimit = &limit
	}
	if document.Limits.Default >= 1 && document.Limits.Default <= document.Limits.Max && document.Limits.Default <= 1000 {
		limit := uint16(document.Limits.Default)
		caps.PageDefault = &limit
	}
	caps.SearchModes = newznabModes(document.Searching)
	for _, category := range document.Categories.Category {
		caps.addCategory(row.Kind == "torznab", category.ID, category.Name)
		for _, subcategory := range category.Subcategory {
			caps.addCategory(row.Kind == "torznab", subcategory.ID, subcategory.Name)
		}
	}
	return caps, nil
}

// Category name bounds keep the stored capability payload well inside its
// column. A name over the per-name bound, or one that would exceed the total
// name budget, becomes an empty placeholder so CategoryNames stays aligned with
// Categories instead of overflowing or failing the whole caps answer.
const (
	maxCategoryNameBytes    = 128
	maxCategoryNameBudget   = 32 << 10
	maxCapabilityCategories = 512
)

// addCategory appends one advertised category and, for Torznab, its provider
// label and anime derivation. The identifier bound is shared by categories and
// subcategories.
func (c *Capabilities) addCategory(torznab bool, id int, name string) {
	if id <= 0 || len(c.Categories) >= maxCapabilityCategories {
		return
	}
	c.Categories = append(c.Categories, id)
	if !torznab {
		return
	}
	name = strings.TrimSpace(name)
	if len(name) > maxCategoryNameBytes || categoryNameBytes(c.CategoryNames)+len(name) > maxCategoryNameBudget {
		name = ""
	}
	c.CategoryNames = append(c.CategoryNames, name)
	if name != "" && animeCategory(name) {
		c.AnimeCategories = append(c.AnimeCategories, id)
	}
}

func categoryNameBytes(names []string) int {
	total := 0
	for _, name := range names {
		total += len(name)
	}
	return total
}

// maxCapabilityPayloadBytes keeps the stored capability JSON inside its column.
// Names are already byte-budgeted, but JSON escaping of a hostile name can still
// multiply the payload; dropping the labels is safe because Categories and the
// mode facts remain.
const maxCapabilityPayloadBytes = 64 << 10

// marshalCapabilityPayload encodes the admitted facts and enforces the stored
// bound. On overflow it drops the Torznab category labels and retries; a payload
// that is still oversized is a typed provider-body refusal, never a store error.
func marshalCapabilityPayload(caps *Capabilities) (string, error) {
	payload, err := json.Marshal(caps)
	if err != nil {
		return "", err
	}
	if len(payload) < maxCapabilityPayloadBytes {
		return string(payload), nil
	}
	caps.CategoryNames = nil
	caps.AnimeCategories = nil
	payload, err = json.Marshal(caps)
	if err != nil {
		return "", err
	}
	if len(payload) >= maxCapabilityPayloadBytes {
		return "", ErrProviderBody
	}
	return string(payload), nil
}

// newznabModes maps the advertised searching element onto mode states. A mode
// the answer did not mention is absent, which a consumer reads as unknown.
func newznabModes(searching capsSearching) []Mode {
	declared := []struct {
		mode    string
		element searchingElement
	}{
		{mode: "text", element: searching.Search},
		{mode: "tv", element: searching.TVSearch},
		{mode: "movie", element: searching.MovieSearch},
		{mode: "audio", element: searching.AudioSearch},
		{mode: "book", element: searching.BookSearch},
	}
	var modes []Mode
	for _, item := range declared {
		if state := item.element.state(); state != "" {
			modes = append(modes, Mode{Mode: item.mode, State: state, Params: splitTokens(item.element.SupportedParams)})
		}
	}
	return modes
}

// newznabRefusal maps one provider body error code onto the explicit refusal it
// names. Only the credential and account codes are auth; every other code is a
// body refusal.
func newznabRefusal(code string) error {
	switch code {
	case newznabCodeIncorrectCredentials, newznabCodeInsufficientPrivilege, newznabCodeAccountSuspended:
		return ErrProviderAuth
	}
	return ErrProviderBody
}

// newznabFeedRefusal classifies a search answer before RSS parsing. A provider
// can refuse a query with HTTP 200 and an <error> document, or answer with HTML;
// neither may reach the feed parser or become a completed empty search.
func newznabFeedRefusal(body string) error {
	switch rootElement(body) {
	case "error":
		var document capsDocument
		if err := xml.Unmarshal([]byte(body), &document); err != nil {
			return ErrProviderBody
		}
		return newznabRefusal(document.RootCode)
	case "rss":
		return nil
	}
	return ErrProviderBody
}

// rootElement names the first element of a document, skipping the XML
// declaration and comments. An empty or unrecognisable start names nothing.
func rootElement(body string) string {
	rest := strings.TrimPrefix(strings.TrimSpace(body), "\ufeff")
	for rest != "" {
		switch {
		case strings.HasPrefix(rest, "<?"):
			end := strings.Index(rest, "?>")
			if end < 0 {
				return ""
			}
			rest = strings.TrimSpace(rest[end+2:])
		case strings.HasPrefix(rest, "<!--"):
			end := strings.Index(rest, "-->")
			if end < 0 {
				return ""
			}
			rest = strings.TrimSpace(rest[end+3:])
		default:
			if !strings.HasPrefix(rest, "<") {
				return ""
			}
			rest = rest[1:]
			end := strings.IndexAny(rest, " \t\r\n/>")
			if end < 0 {
				return strings.ToLower(rest)
			}
			return strings.ToLower(rest[:end])
		}
	}
	return ""
}

// newznabSearchQuery applies one search request to the endpoint. Text is optional
// so the same builder serves the RSS pass; a zero limit keeps the provider's
// recorded page size.
func newznabSearchQuery(endpoint *url.URL, text string, limit int) *url.URL {
	query := endpoint.Query()
	query.Set("t", "search")
	query.Set("extended", "1")
	if text != "" {
		query.Set("q", text)
	}
	if limit > 0 {
		query.Set("limit", strconv.Itoa(limit))
	}
	endpoint.RawQuery = query.Encode()
	return endpoint
}
