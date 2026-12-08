package ingest

import (
	"bytes"
	"compress/flate"
	"errors"
	"io"
	"testing"
)

// sourceStream yields a fixed number of pattern bytes without holding them, so a
// large body costs the test one buffer rather than its size.
type sourceStream struct {
	remaining int64
	pattern   []byte
	offset    int
	reads     int
}

func (s *sourceStream) Read(p []byte) (int, error) {
	if s.remaining == 0 {
		return 0, io.EOF
	}
	n := int64(len(p))
	if n > s.remaining {
		n = s.remaining
	}
	for i := int64(0); i < n; i++ {
		p[i] = s.pattern[s.offset]
		s.offset++
		if s.offset == len(s.pattern) {
			s.offset = 0
		}
	}
	s.remaining -= n
	s.reads++
	return int(n), nil
}

// sourceFault ends a stream with a caller's own error.
type sourceFault struct{ err error }

func (f sourceFault) Read([]byte) (int, error) { return 0, f.err }

// TestGrabStreamBody proves the ordinary buffered body path still consumes a
// streamed document through EOF and one complete gzip member, refuses a partial
// member, and enforces its inclusive caller cap without a whole-document read.
func TestGrabStreamBody(t *testing.T) {
	t.Run("identity streams to its cap and reaches EOF", func(t *testing.T) {
		const size = 4 << 20
		source := &sourceStream{remaining: size, pattern: []byte("nzb-stream\n")}
		data, err := Body(source, "", size, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(data) != size {
			t.Fatalf("read %d bytes, want %d", len(data), size)
		}
		if source.remaining != 0 {
			t.Fatalf("%d source bytes left, want a complete read", source.remaining)
		}
		if source.reads == 0 {
			t.Fatal("the body was not read")
		}
	})
	t.Run("gzip decodes one complete member", func(t *testing.T) {
		plain := bytes.Repeat([]byte("artifact\n"), 1<<17)
		data, err := Body(bytes.NewReader(gzipBytes(t, plain, flate.BestSpeed)), "gzip", maxBodyBytes, nil)
		if err != nil || !bytes.Equal(data, plain) {
			t.Fatalf("gzip body: %d bytes, %v", len(data), err)
		}
	})
	t.Run("a truncated gzip member stays partial", func(t *testing.T) {
		compressed := gzipBytes(t, bytes.Repeat([]byte("x"), 1<<20), flate.BestSpeed)
		_, err := Body(bytes.NewReader(compressed[:len(compressed)/2]), "gzip", maxBodyBytes, nil)
		wantReason(t, err, reasonBodyPartial)
	})
	t.Run("one byte over the caller cap refuses", func(t *testing.T) {
		source := &sourceStream{remaining: 1025, pattern: []byte("x")}
		_, err := Body(source, "", 1024, nil)
		rejected := wantReason(t, err, reasonBodyTooLarge)
		if rejected["limit_bytes"] != "1024" || rejected["observed_bytes"] != "1025" {
			t.Fatalf("params = %v", rejected)
		}
	})
}

// TestGrabStreamSource proves the bounded source read refuses at cap+1 without
// draining a much larger input, and that an unrecorded source error keeps its own
// identity.
func TestGrabStreamSource(t *testing.T) {
	t.Run("a capped source is not drained", func(t *testing.T) {
		source := &sourceStream{remaining: 200 << 20, pattern: []byte("x")}
		_, err := readLimited(source, 1024, reasonBodyTooLarge, nil)
		wantReason(t, err, reasonBodyTooLarge)
		if source.remaining < (200<<20)-1025 {
			t.Fatalf("the capped read consumed %d bytes past the cap", (200<<20)-1025-source.remaining)
		}
	})
	t.Run("a source error keeps its identity without a recorder", func(t *testing.T) {
		sentinel := errors.New("source boundary")
		_, err := readLimited(sourceFault{err: sentinel}, 1024, reasonBodyTooLarge, nil)
		if err != sentinel {
			t.Fatalf("error = %v, want the source's own error", err)
		}
		if _, err := readLimited(sourceFault{err: sentinel}, 1024, reasonBodyTooLarge, &BodyDiagnosticContext{}); err != sentinel {
			t.Fatalf("an unbound context changed the source error: %v", err)
		}
	})
}
