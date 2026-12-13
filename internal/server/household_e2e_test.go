package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"path/filepath"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

func householdServer(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(t.Context(), filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	setup := auth.NewSetup(db, auth.NewHasher(), dir)
	if _, err := setup.Arm(t.Context(), "synthetic-household-setup"); err != nil {
		t.Fatal(err)
	}
	if _, err := setup.Create(t.Context(), auth.Verifier("synthetic-household-setup"), "owner", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	s, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	s.Attach(Backend{Setup: setup, SchemaVersion: 4, RestoreEpoch: 1, Version: "test", DB: db})
	s.SetState(Ready)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = s.Serve(ln) }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.Shutdown(ctx)
	})
	return "http://" + ln.Addr().String()
}

func householdClient(t *testing.T) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{Jar: jar}
}

func householdPost(t *testing.T, c *http.Client, url string, body any) (int, []byte) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

func householdLogin(t *testing.T, c *http.Client, base, user, pass string) {
	t.Helper()
	code, out := householdPost(t, c, base+"/api/v1/session", map[string]string{"username": user, "password": pass})
	if code != 201 {
		t.Fatalf("login %s = %d %s", user, code, out)
	}
}

func TestHouseholdFirstRequestHTTP(t *testing.T) {
	base := householdServer(t)
	admin := householdClient(t)
	householdLogin(t, admin, base, "owner", "correct horse battery")

	code, out := householdPost(t, admin, base+"/api/v1/users", map[string]string{
		"requestId": "create-alice-1", "username": "alice", "password": "alice-password-1", "role": "member",
	})
	if code != 201 {
		t.Fatalf("create alice = %d %s", code, out)
	}
	// Replay returns the same acceptance, still 201.
	code, out2 := householdPost(t, admin, base+"/api/v1/users", map[string]string{
		"requestId": "create-alice-1", "username": "alice", "password": "alice-password-1", "role": "member",
	})
	if code != 201 || string(out) != string(out2) {
		t.Fatalf("replay alice = %d %s (first %s)", code, out2, out)
	}
	// Member creation by the member herself is denied later; first login works.
	alice := householdClient(t)
	householdLogin(t, alice, base, "alice", "alice-password-1")
	code, out = householdPost(t, alice, base+"/api/v1/users", map[string]string{
		"requestId": "create-bob-1", "username": "bob", "password": "bob-password-111", "role": "member",
	})
	if code != 403 {
		t.Fatalf("member create bob = %d %s, want 403", code, out)
	}
	reqBody := map[string]string{
		"requestId": "alice-movie-1", "metadataId": "tmdb:603", "kind": "movie",
		"name": "The Matrix", "slotKey": "default", "scopeText": "movie",
	}
	code, out = householdPost(t, alice, base+"/api/v1/requests", reqBody)
	if code != 201 {
		t.Fatalf("create request = %d %s", code, out)
	}
	var created struct {
		ID     int64  `json:"id"`
		Status string `json:"status"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(out, &created); err != nil {
		t.Fatal(err)
	}
	if created.Status != "requested" || created.Reason != "awaiting_admin_review" {
		t.Fatalf("created = %+v", created)
	}
	resp, err := alice.Get(fmt.Sprintf("%s/api/v1/requests/%d", base, created.ID))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("alice get own = %d, want 200", resp.StatusCode)
	}
	resp, err = alice.Get(base + "/api/v1/requests")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("alice list own = %d, want 200", resp.StatusCode)
	}
}
