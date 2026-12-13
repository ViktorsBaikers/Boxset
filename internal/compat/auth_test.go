package compat_test

import (
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/compat"
	"github.com/ViktorsBaikers/Boxset/internal/store"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

func compatFixture(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := auth.ReconcileCurrentConfiguration(t.Context(), tx, auth.BypassConfig{}); err != nil {
			return err
		}
		for _, u := range []struct {
			id   int64
			name string
			role string
		}{{1, "owner", "admin"}, {2, "member", "member"}, {3, "viewer", "viewer"}} {
			if _, err := tx.Exec("INSERT INTO user (id, username, username_key, password_phc, role, created_at) VALUES (?, ?, ?, 'phc', ?, 1)",
				u.id, u.name, u.name, u.role); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return db
}

func issue(t *testing.T, db *store.DB, username, scope string) (int64, string) {
	t.Helper()
	_, key, err := auth.UsernameIdentity(username)
	if err != nil {
		t.Fatal(err)
	}
	var id int64
	var raw string
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		var err error
		id, raw, err = compat.IssueCompatKey(t.Context(), storedb.New(tx), key, scope, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return id, raw
}

func verify(t *testing.T, db *store.DB, raw string) (compat.Authority, error) {
	t.Helper()
	var a compat.Authority
	err := db.Read(t.Context(), func(tx *sql.Tx) error {
		var err error
		a, err = compat.VerifyCompatKey(t.Context(), storedb.New(tx), raw, compat.TransportHeader)
		return err
	})
	return a, err
}

func TestCompatCurrentAuthority(t *testing.T) {
	db := compatFixture(t)
	// Issuance: 32 lowercase hex, stored hashed, scope validated.
	_, raw := issue(t, db, "owner", "admin")
	if !compat.ValidCompatKeyFormat(raw) || len(raw) != 32 {
		t.Fatalf("issued key %q is not 32 lowercase hex", raw)
	}
	var stored string
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRow("SELECT key_sha256 FROM compat_key WHERE id=1").Scan(&stored)
	}); err != nil {
		t.Fatal(err)
	}
	if stored == raw || len(stored) != 64 {
		t.Fatal("raw key stored instead of its SHA-256 verifier")
	}
	for _, bad := range []struct{ user, scope string }{{"ghost", "read"}, {"owner", "root"}, {"owner", ""}} {
		_, key, _ := auth.UsernameIdentity(bad.user)
		err := db.Write(t.Context(), func(tx *sql.Tx) error {
			_, _, err := compat.IssueCompatKey(t.Context(), storedb.New(tx), key, bad.scope, time.Now())
			return err
		})
		if !errors.Is(err, compat.ErrCompatKeyInput) {
			t.Fatalf("issue %q/%q err=%v, want ErrCompatKeyInput", bad.user, bad.scope, err)
		}
	}
	// Format fence: uppercase, short, and native bxk_ keys are not
	// compatibility credentials and gain no persona.
	for _, bad := range []string{strings.ToUpper(raw), raw[:31], "bxk_" + strings.Repeat("a", 43), ""} {
		if _, err := verify(t, db, bad); !errors.Is(err, compat.ErrCompatKeyInvalid) {
			t.Fatalf("verify malformed %q err=%v, want ErrCompatKeyInvalid", bad, err)
		}
	}
	// Current intersection: role ceiling x key scope, per right.
	cases := []struct {
		user, scope string
		want        map[string]bool
	}{
		{"owner", "read", map[string]bool{"read": true, "write": false, "indexer-admin": false, "admin": false}},
		{"owner", "write", map[string]bool{"read": true, "write": true, "indexer-admin": false, "admin": false}},
		{"owner", "indexer-admin", map[string]bool{"read": true, "write": false, "indexer-admin": true, "admin": false}},
		{"owner", "admin", map[string]bool{"read": true, "write": true, "indexer-admin": true, "admin": true}},
		{"member", "write", map[string]bool{"read": true, "write": false, "indexer-admin": false, "admin": false}},
		{"member", "admin", map[string]bool{"read": true, "write": false, "indexer-admin": false, "admin": false}},
		{"viewer", "admin", map[string]bool{"read": true, "write": false, "indexer-admin": false, "admin": false}},
		{"viewer", "write", map[string]bool{"read": true, "write": false, "indexer-admin": false, "admin": false}},
	}
	for _, tc := range cases {
		_, raw := issue(t, db, tc.user, tc.scope)
		a, err := verify(t, db, raw)
		if err != nil {
			t.Fatalf("verify %s/%s: %v", tc.user, tc.scope, err)
		}
		for required, want := range tc.want {
			if a.HasRequired(required) != want {
				t.Fatalf("%s/%s HasRequired(%q)=%v want %v (rights=%v)", tc.user, tc.scope, required, a.HasRequired(required), want, a.Rights)
			}
		}
	}
	// Current authority moves: role downgrade narrows a live key at
	// recheck, disable and revoke end it.
	_, ownerRaw := issue(t, db, "owner", "admin")
	before, err := verify(t, db, ownerRaw)
	if err != nil || !before.HasRequired("write") || !before.HasRequired("admin") {
		t.Fatalf("owner admin before downgrade: %v %v", before.Rights, err)
	}
	setRole := func(role string) {
		if err := db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.Exec("UPDATE user SET role=?, revision=revision+1 WHERE id=1", role)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	setRole("member")
	var after compat.Authority
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		var err error
		after, err = compat.RecheckCompatAuthority(t.Context(), storedb.New(tx), before)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if after.HasRequired("write") || !after.HasRequired("read") {
		t.Fatalf("downgraded member kept write: rights=%v", after.Rights)
	}
	// Revoke by raw value ends verification.
	replaced := ownerRaw
	var revoked bool
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		var err error
		revoked, err = compat.RevokeCompatKey(t.Context(), storedb.New(tx), replaced, time.Now())
		return err
	}); err != nil || !revoked {
		t.Fatalf("revoke: %v revoked=%v", err, revoked)
	}
	if _, err := verify(t, db, replaced); !errors.Is(err, compat.ErrCompatKeyInvalid) {
		t.Fatalf("revoked key verified: %v", err)
	}
	// Disable ends verification of a fresh key for that user.
	_, viewerRaw := issue(t, db, "viewer", "read")
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE user SET disabled=1 WHERE id=3")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := verify(t, db, viewerRaw); !errors.Is(err, compat.ErrCompatKeyInvalid) {
		t.Fatalf("disabled user's key verified: %v", err)
	}
}

func TestCompatExtractExplicit(t *testing.T) {
	raw := strings.Repeat("a", 32)
	cases := []struct {
		name      string
		target    string
		header    [][2]string
		present   bool
		conflict  bool
		token     string
		transport string
	}{
		{"header", "/api/v3/system/status", [][2]string{{"X-Api-Key", raw}}, true, false, raw, compat.TransportHeader},
		{"query apikey", "/api/v3/system/status?apikey=" + raw, nil, true, false, raw, compat.TransportQuery},
		{"bearer", "/api/v3/system/status", [][2]string{{"Authorization", "Bearer " + raw}}, true, false, raw, compat.TransportBearer},
		{"bearer case", "/api/v3/system/status", [][2]string{{"Authorization", "bearer " + raw}}, true, false, raw, compat.TransportBearer},
		{"signalr token", "/signalr/messages?access_token=" + raw, nil, true, false, raw, compat.TransportSignalR},
		{"signalr token off-scope", "/api/v3/system/status?access_token=" + raw, nil, true, true, "", ""},
		{"two transports", "/api/v3/system/status?apikey=" + raw, [][2]string{{"X-Api-Key", raw}}, true, true, "", ""},
		{"basic prohibited", "/api/v3/system/status", [][2]string{{"Authorization", "Basic " + raw}}, true, true, "", ""},
		{"empty header", "/api/v3/system/status", [][2]string{{"X-Api-Key", ""}}, true, true, "", ""},
		{"duplicate query", "/api/v3/system/status?apikey=a&apikey=b", nil, true, true, "", ""},
		{"none", "/api/v3/system/status", nil, false, false, "", ""},
	}
	for _, tc := range cases {
		r := httptest.NewRequest(http.MethodGet, tc.target, nil)
		for _, h := range tc.header {
			r.Header.Set(h[0], h[1])
		}
		got := compat.ExtractExplicit(r)
		if got.Present != tc.present || got.Conflict != tc.conflict || got.Token != tc.token || got.Transport != tc.transport {
			t.Fatalf("%s: got %+v want present=%v conflict=%v token=%q transport=%q", tc.name, got, tc.present, tc.conflict, tc.token, tc.transport)
		}
	}
}
