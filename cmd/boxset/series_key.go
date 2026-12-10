package main

import (
	"os"

	"github.com/ViktorsBaikers/Boxset/internal/metadata"
	"github.com/ViktorsBaikers/Boxset/internal/server"
)

// tvdbProjectKey is the sole linker-set series project key (H11). It defaults
// empty in every ordinary build; only a trusted release build links a value
// with -ldflags "-X main.tvdbProjectKey=...". Extractability of a released
// binary is the accepted trade-off, not secrecy proof: no log, response or
// public report ever carries the value.
var tvdbProjectKey string

// startServe is the one handoff from the command to server.Start. The
// integration bridge wraps it only to observe the final config; the wrapped
// call still delegates that exact config to the real Start.
var startServe = server.Start

func seriesProjectSelection() (key, channel string) {
	if tvdbProjectKey != "" {
		return tvdbProjectKey, metadata.TVDBChannelRelease
	}
	if dev := os.Getenv("BOXSET_TVDB_API_KEY"); dev != "" {
		return dev, metadata.TVDBChannelDevelopment
	}
	return "", metadata.TVDBChannelUnavailable
}

// applySeriesProject applies the same selection to the final ServeConfig the
// command hands to Start, immediately before the handoff.
func applySeriesProject(cfg server.ServeConfig) server.ServeConfig {
	key, channel := seriesProjectSelection()
	cfg.TVDBProjectKey = key
	cfg.TVDBChannel = channel
	return cfg
}
