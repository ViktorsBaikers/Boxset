package events

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
)

// heartbeat is one idle proof: a comment line, which carries no data and cannot
// be mistaken for a frame.
var heartbeat = []byte(": hb\n\n")

// Stream is one admitted subscriber. The hub hands frames to its queue without
// waiting; this stream's own goroutine revalidates the credential before every
// frame, writes it under the frame deadline and closes when authority, the queue
// or the drain says so.

// queuedFrame is one undelivered frame with its typed private audience:
// zero requester is a broadcast frame, any other value is decided again
// against the current principal at the final write.
type queuedFrame struct {
	frame     []byte
	requester int64
}

var errAudienceRevoked = errors.New("audience_revoked")

type Stream struct {
	hub       *Hub
	principal auth.Principal
	ref       auth.CredentialRef
	cap       string // its counter in the hub's stream cap
	user      int64
	watermark int64

	mu         sync.Mutex
	replay     []queuedFrame
	resync     string // a cursor the hub cannot honour; sent after hello
	queue      []queuedFrame
	bytes      int
	lastQueued int64
	overflowAt int64
	halted     bool
	draining   bool
	notify     chan struct{}
}

// delivers reports whether this stream may receive a frame gated by right
// for requester (zero for a broadcast frame). A private request frame needs
// the read-own right and the typed audience: the linked requester or a
// current admin. It runs under the stream mutex because the stream replaces
// its principal with the first rechecked one.
func (s *Stream) delivers(right string, requester int64) bool {
	if right == "" && requester == 0 {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if requester != 0 {
		return audienceOK(s.principal, s.user, requester)
	}
	return s.principal.Has(right)
}

// audienceOK is the typed private audience decided against one principal:
// the read-own right plus being the named requester or holding the approve
// right only a current admin grant carries.
func audienceOK(p auth.Principal, user, requester int64) bool {
	return p.Has(auth.RightRequestsReadOwn) && (user == requester || p.Has(auth.RightRequestsApprove))
}

// signal wakes the stream's goroutine without waiting for it.
func (s *Stream) signal() {
	select {
	case s.notify <- struct{}{}:
	default:
	}
}

// enqueue accepts one encoded frame, or records that the queue overflowed: the
// frame is never kept, and the stream will announce resync{overflow} with the
// watermark of the last frame it did accept.
func (s *Stream) enqueue(seq int64, next queuedFrame) {
	s.mu.Lock()
	if s.halted || s.draining {
		s.mu.Unlock()
		return
	}
	// Once a frame has been refused the stream ends at the announced watermark:
	// a frame accepted after it could only reach the wire behind that watermark.
	if s.overflowAt != 0 {
		s.mu.Unlock()
		return
	}
	if len(s.queue) >= queueFrames || s.bytes+len(next.frame) > queueBytes {
		s.overflowLocked(s.lastQueued)
		s.signal()
		s.mu.Unlock()
		s.resynced()
		return
	}
	s.queue = append(s.queue, next)
	s.bytes += len(next.frame)
	s.lastQueued = seq
	s.signal()
	s.mu.Unlock()
}

// overflow records that seq cannot be represented: the stream announces the
// recovery watermark once its earlier queued frames are delivered, then closes.
func (s *Stream) overflow(seq int64) {
	s.mu.Lock()
	first := s.overflowAt == 0
	s.overflowLocked(seq)
	s.signal()
	s.mu.Unlock()
	if first {
		s.resynced()
	}
}

func (s *Stream) overflowLocked(seq int64) {
	if seq > s.overflowAt {
		s.overflowAt = seq
	}
}

// resynced tells the composition's bounded resync seam once, outside every
// lock. The default is no hook: the resync frame itself is the contract.
func (s *Stream) resynced() {
	if hook := s.hub.cfg.ResyncHook; hook != nil {
		hook("overflow")
	}
}

// stop ends the stream before another frame: the principal's authority changed.
func (s *Stream) stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.halted = true
	s.signal()
}

// drain lets the stream deliver what is already queued and then end.
func (s *Stream) drain() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.draining = true
	s.signal()
}

// pop hands the next queued frame to the stream's goroutine. lastQueued stays the
// last frame the queue accepted: it is the watermark an overflow announces, and a
// frame the peer has already been sent is never the bound of that.
func (s *Stream) pop() (queuedFrame, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.queue) == 0 {
		return queuedFrame{}, false
	}
	next := s.queue[0]
	s.queue = s.queue[1:]
	s.bytes -= len(next.frame)
	return next, true
}

func (s *Stream) state() (halted, draining bool, overflow int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.halted, s.draining, s.overflowAt
}

// Serve writes the stream's frames until it closes: hello first, then the
// cursor's replay or its refusal, then live frames and heartbeats. Every frame
// and heartbeat is preceded by the one current-authority decision; a frame the
// credential no longer authorizes is never written.
func (s *Stream) Serve(ctx huma.Context) {
	defer s.hub.finished(s)
	writer, ok := ctx.BodyWriter().(http.ResponseWriter)
	if !ok {
		return
	}
	control := http.NewResponseController(writer)
	ctx.SetHeader("Content-Type", "text/event-stream")
	ctx.SetHeader("Cache-Control", "no-store")
	ctx.SetStatus(http.StatusOK)

	// The first decision arms this stream's own expiry timer, refuses a
	// credential that expired between the guard and the stream, and replaces the
	// admission principal with the current one, so a user edit between the guard
	// and Admit cannot make hello carry stale identity.
	principal, expires, err := s.current(ctx.Context())
	if err != nil {
		return
	}
	s.mu.Lock()
	s.principal = principal
	s.mu.Unlock()
	if err := s.write(ctx, control, s.hello()); err != nil {
		return
	}
	if s.resync != "" {
		// The cursor cannot be honoured: the client refetches its snapshot and
		// opens a new stream from the recovery watermark.
		_ = s.write(ctx, control, resyncFrame(s.hub, s.watermark, s.resync))
		return
	}
	for _, frame := range s.replay {
		// The drain or the principal may have stopped this stream between frames:
		// a halt ends the replay rather than resting on the per-frame write bound.
		if halted, _, _ := s.state(); halted {
			return
		}
		if err := s.writeFrame(ctx, control, frame); err != nil {
			return
		}
	}

	every := s.hub.cfg.Heartbeat
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	var expiry <-chan time.Time
	if !expires.IsZero() {
		timer := time.NewTimer(time.Until(expires))
		defer timer.Stop()
		expiry = timer.C
	}
	for {
		if halted, _, _ := s.state(); halted {
			return
		}
		if frame, ok := s.pop(); ok {
			if err := s.writeFrame(ctx, control, frame); err != nil {
				return
			}
			continue
		}
		halted, draining, overflow := s.state()
		if halted || draining {
			return
		}
		if overflow != 0 {
			_ = s.write(ctx, control, resyncFrame(s.hub, overflow, "overflow"))
			return
		}
		select {
		case <-ctx.Context().Done():
			return
		case <-s.notify:
		case <-ticker.C:
			if err := s.write(ctx, control, heartbeat); err != nil {
				return
			}
		case <-expiry:
			return
		}
	}
}

// hello is the first frame: the watermark, and the identity the client confirms
// its tab against.
func (s *Stream) hello() []byte {
	rights := append([]string(nil), s.principal.Rights...)
	hello := EventHello{
		Watermark:    s.watermark,
		InstallID:    s.hub.cfg.InstallID,
		RestoreEpoch: s.hub.cfg.RestoreEpoch,
		UserID:       s.ref.User(),
		Credential:   s.ref.Credential(),
		Rights:       rights,
	}
	if s.principal.Key() != "" {
		exact := s.principal.ExactAuthority()
		hello.PermissionKey = s.principal.Key()
		hello.ExactAuthority = &exact
	}
	payload, _ := json.Marshal(hello)
	return encodeFrame(s.hub.frameID(s.watermark), "hello", payload)
}

func resyncFrame(h *Hub, watermark int64, reason string) []byte {
	payload, _ := json.Marshal(EventResync{Watermark: watermark, Reason: reason})
	return encodeFrame(h.frameID(watermark), "resync", payload)
}

// current re-runs the one current-authority decision for this stream's
// provenance under the frame deadline. It runs on the stream's own goroutine and
// never under the hub mutex, and writes nothing.
func (s *Stream) current(ctx context.Context) (auth.Principal, time.Time, error) {
	check, cancel := context.WithTimeout(ctx, frameDeadline)
	defer cancel()
	return s.hub.cfg.Revalidate(check, s.ref)
}

// write revalidates, writes and flushes one frame inside the frame deadline: the
// deadline is armed first so a stalled lookup, not only a stalled write, is
// bounded by it, and a stalled client is bounded by it rather than by the
// stream's life.
func (s *Stream) write(ctx huma.Context, control *http.ResponseController, frame []byte) error {
	return s.writeFrame(ctx, control, queuedFrame{frame: frame})
}

// writeFrame is the final write of one queued frame: it revalidates
// authority and, for a private request frame, re-decides the audience
// against the fresh principal — and the bound current linked-or-admin
// decision, when one is bound — before any byte reaches the wire. A frame
// whose audience ended while it sat queued closes this stream; it is never
// written, and no other stream is touched. The decision runs on this
// stream's goroutine under the frame deadline, never under the hub mutex.
func (s *Stream) writeFrame(ctx huma.Context, control *http.ResponseController, next queuedFrame) error {
	_ = control.SetWriteDeadline(time.Now().Add(frameDeadline))
	principal, _, err := s.current(ctx.Context())
	if err != nil {
		s.hub.log("stream_closed", "reason", "credential_invalid", "credential", s.ref.Credential())
		return err
	}
	if next.requester != 0 {
		allowed := audienceOK(principal, s.user, next.requester)
		if allowed && s.hub.cfg.RequestAudience != nil {
			check, cancel := context.WithTimeout(ctx.Context(), frameDeadline)
			allowed = s.hub.cfg.RequestAudience(check, s.ref, next.requester)
			cancel()
		}
		if !allowed {
			s.hub.log("stream_closed", "reason", "audience_revoked", "credential", s.ref.Credential())
			return errAudienceRevoked
		}
	}
	if _, err := ctx.BodyWriter().Write(next.frame); err != nil {
		return err
	}
	return control.Flush()
}

// finished returns the stream's capacity and lets a waiting Close proceed.
func (h *Hub) finished(s *Stream) {
	h.unsubscribe(s)
	h.stopped.Done()
}
