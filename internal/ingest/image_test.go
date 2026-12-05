package ingest

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"strings"
	"sync/atomic"
	"testing"
)

// TestArtworkParentAdmission requires the artwork limits to be the admitted
// values and every parent-side bound to refuse before a pixel buffer is
// allocated: the encoded byte cap, both header dimension caps and the
// post-decode invariant. The post-decode check is reached through the decoder
// seam, because no admitted standard-library decoder can report a canvas larger
// than its header.
func TestArtworkParentAdmission(t *testing.T) {
	if MaxImageBytes != 10<<20 || MaxImageSide != 8192 || MaxImagePixels != 16_000_000 {
		t.Fatalf("limits = %d bytes, %d side, %d pixels", MaxImageBytes, MaxImageSide, MaxImagePixels)
	}

	t.Run("header side above 8192 is refused", func(t *testing.T) {
		_, _, err := Image(bytes.NewReader(pngHeaderOnly(8193, 1)))
		rejected := wantReason(t, err, reasonImageDimensionsInvalid)
		if rejected["width"] != "8193" || rejected["limit_side"] != "8192" {
			t.Fatalf("params = %v", rejected)
		}
	})
	t.Run("header area above 16Mpx is refused", func(t *testing.T) {
		_, _, err := Image(bytes.NewReader(pngHeaderOnly(4000, 4001)))
		rejected := wantReason(t, err, reasonImagePixelsExceeded)
		if rejected["pixels"] != "16004000" || rejected["limit_pixels"] != "16000000" {
			t.Fatalf("params = %v", rejected)
		}
	})
	t.Run("a decoder that lies about its canvas is refused after decode", func(t *testing.T) {
		original := sourceDecoders["png"]
		t.Cleanup(func() { sourceDecoders["png"] = original })
		sourceDecoders["png"] = imageDecoder{
			config: func(io.Reader) (image.Config, error) {
				return image.Config{Width: 1, Height: 1, ColorModel: color.RGBAModel}, nil
			},
			decode: func(io.Reader) (image.Image, error) {
				return oversizedImage{Rectangle: image.Rect(0, 0, 4000, 4001)}, nil
			},
		}
		_, _, err := Image(bytes.NewReader(pngImage(t, 1, 1)))
		var rejected *Error
		if !errors.As(err, &rejected) || rejected.Reason != reasonImagePixelsExceeded {
			t.Fatalf("error = %v, want image_pixels_exceeded", err)
		}
		if rejected.Params["pixels"] != "16004000" {
			t.Fatalf("params = %v", rejected.Params)
		}
		var source *sourceError
		if !errors.As(err, &source) || source.DiagnosticBoundary() != "BC-ART-SRC:execution:ingest:decoded:pixel_bounds:bounds" {
			t.Fatalf("boundary = %q", sourceBoundaryOf(err))
		}
	})
}

// TestArtworkPreparedProtocol requires explicit JPEG/PNG/GIF admission to reach
// the matching standard-library decoder directly, and every other signature --
// including AVIF/AVIS and a format registered in the global image registry -- to
// be refused as image_malformed before a registered callback can run. The last
// property is what keeps the encoder-linked AVIF decoder out of the untrusted
// source path.
func TestArtworkPreparedProtocol(t *testing.T) {
	rgba := image.NewRGBA(image.Rect(0, 0, 32, 24))
	for y := range 24 {
		for x := range 32 {
			rgba.Set(x, y, color.RGBA{R: uint8(x * 8), G: uint8(y * 10), B: 80, A: 255})
		}
	}

	t.Run("jpeg png and gif reach their standard decoders", func(t *testing.T) {
		var jpegData, pngData, gifData bytes.Buffer
		if err := jpeg.Encode(&jpegData, rgba, nil); err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(&pngData, rgba); err != nil {
			t.Fatal(err)
		}
		if err := gif.Encode(&gifData, rgba, nil); err != nil {
			t.Fatal(err)
		}
		for name, source := range map[string]struct {
			data   []byte
			format string
		}{
			"jpeg": {jpegData.Bytes(), "jpeg"},
			"png":  {pngData.Bytes(), "png"},
			"gif":  {gifData.Bytes(), "gif"},
		} {
			decoded, format, err := Image(bytes.NewReader(source.data))
			if err != nil || format != source.format || decoded.Bounds().Dx() != 32 || decoded.Bounds().Dy() != 24 {
				t.Fatalf("%s: %v %q %v", name, decoded, format, err)
			}
		}
	})

	t.Run("a globally registered sentinel never runs", func(t *testing.T) {
		var calls atomic.Int64
		image.RegisterFormat("artwork-sentinel", "\x00BSX", func(io.Reader) (image.Image, error) {
			calls.Add(1)
			return image.NewRGBA(image.Rect(0, 0, 1, 1)), nil
		}, func(io.Reader) (image.Config, error) {
			calls.Add(1)
			return image.Config{Width: 1, Height: 1}, nil
		})
		_, _, err := Image(strings.NewReader("\x00BSX" + strings.Repeat("\x00", 32)))
		rejected := wantReason(t, err, reasonImageMalformed)
		if rejected["stage"] != "format" {
			t.Fatalf("params = %v", rejected)
		}
		if calls.Load() != 0 {
			t.Fatalf("the global sentinel ran %d times", calls.Load())
		}
	})

	for _, brand := range []string{"avif", "avis"} {
		t.Run(brand+" is refused before a decoder", func(t *testing.T) {
			var box bytes.Buffer
			box.Write([]byte{0, 0, 0, 24})
			box.WriteString("ftyp")
			box.WriteString(brand)
			box.Write([]byte{0, 0, 0, 0})
			box.WriteString(brand)
			box.WriteString("mif1")
			_, _, err := Image(bytes.NewReader(box.Bytes()))
			wantReason(t, err, reasonImageMalformed)
		})
	}

	t.Run("dispatch uses the direct decoder, not the registry", func(t *testing.T) {
		original := sourceDecoders["jpeg"]
		t.Cleanup(func() { sourceDecoders["jpeg"] = original })
		var calls atomic.Int64
		sourceDecoders["jpeg"] = imageDecoder{
			config: func(io.Reader) (image.Config, error) {
				calls.Add(1)
				return image.Config{Width: 32, Height: 24, ColorModel: color.RGBAModel}, nil
			},
			decode: func(io.Reader) (image.Image, error) {
				calls.Add(1)
				return rgba, nil
			},
		}
		var data bytes.Buffer
		if err := jpeg.Encode(&data, rgba, nil); err != nil {
			t.Fatal(err)
		}
		if _, format, err := Image(&data); err != nil || format != "jpeg" || calls.Load() != 2 {
			t.Fatalf("jpeg: %q %v, direct decoder calls %d", format, err, calls.Load())
		}
	})
}

// oversizedImage reports a canvas without allocating its pixels.
type oversizedImage struct{ image.Rectangle }

func (o oversizedImage) ColorModel() color.Model { return color.RGBAModel }
func (o oversizedImage) Bounds() image.Rectangle { return o.Rectangle }
func (o oversizedImage) At(int, int) color.Color { return color.RGBA{} }

// sourceBoundaryOf returns the diagnostic boundary of a refusal, if any.
func sourceBoundaryOf(err error) string {
	var source *sourceError
	if errors.As(err, &source) {
		return source.DiagnosticBoundary()
	}
	return "none"
}
