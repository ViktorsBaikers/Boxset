package server

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/library"
)

// TestEverydayB005 drives the credential feed over the real HTTP
// surface: an empty-store preview fingerprints, the created feed's
// relative path carries no credential, a wrong delivery token is
// refused, and revocation succeeds through the same surface.
func TestEverydayB005(t *testing.T) {
	ts := everydayLibraryServer(t)
	defer ts.Close()

	call := func(method, path string, body any) (int, map[string]any, []byte) {
		t.Helper()
		var rdr io.Reader
		if body != nil {
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			rdr = strings.NewReader(string(raw))
		}
		req, err := http.NewRequest(method, ts.URL+path, rdr)
		if err != nil {
			t.Fatal(err)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, _ := io.ReadAll(resp.Body)
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return resp.StatusCode, out, raw
	}

	scope := library.FeedScope{Language: "en"}
	options := library.DefaultFeedOptions("Europe/Berlin")
	token := strings.Repeat("a", 64)

	var feedID string
	t.Run("feed_current_scope", func(t *testing.T) {
		now := time.Now().UTC()
		status, preview, raw := call(http.MethodPost, "/api/v1/calendar/feed-previews", map[string]any{
			"query": scope, "options": options,
			"from": now.AddDate(0, 0, -1).Format("2006-01-02"), "to": now.AddDate(0, 0, 7).Format("2006-01-02"),
		})
		if status != http.StatusOK {
			t.Fatalf("preview status = %d body=%s", status, raw)
		}
		fp, _ := preview["scopeRevision"].(string)
		if len(fp) != 64 {
			t.Fatalf("preview fingerprint = %q, want 64 hex: %s", fp, raw)
		}
		if preview["included"] != float64(0) || preview["unknown"] != float64(0) {
			t.Fatalf("preview counts = %v/%v, want 0/0", preview["included"], preview["unknown"])
		}

		status, created, raw := call(http.MethodPost, "/api/v1/calendar/feeds", map[string]any{
			"requestId": "b005-create", "label": "Mine", "token": token,
			"query": scope, "options": options, "expectedScopeRevision": fp,
		})
		if status != http.StatusCreated {
			t.Fatalf("create status = %d body=%s", status, raw)
		}
		feedID, _ = created["id"].(string)
		if feedID == "" || strings.Contains(feedID, token) {
			t.Fatalf("created feed id = %q: %s", feedID, raw)
		}
		if path, _ := created["relativePath"].(string); strings.Contains(path, token) {
			t.Fatalf("relative path carries credential: %q", path)
		}

		status, _, _ = call(http.MethodGet, "/api/v1/calendar/feeds/"+feedID+"/events.ics?token="+strings.Repeat("b", 64), nil)
		if status != http.StatusUnauthorized {
			t.Fatalf("wrong-token delivery status = %d, want 401", status)
		}
	})

	t.Run("feed_revoked_stops_delivery", func(t *testing.T) {
		status, _, raw := call(http.MethodDelete, "/api/v1/calendar/feeds/"+feedID, map[string]any{
			"requestId": "b005-revoke", "expectedRevision": "1",
		})
		if status >= 300 {
			t.Fatalf("revoke status = %d body=%s", status, raw)
		}
		status, _, _ = call(http.MethodGet, "/api/v1/calendar/feeds/"+feedID+"/events.ics?token="+token, nil)
		if status != http.StatusUnauthorized {
			t.Fatalf("revoked delivery status = %d, want 401", status)
		}
	})
}
