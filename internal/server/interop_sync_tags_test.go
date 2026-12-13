package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/interop"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

type tagsLocalFake struct{ calls []interop.TagLocalWrite }

func (f *tagsLocalFake) ApplyLocalTag(_ context.Context, w interop.TagLocalWrite) error {
	f.calls = append(f.calls, w)
	return nil
}

var tagsReqSeq int

func tagsReqID() string {
	tagsReqSeq++
	return fmt.Sprintf("%032x", 9000+tagsReqSeq)
}

// TestInteropSyncTags proves the tags Service seam on the real store:
// a pull attach applies through the bound writer with causal audit, a
// stale preview refuses, a source removal stays unconfirmed until an
// explicit confirm_soft_delete, an unmanaged local tag is retained
// untouched, and a push with no bound sender stops with zero sends.
// The HTTP-level tail proves the same flows through the real router
// with the production Library writer bound, on the real store.
func TestInteropSyncTags(t *testing.T) {
	in, header, fake := interopWorld(t)
	delete(fake.sections, "/api/v3/series")
	code, out := interopConnect(t, in, header, fmt.Sprintf("%032x", 79), "5.10.0", fake)
	if code != 201 || out["state"] != "supported" {
		t.Fatalf("connect code=%d out=%v", code, out)
	}
	connID, _ := out["id"].(string)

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
		VALUES (10, 1, 'hd', 'HD', 'HD-1080p', 1, 'local', 1, 'en', 'en')`)
	exec(`UPDATE interop_entity SET canonical_namespace = 'slot', canonical_id = '10', disposition = 'mapped', revision = revision + 1
		WHERE instance_id = ? AND entity_kind = 'library' AND source_id = '21'`, instanceID)
	exec(`INSERT INTO tag (id, name, created_at) VALUES (1, 'fav', 1), (2, 'mine', 1)`)
	exec(`INSERT INTO library_tag (title_id, tag_id, created_at) VALUES (1, 1, 1), (1, 2, 1)`)

	svc := in.s.interopServiceOf()
	if svc == nil {
		t.Fatal("interop service not attached")
	}
	local := &tagsLocalFake{}
	ctx := interop.WithTagsWriters(t.Context(), local, nil)
	actor := auth.Actor{}

	preview := func(mode string) interop.TagsPreview {
		t.Helper()
		pv, err := svc.InteropPreviewTagsSync(ctx, actor, interop.TagsPreviewInput{InstanceID: instanceID, Mode: mode})
		if err != nil {
			t.Fatalf("tags preview %s: %v", mode, err)
		}
		return pv
	}
	execute := func(pv interop.TagsPreview, mode string, decisions []interop.TagsDecision) interop.TagsOperation {
		t.Helper()
		op, err := svc.InteropExecuteTagsSync(ctx, actor, interop.TagsExecuteInput{
			RequestID: tagsReqID(), PreviewID: pv.ID, ExpectedPreviewRevision: pv.Revision,
			Mode: mode, Decisions: decisions,
		})
		if err != nil {
			t.Fatalf("tags execute %s: %v", mode, err)
		}
		return op
	}
	findOutcome := func(op interop.TagsOperation, tagSourceID, outcome string) bool {
		for _, o := range op.Outcomes {
			if o.TagSourceID == tagSourceID && o.Outcome == outcome {
				return true
			}
		}
		return false
	}

	// Remote gains tag 2 ("new"); local already has unmanaged "mine".
	fake.sections["/api/v3/movie"] = json.RawMessage(`[{"id":21,"title":"Gamma Movie","year":2025,"monitored":true,"qualityProfileId":1,"tags":[1,2]}]`)
	fake.sections["/api/v3/tag"] = json.RawMessage(`[{"id":1,"label":"fav"},{"id":2,"label":"new"}]`)

	// Stale preview refuses: local facts move after the preview.
	pv := preview("pull")
	exec(`INSERT INTO tag (id, name, created_at) VALUES (3, 'new', 1)`)
	exec(`INSERT INTO library_tag (title_id, tag_id, created_at) VALUES (1, 3, 1)`)
	if _, err := svc.InteropExecuteTagsSync(ctx, actor, interop.TagsExecuteInput{
		RequestID: tagsReqID(), PreviewID: pv.ID, ExpectedPreviewRevision: pv.Revision, Mode: "pull",
	}); err == nil {
		t.Fatal("stale execute admitted")
	}
	exec(`DELETE FROM library_tag WHERE title_id = 1 AND tag_id = 3`)

	// Pull attaches tag 2 through the bound writer, with audit.
	pv = preview("pull")
	op := execute(pv, "pull", nil)
	if op.State != "complete" || op.Applied != 1 {
		t.Fatalf("pull op = %+v, want complete/1", op)
	}
	if len(local.calls) != 1 || local.calls[0].TagSourceID != "2" || !local.calls[0].Present || local.calls[0].TagName != "new" || local.calls[0].TitleID != 1 {
		t.Fatalf("writer calls = %+v, want one attach of tag 2/new on title 1", local.calls)
	}
	if !findOutcome(op, "local:mine", "retained") {
		t.Fatalf("unmanaged mine not retained: %+v", op.Outcomes)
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

	// Push with no bound sender stops truthfully: detach fav locally
	// against the activated baseline, then a two-way execute must not
	// complete and must not apply any push.
	exec(`DELETE FROM library_tag WHERE title_id = 1 AND tag_id = 1`)
	pv = preview("two_way")
	op = execute(pv, "two_way", nil)
	if op.State == "complete" {
		t.Fatalf("unbound-sender push completed: %+v", op)
	}
	for _, o := range op.Outcomes {
		if o.Action == "push" && o.Outcome == "applied" {
			t.Fatalf("push applied with no sender: %+v", o)
		}
	}
	exec(`INSERT INTO library_tag (title_id, tag_id, created_at) VALUES (1, 1, 1)`)
	// Source removal (known-empty remote): unconfirmed execute blocks,
	// explicit confirm detaches softly through the writer.
	fake.sections["/api/v3/movie"] = json.RawMessage(`[{"id":21,"title":"Gamma Movie","year":2025,"monitored":true,"qualityProfileId":1,"tags":[]}]`)
	// Local state still carries fav (tag 1); tag 2 was never written to
	// the DB by the fake, so only fav is a baselined local removal.
	pv = preview("pull")
	op = execute(pv, "pull", nil)
	if op.State != "review" {
		t.Fatalf("unconfirmed removal op = %+v, want review", op)
	}
	callsBefore := len(local.calls)
	op = execute(preview("pull"), "pull", []interop.TagsDecision{
		{SourceID: "21", TagSourceID: "1", Choice: "confirm_soft_delete"},
	})
	if !findOutcome(op, "1", "applied") {
		t.Fatalf("confirmed removal outcomes = %+v", op.Outcomes)
	}
	detached := false
	for _, c := range local.calls[callsBefore:] {
		if c.TagSourceID == "1" && !c.Present {
			detached = true
		}
		if strings.HasPrefix(c.TagSourceID, "local:") {
			t.Fatalf("writer touched unmanaged tag: %+v", c)
		}
	}
	if !detached {
		t.Fatalf("no soft detach written: %+v", local.calls[callsBefore:])
	}

	// HTTP level through the real router with the production writer
	// binding: pull attaches through Library.TagMovie on the real store.
	backend := *in.s.backend.Load()
	backend.Library = library.New(in.db)
	in.s.backend.Store(&backend)
	fake.sections["/api/v3/movie"] = json.RawMessage(`[{"id":21,"title":"Gamma Movie","year":2025,"monitored":true,"qualityProfileId":1,"tags":[1,2]}]`)
	fake.sections["/api/v3/tag"] = json.RawMessage(`[{"id":1,"label":"fav"},{"id":2,"label":"new"}]`)
	post := func(path, body string) (int, map[string]any) {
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
		code, p := post("/api/v1/interop/sync/tags/preview", fmt.Sprintf(`{"instanceId":%q,"mode":%q}`, instanceID, mode))
		if code != 200 {
			t.Fatalf("http tags preview mode=%s code=%d body=%v", mode, code, p)
		}
		return p
	}
	httpExecute := func(p map[string]any, mode string) (int, map[string]any) {
		t.Helper()
		return post("/api/v1/interop/sync/tags", fmt.Sprintf(`{"requestId":%q,"previewId":%q,"expectedPreviewRevision":%q,"mode":%q}`,
			tagsReqID(), p["id"], p["revision"], mode))
	}
	outcomeOf := func(op map[string]any, action, outcome string) (map[string]any, bool) {
		rows, _ := op["outcomes"].([]any)
		for _, r := range rows {
			m, _ := r.(map[string]any)
			if m["action"] == action && m["outcome"] == outcome {
				return m, true
			}
		}
		return nil, false
	}
	code2, op2 := httpExecute(httpPreview("pull"), "pull")
	if code2 != 202 || op2["state"] != "complete" {
		t.Fatalf("http pull code=%d op=%v, want 202 complete", code2, op2)
	}
	var newAttached int
	if err := in.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM library_tag lt JOIN tag t ON t.id = lt.tag_id WHERE lt.title_id = 1 AND t.name = 'new'`).Scan(&newAttached)
	}); err != nil {
		t.Fatal(err)
	}
	if newAttached != 1 {
		t.Fatalf("http pull attached 'new' count=%d, want 1 on real store", newAttached)
	}
	// Push with the remote sender unbound stops truthfully over HTTP:
	// a local-only detach is a push diff that must not complete.
	exec(`DELETE FROM library_tag WHERE title_id = 1 AND tag_id = 1`)
	code3, op3 := httpExecute(httpPreview("two_way"), "two_way")
	if code3 != 202 || op3["state"] == "complete" {
		t.Fatalf("http push code=%d op=%v, want 202 not complete", code3, op3)
	}
	stopped, found := outcomeOf(op3, "push", "stopped")
	if !found {
		t.Fatalf("http push outcomes = %v, want a stopped push outcome", op3["outcomes"])
	}
	if stopped["reason"] != "no_remote_sender" {
		t.Fatalf("http push stopped reason = %v, want no_remote_sender", stopped["reason"])
	}
}
