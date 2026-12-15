package server

import (
	"database/sql"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/jobs"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/requests"
)

// TestOpsAtomicAuthority proves the reachable checked-scope
// boundary: only a current system:recover administrator activates
// exactly the dated checked set, in one writer-checked choice plus
// one admitted legacy job; stale, unknown, excluded, wrong-epoch
// and drifted scopes refuse with no new job or choice, a replay
// while the job is open returns the same job, and the effect
// handler rechecks the standing choice under the current epoch.
func TestOpsAtomicAuthority(t *testing.T) {
	in, cookie := signedIn(t, "")
	admin := cookie.Name + "=" + cookie.Value

	runtime, err := jobs.New(in.db, jobs.Config{
		Boot:            "boot-scope",
		BackgroundSlots: 1,
		Log:             func(string, ...any) {},
	}, []jobs.Handler{recoveryScopeHandler(in.db)})
	if err != nil {
		t.Fatal(err)
	}
	b := *in.s.backend.Load()
	b.Jobs = runtime
	in.s.Attach(b)

	if _, err := auth.CreateUser(t.Context(), in.db, auth.NewHasher(), "scope-member", password, auth.RoleMember); err != nil {
		t.Fatal(err)
	}
	memberLogin, _, _, err := in.s.backend.Load().Setup.Sessions().Login(t.Context(), "scope-member", password)
	if err != nil {
		t.Fatal(err)
	}
	memberActor := auth.ActorOf(memberLogin)
	svc, err := in.s.requests()
	if err != nil {
		t.Fatal(err)
	}
	create := func(key, metadataID, name string) int64 {
		t.Helper()
		d, err := svc.Create(t.Context(), memberActor, requests.CreateInput{
			RequestID: key,
			Selection: library.RequestSelection{MetadataID: metadataID, Kind: "movie", Name: name, SlotKey: "default"},
			ScopeText: "movie",
		})
		if err != nil {
			t.Fatal(err)
		}
		return d.ID
	}
	checkedID := create("scope-checked", "tmdb:603", "The Matrix")
	unknownID := create("scope-unknown", "tmdb:605", "Third Movie")
	if err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `DELETE FROM request_need_link WHERE request_id = ?`, unknownID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	excludedID := create("scope-excluded", "tmdb:604", "Other Movie")
	if _, err := svc.Cancel(t.Context(), memberActor, excludedID); err != nil {
		t.Fatal(err)
	}

	counts := func() (choices, scopeJobs int64) {
		t.Helper()
		err := in.db.Read(t.Context(), func(tx *sql.Tx) error {
			if err := tx.QueryRowContext(t.Context(), `SELECT count(*) FROM recovery_choice`).Scan(&choices); err != nil {
				return err
			}
			return tx.QueryRowContext(t.Context(),
				`SELECT count(*) FROM job WHERE kind = ?`, recoveryScopeKind).Scan(&scopeJobs)
		})
		if err != nil {
			t.Fatal(err)
		}
		return choices, scopeJobs
	}
	post := func(cookieHeader, epoch string, checkedAt int64, ids ...int64) *httptestResponse {
		t.Helper()
		parts := make([]string, len(ids))
		for i, id := range ids {
			parts[i] = fmt.Sprint(id)
		}
		body := fmt.Sprintf(`{"requestId":"0123456789abcdef0123456789abcdef","restoreEpoch":%q,"checkedAt":%d,"checkedIds":[%s]}`,
			epoch, checkedAt, strings.Join(parts, ","))
		w := request(in.h, http.MethodPost, "/api/v1/system/recovery/scope", body, "Cookie", cookieHeader)
		return &httptestResponse{code: w.Code, body: w.Body.String()}
	}

	now := time.Now().UTC().Unix()
	happy := post(admin, "1", now, checkedID)
	if happy.code != http.StatusAccepted || !strings.Contains(happy.body, `"kind":"recovery.scope"`) {
		t.Fatalf("happy activation = %d %s, want 202 recovery.scope job", happy.code, happy.body)
	}
	choices, scopeJobs := counts()
	if choices != 1 || scopeJobs != 1 {
		t.Fatalf("after activation choices=%d jobs=%d, want 1/1", choices, scopeJobs)
	}

	// Same payload while the job is open: the same work, no second job.
	replay := post(admin, "1", now, checkedID)
	if replay.code != http.StatusAccepted || replay.body != happy.body {
		t.Fatalf("replay = %d %s, want the same 202 job as %s", replay.code, replay.body, happy.body)
	}
	if _, scopeJobs = counts(); scopeJobs != 1 {
		t.Fatalf("replay jobs=%d, want still 1", scopeJobs)
	}

	refusals := []struct {
		name string
		code int
		word string
		run  func() *httptestResponse
	}{
		{"unknown_included", http.StatusUnprocessableEntity, "scope_unchecked", func() *httptestResponse {
			return post(admin, "1", now, checkedID, unknownID)
		}},
		{"excluded_included", http.StatusUnprocessableEntity, "scope_unchecked", func() *httptestResponse {
			return post(admin, "1", now, excludedID)
		}},
		{"stale_horizon", http.StatusConflict, "horizon_stale", func() *httptestResponse {
			return post(admin, "1", now-3600, checkedID)
		}},
		{"wrong_epoch", http.StatusConflict, "scope_changed", func() *httptestResponse {
			return post(admin, "9", now, checkedID)
		}},
		{"member_denied", http.StatusForbidden, "forbidden", func() *httptestResponse {
			w := request(in.h, http.MethodPost, "/api/v1/system/recovery/scope",
				fmt.Sprintf(`{"requestId":"0123456789abcdef0123456789abcdef","restoreEpoch":"1","checkedAt":%d,"checkedIds":[%d]}`, now, checkedID),
				"Cookie", memberLoginCookie(t, in))
			return &httptestResponse{code: w.Code, body: w.Body.String()}
		}},
	}
	for _, tc := range refusals {
		got := tc.run()
		if got.code != tc.code || !strings.Contains(got.body, `"code":"`+tc.word+`"`) {
			t.Fatalf("%s = %d %s, want %d %s", tc.name, got.code, got.body, tc.code, tc.word)
		}
	}
	if choicesNow, jobsNow := counts(); choicesNow != choices+1 || jobsNow != 1 {
		// +1 choice is the replay's identical re-persist by the
		// household writer (latest wins); refusals add nothing.
		t.Fatalf("after refusals choices=%d jobs=%d, want %d/1", choicesNow, jobsNow, choices+1)
	}

	// Source drift: the checked request is cancelled after the read,
	// so the same dated choice now names excluded evidence only.
	if _, err := svc.Cancel(t.Context(), memberActor, checkedID); err != nil {
		t.Fatal(err)
	}
	if drift := post(admin, "1", time.Now().UTC().Unix(), checkedID); drift.code != http.StatusUnprocessableEntity ||
		!strings.Contains(drift.body, `"code":"scope_unchecked"`) {
		t.Fatalf("drifted choice = %d %s, want 422 scope_unchecked", drift.code, drift.body)
	}

	// The effect owner rechecks the standing choice: present under
	handler := recoveryScopeHandler(in.db)
	if out := handler.Run(t.Context(), nil); out.Result != jobs.Succeeded || out.Reason != "scope_checked" {
		t.Fatalf("handler with standing choice = %+v, want succeeded scope_checked", out)
	}
	if err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE installation SET restore_epoch = 5 WHERE id = 1`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if out := handler.Run(t.Context(), nil); out.Result != jobs.Failed || out.Reason != "scope_changed" {
		t.Fatalf("handler after epoch advance = %+v, want failed scope_changed", out)
	}
}

type httptestResponse struct {
	code int
	body string
}

func memberLoginCookie(t *testing.T, in *installation) string {
	t.Helper()
	w := request(in.h, http.MethodPost, "/api/v1/session", credentials("scope-member"))
	if w.Code != http.StatusCreated || len(w.Result().Cookies()) != 1 {
		t.Fatalf("member sign in = %d", w.Code)
	}
	c := w.Result().Cookies()[0]
	return c.Name + "=" + c.Value
}
