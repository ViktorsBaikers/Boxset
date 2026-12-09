package indexer

// The configured source's network surface: Test/caps, a one-shot Prowlarr pull,
// a bounded RSS pass and a finite search. Every exchange goes through the shared
// outbound client under the source's stored api policy; the server, not this
// owner, invokes the decision engine on the retained releases.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/redact"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
	"golang.org/x/text/encoding/charmap"
)

const (
	// rssDefaultMinutes is the recorded RSS sync interval when the stored setting
	// is absent, and rssMin/rssMax are its clamp: 1-9 becomes 10, <=0 disables.
	rssDefaultMinutes = 30
	rssMinMinutes     = 10
	rssMaxMinutes     = 500
	// rssFeedPage is the fixed page size of one RSS read, independent of the
	// configured sync interval.
	rssFeedPage = 100
	// maxPhysicalPerQuery is the recorded per-query attempt ceiling.
	maxPhysicalPerQuery = 3
	// pullPage is one Prowlarr answer's document cap, already inside the outbound
	// body cap; the extra check keeps a hostile answer from reaching the decoder.
	pullPage = 4 << 20
	// grabSelectionTTLSeconds bounds how long a completed interactive search's
	// releases stay selectable. A grab after it is release_expired, so the user
	// runs a targeted re-search instead of grabbing stale data.
	grabSelectionTTLSeconds = 3600
)

// RSSMinutes clamps one stored RSS sync interval. A value at or below zero
// disables the campaign; 1..9 becomes 10; above the maximum becomes the maximum.
func RSSMinutes(stored int) (minutes int, enabled bool) {
	if stored <= 0 {
		return 0, false
	}
	if stored < rssMinMinutes {
		return rssMinMinutes, true
	}
	if stored > rssMaxMinutes {
		return rssMaxMinutes, true
	}
	return stored, true
}

// RSSResult is one completed RSS observation.
type RSSResult struct {
	SearchID SearchID  `json:"searchId"`
	Releases []Release `json:"releases"`
	State    string    `json:"state"`
}

// PullRequest is one one-shot Prowlarr pull.
type PullRequest struct {
	BaseURL string
	APIKey  string
}

// PullResult names what one pull added and what it already knew.
type PullResult struct {
	Added   int       `json:"added"`
	Skipped int       `json:"skipped"`
	Sources []Indexer `json:"sources"`
}

// Test performs one caps exchange and records exactly what the source answered.
// A failed Test records failed and never changes the configuration to enabled.
func (s *Source) Test(ctx context.Context, id SourceID) (Capabilities, Status, error) {
	var row storedb.IndexerConfig
	if err := s.db.Read(ctx, func(tx *sql.Tx) error {
		loaded, err := storedb.New(tx).GetIndexer(ctx, int64(id))
		row = loaded
		return err
	}); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Capabilities{}, Status{}, ErrSourceNotFound
		}
		return Capabilities{}, Status{}, err
	}
	caps, err := s.test(ctx, row)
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

// test runs the caps exchange and returns the parsed capability value.
func (s *Source) test(ctx context.Context, row storedb.IndexerConfig) (Capabilities, error) {
	credential, err := s.credential(ctx, row)
	if err != nil {
		return Capabilities{}, fmt.Errorf("%w: %v", ErrTestFailed, err)
	}
	origin, _, base, err := originOf(row)
	if err != nil {
		return Capabilities{}, fmt.Errorf("%w: %v", ErrTestFailed, err)
	}
	endpoint := apiURL(base, row.ApiPath)
	query := endpoint.Query()
	query.Set("t", "caps")
	endpoint.RawQuery = query.Encode()
	secretID, secretVersion := s.secretVersion(ctx, row.Key)
	op := outbound.Op{
		Name: "indexer.caps", Target: &outbound.Target{ID: row.Key, Origin: origin, Private: privateHost(origin.Host), Credential: credential},
		Method: "GET", URL: endpoint, Safe: true, ConfigRevision: row.ConfigRevision,
		Budget:     outbound.Budget{Indexer: row.Key, Policy: policyOf(row)},
		BeforeSend: func(ctx context.Context) error { return s.recheckTest(ctx, row, secretID, secretVersion) },
	}
	response, err := s.client.Do(ctx, op, nil)
	if err != nil {
		return Capabilities{}, fmt.Errorf("%w: %v", ErrTestFailed, err)
	}
	return newznabCapabilities(row, response.Body)
}

// recordTest persists the capability and status atomically. A failed test
// records failed with a bounded reason and no capability.
func (s *Source) recordTest(ctx context.Context, row storedb.IndexerConfig, caps *Capabilities, testErr error) (Status, error) {
	var out Status
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		now := s.now().Unix()
		state, reason := "ok", ""
		revision := row.CapabilityRevision
		var lastTest sql.NullInt64
		if testErr != nil {
			state, reason = "failed", reasonWord(testErr)
		} else {
			revision++
			lastTest = sql.NullInt64{Int64: now, Valid: true}
			if _, err := tx.ExecContext(ctx, `UPDATE indexer_config SET capability_revision = ? WHERE id = ?`, revision, row.ID); err != nil {
				return err
			}
			payload, err := marshalCapabilityPayload(caps)
			if err != nil {
				return err
			}
			var page sql.NullInt64
			if caps.PageLimit != nil {
				page = sql.NullInt64{Int64: int64(*caps.PageLimit), Valid: true}
			}
			if err := q.UpsertIndexerCapability(ctx, storedb.UpsertIndexerCapabilityParams{
				SourceID: row.ID, Revision: revision, ConfigRevision: row.ConfigRevision,
				Protocol: caps.Protocol, Representation: caps.Representation, PageLimit: page,
				Payload: payload, TestedAt: now,
			}); err != nil {
				return err
			}
			caps.Revision = revision
		}
		if err := q.UpsertIndexerStatus(ctx, storedb.UpsertIndexerStatusParams{
			SourceID: row.ID, State: state, Reason: reason, ConfigRevision: row.ConfigRevision,
			CapabilityRevision: revision, LastTestAt: lastTest,
		}); err != nil {
			return err
		}
		status, err := q.GetIndexerStatus(ctx, row.ID)
		if err != nil {
			return err
		}
		out = statusOf(status)
		return nil
	})
	return out, err
}

// reasonWord is the bounded reason of one failed Test. It never carries the
// peer's text, a URL or a credential.
func reasonWord(err error) string {
	switch {
	case errors.Is(err, ErrProviderAuth):
		return "provider_auth"
	case errors.Is(err, ErrProviderBody):
		return "provider_body"
	case errors.Is(err, ErrProviderPartial):
		return "provider_partial"
	case errors.Is(err, ErrTestFailed):
		return "test_failed"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline"
	}
	var refusal *outbound.Error
	if errors.As(err, &refusal) {
		return refusal.Reason
	}
	return "test_failed"
}

// RSS runs one bounded RSS pass for a source. It reserves each physical exchange
// durably before it is sent, skips an item it cannot admit, and fails only this
// source when the document itself is malformed. park is the caller's attempt
// slot-releasing wait; nil runs the send directly.
func (s *Source) RSS(ctx context.Context, id SourceID, storedMinutes int, park func(context.Context, func(context.Context) error) error) (RSSResult, error) {
	if _, enabled := RSSMinutes(storedMinutes); !enabled {
		return RSSResult{}, ErrSourceDisabled
	}
	var row storedb.IndexerConfig
	if err := s.db.Read(ctx, func(tx *sql.Tx) error {
		loaded, err := storedb.New(tx).GetIndexer(ctx, int64(id))
		row = loaded
		return err
	}); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return RSSResult{}, ErrSourceNotFound
		}
		return RSSResult{}, err
	}
	if row.Enabled == 0 {
		return RSSResult{}, ErrSourceDisabled
	}
	var status storedb.IndexerStatus
	if err := s.db.Read(ctx, func(tx *sql.Tx) error {
		loaded, err := storedb.New(tx).GetIndexerStatus(ctx, row.ID)
		status = loaded
		return err
	}); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			// A source with no status row was never tested.
			return RSSResult{}, ErrSourceDisabled
		}
		return RSSResult{}, err
	}
	if !usable(row, status) {
		if status.State == "failed" {
			return RSSResult{}, ErrSourceUnhealthy
		}
		return RSSResult{}, ErrSourceDisabled
	}
	origin, _, base, err := originOf(row)
	if err != nil {
		return RSSResult{}, err
	}
	endpoint := newznabSearchQuery(apiURL(base, row.ApiPath), "", rssFeedPage)
	return s.runRead(ctx, row, origin, endpoint, "indexer.rss", park, false, func() (SearchID, QueryID, error) {
		return s.openSearch(ctx, row, "rss", "rss")
	})
}

// runRead performs one admitted source read: reserve, send, parse, persist and
// close the search. RSS and Search differ only in the endpoint they build and the
// search they open.
func (s *Source) runRead(ctx context.Context, row storedb.IndexerConfig, origin outbound.Origin, endpoint *url.URL, opName string, park func(context.Context, func(context.Context) error) error, interactive bool, open func() (SearchID, QueryID, error)) (RSSResult, error) {
	credential, err := s.credential(ctx, row)
	if err != nil {
		return RSSResult{}, err
	}
	searchID, queryID, err := open()
	if err != nil {
		return RSSResult{}, err
	}
	secretID, secretVersion := s.secretVersion(ctx, row.Key)
	ledger := &ledger{source: s, searchID: searchID, queryID: queryID, sourceID: SourceID(row.ID),
		key: row.Key, configRevision: row.ConfigRevision, secretID: secretID, secretVersion: secretVersion}
	op := outbound.Op{
		Name: opName, Target: &outbound.Target{ID: row.Key, Origin: origin, Private: privateHost(origin.Host), Credential: credential},
		Method: "GET", URL: endpoint, Safe: true, ConfigRevision: row.ConfigRevision,
		Budget:     outbound.Budget{Indexer: row.Key, Policy: policyOf(row)},
		BeforeSend: ledger.beforeSend,
	}
	response, err := s.client.Do(ctx, op, park)
	if finishErr := ledger.finish(ctx, response, err); finishErr != nil && err == nil {
		err = finishErr
	}
	if err != nil {
		_ = s.closeRSSSearch(ctx, searchID, queryID, "unavailable", "", 0)
		return RSSResult{SearchID: searchID, State: "unavailable"}, err
	}
	if refusal := newznabFeedRefusal(response.Body); refusal != nil {
		reason := reasonWord(refusal)
		s.RecordFailure(ctx, SourceID(row.ID), reason)
		_ = s.closeRSSSearch(ctx, searchID, queryID, "unavailable", reason, 0)
		return RSSResult{SearchID: searchID, State: "unavailable"}, refusal
	}
	items, skipped, err := parseFeed(response.Body)
	if err != nil {
		s.RecordFailure(ctx, SourceID(row.ID), "feed_malformed")
		_ = s.closeRSSSearch(ctx, searchID, queryID, "unavailable", "feed_malformed", 0)
		return RSSResult{SearchID: searchID, State: "unavailable"}, fmt.Errorf("%w: feed malformed", ErrTestFailed)
	}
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

// openSearch records the accepted search and its one query before any send. RSS
// and the finite search differ only in their mode and query text.
func (s *Source) openSearch(ctx context.Context, row storedb.IndexerConfig, mode, text string) (SearchID, QueryID, error) {
	searchMode, campaignKind, queryMode := "interactive", "search", "movie"
	if mode == "rss" {
		searchMode, campaignKind, queryMode = "rss", "rss", "rss"
	}
	var searchID, queryID int64
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		now := s.now().Unix()
		var err error
		searchID, err = q.InsertIndexerSearch(ctx, storedb.InsertIndexerSearchParams{
			SourceID: row.ID, Mode: searchMode, AcceptedAt: now, TotalQueries: 1,
		})
		if err != nil {
			return err
		}
		campaign, err := q.GetCampaign(ctx, storedb.GetCampaignParams{SourceID: row.ID, Kind: campaignKind})
		if errors.Is(err, sql.ErrNoRows) {
			campaignID, insertErr := q.InsertCampaign(ctx, storedb.InsertCampaignParams{SourceID: row.ID, Kind: campaignKind, CreatedAt: now, UpdatedAt: now})
			if insertErr != nil {
				return insertErr
			}
			campaign = storedb.IndexerCampaign{ID: campaignID, SourceID: row.ID, Kind: campaignKind, State: "idle", Revision: 1}
		} else if err != nil {
			return err
		}
		if err := markCampaign(ctx, tx, campaign.ID, "running", now); err != nil {
			return err
		}
		queryID, err = q.InsertIndexerQuery(ctx, storedb.InsertIndexerQueryParams{
			SearchID: searchID, CampaignID: sql.NullInt64{Int64: campaign.ID, Valid: true}, Mode: queryMode, Query: text,
		})
		return err
	})
	return SearchID(searchID), QueryID(queryID), err
}

// campaignState maps one search state to its campaign's durable state.
func campaignState(state string) string {
	switch state {
	case "complete":
		return "complete"
	case "unavailable":
		return "failed"
	default:
		return "running"
	}
}

// markCampaign records the campaign's current state beside its query.
func markCampaign(ctx context.Context, tx *sql.Tx, id int64, state string, now int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE indexer_campaign SET state = ?, updated_at = ?, revision = revision + 1 WHERE id = ?`,
		state, now, id)
	return err
}

// closeRSSSearch records the terminal state of the campaign and the number of
// retained results the query produced.
func (s *Source) closeRSSSearch(ctx context.Context, searchID SearchID, queryID QueryID, state, reason string, resultCount int) error {
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		row, err := q.GetIndexerSearch(ctx, int64(searchID))
		if err != nil {
			return err
		}
		completed := row.CompletedQueries
		if state == "complete" {
			completed = row.TotalQueries
		}
		if err := q.UpdateIndexerSearch(ctx, storedb.UpdateIndexerSearchParams{
			State: state, CompletedQueries: completed, TotalQueries: row.TotalQueries,
			PhysicalReserved: row.PhysicalReserved, PhysicalFinished: row.PhysicalFinished, ID: row.ID,
		}); err != nil {
			return err
		}
		if err := q.UpdateIndexerQuery(ctx, storedb.UpdateIndexerQueryParams{
			State: state, PhysicalUsed: row.PhysicalReserved, ResultCount: int64(resultCount), Reason: reason, ID: int64(queryID),
		}); err != nil {
			return err
		}
		query, err := q.GetIndexerQuery(ctx, int64(queryID))
		if err != nil {
			return err
		}
		if query.CampaignID.Valid {
			return markCampaign(ctx, tx, query.CampaignID.Int64, campaignState(state), s.now().Unix())
		}
		return nil
	})
}

// feedItem is one admitted RSS item. A missing title, link or unusable size makes
// the item skippable, never a document failure.
type feedItem struct {
	Title        string
	Link         string
	GUID         string
	PubDate      string
	Size         int64
	Seeders      int64
	SeedersKnown bool
	Peers        int64
	PeersKnown   bool
	Age          int64
	Languages    []string
	Flags        []string
	TMDBID       string
	IMDBID       string
	TVDBID       string
	Protocol     string
	Channel      string
	Magnet       string
	Torrent      TorrentFacts
}

// oneItem is the item shape decoded from its own item element.
type oneItem struct {
	Title     string `xml:"title"`
	Link      string `xml:"link"`
	GUID      string `xml:"guid"`
	PubDate   string `xml:"pubDate"`
	Enclosure struct {
		URL    string `xml:"url,attr"`
		Length string `xml:"length,attr"`
		Type   string `xml:"type,attr"`
	} `xml:"enclosure"`
	Attrs []struct {
		Name  string `xml:"name,attr"`
		Value string `xml:"value,attr"`
	} `xml:"attr"`
}

// Item bounds. A malformed or oversized item is skipped with a structured reason
// instead of failing the document or the batch.
const (
	maxItemTitleBytes = 4096
	maxItemLinkBytes  = 2048
)

// parseFeed parses one bounded RSS document. A malformed document is an error; a
// malformed, undecodable or oversized item is skipped with its recorded reason, so
// one hostile item never hides the good ones beside it.
func parseFeed(body string) ([]feedItem, []string, error) {
	cleaned, err := decodeFeed(body)
	if err != nil {
		return nil, nil, err
	}
	channel, blocks, err := splitFeed(cleaned)
	if err != nil {
		return nil, nil, err
	}
	items := make([]feedItem, 0, len(blocks))
	var skipped []string
	for _, block := range blocks {
		var item oneItem
		if err := xml.Unmarshal([]byte(block), &item); err != nil {
			skipped = append(skipped, "item_malformed")
			continue
		}
		// A control character the XML decoder cannot carry is replaced before the
		// item is read, so the item that carried it is the one skipped.
		if strings.ContainsRune(item.Title, '\uFFFD') || strings.ContainsRune(item.Link, '\uFFFD') {
			skipped = append(skipped, "item_malformed")
			continue
		}
		admitted, reason := admitItem(item, channel)
		if reason != "" {
			skipped = append(skipped, reason)
			continue
		}
		items = append(items, admitted)
	}
	return items, skipped, nil
}

// decodeFeed turns one wire body into UTF-8 XML text. A declared non-UTF-8
// encoding is decoded, the declaration is dropped and characters XML 1.0 cannot
// carry are replaced, so a hostile byte in one item cannot abort the document.
func decodeFeed(body string) (string, error) {
	encoding := ""
	trimmed := strings.TrimSpace(body)
	if strings.HasPrefix(trimmed, "<?xml") {
		if at := strings.Index(body, "?>"); at >= 0 {
			decl := strings.ToLower(body[:at])
			if i := strings.Index(decl, "encoding="); i >= 0 {
				rest := body[i+len("encoding="):]
				rest = strings.TrimLeft(rest, " \t\"'")
				if end := strings.IndexAny(rest, "\"' \t?"); end >= 0 {
					encoding = strings.ToLower(rest[:end])
				}
			}
			body = body[at+2:]
		}
	}
	switch encoding {
	case "iso-8859-1", "iso8859-1", "latin1", "latin-1":
		decoded, err := charmap.ISO8859_1.NewDecoder().Bytes([]byte(body))
		if err != nil {
			return "", err
		}
		body = string(decoded)
	case "windows-1252", "cp1252":
		decoded, err := charmap.Windows1252.NewDecoder().Bytes([]byte(body))
		if err != nil {
			return "", err
		}
		body = string(decoded)
	}
	var out strings.Builder
	out.Grow(len(body))
	for _, r := range body {
		if xmlRune(r) {
			out.WriteRune(r)
			continue
		}
		out.WriteRune('\uFFFD')
	}
	return out.String(), nil
}

// xmlRune reports whether r is a character XML 1.0 admits.
func xmlRune(r rune) bool {
	return r == 0x9 || r == 0xA || r == 0xD ||
		(r >= 0x20 && r <= 0xD7FF) ||
		(r >= 0xE000 && r <= 0xFFFD) ||
		(r >= 0x10000 && r <= 0x10FFFF)
}

// splitFeed reads the channel title and each item's own element. An item is
// bounded by its own tags, so a malformed item is isolated from the document.
func splitFeed(body string) (string, []string, error) {
	lower := strings.ToLower(body)
	start := strings.Index(lower, "<channel")
	if start < 0 {
		return "", nil, errors.New("feed: no channel")
	}
	end := strings.Index(lower[start:], "</channel>")
	if end < 0 {
		return "", nil, errors.New("feed: unclosed channel")
	}
	channelBody := body[start : start+end]
	head := channelBody
	if first := strings.Index(strings.ToLower(channelBody), "<item"); first >= 0 {
		head = channelBody[:first]
	}
	var doc struct {
		Title string `xml:"title"`
	}
	_ = xml.Unmarshal([]byte(head+"</channel>"), &doc)
	return doc.Title, itemBlocks(channelBody), nil
}

// itemBlocks returns each <item>...</item> element in document order. An item
// with no closing tag is returned to its end, where the decoder skips it.
func itemBlocks(channelBody string) []string {
	lower := strings.ToLower(channelBody)
	var out []string
	pos := 0
	for {
		start := strings.Index(lower[pos:], "<item")
		if start < 0 {
			return out
		}
		start += pos
		end := strings.Index(lower[start:], "</item>")
		if end < 0 {
			return append(out, channelBody[start:])
		}
		end += start + len("</item>")
		out = append(out, channelBody[start:end])
		pos = end
	}
}

// admitItem keeps one item only when it names a title and a destination inside
// the recorded bounds. The returned reason is empty when the item is admitted.
func admitItem(item oneItem, channel string) (feedItem, string) {
	title := strings.TrimSpace(item.Title)
	link := strings.TrimSpace(item.Link)
	if link == "" {
		link = strings.TrimSpace(item.Enclosure.URL)
	}
	if link == "" {
		link = torrentMagnet(item)
	}
	switch {
	case title == "" || link == "":
		return feedItem{}, "item_incomplete"
	case len(title) > maxItemTitleBytes:
		return feedItem{}, "item_title_too_long"
	case len(link) > maxItemLinkBytes:
		return feedItem{}, "item_link_too_long"
	}
	out := feedItem{Title: item.Title, Link: link, GUID: item.GUID, PubDate: item.PubDate, Channel: channel}
	out.Magnet = torrentMagnet(item)
	out.Torrent = torrentItemFacts(item)
	if size, err := strconv.ParseInt(item.Enclosure.Length, 10, 64); err == nil && size > 0 {
		out.Size = size
	}
	for _, attr := range item.Attrs {
		value := strings.TrimSpace(attr.Value)
		switch strings.ToLower(attr.Name) {
		case "size":
			if n, err := strconv.ParseInt(value, 10, 64); err == nil && n > 0 {
				out.Size = n
			}
		case "seeders":
			if n, err := strconv.ParseInt(value, 10, 64); err == nil {
				out.Seeders, out.SeedersKnown = n, true
			}
		case "peers":
			if n, err := strconv.ParseInt(value, 10, 64); err == nil {
				out.Peers, out.PeersKnown = n, true
			}
		case "language", "languages":
			out.Languages = splitTokens(value)
		case "indexerflags", "flags":
			out.Flags = splitTokens(value)
		case "age":
			if n, err := strconv.ParseInt(value, 10, 64); err == nil {
				out.Age = n
			}
		case "tmdbid":
			out.TMDBID = value
		case "imdbid":
			out.IMDBID = value
		case "tvdbid":
			out.TVDBID = value
		}
	}
	if strings.Contains(strings.ToLower(item.Enclosure.Type), "torrent") {
		out.Protocol = "torrent"
	}
	return out, ""
}

// persistReleases writes every admitted item as one canonical Release. The
// source/key relationship is unique, so a replayed pull adds no duplicate.
func (s *Source) persistReleases(ctx context.Context, row storedb.IndexerConfig, searchID SearchID, queryID QueryID, items []feedItem, interactive bool) ([]Release, error) {
	var out []Release
	// Two feed items can share one retained key. The source/key row is unique, so
	// the pass keeps one release per key and the refreshed body of the later item.
	byKey := make(map[string]int, len(items))
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		now := s.now().Unix()
		for position, item := range items {
			key := releaseKey(item)
			if key == "" {
				continue
			}
			existing, getErr := q.GetReleaseBySourceKey(ctx, storedb.GetReleaseBySourceKeyParams{SourceID: row.ID, Key: key})
			exists := getErr == nil
			if getErr != nil && !errors.Is(getErr, sql.ErrNoRows) {
				return getErr
			}
			// A replay reuses the artifact already bound to the retained release, so
			// it never leaves an orphan row behind.
			var artifact sql.NullInt64
			if exists {
				artifact = existing.ArtifactID
			}
			artifactKind, locator := "nzb", item.Link
			switch {
			case item.Magnet != "":
				artifactKind, locator = "magnet", item.Magnet
			case strings.HasPrefix(strings.ToLower(strings.TrimSpace(item.Link)), "magnet:"):
				artifactKind = "magnet"
			case item.Protocol == "torrent" || row.Kind == "torznab":
				artifactKind = "torrent"
			}
			if !artifact.Valid && locator != "" {
				artifactID, err := q.InsertReleaseArtifact(ctx, storedb.InsertReleaseArtifactParams{
					Kind: artifactKind, Staging: "unknown", Locator: artifactLocator(locator), CreatedAt: now,
				})
				if err != nil {
					return err
				}
				artifact = sql.NullInt64{Int64: artifactID, Valid: true}
			}
			release, err := s.buildRelease(ctx, q, row, item, key, searchID, queryID)
			if err != nil {
				return err
			}
			if artifact.Valid {
				release.Artifact = &ArtifactRef{ID: artifact.Int64, Kind: artifactKind, SizeBytes: release.SizeBytes}
			}
			if exists {
				// The source/key/search/query/revision binding is immutable; a replay
				// returns the retained ref and only refreshes the observed body.
				release.Ref = ReleaseRef{
					ID: ReleaseID(existing.ID), SourceID: SourceID(existing.SourceID),
					SearchID: SearchID(existing.SearchID.Int64), QueryID: QueryID(existing.QueryID.Int64),
					Key: existing.Key, Revision: existing.Revision,
				}
			} else {
				release.Ref = ReleaseRef{SourceID: SourceID(row.ID), SearchID: searchID, QueryID: queryID, Key: key, Revision: 1}
			}
			body, err := json.Marshal(release)
			if err != nil {
				return err
			}
			releaseID := existing.ID
			if !exists {
				releaseID, err = q.InsertRelease(ctx, storedb.InsertReleaseParams{
					SourceID: row.ID, SearchID: sql.NullInt64{Int64: int64(searchID), Valid: true},
					QueryID: sql.NullInt64{Int64: int64(queryID), Valid: true},
					Key:     key, Revision: 1, Protocol: release.Protocol, Name: release.Title,
					ArtifactID: artifact, Body: string(body), CreatedAt: now,
				})
				if err != nil {
					return err
				}
				release.Ref.ID = ReleaseID(releaseID)
				body, err = json.Marshal(release)
				if err != nil {
					return err
				}
			}
			if err := q.UpdateReleaseBody(ctx, storedb.UpdateReleaseBodyParams{
				Protocol: release.Protocol, Name: release.Title, ArtifactID: artifact,
				Body: string(body), ID: releaseID,
			}); err != nil {
				return err
			}
			if err := q.InsertReleaseSearchResult(ctx, storedb.InsertReleaseSearchResultParams{
				SearchID: int64(searchID), ReleaseID: releaseID, Position: int64(position),
			}); err != nil {
				return err
			}
			// A completed interactive search leaves its retained releases
			// selectable for a bounded time, so a later grab resolves the exact
			// search and revision instead of release_expired.
			if interactive {
				if err := q.InsertGrabSelection(ctx, storedb.InsertGrabSelectionParams{
					SearchID: int64(release.Ref.SearchID), ReleaseID: releaseID, ReleaseRevision: release.Ref.Revision,
					ConfigRevision: row.ConfigRevision, ExpiresAt: now + grabSelectionTTLSeconds,
					Revision: 1, CreatedAt: now,
				}); err != nil {
					return err
				}
			}
			if at, seen := byKey[key]; seen {
				out[at] = release
			} else {
				byKey[key] = len(out)
				out = append(out, release)
			}
		}
		return nil
	})
	return out, err
}

// buildRelease turns one admitted item into the canonical retained value under
// this source's exact binding and provenance.
func (s *Source) buildRelease(ctx context.Context, q *storedb.Queries, row storedb.IndexerConfig, item feedItem, key string, searchID SearchID, queryID QueryID) (Release, error) {
	protocol := item.Protocol
	if protocol == "" {
		if row.Kind == "torznab" {
			protocol = "torrent"
		} else {
			protocol = "usenet"
		}
	}
	var indexerName *string
	if channel := strings.TrimSpace(item.Channel); channel != "" {
		indexerName = &channel
	}
	identities := ProviderTitleIdentities{Source: "newznab"}
	if row.Kind == "torznab" {
		identities.Source = "torznab"
	}
	if item.TMDBID != "" {
		if id, err := strconv.ParseInt(item.TMDBID, 10, 64); err == nil && id > 0 {
			identities.Movie = &Fact[int64]{State: FactKnown, Value: id, Source: identities.Source}
		}
	}
	if item.IMDBID != "" {
		identities.IMDB = &Fact[string]{State: FactKnown, Value: item.IMDBID, Source: identities.Source}
	}
	if item.TVDBID != "" {
		if id, err := strconv.ParseInt(item.TVDBID, 10, 64); err == nil && id > 0 {
			identities.TVDB = &Fact[int64]{State: FactKnown, Value: id, Source: identities.Source}
		}
	}
	binding := SourceProfileBinding{IndexerID: row.Key, Profile: "movies", Revision: row.ConfigRevision}
	published := int64(0)
	if at := parsePubDate(item.PubDate); at > 0 {
		published = at
	}
	age := item.Age
	if age == 0 && published > 0 {
		now := time.Now
		if s.now != nil {
			now = s.now
		}
		if elapsed := now().UTC().Unix() - published; elapsed > 0 {
			age = elapsed / 86400
		}
	}
	priority := int(row.Priority)
	if priority < 1 {
		priority = 5
	}
	seeders, peers := UnknownFact[int64](), UnknownFact[int64]()
	if item.SeedersKnown {
		seeders = KnownFact(item.Seeders, identities.Source)
	}
	if item.PeersKnown {
		peers = KnownFact(item.Peers, identities.Source)
	}
	var torrent *TorrentFacts
	if protocol == "torrent" {
		facts := item.Torrent.withSource(identities.Source)
		torrent = &facts
	}
	return Release{
		Key: key, Title: item.Title, Protocol: protocol,
		IndexerName: indexerName, Binding: binding, ProviderIdentities: identities,
		IndexerFlags: item.Flags, Languages: item.Languages,
		SizeBytes: item.Size, Published: published,
		Seeders: seeders, Peers: peers, Torrent: torrent, IndexerPriority: priority, AgeDays: age,
	}, nil
}

// releaseKey is the stable key of one item: its guid when admitted, otherwise the
// link, never a configuration lookup. A value over the stored key bound is
// replaced by its digest, so two long values cannot collide by truncation.
func releaseKey(item feedItem) string {
	for _, candidate := range []string{item.GUID, item.Link} {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" {
			continue
		}
		if len(candidate) > 256 {
			return sha256Hex([]byte(candidate))
		}
		return candidate
	}
	return ""
}

// skipReason joins every distinct structured skip reason in document order,
// inside the retained reason column's bound.
func skipReason(skipped []string) string {
	seen := make(map[string]bool, len(skipped))
	var parts []string
	for _, reason := range skipped {
		if reason == "" || seen[reason] {
			continue
		}
		seen[reason] = true
		parts = append(parts, reason)
	}
	out := strings.Join(parts, ",")
	if len(out) > 64 {
		out = out[:64]
	}
	return out
}

// splitTokens admits at most 64 distinct bounded tokens from one attribute.
func splitTokens(value string) []string {
	var out []string
	seen := make(map[string]bool)
	for _, token := range strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == ' ' }) {
		if token == "" || len(token) > 64 || seen[token] {
			continue
		}
		seen[token] = true
		out = append(out, token)
		if len(out) == 64 {
			break
		}
	}
	return out
}

// parsePubDate admits an RFC1123 publication date as a UTC instant.
func parsePubDate(written string) int64 {
	for _, layout := range []string{time.RFC1123Z, time.RFC1123, time.RFC822Z, time.RFC822} {
		if at, err := time.Parse(layout, strings.TrimSpace(written)); err == nil {
			return at.UTC().Unix()
		}
	}
	return 0
}

// Search runs one finite source query. It is the same ledger as RSS, with the
// query's own text.
func (s *Source) Search(ctx context.Context, id SourceID, text string) (RSSResult, error) {
	if strings.TrimSpace(text) == "" {
		return RSSResult{}, errors.New("indexer: empty query")
	}
	var row storedb.IndexerConfig
	if err := s.db.Read(ctx, func(tx *sql.Tx) error {
		loaded, err := storedb.New(tx).GetIndexer(ctx, int64(id))
		row = loaded
		return err
	}); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return RSSResult{}, ErrSourceNotFound
		}
		return RSSResult{}, err
	}
	if row.Enabled == 0 {
		return RSSResult{}, ErrSourceDisabled
	}
	var status storedb.IndexerStatus
	if err := s.db.Read(ctx, func(tx *sql.Tx) error {
		loaded, err := storedb.New(tx).GetIndexerStatus(ctx, row.ID)
		status = loaded
		return err
	}); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			// A source with no status row was never tested.
			return RSSResult{}, ErrSourceDisabled
		}
		return RSSResult{}, err
	}
	if !usable(row, status) {
		if status.State == "failed" {
			return RSSResult{}, ErrSourceUnhealthy
		}
		return RSSResult{}, ErrSourceDisabled
	}
	// The requested mode is dispatched only when the stored capability answer did
	// not declare it unavailable. A Torznab query is a torrent text search, so it
	// is gated by the advertised text mode, never inherited Usenet movie semantics
	// (or the reverse). A missing or stale answer stays unknown.
	mode := "movie"
	if row.Kind == "torznab" {
		mode = "text"
	}
	state, err := s.storedModeState(ctx, row, mode)
	if err != nil {
		return RSSResult{}, err
	}
	if state == "unsupported" {
		return RSSResult{}, ErrCapabilityUnsupported
	}
	origin, _, base, err := originOf(row)
	if err != nil {
		return RSSResult{}, err
	}
	endpoint := newznabSearchQuery(apiURL(base, row.ApiPath), text, 0)
	// A finite search runs its send directly: only a caller that owns an attempt
	// can hand a slot back while the send waits.
	return s.runRead(ctx, row, origin, endpoint, "indexer.search", nil, true, func() (SearchID, QueryID, error) {
		return s.openSearch(ctx, row, "interactive", text)
	})
}

// storedModeState returns the declared state of one search mode from the stored
// capability snapshot. An absent snapshot, a snapshot of another configuration
// and a mode the provider did not mention are all unknown.
func (s *Source) storedModeState(ctx context.Context, row storedb.IndexerConfig, mode string) (string, error) {
	var payload string
	var configRevision int64
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		caps, err := storedb.New(tx).GetIndexerCapability(ctx, row.ID)
		payload, configRevision = caps.Payload, caps.ConfigRevision
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if configRevision != row.ConfigRevision {
		return "", nil
	}
	var caps Capabilities
	if err := json.Unmarshal([]byte(payload), &caps); err != nil {
		return "", nil
	}
	for _, candidate := range caps.SearchModes {
		if candidate.Mode == mode {
			return candidate.State, nil
		}
	}
	return "", nil
}

// Pull imports indexer definitions from one Prowlarr instance. It is one-shot:
// a replayed pull skips every source it already holds and adds no duplicate.
func (s *Source) Pull(ctx context.Context, in PullRequest) (PullResult, error) {
	if in.BaseURL == "" || in.APIKey == "" {
		return PullResult{}, ErrPullFailed
	}
	parsed, err := url.Parse(strings.TrimRight(in.BaseURL, "/"))
	if err != nil || parsed.Host == "" {
		return PullResult{}, ErrPullFailed
	}
	origin, _, _, err := originOf(storedb.IndexerConfig{BaseUrl: in.BaseURL})
	if err != nil {
		return PullResult{}, ErrPullFailed
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/") + "/api/v1/indexer"
	apiKey := []byte(in.APIKey)
	op := outbound.Op{
		Name: "indexer.pull", Target: &outbound.Target{ID: "prowlarr", Origin: origin, Private: privateHost(origin.Host), Credential: &outbound.Credential{
			Header: "X-Api-Key", Value: func(context.Context) ([]byte, error) { return apiKey, nil },
		}},
		Method: "GET", URL: parsed, Safe: true,
	}
	response, err := s.client.Do(ctx, op, nil)
	if err != nil {
		return PullResult{}, fmt.Errorf("%w: %v", ErrPullFailed, err)
	}
	if len(response.Body) > pullPage {
		return PullResult{}, ErrPullFailed
	}
	var rows []prowlarrIndexer
	if err := json.Unmarshal([]byte(response.Body), &rows); err != nil {
		return PullResult{}, fmt.Errorf("%w: indexers malformed", ErrPullFailed)
	}
	result := PullResult{}
	for _, row := range rows {
		kind := strings.ToLower(row.Implementation)
		if kind != "newznab" && kind != "torznab" {
			continue
		}
		baseURL := row.field("baseUrl")
		apiPath := row.field("apiPath")
		apiKey := row.field("apiKey")
		if baseURL == "" || apiKey == "" {
			continue
		}
		key := pullKey(row.Name, baseURL)
		if _, err := s.GetByKey(ctx, key); err == nil {
			result.Skipped++
			continue
		} else if !errors.Is(err, ErrSourceNotFound) {
			return result, err
		}
		saved, err := s.Save(ctx, SaveInput{
			Key: key, Name: row.Name, Kind: kind, BaseURL: baseURL, APIPath: apiPath, APIKey: apiKey,
			Enabled: false, APILimit: 1, APIWindowSeconds: 60, GrabLimit: 1, GrabWindowSeconds: 60,
		})
		if err != nil {
			return result, err
		}
		result.Added++
		result.Sources = append(result.Sources, saved)
	}
	return result, nil
}

// GetByKey returns one source by its stable key.
func (s *Source) GetByKey(ctx context.Context, key string) (Indexer, error) {
	var out Indexer
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		row, err := storedb.New(tx).GetIndexerByKey(ctx, key)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrSourceNotFound
		}
		if err != nil {
			return err
		}
		out, err = s.view(ctx, tx, row)
		return err
	})
	return out, err
}

// prowlarrIndexer is the admitted subset of one Prowlarr indexer row.
type prowlarrIndexer struct {
	Name           string `json:"name"`
	Implementation string `json:"implementation"`
	Fields         []struct {
		Name  string `json:"name"`
		Value any    `json:"value"`
	} `json:"fields"`
}

func (p prowlarrIndexer) field(name string) string {
	for _, field := range p.Fields {
		if strings.EqualFold(field.Name, name) {
			switch value := field.Value.(type) {
			case string:
				return value
			case float64:
				return strconv.FormatInt(int64(value), 10)
			}
		}
	}
	return ""
}

// pullKey is one imported source's stable key, independent of a later rename.
func pullKey(name, baseURL string) string {
	slug := strings.ToLower(strings.TrimSpace(name))
	replacer := strings.NewReplacer(" ", "-", "/", "-", "\\", "-", ":", "-")
	slug = replacer.Replace(slug)
	if len(slug) > 96 {
		slug = slug[:96]
	}
	sum := 0
	for _, r := range baseURL {
		sum = (sum*31 + int(r)) & 0xffffffff
	}
	return fmt.Sprintf("%s-%08x", slug, sum)
}

// privateHost reports whether a configured host is a private or loopback literal
// (carrier-grade NAT included) or a single-label LAN name, which the outbound
// client may admit for it.
func privateHost(host string) bool {
	if host == "localhost" {
		return true
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast() || cgnatPrefix.Contains(addr)
	}
	return !strings.Contains(host, ".")
}

// cgnatPrefix is the carrier-grade NAT range, which is global unicast by Go's
// classification but never a public fetch origin.
var cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")

// ledger is one query's durable physical-attempt accounting.
type ledger struct {
	source         *Source
	searchID       SearchID
	queryID        QueryID
	sourceID       SourceID
	key            string
	configRevision int64
	secretID       int64
	secretVersion  int64
	ordinal        atomic.Int64
}

// beforeSend reserves the next physical exchange before the client sends it. A
// fourth exchange is refused; a failure to record the reservation sends nothing.
func (l *ledger) beforeSend(ctx context.Context) error {
	ordinal := l.ordinal.Add(1) - 1
	if ordinal >= maxPhysicalPerQuery {
		return &outbound.Error{Reason: outbound.ReasonBudgetExhausted, Params: map[string]string{"limit": "physical_attempts", "max": strconv.Itoa(maxPhysicalPerQuery)}}
	}
	if refusal := l.current(ctx); refusal != nil {
		return refusal
	}
	return l.source.db.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		if _, err := q.InsertPhysicalAttempt(ctx, storedb.InsertPhysicalAttemptParams{
			QueryID: int64(l.queryID), RetryOrdinal: ordinal, ReservedAt: l.source.now().Unix(),
		}); err != nil {
			return err
		}
		row, err := q.GetIndexerSearch(ctx, int64(l.searchID))
		if err != nil {
			return err
		}
		return q.UpdateIndexerSearch(ctx, storedb.UpdateIndexerSearchParams{
			State: "running", CompletedQueries: row.CompletedQueries, TotalQueries: row.TotalQueries,
			PhysicalReserved: row.PhysicalReserved + 1, PhysicalFinished: row.PhysicalFinished, ID: row.ID,
		})
	})
}

// current re-reads the row, health and secret revision this send was planned
// under. A changed, disabled or unhealthy source refuses before any write.
func (l *ledger) current(ctx context.Context) error {
	var refusal error
	err := l.source.db.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		row, err := q.GetIndexer(ctx, int64(l.sourceID))
		if err != nil {
			refusal = &outbound.Error{Reason: outbound.ReasonPolicyConflict, Params: map[string]string{"policy": "source", "detail": "missing"}}
			return nil
		}
		status, err := q.GetIndexerStatus(ctx, row.ID)
		switch {
		case row.Key != l.key:
			refusal = &outbound.Error{Reason: outbound.ReasonPolicyConflict, Params: map[string]string{"policy": "source", "detail": "key_changed"}}
		case row.ConfigRevision != l.configRevision:
			refusal = &outbound.Error{Reason: outbound.ReasonPolicyConflict, Params: map[string]string{"policy": "source", "detail": "revision_changed"}}
		case row.Enabled == 0:
			refusal = &outbound.Error{Reason: outbound.ReasonPolicyConflict, Params: map[string]string{"policy": "source", "detail": "disabled"}}
		case err != nil || status.State != "ok" || status.ConfigRevision != row.ConfigRevision:
			refusal = &outbound.Error{Reason: outbound.ReasonPolicyConflict, Params: map[string]string{"policy": "source", "detail": "unhealthy"}}
		case row.SecretID != l.secretID:
			refusal = &outbound.Error{Reason: outbound.ReasonPolicyConflict, Params: map[string]string{"policy": "secret", "detail": "changed"}}
		default:
			var id, version int64
			secretErr := tx.QueryRowContext(ctx, `SELECT id, version FROM secret WHERE purpose = ? AND is_current = 1`,
				Purpose(row.Key)).Scan(&id, &version)
			if secretErr != nil || id != l.secretID || version != l.secretVersion {
				refusal = &outbound.Error{Reason: outbound.ReasonPolicyConflict, Params: map[string]string{"policy": "secret", "detail": "revision_changed"}}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return refusal
}

// secretVersion reads the retained secret identity a send was planned under.
func (s *Source) secretVersion(ctx context.Context, key string) (int64, int64) {
	var id, version int64
	_ = s.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT id, version FROM secret WHERE purpose = ? AND is_current = 1`, Purpose(key)).Scan(&id, &version)
	})
	return id, version
}

// recheckTest refuses a caps exchange the current row, status or secret revision
// no longer describes. A Test of a disabled or failed source is still allowed,
// so it checks only that the planned origin and credential are current.
func (s *Source) recheckTest(ctx context.Context, planned storedb.IndexerConfig, secretID, secretVersion int64) error {
	var refusal error
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		row, err := q.GetIndexer(ctx, planned.ID)
		if err != nil {
			refusal = &outbound.Error{Reason: outbound.ReasonPolicyConflict, Params: map[string]string{"policy": "source", "detail": "missing"}}
			return nil
		}
		if _, err := q.GetIndexerStatus(ctx, row.ID); err != nil && !errors.Is(err, sql.ErrNoRows) {
			// A source that was never tested has no status row yet; the Test is
			// what records the first one. Any other read failure refuses.
			refusal = &outbound.Error{Reason: outbound.ReasonPolicyConflict, Params: map[string]string{"policy": "source", "detail": "status_unreadable"}}
			return nil
		}
		switch {
		case row.Key != planned.Key:
			refusal = &outbound.Error{Reason: outbound.ReasonPolicyConflict, Params: map[string]string{"policy": "source", "detail": "key_changed"}}
		case row.ConfigRevision != planned.ConfigRevision:
			refusal = &outbound.Error{Reason: outbound.ReasonPolicyConflict, Params: map[string]string{"policy": "source", "detail": "revision_changed"}}
		case row.SecretID != secretID:
			refusal = &outbound.Error{Reason: outbound.ReasonPolicyConflict, Params: map[string]string{"policy": "secret", "detail": "changed"}}
		default:
			var id, version int64
			if err := tx.QueryRowContext(ctx, `SELECT id, version FROM secret WHERE purpose = ? AND is_current = 1`,
				Purpose(row.Key)).Scan(&id, &version); err != nil || id != secretID || version != secretVersion {
				refusal = &outbound.Error{Reason: outbound.ReasonPolicyConflict, Params: map[string]string{"policy": "secret", "detail": "revision_changed"}}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return refusal
}

// finish marks the last reserved attempt with its outcome.
func (l *ledger) finish(ctx context.Context, response outbound.Response, callErr error) error {
	ordinal := l.ordinal.Load() - 1
	if ordinal < 0 {
		return nil
	}
	return l.source.db.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		attempts, err := q.ListPhysicalAttempts(ctx, int64(l.queryID))
		if err != nil {
			return err
		}
		finished := int64(0)
		for _, attempt := range attempts {
			var state, outcome string
			var digest sql.NullString
			switch {
			case attempt.RetryOrdinal < ordinal && attempt.State == "reserved":
				// An earlier exchange was retried, so it did not succeed.
				state, outcome = "failed", "retry"
			case attempt.RetryOrdinal == ordinal:
				state, outcome = "succeeded", "ok"
				if callErr != nil {
					state = "failed"
					outcome = reasonWord(callErr)
				} else {
					digest = sql.NullString{String: sha256Hex([]byte(response.Body)), Valid: true}
				}
			default:
				continue
			}
			if err := q.FinishPhysicalAttempt(ctx, storedb.FinishPhysicalAttemptParams{
				State: state, SentAt: sql.NullInt64{Int64: l.source.now().Unix(), Valid: true},
				FinishedAt: sql.NullInt64{Int64: l.source.now().Unix(), Valid: true},
				Outcome:    outcome, ResponseDigest: digest, ID: attempt.ID,
			}); err != nil {
				return err
			}
			finished++
		}
		// A send the source refused reserved nothing, so it is not a finished
		// physical exchange and never advances the finished count. A retried
		// exchange did finish, so every row this call closed counts.
		if finished == 0 {
			return nil
		}
		row, err := q.GetIndexerSearch(ctx, int64(l.searchID))
		if err != nil {
			return err
		}
		return q.UpdateIndexerSearch(ctx, storedb.UpdateIndexerSearchParams{
			State: row.State, CompletedQueries: row.CompletedQueries, TotalQueries: row.TotalQueries,
			PhysicalReserved: row.PhysicalReserved, PhysicalFinished: row.PhysicalFinished + finished, ID: row.ID,
		})
	})
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Artifact errors. A fetch that cannot name an admitted artifact, whose locator
// is not a fetchable URL, or whose answer redirects away from a magnet sends no
// hand-off to any client.
var (
	ErrArtifactUnavailable  = errors.New("indexer: artifact_unavailable")
	ErrArtifactInvalid      = errors.New("indexer: artifact_invalid")
	ErrArtifactRedirect     = errors.New("indexer: artifact_redirect_denied")
	ErrReleaseRevisionGone  = errors.New("indexer: release_revision_gone")
	ErrArtifactSinkRequired = errors.New("indexer: artifact_sink_required")
)

// ArtifactFetch is the small result a streamed artifact read returns. Magnet is
// the admitted redirect target; an empty value means the caller's sink consumed
// the complete document.
type ArtifactFetch struct {
	Magnet string `json:"magnet,omitempty"`
}

// FetchArtifact streams one retained release's artifact through the shared
// outbound client into sink. The source sends under its stored grab allowance.
// A redirect is never followed: a magnet Location is returned for the client's
// recorded capability, and any other redirect is refused before a second origin
// is contacted. A validated sink saw the complete document before this returns.
func (s *Source) FetchArtifact(ctx context.Context, id ReleaseID, revision int64, sink *outbound.BodySink) (ArtifactFetch, error) {
	var release storedb.ReleaseCache
	var artifact storedb.ReleaseArtifact
	var row storedb.IndexerConfig
	if err := s.db.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		var err error
		release, err = q.GetRelease(ctx, int64(id))
		if err != nil {
			return err
		}
		if release.Revision != revision {
			return ErrReleaseRevisionGone
		}
		artifact, err = q.GetReleaseArtifactForRelease(ctx, int64(id))
		if err != nil {
			return err
		}
		row, err = q.GetIndexer(ctx, release.SourceID)
		if err != nil {
			return err
		}
		return nil
	}); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ArtifactFetch{}, ErrArtifactUnavailable
		}
		return ArtifactFetch{}, err
	}
	locator := strings.TrimSpace(artifact.Locator)
	if artifact.Kind == "magnet" || strings.HasPrefix(strings.ToLower(locator), "magnet:") {
		if locator == "" {
			return ArtifactFetch{}, ErrArtifactUnavailable
		}
		return ArtifactFetch{Magnet: locator}, nil
	}
	if sink == nil || sink.Consume == nil || sink.MaxDecodedBytes < 1 {
		return ArtifactFetch{}, ErrArtifactSinkRequired
	}
	if locator == "" {
		return ArtifactFetch{}, ErrArtifactUnavailable
	}
	target, err := url.Parse(locator)
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" {
		return ArtifactFetch{}, ErrArtifactInvalid
	}
	locOrigin, err := originOfURL(target)
	if err != nil {
		return ArtifactFetch{}, ErrArtifactInvalid
	}
	sourceOrigin, _, _, err := originOf(row)
	if err != nil {
		return ArtifactFetch{}, err
	}
	// A feed-provided locator never becomes an approved private origin. Only the
	// configured source origin may be a LAN address; every other fetch origin
	// must be public unicast before any request is built.
	if locOrigin != sourceOrigin && privateHost(locOrigin.Host) {
		return ArtifactFetch{}, ErrArtifactInvalid
	}
	var credential *outbound.Credential
	if locOrigin == sourceOrigin {
		// The stored key travels only to the configured source origin. A download
		// link on any other host receives no credential.
		credential, err = s.credential(ctx, row)
		if err != nil {
			return ArtifactFetch{}, err
		}
	}
	secretID, secretVersion := s.secretVersion(ctx, row.Key)
	op := outbound.Op{
		Name: "indexer.grab", Target: &outbound.Target{ID: row.Key, Origin: locOrigin, Private: locOrigin == sourceOrigin && privateHost(locOrigin.Host), Credential: credential},
		Method: http.MethodGet, URL: target, Safe: true, ConfigRevision: row.ConfigRevision,
		Budget:       outbound.Budget{Indexer: row.Key, Policy: grabPolicyOf(row)},
		ResponseBody: sink,
		BeforeSend: func(ctx context.Context) error {
			return s.recheckTest(ctx, row, secretID, secretVersion)
		},
	}
	response, err := s.client.Do(ctx, op, nil)
	if err != nil {
		return ArtifactFetch{}, err
	}
	switch {
	case response.Status >= 200 && response.Status < 300:
		return ArtifactFetch{}, nil
	case isRedirectStatus(response.Status):
		location := strings.TrimSpace(response.Header.Get("Location"))
		if strings.HasPrefix(strings.ToLower(location), "magnet:") {
			return ArtifactFetch{Magnet: location}, nil
		}
		return ArtifactFetch{}, ErrArtifactRedirect
	default:
		return ArtifactFetch{}, ErrArtifactUnavailable
	}
}

// grabPolicyOf is the configured grab allowance one artifact read charges.
func grabPolicyOf(row storedb.IndexerConfig) *outbound.Policy {
	return &outbound.Policy{
		Kind: outbound.BudgetGrab, Limit: uint32(row.GrabLimit),
		WindowSeconds: uint32(row.GrabWindowS), Revision: row.ConfigRevision,
	}
}

func isRedirectStatus(status int) bool {
	switch status {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return true
	}
	return false
}

// originOfURL parses one locator into its approved origin. Credentials are
// scoped by comparing the origin, never by a host suffix.
func originOfURL(target *url.URL) (outbound.Origin, error) {
	if target == nil || target.Hostname() == "" {
		return outbound.Origin{}, ErrArtifactInvalid
	}
	port := 443
	if target.Scheme == "http" {
		port = 80
	}
	if written := target.Port(); written != "" {
		var n int
		if _, err := fmt.Sscanf(written, "%d", &n); err != nil {
			return outbound.Origin{}, ErrArtifactInvalid
		}
		port = n
	}
	return outbound.Origin{Scheme: target.Scheme, Host: target.Hostname(), Port: port}, nil
}

// artifactLocator is the fetchable artifact location retained beside a release.
// A query credential is stripped here: the stored API key is attached only at
// the source origin by the outbound call, and a raw link carrying its own key is
// never persisted.
func artifactLocator(link string) string {
	link = strings.TrimSpace(link)
	if link == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(link), "magnet:") {
		if len(link) <= 1024 {
			return link
		}
		return ""
	}
	parsed, err := url.Parse(link)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return ""
	}
	// A locator's userinfo is a credential the feed embedded; it is never stored.
	parsed.User = nil
	query := parsed.Query()
	for name := range query {
		switch strings.ToLower(name) {
		case "apikey", "api_key", "key", "token", "passkey", "auth", "password":
			query.Del(name)
		default:
			// The shared redactor names every credential-bearing parameter, so a
			// refresh/access token never becomes a retained locator.
			if redact.SecretKey(name) {
				query.Del(name)
			}
		}
	}
	parsed.RawQuery = query.Encode()
	out := parsed.String()
	if len(out) > 1024 {
		return ""
	}
	return out
}
