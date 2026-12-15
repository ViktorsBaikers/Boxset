package outbound

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/ingest"
	"github.com/ViktorsBaikers/Boxset/internal/redact"
)

// quietLog silences a TLS test server's handshake diagnostics, which are expected
// whenever a certificate is refused.
var quietLog = log.New(io.Discard, "", 0)

// The environment proxy is read once, process-wide, on the first transport that asks.
// It is installed here, before any test dials, so a client that inherited it would
// answer every test by talking to a closed port rather than its origin.
func init() {
	for _, name := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy"} {
		_ = os.Setenv(name, "http://127.0.0.1:9")
	}
	_ = os.Setenv("NO_PROXY", "")
}

// TestOutboundDestinations proves AC-031: a wire request reaches only a validated
// destination. The environment's proxy never sees a request, a forbidden host
// digest is refused before it is resolved, a mutation's redirect is refused after
// exactly one request, a response body is decoded through the ingest owner's cap,
// and a refusal's text carries a marker where a sentinel was.
func TestOutboundDestinations(t *testing.T) {
	t.Run("the approved origin receives one request with the project user agent", func(t *testing.T) {
		var served int
		var agent string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			served++
			agent = r.Header.Get("User-Agent")
			_, _ = fmt.Fprint(w, "ok") // the test's body assertion reports a failed write
		}))
		defer srv.Close()
		client, slot := newTestClient(loopbackResolver(), nil)

		response, err := client.Do(context.Background(), Op{
			Target: approvedTarget(t, srv),
			Method: http.MethodGet,
			URL:    mustURL(t, srv.URL+"/items"),
			Safe:   true,
		}, nil)
		if err != nil {
			t.Fatalf("Do: %v", err)
		}
		if response.Status != http.StatusOK || response.Body != "ok" {
			t.Fatalf("response = %d %q, want 200 ok", response.Status, response.Body)
		}
		if served != 1 {
			t.Fatalf("server served %d requests, want 1", served)
		}
		if want := "Boxset/1.2.3 " + userAgentSuffix; agent != want {
			t.Fatalf("user agent = %q, want %q", agent, want)
		}
		if taken, released := slot.counts(); taken != 1 || released != 1 {
			t.Fatalf("slot taken/released = %d/%d, want one permit per physical send", taken, released)
		}
	})

	t.Run("the environment proxy is never used", func(t *testing.T) {
		var served int
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served++ }))
		defer srv.Close()
		port, err := strconv.Atoi(mustURL(t, srv.URL).Port())
		if err != nil {
			t.Fatalf("server port: %v", err)
		}
		// The destination is named, not a loopback literal, so a transport that
		// inherited the environment proxy would send this request to the closed port
		// the environment names instead of dialing the origin.
		resolver := newResolver(map[string][]netip.Addr{"proxy.test": addrs("127.0.0.1")})
		client, _ := newTestClient(resolver, nil)
		if _, err := client.Do(context.Background(), Op{
			Target: &Target{Origin: Origin{Scheme: "http", Host: "proxy.test", Port: port}, Private: true},
			Method: http.MethodGet,
			URL:    mustURL(t, "http://proxy.test:"+strconv.Itoa(port)+"/items"),
			Safe:   true,
		}, nil); err != nil {
			t.Fatalf("Do: %v", err)
		}
		if served != 1 {
			t.Fatalf("the origin served %d requests, want 1", served)
		}
	})

	t.Run("a forbidden host digest is refused before any lookup", func(t *testing.T) {
		digest := sha256.Sum256([]byte("forbidden.test"))
		resolver := newResolver(map[string][]netip.Addr{"sub.forbidden.test": addrs("192.0.2.10")})
		client := New(Config{
			Resolver:       resolver,
			Slot:           newSlot(4).take,
			Version:        "1.2.3",
			ForbiddenHosts: []string{hex.EncodeToString(digest[:])},
		})
		_, err := client.Do(context.Background(), Op{
			Target: &Target{Origin: Origin{Scheme: "http", Host: "sub.forbidden.test", Port: 80}},
			Method: http.MethodGet,
			URL:    mustURL(t, "http://sub.forbidden.test/feed"),
			Safe:   true,
		}, nil)
		refused := wantError(t, err, ReasonHostForbidden)
		if refused.Attempts != 0 {
			t.Fatalf("attempts = %d, want 0", refused.Attempts)
		}
		if asked := resolver.lookups("sub.forbidden.test"); asked != 0 {
			t.Fatalf("%d lookups, want none: the digest decides before resolution", asked)
		}
	})

	t.Run("a mutation's redirect is refused after one request", func(t *testing.T) {
		var served int
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			served++
			http.Redirect(w, r, "/moved", http.StatusSeeOther)
		}))
		defer srv.Close()
		client, _ := newTestClient(loopbackResolver(), nil)

		_, err := client.Do(context.Background(), Op{
			Target: approvedTarget(t, srv),
			Method: http.MethodPost,
			URL:    mustURL(t, srv.URL+"/items"),
			Body:   `{"title":"x"}`,
			Safe:   false,
		}, nil)
		refused := wantError(t, err, ReasonRedirectDenied)
		if served != 1 {
			t.Fatalf("server served %d requests, want exactly one", served)
		}
		if refused.Attempts != 1 {
			t.Fatalf("attempts = %d, want 1", refused.Attempts)
		}
	})

	t.Run("a mutation marked safe is still one wire request", func(t *testing.T) {
		var served int
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			served++
			http.Redirect(w, r, "/moved", http.StatusSeeOther)
		}))
		defer srv.Close()
		client, _ := newTestClient(loopbackResolver(), nil)

		// Safe is the caller's promise that the request may be repeated; a POST is
		// a mutation to its peer whatever the caller marked, so a hop would apply
		// its body a second time at another destination.
		_, err := client.Do(context.Background(), Op{
			Target: approvedTarget(t, srv),
			Method: http.MethodPost,
			URL:    mustURL(t, srv.URL+"/items"),
			Body:   `{"title":"x"}`,
			Safe:   true,
		}, nil)
		refused := wantError(t, err, ReasonRedirectDenied)
		if served != 1 {
			t.Fatalf("server served %d requests, want exactly one", served)
		}
		if refused.Attempts != 1 {
			t.Fatalf("attempts = %d, want 1", refused.Attempts)
		}
	})

	t.Run("a gzip body is decoded", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Encoding", "gzip")
			compressed := gzip.NewWriter(w)
			_, _ = compressed.Write([]byte("hello"))
			_ = compressed.Close()
		}))
		defer srv.Close()
		client, _ := newTestClient(loopbackResolver(), nil)
		response, err := client.Do(context.Background(), Op{
			Target: approvedTarget(t, srv),
			Method: http.MethodGet,
			URL:    mustURL(t, srv.URL+"/items"),
			Safe:   true,
		}, nil)
		if err != nil {
			t.Fatalf("Do: %v", err)
		}
		if response.Body != "hello" {
			t.Fatalf("body = %q, want hello", response.Body)
		}
	})

	t.Run("an unsupported encoding is the ingest owner's refusal", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Encoding", "br")
			_, _ = fmt.Fprint(w, "hello") // the test's body or status assertion reports a failed write
		}))
		defer srv.Close()
		client, _ := newTestClient(loopbackResolver(), nil)
		_, err := client.Do(context.Background(), Op{
			Target: approvedTarget(t, srv),
			Method: http.MethodGet,
			URL:    mustURL(t, srv.URL+"/items"),
			Safe:   true,
		}, nil)
		var refused *ingest.Error
		if !errors.As(err, &refused) || refused.Reason != "body_encoding_unsupported" {
			t.Fatalf("error = %v, want the ingest body_encoding_unsupported refusal", err)
		}
	})

	t.Run("a body past the decoded cap is the ingest owner's refusal", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			chunk := make([]byte, 1<<20)
			for written := 0; written <= maxBodyBytes; written += len(chunk) {
				if _, err := w.Write(chunk); err != nil {
					return
				}
			}
		}))
		defer srv.Close()
		client, _ := newTestClient(loopbackResolver(), nil)
		_, err := client.Do(context.Background(), Op{
			Target: approvedTarget(t, srv),
			Method: http.MethodGet,
			URL:    mustURL(t, srv.URL+"/items"),
			Safe:   true,
		}, nil)
		var refused *ingest.Error
		if !errors.As(err, &refused) || refused.Reason != "body_too_large" {
			t.Fatalf("error = %v, want the ingest body_too_large refusal", err)
		}
	})

	t.Run("a mutation's unusable 2xx body keeps its status and unknown outcome", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Encoding", "br")
			_, _ = fmt.Fprint(w, "hello") // the test's body or status assertion reports a failed write
		}))
		defer srv.Close()
		client, _ := newTestClient(loopbackResolver(), nil)
		_, err := client.Do(context.Background(), Op{
			Target: approvedTarget(t, srv),
			Method: http.MethodPost,
			URL:    mustURL(t, srv.URL+"/items"),
			Body:   `{"title":"x"}`,
			Safe:   false,
		}, nil)
		// The peer answered the write, so the 2xx and the unknown-outcome marker
		// reach the caller even though the body could not be used.
		refused := wantError(t, err, ReasonOutcomeUnknown)
		if !refused.Unknown {
			t.Fatalf("unknown = false, want the applied write marked unknown")
		}
		if refused.Attempts != 1 {
			t.Fatalf("attempts = %d, want 1", refused.Attempts)
		}
		if refused.Params["status"] != strconv.Itoa(http.StatusOK) {
			t.Fatalf("params = %v, want the 200 status", refused.Params)
		}
		if refused.Params["body"] != "body_encoding_unsupported" {
			t.Fatalf("params = %v, want the ingest reason", refused.Params)
		}
	})

	t.Run("a refusal renders a sentinel as a marker", func(t *testing.T) {
		const sentinel = "bxk_sentinel0123456789"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "http://"+sentinel+".hop.test/next?token="+sentinel)
			w.WriteHeader(http.StatusFound)
		}))
		defer srv.Close()
		client, _ := newTestClient(loopbackResolver(), nil)
		_, err := client.Do(context.Background(), Op{
			Target: approvedTarget(t, srv),
			Method: http.MethodGet,
			URL:    mustURL(t, srv.URL+"/items"),
			Safe:   true,
		}, nil)
		refused := wantError(t, err, ReasonRedirectDenied)
		rendered := refused.Error()
		if strings.Contains(rendered, sentinel) {
			t.Fatalf("rendered refusal = %q, want no sentinel", rendered)
		}
		if !strings.Contains(rendered, redact.Marker) {
			t.Fatalf("rendered refusal = %q, want a redaction marker", rendered)
		}
	})
	m14Census(t, "TestOutboundDestinations", 1)
}

// TestFinalStatusOutcomes proves the outcome contract of a final non-2xx: a read
// that authenticated nothing is auth_failed, a status a further identical request
// cannot change is rejected, a transient status a safe read repeats ends as the
// wire request budget those repeats spent, and 408/429/5xx is an unknown outcome
// that only a mutation's peer could already have applied.
func TestFinalStatusOutcomes(t *testing.T) {
	for _, outcome := range []struct {
		name    string
		method  string
		safe    bool
		status  int
		reason  string
		unknown bool
		// retried is a transient answer: a safe read sends it again until its wire
		// requests are spent, so the refusal is the call's budget rather than the
		// status the last attempt was answered with.
		retried bool
	}{
		{name: "a read answering 401", method: http.MethodGet, safe: true, status: http.StatusUnauthorized, reason: ReasonAuthFailed},
		{name: "a read answering 400", method: http.MethodGet, safe: true, status: http.StatusBadRequest, reason: ReasonRejected},
		{name: "a read answering 500", method: http.MethodGet, safe: true, status: http.StatusInternalServerError, reason: ReasonBudgetExhausted, retried: true},
		{name: "a read answering 429", method: http.MethodGet, safe: true, status: http.StatusTooManyRequests, reason: ReasonBudgetExhausted, retried: true},
		{name: "a mutation answering 401", method: http.MethodPost, status: http.StatusUnauthorized, reason: ReasonRejected},
		{name: "a mutation answering 400", method: http.MethodPost, status: http.StatusBadRequest, reason: ReasonRejected},
		{name: "a mutation answering 500", method: http.MethodPost, status: http.StatusInternalServerError, reason: ReasonOutcomeUnknown, unknown: true},
		{name: "a mutation answering 429", method: http.MethodPost, status: http.StatusTooManyRequests, reason: ReasonOutcomeUnknown, unknown: true},
	} {
		t.Run(outcome.name, func(t *testing.T) {
			var served int
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				served++
				w.WriteHeader(outcome.status)
			}))
			defer srv.Close()
			client, _ := newTestClient(loopbackResolver(), nil)

			_, err := client.Do(context.Background(), Op{
				Target: approvedTarget(t, srv),
				Method: outcome.method,
				URL:    mustURL(t, srv.URL+"/items"),
				Body:   bodyFor(outcome.method),
				Safe:   outcome.safe,
			}, nil)
			refused := wantError(t, err, outcome.reason)
			// A status answered at once is one wire request; a transient one is
			// sent again until the call may send no more.
			attempts, answered := 1, 1
			if outcome.retried {
				attempts, answered = maxWireRequests, maxWireRequests
			}
			if refused.Attempts != attempts {
				t.Fatalf("attempts = %d, want %d", refused.Attempts, attempts)
			}
			if refused.Unknown != outcome.unknown {
				t.Fatalf("unknown = %t, want %t", refused.Unknown, outcome.unknown)
			}
			if outcome.retried {
				if refused.Params["limit"] != "wire_requests" || refused.Params["max"] != strconv.Itoa(maxWireRequests) {
					t.Fatalf("params = %v, want the exhausted wire request budget", refused.Params)
				}
			} else if refused.Params["status"] != strconv.Itoa(outcome.status) {
				t.Fatalf("params = %v, want the %d status", refused.Params, outcome.status)
			}
			if served != answered {
				t.Fatalf("server served %d requests, want %d", served, answered)
			}
		})
	}

	t.Run("a request that cannot be built is refused before the wire", func(t *testing.T) {
		var served int
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served++ }))
		defer srv.Close()
		client, _ := newTestClient(loopbackResolver(), nil)

		_, err := client.Do(context.Background(), Op{
			Target: approvedTarget(t, srv),
			Method: "GET /items",
			URL:    mustURL(t, srv.URL+"/items"),
			Safe:   true,
		}, nil)
		// Nothing can leave this process for a request net/http refuses to build,
		// so no attempt is counted and no outcome is unknown.
		refused := wantError(t, err, ReasonRejected)
		if refused.Attempts != 0 {
			t.Fatalf("attempts = %d, want 0: no wire request was started", refused.Attempts)
		}
		if refused.Unknown {
			t.Fatalf("unknown = true, want a call that applied nothing")
		}
		if served != 0 {
			t.Fatalf("server served %d requests, want 0", served)
		}
	})
}

// TestStalledBodyReleasesSlot proves one attempt's whole exchange is bounded: a
// peer that answers and then stalls its body ends the call, releases the shared
// permit it held, and is reported by what the peer may have applied, not by an
// ingest refusal blaming the body's encoding.
func TestStalledBodyReleasesSlot(t *testing.T) {
	bounded := attemptTimeout
	attemptTimeout = 100 * time.Millisecond
	t.Cleanup(func() { attemptTimeout = bounded })

	release := make(chan struct{})
	stalling := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "64")
		_, _ = fmt.Fprint(w, "half") // the stall is the subject; a failed write still stalls
		w.(http.Flusher).Flush()
		<-release
	}))
	defer stalling.Close()
	defer close(release)

	for _, stalled := range []struct {
		name    string
		method  string
		safe    bool
		body    string
		unknown bool
	}{
		{name: "a stalled read", method: http.MethodGet, safe: true},
		{name: "a stalled mutation", method: http.MethodPost, body: `{"title":"x"}`, unknown: true},
	} {
		t.Run(stalled.name, func(t *testing.T) {
			client, slot := newTestClient(loopbackResolver(), nil)
			started := time.Now()
			_, err := client.Do(context.Background(), Op{
				Target: approvedTarget(t, stalling),
				Method: stalled.method,
				URL:    mustURL(t, stalling.URL+"/items"),
				Body:   stalled.body,
				Safe:   stalled.safe,
			}, nil)
			refused := wantError(t, err, ReasonOutcomeUnknown)
			if refused.Unknown != stalled.unknown {
				t.Fatalf("unknown = %t, want %t", refused.Unknown, stalled.unknown)
			}
			if refused.Attempts != 1 {
				t.Fatalf("attempts = %d, want 1", refused.Attempts)
			}
			if elapsed := time.Since(started); elapsed > 10*time.Second {
				t.Fatalf("call took %s, want the attempt bound to end it", elapsed)
			}
			if taken, released := slot.counts(); taken != 1 || released != 1 {
				t.Fatalf("slot taken/released = %d/%d, want the stalled exchange to release its permit", taken, released)
			}
		})
	}
}

// bodyFor is the body a method is exercised with, so a mutation carries one and a
// read does not.
func bodyFor(method string) string {
	if isMutation(method) {
		return `{"title":"x"}`
	}
	return ""
}

// TestCredentialsStayOnApprovedOrigin proves AC-031's credential scope: the secret
// reaches only the exact origin that owns it, in the header and the query that
// credential names, and a request bound for another origin is formed without it.
func TestCredentialsStayOnApprovedOrigin(t *testing.T) {
	const secret = "bxk_credential0123456789"
	newCredential := func() *Credential {
		return &Credential{
			Header: "Authorization",
			Query:  "apikey",
			Value:  func(context.Context) ([]byte, error) { return []byte(secret), nil },
		}
	}

	t.Run("the approved origin receives the header and the query", func(t *testing.T) {
		var authorization, apikey, page string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authorization = r.Header.Get("Authorization")
			apikey = r.URL.Query().Get("apikey")
			page = r.URL.Query().Get("page")
		}))
		defer srv.Close()
		client, _ := newTestClient(loopbackResolver(), nil)
		target := approvedTarget(t, srv)
		target.Credential = newCredential()
		if _, err := client.Do(context.Background(), Op{
			Target: target,
			Method: http.MethodGet,
			URL:    mustURL(t, srv.URL+"/items?page=2"),
			Safe:   true,
		}, nil); err != nil {
			t.Fatalf("Do: %v", err)
		}
		if authorization != secret {
			t.Fatalf("authorization = %q, want the credential", authorization)
		}
		if apikey != secret {
			t.Fatalf("apikey = %q, want the query credential", apikey)
		}
		if page != "2" {
			t.Fatalf("page = %q, want the caller's own query kept", page)
		}
	})

	t.Run("a hop to another origin is formed without the credential", func(t *testing.T) {
		var served int
		var authorization string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			served++
			authorization = r.Header.Get("Authorization")
			w.Header().Set("Location", "https://other.test/next")
			w.WriteHeader(http.StatusTemporaryRedirect)
		}))
		defer srv.Close()
		recorder := &recorder{allow: 1}
		client, _ := newTestClient(newResolver(map[string][]netip.Addr{
			"127.0.0.1":  addrs("127.0.0.1"),
			"other.test": addrs("192.0.2.10"),
		}), recorder.wrap())
		target := approvedTarget(t, srv)
		target.Credential = newCredential()
		if _, err := client.Do(context.Background(), Op{
			Target: target,
			Method: http.MethodGet,
			URL:    mustURL(t, srv.URL+"/items"),
			Safe:   true,
		}, nil); err == nil {
			t.Fatal("Do succeeded, want the recorded hop not to be forwarded")
		}
		if served != 1 || authorization != secret {
			t.Fatalf("approved origin served %d requests with %q, want one with the credential", served, authorization)
		}
		requests := recorder.requests()
		if len(requests) != 2 {
			t.Fatalf("recorded %d requests, want the request and its hop", len(requests))
		}
		hop := requests[1]
		if header := hop.header.Get("Authorization"); header != "" {
			t.Fatalf("hop authorization = %q, want none", header)
		}
		if strings.Contains(hop.url, secret) || strings.Contains(hop.url, "apikey") {
			t.Fatalf("hop url = %q, want no credential", hop.url)
		}
	})

	t.Run("a cookie credential stays on the approved origin", func(t *testing.T) {
		var served int
		var cookie string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			served++
			cookie = r.Header.Get("Cookie")
			w.Header().Set("Location", "https://other.test/next")
			w.WriteHeader(http.StatusTemporaryRedirect)
		}))
		defer srv.Close()
		recorder := &recorder{allow: 1}
		client, _ := newTestClient(newResolver(map[string][]netip.Addr{
			"127.0.0.1":  addrs("127.0.0.1"),
			"other.test": addrs("192.0.2.10"),
		}), recorder.wrap())
		target := approvedTarget(t, srv)
		// A peer may carry its credential in a cookie; the request itself carries
		// none otherwise, so the approved origin having one is what makes the hop's
		// absence discriminating.
		target.Credential = &Credential{
			Header: "Cookie",
			Value:  func(context.Context) ([]byte, error) { return []byte("session=" + secret), nil },
		}
		if _, err := client.Do(context.Background(), Op{
			Target: target,
			Method: http.MethodGet,
			URL:    mustURL(t, srv.URL+"/items"),
			Safe:   true,
		}, nil); err == nil {
			t.Fatal("Do succeeded, want the recorded hop not to be forwarded")
		}
		if served != 1 || cookie != "session="+secret {
			t.Fatalf("approved origin served %d requests with cookie %q, want one with the credential", served, cookie)
		}
		requests := recorder.requests()
		if len(requests) != 2 {
			t.Fatalf("recorded %d requests, want the request and its hop", len(requests))
		}
		if header := requests[1].header.Get("Cookie"); header != "" {
			t.Fatalf("hop cookie = %q, want none", header)
		}
	})

	t.Run("a request whose origin is not the target's carries nothing", func(t *testing.T) {
		var served int
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served++ }))
		defer srv.Close()
		server := mustURL(t, srv.URL)
		port, err := strconv.Atoi(server.Port())
		if err != nil {
			t.Fatalf("server port: %v", err)
		}
		recorder := &recorder{allow: 0}
		client, _ := newTestClient(loopbackResolver(), recorder.wrap())
		target := &Target{
			Origin:     Origin{Scheme: server.Scheme, Host: server.Hostname(), Port: port + 1},
			Private:    true,
			Credential: newCredential(),
		}
		if _, err := client.Do(context.Background(), Op{
			Target: target,
			Method: http.MethodGet,
			URL:    mustURL(t, srv.URL+"/items"),
			Safe:   true,
		}, nil); err == nil {
			t.Fatal("Do succeeded, want the recorded request not to be forwarded")
		}
		requests := recorder.requests()
		if len(requests) != 1 {
			t.Fatalf("recorded %d requests, want 1", len(requests))
		}
		if header := requests[0].header.Get("Authorization"); header != "" {
			t.Fatalf("authorization = %q, want none for another origin", header)
		}
		if strings.Contains(requests[0].url, secret) || strings.Contains(requests[0].url, "apikey") {
			t.Fatalf("url = %q, want no credential", requests[0].url)
		}
		if served != 0 {
			t.Fatalf("server served %d requests, want 0", served)
		}
	})

	t.Run("userinfo in the request URL is never sent", func(t *testing.T) {
		var authorization string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authorization = r.Header.Get("Authorization")
		}))
		defer srv.Close()
		port, err := strconv.Atoi(mustURL(t, srv.URL).Port())
		if err != nil {
			t.Fatalf("server port: %v", err)
		}
		client, _ := newTestClient(loopbackResolver(), nil)
		if _, err := client.Do(context.Background(), Op{
			Target: &Target{Origin: Origin{Scheme: "http", Host: "127.0.0.1", Port: port}, Private: true},
			Method: http.MethodGet,
			URL:    mustURL(t, "http://"+secret+":"+secret+"@127.0.0.1:"+strconv.Itoa(port)+"/items"),
			Safe:   true,
		}, nil); err != nil {
			t.Fatalf("Do: %v", err)
		}
		if authorization != "" {
			t.Fatalf("authorization = %q, want none: URL userinfo is not a scoped credential", authorization)
		}
	})

	t.Run("a trailing root dot names the same origin", func(t *testing.T) {
		var authorization string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authorization = r.Header.Get("Authorization")
		}))
		defer srv.Close()
		port, err := strconv.Atoi(mustURL(t, srv.URL).Port())
		if err != nil {
			t.Fatalf("server port: %v", err)
		}
		client, _ := newTestClient(loopbackResolver(), nil)
		target := &Target{
			Origin:     Origin{Scheme: "http", Host: "127.0.0.1", Port: port},
			Private:    true,
			Credential: newCredential(),
		}
		if _, err := client.Do(context.Background(), Op{
			Target: target,
			Method: http.MethodGet,
			URL:    mustURL(t, "http://127.0.0.1.:"+strconv.Itoa(port)+"/items"),
			Safe:   true,
		}, nil); err != nil {
			t.Fatalf("Do: %v", err)
		}
		if authorization != secret {
			t.Fatalf("authorization = %q, want the credential: the root dot names the approved origin", authorization)
		}
	})

	t.Run("a homograph of the approved host is another origin", func(t *testing.T) {
		var served int
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served++ }))
		defer srv.Close()
		port, err := strconv.Atoi(mustURL(t, srv.URL).Port())
		if err != nil {
			t.Fatalf("server port: %v", err)
		}
		client, _ := newTestClient(loopbackResolver(), nil)
		target := &Target{
			Origin:     Origin{Scheme: "http", Host: "127.0.0.1", Port: port},
			Private:    true,
			Credential: newCredential(),
		}
		_, err = client.Do(context.Background(), Op{
			Target: target,
			Method: http.MethodGet,
			URL:    mustURL(t, "http://127.0.0.1\u3002:"+strconv.Itoa(port)+"/items"),
			Safe:   true,
		}, nil)
		_ = wantError(t, err, ReasonDialDenied) // the helper fails the test itself
		if served != 0 {
			t.Fatalf("the approved origin served %d requests, want 0: a homograph is not approved", served)
		}
	})

	t.Run("a credential that cannot be produced is refused without its text", func(t *testing.T) {
		var served int
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served++ }))
		defer srv.Close()
		client, slot := newTestClient(loopbackResolver(), nil)
		// The reader's own text is not a token the redactor masks, so its absence
		// proves the refusal never renders it rather than that it was masked late.
		const readerText = "qa-Zx9-reader-probe"
		target := approvedTarget(t, srv)
		target.Credential = &Credential{
			Header: "Authorization",
			Value:  func(context.Context) ([]byte, error) { return nil, errors.New("reader failed for " + readerText) },
		}
		_, err := client.Do(context.Background(), Op{
			Target: target,
			Method: http.MethodGet,
			URL:    mustURL(t, srv.URL+"/items"),
			Safe:   true,
		}, nil)
		refused := wantError(t, err, ReasonAuthFailed)
		if strings.Contains(refused.Error(), readerText) {
			t.Fatalf("rendered refusal = %q, want no reader text", refused.Error())
		}
		if refused.Params["credential"] != "unavailable" {
			t.Fatalf("params = %v, want the fixed unavailable credential", refused.Params)
		}
		if served != 0 {
			t.Fatalf("server served %d requests, want 0", served)
		}
		if taken, released := slot.counts(); taken != 1 || released != 1 {
			t.Fatalf("slot taken/released = %d/%d, want the refused send to release its permit", taken, released)
		}
	})
	m14Census(t, "TestCredentialsStayOnApprovedOrigin", 1)
}

// wantError requires err to be the client's refusal with reason.
func wantError(t *testing.T, err error, reason string) *Error {
	t.Helper()
	var refused *Error
	if !errors.As(err, &refused) {
		t.Fatalf("error = %v, want *outbound.Error with reason %s", err, reason)
	}
	if refused.Reason != reason {
		t.Fatalf("reason = %s, want %s (%v)", refused.Reason, reason, err)
	}
	return refused
}

// addrs parses one resolver answer.
func addrs(written ...string) []netip.Addr {
	parsed := make([]netip.Addr, 0, len(written))
	for _, text := range written {
		parsed = append(parsed, netip.MustParseAddr(text))
	}
	return parsed
}

// tableResolver is the injected Resolver: a name maps to a fixed answer, a test can
// change that answer between lookups to model a DNS flip, and every question is
// recorded so a refusal before resolution is provable.
type tableResolver struct {
	mu      sync.Mutex
	answers map[string][]netip.Addr
	asked   []string
}

func newResolver(answers map[string][]netip.Addr) *tableResolver {
	return &tableResolver{answers: answers}
}

// loopbackResolver answers the loopback name an httptest server is reached by.
func loopbackResolver() *tableResolver {
	return newResolver(map[string][]netip.Addr{"127.0.0.1": addrs("127.0.0.1")})
}

func (r *tableResolver) LookupNetIP(_ context.Context, network, host string) ([]netip.Addr, error) {
	if network != "ip" {
		return nil, fmt.Errorf("lookup network = %q, want ip", network)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.asked = append(r.asked, host)
	answer, found := r.answers[host]
	if !found {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	return answer, nil
}

// answer changes one name's answer.
func (r *tableResolver) answer(host string, written ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.answers[host] = addrs(written...)
}

// lookups counts the questions asked about host.
func (r *tableResolver) lookups(host string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	count := 0
	for _, asked := range r.asked {
		if asked == host {
			count++
		}
	}
	return count
}

// testSlot is the counted Slot these tests pass: a fixed capacity with no queue, so
// a send either takes its one permit or is refused, and the counts show one permit
// per physical send.
type testSlot struct {
	mu       sync.Mutex
	free     int
	taken    int
	released int
}

func newSlot(capacity int) *testSlot { return &testSlot{free: capacity} }

func (s *testSlot) take(context.Context) (func(), error) {
	s.mu.Lock()
	if s.free == 0 {
		s.mu.Unlock()
		return nil, errors.New("no free slot")
	}
	s.free--
	s.taken++
	s.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.free++
			s.released++
		})
	}, nil
}

func (s *testSlot) counts() (taken, released int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.taken, s.released
}

// newTestClient is the client under test: it resolves through the injected table,
// takes one permit per send from a slot with room, and lets a test wrap the
// transport.
func newTestClient(resolver Resolver, wrap func(http.RoundTripper) http.RoundTripper) (*Client, *testSlot) {
	slot := newSlot(4)
	return New(Config{Resolver: resolver, Slot: slot.take, Version: "1.2.3", Transport: wrap}), slot
}

func mustURL(t *testing.T, written string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(written)
	if err != nil {
		t.Fatalf("parse %q: %v", written, err)
	}
	return parsed
}

// approvedTarget is the exact origin of srv, approved for private addresses because
// these tests dial loopback.
func approvedTarget(t *testing.T, srv *httptest.Server) *Target {
	t.Helper()
	server := mustURL(t, srv.URL)
	port, err := strconv.Atoi(server.Port())
	if err != nil {
		t.Fatalf("server port in %q: %v", srv.URL, err)
	}
	return &Target{
		ID:      "approved",
		Origin:  Origin{Scheme: server.Scheme, Host: server.Hostname(), Port: port},
		Private: true,
	}
}

// trustServer is the Do-level TLS seam: it installs that server's own certificate
// as the only root so a call's own behavior is observed without a handshake
// failing on an unknown authority. It is never the proof of verification itself:
// TestTransportVerifiesCertificate exercises newTransport with no wrap at all.
func trustServer(srv *httptest.Server) func(http.RoundTripper) http.RoundTripper {
	return func(transport http.RoundTripper) http.RoundTripper {
		built, ok := transport.(*http.Transport)
		if !ok {
			return transport
		}
		pool := x509.NewCertPool()
		pool.AddCert(srv.Certificate())
		built.TLSClientConfig = &tls.Config{RootCAs: pool}
		return built
	}
}

// sentRequest is one request the transport was given.
type sentRequest struct {
	url    string
	header http.Header
}

// errRecordedOnly stops a request after it was recorded, so a hop can be observed
// without dialing it.
var errRecordedOnly = errors.New("recorder: recorded and not forwarded")

// recorder is the transport wrap seam: it records the request the transport is about
// to send and forwards it while allow is not used up. A later request is recorded and
// then refused.
type recorder struct {
	allow int
	inner http.RoundTripper
	mu    sync.Mutex
	sent  []sentRequest
}

// wrap installs the recorder on the transport the client built.
func (r *recorder) wrap() func(http.RoundTripper) http.RoundTripper {
	return func(transport http.RoundTripper) http.RoundTripper {
		r.inner = transport
		return r
	}
}

func (r *recorder) RoundTrip(request *http.Request) (*http.Response, error) {
	r.mu.Lock()
	r.sent = append(r.sent, sentRequest{url: request.URL.String(), header: request.Header.Clone()})
	forward := len(r.sent) <= r.allow
	r.mu.Unlock()
	if !forward {
		return nil, errRecordedOnly
	}
	return r.inner.RoundTrip(request)
}

// requests is what the transport was given so far.
func (r *recorder) requests() []sentRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.sent)
}

// policyOp is one source read under a configured allowance of kind.
func policyOp(t *testing.T, srv *httptest.Server, indexer string, kind BudgetKind, limit, window uint32, revision int64) Op {
	t.Helper()
	op := opFor(t, srv)
	op.Budget = Budget{Indexer: indexer, Policy: &Policy{Kind: kind, Limit: limit, WindowSeconds: window, Revision: revision}}
	return op
}

// policyCharge charges op at hop and returns the wait it asked for.
func policyCharge(t *testing.T, client *Client, op Op, hop *url.URL) time.Duration {
	t.Helper()
	delay, release, refusal := client.charge(op, hop, 0)
	if refusal != nil {
		t.Fatalf("charge under %+v: %v", op.Budget.Policy, refusal)
	}
	release()
	return delay
}

// TestM06PhysicalBudget proves the configured source allowance is charged before
// every physical send and that cache reclamation never replenishes debt.
func TestM06PhysicalBudget(t *testing.T) {
	t.Run("different api and grab policies keep separate allowances", func(t *testing.T) {
		var served atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			served.Add(1)
		}))
		defer srv.Close()
		clock := newClock(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
		client, _ := newClockClient(t, clock, loopbackResolver(), nil)
		hop := mustURL(t, srv.URL+"/items")
		api := policyOp(t, srv, "source-a", BudgetAPI, 1, 100, 1)
		grab := policyOp(t, srv, "source-a", BudgetGrab, 1, 100, 1)

		if delay := policyCharge(t, client, api, hop); delay != 0 {
			t.Fatalf("first api charge waited %s", delay)
		}
		if delay := policyCharge(t, client, grab, hop); delay != 0 {
			t.Fatalf("the grab allowance was spent by the api charge: waited %s", delay)
		}
		if delay := policyCharge(t, client, api, hop); delay <= 0 {
			t.Fatalf("the second api charge waited %s, want the spent api token", delay)
		}
		if delay := policyCharge(t, client, grab, hop); delay <= 0 {
			t.Fatalf("the second grab charge waited %s, want the spent grab token", delay)
		}
		if served.Load() != 0 {
			t.Fatalf("charges dialed %d times, want none", served.Load())
		}
	})

	t.Run("a policy edit keeps debt and same-revision changes refuse", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		defer srv.Close()
		clock := newClock(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
		client, _ := newClockClient(t, clock, loopbackResolver(), nil)
		hop := mustURL(t, srv.URL+"/items")
		first := policyOp(t, srv, "source-b", BudgetAPI, 1, 100, 1)
		if delay := policyCharge(t, client, first, hop); delay != 0 {
			t.Fatalf("first charge waited %s", delay)
		}
		// Revision 2 widens the burst, but the spent token stays spent: a fresh
		// limiter at this instant would admit at once.
		edited := policyOp(t, srv, "source-b", BudgetAPI, 4, 100, 2)
		if delay := policyCharge(t, client, edited, hop); delay <= 0 {
			t.Fatalf("the widened burst refilled the spent token: waited %s", delay)
		}
		conflict := policyOp(t, srv, "source-b", BudgetAPI, 5, 100, 2)
		_, _, refusal := client.charge(conflict, hop, 0)
		if refusal == nil || refusal.Reason != ReasonPolicyConflict || refusal.Params["policy"] != "revision" {
			t.Fatalf("a same-revision change = %v, want policy_conflict revision", refusal)
		}
		stale := policyOp(t, srv, "source-b", BudgetAPI, 1, 100, 1)
		_, _, refusal = client.charge(stale, hop, 0)
		if refusal == nil || refusal.Reason != ReasonPolicyConflict || refusal.Params["policy"] != "revision" {
			t.Fatalf("a stale revision = %v, want policy_conflict revision", refusal)
		}
	})

	t.Run("long_window_eviction keeps weekly debt", func(t *testing.T) {
		var served atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			served.Add(1)
			_, _ = fmt.Fprint(w, "ok")
		}))
		defer srv.Close()
		clock := newClock(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
		client, _ := newClockClient(t, clock, loopbackResolver(), nil)
		hop := mustURL(t, srv.URL+"/items")
		source := policyOp(t, srv, "weekly", BudgetAPI, 1, 604800, 1)
		if delay := policyCharge(t, client, source, hop); delay != 0 {
			t.Fatalf("the weekly token waited %s", delay)
		}
		clock.advance(900 * time.Second)
		// Fill the cache with justified keys that have also spent their allowance,
		// accounting for the shared host ceiling key.
		for i := 0; i < budgetKeys-2; i++ {
			op := policyOp(t, srv, "pressure-"+strconv.Itoa(i), BudgetAPI, 1, 604800, 1)
			policyCharge(t, client, op, hop)
		}
		if keys := client.budget.size(); keys != budgetKeys {
			t.Fatalf("budget keys = %d, want the recorded %d", keys, budgetKeys)
		}
		fresh := policyOp(t, srv, "fresh-key", BudgetAPI, 1, 604800, 1)
		_, _, refusal := client.charge(fresh, hop, 0)
		if refusal == nil || refusal.Reason != ReasonBudgetExhausted || refusal.Params["limit"] != "budget_keys" {
			t.Fatalf("a new key at the bound = %v, want budget_keys", refusal)
		}
		before := served.Load()
		// The same source and kind through another accepted query: a fresh limiter
		// would admit at once, but the retained weekly token is still spent.
		other := policyOp(t, srv, "weekly", BudgetAPI, 1, 604800, 1)
		other.URL = mustURL(t, srv.URL+"/items?q=second")
		if _, err := client.Do(t.Context(), other, nil); err == nil {
			t.Fatal("the second weekly query sent, want the retained debt to refuse it")
		} else if refusal := wantError(t, err, ReasonBudgetExhausted); refusal.Params["wait"] == "" {
			t.Fatalf("refusal = %+v, want the owed wait", refusal)
		}
		if served.Load() != before {
			t.Fatalf("the refused query dialed %d times", served.Load()-before)
		}
		// A fully refilled, idle, hold-free key is safe to reclaim: recreating it
		// cannot improve its allowance.
		clock.advance(2 * 604800 * time.Second)
		if keys := client.budget.size(); keys > budgetKeys {
			t.Fatalf("budget keys = %d above the bound", keys)
		}
		refilled := policyOp(t, srv, "weekly", BudgetAPI, 1, 604800, 1)
		if delay := policyCharge(t, client, refilled, hop); delay != 0 {
			t.Fatalf("the refilled weekly token waited %s", delay)
		}
	})

	t.Run("a hold on the own key does not hold a sibling policy", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		defer srv.Close()
		clock := newClock(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
		client, _ := newClockClient(t, clock, loopbackResolver(), nil)
		hop := mustURL(t, srv.URL+"/items")
		api := policyOp(t, srv, "source-c", BudgetAPI, 10, 10, 1)
		grab := policyOp(t, srv, "source-c", BudgetGrab, 10, 10, 1)
		if delay := policyCharge(t, client, api, hop); delay != 0 {
			t.Fatalf("the first api charge waited %s", delay)
		}
		if refusal := client.backoff(api, hop, http.StatusTooManyRequests, retryHeader(30), 1, 1, clock.now().Add(time.Hour)); refusal != nil {
			t.Fatalf("backoff: %v", refusal)
		}
		if delay := policyCharge(t, client, grab, hop); delay != 0 {
			t.Fatalf("the grab key waited %s behind the api hold", delay)
		}
		if delay := policyCharge(t, client, api, hop); delay < 30*time.Second {
			t.Fatalf("the api key waited %s, want its own 30s hold", delay)
		}
	})
}

// streamPeakHeap samples the live heap inside a streamed read, so a whole-body
// copy shows up before the call returns.
type streamPeakHeap struct {
	every int
	count int
	peak  uint64
}

func (p *streamPeakHeap) sample() {
	p.count++
	if p.every > 1 && p.count%p.every != 0 {
		return
	}
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	if stats.HeapAlloc > p.peak {
		p.peak = stats.HeapAlloc
	}
}

// streamSamplingReader reports every read to a peak sampler.
type streamSamplingReader struct {
	r       io.Reader
	sampler *streamPeakHeap
}

func (s streamSamplingReader) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	s.sampler.sample()
	return n, err
}

// settledStreamHeap returns the live heap after a collection.
func settledStreamHeap() uint64 {
	runtime.GC()
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	return stats.HeapAlloc
}

// streamHeapAllowance is fixed before any measurement: a streamed body may not add
// more than this, whatever its total size.
const streamHeapAllowance = 8 << 20

// assertStreamGrowth requires the sampler to have fired at least once and the
// sampled peak and retained heap to stay inside the fixed allowance above a
// settled baseline. A sampler that never fired proves nothing, so it fails
// rather than reporting zero growth.
func assertStreamGrowth(t *testing.T, before uint64, sampler *streamPeakHeap, what string) {
	t.Helper()
	if sampler.count == 0 {
		t.Fatalf("the %s oracle sampled no reads", what)
	}
	if grew := int64(sampler.peak) - int64(before); grew >= streamHeapAllowance {
		t.Fatalf("the %s peaked %d bytes above the baseline", what, grew)
	}
	if grew := int64(settledStreamHeap()) - int64(before); grew >= streamHeapAllowance {
		t.Fatalf("the %s retained %d bytes above the baseline", what, grew)
	}
}

// generatedStream yields n copies of one byte without holding them.
type generatedStream struct {
	b byte
	n int64
}

func (g *generatedStream) Read(p []byte) (int, error) {
	if g.n == 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > g.n {
		p = p[:g.n]
	}
	for i := range p {
		p[i] = g.b
	}
	g.n -= int64(len(p))
	return len(p), nil
}

// countedSource is one BodySource whose opens and reader closes are counted, so a
// proof shows one fresh reader per physical attempt and no leaked handle.
type countedSource struct {
	length  int64
	sampler *streamPeakHeap
	opens   atomic.Int64
	closes  atomic.Int64
}

func (s *countedSource) open(context.Context) (io.ReadCloser, error) {
	s.opens.Add(1)
	var reader io.Reader = &generatedStream{b: 'u', n: s.length}
	if s.sampler != nil {
		reader = streamSamplingReader{r: reader, sampler: s.sampler}
	}
	return &countedReadCloser{reader: reader, closes: &s.closes}, nil
}

type countedReadCloser struct {
	reader io.Reader
	closes *atomic.Int64
}

func (c *countedReadCloser) Read(p []byte) (int, error) { return c.reader.Read(p) }
func (c *countedReadCloser) Close() error {
	c.closes.Add(1)
	return nil
}

// cannedTransport answers every request with one prepared response and counts it.
type cannedTransport struct {
	status   int
	header   http.Header
	body     func() io.ReadCloser
	err      error
	requests atomic.Int64
}

func (c *cannedTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	c.requests.Add(1)
	if c.err != nil {
		return nil, c.err
	}
	header := c.header.Clone()
	if header == nil {
		header = http.Header{}
	}
	return &http.Response{StatusCode: c.status, Header: header, Body: c.body(), Request: request}, nil
}

// cancelingBody serves a fixed prefix, cancels the caller's context, then reports
// that context error while remembering its own close.
type cancelingBody struct {
	ctx       context.Context
	cancel    context.CancelFunc
	remaining int
	closed    atomic.Bool
}

func (b *cancelingBody) Read(p []byte) (int, error) {
	if b.remaining == 0 {
		return 0, b.ctx.Err()
	}
	n := min(len(p), b.remaining)
	for i := range n {
		p[i] = 'x'
	}
	b.remaining -= n
	if b.remaining == 0 {
		b.cancel()
	}
	return n, nil
}

func (b *cancelingBody) Close() error {
	b.closed.Store(true)
	return nil
}

// timeoutBody serves one byte, then reports the attempt's deadline as a body read
// failure.
type timeoutBody struct {
	served bool
}

func (b *timeoutBody) Read(p []byte) (int, error) {
	if !b.served {
		b.served = true
		if len(p) > 0 {
			p[0] = 'x'
			return 1, nil
		}
	}
	return 0, context.DeadlineExceeded
}

func (b *timeoutBody) Close() error { return nil }

// blockingTransport waits for its request context to end, so a cancelled upload
// observes the source close and the mutation classification.
type blockingTransport struct {
	started chan struct{}
	once    sync.Once
}

func (b *blockingTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	b.once.Do(func() { close(b.started) })
	<-request.Context().Done()
	return nil, request.Context().Err()
}

// cannedTarget is one approved origin reached through a canned transport.
func cannedTarget() *Target {
	return &Target{ID: "approved", Origin: Origin{Scheme: "http", Host: "origin.test", Port: 80}, Private: true}
}

// streamSink consumes one response into discard while sampling its peak heap.
func streamSink(cap int64, sampler *streamPeakHeap) BodySink {
	return BodySink{MaxDecodedBytes: cap, Consume: func(_ context.Context, r io.Reader) error {
		_, err := io.Copy(io.Discard, streamSamplingReader{r: r, sampler: sampler})
		return err
	}}
}

// gzipMember writes data as one complete gzip member.
func gzipMember(t *testing.T, data []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	writer := gzip.NewWriter(&out)
	if _, err := writer.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// TestGrabStreamTransport proves the additive streamed body path: a large
// download is not buffered, an upload opens one fresh source per physical attempt,
// both exact caps and one byte past them are honoured, gzip consumes exactly one
// complete member, and a sink error or cancellation keeps the read's own
// classification while a mutation keeps its unknown outcome.
func TestGrabStreamTransport(t *testing.T) {
	payload := bytes.Repeat([]byte("nzb-segment\n"), 1<<13)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/download":
			_, _ = w.Write(payload)
		case "/stream":
			size, _ := strconv.ParseInt(r.URL.Query().Get("bytes"), 10, 64)
			_, _ = io.Copy(w, &generatedStream{b: 'x', n: size})
		case "/gzip":
			w.Header().Set("Content-Encoding", "gzip")
			_, _ = w.Write(gzipMember(t, payload))
		case "/gzip-trailing":
			w.Header().Set("Content-Encoding", "gzip")
			_, _ = w.Write(gzipMember(t, payload))
			_, _ = w.Write([]byte("trailing"))
		case "/gzip-member2":
			w.Header().Set("Content-Encoding", "gzip")
			_, _ = w.Write(gzipMember(t, payload))
			_, _ = w.Write(gzipMember(t, []byte("second")))
		case "/gzip-broken":
			w.Header().Set("Content-Encoding", "gzip")
			_, _ = w.Write([]byte("not gzip"))
		case "/encoding":
			w.Header().Set("Content-Encoding", "br")
			_, _ = w.Write([]byte("x"))
		case "/too-large":
			_, _ = w.Write(make([]byte, 4096))
		case "/redirect":
			w.Header().Set("Location", "/download")
			w.WriteHeader(http.StatusFound)
		case "/upload":
			if r.ContentLength != int64(len(payload)) {
				t.Errorf("upload Content-Length %d, want %d", r.ContentLength, len(payload))
			}
			got, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("read upload: %v", err)
			}
			if !bytes.Equal(got, bytes.Repeat([]byte("u"), len(payload))) {
				t.Errorf("upload body differs (%d bytes)", len(got))
			}
			w.WriteHeader(http.StatusCreated)
		case "/upload-fail":
			w.WriteHeader(http.StatusInternalServerError)
		case "/upload-large":
			want, _ := strconv.ParseInt(r.URL.Query().Get("bytes"), 10, 64)
			got, err := io.Copy(io.Discard, r.Body)
			if err != nil {
				t.Errorf("read large upload: %v", err)
			}
			if got != want {
				t.Errorf("large upload = %d bytes, want %d", got, want)
			}
			w.WriteHeader(http.StatusCreated)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	client, _ := newTestClient(loopbackResolver(), nil)

	t.Run("a large download is not buffered", func(t *testing.T) {
		const big = 32 << 20
		for _, size := range []int64{4 << 20, big} {
			before := settledStreamHeap()
			sampler := &streamPeakHeap{every: 1, peak: before}
			response, err := client.Do(context.Background(), Op{
				Target: approvedTarget(t, srv), Method: http.MethodGet,
				URL: mustURL(t, srv.URL+"/stream?bytes="+strconv.FormatInt(size, 10)), Safe: true,
				ResponseBody: &BodySink{MaxDecodedBytes: size, Consume: func(_ context.Context, r io.Reader) error {
					_, err := io.Copy(io.Discard, streamSamplingReader{r: r, sampler: sampler})
					return err
				}},
			}, nil)
			if err != nil {
				t.Fatalf("the %d-byte stream: %v", size, err)
			}
			if response.Body != "" || response.Status != http.StatusOK {
				t.Fatalf("the %d-byte stream was buffered (%d bytes, status %d)", size, len(response.Body), response.Status)
			}
			assertStreamGrowth(t, before, sampler, "download")
			t.Logf("peak heap growth over a %d-byte download: %d bytes", size, sampler.peak-before)
		}
	})
	t.Run("an upload opens one fresh source per physical attempt", func(t *testing.T) {
		source := &countedSource{length: int64(len(payload))}
		_, err := client.Do(context.Background(), Op{
			Target: approvedTarget(t, srv), Method: http.MethodPost,
			URL: mustURL(t, srv.URL+"/upload"), RequestBody: &BodySource{Length: source.length, Open: source.open},
		}, nil)
		if err != nil {
			t.Fatalf("upload: %v", err)
		}
		if opens, closes := source.opens.Load(), source.closes.Load(); opens != 1 || closes != 1 {
			t.Fatalf("source opened/closed = %d/%d, want one physical attempt", opens, closes)
		}
	})
	t.Run("a large upload is not buffered", func(t *testing.T) {
		const size = 16 << 20
		before := settledStreamHeap()
		sampler := &streamPeakHeap{every: 1, peak: before}
		source := &countedSource{length: size, sampler: sampler}
		_, err := client.Do(context.Background(), Op{
			Target: approvedTarget(t, srv), Method: http.MethodPost,
			URL: mustURL(t, srv.URL+"/upload-large?bytes="+strconv.Itoa(size)), RequestBody: &BodySource{Length: size, Open: source.open},
		}, nil)
		if err != nil {
			t.Fatalf("large upload: %v", err)
		}
		if opens, closes := source.opens.Load(), source.closes.Load(); opens != 1 || closes != 1 {
			t.Fatalf("source opened/closed = %d/%d, want one physical attempt", opens, closes)
		}
		assertStreamGrowth(t, before, sampler, "upload")
		t.Logf("peak heap growth over a %d-byte upload: %d bytes", size, sampler.peak-before)
	})
	t.Run("a failed mutation opens only its one attempt and closes it", func(t *testing.T) {
		source := &countedSource{length: 1024}
		_, err := client.Do(context.Background(), Op{
			Target: approvedTarget(t, srv), Method: http.MethodPost,
			URL: mustURL(t, srv.URL+"/upload-fail"), RequestBody: &BodySource{Length: source.length, Open: source.open},
		}, nil)
		_ = wantError(t, err, ReasonOutcomeUnknown)
		if opens, closes := source.opens.Load(), source.closes.Load(); opens != 1 || closes != 1 {
			t.Fatalf("source opened/closed = %d/%d, want one closed attempt", opens, closes)
		}
	})
	t.Run("a sink refusal keeps the read's own error", func(t *testing.T) {
		sentinel := errors.New("the sink refused the artifact")
		sink := BodySink{MaxDecodedBytes: 1 << 20, Consume: func(context.Context, io.Reader) error { return sentinel }}
		_, err := client.Do(context.Background(), Op{
			Target: approvedTarget(t, srv), Method: http.MethodGet,
			URL: mustURL(t, srv.URL+"/download"), Safe: true, ResponseBody: &sink,
		}, nil)
		if !errors.Is(err, sentinel) {
			t.Fatalf("sink error = %v, want its own refusal", err)
		}
		var refused *Error
		if errors.As(err, &refused) {
			t.Fatalf("a read sink refusal became %+v", refused)
		}
	})
	t.Run("a streamed transport error is redacted and stays a read", func(t *testing.T) {
		transport := &cannedTransport{err: &url.Error{
			Op:  "Get",
			URL: "http://origin.test/x?apikey=secret",
			Err: errors.New("the connection ended"),
		}}
		client, _ := newTestClient(loopbackResolver(), func(http.RoundTripper) http.RoundTripper { return transport })
		sink := streamSink(1<<20, &streamPeakHeap{every: 1})
		_, err := client.Do(context.Background(), Op{
			Target: cannedTarget(), Method: http.MethodGet,
			URL: mustURL(t, "http://origin.test/artifact"), Safe: true, ResponseBody: &sink,
		}, nil)
		if err == nil {
			t.Fatal("a transport failure was accepted")
		}
		if strings.Contains(err.Error(), "secret") {
			t.Fatalf("the streamed read leaked the credential: %v", err)
		}
		var raw *url.Error
		if errors.As(err, &raw) {
			t.Fatalf("the raw transport error escaped: %v", raw)
		}
		refused := wantError(t, err, ReasonOutcomeUnknown)
		if refused.Unknown {
			t.Fatalf("a read became an unknown mutation outcome: %+v", refused)
		}
		if transport.requests.Load() != 1 {
			t.Fatalf("the transport was called %d times, want 1", transport.requests.Load())
		}
	})
	t.Run("a trailing byte past an exact cap is trailing, not overflow", func(t *testing.T) {
		body := bytes.Repeat([]byte("x"), 9)
		trailingSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(body)
		}))
		defer trailingSrv.Close()
		sink := BodySink{MaxDecodedBytes: int64(len(body)) - 1, Consume: func(_ context.Context, r io.Reader) error {
			_, err := io.ReadFull(r, make([]byte, len(body)-1))
			return err
		}}
		_, err := client.Do(context.Background(), Op{
			Target: approvedTarget(t, trailingSrv), Method: http.MethodGet,
			URL: mustURL(t, trailingSrv.URL+"/download"), Safe: true, ResponseBody: &sink,
		}, nil)
		refused := wantError(t, err, ReasonArtifactInvalid)
		if refused.Params["reason"] != "trailing_decoded" {
			t.Fatalf("cap-exact trailing params = %v, want trailing_decoded", refused.Params)
		}
	})
	t.Run("a streamed read timeout is not a mutation outcome", func(t *testing.T) {
		transport := &cannedTransport{status: http.StatusOK, header: http.Header{}, body: func() io.ReadCloser {
			return &timeoutBody{}
		}}
		broken, _ := newTestClient(loopbackResolver(), func(http.RoundTripper) http.RoundTripper { return transport })
		sink := streamSink(1<<20, &streamPeakHeap{every: 1024})
		_, err := broken.Do(context.Background(), Op{
			Target: cannedTarget(), Method: http.MethodGet,
			URL: mustURL(t, "http://origin.test/artifact"), Safe: true, ResponseBody: &sink,
		}, nil)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("streamed read timeout = %v, want its deadline", err)
		}
		var refused *Error
		if errors.As(err, &refused) && refused.Unknown {
			t.Fatalf("a timed-out read became an unknown mutation outcome: %+v", refused)
		}
	})
	t.Run("the integer maximum cap does not overflow", func(t *testing.T) {
		sink := streamSink(math.MaxInt64, &streamPeakHeap{every: 1024})
		if _, err := client.Do(context.Background(), Op{
			Target: approvedTarget(t, srv), Method: http.MethodGet,
			URL: mustURL(t, srv.URL+"/download"), Safe: true, ResponseBody: &sink,
		}, nil); err != nil {
			t.Fatalf("a bounded read under the integer maximum: %v", err)
		}
	})
	t.Run("the decoded cap accepts its maximum and refuses one byte past", func(t *testing.T) {
		sink := BodySink{MaxDecodedBytes: int64(len(payload)), Consume: func(_ context.Context, r io.Reader) error {
			got, err := io.ReadAll(r)
			if err != nil {
				return err
			}
			if !bytes.Equal(got, payload) {
				return fmt.Errorf("consumed %d bytes", len(got))
			}
			return nil
		}}
		if _, err := client.Do(context.Background(), Op{
			Target: approvedTarget(t, srv), Method: http.MethodGet,
			URL: mustURL(t, srv.URL+"/download"), Safe: true, ResponseBody: &sink,
		}, nil); err != nil {
			t.Fatalf("the body at its cap: %v", err)
		}
		sink = streamSink(int64(len(payload))-1, &streamPeakHeap{every: 1024})
		if _, err := client.Do(context.Background(), Op{
			Target: approvedTarget(t, srv), Method: http.MethodGet,
			URL: mustURL(t, srv.URL+"/download"), Safe: true, ResponseBody: &sink,
		}, nil); err == nil {
			t.Fatal("a body one byte past its cap was accepted")
		} else {
			refused := wantError(t, err, ReasonArtifactTooLarge)
			if refused.Params["limit_bytes"] != strconv.Itoa(len(payload)-1) {
				t.Fatalf("cap params = %v", refused.Params)
			}
		}
	})
	t.Run("gzip consumes exactly one complete member", func(t *testing.T) {
		sink := streamSink(int64(len(payload)), &streamPeakHeap{every: 1024})
		if _, err := client.Do(context.Background(), Op{
			Target: approvedTarget(t, srv), Method: http.MethodGet,
			URL: mustURL(t, srv.URL+"/gzip"), Safe: true, ResponseBody: &sink,
		}, nil); err != nil {
			t.Fatalf("one gzip member: %v", err)
		}
		for _, path := range []string{"/gzip-trailing", "/gzip-member2"} {
			_, err := client.Do(context.Background(), Op{
				Target: approvedTarget(t, srv), Method: http.MethodGet,
				URL: mustURL(t, srv.URL+path), Safe: true, ResponseBody: &sink,
			}, nil)
			refused := wantError(t, err, ReasonArtifactInvalid)
			if refused.Params["reason"] != "trailing_encoded" {
				t.Fatalf("%s refused with %v, want trailing_encoded", path, refused.Params)
			}
		}
	})
	t.Run("gzip expansion is bounded by the same cap", func(t *testing.T) {
		expansion := bytes.Repeat([]byte("x"), 2<<20)
		gzSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Encoding", "gzip")
			_, _ = w.Write(gzipMember(t, expansion))
		}))
		defer gzSrv.Close()
		sink := streamSink(1<<20, &streamPeakHeap{every: 1024})
		_, err := client.Do(context.Background(), Op{
			Target: approvedTarget(t, gzSrv), Method: http.MethodGet,
			URL: mustURL(t, gzSrv.URL+"/artifact"), Safe: true, ResponseBody: &sink,
		}, nil)
		_ = wantError(t, err, ReasonArtifactTooLarge)
	})
	t.Run("gzip construction and encoding refusals keep their tokens", func(t *testing.T) {
		sink := streamSink(1<<20, &streamPeakHeap{every: 1024})
		_, err := client.Do(context.Background(), Op{
			Target: approvedTarget(t, srv), Method: http.MethodGet,
			URL: mustURL(t, srv.URL+"/gzip-broken"), Safe: true, ResponseBody: &sink,
		}, nil)
		refused := wantError(t, err, ReasonArtifactInvalid)
		if refused.Params["encoding"] != "gzip" {
			t.Fatalf("broken gzip params = %v", refused.Params)
		}
		_, err = client.Do(context.Background(), Op{
			Target: approvedTarget(t, srv), Method: http.MethodGet,
			URL: mustURL(t, srv.URL+"/encoding"), Safe: true, ResponseBody: &sink,
		}, nil)
		refused = wantError(t, err, ReasonArtifactEncoding)
		if refused.Params["encoding"] != "br" {
			t.Fatalf("unsupported encoding params = %v", refused.Params)
		}
	})
	t.Run("a redirect response body reaches the caller without consuming", func(t *testing.T) {
		consumed := atomic.Bool{}
		sink := BodySink{MaxDecodedBytes: 1 << 20, Consume: func(context.Context, io.Reader) error {
			consumed.Store(true)
			return nil
		}}
		response, err := client.Do(context.Background(), Op{
			Target: approvedTarget(t, srv), Method: http.MethodGet,
			URL: mustURL(t, srv.URL+"/redirect"), Safe: true, ResponseBody: &sink,
		}, nil)
		if err != nil {
			t.Fatalf("the redirect: %v", err)
		}
		if response.Status != http.StatusFound || consumed.Load() {
			t.Fatalf("redirect = %d, consumed = %t, want the status and no sink call", response.Status, consumed.Load())
		}
	})
	t.Run("the streamed path rejects an invalid body shape before any send", func(t *testing.T) {
		open := func(context.Context) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader("x")), nil
		}
		for _, tc := range []struct {
			name string
			op   Op
		}{
			{name: "a buffered body with a source", op: Op{Body: "x", RequestBody: &BodySource{Length: 1, Open: open}}},
			{name: "a negative source length", op: Op{RequestBody: &BodySource{Length: -1, Open: open}}},
			{name: "a source without an open", op: Op{RequestBody: &BodySource{Length: 1}}},
			{name: "a sink without a consume", op: Op{ResponseBody: &BodySink{MaxDecodedBytes: 1}}},
			{name: "a sink with a zero cap", op: Op{ResponseBody: &BodySink{Consume: func(context.Context, io.Reader) error { return nil }}}},
		} {
			_, err := client.Do(context.Background(), tc.op, nil)
			refused := wantError(t, err, ReasonRejected)
			if refused.Params["body"] == "" {
				t.Fatalf("%s: params = %v", tc.name, refused.Params)
			}
		}
	})
}

// TestGrabStreamSource proves the streamed source boundary: an invalid method
// closes the opened reader, a nil reader is refused, and a cancelled download or
// upload closes the body while keeping the read classification or the mutation's
// unknown outcome.
func TestGrabStreamSource(t *testing.T) {
	t.Run("an invalid method closes the opened reader", func(t *testing.T) {
		transport := &cannedTransport{status: http.StatusOK, body: func() io.ReadCloser {
			return io.NopCloser(strings.NewReader(""))
		}}
		client, _ := newTestClient(loopbackResolver(), func(http.RoundTripper) http.RoundTripper { return transport })
		source := &countedSource{length: 4}
		_, err := client.Do(context.Background(), Op{
			Target: cannedTarget(), Method: "BAD METHOD",
			URL: mustURL(t, "http://origin.test/upload"), RequestBody: &BodySource{Length: source.length, Open: source.open},
		}, nil)
		_ = wantError(t, err, ReasonRejected)
		if opens, closes := source.opens.Load(), source.closes.Load(); opens != 1 || closes != 1 {
			t.Fatalf("source opened/closed = %d/%d, want the opened reader closed", opens, closes)
		}
		if transport.requests.Load() != 0 {
			t.Fatalf("an unbuildable request reached the transport %d times", transport.requests.Load())
		}
	})
	t.Run("a nil opened reader is refused", func(t *testing.T) {
		transport := &cannedTransport{status: http.StatusOK, body: func() io.ReadCloser {
			return io.NopCloser(strings.NewReader(""))
		}}
		client, _ := newTestClient(loopbackResolver(), func(http.RoundTripper) http.RoundTripper { return transport })
		_, err := client.Do(context.Background(), Op{
			Target: cannedTarget(), Method: http.MethodPost,
			URL:         mustURL(t, "http://origin.test/upload"),
			RequestBody: &BodySource{Length: 4, Open: func(context.Context) (io.ReadCloser, error) { return nil, nil }},
		}, nil)
		refused := wantError(t, err, ReasonArtifactBodyReopen)
		if refused.Params["stage"] != "nil" {
			t.Fatalf("nil reader params = %v", refused.Params)
		}
		if transport.requests.Load() != 0 {
			t.Fatalf("the nil reader reached the transport")
		}
	})
	t.Run("a cancelled download keeps context and closes the body", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		body := &cancelingBody{ctx: ctx, cancel: cancel, remaining: 32}
		transport := &cannedTransport{status: http.StatusOK, header: http.Header{}, body: func() io.ReadCloser { return body }}
		client, _ := newTestClient(loopbackResolver(), func(http.RoundTripper) http.RoundTripper { return transport })
		sink := streamSink(1<<20, &streamPeakHeap{every: 1024})
		_, err := client.Do(ctx, Op{
			Target: cannedTarget(), Method: http.MethodGet,
			URL: mustURL(t, "http://origin.test/artifact"), Safe: true, ResponseBody: &sink,
		}, nil)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled download = %v, want its context error", err)
		}
		if !body.closed.Load() {
			t.Fatal("the cancelled download left its response body open")
		}
	})
	t.Run("a cancelled buffered read records the occurrence and closes the body", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		body := &cancelingBody{ctx: ctx, cancel: cancel, remaining: 32}
		transport := &cannedTransport{status: http.StatusOK, header: http.Header{}, body: func() io.ReadCloser { return body }}
		client, _ := newTestClient(loopbackResolver(), func(http.RoundTripper) http.RoundTripper { return transport })
		recorder := &transportRecorder{relation: "release-9"}
		_, err := client.Do(ctx, Op{
			Target: cannedTarget(), Method: http.MethodGet,
			URL: mustURL(t, "http://origin.test/artifact"), Safe: true,
			BodyDiagnostics: &BodyDiagnostics{Recorder: recorder, Observation: 11, Operation: 12, Completed: 13},
		}, nil)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled read = %v, want its context error", err)
		}
		wantTransportOrigin(t, recorder, "BC-ART-SRC:execution:ingest:read:reader_error:read", "read", "reader_error", "read", "body_partial", "reader_error")
		if !body.closed.Load() {
			t.Fatal("the cancelled read left its response body open")
		}
	})
	t.Run("a cancelled upload closes its source and keeps the mutation unknown", func(t *testing.T) {
		transport := &blockingTransport{started: make(chan struct{})}
		client, _ := newTestClient(loopbackResolver(), func(http.RoundTripper) http.RoundTripper { return transport })
		source := &countedSource{length: 1 << 20}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			<-transport.started
			cancel()
		}()
		_, err := client.Do(ctx, Op{
			Target: cannedTarget(), Method: http.MethodPost,
			URL: mustURL(t, "http://origin.test/upload"), RequestBody: &BodySource{Length: source.length, Open: source.open},
		}, nil)
		refused := wantError(t, err, ReasonOutcomeUnknown)
		if !refused.Unknown {
			t.Fatal("a cancelled upload was not marked unknown")
		}
		if opens, closes := source.opens.Load(), source.closes.Load(); opens != 1 || closes != 1 {
			t.Fatalf("source opened/closed = %d/%d, want one closed attempt", opens, closes)
		}
	})
	t.Run("a streamed success records no diagnostics", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("artifact"))
		}))
		defer srv.Close()
		client, _ := newTestClient(loopbackResolver(), nil)
		recorder := &transportRecorder{relation: "release-9"}
		sink := BodySink{MaxDecodedBytes: 1 << 20, Consume: func(_ context.Context, r io.Reader) error {
			_, err := io.Copy(io.Discard, r)
			return err
		}}
		if _, err := client.Do(context.Background(), Op{
			Target: approvedTarget(t, srv), Method: http.MethodGet,
			URL: mustURL(t, srv.URL+"/artifact"), Safe: true, ResponseBody: &sink,
			BodyDiagnostics: &BodyDiagnostics{Recorder: recorder, Observation: 11, Operation: 12, Completed: 13},
		}, nil); err != nil {
			t.Fatal(err)
		}
		if recorder.count() != 0 {
			t.Fatalf("a successful stream recorded %d occurrences", recorder.count())
		}
	})
}

// transportRecorder is the test's already-bound acquisition adapter for one
// physical response: the relation is fixed before the call, and every recorded
// origin is retained for the assertion.
type transportRecorder struct {
	mu         sync.Mutex
	relation   string
	attachment error
	refusal    error
	calls      int
	origins    []ingest.IngestDiagnosticOrigin
}

func (r *transportRecorder) RecordIngest(origin ingest.IngestDiagnosticOrigin) (error, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	r.origins = append(r.origins, origin)
	return r.attachment, r.refusal
}

func (r *transportRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

// wantTransportOrigin requires exactly one recorded occurrence with the expected
// lower tuple and facts.
func wantTransportOrigin(t *testing.T, recorder *transportRecorder, boundaryID, emitter, predicate, check, reason, status string) {
	t.Helper()
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	if recorder.calls != 1 || len(recorder.origins) != 1 {
		t.Fatalf("recorded %d occurrences, want 1", recorder.calls)
	}
	origin := recorder.origins[0]
	if origin.BoundaryID != boundaryID || origin.Stage != "execution" || origin.Resource != "ingest" ||
		origin.Emitter != emitter || origin.Predicate != predicate || origin.Check != check {
		t.Fatalf("origin tuple = %+v, want %s", origin, boundaryID)
	}
	if string(origin.Reason) != reason {
		t.Fatalf("reason = %s, want %s", origin.Reason, reason)
	}
	facts := origin.Facts
	if string(facts.Family) != "observation" || string(facts.Outcome) != "failed" || string(facts.Status) != status {
		t.Fatalf("facts = %+v, want observation/failed/%s", facts, status)
	}
	if facts.Observation != 11 || facts.Operation != 12 || facts.Completed != 13 {
		t.Fatalf("progress = %d/%d/%d, want 11/12/13", facts.Observation, facts.Operation, facts.Completed)
	}
	if facts.OriginalExit != (ingest.DiagnosticExit{}) || facts.ProducerExit != (ingest.DiagnosticExit{}) || facts.SinkExit != (ingest.DiagnosticExit{}) {
		t.Fatalf("exits = %v/%v/%v, want explicitly unavailable", facts.OriginalExit, facts.ProducerExit, facts.SinkExit)
	}
}

// gzipBomb writes one small gzip member that decodes one byte past the body cap.
func gzipBomb(t *testing.T, w http.ResponseWriter) {
	t.Helper()
	w.Header().Set("Content-Encoding", "gzip")
	writer := gzip.NewWriter(w)
	if _, err := writer.Write(bytes.Repeat([]byte("x"), maxBodyBytes+1)); err != nil {
		t.Errorf("write bomb: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Errorf("close bomb: %v", err)
	}
}

// TestM06RelationTransport drives the actual physical response through the
// already-bound lower ingest recorder. It proves one occurrence per eligible
// fault, classification without losing the attachment, an ordinary nil path, and
// an invocation-local adapter that cannot be rebound after admission.
func TestM06RelationTransport(t *testing.T) {
	attachment := errors.New("recorded attachment")
	refusal := errors.New("diagnostic refusal")

	t.Run("a safe read records one lower limit fault", func(t *testing.T) {
		var served int
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			served++
			gzipBomb(t, w)
		}))
		defer srv.Close()
		client, slot := newTestClient(loopbackResolver(), nil)
		recorder := &transportRecorder{relation: "release-9", attachment: attachment, refusal: refusal}
		_, err := client.Do(context.Background(), Op{
			Target: approvedTarget(t, srv), Method: http.MethodGet,
			URL: mustURL(t, srv.URL+"/artifact"), Safe: true,
			BodyDiagnostics: &BodyDiagnostics{Recorder: recorder, Observation: 11, Operation: 12, Completed: 13},
		}, nil)
		var refused *ingest.Error
		if !errors.As(err, &refused) || refused.Reason != "body_too_large" {
			t.Fatalf("error = %v, want a lower body_too_large refusal", err)
		}
		if !errors.Is(err, attachment) || !errors.Is(err, refusal) {
			t.Fatalf("joined attachment/refusal lost: %v", err)
		}
		wantTransportOrigin(t, recorder, "BC-ART-SRC:execution:ingest:read:encoded_cap:bounds", "read", "encoded_cap", "bounds", "body_too_large", "limit_reached")
		if served != 1 {
			t.Fatalf("server served %d requests, want 1", served)
		}
		if taken, released := slot.counts(); taken != 1 || released != 1 {
			t.Fatalf("slot taken/released = %d/%d, want one physical send", taken, released)
		}
	})

	t.Run("a mutation keeps the attachment after classification", func(t *testing.T) {
		var served int
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			served++
			gzipBomb(t, w)
		}))
		defer srv.Close()
		client, slot := newTestClient(loopbackResolver(), nil)
		recorder := &transportRecorder{relation: "release-9", attachment: attachment, refusal: refusal}
		_, err := client.Do(context.Background(), Op{
			Target: approvedTarget(t, srv), Method: http.MethodPost,
			URL:             mustURL(t, srv.URL+"/grab"),
			BodyDiagnostics: &BodyDiagnostics{Recorder: recorder, Observation: 11, Operation: 12, Completed: 13},
		}, nil)
		refused := wantError(t, err, ReasonOutcomeUnknown)
		if !refused.Unknown || refused.Params["body"] != "body_too_large" {
			t.Fatalf("classification = %+v", refused)
		}
		if !errors.Is(err, attachment) || !errors.Is(err, refusal) {
			t.Fatalf("joined attachment/refusal lost: %v", err)
		}
		wantTransportOrigin(t, recorder, "BC-ART-SRC:execution:ingest:read:encoded_cap:bounds", "read", "encoded_cap", "bounds", "body_too_large", "limit_reached")
		if served != 1 {
			t.Fatalf("server served %d requests, want 1", served)
		}
		if taken, released := slot.counts(); taken != 1 || released != 1 {
			t.Fatalf("slot taken/released = %d/%d, want one physical send", taken, released)
		}
	})

	t.Run("an absent or empty adapter is the ordinary path", func(t *testing.T) {
		var served int
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			served++
			_, _ = fmt.Fprint(w, "ok")
		}))
		defer srv.Close()
		client, _ := newTestClient(loopbackResolver(), nil)
		if (*BodyDiagnostics)(nil).bodyContext() != nil {
			t.Fatal("a nil adapter built a diagnostic context")
		}
		if (&BodyDiagnostics{}).bodyContext() != nil {
			t.Fatal("an empty adapter built a diagnostic context")
		}
		for _, diagnostics := range []*BodyDiagnostics{nil, {}} {
			response, err := client.Do(context.Background(), Op{
				Target: approvedTarget(t, srv), Method: http.MethodGet,
				URL: mustURL(t, srv.URL+"/ordinary"), Safe: true, BodyDiagnostics: diagnostics,
			}, nil)
			if err != nil || response.Body != "ok" {
				t.Fatalf("ordinary body = %q, %v", response.Body, err)
			}
		}
		if served != 2 {
			t.Fatalf("server served %d requests, want 2", served)
		}
	})

	t.Run("the adapter is fixed at admission", func(t *testing.T) {
		entered := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			once.Do(func() { close(entered) })
			<-release
			w.Header().Set("Content-Encoding", "gzip")
			_, _ = w.Write([]byte("not gzip"))
		}))
		defer srv.Close()
		client, _ := newTestClient(loopbackResolver(), nil)
		recorder := &transportRecorder{relation: "release-9"}
		mutated := &transportRecorder{relation: "other"}
		diagnostics := &BodyDiagnostics{Recorder: recorder, Observation: 11, Operation: 12, Completed: 13}
		result := make(chan error, 1)
		go func() {
			_, err := client.Do(context.Background(), Op{
				Target: approvedTarget(t, srv), Method: http.MethodGet,
				URL: mustURL(t, srv.URL+"/fixed"), Safe: true, BodyDiagnostics: diagnostics,
			}, nil)
			result <- err
		}()
		<-entered
		diagnostics.Recorder = mutated
		diagnostics.Observation = 99
		close(release)
		if err := <-result; err == nil {
			t.Fatal("the truncated gzip body was accepted")
		}
		wantTransportOrigin(t, recorder, "BC-ART-SRC:execution:ingest:read:reader_error:read", "read", "reader_error", "read", "body_partial", "reader_error")
		if mutated.count() != 0 {
			t.Fatalf("the mutated adapter recorded %d occurrences", mutated.count())
		}
	})

	t.Run("overlapping invocations keep their own adapters", func(t *testing.T) {
		var entered sync.WaitGroup
		entered.Add(2)
		release := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			entered.Done()
			<-release
			w.Header().Set("Content-Encoding", "gzip")
			_, _ = w.Write([]byte("not gzip"))
		}))
		defer srv.Close()
		client, _ := newTestClient(loopbackResolver(), nil)
		first := &transportRecorder{relation: "release-9"}
		second := &transportRecorder{relation: "release-10"}
		errs := make(chan error, 2)
		for index, operations := range []struct {
			path        string
			recorder    *transportRecorder
			observation uint32
		}{{"/first", first, 11}, {"/second", second, 21}} {
			go func() {
				_, err := client.Do(context.Background(), Op{
					Target: approvedTarget(t, srv), Method: http.MethodGet,
					URL: mustURL(t, srv.URL+operations.path), Safe: true,
					BodyDiagnostics: &BodyDiagnostics{Recorder: operations.recorder, Observation: operations.observation, Operation: uint32(index + 12), Completed: uint32(index + 13)},
				}, nil)
				errs <- err
			}()
		}
		entered.Wait()
		close(release)
		for range 2 {
			if err := <-errs; err == nil {
				t.Fatal("an overlapping truncated body was accepted")
			}
		}
		if first.count() != 1 || second.count() != 1 {
			t.Fatalf("recorder calls = %d/%d, want 1/1", first.count(), second.count())
		}
		if first.origins[0].Facts.Observation != 11 || second.origins[0].Facts.Observation != 21 {
			t.Fatalf("crossed progress = %d/%d", first.origins[0].Facts.Observation, second.origins[0].Facts.Observation)
		}
		if first.relation != "release-9" || second.relation != "release-10" {
			t.Fatalf("crossed relation = %q/%q", first.relation, second.relation)
		}
	})
}

func TestClientContentType(t *testing.T) {
	var contentTypes []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		contentTypes = append(contentTypes, r.Header.Get("Content-Type"))
		_, _ = io.WriteString(w, "ok")
	}))
	defer srv.Close()
	client, _ := newTestClient(loopbackResolver(), nil)
	ops := []Op{
		{Target: approvedTarget(t, srv), Method: http.MethodPost, URL: mustURL(t, srv.URL+"/form"), Body: "a=b", ContentType: "application/x-www-form-urlencoded"},
		{Target: approvedTarget(t, srv), Method: http.MethodPost, URL: mustURL(t, srv.URL+"/bare"), Body: "a=b"},
		{Target: approvedTarget(t, srv), Method: http.MethodGet, URL: mustURL(t, srv.URL+"/read"), Safe: true},
	}
	for _, op := range ops {
		if _, err := client.Do(context.Background(), op, nil); err != nil {
			t.Fatalf("do %s %s: %v", op.Method, op.URL.Path, err)
		}
	}
	want := []string{"application/x-www-form-urlencoded", "", ""}
	if !slices.Equal(contentTypes, want) {
		t.Fatalf("Content-Type headers = %q, want %q", contentTypes, want)
	}
}
