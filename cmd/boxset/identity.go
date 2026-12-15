package main

import (
	"errors"
	"fmt"
	"os"
	"strconv"
)

// Identity defaults for the packaged image: the container starts as root,
// serve() validates PUID/PGID/UMASK completely, then drops before any
const (
	defaultPUID  = 1000
	defaultPGID  = 1000
	defaultUMask = 0o022
	maxID        = 65534 // 65535 is the kernel overflow uid/gid.
)

type identityConfig struct {
	PUID     int
	PGID     int
	UMask    int
	Explicit bool
}

// Proof seams: tests replace the effective-id lookup and the platform apply
// to prove validation and ordering without dropping the test process.
var (
	identityEUID = os.Geteuid
	identityEGID = os.Getegid
	applyIdentity = applyIdentityPlatform
)

// parseIdentity reads PUID/PGID/UMASK with a strict grammar: decimal digits
// only (no sign, space or leading zero except "0"), ids at most 65534, umask
// one to three octal digits. Empty means the default. Anything else is a
// refusal before any side effect.
func parseIdentity(getenv func(string) string) (identityConfig, error) {
	cfg := identityConfig{PUID: defaultPUID, PGID: defaultPGID, UMask: defaultUMask}
	for _, name := range []string{"PUID", "PGID", "UMASK"} {
		if getenv(name) != "" {
			cfg.Explicit = true
		}
	}
	parseID := func(name string, dst *int) error {
		raw := getenv(name)
		if raw == "" {
			return nil
		}
		if len(raw) > 1 && raw[0] == '0' {
			return fmt.Errorf("%s %q: leading zeros are not accepted", name, raw)
		}
		for _, r := range raw {
			if r < '0' || r > '9' {
				return fmt.Errorf("%s %q: decimal digits only", name, raw)
			}
		}
		n, err := strconv.Atoi(raw)
		if err != nil || n > maxID {
			return fmt.Errorf("%s %q: must be from 0 to %d", name, raw, maxID)
		}
		*dst = n
		return nil
	}
	if err := parseID("PUID", &cfg.PUID); err != nil {
		return cfg, err
	}
	if err := parseID("PGID", &cfg.PGID); err != nil {
		return cfg, err
	}
	if raw := getenv("UMASK"); raw != "" {
		if len(raw) > 3 {
			return cfg, fmt.Errorf("UMASK %q: one to three octal digits", raw)
		}
		for _, r := range raw {
			if r < '0' || r > '7' {
				return cfg, fmt.Errorf("UMASK %q: octal digits only", raw)
			}
		}
		n, err := strconv.ParseInt(raw, 8, 32)
		if err != nil || n > 0o777 {
			return cfg, fmt.Errorf("UMASK %q: must be from 000 to 777", raw)
		}
		cfg.UMask = int(n)
	}
	return cfg, nil
}

// dropIdentity validates the whole identity env, then applies it. A nonroot
// process whose effective ids do not already match refuses before any
// mutation; there is no recursive repair of existing files.
func dropIdentity() error {
	cfg, err := parseIdentity(os.Getenv)
	if err != nil {
		return err
	}
	if euid := identityEUID(); euid != 0 && (euid != cfg.PUID || identityEGID() != cfg.PGID) {
		return fmt.Errorf("effective uid/gid %d/%d do not match PUID/PGID %d/%d and the process is not root",
			euid, identityEGID(), cfg.PUID, cfg.PGID)
	}
	if err := applyIdentity(cfg); err != nil {
		return err
	}
	if euid := identityEUID(); euid != 0 && euid != cfg.PUID {
		return errors.New("identity drop did not reach PUID")
	}
	return nil
}
