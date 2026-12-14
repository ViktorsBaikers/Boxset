package mediaserver

import (
	"encoding/json"
	"net/url"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/outbound"
)

// Plex contract: a targeted section refresh is
// GET /library/sections/{id}/refresh?path=<mapped path> with the token
// in X-Plex-Token. It is a mutation in effect (a scan starts) even
// though it rides GET, so it never merges or retries. Catalogue reads
// are GET /library/sections/{id}/all; each Video's Media parts name the
// exact files, grandparentKey groups episodes/editions, and updatedAt
// is the provider timestamp an observation may rely on.
func refreshOp(kind string, base *url.URL, libraryID, mappedPath string, target *outbound.Target) (outbound.Op, error) {
	u := *base
	switch kind {
	case KindPlex:
		u.Path = "/library/sections/" + libraryID + "/refresh"
		q := u.Query()
		q.Set("path", mappedPath)
		u.RawQuery = q.Encode()
		return outbound.Op{Name: "mediaserver.plex.refresh", Method: "GET", URL: &u,
			Target: target, Representation: "POST refresh " + u.Path + " path=" + mappedPath,
			CredentialIdentity: target.ID}, nil
	case KindJellyfin, KindEmby:
		u.Path = "/Library/MediaUpdated"
		q := u.Query()
		q.Set("path", mappedPath)
		q.Set("updateType", "Created")
		u.RawQuery = q.Encode()
		return outbound.Op{Name: "mediaserver." + kind + ".refresh", Method: "POST", URL: &u,
			Target: target, Representation: "refresh " + u.Path + " path=" + mappedPath,
			CredentialIdentity: target.ID}, nil
	}
	return outbound.Op{}, ErrInvalid
}

func observeOp(kind string, base *url.URL, libraryID string, target *outbound.Target) (outbound.Op, error) {
	u := *base
	switch kind {
	case KindPlex:
		u.Path = "/library/sections/" + libraryID + "/all"
		return outbound.Op{Name: "mediaserver.plex.observe", Method: "GET", Safe: true, URL: &u,
			Target: target, Representation: "GET " + u.Path, CredentialIdentity: target.ID}, nil
	case KindJellyfin, KindEmby:
		u.Path = "/Items"
		q := u.Query()
		q.Set("ParentId", libraryID)
		q.Set("Recursive", "true")
		q.Set("Fields", "MediaSources")
		u.RawQuery = q.Encode()
		return outbound.Op{Name: "mediaserver." + kind + ".observe", Method: "GET", Safe: true, URL: &u,
			Target: target, Representation: "GET " + u.Path + " parent=" + libraryID,
			CredentialIdentity: target.ID}, nil
	}
	return outbound.Op{}, ErrInvalid
}

func parseObserved(kind, body string) ([]observedItem, bool) {
	switch kind {
	case KindPlex:
		return parsePlex(body)
	case KindJellyfin, KindEmby:
		return parseJellyfinFamily(body)
	}
	return nil, false
}

type plexVideo struct {
	RatingKey      string `json:"ratingKey"`
	Title          string `json:"title"`
	GrandparentKey string `json:"grandparentKey"`
	ParentKey      string `json:"parentKey"`
	UpdatedAt      *int64 `json:"updatedAt"`
	Media          []struct {
		Part []struct {
			File string `json:"file"`
		} `json:"Part"`
	} `json:"Media"`
}

type plexCatalogue struct {
	MediaContainer *struct {
		Video []plexVideo `json:"Video"`
	} `json:"MediaContainer"`
}

func parsePlex(body string) ([]observedItem, bool) {
	var c plexCatalogue
	if err := json.Unmarshal([]byte(body), &c); err != nil || c.MediaContainer == nil {
		return nil, false
	}
	out := make([]observedItem, 0, len(c.MediaContainer.Video))
	supportedTs := false
	for _, v := range c.MediaContainer.Video {
		it := observedItem{ProviderItemID: v.RatingKey, Label: v.Title,
			GroupKey: v.GrandparentKey}
		if it.GroupKey == "" {
			it.GroupKey = v.ParentKey
		}
		if v.UpdatedAt != nil {
			it.HasTimestamp = true
			it.ProviderUpdatedAt = time.Unix(*v.UpdatedAt, 0).UTC()
			supportedTs = true
		}
		for _, m := range v.Media {
			for _, p := range m.Part {
				if p.File != "" {
					it.FilePaths = append(it.FilePaths, p.File)
				}
			}
		}
		out = append(out, it)
	}
	// An empty catalogue is a supported observation that found
	// nothing; items with no provider timestamp at all cannot prove
	// recency and stay unsupported rather than guessed.
	return out, len(out) == 0 || supportedTs
}
