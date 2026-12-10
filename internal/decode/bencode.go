// Package decode validates untrusted artifact documents under the Common §5
// bounds: a torrent arrives as bencode, an NZB as XML, and both are read
// incrementally so a document's size never becomes a heap allocation. A parsed
// value names only the fields a grab needs; every other byte is counted and
// hashed as it streams past.
package decode

import (
	"bufio"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"math"
	"strconv"

	"github.com/ViktorsBaikers/Boxset/internal/ingest"
)

// The artifact caps Common §5 records: inclusive maxima, so cap+1 is refused.
const (
	// MaxTorrentBytes bounds a decoded .torrent.
	MaxTorrentBytes = 64 << 20
	// MaxNZBBytes bounds a decoded .nzb.
	MaxNZBBytes = 256 << 20

	// maxDepth bounds bencode nesting.
	maxDepth = 64
	// maxFieldBytes bounds one retained bencode string; larger byte strings such
	// as pieces are streamed and never retained.
	maxFieldBytes = 64 << 10
	// copyBuffer is the incremental read size; it does not grow with the input.
	copyBuffer = 32 << 10
)

// Manifest is one validated artifact: the digest a seal records and the
// document facts a grab uses. Fields a document did not state stay empty.
type Manifest struct {
	Kind       string `json:"kind"`
	SizeBytes  int64  `json:"sizeBytes"`
	SHA256     string `json:"sha256"`
	InfoHashV1 string `json:"infoHashV1,omitempty"`
	InfoHashV2 string `json:"infoHashV2,omitempty"`
	Name       string `json:"name,omitempty"`
}

// Reason is the artifact refusal vocabulary Common §5 declares. The outbound
// envelope reuses these exact tokens.
const (
	ReasonTooLarge     = "artifact_too_large"
	ReasonInvalid      = "artifact_invalid"
	ReasonEncoding     = "artifact_encoding_unsupported"
	ReasonSpool        = "artifact_spool_unavailable"
	ReasonSpoolChanged = "artifact_spool_changed"
	ReasonBodyReopen   = "artifact_body_reopen_failed"
)

func tooLarge(limit, observed int64) error {
	return &ingest.Error{Reason: ReasonTooLarge, Params: map[string]string{
		"limit_bytes":    strconv.FormatInt(limit, 10),
		"observed_bytes": strconv.FormatInt(observed, 10),
	}}
}

func invalid(reason string) error {
	return &ingest.Error{Reason: ReasonInvalid, Params: map[string]string{"reason": reason}}
}

// clamp bounds a caller's requested maximum to the kind cap. A non-positive
// maximum is a caller error, not a zero-length artifact.
func clamp(max, cap int64) (int64, error) {
	if max < 1 {
		return 0, fmt.Errorf("decode: the byte bound %d is not positive", max)
	}
	if max > cap {
		return cap, nil
	}
	return max, nil
}

// torrentReader reads bencode one byte or one bounded run at a time, counting
// and hashing every consumed byte. capture, when active, hashes exactly the
// bytes of the current value so the info dictionary's encoded form can seed its
// infohash.
type torrentReader struct {
	r          *bufio.Reader
	total      int64
	max        int64
	whole      hash.Hash
	capture    hash.Hash
	capture256 hash.Hash
	infoSHA256 []byte
	one        [1]byte
	// scratch is one reused copy buffer. It is allocated on the first byte run
	// that needs it, so a document of empty strings never allocates one.
	scratch []byte
}

func newTorrentReader(r io.Reader, max int64) *torrentReader {
	return &torrentReader{r: bufio.NewReaderSize(r, copyBuffer), max: max, whole: sha256.New()}
}

func (s *torrentReader) peek() (byte, error) {
	peeked, err := s.r.Peek(1)
	if err != nil {
		return 0, err
	}
	return peeked[0], nil
}

func (s *torrentReader) readByte() (byte, error) {
	if s.total >= s.max {
		// One probe byte decides whether the document is exactly at the cap or
		// one byte past it; nothing past the probe is consumed.
		probed, err := s.r.ReadByte()
		if errors.Is(err, io.EOF) {
			return 0, io.EOF
		}
		if err != nil {
			return 0, err
		}
		_ = probed
		return 0, tooLarge(s.max, s.total+1)
	}
	b, err := s.r.ReadByte()
	if err != nil {
		return 0, err
	}
	s.total++
	s.one[0] = b
	_, _ = s.whole.Write(s.one[:])
	if s.capture != nil {
		_, _ = s.capture.Write(s.one[:])
	}
	if s.capture256 != nil {
		_, _ = s.capture256.Write(s.one[:])
	}
	return b, nil
}

// readN consumes exactly n bytes, sending them through the active hashers and
// retaining them only when asked. A retained value past maxFieldBytes is refused
// rather than grown, and the copy buffer is reused across calls so a document full
// of small strings does not allocate one per value.
func (s *torrentReader) readN(n int64, retain bool) ([]byte, error) {
	if n < 0 {
		return nil, invalid("negative length")
	}
	if retain && n > maxFieldBytes {
		return nil, tooLarge(maxFieldBytes, n)
	}
	if n > s.max-s.total {
		return nil, tooLarge(s.max, saturatingAdd(s.total, n))
	}
	if n == 0 {
		return nil, nil
	}
	if s.scratch == nil {
		s.scratch = make([]byte, copyBuffer)
	}
	var out []byte
	if retain {
		out = make([]byte, 0, n)
	}
	buffer := s.scratch
	remaining := n
	for remaining > 0 {
		chunk := int64(copyBuffer)
		if remaining < chunk {
			chunk = remaining
		}
		read, err := io.ReadFull(s.r, buffer[:chunk])
		if err != nil {
			return nil, invalid("truncated string")
		}
		if read > 0 {
			s.total += int64(read)
			_, _ = s.whole.Write(buffer[:read])
			if s.capture != nil {
				_, _ = s.capture.Write(buffer[:read])
			}
			if s.capture256 != nil {
				_, _ = s.capture256.Write(buffer[:read])
			}
			if retain {
				out = append(out, buffer[:read]...)
			}
		}
		remaining -= int64(read)
	}
	return out, nil
}

// saturatingAdd adds two nonnegative byte counts without wrapping, so a declared
// length near the integer bound still reports a positive observation.
func saturatingAdd(a, b int64) int64 {
	if b > math.MaxInt64-a {
		return math.MaxInt64
	}
	return a + b
}

// Torrent validates one torrent document and returns its manifest. The whole
// document is hashed and counted; the info dictionary is hashed separately as
// its infohash. Depth, declared lengths and trailing data are all bounded before
// allocation.
func Torrent(r io.Reader, max int64) (Manifest, error) {
	limit, err := clamp(max, MaxTorrentBytes)
	if err != nil {
		return Manifest{}, err
	}
	s := newTorrentReader(r, limit)
	info := sha1.New()
	b, err := s.peek()
	if err != nil {
		return Manifest{}, normalize(err)
	}
	if b != 'd' {
		return Manifest{}, invalid("torrent_not_dict")
	}
	if _, err := s.readByte(); err != nil {
		return Manifest{}, normalize(err)
	}
	var name string
	var metaVersion int64
	haveInfo := false
	for {
		b, err := s.peek()
		if err != nil {
			return Manifest{}, normalize(err)
		}
		if b == 'e' {
			if _, err := s.readByte(); err != nil {
				return Manifest{}, normalize(err)
			}
			break
		}
		key, err := s.readString(true)
		if err != nil {
			return Manifest{}, err
		}
		if string(key) == "info" {
			if haveInfo {
				return Manifest{}, invalid("duplicate_info")
			}
			if b, err := s.peek(); err != nil {
				return Manifest{}, normalize(err)
			} else if b != 'd' {
				return Manifest{}, invalid("info_not_dict")
			}
			s.capture = info
			s.capture256 = sha256.New()
			capturedName, version, err := s.readInfo()
			if err == nil {
				s.infoSHA256 = s.capture256.Sum(nil)
			}
			s.capture = nil
			s.capture256 = nil
			if err != nil {
				return Manifest{}, err
			}
			if capturedName != "" {
				name = capturedName
			}
			metaVersion = version
			haveInfo = true
			continue
		}
		if err := s.skipValue(1); err != nil {
			return Manifest{}, err
		}
	}
	if !haveInfo {
		return Manifest{}, invalid("missing_info")
	}
	if _, err := s.peek(); !errors.Is(err, io.EOF) {
		if err != nil {
			return Manifest{}, normalize(err)
		}
		return Manifest{}, invalid("trailing_data")
	}
	manifest := Manifest{
		Kind:       "torrent",
		SizeBytes:  s.total,
		SHA256:     hex.EncodeToString(s.whole.Sum(nil)),
		InfoHashV1: hex.EncodeToString(info.Sum(nil)),
		Name:       name,
	}
	if metaVersion == 2 {
		// A v2/hybrid torrent's infohash is the SHA-256 of the info dictionary.
		// The canonical v2 layout is additive; the hash here identifies the same
		// admitted info value a later corroboration compares.
		manifest.InfoHashV2 = hex.EncodeToString(s.infoSHA256)
	}
	return manifest, nil
}

// readInfo parses the info dictionary at depth 1, hashing its encoded bytes for
// the infohash and returning the name and meta version it carries.
func (s *torrentReader) readInfo() (string, int64, error) {
	if _, err := s.readByte(); err != nil { // the opening 'd'
		return "", 0, normalize(err)
	}
	var name string
	var metaVersion int64
	for {
		b, err := s.peek()
		if err != nil {
			return "", 0, normalize(err)
		}
		if b == 'e' {
			if _, err := s.readByte(); err != nil {
				return "", 0, normalize(err)
			}
			return name, metaVersion, nil
		}
		key, err := s.readString(true)
		if err != nil {
			return "", 0, err
		}
		switch string(key) {
		case "name":
			value, err := s.readString(true)
			if err != nil {
				return "", 0, err
			}
			if len(value) <= 4096 {
				name = string(value)
			}
		case "meta version":
			value, err := s.readInteger()
			if err != nil {
				return "", 0, err
			}
			metaVersion = value
		default:
			if err := s.skipValue(2); err != nil {
				return "", 0, err
			}
		}
	}
}

// readString parses one length-prefixed byte string. It refuses a negative or
// oversized length before reading and returns the retained value only when ask.
func (s *torrentReader) readString(retain bool) ([]byte, error) {
	n, err := s.readLength()
	if err != nil {
		return nil, err
	}
	return s.readN(n, retain)
}

// readLength parses the decimal length that precedes a byte string's colon.
func (s *torrentReader) readLength() (int64, error) {
	return s.readNumber(':', 20, false, "empty_length", "length_not_digits", "length_overflow")
}

// readInteger parses one bencode integer, bounded to a signed 64-bit value.
func (s *torrentReader) readInteger() (int64, error) {
	if b, err := s.readByte(); err != nil {
		return 0, normalize(err)
	} else if b != 'i' {
		return 0, invalid("integer_not_int")
	}
	return s.readNumber('e', 21, true, "empty_integer", "integer_not_digits", "integer_overflow")
}

// readNumber reads one bounded decimal run up to terminator. A length admits
// digits only; an integer also admits a sign, which strconv validates.
func (s *torrentReader) readNumber(terminator byte, capacity int, allowSign bool, emptyReason, digitReason, overflowReason string) (int64, error) {
	var digits [21]byte
	at := 0
	for {
		b, err := s.readByte()
		if err != nil {
			return 0, normalize(err)
		}
		if b == terminator {
			break
		}
		if (b < '0' || b > '9') && (!allowSign || b != '-') {
			return 0, invalid(digitReason)
		}
		if at == capacity {
			return 0, invalid(overflowReason)
		}
		digits[at] = b
		at++
	}
	if at == 0 {
		return 0, invalid(emptyReason)
	}
	n, err := strconv.ParseInt(string(digits[:at]), 10, 64)
	if err != nil {
		return 0, invalid(overflowReason)
	}
	return n, nil
}

// skipValue consumes one value at depth without retaining it. A dictionary key is
// a byte string; a nested value recurses under the depth bound.
func (s *torrentReader) skipValue(depth int) error {
	if depth > maxDepth {
		return tooLarge(maxDepth, int64(depth))
	}
	b, err := s.peek()
	if err != nil {
		return normalize(err)
	}
	switch {
	case b == 'i':
		_, err := s.readInteger()
		return err
	case b == 'l' || b == 'd':
		// A list holds values; a dictionary holds a keyed value. Both end at
		// their own 'e', so one loop reads either shape.
		keyed := b == 'd'
		if _, err := s.readByte(); err != nil {
			return normalize(err)
		}
		for {
			next, err := s.peek()
			if err != nil {
				return normalize(err)
			}
			if next == 'e' {
				if _, err := s.readByte(); err != nil {
					return normalize(err)
				}
				return nil
			}
			if keyed {
				if _, err := s.readString(false); err != nil {
					return err
				}
			}
			if err := s.skipValue(depth + 1); err != nil {
				return err
			}
		}
	case b >= '0' && b <= '9':
		n, err := s.readLength()
		if err != nil {
			return err
		}
		_, err = s.readN(n, false)
		return err
	default:
		return invalid("unknown_value")
	}
}

// normalize turns a raw transport read error into the artifact vocabulary while
// keeping a refusal intact.
func normalize(err error) error {
	if err == nil || errors.Is(err, io.EOF) {
		return invalid("truncated")
	}
	var refused *ingest.Error
	if errors.As(err, &refused) {
		return err
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return invalid("truncated")
	}
	return invalid("read")
}
