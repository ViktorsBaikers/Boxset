package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/interop"
)

type countingSender struct {
	calls int
	fail  bool
	last  interop.CorrectionRequest
}

func (c *countingSender) SendCorrection(_ context.Context, req interop.CorrectionRequest) error {
	c.calls++
	c.last = req
	if c.fail {
		return errors.New("transport lost")
	}
	return nil
}

type managerWorld struct {
	in        *installation
	header    string
	fake      *interopFakeFetcher
	sender    *countingSender
	instance  string
	entityID  string
	connID    string
	previewed bool
}

func managerSetup(t *testing.T) *managerWorld {
	t.Helper()
	in, header, fake := interopWorld(t)
	delete(fake.sections, "/api/v3/series")
	code, out := interopConnect(t, in, header, fmt.Sprintf("%032x", 77), "5.10.0", fake)
	if code != 201 || out["state"] != "supported" {
		t.Fatalf("connect code=%d out=%v", code, out)
	}
	mw := &managerWorld{in: in, header: header, fake: fake, sender: &countingSender{}}
	mw.connID, _ = out["id"].(string)
	backend := *in.s.backend.Load()
	backend.ManagerSender = mw.sender
	in.s.backend.Store(&backend)
	return mw
}

// importPreview runs the ordinary paused-adoption preview and binds the
// instance/entity identity the manager scope manages.
func (mw *managerWorld) importPreview(t *testing.T) {
	t.Helper()
	body := fmt.Sprintf(`{"source":{"connectionId":%q},"entities":["library","tags","quality_profiles"]}`, mw.connID)
	w := request(mw.in.h, "POST", "/api/v1/interop/imports/preview", body, "Cookie", mw.header)
	if w.Code != 200 {
		t.Fatalf("import preview = %d %s", w.Code, w.Body.String())
	}
	var report struct {
		Completeness string `json:"completeness"`
		Source       struct {
			ID string `json:"id"`
		} `json:"source"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.Completeness != "complete" {
		t.Fatalf("completeness = %q, want complete", report.Completeness)
	}
	mw.previewed = true
	err := mw.in.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(),
			`SELECT instance_id, CAST(id AS TEXT) FROM interop_entity WHERE entity_kind = 'library' ORDER BY id LIMIT 1`,
		).Scan(&mw.instance, &mw.entityID)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func (mw *managerWorld) post(t *testing.T, path, body string) (int, map[string]any) {
	t.Helper()
	w := request(mw.in.h, "POST", path, body, "Cookie", mw.header)
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s decode: %v (%s)", path, err, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "sentinel-secret") {
		t.Fatalf("%s carries a secret", path)
	}
	return w.Code, out
}

func (mw *managerWorld) preview(t *testing.T, fields string, scopeID string) map[string]any {
	t.Helper()
	scope := ""
	if scopeID != "" {
		scope = fmt.Sprintf(`"scopeId":%q,`, scopeID)
	}
	body := fmt.Sprintf(`{"instanceId":%q,"groupCode":"quality_profiles_definitions","declaredManager":"declared-manager","editLocation":"Settings > Profiles > HD",%s"fields":%s}`,
		mw.instance, scope, fields)
	code, out := mw.post(t, "/api/v1/interop/sync/preview", body)
	if code != 200 {
		t.Fatalf("manager preview = %d %v body=%s", code, out, body)
	}
	return out
}

var managerReqSeq int

func (mw *managerWorld) reassign(t *testing.T, preview map[string]any, scopeID, revision, fields, desired string) map[string]any {
	t.Helper()
	managerReqSeq++
	reqID := fmt.Sprintf("%032x", 9000+managerReqSeq)
	baseline, _ := preview["baselineDigest"].(string)
	if desired != "" {
		baseline = desired
	}
	// Baseline is server-computed; when the caller previews the exact field
	// set, preview baseline matches. Empty fields keep the scope baseline.
	scopePart := ""
	if scopeID != "" {
		scopePart = fmt.Sprintf(`"scopeId":%q,"expectedRevision":%q,`, scopeID, revision)
	}
	body := fmt.Sprintf(`{"requestId":%q,"previewId":%q,"expectedPreviewRevision":%q,"mode":"push","instanceId":%q,"groupCode":"quality_profiles_definitions","declaredManager":"declared-manager","editLocation":"Settings > Profiles > HD","newBaselineDigest":%q,%s"newManagedFields":%s}`,
		reqID, preview["id"], preview["revision"], mw.instance, baseline, scopePart, fields)
	code, out := mw.post(t, "/api/v1/interop/managers/new/reassign", body)
	if scopeID != "" {
		body = fmt.Sprintf(`{"requestId":%q,"previewId":%q,"expectedPreviewRevision":%q,"mode":"push","instanceId":%q,"groupCode":"quality_profiles_definitions","declaredManager":"declared-manager","editLocation":"Settings > Profiles > HD","newBaselineDigest":%q,%s"newManagedFields":%s}`,
			reqID, preview["id"], preview["revision"], mw.instance, baseline, scopePart, fields)
		code, out = mw.post(t, "/api/v1/interop/managers/"+scopeID+"/reassign", body)
	}
	if code != 200 {
		t.Fatalf("reassign = %d %v", code, out)
	}
	return out
}

func fieldJSON(entityID, field, value string) string {
	return fmt.Sprintf(`[{"entityId":%q,"fieldId":%q,"desiredValue":%q}]`, entityID, field, value)
}

func scopeFields(t *testing.T, out map[string]any) []map[string]any {
	t.Helper()
	raw, _ := out["fields"].([]any)
	fields := make([]map[string]any, 0, len(raw))
	for _, r := range raw {
		if m, ok := r.(map[string]any); ok {
			fields = append(fields, m)
		}
	}
	return fields
}

// TestInteropManager proves the finite bound end to end: one physical send
// per field+accepted baseline, no refill from repeat/replay/alias scope,
// unknown spends, changed-baseline reassignment earns its own allowance,
// and unmanagement preserves spend tombstones and entity ownership state.
func TestInteropManager(t *testing.T) {
	mw := managerSetup(t)
	mw.importPreview(t)
	fields := fieldJSON(mw.entityID, "cutoff", "HD-1080p")

	preview := mw.preview(t, fields, "")
	if preview["pausedAdoptionProved"] != true || preview["behavioralPolicyProved"] != true {
		t.Fatalf("preview gate = %v", preview)
	}
	if preview["editLocation"] != "Settings > Profiles > HD" {
		t.Fatalf("preview editLocation = %v", preview["editLocation"])
	}
	if mw.sender.calls != 0 {
		t.Fatalf("preview sent %d corrections", mw.sender.calls)
	}

	scope := mw.reassign(t, preview, "", "", fields, "")
	if scope["state"] != "active" || scope["editLocation"] != "Settings > Profiles > HD" {
		t.Fatalf("scope = %v", scope)
	}
	sf := scopeFields(t, scope)
	if len(sf) != 1 || sf[0]["correctionState"] != "applied" || sf[0]["correctionSends"] != float64(1) {
		t.Fatalf("scope fields = %v", sf)
	}
	if mw.sender.calls != 1 {
		t.Fatalf("physical sends = %d, want exactly 1", mw.sender.calls)
	}
	scopeID, _ := scope["id"].(string)
	revision, _ := scope["revision"].(string)

	// Restart/re-preview and unchanged reassignment do not refill.
	for range 2 {
		p := mw.preview(t, fields, scopeID)
		pf := scopeFields(t, p)
		if len(pf) == 0 || pf[0]["correctionSpent"] != true {
			t.Fatalf("re-preview field = %v, want spent", pf)
		}
		scope = mw.reassign(t, p, scopeID, revision, fields, "")
		revision, _ = scope["revision"].(string)
		if mw.sender.calls != 1 {
			t.Fatalf("unchanged reassignment refilled: sends = %d", mw.sender.calls)
		}
	}

	// Unknown spends: changed baseline + failing writer = one more send,
	// scope stopped, and a retry sends nothing.
	mw.sender.fail = true
	fields4k := fieldJSON(mw.entityID, "cutoff", "HD-4k")
	p := mw.preview(t, fields4k, scopeID)
	scope = mw.reassign(t, p, scopeID, revision, fields4k, "")
	revision, _ = scope["revision"].(string)
	if mw.sender.calls != 2 {
		t.Fatalf("unknown-baseline sends = %d, want 2", mw.sender.calls)
	}
	if scope["state"] != "stopped" {
		t.Fatalf("unknown scope state = %v, want stopped", scope["state"])
	}
	sf = scopeFields(t, scope)
	if len(sf) != 1 || sf[0]["correctionState"] != "unknown" {
		t.Fatalf("unknown field = %v", sf)
	}
	p = mw.preview(t, fields4k, scopeID)
	scope = mw.reassign(t, p, scopeID, revision, fields4k, "")
	revision, _ = scope["revision"].(string)
	if mw.sender.calls != 2 {
		t.Fatalf("unknown retry refilled: sends = %d", mw.sender.calls)
	}

	// Explicit fresh changed-baseline reassignment earns its new allowance.
	mw.sender.fail = false
	fields720 := fieldJSON(mw.entityID, "cutoff", "HD-720p")
	p = mw.preview(t, fields720, scopeID)
	if p["baselineDigest"] == preview["baselineDigest"] {
		t.Fatal("changed desired value kept the old baseline")
	}
	scope = mw.reassign(t, p, scopeID, revision, fields720, "")
	revision, _ = scope["revision"].(string)
	if mw.sender.calls != 3 {
		t.Fatalf("changed-baseline sends = %d, want 3", mw.sender.calls)
	}

	// Unmanagement: empty fields stop the scope, preserve the entity row
	// (still unmapped review observation) and every spend tombstone.
	p = mw.preview(t, "[]", scopeID)
	scope = mw.reassign(t, p, scopeID, revision, "[]", "")
	if scope["state"] != "stopped" || len(scopeFields(t, scope)) != 0 {
		t.Fatalf("unmanaged scope = %v", scope)
	}
	if mw.sender.calls != 3 {
		t.Fatalf("unmanage sent: sends = %d", mw.sender.calls)
	}
	err := mw.in.db.Read(t.Context(), func(tx *sql.Tx) error {
		var disposition string
		var audits, sends, spent int
		if err := tx.QueryRowContext(t.Context(), `SELECT disposition FROM interop_entity WHERE id = ?`, mw.entityID).Scan(&disposition); err != nil {
			return err
		}
		if disposition != "review" {
			t.Fatalf("entity disposition = %q, want review (ownership untouched)", disposition)
		}
		if err := tx.QueryRowContext(t.Context(), `SELECT count(*) FROM interop_write_audit WHERE transition_sequence = 1 AND state = 'reserved'`).Scan(&audits); err != nil {
			return err
		}
		if err := tx.QueryRowContext(t.Context(), `SELECT count(*) FROM interop_send WHERE effect_kind = 'manager_correction'`).Scan(&sends); err != nil {
			return err
		}
		if err := tx.QueryRowContext(t.Context(), `SELECT count(*) FROM interop_manager_field WHERE correction_spent = 1`).Scan(&spent); err != nil {
			return err
		}
		if audits != 3 || sends != 3 || spent < 3 {
			t.Fatalf("audits=%d sends=%d spent=%d, want 3/3/>=3", audits, sends, spent)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Denied control: unauthenticated caller gets no preview and no send.
	w := request(mw.in.h, "POST", "/api/v1/interop/sync/preview", `{}`, "Cookie", "")
	if w.Code == 200 {
		t.Fatal("unauthenticated preview succeeded")
	}
	if mw.sender.calls != 3 {
		t.Fatalf("denied control sent: sends = %d", mw.sender.calls)
	}
}

// TestInteropAC014 is the declared-manager contribution: repeated reapply by
// the preview/assign loop stays at one send per baseline, the durable edit
// location is shown, and unmanaged sibling fields keep their spend state.
func TestInteropAC014(t *testing.T) {
	mw := managerSetup(t)
	mw.importPreview(t)
	fields := fmt.Sprintf(`[{"entityId":%q,"fieldId":"cutoff","desiredValue":"HD-1080p"},{"entityId":%q,"fieldId":"sizeMinMiB","desiredValue":"2048"}]`,
		mw.entityID, mw.entityID)
	preview := mw.preview(t, fields, "")
	scope := mw.reassign(t, preview, "", "", fields, "")
	if mw.sender.calls != 2 {
		t.Fatalf("two-field assignment sends = %d, want 2 (one per field)", mw.sender.calls)
	}
	scopeID, _ := scope["id"].(string)
	revision, _ := scope["revision"].(string)
	if scope["editLocation"] != "Settings > Profiles > HD" {
		t.Fatalf("editLocation = %v", scope["editLocation"])
	}
	// Manager reapplies via a fresh scope alias: same triple, new scope.
	// The global spend key stops the refill without any fencing claim.
	aliasFields := fieldJSON(mw.entityID, "cutoff", "HD-1080p")
	p := mw.preview(t, aliasFields, "")
	alias := mw.reassign(t, p, "", "", aliasFields, "")
	if mw.sender.calls != 2 {
		t.Fatalf("alias scope refilled: sends = %d, want 2", mw.sender.calls)
	}
	af := scopeFields(t, alias)
	if len(af) != 1 || af[0]["correctionSpent"] != true {
		t.Fatalf("alias field = %v, want spent inherited", af)
	}
	// Removing one field from the original scope preserves the other
	// field's spend tombstone and sends nothing.
	p = mw.preview(t, aliasFields, scopeID)
	mw.reassign(t, p, scopeID, revision, aliasFields, "")
	if mw.sender.calls != 2 {
		t.Fatalf("field removal sent: sends = %d", mw.sender.calls)
	}
	err := mw.in.db.Read(t.Context(), func(tx *sql.Tx) error {
		var n int
		return tx.QueryRowContext(t.Context(),
			`SELECT count(*) FROM interop_manager_field WHERE entity_id = ? AND field_id = 'sizeMinMiB' AND correction_spent = 1`,
			mw.entityID).Scan(&n)
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = err
	var kept int
	_ = mw.in.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(),
			`SELECT count(*) FROM interop_manager_field WHERE entity_id = ? AND field_id = 'sizeMinMiB' AND correction_spent = 1`,
			mw.entityID).Scan(&kept)
	})
	if kept != 1 {
		t.Fatalf("unmanaged sibling spend tombstones = %d, want 1 retained", kept)
	}
}

// TestInteropAC015 is the finite-adoption contribution: correction is held
// until a complete paused-adoption preview exists; a partial preview and an
// unsupported source both refuse the gate with zero sends.
func TestInteropAC015(t *testing.T) {
	mw := managerSetup(t)
	// No import preview yet: entity rows do not exist, so bind identity by
	// previewing the import first in this world is impossible pre-gate; use
	// a refused preview shape instead — gate fields must still answer.
	code, out := mw.post(t, "/api/v1/interop/sync/preview",
		`{"instanceId":"unknown-instance","groupCode":"quality_profiles_definitions","declaredManager":"m","editLocation":"Settings > Profiles","fields":[]}`)
	if code != 200 {
		t.Fatalf("pre-adoption preview = %d %v", code, out)
	}
	if out["pausedAdoptionProved"] != false || out["behavioralPolicyProved"] != false {
		t.Fatalf("pre-adoption gate = %v, want both false", out)
	}
	reason, _ := out["stoppedReason"].(string)
	if reason != "adoption_unproved" {
		t.Fatalf("stoppedReason = %q, want adoption_unproved", reason)
	}
	if mw.sender.calls != 0 {
		t.Fatalf("pre-adoption sends = %d", mw.sender.calls)
	}

	// Partial adoption (quality list missing) keeps the gate closed.
	partial := managerSetup(t)
	delete(partial.fake.sections, "/api/v3/qualityprofile")
	body := fmt.Sprintf(`{"source":{"connectionId":%q},"entities":["library"]}`, partial.connID)
	w := request(partial.in.h, "POST", "/api/v1/interop/imports/preview", body, "Cookie", partial.header)
	if w.Code != 200 {
		t.Fatalf("partial preview = %d %s", w.Code, w.Body.String())
	}
	var rep struct {
		Completeness string `json:"completeness"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil {
		t.Fatal(err)
	}
	if rep.Completeness != "partial" {
		t.Fatalf("completeness = %q, want partial", rep.Completeness)
	}
	err := partial.in.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(),
			`SELECT instance_id FROM interop_entity WHERE entity_kind = 'library' ORDER BY id LIMIT 1`).Scan(&partial.instance)
	})
	if err != nil {
		t.Fatal(err)
	}
	p := partial.preview(t, "[]", "")
	if p["pausedAdoptionProved"] != true || p["behavioralPolicyProved"] != false {
		t.Fatalf("partial gate = paused %v behavioral %v, want true/false", p["pausedAdoptionProved"], p["behavioralPolicyProved"])
	}
	if partial.sender.calls != 0 {
		t.Fatalf("partial gate sent: sends = %d", partial.sender.calls)
	}

	// Unsupported counterpart: an unsupported source cannot preview, so it
	// can never open the correction gate.
	unsup := managerSetup(t)
	code2, out2 := interopConnect(t, unsup.in, unsup.header, fmt.Sprintf("%032x", 4242), "9.0.0", unsup.fake)
	if code2 != 201 || out2["state"] != "unsupported" {
		t.Fatalf("unsupported connect = %d %v", code2, out2)
	}
	uid, _ := out2["id"].(string)
	body = fmt.Sprintf(`{"source":{"connectionId":%q},"entities":["library"]}`, uid)
	w = request(unsup.in.h, "POST", "/api/v1/interop/imports/preview", body, "Cookie", unsup.header)
	if w.Code == 200 {
		t.Fatalf("unsupported source previewed: %s", w.Body.String())
	}
	if unsup.sender.calls != 0 {
		t.Fatalf("unsupported source sent: sends = %d", unsup.sender.calls)
	}
}
