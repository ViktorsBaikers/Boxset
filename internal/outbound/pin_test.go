package outbound

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"testing"
)

// trustServerPreservingPin is trustServer with the pin check kept: it adds
// the server's own certificate as the only root without replacing the
// transport's verified-peer hook, so both checks run as production runs
// them.
func trustServerPreservingPin(srv *httptest.Server) func(http.RoundTripper) http.RoundTripper {
	return func(transport http.RoundTripper) http.RoundTripper {
		built, ok := transport.(*http.Transport)
		if !ok {
			return transport
		}
		pool := x509.NewCertPool()
		pool.AddCert(srv.Certificate())
		if built.TLSClientConfig == nil {
			built.TLSClientConfig = &tls.Config{}
		}
		built.TLSClientConfig.RootCAs = pool
		return built
	}
}

// TestOutboundPinRotation proves the pin arm of a target: the correct pin
// admits the peer, a changed peer pin refuses with the presented pin named
// (the re-pin path), and saving that presented pin admits the rotated
// peer. Normal chain verification still runs underneath the pin.
func TestOutboundPinRotation(t *testing.T) {
	var served int
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		served++
		_, _ = fmt.Fprint(w, "secure")
	}))
	defer srv.Close()
	srv.Config.ErrorLog = quietLog
	port, err := strconv.Atoi(mustURL(t, srv.URL).Port())
	if err != nil {
		t.Fatalf("server port: %v", err)
	}
	resolver := newResolver(map[string][]netip.Addr{"example.com": addrs("127.0.0.1")})
	client, _ := newTestClient(resolver, trustServerPreservingPin(srv))
	actual := SPKIPin(srv.Certificate())
	if len(actual) != 64 {
		t.Fatalf("presented pin = %q, want 64 hex characters", actual)
	}
	target := &Target{
		Origin:  Origin{Scheme: "https", Host: "example.com", Port: port},
		Private: true,
		Pin:     actual,
	}
	op := func() Op {
		return Op{
			Name: "pin-test", Target: target, Method: http.MethodGet, Safe: true,
			URL: mustURL(t, "https://example.com:"+strconv.Itoa(port)+"/hook"),
		}
	}
	response, err := client.Do(context.Background(), op(), nil)
	if err != nil || response.Status != http.StatusOK || response.Body != "secure" {
		t.Fatalf("pinned call = %d %q (err %v), want the peer's answer", response.Status, response.Body, err)
	}
	if served != 1 {
		t.Fatalf("peer served %d, want 1", served)
	}

	target.Pin = strings.Repeat("0", 64)
	_, err = client.Do(context.Background(), op(), nil)
	refused := wantError(t, err, ReasonPinMismatch)
	if refused.Params["host"] != "example.com" || refused.Params["actual"] != actual {
		t.Fatalf("pin refusal params = %v, want host and the presented pin", refused.Params)
	}
	if served != 1 {
		t.Fatalf("peer served %d after the pin refusal, want no further send", served)
	}

	// Rotation is an explicit act: save the presented pin and the same
	// peer is admitted again.
	target.Pin = refused.Params["actual"]
	response, err = client.Do(context.Background(), op(), nil)
	if err != nil || response.Status != http.StatusOK {
		t.Fatalf("rotated call = %d (err %v), want admission", response.Status, err)
	}
	if served != 2 {
		t.Fatalf("peer served %d, want 2", served)
	}
}
