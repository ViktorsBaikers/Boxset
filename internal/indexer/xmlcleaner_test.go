package indexer

import (
	"errors"
	"strings"
	"testing"
)

func TestM06XmlCleaner(t *testing.T) {
	if _, err := CleanFeedXML("<!DOCTYPE rss [<!ENTITY x 'y'>]><rss/>"); !errors.Is(err, ErrFeedXMLDoctype) {
		t.Fatalf("doctype err = %v", err)
	}
	if _, err := CleanFeedXML("<!doctype rss><rss/>"); !errors.Is(err, ErrFeedXMLDoctype) {
		t.Fatalf("lowercase doctype err = %v", err)
	}
	if _, err := CleanFeedXML(strings.Repeat("x", MaxFeedXMLBytes+1)); !errors.Is(err, ErrFeedXMLTooLarge) {
		t.Fatalf("oversize err = %v", err)
	}
	out, err := CleanFeedXML("<rss>\x00\x01<item>a\x7fb</item></rss>")
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(out, "\x00\x01") || !strings.Contains(out, "<item>") {
		t.Fatalf("cleaned = %q", out)
	}
}
