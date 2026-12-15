//go:build !linux

package main

import "errors"

// applyIdentityPlatform cannot drop ids off Linux with the stdlib. An
// explicit PUID/PGID/UMASK therefore refuses instead of being silently
// ignored; with no identity env the native run is unchanged.
func applyIdentityPlatform(cfg identityConfig) error {
	if cfg.Explicit {
		return errors.New("PUID/PGID/UMASK identity drop is unsupported on this platform")
	}
	return nil
}
