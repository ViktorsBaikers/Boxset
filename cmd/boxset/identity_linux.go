package main

import (
	"fmt"
	"syscall"
)

// applyIdentityPlatform drops supplementary groups first, then the gid, then
// the uid — setgroups/setgid must precede setuid — and sets the umask. The
// caller verified the target against the current effective ids, so a
// mismatch fails here before managed-owner preparation ever runs.
func applyIdentityPlatform(cfg identityConfig) error {
	if identityEUID() != 0 {
		// Caller verified the nonroot effective ids already match; only
		// the umask remains (setgroups/setgid would be EPERM).
		syscall.Umask(cfg.UMask)
		return nil
	}
	if err := syscall.Setgroups([]int{cfg.PGID}); err != nil {
		return fmt.Errorf("setgroups: %w", err)
	}
	if err := syscall.Setgid(cfg.PGID); err != nil {
		return fmt.Errorf("setgid: %w", err)
	}
	if err := syscall.Setuid(cfg.PUID); err != nil {
		return fmt.Errorf("setuid: %w", err)
	}
	syscall.Umask(cfg.UMask)
	if got := identityEUID(); got != cfg.PUID {
		return fmt.Errorf("effective uid is %d, want %d", got, cfg.PUID)
	}
	if got := identityEGID(); got != cfg.PGID {
		return fmt.Errorf("effective gid is %d, want %d", got, cfg.PGID)
	}
	return nil
}
