package lists

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/ViktorsBaikers/Boxset/internal/outbound"
)

const (
	maxPages = 200
	maxItems = 50000
)

// rawItem is one validated snapshot entry before identity reconciliation.
type rawItem struct {
	ExternalID   string
	CanonicalKey string // producer-resolved, or derived ext:<kind>:<id>
}

// Outcome is the recorded result of one fetch. Generation is set only
// when a complete snapshot activated; every other status leaves the
// active generation, its needs and every file link untouched.
type Outcome struct {
	SourceID      int64
	Status        string
	Reason        string
	Generation    int64
	MemberCount   int
	ExcludedCount int
	ReviewCount   int
	EchoCount     int
	RetiredCount  int
	At            string
}

// fetchPage is one parsed page plus its pagination claims.
type fetchPage struct {
	items        []rawItem
	page         int
	totalPages   int
	totalResults int // 0 when the source makes no claim
}

func (s *Service) recordLocked(out Outcome) Outcome {
	if s.outcomes == nil {
		s.outcomes = map[int64]Outcome{}
	}
	s.outcomes[out.SourceID] = out
	return out
}

// LastOutcome returns the recorded outcome for one source.
func (s *Service) LastOutcome(sourceID int64) (Outcome, bool, error) {
	if err := s.ready(); err != nil {
		return Outcome{}, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()
	out, ok := s.outcomes[sourceID]
	return out, ok, nil
}

// Refresh fetches one complete snapshot from one source and activates
// it only when complete. Handled states return the outcome with a nil
// error; only validation and custody failures are errors. A failed or
// partial fetch is never absence evidence and retires nothing.
func (s *Service) Refresh(ctx context.Context, sourceID int64) (Outcome, error) {
	if err := s.ready(); err != nil {
		return Outcome{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()
	src, ok := s.sources[sourceID]
	if !ok {
		return Outcome{}, ErrNotFound
	}
	at := s.now()
	out := Outcome{SourceID: sourceID, At: at.Format("2006-01-02T15:04:05Z07:00")}
	fail := func(status, reason string) (Outcome, error) {
		out.Status, out.Reason = status, reason
		return s.recordLocked(out), nil
	}
	if !src.enabled {
		return fail(StatusUnavailable, ReasonUnavailable)
	}
	items, status, reason := s.fetchAll(ctx, src)
	if status != "" {
		return fail(status, reason)
	}
	if len(items) == 0 {
		gen, _, _, _ := s.activateLocked(src, nil, at)
		out.Generation = gen
		out.Status, out.Reason = StatusCompleteEmpty, ReasonCompleteEmpty
	} else {
		gen, excluded, reviews, echoes := s.activateLocked(src, items, at)
		out.Generation = gen
		out.Status, out.Reason = StatusComplete, ReasonComplete
		out.ExcludedCount, out.ReviewCount, out.EchoCount = excluded, reviews, echoes
		if reviews > 0 {
			out.Reason = ReasonReviewWithheld
		}
	}
	out.MemberCount = len(s.gens[sourceID][len(s.gens[sourceID])-1].Members)
	out.RetiredCount = len(s.retireLocked(src, out.Generation, at))
	return s.recordLocked(out), nil
}

// fetchAll pages one source to completion. status is empty only when a
// complete snapshot was collected; a first-page failure keeps its own
// classification and a later-page failure is always partial (a timeout
// on page N is not an empty tail).
func (s *Service) fetchAll(ctx context.Context, src *source) ([]rawItem, string, string) {
	var all []rawItem
	totalResults := 0
	for page := 1; page <= maxPages; page++ {
		fp, status, reason := s.fetchPage(ctx, src, page)
		switch {
		case status != "" && page == 1:
			return nil, status, reason
		case status != "":
			return nil, StatusPartial, ReasonPageFailed
		case fp.page != page && page > 1:
			return nil, StatusPartial, ReasonPageFailed
		}
		all = append(all, fp.items...)
		if len(all) > maxItems {
			return nil, StatusPartial, ReasonBoundExceeded
		}
		if fp.totalResults > 0 {
			totalResults = fp.totalResults
		}
		if page >= fp.totalPages {
			if totalResults > 0 && len(all) != totalResults {
				return nil, StatusPartial, ReasonCountMismatch
			}
			return all, "", ""
		}
	}
	return nil, StatusPartial, ReasonBoundExceeded
}

func (s *Service) fetchPage(ctx context.Context, src *source, page int) (fetchPage, string, string) {
	info, _ := kindByID(src.kind)
	token, err := s.tokenOf(src)
	if err != nil {
		return fetchPage{}, StatusUnavailable, ReasonUnavailable
	}
	origin, base, err := originOf(src.baseURL)
	if err != nil {
		return fetchPage{}, StatusUnavailable, ReasonUnavailable
	}
	cred := (*outbound.Credential)(nil)
	if token != "" {
		if src.kind == KindPlexWatchlist {
			cred = &outbound.Credential{Header: "X-Plex-Token", Value: func(context.Context) ([]byte, error) { return []byte(token), nil }}
		} else {
			cred = &outbound.Credential{Header: "Authorization", Value: func(context.Context) ([]byte, error) { return []byte("Bearer " + token), nil }}
		}
	}
	target := &outbound.Target{ID: "lists." + strconv.FormatInt(src.id, 10), Origin: origin, Private: true, Credential: cred}
	path := strings.ReplaceAll(info.Path, "{ref}", url.PathEscape(src.ref))
	u := *base
	u.Path = strings.TrimRight(base.Path, "/") + path
	u.RawPath = ""
	q := u.Query()
	if info.Paginated && page > 1 {
		q.Set("page", strconv.Itoa(page))
	}
	u.RawQuery = q.Encode()
	op := outbound.Op{Name: "lists.fetch", Target: target, Method: http.MethodGet, URL: &u, Safe: true,
		Representation: src.kind + ":" + src.ref}
	resp, err := s.HTTP.Do(ctx, op, nil)
	if err != nil {
		var oe *outbound.Error
		if errors.As(err, &oe) && oe.Reason == outbound.ReasonAuthFailed {
			return fetchPage{}, StatusAuthFailed, ReasonAuthFailed
		}
		return fetchPage{}, StatusUnavailable, ReasonUnavailable
	}
	switch {
	case resp.Status == http.StatusUnauthorized || resp.Status == http.StatusForbidden:
		return fetchPage{}, StatusAuthFailed, ReasonAuthFailed
	case resp.Status < 200 || resp.Status > 299:
		return fetchPage{}, StatusUnavailable, ReasonUnavailable
	}
	fp, ok := parsePage(src.kind, resp.Body)
	if !ok {
		return fetchPage{}, StatusMalformed, ReasonMalformed
	}
	if fp.page < 1 {
		fp.page = page
	}
	if fp.totalPages < 1 {
		fp.totalPages = 1
	}
	for _, it := range fp.items {
		if it.ExternalID == "" {
			return fetchPage{}, StatusMalformed, ReasonInvalidItem
		}
	}
	return fp, "", ""
}

// parsePage reads the shapes wave-one sources actually return: a JSON
// array, a JSON envelope carrying an items array plus pagination
// claims, or an RSS channel of items.
func parsePage(kind, body string) (fetchPage, bool) {
	trimmed := strings.TrimSpace(body)
	if trimmed == "" {
		return fetchPage{}, false
	}
	if strings.HasPrefix(trimmed, "<") {
		return parseRSS(trimmed)
	}
	var env map[string]any
	if err := json.Unmarshal([]byte(trimmed), &env); err == nil {
		var list []any
		for _, key := range []string{"results", "items", "list", "data", "members", "entries"} {
			if v, ok := env[key].([]any); ok {
				list = v
				break
			}
		}
		if list == nil {
			// A single object is malformed as a snapshot page.
			return fetchPage{}, false
		}
		fp := fetchPage{page: intClaim(env, "page"), totalPages: intClaim(env, "total_pages", "pages"),
			totalResults: intClaim(env, "total_results", "totalItems", "count")}
		for _, raw := range list {
			m, ok := raw.(map[string]any)
			if !ok {
				return fetchPage{}, false
			}
			it, ok := itemOf(kind, m)
			if !ok {
				return fetchPage{}, false
			}
			fp.items = append(fp.items, it)
		}
		return fp, true
	}
	var arr []any
	if err := json.Unmarshal([]byte(trimmed), &arr); err != nil {
		return fetchPage{}, false
	}
	fp := fetchPage{page: 1, totalPages: 1}
	for _, raw := range arr {
		m, ok := raw.(map[string]any)
		if !ok {
			return fetchPage{}, false
		}
		it, ok := itemOf(kind, m)
		if !ok {
			return fetchPage{}, false
		}
		fp.items = append(fp.items, it)
	}
	return fp, true
}

type rssDoc struct {
	Channel struct {
		Items []struct {
			GUID  string `xml:"guid"`
			Link  string `xml:"link"`
			Title string `xml:"title"`
		} `xml:"item"`
	} `xml:"channel"`
}

func parseRSS(body string) (fetchPage, bool) {
	var doc rssDoc
	if err := xml.Unmarshal([]byte(body), &doc); err != nil {
		return fetchPage{}, false
	}
	fp := fetchPage{page: 1, totalPages: 1}
	for _, it := range doc.Channel.Items {
		ext := strings.TrimSpace(it.GUID)
		if ext == "" {
			ext = strings.TrimSpace(it.Link)
		}
		fp.items = append(fp.items, rawItem{ExternalID: ext, CanonicalKey: "ext:rss_feed:" + ext})
	}
	return fp, true
}

func intClaim(m map[string]any, keys ...string) int {
	for _, k := range keys {
		if v, ok := m[k].(float64); ok {
			return int(v)
		}
	}
	return 0
}

// itemOf extracts the external identity and any producer-resolved
// canonical key from one raw entry ({ids:{...}} Trakt shape included).
func itemOf(kind string, m map[string]any) (rawItem, bool) {
	ext := ""
	for _, k := range []string{"external_id", "tmdb_id", "trakt_id", "mal_id", "anilist_id", "guid", "id"} {
		if v, ok := m[k]; ok {
			ext = fmt.Sprint(v)
			if ext != "" && ext != "<nil>" {
				break
			}
		}
	}
	if ext == "" {
		if ids, ok := m["ids"].(map[string]any); ok {
			for _, k := range []string{"tmdb", "trakt", "mal", "anilist", "id"} {
				if v, ok := ids[k]; ok {
					ext = fmt.Sprint(v)
					break
				}
			}
		}
	}
	if ext == "" || ext == "<nil>" {
		return rawItem{}, false
	}
	canonical := ""
	for _, k := range []string{"canonical_key", "canonicalKey", "key"} {
		if v, ok := m[k].(string); ok && v != "" {
			canonical = v
			break
		}
	}
	if canonical == "" {
		canonical = "ext:" + kind + ":" + ext
	}
	return rawItem{ExternalID: ext, CanonicalKey: canonical}, true
}
