package compat

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/ViktorsBaikers/Boxset/internal/compat/signalr"
	"github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// Stream refusals. Each names one recorded boundary in
// proof/reasons.json.
var (
	ErrStreamDraining = errors.New("compat_stream_draining")
	ErrStreamRevoked  = errors.New("compat_stream_revoked")
	ErrStreamOverflow = errors.New("compat_stream_overflow")
)

// Queue bounds mirror the recorded native event bounds (events
// queueFrames/queueBytes): one stalled consumer can neither grow
// memory nor hold a snapshot; it is closed with overflow instead.
const (
	MaxQueuedFrames = 256
	MaxQueuedBytes  = 256 << 10
)

// StreamCheck re-decides one admitted authority against its current
// rows. RecheckCompatAuthority has this shape behind a queries
// adapter; a nil check means the caller rechecks elsewhere and the
// registry only enforces revoke/drain.
type StreamCheck func(ctx context.Context, a Authority) (Authority, error)

// Conn is one admitted compatibility stream. Frames arrive on
// Frames in registry sequence order; Done closes exactly once with
// the recorded reason (revoked, drain or overflow) readable via
// Reason after Done fires.
type Conn struct {
	reg         *StreamRegistry
	auth        Authority
	snapshotSeq int64
	frames      chan signalr.SequencedFrame
	done        chan struct{}
	once        sync.Once

	mu          sync.Mutex
	reason      string
	queuedBytes int
	queuedCount int
}

// Recv returns the next committed frame in sequence order, or
// false when the stream is closed. It releases the frame's queue
// budget before returning, so a draining consumer frees its slot.
func (c *Conn) Recv(ctx context.Context) (signalr.SequencedFrame, bool) {
	select {
	case <-ctx.Done():
		return signalr.SequencedFrame{}, false
	case <-c.done:
		return signalr.SequencedFrame{}, false
	case msg := <-c.frames:
		c.mu.Lock()
		c.queuedCount--
		c.queuedBytes -= len(msg.Frame)
		c.mu.Unlock()
		return msg, true
	}
}

// Done closes when the stream ends for any reason.
func (c *Conn) Done() <-chan struct{} { return c.done }

// Reason is the close reason recorded at Done.
func (c *Conn) Reason() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reason
}

// SnapshotSeq is the watermark the client snapshotted at admission;
// replay delivers only frames past it (signalr.ReplayAfter).
func (c *Conn) SnapshotSeq() int64 { return c.snapshotSeq }

// Authority returns the conn's last revalidated authority.
func (c *Conn) Authority() Authority {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.auth
}

// Close ends the stream explicitly with reason, once.
func (c *Conn) Close(reason string) {
	c.once.Do(func() {
		c.mu.Lock()
		c.reason = reason
		c.mu.Unlock()
		close(c.done)
		c.reg.unregister(c)
	})
}

// Revalidate runs the registry check now: a revoked, disabled or
// role-narrowed authority closes the stream before another frame
// can be delivered, and the check error returns to the caller.
func (c *Conn) Revalidate(ctx context.Context) error {
	if c.reg.check == nil {
		return nil
	}
	current, err := c.reg.check(ctx, c.Authority())
	if err != nil {
		c.Close("revoked")
		return err
	}
	c.mu.Lock()
	c.auth = current
	c.mu.Unlock()
	return nil
}

// StreamRegistry is the service-level live-media stream set: bounded
// per-connection queues, monotonic publish sequence, explicit close
// on revoke and drain. It writes no socket and holds no store
// snapshot; the HTTP transport (blocked, see StreamWireRefusal)
// drains Frames per conn.
type StreamRegistry struct {
	check StreamCheck

	mu     sync.Mutex
	conns  map[*Conn]struct{}
	closed bool
	seq    int64
}

// NewStreamRegistry builds an empty registry under check (may be nil).
func NewStreamRegistry(check StreamCheck) *StreamRegistry {
	return &StreamRegistry{check: check, conns: map[*Conn]struct{}{}}
}

// Admit reserves one stream at snapshotSeq after a current-authority
// check. A draining registry refuses; an authority naming neither
// user nor key refuses as forbidden.
func (r *StreamRegistry) Admit(ctx context.Context, a Authority, snapshotSeq int64) (*Conn, error) {
	if a.UserID == 0 && a.KeyID == 0 {
		return nil, ErrCompatForbidden
	}
	if r.check != nil {
		current, err := r.check(ctx, a)
		if err != nil {
			return nil, err
		}
		a = current
	}
	c := &Conn{
		reg:         r,
		auth:        a,
		snapshotSeq: snapshotSeq,
		frames:      make(chan signalr.SequencedFrame, MaxQueuedFrames),
		done:        make(chan struct{}),
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, ErrStreamDraining
	}
	r.conns[c] = struct{}{}
	return c, nil
}

// Sequence returns the last assigned publish sequence.
func (r *StreamRegistry) Sequence() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.seq
}

// PublishCommitted frames one committed payload and delivers it in
// sequence order to every open conn. A conn whose bounded queue is
// full closes with overflow rather than blocking the publisher or
// growing memory; the count returned excludes closed conns. After
// Drain it refuses: no accepted effect is delivered past drain.
func (r *StreamRegistry) PublishCommitted(payload []byte) (int, error) {
	frame, err := signalr.ProjectCommitted(payload)
	if err != nil {
		return 0, err
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return 0, ErrStreamDraining
	}
	r.seq++
	msg := signalr.SequencedFrame{Seq: r.seq, Frame: frame}
	delivered := 0
	var overflow []*Conn
	for c := range r.conns {
		c.mu.Lock()
		if c.queuedCount >= MaxQueuedFrames || c.queuedBytes+len(frame) > MaxQueuedBytes {
			c.mu.Unlock()
			overflow = append(overflow, c)
			continue
		}
		c.queuedCount++
		c.queuedBytes += len(frame)
		c.mu.Unlock()
		// The frame channel is bounded by the same count checked
		// above under c.mu, and only this publisher sends, in
		// sequence order, so the send cannot block or reorder.
		c.frames <- msg
		delivered++
	}
	r.mu.Unlock()
	for _, c := range overflow {
		c.Close("overflow")
	}
	return delivered, nil
}

// RevokeKey closes every stream admitted under keyID; RevokeUser
// every stream of userID. Both return the closed count and are the
// explicit-close path a key revocation or account change drives.
func (r *StreamRegistry) RevokeKey(keyID int64) int {
	return r.revokeMatching(func(a Authority) bool { return a.KeyID == keyID && keyID != 0 })
}

func (r *StreamRegistry) RevokeUser(userID int64) int {
	return r.revokeMatching(func(a Authority) bool { return a.UserID == userID && userID != 0 })
}

func (r *StreamRegistry) revokeMatching(match func(Authority) bool) int {
	r.mu.Lock()
	var targets []*Conn
	for c := range r.conns {
		if match(c.Authority()) {
			targets = append(targets, c)
		}
	}
	r.mu.Unlock()
	for _, c := range targets {
		c.Close("revoked")
	}
	return len(targets)
}

// RevalidateAll re-decides every open stream; each failure closes
// its stream as revoked. It returns the revoked count.
func (r *StreamRegistry) RevalidateAll(ctx context.Context) int {
	r.mu.Lock()
	conns := make([]*Conn, 0, len(r.conns))
	for c := range r.conns {
		conns = append(conns, c)
	}
	r.mu.Unlock()
	revoked := 0
	for _, c := range conns {
		if err := c.Revalidate(ctx); err != nil {
			revoked++
		}
	}
	return revoked
}

// Drain refuses new admissions and closes every open stream
// explicitly with reason drain. It returns the closed count and is
// idempotent: a second drain closes nothing.
func (r *StreamRegistry) Drain() int {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return 0
	}
	r.closed = true
	conns := make([]*Conn, 0, len(r.conns))
	for c := range r.conns {
		conns = append(conns, c)
	}
	r.mu.Unlock()
	for _, c := range conns {
		c.Close("drain")
	}
	return len(conns)
}

func (r *StreamRegistry) unregister(c *Conn) {
	r.mu.Lock()
	delete(r.conns, c)
	r.mu.Unlock()
}

// StreamWireRefusal is the live-media handler seam while HZN-001 /
// HZN-004 are open: the finite manifest carries no SignalR record
// (negotiate, upgrade or message shape), so dispatch must refuse
// rather than guess a DTO. The refusal still proves authority
// first — the presented key is rechecked against its current row
// and intersected with the resolved records' required rights
// before the wire-blocked outcome. The registry above is the
// service-level stream implementation the future transport calls.
func (s *Service) StreamWireRefusal(ctx context.Context, q *db.Queries, a Authority, records []Record) error {
	current, err := RecheckCompatAuthority(ctx, q, a)
	if err != nil {
		return err
	}
	if !Authorized(current.Rights, records) {
		return ErrCompatForbidden
	}
	_, nerr := signalr.Negotiate()
	return fmt.Errorf("signalr wire records %d blocked (HZN-001/HZN-004): %w: %v", len(records), ErrWireBlocked, nerr)
}
