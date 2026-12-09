package indexer

// The Torznab arm: the torrent-only item attributes the Newznab-compatible wire
// format adds, and the category label facts a Torznab caps answer advertises.
// The configured Source owns transport and persistence; this file owns only the
// typed torrent evidence, so a missing attribute stays unknown and an exact
// wire unit is never converted into a local policy value.

import (
	"net/url"
	"strconv"
	"strings"
)

// torrentSource is the provenance of a fact read from the Torznab attributes.
const torrentSource = "torznab"

// maxTorrentCategories bounds the distinct categories one release retains. The
// list stays far below the release-body column bound even when a provider
// repeats thousands of category attributes.
const maxTorrentCategories = 64

// torrentItemFacts reads the torrent attributes of one item. A repeated
// attribute that disagrees with the first observation is a conflict, never a
// last-write-wins value.
func torrentItemFacts(item oneItem) TorrentFacts {
	out := TorrentFacts{
		Hash:            UnknownFact[string](),
		MinimumRatio:    UnknownFact[int64](),
		MinimumSeedTime: UnknownFact[int64](),
	}
	categories := make(map[int]bool)
	for _, attr := range item.Attrs {
		value := strings.TrimSpace(attr.Value)
		switch strings.ToLower(strings.TrimSpace(attr.Name)) {
		case "infohash":
			if hash, ok := infoHash(value); ok {
				out.Hash = observedFact(out.Hash, hash, torrentSource)
			}
		case "category":
			// Torznab repeats category attributes for a list. Distinct values
			// are retained in wire order up to the release-body bound; a
			// duplicate is not a conflict.
			if id, err := strconv.Atoi(value); err == nil && id > 0 && !categories[id] && len(out.Categories) < maxTorrentCategories {
				categories[id] = true
				out.Categories = append(out.Categories, id)
			}
		case "minimumratio":
			if milli, ok := ratioMilli(value); ok {
				out.MinimumRatio = observedFact(out.MinimumRatio, milli, torrentSource)
			}
		case "minimumseedtime":
			if seconds, err := strconv.ParseInt(value, 10, 64); err == nil && seconds >= 0 {
				out.MinimumSeedTime = observedFact(out.MinimumSeedTime, seconds, torrentSource)
			}
		}
	}
	return out
}

// torrentMagnet returns one item's magnet locator only when it is a bounded
// magnet carrying a BitTorrent v1 or v2 infohash. Anything else is not a
// locator, so a valid torrent link stays the grabbable artifact.
func torrentMagnet(item oneItem) string {
	for _, attr := range item.Attrs {
		if !strings.EqualFold(strings.TrimSpace(attr.Name), "magneturl") {
			continue
		}
		value := strings.TrimSpace(attr.Value)
		if !strings.HasPrefix(strings.ToLower(value), "magnet:") {
			return ""
		}
		if artifactLocator(value) == "" {
			return ""
		}
		parsed, err := url.Parse(value)
		if err != nil {
			return ""
		}
		for _, xt := range parsed.Query()["xt"] {
			token := strings.ToLower(strings.TrimSpace(xt))
			switch {
			case strings.HasPrefix(token, "urn:btih:"):
				hash := strings.TrimPrefix(token, "urn:btih:")
				if _, ok := infoHash(hash); ok || base32InfoHash(hash) {
					return value
				}
			case strings.HasPrefix(token, "urn:btmh:1220"):
				// A v2 magnet carries the 0x12 0x20 multihash prefix and one
				// 32-byte hash: exactly 64 hexadecimal characters.
				hash := strings.TrimPrefix(token, "urn:btmh:1220")
				if len(hash) == 64 {
					if _, ok := infoHash(hash); ok {
						return value
					}
				}
			}
		}
		return ""
	}
	return ""
}

// observedFact merges one observation into a fact. A matching repeat keeps the
// known value; a differing repeat is a conflict with no chosen value.
func observedFact[T comparable](current Fact[T], value T, source string) Fact[T] {
	switch current.State {
	case FactKnown:
		if current.Value == value {
			return current
		}
		return Fact[T]{State: FactConflict, Source: source}
	case FactConflict:
		return current
	default:
		return KnownFact(value, source)
	}
}

// withSource attributes every observed torrent fact to the representation that
// carried it. Unknown facts keep no source.
func (f TorrentFacts) withSource(source string) TorrentFacts {
	f.Hash = factSource(f.Hash, source)
	f.MinimumRatio = factSource(f.MinimumRatio, source)
	f.MinimumSeedTime = factSource(f.MinimumSeedTime, source)
	return f
}

func factSource[T comparable](f Fact[T], source string) Fact[T] {
	if f.State == FactKnown || f.State == FactConflict {
		f.Source = source
	}
	return f
}

// infoHash admits a v1 or v2 BitTorrent infohash. Any other text stays unknown
// rather than becoming a plausible-looking hash.
func infoHash(value string) (string, bool) {
	if len(value) != 40 && len(value) != 64 {
		return "", false
	}
	for _, r := range value {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') && (r < 'A' || r > 'F') {
			return "", false
		}
	}
	return strings.ToLower(value), true
}

// base32InfoHash admits the 32-character RFC 4648 base32 form a v1 magnet may
// carry instead of hex. The infohash attribute itself stays hex-only.
func base32InfoHash(value string) bool {
	if len(value) != 32 {
		return false
	}
	for _, r := range value {
		if (r < 'a' || r > 'z') && (r < '2' || r > '7') {
			return false
		}
	}
	return true
}

// ratioMilli converts an exact decimal ratio into thousandths. More than three
// non-zero fraction digits cannot be represented exactly and stays unknown
// instead of being rounded.
func ratioMilli(value string) (int64, bool) {
	value = strings.TrimSpace(value)
	if value == "" || strings.HasPrefix(value, "-") || strings.HasPrefix(value, "+") {
		return 0, false
	}
	parts := strings.Split(value, ".")
	if len(parts) > 2 || parts[0] == "" && (len(parts) == 1 || parts[1] == "") {
		return 0, false
	}
	whole := int64(0)
	if parts[0] != "" {
		parsed, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil || parsed < 0 {
			return 0, false
		}
		whole = parsed
	}
	fraction := ""
	if len(parts) == 2 {
		fraction = parts[1]
		if len(fraction) > 3 {
			if strings.Trim(fraction[3:], "0") != "" {
				return 0, false
			}
			fraction = fraction[:3]
		}
	}
	for len(fraction) < 3 {
		fraction += "0"
	}
	milli := int64(0)
	if fraction != "" {
		parsed, err := strconv.ParseInt(fraction, 10, 64)
		if err != nil {
			return 0, false
		}
		milli = parsed
	}
	if whole > (int64(^uint64(0)>>1)-milli)/1000 {
		return 0, false
	}
	return whole*1000 + milli, true
}

// animeCategory reports whether a provider label carries the anime token. The
// label is the source text; no category identifier catalogue is assumed.
func animeCategory(name string) bool {
	return strings.Contains(strings.ToLower(name), "anime")
}
