package library

import (
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/searchtext"
)

func TestSearchKeyStatement(t *testing.T) {
	short, args := searchStatement("up", 10)
	if !strings.Contains(short, "prefix = ?1") || len(args) != 2 || args[0] != "up" {
		t.Fatalf("short statement = %q, args = %v", short, args)
	}
	long, args := searchStatement("up per", 10)
	if !strings.Contains(long, "MATCH ?1") || len(args) != 2 || args[0] != `"up per"` {
		t.Fatalf("literal statement = %q, args = %v", long, args)
	}
	if got := ftsPhrase(`a "b"`); got != `"a ""b"""` {
		t.Fatalf("phrase = %q", got)
	}
	for _, term := range []string{"a", "é", "東", "ab", "日本"} {
		if !searchtext.Short(term) {
			t.Fatalf("%q should be short", term)
		}
	}
	for _, term := range []string{"abc", "ééé", "a b"} {
		if searchtext.Short(term) {
			t.Fatalf("%q should be literal", term)
		}
	}
}
