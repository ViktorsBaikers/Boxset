package notify

import (
	"encoding/json"
	"time"
)

// Add commits one outcome. It returns a message only when the event is
// ready immediately: a non-operation event outside quiet hours, or an
// operation settlement outside quiet hours. A replayed accepted
// identity is ignored, so counts never double.
func (en *Engine) Add(e Event, now time.Time) ([]Message, error) {
	if err := e.validate(); err != nil {
		return nil, err
	}
	en.mu.Lock()
	defer en.mu.Unlock()
	if en.seen[e.Identity] {
		return nil, nil
	}
	if !e.Operation {
		return en.addNonOperation(e)
	}
	return en.addOperation(e, now)
}

func (en *Engine) addNonOperation(e Event) ([]Message, error) {
	if !en.quiet {
		en.accept(e)
		return []Message{messageOf(MessageEvent, []Event{e}, time.Time{})}, nil
	}
	key, err := BatchKey(e)
	if err != nil {
		return nil, err
	}
	b := en.findReady(key)
	if b == nil {
		b = &batch{Key: key, Ready: true}
		dkey, err := DigestKey(e)
		if err != nil {
			return nil, err
		}
		b.DigestKey = dkey
		en.batches = append(en.batches, b)
	}
	if len(b.Events) >= MaxPendingPerBatch {
		return nil, errInvalid("batch_full")
	}
	b.Events = append(b.Events, e)
	en.accept(e)
	return nil, nil
}

func (en *Engine) findReady(key string) *batch {
	for _, b := range en.batches {
		if b.Key == key && b.Ready {
			return b
		}
	}
	return nil
}

func (en *Engine) addOperation(e Event, now time.Time) ([]Message, error) {
	key, err := BatchKey(e)
	if err != nil {
		return nil, err
	}
	b := en.findBatch(key)
	if b != nil && en.quiet && !now.Before(b.Deadline) {
		b.Ready = true // due window seals during quiet; later progress opens a new one
		if !e.Settlement {
			b = nil
		}
	}
	if b == nil && en.quiet && e.Settlement {
		b = en.findReady(key)
	}
	if b == nil {
		dkey, err := DigestKey(e)
		if err != nil {
			return nil, err
		}
		// First event stores the deadline; it is never slid or recomputed.
		b = &batch{Key: key, DigestKey: dkey, Deadline: now.Add(Window)}
		en.batches = append(en.batches, b)
	}
	if len(b.Events) >= MaxPendingPerBatch {
		return nil, errInvalid("batch_full")
	}
	b.Events = append(b.Events, e)
	en.accept(e)
	if e.Settlement {
		b.Settlement = true
		if en.quiet {
			b.Ready = true // retained; digests or emits at release
			return nil, nil
		}
		en.removeBatch(b)
		return []Message{messageOf(MessageSettlement, b.Events, b.Deadline)}, nil
	}
	return nil, nil
}

// FlushDue emits every window whose stored deadline has passed. Outside
// quiet hours each becomes a partial, then a follow-up for later windows
// of the same group. During quiet hours due windows merely become ready
// and are retained. An empty window never emits.
func (en *Engine) FlushDue(now time.Time) []Message {
	en.mu.Lock()
	defer en.mu.Unlock()
	var out []Message
	for _, b := range append([]*batch(nil), en.batches...) {
		if len(b.Events) == 0 || b.Deadline.IsZero() || now.Before(b.Deadline) {
			continue
		}
		if en.quiet {
			b.Ready = true
			continue
		}
		if b.Ready {
			continue
		}
		kind := MessagePartial
		if en.flushed[b.Key] > 0 {
			kind = MessageFollowUp
		}
		en.flushed[b.Key]++
		out = append(out, messageOf(kind, b.Events, b.Deadline))
		en.removeBatch(b)
	}
	return out
}

// Pending reports the stored deadline of one group, if a window is open.
func (en *Engine) Pending(key string) (time.Time, bool) {
	en.mu.Lock()
	defer en.mu.Unlock()
	if b := en.findBatch(key); b != nil {
		return b.Deadline, true
	}
	return time.Time{}, false
}

// Quiet reports whether quiet hours are in force.
func (en *Engine) Quiet() bool {
	en.mu.Lock()
	defer en.mu.Unlock()
	return en.quiet
}

// Snapshot is the restart image: stored deadlines, pending and ready
// events, accepted identities and per-group flush counts. Deadlines are
// absolute instants, so a restore never restarts a window.
type Snapshot struct {
	Quiet   bool            `json:"quiet"`
	Batches []BatchSnapshot `json:"batches"`
	Seen    []string        `json:"seen"`
	Flushed map[string]int  `json:"flushed"`
}

// BatchSnapshot is one stored window verbatim.
type BatchSnapshot struct {
	Key        string    `json:"key"`
	DigestKey  string    `json:"digest_key"`
	Deadline   time.Time `json:"deadline"`
	Ready      bool      `json:"ready"`
	Settlement bool      `json:"settlement"`
	Events     []Event   `json:"events"`
}

// Snapshot copies the engine state for durable retention by the caller.
func (en *Engine) Snapshot() Snapshot {
	en.mu.Lock()
	defer en.mu.Unlock()
	s := Snapshot{Quiet: en.quiet, Flushed: map[string]int{}}
	for k, v := range en.flushed {
		s.Flushed[k] = v
	}
	s.Seen = append(s.Seen, en.seenList...)
	for _, b := range en.batches {
		s.Batches = append(s.Batches, BatchSnapshot{
			Key: b.Key, DigestKey: b.DigestKey, Deadline: b.Deadline,
			Ready: b.Ready, Settlement: b.Settlement,
			Events: append([]Event(nil), b.Events...),
		})
	}
	return s
}

// Restore rebuilds an engine from a snapshot, keeping every stored
// deadline exactly as saved.
func Restore(s Snapshot) (*Engine, error) {
	en := New()
	en.quiet = s.Quiet
	for k, v := range s.Flushed {
		if v < 0 {
			return nil, errInvalid("negative_flush_count")
		}
		en.flushed[k] = v
	}
	for _, id := range s.Seen {
		if id == "" || en.seen[id] {
			return nil, errInvalid("bad_seen_identity")
		}
		en.seen[id] = true
		en.seenList = append(en.seenList, id)
	}
	for _, bs := range s.Batches {
		if len(bs.Events) == 0 {
			return nil, errInvalid("empty_batch")
		}
		if len(bs.Events) > MaxPendingPerBatch {
			return nil, errInvalid("batch_full")
		}
		for _, e := range bs.Events {
			if err := e.validate(); err != nil {
				return nil, err
			}
			if !en.seen[e.Identity] {
				return nil, errInvalid("unseen_batch_event")
			}
		}
		en.batches = append(en.batches, &batch{
			Key: bs.Key, DigestKey: bs.DigestKey, Deadline: bs.Deadline,
			Ready: bs.Ready, Settlement: bs.Settlement,
			Events: append([]Event(nil), bs.Events...),
		})
	}
	return en, nil
}

// MarshalSnapshot encodes a restart image; UnmarshalSnapshot is its door.
func MarshalSnapshot(s Snapshot) ([]byte, error) { return json.Marshal(s) }

// UnmarshalSnapshot decodes a restart image produced by MarshalSnapshot.
func UnmarshalSnapshot(data []byte) (Snapshot, error) {
	var s Snapshot
	if err := json.Unmarshal(data, &s); err != nil {
		return Snapshot{}, errInvalid("bad_snapshot_json")
	}
	return s, nil
}
