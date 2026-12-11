//go:build !race

package install

// snapInterpCopyBlobSize is the zeroblob size seeded by the copy stage of
// TestSnapshotProcessInterruption. Normal builds seed 24 MiB (a ~48 MiB hex
// name) so the VACUUM INTO copy outgrows the pager cache and reaches disk
// well before it ends; the race build uses a smaller size (see
// snapinterp_size_race_test.go) because race instrumentation slows every
// pass over the seeded database past the suite timeout at the full size.
const snapInterpCopyBlobSize = 24 << 20
