// Package connections is the connection registry: configured outbound
// destinations, their validated targets and sealed credentials, and the
// recorded proof a destination accepted a test delivery. A target is
// validated once at save time and again by the shared outbound client at
// send time; neither layer trusts the other.
package connections

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"github.com/ViktorsBaikers/Boxset/internal/outbound"
)

// Refusal reasons Validate returns. Each names one class of refused target;
// the API maps the reason to its problem code without echoing the input.
const (
	ReasonInvalid       = "target_invalid"
	ReasonSchemeRefused = "target_scheme_refused"
	ReasonUserinfo      = "target_userinfo_refused"
	ReasonHostRefused   = "target_host_refused"
	ReasonHostForbidden = "target_host_forbidden"
	ReasonPinInvalid    = "target_pin_invalid"
	ReasonMetadataHost  = "target_metadata_refused"
)

// Refusal is one refused target: a reason token only, never the submitted
// value, which may carry a credential in its query.
type Refusal struct{ Reason string }

func (e *Refusal) Error() string { return "connections: " + e.Reason }

// Target is one validated destination: the canonical URL a send starts
// from, its approved origin, whether its exact origin may reach private
// addresses, and the SPKI pin its peer must present (empty when unpinned).
type Target struct {
	URL     string
	Origin  outbound.Origin
	Private bool
	Pin     string
}

var (
	// Address classes no configured destination may name, whatever its
	// private flag says: they name no peer a webhook can legitimately be.
	neverAddress = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("224.0.0.0/4"),
		netip.MustParsePrefix("240.0.0.0/4"),
		netip.MustParsePrefix("198.18.0.0/15"),
		netip.MustParsePrefix("64:ff9b::/96"),
		netip.MustParsePrefix("64:ff9b:1::/48"),
		netip.MustParsePrefix("2002::/16"),
	}
	metadataAddress = []netip.Addr{
		netip.MustParseAddr("169.254.169.254"),
		netip.MustParseAddr("169.254.170.2"),
		netip.MustParseAddr("100.100.100.200"),
		netip.MustParseAddr("fd00:ec2::254"),
	}
)

// Validate checks one configured destination URL and pin. forbidden holds
// SHA-256 hex digests of refused hosts and their domain suffixes, the same
// form the outbound client is configured with. The returned URL is rebuilt
// canonically: lower-case scheme and host, no userinfo, no fragment, and
// no default-port spelling, so what is stored is what a send starts from.
func Validate(raw string, private bool, pin string, forbidden []string) (Target, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 2048 {
		return Target{}, &Refusal{ReasonInvalid}
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return Target{}, &Refusal{ReasonInvalid}
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return Target{}, &Refusal{ReasonSchemeRefused}
	}
	if parsed.User != nil {
		return Target{}, &Refusal{ReasonUserinfo}
	}
	if parsed.Fragment != "" {
		return Target{}, &Refusal{ReasonInvalid}
	}
	host := canonicalHost(parsed.Hostname())
	if host == "" || !validHost(host) {
		return Target{}, &Refusal{ReasonInvalid}
	}
	port := defaultPort(scheme)
	explicitPort := ""
	if p := parsed.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return Target{}, &Refusal{ReasonInvalid}
		}
		port, explicitPort = n, p
	}
	if refusal := checkHost(host, private, forbidden); refusal != nil {
		return Target{}, refusal
	}
	normalizedPin, err := normalizePin(pin)
	if err != nil {
		return Target{}, err
	}
	rebuilt := &url.URL{Scheme: scheme, Path: parsed.Path, RawQuery: parsed.RawQuery}
	if rebuilt.Path == "" {
		rebuilt.Path = "/"
	}
	hostHeader := host
	if strings.Contains(host, ":") {
		hostHeader = "[" + host + "]"
	}
	if explicitPort != "" && strconv.Itoa(port) != strconv.Itoa(defaultPort(scheme)) {
		hostHeader += ":" + explicitPort
	}
	rebuilt.Host = hostHeader
	return Target{
		URL:     rebuilt.String(),
		Origin:  outbound.Origin{Scheme: scheme, Host: host, Port: port},
		Private: private,
		Pin:     normalizedPin,
	}, nil
}

// checkHost refuses hosts no destination may name. A literal address is
// classified directly; a name is refused when it is localhost, matches a
// configured forbidden digest or one of its domain suffixes, or when it
// resolves at send time into a class the dial refuses — the send-time
// check is the authority for names, this one for literals and intent.
func checkHost(host string, private bool, forbidden []string) error {
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		for _, banned := range metadataAddress {
			if ip == banned {
				return &Refusal{ReasonMetadataHost}
			}
		}
		for _, prefix := range neverAddress {
			if prefix.Contains(ip) {
				return &Refusal{ReasonHostRefused}
			}
		}
		if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
			return &Refusal{ReasonMetadataHost}
		}
		if !private && (ip.IsLoopback() || ip.IsPrivate() || isCGNAT(ip)) {
			return &Refusal{ReasonHostRefused}
		}
		return nil
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		if !private {
			return &Refusal{ReasonHostRefused}
		}
	}
	if hostForbidden(host, forbidden) {
		return &Refusal{ReasonHostForbidden}
	}
	return nil
}

func isCGNAT(ip netip.Addr) bool {
	return netip.MustParsePrefix("100.64.0.0/10").Contains(ip)
}

// hostForbidden reports whether host or any domain it belongs to matches
// one of the configured SHA-256 digests. Only digests are compared, so a
// forbidden name appears nowhere in this package.
func hostForbidden(host string, forbidden []string) bool {
	if len(forbidden) == 0 {
		return false
	}
	set := make(map[string]struct{}, len(forbidden))
	for _, digest := range forbidden {
		set[strings.ToLower(strings.TrimSpace(digest))] = struct{}{}
	}
	for name := host; ; {
		sum := sha256.Sum256([]byte(name))
		if _, ok := set[hex.EncodeToString(sum[:])]; ok {
			return true
		}
		dot := strings.IndexByte(name, '.')
		if dot < 0 {
			return false
		}
		name = name[dot+1:]
	}
}

func validHost(host string) bool {
	if strings.Contains(host, ":") {
		// An IPv6 literal: the parser already accepted its shape.
		_, err := netip.ParseAddr(host)
		return err == nil
	}
	if len(host) > 253 {
		return false
	}
	for _, r := range host {
		if r != '.' && r != '-' && (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			return false
		}
	}
	return !strings.HasPrefix(host, ".") && !strings.Contains(host, "..") && !strings.HasSuffix(host, "-")
}

func canonicalHost(host string) string {
	return strings.TrimSuffix(strings.ToLower(host), ".")
}

func defaultPort(scheme string) int {
	if scheme == "https" {
		return 443
	}
	return 80
}

// normalizePin accepts an empty pin or exactly 64 lowercase-or-uppercase
// hex characters and returns the lowercase form.
func normalizePin(pin string) (string, error) {
	pin = strings.TrimSpace(strings.ToLower(pin))
	if pin == "" {
		return "", nil
	}
	decoded, err := hex.DecodeString(pin)
	if err != nil || len(decoded) != sha256.Size {
		return "", &Refusal{ReasonPinInvalid}
	}
	return pin, nil
}

// IsRefusal reports whether err is a target refusal and returns its reason.
func IsRefusal(err error) (string, bool) {
	var refusal *Refusal
	if errors.As(err, &refusal) {
		return refusal.Reason, true
	}
	return "", false
}

// validName bounds a connection name to one printable line.
func validName(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 128 {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}
