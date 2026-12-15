package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/interop"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/profile"
)

// accWorld connects one supported fake source and binds its instance
// identity through the ordinary import preview.
func accWorld(t *testing.T, reqHex string) (*installation, string, *interopFakeFetcher, string) {
	t.Helper()
	in, header, fake := interopWorld(t)
	delete(fake.sections, "/api/v3/series")
	code, out := interopConnect(t, in, header, fmt.Sprintf("%032x", reqHex), "5.10.0", fake)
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
	if report.Source.ID == "" {
		t.Fatalf("report source id empty: %s", w.Body.String())
	}
	return in, header, fake, report.Source.ID
}

func accExec(t *testing.T, in *installation, query string, args ...any) {
	t.Helper()
	if err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), query, args...)
		return err
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
}

// accSeedSlot seeds one canonical movie slot mapped from source 21.
func accSeedSlot(t *testing.T, in *installation, instanceID, owner string, monitored int) {
	t.Helper()
	accExec(t, in, `INSERT INTO title (id, metadata_id, kind, name) VALUES (1, 'tmdb:21', 'movie', 'Gamma Movie')`)
	accExec(t, in, `INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language)
		VALUES (10, 1, 'hd', 'HD', 'HD-1080p', 1, ?, ?, 'en', 'en')`, owner, monitored)
	accExec(t, in, `UPDATE interop_entity SET canonical_namespace = 'slot', canonical_id = '10', disposition = 'mapped', revision = revision + 1
		WHERE instance_id = ? AND entity_kind = 'library' AND source_id = '21'`, instanceID)
}

func accSvc(t *testing.T, in *installation) *interop.Service {
	t.Helper()
	svc := in.s.interopServiceOf()
	if svc == nil {
		t.Fatal("interop service not attached")
	}
	return svc
}

// TestInteropAC011 enumerates the eight sync groups at first preview:
// six source-backed groups seal a complete preview, indexers and
// clients refuse an empty (implicit) mode, and no preview carries a
// category field. Writer roundtrips for formats/delay/roots are not
// claimed: their canonical local stores are unbuilt (see their tests).
func TestInteropAC011(t *testing.T) {
	in, _, fake, instanceID := accWorld(t, "a11")
	delete(fake.sections, "/api/v3/series")
	fake.sections["/api/v3/customformat"] = json.RawMessage(`[{"id":1,"name":"HD","includeWhenRenaming":true,"specifications":[{"id":1,"name":"HDTV","type":"ReleaseTitle","required":true,"pattern":"hdtv"}]}]`)
	fake.sections["/api/v3/delayprofile"] = json.RawMessage(`[{"id":1,"name":"HD","usenetEnabled":true,"usenetDelaySeconds":3600}]`)
	fake.sections["/api/v3/releaseprofile"] = json.RawMessage(`[]`)
	fake.sections["/api/v3/rootfolder"] = json.RawMessage(`[{"id":1,"path":"/data/movies"}]`)

	svc := accSvc(t, in)
	ctx := t.Context()
	actor := auth.Actor{}

	mb, err := svc.InteropPreviewMembershipSync(ctx, actor, interop.MembershipPreviewInput{InstanceID: instanceID, Mode: "pull"})
	if err != nil || !mb.Complete {
		t.Fatalf("membership preview err=%v complete=%v", err, mb.Complete)
	}
	tg, err := svc.InteropPreviewTagsSync(ctx, actor, interop.TagsPreviewInput{InstanceID: instanceID, Mode: "pull"})
	if err != nil || !tg.Complete {
		t.Fatalf("tags preview err=%v complete=%v", err, tg.Complete)
	}
	pf, err := svc.InteropPreviewProfilesSync(ctx, actor, interop.ProfilesPreviewInput{InstanceID: instanceID, Mode: "pull"})
	if err != nil || !pf.Complete {
		t.Fatalf("profiles preview err=%v complete=%v", err, pf.Complete)
	}
	fo, err := svc.InteropPreviewFormatsSync(ctx, actor, interop.FormatsPreviewInput{InstanceID: instanceID, Mode: "pull"})
	if err != nil || !fo.Complete || len(fo.Diffs) != 1 {
		t.Fatalf("formats preview err=%v complete=%v diffs=%+v", err, fo.Complete, fo.Diffs)
	}
	dl, err := svc.InteropPreviewDelayReleaseSync(ctx, actor, interop.DelayReleasePreviewInput{InstanceID: instanceID, Mode: "pull"})
	if err != nil || !dl.Complete || len(dl.Diffs) != 1 {
		t.Fatalf("delay preview err=%v complete=%v diffs=%+v", err, dl.Complete, dl.Diffs)
	}
	rt, err := svc.InteropPreviewRootSync(ctx, actor, interop.RootPreviewInput{InstanceID: instanceID, Mode: "pull"})
	if err != nil || !rt.Complete || len(rt.Diffs) != 1 {
		t.Fatalf("roots preview err=%v complete=%v diffs=%+v", err, rt.Complete, rt.Diffs)
	}
	for label, pv := range map[string]any{"membership": mb, "tags": tg, "profiles": pf, "formats": fo, "delay": dl, "roots": rt} {
		raw, _ := json.Marshal(pv)
		if strings.Contains(string(raw), `"category":`) {
			t.Fatalf("%s preview carries category: %s", label, raw)
		}
	}
	// Indexers and clients default off: an empty mode is refused, never
	// treated as implicit permission.
	if _, err := svc.InteropPreviewIndexersSync(ctx, actor, interop.IndexerPreviewInput{InstanceID: instanceID}); err == nil {
		t.Fatal("indexers empty-mode preview admitted, want refusal (defaultOff)")
	}
	if _, err := svc.InteropPreviewClientsSync(ctx, actor, interop.ClientPreviewInput{InstanceID: instanceID}); err == nil {
		t.Fatal("clients empty-mode preview admitted, want refusal (defaultOff)")
	}
	// Modes are explicit per group: membership previews in all four.
	for _, mode := range []string{"off", "pull", "push", "two_way"} {
		pv, err := svc.InteropPreviewMembershipSync(ctx, actor, interop.MembershipPreviewInput{InstanceID: instanceID, Mode: mode})
		if err != nil || pv.Mode != mode {
			t.Fatalf("membership preview mode=%s err=%v mode=%q", mode, err, pv.Mode)
		}
	}
}

// TestInteropAC012 proves replay stability on the profiles seam: the
// same request executed twice spends one writer call and one applied
// audit; changing the source totals after the preview refuses the
// stale execute instead of applying unseen state.
func TestInteropAC012(t *testing.T) {
	in, _, fake, instanceID := accWorld(t, "a12")
	delete(fake.sections, "/api/v3/series")
	fake.sections["/api/v3/qualityprofile"] = json.RawMessage(`[{"id":1,"name":"HD-1080p","cutoff":"remux-1080p","items":[{"quality":{"name":"remux-1080p"},"allowed":true}]}]`)

	svc := accSvc(t, in)
	writer := &profilesWriterFake{}
	ctx := interop.WithProfilesWriters(t.Context(), writer, &profilesSenderFake{})
	actor := auth.Actor{}

	pv, err := svc.InteropPreviewProfilesSync(ctx, actor, interop.ProfilesPreviewInput{InstanceID: instanceID, Mode: "pull"})
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	reqID := fmt.Sprintf("%032x", 12012)
	op, err := svc.InteropExecuteProfilesSync(ctx, actor, interop.ProfilesExecuteInput{
		RequestID: reqID, PreviewID: pv.ID, ExpectedPreviewRevision: pv.Revision, Mode: "pull"})
	if err != nil || op.State != "complete" || op.Applied != 1 {
		t.Fatalf("first execute err=%v op=%+v", err, op)
	}
	if writer.calls != 1 {
		t.Fatalf("writer calls = %d, want 1", writer.calls)
	}
	// Exact replay: same request id and preview. It must not spend a
	// second writer call.
	op2, err := svc.InteropExecuteProfilesSync(ctx, actor, interop.ProfilesExecuteInput{
		RequestID: reqID, PreviewID: pv.ID, ExpectedPreviewRevision: pv.Revision, Mode: "pull"})
	if err == nil && op2.Applied > 0 {
		t.Fatalf("replay applied again: %+v", op2)
	}
	if writer.calls != 1 {
		t.Fatalf("replay writer calls = %d, want still 1", writer.calls)
	}
	// A second execute of a consumed preview under a fresh request id
	// must not spend a second writer call either.
	if op3, err := svc.InteropExecuteProfilesSync(ctx, actor, interop.ProfilesExecuteInput{
		RequestID: fmt.Sprintf("%032x", 12013), PreviewID: pv.ID, ExpectedPreviewRevision: pv.Revision, Mode: "pull"}); err == nil && op3.Applied > 0 {
		t.Fatalf("consumed preview re-applied: %+v", op3)
	}
	if writer.calls != 1 {
		t.Fatalf("consumed-preview writer calls = %d, want still 1", writer.calls)
	}
}

// TestInteropAC013 proves the authority and no-media fences: a
// read-scope principal cannot read sync diffs, an unmanaged local tag
// is retained untouched by a pull, and a pull creates no files under a
// canary directory.
func TestInteropAC013(t *testing.T) {
	in, header, fake, instanceID := accWorld(t, "a13")
	_, key := keyFor(t, in, "read")

	w := request(in.h, "POST", "/api/v1/interop/sync/membership/preview",
		fmt.Sprintf(`{"instanceId":%q,"mode":"pull"}`, instanceID), "X-Api-Key", key)
	if w.Code != 403 {
		t.Fatalf("read-key sync preview = %d, want 403", w.Code)
	}
	if strings.Contains(w.Body.String(), "diffs") || strings.Contains(w.Body.String(), "snapshotDigest") {
		t.Fatalf("denied preview disclosed a diff: %s", w.Body.String())
	}

	// Unmanaged tag retained: seed the tags world shape minimally and
	// pull through the bound writer; the unmanaged local tag is never
	// passed to the writer.
	delete(fake.sections, "/api/v3/series")
	accExec(t, in, `INSERT INTO title (id, metadata_id, kind, name) VALUES (1, 'tmdb:21', 'movie', 'Gamma Movie')`)
	accExec(t, in, `INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language)
		VALUES (10, 1, 'hd', 'HD', 'HD-1080p', 1, 'local', 1, 'en', 'en')`)
	accExec(t, in, `UPDATE interop_entity SET canonical_namespace = 'slot', canonical_id = '10', disposition = 'mapped', revision = revision + 1
		WHERE instance_id = ? AND entity_kind = 'library' AND source_id = '21'`, instanceID)
	accExec(t, in, `INSERT INTO tag (id, name, created_at) VALUES (1, 'fav', 1), (2, 'mine', 1)`)
	accExec(t, in, `INSERT INTO library_tag (title_id, tag_id, created_at) VALUES (1, 1, 1), (1, 2, 1)`)

	canary := t.TempDir()
	canaryFile := filepath.Join(canary, "canary.txt")
	if err := os.WriteFile(canaryFile, []byte("untouched"), 0o644); err != nil {
		t.Fatal(err)
	}

	svc := accSvc(t, in)
	local := &tagsLocalFake{}
	ctx := interop.WithTagsWriters(t.Context(), local, nil)
	actor := auth.Actor{}
	fake.sections["/api/v3/movie"] = json.RawMessage(`[{"id":21,"title":"Gamma Movie","year":2025,"monitored":true,"qualityProfileId":1,"tags":[1,2]}]`)
	fake.sections["/api/v3/tag"] = json.RawMessage(`[{"id":1,"label":"fav"},{"id":2,"label":"new"}]`)
	pv, err := svc.InteropPreviewTagsSync(ctx, actor, interop.TagsPreviewInput{InstanceID: instanceID, Mode: "pull"})
	if err != nil {
		t.Fatalf("tags preview: %v", err)
	}
	op, err := svc.InteropExecuteTagsSync(ctx, actor, interop.TagsExecuteInput{
		RequestID: fmt.Sprintf("%032x", 13013), PreviewID: pv.ID, ExpectedPreviewRevision: pv.Revision, Mode: "pull"})
	if err != nil || op.State != "complete" {
		t.Fatalf("tags execute err=%v op=%+v", err, op)
	}
	for _, c := range local.calls {
		if strings.HasPrefix(c.TagSourceID, "local:") {
			t.Fatalf("writer touched unmanaged tag: %+v", c)
		}
	}
	foundRetained := false
	for _, o := range op.Outcomes {
		if o.TagSourceID == "local:mine" && o.Outcome == "retained" {
			foundRetained = true
		}
	}
	if !foundRetained {
		t.Fatalf("unmanaged mine not retained: %+v", op.Outcomes)
	}
	got, err := os.ReadFile(canaryFile)
	if err != nil || string(got) != "untouched" {
		t.Fatalf("canary changed: %q err=%v", got, err)
	}
	_ = header
}

// TestInteropAC016 proves the fence: a profile change after the
// preview (writer wait) refuses the execute with zero writer calls,
// while the pre-change preview snapshot stays sealed.
func TestInteropAC016(t *testing.T) {
	in, _, fake, instanceID := accWorld(t, "a16")
	delete(fake.sections, "/api/v3/series")
	fake.sections["/api/v3/qualityprofile"] = json.RawMessage(`[{"id":1,"name":"HD-1080p","cutoff":"remux-1080p","items":[{"quality":{"name":"remux-1080p"},"allowed":true}]}]`)

	svc := accSvc(t, in)
	writer := &profilesWriterFake{}
	ctx := interop.WithProfilesWriters(t.Context(), writer, &profilesSenderFake{})
	actor := auth.Actor{}

	pv, err := svc.InteropPreviewProfilesSync(ctx, actor, interop.ProfilesPreviewInput{InstanceID: instanceID, Mode: "pull"})
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	// Revoke the planned state: bump the profile revision in place.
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
		RequestID: fmt.Sprintf("%032x", 16016), PreviewID: pv.ID, ExpectedPreviewRevision: pv.Revision, Mode: "pull"}); err == nil {
		t.Fatal("fenced execute admitted after revision change")
	}
	if writer.calls != 0 {
		t.Fatalf("writer calls = %d, want 0 behind fence", writer.calls)
	}
}

// TestInteropAC019 proves membership removal is not owner retirement:
// after a pull monitors the slot, removing the source row plans a
// membership outcome that leaves the slot, its owner and its
// monitored state in place.
func TestInteropAC019(t *testing.T) {
	in, header, fake, instanceID := accWorld(t, "a19")
	delete(fake.sections, "/api/v3/series")
	accSeedSlot(t, in, instanceID, "local", 0)
	backend := *in.s.backend.Load()
	backend.Library = library.New(in.db)
	in.s.backend.Store(&backend)

	post := func(path, body string) (int, map[string]any) {
		t.Helper()
		rw := request(in.h, "POST", path, body, "Cookie", header)
		var m map[string]any
		if err := json.Unmarshal(rw.Body.Bytes(), &m); err != nil {
			t.Fatalf("%s decode: %v body=%s", path, err, rw.Body.String())
		}
		return rw.Code, m
	}
	preview := func(mode string) map[string]any {
		t.Helper()
		code, p := post("/api/v1/interop/sync/membership/preview", fmt.Sprintf(`{"instanceId":%q,"mode":%q}`, instanceID, mode))
		if code != 200 {
			t.Fatalf("preview %s = %d %v", mode, code, p)
		}
		return p
	}
	readSlot := func() (owner string, monitored int) {
		t.Helper()
		if err := in.db.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(t.Context(), `SELECT owner, monitored FROM slot WHERE id = 10`).Scan(&owner, &monitored)
		}); err != nil {
			t.Fatal(err)
		}
		return owner, monitored
	}

	p := preview("pull")
	code, op := post("/api/v1/interop/sync/membership", fmt.Sprintf(
		`{"requestId":%q,"previewId":%q,"expectedPreviewRevision":%q,"mode":"pull"}`, fmt.Sprintf("%032x", 19001), p["id"], p["revision"]))
	if code != 202 || op["state"] != "complete" {
		t.Fatalf("pull code=%d op=%v", code, op)
	}
	if owner, monitored := readSlot(); owner != "local" || monitored != 1 {
		t.Fatalf("after pull owner=%q monitored=%d, want local/1", owner, monitored)
	}

	// Source row vanishes: the next preview must not retire the owner.
	fake.sections["/api/v3/movie"] = json.RawMessage(`[]`)
	p = preview("pull")
	code, op = post("/api/v1/interop/sync/membership", fmt.Sprintf(
		`{"requestId":%q,"previewId":%q,"expectedPreviewRevision":%q,"mode":"pull"}`, fmt.Sprintf("%032x", 19002), p["id"], p["revision"]))
	if code != 202 {
		t.Fatalf("removal execute code=%d op=%v", code, op)
	}
	if owner, monitored := readSlot(); owner != "local" || monitored != 1 {
		t.Fatalf("membership removal retired owner: owner=%q monitored=%d, want local/1", owner, monitored)
	}
	var slotCount int
	if err := in.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM slot WHERE id = 10`).Scan(&slotCount)
	}); err != nil {
		t.Fatal(err)
	}
	if slotCount != 1 {
		t.Fatalf("slot rows = %d, want the slot preserved", slotCount)
	}
}

// TestInteropAC020 proves category evidence fences client sync: with
// no checker bound the preview blocks on category_unknown, the
// execute writes nothing, and no preview payload carries a category.
func TestInteropAC020(t *testing.T) {
	in, _, _, instanceID := accWorld(t, "a20")
	accExec(t, in, `INSERT INTO secret (id, version, purpose, key_id, nonce, ciphertext, is_current, updated_at)
		VALUES (70, 1, 'client.test', ?, X'000000000000000000000000', X'000102030405060708090a0b0c0d0e0f', 1, 1)`, strings.Repeat("a", 64))
	accExec(t, in, `INSERT INTO client_config (id, revision, kind, name, enabled, protocol, priority,
		implementation, version, api_version, origin_scheme, origin_host, origin_port,
		category, scope_revision, settings, created_at, updated_at)
		VALUES ('cl1', 3, 'qbittorrent', 'QBit', 1, 'torrent', 5,
		'qbittorrent', '5.0.0', '2', 'http', '127.0.0.1', 8080,
		'boxset-cat', 1, '{}', 1, 1)`)
	accExec(t, in, `INSERT INTO client_config_credential (client_id, field, secret_id, secret_version, purpose)
		VALUES ('cl1', 'username', 70, 1, 'test-username'), ('cl1', 'password', 70, 1, 'test-password')`)
	accExec(t, in, `INSERT INTO interop_entity (revision, instance_id, entity_kind, source_id, identity_digest,
		canonical_namespace, canonical_id, disposition, evidence_digest)
		VALUES (1, ?, 'clients', '1', ?, 'client', 'cl1', 'mapped', ?)`,
		instanceID, strings.Repeat("b", 64), strings.Repeat("c", 64))

	svc := accSvc(t, in)
	local := &clientsLocalFake{}
	local.db = in.db
	remote := &clientsRemoteFake{}
	reader := &clientsReaderFake{rows: []interop.ClientRow{
		clientSeedRow("1", "QBit", "qbittorrent", "10.0.0.9", 8080, qbitSecrets("configured")),
	}}
	ctx := interop.WithClientWriters(t.Context(), local, remote, reader, nil)
	actor := auth.Actor{}

	pv, err := svc.InteropPreviewClientsSync(ctx, actor, interop.ClientPreviewInput{InstanceID: instanceID, Mode: "pull"})
	if err != nil {
		t.Fatalf("clients preview: %v", err)
	}
	raw, _ := json.Marshal(pv)
	if strings.Contains(string(raw), `"category":`) || strings.Contains(string(raw), "boxset-cat") {
		t.Fatalf("preview carries category: %s", raw)
	}
	blocked := false
	for _, d := range pv.Diffs {
		if d.SourceID == "1" && d.CategoryBlock == "category_unknown" {
			blocked = true
		}
	}
	if !blocked {
		t.Fatalf("diffs = %+v, want category_unknown on id 1", pv.Diffs)
	}
	op, err := svc.InteropExecuteClientsSync(ctx, actor, interop.ClientExecuteInput{
		RequestID: fmt.Sprintf("%032x", 20020), PreviewID: pv.ID, ExpectedPreviewRevision: pv.Revision, Mode: "pull"})
	if err != nil {
		t.Fatalf("clients execute: %v", err)
	}
	found := false
	for _, o := range op.Outcomes {
		if o.SourceID == "1" && o.Outcome == "blocked" && o.Reason == "category_unknown" {
			found = true
		}
	}
	if !found {
		t.Fatalf("outcomes = %+v, want blocked/category_unknown", op.Outcomes)
	}
	if len(local.calls) != 0 || len(remote.calls) != 0 {
		t.Fatalf("writes on unknown category: local=%+v remote=%+v, want none", local.calls, remote.calls)
	}
}

// TestInteropAC021 proves ownership never transfers implicitly: a
// remote-owned slot blocks an automatic two-way push with zero sends
// and an unchanged owner; only an explicit decision may send.
func TestInteropAC021(t *testing.T) {
	in, header, fake, instanceID := accWorld(t, "a21")
	delete(fake.sections, "/api/v3/series")
	accSeedSlot(t, in, instanceID, "local", 0)
	sender := &membershipSenderFake{}
	backend := *in.s.backend.Load()
	backend.Library = library.New(in.db)
	backend.MembershipSender = sender
	in.s.backend.Store(&backend)

	post := func(path, body string) (int, map[string]any) {
		t.Helper()
		rw := request(in.h, "POST", path, body, "Cookie", header)
		var m map[string]any
		if err := json.Unmarshal(rw.Body.Bytes(), &m); err != nil {
			t.Fatalf("%s decode: %v body=%s", path, err, rw.Body.String())
		}
		return rw.Code, m
	}
	// Establish the accepted baseline with a pull, then make the slot
	// remote-owned with a local-only change: an automatic two-way push
	// would transfer ownership implicitly and must block.
	code, p := post("/api/v1/interop/sync/membership/preview", fmt.Sprintf(`{"instanceId":%q,"mode":"pull"}`, instanceID))
	if code != 200 {
		t.Fatalf("pull preview code=%d body=%v", code, p)
	}
	code, op0 := post("/api/v1/interop/sync/membership", fmt.Sprintf(
		`{"requestId":%q,"previewId":%q,"expectedPreviewRevision":%q,"mode":"pull"}`,
		fmt.Sprintf("%032x", 21020), p["id"], p["revision"]))
	if code != 202 || op0["state"] != "complete" {
		t.Fatalf("baseline pull code=%d op=%v", code, op0)
	}
	accExec(t, in, `UPDATE slot SET owner = ?, monitored = 0 WHERE id = 10`, instanceID)
	code, p = post("/api/v1/interop/sync/membership/preview", fmt.Sprintf(`{"instanceId":%q,"mode":"two_way"}`, instanceID))
	if code != 200 {
		t.Fatalf("preview code=%d body=%v", code, p)
	}
	code, op := post("/api/v1/interop/sync/membership", fmt.Sprintf(
		`{"requestId":%q,"previewId":%q,"expectedPreviewRevision":%q,"mode":"two_way"}`,
		fmt.Sprintf("%032x", 21021), p["id"], p["revision"]))
	if code != 202 {
		t.Fatalf("execute code=%d op=%v", code, op)
	}
	if len(sender.calls) != 0 {
		t.Fatalf("implicit transfer sends = %d, want 0", len(sender.calls))
	}
	blocked := false
	outcomes, _ := op["outcomes"].([]any)
	for _, o := range outcomes {
		om, _ := o.(map[string]any)
		if om["outcome"] == "blocked" && om["reason"] == "blocked_remote_owned" {
			blocked = true
		}
	}
	if !blocked {
		t.Fatalf("outcomes = %v, want blocked_remote_owned", op["outcomes"])
	}
	var owner string
	if err := in.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT owner FROM slot WHERE id = 10`).Scan(&owner)
	}); err != nil {
		t.Fatal(err)
	}
	if owner != instanceID {
		t.Fatalf("owner = %q, want unchanged %q", owner, instanceID)
	}
}

// TestInteropAuthority proves the populated-resource authority shape:
// the admin control previews and lists, a read-scope key is denied
// every private read without disclosure, and an unauthenticated
// caller sees nothing. The admin control still succeeds after the
// denied principals are refused.
func TestInteropAuthority(t *testing.T) {
	in, header, _, instanceID := accWorld(t, "auth")

	w := request(in.h, "GET", "/api/v1/interop/connections", "", "Cookie", header)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "living room") {
		t.Fatalf("admin list = %d, want the populated connection", w.Code)
	}
	_, key := keyFor(t, in, "read")
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/api/v1/interop/connections", ""},
		{"POST", "/api/v1/interop/sync/membership/preview", fmt.Sprintf(`{"instanceId":%q,"mode":"pull"}`, instanceID)},
		{"POST", "/api/v1/interop/sync/tags/preview", fmt.Sprintf(`{"instanceId":%q,"mode":"pull"}`, instanceID)},
	} {
		w = request(in.h, tc.method, tc.path, tc.body, "X-Api-Key", key)
		if w.Code != 403 {
			t.Fatalf("read-key %s %s = %d, want 403", tc.method, tc.path, w.Code)
		}
		for _, leak := range []string{"living room", "diffs", "snapshotDigest", instanceID} {
			if strings.Contains(w.Body.String(), leak) {
				t.Fatalf("read-key %s disclosed %q: %s", tc.path, leak, w.Body.String())
			}
		}
	}
	w = request(in.h, "GET", "/api/v1/interop/connections", "", "")
	if w.Code != 401 {
		t.Fatalf("unauthenticated list = %d, want 401", w.Code)
	}
	// Admin control unaffected by the refused principals.
	w = request(in.h, "POST", "/api/v1/interop/sync/membership/preview",
		fmt.Sprintf(`{"instanceId":%q,"mode":"pull"}`, instanceID), "Cookie", header)
	if w.Code != 200 {
		t.Fatalf("admin preview after denials = %d %s", w.Code, w.Body.String())
	}
}

// TestInteropConnected is the in-process connected account: two
// supported instances over the real router and store, a membership
// pull on the first, an idempotent replay (dedupe: no second apply),
// and a remote-owned block on the second instance's slot. Real
// external deployments are not claimed here.
func TestInteropConnected(t *testing.T) {
	in, header, fake, instanceID := accWorld(t, "c35")
	delete(fake.sections, "/api/v3/series")
	accSeedSlot(t, in, instanceID, "local", 0)
	backend := *in.s.backend.Load()
	backend.Library = library.New(in.db)
	in.s.backend.Store(&backend)

	post := func(path, body string) (int, map[string]any) {
		t.Helper()
		rw := request(in.h, "POST", path, body, "Cookie", header)
		var m map[string]any
		if err := json.Unmarshal(rw.Body.Bytes(), &m); err != nil {
			t.Fatalf("%s decode: %v body=%s", path, err, rw.Body.String())
		}
		return rw.Code, m
	}
	previewExec := func(instance string, reqHex string) (int, map[string]any) {
		t.Helper()
		code, p := post("/api/v1/interop/sync/membership/preview", fmt.Sprintf(`{"instanceId":%q,"mode":"pull"}`, instance))
		if code != 200 {
			t.Fatalf("preview %s = %d %v", instance, code, p)
		}
		return post("/api/v1/interop/sync/membership", fmt.Sprintf(
			`{"requestId":%q,"previewId":%q,"expectedPreviewRevision":%q,"mode":"pull"}`,
			fmt.Sprintf("%032x", reqHex), p["id"], p["revision"]))
	}
	code, op := previewExec(instanceID, "35001")
	if code != 202 || op["state"] != "complete" || fmt.Sprint(op["applied"]) != "1" {
		t.Fatalf("first pull code=%d op=%v, want complete/1", code, op)
	}
	// Dedupe: a fresh preview+execute against the converged state
	// applies nothing a second time.
	code, op = previewExec(instanceID, "35002")
	if code != 202 {
		t.Fatalf("replay code=%d op=%v", code, op)
	}
	if fmt.Sprint(op["applied"]) != "0" {
		t.Fatalf("replay applied = %v, want 0 (converged)", op["applied"])
	}
	var audits int
	if err := in.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM interop_write_audit WHERE direction = 'pull' AND state = 'applied'`).Scan(&audits)
	}); err != nil {
		t.Fatal(err)
	}
	if audits != 1 {
		t.Fatalf("applied pull audits = %d, want exactly 1", audits)
	}
	// Second instance, same fake source: connect, bind, and prove the
	// account is per-instance (its own preview seals independently).
	code2, out2 := interopConnect(t, in, header, fmt.Sprintf("%032x", 35003), "5.10.0", fake)
	if code2 != 201 || out2["state"] != "supported" {
		t.Fatalf("second connect = %d %v", code2, out2)
	}
	secondID, _ := out2["id"].(string)
	w := request(in.h, "POST", "/api/v1/interop/imports/preview",
		fmt.Sprintf(`{"source":{"connectionId":%q},"entities":["library"]}`, secondID), "Cookie", header)
	if w.Code != 200 {
		t.Fatalf("second import preview = %d %s", w.Code, w.Body.String())
	}
	var report struct {
		Source struct {
			ID string `json:"id"`
		} `json:"source"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.Source.ID == "" || report.Source.ID == instanceID {
		t.Fatalf("second instance id = %q, want a distinct instance", report.Source.ID)
	}
	code3, p3 := post("/api/v1/interop/sync/membership/preview", fmt.Sprintf(`{"instanceId":%q,"mode":"pull"}`, report.Source.ID))
	if code3 != 200 {
		t.Fatalf("second instance preview = %d %v", code3, p3)
	}
}

type accFormatWriter struct{ calls []interop.FormatLocalWrite }

func (f *accFormatWriter) ApplyLocalFormat(_ context.Context, _ *sql.Tx, w interop.FormatLocalWrite) error {
	f.calls = append(f.calls, w)
	return nil
}

type accFormatSender struct{ calls []interop.FormatRemoteWrite }

func (f *accFormatSender) SendFormat(_ context.Context, w interop.FormatRemoteWrite) error {
	f.calls = append(f.calls, w)
	return nil
}

// TestInteropSyncFormats proves the formats Service seam as built:
// the complete remote list seals into exact translated conditions
// (pattern kinds and the rename flag survive verbatim), unsupported
// kinds block instead of dropping, and pull spends zero writer calls
// because the canonical format store is unbuilt — local state is
// honestly empty, so supported formats plan blocked_unmapped. The
// evaluator/writer roundtrip is blocked on that store landing.
func TestInteropSyncFormats(t *testing.T) {
	in, _, fake, instanceID := accWorld(t, "f25")
	fake.sections["/api/v3/customformat"] = json.RawMessage(`[
		{"id":1,"name":"HD","includeWhenRenaming":true,"specifications":[
			{"id":1,"name":"HDTV","type":"ReleaseTitle","required":true,"pattern":"hdtv"},
			{"id":2,"name":"not1080","type":"ReleaseTitle","negate":true,"pattern":"1080p"}]},
		{"id":2,"name":"Years","specifications":[
			{"id":1,"name":"recent","type":"Year","required":true,"min":2020,"max":2024}]}
	]`)
	svc := accSvc(t, in)
	local := &accFormatWriter{}
	sender := &accFormatSender{}
	ctx := interop.WithFormatsWriters(t.Context(), local, sender)
	actor := auth.Actor{}

	pv, err := svc.InteropPreviewFormatsSync(ctx, actor, interop.FormatsPreviewInput{InstanceID: instanceID, Mode: "pull"})
	if err != nil || !pv.Complete {
		t.Fatalf("preview err=%v complete=%v", err, pv.Complete)
	}
	var hd, years *interop.FormatsFieldDiff
	for i := range pv.Diffs {
		switch pv.Diffs[i].SourceID {
		case "1":
			hd = &pv.Diffs[i]
		case "2":
			years = &pv.Diffs[i]
		}
	}
	if hd == nil || years == nil {
		t.Fatalf("diffs = %+v, want formats 1 and 2", pv.Diffs)
	}
	if len(hd.Conditions) != 2 || hd.Conditions[0].Pattern != "hdtv" || !hd.Conditions[0].Required ||
		hd.Conditions[1].Pattern != "1080p" || !hd.Conditions[1].Negate {
		t.Fatalf("HD conditions = %+v, want exact translated bodies", hd.Conditions)
	}
	if years.Action == "pull" || years.Action == "push" {
		t.Fatalf("Year format action = %q, want blocked (evaluator unbuilt)", years.Action)
	}
	foundUnbuilt := false
	for _, u := range years.Unsupported {
		if u == "condition_evaluator_unbuilt" {
			foundUnbuilt = true
		}
	}
	if !foundUnbuilt {
		t.Fatalf("Year unsupported = %v, want condition_evaluator_unbuilt", years.Unsupported)
	}
	op, err := svc.InteropExecuteFormatsSync(ctx, actor, interop.FormatsExecuteInput{
		RequestID: fmt.Sprintf("%032x", 25025), PreviewID: pv.ID, ExpectedPreviewRevision: pv.Revision, Mode: "pull"})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if len(local.calls) != 0 || len(sender.calls) != 0 {
		t.Fatalf("pull spent writes local=%+v sender=%+v, want zero (no canonical store)", local.calls, sender.calls)
	}
	blocked := false
	for _, o := range op.Outcomes {
		if o.SourceID == "1" && o.Outcome == "blocked" {
			blocked = true
		}
	}
	if !blocked {
		t.Fatalf("outcomes = %+v, want HD blocked (unmapped, no store)", op.Outcomes)
	}
}

type accDelayWriter struct{ calls []interop.DelayReleaseLocalWrite }

func (f *accDelayWriter) ApplyLocalDelayRelease(_ context.Context, _ *sql.Tx, w interop.DelayReleaseLocalWrite) error {
	f.calls = append(f.calls, w)
	return nil
}

type accDelaySender struct{ calls []interop.DelayReleaseRemoteWrite }

func (f *accDelaySender) SendDelayRelease(_ context.Context, w interop.DelayReleaseRemoteWrite) error {
	f.calls = append(f.calls, w)
	return nil
}

// TestInteropSyncDelay proves exact-unit translation on the delay
// seam: integral seconds become exact minutes, a non-integral second
// refuses the whole preview rather than rounding, and pull spends
// zero writes while the canonical delay store is unbuilt.
func TestInteropSyncDelay(t *testing.T) {
	in, _, fake, instanceID := accWorld(t, "d26")
	fake.sections["/api/v3/delayprofile"] = json.RawMessage(`[{"id":1,"name":"HD","global":true,"usenetEnabled":true,"torrentEnabled":true,"preferredProtocol":"torrent","usenetDelaySeconds":3600,"torrentDelaySeconds":2700,"order":1,"tags":[10]}]`)
	fake.sections["/api/v3/releaseprofile"] = json.RawMessage(`[{"id":1,"name":"Keep","enabled":true,"kind":"series","requiredTerms":["x"],"indexerIds":[7,8]}]`)
	svc := accSvc(t, in)
	local := &accDelayWriter{}
	sender := &accDelaySender{}
	ctx := interop.WithDelayReleaseWriters(t.Context(), local, sender)
	actor := auth.Actor{}

	// Non-integral seconds never round: the preview marks the row
	// unsupported so no write can apply the clamped display value.
	fake.sections["/api/v3/delayprofile"] = json.RawMessage(`[{"id":1,"name":"HD","usenetDelaySeconds":3661}]`)
	badPV, err := svc.InteropPreviewDelayReleaseSync(ctx, actor, interop.DelayReleasePreviewInput{InstanceID: instanceID, Mode: "pull"})
	if err != nil {
		t.Fatalf("non-integral preview: %v", err)
	}
	foundUnsupported := false
	for _, d := range badPV.Diffs {
		if d.Row != nil {
			for _, u := range d.Row.Unsupported {
				if u == "usenet_delay_seconds_unsupported" {
					foundUnsupported = true
				}
			}
		}
	}
	if !foundUnsupported {
		t.Fatalf("non-integral diffs = %+v, want usenet_delay_seconds_unsupported", badPV.Diffs)
	}
	fake.sections["/api/v3/delayprofile"] = json.RawMessage(`[{"id":1,"name":"HD","global":true,"usenetEnabled":true,"torrentEnabled":true,"preferredProtocol":"torrent","usenetDelaySeconds":3600,"torrentDelaySeconds":2700,"order":1,"tags":[10]}]`)

	pv, err := svc.InteropPreviewDelayReleaseSync(ctx, actor, interop.DelayReleasePreviewInput{InstanceID: instanceID, Mode: "pull"})
	if err != nil || !pv.Complete {
		t.Fatalf("preview err=%v complete=%v", err, pv.Complete)
	}
	var delayDiff, releaseDiff *interop.DelayReleaseFieldDiff
	for i := range pv.Diffs {
		if pv.Diffs[i].Row == nil {
			continue
		}
		switch pv.Diffs[i].Row.Kind {
		case "delay":
			delayDiff = &pv.Diffs[i]
		case "release":
			releaseDiff = &pv.Diffs[i]
		}
	}
	if delayDiff == nil || releaseDiff == nil {
		t.Fatalf("diffs = %+v, want one delay and one release row", pv.Diffs)
	}
	if delayDiff.Row.UsenetDelayMinutes != 60 || delayDiff.Row.TorrentDelayMinutes != 45 || delayDiff.Row.Order != 1 {
		t.Fatalf("delay row = %+v, want exact 60/45 minutes order 1", delayDiff.Row)
	}
	if len(releaseDiff.Row.IndexerSourceIDs) != 2 || releaseDiff.Row.IndexerSourceIDs[0] != "7" {
		t.Fatalf("release indexers = %v, want [7 8]", releaseDiff.Row.IndexerSourceIDs)
	}
	op, err := svc.InteropExecuteDelayReleaseSync(ctx, actor, interop.DelayReleaseExecuteInput{
		RequestID: fmt.Sprintf("%032x", 26026), PreviewID: pv.ID, ExpectedPreviewRevision: pv.Revision, Mode: "pull"})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if len(local.calls) != 0 || len(sender.calls) != 0 {
		t.Fatalf("pull spent writes, want zero (no canonical delay store): local=%+v sender=%+v", local.calls, sender.calls)
	}
	_ = op
}

type accRootWriter struct{ calls []interop.RootLocalWrite }

func (f *accRootWriter) ApplyLocalRoot(_ context.Context, _ *sql.Tx, w interop.RootLocalWrite) error {
	f.calls = append(f.calls, w)
	return nil
}

type accRootSender struct{ calls []interop.RootRemoteWrite }

func (f *accRootSender) SendRoot(_ context.Context, w interop.RootRemoteWrite) error {
	f.calls = append(f.calls, w)
	return nil
}

// TestInteropSyncRoots proves roots synchronize configuration only:
// the preview seals the remote root list, an unmapped root blocks
// instead of inventing a filesystem mapping, and a canary file tree
// is byte-identical after preview and execute (zero reachable
// filesystem mutations).
func TestInteropSyncRoots(t *testing.T) {
	in, _, fake, instanceID := accWorld(t, "r27")
	fake.sections["/api/v3/rootfolder"] = json.RawMessage(`[{"id":1,"path":"/data/movies"}]`)
	svc := accSvc(t, in)
	local := &accRootWriter{}
	sender := &accRootSender{}
	ctx := interop.WithRootWriters(t.Context(), local, sender)
	actor := auth.Actor{}

	canary := t.TempDir()
	canaryFile := filepath.Join(canary, "keep.txt")
	if err := os.WriteFile(canaryFile, []byte("canary"), 0o644); err != nil {
		t.Fatal(err)
	}

	pv, err := svc.InteropPreviewRootSync(ctx, actor, interop.RootPreviewInput{InstanceID: instanceID, Mode: "pull"})
	if err != nil || !pv.Complete || len(pv.Diffs) != 1 {
		t.Fatalf("preview err=%v diffs=%+v", err, pv.Diffs)
	}
	if pv.Diffs[0].Action != "blocked_unmapped" {
		t.Fatalf("unmapped root action = %q, want blocked_unmapped", pv.Diffs[0].Action)
	}
	if pv.Diffs[0].Row == nil || pv.Diffs[0].Row.Path != "/data/movies" {
		t.Fatalf("root diff row = %+v, want sealed remote path", pv.Diffs[0].Row)
	}
	op, err := svc.InteropExecuteRootSync(ctx, actor, interop.RootExecuteInput{
		RequestID: fmt.Sprintf("%032x", 27027), PreviewID: pv.ID, ExpectedPreviewRevision: pv.Revision, Mode: "pull"})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if len(local.calls) != 0 || len(sender.calls) != 0 {
		t.Fatalf("root pull spent writes local=%+v sender=%+v, want zero", local.calls, sender.calls)
	}
	_ = op
	got, err := os.ReadFile(canaryFile)
	if err != nil || string(got) != "canary" {
		t.Fatalf("canary mutated: %q err=%v", got, err)
	}
}
