package metadata

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"sync"

	"github.com/ViktorsBaikers/Boxset/internal/ingest"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
)

// The supported series profile is the TMDB v3 season-details endpoint. These
// caps are Boxset admission limits, not provider page guarantees.
const (
	seriesAPIVersion        = "3"
	maxSeriesCacheEntries   = 512
	maxSeriesCacheBytes     = 32 << 20
	seriesFreshSeconds      = 120
	seriesSeasonDetailsPath = "/tv/%s/season/%d"
)

// CacheState names how one accepted season page was obtained. It travels with
// the body; a hit, revalidation or stale retention never becomes a new body
// acquisition.
type CacheState string

const (
	CacheNetwork     CacheState = "network"
	CacheHit         CacheState = "hit"
	CacheRevalidated CacheState = "revalidated"
	CacheStale       CacheState = "stale"
)

// Provenance is where one accepted provider body came from. Reason is empty
// when the source stated no reason.
type Provenance struct {
	Owner       string `json:"owner"`
	Source      string `json:"source"`
	SourceID    string `json:"sourceId"`
	InputSHA256 string `json:"inputSha256"`
	Reason      string `json:"reason,omitempty"`
}

// SeriesPageRequest is the exact resolved scope of one season read.
type SeriesPageRequest struct {
	Provider       string
	ProviderID     string
	Order          string
	Season         int
	Language       string
	Representation string
	ConfigRevision int64
	SourceRef      string
}

// SeriesPageEvidence is the acquisition lineage of one result body. ObservedAt
// is the actual body acquisition time; RevalidatedAt is a later successful
// conditional confirmation, which is not a new acquisition. SourceRevision is
// empty until an admitted source binding exists.
type SeriesPageEvidence struct {
	Provider              string
	APIVersion            string
	SourceRef             string
	Provenance            Provenance
	ObservedAt            int64
	SourceRevision        string
	CacheState            CacheState
	RevalidatedAt         int64
	ConfigurationRevision int64
	Language              string
	Representation        string
}

// SeriesPageResult is one bounded raw provider page with its exact request and
// acquisition evidence. Body and evidence are one version: no hit, 304 or
// stale answer re-stamps the body.
type SeriesPageResult struct {
	Request    SeriesPageRequest
	APIVersion string
	SourceRef  string
	Body       []byte
	Evidence   SeriesPageEvidence
}

func (r SeriesPageRequest) validate() error {
	if r.Provider != "tmdb" {
		return fmt.Errorf("%w: provider %q", ErrProvider, r.Provider)
	}
	if _, ok := canonicalDecimal(r.ProviderID); !ok {
		return fmt.Errorf("%w: provider id", ErrProvider)
	}
	if r.Order == "" || r.Language == "" || r.Representation == "" {
		return fmt.Errorf("%w: incomplete request scope", ErrProvider)
	}
	if r.Season < 0 || r.Season > 9999 || r.ConfigRevision < 0 {
		return fmt.Errorf("%w: request scope out of range", ErrProvider)
	}
	return nil
}

func (r SeriesPageRequest) sourceID() string {
	return "series:" + r.ProviderID + ":season:" + strconv.Itoa(r.Season)
}

// canonicalDecimal accepts one positive canonical decimal identity and returns
// its exact int64 form. Fractions, exponents, signs, leading zeroes, overflow
// and the empty token are refused.
func canonicalDecimal(value string) (int64, bool) {
	if value == "" || len(value) > 19 || value[0] < '1' || value[0] > '9' {
		return 0, false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n < 1 {
		return 0, false
	}
	return n, true
}

// seriesPageKey scopes one cached body to the request and the credential that
// read it, so independently changed scope or access never reuses an entry.
type seriesPageKey struct {
	provider       string
	providerID     string
	order          string
	season         int
	language       string
	representation string
	configRevision int64
	credential     string
}

type seriesPageEntry struct {
	key           seriesPageKey
	body          []byte
	apiVersion    string
	sourceRef     string
	provenance    Provenance
	observedAt    int64
	revalidatedAt int64
	used          int64
}

// SeriesCache is one installation's bounded cache of accepted season bodies.
// Bodies and their evidence are replaced together; an entry is evicted only as
// a whole. Nil is a valid cache and reads through without retention.
type SeriesCache struct {
	mu      sync.Mutex
	entries map[seriesPageKey]*seriesPageEntry
	bytes   int
	clock   int64
}

// NewSeriesCache returns an empty bounded cache.
func NewSeriesCache() *SeriesCache {
	return &SeriesCache{entries: map[seriesPageKey]*seriesPageEntry{}}
}

func (c *SeriesCache) tickLocked() int64 {
	c.clock++
	return c.clock
}

func (c *SeriesCache) lookup(key seriesPageKey) (seriesPageEntry, bool) {
	if c == nil {
		return seriesPageEntry{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return seriesPageEntry{}, false
	}
	entry.used = c.tickLocked()
	return *entry, true
}

func (c *SeriesCache) fresh(entry seriesPageEntry, now int64) bool {
	base := entry.observedAt
	if entry.revalidatedAt > base {
		base = entry.revalidatedAt
	}
	return now-base < seriesFreshSeconds
}

func (c *SeriesCache) store(entry *seriesPageEntry) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if old, ok := c.entries[entry.key]; ok {
		c.bytes -= len(old.body)
	}
	entry.used = c.tickLocked()
	c.entries[entry.key] = entry
	c.bytes += len(entry.body)
	for len(c.entries) > maxSeriesCacheEntries || c.bytes > maxSeriesCacheBytes {
		var oldest seriesPageKey
		var oldestUsed int64
		for key, candidate := range c.entries {
			if oldestUsed == 0 || candidate.used < oldestUsed {
				oldest, oldestUsed = key, candidate.used
			}
		}
		c.bytes -= len(c.entries[oldest].body)
		delete(c.entries, oldest)
	}
}

func (c *SeriesCache) revalidated(key seriesPageKey, at int64) (seriesPageEntry, bool) {
	if c == nil {
		return seriesPageEntry{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return seriesPageEntry{}, false
	}
	entry.revalidatedAt = at
	entry.used = c.tickLocked()
	return *entry, true
}

func (e seriesPageEntry) result(state CacheState) SeriesPageResult {
	request := SeriesPageRequest{
		Provider: e.key.provider, ProviderID: e.key.providerID, Order: e.key.order,
		Season: e.key.season, Language: e.key.language, Representation: e.key.representation,
		ConfigRevision: e.key.configRevision, SourceRef: e.sourceRef,
	}
	return SeriesPageResult{
		Request:    request,
		APIVersion: e.apiVersion,
		SourceRef:  e.sourceRef,
		Body:       e.body,
		Evidence: SeriesPageEvidence{
			Provider:              e.key.provider,
			APIVersion:            e.apiVersion,
			SourceRef:             e.sourceRef,
			Provenance:            e.provenance,
			ObservedAt:            e.observedAt,
			SourceRevision:        "",
			CacheState:            state,
			RevalidatedAt:         e.revalidatedAt,
			ConfigurationRevision: e.key.configRevision,
			Language:              e.key.language,
			Representation:        e.key.representation,
		},
	}
}

// ReadSeriesPage reads one bounded season page through the shared outbound
// client. A fresh entry is served without a send; an expired entry is re-read
// and its retained body survives a failed refresh as explicit stale evidence.
// The raw body is never decoded here; Library owns normalization.
func (c *Client) ReadSeriesPage(ctx context.Context, cache *SeriesCache, req SeriesPageRequest) (SeriesPageResult, error) {
	if err := req.validate(); err != nil {
		return SeriesPageResult{}, err
	}
	key, err := c.ReadKey(ctx)
	if err != nil {
		return SeriesPageResult{}, err
	}
	if c.transport == nil {
		return SeriesPageResult{}, fmt.Errorf("%w: no outbound transport", ErrProvider)
	}
	digest := sha256.Sum256([]byte(key))
	scope := seriesPageKey{
		provider: req.Provider, providerID: req.ProviderID, order: req.Order,
		season: req.Season, language: req.Language, representation: req.Representation,
		configRevision: req.ConfigRevision, credential: hex.EncodeToString(digest[:]),
	}
	now := c.now().Unix()
	if entry, ok := cache.lookup(scope); ok && cache.fresh(entry, now) {
		return entry.result(CacheHit), nil
	}
	sourceRef := req.SourceRef
	if sourceRef == "" {
		sourceRef = req.sourceID()
	}
	u, err := url.Parse(c.baseURL + fmt.Sprintf(seriesSeasonDetailsPath, req.ProviderID, req.Season))
	if err != nil {
		return SeriesPageResult{}, fmt.Errorf("%w: %v", ErrProvider, err)
	}
	query := u.Query()
	if req.Language != "" {
		query.Set("language", req.Language)
	}
	u.RawQuery = query.Encode()
	target := *c.target
	target.Credential = &outbound.Credential{
		Query: "api_key",
		Value: func(context.Context) ([]byte, error) { return []byte(key), nil },
	}
	resp, err := c.transport.Do(ctx, outbound.Op{
		Name: "metadata.tmdb", Target: &target, Method: http.MethodGet, URL: u, Safe: true,
		Representation: req.Representation, Language: req.Language,
		ConfigRevision: req.ConfigRevision, CredentialIdentity: scope.credential,
	}, nil)
	now = c.now().Unix()
	retained, haveRetained := cache.lookup(scope)
	if err != nil {
		if haveRetained {
			return retained.result(CacheStale), nil
		}
		return SeriesPageResult{}, providerError(err)
	}
	switch {
	case resp.Status == http.StatusNotModified:
		if !haveRetained || len(retained.body) == 0 {
			return SeriesPageResult{}, fmt.Errorf("%w: revalidated without retained body", ErrProvider)
		}
		updated, ok := cache.revalidated(scope, now)
		if !ok {
			return SeriesPageResult{}, fmt.Errorf("%w: revalidated without retained body", ErrProvider)
		}
		return updated.result(CacheRevalidated), nil
	case resp.Status == http.StatusUnauthorized, resp.Status == http.StatusForbidden:
		if haveRetained {
			return retained.result(CacheStale), nil
		}
		return SeriesPageResult{}, ErrKeyInvalid
	case resp.Status == http.StatusNotFound:
		if haveRetained {
			return retained.result(CacheStale), nil
		}
		return SeriesPageResult{}, ErrNotFound
	case resp.Status < 200 || resp.Status > 299:
		if haveRetained {
			return retained.result(CacheStale), nil
		}
		return SeriesPageResult{}, fmt.Errorf("%w: status %d", ErrProvider, resp.Status)
	}
	body := []byte(resp.Body)
	if int64(len(body)) > ingest.MaxJSONBytes {
		if haveRetained {
			return retained.result(CacheStale), nil
		}
		return SeriesPageResult{}, fmt.Errorf("%w: response exceeds its byte bound", ErrProvider)
	}
	var shape any
	if err := ingest.JSON(body, &shape); err != nil {
		if haveRetained {
			return retained.result(CacheStale), nil
		}
		return SeriesPageResult{}, fmt.Errorf("%w: %v", ErrProvider, err)
	}
	hash := sha256.Sum256(body)
	entry := &seriesPageEntry{
		key:        scope,
		body:       body,
		apiVersion: seriesAPIVersion,
		sourceRef:  sourceRef,
		provenance: Provenance{
			Owner: "provider", Source: "tmdb", SourceID: req.sourceID(),
			InputSHA256: hex.EncodeToString(hash[:]),
		},
		observedAt: now,
	}
	cache.store(entry)
	return entry.result(CacheNetwork), nil
}
