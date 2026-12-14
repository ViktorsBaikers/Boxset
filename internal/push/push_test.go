package push

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/outbound"
)

type fakeDoer struct {
	op       outbound.Op
	status   int
	err      error
	calls    int
	authSeen string
}

func (f *fakeDoer) Do(_ context.Context, op outbound.Op, _ func(context.Context, func(context.Context) error) error) (outbound.Response, error) {
	f.calls++
	f.op = op
	if op.Target != nil && op.Target.Credential != nil && op.Target.Credential.Value != nil {
		b, err := op.Target.Credential.Value(context.Background())
		if err == nil {
			f.authSeen = string(b)
		}
	}
	if f.err != nil {
		return outbound.Response{}, f.err
	}
	return outbound.Response{Status: f.status}, nil
}

func testService(t *testing.T, doer Doer) *Service {
	t.Helper()
	s, err := NewService(doer, NewAESSealer(make([]byte, 32)), "https://boxset.example/", func() time.Time {
		return time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func uaSubscription(t *testing.T) (SubscriptionInput, []byte, []byte) {
	t.Helper()
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := make([]byte, 16)
	if _, err := rand.Read(auth); err != nil {
		t.Fatal(err)
	}
	in := SubscriptionInput{
		Endpoint: "https://push.example.com/send/abc123",
		P256DH:   base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes()),
		Auth:     base64.RawURLEncoding.EncodeToString(auth),
	}
	return in, priv.Bytes(), auth
}

func TestPushHTTPOriginGate(t *testing.T) {
	cases := []struct {
		scheme, host string
		want         bool
	}{
		{"https", "boxset.example.com", true},
		{"https", "192.168.1.20", true},
		{"http", "boxset.example.com", false},
		{"http", "192.168.1.20", false},
		{"http", "localhost", true},
		{"http", "127.0.0.1", true},
		{"http", "::1", true},
		{"http", "10.0.0.4", false},
		{"ftp", "boxset.example.com", false},
		{"", "boxset.example.com", false},
	}
	for _, c := range cases {
		got, reason := SecureContext(c.scheme, c.host)
		if got != c.want {
			t.Errorf("SecureContext(%q,%q)=%v want %v", c.scheme, c.host, got, c.want)
		}
		if !got && reason != ReasonHTTPSRequired {
			t.Errorf("SecureContext(%q,%q) reason=%q want %q", c.scheme, c.host, reason, ReasonHTTPSRequired)
		}
		if got && reason != ReasonSecureContext {
			t.Errorf("SecureContext(%q,%q) reason=%q want %q", c.scheme, c.host, reason, ReasonSecureContext)
		}
	}
}

func TestPushEncryptedDelivery(t *testing.T) {
	doer := &fakeDoer{status: http.StatusCreated}
	s := testService(t, doer)
	in, uaPriv, auth := uaSubscription(t)
	view, err := s.Subscribe(in)
	if err != nil {
		t.Fatal(err)
	}
	if view.Origin != "https://push.example.com" {
		t.Fatalf("origin=%q", view.Origin)
	}
	// The view names no endpoint path and no key material.
	if got := view.ID; len(got) != 64 {
		t.Fatalf("id=%q", got)
	}

	payload := []byte(`{"title":"Boxset","body":"ready"}`)
	receipt, err := s.Deliver(context.Background(), view.ID, payload)
	if err != nil {
		t.Fatal(err)
	}
	if receipt.Status != "delivered" || receipt.StatusCode != http.StatusCreated {
		t.Fatalf("receipt=%+v", receipt)
	}
	if doer.op.Method != http.MethodPost || doer.op.URL.Host != "push.example.com" {
		t.Fatalf("op=%s %s", doer.op.Method, doer.op.URL)
	}
	// Body decrypts for the subscription's private key (RFC 8291 receiver side).
	got := decryptForTest(t, []byte(doer.op.Body), uaPriv, auth)
	if string(got) != string(payload) {
		t.Fatalf("decrypted=%q want %q", got, payload)
	}

	// 404/410: the endpoint is gone — removed, reported gone, never delivered.
	for _, status := range []int{404, 410} {
		d2 := &fakeDoer{err: &outbound.Error{Reason: outbound.ReasonRejected, Params: map[string]string{"status": strconv.Itoa(status)}}}
		s2 := testService(t, d2)
		v2, err := s2.Subscribe(in)
		if err != nil {
			t.Fatal(err)
		}
		receipt, err := s2.Deliver(context.Background(), v2.ID, payload)
		if !errors.Is(err, ErrGone) {
			t.Fatalf("status %d: err=%v want ErrGone", status, err)
		}
		if receipt.Status != "gone" || receipt.StatusCode != status {
			t.Fatalf("status %d: receipt=%+v", status, receipt)
		}
		if len(s2.List()) != 0 {
			t.Fatalf("status %d: subscription survived a gone endpoint", status)
		}
	}

	// Refusals that are not gone keep the subscription and name no success.
	d3 := &fakeDoer{err: &outbound.Error{Reason: outbound.ReasonRejected, Params: map[string]string{"status": "400"}}}
	s3 := testService(t, d3)
	v3, err := s3.Subscribe(in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s3.Deliver(context.Background(), v3.ID, payload); !errors.Is(err, ErrDelivery) {
		t.Fatalf("err=%v want ErrDelivery", err)
	}
	if len(s3.List()) != 1 {
		t.Fatal("subscription lost on a plain refusal")
	}

	// Oversize payloads and unknown ids are refused before any send.
	if _, err := s.Deliver(context.Background(), view.ID, make([]byte, MaxPayload+1)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("oversize err=%v", err)
	}
	if _, err := s.Deliver(context.Background(), "nope", payload); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown id err=%v", err)
	}
}

func TestPushSubscribeValidation(t *testing.T) {
	s := testService(t, &fakeDoer{status: 201})
	in, _, _ := uaSubscription(t)

	bad := in
	bad.Endpoint = "http://push.example.com/send/abc123"
	if _, err := s.Subscribe(bad); !errors.Is(err, ErrInvalid) {
		t.Fatalf("http endpoint err=%v", err)
	}
	bad = in
	bad.Endpoint = "https://user:pass@push.example.com/send/abc123"
	if _, err := s.Subscribe(bad); !errors.Is(err, ErrInvalid) {
		t.Fatalf("credential endpoint err=%v", err)
	}
	bad = in
	bad.P256DH = base64.RawURLEncoding.EncodeToString(make([]byte, 65))
	if _, err := s.Subscribe(bad); !errors.Is(err, ErrInvalid) {
		t.Fatalf("zero key err=%v", err)
	}
	bad = in
	bad.Auth = base64.RawURLEncoding.EncodeToString(make([]byte, 8))
	if _, err := s.Subscribe(bad); !errors.Is(err, ErrInvalid) {
		t.Fatalf("short auth err=%v", err)
	}

	// Same endpoint converges; short auth is in-memory only until 00054,
	// but a snapshot round-trip preserves the sealed records exactly.
	if _, err := s.Subscribe(in); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Subscribe(in); err != nil {
		t.Fatal(err)
	}
	if len(s.List()) != 1 {
		t.Fatalf("duplicate endpoint stored %d times", len(s.List()))
	}
	snap := s.Snapshot()
	restored, err := Restore(&fakeDoer{status: 201}, NewAESSealer(make([]byte, 32)), "https://boxset.example/", func() time.Time { return time.Now() }, snap)
	if err != nil {
		t.Fatal(err)
	}
	if len(restored.List()) != 1 {
		t.Fatalf("restored %d subscriptions", len(restored.List()))
	}
	keyBefore, _ := s.PublicKey()
	keyAfter, _ := restored.PublicKey()
	if keyBefore != keyAfter {
		t.Fatal("restore regenerated the VAPID identity")
	}
}

func TestPushAvailability(t *testing.T) {
	s := testService(t, &fakeDoer{status: 201})
	a := s.AvailabilityFor("http", "boxset.example.com")
	if a.Available || a.Reason != ReasonHTTPSRequired || a.PublicKey != "" {
		t.Fatalf("http availability=%+v want unavailable with no key", a)
	}
	a = s.AvailabilityFor("https", "boxset.example.com")
	if !a.Available || a.PublicKey == "" {
		t.Fatalf("https availability=%+v", a)
	}
	a = s.AvailabilityFor("http", "localhost")
	if !a.Available {
		t.Fatalf("loopback http availability=%+v", a)
	}
	// No sealer: no identity, nothing available, subscribe refused.
	bare := &Service{Subject: "https://boxset.example/"}
	if _, err := bare.Subscribe(SubscriptionInput{}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("bare subscribe err=%v", err)
	}
	if a := bare.AvailabilityFor("https", "boxset.example.com"); a.Available {
		t.Fatalf("bare availability=%+v", a)
	}
}
