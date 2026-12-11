//go:build !race

package server

// grabStreamTestSize is the streamed NZB size for TestGrabStreamComposition.
// Normal builds stream 200 MiB; the race build uses a smaller size (see
// grabstream_size_race_test.go) because race instrumentation slows the
// stream past the outbound attempt timeout at the full size.
const grabStreamTestSize = 200 << 20
