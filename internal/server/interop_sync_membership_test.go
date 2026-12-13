package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/interop"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

type membershipSenderFake struct {
	calls []interop.MembershipRemoteWrite
	err   error
}

func (f *membershipSenderFake) SendMembership(_ context.Context, w interop.MembershipRemoteWrite) error {
	f.calls = append(f.calls, w)
	return f.err
}

var membershipReqSeq int

func membershipReqID() string {
	membershipReqSeq++
	return fmt.Sprintf("%032x", 7000+membershipReqSeq)
}

// TestInteropSyncMembership proves the four-mode membership/monitoring
// reconcile end to end on the real store: a pull applies the remote
// monitored change through the canonical Library writer with causal
// audit, a stale preview refuses, a remote-owned automatic push sends
// zero, and an explicit forward_monitor decision sends exactly once.
func TestInteropSyncMembership(t *testing.T) {
	in, header, fake := interopWorld(t)
	delete(fake.sections, "/api/v3/series")
	code, out := interopConnect(t, in, header, fmt.Sprintf("%032x", 78), "5.10.0", fake)
	if code != 201 || out["state"] != "supported" {
		t.Fatalf("connect code=%d out=%v", code, out)
	}
	connID, _ := out["id"].(string)
	sender := &membershipSenderFake{}
	backend := *in.s.backend.Load()
	backend.Library = library.New(in.db)
	backend.MembershipSender = sender
	in.s.backend.Store(&backend)

	// Ordinary import preview binds the source entity identity.
	w := request(in.h, "POST", "/api/v1/interop/imports/preview",
		fmt.Sprintf(`{"source":{"connectionId":%q},"entities":["library","tags","quality_profiles"]}`, connID), "Cookie", header)
	if w.Code != 200 {
		t.Fatalf("import preview = %d %s", w.Code, w.Body.String())
	}
	var report struct {
		Source struct {
			ID string `json:"id"`
		} `json:"source"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	instanceID := report.Source.ID
	if instanceID == "" {
		t.Fatalf("report source id empty: %s", w.Body.String())
	}

	// Seed the canonical local slot (unmonitored) and map the source
	// entity onto it, as the mapping producer would.
	exec := func(query string, args ...any) {
		t.Helper()
		if err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), query, args...)
			return err
		}); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	exec(`INSERT INTO title (id, metadata_id, kind, name) VALUES (1, 'tmdb:21', 'movie', 'Gamma Movie')`)
	exec(`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language)
		VALUES (10, 1, 'hd', 'HD', 'HD-1080p', 1, 'local', 0, 'en', 'en')`)
	exec(`UPDATE interop_entity SET canonical_namespace = 'slot', canonical_id = '10', disposition = 'mapped', revision = revision + 1
		WHERE instance_id = ? AND entity_kind = 'library' AND source_id = '21'`, instanceID)

	post := func(path, body string) (int, map[string]any) {
		t.Helper()
		rw := request(in.h, "POST", path, body, "Cookie", header)
		var m map[string]any
		if err := json.Unmarshal(rw.Body.Bytes(), &m); err != nil {
			t.Fatalf("%s: decode %v body=%s", path, err, rw.Body.String())
		}
		if strings.Contains(rw.Body.String(), "sentinel-secret") {
			t.Fatalf("%s carries a secret", path)
		}
		return rw.Code, m
	}
	preview := func(mode string) map[string]any {
		t.Helper()
		code, p := post("/api/v1/interop/sync/membership/preview", fmt.Sprintf(`{"instanceId":%q,"mode":%q}`, instanceID, mode))
		if code != 200 {
			t.Fatalf("membership preview mode=%s code=%d body=%v", mode, code, p)
		}
		return p
	}
	execute := func(p map[string]any, mode, decisions string) (int, map[string]any) {
		t.Helper()
		dec := ""
		if decisions != "" {
			dec = fmt.Sprintf(`,"decisions":%s`, decisions)
		}
		body := fmt.Sprintf(`{"requestId":%q,"previewId":%q,"expectedPreviewRevision":%q,"mode":%q%s}`,
			membershipReqID(), p["id"], p["revision"], mode, dec)
		return post("/api/v1/interop/sync/membership", body)
	}
	monitored := func() int64 {
		t.Helper()
		var n int64
		if err := in.db.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(t.Context(), `SELECT monitored FROM slot WHERE id = 10`).Scan(&n)
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// Stale preview: facts move after the preview, execute refuses.
	p := preview("pull")
	exec(`UPDATE slot SET monitored = 1 WHERE id = 10`)
	if code, _ := execute(p, "pull", ""); code != 409 {
		t.Fatalf("stale execute code=%d, want 409", code)
	}
	exec(`UPDATE slot SET monitored = 0 WHERE id = 10`)

	// Pull applies through the canonical writer with causal audit.
	p = preview("pull")
	code, op := execute(p, "pull", "")
	if code != 202 {
		t.Fatalf("pull execute code=%d body=%v", code, op)
	}
	if op["state"] != "complete" || fmt.Sprint(op["applied"]) != "1" {
		raw, _ := json.Marshal(op)
		t.Fatalf("pull op = %s monitored=%d", raw, monitored())
	}
	if monitored() != 1 {
		t.Fatal("pull did not apply monitored=true through canonical writer")
	}
	var audits int
	if err := in.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM interop_write_audit WHERE direction = 'pull' AND state = 'applied'`).Scan(&audits)
	}); err != nil {
		t.Fatal(err)
	}
	if audits < 1 {
		t.Fatalf("applied pull audits = %d, want >=1", audits)
	}
	if len(sender.calls) != 0 {
		t.Fatalf("pull sent %d physical sends, want 0", len(sender.calls))
	}

	// Remote-owned: local change must not auto-push.
	exec(`UPDATE slot SET owner = ?, monitored = 0 WHERE id = 10`, instanceID)
	p = preview("two_way")
	code, op = execute(p, "two_way", "")
	if code != 202 {
		t.Fatalf("two_way execute code=%d body=%v", code, op)
	}
	outcomes, _ := op["outcomes"].([]any)
	blocked := false
	for _, o := range outcomes {
		om, _ := o.(map[string]any)
		if om["outcome"] == "blocked" && om["reason"] == "blocked_remote_owned" {
			blocked = true
		}
	}
	if !blocked {
		t.Fatalf("remote-owned auto push not blocked: %v", op)
	}
	if len(sender.calls) != 0 {
		t.Fatalf("remote-owned automatic sends = %d, want 0", len(sender.calls))
	}
	if op["state"] != "review" {
		t.Fatalf("blocked op state = %v, want review", op["state"])
	}

	// Explicit authorized forward_monitor sends exactly once.
	p = preview("two_way")
	code, op = execute(p, "two_way", `[{"sourceId":"21","fieldId":"monitored","choice":"forward_monitor"}]`)
	if code != 202 {
		t.Fatalf("forward execute code=%d body=%v", code, op)
	}
	if len(sender.calls) != 1 {
		t.Fatalf("forward sends = %d, want exactly 1 (op=%v)", len(sender.calls), op)
	}
	if sender.calls[0].SourceID != "21" || sender.calls[0].FieldID != "monitored" {
		t.Fatalf("forward write = %+v", sender.calls[0])
	}

	// Partial read never activates: break the source list, preview refuses
	// and the active snapshot is unchanged.
	activeBefore := 0
	if err := in.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT snapshot_id FROM interop_snapshot_active WHERE instance_id = ? AND group_code = 'membership_monitoring'`, instanceID).Scan(&activeBefore)
	}); err != nil {
		t.Fatal(err)
	}
	delete(fake.sections, "/api/v3/movie")
	code, _ = post("/api/v1/interop/sync/membership/preview", fmt.Sprintf(`{"instanceId":%q,"mode":"pull"}`, instanceID))
	if code == 200 {
		t.Fatal("preview from unavailable source returned 200")
	}
	activeAfter := 0
	if err := in.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT snapshot_id FROM interop_snapshot_active WHERE instance_id = ? AND group_code = 'membership_monitoring'`, instanceID).Scan(&activeAfter)
	}); err != nil {
		t.Fatal(err)
	}
	if activeAfter != activeBefore {
		t.Fatalf("active snapshot moved %d -> %d on failed read", activeBefore, activeAfter)
	}
	_ = audits
}
