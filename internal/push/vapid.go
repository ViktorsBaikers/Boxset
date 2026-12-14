package push

import (
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"time"
)

// VAPID identity: one P-256 keypair per installation. The private key
// exists only sealed (see Service) or in this process's memory; the
// public key is what a browser subscribes under.

func generateVAPIDKey() (*ecdsa.PrivateKey, error) {
	return ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
}

// privateKeyBytes renders D as a fixed 32-byte big-endian scalar.
func privateKeyBytes(priv *ecdsa.PrivateKey) []byte {
	b, err := priv.Bytes()
	if err != nil {
		return nil
	}
	out := make([]byte, 32)
	copy(out[32-len(b):], b)
	return out
}

func privateKeyFromBytes(raw []byte) (*ecdsa.PrivateKey, error) {
	if len(raw) != 32 {
		return nil, errors.New("push: VAPID private key must be 32 bytes")
	}
	d := new(big.Int).SetBytes(raw)
	if d.Sign() <= 0 || d.Cmp(elliptic.P256().Params().N) >= 0 {
		return nil, errors.New("push: VAPID private key out of range")
	}
	ecPriv, err := ecdh.P256().NewPrivateKey(raw)
	if err != nil {
		return nil, errors.New("push: VAPID private key out of range")
	}
	der, err := x509.MarshalPKCS8PrivateKey(ecPriv)
	if err != nil {
		return nil, err
	}
	parsed, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, err
	}
	priv, ok := parsed.(*ecdsa.PrivateKey)
	if !ok {
		return nil, errors.New("push: VAPID private key out of range")
	}
	return priv, nil
}

// publicKeyBytes is the uncompressed point a browser expects as
// applicationServerKey and as the VAPID k parameter.
func publicKeyBytes(pub *ecdsa.PublicKey) []byte {
	b, err := pub.Bytes()
	if err != nil {
		return nil
	}
	return b
}

type vapidHeader struct {
	Alg string `json:"alg"`
	Typ string `json:"typ"`
}

type vapidClaims struct {
	Aud string `json:"aud"`
	Exp int64  `json:"exp"`
	Sub string `json:"sub"`
}

// signVAPID mints one ES256 JWT for a push-service audience. The
// audience is the endpoint origin exactly; the subject is the
// installation's configured contact, never a person's data.
func signVAPID(priv *ecdsa.PrivateKey, aud, sub string, exp time.Time) (string, error) {
	header, err := json.Marshal(vapidHeader{Alg: "ES256", Typ: "JWT"})
	if err != nil {
		return "", err
	}
	claims, err := json.Marshal(vapidClaims{Aud: aud, Exp: exp.Unix(), Sub: sub})
	if err != nil {
		return "", err
	}
	input := base64.RawURLEncoding.EncodeToString(header) + "." +
		base64.RawURLEncoding.EncodeToString(claims)
	digest := sha256.Sum256([]byte(input))
	r, s, err := ecdsa.Sign(rand.Reader, priv, digest[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return input + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}
