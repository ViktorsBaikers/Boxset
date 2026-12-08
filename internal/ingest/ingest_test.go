package ingest

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"image"
	"image/png"
	"io"
	"strings"
	"testing"
)

// Body takes no declared length: its parameters are the reader, the encoding and
// the cap, so no transport metadata can widen the read. This fails to build if
// that changes.
var _ func(io.Reader, string, int64, *BodyDiagnosticContext) ([]byte, error) = Body

// TestInputLimits requires every ADR 0004 §6 class to refuse a hostile shape with
// that class's structured reason: nesting, invalid UTF-8, trailing data, CRLF and
// LF record terminators, a truncated body and a hostile image header. Each
// refusal is an *Error with the documented reason and parameters, never a
// shortened value presented as success; a body with no declared length is
// bounded at the HTTP boundary in cmd/boxset/ingest_integration_test.go. Image
// bounds are decided from the header; Image's post-decode re-check is not
// exercised here because the three registered decoders cannot reach it: PNG and
// JPEG report the header's dimensions, and the standard library gif decoder
// rejects a frame larger than the logical screen. The whole-limit cap bodies
// live in large_test.go (TestInputLimitsLarge, TestBodyGzipBomb,
// TestRejectHeapBounded), which race builds exclude; the cheap cap cases below
// stay here so race runs still check them.
func TestInputLimits(t *testing.T) {
	t.Run("json accepts its byte cap", func(t *testing.T) {
		var value struct{ Pad string }
		document := jsonOfSize(int(MaxJSONBytes))
		if err := JSON(document, &value); err != nil {
			t.Fatalf("JSON at the byte cap: %v", err)
		}
		// The whole document decoded: the pad fills every byte between the two
		// literals, so a short or truncated read shows up here.
		const literals = len(`{"pad":""}`)
		if len(value.Pad) != len(document)-literals {
			t.Fatalf("decoded pad = %d bytes, want %d", len(value.Pad), len(document)-literals)
		}
	})
	t.Run("json refuses one byte over its byte cap", func(t *testing.T) {
		var value struct{ Pad string }
		rejected := wantReason(t, JSON(jsonOfSize(int(MaxJSONBytes)+1), &value), reasonJSONTooLarge)
		if rejected["limit_bytes"] != "1048576" || rejected["observed_bytes"] != "1048577" {
			t.Fatalf("params = %v, want limit_bytes=1048576 observed_bytes=1048577", rejected)
		}
	})
	t.Run("json accepts the depth cap", func(t *testing.T) {
		var value any
		if err := JSON(nestedJSON(maxJSONDepth), &value); err != nil {
			t.Fatalf("JSON at the depth cap: %v", err)
		}
	})
	t.Run("json refuses one level over the depth cap", func(t *testing.T) {
		var value any
		rejected := wantReason(t, JSON(nestedJSON(maxJSONDepth+1), &value), reasonJSONDepthExceeded)
		if rejected["limit_depth"] != "64" || rejected["observed_depth"] != "65" {
			t.Fatalf("params = %v, want limit_depth=64 observed_depth=65", rejected)
		}
	})
	t.Run("json counts nesting outside strings only", func(t *testing.T) {
		brackets := strings.Repeat("[", 4*maxJSONDepth) + strings.Repeat("]", 4*maxJSONDepth)
		var value struct{ Pad string }
		if err := JSON([]byte(`{"pad":"`+brackets+`"}`), &value); err != nil || value.Pad != brackets {
			t.Fatalf("a string of %d brackets: err=%v", len(brackets), err)
		}
		// An escaped quote does not close the string, so the brackets behind it are
		// still text and still do not nest.
		var escaped struct{ Pad string }
		if err := JSON([]byte(`{"pad":"quote \" then `+brackets+`"}`), &escaped); err != nil || !strings.HasSuffix(escaped.Pad, brackets) {
			t.Fatalf("an escaped quote before %d brackets: err=%v", len(brackets), err)
		}
	})
	t.Run("json refuses invalid utf8", func(t *testing.T) {
		var value struct{ Pad string }
		rejected := wantReason(t, JSON([]byte("{\"pad\":\"\xff\"}"), &value), reasonUTF8Invalid)
		if rejected["offset"] != "8" {
			t.Fatalf("offset = %q, want 8", rejected["offset"])
		}
	})
	t.Run("json refuses trailing data", func(t *testing.T) {
		var value any
		err := JSON([]byte(`{"pad":"x"}x`), &value)
		wantReason(t, err, reasonJSONMalformed)
	})
	t.Run("json refuses malformed documents", func(t *testing.T) {
		var value any
		err := JSON([]byte(`{"pad":`), &value)
		wantReason(t, err, reasonJSONMalformed)
	})
	t.Run("json refuses a value its own shape rejects", func(t *testing.T) {
		var value shapeValue
		err := JSON([]byte(`{"n":2}`), &value)
		wantReason(t, err, reasonJSONInvalidShape)
		if !errors.Is(err, errShapeIncomplete) {
			t.Fatalf("the validator error is not reachable through Unwrap: %v", err)
		}
	})

	t.Run("body refuses an unsupported encoding", func(t *testing.T) {
		_, err := Body(strings.NewReader(`{"pad":"x"}`), "br", maxBodyBytes, nil)
		rejected := wantReason(t, err, reasonBodyEncodingUnsupported)
		if rejected["encoding"] != "br" {
			t.Fatalf("encoding = %q, want br", rejected["encoding"])
		}
	})
	t.Run("body refuses a truncated compression stream", func(t *testing.T) {
		compressed := gzipBytes(t, identical(1<<20), flate.BestSpeed)
		_, err := Body(bytes.NewReader(compressed[:len(compressed)/2]), "gzip", maxBodyBytes, nil)
		rejected := wantReason(t, err, reasonBodyPartial)
		if rejected["encoding"] != "gzip" {
			t.Fatalf("encoding = %q, want gzip", rejected["encoding"])
		}
	})
	t.Run("body refuses a truncated identity body", func(t *testing.T) {
		_, err := Body(io.MultiReader(strings.NewReader("synthetic"), failingReader{}), "", maxBodyBytes, nil)
		wantReason(t, err, reasonBodyPartial)
	})
	t.Run("body honours a caller cap below the class cap", func(t *testing.T) {
		data, err := Body(bytes.NewReader(identical(1024)), "", 1024, nil)
		if err != nil || len(data) != 1024 {
			t.Fatalf("a body at a lower caller cap: %d bytes, %v", len(data), err)
		}
		_, err = Body(bytes.NewReader(identical(1025)), "", 1024, nil)
		rejected := wantReason(t, err, reasonBodyTooLarge)
		if rejected["limit_bytes"] != "1024" || rejected["observed_bytes"] != "1025" {
			t.Fatalf("params = %v, want limit_bytes=1024 observed_bytes=1025", rejected)
		}
	})
	t.Run("body refuses a non-positive caller cap", func(t *testing.T) {
		for _, bound := range []int64{0, -1} {
			_, err := Body(strings.NewReader("synthetic"), "", bound, nil)
			var rejected *Error
			if err == nil || errors.As(err, &rejected) {
				t.Fatalf("bound %d: error = %v, want a programmer error", bound, err)
			}
			if !strings.Contains(err.Error(), "not positive") {
				t.Fatalf("bound %d: error = %v, want a non-positive bound message", bound, err)
			}
		}
	})

	t.Run("feed accepts the entry cap", func(t *testing.T) {
		document := feedOf(maxFeedEntries)
		count, err := Feed(document)
		if err != nil || count != maxFeedEntries {
			t.Fatalf("feed at the entry cap: %d entries, %v", count, err)
		}
		// The closing bracket was reached, so the whole array was consumed: the
		// same document without its last byte is refused as malformed.
		_, err = Feed(document[:len(document)-1])
		wantReason(t, err, reasonFeedMalformed)
	})
	t.Run("feed refuses one entry over the entry cap", func(t *testing.T) {
		_, err := Feed(feedOf(maxFeedEntries + 1))
		rejected := wantReason(t, err, reasonFeedEntriesExceeded)
		if rejected["limit_entries"] != "10000" || rejected["observed_entries"] != "10001" {
			t.Fatalf("params = %v, want limit_entries=10000 observed_entries=10001", rejected)
		}
	})
	t.Run("feed refuses malformed documents", func(t *testing.T) {
		for _, document := range []string{`[`, `[{}`, `{}`, `[] x`, `[{}] [{}]`, ``} {
			if _, err := Feed([]byte(document)); err != nil {
				wantReason(t, err, reasonFeedMalformed)
				continue
			}
			t.Fatalf("feed accepted malformed document %q", document)
		}
	})
	t.Run("feed refuses invalid utf8", func(t *testing.T) {
		_, err := Feed([]byte("[{\"pad\":\"\xff\"}]"))
		wantReason(t, err, reasonUTF8Invalid)
	})

	t.Run("dataset accepts a record at its byte cap", func(t *testing.T) {
		// The generator counts the line including its newline, so a record of
		// exactly maxRecordBytes content is a line of maxRecordBytes+1 bytes.
		compressed, _ := datasetGZIP(t, 2*(maxRecordBytes+1), maxRecordBytes+1, flate.BestSpeed)
		count, err := Dataset(bytes.NewReader(compressed), func(json.RawMessage) error { return nil })
		if err != nil || count != 2 {
			t.Fatalf("records at the byte cap: %d records, %v", count, err)
		}
	})
	t.Run("dataset refuses a record one byte over its byte cap", func(t *testing.T) {
		compressed, _ := datasetGZIP(t, 2*(maxRecordBytes+2), maxRecordBytes+2, flate.BestSpeed)
		_, err := Dataset(bytes.NewReader(compressed), func(json.RawMessage) error { return nil })
		rejected := wantReason(t, err, reasonDatasetRecordTooLarge)
		if rejected["limit_bytes"] != "65536" {
			t.Fatalf("params = %v, want limit_bytes=65536", rejected)
		}
	})
	t.Run("dataset accepts a record at its byte cap ending in CRLF", func(t *testing.T) {
		// A CRLF terminator costs one buffer byte more than LF, so the scanner bound
		// must carry a full record plus its longest terminator.
		plain := strings.Repeat(string(ndjsonRecord(maxRecordBytes))+"\r\n", 2)
		count, err := Dataset(bytes.NewReader(gzipBytes(t, []byte(plain), flate.BestSpeed)), func(json.RawMessage) error { return nil })
		if err != nil || count != 2 {
			t.Fatalf("CRLF records at the byte cap: %d records, %v", count, err)
		}
	})
	t.Run("dataset refuses a CRLF record one byte over its byte cap", func(t *testing.T) {
		plain := strings.Repeat(string(ndjsonRecord(maxRecordBytes+1))+"\r\n", 2)
		_, err := Dataset(bytes.NewReader(gzipBytes(t, []byte(plain), flate.BestSpeed)), func(json.RawMessage) error { return nil })
		rejected := wantReason(t, err, reasonDatasetRecordTooLarge)
		if rejected["limit_bytes"] != "65536" {
			t.Fatalf("params = %v, want limit_bytes=65536", rejected)
		}
	})
	t.Run("dataset refuses malformed records", func(t *testing.T) {
		for _, plain := range []string{"{\"a\":1}\n{\"b\":\n", "{\"a\":1}\n\n{\"a\":2}\n", "{\"a\":1}x\n", "not json\n"} {
			_, err := Dataset(bytes.NewReader(gzipBytes(t, []byte(plain), flate.BestSpeed)), func(json.RawMessage) error { return nil })
			wantReason(t, err, reasonDatasetMalformed)
		}
	})
	t.Run("dataset refuses a truncated generation", func(t *testing.T) {
		compressed := gzipBytes(t, []byte("{\"a\":1}\n{\"a\":2}\n"), flate.BestSpeed)
		_, err := Dataset(bytes.NewReader(compressed[:len(compressed)-6]), func(json.RawMessage) error { return nil })
		wantReason(t, err, reasonDatasetMalformed)
	})
	t.Run("dataset refuses invalid utf8", func(t *testing.T) {
		_, err := Dataset(bytes.NewReader(gzipBytes(t, []byte("{\"a\":\"\xff\"}\n"), flate.BestSpeed)), func(json.RawMessage) error { return nil })
		wantReason(t, err, reasonUTF8Invalid)
	})
	t.Run("dataset refuses a callback error and reports no success", func(t *testing.T) {
		compressed := gzipBytes(t, []byte("{\"a\":1}\n{\"a\":2}\n{\"a\":3}\n"), flate.BestSpeed)
		calls := 0
		count, err := Dataset(bytes.NewReader(compressed), func(json.RawMessage) error {
			calls++
			if calls == 2 {
				return errCallback
			}
			return nil
		})
		if !errors.Is(err, errCallback) {
			t.Fatalf("error = %v, want the callback's own error", err)
		}
		if count != 0 {
			t.Fatalf("count = %d after a callback error, want 0", count)
		}
		if calls != 2 {
			t.Fatalf("the walk called the callback %d times, want 2", calls)
		}
	})

	t.Run("image refuses one pixel over the pixel cap", func(t *testing.T) {
		_, _, err := Image(bytes.NewReader(pngHeaderOnly(8192, 1954)))
		rejected := wantReason(t, err, reasonImagePixelsExceeded)
		if rejected["pixels"] != "16007168" || rejected["limit_pixels"] != "16000000" {
			t.Fatalf("params = %v, want pixels=16007168 limit_pixels=16000000", rejected)
		}
	})
	t.Run("image accepts a side at its cap", func(t *testing.T) {
		img, _, err := Image(bytes.NewReader(pngImage(t, MaxImageSide, 1)))
		if err != nil || img.Bounds().Dx() != MaxImageSide {
			t.Fatalf("image with an %d-pixel side: %v %v", MaxImageSide, img.Bounds(), err)
		}
	})
	t.Run("image refuses a side over its cap", func(t *testing.T) {
		_, _, err := Image(bytes.NewReader(pngHeaderOnly(MaxImageSide+1, 1)))
		rejected := wantReason(t, err, reasonImageDimensionsInvalid)
		if rejected["width"] != "8193" || rejected["limit_side"] != "8192" {
			t.Fatalf("params = %v, want width=8193 limit_side=8192", rejected)
		}
	})
	t.Run("image refuses data it cannot decode", func(t *testing.T) {
		_, _, err := Image(bytes.NewReader([]byte("not an image at all")))
		wantReason(t, err, reasonImageMalformed)
	})
}

// shapeValue is a decoded document that decides its own shape.
type shapeValue struct {
	N int `json:"n"`
}

var errShapeIncomplete = errors.New("synthetic incomplete value")

// Validate reports the value incomplete unless N is 1.
func (s *shapeValue) Validate() error {
	if s.N != 1 {
		return errShapeIncomplete
	}
	return nil
}

var errCallback = errors.New("synthetic callback refusal")

// failingReader ends a body with an error instead of EOF.
type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

// wantReason requires err to be an *Error whose reason is want and returns its
// parameters, so a caller can check the limit and the observation it recorded.
func wantReason(t *testing.T, err error, want string) map[string]string {
	t.Helper()
	var rejected *Error
	if !errors.As(err, &rejected) {
		t.Fatalf("error = %v, want *ingest.Error with reason %s", err, want)
	}
	if rejected.Reason != want {
		t.Fatalf("reason = %s, want %s (%v)", rejected.Reason, want, err)
	}
	return rejected.Params
}

// jsonOfSize returns a JSON document of exactly size bytes.
func jsonOfSize(size int) []byte {
	const head, tail = `{"pad":"`, `"}`
	shift := len(head) + len(tail)
	if size < shift {
		return nil
	}
	return []byte(head + strings.Repeat("x", size-shift) + tail)
}

// nestedJSON returns a document of exactly depth nested arrays.
func nestedJSON(depth int) []byte {
	return []byte(strings.Repeat("[", depth) + strings.Repeat("]", depth))
}

// feedOf returns a metadata feed with n entries.
func feedOf(n int) []byte {
	var document bytes.Buffer
	document.WriteByte('[')
	for i := range n {
		if i > 0 {
			document.WriteByte(',')
		}
		document.WriteString(`{"pad":"x"}`)
	}
	document.WriteByte(']')
	return document.Bytes()
}

// identical returns n copies of one byte.
func identical(n int) []byte { return bytes.Repeat([]byte{'x'}, n) }

// gzipBytes returns the gzip encoding of data at level.
func gzipBytes(t *testing.T, data []byte, level int) []byte {
	t.Helper()
	var out bytes.Buffer
	writer, err := gzip.NewWriterLevel(&out, level)
	if err != nil {
		t.Fatalf("gzip level %d: %v", level, err)
	}
	if _, err := writer.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// zlibBytes returns the RFC 7230 deflate (zlib) encoding of data.
func zlibBytes(t *testing.T, data []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	writer := zlib.NewWriter(&out)
	if _, err := writer.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

const (
	ndjsonHead = `{"pad":"`
	ndjsonTail = `"}`

	// ndjsonMinLine is the shortest line the helpers build, its newline included.
	ndjsonMinLine = len(ndjsonHead) + len(ndjsonTail) + 1
)

// ndjsonRecord returns one valid JSON record of exactly content bytes, its
// terminator excluded.
func ndjsonRecord(content int) []byte {
	record := make([]byte, 0, content)
	record = append(record, ndjsonHead...)
	record = append(record, bytes.Repeat([]byte{'x'}, content-len(ndjsonHead)-len(ndjsonTail))...)
	return append(record, ndjsonTail...)
}

// ndjsonLine returns a valid JSON line of exactly size bytes, newline included.
func ndjsonLine(size int) []byte { return append(ndjsonRecord(size-1), '\n') }

// datasetGZIP returns a gzip NDJSON generation of exactly decoded bytes at
// level, built from whole JSON lines of record bytes (the last one absorbing a
// short remainder), and its record count.
func datasetGZIP(t *testing.T, decoded int64, record, level int) ([]byte, int) {
	t.Helper()
	if record < ndjsonMinLine || decoded < int64(record) {
		t.Fatalf("generation of %d bytes in %d-byte records", decoded, record)
	}
	whole := decoded / int64(record)
	rest := decoded % int64(record)
	if rest > 0 && rest < int64(ndjsonMinLine) {
		if whole < 2 {
			t.Fatalf("generation of %d bytes cannot end in a line of %d", decoded, rest)
		}
		whole--
		rest += int64(record)
	}
	var out bytes.Buffer
	writer, err := gzip.NewWriterLevel(&out, level)
	if err != nil {
		t.Fatalf("gzip level %d: %v", level, err)
	}
	line := ndjsonLine(record)
	records := 0
	for range whole {
		if _, err := writer.Write(line); err != nil {
			t.Fatal(err)
		}
		records++
	}
	if rest > 0 {
		if _, err := writer.Write(ndjsonLine(int(rest))); err != nil {
			t.Fatal(err)
		}
		records++
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes(), records
}

// pngChunk returns one PNG chunk.
func pngChunk(kind string, data []byte) []byte {
	chunk := binary.BigEndian.AppendUint32(nil, uint32(len(data)))
	chunk = append(chunk, kind...)
	chunk = append(chunk, data...)
	return binary.BigEndian.AppendUint32(chunk, crc32.ChecksumIEEE(append([]byte(kind), data...)))
}

// pngImage returns a valid encoding of a width x height gray image.
func pngImage(t *testing.T, width, height int) []byte {
	t.Helper()
	var out bytes.Buffer
	if err := png.Encode(&out, image.NewGray(image.Rect(0, 0, width, height))); err != nil {
		t.Fatalf("encode a %dx%d png: %v", width, height, err)
	}
	return out.Bytes()
}

// pngPadded returns a valid width x height PNG of exactly size bytes: the real
// image plus one ancillary chunk filling the difference before IEND.
func pngPadded(t *testing.T, width, height, size int) []byte {
	t.Helper()
	data := pngImage(t, width, height)
	end := len(data) - 12 // the IEND chunk closes the stream
	pad := size - len(data) - 12
	if pad < 0 {
		t.Fatalf("a %dx%d png is %d bytes, above %d", width, height, len(data), size)
	}
	padded := make([]byte, 0, size)
	padded = append(padded, data[:end]...)
	padded = append(padded, pngChunk("prVt", make([]byte, pad))...)
	return append(padded, data[end:]...)
}

// pngHeaderOnly returns a PNG declaring width x height with no pixel data, so
// the header caps are decided without decoding an image.
func pngHeaderOnly(width, height uint32) []byte {
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], width)
	binary.BigEndian.PutUint32(ihdr[4:], height)
	ihdr[8] = 8 // bit depth
	ihdr[9] = 0 // gray
	data := []byte("\x89PNG\r\n\x1a\n")
	data = append(data, pngChunk("IHDR", ihdr)...)
	return append(data, pngChunk("IEND", nil)...)
}

// ingestRecorder is the test's already-bound acquisition adapter: it returns the
// attachment and refusal its owner bound before the lower call and records every
// origin it is handed.
type ingestRecorder struct {
	attachment error
	refusal    error
	calls      int
	origins    []IngestDiagnosticOrigin
}

func (r *ingestRecorder) RecordIngest(origin IngestDiagnosticOrigin) (error, error) {
	r.calls++
	r.origins = append(r.origins, origin)
	return r.attachment, r.refusal
}

// newBodyDiagnostics binds one recorder to fixed per-invocation progress.
func newBodyDiagnostics(recorder IngestDiagnosticRecorder) *BodyDiagnosticContext {
	return &BodyDiagnosticContext{Recorder: recorder, Observation: 7, Operation: 8, Completed: 9}
}

// wantIngestOrigin requires exactly one eligible occurrence with the exact
// boundary tuple and source facts from this lower seam.
func wantIngestOrigin(t *testing.T, recorder *ingestRecorder, boundaryID, emitter, predicate, check string, reason, status DiagnosticSafeStatus) IngestDiagnosticOrigin {
	t.Helper()
	if recorder.calls != 1 || len(recorder.origins) != 1 {
		t.Fatalf("recorded %d occurrences, want 1", recorder.calls)
	}
	origin := recorder.origins[0]
	if origin.BoundaryID != boundaryID || origin.Stage != "execution" || origin.Resource != "ingest" ||
		origin.Emitter != emitter || origin.Predicate != predicate || origin.Check != check {
		t.Fatalf("origin tuple = %+v, want %s", origin, boundaryID)
	}
	if origin.Reason != reason {
		t.Fatalf("reason = %s, want %s", origin.Reason, reason)
	}
	facts := origin.Facts
	if facts.Family != diagnosticFamilyObservation || facts.Outcome != diagnosticOutcomeFailed || facts.Status != status {
		t.Fatalf("facts = %+v, want observation/failed/%s", facts, status)
	}
	if facts.Observation != 7 || facts.Operation != 8 || facts.Completed != 9 {
		t.Fatalf("progress = %d/%d/%d, want 7/8/9", facts.Observation, facts.Operation, facts.Completed)
	}
	if facts.OriginalExit != (DiagnosticExit{}) || facts.ProducerExit != (DiagnosticExit{}) || facts.SinkExit != (DiagnosticExit{}) {
		t.Fatalf("exits = %v/%v/%v, want explicitly unavailable", facts.OriginalExit, facts.ProducerExit, facts.SinkExit)
	}
	return origin
}

// TestM06RelationTransport drives the actual Body/bodyReader/readLimited
// predicates through the shared recorder contract. It proves one eligible
// occurrence per fault, contrasting predicates, unchanged ordinary behavior, the
// joined attachment/refusal cause chain, and the nil-recorder zero-work path.
func TestM06RelationTransport(t *testing.T) {
	attachment := errors.New("recorded attachment")
	refusal := errors.New("diagnostic refusal")

	t.Run("gzip construction failure records its own predicate", func(t *testing.T) {
		recorder := &ingestRecorder{}
		_, err := Body(bytes.NewReader([]byte("not gzip")), "gzip", maxBodyBytes, newBodyDiagnostics(recorder))
		wantReason(t, err, reasonBodyPartial)
		wantIngestOrigin(t, recorder, "BC-ART-SRC:execution:ingest:body:gzip_decode:shape", "body", "gzip_decode", "shape", reasonBodyPartial, diagnosticStatusGZIPDecode)
	})
	t.Run("deflate construction failure records its own predicate", func(t *testing.T) {
		recorder := &ingestRecorder{}
		_, err := Body(bytes.NewReader([]byte("not zlib")), "deflate", maxBodyBytes, newBodyDiagnostics(recorder))
		wantReason(t, err, reasonBodyPartial)
		wantIngestOrigin(t, recorder, "BC-ART-SRC:execution:ingest:body:deflate_decode:shape", "body", "deflate_decode", "shape", reasonBodyPartial, diagnosticStatusDeflateDecode)
	})
	t.Run("limit failure records the bound once", func(t *testing.T) {
		recorder := &ingestRecorder{}
		_, err := Body(&sourceStream{remaining: 1025, pattern: []byte("x")}, "", 1024, newBodyDiagnostics(recorder))
		wantReason(t, err, reasonBodyTooLarge)
		wantIngestOrigin(t, recorder, "BC-ART-SRC:execution:ingest:read:encoded_cap:bounds", "read", "encoded_cap", "bounds", reasonBodyTooLarge, diagnosticStatusLimitReached)
	})
	t.Run("read failure records the source error", func(t *testing.T) {
		recorder := &ingestRecorder{}
		sentinel := errors.New("read boundary")
		_, err := Body(sourceFault{err: sentinel}, "", 1024, newBodyDiagnostics(recorder))
		wantReason(t, err, reasonBodyPartial)
		if !errors.Is(err, sentinel) {
			t.Fatalf("the source error was lost: %v", err)
		}
		wantIngestOrigin(t, recorder, "BC-ART-SRC:execution:ingest:read:reader_error:read", "read", "reader_error", "read", reasonBodyPartial, diagnosticStatusReaderError)
	})
	t.Run("no progress records the stall", func(t *testing.T) {
		recorder := &ingestRecorder{}
		_, err := Body(stallReader{}, "", 1024, newBodyDiagnostics(recorder))
		wantReason(t, err, reasonBodyPartial)
		if !errors.Is(err, io.ErrNoProgress) {
			t.Fatalf("the no-progress error was lost: %v", err)
		}
		wantIngestOrigin(t, recorder, "BC-ART-SRC:execution:ingest:read:no_progress:status", "read", "no_progress", "status", reasonBodyPartial, diagnosticStatusNoProgress)
	})
	t.Run("noneligible branches record nothing", func(t *testing.T) {
		recorder := &ingestRecorder{}
		if _, err := Body(bytes.NewReader([]byte("x")), "br", maxBodyBytes, newBodyDiagnostics(recorder)); err == nil {
			t.Fatal("the unsupported encoding was accepted")
		}
		if _, err := Body(bytes.NewReader([]byte("x")), "", 0, newBodyDiagnostics(recorder)); err == nil {
			t.Fatal("the non-positive bound was accepted")
		}
		if recorder.calls != 0 {
			t.Fatalf("recorded %d noneligible occurrences", recorder.calls)
		}
	})
	t.Run("nil recorder records nothing and adds no diagnostic work", func(t *testing.T) {
		empty := &BodyDiagnosticContext{}
		base := testing.AllocsPerRun(100, func() {
			_, _ = Body(strings.NewReader("x"), "", 1024, nil)
		})
		withEmpty := testing.AllocsPerRun(100, func() {
			_, _ = Body(strings.NewReader("x"), "", 1024, empty)
		})
		if base != withEmpty {
			t.Fatalf("nil recorder allocations = %v, empty context = %v", base, withEmpty)
		}
		if _, err := Body(strings.NewReader("x"), "", 1024, empty); err != nil {
			t.Fatalf("an empty context changed the ordinary Body result: %v", err)
		}
		// The zero-work claim also holds on an eligible fault path, not only on
		// success: a gzip construction failure allocates the same with either
		// context and records nothing without a recorder.
		baseFault := testing.AllocsPerRun(100, func() {
			_, _ = Body(strings.NewReader("not gzip"), "gzip", 1024, nil)
		})
		withEmptyFault := testing.AllocsPerRun(100, func() {
			_, _ = Body(strings.NewReader("not gzip"), "gzip", 1024, empty)
		})
		if baseFault != withEmptyFault {
			t.Fatalf("fault allocations nil recorder = %v, empty context = %v", baseFault, withEmptyFault)
		}
	})
	t.Run("joined causes keep the original refusal and both attachments", func(t *testing.T) {
		recorder := &ingestRecorder{attachment: attachment, refusal: refusal}
		sentinel := errors.New("read boundary")
		_, err := Body(sourceFault{err: sentinel}, "", 1024, newBodyDiagnostics(recorder))
		wantReason(t, err, reasonBodyPartial)
		if !errors.Is(err, sentinel) || !errors.Is(err, attachment) || !errors.Is(err, refusal) {
			t.Fatalf("joined causes lost: %v", err)
		}
		if recorder.calls != 1 {
			t.Fatalf("recorded %d occurrences, want 1", recorder.calls)
		}
	})
}

// stallReader returns no bytes and no error until the no-progress bound decides.
type stallReader struct{}

func (stallReader) Read([]byte) (int, error) { return 0, nil }
