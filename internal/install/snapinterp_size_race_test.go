//go:build race

package install

// snapInterpCopyBlobSize is the zeroblob size seeded by the copy stage of
// TestSnapshotProcessInterruption under -race. Measured pre-fix on the host:
// the publish subtest (no blob) passes under race in ~20s wall including
// compile, while the copy subtest exceeds the 1700s test timeout, so the
// passes over the seeded database (seed UPDATE, the restart snapshot and
// its integrity check) dominate, not child startup or fixed setup. At
// 4 MiB the hex name is ~8 MiB, keeping the finished copy above the 8 MiB
// pager cache and far above copyProgress (1 MiB, where the child watcher
// exits), while the parent bound (under three quarters of the finished
// copy, ~6 MiB) stays well clear of that exit point. All assertions are
// unchanged relative to the chosen size.
const snapInterpCopyBlobSize = 4 << 20
