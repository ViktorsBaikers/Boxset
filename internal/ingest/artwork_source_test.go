package ingest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"reflect"
	"strings"
	"testing"
)

type artworkReader struct {
	err   error
	reads int
}

func (r *artworkReader) Read([]byte) (int, error) { r.reads++; return 0, r.err }

type artworkForeignError struct{}

func (artworkForeignError) Error() string { return "untrusted reader error" }
func (artworkForeignError) DiagnosticBoundary() string {
	return "BC-ART-SRC:execution:ingest:decoded:side_bounds:bounds"
}

// lyingPNG installs a PNG decoder pair that reports a small header and a larger
// decoded canvas, so the post-decode bounds are reached the way only a decoder
// seam can reach them.
func lyingPNG(t *testing.T, width, height int) {
	t.Helper()
	original := sourceDecoders["png"]
	t.Cleanup(func() { sourceDecoders["png"] = original })
	sourceDecoders["png"] = imageDecoder{
		config: func(io.Reader) (image.Config, error) {
			return image.Config{Width: 1, Height: 1, ColorModel: color.RGBAModel}, nil
		},
		decode: func(io.Reader) (image.Image, error) {
			return oversizedImage{Rectangle: image.Rect(0, 0, width, height)}, nil
		},
	}
}

func TestArtworkSourceCarrier(t *testing.T) {
	for _, format := range []string{"jpeg", "png", "gif"} {
		t.Run("valid_"+format, func(t *testing.T) {
			var data bytes.Buffer
			img := image.NewRGBA(image.Rect(0, 0, 2, 3))
			var err error
			switch format {
			case "jpeg":
				err = jpeg.Encode(&data, img, nil)
			case "png":
				err = png.Encode(&data, img)
			case "gif":
				err = gif.Encode(&data, img, nil)
			}
			if err != nil {
				t.Fatal(err)
			}
			got, kind, err := Image(&data)
			if err != nil || kind != format || got.Bounds() != image.Rect(0, 0, 2, 3) {
				t.Fatalf("valid %s: %v %s %v", format, got, kind, err)
			}
		})
	}
	// A PNG signature with a truncated IHDR still reaches the PNG decoder and
	// fails in header decode, the one corrupt-header route a supported format
	// keeps.
	corruptHeader := pngHeaderOnly(1, 1)[:32]
	cases := []struct {
		name                       string
		reader                     io.Reader
		install                    func(*testing.T)
		boundary, reason, decision string
		params                     map[string]string
		cause                      error
	}{
		{"encoded_cap", strings.NewReader(strings.Repeat("x", 10485761)), nil, "BC-ART-SRC:execution:ingest:read:encoded_cap:bounds", "image_too_large", "protocol", map[string]string{"limit_bytes": "10485760", "observed_bytes": "10485761"}, nil},
		{"reader_error", &artworkReader{err: context.Canceled}, nil, "BC-ART-SRC:execution:ingest:read:reader_error:read", "image_malformed", "access", map[string]string{"stage": "read"}, context.Canceled},
		{"reader_no_progress_sentinel", &artworkReader{err: io.ErrNoProgress}, nil, "BC-ART-SRC:execution:ingest:read:reader_error:read", "image_malformed", "access", map[string]string{"stage": "read"}, io.ErrNoProgress},
		{"reader_structured_error", &artworkReader{err: &Error{Reason: "image_malformed", Params: map[string]string{"stage": "external"}, cause: context.Canceled}}, nil, "BC-ART-SRC:execution:ingest:read:reader_error:read", "image_malformed", "access", map[string]string{"stage": "external"}, context.Canceled},
		{"reader_foreign_accessor", &artworkReader{err: artworkForeignError{}}, nil, "BC-ART-SRC:execution:ingest:read:reader_error:read", "image_malformed", "access", map[string]string{"stage": "read"}, artworkForeignError{}},
		{"no_progress", &artworkReader{}, nil, "BC-ART-SRC:execution:ingest:read:no_progress:status", "image_malformed", "protocol", map[string]string{"stage": "read"}, io.ErrNoProgress},
		{"format_admission", strings.NewReader("bad image"), nil, "BC-ART-SRC:execution:ingest:source:format_admission:identity", "image_malformed", "protocol", map[string]string{"stage": "format"}, nil},
		{"header_decode", bytes.NewReader(corruptHeader), nil, "BC-ART-SRC:execution:ingest:image:header_decode:shape", "image_malformed", "protocol", map[string]string{"stage": "header"}, io.ErrUnexpectedEOF},
		{"header_side", bytes.NewReader(pngHeaderOnly(8193, 1)), nil, "BC-ART-SRC:execution:ingest:header:side_bounds:bounds", "image_dimensions_invalid", "protocol", map[string]string{"width": "8193", "height": "1", "limit_side": "8192"}, nil},
		{"header_pixels", bytes.NewReader(pngHeaderOnly(4000, 4001)), nil, "BC-ART-SRC:execution:ingest:header:pixel_bounds:bounds", "image_pixels_exceeded", "protocol", map[string]string{"width": "4000", "height": "4001", "pixels": "16004000", "limit_pixels": "16000000"}, nil},
		{"pixel_decode", bytes.NewReader(pngHeaderOnly(1, 1)[:33]), nil, "BC-ART-SRC:execution:ingest:image:pixel_decode:shape", "image_malformed", "protocol", map[string]string{"stage": "decoded"}, io.ErrUnexpectedEOF},
		{"pixel_decode_format", bytes.NewReader(pngHeaderOnly(1, 1)), nil, "BC-ART-SRC:execution:ingest:image:pixel_decode:shape", "image_malformed", "protocol", map[string]string{"stage": "decoded"}, png.FormatError("chunk out of order")},
		{"decoded_side_invariant", bytes.NewReader(pngImage(t, 1, 1)), func(t *testing.T) { lyingPNG(t, 8193, 1) }, "BC-ART-SRC:execution:ingest:decoded:side_bounds:bounds", "image_dimensions_invalid", "protocol", map[string]string{"width": "8193", "height": "1", "limit_side": "8192"}, nil},
		{"decoded_pixels_invariant", bytes.NewReader(pngImage(t, 1, 1)), func(t *testing.T) { lyingPNG(t, 4000, 4001) }, "BC-ART-SRC:execution:ingest:decoded:pixel_bounds:bounds", "image_pixels_exceeded", "protocol", map[string]string{"width": "4000", "height": "4001", "pixels": "16004000", "limit_pixels": "16000000"}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.install != nil {
				tc.install(t)
			}
			img, kind, err := Image(tc.reader)
			if img != nil || kind != "" || err == nil {
				t.Fatalf("refusal returned partial success: %v %s %v", img, kind, err)
			}
			wrapped := fmt.Errorf("caller: %w", err)
			var refused *Error
			var source interface{ DiagnosticBoundary() string }
			if !errors.As(wrapped, &refused) || refused.Reason != tc.reason || !reflect.DeepEqual(refused.Params, tc.params) {
				t.Fatalf("reason/Params lost: %v", wrapped)
			}
			if !errors.As(wrapped, &source) || source.DiagnosticBoundary() != tc.boundary {
				t.Fatalf("source=%v want %s", source, tc.boundary)
			}
			if tc.cause != nil && !errors.Is(wrapped, tc.cause) {
				t.Fatalf("cause lost: %v", wrapped)
			}
			if err.Error() != refused.Error() {
				t.Fatalf("source changed message: %s != %s", err, refused)
			}
			if r, ok := tc.reader.(*artworkReader); ok && tc.name == "no_progress" && r.reads != 100 {
				t.Fatalf("no-progress reads=%d", r.reads)
			}
			t.Logf("selected=1 reached=1 asserted=1 source=%s decision=%s", tc.boundary, tc.decision)
		})
	}
	for _, wrapped := range []bool{false, true} {
		t.Run(fmt.Sprintf("reader_prior_carrier_wrapped_%v", wrapped), func(t *testing.T) {
			// The prior invocation's non-admitted signature is now a format
			// refusal with no stdlib cause; its identity, message and params
			// must survive the read boundary unchanged.
			_, _, prior := Image(strings.NewReader("bad prior image"))
			var original *Error
			var oldSource interface{ DiagnosticBoundary() string }
			if !errors.As(prior, &original) || !errors.As(prior, &oldSource) || oldSource.DiagnosticBoundary() != "BC-ART-SRC:execution:ingest:source:format_admission:identity" {
				t.Fatalf("prior source fixture: %v", prior)
			}
			readerErr := prior
			if wrapped {
				readerErr = fmt.Errorf("prior read: %w", prior)
			}
			img, format, err := Image(&artworkReader{err: readerErr})
			var refused *Error
			var source interface{ DiagnosticBoundary() string }
			if img != nil || format != "" || !errors.As(err, &refused) || refused != original || refused.Reason != "image_malformed" || !reflect.DeepEqual(refused.Params, map[string]string{"stage": "format"}) || !errors.Is(err, prior) || err.Error() != readerErr.Error() {
				t.Fatalf("reader cause/reason/Params/message changed: %v", err)
			}
			if !errors.As(err, &source) || source.DiagnosticBoundary() != "BC-ART-SRC:execution:ingest:read:reader_error:read" {
				t.Fatalf("prior invocation claimed current read: %v", source)
			}
			t.Log("selected=1 reached=1 asserted=1 source=BC-ART-SRC:execution:ingest:read:reader_error:read decision=access")
		})
	}
}
