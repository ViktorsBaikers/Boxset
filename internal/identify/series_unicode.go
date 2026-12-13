// SPDX-License-Identifier: GPL-3.0

package identify

import (
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Multilingual numbered evidence (AC-011): the contextual dispatcher also
// reads a season-and-episode label written in another script or digit
// system. Comparison runs over a folded copy of the name only — NFC
// composition, fullwidth folding and supported digit-script folding — so
// the member's own path bytes are never rewritten, a leading ordinal is
// never stripped to invent identity, and titles are never transliterated.
// A label that names an episode without a season, or cross-script labels
// that disagree, still resolve to no claim and keep their review reason.

// digitZeroes are the zero code points of the supported digit scripts.
var digitZeroes = []rune{0x0660, 0x06F0, 0x0966, 0x09E6, 0x0ED0, 0x17E0, 0x1040}

// seriesUnicodeFold returns the comparison copy of a file name: supported
// non-ASCII digits and fullwidth forms folded to ASCII, then NFC. Marks
// and letters are otherwise untouched; nothing is transliterated.
func seriesUnicodeFold(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r >= 0xFF01 && r <= 0xFF5E:
			r -= 0xFEE0
		default:
			for _, zero := range digitZeroes {
				if r >= zero && r <= zero+9 {
					r = '0' + (r - zero)
					break
				}
			}
		}
		b.WriteRune(r)
	}
	return norm.NFC.String(b.String())
}

func digitValue(r rune) (int, bool) {
	if r >= '0' && r <= '9' {
		return int(r - '0'), true
	}
	for _, zero := range digitZeroes {
		if r >= zero && r <= zero+9 {
			return int(r - zero), true
		}
	}
	return 0, false
}

var seriesSeasonWords = map[string]bool{
	"season": true, "saison": true, "temporada": true, "staffel": true,
	"stagione": true, "sezon": true, "сезон": true, "الموسم": true,
	"موسم": true, "シーズン": true, "시즌": true,
}

var seriesEpisodeWords = map[string]bool{
	"episode": true, "épisode": true, "episodio": true, "folge": true,
	"серия": true, "серія": true, "seriya": true, "serija": true,
	"الحلقة": true, "حلقة": true, "에피소드": true,
}

func isCJKEpisodeWord(s string) bool {
	for _, w := range []string{"集", "话", "話"} {
		if strings.HasPrefix(s, w) {
			return true
		}
	}
	return false
}

type seriesWordToken struct {
	text   string
	num    int
	digits bool
}

func seriesTokens(folded string) []seriesWordToken {
	var toks []seriesWordToken
	var word []rune
	var numStr []rune
	flushWord := func() {
		if len(word) > 0 {
			toks = append(toks, seriesWordToken{text: strings.ToLower(string(word))})
			word = word[:0]
		}
	}
	flushNum := func() {
		if len(numStr) > 0 {
			n, _ := strconv.Atoi(string(numStr))
			toks = append(toks, seriesWordToken{text: string(numStr), num: n, digits: true})
			numStr = numStr[:0]
		}
	}
	for _, r := range folded {
		if _, ok := digitValue(r); ok {
			flushWord()
			if r < '0' || r > '9' {
				if v, _ := digitValue(r); v >= 0 {
					r = rune('0' + v)
				}
			}
			numStr = append(numStr, r)
			continue
		}
		if unicode.IsLetter(r) || unicode.Is(unicode.Mn, r) {
			flushNum()
			word = append(word, r)
			continue
		}
		flushWord()
		flushNum()
	}
	flushWord()
	flushNum()
	return toks
}

// episodeRun consumes consecutive episode evidence starting at j: an
// episode word plus number, or 第 plus number plus a CJK episode word.
func episodeRun(toks []seriesWordToken, j, season int) ([]SeriesEpisodeClaim, int) {
	var claims []SeriesEpisodeClaim
	for j < len(toks) {
		switch {
		case seriesEpisodeWords[toks[j].text] && j+1 < len(toks) && toks[j+1].digits:
			claims = append(claims, SeriesEpisodeClaim{Season: season, Number: toks[j+1].num})
			j += 2
		case toks[j].text == "第" && j+2 < len(toks) && toks[j+1].digits && isCJKEpisodeWord(toks[j+2].text):
			claims = append(claims, SeriesEpisodeClaim{Season: season, Number: toks[j+1].num})
			j += 3
		default:
			return claims, j
		}
	}
	return claims, j
}

// seriesUnicodeClaims scans the folded copy for word-form season/episode
// labels (including postposed and CJK-compact forms) and reports whether
// an episode-only or season-only label was seen without its partner.
func seriesUnicodeClaims(folded string) (claims []SeriesEpisodeClaim, episodeOnly, seasonOnly bool) {
	claims = append(claims, cjkCompactClaims(folded)...)
	toks := seriesTokens(folded)
	for i := 0; i < len(toks); {
		switch {
		case seriesSeasonWords[toks[i].text] && i+1 < len(toks) && toks[i+1].digits:
			season := toks[i+1].num
			run, next := episodeRun(toks, i+2, season)
			if len(run) > 0 {
				claims = append(claims, run...)
				i = next
				continue
			}
			seasonOnly = true
			i += 2
		case toks[i].digits && i+3 < len(toks) && seriesSeasonWords[toks[i+1].text] && toks[i+2].digits && seriesEpisodeWords[toks[i+3].text] && (i == 0 || (!toks[i-1].digits && toks[i-1].text != "e" && !seriesEpisodeWords[toks[i-1].text])):
			claims = append(claims, SeriesEpisodeClaim{Season: toks[i].num, Number: toks[i+2].num})
			i += 4
		case seriesEpisodeWords[toks[i].text] && i+1 < len(toks) && toks[i+1].digits:
			episodeOnly = true
			i += 2
		case toks[i].text == "第" && i+2 < len(toks) && toks[i+1].digits && isCJKEpisodeWord(toks[i+2].text):
			episodeOnly = true
			i += 3
		default:
			i++
		}
	}
	return claims, episodeOnly, seasonOnly
}

// cjkCompactClaims reads 第<season>季/期第<episode>集/话/話 from the folded copy.
func cjkCompactClaims(folded string) []SeriesEpisodeClaim {
	runes := []rune(folded)
	var claims []SeriesEpisodeClaim
	for i := 0; i < len(runes); i++ {
		if runes[i] != '第' {
			continue
		}
		season, j, ok1 := readDigits(runes, i+1)
		if !ok1 || j >= len(runes) || (runes[j] != '季' && runes[j] != '期') {
			continue
		}
		j++
		if j >= len(runes) || runes[j] != '第' {
			continue
		}
		number, k, ok2 := readDigits(runes, j+1)
		if !ok2 || k >= len(runes) || !isCJKEpisodeWord(string(runes[k])) {
			continue
		}
		claims = append(claims, SeriesEpisodeClaim{Season: season, Number: number})
		i = k
	}
	return claims
}

func readDigits(runes []rune, i int) (int, int, bool) {
	start := i
	n := 0
	for i < len(runes) {
		v, ok := digitValue(runes[i])
		if !ok {
			break
		}
		n = n*10 + v
		i++
	}
	if i == start || i-start > 3 {
		return 0, i, false
	}
	return n, i, true
}
