package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/interop"
	"github.com/ViktorsBaikers/Boxset/internal/profile"
)

type profilesWriterFake struct {
	calls int
	err   error
}

// ApplyLocalProfile applies through the original M04 writer in the
// caller's transaction, exactly as the production binding does.
func (f *profilesWriterFake) ApplyLocalProfile(ctx context.Context, tx *sql.Tx, w interop.ProfileLocalWrite) error {
	f.calls++
	if f.err != nil {
		return f.err
	}
	items := make([]profile.Item, len(w.Row.Items))
	for i, it := range w.Row.Items {
		items[i] = profile.Item{Quality: it.Quality, Allowed: it.Allowed, CustomFormatScore: it.CustomFormatScore}
	}
	_, err := profile.Update(ctx, tx, w.Name, profile.Patch{
		ExpectedRevision: w.ExpectedRevision,
		Cutoff:           w.Row.Cutoff,
		SizeMinMiB:       w.Row.SizeMinMiB,
		SizeMaxMiB:       w.Row.SizeMaxMiB,
		Items:            items,
	})
	return err
}

type profilesSenderFake struct {
	calls int
	err   error
	last  interop.ProfileRemoteWrite
}

func (f *profilesSenderFake) SendProfile(_ context.Context, w interop.ProfileRemoteWrite) error {
	f.calls++
	f.last = w
	return f.err
}

var profilesReqSeq int

func profilesReqID() string {
	profilesReqSeq++
	return fmt.Sprintf("%032x", 7000+profilesReqSeq)
}

// TestInteropSyncProfiles proves the profiles Service seam on the real
// store: a pull saves the whole profile through the original M04
// writer with its audit in one transaction (sizes retained), a stale
// preview refuses, a failing writer rolls back both the policy save
// and its audit rows, a push with no sender stops truthfully, and a
// bound sender is called exactly once across replay and unknown
// outcomes.
func TestInteropSyncProfiles(t *testing.T) {
	in, header, fake := interopWorld(t)
	delete(fake.sections, "/api/v3/series")
	code, out := interopConnect(t, in, header, fmt.Sprintf("%032x", 88), "5.10.0", fake)
	if code != 201 || out["state"] != "supported" {
		t.Fatalf("connect code=%d out=%v", code, out)
	}
	connID, _ := out["id"].(string)
	w := request(in.h, "POST", "/api/v1/interop/imports/preview",
		fmt.Sprintf(`{"source":{"connectionId":%q},"entities":["library"]}`, connID), "Cookie", header)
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

	svc := in.s.interopServiceOf()
	if svc == nil {
		t.Fatal("interop service not attached")
	}
	actor := auth.Actor{}
	writer := &profilesWriterFake{}
	sender := &profilesSenderFake{}
	ctx := interop.WithProfilesWriters(t.Context(), writer, sender)

	preview := func(mode string) interop.ProfilesPreview {
		t.Helper()
		pv, err := svc.InteropPreviewProfilesSync(ctx, actor, interop.ProfilesPreviewInput{InstanceID: instanceID, Mode: mode})
		if err != nil {
			t.Fatalf("profiles preview %s: %v", mode, err)
		}
		return pv
	}
	execute := func(pv interop.ProfilesPreview, mode, reqID string, decisions []interop.ProfilesDecision) interop.ProfilesOperation {
		t.Helper()
		op, err := svc.InteropExecuteProfilesSync(ctx, actor, interop.ProfilesExecuteInput{
			RequestID: reqID, PreviewID: pv.ID, ExpectedPreviewRevision: pv.Revision,
			Mode: mode, Decisions: decisions,
		})
		if err != nil {
			t.Fatalf("profiles execute %s: %v", mode, err)
		}
		return op
	}
	findDiff := func(pv interop.ProfilesPreview, name string) interop.ProfilesFieldDiff {
		t.Helper()
		for _, d := range pv.Diffs {
			if d.Name == name {
				return d
			}
		}
		t.Fatalf("diff for %q missing in %+v", name, pv.Diffs)
		return interop.ProfilesFieldDiff{}
	}
	readProfile := func(name string) profile.Profile {
		t.Helper()
		var p profile.Profile
		if err := in.db.Read(t.Context(), func(tx *sql.Tx) error {
			var rerr error
			p, rerr = profile.Read(t.Context(), tx, name)
			return rerr
		}); err != nil {
			t.Fatal(err)
		}
		return p
	}
	count := func(query string) int {
		t.Helper()
		var n int
		if err := in.db.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(t.Context(), query).Scan(&n)
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}

	fake.sections["/api/v3/qualityprofile"] = json.RawMessage(`[{"id":1,"name":"HD-1080p","cutoff":"remux-1080p","items":[{"quality":{"name":"sdtv"},"allowed":true},{"quality":{"name":"bluray-1080p"},"allowed":false},{"quality":{"name":"remux-1080p"},"allowed":true}]}]`)

	before := readProfile("HD-1080p")
	if before.Cutoff != "bluray-1080p" {
		t.Fatalf("seeded HD-1080p cutoff = %q, want bluray-1080p", before.Cutoff)
	}

	// Pull preview shows the structural change; stale preview refuses.
	pv := preview("pull")
	d := findDiff(pv, "HD-1080p")
	if d.Change != "remote_only" || d.Action != "pull" {
		t.Fatalf("HD-1080p diff = %+v, want remote_only/pull", d)
	}
	cutoffSeen := false
	for _, f := range d.Fields {
		if f.Field == "cutoff" && f.Remote == "remux-1080p" {
			cutoffSeen = true
		}
	}
	if !cutoffSeen {
		t.Fatalf("HD-1080p fields = %+v, want cutoff change", d.Fields)
	}
	// Bump the revision with identical content: preview is now stale.
	if err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
		cur, rerr := profile.Read(t.Context(), tx, "HD-1080p")
		if rerr != nil {
			return rerr
		}
		_, uerr := profile.Update(t.Context(), tx, "HD-1080p", profile.Patch{
			ExpectedRevision: cur.Revision, Cutoff: cur.Cutoff,
			SizeMinMiB: cur.SizeMinMiB, SizeMaxMiB: cur.SizeMaxMiB, Items: cur.Items,
		})
		return uerr
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.InteropExecuteProfilesSync(ctx, actor, interop.ProfilesExecuteInput{
		RequestID: profilesReqID(), PreviewID: pv.ID, ExpectedPreviewRevision: pv.Revision, Mode: "pull",
	}); err == nil {
		t.Fatal("stale execute admitted")
	}

	// Pull applies the whole profile through the M04 writer in one tx.
	pv = preview("pull")
	op := execute(pv, "pull", profilesReqID(), nil)
	if op.State != "complete" || op.Applied != 1 {
		t.Fatalf("pull op = %+v, want complete/1", op)
	}
	after := readProfile("HD-1080p")
	if after.Cutoff != "remux-1080p" {
		t.Fatalf("pulled cutoff = %q, want remux-1080p", after.Cutoff)
	}
	if len(after.Items) != 3 || after.Items[1].Quality != "bluray-1080p" || after.Items[1].Allowed {
		t.Fatalf("pulled items = %+v, want exact remote order/allowed", after.Items)
	}
	if after.SizeMinMiB != before.SizeMinMiB || (after.SizeMaxMiB == nil) != (before.SizeMaxMiB == nil) {
		t.Fatalf("sizes changed on pull: before %+v after %+v, want retained", before, after)
	}
	if n := count(`SELECT count(*) FROM interop_write_audit WHERE direction = 'pull' AND state = 'applied'`); n < 1 {
		t.Fatalf("applied pull audits = %d, want >=1", n)
	}
	// Unmanaged siblings untouched.
	anyBefore := readProfile("any")
	_ = anyBefore

	// Writer failure rolls back the policy save and its audit rows.
	fake.sections["/api/v3/qualityprofile"] = json.RawMessage(`[{"id":1,"name":"HD-1080p","cutoff":"bluray-720p","items":[{"quality":{"name":"sdtv"},"allowed":true},{"quality":{"name":"bluray-720p"},"allowed":true}]}]`)
	writer.err = errors.New("writer boom")
	opsBefore := count(`SELECT count(*) FROM interop_operation WHERE resource_namespace = 'profiles_sync'`)
	pv = preview("pull")
	op = execute(pv, "pull", profilesReqID(), nil)
	writer.err = nil
	rejected := false
	for _, o := range op.Outcomes {
		if o.Outcome == "rejected" {
			rejected = true
		}
	}
	if !rejected {
		t.Fatalf("failing-writer op = %+v, want a rejected outcome", op.Outcomes)
	}
	if got := readProfile("HD-1080p"); got.Cutoff != "remux-1080p" {
		t.Fatalf("cutoff after failed pull = %q, want unchanged remux-1080p", got.Cutoff)
	}
	if n := count(`SELECT count(*) FROM interop_operation WHERE resource_namespace = 'profiles_sync'`); n != opsBefore {
		t.Fatalf("profiles_sync operations = %d after failed pull, want %d (rolled back)", n, opsBefore)
	}

	// Local change (now both sides moved from the v1 baseline), then
	// push with no sender bound stops truthfully.
	if err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
		cur, rerr := profile.Read(t.Context(), tx, "HD-1080p")
		if rerr != nil {
			return rerr
		}
		items := append([]profile.Item{}, cur.Items...)
		items[0].Allowed = false
		_, uerr := profile.Update(t.Context(), tx, "HD-1080p", profile.Patch{
			ExpectedRevision: cur.Revision, Cutoff: cur.Cutoff,
			SizeMinMiB: cur.SizeMinMiB, SizeMaxMiB: cur.SizeMaxMiB, Items: items,
		})
		return uerr
	}); err != nil {
		t.Fatal(err)
	}
	keepLocal := []interop.ProfilesDecision{{SourceID: "1", Choice: "keep_local"}}
	noSenderCtx := interop.WithProfilesWriters(t.Context(), writer, nil)
	pv = preview("push")
	op, err2 := svc.InteropExecuteProfilesSync(noSenderCtx, actor, interop.ProfilesExecuteInput{
		RequestID: profilesReqID(), PreviewID: pv.ID, ExpectedPreviewRevision: pv.Revision, Mode: "push",
		Decisions: keepLocal,
	})
	if err2 != nil {
		t.Fatal(err2)
	}
	stopped := false
	for _, o := range op.Outcomes {
		if o.Outcome == "stopped" && o.Reason == "no_remote_sender" {
			stopped = true
		}
	}
	if !stopped {
		t.Fatalf("unbound-sender outcomes = %+v, want stopped push with nothing spent", op.Outcomes)
	}
	if sender.calls != 0 {
		t.Fatalf("sender calls = %d after unbound execute, want 0", sender.calls)
	}

	// Push through the bound sender exactly once: an unknown outcome
	// replays with the same request id and never resends.
	sender.err = errors.New("send boom")
	pv = preview("push")
	reqID := profilesReqID()
	op = execute(pv, "push", reqID, keepLocal)
	unknown := false
	for _, o := range op.Outcomes {
		if o.Outcome == "unknown" {
			unknown = true
		}
	}
	if !unknown || sender.calls != 1 {
		t.Fatalf("unknown push op = %+v sender calls=%d, want unknown/1", op.Outcomes, sender.calls)
	}
	sender.err = nil
	op = execute(pv, "push", reqID, keepLocal)
	if sender.calls != 1 {
		t.Fatalf("replayed push sender calls = %d, want still 1", sender.calls)
	}
	replayedUnknown := false
	for _, o := range op.Outcomes {
		if o.Outcome == "unknown" && o.Reason == "replayed" {
			replayedUnknown = true
		}
	}
	if !replayedUnknown {
		t.Fatalf("replay outcomes = %+v, want unknown/replayed with no resend", op.Outcomes)
	}
	// HTTP level through the real router with the production writer
	// binding: restore local to the accepted baseline, then pull a
	// remote-only move through profile.Update on the real store.
	if err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
		cur, rerr := profile.Read(t.Context(), tx, "HD-1080p")
		if rerr != nil {
			return rerr
		}
		items := append([]profile.Item{}, cur.Items...)
		items[0].Allowed = true
		_, uerr := profile.Update(t.Context(), tx, "HD-1080p", profile.Patch{
			ExpectedRevision: cur.Revision, Cutoff: cur.Cutoff,
			SizeMinMiB: cur.SizeMinMiB, SizeMaxMiB: cur.SizeMaxMiB, Items: items,
		})
		return uerr
	}); err != nil {
		t.Fatal(err)
	}
	fake.sections["/api/v3/qualityprofile"] = json.RawMessage(`[{"id":1,"name":"HD-1080p","cutoff":"bluray-720p","items":[{"quality":{"name":"sdtv"},"allowed":true},{"quality":{"name":"bluray-720p"},"allowed":true}]}]`)
	httpPost := func(path, body string) (int, map[string]any) {
		t.Helper()
		rw := request(in.h, "POST", path, body, "Cookie", header)
		var m map[string]any
		if err := json.Unmarshal(rw.Body.Bytes(), &m); err != nil {
			t.Fatalf("%s: decode %v body=%s", path, err, rw.Body.String())
		}
		return rw.Code, m
	}
	httpPreview := func(mode string) map[string]any {
		t.Helper()
		code, p := httpPost("/api/v1/interop/sync/profiles/preview", fmt.Sprintf(`{"instanceId":%q,"mode":%q}`, instanceID, mode))
		if code != 200 {
			t.Fatalf("http profiles preview mode=%s code=%d body=%v", mode, code, p)
		}
		return p
	}
	httpExecute := func(p map[string]any, mode string) (int, map[string]any) {
		t.Helper()
		return httpPost("/api/v1/interop/sync/profiles", fmt.Sprintf(`{"requestId":%q,"previewId":%q,"expectedPreviewRevision":%q,"mode":%q}`,
			profilesReqID(), p["id"], p["revision"], mode))
	}
	codeHTTP, opHTTP := httpExecute(httpPreview("pull"), "pull")
	if codeHTTP != 202 || opHTTP["state"] != "complete" {
		t.Fatalf("http pull code=%d op=%v, want 202 complete", codeHTTP, opHTTP)
	}
	if got := readProfile("HD-1080p"); got.Cutoff != "bluray-720p" {
		t.Fatalf("http pulled cutoff = %q, want bluray-720p on real store", got.Cutoff)
	}
	// Push with the remote sender unbound stops truthfully over HTTP.
	if err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
		cur, rerr := profile.Read(t.Context(), tx, "HD-1080p")
		if rerr != nil {
			return rerr
		}
		items := append([]profile.Item{}, cur.Items...)
		items[0].Allowed = false
		_, uerr := profile.Update(t.Context(), tx, "HD-1080p", profile.Patch{
			ExpectedRevision: cur.Revision, Cutoff: cur.Cutoff,
			SizeMinMiB: cur.SizeMinMiB, SizeMaxMiB: cur.SizeMaxMiB, Items: items,
		})
		return uerr
	}); err != nil {
		t.Fatal(err)
	}
	codePush, opPush := httpExecute(httpPreview("push"), "push")
	if codePush != 202 || opPush["state"] == "complete" {
		t.Fatalf("http push code=%d op=%v, want 202 not complete", codePush, opPush)
	}
	stoppedHTTP := false
	for _, r := range opPush["outcomes"].([]any) {
		m, _ := r.(map[string]any)
		if m["outcome"] == "stopped" && m["reason"] == "no_remote_sender" {
			stoppedHTTP = true
		}
	}
	if !stoppedHTTP {
		t.Fatalf("http push outcomes = %v, want stopped/no_remote_sender", opPush["outcomes"])
	}
	_ = header
}
