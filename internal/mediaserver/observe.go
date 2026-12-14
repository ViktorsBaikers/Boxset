package mediaserver

import (
	"path"
	"strings"
	"time"
)

// observedItem is one catalogue row reduced to the facts an observation
// may use: the server's stable item id, the exact files it associates
// with that item, its grouping and label, and the provider timestamp.
// Anything else a provider reports — playback counts, view timestamps,
// resume points — is dropped at the parser and can never leak into an
// outcome, because this type has no field to hold it.
type observedItem struct {
	ProviderItemID    string
	FilePaths         []string
	GroupKey          string
	Label             string
	ProviderUpdatedAt time.Time
	HasTimestamp      bool
}

type matchState int

const (
	matchNone matchState = iota
	matchFresh
	matchStale
)

// normalizePath canonicalizes separators for comparison only; stored
// paths keep the provider's bytes. Comparison is case-sensitive: a
// server that folds case reports one file, and only its own spelling
// proves the association.
func normalizePath(p string) string {
	p = strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	return path.Clean("/" + strings.TrimPrefix(p, "/"))
}

// matchObservation finds the item whose associated files contain the
// exact mapped path. A title or filename match on a different path is
// not a match: the file association itself must be the mapped path.
// Fresh means the provider timestamp is at or after the request (the
// provider's clock granularity is one second, so the request is
// truncated the same way). A stale match is a real association the
// catalogue has not yet refreshed — delayed, never observed.
func matchObservation(items []observedItem, mappedPath string, requestedAt time.Time) (Observation, matchState) {
	target := normalizePath(mappedPath)
	threshold := requestedAt.UTC().Truncate(time.Second)
	var stale *Observation
	for _, it := range items {
		for _, f := range it.FilePaths {
			if normalizePath(f) != target {
				continue
			}
			obs := Observation{
				ProviderItemID: it.ProviderItemID,
				FilePath:       f,
				GroupKey:       it.GroupKey,
				Label:          it.Label,
			}
			if it.HasTimestamp {
				obs.ProviderUpdatedAt = it.ProviderUpdatedAt
			}
			if it.HasTimestamp && !it.ProviderUpdatedAt.Before(threshold) {
				return obs, matchFresh
			}
			if stale == nil {
				o := obs
				stale = &o
			}
		}
	}
	if stale != nil {
		return *stale, matchStale
	}
	return Observation{}, matchNone
}
