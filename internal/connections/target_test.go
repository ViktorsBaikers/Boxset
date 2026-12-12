package connections

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

type targetCase struct {
	Name       string `json:"name"`
	URL        string `json:"url"`
	Private    bool   `json:"private"`
	Pin        string `json:"pin"`
	WantURL    string `json:"wantURL"`
	WantHost   string `json:"wantHost"`
	WantPort   int    `json:"wantPort"`
	WantPin    string `json:"wantPin"`
	WantReason string `json:"wantReason"`
}

// TestConnectionTargetRefusesUnsafe proves the save-time target rules:
// only HTTP(S) without userinfo, no loopback/private/metadata destination
// unless the owner explicitly marks the exact origin private, no
// forbidden host, and a pin that is exactly a SHA-256 hex digest.
func TestConnectionTargetRefusesUnsafe(t *testing.T) {
	raw, err := os.ReadFile("testdata/connections.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []targetCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("no fixture cases")
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			target, err := Validate(tc.URL, tc.Private, tc.Pin, nil)
			if tc.WantReason != "" {
				reason, ok := IsRefusal(err)
				if !ok || reason != tc.WantReason {
					t.Fatalf("Validate(%q) err = %v, want refusal %s", tc.URL, err, tc.WantReason)
				}
				return
			}
			if err != nil {
				t.Fatalf("Validate(%q): %v", tc.URL, err)
			}
			if target.URL != tc.WantURL || target.Origin.Host != tc.WantHost || target.Origin.Port != tc.WantPort {
				t.Fatalf("target = %+v, want url %q host %q port %d", target, tc.WantURL, tc.WantHost, tc.WantPort)
			}
			if tc.WantPin != "" && target.Pin != tc.WantPin {
				t.Fatalf("pin = %q, want %q", target.Pin, tc.WantPin)
			}
		})
	}
	t.Run("a forbidden host and its subdomains are refused", func(t *testing.T) {
		sum := sha256.Sum256([]byte("example.com"))
		forbidden := []string{hex.EncodeToString(sum[:])}
		for _, rawURL := range []string{"https://example.com/hook", "https://hooks.example.com/hook"} {
			if _, err := Validate(rawURL, false, "", forbidden); err == nil {
				t.Fatalf("Validate(%q) succeeded, want host_forbidden", rawURL)
			} else if reason, _ := IsRefusal(err); reason != ReasonHostForbidden {
				t.Fatalf("Validate(%q) reason = %s, want %s", rawURL, reason, ReasonHostForbidden)
			}
		}
		if _, err := Validate("https://other.example.org/hook", false, "", forbidden); err != nil {
			t.Fatalf("Validate(other host): %v", err)
		}
	})
}
