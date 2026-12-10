package indexer

// The BroadcasTheNet arm: a JSON-RPC POST whose key travels in params, never
// in a header or the URL. The configured Source owns transport, credentials,
// persistence and retry policy; this file owns only the protocol shape: the
// envelope, the TV filters, the result vocabulary and the typed refusals for
// quota, auth, body and partial paging. Semantics follow the provider-owned
// API v1 documentation (schema build 1.1.1): a single-object envelope with
// no jsonrpc field and a non-empty id, errors alongside result:null, text or
// options-object search, TVDB/TVRage/IMDb/hash criteria, Season/Episode
// categories, numeric-string result fields and an optional ID-keyed torrents
// map that may be omitted for zero matches. The historical positional
// consumer (five-second spacing, 150 requests per hour, unconditional
// freeleech) is adapter choice, not provider quota or flag truth, and is
// never inherited here.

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

// BTN refusals are explicit outcomes, like the caps refusals above. Each
// wraps the owner-level failure it belongs to so existing callers keep
// working while a caller that needs the exact refusal can match it.
var (
	// ErrBTNAuth is a BTN envelope error that refused the credential, the
	// account or the source IP (-32001, -32003, -32004). No retry follows.
	ErrBTNAuth = fmt.Errorf("%w: btn refused the credential or source ip", ErrProviderAuth)
	// ErrBTNQuota is the provider call-limit refusal (-32002). The body's
	// adapter-side 150-per-hour text is not quota authority; only this
	// envelope code names the refusal, and no numeric quota is inferred.
	ErrBTNQuota = fmt.Errorf("%w: btn call limit exceeded", ErrTestFailed)
	// ErrBTNPartial is a paged query that stopped at the physical bound
	// with provider results still outstanding. Collected releases stay
	// retained; the query never reads as a completed no-result.
	ErrBTNPartial = fmt.Errorf("%w: btn paging incomplete", ErrProviderPartial)
)

// btnKind names the configured kind and the capability representation.
const (
	btnKind            = "btn"
	btnRepresentation  = "btn"
	btnProtocol        = "torrent"
	btnSchemaVersion   = "1.1.1"
	btnSource          = "btn"
	btnPageSize        = 100
	btnRecentAge       = "<=86400"
	maxBTNBodyBytes    = 1 << 20
	maxBTNFilterFields = 8
)

// BTNFilter is one admitted BTN search. Text is the free-text form; TVDBID,
// TVRageID, IMDb and Hash are the documented criteria. Category is the
// documented Season or Episode choice. Any other field stays absent: an
// unsupported filter refuses typed instead of widening the search.
type BTNFilter struct {
	Text     string
	TVDBID   int64
	TVRageID int64
	IMDb     string
	Hash     string
	Category string
	Tags     []string
}

// btnRequest is the documented single-object envelope. There is no jsonrpc
// field; id is non-empty or the provider treats the call as a notification
// and returns no body at all.
type btnRequest struct {
	ID     int64     `json:"id"`
	Method string    `json:"method"`
	Params btnParams `json:"params"`
}

type btnParams struct {
	Key     string `json:"key"`
	Search  any    `json:"search"`
	Results int    `json:"results"`
	Offset  int    `json:"offset"`
}

// btnEnvelope is one provider answer. Presence of the error key, not a
// falsy result, names failure: errors arrive alongside result:null.
type btnEnvelope struct {
	ID     *json.RawMessage `json:"id"`
	Result json.RawMessage  `json:"result"`
	Err    *btnError        `json:"error"`
}

type btnError struct {
	Code    int64  `json:"code"`
	Message string `json:"message"`
}

// btnResult is the documented success shape: a required numeric-string
// total and an optional map keyed by torrent ID.
type btnResult struct {
	Results  string                     `json:"results"`
	Torrents map[string]btnTorrentEntry `json:"torrents"`
}

type btnTorrentEntry struct {
	GroupName   string   `json:"GroupName"`
	GroupID     string   `json:"GroupID"`
	TorrentID   string   `json:"TorrentID"`
	SeriesID    string   `json:"SeriesID"`
	Series      string   `json:"Series"`
	Category    string   `json:"Category"`
	Snatched    string   `json:"Snatched"`
	Seeders     string   `json:"Seeders"`
	Leechers    string   `json:"Leechers"`
	Source      string   `json:"Source"`
	Container   string   `json:"Container"`
	Codec       string   `json:"Codec"`
	Resolution  string   `json:"Resolution"`
	Origin      string   `json:"Origin"`
	ReleaseName string   `json:"ReleaseName"`
	Size        string   `json:"Size"`
	Time        string   `json:"Time"`
	TvdbID      *string  `json:"TvdbID"`
	TvrageID    *string  `json:"TvrageID"`
	ImdbID      *string  `json:"ImdbID"`
	InfoHash    string   `json:"InfoHash"`
	Tags        []string `json:"Tags"`
	Genres      []string `json:"Genres"`
	DownloadURL string   `json:"DownloadURL"`
}

// btnSearch renders the filter into the documented search value: a bare
// string for text only, otherwise an options object. TVDB precedes TVRage:
// when both are set only TVDB is sent, so the two criteria never AND into a
// different search than the caller asked for.
// A zero TVDB/TVRage ID is unset and is never sent.
func btnSearch(q BTNFilter) (any, error) {
	category := strings.TrimSpace(q.Category)
	if category != "" && !strings.EqualFold(category, "Season") && !strings.EqualFold(category, "Episode") {
		return nil, fmt.Errorf("%w: btn category %q unsupported", ErrCapabilityUnsupported, category)
	}
	if q.TVDBID < 0 || q.TVRageID < 0 {
		return nil, fmt.Errorf("%w: btn filter id negative", ErrInvalidInput)
	}
	text := strings.TrimSpace(q.Text)
	imdb := strings.TrimSpace(q.IMDb)
	hash := strings.TrimSpace(q.Hash)
	tags := make([]string, 0, len(q.Tags))
	for _, tag := range q.Tags {
		if tag = strings.TrimSpace(tag); tag != "" {
			tags = append(tags, tag)
		}
	}
	if len(q.Tags) > 0 && len(tags) == 0 {
		return nil, fmt.Errorf("%w: btn tags blank", ErrInvalidInput)
	}
	if text == "" && q.TVDBID == 0 && q.TVRageID == 0 && imdb == "" && hash == "" && category == "" && len(tags) == 0 {
		return nil, fmt.Errorf("%w: btn filter empty", ErrInvalidInput)
	}
	if q.TVDBID == 0 && q.TVRageID == 0 && imdb == "" && hash == "" && category == "" && len(tags) == 0 {
		return text, nil
	}
	opts := map[string]any{}
	if text != "" {
		opts["search"] = text
	}
	switch {
	case q.TVDBID > 0:
		opts["tvdb"] = q.TVDBID
	case q.TVRageID > 0:
		opts["tvrage"] = q.TVRageID
	}
	if imdb != "" {
		opts["imdb"] = imdb
	}
	if hash != "" {
		opts["hash"] = hash
	}
	if category != "" {
		if strings.EqualFold(category, "Season") {
			opts["category"] = "Season"
		} else {
			opts["category"] = "Episode"
		}
	}
	if len(q.Tags) > 16 {
		return nil, fmt.Errorf("%w: btn tags over bound", ErrInvalidInput)
	}
	if len(tags) > 0 {
		opts["tags"] = tags
	}
	if len(opts) == 0 {
		return nil, fmt.Errorf("%w: btn filter rendered empty", ErrInvalidInput)
	}
	if len(opts) > maxBTNFilterFields {
		return nil, fmt.Errorf("%w: btn filter over bound", ErrInvalidInput)
	}
	return opts, nil
}

// btnEndpoint is the RPC endpoint of one configured BTN source: the base
// URL itself, with any configured non-default path appended. The shared
// "/api" default of the feed kinds is not a BTN path.
func btnEndpoint(base *url.URL, apiPath string) *url.URL {
	out := *base
	if p := strings.TrimSpace(apiPath); p != "" && p != "/" && p != "/api" {
		out.Path = strings.TrimRight(base.Path, "/") + normalizePath(p)
	}
	out.RawQuery = ""
	out.Fragment = ""
	return &out
}

// btnRefusal maps one envelope error code onto its typed refusal. Only the
// documented codes are named; every other code is a body refusal, never a
// success read through generic JSON.
func btnRefusal(code int64) error {
	switch code {
	case -32001, -32003, -32004:
		return ErrBTNAuth
	case -32002:
		return ErrBTNQuota
	}
	return ErrProviderBody
}

// parseBTNEnvelope admits one provider answer. An empty body (the
// notification answer), HTML, non-JSON, a missing or mismatched id, an
// error alongside result:null and a null result without an error are all
// typed refusals before any result is read.
func parseBTNEnvelope(body string, wantID int64) (btnResult, error) {
	if len(body) > maxBTNBodyBytes {
		return btnResult{}, ErrProviderBody
	}
	trimmed := strings.TrimSpace(body)
	if trimmed == "" || strings.HasPrefix(trimmed, "<") {
		return btnResult{}, ErrProviderBody
	}
	var env btnEnvelope
	if err := json.Unmarshal([]byte(trimmed), &env); err != nil {
		return btnResult{}, ErrProviderBody
	}
	if env.ID == nil {
		return btnResult{}, ErrProviderBody
	}
	var gotID int64
	if err := json.Unmarshal(*env.ID, &gotID); err != nil || gotID != wantID || wantID == 0 {
		return btnResult{}, ErrProviderBody
	}
	if env.Err != nil {
		return btnResult{}, btnRefusal(env.Err.Code)
	}
	if len(env.Result) == 0 || string(env.Result) == "null" {
		return btnResult{}, ErrProviderBody
	}
	var result btnResult
	if err := json.Unmarshal(env.Result, &result); err != nil {
		return btnResult{}, ErrProviderBody
	}
	if _, err := btnTotal(result); err != nil {
		return btnResult{}, err
	}
	return result, nil
}

// btnTotal is the documented numeric-string total, kept separate from the
// page actually read: a short page is never read as the provider total.
func btnTotal(result btnResult) (int64, error) {
	total, err := strconv.ParseInt(strings.TrimSpace(result.Results), 10, 64)
	if err != nil || total < 0 {
		return 0, ErrProviderPartial
	}
	return total, nil
}

// admitBTNItems turns one admitted page into feed items in torrent-ID
// order. An entry without a name or a download URL, or with an unparseable
// size, is skipped with its reason; the Origin value is provenance text and
// never becomes an unconditional freeleech flag.
func admitBTNItems(result btnResult, channel string) ([]feedItem, []string) {
	ids := make([]string, 0, len(result.Torrents))
	for id := range result.Torrents {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := ids[i], ids[j]
		na, ea := strconv.ParseInt(a, 10, 64)
		nb, eb := strconv.ParseInt(b, 10, 64)
		if ea == nil && eb == nil {
			return na < nb
		}
		return a < b
	})
	var items []feedItem
	var skipped []string
	for _, id := range ids {
		entry := result.Torrents[id]
		title := strings.TrimSpace(entry.ReleaseName)
		link := strings.TrimSpace(entry.DownloadURL)
		switch {
		case title == "" || link == "":
			skipped = append(skipped, "item_incomplete")
			continue
		case len(title) > maxItemTitleBytes:
			skipped = append(skipped, "item_title_too_long")
			continue
		case len(link) > maxItemLinkBytes:
			skipped = append(skipped, "item_link_too_long")
			continue
		}
		size, err := strconv.ParseInt(strings.TrimSpace(entry.Size), 10, 64)
		if err != nil || size < 0 {
			skipped = append(skipped, "item_malformed")
			continue
		}
		item := feedItem{
			Title: title, Link: link, PubDate: "", Size: size,
			Protocol: "torrent", Channel: channel,
		}
		if entry.TorrentID = strings.TrimSpace(entry.TorrentID); entry.TorrentID != "" {
			item.GUID = btnSource + ":" + entry.TorrentID
		} else {
			item.GUID = btnSource + ":" + id
		}
		if at, err := strconv.ParseInt(strings.TrimSpace(entry.Time), 10, 64); err == nil && at > 0 {
			item.PubDate = time.Unix(at, 0).UTC().Format(time.RFC1123Z)
		}
		if n, err := strconv.ParseInt(strings.TrimSpace(entry.Seeders), 10, 64); err == nil && n >= 0 {
			item.Seeders, item.SeedersKnown = n, true
		}
		if n, err := strconv.ParseInt(strings.TrimSpace(entry.Leechers), 10, 64); err == nil && n >= 0 {
			item.Peers, item.PeersKnown = n, true
		}
		if entry.TvdbID != nil {
			item.TVDBID = strings.TrimSpace(*entry.TvdbID)
		}
		if entry.ImdbID != nil {
			item.IMDBID = strings.TrimSpace(*entry.ImdbID)
		}
		// TVRage has no canonical namespace in ProviderTitleIdentities, so
		// the fact stays unretained rather than becoming a guessed one.
		if hash := strings.ToLower(strings.TrimSpace(entry.InfoHash)); hash != "" {
			if _, ok := infoHash(hash); ok {
				item.Torrent.Hash = KnownFact(hash, btnSource)
			}
		}
		items = append(items, item)
	}
	return items, skipped
}

// btnCapabilities is the admitted BTN knowledge a successful Test records.
// BTN has no caps exchange, so nothing here is read from a provider caps
// document and no generic mode is inherited: text search over the
// documented TV criteria is supported, a movie search is not a BTN search.
func btnCapabilities() Capabilities {
	limit := uint16(1000)
	return Capabilities{
		Protocol: btnProtocol, Representation: btnRepresentation, Version: btnSchemaVersion,
		SearchModes: []Mode{
			{Mode: "text", State: "supported", Params: []string{"search", "tvdb", "tvrage", "imdb", "hash", "category", "tags"}},
			{Mode: "movie", State: "unsupported"},
		},
		PageLimit: &limit,
	}
}

// btnLoad reads one configured source row.
func (s *Source) btnLoad(ctx context.Context, id SourceID) (storedb.IndexerConfig, error) {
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

// btnUsable applies the same enabled-and-tested gate the feed reads apply.
func (s *Source) btnUsable(ctx context.Context, row storedb.IndexerConfig) error {
	if row.Kind != btnKind {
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

// btnKey reads the sealed BTN key for one request body. The key exists only
// in that body: never in the URL, a header, a log or a retained row.
func (s *Source) btnKey(ctx context.Context, row storedb.IndexerConfig) (string, error) {
	var key string
	if err := s.db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		key, err = s.readKey(ctx, tx, row)
		return err
	}); err != nil {
		return "", err
	}
	return key, nil
}

// btnExchangeError classifies one outbound failure of a BTN send. A 401 or
// a 429 from the wire names auth or quota; anything else stays the plain
// test failure the feed arm reports.
func btnExchangeError(err error) error {
	var refusal *outbound.Error
	if errors.As(err, &refusal) {
		switch refusal.Params["status"] {
		case "401":
			return ErrBTNAuth
		case "429":
			return ErrBTNQuota
		}
		if refusal.Reason == outbound.ReasonBudgetExhausted && refusal.Params["retry_after"] != "" {
			return ErrBTNQuota
		}
	}
	return fmt.Errorf("%w: %v", ErrTestFailed, err)
}

// BTNTest runs one minimal getTorrents exchange and records exactly the
// admitted BTN knowledge. It is the BTN arm of Test: the feed kinds keep
// their caps exchange, and no caps document is fabricated for BTN.
func (s *Source) BTNTest(ctx context.Context, id SourceID) (Capabilities, Status, error) {
	row, err := s.btnLoad(ctx, id)
	if err != nil {
		return Capabilities{}, Status{}, err
	}
	if row.Kind != btnKind {
		return Capabilities{}, Status{}, ErrCapabilityUnsupported
	}
	caps, err := s.btnTest(ctx, row)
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

func (s *Source) btnTest(ctx context.Context, row storedb.IndexerConfig) (Capabilities, error) {
	key, err := s.btnKey(ctx, row)
	if err != nil {
		return Capabilities{}, fmt.Errorf("%w: %v", ErrTestFailed, err)
	}
	origin, _, base, err := originOf(row)
	if err != nil {
		return Capabilities{}, fmt.Errorf("%w: %v", ErrTestFailed, err)
	}
	body, err := json.Marshal(btnRequest{
		ID: 1, Method: "getTorrents",
		Params: btnParams{Key: key, Search: map[string]any{}, Results: 1, Offset: 0},
	})
	if err != nil {
		return Capabilities{}, fmt.Errorf("%w: %v", ErrTestFailed, err)
	}
	secretID, secretVersion := s.secretVersion(ctx, row.Key)
	op := outbound.Op{
		Name: "indexer.btn.test", Target: &outbound.Target{ID: row.Key, Origin: origin, Private: privateHost(origin.Host)},
		Method: "POST", URL: btnEndpoint(base, row.ApiPath), Body: string(body), Safe: true,
		Representation: btnRepresentation, ConfigRevision: row.ConfigRevision,
		Budget:     outbound.Budget{Indexer: row.Key, Policy: policyOf(row)},
		BeforeSend: func(ctx context.Context) error { return s.recheckTest(ctx, row, secretID, secretVersion) },
	}
	response, err := s.client.Do(ctx, op, nil)
	if err != nil {
		return Capabilities{}, btnExchangeError(err)
	}
	if _, err := parseBTNEnvelope(response.Body, 1); err != nil {
		return Capabilities{}, err
	}
	return btnCapabilities(), nil
}

// BTNQuery runs one finite BTN search under the same durable ledger as the
// feed reads. Pages follow the documented results/offset paging inside the
// per-query physical bound; a stop with provider results outstanding is a
// typed partial whose collected releases stay retained.
func (s *Source) BTNQuery(ctx context.Context, id SourceID, q BTNFilter) (RSSResult, error) {
	row, err := s.btnLoad(ctx, id)
	if err != nil {
		return RSSResult{}, err
	}
	if err := s.btnUsable(ctx, row); err != nil {
		return RSSResult{}, err
	}
	search, err := btnSearch(q)
	if err != nil {
		return RSSResult{}, err
	}
	label := btnQueryLabel(q)
	return s.btnRun(ctx, row, search, "interactive", label, nil, true)
}

// BTNRSS runs one bounded recent pass: the documented age criterion over
// the last day, the BTN form of the adapter's recent query.
func (s *Source) BTNRSS(ctx context.Context, id SourceID, storedMinutes int, park func(context.Context, func(context.Context) error) error) (RSSResult, error) {
	if _, enabled := RSSMinutes(storedMinutes); !enabled {
		return RSSResult{}, ErrSourceDisabled
	}
	row, err := s.btnLoad(ctx, id)
	if err != nil {
		return RSSResult{}, err
	}
	if err := s.btnUsable(ctx, row); err != nil {
		return RSSResult{}, err
	}
	return s.btnRun(ctx, row, map[string]any{"age": btnRecentAge}, "rss", "rss", park, false)
}

func btnQueryLabel(q BTNFilter) string {
	switch {
	case strings.TrimSpace(q.Text) != "":
		return q.Text
	case q.TVDBID > 0:
		return "btn:tvdb"
	case q.TVRageID > 0:
		return "btn:tvrage"
	case strings.TrimSpace(q.IMDb) != "":
		return "btn:imdb"
	default:
		return "btn:filter"
	}
}

func (s *Source) btnRun(ctx context.Context, row storedb.IndexerConfig, search any, mode, label string, park func(context.Context, func(context.Context) error) error, interactive bool) (RSSResult, error) {
	key, err := s.btnKey(ctx, row)
	if err != nil {
		return RSSResult{}, err
	}
	origin, _, base, err := originOf(row)
	if err != nil {
		return RSSResult{}, err
	}
	endpoint := btnEndpoint(base, row.ApiPath)
	searchID, queryID, err := s.openSearch(ctx, row, mode, label)
	if err != nil {
		return RSSResult{}, err
	}
	secretID, secretVersion := s.secretVersion(ctx, row.Key)
	ledger := &ledger{source: s, searchID: searchID, queryID: queryID, sourceID: SourceID(row.ID),
		key: row.Key, configRevision: row.ConfigRevision, secretID: secretID, secretVersion: secretVersion}
	opName := "indexer.btn.query"
	if mode == "rss" {
		opName = "indexer.btn.rss"
	}
	var items []feedItem
	var skipped []string
	var partialErr error
	offset := 0
	for page := range maxPhysicalPerQuery {
		body, err := json.Marshal(btnRequest{
			ID: int64(page + 1), Method: "getTorrents",
			Params: btnParams{Key: key, Search: search, Results: btnPageSize, Offset: offset},
		})
		if err != nil {
			return RSSResult{}, err
		}
		op := outbound.Op{
			Name: opName, Target: &outbound.Target{ID: row.Key, Origin: origin, Private: privateHost(origin.Host)},
			Method: "POST", URL: endpoint, Body: string(body), Safe: true,
			Representation: btnRepresentation, ConfigRevision: row.ConfigRevision,
			Budget:     outbound.Budget{Indexer: row.Key, Policy: policyOf(row)},
			BeforeSend: ledger.beforeSend,
		}
		response, err := s.client.Do(ctx, op, park)
		if finishErr := ledger.finish(ctx, response, err); finishErr != nil && err == nil {
			err = finishErr
		}
		if err != nil {
			refusal := btnExchangeError(err)
			if len(items) == 0 {
				if errors.Is(refusal, ErrBTNAuth) || errors.Is(refusal, ErrBTNQuota) {
					s.RecordFailure(ctx, SourceID(row.ID), reasonWord(refusal))
				}
				_ = s.closeRSSSearch(ctx, searchID, queryID, "unavailable", reasonWord(refusal), 0)
				return RSSResult{SearchID: searchID, State: "unavailable"}, refusal
			}
			partialErr = refusal
			break
		}
		result, err := parseBTNEnvelope(response.Body, int64(page+1))
		if err != nil {
			if len(items) == 0 {
				s.RecordFailure(ctx, SourceID(row.ID), reasonWord(err))
				_ = s.closeRSSSearch(ctx, searchID, queryID, "unavailable", reasonWord(err), 0)
				return RSSResult{SearchID: searchID, State: "unavailable"}, err
			}
			partialErr = err
			break
		}
		pageItems, pageSkipped := admitBTNItems(result, row.Name)
		items = append(items, pageItems...)
		skipped = append(skipped, pageSkipped...)
		total, _ := btnTotal(result)
		offset += len(result.Torrents)
		if int64(offset) >= total || (total == 0 && len(result.Torrents) == 0) {
			break
		}
		if len(result.Torrents) < btnPageSize {
			partialErr = ErrBTNPartial
			break
		}
		if page == maxPhysicalPerQuery-1 {
			partialErr = ErrBTNPartial
		}
	}
	releases, err := s.persistReleases(ctx, row, searchID, queryID, items, interactive)
	if err != nil {
		s.RecordFailure(ctx, SourceID(row.ID), "release_persist_failed")
		_ = s.closeRSSSearch(ctx, searchID, queryID, "unavailable", "release_persist_failed", 0)
		return RSSResult{SearchID: searchID, State: "unavailable"}, err
	}
	if partialErr != nil {
		if errors.Is(partialErr, ErrBTNPartial) {
			_ = s.closeRSSSearch(ctx, searchID, queryID, "partial", reasonWord(partialErr), len(releases))
			return RSSResult{SearchID: searchID, State: "partial", Releases: releases}, partialErr
		}
		s.RecordFailure(ctx, SourceID(row.ID), reasonWord(partialErr))
		_ = s.closeRSSSearch(ctx, searchID, queryID, "unavailable", reasonWord(partialErr), len(releases))
		return RSSResult{SearchID: searchID, State: "unavailable", Releases: releases}, partialErr
	}
	if err := s.closeRSSSearch(ctx, searchID, queryID, "complete", skipReason(skipped), len(releases)); err != nil {
		return RSSResult{SearchID: searchID, State: "complete", Releases: releases}, err
	}
	return RSSResult{SearchID: searchID, State: "complete", Releases: releases}, nil
}
