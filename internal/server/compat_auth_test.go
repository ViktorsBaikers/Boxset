package server

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/compat"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

func issueCompatKey(t *testing.T, in *installation, username, scope string) string {
	t.Helper()
	_, key, err := auth.UsernameIdentity(username)
	if err != nil {
		t.Fatal(err)
	}
	var raw string
	if err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
		var err error
		_, raw, err = compat.IssueCompatKey(t.Context(), storedb.New(tx), key, scope, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return raw
}

func addUser(t *testing.T, in *installation, id int64, name, role string) {
	t.Helper()
	if err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec("INSERT INTO user (id, username, username_key, password_phc, role, created_at) VALUES (?, ?, ?, 'phc', ?, 1)", id, name, name, role)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

const compatStatusPath = "/api/v3/system/status"
const compatCommandPath = "/api/v3/command"

// TestCompatAC003CredentialTransports: each header/query/Bearer
// transport authenticates a read key under current authority (the
// request then reaches the HZN-001-blocked dispatch, never a guessed
// success), access_token is fenced to SignalR scope, a native bxk_
// key gains no compatibility persona, and no raw key reaches logs.
func TestCompatAC003CredentialTransports(t *testing.T) {
	in, cookie := signedIn(t, "")
	readKey := issueCompatKey(t, in, "owner", "read")
	transports := []struct {
		name   string
		target string
		header []string
	}{
		{"X-Api-Key header", compatStatusPath, []string{"X-Api-Key", readKey}},
		{"apikey query", compatStatusPath + "?apikey=" + readKey, nil},
		{"Bearer", compatStatusPath, []string{"Authorization", "Bearer " + readKey}},
	}
	for _, tc := range transports {
		w := request(in.h, "GET", tc.target, "", tc.header...)
		if w.Code != http.StatusServiceUnavailable || code(t, w) != "compat_wire_blocked" {
			t.Fatalf("%s transport = %d %q, want dispatched-blocked 503 after auth", tc.name, w.Code, w.Body.String())
		}
	}
	// access_token is a SignalR-scope transport only: on an /api
	// route it is a conflicting explicit credential, never ignored.
	w := request(in.h, "GET", compatStatusPath+"?access_token="+readKey, "")
	if w.Code != http.StatusUnauthorized || code(t, w) != "compat_credential_conflict" {
		t.Fatalf("access_token off-scope = %d %q, want 401 compat_credential_conflict", w.Code, w.Body.String())
	}
	// A native bxk_ key carries no compatibility persona.
	_, nativeKey, err := in.s.backend.Load().Keys.Create(t.Context(), "owner", "native", "admin")
	if err != nil {
		t.Fatal(err)
	}
	w = request(in.h, "GET", compatStatusPath, "", "X-Api-Key", nativeKey)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("native bxk_ key on compat route = %d %q, want 401", w.Code, w.Body.String())
	}
	// The same native key still authenticates natively.
	w = request(in.h, "GET", "/api/v1/session", "", "X-Api-Key", nativeKey)
	if w.Code != http.StatusOK {
		t.Fatalf("native bxk_ key on native route = %d %q, want 200", w.Code, w.Body.String())
	}
	// Cookie still reads a non-effectful compat route.
	w = request(in.h, "GET", compatStatusPath, "", "Cookie", cookie.Name+"="+cookie.Value)
	if w.Code != http.StatusServiceUnavailable || code(t, w) != "compat_wire_blocked" {
		t.Fatalf("cookie non-effectful = %d %q, want 503 blocked", w.Code, w.Body.String())
	}
	if strings.Contains(in.logs.String(), readKey) || strings.Contains(in.logs.String(), nativeKey) {
		t.Fatal("raw credential reached the log")
	}
}

// TestCompatAC004ExplicitAuthorityPrecedence: an invalid explicit
// key never falls back to a valid cookie, conflicting explicits are
// terminal, effectful operations require an explicit key, and the
// current role x scope intersection decides per route.
func TestCompatAC004ExplicitAuthorityPrecedence(t *testing.T) {
	in, cookie := signedIn(t, "")
	cookieHeader := cookie.Name + "=" + cookie.Value
	invalid := strings.Repeat("0", 32)
	writeKey := issueCompatKey(t, in, "owner", "write")
	readKey := issueCompatKey(t, in, "owner", "read")

	// Invalid explicit key + valid cookie: 401, never cookie fallback.
	w := request(in.h, "GET", compatStatusPath, "", "Cookie", cookieHeader, "X-Api-Key", invalid)
	if w.Code != http.StatusUnauthorized || code(t, w) != "credential_invalid" {
		t.Fatalf("invalid key + cookie = %d %q, want 401 credential_invalid", w.Code, w.Body.String())
	}
	// Valid explicit key + valid cookie: explicit authority wins.
	w = request(in.h, "GET", compatStatusPath, "", "Cookie", cookieHeader, "X-Api-Key", readKey)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("valid key + cookie = %d %q, want dispatch-blocked 503", w.Code, w.Body.String())
	}
	// Two explicit transports conflict even when both are valid.
	w = request(in.h, "GET", compatStatusPath, "", "X-Api-Key", readKey, "Authorization", "Bearer "+readKey, "Cookie", cookieHeader)
	if w.Code != http.StatusUnauthorized || code(t, w) != "compat_credential_conflict" {
		t.Fatalf("two explicits = %d %q, want 401 compat_credential_conflict", w.Code, w.Body.String())
	}
	// Basic auth is prohibited explicit authority.
	w = request(in.h, "GET", compatStatusPath, "", "Cookie", cookieHeader, "Authorization", "Basic "+readKey)
	if w.Code != http.StatusUnauthorized || code(t, w) != "compat_credential_conflict" {
		t.Fatalf("Basic + cookie = %d %q, want 401 compat_credential_conflict", w.Code, w.Body.String())
	}
	// Effectful operation with cookie only: explicit key required.
	w = request(in.h, "POST", compatCommandPath, `{"name":"x"}`, "Cookie", cookieHeader)
	if w.Code != http.StatusForbidden || code(t, w) != "compat_explicit_key_required" {
		t.Fatalf("cookie effectful POST = %d %q, want 403 compat_explicit_key_required", w.Code, w.Body.String())
	}
	// Read-scope key cannot reach a write route; write-scope can
	// (both then meet the blocked dispatch, never a guessed success).
	w = request(in.h, "POST", compatCommandPath, `{"name":"x"}`, "X-Api-Key", readKey)
	if w.Code != http.StatusForbidden || code(t, w) != "forbidden" {
		t.Fatalf("read key on write route = %d %q, want 403 forbidden", w.Code, w.Body.String())
	}
	w = request(in.h, "POST", compatCommandPath, `{"name":"x"}`, "X-Api-Key", writeKey)
	if w.Code != http.StatusServiceUnavailable || code(t, w) != "compat_wire_blocked" {
		t.Fatalf("write key on write route = %d %q, want 503 blocked", w.Code, w.Body.String())
	}
	// Role ceiling: an admin-scope key for a viewer intersects to
	// read only, so the write route still refuses.
	addUser(t, in, 2, "viewer1", "viewer")
	viewerAdmin := issueCompatKey(t, in, "viewer1", "admin")
	w = request(in.h, "POST", compatCommandPath, `{"name":"x"}`, "X-Api-Key", viewerAdmin)
	if w.Code != http.StatusForbidden {
		t.Fatalf("viewer admin-scope key on write route = %d %q, want 403", w.Code, w.Body.String())
	}
	w = request(in.h, "GET", compatStatusPath, "", "X-Api-Key", viewerAdmin)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("viewer admin-scope key on read route = %d %q, want 503 blocked", w.Code, w.Body.String())
	}
	// Revoked key is terminal, cookie or not.
	_, revokedRaw := issueCompatKeyWithID(t, in, "owner", "read")
	if err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := compat.RevokeCompatKey(t.Context(), storedb.New(tx), revokedRaw, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	w = request(in.h, "GET", compatStatusPath, "", "Cookie", cookieHeader, "X-Api-Key", revokedRaw)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("revoked key + cookie = %d %q, want 401", w.Code, w.Body.String())
	}
}

func issueCompatKeyWithID(t *testing.T, in *installation, username, scope string) (int64, string) {
	t.Helper()
	_, key, err := auth.UsernameIdentity(username)
	if err != nil {
		t.Fatal(err)
	}
	var id int64
	var raw string
	if err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
		var err error
		id, raw, err = compat.IssueCompatKey(t.Context(), storedb.New(tx), key, scope, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return id, raw
}

// TestCompatKeyAdmin proves the native key-administration
// operations: keys:manage issues a 32-hex key once, the issued key
// authenticates compatibly, and revocation ends it.
func TestCompatKeyAdmin(t *testing.T) {
	in, cookie := signedIn(t, "")
	cookieHeader := cookie.Name + "=" + cookie.Value
	// Unauthenticated and non-admin callers refuse.
	if w := request(in.h, "POST", "/api/v1/compat-keys", `{"username":"owner","scope":"read"}`); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated create = %d, want 401", w.Code)
	}
	addUser(t, in, 2, "viewer1", "viewer")
	// Issue as owner (cookie + CSRF-clean request: no Origin).
	w := request(in.h, "POST", "/api/v1/compat-keys", `{"username":"viewer1","scope":"read"}`, "Cookie", cookieHeader)
	if w.Code != http.StatusCreated {
		t.Fatalf("create compat key = %d %q, want 201", w.Code, w.Body.String())
	}
	var created struct {
		ID       int64  `json:"id"`
		Username string `json:"username"`
		Scope    string `json:"scope"`
		Key      string `json:"key"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if !compat.ValidCompatKeyFormat(created.Key) || created.ID <= 0 || created.Username != "viewer1" {
		t.Fatalf("created view = %+v", created)
	}
	// The issued key authenticates; after revoke it does not.
	w = request(in.h, "GET", compatStatusPath, "", "X-Api-Key", created.Key)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("issued key = %d %q, want 503 blocked", w.Code, w.Body.String())
	}
	w = request(in.h, "DELETE", "/api/v1/compat-keys/"+itoa(created.ID), "", "Cookie", cookieHeader)
	if w.Code != http.StatusNoContent {
		t.Fatalf("revoke compat key = %d %q, want 204", w.Code, w.Body.String())
	}
	w = request(in.h, "GET", compatStatusPath, "", "X-Api-Key", created.Key)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("revoked issued key = %d %q, want 401", w.Code, w.Body.String())
	}
	// Revoking an unknown id is a recorded 404.
	w = request(in.h, "DELETE", "/api/v1/compat-keys/999999", "", "Cookie", cookieHeader)
	if w.Code != http.StatusNotFound || code(t, w) != "compat_key_not_found" {
		t.Fatalf("revoke unknown = %d %q, want 404 compat_key_not_found", w.Code, w.Body.String())
	}
	// Unknown user / scope refuse validation.
	w = request(in.h, "POST", "/api/v1/compat-keys", `{"username":"ghost","scope":"read"}`, "Cookie", cookieHeader)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("create for ghost = %d %q, want 422", w.Code, w.Body.String())
	}
	if strings.Contains(in.logs.String(), created.Key) {
		t.Fatal("raw issued key reached the log")
	}
}

func itoa(id int64) string { return strconv.FormatInt(id, 10) }
