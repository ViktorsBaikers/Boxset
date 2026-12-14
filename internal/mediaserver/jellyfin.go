package mediaserver

import (
	"encoding/json"
	"time"
)

// Jellyfin contract: a targeted file notification is
// POST /Library/MediaUpdated?path=<mapped path>&updateType=Created with
// the token in X-Emby-Token (the header both Jellyfin and Emby accept).
// Catalogue reads are GET /Items?ParentId=<library>&Recursive=true&
// Fields=MediaSources; each item's MediaSources name the exact files,
// SeriesId groups episodes (and a multi-version set shares its group),
// and DateModified is the provider timestamp. Items without a parseable
// timestamp cannot prove an observation: unsupported, never assumed.
func parseJellyfinFamily(body string) ([]observedItem, bool) {
	var shape map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &shape); err != nil {
		return nil, false
	}
	if _, ok := shape["Items"]; !ok {
		return nil, false
	}
	var c struct {
		Items []struct {
			ID           string `json:"Id"`
			Name         string `json:"Name"`
			SeriesID     string `json:"SeriesId"`
			DateModified string `json:"DateModified"`
			MediaSources []struct {
				Path string `json:"Path"`
			} `json:"MediaSources"`
		} `json:"Items"`
	}
	if err := json.Unmarshal([]byte(body), &c); err != nil {
		return nil, false
	}
	out := make([]observedItem, 0, len(c.Items))
	supportedTs := false
	for _, v := range c.Items {
		it := observedItem{ProviderItemID: v.ID, Label: v.Name, GroupKey: v.SeriesID}
		for _, ms := range v.MediaSources {
			if ms.Path != "" {
				it.FilePaths = append(it.FilePaths, ms.Path)
			}
		}
		if v.DateModified != "" {
			if ts, err := time.Parse(time.RFC3339Nano, v.DateModified); err == nil {
				it.HasTimestamp = true
				it.ProviderUpdatedAt = ts.UTC()
				supportedTs = true
			}
		}
		out = append(out, it)
	}
	return out, len(out) == 0 || supportedTs
}
