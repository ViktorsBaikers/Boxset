package media

import (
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
