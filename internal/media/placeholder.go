package media

import "math"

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
