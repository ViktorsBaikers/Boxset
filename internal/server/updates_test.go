package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

const opsServerDDL = `
CREATE TABLE ops_update (
  channel TEXT PRIMARY KEY CHECK (channel IN ('stable','edge')),
  revision INTEGER NOT NULL CHECK (revision >= 1),
  state TEXT NOT NULL CHECK (state IN ('unchecked','checking','current','available','stale','unavailable','error')),
  current_version TEXT NOT NULL,
  available_version TEXT,
  source TEXT NOT NULL CHECK (source IN ('github_releases','main_image')),
  checked_at INTEGER,
  source_revision TEXT,
  reason_code TEXT,
  request_id TEXT
);
CREATE TABLE ops_request (
  installation_epoch INTEGER NOT NULL,
  principal_ref TEXT NOT NULL,
  operation TEXT NOT NULL,
  request_id TEXT NOT NULL,
  payload_sha256 TEXT NOT NULL,
  state TEXT NOT NULL,
  job_id INTEGER REFERENCES job(id) ON DELETE SET NULL,
  resource_id INTEGER,
  created_at INTEGER NOT NULL,
  revision INTEGER NOT NULL,
  UNIQUE (installation_epoch, principal_ref, operation, request_id)
);`

func opsWorld(t *testing.T, fetch updateFetcher) (*installation, string) {
	t.Helper()
	in, cookie := signedIn(t, "")
	if err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(opsServerDDL); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO ops_update (channel, revision, state, current_version, source)
			VALUES ('stable', 1, 'unchecked', '1.2.3', 'github_releases'),
			       ('edge', 1, 'unchecked', '1.2.3', 'main_image')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	b := *in.s.backend.Load()
	b.Version = "1.2.3"
	b.UpdateFetch = fetch
	in.s.Attach(b)
	return in, cookie.Name + "=" + cookie.Value
}

func updateGET(t *testing.T, in *installation, cookieHeader string) api.UpdateStatus {
	t.Helper()
	w := request(in.h, http.MethodGet, "/api/v1/system/updates?channel=stable", "", "Cookie", cookieHeader)
	if w.Code != 200 {
		t.Fatalf("GET updates = %d %s", w.Code, w.Body.String())
	}
	var st api.UpdateStatus
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	return st
}

func updatePOST(t *testing.T, in *installation, cookieHeader, requestID, expectedRevision, epoch string) *httptest.ResponseRecorder {
	t.Helper()
	body := fmt.Sprintf(`{"channel":"stable","requestId":%q,"restoreEpoch":%q,"expectedRevision":%q}`,
		requestID, epoch, expectedRevision)
	return request(in.h, http.MethodPost, "/api/v1/system/updates/check", body, "Cookie", cookieHeader)
}

const updateReqA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const updateReqB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

func TestOpsUpdateCheck(t *testing.T) {
	t.Run("stable_current", func(t *testing.T) {
		var calls atomic.Int32
		in, cookie := opsWorld(t, func(_ context.Context, channel string) (string, string, error) {
			calls.Add(1)
			if channel != "stable" {
				return "", "", errors.New("wrong channel")
			}
			return "1.2.3", "v1.2.3", nil
		})
		before := updateGET(t, in, cookie)
		if before.State != "unchecked" || before.Revision != "1" || before.CurrentVersion != "1.2.3" || before.Source != "github_releases" {
			t.Fatalf("initial = %+v", before)
		}
		w := updatePOST(t, in, cookie, updateReqA, "1", before.RestoreEpoch)
		if w.Code != 200 {
			t.Fatalf("check = %d %s", w.Code, w.Body.String())
		}
		var st api.UpdateStatus
		if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil {
			t.Fatal(err)
		}
		if st.State != "current" || st.Revision != "3" || st.CheckedAt == nil || st.AvailableVersion != "" {
			t.Fatalf("stable_current status = %+v", st)
		}
		// Replay of the same request returns the completed result with no
		// second provider exchange.
		w = updatePOST(t, in, cookie, updateReqA, "1", before.RestoreEpoch)
		if w.Code != 200 || calls.Load() != 1 {
			t.Fatalf("replay = %d %s calls=%d", w.Code, w.Body.String(), calls.Load())
		}
		// A changed payload under the same request id conflicts.
		w = updatePOST(t, in, cookie, updateReqA, "2", before.RestoreEpoch)
		if w.Code != http.StatusConflict {
			t.Fatalf("changed payload = %d %s", w.Code, w.Body.String())
		}
	})

	t.Run("no_mutation", func(t *testing.T) {
		self, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		digest := func() string {
			data, err := os.ReadFile(self)
			if err != nil {
				t.Fatal(err)
			}
			sum := sha256.Sum256(data)
			return hex.EncodeToString(sum[:])
		}
		before := digest()
		in, cookie := opsWorld(t, func(_ context.Context, _ string) (string, string, error) {
			return "1.3.0", "v1.3.0", nil
		})
		st := updateGET(t, in, cookie)
		w := updatePOST(t, in, cookie, updateReqB, "1", st.RestoreEpoch)
		if w.Code != 200 {
			t.Fatalf("check = %d %s", w.Code, w.Body.String())
		}
		var out api.UpdateStatus
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if out.State != "available" || out.AvailableVersion != "1.3.0" {
			t.Fatalf("available = %+v", out)
		}
		if digest() != before {
			t.Fatal("check mutated the running executable")
		}
	})

	t.Run("honest_failure", func(t *testing.T) {
		cases := []struct {
			name  string
			err   error
			state string
		}{
			{"outage", errors.New("provider down"), "unavailable"},
			{"invalid", errUpdateFetchInvalid, "error"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				in, cookie := opsWorld(t, func(_ context.Context, _ string) (string, string, error) {
					return "", "", tc.err
				})
				st := updateGET(t, in, cookie)
				w := updatePOST(t, in, cookie, updateReqA, "1", st.RestoreEpoch)
				if w.Code != 200 {
					t.Fatalf("check = %d %s", w.Code, w.Body.String())
				}
				var out api.UpdateStatus
				if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
					t.Fatal(err)
				}
				if out.State != tc.state || out.ReasonCode == "" || out.CheckedAt != nil {
					t.Fatalf("failure = %+v want state %s", out, tc.state)
				}
			})
		}
	})

	t.Run("outbound_origin", func(t *testing.T) {
		var sawAuth, sawCookie bool
		var agent string
		provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sawAuth = r.Header.Get("Authorization") != "" || r.Header.Get("X-Api-Key") != ""
			sawCookie = r.Header.Get("Cookie") != ""
			agent = r.Header.Get("User-Agent")
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"tag_name":"1.2.3"}`)
		}))
		defer provider.Close()
		in, cookie := opsWorld(t, nil)
		b := *in.s.backend.Load()
		b.UpdateFetch = nil
		b.StableUpdateURL = provider.URL + "/releases/latest"
		b.Outbound = outbound.New(outbound.Config{
			Version: "1.2.3",
			Slot:    func(context.Context) (func(), error) { return func() {}, nil },
		})
		defer func() { _ = b.Outbound.Close(context.Background()) }()
		in.s.Attach(b)
		st := updateGET(t, in, cookie)
		w := updatePOST(t, in, cookie, updateReqA, "1", st.RestoreEpoch)
		if w.Code != 200 {
			t.Fatalf("check = %d %s", w.Code, w.Body.String())
		}
		var out api.UpdateStatus
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if out.State != "current" {
			t.Fatalf("outbound check = %+v", out)
		}
		if sawAuth || sawCookie {
			t.Fatal("credential material reached the update provider")
		}
		if !strings.HasPrefix(agent, "Boxset/") {
			t.Fatalf("user agent = %q", agent)
		}
	})

	t.Run("survives_restart", func(t *testing.T) {
		var calls atomic.Int32
		in, cookie := opsWorld(t, func(_ context.Context, _ string) (string, string, error) {
			calls.Add(1)
			return "1.3.0", "v1.3.0", nil
		})
		st := updateGET(t, in, cookie)
		w := updatePOST(t, in, cookie, updateReqA, "1", st.RestoreEpoch)
		if w.Code != 200 {
			t.Fatalf("check = %d %s", w.Code, w.Body.String())
		}
		if err := in.db.Close(); err != nil {
			t.Fatal(err)
		}
		db2, err := store.Open(t.Context(), in.path, store.Options{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db2.Close() })
		s2, err := newServer(fakeDist(t), "")
		if err != nil {
			t.Fatal(err)
		}
		sessions := auth.NewSetup(db2, auth.NewHasher(), filepath.Dir(in.path)).Sessions()
		s2.Attach(Backend{
			DB: db2, Version: "1.2.4", Sessions: sessions,
			UpdateFetch: func(_ context.Context, _ string) (string, string, error) {
				calls.Add(100)
				return "", "", errors.New("fetch after restart")
			},
		})
		s2.SetState(Ready)
		w = request(s2.http.Handler, http.MethodGet, "/api/v1/system/updates?channel=stable", "", "Cookie", cookie)
		if w.Code != 200 {
			t.Fatalf("GET after restart = %d %s", w.Code, w.Body.String())
		}
		var out api.UpdateStatus
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		// The durable result survives restart; the displayed current
		// version is the running binary's, never the older row's.
		if out.State != "available" || out.AvailableVersion != "1.3.0" || out.Revision != "3" || out.CurrentVersion != "1.2.4" {
			t.Fatalf("after restart = %+v", out)
		}
		w = request(s2.http.Handler, http.MethodPost, "/api/v1/system/updates/check",
			fmt.Sprintf(`{"channel":"stable","requestId":%q,"restoreEpoch":%q,"expectedRevision":"1"}`, updateReqA, st.RestoreEpoch),
			"Cookie", cookie)
		if w.Code != 200 || calls.Load() != 1 {
			t.Fatalf("replay after restart = %d %s calls=%d", w.Code, w.Body.String(), calls.Load())
		}
	})

	t.Run("denied_actors", func(t *testing.T) {
		in, cookie := opsWorld(t, func(_ context.Context, _ string) (string, string, error) {
			return "1.2.3", "v1.2.3", nil
		})
		_, readKey := keyFor(t, in, "read")
		st := updateGET(t, in, cookie)
		// A read key reads privately but cannot run a check.
		w := request(in.h, http.MethodGet, "/api/v1/system/updates?channel=stable", "", "X-Api-Key", readKey)
		if w.Code != 200 {
			t.Fatalf("read key GET = %d %s", w.Code, w.Body.String())
		}
		body := fmt.Sprintf(`{"channel":"stable","requestId":%q,"restoreEpoch":%q,"expectedRevision":"1"}`, updateReqB, st.RestoreEpoch)
		w = request(in.h, http.MethodPost, "/api/v1/system/updates/check", body, "X-Api-Key", readKey)
		if w.Code != http.StatusForbidden {
			t.Fatalf("read key POST = %d %s", w.Code, w.Body.String())
		}
		// An ordinary-write key gets no private read at all.
		_, writeKey := keyFor(t, in, "write")
		w = request(in.h, http.MethodGet, "/api/v1/system/updates?channel=stable", "", "X-Api-Key", writeKey)
		if w.Code != http.StatusForbidden {
			t.Fatalf("write key GET = %d %s", w.Code, w.Body.String())
		}
	})
}

// TestUpdateDecimalRevision is the exact signed-64 bound the wire pattern
// cannot express.
func TestUpdateDecimalRevision(t *testing.T) {
	for _, good := range []string{"1", "9007199254740993", "9223372036854775807"} {
		if _, ok := parseDecimalRevision(good); !ok {
			t.Fatalf("%q rejected", good)
		}
	}
	for _, bad := range []string{"", "0", "-1", "01", "1.5", "1e3", "9223372036854775808", "9999999999999999999"} {
		if _, ok := parseDecimalRevision(bad); ok {
			t.Fatalf("%q accepted", bad)
		}
	}
}
