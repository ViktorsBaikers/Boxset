package notify

import "time"

// SetQuiet enters or leaves quiet hours. Entering retains everything.
// Leaving promotes windows whose stored deadline passed during quiet to
// ready, merges ready compatible summary-capable groups into one digest
// per group, and emits every other ready batch unchanged. Unfinished
// windows keep their deadlines: release neither flushes nor resets them.
func (en *Engine) SetQuiet(quiet bool, now time.Time) []Message {
	en.mu.Lock()
	defer en.mu.Unlock()
	if quiet {
		en.quiet = true
		return nil
	}
	wasQuiet := en.quiet
	en.quiet = false
	if !wasQuiet {
		return nil
	}
	var ready, keep []*batch
	for _, b := range en.batches {
		if b.Ready || (!b.Deadline.IsZero() && !now.Before(b.Deadline)) {
			ready = append(ready, b)
		} else {
			keep = append(keep, b)
		}
	}
	en.batches = keep

	var out []Message
	digests := map[string]int{} // digest key -> index in out
	for _, b := range ready {
		if len(b.Events) == 0 {
			continue
		}
		if batchDigestEligible(b) {
			if i, ok := digests[b.DigestKey]; ok {
				out[i] = mergeDigest(out[i], b)
				continue
			}
			digests[b.DigestKey] = len(out)
			out = append(out, messageOf(MessageDigest, b.Events, b.Deadline))
			continue
		}
		out = append(out, en.readyMessage(b))
	}
	return out
}

func batchDigestEligible(b *batch) bool {
	for _, e := range b.Events {
		if !digestEligible(e) {
			return false
		}
	}
	return b.DigestKey != ""
}

func mergeDigest(m Message, b *batch) Message {
	for _, e := range b.Events {
		m.Identities = append(m.Identities, e.Identity)
		m.Selected += e.Selected
		m.Completed += e.Completed
		m.Skipped += e.Skipped
		m.Remaining += e.Remaining
	}
	if m.WindowDeadline.IsZero() || (!b.Deadline.IsZero() && b.Deadline.Before(m.WindowDeadline)) {
		m.WindowDeadline = b.Deadline
	}
	return m
}

func (en *Engine) readyMessage(b *batch) Message {
	kind := MessagePartial
	switch {
	case b.Settlement:
		kind = MessageSettlement
	case !b.Events[0].Operation:
		kind = MessageEvent
	case en.flushed[b.Key] > 0:
		kind = MessageFollowUp
	}
	if kind == MessagePartial || kind == MessageFollowUp {
		en.flushed[b.Key]++
	}
	return messageOf(kind, b.Events, b.Deadline)
}
