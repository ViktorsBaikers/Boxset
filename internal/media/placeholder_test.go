package media

import (
	"encoding/base64"
	"image"
	"image/color"
	"math"
	"testing"
)

// oracleLuminance is an independent WCAG 2.x conversion; the test never calls
// the production helper.
func oracleLuminance(colour [3]uint8) float64 {
	convert := func(value uint8) float64 {
		c := float64(value) / 255
		if c <= 0.03928 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return 0.2126*convert(colour[0]) + 0.7152*convert(colour[1]) + 0.0722*convert(colour[2])
}

func oracleContrast(a, b float64) float64 {
	if a < b {
		a, b = b, a
	}
	return (a + 0.05) / (b + 0.05)
}

var (
	oracleBone      = [3]uint8{236, 230, 218}
	oracleNearBlack = [3]uint8{23, 24, 29}
)

// oracleInk replays the DESIGN.md rule independently of the production body.
func oracleInk(source [3]uint8) (fill, ink [3]uint8) {
	bone := oracleContrast(oracleLuminance(source), oracleLuminance(oracleBone))
	nearBlack := oracleContrast(oracleLuminance(source), oracleLuminance(oracleNearBlack))
	if bone >= 4.5 || nearBlack >= 4.5 {
		if bone >= nearBlack {
			return source, oracleBone
		}
		return source, oracleNearBlack
	}
	for k := 0; k <= 255; k++ {
		for channel := range source {
			fill[channel] = uint8(((255-k)*int(source[channel]) + k*int(oracleNearBlack[channel])) / 255)
		}
		if oracleContrast(oracleLuminance(fill), oracleLuminance(oracleBone)) >= 4.5 {
			return fill, oracleBone
		}
	}
	return oracleNearBlack, oracleBone
}

func TestArtworkPlaceholder(t *testing.T) {
	cases := []struct {
		name   string
		source [3]uint8
	}{
		{"design dark", [3]uint8{23, 24, 29}},
		{"design bone", [3]uint8{236, 230, 218}},
		{"black", [3]uint8{0, 0, 0}},
		{"white", [3]uint8{255, 255, 255}},
		{"hostile mid", [3]uint8{120, 120, 120}},
		{"rounded-threshold", [3]uint8{128, 128, 128}},
		{"near-threshold", [3]uint8{104, 104, 104}},
		{"saturated", [3]uint8{180, 40, 90}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			fill, ink := ArtworkInk(test.source)
			wantFill, wantInk := oracleInk(test.source)
			if fill != wantFill || ink != wantInk {
				t.Fatalf("ArtworkInk(%v) = %v/%v, want %v/%v", test.source, fill, ink, wantFill, wantInk)
			}
			if ink != oracleBone && ink != oracleNearBlack {
				t.Fatalf("ink %v is neither DESIGN token", ink)
			}
			if ink == [3]uint8{0, 0, 0} || ink == [3]uint8{255, 255, 255} {
				t.Fatalf("ink %v is a black/white mutant", ink)
			}
			if contrast := oracleContrast(oracleLuminance(fill), oracleLuminance(ink)); contrast < 4.5 {
				t.Fatalf("fill %v on ink %v = %.4f, want at least 4.5", fill, ink, contrast)
			}
			adjusted := fill != test.source
			wantAdjusted := wantFill != test.source
			if adjusted != wantAdjusted {
				t.Fatalf("adjustment = %v, want %v", adjusted, wantAdjusted)
			}
			if !adjusted && (oracleContrast(oracleLuminance(test.source), oracleLuminance(oracleBone)) < 4.5 &&
				oracleContrast(oracleLuminance(test.source), oracleLuminance(oracleNearBlack)) < 4.5) {
				t.Fatal("a hostile fill was kept without adjustment")
			}
			// The unrounded threshold matters: 128 gray is 4.4878 against
			// near-black, so a body that rounds the ratio would keep it.
			if test.name == "rounded-threshold" {
				if !adjusted {
					t.Fatal("a rounded 4.5 threshold kept a 4.4878 fill")
				}
				if ink != oracleBone {
					t.Fatalf("rounded-threshold ink = %v, want bone", ink)
				}
			}
		})
	}
	// An exact token candidate is stable: the adjusted fill itself reaches the
	// threshold against bone, so repeating the derivation cannot drift.
	fill, ink := ArtworkInk([3]uint8{128, 128, 128})
	fillAgain, inkAgain := ArtworkInk(fill)
	if fillAgain != fill || inkAgain != ink {
		t.Fatalf("repeat derivation drifted: %v/%v then %v/%v", fill, ink, fillAgain, inkAgain)
	}
}

// decodeThumbHashForTest mirrors the shipped TS decoder's reconstruction
// (web/src/lib/media/thumbhash.ts) so encoder output is proved against
// the consumer's own math, channel by channel.
func decodeThumbHashForTest(hash []byte) (w, h int, rgba [][4]uint8) {
	header24 := uint32(hash[0]) | uint32(hash[1])<<8 | uint32(hash[2])<<16
	header16 := uint32(hash[3]) | uint32(hash[4])<<8
	hasAlpha := header24>>23&1 == 1
	isLandscape := header16>>15 == 1
	lx := max(3, cond(isLandscape, cond(hasAlpha, 5, 7), int(header16&7)))
	ly := max(3, cond(isLandscape, int(header16&7), cond(hasAlpha, 5, 7)))
	acStart := 5
	if hasAlpha {
		acStart = 6
	}
	lDC := float64(header24&63) / 63
	pDC := float64((header24>>6)&63)/31.5 - 1
	qDC := float64((header24>>12)&63)/31.5 - 1
	lScale := float64((header24>>18)&31) / 31
	pScale := float64((header16>>3)&63) / 63
	qScale := float64((header16>>9)&63) / 63
	aDC, aScale := 1.0, 0.0
	if hasAlpha {
		aDC = float64(hash[5]&15) / 15
		aScale = float64(hash[5]>>4) / 15
	}
	idx := 0
	decodeChannel := func(nx, ny int, scale float64) []float64 {
		var ac []float64
		for cy := range ny {
			for cx := 0; cx*ny < nx*(ny-cy); cx++ {
				if cy == 0 && cx == 0 {
					continue
				}
				b := hash[acStart+(idx>>1)]
				ac = append(ac, (float64((b>>((idx&1)<<2))&15)/7.5-1)*scale)
				idx++
			}
		}
		return ac
	}
	lAC := decodeChannel(lx, ly, lScale)
	pAC := decodeChannel(3, 3, pScale*1.25)
	qAC := decodeChannel(3, 3, qScale*1.25)
	var aAC []float64
	if hasAlpha {
		aAC = decodeChannel(5, 5, aScale)
	}
	ratio := float64(lx) / float64(ly)
	if ratio > 1 {
		w, h = 32, int(math.Round(32/ratio))
	} else {
		w, h = int(math.Round(32*ratio)), 32
	}
	rgba = make([][4]uint8, w*h)
	for y := range h {
		for x := range w {
			l, p, q, a := lDC, pDC, qDC, aDC
			fx := make([]float64, max(lx, 5))
			fy := make([]float64, max(ly, 5))
			for cx := range fx {
				fx[cx] = math.Cos(math.Pi / float64(w) * (float64(x) + 0.5) * float64(cx))
			}
			for cy := range fy {
				fy[cy] = math.Cos(math.Pi / float64(h) * (float64(y) + 0.5) * float64(cy))
			}
			for cy, j := 0, 0; cy < ly; cy++ {
				for cx := 0; cx*ly < lx*(ly-cy); cx++ {
					if cy == 0 && cx == 0 {
						continue
					}
					l += lAC[j] * fx[cx] * fy[cy] * 2
					j++
				}
			}
			for cy, j := 0, 0; cy < 3; cy++ {
				for cx := 0; cx < 3-cy; cx++ {
					if cy == 0 && cx == 0 {
						continue
					}
					f := fx[cx] * fy[cy] * 2
					p += pAC[j] * f
					q += qAC[j] * f
					j++
				}
			}
			if hasAlpha {
				for cy, j := 0, 0; cy < 5; cy++ {
					for cx := 0; cx < 5-cy; cx++ {
						if cy == 0 && cx == 0 {
							continue
						}
						a += aAC[j] * fx[cx] * fy[cy] * 2
						j++
					}
				}
			}
			b := l - (2.0/3.0)*p
			r := (3*l - b + q) / 2
			g := r - q
			clamp := func(v float64) uint8 { return uint8(math.Round(255 * max(0, min(1, v)))) }
			rgba[y*w+x] = [4]uint8{clamp(r), clamp(g), clamp(b), clamp(a)}
		}
	}
	return w, h, rgba
}

func cond(b bool, x, y int) int {
	if b {
		return x
	}
	return y
}

// TestArtworkThumbHashEncode proves the Go encoder round-trips through
// the shipped decoder's math: solid colours reconstruct exactly, a
// two-colour gradient reconstructs within quantisation tolerance, and
// descriptor evidence pairs the hash with a ≥4.5:1 ink derivation.
func TestArtworkThumbHashEncode(t *testing.T) {
	solid := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := range 8 {
		for x := range 8 {
			solid.SetRGBA(x, y, color.RGBA{R: 200, G: 40, B: 90, A: 255})
		}
	}
	ev := EvidenceForImage(solid)
	if ev.ThumbHash == "" {
		t.Fatal("empty thumbhash for a solid image")
	}
	raw, err := base64.StdEncoding.DecodeString(ev.ThumbHash)
	if err != nil {
		t.Fatal(err)
	}
	w, h, rgba := decodeThumbHashForTest(raw)
	if w == 0 || h == 0 {
		t.Fatalf("decoded dims %dx%d", w, h)
	}
	for i, p := range rgba {
		if absDiff(int(p[0]), 200) > 4 || absDiff(int(p[1]), 40) > 4 || absDiff(int(p[2]), 90) > 4 || p[3] != 255 {
			t.Fatalf("pixel %d = %v, want ≈(200,40,90,255)", i, p)
		}
	}
	if contrastRatio(relativeLuminance(ev.Fill), relativeLuminance(ev.Ink)) < minInkContrast {
		t.Fatalf("evidence ink contrast below 4.5: fill %v ink %v", ev.Fill, ev.Ink)
	}

	grad := image.NewRGBA(image.Rect(0, 0, 16, 8))
	for y := range 8 {
		for x := range 16 {
			if x < 8 {
				grad.SetRGBA(x, y, color.RGBA{R: 255, A: 255})
			} else {
				grad.SetRGBA(x, y, color.RGBA{B: 255, A: 255})
			}
		}
	}
	ev2 := EvidenceForImage(grad)
	if ev2.ThumbHash != "FfYC9Kh4eWePh4h3iIiPiPiIeA==" {
		t.Fatalf("gradient thumbhash = %q, want frozen TS literal FfYC9Kh4eWePh4h3iIiPiPiIeA==", ev2.ThumbHash)
	}
	raw2, err := base64.StdEncoding.DecodeString(ev2.ThumbHash)
	if err != nil {
		t.Fatal(err)
	}
	dw, dh, rgba2 := decodeThumbHashForTest(raw2)
	// Left edge ≈ red, right edge ≈ blue (DCT ringing at the seam is
	// quantisation, not invention).
	left := rgba2[(dh/2)*dw]
	right := rgba2[(dh/2)*dw+dw-1]
	if int(left[0]) < 180 || int(left[2]) > 90 {
		t.Fatalf("gradient left = %v, want red-dominant", left)
	}
	if int(right[2]) < 180 || int(right[0]) > 90 {
		t.Fatalf("gradient right = %v, want blue-dominant", right)
	}
}

func absDiff(a, b int) int {
	if a < b {
		return b - a
	}
	return a - b
}
