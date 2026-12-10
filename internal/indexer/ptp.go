package indexer

// The PassThePopcorn arm: a movie-only JSON GET to torrents.php whose
// apiUser/apiKey pair travels only as a credential scoped to the configured
// origin (one sealed pair like FileList/HDBits, never in the URL, a log or a
// retained row). The configured Source owns transport, credentials,
// persistence and retry policy; this file owns only the protocol shape: the
// advanced-search parameters, the Movies/Torrents envelope, the admitted
// flag vocabulary and the typed refusals for auth, quota and body. An empty
// configured requiredFlags list differs from an unknown source flag: empty is
// a known-empty configuration, while a flag outside the admitted vocabulary
// is held unknown and never becomes a numeric bit comparison. This package
// never imports the decision owner; it normalizes admitted evidence only and
// the original decision owner evaluates configuration and facts.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// PassThePopcorn refusals wrap the owner-level failure they belong to, like
// the FileList and HDBits refusals.
var (
	// ErrPTPAuth is a wire refusal of the credential. No retry follows an
	// auth refusal.
	ErrPTPAuth = fmt.Errorf("%w: ptp refused the credential", ErrProviderAuth)
	// ErrPTPQuota is a wire 429 refusal. No numeric quota is inferred from
	// it. The admitted producer class specifies four-second spacing; no
	// spacing value is enforced here beyond the configured budget.
	ErrPTPQuota = fmt.Errorf("%w: ptp call limit exceeded", ErrTestFailed)
)

const (
	ptpKind             = "ptp"
	ptpRepresentation   = "ptp"
	ptpProtocol         = "torrent"
	ptpSource           = "ptp"
	maxPTPBodyBytes     = 1 << 20
	maxPTPRequiredFlags = 32
)

// ptpFlagVocabulary is the exact admitted flag vocabulary named in
// define-01 (references/define-01.indexer-capabilities.yaml PassThePopcorn
// claim): golden, approved, freeleech and scene. A row flag outside this
// inventory is never emitted, and a configured required flag outside it is
// held unknown instead of being compared as a default bit.
var ptpFlagVocabulary = map[string]bool{
	"approved": true, "freeleech": true, "golden": true, "scene": true,
}

// PTPFlagVocabulary returns the admitted flag tokens in sorted order, for
// the schema-driven form. It is a copy; callers cannot widen the inventory.
func PTPFlagVocabulary() []string {
	out := make([]string, 0, len(ptpFlagVocabulary))
	for token := range ptpFlagVocabulary {
		out = append(out, token)
	}
	sort.Strings(out)
	return out
}

// ValidatePTPRequiredFlags bounds one configured requiredFlags list to 32
// entries drawn only from the admitted vocabulary. Empty is a known-empty
// configuration and validates as itself, distinct from an unknown flag.
func ValidatePTPRequiredFlags(flags []string) ([]string, error) {
	if len(flags) > maxPTPRequiredFlags {
		return nil, fmt.Errorf("%w: ptp requiredFlags over bound", ErrInvalidInput)
	}
	seen := make(map[string]bool, len(flags))
	out := make([]string, 0, len(flags))
	for _, token := range flags {
		token = strings.TrimSpace(token)
		if !ptpFlagVocabulary[token] {
			return nil, fmt.Errorf("%w: ptp required flag %q unsupported", ErrInvalidInput, token)
		}
		if !seen[token] {
			seen[token] = true
			out = append(out, token)
		}
	}
	return out, nil
}

// PTPRequiredFlagState reports the any-configured-applicable-known-flag rule
// over facts the adapter already emitted: "satisfied" when the configuration
// is known-empty or any configured flag is among the emitted known flags,
// "unsatisfied" when every configured flag is known and none is emitted, and
// "unknown" when a configured flag sits outside the admitted vocabulary.
// Unknown semantics stay held for the decision owner rather than being
// treated as a failed bit comparison here.
func PTPRequiredFlagState(required, emitted []string) string {
	for _, token := range required {
		if !ptpFlagVocabulary[strings.TrimSpace(token)] {
			return "unknown"
		}
	}
	if len(required) == 0 {
		return "satisfied"
	}
	present := make(map[string]bool, len(emitted))
	for _, token := range emitted {
		token = strings.TrimSpace(token)
		if ptpFlagVocabulary[token] {
			present[token] = true
		}
	}
	for _, token := range required {
		if present[strings.TrimSpace(token)] {
			return "satisfied"
		}
	}
	return "unsatisfied"
}

// PTPFilter is one admitted PassThePopcorn search. Text is the title form;
// IMDb is the preferred movie form when present. Any other mode (series,
// special) refuses typed instead of widening or returning a fabricated
// empty answer. Production callers pass Text only (Source.Search,
// Server.SearchIndexer, the queue search arm); IMDb and Year are a validated
// direct-query surface with no production consumer, kept un-wired rather
// than fabricated, like the FileList and HDBits filters.
type PTPFilter struct {
	Text    string
	IMDb    string
	Year    int
	Series  bool
	Special bool
}

// ptpTorrent is one admitted result row inside a movie. Pointers keep a
// missing or null scalar distinct from a known zero: a missing size skips
// the row, a missing count stays unknown, and a known zero stays known.
type ptpTorrent struct {
	ID        json.RawMessage `json:"id"`
	Name      *string         `json:"name"`
	Size      *int64          `json:"size"`
	Seeders   *int64          `json:"seeders"`
	Uploaded  *string         `json:"uploaded"`
	Golden    json.RawMessage `json:"golden"`
	Approved  json.RawMessage `json:"approved"`
	Freeleech json.RawMessage `json:"freeleech"`
	Scene     json.RawMessage `json:"scene"`
}

// ptpMovie is one admitted movie wrapper carrying its torrents and the
// title-level IMDb fact.
type ptpMovie struct {
	IMDb     json.RawMessage `json:"imdb"`
	Torrents []ptpTorrent    `json:"Torrents"`
}

// ptpQuery renders the filter into the documented request parameters.
// UNVERIFIED wire keys: define-01 (references/define-01.indexer-capabilities.yaml
// PassThePopcorn claim) verifies GET torrents.php with action=advanced,
// json=noredirect, grouping=0 and searchstr, IMDb preferred over title/year,
// but no literal imdb key spelling appears in the admitted refs; the key
// below uses that verified word as-is pending an owner capture, never
// invented silently.
func ptpQuery(q PTPFilter) (url.Values, error) {
	if q.Series {
		return nil, fmt.Errorf("%w: ptp series unsupported", ErrCapabilityUnsupported)
	}
	if q.Special {
		return nil, fmt.Errorf("%w: ptp special unsupported", ErrCapabilityUnsupported)
	}
	text := strings.TrimSpace(q.Text)
	imdb := strings.TrimSpace(q.IMDb)
	if q.Year < 0 {
		return nil, fmt.Errorf("%w: ptp filter id negative", ErrInvalidInput)
	}
	if len(text) > 512 || len(imdb) > 32 {
		return nil, fmt.Errorf("%w: ptp filter over bound", ErrInvalidInput)
	}
	if text == "" && imdb == "" {
		return nil, fmt.Errorf("%w: ptp filter empty", ErrInvalidInput)
	}
	values := ptpBaseQuery()
	switch {
	case imdb != "":
		values.Set("imdb", imdb)
	case q.Year > 0:
		values.Set("searchstr", text+" "+strconv.Itoa(q.Year))
	default:
		values.Set("searchstr", text)
	}
	return values, nil
}

// ptpBaseQuery is the verified advanced-search form shared by query, recent
// feed and Test: action=advanced, json=noredirect, grouping=0.
func ptpBaseQuery() url.Values {
	values := url.Values{}
	values.Set("action", "advanced")
	values.Set("json", "noredirect")
	values.Set("grouping", "0")
	return values
}

// ptpEndpoint is the torrents.php endpoint of one configured PassThePopcorn
// source: the base URL itself, with any configured non-default path before
// torrents.php. The shared "/api" default of the feed kinds is not a
// PassThePopcorn path, and no paging parameter is ever sent.
func ptpEndpoint(base *url.URL, apiPath string, query url.Values) *url.URL {
	out := *base
	out.Path = strings.TrimRight(base.Path, "/") + ptpPathPrefix(apiPath) + "/torrents.php"
	out.RawQuery = query.Encode()
	out.Fragment = ""
	return &out
}

// ptpPathPrefix is the configured non-default path before torrents.php,
// shared by the search endpoint and the download locator so both honour
// the same prefix. The shared "/api" default is not a PTP path.
func ptpPathPrefix(apiPath string) string {
	prefix := ""
	if p := strings.TrimSpace(apiPath); p != "" && p != "/" && p != "/api" {
		prefix = normalizePath(p)
	}
	return prefix
}

// ptpBody is one provider answer: the TotalResults count and the Movies
// array.
// UNVERIFIED wire keys: define-01 verifies JSON reading Movies/Torrents,
// golden/approved/freeleech/scene flags, sizes, seeders and UTC upload
// time, but the literal row key spellings below (id/name/size/seeders/
// uploaded/imdb and the flag words as keys) do not appear in the admitted
// refs; they are kept as-is pending an owner capture. The envelope words
// TotalResults and Movies and the nested Torrents word are verified.
type ptpBody struct {
	TotalResults *int64     `json:"TotalResults"`
	Movies       []ptpMovie `json:"Movies"`
}

// parsePTPBody admits one provider answer. A missing TotalResults, a
// negative count, or a positive count without a Movies array is a typed
// body refusal, never an empty success; a known-zero TotalResults is a
// complete empty answer. An empty body, HTML, an array body and truncated
// JSON are typed refusals before any row is read.
func parsePTPBody(body string) ([]ptpMovie, error) {
	if len(body) > maxPTPBodyBytes {
		return nil, ErrProviderBody
	}
	trimmed := strings.TrimSpace(body)
	if trimmed == "" || strings.HasPrefix(trimmed, "<") || !strings.HasPrefix(trimmed, "{") {
		return nil, ErrProviderBody
	}
	var env ptpBody
	if err := json.Unmarshal([]byte(trimmed), &env); err != nil {
		return nil, ErrProviderBody
	}
	if env.TotalResults == nil || *env.TotalResults < 0 {
		return nil, ErrProviderBody
	}
	if *env.TotalResults == 0 {
		if len(env.Movies) > 0 {
			return nil, ErrProviderBody
		}
		return nil, nil
	}
	if len(env.Movies) == 0 {
		return nil, ErrProviderBody
	}
	return env.Movies, nil
}

// ptpFlag reads one wire flag through the shared numeric-or-bool reader and
// keeps only the admitted vocabulary: a known-on flag inside the inventory
// is emitted under its token, anything else stays unemitted.
func ptpFlag(raw json.RawMessage, token string, item *feedItem) {
	if on, known := filelistFlag(raw); known && on && ptpFlagVocabulary[token] {
		item.Flags = append(item.Flags, token)
	}
}

// admitPTPItems turns one admitted page into feed items in wire order. A
// torrent without an id or a name, or with a missing, null or negative size,
// is skipped with its reason. The download link carries the torrent id only
// on the verified action=download form: the credential pair never enters a
// URL or a retained row. Peers stay unknown: the admitted parser names
// seeders, not a leechers count to sum.
func admitPTPItems(movies []ptpMovie, baseURL, apiPath, channel string) ([]feedItem, []string) {
	var items []feedItem
	var skipped []string
	for _, movie := range movies {
		imdb := filelistIMDb(movie.IMDb)
		for _, row := range movie.Torrents {
			id := hdbitRowID(row.ID)
			if row.Name == nil {
				skipped = append(skipped, "item_incomplete")
				continue
			}
			title := strings.TrimSpace(*row.Name)
			switch {
			case title == "" || id <= 0:
				skipped = append(skipped, "item_incomplete")
				continue
			case len(title) > maxItemTitleBytes:
				skipped = append(skipped, "item_title_too_long")
				continue
			case row.Size == nil || *row.Size < 0:
				skipped = append(skipped, "item_malformed")
				continue
			}
			item := feedItem{
				Title:    title,
				Link:     strings.TrimRight(baseURL, "/") + ptpPathPrefix(apiPath) + "/torrents.php?action=download&id=" + strconv.FormatInt(id, 10),
				GUID:     ptpSource + ":" + strconv.FormatInt(id, 10),
				Size:     *row.Size,
				Protocol: "torrent",
				Channel:  channel,
			}
			if at := filelistPublished(deref(row.Uploaded)); at > 0 {
				item.PubDate = time.Unix(at, 0).UTC().Format(time.RFC1123Z)
			}
			if row.Seeders != nil && *row.Seeders >= 0 {
				item.Seeders, item.SeedersKnown = *row.Seeders, true
			}
			if imdb != "" {
				item.IMDBID = imdb
			}
			ptpFlag(row.Golden, "golden", &item)
			ptpFlag(row.Approved, "approved", &item)
			ptpFlag(row.Freeleech, "freeleech", &item)
			ptpFlag(row.Scene, "scene", &item)
			items = append(items, item)
		}
	}
	return items, skipped
}

// ptpCapabilities is the admitted PassThePopcorn knowledge a successful
// Test records. There is no caps exchange, so nothing here is read from a
// provider caps document and no paging is inherited. The production surface
// is the movie search; the series and special modes stay explicitly
// unsupported.
func ptpCapabilities() Capabilities {
	return Capabilities{
		Protocol: ptpProtocol, Representation: ptpRepresentation,
		SearchModes: []Mode{
			{Mode: "movie", State: "supported", Params: []string{"action", "json", "grouping", "searchstr"}},
			{Mode: "series", State: "unsupported"},
			{Mode: "special", State: "unsupported"},
		},
	}
}

// ptpLoad reads one configured source row.
func (s *Source) ptpLoad(ctx context.Context, id SourceID) (storedb.IndexerConfig, error) {
	var row storedb.IndexerConfig
	if err := s.db.Read(ctx, func(tx *sql.Tx) error {
		loaded, err := storedb.New(tx).GetIndexer(ctx, int64(id))
		row = loaded
		return err
	}); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return storedb.IndexerConfig{}, ErrSourceNotFound
		}
		return storedb.IndexerConfig{}, err
	}
	return row, nil
}

// ptpUsable applies the same enabled-and-tested gate the feed reads apply.
func (s *Source) ptpUsable(ctx context.Context, row storedb.IndexerConfig) error {
	if row.Kind != ptpKind {
		return ErrCapabilityUnsupported
	}
	if row.Enabled == 0 {
		return ErrSourceDisabled
	}
	var status storedb.IndexerStatus
	if err := s.db.Read(ctx, func(tx *sql.Tx) error {
		loaded, err := storedb.New(tx).GetIndexerStatus(ctx, row.ID)
		status = loaded
		return err
	}); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrSourceDisabled
		}
		return err
	}
	if !usable(row, status) {
		if status.State == "failed" {
			return ErrSourceUnhealthy
		}
		return ErrSourceDisabled
	}
	return nil
}

// ptpCredential reads the sealed pair through the shared pair reader and
// names a corrupt stored secret as the PassThePopcorn auth refusal, never
// the FileList one the shared reader returns.
// UNVERIFIED placement: define-01 verifies ApiUser/ApiKey headers
// authenticate both query and download, but the outbound credential carries
// one header value, so the pair travels only as a Basic Authorization value
// to the exact approved origin (the HDBits security ruling analog) and
// never in the URL, a log or a retained row. The two-header placement is
// deferred to an owner capture; Basic stands until then.
func (s *Source) ptpCredential(ctx context.Context, row storedb.IndexerConfig) (*outbound.Credential, error) {
	credential, err := s.filelistCredential(ctx, row)
	if errors.Is(err, ErrFileListAuth) {
		return nil, ErrPTPAuth
	}
	return credential, err
}

// ptpExchangeError classifies one outbound failure of a PassThePopcorn
// send. A 401 or a 429 from the wire names auth or quota; anything else
// stays the plain test failure the feed arm reports.
func ptpExchangeError(err error) error {
	var refusal *outbound.Error
	if errors.As(err, &refusal) {
		switch refusal.Params["status"] {
		case "401":
			return ErrPTPAuth
		case "429":
			return ErrPTPQuota
		}
		if refusal.Reason == outbound.ReasonBudgetExhausted && refusal.Params["retry_after"] != "" {
			return ErrPTPQuota
		}
	}
	return fmt.Errorf("%w: %v", ErrTestFailed, err)
}

// PTPTest runs one minimal finite exchange and records exactly the admitted
// PassThePopcorn knowledge. It is the PassThePopcorn arm of Test: the feed
// kinds keep their caps exchange, and no caps document is fabricated.
func (s *Source) PTPTest(ctx context.Context, id SourceID) (Capabilities, Status, error) {
	row, err := s.ptpLoad(ctx, id)
	if err != nil {
		return Capabilities{}, Status{}, err
	}
	if row.Kind != ptpKind {
		return Capabilities{}, Status{}, ErrCapabilityUnsupported
	}
	caps, err := s.ptpTest(ctx, row)
	if err != nil {
		status, _ := s.recordTest(ctx, row, nil, err)
		return Capabilities{}, status, err
	}
	status, err := s.recordTest(ctx, row, &caps, nil)
	if err != nil {
		return Capabilities{}, status, err
	}
	return caps, status, nil
}

func (s *Source) ptpTest(ctx context.Context, row storedb.IndexerConfig) (Capabilities, error) {
	credential, err := s.ptpCredential(ctx, row)
	if err != nil {
		if errors.Is(err, ErrPTPAuth) {
			return Capabilities{}, err
		}
		return Capabilities{}, fmt.Errorf("%w: %v", ErrTestFailed, err)
	}
	origin, _, base, err := originOf(row)
	if err != nil {
		return Capabilities{}, fmt.Errorf("%w: %v", ErrTestFailed, err)
	}
	secretID, secretVersion := s.secretVersion(ctx, row.Key)
	op := outbound.Op{
		Name: "indexer.ptp.test", Target: &outbound.Target{ID: row.Key, Origin: origin, Private: privateHost(origin.Host), Credential: credential},
		Method: "GET", URL: ptpEndpoint(base, row.ApiPath, ptpBaseQuery()), Safe: true,
		Representation: ptpRepresentation, ConfigRevision: row.ConfigRevision,
		Budget:     outbound.Budget{Indexer: row.Key, Policy: policyOf(row)},
		BeforeSend: func(ctx context.Context) error { return s.recheckTest(ctx, row, secretID, secretVersion) },
	}
	response, err := s.client.Do(ctx, op, nil)
	if err != nil {
		return Capabilities{}, ptpExchangeError(err)
	}
	if _, err := parsePTPBody(response.Body); err != nil {
		return Capabilities{}, err
	}
	return ptpCapabilities(), nil
}

// PTPQuery runs one finite PassThePopcorn search under the same durable
// ledger as the feed reads. One response is the whole query: there is no
// paging to follow and no second page to fetch.
func (s *Source) PTPQuery(ctx context.Context, id SourceID, q PTPFilter) (RSSResult, error) {
	row, err := s.ptpLoad(ctx, id)
	if err != nil {
		return RSSResult{}, err
	}
	if err := s.ptpUsable(ctx, row); err != nil {
		return RSSResult{}, err
	}
	query, err := ptpQuery(q)
	if err != nil {
		return RSSResult{}, err
	}
	return s.ptpRun(ctx, row, query, "interactive", ptpQueryLabel(q), nil, true)
}

// PTPRSS runs one bounded recent pass: the same JSON endpoint without a
// search term.
func (s *Source) PTPRSS(ctx context.Context, id SourceID, storedMinutes int, park func(context.Context, func(context.Context) error) error) (RSSResult, error) {
	if _, enabled := RSSMinutes(storedMinutes); !enabled {
		return RSSResult{}, ErrSourceDisabled
	}
	row, err := s.ptpLoad(ctx, id)
	if err != nil {
		return RSSResult{}, err
	}
	if err := s.ptpUsable(ctx, row); err != nil {
		return RSSResult{}, err
	}
	return s.ptpRun(ctx, row, ptpBaseQuery(), "rss", "rss", park, false)
}

func ptpQueryLabel(q PTPFilter) string {
	switch {
	case strings.TrimSpace(q.Text) != "":
		return q.Text
	case strings.TrimSpace(q.IMDb) != "":
		return "ptp:imdb"
	default:
		return "ptp:filter"
	}
}

func (s *Source) ptpRun(ctx context.Context, row storedb.IndexerConfig, query url.Values, mode, label string, park func(context.Context, func(context.Context) error) error, interactive bool) (RSSResult, error) {
	credential, err := s.ptpCredential(ctx, row)
	if err != nil {
		return RSSResult{}, err
	}
	origin, _, base, err := originOf(row)
	if err != nil {
		return RSSResult{}, err
	}
	endpoint := ptpEndpoint(base, row.ApiPath, query)
	searchID, queryID, err := s.openSearch(ctx, row, mode, label)
	if err != nil {
		return RSSResult{}, err
	}
	secretID, secretVersion := s.secretVersion(ctx, row.Key)
	ledger := &ledger{source: s, searchID: searchID, queryID: queryID, sourceID: SourceID(row.ID),
		key: row.Key, configRevision: row.ConfigRevision, secretID: secretID, secretVersion: secretVersion}
	opName := "indexer.ptp.query"
	if mode == "rss" {
		opName = "indexer.ptp.rss"
	}
	op := outbound.Op{
		Name: opName, Target: &outbound.Target{ID: row.Key, Origin: origin, Private: privateHost(origin.Host), Credential: credential},
		Method: "GET", URL: endpoint, Safe: true,
		Representation: ptpRepresentation, ConfigRevision: row.ConfigRevision,
		Budget:     outbound.Budget{Indexer: row.Key, Policy: policyOf(row)},
		BeforeSend: ledger.beforeSend,
	}
	response, err := s.client.Do(ctx, op, park)
	if finishErr := ledger.finish(ctx, response, err); finishErr != nil && err == nil {
		err = finishErr
	}
	if err != nil {
		refusal := ptpExchangeError(err)
		if errors.Is(refusal, ErrPTPAuth) || errors.Is(refusal, ErrPTPQuota) {
			s.RecordFailure(ctx, SourceID(row.ID), reasonWord(refusal))
		}
		_ = s.closeRSSSearch(ctx, searchID, queryID, "unavailable", reasonWord(refusal), 0)
		return RSSResult{SearchID: searchID, State: "unavailable"}, refusal
	}
	movies, err := parsePTPBody(response.Body)
	if err != nil {
		s.RecordFailure(ctx, SourceID(row.ID), reasonWord(err))
		_ = s.closeRSSSearch(ctx, searchID, queryID, "unavailable", reasonWord(err), 0)
		return RSSResult{SearchID: searchID, State: "unavailable"}, err
	}
	items, skipped := admitPTPItems(movies, row.BaseUrl, row.ApiPath, row.Name)
	releases, err := s.persistReleases(ctx, row, searchID, queryID, items, interactive)
	if err != nil {
		s.RecordFailure(ctx, SourceID(row.ID), "release_persist_failed")
		_ = s.closeRSSSearch(ctx, searchID, queryID, "unavailable", "release_persist_failed", 0)
		return RSSResult{SearchID: searchID, State: "unavailable"}, err
	}
	if err := s.closeRSSSearch(ctx, searchID, queryID, "complete", skipReason(skipped), len(releases)); err != nil {
		return RSSResult{SearchID: searchID, State: "complete", Releases: releases}, err
	}
	return RSSResult{SearchID: searchID, State: "complete", Releases: releases}, nil
}
