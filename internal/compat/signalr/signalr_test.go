package signalr_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/compat/signalr"
)

func TestCompatAC014LiveMediaStream(t *testing.T) {
	// Framing: one JSON value, 0x1E-terminated; a partial tail
	// stays a remainder and is never delivered half-framed.
	one, err := signalr.EncodeFrame([]byte(`{"n":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if one[len(one)-1] != signalr.Separator {
		t.Fatalf("frame terminator = %q, want 0x1E", one[len(one)-1])
	}
	two, err := signalr.EncodeFrame([]byte(`{"n":2}`))
	if err != nil {
		t.Fatal(err)
	}
	buf := append(append([]byte{}, one...), two...)
	buf = append(buf, []byte(`{"n":3}`)...) // no terminator yet
	frames, rest, err := signalr.SplitFrames(buf)
	if err != nil {
		t.Fatal(err)
	}
	if len(frames) != 2 || string(frames[0]) != `{"n":1}` || string(frames[1]) != `{"n":2}` {
		t.Fatalf("frames = %q, want the two complete JSON payloads", frames)
	}
	if string(rest) != `{"n":3}` {
		t.Fatalf("rest = %q, want the unterminated tail", rest)
	}
	// Invalid and oversize payloads frame nothing.
	for _, bad := range []struct {
		payload []byte
		want    error
	}{
		{nil, signalr.ErrFrameInvalid},
		{[]byte("not json"), signalr.ErrFrameInvalid},
		{[]byte(`{"a":1} {"b":2}`), signalr.ErrFrameInvalid},
		{[]byte(`"` + strings.Repeat("x", signalr.MaxPayloadBytes) + `"`), signalr.ErrFrameTooLarge},
	} {
		if _, err := signalr.EncodeFrame(bad.payload); !errors.Is(err, bad.want) {
			t.Fatalf("EncodeFrame(%q…) err = %v, want %v", bad.payload[:min(8, len(bad.payload))], err, bad.want)
		}
	}
	if _, _, err := signalr.SplitFrames([]byte{signalr.Separator}); !errors.Is(err, signalr.ErrFrameInvalid) {
		t.Fatalf("empty frame err = %v, want invalid", err)
	}
	// Snapshot then replay: only post-snapshot frames, in order.
	seq := []signalr.SequencedFrame{
		{Seq: 3, Frame: []byte(`{"n":3}`)},
		{Seq: 1, Frame: []byte(`{"n":1}`)},
		{Seq: 2, Frame: []byte(`{"n":2}`)},
	}
	replay := signalr.ReplayAfter(1, seq)
	if len(replay) != 2 || replay[0].Seq != 2 || replay[1].Seq != 3 {
		t.Fatalf("replay = %+v, want seq 2,3 in order", replay)
	}
	// Committed projection frames the caller's payload verbatim.
	projected, err := signalr.ProjectCommitted([]byte(`{"title":7}`))
	if err != nil {
		t.Fatal(err)
	}
	if string(projected) != "{\"title\":7}\x1e" {
		t.Fatalf("projected = %q, want payload + 0x1E", projected)
	}
}

func TestSignalRUpgradeAndNegotiateBlocked(t *testing.T) {
	// RFC 6455 §1.3 worked example.
	if got := signalr.AcceptKey("dGhlIHNhbXBsZSBub25jZQ=="); got != "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=" {
		t.Fatalf("AcceptKey = %q, want the RFC 6455 example value", got)
	}
	valid := httptest.NewRequest(http.MethodGet, "/signalr/messages", nil)
	valid.Header.Set("Upgrade", "websocket")
	valid.Header.Set("Connection", "keep-alive, Upgrade")
	valid.Header.Set("Sec-Websocket-Version", "13")
	valid.Header.Set("Sec-Websocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	if err := signalr.ValidateUpgrade(valid); err != nil {
		t.Fatalf("valid upgrade refused: %v", err)
	}
	for name, mutate := range map[string]func(*http.Request){
		"post":       func(r *http.Request) { r.Method = http.MethodPost },
		"no-upgrade": func(r *http.Request) { r.Header.Del("Upgrade") },
		"version":    func(r *http.Request) { r.Header.Set("Sec-Websocket-Version", "12") },
		"short-key":  func(r *http.Request) { r.Header.Set("Sec-Websocket-Key", "aGVsbG8=") },
		"bad-key":    func(r *http.Request) { r.Header.Set("Sec-Websocket-Key", "!!!") },
	} {
		r := valid.Clone(valid.Context())
		mutate(r)
		if err := signalr.ValidateUpgrade(r); !errors.Is(err, signalr.ErrUpgradeInvalid) {
			t.Fatalf("%s upgrade err = %v, want invalid", name, err)
		}
	}
	// Negotiate stays blocked: no manifest record settles its DTO.
	if body, err := signalr.Negotiate(); !errors.Is(err, signalr.ErrNegotiateBlocked) || body != nil {
		t.Fatalf("Negotiate = %q, %v; want nil body + blocked", body, err)
	}
}
