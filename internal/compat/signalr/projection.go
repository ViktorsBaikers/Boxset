package signalr

import "sort"

// ProjectCommitted frames one already-committed media payload. The
// payload's fields belong to the committing owner and arrive here
// encoded; this seam invents none and frames only what committed.
func ProjectCommitted(payload []byte) ([]byte, error) {
	return EncodeFrame(payload)
}

// SequencedFrame is one committed payload in publish order. Seq is
// assigned by the stream registry at acceptance, never by a sender.
type SequencedFrame struct {
	Seq   int64
	Frame []byte
}

// ReplayAfter returns the frames a client that snapshotted at
// snapshotSeq still needs: every frame past the snapshot, in
// sequence order (snapshot first, then replay, never interleaved).
func ReplayAfter(snapshotSeq int64, frames []SequencedFrame) []SequencedFrame {
	out := make([]SequencedFrame, 0, len(frames))
	for _, f := range frames {
		if f.Seq > snapshotSeq {
			out = append(out, f)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Seq < out[j].Seq })
	return out
}
