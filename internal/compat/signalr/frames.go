// Package signalr is the compatibility live-media transport seam:
// the standard SignalR JSON framing (one JSON value per message,
// terminated by 0x1E) and the RFC 6455 upgrade primitives. It holds
// no DTOs: a negotiate response or a media message shape exists
// only when the finite wire manifest records it (HZN-001), and no
// record does, so negotiate refuses (negotiate.go) while framing a
// caller-supplied, already-committed payload is reachable now.
package signalr

import (
	"bytes"
	"encoding/json"
	"errors"
)

// Separator terminates every JSON-protocol message.
const Separator = 0x1E

// MaxPayloadBytes bounds one frame's JSON payload. It mirrors the
// recorded native event payload bound (events payloadBytes); a
// larger committed payload refuses rather than streaming unbounded.
const MaxPayloadBytes = 8192

// MaxBufferBytes bounds one SplitFrames input, complete frames and
// partial tail together.
const MaxBufferBytes = 1 << 20

var (
	ErrFrameInvalid  = errors.New("compat_stream_frame_invalid")
	ErrFrameTooLarge = errors.New("compat_stream_frame_too_large")
)

// EncodeFrame frames one JSON payload with the 0x1E terminator. The
// payload must be exactly one non-empty JSON value within the bound;
// anything else refuses and frames nothing.
func EncodeFrame(payload []byte) ([]byte, error) {
	if len(payload) == 0 || !json.Valid(payload) {
		return nil, ErrFrameInvalid
	}
	if len(payload) > MaxPayloadBytes {
		return nil, ErrFrameTooLarge
	}
	out := make([]byte, len(payload)+1)
	copy(out, payload)
	out[len(payload)] = Separator
	return out, nil
}

// SplitFrames cuts every complete 0x1E-terminated frame from buf and
// returns the partial tail (no terminator yet) as the remainder.
// Empty frames and non-JSON frames refuse whole; the caller keeps
// its buffer and closes the stream rather than skipping bytes.
func SplitFrames(buf []byte) (frames [][]byte, rest []byte, err error) {
	if len(buf) > MaxBufferBytes {
		return nil, nil, ErrFrameTooLarge
	}
	for len(buf) > 0 {
		i := bytes.IndexByte(buf, Separator)
		if i < 0 {
			return frames, buf, nil
		}
		frame := buf[:i]
		if len(frame) == 0 || !json.Valid(frame) {
			return nil, nil, ErrFrameInvalid
		}
		if len(frame) > MaxPayloadBytes {
			return nil, nil, ErrFrameTooLarge
		}
		cp := make([]byte, len(frame))
		copy(cp, frame)
		frames = append(frames, cp)
		buf = buf[i+1:]
	}
	return frames, nil, nil
}
