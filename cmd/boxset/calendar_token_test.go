package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCalendarTokenFile(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "feed.token")
	var stdout, stderr bytes.Buffer
	if code := calendarToken([]string{"--output", out}, &stdout, &stderr); code != 0 {
		t.Fatalf("code = %d stderr=%s", code, stderr.String())
	}
	body, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	token := strings.TrimSpace(string(body))
	if len(token) != 64 {
		t.Fatalf("token length = %d", len(token))
	}
	for _, c := range []byte(token) {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			t.Fatalf("token not lowerhex: %q", token)
		}
	}
	if strings.Contains(stdout.String(), token) {
		t.Fatal("token printed to stdout")
	}
	info, err := os.Stat(out)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("token file mode = %o, want owner-only", info.Mode().Perm())
	}
	// Exclusive: a second run refuses and leaves the first token untouched.
	var out2, err2 bytes.Buffer
	if code := calendarToken([]string{"--output", out}, &out2, &err2); code == 0 {
		t.Fatal("second write to existing token file succeeded")
	}
	again, _ := os.ReadFile(out)
	if string(again) != string(body) {
		t.Fatal("existing token file was overwritten")
	}
	// Relative paths refuse.
	var out3, err3 bytes.Buffer
	if code := calendarToken([]string{"--output", "relative.token"}, &out3, &err3); code == 0 {
		t.Fatal("relative output admitted")
	}
}
