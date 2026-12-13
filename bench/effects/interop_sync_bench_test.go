package main

import (
	"strconv"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/interop"
)

// BenchmarkInteropSyncSnapshotDiffApply measures one complete membership
// snapshot build plus four-mode diff at the 500000-row bound.
func BenchmarkInteropSyncSnapshotDiffApply(b *testing.B) {
	const n = 500000
	remote := make([]interop.MemberRow, n)
	local := make([]interop.MemberLocal, n)
	for i := range n {
		id := strconv.Itoa(i + 1)
		remote[i] = interop.MemberRow{SourceID: id, Present: true, Monitored: i%2 == 0}
		local[i] = interop.MemberLocal{SourceID: id, Mapped: true, SlotID: int64(i + 1), Owner: "local", Present: true, Monitored: false}
	}
	b.ResetTimer()
	for b.Loop() {
		snap, err := interop.BuildMembershipSnapshot("bench", remote, true)
		if err != nil {
			b.Fatal(err)
		}
		diffs, err := interop.PlanMembership("two_way", nil, local, snap.Rows)
		if err != nil {
			b.Fatal(err)
		}
		if len(diffs) != 2*n {
			b.Fatalf("diffs = %d, want %d", len(diffs), 2*n)
		}
	}
}
