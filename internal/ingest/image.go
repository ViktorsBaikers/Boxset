package ingest

import (
	"bytes"
	"errors"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
)

// imageDecoder is the one decode pair a source format admits. It is a seam so a
// test can prove the post-decode bounds hold against a decoder that lies;
// production wires only the three standard-library decoders.
type imageDecoder struct {
	config func(io.Reader) (image.Config, error)
	decode func(io.Reader) (image.Image, error)
}

// sourceDecoders maps the three admitted signature classes to their decoders.
// Image never consults the image package's global registry, so a decoder a
// dependency registers when the artwork encoder is linked in -- the AVIF
// decoder, or any test sentinel -- cannot run on untrusted source bytes.
var sourceDecoders = map[string]imageDecoder{
	"jpeg": {config: jpeg.DecodeConfig, decode: jpeg.Decode},
	"png":  {config: png.DecodeConfig, decode: png.Decode},
	"gif":  {config: gif.DecodeConfig, decode: gif.Decode},
}

// sourceFormat names the admitted format from the input's signature, or "" for
// a signature none of the three decoders claims.
func sourceFormat(data []byte) string {
	switch {
	case len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF:
		return "jpeg"
	case len(data) >= 8 && bytes.Equal(data[:8], []byte("\x89PNG\r\n\x1a\n")):
		return "png"
	case len(data) >= 6 && (bytes.Equal(data[:6], []byte("GIF87a")) || bytes.Equal(data[:6], []byte("GIF89a"))):
		return "gif"
	default:
		return ""
	}
}

// Image decodes one artwork source under the image limits: at most
// MaxImageBytes encoded, every side from 1 to MaxImageSide pixels and at most
// MaxImagePixels of decoded area. A signature decides the format before any
// decoder runs: JPEG, PNG and GIF dispatch directly, and every other signature
// -- including AVIF/AVIS, whose decoder the artwork encoder registers globally
// -- is refused as image_malformed without reaching a decoder. The header
// decides the bounds before any pixel buffer exists; the decoded image is
// checked again as a belt-and-braces invariant, not as a bound reached by a
// known input. None of the three decoders can report a canvas larger than its
// header: PNG and JPEG decode at the dimensions their header declares, and the
// standard library gif decoder refuses a frame larger than the logical screen.
// Only a decoder wired into the test seam can break that invariant.
func Image(r io.Reader) (image.Image, string, error) {
	data, err := readLimited(r, MaxImageBytes, reasonImageTooLarge, nil)
	if err != nil {
		boundary := "BC-ART-SRC:execution:ingest:read:reader_error:read"
		if source, ok := err.(*sourceError); ok && source.readGuard {
			boundary, err = source.boundary, source.cause
		}
		var refused *Error
		if errors.As(err, &refused) {
			return nil, "", sourceFailure(err, boundary)
		}
		return nil, "", sourceFailure(&Error{Reason: reasonImageMalformed, Params: map[string]string{"stage": "read"}, cause: err}, boundary)
	}
	format := sourceFormat(data)
	decoder, ok := sourceDecoders[format]
	if !ok {
		return nil, "", sourceFailure(&Error{Reason: reasonImageMalformed, Params: map[string]string{"stage": "format"}}, "BC-ART-SRC:execution:ingest:source:format_admission:identity")
	}
	config, err := decoder.config(bytes.NewReader(data))
	if err != nil {
		return nil, "", sourceFailure(&Error{Reason: reasonImageMalformed, Params: map[string]string{"stage": "header"}, cause: err}, "BC-ART-SRC:execution:ingest:image:header_decode:shape")
	}
	if refused := imageBounds(config.Width, config.Height); refused != nil {
		return nil, "", refusedBounds(refused, "header")
	}
	decoded, err := decoder.decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", sourceFailure(&Error{Reason: reasonImageMalformed, Params: map[string]string{"stage": "decoded"}, cause: err}, "BC-ART-SRC:execution:ingest:image:pixel_decode:shape")
	}
	bounds := decoded.Bounds()
	if refused := imageBounds(bounds.Dx(), bounds.Dy()); refused != nil {
		return nil, "", refusedBounds(refused, "decoded")
	}
	return decoded, format, nil
}

// refusedBounds binds a bounds refusal to the phase that observed it.
func refusedBounds(refused *Error, phase string) error {
	if refused.Reason == reasonImageDimensionsInvalid {
		return sourceFailure(refused, "BC-ART-SRC:execution:ingest:"+phase+":side_bounds:bounds")
	}
	return sourceFailure(refused, "BC-ART-SRC:execution:ingest:"+phase+":pixel_bounds:bounds")
}

// imageBounds requires both sides and the decoded area to be inside the limits.
// Callers apply it to the header dimensions and again to the decoded bounds; see
// Image for why the second application cannot refuse under the registered
// decoders.
func imageBounds(width, height int) *Error {
	if width < 1 || height < 1 || width > MaxImageSide || height > MaxImageSide {
		return &Error{Reason: reasonImageDimensionsInvalid, Params: map[string]string{
			"width":      count(int64(width)),
			"height":     count(int64(height)),
			"limit_side": count(MaxImageSide),
		}}
	}
	if pixels := int64(width) * int64(height); pixels > MaxImagePixels {
		return &Error{Reason: reasonImagePixelsExceeded, Params: map[string]string{
			"width":        count(int64(width)),
			"height":       count(int64(height)),
			"pixels":       count(pixels),
			"limit_pixels": count(MaxImagePixels),
		}}
	}
	return nil
}
