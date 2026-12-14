package library

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ViktorsBaikers/Boxset/internal/searchtext"
)

// Actual four-kind global search over the delivered producers: canonical
// titles through the normalized term index (short queries keep their
// exact/prefix semantics), people through the configured metadata
// provider, and settings/actions through the fixed delivered registries
// below. The caller rechecks current permission inside its transaction
// before this runs; settings and the administrative actions additionally
// require library:manage, decided by the caller and folded into the
// cursor fingerprint. A people outage answers unavailable for that kind
// only and retains its frontier in the continuation; it never reads as
// an empty people list.

const (
	everydaySearchDefaultLimit = 20
	everydaySearchMaxLimit     = 50
	everydaySearchMaxOffset    = 10000
	everydaySearchPersonPage   = 20
)

// EverydaySearchQuery is the one bounded global-search read. Q is raw
// input, normalized before any producer runs. Cursor is the opaque
// combined continuation of a previous page of the same normalized query.
type EverydaySearchQuery struct {
	Q        string `json:"q"`
	Language string `json:"language,omitempty"`
	Limit    int    `json:"limit,omitempty"`
	Cursor   string `json:"cursor,omitempty"`
}

// EverydayPersonRef is one person hit in library terms; the server adapts
// the metadata provider page onto it.
type EverydayPersonRef struct {
	ID       int64
	Name     string
	KnownFor []string
}

// EverydayPersonPage is one provider page: the people of that page, the
// provider's total (nil when the provider states none) and whether a
// further provider page follows.
type EverydayPersonPage struct {
	People []EverydayPersonRef
	Total  *int64
	More   bool
}

// EverydaySearchPeopleRequest validates and normalizes one search query
// after the caller's authority recheck and names the provider page the
// combined cursor needs. The caller fetches that page outside any
// transaction and hands it to EverydaySearch; peopleUnavailable marks a
// refused or absent provider, never an empty roster.
func EverydaySearchPeopleRequest(in EverydaySearchQuery, canManage bool) (term, language string, page int, err error) {
	term, language, _, cur, _, err := prepareEverydaySearch(in, canManage)
	if err != nil {
		return "", "", 0, err
	}
	return term, language, cur.Person/everydaySearchPersonPage + 1, nil
}

func prepareEverydaySearch(in EverydaySearchQuery, canManage bool) (string, string, int, everydaySearchCursor, string, error) {
	term, err := searchtext.NormalizeQuery(in.Q)
	if err != nil {
		return "", "", 0, everydaySearchCursor{}, "", invalid("q", "must be 1-128 bytes of searchable text")
	}
	language, err := resolveLanguage(in.Language)
	if err != nil {
		return "", "", 0, everydaySearchCursor{}, "", err
	}
	limit := in.Limit
	if limit == 0 {
		limit = everydaySearchDefaultLimit
	}
	if limit < 1 || limit > everydaySearchMaxLimit {
		return "", "", 0, everydaySearchCursor{}, "", invalid("limit", fmt.Sprintf("must be 0-%d", everydaySearchMaxLimit))
	}
	fp := everydaySearchFingerprint(term, language, canManage)
	cur, err := decodeEverydaySearchCursor(in.Cursor, fp)
	if err != nil {
		return "", "", 0, everydaySearchCursor{}, "", err
	}
	return term, language, limit, cur, fp, nil
}

// EverydaySearchResult is one hit of exactly one kind. ID is kind-scoped
// so an equal numeric title and person id never collide.
type EverydaySearchResult struct {
	Kind     string `json:"kind"`
	ID       string `json:"id"`
	Label    string `json:"label"`
	Detail   string `json:"detail,omitempty"`
	Href     string `json:"href,omitempty"`
	TitleID  *int64 `json:"titleId,omitempty"`
	PersonID *int64 `json:"personId,omitempty"`
}

// EverydaySearchKindState is one kind's account on this page.
type EverydaySearchKindState struct {
	Kind     string `json:"kind"`
	State    string `json:"state"` // ready | unavailable
	Total    *int64 `json:"total,omitempty"`
	Revision *int64 `json:"revision,omitempty"`
}

// EverydaySearchPage is one combined page. Total and
// CollectionRevision are nil when no producer can state them; they are
// never fabricated from the items on the page.
type EverydaySearchPage struct {
	Query              string                    `json:"query"`
	Items              []EverydaySearchResult    `json:"items"`
	Kinds              []EverydaySearchKindState `json:"kinds"`
	Total              *int64                    `json:"total,omitempty"`
	CollectionRevision *int64                    `json:"collectionRevision,omitempty"`
	NextCursor         *string                   `json:"nextCursor,omitempty"`
}

type everydaySearchRegistryEntry struct {
	slug   string
	label  string
	detail string
	href   string
	manage bool // settings and administrative actions need library:manage
}

// everydaySearchSettings is the delivered settings surface (the routes
// under web/src/routes/settings), in navigation order.
var everydaySearchSettings = []everydaySearchRegistryEntry{
	{"profiles", "Profiles", "Quality and cutoff profiles", "/settings", true},
	{"metadata", "Metadata", "Provider key and access", "/settings", true},
	{"acquisition", "Acquisition", "Release handling", "/settings/acquisition", true},
	{"files", "Files and folders", "Library catalogue and paths", "/settings/files", true},
	{"clients", "Download clients", "Client connections", "/settings", true},
	{"indexers", "Indexers", "Indexer connections", "/settings", true},
	{"naming", "Naming", "File and folder naming", "/settings", true},
	{"identity", "Identity providers", "Sign-in providers", "/settings/identity", true},
	{"accounts", "Accounts", "Household accounts", "/settings/accounts", true},
	{"keys", "API keys", "Credentials", "/settings/keys", true},
	{"connections", "Connections", "Outbound notifications", "/settings/connections", true},
	{"requests-policy", "Request policy", "Who may ask for titles", "/settings/requests", true},
	{"interop", "Import and sync", "Bring libraries together", "/settings/interop", true},
	{"system", "System", "Installation state", "/settings/system", true},
}

// everydaySearchActions is the delivered command surface a search may
// offer: ordinary navigation for every reader, administrative pages
// only for managers.
var everydaySearchActions = []everydaySearchRegistryEntry{
	{"library", "Open library", "Browse your titles", "/library", false},
	{"calendar", "Open calendar", "Upcoming releases", "/calendar", false},
	{"wanted", "Open wanted", "Missing and cutoff work", "/wanted", false},
	{"requests", "Open requests", "Household requests", "/requests", false},
	{"search", "Search again", "Titles, people, settings and actions", "/search", false},
	{"activity", "Open activity", "Queue and history", "/activity", true},
	{"health", "Open health", "Checks and attention", "/health", true},
}

type everydaySearchCursor struct {
	V         int    `json:"v"`
	Query     string `json:"query"`
	Title     int    `json:"title"`
	Person    int    `json:"person"`
	Setting   int    `json:"setting"`
	Action    int    `json:"action"`
	PeopleOff bool   `json:"peopleOff,omitempty"`
}

const everydaySearchCursorVersion = 1

func everydaySearchFingerprint(term, language string, canManage bool) string {
	b, _ := json.Marshal([]any{term, language, canManage, searchtext.Recipe})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func decodeEverydaySearchCursor(token, fingerprint string) (everydaySearchCursor, error) {
	if token == "" {
		return everydaySearchCursor{Query: fingerprint}, nil
	}
	if len(token) > 512 {
		return everydaySearchCursor{}, errCursorInvalid
	}
	b, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(b) == 0 || b[0] != '{' {
		return everydaySearchCursor{}, errCursorInvalid
	}
	var out everydaySearchCursor
	if err := json.Unmarshal(b, &out); err != nil {
		return everydaySearchCursor{}, errCursorInvalid
	}
	if out.V != everydaySearchCursorVersion || out.Query != fingerprint ||
		out.Title < 0 || out.Person < 0 || out.Setting < 0 || out.Action < 0 ||
		out.Title > everydaySearchMaxOffset || out.Person > everydaySearchMaxOffset ||
		out.Setting > everydaySearchMaxOffset || out.Action > everydaySearchMaxOffset {
		return everydaySearchCursor{}, errCursorInvalid
	}
	return out, nil
}

func encodeEverydaySearchCursor(c everydaySearchCursor) string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

// everydaySearchMatch applies the title term semantics to one registry
// label or detail: a short term prefixes the label or one of its words,
// a longer term is a substring of the normalized label or detail.
func everydaySearchMatch(entry everydaySearchRegistryEntry, term string) bool {
	fields := []string{entry.label, entry.detail}
	for _, f := range fields {
		n, err := searchtext.Normalize(f)
		if err != nil {
			continue
		}
		if searchtext.Short(term) {
			if strings.HasPrefix(n, term) {
				return true
			}
			for _, w := range strings.FieldsFunc(n, func(r rune) bool {
				return r == ' ' || r == '-' || r == '/'
			}) {
				if strings.HasPrefix(w, term) {
					return true
				}
			}
			continue
		}
		if strings.Contains(n, term) {
			return true
		}
	}
	return false
}

func everydaySearchRegistry(kind string, term string, canManage bool) []EverydaySearchResult {
	entries := everydaySearchSettings
	if kind == "action" {
		entries = everydaySearchActions
	}
	out := []EverydaySearchResult{}
	for _, e := range entries {
		if e.manage && !canManage {
			continue
		}
		if !everydaySearchMatch(e, term) {
			continue
		}
		out = append(out, EverydaySearchResult{
			Kind: kind, ID: kind + ":" + e.slug, Label: e.label, Detail: e.detail, Href: e.href,
		})
	}
	return out
}

func everydaySearchTitleCount(ctx context.Context, tx *sql.Tx, term string) (int64, error) {
	var total int64
	var err error
	if searchtext.Short(term) {
		err = tx.QueryRowContext(ctx, `SELECT count(*) FROM title_search_short WHERE prefix = ?1`, term).Scan(&total)
	} else {
		err = tx.QueryRowContext(ctx, `SELECT count(*) FROM title_search_fts WHERE title_search_fts MATCH ?1`, ftsPhrase(term)).Scan(&total)
	}
	return total, err
}

func everydaySearchTitlePage(ctx context.Context, tx *sql.Tx, term string, offset, want int) ([]EverydaySearchResult, bool, error) {
	if want <= 0 {
		// Still answer whether titles remain past the offset.
		ids, err := searchIDs(ctx, tx, term, offset+1)
		return nil, err == nil && len(ids) > offset, err
	}
	ids, err := searchIDs(ctx, tx, term, offset+want+1)
	if err != nil {
		return nil, false, err
	}
	more := len(ids) > offset+want
	if len(ids) > offset+want {
		ids = ids[:offset+want]
	}
	if len(ids) > offset {
		ids = ids[offset:]
	} else {
		ids = nil
	}
	if len(ids) == 0 {
		return []EverydaySearchResult{}, more, nil
	}
	ph := make([]string, len(ids))
	args := make([]any, len(ids))
	byID := make(map[int64]EverydaySearchResult, len(ids))
	for i, id := range ids {
		ph[i] = "?"
		args[i] = int64(id)
	}
	rows, err := tx.QueryContext(ctx,
		`SELECT id, kind, name FROM title WHERE id IN (`+strings.Join(ph, ",")+`)`, args...)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		var kind string
		var name sql.NullString
		if err := rows.Scan(&id, &kind, &name); err != nil {
			return nil, false, err
		}
		label := ""
		if name.Valid {
			label = name.String
		}
		href := "/movies/" + fmt.Sprint(id)
		if kind == kindSeries {
			href = "/series/" + fmt.Sprint(id)
		}
		idCopy := id
		byID[id] = EverydaySearchResult{
			Kind: "title", ID: fmt.Sprintf("title:%d", id), Label: label,
			Detail: kind, Href: href, TitleID: &idCopy,
		}
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	out := make([]EverydaySearchResult, 0, len(ids))
	for _, id := range ids {
		if r, ok := byID[int64(id)]; ok {
			out = append(out, r)
		}
	}
	return out, more, nil
}

// EverydaySearch runs one combined page inside the caller's transaction.
// The caller must have rechecked the reader's current authority in that
// same transaction before calling, and must have fetched the people page
// (see EverydaySearchPeopleRequest) outside the transaction after an
// earlier recheck; peopleUnavailable marks that fetch as refused or
// absent, keeping the people frontier for an explicit retry.
func EverydaySearch(ctx context.Context, tx *sql.Tx, in EverydaySearchQuery, people EverydayPersonPage, peopleUnavailable bool, canManage bool) (EverydaySearchPage, error) {
	term, _, limit, cur, fp, err := prepareEverydaySearch(in, canManage)
	if err != nil {
		return EverydaySearchPage{}, err
	}

	var revision int64
	if err := tx.QueryRowContext(ctx, `SELECT revision FROM collection_revision WHERE name = 'media-list'`).Scan(&revision); err != nil {
		return EverydaySearchPage{}, err
	}
	titleTotal, err := everydaySearchTitleCount(ctx, tx, term)
	if err != nil {
		return EverydaySearchPage{}, err
	}

	personItems := []EverydaySearchResult{}
	var personTotal *int64
	personMore := peopleUnavailable
	personState := "ready"
	if peopleUnavailable {
		personState = "unavailable"
	} else {
		personTotal = people.Total
		personMore = people.More
		within := cur.Person % everydaySearchPersonPage
		start := min(within, len(people.People))
		for _, p := range people.People[start:] {
			pid := p.ID
			personItems = append(personItems, EverydaySearchResult{
				Kind: "person", ID: fmt.Sprintf("person:%d", p.ID), Label: p.Name,
				Detail: strings.Join(p.KnownFor, ", "), PersonID: &pid,
			})
		}
	}

	settings := everydaySearchRegistry("setting", term, canManage)
	actions := everydaySearchRegistry("action", term, canManage)

	items := []EverydaySearchResult{}
	next := cur
	remaining := limit

	titleItems, titleMore, err := everydaySearchTitlePage(ctx, tx, term, cur.Title, remaining)
	if err != nil {
		return EverydaySearchPage{}, err
	}
	items = append(items, titleItems...)
	next.Title += len(titleItems)
	remaining -= len(titleItems)

	personTaken := min(remaining, len(personItems))
	items = append(items, personItems[:personTaken]...)
	next.Person += personTaken
	remaining -= personTaken
	if personTaken < len(personItems) {
		personMore = true
	}

	settingAvail := settings[min(cur.Setting, len(settings)):]
	settingTaken := min(remaining, len(settingAvail))
	items = append(items, settingAvail[:settingTaken]...)
	next.Setting += settingTaken
	remaining -= settingTaken

	actionAvail := actions[min(cur.Action, len(actions)):]
	actionTaken := min(remaining, len(actionAvail))
	items = append(items, actionAvail[:actionTaken]...)
	next.Action += actionTaken

	settingMore := next.Setting < len(settings)
	actionMore := next.Action < len(actions)

	page := EverydaySearchPage{
		Query:              term,
		Items:              items,
		CollectionRevision: &revision,
		Kinds: []EverydaySearchKindState{
			{Kind: "title", State: "ready", Total: &titleTotal, Revision: &revision},
			{Kind: "person", State: personState, Total: personTotal},
			{Kind: "setting", State: "ready", Total: new(int64(len(settings)))},
			{Kind: "action", State: "ready", Total: new(int64(len(actions)))},
		},
	}
	if personState == "ready" && personTotal != nil {
		total := titleTotal + *personTotal + int64(len(settings)) + int64(len(actions))
		page.Total = &total
	}
	if titleMore || personMore || settingMore || actionMore {
		nc := everydaySearchCursor{V: everydaySearchCursorVersion, Query: fp,
			Title: next.Title, Person: next.Person, Setting: next.Setting, Action: next.Action}
		if personState != "ready" {
			nc.PeopleOff = true
		}
		encoded := encodeEverydaySearchCursor(nc)
		page.NextCursor = &encoded
	}
	return page, nil
}
