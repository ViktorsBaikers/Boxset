package server

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// TestEverydayA009 proves the palette's current search results and the
// persistent shortcut ownership journey over the real HTTP surface:
// absent GET fabricates nothing, the first patch creates revision 1,
// replay after a later edit returns the original result while the current
// GET keeps the later state, and collision/invalid chords refuse.
func TestEverydayA009(t *testing.T) {
	t.Run("palette_current_results", func(t *testing.T) {
		ts := libraryServer(t, func(db *store.DB, l *library.Library) {
			id, err := l.AddLibrary(t.Context(), library.LibrarySpec{
				Name:     "Movies",
				Defaults: library.LibraryDefaults{NamingLanguage: "en", SearchLanguage: "en", Profile: "HD-1080p"},
				Template: []library.TemplateSlot{{Key: "movie", Primary: true}},
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := l.AddMembership(t.Context(), library.MembershipRequest{
				LibraryID: id, MetadataID: "tmdb:401", Kind: "movie", Name: "Up Front",
			}); err != nil {
				t.Fatal(err)
			}
		})
		defer ts.Close()
		resp, err := ts.Client().Get(ts.URL + "/api/v1/search?q=up&language=en")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("search status = %d body=%s", resp.StatusCode, body)
		}
		var page struct {
			Items []struct {
				Kind  string `json:"kind"`
				Label string `json:"label"`
			} `json:"items"`
			Kinds []struct {
				Kind  string `json:"kind"`
				State string `json:"state"`
			} `json:"kinds"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			t.Fatal(err)
		}
		foundTitle, foundAction := false, false
		for _, it := range page.Items {
			if it.Kind == "title" && it.Label == "Up Front" {
				foundTitle = true
			}
		}
		for _, k := range page.Kinds {
			if k.Kind == "action" && k.State == "ready" {
				foundAction = true
			}
		}
		if !foundTitle || !foundAction {
			t.Fatalf("palette results missing title/action: %s", body)
		}
	})

	t.Run("shortcut_ownership", func(t *testing.T) {
		var dbHandle *store.DB
		ts := libraryServer(t, func(db *store.DB, l *library.Library) {
			dbHandle = db
		})
		defer ts.Close()

		call := func(method, path, body string) (int, map[string]any) {
			t.Helper()
			var rdr io.Reader
			if body != "" {
				rdr = strings.NewReader(body)
			}
			req, err := http.NewRequest(method, ts.URL+path, rdr)
			if err != nil {
				t.Fatal(err)
			}
			if body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			resp, err := ts.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			raw, _ := io.ReadAll(resp.Body)
			var out map[string]any
			if len(raw) > 0 {
				_ = json.Unmarshal(raw, &out)
			}
			return resp.StatusCode, out
		}

		// Absent GET fabricates nothing.
		code, pref := call(http.MethodGet, "/api/v1/preferences/everyday", "")
		if code != http.StatusOK || pref["state"] != "absent" || pref["revision"] != nil || pref["shortcuts"] != nil {
			t.Fatalf("absent GET = %d %v", code, pref)
		}
		var rows int64
		if err := dbHandle.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRow(`SELECT COUNT(*) FROM everyday_preference`).Scan(&rows)
		}); err != nil {
			t.Fatal(err)
		}
		if rows != 0 {
			t.Fatalf("GET created %d preference rows, want 0", rows)
		}

		first := `{"requestId":"a009-first","expectedRevision":null,"shortcuts":{"singleKeyEnabled":true,"bindings":[{"command":"library","key":"l","modifiers":[],"enabled":true}]}}`
		code, pref = call(http.MethodPatch, "/api/v1/preferences/everyday", first)
		sc, _ := pref["shortcuts"].(map[string]any)
		if code != http.StatusOK || pref["revision"] != "1" || sc == nil || sc["revision"] != "1" || sc["singleKeyEnabled"] != true {
			t.Fatalf("first patch = %d %v", code, pref)
		}
		// Later edit at revision 1 disables single-key mode.
		later := `{"requestId":"a009-later","expectedRevision":"1","shortcuts":{"singleKeyEnabled":false,"bindings":[{"command":"library","key":"l","modifiers":[],"enabled":true}]}}`
		code, pref = call(http.MethodPatch, "/api/v1/preferences/everyday", later)
		if code != http.StatusOK || pref["revision"] != "2" {
			t.Fatalf("later patch = %d %v", code, pref)
		}
		// Replay of the original request returns revision 1; current GET
		// keeps revision 2 with single-key mode off.
		code, pref = call(http.MethodPatch, "/api/v1/preferences/everyday", first)
		sc, _ = pref["shortcuts"].(map[string]any)
		if code != http.StatusOK || pref["revision"] != "1" || sc == nil || sc["singleKeyEnabled"] != true {
			t.Fatalf("replay = %d %v, want original revision 1", code, pref)
		}
		code, pref = call(http.MethodGet, "/api/v1/preferences/everyday", "")
		sc, _ = pref["shortcuts"].(map[string]any)
		if code != http.StatusOK || pref["revision"] != "2" || sc == nil || sc["singleKeyEnabled"] != false {
			t.Fatalf("current after replay = %d %v, want revision 2 single-key off", code, pref)
		}
		// Collision and unknown command refuse 422; stale revision 409.
		collide := `{"requestId":"a009-collide","expectedRevision":"2","shortcuts":{"singleKeyEnabled":true,"bindings":[{"command":"library","key":"x","modifiers":[],"enabled":true},{"command":"search","key":"x","modifiers":[],"enabled":true}]}}`
		if code, _ := call(http.MethodPatch, "/api/v1/preferences/everyday", collide); code != http.StatusUnprocessableEntity {
			t.Fatalf("collision status = %d, want 422", code)
		}
		unknown := `{"requestId":"a009-unknown","expectedRevision":"2","shortcuts":{"singleKeyEnabled":true,"bindings":[{"command":"nope","key":"x","modifiers":[],"enabled":true}]}}`
		if code, _ := call(http.MethodPatch, "/api/v1/preferences/everyday", unknown); code != http.StatusUnprocessableEntity {
			t.Fatalf("unknown command status = %d, want 422", code)
		}
		stale := `{"requestId":"a009-stale","expectedRevision":"1","displayLanguage":"de"}`
		if code, _ := call(http.MethodPatch, "/api/v1/preferences/everyday", stale); code != http.StatusConflict {
			t.Fatalf("stale status = %d, want 409", code)
		}
		// Refusals changed nothing.
		code, pref = call(http.MethodGet, "/api/v1/preferences/everyday", "")
		if code != http.StatusOK || pref["revision"] != "2" {
			t.Fatalf("current after refusals = %d %v, want revision 2", code, pref)
		}
	})
}
