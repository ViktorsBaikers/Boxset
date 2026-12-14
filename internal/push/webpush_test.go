package push

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/binary"
	"testing"
)

// decryptForTest is the RFC 8291 receiver side: it opens one aes128gcm
// body with the subscription private key and auth secret, proving the
// sender's framing and derivation agree with an independent reader.
func decryptForTest(t *testing.T, body, uaPrivBytes, auth []byte) []byte {
	t.Helper()
	if len(body) < 16+4+1 {
		t.Fatalf("body too short: %d", len(body))
	}
	salt := body[:16]
	rs := binary.BigEndian.Uint32(body[16:20])
	if rs != recordSize {
		t.Fatalf("record size=%d", rs)
	}
	idLen := int(body[20])
	asPublic := body[21 : 21+idLen]
	ciphertext := body[21+idLen:]

	priv, err := ecdh.P256().NewPrivateKey(uaPrivBytes)
	if err != nil {
		// uaPrivBytes here is the marshaled private key from the fixture.
		t.Fatal(err)
	}
	asPub, err := ecdh.P256().NewPublicKey(asPublic)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := priv.ECDH(asPub)
	if err != nil {
		t.Fatal(err)
	}
	cek, nonce, err := deriveKeys(shared, auth, priv.PublicKey().Bytes(), asPublic, salt)
	if err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	record, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(record) == 0 || record[len(record)-1] != 0x02 {
		t.Fatalf("record lacks the final-record octet: %x", record)
	}
	return record[:len(record)-1]
}

func TestWebPushRoundTrip(t *testing.T) {
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := make([]byte, 16)
	if _, err := rand.Read(auth); err != nil {
		t.Fatal(err)
	}
	for _, payload := range [][]byte{
		[]byte(""),
		[]byte(`{"title":"Boxset"}`),
		bytes.Repeat([]byte("x"), MaxPayload),
	} {
		body, err := encryptPayload(priv.PublicKey().Bytes(), auth, payload)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(body, payload) && len(payload) > 0 {
			t.Fatal("ciphertext contains the plaintext")
		}
		got := decryptForTest(t, body, priv.Bytes(), auth)
		if !bytes.Equal(got, payload) {
			t.Fatalf("round trip mismatch len=%d want %d", len(got), len(payload))
		}
	}
	if _, err := encryptPayload(priv.PublicKey().Bytes(), auth, make([]byte, MaxPayload+1)); err != ErrTooLarge {
		t.Fatalf("oversize err=%v", err)
	}
	// A wrong auth secret must not open the record.
	body, err := encryptPayload(priv.PublicKey().Bytes(), auth, []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	wrong := append([]byte(nil), auth...)
	wrong[0] ^= 0xff
	asPub, err := ecdh.P256().NewPublicKey(body[21:86])
	if err != nil {
		t.Fatal(err)
	}
	shared, err := priv.ECDH(asPub)
	if err != nil {
		t.Fatal(err)
	}
	cek, nonce, err := deriveKeys(shared, wrong, priv.PublicKey().Bytes(), body[21:86], body[:16])
	if err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gcm.Open(nil, nonce, body[86:], nil); err == nil {
		t.Fatal("wrong auth secret opened the record")
	}
}
