package signalr

import (
	"crypto/sha1" // RFC 6455 accept-key hash; not a security use.
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
)

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// ErrUpgradeInvalid refuses a request that is not a well-formed
// RFC 6455 opening handshake.
var ErrUpgradeInvalid = errors.New("compat_stream_upgrade_invalid")

// AcceptKey derives the Sec-WebSocket-Accept value for one client
// key (RFC 6455 §4.2.2): base64 of SHA-1(key || GUID).
func AcceptKey(clientKey string) string {
	sum := sha1.Sum([]byte(clientKey + wsGUID))
	return base64.StdEncoding.EncodeToString(sum[:])
}

// ValidateUpgrade checks the opening-handshake headers only. It
// proves transport shape, never authority and never a negotiate
// outcome; the caller still refuses negotiate per Negotiate.
func ValidateUpgrade(r *http.Request) error {
	if r.Method != http.MethodGet {
		return ErrUpgradeInvalid
	}
	if !headerHasToken(r.Header, "Upgrade", "websocket") || !headerHasToken(r.Header, "Connection", "upgrade") {
		return ErrUpgradeInvalid
	}
	if r.Header.Get("Sec-Websocket-Version") != "13" {
		return ErrUpgradeInvalid
	}
	key := r.Header.Get("Sec-Websocket-Key")
	raw, err := base64.StdEncoding.DecodeString(key)
	if err != nil || len(raw) != 16 {
		return ErrUpgradeInvalid
	}
	return nil
}

func headerHasToken(h http.Header, name, token string) bool {
	for _, v := range h.Values(name) {
		for _, part := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return true
			}
		}
	}
	return false
}
