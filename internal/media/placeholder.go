package media

import (
	"encoding/base64"
	"image"
	"math"
)

// DescriptorEvidence is the precomputed display evidence for one published
// image: its ThumbHash (base64, the format the SPA decoder consumes) and
// the fill/ink pair ArtworkInk derives from its average colour. Callers
// apply the pair whole or not at all; neither half is ever re-derived.
type DescriptorEvidence struct {
	ThumbHash string
	Fill      [3]uint8
	Ink       [3]uint8
}

// EvidenceForImage derives complete descriptor evidence from one decoded
// image. The average colour and the hash describe the same ≤100px working
// image, so the evidence is always about the pixels it accompanies.
func EvidenceForImage(img image.Image) DescriptorEvidence {
	working, w, h := encodePixels(img)
	fill, ink := ArtworkInk(averageColour(working))
	return DescriptorEvidence{
		ThumbHash: base64.StdEncoding.EncodeToString(EncodeThumbHash(working, w, h)),
		Fill:      fill,
		Ink:       ink,
	}
}

type rgbaPixel struct{ r, g, b, a float64 }

// encodePixels materialises the working image (≤100×100, box-averaged
// when downscaling) with alpha-premultiplied sRGB channels in [0,1].
func encodePixels(img image.Image) (px []rgbaPixel, ow, oh int) {
	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if w <= 0 || h <= 0 {
		return nil, 0, 0
	}
	scale := 1.0
	if w > 100 || h > 100 {
		scale = 100 / math.Max(float64(w), float64(h))
	}
	ow, oh = max(1, int(math.Round(float64(w)*scale))), max(1, int(math.Round(float64(h)*scale)))
	out := make([]rgbaPixel, ow*oh)
	for y := range oh {
		for x := range ow {
			x0, x1 := int(float64(x)/scale), max(int(float64(x)/scale)+1, int(float64(x+1)/scale))
			y0, y1 := int(float64(y)/scale), max(int(float64(y)/scale)+1, int(float64(y+1)/scale))
			x1, y1 = min(x1, w), min(y1, h)
			var acc rgbaPixel
			var n float64
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					r, g, b, a := img.At(bounds.Min.X+sx, bounds.Min.Y+sy).RGBA()
					af := float64(a>>8) / 255
					acc.r += float64(r>>8) / 255 * af
					acc.g += float64(g>>8) / 255 * af
					acc.b += float64(b>>8) / 255 * af
					acc.a += af
					n++
				}
			}
			if n > 0 {
				out[y*ow+x] = rgbaPixel{acc.r / n, acc.g / n, acc.b / n, acc.a / n}
			}
		}
	}
	return out, ow, oh
}

func averageColour(px []rgbaPixel) [3]uint8 {
	var r, g, b, wsum float64
	for _, p := range px {
		if p.a <= 0 {
			continue
		}
		r += p.r
		g += p.g
		b += p.b
		wsum++
	}
	if wsum == 0 {
		return placeholderBone
	}
	mk := func(v float64) uint8 {
		c := v / wsum * 255
		if c < 0 {
			c = 0
		}
		if c > 255 {
			c = 255
		}
		return uint8(math.Round(c))
	}
	return [3]uint8{mk(r), mk(g), mk(b)}
}

// EncodeThumbHash encodes working pixels in the ThumbHash format the SPA
// decoder consumes (derived from evanw/thumbhash, MIT; see
// placeholder.LICENSE). Quantisation is self-consistent with that
// decoder: DC terms are channel averages and each stored scale is the
// maximum absolute coefficient it carries.
func EncodeThumbHash(px []rgbaPixel, w, h int) []byte {
	if w <= 0 || h <= 0 || len(px) == 0 {
		return nil
	}
	hasAlpha := false
	var avgA float64
	for _, p := range px {
		if p.a < 1 {
			hasAlpha = true
		}
		avgA += p.a
	}
	avgA /= float64(len(px))

	isLandscape := w > h
	base := 7
	if hasAlpha {
		base = 5
	}
	var lx, ly int
	if isLandscape {
		lx = base
		ly = max(3, min(7, int(math.Round(float64(base)*float64(h)/float64(w)))))
	} else {
		ly = base
		lx = max(3, min(7, int(math.Round(float64(base)*float64(w)/float64(h)))))
	}

	avg := averageColour(px)
	lDC := (float64(avg[0]) + float64(avg[1]) + float64(avg[2])) / 3 / 255
	pDC := (float64(avg[0]) + float64(avg[1]) - 2*float64(avg[2])) / 2 / 255
	qDC := (float64(avg[0]) - float64(avg[1])) / 255

	lAC := dctChannel(px, w, h, lx, ly, func(p rgbaPixel) float64 { return (p.r + p.g + p.b) / 3 })
	pAC := dctChannel(px, w, h, 3, 3, func(p rgbaPixel) float64 { return (p.r + p.g - 2*p.b) / 2 })
	qAC := dctChannel(px, w, h, 3, 3, func(p rgbaPixel) float64 { return p.r - p.g })
	var aAC []float64
	aScale := 0.0
	if hasAlpha {
		aAC = dctChannel(px, w, h, 5, 5, func(p rgbaPixel) float64 { return p.a })
		aScale = maxAbs(aAC)
	}
	lScale, pScale, qScale := maxAbs(lAC), maxAbs(pAC), maxAbs(qAC)

	header24 := quantRange(lDC, 0, 63) | quantSigned(pDC)<<6 | quantSigned(qDC)<<12 | quantScale(lScale, 31)<<18
	if hasAlpha {
		header24 |= 1 << 23
	}
	header16 := quantScale(pScale, 63)<<3 | quantScale(qScale, 63)<<9
	if isLandscape {
		header16 |= 1<<15 | uint32(ly&7)
	} else {
		header16 |= uint32(lx & 7)
	}
	out := []byte{
		byte(header24), byte(header24 >> 8), byte(header24 >> 16),
		byte(header16), byte(header16 >> 8),
	}
	if hasAlpha {
		out = append(out, byte(quantRange(avgA, 0, 15))|byte(quantScale(aScale, 15))<<4)
	}
	channels := []struct {
		ac    []float64
		scale float64
	}{{lAC, lScale}, {pAC, pScale}, {qAC, qScale}}
	if hasAlpha {
		channels = append(channels, struct {
			ac    []float64
			scale float64
		}{aAC, aScale})
	}
	nibble := 0
	for _, ch := range channels {
		for _, v := range ch.ac {
			q := byte(quantAC(v, ch.scale))
			if nibble&1 == 0 {
				out = append(out, q)
			} else {
				out[len(out)-1] |= q << 4
			}
			nibble++
		}
	}
	return out
}

// dctChannel projects one channel onto the decoder's triangular
// coefficient set (excluding DC), normalised by each basis function's
// energy so the decoder's unnormalised reconstruction is its inverse.
func dctChannel(px []rgbaPixel, w, h, nx, ny int, pick func(rgbaPixel) float64) []float64 {
	var ac []float64
	for cy := range ny {
		for cx := 0; cx*ny < nx*(ny-cy); cx++ {
			if cy == 0 && cx == 0 {
				continue
			}
			var sum float64
			for y := range h {
				fy := math.Cos(math.Pi / float64(h) * (float64(y) + 0.5) * float64(cy))
				for x := range w {
					fx := math.Cos(math.Pi / float64(w) * (float64(x) + 0.5) * float64(cx))
					sum += pick(px[y*w+x]) * fx * fy * 2
				}
			}
			ex, ey := float64(w), float64(h)
			if cx != 0 {
				ex /= 2
			}
			if cy != 0 {
				ey /= 2
			}
			ac = append(ac, sum/(4*ex*ey))
		}
	}
	return ac
}

func quantRange(v float64, lo, hi uint32) uint32 {
	if lo == 0 && hi == 63 {
		return quantScale(v, 63)
	}
	return quantScale(v, float64(hi))
}

func quantSigned(v float64) uint32 {
	q := int(math.Round((v + 1) * 31.5))
	return uint32(max(0, min(63, q)))
}

func quantScale(v float64, limit float64) uint32 {
	q := int(math.Round(v * limit))
	return uint32(max(0, min(int(limit), q)))
}

func quantAC(v, scale float64) int {
	if scale == 0 {
		return 8
	}
	q := int(math.Round((v/scale + 1) * 7.5))
	return max(0, min(15, q))
}

func maxAbs(v []float64) float64 {
	m := 0.0
	for _, x := range v {
		m = max(m, math.Abs(x))
	}
	return m
}

// The fixed placeholder palette from DESIGN.md. Bone and near-black are the only
// ink tokens a published fill may choose between.
var (
	placeholderBone      = [3]uint8{236, 230, 218}
	placeholderNearBlack = [3]uint8{23, 24, 29}
)

// minInkContrast is DESIGN.md's unrounded WCAG threshold for artwork ink.
const minInkContrast = 4.5

// ArtworkInk derives the published fill and ink pair from one admitted opaque
// sRGB8 source colour. The source fill is kept when either token reaches 4.5:1;
// otherwise the fill moves toward near-black until bone reaches the threshold.
// Ink is always one of the two DESIGN.md tokens, never black or white.
func ArtworkInk(source [3]uint8) (fill [3]uint8, ink [3]uint8) {
	sourceLuminance := relativeLuminance(source)
	bone := contrastRatio(sourceLuminance, relativeLuminance(placeholderBone))
	nearBlack := contrastRatio(sourceLuminance, relativeLuminance(placeholderNearBlack))
	if bone >= minInkContrast || nearBlack >= minInkContrast {
		// Bone wins an exact tie.
		if bone >= nearBlack {
			return source, placeholderBone
		}
		return source, placeholderNearBlack
	}
	boneLuminance := relativeLuminance(placeholderBone)
	for k := 0; k <= 255; k++ {
		var candidate [3]uint8
		for channel := range candidate {
			candidate[channel] = uint8(
				((255-k)*int(source[channel]) + k*int(placeholderNearBlack[channel])) / 255,
			)
		}
		if contrastRatio(relativeLuminance(candidate), boneLuminance) >= minInkContrast {
			return candidate, placeholderBone
		}
	}
	// The near-black endpoint is itself 4.5:1 against bone; this is unreachable
	// for admitted channels and stays as the bounded terminal.
	return placeholderNearBlack, placeholderBone
}

// relativeLuminance is the WCAG 2.x sRGB conversion.
func relativeLuminance(colour [3]uint8) float64 {
	channel := func(value uint8) float64 {
		c := float64(value) / 255
		if c <= 0.03928 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return 0.2126*channel(colour[0]) + 0.7152*channel(colour[1]) + 0.0722*channel(colour[2])
}

// contrastRatio is the WCAG 2.x contrast between two relative luminances.
func contrastRatio(a, b float64) float64 {
	lighter, darker := a, b
	if lighter < darker {
		lighter, darker = darker, lighter
	}
	return (lighter + 0.05) / (darker + 0.05)
}
