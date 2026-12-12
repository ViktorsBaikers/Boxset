package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sync"

	"github.com/ViktorsBaikers/Boxset/internal/ingest"
)

// Poster tiers are the only widths this owner requests or serves. TMDB's
// original size is never a member of the set, so no caller can spell it.
const (
	PosterGrid   PosterSize = 342
	PosterDetail PosterSize = 500

	// MaxPosterBytes bounds one poster exactly as every other source image is
	// bounded. Cap+1 is refused before a byte reaches the cache.
	MaxPosterBytes = ingest.MaxImageBytes
)

// PosterSize is one admitted pre-sized poster width.
type PosterSize int

func (s PosterSize) valid() bool { return s == PosterGrid || s == PosterDetail }

// Poster is one complete cached JPEG. Bytes are the provider's pre-sized bytes
// exactly as received; ETag names that same representation.
type Poster struct {
	Bytes []byte
	ETag  string
	Size  PosterSize
}

// PosterError is one stable, non-secret poster refusal.
type PosterError struct {
	Reason string
	Params map[string]string
}

func (e *PosterError) Error() string {
	if len(e.Params) == 0 {
		return "media: " + e.Reason
	}
	return fmt.Sprintf("media: %s %v", e.Reason, e.Params)
}

const (
	ReasonPosterCorrupt     = "poster_corrupt"
	ReasonPosterOversize    = "poster_oversize"
	ReasonPosterUnavailable = "poster_unavailable"
	ReasonPosterRights      = "poster_rights_unavailable"
	ReasonPosterSizeInvalid = "poster_size_invalid"
)

// PosterSource fetches one provider pre-sized poster from the exact stored
// representation. A source returns the provider bytes unchanged; it never
// resizes, re-encodes or requests another width.
type PosterSource interface {
	Poster(ctx context.Context, posterPath string, size PosterSize) ([]byte, error)
}

// PosterObservation is the selected title state read before every poster
// answer. PosterPath names the representation the cached bytes belong to, so a
// stale or outage refresh that changes only the title revision cannot evict
// eligible bytes.
type PosterObservation struct {
	Eligible   bool
	Reason     string
	PosterPath string
}

// PosterRights is re-read on every request, before cache bytes and before a
// conditional answer. A cache hit never renews or extends a rights window.
type PosterRights interface {
	ObservePoster(ctx context.Context, titleID int64) (PosterObservation, error)
}

// PosterCache is a bounded in-memory byte cache. Insertion order, never access
// order, decides an eviction: a repeat view of an older poster is not made to
// displace a newer one. Keys carry the stored poster representation, and a
// generation guard stops an in-flight fetch from re-storing bytes after an
// invalidation.
type PosterCache struct {
	mu         sync.Mutex
	entries    map[posterKey]Poster
	order      []posterKey
	generation map[int64]uint64
	bytes      int
	maxBytes   int
	maxEntry   int
	source     PosterSource
	rights     PosterRights
}

type posterKey struct {
	titleID    int64
	posterPath string
	size       PosterSize
}

// NewPosterCache returns the one bounded poster cache. A nil source or rights
// refuses every read instead of serving unowned bytes.
func NewPosterCache(source PosterSource, rights PosterRights, maxBytes, maxEntry int) *PosterCache {
	if maxBytes < 1 {
		maxBytes = 64 << 20
	}
	if maxEntry < 1 {
		maxEntry = MaxPosterBytes
	}
	return &PosterCache{
		entries:    make(map[posterKey]Poster),
		generation: make(map[int64]uint64),
		maxBytes:   maxBytes,
		maxEntry:   maxEntry,
		source:     source,
		rights:     rights,
	}
}

// Get returns one eligible poster. Rights are checked before the cache is
// consulted, so a cache hit, a conditional request or a restarted process
// never revives source content whose window has closed. One successful fetch
// that loses its generation race is retried once against the new generation.
func (c *PosterCache) Get(ctx context.Context, titleID int64, size PosterSize) (Poster, error) {
	return c.get(ctx, titleID, size, true)
}

func (c *PosterCache) get(ctx context.Context, titleID int64, size PosterSize, retry bool) (Poster, error) {
	if titleID < 1 || !size.valid() {
		return Poster{}, &PosterError{Reason: ReasonPosterSizeInvalid}
	}
	if c.rights == nil {
		return Poster{}, &PosterError{Reason: ReasonPosterRights}
	}
	observation, err := c.rights.ObservePoster(ctx, titleID)
	if err != nil {
		return Poster{}, err
	}
	if !observation.Eligible {
		reason := observation.Reason
		if reason == "" {
			reason = ReasonPosterUnavailable
		}
		c.Invalidate(titleID)
		return Poster{}, &PosterError{Reason: ReasonPosterRights, Params: map[string]string{"reason": reason}}
	}
	if observation.PosterPath == "" {
		return Poster{}, &PosterError{Reason: ReasonPosterUnavailable, Params: map[string]string{"reason": "source_unavailable"}}
	}
	key := posterKey{titleID: titleID, posterPath: observation.PosterPath, size: size}
	c.mu.Lock()
	if p, ok := c.entries[key]; ok {
		c.mu.Unlock()
		return p, nil
	}
	generation := c.generation[titleID]
	c.mu.Unlock()
	if c.source == nil {
		return Poster{}, &PosterError{Reason: ReasonPosterUnavailable}
	}
	data, err := c.source.Poster(ctx, observation.PosterPath, size)
	if err != nil {
		return Poster{}, err
	}
	if err := ValidatePoster(data, c.maxEntry); err != nil {
		return Poster{}, err
	}
	sum := sha256.Sum256(data)
	p := Poster{Bytes: data, ETag: `"` + hex.EncodeToString(sum[:]) + `"`, Size: size}
	c.mu.Lock()
	if c.generation[titleID] != generation {
		c.mu.Unlock()
		if retry {
			return c.get(ctx, titleID, size, false)
		}
		return Poster{}, &PosterError{Reason: ReasonPosterUnavailable, Params: map[string]string{"stage": "invalidated"}}
	}
	c.store(key, p)
	c.mu.Unlock()
	return p, nil
}

// Invalidate drops one title's cached tiers after an accepted refresh. A later
// request either re-reads current eligible bytes or refuses. The generation
// bump also discards a fetch that was already in flight.
func (c *PosterCache) Invalidate(titleID int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.generation[titleID]++
	for key := range c.entries {
		if key.titleID == titleID {
			c.drop(key)
		}
	}
}

// store evicts in insertion order and requires c.mu held.
func (c *PosterCache) store(key posterKey, p Poster) {
	if len(p.Bytes) > c.maxEntry || len(p.Bytes) > c.maxBytes {
		return
	}
	if old, ok := c.entries[key]; ok {
		c.bytes -= len(old.Bytes)
		delete(c.entries, key)
		c.removeFromOrder(key)
	}
	for c.bytes+len(p.Bytes) > c.maxBytes && len(c.order) > 0 {
		oldest := c.order[0]
		c.order = c.order[1:]
		if old, ok := c.entries[oldest]; ok {
			c.bytes -= len(old.Bytes)
			delete(c.entries, oldest)
		}
	}
	c.entries[key] = p
	c.order = append(c.order, key)
	c.bytes += len(p.Bytes)
}

func (c *PosterCache) drop(key posterKey) {
	old, ok := c.entries[key]
	if !ok {
		return
	}
	c.bytes -= len(old.Bytes)
	delete(c.entries, key)
	c.removeFromOrder(key)
}

// removeFromOrder deletes every occurrence of key from the insertion order and
// requires c.mu held.
func (c *PosterCache) removeFromOrder(key posterKey) {
	for i := 0; i < len(c.order); {
		if c.order[i] == key {
			c.order = append(c.order[:i], c.order[i+1:]...)
			continue
		}
		i++
	}
}

// DescriptorState is the closed publication state of one artwork role. Only a
// complete final generation is labelled final; a separate short-lived provider
// JPEG is temporary, and every other state names absent bytes honestly.
type DescriptorState string

const (
	StateFinal     DescriptorState = "final"
	StateTemporary DescriptorState = "temporary"
	StateGenerated DescriptorState = "generated"
	StatePending   DescriptorState = "pending"
	StateFailed    DescriptorState = "failed"
	StateUncertain DescriptorState = "uncertain"
)

// DescriptorSource is the admitted provider identity behind one publication.
// It never carries a URL or a credential.
type DescriptorSource struct {
	Provider          string
	ProviderID        string
	SourceRevision    string
	AttributionText   string
	AttributionLinkID string
}

// DescriptorVariant is one verified published output. The URL is the immutable
// same-origin route of exactly these bytes.
type DescriptorVariant struct {
	Width         uint32
	Height        uint32
	Codec         Codec
	RecipeVersion uint32
	ContentSHA256 string
	URL           string
}

// Descriptor is one title's published artwork state.
type Descriptor struct {
	TitleID    int64
	Kind       Kind
	Revision   int64
	ClearEpoch int64
	State      DescriptorState
	Source     *DescriptorSource
	Variants   []DescriptorVariant
	// ThumbHash/Fill/Ink are the published display evidence derived at
	// publication (EvidenceForImage). ThumbHash empty means no evidence
	// was captured for this generation in this process.
	ThumbHash string
	Fill      [3]uint8
	Ink       [3]uint8
}

// ArtworkError is one stable, non-secret publication refusal.
type ArtworkError struct {
	Reason string
	Params map[string]string
}

func (e *ArtworkError) Error() string {
	if len(e.Params) == 0 {
		return "media: " + e.Reason
	}
	return fmt.Sprintf("media: %s %v", e.Reason, e.Params)
}

const (
	ReasonArtworkNotFound = "artwork_not_found"
	ReasonArtworkRights   = "artwork_rights_unavailable"
	ReasonArtworkCorrupt  = "artwork_corrupt"
	ReasonArtworkStale    = "artwork_stale"
)

// SourceCandidate is one admitted provider pre-sized representation. Width is
// the provider's own tier, never an original or an unapproved width.
type SourceCandidate struct {
	Provider string
	ID       string
	Revision string
	Path     string
	Width    int
}

// sourceWidth returns the provider tier this owner requests for a kind. TMDB's
// original size is never a member of the set.
func sourceWidth(kind Kind) int {
	switch kind {
	case KindPoster:
		return 500
	case KindBackdrop:
		return 1280
	case KindStill:
		return 300
	case KindProfile:
		return 185
	case KindLogo:
		return 400
	default:
		return 0
	}
}

// chooseSource applies the fixed provider preference: TMDB pre-sized first,
// then a kind-appropriate TVDB or AniList representation. An absent path or a
// width this owner does not request is not a source.
func chooseSource(kind Kind, candidates []SourceCandidate) (SourceCandidate, bool) {
	want := sourceWidth(kind)
	for _, provider := range []string{"tmdb", "tvdb", "anilist"} {
		for _, candidate := range candidates {
			if candidate.Provider != provider || candidate.Path == "" || candidate.Width != want {
				continue
			}
			if candidate.ID == "" {
				continue
			}
			return candidate, true
		}
	}
	return SourceCandidate{}, false
}

// ArtworkSource fetches one admitted provider representation. The adapter
// builds the provider URL from the candidate path and width; the publisher
// never receives a URL.
type ArtworkSource interface {
	Artwork(ctx context.Context, kind Kind, source SourceCandidate) ([]byte, error)
}

// KindName is the stable descriptor name of a kind.
func KindName(kind Kind) string {
	switch kind {
	case KindPoster:
		return "poster"
	case KindBackdrop:
		return "backdrop"
	case KindStill:
		return "still"
	case KindProfile:
		return "profile"
	case KindLogo:
		return "logo"
	default:
		return ""
	}
}

// ParseKind reads one stable descriptor name.
func ParseKind(name string) (Kind, bool) {
	for _, kind := range []Kind{KindPoster, KindBackdrop, KindStill, KindProfile, KindLogo} {
		if KindName(kind) == name {
			return kind, true
		}
	}
	return 0, false
}

// ValidatePoster admits only a complete JPEG under the encoded byte cap. The
// provider bytes are returned as-is, but the full stream is decoded through the
// shared image limits so a truncated body cannot be cached or served.
func ValidatePoster(data []byte, max int) error {
	if max < 1 {
		max = MaxPosterBytes
	}
	if len(data) == 0 {
		return &PosterError{Reason: ReasonPosterCorrupt, Params: map[string]string{"stage": "empty"}}
	}
	if len(data) > max {
		return &PosterError{Reason: ReasonPosterOversize, Params: map[string]string{
			"bytes": fmt.Sprint(len(data)), "limit_bytes": fmt.Sprint(max),
		}}
	}
	if len(data) < 3 || data[0] != 0xFF || data[1] != 0xD8 || data[2] != 0xFF {
		return &PosterError{Reason: ReasonPosterCorrupt, Params: map[string]string{"stage": "signature"}}
	}
	if _, format, err := ingest.Image(bytes.NewReader(data)); err != nil || format != "jpeg" {
		return &PosterError{Reason: ReasonPosterCorrupt, Params: map[string]string{"stage": "decode"}}
	}
	return nil
}
