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
)

type indexersLocalFake struct {
	db    interface {
		Write(context.Context, func(*sql.Tx) error) error
	}
	calls []interop.IndexerLocalWrite
}

// ApplyLocalIndexer records the write and persists it like the real
// indexer writer would: CAS update by revision, create with a new
// id plus the interop entity mapping, delete removes the row.
func (f *indexersLocalFake) ApplyLocalIndexer(ctx context.Context, w interop.IndexerLocalWrite) error {
	f.calls = append(f.calls, w)
	if f.db == nil {
		return nil
	}
	return f.db.Write(ctx, func(tx *sql.Tx) error {
		if w.Delete {
			_, err := tx.ExecContext(ctx, `DELETE FROM indexer_config WHERE id = ? AND config_revision = ?`, w.LocalID, w.ExpectedRevision)
			return err
		}
		if w.LocalID > 0 {
			_, err := tx.ExecContext(ctx, `UPDATE indexer_config SET key=?, name=?, kind=?, base_url=?, api_path=?,
				enabled=?, priority=?, api_limit=?, api_window_s=?, grab_limit=?, grab_window_s=?, config_revision=config_revision+1
				WHERE id = ? AND config_revision = ?`,
				w.Row.Key, w.Row.Name, w.Row.Kind, w.Row.BaseURL, w.Row.APIPath,
				boolToInt(w.Row.Enabled), w.Row.Priority, w.Row.APILimit, w.Row.APIWindowSeconds,
				w.Row.GrabLimit, w.Row.GrabWindowSeconds, w.LocalID, w.ExpectedRevision)
			return err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO indexer_config (key, name, kind, base_url, api_path, secret_id, enabled, priority,
			config_revision, capability_revision, api_limit, api_window_s, grab_limit, grab_window_s, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, 70, ?, ?, 1, 0, ?, ?, ?, ?, 1, 1)`,
			w.Row.Key, w.Row.Name, w.Row.Kind, w.Row.BaseURL, w.Row.APIPath,
			boolToInt(w.Row.Enabled), w.Row.Priority, w.Row.APILimit, w.Row.APIWindowSeconds,
			w.Row.GrabLimit, w.Row.GrabWindowSeconds)
		if err != nil {
			return err
		}
		newID, err := res.LastInsertId()
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO interop_entity (revision, instance_id, entity_kind, source_id, identity_digest,
			canonical_namespace, canonical_id, disposition, evidence_digest)
			SELECT 1, instance_id, 'indexers', ?, ?, 'indexer', ?, 'mapped', ? FROM interop_entity WHERE entity_kind='indexers' LIMIT 1
			ON CONFLICT(instance_id, entity_kind, source_id) DO UPDATE SET canonical_namespace='indexer', canonical_id=excluded.canonical_id, disposition='mapped'`,
			w.SourceID, strings.Repeat("d", 64), fmt.Sprint(newID), strings.Repeat("e", 64))
		return err
	})
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
type indexersRemoteFake struct{ calls []interop.IndexerRemoteWrite }

func (f *indexersRemoteFake) SendIndexer(_ context.Context, w interop.IndexerRemoteWrite) error {
	f.calls = append(f.calls, w)
	return nil
}

type indexersReaderFake struct{ rows []interop.IndexerRow }

func (f *indexersReaderFake) FetchIndexers(_ context.Context, _ string) ([]interop.IndexerRow, error) {
	return f.rows, nil
}

var indexersReqSeq int

func indexersReqID() string {
	indexersReqSeq++
	return fmt.Sprintf("%032x", 31000+indexersReqSeq)
}

func indexerRow(id, key, name, kind, baseURL, secretState string) interop.IndexerRow {
	return interop.IndexerRow{
		SourceID: id, Key: key, Name: name, Kind: kind, BaseURL: baseURL,
		APIPath: "/api", Enabled: true, Priority: 5,
		APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 50, GrabWindowSeconds: 3600,
		SecretState: secretState,
	}
}

// TestInteropSyncIndexers proves the indexers Service seam on the real
// store: a pull applies through the bound writer with causal audit, a
// pull-create without a usable secret blocks (explicit skip via a
// skip decision), a supplied secret reaches only the writer in
// memory, an unknown implementation blocks, an unmanaged local
// indexer is retained, a push spends at most one physical send per
// unchanged baseline, a remote deletion needs confirmation, and a
// preview without a bound canonical reader refuses instead of
// inventing a source wire. The HTTP tail is the wiring slice's: no
// production route or writer binding is claimed here.
func TestInteropSyncIndexers(t *testing.T) {
	in, header, fake := interopWorld(t)
	delete(fake.sections, "/api/v3/series")
	code, out := interopConnect(t, in, header, fmt.Sprintf("%032x", 281), "5.10.0", fake)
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

	exec := func(query string, args ...any) {
		t.Helper()
		if err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), query, args...)
			return err
		}); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	exec(`INSERT INTO secret (id, version, purpose, key_id, nonce, ciphertext, is_current, updated_at)
		VALUES (70, 1, 'indexer.news', ?, X'000000000000000000000000', X'000102030405060708090a0b0c0d0e0f', 1, 1)`,
		strings.Repeat("a", 64))
	exec(`INSERT INTO indexer_config (id, key, name, kind, base_url, api_path, secret_id, enabled, priority,
		config_revision, capability_revision, api_limit, api_window_s, grab_limit, grab_window_s, created_at, updated_at)
		VALUES (10, 'news', 'News', 'newznab', 'https://news.example', '/api', 70, 1, 5, 3, 0, 100, 3600, 50, 3600, 1, 1)`)
	exec(`INSERT INTO indexer_config (id, key, name, kind, base_url, api_path, secret_id, enabled, priority,
		config_revision, capability_revision, api_limit, api_window_s, grab_limit, grab_window_s, created_at, updated_at)
		VALUES (11, 'mine', 'Mine', 'newznab', 'https://mine.example', '/api', 70, 1, 5, 1, 0, 100, 3600, 50, 3600, 1, 1)`)
	exec(`INSERT INTO interop_entity (revision, instance_id, entity_kind, source_id, identity_digest,
		canonical_namespace, canonical_id, disposition, evidence_digest)
		VALUES (1, ?, 'indexers', '1', ?, 'indexer', '10', 'mapped', ?)`,
		instanceID, strings.Repeat("b", 64), strings.Repeat("c", 64))

	svc := in.s.interopServiceOf()
	if svc == nil {
		t.Fatal("interop service not attached")
	}
	local := &indexersLocalFake{}
	local.db = in.db
	remote := &indexersRemoteFake{}
	reader := &indexersReaderFake{rows: []interop.IndexerRow{
		indexerRow("1", "news", "News", "newznab", "https://news2.example", "configured"),
		interop.IndexerRow{
			SourceID: "4", Key: "fresh", Name: "Fresh", Kind: "filelist",
			BaseURL: "https://fresh.example", APIPath: "/api", Enabled: true, Priority: 5,
			APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 50, GrabWindowSeconds: 3600,
			SecretState: "missing",
		},
		indexerRow("5", "mystery", "Mystery", "whatwg", "https://mystery.example", "configured"),
	}}
	ctx := interop.WithIndexerWriters(t.Context(), local, remote, reader)
	actor := auth.Actor{}

	preview := func(mode string) interop.IndexerPreview {
		t.Helper()
		pv, err := svc.InteropPreviewIndexersSync(ctx, actor, interop.IndexerPreviewInput{InstanceID: instanceID, Mode: mode})
		if err != nil {
			t.Fatalf("indexers preview %s: %v", mode, err)
		}
		return pv
	}
	execute := func(pv interop.IndexerPreview, mode string, decisions []interop.IndexerDecision) interop.IndexerOperation {
		t.Helper()
		op, err := svc.InteropExecuteIndexersSync(ctx, actor, interop.IndexerExecuteInput{
			RequestID: indexersReqID(), PreviewID: pv.ID, ExpectedPreviewRevision: pv.Revision,
			Mode: mode, Decisions: decisions,
		})
		if err != nil {
			t.Fatalf("indexers execute %s: %v", mode, err)
		}
		return op
	}
	findOutcome := func(op interop.IndexerOperation, sourceID, outcome string) *interop.IndexerFieldOutcome {
		t.Helper()
		for i := range op.Outcomes {
			if op.Outcomes[i].SourceID == sourceID && op.Outcomes[i].Outcome == outcome {
				return &op.Outcomes[i]
			}
		}
		t.Fatalf("outcome %s/%s missing in %+v", sourceID, outcome, op.Outcomes)
		return nil
	}

	// Without a bound canonical reader, preview refuses: no wire is
	// invented and nothing is enabled implicitly.
	if _, err := svc.InteropPreviewIndexersSync(t.Context(), actor, interop.IndexerPreviewInput{InstanceID: instanceID, Mode: "pull"}); err == nil {
		t.Fatal("preview without reader admitted, want refusal")
	}
	// Empty mode refuses (defaultOff is not implicit permission).
	if _, err := svc.InteropPreviewIndexersSync(ctx, actor, interop.IndexerPreviewInput{InstanceID: instanceID}); err == nil {
		t.Fatal("preview with empty mode admitted, want refusal")
	}

	// Pull: id 1 applies through the bound writer; the create (id 4)
	// blocks without a usable secret; the unknown implementation
	// (id 5) blocks.
	pv := preview("pull")
	pvJSON, _ := json.Marshal(pv)
	if strings.Contains(string(pvJSON), "sentinel-secret") {
		t.Fatalf("preview carries a secret: %s", pvJSON)
	}
	op := execute(pv, "pull", nil)
	if op.State != "review" {
		t.Fatalf("first pull op = %+v, want review (blocked create + unsupported)", op)
	}
	findOutcome(op, "1", "applied")
	if o := findOutcome(op, "4", "blocked"); o.Reason != "secret_missing" {
		t.Fatalf("create outcome = %+v, want blocked/secret_missing", o)
	}
	if o := findOutcome(op, "5", "blocked"); o.Reason != "implementation_unknown" {
		t.Fatalf("unknown-kind outcome = %+v, want blocked/implementation_unknown", o)
	}
	if len(local.calls) != 1 {
		t.Fatalf("writer calls = %+v, want exactly the id-1 pull", local.calls)
	}
	call := local.calls[0]
	if call.SourceID != "1" || call.Row.BaseURL != "https://news2.example" ||
		call.LocalID != 10 || call.ExpectedRevision != 3 || call.SecretAction != "keep" {
		t.Fatalf("writer call = %+v, want CAS pull of id 1 keeping its secret", call)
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

	// Owner supplies the usable pair secret for the create: it
	// reaches only the bound writer in memory and appears in no
	// preview, operation, snapshot row, audit row or baseline.
	reader.rows = reader.rows[:2]
	pv = preview("pull")
	const pairUser, pairPass = "fresh-user", "fresh-pass-secret"
	op = execute(pv, "pull", []interop.IndexerDecision{
		{SourceID: "4", Choice: "keep_remote", Secret: pairUser, Secret2: pairPass},
		{SourceID: "2", Choice: "skip"},
	})
	if op.State != "complete" {
		t.Fatalf("secret pull op = %+v, want complete", op)
	}
	findOutcome(op, "local:mine", "retained")
	createSeen := false
	for _, c := range local.calls {
		if c.SourceID == "4" {
			createSeen = true
			if c.SecretAction != "set" || c.Secret != pairUser || c.Secret2 != pairPass || c.LocalID != 0 {
				t.Fatalf("create call = %+v, want set with supplied pair", c)
			}
		}
		if c.Row.Key == "mine" || c.SourceID == "local:mine" {
			t.Fatalf("writer touched unmanaged indexer: %+v", c)
		}
	}
	if !createSeen {
		t.Fatalf("no create call in %+v", local.calls)
	}
	opJSON, _ := json.Marshal(op)
	for _, leak := range []string{pairPass, pairUser} {
		if strings.Contains(string(opJSON), leak) {
			t.Fatalf("operation carries secret material %q", leak)
		}
	}
	var leaked int
	if err := in.db.Read(t.Context(), func(tx *sql.Tx) error {
		queries := []string{
			`SELECT count(*) FROM interop_snapshot_item WHERE typed_observation LIKE '%' || ? || '%'`,
			`SELECT count(*) FROM interop_field_baseline WHERE baseline_value LIKE '%' || ? || '%'`,
			`SELECT count(*) FROM interop_write_audit WHERE before_digest LIKE '%' || ? || '%' OR desired_digest LIKE '%' || ? || '%'`,
		}
		for _, q := range queries {
			var n int
			args := []any{pairPass}
			if strings.Count(q, "?") == 2 {
				args = append(args, pairPass)
			}
			if err := tx.QueryRowContext(t.Context(), q, args...).Scan(&n); err != nil {
				return err
			}
			leaked += n
		}
		var m int
		if err := tx.QueryRowContext(t.Context(), `SELECT count(*) FROM interop_snapshot_item WHERE typed_observation LIKE '%' || ? || '%'`, pairUser).Scan(&m); err != nil {
			return err
		}
		leaked += m
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if leaked != 0 {
		t.Fatalf("secret material persisted in %d stored rows, want 0", leaked)
	}

	// Push spends at most one physical send for the unchanged
	// baseline: a fresh preview+execute after a local move replays
	// instead of sending again.
	exec(`UPDATE indexer_config SET name = 'News Local', config_revision = 4 WHERE id = 10`)
	pv = preview("two_way")
	op = execute(pv, "two_way", nil)
	if op.State != "complete" {
		t.Fatalf("push op = %+v, want complete", op)
	}
	findOutcome(op, "1", "applied")
	if len(remote.calls) != 1 {
		t.Fatalf("remote sends = %+v, want exactly 1", remote.calls)
	}
	if remote.calls[0].Row.Name != "News Local" || !remote.calls[0].SecretConfigured {
		t.Fatalf("remote send = %+v, want local row with configured secret state only", remote.calls[0])
	}
	pv = preview("two_way")
	op = execute(pv, "two_way", nil)
	findOutcome(op, "1", "applied")
	if len(remote.calls) != 1 {
		t.Fatalf("remote sends after re-execute = %+v, want still exactly 1 (baseline spent)", remote.calls)
	}

	// Remote deletion of the baselined indexer needs explicit
	// confirmation; confirmed, it writes only the delete intent.
	exec(`UPDATE indexer_config SET name = 'News', config_revision = config_revision + 1 WHERE id = 10`)
	reader.rows = []interop.IndexerRow{reader.rows[1]}
	pv = preview("pull")
	op = execute(pv, "pull", nil)
	if o := findOutcome(op, "1", "blocked"); o.Reason != "needs_confirm_soft_delete" {
		t.Fatalf("unconfirmed deletion = %+v, want blocked/needs_confirm_soft_delete", o)
	}
	callsBefore := len(local.calls)
	op = execute(preview("pull"), "pull", []interop.IndexerDecision{
		{SourceID: "1", Choice: "confirm_soft_delete"},
	})
	findOutcome(op, "1", "applied")
	deleted := false
	for _, c := range local.calls[callsBefore:] {
		if c.SourceID == "1" && c.Delete && c.LocalID == 10 {
			deleted = true
		}
	}
	if !deleted {
		t.Fatalf("no confirmed soft-delete write in %+v", local.calls[callsBefore:])
	}
}
