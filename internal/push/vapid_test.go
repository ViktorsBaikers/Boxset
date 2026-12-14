package push

import (
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"
)

func TestPushVAPID(t *testing.T) {
	s := testService(t, &fakeDoer{status: 201})
	pub64, ok := s.PublicKey()
	if !ok {
		t.Fatal("no VAPID public key")
	}
	pub, err := base64.RawURLEncoding.DecodeString(pub64)
	if err != nil || len(pub) != 65 || pub[0] != 0x04 {
		t.Fatalf("public key %d bytes err=%v", len(pub), err)
	}
	ecdhPub, err := ecdh.P256().NewPublicKey(pub)
	if err != nil {
		t.Fatal("public key not on curve")
	}
	der, err := x509.MarshalPKIXPublicKey(ecdhPub)
	if err != nil {
		t.Fatal(err)
	}
	parsedPub, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		t.Fatal(err)
	}
	pubKey, ok := parsedPub.(*ecdsa.PublicKey)
	if !ok {
		t.Fatal("public key is not ECDSA")
	}

	// A delivery forges nothing: the Authorization the client would send
	// verifies against the advertised public key, names the endpoint
	// origin as audience, the configured subject, and a bounded expiry.
	in, _, _ := uaSubscription(t)
	view, err := s.Subscribe(in)
	if err != nil {
		t.Fatal(err)
	}
	doer := s.HTTP.(*fakeDoer)
	if _, err := s.Deliver(context.Background(), view.ID, []byte("hi")); err != nil {
		t.Fatal(err)
	}
	auth := doer.authSeen
	if !strings.HasPrefix(auth, "vapid t=") || !strings.Contains(auth, ", k="+pub64) {
		t.Fatalf("authorization=%q", auth)
	}
	jwt := strings.TrimPrefix(strings.Split(auth, ", ")[0], "vapid t=")
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		t.Fatalf("jwt parts=%d", len(parts))
	}
	header, _ := base64.RawURLEncoding.DecodeString(parts[0])
	if string(header) != `{"alg":"ES256","typ":"JWT"}` {
		t.Fatalf("header=%s", header)
	}
	claimsRaw, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var claims struct {
		Aud string `json:"aud"`
		Exp int64  `json:"exp"`
		Sub string `json:"sub"`
	}
	if err := json.Unmarshal(claimsRaw, &claims); err != nil {
		t.Fatal(err)
	}
	if claims.Aud != "https://push.example.com" || claims.Sub != "https://boxset.example/" {
		t.Fatalf("claims=%+v", claims)
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sig) != 64 {
		t.Fatalf("sig err=%v len=%d", err, len(sig))
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	r := new(big.Int).SetBytes(sig[:32])
	sv := new(big.Int).SetBytes(sig[32:])
	if !ecdsa.Verify(pubKey, digest[:], r, sv) {
		t.Fatal("JWT signature does not verify")
	}
	exp := time.Unix(claims.Exp, 0)
	if exp.Before(time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)) || exp.After(time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)) {
		t.Fatalf("exp=%v outside the bounded window", exp)
	}
	// The authorization carries no endpoint path and no payload.
	if strings.Contains(auth, "send/abc123") {
		t.Fatal("authorization leaks the endpoint")
	}

	// Subjects are validated at composition: no person, no bare host.
	for _, subject := range []string{"", "brooke@example.com", "example.com", "http://boxset.example/"} {
		if _, err := NewService(nil, NewAESSealer(make([]byte, 32)), subject, nil); !errors.Is(err, ErrInvalid) {
			t.Fatalf("subject %q err=%v", subject, err)
		}
	}
	if _, err := NewService(nil, NewAESSealer(make([]byte, 32)), "mailto:boxset@boxset.example", nil); err != nil {
		t.Fatalf("mailto subject err=%v", err)
	}
}
