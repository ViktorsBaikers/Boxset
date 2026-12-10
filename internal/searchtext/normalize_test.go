package searchtext

import (
	"errors"
	"strings"
	"testing"
)

func TestSearchTextNormalize(t *testing.T) {
	valid := []struct {
		name, in, want string
	}{
		{"outer unicode space", "\u2003  Alpha  \u00a0", "alpha"},
		{"composed and decomposed agree", "Cafe\u0301", "caf\u00e9"},
		{"internal space kept", "Alpha  Bravo", "alpha  bravo"},
		{"underscore and hyphen kept", "Spider_Man-Noir", "spider_man-noir"},
		{"diacritics kept", "Ünïcøde", "ünïcøde"},
		{"sharp s not folded", "Straße", "straße"},
		{"dotless i distinct", "ı", "ı"},
		{"turkish capital i", "I", "i"},
		{"cjk literal", "東京物語", "東京物語"},
		{"operator text literal", `a OR b "c"*`, `a or b "c"*`},
	}
	for _, c := range valid {
		t.Run(c.name, func(t *testing.T) {
			got, err := Normalize(c.in)
			if err != nil || got != c.want {
				t.Fatalf("Normalize(%q) = %q, %v; want %q", c.in, got, err, c.want)
			}
		})
	}
	for _, in := range []string{"bad\x00text", "bad\x01text", string([]byte{0xff, 0xfe})} {
		if _, err := Normalize(in); !errors.Is(err, ErrInvalid) {
			t.Fatalf("Normalize(%q) = %v, want ErrInvalid", in, err)
		}
	}
	if _, err := Normalize(strings.Repeat("é", MaxSourceBytes/2+1)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("over-bound source = %v, want ErrInvalid", err)
	}
}

func TestSearchTextNormalizeQuery(t *testing.T) {
	if got, err := NormalizeQuery("  Up  "); err != nil || got != "up" {
		t.Fatalf("NormalizeQuery = %q, %v", got, err)
	}
	if !Short("up") || !Short("東") || Short("up!") {
		t.Fatal("short classification is not by codepoint count")
	}
	for _, in := range []string{"", "   ", strings.Repeat("x", MaxQueryBytes+1), strings.Repeat("é", MaxQueryBytes/2+1), "a\x00b", "a\x01b", "\xff"} {
		if _, err := NormalizeQuery(in); !errors.Is(err, ErrInvalid) {
			t.Fatalf("NormalizeQuery(%q) = %v, want ErrInvalid", in, err)
		}
	}
}
