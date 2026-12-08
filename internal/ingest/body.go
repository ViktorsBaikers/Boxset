package ingest

import (
	"compress/gzip"
	"compress/zlib"
	"errors"
	"fmt"
	"io"
	"strings"
)

// IngestDiagnosticOrigin is one lower ingest occurrence: the exact boundary the
// seam reached, its reason, and the source facts current at that point. It carries
// no relation, stamp, domain pointer or serialized bytes; the recorder it is
// handed to already owns those.
type IngestDiagnosticOrigin struct {
	BoundaryID string
	Stage      string
	Resource   string
	Emitter    string
	Predicate  string
	Check      string
	Reason     DiagnosticSafeStatus
	Facts      DiagnosticSourceFacts
}

// IngestDiagnosticRecorder records one lower ingest occurrence and returns the
// immutable attachment it recorded, or a separate refusal. A nil recorder is the
// ordinary path: nothing is hashed, recorded or joined.
type IngestDiagnosticRecorder interface {
	RecordIngest(IngestDiagnosticOrigin) (attachment error, refusal error)
}

// BodyDiagnosticContext carries the already-bound recorder for one physical
// response and the progress its owner already holds. Nil, or a nil Recorder,
// preserves the ordinary Body result exactly and adds no diagnostic work. A
// Recorder holding a typed nil is a caller error: it is not the ordinary path and
// panics when called, so the owner passes an untyped nil or a live recorder.
type BodyDiagnosticContext struct {
	Recorder    IngestDiagnosticRecorder
	Observation uint32
	Operation   uint32
	Completed   uint32
}

// Body reads a body through its Content-Encoding and returns its decoded bytes,
// refusing more than max decoded bytes and never more than maxBodyBytes, the
// class cap: a larger caller bound is clamped, a smaller one is honoured. It
// takes no declared length, so a transport's Content-Length cannot widen the
// read. identity, gzip and deflate (zlib, RFC 7230) are supported; any other
// encoding is refused instead of being returned undecoded, a compressed body
// that ends early is body_partial rather than a shorter success, and a bound
// below one is a caller error. diagnostics, when it carries a recorder, observes
// eligible decoder and read faults without changing the ordinary result.
func Body(r io.Reader, enc string, max int64, diagnostics *BodyDiagnosticContext) ([]byte, error) {
	if max < 1 {
		return nil, fmt.Errorf("ingest: the body bound %d is not positive", max)
	}
	if max > maxBodyBytes {
		max = maxBodyBytes
	}
	encoding := strings.ToLower(strings.TrimSpace(enc))
	decoded, closer, err := bodyReader(r, encoding, diagnostics)
	if err != nil {
		return nil, err
	}
	if closer != nil {
		defer func() { _ = closer.Close() }()
	}
	data, err := readLimited(decoded, max, reasonBodyTooLarge, diagnostics)
	if err != nil {
		var refused *Error
		if errors.As(err, &refused) {
			return nil, err
		}
		return nil, &Error{Reason: reasonBodyPartial, Params: map[string]string{"encoding": encoding}, cause: err}
	}
	return data, nil
}

// bodyReader returns r under its Content-Encoding and the decoder to close.
func bodyReader(r io.Reader, encoding string, diagnostics *BodyDiagnosticContext) (io.Reader, io.Closer, error) {
	switch encoding {
	case "", "identity":
		return r, nil, nil
	case "gzip":
		decoded, err := gzip.NewReader(r)
		if err != nil {
			return nil, nil, &Error{Reason: reasonBodyPartial, Params: map[string]string{"encoding": encoding}, cause: diagnostics.encodingFailure(encoding, err)}
		}
		return decoded, decoded, nil
	case "deflate":
		decoded, err := zlib.NewReader(r)
		if err != nil {
			return nil, nil, &Error{Reason: reasonBodyPartial, Params: map[string]string{"encoding": encoding}, cause: diagnostics.encodingFailure(encoding, err)}
		}
		return decoded, decoded, nil
	}
	return nil, nil, &Error{Reason: reasonBodyEncodingUnsupported, Params: map[string]string{"encoding": encoding}}
}

// encodingFailure records one gzip or zlib construction failure, or returns the
// decoder's error unchanged when no recorder is bound.
func (c *BodyDiagnosticContext) encodingFailure(encoding string, cause error) error {
	if c == nil || c.Recorder == nil {
		return cause
	}
	origin := IngestDiagnosticOrigin{
		Stage:      "execution",
		Resource:   "ingest",
		Emitter:    "body",
		Reason:     reasonBodyPartial,
		Facts:      c.facts(diagnosticStatusGZIPDecode),
		BoundaryID: "BC-ART-SRC:execution:ingest:body:gzip_decode:shape",
		Predicate:  "gzip_decode",
		Check:      "shape",
	}
	if encoding == "deflate" {
		origin.BoundaryID = "BC-ART-SRC:execution:ingest:body:deflate_decode:shape"
		origin.Predicate = "deflate_decode"
		origin.Facts.Status = diagnosticStatusDeflateDecode
	}
	return c.record(origin, cause)
}

// readFailure records one read error from the source, or returns it unchanged
// when no recorder is bound.
func (c *BodyDiagnosticContext) readFailure(cause error) error {
	if c == nil || c.Recorder == nil {
		return cause
	}
	reason := DiagnosticSafeStatus(reasonBodyPartial)
	var refused *Error
	if errors.As(cause, &refused) {
		reason = DiagnosticSafeStatus(refused.Reason)
	}
	return c.record(IngestDiagnosticOrigin{
		BoundaryID: "BC-ART-SRC:execution:ingest:read:reader_error:read",
		Stage:      "execution",
		Resource:   "ingest",
		Emitter:    "read",
		Predicate:  "reader_error",
		Check:      "read",
		Reason:     reason,
		Facts:      c.facts(diagnosticStatusReaderError),
	}, cause)
}

// limitFailure records the byte-cap refusal, or returns it unchanged when no
// recorder is bound.
func (c *BodyDiagnosticContext) limitFailure(cause *Error) error {
	if c == nil || c.Recorder == nil {
		return cause
	}
	return c.record(IngestDiagnosticOrigin{
		BoundaryID: "BC-ART-SRC:execution:ingest:read:encoded_cap:bounds",
		Stage:      "execution",
		Resource:   "ingest",
		Emitter:    "read",
		Predicate:  "encoded_cap",
		Check:      "bounds",
		Reason:     DiagnosticSafeStatus(cause.Reason),
		Facts:      c.facts(diagnosticStatusLimitReached),
	}, cause)
}

// noProgressFailure records a source that kept returning no bytes and no error,
// or returns io.ErrNoProgress unchanged when no recorder is bound.
func (c *BodyDiagnosticContext) noProgressFailure() error {
	if c == nil || c.Recorder == nil {
		return io.ErrNoProgress
	}
	return c.record(IngestDiagnosticOrigin{
		BoundaryID: "BC-ART-SRC:execution:ingest:read:no_progress:status",
		Stage:      "execution",
		Resource:   "ingest",
		Emitter:    "read",
		Predicate:  "no_progress",
		Check:      "status",
		Reason:     reasonBodyPartial,
		Facts:      c.facts(diagnosticStatusNoProgress),
	}, io.ErrNoProgress)
}

// facts is the source fact set at this seam. Ingest has no process exit of its
// own, so all three exits stay explicitly unavailable.
func (c *BodyDiagnosticContext) facts(status DiagnosticSafeStatus) DiagnosticSourceFacts {
	return DiagnosticSourceFacts{
		Family:      diagnosticFamilyObservation,
		Outcome:     diagnosticOutcomeFailed,
		Status:      status,
		Observation: c.Observation,
		Operation:   c.Operation,
		Completed:   c.Completed,
	}
}

// record calls the bound recorder once and attaches its attachment and refusal as
// separate hidden causes. An ingest.Error keeps its own error text and its own
// cause chain; a raw source error is joined and later wrapped by Body.
func (c *BodyDiagnosticContext) record(origin IngestDiagnosticOrigin, err error) error {
	if c == nil || c.Recorder == nil {
		return err
	}
	attachment, refusal := c.Recorder.RecordIngest(origin)
	extra := diagnosticCauses(attachment, refusal)
	if extra == nil {
		return err
	}
	var refused *Error
	if errors.As(err, &refused) {
		if refused.cause == nil {
			refused.cause = extra
		} else {
			refused.cause = errors.Join(refused.cause, extra)
		}
		return err
	}
	return errors.Join(err, extra)
}

// diagnosticCauses returns the non-nil recorded attachment and refusal as one
// cause, or nil when the recorder supplied neither.
func diagnosticCauses(attachment, refusal error) error {
	switch {
	case attachment == nil && refusal == nil:
		return nil
	case attachment == nil:
		return refusal
	case refusal == nil:
		return attachment
	default:
		return errors.Join(attachment, refusal)
	}
}
