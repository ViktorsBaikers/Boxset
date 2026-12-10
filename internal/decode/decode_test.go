package decode

import (
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/ingest"
)

func reason(t *testing.T, err error) string {
	t.Helper()
	var refused *ingest.Error
	if !errors.As(err, &refused) {
		t.Fatalf("error %v is not an artifact refusal", err)
	}
	return refused.Reason
}

const testTorrent = "d4:infod4:name4:test6:pieces0:ee"

func TestDecoder(t *testing.T) {
	t.Run("valid torrent names its info hash", func(t *testing.T) {
		manifest, err := Torrent(strings.NewReader(testTorrent), MaxTorrentBytes)
		if err != nil {
			t.Fatal(err)
		}
		info := "d4:name4:test6:pieces0:e"
		sum := sha1.Sum([]byte(info))
		if manifest.InfoHashV1 != hex.EncodeToString(sum[:]) {
			t.Fatalf("infohash %q", manifest.InfoHashV1)
		}
		whole := sha256.Sum256([]byte(testTorrent))
		if manifest.SHA256 != hex.EncodeToString(whole[:]) {
			t.Fatalf("digest %q", manifest.SHA256)
		}
		if manifest.Name != "test" || manifest.SizeBytes != int64(len(testTorrent)) {
			t.Fatalf("manifest %+v", manifest)
		}
	})
	t.Run("a skipped url-list value validates", func(t *testing.T) {
		doc := "d4:infod4:name4:test6:pieces0:e8:url-listl3:foo3:baree"
		manifest, err := Torrent(strings.NewReader(doc), MaxTorrentBytes)
		if err != nil {
			t.Fatal(err)
		}
		if manifest.Name != "test" {
			t.Fatalf("manifest %+v", manifest)
		}
	})
	t.Run("a skipped nested dictionary in info validates", func(t *testing.T) {
		doc := "d4:infod4:name4:test6:pieces0:1:xd1:ai1eeee"
		if _, err := Torrent(strings.NewReader(doc), MaxTorrentBytes); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("a truncated url-list still refuses", func(t *testing.T) {
		doc := "d4:infod4:name4:test6:pieces0:e8:url-listl3:fo"
		if _, err := Torrent(strings.NewReader(doc), MaxTorrentBytes); reason(t, err) != ReasonInvalid {
			t.Fatalf("truncated url-list: %v", err)
		}
	})
	t.Run("nested value past the depth bound refuses", func(t *testing.T) {
		bomb := "d1:a" + strings.Repeat("l", 100) + strings.Repeat("e", 100) + "e"
		if _, err := Torrent(strings.NewReader(bomb), MaxTorrentBytes); reason(t, err) != ReasonTooLarge {
			t.Fatalf("depth bomb: %v", err)
		}
	})
	t.Run("declared length past the input bound refuses before reading", func(t *testing.T) {
		overflow := "d1:x2000:" + strings.Repeat("a", 10) + "e"
		if _, err := Torrent(strings.NewReader(overflow), 1024); reason(t, err) != ReasonTooLarge {
			t.Fatalf("declared length: %v", err)
		}
	})
	t.Run("trailing data refuses", func(t *testing.T) {
		if _, err := Torrent(strings.NewReader(testTorrent+"x"), MaxTorrentBytes); reason(t, err) != ReasonInvalid {
			t.Fatalf("trailing: %v", err)
		}
	})
	t.Run("missing info refuses", func(t *testing.T) {
		if _, err := Torrent(strings.NewReader("d1:ai1ee"), MaxTorrentBytes); reason(t, err) != ReasonInvalid {
			t.Fatalf("missing info: %v", err)
		}
	})
	t.Run("duplicate info refuses", func(t *testing.T) {
		doc := "d4:infod4:name4:test6:pieces0:e4:infod4:name4:test6:pieces0:ee"
		if _, err := Torrent(strings.NewReader(doc), MaxTorrentBytes); reason(t, err) != ReasonInvalid {
			t.Fatalf("duplicate info: %v", err)
		}
	})
	t.Run("an info value that is not a dict refuses", func(t *testing.T) {
		if _, err := Torrent(strings.NewReader("d4:infoi1ee"), MaxTorrentBytes); reason(t, err) != ReasonInvalid {
			t.Fatalf("info not a dict: %v", err)
		}
	})
	t.Run("a v2 torrent names its sha256 infohash", func(t *testing.T) {
		info := "d4:name4:test12:meta versioni2e6:pieces0:e"
		manifest, err := Torrent(strings.NewReader("d4:info"+info+"e"), MaxTorrentBytes)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(info))
		if manifest.InfoHashV2 != hex.EncodeToString(sum[:]) {
			t.Fatalf("v2 infohash %q", manifest.InfoHashV2)
		}
		v1 := sha1.Sum([]byte(info))
		if manifest.InfoHashV1 != hex.EncodeToString(v1[:]) {
			t.Fatalf("v1 infohash %q", manifest.InfoHashV1)
		}
	})
	t.Run("a declared length near the integer bound reports a positive observation", func(t *testing.T) {
		if _, err := Torrent(strings.NewReader("d1:x9223372036854775807:"), MaxTorrentBytes); reason(t, err) != ReasonTooLarge {
			t.Fatalf("integer-bound length: %v", err)
		} else {
			var refused *ingest.Error
			if !errors.As(err, &refused) {
				t.Fatal(err)
			}
			observed, parse := strconv.ParseInt(refused.Params["observed_bytes"], 10, 64)
			if parse != nil || observed < 1 {
				t.Fatalf("observed_bytes = %q", refused.Params["observed_bytes"])
			}
		}
	})
	t.Run("many empty keys do not allocate a copy buffer each", func(t *testing.T) {
		var doc strings.Builder
		doc.WriteString("d")
		for range 20000 {
			doc.WriteString("0:i0e")
		}
		doc.WriteString("4:infod4:name4:test6:pieces0:ee")
		if _, err := Torrent(strings.NewReader(doc.String()), MaxTorrentBytes); err != nil {
			t.Fatal(err)
		}
		allocs := testing.AllocsPerRun(5, func() {
			_, _ = Torrent(strings.NewReader(doc.String()), MaxTorrentBytes)
		})
		if allocs > 500 {
			t.Fatalf("an empty-key document allocated %.0f times, want a reused buffer", allocs)
		}
	})
	t.Run("a document at its bound with one more byte refuses as too large", func(t *testing.T) {
		if _, err := Torrent(strings.NewReader(testTorrent), int64(len(testTorrent)-1)); reason(t, err) != ReasonTooLarge {
			t.Fatalf("at-bound torrent: %v", err)
		}
	})

	validNZB := `<?xml version="1.0" encoding="UTF-8"?>
<nzb xmlns="http://www.newzbin.com/DTD/2003/nzb">
 <file subject="x" poster="y" date="1">
  <groups><group>a.b</group></groups>
  <segments><segment bytes="123" number="1">abc@host</segment></segments>
 </file>
</nzb>`
	t.Run("valid nzb", func(t *testing.T) {
		manifest, err := NZB(strings.NewReader(validNZB), MaxNZBBytes)
		if err != nil {
			t.Fatal(err)
		}
		if manifest.Kind != "nzb" || manifest.SizeBytes != int64(len(validNZB)) {
			t.Fatalf("manifest %+v", manifest)
		}
	})
	t.Run("dtd refuses", func(t *testing.T) {
		doc := `<!DOCTYPE nzb><nzb><file><segments><segment bytes="1">x</segment></segments></file></nzb>`
		if _, err := NZB(strings.NewReader(doc), MaxNZBBytes); reason(t, err) != ReasonInvalid {
			t.Fatalf("dtd: %v", err)
		}
	})
	t.Run("one huge token refuses", func(t *testing.T) {
		doc := `<nzb><file><segments><segment bytes="1">` + strings.Repeat("a", maxNZBToken+1) + `</segment></segments></file></nzb>`
		if _, err := NZB(strings.NewReader(doc), MaxNZBBytes); reason(t, err) != ReasonInvalid {
			t.Fatalf("huge token: %v", err)
		}
	})
	t.Run("file without segments refuses", func(t *testing.T) {
		doc := `<nzb><file><segments></segments></file></nzb>`
		if _, err := NZB(strings.NewReader(doc), MaxNZBBytes); reason(t, err) != ReasonInvalid {
			t.Fatalf("empty file: %v", err)
		}
	})
	t.Run("oversize document refuses", func(t *testing.T) {
		doc := `<nzb><file><segments><segment bytes="1">x</segment></segments></file></nzb>`
		if _, err := NZB(strings.NewReader(doc), 8); reason(t, err) != ReasonTooLarge {
			t.Fatalf("oversize: %v", err)
		}
	})
	t.Run("a document at its bound with one more byte refuses as too large", func(t *testing.T) {
		doc := `<nzb><file><segments><segment bytes="1">x</segment></segments></file></nzb>`
		if _, err := NZB(strings.NewReader(doc+"x"), int64(len(doc))); reason(t, err) != ReasonTooLarge {
			t.Fatalf("at-bound nzb: %v", err)
		}
	})
}

// repeatReader emits a fixed prefix, count repetitions of unit and a suffix
// without retaining the document, so a large NZB costs the test one buffer.
type repeatReader struct {
	prefix, unit, suffix []byte
	repeat               int64
	stage                int
	offset               int
}

func (r *repeatReader) Read(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		var source []byte
		switch r.stage {
		case 0:
			source = r.prefix
		case 1:
			source = r.unit
		case 2:
			source = r.suffix
		default:
			if written > 0 {
				return written, nil
			}
			return 0, io.EOF
		}
		if r.offset >= len(source) {
			if r.stage == 1 {
				r.repeat--
				if r.repeat > 0 {
					r.offset = 0
					continue
				}
			}
			r.stage++
			r.offset = 0
			continue
		}
		n := copy(p, source[r.offset:])
		p = p[n:]
		r.offset += n
		written += n
	}
	return written, nil
}

// peakHeap tracks the highest live heap it samples while a document is decoded.
// It is sampled inside the read path, so a whole-document copy shows up as a peak
// before the decoder returns.
type peakHeap struct {
	every int
	count int
	peak  uint64
}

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

// samplingSource reports every read of a generated document to a peak sampler.
type samplingSource struct {
	r       io.Reader
	sampler *peakHeap
}

func (s samplingSource) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	s.sampler.sample()
	return n, err
}

// streamHeapAllowance is fixed before any measurement: a streamed document may not
// add more than this to the live heap, whatever its total size.
const streamHeapAllowance = 8 << 20

// settledHeap returns the live heap after a collection, so a growth check starts
// from a settled baseline.
func settledHeap(t *testing.T) uint64 {
	t.Helper()
	runtime.GC()
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	return stats.HeapAlloc
}

// assertStreamHeap requires the sampler to have fired at least once and the
// sampled peak and the retained heap after a collection to stay inside the fixed
// allowance above the baseline. A sampler that never fired proves nothing, so it
// fails rather than reporting zero growth.
func assertStreamHeap(t *testing.T, before uint64, sampler *peakHeap, what string) {
	t.Helper()
	if sampler.count == 0 {
		t.Fatalf("the %s oracle sampled no reads", what)
	}
	if grew := int64(sampler.peak) - int64(before); grew >= streamHeapAllowance {
		t.Fatalf("the %s peaked %d bytes above the baseline", what, grew)
	}
	if grew := int64(settledHeap(t)) - int64(before); grew >= streamHeapAllowance {
		t.Fatalf("the %s retained %d bytes above the baseline", what, grew)
	}
}

// refusalParams requires err to be an artifact refusal with want and returns its
// parameters, so the cap case can check the limit and observation it recorded.
func refusalParams(t *testing.T, err error, want string) map[string]string {
	t.Helper()
	var refused *ingest.Error
	if !errors.As(err, &refused) {
		t.Fatalf("error %v is not an artifact refusal", err)
	}
	if refused.Reason != want {
		t.Fatalf("reason = %s, want %s (%v)", refused.Reason, want, err)
	}
	return refused.Params
}

// nzbStream generates exactly size bytes of NZB, closing it with tail. Padding
// spaces keep the total exact without changing the admitted document shape.
func nzbStream(t *testing.T, size int64, tail string) *repeatReader {
	t.Helper()
	const prefix = `<?xml version="1.0" encoding="UTF-8"?><nzb><file subject="x" poster="y" date="1"><segments>`
	unit := []byte("<segment bytes=\"1\" number=\"1\">" + strings.Repeat("a", 60<<10) + "</segment>")
	if base := int64(len(prefix)) + int64(len(tail)); size <= base {
		t.Fatalf("a %d-byte NZB is too small to generate", size)
	}
	repeats := (size - int64(len(prefix)) - int64(len(tail))) / int64(len(unit))
	if repeats <= 0 {
		t.Fatalf("the %d-byte document is too small to stream", size)
	}
	pad := size - int64(len(prefix)) - int64(len(tail)) - repeats*int64(len(unit))
	if pad < 0 || pad >= int64(len(unit)) {
		t.Fatalf("the %d-byte document pads %d bytes", size, pad)
	}
	suffix := strings.Repeat(" ", int(pad)) + tail
	return &repeatReader{prefix: []byte(prefix), unit: unit, suffix: []byte(suffix), repeat: repeats}
}

// torrentStream generates exactly size bytes of a torrent whose info dictionary
// streams one long pieces string, with the independent v1 infohash and whole
// digest. It returns a fresh reader so a measurement can replay the document.
func torrentStream(t *testing.T, size int64) (func() *repeatReader, string, string) {
	t.Helper()
	const head = "d4:infod4:name4:test6:pieces"
	const base = int64(len(head)) + 1 + 2 // the length's colon and the two closing 'e's
	pieces := size - base - 1
	for {
		want := size - base - int64(len(strconv.FormatInt(pieces, 10)))
		if want == pieces {
			break
		}
		pieces = want
	}
	if pieces < 0 {
		t.Fatalf("a %d-byte torrent is too small to generate", size)
	}
	length := strconv.FormatInt(pieces, 10)
	prefix := head + length + ":"
	infoPrefix := "d4:name4:test6:pieces" + length + ":"
	filler := func() *repeatReader {
		return &repeatReader{unit: []byte("a"), repeat: pieces}
	}
	info := sha1.New()
	_, _ = info.Write([]byte(infoPrefix))
	if _, err := io.Copy(info, filler()); err != nil {
		t.Fatal(err)
	}
	_, _ = info.Write([]byte("e"))
	whole := sha256.New()
	_, _ = whole.Write([]byte(prefix))
	if _, err := io.Copy(whole, filler()); err != nil {
		t.Fatal(err)
	}
	_, _ = whole.Write([]byte("ee"))
	reader := func() *repeatReader {
		return &repeatReader{prefix: []byte(prefix), unit: []byte("a"), suffix: []byte("ee"), repeat: pieces}
	}
	return reader, hex.EncodeToString(info.Sum(nil)), hex.EncodeToString(whole.Sum(nil))
}

// measureNZBPeak decodes one generated NZB at size under the fixed peak-heap
// oracle and returns the growth it sampled.
func measureNZBPeak(t *testing.T, size int64) uint64 {
	t.Helper()
	const tail = `</segments></file></nzb>`
	before := settledHeap(t)
	sampler := &peakHeap{every: 1, peak: before}
	if _, err := NZB(samplingSource{r: nzbStream(t, size, tail), sampler: sampler}, MaxNZBBytes); err != nil {
		t.Fatalf("a %d-byte NZB: %v", size, err)
	}
	assertStreamHeap(t, before, sampler, "NZB")
	return sampler.peak - before
}

// TestGrabStreamDecoder proves the bounded decoders against the artifact caps:
// a valid 200 MiB NZB and a 64 MiB torrent stream under a fixed input-independent
// peak heap, the inclusive caps accept their maximum and refuse one byte past, and
// a malformed or extra element after a valid large prefix refuses instead of
// returning a short success.
func TestGrabStreamDecoder(t *testing.T) {
	t.Run("a 200 MiB NZB streams under a fixed peak heap", func(t *testing.T) {
		const large = 200 << 20
		const tail = `</segments></file></nzb>`
		smallGrowth := measureNZBPeak(t, 1<<20)
		whole := sha256.New()
		if _, err := io.Copy(whole, nzbStream(t, large, tail)); err != nil {
			t.Fatal(err)
		}
		before := settledHeap(t)
		sampler := &peakHeap{every: 1, peak: before}
		manifest, err := NZB(samplingSource{r: nzbStream(t, large, tail), sampler: sampler}, MaxNZBBytes)
		if err != nil {
			t.Fatal(err)
		}
		if manifest.Kind != "nzb" || manifest.SizeBytes != large {
			t.Fatalf("manifest %+v, want a %d-byte nzb", manifest, large)
		}
		if manifest.SHA256 != hex.EncodeToString(whole.Sum(nil)) {
			t.Fatalf("digest mismatch over the streamed document")
		}
		assertStreamHeap(t, before, sampler, "200 MiB NZB")
		t.Logf("peak heap growth: 1 MiB NZB=%d bytes, 200 MiB NZB=%d bytes", smallGrowth, sampler.peak-before)
	})
	t.Run("a 64 MiB torrent streams under a fixed peak heap", func(t *testing.T) {
		const target = 64 << 20
		reader, wantInfo, wantWhole := torrentStream(t, target)
		smallReader, _, _ := torrentStream(t, 1<<20)
		smallBefore := settledHeap(t)
		smallSampler := &peakHeap{every: 1, peak: smallBefore}
		if _, err := Torrent(samplingSource{r: smallReader(), sampler: smallSampler}, MaxTorrentBytes); err != nil {
			t.Fatalf("a 1 MiB torrent: %v", err)
		}
		assertStreamHeap(t, smallBefore, smallSampler, "1 MiB torrent")
		before := settledHeap(t)
		sampler := &peakHeap{every: 1, peak: before}
		manifest, err := Torrent(samplingSource{r: reader(), sampler: sampler}, MaxTorrentBytes)
		if err != nil {
			t.Fatal(err)
		}
		if manifest.Kind != "torrent" || manifest.Name != "test" || manifest.SizeBytes != target {
			t.Fatalf("manifest %+v, want a %d-byte torrent", manifest, target)
		}
		if manifest.InfoHashV1 != wantInfo || manifest.SHA256 != wantWhole {
			t.Fatalf("hashes = %q/%q, want %q/%q", manifest.InfoHashV1, manifest.SHA256, wantInfo, wantWhole)
		}
		assertStreamHeap(t, before, sampler, "64 MiB torrent")
		t.Logf("peak heap growth: 1 MiB torrent=%d bytes, 64 MiB torrent=%d bytes", smallSampler.peak-smallBefore, sampler.peak-before)
	})
	t.Run("the inclusive caps accept their maximum and refuse one byte past", func(t *testing.T) {
		const tail = `</segments></file></nzb>`
		if _, err := NZB(nzbStream(t, MaxNZBBytes, tail), MaxNZBBytes); err != nil {
			t.Fatalf("an NZB at its cap: %v", err)
		}
		params := refusalParams(t, func() error {
			_, err := NZB(nzbStream(t, MaxNZBBytes+1, tail), MaxNZBBytes)
			return err
		}(), ReasonTooLarge)
		if params["limit_bytes"] != "268435456" || params["observed_bytes"] != "268435457" {
			t.Fatalf("NZB params = %v, want limit 268435456 observed 268435457", params)
		}
		reader, _, _ := torrentStream(t, MaxTorrentBytes)
		if _, err := Torrent(reader(), MaxTorrentBytes); err != nil {
			t.Fatalf("a torrent at its cap: %v", err)
		}
		reader, _, _ = torrentStream(t, MaxTorrentBytes+1)
		params = refusalParams(t, func() error {
			_, err := Torrent(reader(), MaxTorrentBytes)
			return err
		}(), ReasonTooLarge)
		if params["limit_bytes"] != "67108864" || params["observed_bytes"] != "67108865" {
			t.Fatalf("torrent params = %v, want limit 67108864 observed 67108865", params)
		}
	})
	t.Run("a late malformed or extra tail refuses after a valid large prefix", func(t *testing.T) {
		const large = 200 << 20
		if _, err := NZB(nzbStream(t, large, `</segments></file></nzb><file/>`), MaxNZBBytes); reason(t, err) != ReasonInvalid {
			t.Fatalf("extra element after 200 MiB: %v", err)
		}
		if _, err := NZB(nzbStream(t, 1<<20, `</segments></file>`), MaxNZBBytes); reason(t, err) != ReasonInvalid {
			t.Fatalf("unterminated document: %v", err)
		}
		if _, err := NZB(nzbStream(t, 1<<20, `</segments></file></nzb><segment bytes="1">`), MaxNZBBytes); reason(t, err) != ReasonInvalid {
			t.Fatalf("malformed tail: %v", err)
		}
	})
}
