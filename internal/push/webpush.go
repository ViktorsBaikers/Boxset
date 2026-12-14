package push

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"io"
)

// RFC 8291 aes128gcm message encryption: an ephemeral P-256 sender key,
// ECDH with the subscription's p256dh, then HKDF key derivation bound to
// the fresh auth secret, the receiver public key and the sender public
// key. One record carries the whole payload (capped by MaxPayload).

const recordSize = 4096

func hkdfKey(secret, salt, info []byte, length int) ([]byte, error) {
	return hkdf.Key(sha256.New, secret, salt, string(info), length)
}

// deriveKeys runs the RFC 8291 §3.3 derivation for one direction. The
// sender passes the ephemeral secret; the receiver (tests) passes its
// own ECDH result. Both arrive at the same CEK and nonce.
func deriveKeys(shared, auth, uaPublic, asPublic, salt []byte) (cek, nonce []byte, err error) {
	prkKey, err := hkdfKey(shared, auth, nil, 32)
	if err != nil {
		return nil, nil, err
	}
	keyInfo := make([]byte, 0, len("WebPushInfo")+1+len(uaPublic)+len(asPublic))
	keyInfo = append(keyInfo, "WebPushInfo"...)
	keyInfo = append(keyInfo, 0x00)
	keyInfo = append(keyInfo, uaPublic...)
	keyInfo = append(keyInfo, asPublic...)
	ikm, err := hkdfKey(prkKey, nil, keyInfo, 32)
	if err != nil {
		return nil, nil, err
	}
	prk, err := hkdfKey(ikm, salt, nil, 32)
	if err != nil {
		return nil, nil, err
	}
	cek, err = hkdfKey(prk, nil, append([]byte("Content-Encoding: aes128gcm"), 0x00), 16)
	if err != nil {
		return nil, nil, err
	}
	nonce, err = hkdfKey(prk, nil, append([]byte("Content-Encoding: nonce"), 0x00), 12)
	return cek, nonce, err
}

func encryptPayload(p256dh, auth, plaintext []byte) ([]byte, error) {
	return encryptPayloadWithRand(p256dh, auth, plaintext, rand.Reader)
}

func encryptPayloadWithRand(p256dh, auth, plaintext []byte, randSrc io.Reader) ([]byte, error) {
	if len(plaintext) > MaxPayload {
		return nil, ErrTooLarge
	}
	uaPub, err := ecdh.P256().NewPublicKey(p256dh)
	if err != nil {
		return nil, ErrInvalid
	}
	asPriv, err := ecdh.P256().GenerateKey(randSrc)
	if err != nil {
		return nil, err
	}
	asPublic := asPriv.PublicKey().Bytes()
	shared, err := asPriv.ECDH(uaPub)
	if err != nil {
		return nil, ErrInvalid
	}
	salt := make([]byte, 16)
	if _, err := io.ReadFull(randSrc, salt); err != nil {
		return nil, err
	}
	cek, nonce, err := deriveKeys(shared, auth, p256dh, asPublic, salt)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	// One final record: payload plus the 0x02 last-record padding octet.
	record := make([]byte, 0, len(plaintext)+1)
	record = append(record, plaintext...)
	record = append(record, 0x02)
	ciphertext := gcm.Seal(nil, nonce, record, nil)

	body := make([]byte, 0, 16+4+1+len(asPublic)+len(ciphertext))
	body = append(body, salt...)
	var rs [4]byte
	binary.BigEndian.PutUint32(rs[:], recordSize)
	body = append(body, rs[:]...)
	body = append(body, byte(len(asPublic)))
	body = append(body, asPublic...)
	body = append(body, ciphertext...)
	return body, nil
}
