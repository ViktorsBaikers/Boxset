package indexer

// The HDBits arm: a JSON POST to /api/torrents whose username/passkey pair
// travels only as a Basic Authorization credential scoped to the configured
// origin (one sealed pair like FileList, never in the URL, a log or a
// retained row). The configured Source owns transport, credentials,
// persistence and retry policy; this file owns only the protocol shape:
// the body-status envelope, the admitted category taxonomy, the bounded
// codec/medium lists and the typed refusals for auth, quota, body and the
// modes the provider does not serve. A successful HTTP answer whose body
// status is not 0 is a business refusal, never an empty success. The
// generators send one finite request with limit 100 and never advance a
// page field, so one query is one response.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// HDBits refusals wrap the owner-level failure they belong to, like the
// FileList refusals.
var (
	// ErrHDBitsAuth is a refusal of the credential: body status 5
	// ("Invalid authentication credentials") or a wire 401. No retry
	// follows an auth refusal.
	ErrHDBitsAuth = fmt.Errorf("%w: hdbit refused the credential", ErrProviderAuth)
	// ErrHDBitsQuota is a wire 429 refusal. No numeric quota is inferred
	// from it.
	ErrHDBitsQuota = fmt.Errorf("%w: hdbit call limit exceeded", ErrTestFailed)
)

const (
	hdbitKind           = "hdbit"
	hdbitRepresentation = "hdbit"
	hdbitProtocol       = "torrent"
	hdbitSource         = "hdbit"
	hdbitLimit          = 100
	maxHDBitsBodyBytes  = 1 << 20
	maxHDBitsOptions    = 64
)

// hdbitCategories is the admitted source taxonomy named in define-01:
// Movie 1, TV 2 (the TV default) and Documentary 3 (the other TV
// default). A category outside this inventory refuses typed instead of
// being widened into a generic category.
var hdbitCategories = map[int]bool{1: true, 2: true, 3: true}

// HDBitsFilter is one admitted HDBits search. Text is the daily/title
// form; TVDBID with Season/Episode is the normal series form; IMDb is
// the movie form (a bare numeric id on the wire). Anime season queries
// are served; an anime episode and a special refuse typed instead of
// widening or returning a fabricated empty answer. Any other field
// stays absent. Production callers pass Text only (Source.Search,
// Server.SearchIndexer, the queue search arm); the other fields are a
// validated direct-query surface with no production consumer, kept
// un-wired rather than fabricated, like the FileList filter.
type HDBitsFilter struct {
	Text       string
	TVDBID     int64
	IMDb       string
	Season     int
	Episode    int
	Anime      bool
	Special    bool
	Categories []int
	Codecs     []int
	Mediums    []int
}

// hdbitTorrent is one admitted result row. Pointers keep a missing or
// null scalar distinct from a known zero: a missing size skips the row,
// a missing count stays unknown, and a known zero stays known.
type hdbitTorrent struct {
	ID        json.RawMessage `json:"id"`
	Name      *string         `json:"name"`
	Size      *int64          `json:"size"`
	Seeders   *int64          `json:"seeders"`
	Peers     *int64          `json:"leechers"`
	IMDb      json.RawMessage `json:"imdb"`
	TVDB      json.RawMessage `json:"tvdb"`
	Freeleech json.RawMessage `json:"freeleech"`
	Uploaded  *string         `json:"uploaded"`
}

// hdbitRequest is the finite request body.
// UNVERIFIED wire keys: define-01 (references/define-01.indexer-capabilities.yaml
// HDBits claim) verifies the POST JSON /api/torrents shape with
// username/passkey, category/codec/medium arrays and limit=100, TVDB plus
// season/episode for series and a numeric IMDb for movies, but no literal
// body key spellings appear in the admitted refs; the keys below use those
// verified words as-is pending an owner capture, never invented silently.
type hdbitRequest struct {
	Limit    int    `json:"limit"`
	Text     string `json:"text,omitempty"`
	TVDB     int64  `json:"tvdb,omitempty"`
	IMDb     int64  `json:"imdb,omitempty"`
	Season   int    `json:"season,omitempty"`
	Episode  int    `json:"episode,omitempty"`
	Category []int  `json:"category,omitempty"`
	Codec    []int  `json:"codec,omitempty"`
	Medium   []int  `json:"medium,omitempty"`
}

func hdbitIMDbNumber(written string) (int64, error) {
	text := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(written), "tt"))
	n, err := strconv.ParseInt(text, 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%w: hdbit imdb %q invalid", ErrInvalidInput, written)
	}
	return n, nil
}

func hdbitIDs(name string, ids []int) ([]int, error) {
	if len(ids) > maxHDBitsOptions {
		return nil, fmt.Errorf("%w: hdbit %s list over bound", ErrInvalidInput, name)
	}
	seen := make(map[int]bool, len(ids))
	out := make([]int, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			return nil, fmt.Errorf("%w: hdbit %s id must be positive", ErrInvalidInput, name)
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out, nil
}

// hdbitQuery renders the filter into the finite request body. An
// unsupported anime-episode or special mode refuses typed before any
// send; an unknown category refuses typed; codec and medium lists are
// bounded at 64 entries each.
func hdbitQuery(q HDBitsFilter) (hdbitRequest, error) {
	if q.Special {
		return hdbitRequest{}, fmt.Errorf("%w: hdbit special unsupported", ErrCapabilityUnsupported)
	}
	if q.Anime && q.Episode > 0 {
		return hdbitRequest{}, fmt.Errorf("%w: hdbit anime episode unsupported", ErrCapabilityUnsupported)
	}
	if q.TVDBID < 0 || q.Season < 0 || q.Episode < 0 {
		return hdbitRequest{}, fmt.Errorf("%w: hdbit filter id negative", ErrInvalidInput)
	}
	text := strings.TrimSpace(q.Text)
	if len(text) > 512 || len(q.IMDb) > 32 {
		return hdbitRequest{}, fmt.Errorf("%w: hdbit filter over bound", ErrInvalidInput)
	}
	if text == "" && q.TVDBID == 0 && strings.TrimSpace(q.IMDb) == "" &&
		q.Season == 0 && q.Episode == 0 && !q.Anime &&
		len(q.Categories) == 0 && len(q.Codecs) == 0 && len(q.Mediums) == 0 {
		return hdbitRequest{}, fmt.Errorf("%w: hdbit filter empty", ErrInvalidInput)
	}
	if q.Anime && q.Season == 0 {
		return hdbitRequest{}, fmt.Errorf("%w: hdbit anime season needs a season", ErrInvalidInput)
	}
	if q.Episode > 0 && q.Season == 0 {
		return hdbitRequest{}, fmt.Errorf("%w: hdbit episode needs a season", ErrInvalidInput)
	}
	req := hdbitRequest{Limit: hdbitLimit, Text: text, TVDB: q.TVDBID, Season: q.Season, Episode: q.Episode}
	if strings.TrimSpace(q.IMDb) != "" {
		n, err := hdbitIMDbNumber(q.IMDb)
		if err != nil {
			return hdbitRequest{}, err
		}
		req.IMDb = n
	}
	for _, id := range q.Categories {
		if !hdbitCategories[id] {
			return hdbitRequest{}, fmt.Errorf("%w: hdbit category %d unsupported", ErrCapabilityUnsupported, id)
		}
	}
	categories, err := hdbitIDs("category", q.Categories)
	if err != nil {
		return hdbitRequest{}, err
	}
	req.Category = categories
	if req.Codec, err = hdbitIDs("codec", q.Codecs); err != nil {
		return hdbitRequest{}, err
	}
	if req.Medium, err = hdbitIDs("medium", q.Mediums); err != nil {
		return hdbitRequest{}, err
	}
	return req, nil
}

// hdbitEndpoint is the /api/torrents endpoint of one configured HDBits
// source: the base URL itself, with any configured non-default path
// before api/torrents. No paging parameter is ever sent.
func hdbitEndpoint(base *url.URL, apiPath string) *url.URL {
	out := *base
	prefix := ""
	if p := strings.TrimSpace(apiPath); p != "" && p != "/" && p != "/api" {
		prefix = normalizePath(p)
	}
	out.Path = strings.TrimRight(base.Path, "/") + prefix + "/api/torrents"
	out.RawQuery = ""
	out.Fragment = ""
	return &out
}

// hdbitBody is one provider answer: a body status, an optional
// message and the data array.
// UNVERIFIED wire keys: define-01 and the architecture HDBits row verify
// HTTP 200 with body status 0 and an array data (status 5 is the auth
// failure, statuses run 0..9), but the literal row keys below do not
// appear in the admitted refs; they are kept as-is pending an owner
// capture. Row ids are admitted as numeric or string.
type hdbitBody struct {
	Status  *int64         `json:"status"`
	Message string         `json:"message"`
	Data    []hdbitTorrent `json:"data"`
}

// parseHDBitsBody admits one provider answer. A failed body status is a
// typed refusal at any HTTP success: status 5 names the credential,
// every other non-zero status is a body refusal, and a missing status
// or a missing/null data array never reads as an empty success.
func parseHDBitsBody(body string) ([]hdbitTorrent, error) {
	if len(body) > maxHDBitsBodyBytes {
		return nil, ErrProviderBody
	}
	trimmed := strings.TrimSpace(body)
	if trimmed == "" || strings.HasPrefix(trimmed, "<") || !strings.HasPrefix(trimmed, "{") {
		return nil, ErrProviderBody
	}
	var env hdbitBody
	if err := json.Unmarshal([]byte(trimmed), &env); err != nil {
		return nil, ErrProviderBody
	}
	if env.Status == nil {
		return nil, ErrProviderBody
	}
	switch *env.Status {
	case 0:
	case 5:
		return nil, ErrHDBitsAuth
	default:
		return nil, ErrProviderBody
	}
	if env.Data == nil {
		return nil, ErrProviderBody
	}
	return env.Data, nil
}

func hdbitRowID(raw json.RawMessage) int64 {
	var number int64
	if err := json.Unmarshal(raw, &number); err == nil {
		return number
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		n, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64)
		if err == nil {
			return n
		}
	}
	return 0
}

// admitHDBitsItems turns one admitted page into feed items in wire
// order. A row without an id or a name, or with a missing, null or
// negative size, is skipped with its reason. The download link carries
// the torrent id only: the passkey never enters a URL or a retained row.
func admitHDBitsItems(rows []hdbitTorrent, baseURL, channel string) ([]feedItem, []string) {
	var items []feedItem
	var skipped []string
	for _, row := range rows {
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
			Link:     strings.TrimRight(baseURL, "/") + "/download.php?id=" + strconv.FormatInt(id, 10),
			GUID:     hdbitSource + ":" + strconv.FormatInt(id, 10),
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
		if row.Peers != nil && *row.Peers >= 0 {
			item.Peers, item.PeersKnown = *row.Peers, true
		}
		if imdb := filelistIMDb(row.IMDb); imdb != "" {
			item.IMDBID = imdb
		}
		if tvdb := strings.TrimSpace(string(row.TVDB)); tvdb != "" && tvdb != "null" {
			var text string
			if err := json.Unmarshal(row.TVDB, &text); err == nil {
				item.TVDBID = strings.TrimSpace(text)
			} else {
				item.TVDBID = tvdb
			}
		}
		if hdbitFreeleech(row.Freeleech) {
			item.Flags = append(item.Flags, "freeleech")
		}
		items = append(items, item)
	}
	return items, skipped
}

// hdbitFreeleech reads one wire freeleech value: the admitted consumer
// mapping is the string "yes"; bool and numeric shapes stay qualified
// independently. Anything else is not a freeleech fact.
func hdbitFreeleech(raw json.RawMessage) bool {
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return strings.EqualFold(strings.TrimSpace(text), "yes")
	}
	on, known := filelistFlag(raw)
	return known && on
}

// hdbitCapabilities is the admitted HDBits knowledge a successful Test
// records. There is no caps exchange, so nothing here is read from a
// provider caps document and no paging is inherited. The production
// surface is text search; the anime-episode and special modes the
// generators do not serve stay explicitly unsupported.
func hdbitCapabilities() Capabilities {
	return Capabilities{
		Protocol: hdbitProtocol, Representation: hdbitRepresentation,
		SearchModes: []Mode{
			{Mode: "text", State: "supported", Params: []string{"text", "tvdb", "imdb", "season", "episode", "category", "codec", "medium", "limit"}},
			{Mode: "anime-episode", State: "unsupported"},
			{Mode: "special", State: "unsupported"},
			{Mode: "movie", State: "unsupported"},
		},
	}
}

// hdbitLoad reads one configured source row.
func (s *Source) hdbitLoad(ctx context.Context, id SourceID) (storedb.IndexerConfig, error) {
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

// hdbitUsable applies the same enabled-and-tested gate the feed reads apply.
func (s *Source) hdbitUsable(ctx context.Context, row storedb.IndexerConfig) error {
	if row.Kind != hdbitKind {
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

// hdbitCredential reads the sealed pair through the shared pair reader and
// names a corrupt stored secret as the HDBits auth refusal, never the
// FileList one the shared reader returns.
func (s *Source) hdbitCredential(ctx context.Context, row storedb.IndexerConfig) (*outbound.Credential, error) {
	credential, err := s.filelistCredential(ctx, row)
	if errors.Is(err, ErrFileListAuth) {
		return nil, ErrHDBitsAuth
	}
	return credential, err
}

// hdbitExchangeError classifies one outbound failure of an HDBits send.
// A 401 or a 429 from the wire names auth or quota; anything else stays
// the plain test failure the feed arm reports.
func hdbitExchangeError(err error) error {
	var refusal *outbound.Error
	if errors.As(err, &refusal) {
		switch refusal.Params["status"] {
		case "401":
			return ErrHDBitsAuth
		case "429":
			return ErrHDBitsQuota
		}
		if refusal.Reason == outbound.ReasonBudgetExhausted && refusal.Params["retry_after"] != "" {
			return ErrHDBitsQuota
		}
	}
	return fmt.Errorf("%w: %v", ErrTestFailed, err)
}

// HDBitsTest runs one minimal finite exchange and records exactly the
// admitted HDBits knowledge. It is the HDBits arm of Test: the feed
// kinds keep their caps exchange, and no caps document is fabricated
// for HDBits.
func (s *Source) HDBitsTest(ctx context.Context, id SourceID) (Capabilities, Status, error) {
	row, err := s.hdbitLoad(ctx, id)
	if err != nil {
		return Capabilities{}, Status{}, err
	}
	if row.Kind != hdbitKind {
		return Capabilities{}, Status{}, ErrCapabilityUnsupported
	}
	caps, err := s.hdbitTest(ctx, row)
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

func (s *Source) hdbitTest(ctx context.Context, row storedb.IndexerConfig) (Capabilities, error) {
	credential, err := s.hdbitCredential(ctx, row)
	if errors.Is(err, ErrHDBitsAuth) {
		return Capabilities{}, ErrHDBitsAuth
	}
	if err != nil {
		return Capabilities{}, fmt.Errorf("%w: %v", ErrTestFailed, err)
	}
	origin, _, base, err := originOf(row)
	if err != nil {
		return Capabilities{}, fmt.Errorf("%w: %v", ErrTestFailed, err)
	}
	body, err := json.Marshal(hdbitRequest{Limit: 1})
	if err != nil {
		return Capabilities{}, fmt.Errorf("%w: %v", ErrTestFailed, err)
	}
	secretID, secretVersion := s.secretVersion(ctx, row.Key)
	op := outbound.Op{
		Name: "indexer.hdbit.test", Target: &outbound.Target{ID: row.Key, Origin: origin, Private: privateHost(origin.Host), Credential: credential},
		Method: "POST", URL: hdbitEndpoint(base, row.ApiPath), Body: string(body), Safe: true,
		Representation: hdbitRepresentation, ConfigRevision: row.ConfigRevision,
		Budget:     outbound.Budget{Indexer: row.Key, Policy: policyOf(row)},
		BeforeSend: func(ctx context.Context) error { return s.recheckTest(ctx, row, secretID, secretVersion) },
	}
	response, err := s.client.Do(ctx, op, nil)
	if err != nil {
		return Capabilities{}, hdbitExchangeError(err)
	}
	if _, err := parseHDBitsBody(response.Body); err != nil {
		return Capabilities{}, err
	}
	return hdbitCapabilities(), nil
}

// HDBitsQuery runs one finite HDBits search under the same durable
// ledger as the feed reads. One response is the whole query: there is
// no paging to follow and no second page to fetch.
func (s *Source) HDBitsQuery(ctx context.Context, id SourceID, q HDBitsFilter) (RSSResult, error) {
	row, err := s.hdbitLoad(ctx, id)
	if err != nil {
		return RSSResult{}, err
	}
	if err := s.hdbitUsable(ctx, row); err != nil {
		return RSSResult{}, err
	}
	req, err := hdbitQuery(q)
	if err != nil {
		return RSSResult{}, err
	}
	return s.hdbitRun(ctx, row, req, "interactive", hdbitQueryLabel(q), nil, true)
}

// HDBitsRSS runs one bounded recent pass: an unfiltered finite request.
func (s *Source) HDBitsRSS(ctx context.Context, id SourceID, storedMinutes int, park func(context.Context, func(context.Context) error) error) (RSSResult, error) {
	if _, enabled := RSSMinutes(storedMinutes); !enabled {
		return RSSResult{}, ErrSourceDisabled
	}
	row, err := s.hdbitLoad(ctx, id)
	if err != nil {
		return RSSResult{}, err
	}
	if err := s.hdbitUsable(ctx, row); err != nil {
		return RSSResult{}, err
	}
	return s.hdbitRun(ctx, row, hdbitRequest{Limit: hdbitLimit}, "rss", "rss", park, false)
}

func hdbitQueryLabel(q HDBitsFilter) string {
	switch {
	case strings.TrimSpace(q.Text) != "":
		return q.Text
	case q.TVDBID > 0:
		return "hdbit:tvdb"
	case strings.TrimSpace(q.IMDb) != "":
		return "hdbit:imdb"
	default:
		return "hdbit:filter"
	}
}

func (s *Source) hdbitRun(ctx context.Context, row storedb.IndexerConfig, req hdbitRequest, mode, label string, park func(context.Context, func(context.Context) error) error, interactive bool) (RSSResult, error) {
	credential, err := s.hdbitCredential(ctx, row)
	if err != nil {
		return RSSResult{}, err
	}
	origin, _, base, err := originOf(row)
	if err != nil {
		return RSSResult{}, err
	}
	body, err := json.Marshal(req)
	if err != nil {
		return RSSResult{}, err
	}
	endpoint := hdbitEndpoint(base, row.ApiPath)
	searchID, queryID, err := s.openSearch(ctx, row, mode, label)
	if err != nil {
		return RSSResult{}, err
	}
	secretID, secretVersion := s.secretVersion(ctx, row.Key)
	ledger := &ledger{source: s, searchID: searchID, queryID: queryID, sourceID: SourceID(row.ID),
		key: row.Key, configRevision: row.ConfigRevision, secretID: secretID, secretVersion: secretVersion}
	opName := "indexer.hdbit.query"
	if mode == "rss" {
		opName = "indexer.hdbit.rss"
	}
	op := outbound.Op{
		Name: opName, Target: &outbound.Target{ID: row.Key, Origin: origin, Private: privateHost(origin.Host), Credential: credential},
		Method: "POST", URL: endpoint, Body: string(body), Safe: true,
		Representation: hdbitRepresentation, ConfigRevision: row.ConfigRevision,
		Budget:     outbound.Budget{Indexer: row.Key, Policy: policyOf(row)},
		BeforeSend: ledger.beforeSend,
	}
	response, err := s.client.Do(ctx, op, park)
	if finishErr := ledger.finish(ctx, response, err); finishErr != nil && err == nil {
		err = finishErr
	}
	if err != nil {
		refusal := hdbitExchangeError(err)
		if errors.Is(refusal, ErrHDBitsAuth) || errors.Is(refusal, ErrHDBitsQuota) {
			s.RecordFailure(ctx, SourceID(row.ID), reasonWord(refusal))
		}
		_ = s.closeRSSSearch(ctx, searchID, queryID, "unavailable", reasonWord(refusal), 0)
		return RSSResult{SearchID: searchID, State: "unavailable"}, refusal
	}
	rows, err := parseHDBitsBody(response.Body)
	if err != nil {
		s.RecordFailure(ctx, SourceID(row.ID), reasonWord(err))
		_ = s.closeRSSSearch(ctx, searchID, queryID, "unavailable", reasonWord(err), 0)
		return RSSResult{SearchID: searchID, State: "unavailable"}, err
	}
	items, skipped := admitHDBitsItems(rows, row.BaseUrl, row.Name)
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
