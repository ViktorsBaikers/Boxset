package ingest

import (
	"bytes"
	"context"
	"encoding/binary"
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

// Only invariant fixtures can disagree with their decoded header dimensions.
func init() {
	image.RegisterFormat("artwork-invariant-test", "ARTTEST", func(r io.Reader) (image.Image, error) {
		var raw [23]byte
		if _, err := io.ReadFull(r, raw[:]); err != nil {
			return nil, err
		}
		return invariantImage{Rectangle: image.Rect(0, 0, int(binary.BigEndian.Uint32(raw[15:19])), int(binary.BigEndian.Uint32(raw[19:23])))}, nil
	}, func(r io.Reader) (image.Config, error) {
		var raw [15]byte
		if _, err := io.ReadFull(r, raw[:]); err != nil {
			return image.Config{}, err
		}
		return image.Config{ColorModel: color.RGBAModel, Width: int(binary.BigEndian.Uint32(raw[7:11])), Height: int(binary.BigEndian.Uint32(raw[11:15]))}, nil
	})
}

type invariantImage struct{ image.Rectangle }

func (i invariantImage) ColorModel() color.Model { return color.RGBAModel }
func (i invariantImage) Bounds() image.Rectangle { return i.Rectangle }
func (i invariantImage) At(int, int) color.Color { return color.RGBA{} }

func invariantBytes(hw, hh, dw, dh uint32) []byte {
	raw := make([]byte, 23)
	copy(raw, "ARTTEST")
	for n, v := range []uint32{hw, hh, dw, dh} {
		binary.BigEndian.PutUint32(raw[7+n*4:], v)
	}
	return raw
}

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
	cases := []struct {
		name                       string
		reader                     io.Reader
		boundary, reason, decision string
		params                     map[string]string
		cause                      error
	}{
		{"encoded_cap", strings.NewReader(strings.Repeat("x", 10485761)), "BC-ART-SRC:execution:ingest:read:encoded_cap:bounds", "image_too_large", "protocol", map[string]string{"limit_bytes": "10485760", "observed_bytes": "10485761"}, nil},
		{"reader_error", &artworkReader{err: context.Canceled}, "BC-ART-SRC:execution:ingest:read:reader_error:read", "image_malformed", "access", map[string]string{"stage": "read"}, context.Canceled},
		{"reader_no_progress_sentinel", &artworkReader{err: io.ErrNoProgress}, "BC-ART-SRC:execution:ingest:read:reader_error:read", "image_malformed", "access", map[string]string{"stage": "read"}, io.ErrNoProgress},
		{"reader_structured_error", &artworkReader{err: &Error{Reason: "image_malformed", Params: map[string]string{"stage": "external"}, cause: context.Canceled}}, "BC-ART-SRC:execution:ingest:read:reader_error:read", "image_malformed", "access", map[string]string{"stage": "external"}, context.Canceled},
		{"reader_foreign_accessor", &artworkReader{err: artworkForeignError{}}, "BC-ART-SRC:execution:ingest:read:reader_error:read", "image_malformed", "access", map[string]string{"stage": "read"}, artworkForeignError{}},
		{"no_progress", &artworkReader{}, "BC-ART-SRC:execution:ingest:read:no_progress:status", "image_malformed", "protocol", map[string]string{"stage": "read"}, io.ErrNoProgress},
		{"header_decode", strings.NewReader("bad image"), "BC-ART-SRC:execution:ingest:image:header_decode:shape", "image_malformed", "protocol", map[string]string{"stage": "header"}, image.ErrFormat},
		{"header_side", bytes.NewReader(pngHeaderOnly(8193, 1)), "BC-ART-SRC:execution:ingest:header:side_bounds:bounds", "image_dimensions_invalid", "protocol", map[string]string{"width": "8193", "height": "1", "limit_side": "8192"}, nil},
		{"header_pixels", bytes.NewReader(pngHeaderOnly(4000, 4001)), "BC-ART-SRC:execution:ingest:header:pixel_bounds:bounds", "image_pixels_exceeded", "protocol", map[string]string{"width": "4000", "height": "4001", "pixels": "16004000", "limit_pixels": "16000000"}, nil},
		{"pixel_decode", bytes.NewReader(pngHeaderOnly(1, 1)[:33]), "BC-ART-SRC:execution:ingest:image:pixel_decode:shape", "image_malformed", "protocol", map[string]string{"stage": "decoded"}, io.ErrUnexpectedEOF},
		{"pixel_decode_format", bytes.NewReader(pngHeaderOnly(1, 1)), "BC-ART-SRC:execution:ingest:image:pixel_decode:shape", "image_malformed", "protocol", map[string]string{"stage": "decoded"}, png.FormatError("chunk out of order")},
		{"decoded_side_invariant", bytes.NewReader(invariantBytes(1, 1, 8193, 1)), "BC-ART-SRC:execution:ingest:decoded:side_bounds:bounds", "image_dimensions_invalid", "protocol", map[string]string{"width": "8193", "height": "1", "limit_side": "8192"}, nil},
		{"decoded_pixels_invariant", bytes.NewReader(invariantBytes(1, 1, 4000, 4001)), "BC-ART-SRC:execution:ingest:decoded:pixel_bounds:bounds", "image_pixels_exceeded", "protocol", map[string]string{"width": "4000", "height": "4001", "pixels": "16004000", "limit_pixels": "16000000"}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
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
			_, _, prior := Image(strings.NewReader("bad prior image"))
			var original *Error
			var oldSource interface{ DiagnosticBoundary() string }
			if !errors.As(prior, &original) || !errors.As(prior, &oldSource) || oldSource.DiagnosticBoundary() != "BC-ART-SRC:execution:ingest:image:header_decode:shape" {
				t.Fatalf("prior source fixture: %v", prior)
			}
			readerErr := prior
			if wrapped {
				readerErr = fmt.Errorf("prior read: %w", prior)
			}
			img, format, err := Image(&artworkReader{err: readerErr})
			var refused *Error
			var source interface{ DiagnosticBoundary() string }
			if img != nil || format != "" || !errors.As(err, &refused) || refused != original || refused.Reason != "image_malformed" || !reflect.DeepEqual(refused.Params, map[string]string{"stage": "header"}) || !errors.Is(err, prior) || err.Error() != readerErr.Error() {
				t.Fatalf("reader cause/reason/Params/message changed: %v", err)
			}
			if !errors.As(err, &source) || source.DiagnosticBoundary() != "BC-ART-SRC:execution:ingest:read:reader_error:read" {
				t.Fatalf("prior invocation claimed current read: %v", source)
			}
			t.Log("selected=1 reached=1 asserted=1 source=BC-ART-SRC:execution:ingest:read:reader_error:read decision=access")
		})
	}
}
