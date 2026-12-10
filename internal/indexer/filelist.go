package indexer

// The FileList arm: a JSON GET to api.php whose Basic username/passkey
// travels only as an Authorization credential scoped to the configured
// origin. The configured Source owns transport, credentials, persistence
// and retry policy; this file owns only the protocol shape: the
// latest-torrents/search-torrents actions, the admitted category taxonomy,
// the torrent array vocabulary and the typed refusals for auth, quota and
// body. There are no paging parameters: one query is one response, and a
// returned array is never read as proof of provider-wide completeness.

import (
	"context"
	"database/sql"
	"encoding/base64"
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

// FileList refusals wrap the owner-level failure they belong to, like the
// BTN refusals above.
var (
	// ErrFileListAuth is a wire refusal of the Basic credential. No retry
	// follows an auth refusal.
	ErrFileListAuth = fmt.Errorf("%w: filelist refused the credential", ErrProviderAuth)
	// ErrFileListQuota is a wire 429 refusal. No numeric quota is inferred
	// from it.
	ErrFileListQuota = fmt.Errorf("%w: filelist call limit exceeded", ErrTestFailed)
)

const (
	filelistKind           = "filelist"
	filelistRepresentation = "filelist"
	filelistProtocol       = "torrent"
	filelistSource         = "filelist"
	maxFileListBodyBytes   = 1 << 20
)

// filelistCategories is the admitted source taxonomy: the series settings
// option list (Anime 24, Animation 15, TV 4K 27, TV HD 21, TV SD 23,
// Sport 13, RO Dubbed 28) and the movie settings option list (Movies SD 1,
// DVD 2, DVD RO 3, HD 4, HD RO 19, 4K 6, BluRay 20, 4K BluRay 26, 3D 25,
// XXX 7). A category outside this inventory refuses typed instead of being
// widened into a generic category.
var filelistCategories = map[int]bool{
	1: true, 2: true, 3: true, 4: true, 6: true, 7: true,
	13: true, 15: true, 19: true, 20: true, 21: true, 23: true, 24: true,
	25: true, 26: true, 27: true, 28: true,
}

// FileListFilter is one admitted FileList search. Text is the title form;
// IMDb, Season/Episode and AbsoluteEpisode are the documented criteria
// (an absolute anime episode number is sent as season 0). Year is a movie
// title year and is only sent beside title text. Any other field stays
// absent: an unsupported filter refuses typed instead of widening.
// Production callers pass Text only (Source.Search, Server.SearchIndexer,
// the queue search arm); the other fields are a validated direct-query
// surface with no production consumer, kept un-wired rather than
// fabricated. Categories likewise has no production caller and is
// retained only as a validated admitted-taxonomy fact.
type FileListFilter struct {
	Text            string
	IMDb            string
	Season          int
	Episode         int
	AbsoluteEpisode int
	Year            int
	Categories      []int
}

// filelistTorrent is one admitted result row. Pointers keep a missing or
// null scalar distinct from a known zero: a missing size skips the row, a
// missing count stays unknown, and a known zero stays known.
type filelistTorrent struct {
	ID         *int64          `json:"id"`
	Name       *string         `json:"name"`
	Category   *int64          `json:"category"`
	Size       *int64          `json:"size"`
	Seeders    *int64          `json:"seeders"`
	Leechers   *int64          `json:"leechers"`
	IMDb       json.RawMessage `json:"imdb"`
	UploadDate *string         `json:"upload_date"`
	Freeleech  json.RawMessage `json:"freeleech"`
	Internal   json.RawMessage `json:"internal"`
}

// filelistQuery renders the filter into the documented request parameters.
// Categories are deduplicated; an unknown category refuses before any send.
// UNVERIFIED wire keys: admitted request blobs 234d7b03786687d444b4ce2b2af98d33e98d54d0
// and 6f081a4de85e88a40cb2b5aaa699dd5b01e4e873 plus define-01 verify the actions,
// deduplicated category IDs and season=0 for an absolute episode, but no
// literal search/imdb/episode/category keys appear in the admitted refs;
// the keys below are kept as-is pending an owner capture, never invented.
func filelistQuery(q FileListFilter) (url.Values, error) {
	text := strings.TrimSpace(q.Text)
	imdb := strings.TrimSpace(q.IMDb)
	if q.Season < 0 || q.Episode < 0 || q.AbsoluteEpisode < 0 || q.Year < 0 {
		return nil, fmt.Errorf("%w: filelist filter id negative", ErrInvalidInput)
	}
	if text == "" && imdb == "" && q.Season == 0 && q.Episode == 0 && q.AbsoluteEpisode == 0 && len(q.Categories) == 0 {
		return nil, fmt.Errorf("%w: filelist filter empty", ErrInvalidInput)
	}
	if q.Season > 0 && q.AbsoluteEpisode > 0 {
		return nil, fmt.Errorf("%w: filelist season and absolute episode conflict", ErrInvalidInput)
	}
	if q.Year > 0 && text == "" {
		return nil, fmt.Errorf("%w: filelist year needs title text", ErrInvalidInput)
	}
	if len(imdb) > 32 || len(text) > 512 {
		return nil, fmt.Errorf("%w: filelist filter over bound", ErrInvalidInput)
	}
	values := url.Values{}
	values.Set("action", "search-torrents")
	switch {
	case imdb != "":
		values.Set("imdb", imdb)
	case q.Year > 0:
		values.Set("search", text+" "+strconv.Itoa(q.Year))
	case text != "":
		values.Set("search", text)
	}
	switch {
	case q.AbsoluteEpisode > 0:
		values.Set("season", "0")
		values.Set("episode", strconv.Itoa(q.AbsoluteEpisode))
	case q.Season > 0 || q.Episode > 0:
		if q.Season > 0 {
			values.Set("season", strconv.Itoa(q.Season))
		}
		if q.Episode > 0 {
			values.Set("episode", strconv.Itoa(q.Episode))
		}
	}
	if len(q.Categories) > 0 {
		seen := make(map[int]bool, len(q.Categories))
		ids := make([]string, 0, len(q.Categories))
		for _, id := range q.Categories {
			if !filelistCategories[id] {
				return nil, fmt.Errorf("%w: filelist category %d unsupported", ErrCapabilityUnsupported, id)
			}
			if !seen[id] {
				seen[id] = true
				ids = append(ids, strconv.Itoa(id))
			}
		}
		values.Set("category", strings.Join(ids, ","))
	}
	return values, nil
}

// filelistEndpoint is the api.php endpoint of one configured FileList
// source: the base URL itself, with any configured non-default path
// before api.php. The shared "/api" default of the feed kinds is not a
// FileList path, and no paging parameter is ever sent.
func filelistEndpoint(base *url.URL, apiPath string, query url.Values) *url.URL {
	out := *base
	prefix := ""
	if p := strings.TrimSpace(apiPath); p != "" && p != "/" && p != "/api" {
		prefix = normalizePath(p)
	}
	out.Path = strings.TrimRight(base.Path, "/") + prefix + "/api.php"
	out.RawQuery = query.Encode()
	out.Fragment = ""
	return &out
}

// parseFileListBody admits one provider answer: a bounded JSON torrent
// array. An empty body, HTML, an object or null body and truncated JSON
// are typed refusals before any row is read.
func parseFileListBody(body string) ([]filelistTorrent, error) {
	if len(body) > maxFileListBodyBytes {
		return nil, ErrProviderBody
	}
	trimmed := strings.TrimSpace(body)
	if trimmed == "" || strings.HasPrefix(trimmed, "<") || !strings.HasPrefix(trimmed, "[") {
		return nil, ErrProviderBody
	}
	var rows []filelistTorrent
	if err := json.Unmarshal([]byte(trimmed), &rows); err != nil {
		return nil, ErrProviderBody
	}
	if rows == nil {
		return nil, ErrProviderBody
	}
	return rows, nil
}

// filelistFlag reads one numeric-or-bool wire flag. The wire fixture
// encodes flags as numeric 0/1 while a bool DTO declares them boolean, so
// both shapes are qualified independently; anything else stays unknown.
func filelistFlag(raw json.RawMessage) (bool, bool) {
	if len(raw) == 0 {
		return false, false
	}
	var asBool bool
	if err := json.Unmarshal(raw, &asBool); err == nil {
		return asBool, true
	}
	var asNumber float64
	if err := json.Unmarshal(raw, &asNumber); err == nil {
		return asNumber != 0, true
	}
	return false, false
}

// filelistIMDb coerces one wire IMDb value: a string is kept as written, a
// number is the bare numeric id formatted to the canonical tt form.
func filelistIMDb(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return strings.TrimSpace(text)
	}
	var number int64
	if err := json.Unmarshal(raw, &number); err == nil && number > 0 {
		return "tt" + fmt.Sprintf("%07d", number)
	}
	return ""
}

// filelistPublished parses one upload_date. The series normalization reads
// the naive timestamp as UTC; a value with an explicit zone keeps it.
func filelistPublished(written string) int64 {
	written = strings.TrimSpace(written)
	if written == "" {
		return 0
	}
	if at, err := time.Parse(time.RFC3339, written); err == nil {
		return at.UTC().Unix()
	}
	if at, err := time.ParseInLocation("2006-01-02 15:04:05", written, time.UTC); err == nil {
		return at.Unix()
	}
	return 0
}

// admitFileListItems turns one admitted page into feed items in wire
// order. A row without an id or a name, or with a missing, null or
// negative size, is skipped with its reason. The download link carries
// the torrent id only: the passkey never enters a URL or a retained row.
func admitFileListItems(rows []filelistTorrent, baseURL, channel string) ([]feedItem, []string) {
	var items []feedItem
	var skipped []string
	for _, row := range rows {
		if row.ID == nil || row.Name == nil {
			skipped = append(skipped, "item_incomplete")
			continue
		}
		title := strings.TrimSpace(*row.Name)
		switch {
		case title == "" || *row.ID <= 0:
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
			Link:     strings.TrimRight(baseURL, "/") + "/download.php?id=" + strconv.FormatInt(*row.ID, 10),
			GUID:     filelistSource + ":" + strconv.FormatInt(*row.ID, 10),
			Size:     *row.Size,
			Protocol: "torrent",
			Channel:  channel,
		}
		if at := filelistPublished(deref(row.UploadDate)); at > 0 {
			item.PubDate = time.Unix(at, 0).UTC().Format(time.RFC1123Z)
		}
		if row.Seeders != nil && *row.Seeders >= 0 {
			item.Seeders, item.SeedersKnown = *row.Seeders, true
		}
		// Peers sum is the admitted FileList parser shape (blob c696575fc9b602e9c076227acc8cb9a078af1b89,
		// architecture FileList row "sums peers"), unlike the BTN arm's leechers-only
		// convention. A sum needs both counts: leechers alone stays unknown.
		if item.SeedersKnown && row.Leechers != nil && *row.Leechers >= 0 {
			item.Peers, item.PeersKnown = *row.Seeders+*row.Leechers, true
		}
		if imdb := filelistIMDb(row.IMDb); imdb != "" {
			item.IMDBID = imdb
		}
		if on, known := filelistFlag(row.Freeleech); known && on {
			item.Flags = append(item.Flags, "freeleech")
		}
		if on, known := filelistFlag(row.Internal); known && on {
			item.Flags = append(item.Flags, "internal")
		}
		items = append(items, item)
	}
	return items, skipped
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// filelistCapabilities is the admitted FileList knowledge a successful
// Test records. There is no caps exchange, so nothing here is read from a
// provider caps document and no paging is inherited. The claim mirrors the
// BTN arm: the production surface is text search only; a movie search is
// not claimed from the text-only callers.
func filelistCapabilities() Capabilities {
	return Capabilities{
		Protocol: filelistProtocol, Representation: filelistRepresentation,
		SearchModes: []Mode{
			{Mode: "text", State: "supported", Params: []string{"search"}},
			{Mode: "movie", State: "unsupported"},
		},
	}
}

// filelistLoad reads one configured source row.
func (s *Source) filelistLoad(ctx context.Context, id SourceID) (storedb.IndexerConfig, error) {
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

// filelistUsable applies the same enabled-and-tested gate the feed reads apply.
func (s *Source) filelistUsable(ctx context.Context, row storedb.IndexerConfig) error {
	if row.Kind != filelistKind {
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

// filelistCredential is the Basic credential of one request. The sealed
// username:passkey pair exists only inside the Authorization value the
// outbound client attaches to the approved origin: never in the URL, a
// log or a retained row, and never across a redirect to another origin.
func (s *Source) filelistCredential(ctx context.Context, row storedb.IndexerConfig) (*outbound.Credential, error) {
	var plain string
	if err := s.db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		plain, err = s.readKey(ctx, tx, row)
		return err
	}); err != nil {
		return nil, err
	}
	if !strings.Contains(plain, ":") {
		return nil, ErrFileListAuth
	}
	value := "Basic " + base64.StdEncoding.EncodeToString([]byte(plain))
	return &outbound.Credential{
		Header: "Authorization",
		Value:  func(context.Context) ([]byte, error) { return []byte(value), nil },
	}, nil
}

// filelistExchangeError classifies one outbound failure of a FileList
// send. A 401 or a 429 from the wire names auth or quota; anything else
// stays the plain test failure the feed arm reports.
func filelistExchangeError(err error) error {
	var refusal *outbound.Error
	if errors.As(err, &refusal) {
		switch refusal.Params["status"] {
		case "401":
			return ErrFileListAuth
		case "429":
			return ErrFileListQuota
		}
		if refusal.Reason == outbound.ReasonBudgetExhausted && refusal.Params["retry_after"] != "" {
			return ErrFileListQuota
		}
	}
	return fmt.Errorf("%w: %v", ErrTestFailed, err)
}

// FileListTest runs one minimal latest-torrents exchange and records
// exactly the admitted FileList knowledge. It is the FileList arm of
// Test: the feed kinds keep their caps exchange, and no caps document is
// fabricated for FileList.
func (s *Source) FileListTest(ctx context.Context, id SourceID) (Capabilities, Status, error) {
	row, err := s.filelistLoad(ctx, id)
	if err != nil {
		return Capabilities{}, Status{}, err
	}
	if row.Kind != filelistKind {
		return Capabilities{}, Status{}, ErrCapabilityUnsupported
	}
	caps, err := s.filelistTest(ctx, row)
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

func (s *Source) filelistTest(ctx context.Context, row storedb.IndexerConfig) (Capabilities, error) {
	credential, err := s.filelistCredential(ctx, row)
	if err != nil {
		return Capabilities{}, fmt.Errorf("%w: %v", ErrTestFailed, err)
	}
	origin, _, base, err := originOf(row)
	if err != nil {
		return Capabilities{}, fmt.Errorf("%w: %v", ErrTestFailed, err)
	}
	query := url.Values{}
	query.Set("action", "latest-torrents")
	secretID, secretVersion := s.secretVersion(ctx, row.Key)
	op := outbound.Op{
		Name: "indexer.filelist.test", Target: &outbound.Target{ID: row.Key, Origin: origin, Private: privateHost(origin.Host), Credential: credential},
		Method: "GET", URL: filelistEndpoint(base, row.ApiPath, query), Safe: true,
		Representation: filelistRepresentation, ConfigRevision: row.ConfigRevision,
		Budget:     outbound.Budget{Indexer: row.Key, Policy: policyOf(row)},
		BeforeSend: func(ctx context.Context) error { return s.recheckTest(ctx, row, secretID, secretVersion) },
	}
	response, err := s.client.Do(ctx, op, nil)
	if err != nil {
		return Capabilities{}, filelistExchangeError(err)
	}
	if _, err := parseFileListBody(response.Body); err != nil {
		return Capabilities{}, err
	}
	return filelistCapabilities(), nil
}

// FileListQuery runs one finite FileList search under the same durable
// ledger as the feed reads. One response is the whole query: there is no
// paging to follow and no second page to fetch.
func (s *Source) FileListQuery(ctx context.Context, id SourceID, q FileListFilter) (RSSResult, error) {
	row, err := s.filelistLoad(ctx, id)
	if err != nil {
		return RSSResult{}, err
	}
	if err := s.filelistUsable(ctx, row); err != nil {
		return RSSResult{}, err
	}
	query, err := filelistQuery(q)
	if err != nil {
		return RSSResult{}, err
	}
	label := filelistQueryLabel(q)
	return s.filelistRun(ctx, row, query, "interactive", label, nil, true)
}

// FileListRSS runs one bounded recent pass: the latest-torrents action.
func (s *Source) FileListRSS(ctx context.Context, id SourceID, storedMinutes int, park func(context.Context, func(context.Context) error) error) (RSSResult, error) {
	if _, enabled := RSSMinutes(storedMinutes); !enabled {
		return RSSResult{}, ErrSourceDisabled
	}
	row, err := s.filelistLoad(ctx, id)
	if err != nil {
		return RSSResult{}, err
	}
	if err := s.filelistUsable(ctx, row); err != nil {
		return RSSResult{}, err
	}
	query := url.Values{}
	query.Set("action", "latest-torrents")
	return s.filelistRun(ctx, row, query, "rss", "rss", park, false)
}

func filelistQueryLabel(q FileListFilter) string {
	switch {
	case strings.TrimSpace(q.Text) != "":
		return q.Text
	case strings.TrimSpace(q.IMDb) != "":
		return "filelist:imdb"
	default:
		return "filelist:filter"
	}
}

func (s *Source) filelistRun(ctx context.Context, row storedb.IndexerConfig, query url.Values, mode, label string, park func(context.Context, func(context.Context) error) error, interactive bool) (RSSResult, error) {
	credential, err := s.filelistCredential(ctx, row)
	if err != nil {
		return RSSResult{}, err
	}
	origin, _, base, err := originOf(row)
	if err != nil {
		return RSSResult{}, err
	}
	endpoint := filelistEndpoint(base, row.ApiPath, query)
	searchID, queryID, err := s.openSearch(ctx, row, mode, label)
	if err != nil {
		return RSSResult{}, err
	}
	secretID, secretVersion := s.secretVersion(ctx, row.Key)
	ledger := &ledger{source: s, searchID: searchID, queryID: queryID, sourceID: SourceID(row.ID),
		key: row.Key, configRevision: row.ConfigRevision, secretID: secretID, secretVersion: secretVersion}
	opName := "indexer.filelist.query"
	if mode == "rss" {
		opName = "indexer.filelist.rss"
	}
	op := outbound.Op{
		Name: opName, Target: &outbound.Target{ID: row.Key, Origin: origin, Private: privateHost(origin.Host), Credential: credential},
		Method: "GET", URL: endpoint, Safe: true,
		Representation: filelistRepresentation, ConfigRevision: row.ConfigRevision,
		Budget:     outbound.Budget{Indexer: row.Key, Policy: policyOf(row)},
		BeforeSend: ledger.beforeSend,
	}
	response, err := s.client.Do(ctx, op, park)
	if finishErr := ledger.finish(ctx, response, err); finishErr != nil && err == nil {
		err = finishErr
	}
	if err != nil {
		refusal := filelistExchangeError(err)
		if errors.Is(refusal, ErrFileListAuth) || errors.Is(refusal, ErrFileListQuota) {
			s.RecordFailure(ctx, SourceID(row.ID), reasonWord(refusal))
		}
		_ = s.closeRSSSearch(ctx, searchID, queryID, "unavailable", reasonWord(refusal), 0)
		return RSSResult{SearchID: searchID, State: "unavailable"}, refusal
	}
	rows, err := parseFileListBody(response.Body)
	if err != nil {
		s.RecordFailure(ctx, SourceID(row.ID), reasonWord(err))
		_ = s.closeRSSSearch(ctx, searchID, queryID, "unavailable", reasonWord(err), 0)
		return RSSResult{SearchID: searchID, State: "unavailable"}, err
	}
	items, skipped := admitFileListItems(rows, row.BaseUrl, row.Name)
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
