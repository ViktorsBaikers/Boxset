//go:build !race

package ingest

import (
	"bytes"
	"compress/flate"
	"encoding/binary"
	"encoding/json"
	"io"
	"runtime"
	"testing"
)

// TestInputLimitsLarge holds every cap body that generates or decompresses a
// whole limit: the 16 MiB bodies, a 1,000,000-record generation, the 256 MiB
// decoded and 64 MiB compressed caps, a 10 MiB image and a 16,000,000-pixel one.
// The build tag excludes them from race runs, where the instrumentation makes
// them slow without adding a distinct assertion; the small hostile-input and
// cheap cap cases stay in TestInputLimits in ingest_test.go. Each case is the
// one moved from there, so nothing is waived in an ordinary run.
func TestInputLimitsLarge(t *testing.T) {
	t.Run("body accepts its byte cap", func(t *testing.T) {
		plain := identical(int(maxBodyBytes))
		data, err := Body(bytes.NewReader(plain), "", maxBodyBytes, nil)
		if err != nil || !bytes.Equal(data, plain) {
			t.Fatalf("identity body at the cap: %d bytes, %v", len(data), err)
		}
	})
	t.Run("body refuses one byte over its byte cap", func(t *testing.T) {
		_, err := Body(bytes.NewReader(identical(int(maxBodyBytes)+1)), "", maxBodyBytes, nil)
		rejected := wantReason(t, err, reasonBodyTooLarge)
		if rejected["limit_bytes"] != "16777216" || rejected["observed_bytes"] != "16777217" {
			t.Fatalf("params = %v, want limit_bytes=16777216 observed_bytes=16777217", rejected)
		}
	})
	t.Run("body accepts gzip at its byte cap", func(t *testing.T) {
		plain := identical(int(maxBodyBytes))
		data, err := Body(bytes.NewReader(gzipBytes(t, plain, flate.BestSpeed)), "gzip", maxBodyBytes, nil)
		if err != nil || !bytes.Equal(data, plain) {
			t.Fatalf("gzip body at the cap: %d bytes, %v", len(data), err)
		}
	})
	t.Run("body refuses gzip one byte over its byte cap", func(t *testing.T) {
		compressed := gzipBytes(t, identical(int(maxBodyBytes)+1), flate.BestSpeed)
		_, err := Body(bytes.NewReader(compressed), "gzip", maxBodyBytes, nil)
		wantReason(t, err, reasonBodyTooLarge)
	})
	t.Run("body accepts deflate at its byte cap", func(t *testing.T) {
		plain := identical(int(maxBodyBytes))
		data, err := Body(bytes.NewReader(zlibBytes(t, plain)), "deflate", maxBodyBytes, nil)
		if err != nil || !bytes.Equal(data, plain) {
			t.Fatalf("deflate body at the cap: %d bytes, %v", len(data), err)
		}
	})
	t.Run("body refuses deflate one byte over its byte cap", func(t *testing.T) {
		compressed := zlibBytes(t, identical(int(maxBodyBytes)+1))
		_, err := Body(bytes.NewReader(compressed), "deflate", maxBodyBytes, nil)
		wantReason(t, err, reasonBodyTooLarge)
	})
	t.Run("body clamps a caller cap above the class cap", func(t *testing.T) {
		// A caller passing 1 GiB must still be bounded by the body class cap.
		_, err := Body(bytes.NewReader(identical(int(maxBodyBytes)+1)), "", 1<<30, nil)
		rejected := wantReason(t, err, reasonBodyTooLarge)
		if rejected["limit_bytes"] != "16777216" {
			t.Fatalf("params = %v, want limit_bytes=16777216", rejected)
		}
	})

	t.Run("dataset accepts the record cap", func(t *testing.T) {
		compressed, records := datasetGZIP(t, int64(maxDatasetRecords)*16, 16, flate.BestSpeed)
		count, err := Dataset(bytes.NewReader(compressed), func(json.RawMessage) error { return nil })
		if err != nil || count != maxDatasetRecords || records != maxDatasetRecords {
			t.Fatalf("generation at the record cap: %d records of %d, %v", count, records, err)
		}
	})
	t.Run("dataset refuses one record over the record cap", func(t *testing.T) {
		compressed, _ := datasetGZIP(t, int64(maxDatasetRecords+1)*16, 16, flate.BestSpeed)
		_, err := Dataset(bytes.NewReader(compressed), func(json.RawMessage) error { return nil })
		rejected := wantReason(t, err, reasonDatasetRecordsExceeded)
		if rejected["limit_records"] != "1000000" || rejected["observed_records"] != "1000001" {
			t.Fatalf("params = %v, want limit_records=1000000 observed_records=1000001", rejected)
		}
	})
	t.Run("dataset accepts the decoded byte cap", func(t *testing.T) {
		compressed, records := datasetGZIP(t, maxDatasetDecodedBytes, 4<<10, flate.BestSpeed)
		count, err := Dataset(bytes.NewReader(compressed), func(json.RawMessage) error { return nil })
		if err != nil || count != records || count != int(maxDatasetDecodedBytes)/(4<<10) {
			t.Fatalf("generation at the decoded cap: %d records of %d, %v", count, records, err)
		}
	})
	t.Run("dataset refuses one decoded byte over the decoded cap", func(t *testing.T) {
		compressed, _ := datasetGZIP(t, maxDatasetDecodedBytes+1, 4<<10, flate.BestSpeed)
		_, err := Dataset(bytes.NewReader(compressed), func(json.RawMessage) error { return nil })
		rejected := wantReason(t, err, reasonDatasetDecodedTooLarge)
		if rejected["limit_bytes"] != "268435456" {
			t.Fatalf("params = %v, want limit_bytes=268435456", rejected)
		}
	})
	t.Run("dataset accepts the compressed byte cap", func(t *testing.T) {
		compressed, records := storedGZIP(t, maxDatasetCompressedBytes)
		count, err := Dataset(bytes.NewReader(compressed), func(json.RawMessage) error { return nil })
		if err != nil || count != records || count == 0 {
			t.Fatalf("generation at the compressed cap: %d records of %d, %v", count, records, err)
		}
	})
	t.Run("dataset refuses one compressed byte over the compressed cap", func(t *testing.T) {
		compressed, _ := storedGZIP(t, maxDatasetCompressedBytes+1)
		_, err := Dataset(bytes.NewReader(compressed), func(json.RawMessage) error { return nil })
		rejected := wantReason(t, err, reasonDatasetCompressedTooLarge)
		if rejected["limit_bytes"] != "67108864" {
			t.Fatalf("params = %v, want limit_bytes=67108864", rejected)
		}
	})

	t.Run("image accepts its encoded byte cap", func(t *testing.T) {
		img, format, err := Image(bytes.NewReader(pngPadded(t, 1, 1, int(MaxImageBytes))))
		if err != nil || format != "png" || img.Bounds().Dx() != 1 || img.Bounds().Dy() != 1 {
			t.Fatalf("png at the encoded cap: %v %q %v", img, format, err)
		}
	})
	t.Run("image refuses one byte over its encoded cap", func(t *testing.T) {
		_, _, err := Image(bytes.NewReader(pngPadded(t, 1, 1, int(MaxImageBytes)+1)))
		rejected := wantReason(t, err, reasonImageTooLarge)
		if rejected["limit_bytes"] != "10485760" || rejected["observed_bytes"] != "10485761" {
			t.Fatalf("params = %v, want limit_bytes=10485760 observed_bytes=10485761", rejected)
		}
	})
	t.Run("image accepts the pixel cap", func(t *testing.T) {
		img, _, err := Image(bytes.NewReader(pngImage(t, 4000, 4000)))
		if err != nil || img.Bounds().Dx()*img.Bounds().Dy() != MaxImagePixels {
			t.Fatalf("image at the pixel cap: %v %v", img.Bounds(), err)
		}
	})
}

// TestBodyGzipBomb requires a decompression bomb to be refused at the decoded
// cap: a small gzip member expanding past 16 MiB and the same member with a
// forged ISIZE trailer claiming 1,024 bytes. Neither may be decoded whole,
// truncated or accepted, and the member at the cap still decodes completely.
func TestBodyGzipBomb(t *testing.T) {
	plain := identical(int(maxBodyBytes) + 1)
	bomb := gzipBytes(t, plain, flate.BestSpeed)
	if len(bomb) > int(maxBodyBytes)/64 {
		t.Fatalf("the member is %d compressed bytes with no bomb shape", len(bomb))
	}

	_, err := Body(bytes.NewReader(bomb), "gzip", maxBodyBytes, nil)
	wantReason(t, err, reasonBodyTooLarge)

	forged := bytes.Clone(bomb)
	binary.LittleEndian.PutUint32(forged[len(forged)-4:], 1024)
	_, err = Body(bytes.NewReader(forged), "gzip", maxBodyBytes, nil)
	wantReason(t, err, reasonBodyTooLarge)

	// The same member at the cap still decodes completely, so the refusal above
	// is the cap and not a broken member.
	data, err := Body(bytes.NewReader(gzipBytes(t, identical(int(maxBodyBytes)), flate.BestSpeed)), "gzip", maxBodyBytes, nil)
	if err != nil || len(data) != int(maxBodyBytes) {
		t.Fatalf("the member at the cap: %d bytes, %v", len(data), err)
	}
}

// TestRejectHeapBounded requires a refusal to peak inside one cap of heap instead
// of buffering the input. The body case feeds 64 MiB (4x the cap) and allows
// cap+1 MiB; the dataset case feeds a generation decoding to 512 MiB (2x the
// decoded cap), so a read-everything-then-refuse path peaks far past the
// allowance while an incremental refusal does not. Peak samples are taken inside
// the read and inside the record callback, so the check does not depend on when a
// collection happens to run, and the retained heap is compared after a collection.
func TestRejectHeapBounded(t *testing.T) {
	t.Run("body", func(t *testing.T) {
		before := settledHeap(t)
		sampler := &peakHeap{every: 1, peak: before}
		_, err := Body(samplingReader{r: &repeatReader{b: 'x', n: 4 * maxBodyBytes}, sampler: sampler}, "", maxBodyBytes, nil)
		wantReason(t, err, reasonBodyTooLarge)
		assertHeapGrowth(t, before, sampler.peak, maxBodyBytes+mib)
	})
	t.Run("dataset", func(t *testing.T) {
		compressed, _ := datasetGZIP(t, 2*maxDatasetDecodedBytes, 4<<10, flate.BestSpeed)
		before := settledHeap(t)
		sampler := &peakHeap{every: 1024, peak: before}
		_, err := Dataset(bytes.NewReader(compressed), func(json.RawMessage) error {
			sampler.sample()
			return nil
		})
		wantReason(t, err, reasonDatasetDecodedTooLarge)
		assertHeapGrowth(t, before, sampler.peak, maxDatasetDecodedBytes+mib)
	})
}

// peakHeap tracks the highest live heap it samples.
type peakHeap struct {
	every int
	count int
	peak  uint64
}

// sample reads the live heap on every every-th call and keeps the highest reading.
func (p *peakHeap) sample() {
	p.count++
	if p.every > 1 && p.count%p.every != 0 {
		return
	}
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	if stats.HeapAlloc > p.peak {
		p.peak = stats.HeapAlloc
	}
}

// samplingReader reports every read to a peak sampler, so the peak of a bounded
// read is observable before the refusal returns.
type samplingReader struct {
	r       io.Reader
	sampler *peakHeap
}

func (s samplingReader) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	s.sampler.sample()
	return n, err
}

// settledHeap returns the live heap after a collection, so a growth check starts
// from a settled baseline.
func settledHeap(t *testing.T) uint64 {
	t.Helper()
	runtime.GC()
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	return stats.HeapAlloc
}

// assertHeapGrowth requires the sampled peak and the retained heap after a
// collection to both stay inside allowance.
func assertHeapGrowth(t *testing.T, before, peak uint64, allowance int64) {
	t.Helper()
	retained := settledHeap(t)
	if grew := int64(peak) - int64(before); grew >= allowance {
		t.Fatalf("the refusal peaked %d bytes above the baseline, allowance %d", grew, allowance)
	}
	if grew := int64(retained) - int64(before); grew >= allowance {
		t.Fatalf("the refusal retained %d bytes above the baseline, allowance %d", grew, allowance)
	}
}

// repeatReader yields n copies of one byte without holding them.
type repeatReader struct {
	b byte
	n int64
}

func (r *repeatReader) Read(p []byte) (int, error) {
	if r.n == 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > r.n {
		p = p[:r.n]
	}
	for i := range p {
		p[i] = r.b
	}
	r.n -= int64(len(p))
	return len(p), nil
}

// storedGZIP returns a gzip NDJSON generation of exactly size compressed bytes,
// written with stored deflate blocks so the compressed size follows the decoded
// content, and its record count.
func storedGZIP(t *testing.T, size int64) ([]byte, int) {
	t.Helper()
	decoded := size - 18 // gzip header and trailer
	for range 8 {
		compressed, records := datasetGZIP(t, decoded, 32<<10, flate.NoCompression)
		if int64(len(compressed)) == size {
			return compressed, records
		}
		decoded += size - int64(len(compressed))
	}
	t.Fatalf("no %d-byte generation converged", size)
	return nil, 0
}
