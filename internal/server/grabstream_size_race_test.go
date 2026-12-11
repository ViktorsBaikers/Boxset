//go:build race

package server

// grabStreamTestSize is the streamed NZB size for TestGrabStreamComposition
// under -race. Race instrumentation cuts stream throughput to roughly
// 6.5 MiB/s, so 200 MiB exceeds the outbound attempt timeout (15s). 32 MiB
// streams in about 5s under race, leaving comfortable margin, while the
// heap sampler, manifest, and upload assertions stay unchanged.
const grabStreamTestSize = 32 << 20
