// The revision discipline of one live invalidation: committed collection
// revisions only move forward, so a duplicate or out-of-order arrival is
// dropped instead of repainting a newer snapshot with an older one.

// At most one refetch per key in any window of this length, however many
// frames arrived meanwhile (AC-022).
export const LIVE_REFETCH_WINDOW_MS = 250;

export class RevisionGate {
	#seen = -1;

	// accept reports whether revision is newer than every revision already
	// applied; only then may its frame invalidate.
	accept(revision: number): boolean {
		if (revision <= this.#seen) return false;
		this.#seen = revision;
		return true;
	}

	// reset forgets the seen revision. An identity loss resets the gate, so a
	// restored installation whose revisions restart reads afresh.
	reset(): void {
		this.#seen = -1;
	}
}
