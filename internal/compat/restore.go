package compat

// Restored-world reconciliation (service level). An older restored
// application state reconnecting to newer files/client outcomes is
// reconciled here before any replay: evidence, accepted intent,
// needs and keeps are preserved, unknown stays explicit, and no
// blind replay or disposal is ever inferred — in particular not
// from a missing client plus an inaccessible payload. The bool
// fields on a disposition are therefore never true for Replay or
// Dispose in this seam; a later explicit, current-evidence step
// owns any such decision.

// RestoredIntent is one accepted intent surviving in the restored
// (older) state, keyed by scope/operation/payload hash.
type RestoredIntent struct {
	ScopeKey     string
	OperationKey string
	PayloadHash  string
	State        string
}

// RestoredObservation is one newer-world outcome observed for a
// scope/operation: its outcome, whether provenance (the original
// client/download/slot association) survived, whether the root is
// available, whether the client and payload are reachable, and
// whether a newer file collides with the intended one.
type RestoredObservation struct {
	ScopeKey          string
	OperationKey      string
	PayloadHash       string
	Outcome           string // completed | present | missing | ...
	Provenance        bool
	RootAvailable     bool
	ClientPresent     bool
	PayloadAccessible bool
	Collision         bool
}

// RestoredDisposition is the reconciled truth for one intent (or
// one orphan observation): reconciled, unknown, review or
// evidence-only, with the reason code that produced it.
type RestoredDisposition struct {
	ScopeKey         string
	OperationKey     string
	Disposition      string
	ReasonCode       string
	PreserveEvidence bool
	PreserveIntent   bool
	Replay           bool
	Dispose          bool
}

// ReconcileRestoredWorld matches restored intents to newer-world
// observations by scope/operation identity. An exact, fully
// provenanced match reconciles; a changed payload or a collision
// goes to review; missing provenance, root loss, an unreachable
// client/payload or a non-terminal outcome stays unknown. Every
// disposition preserves evidence (and intent, where one exists);
// none replays or disposes.
func ReconcileRestoredWorld(intents []RestoredIntent, observations []RestoredObservation) []RestoredDisposition {
	matched := make(map[int]bool, len(observations))
	out := make([]RestoredDisposition, 0, len(intents)+len(observations))
	for _, in := range intents {
		d := RestoredDisposition{
			ScopeKey: in.ScopeKey, OperationKey: in.OperationKey,
			PreserveEvidence: true, PreserveIntent: true,
		}
		idx := -1
		for i, obs := range observations {
			if obs.ScopeKey == in.ScopeKey && obs.OperationKey == in.OperationKey {
				idx = i
				break
			}
		}
		if idx < 0 {
			d.Disposition = "unknown"
			d.ReasonCode = "compat_restore_unknown"
			out = append(out, d)
			continue
		}
		matched[idx] = true
		obs := observations[idx]
		switch {
		case obs.PayloadHash != in.PayloadHash:
			d.Disposition = "review"
			d.ReasonCode = "compat_operation_conflict"
		case obs.Collision:
			d.Disposition = "review"
			d.ReasonCode = "compat_restore_collision"
		case !obs.Provenance || !obs.RootAvailable || !obs.ClientPresent || !obs.PayloadAccessible ||
			(obs.Outcome != "completed" && obs.Outcome != "present"):
			d.Disposition = "unknown"
			d.ReasonCode = "compat_restore_unknown"
		default:
			d.Disposition = "reconciled"
		}
		out = append(out, d)
	}
	for i, obs := range observations {
		if matched[i] {
			continue
		}
		out = append(out, RestoredDisposition{
			ScopeKey: obs.ScopeKey, OperationKey: obs.OperationKey,
			Disposition: "evidence-only", ReasonCode: "compat_restore_unknown",
			PreserveEvidence: true,
		})
	}
	return out
}
