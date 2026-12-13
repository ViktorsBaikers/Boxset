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

type clientsLocalFake struct {
	db interface {
		Write(context.Context, func(*sql.Tx) error) error
	}
	calls []interop.ClientLocalWrite
}

// ApplyLocalClient records the write and persists it like the real
// client writer would: CAS update by revision (category column never
// written), create with a new id plus the interop entity mapping,
// delete removes the row.
func (f *clientsLocalFake) ApplyLocalClient(ctx context.Context, w interop.ClientLocalWrite) error {
	f.calls = append(f.calls, w)
	if f.db == nil {
		return nil
	}
	return f.db.Write(ctx, func(tx *sql.Tx) error {
		if w.Delete {
			_, err := tx.ExecContext(ctx, `DELETE FROM client_config WHERE id = ? AND revision = ?`, w.LocalID, w.ExpectedRevision)
			return err
		}
		settings, _ := json.Marshal(w.Row.Settings)
		if w.LocalID != "" {
			_, err := tx.ExecContext(ctx, `UPDATE client_config SET kind=?, name=?, implementation=?, version=?, api_version=?,
				enabled=?, priority=?, origin_scheme=?, origin_host=?, origin_port=?, tls_pin_spki=?,
				settings=?, remove_completed_downloads=?, remove_failed_downloads=?, revision=revision+1
				WHERE id = ? AND revision = ?`,
				w.Row.Kind, w.Row.Name, w.Row.Implementation, w.Row.Version, w.Row.APIVersion,
				boolToInt(w.Row.Enabled), w.Row.Priority, w.Row.OriginScheme, w.Row.OriginHost, w.Row.OriginPort,
				nullString(w.Row.TLSPinSPKI), string(settings),
				optBool(w.Row.RemoveCompletedDownloads), optBool(w.Row.RemoveFailedDownloads),
				w.LocalID, w.ExpectedRevision)
			if err != nil {
				return err
			}
		} else {
			protocol := "torrent"
			if w.Row.Kind == "sabnzbd" {
				protocol = "usenet"
			}
			newID := "clx" + w.SourceID
			if _, err := tx.ExecContext(ctx, `INSERT INTO client_config (id, revision, kind, name, enabled, protocol, priority,
				implementation, version, api_version, origin_scheme, origin_host, origin_port, tls_pin_spki,
				category, scope_revision, settings, remove_completed_downloads, remove_failed_downloads, created_at, updated_at)
				VALUES (?, 1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', 1, ?, ?, ?, 1, 1)`,
				newID, w.Row.Kind, w.Row.Name, boolToInt(w.Row.Enabled), protocol, w.Row.Priority,
				w.Row.Implementation, w.Row.Version, w.Row.APIVersion,
				w.Row.OriginScheme, w.Row.OriginHost, w.Row.OriginPort, nullString(w.Row.TLSPinSPKI),
				string(settings), optBool(w.Row.RemoveCompletedDownloads), optBool(w.Row.RemoveFailedDownloads)); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO interop_entity (revision, instance_id, entity_kind, source_id, identity_digest,
				canonical_namespace, canonical_id, disposition, evidence_digest)
				SELECT 1, instance_id, 'clients', ?, ?, 'client', ?, 'mapped', ? FROM interop_entity WHERE entity_kind='clients' LIMIT 1
				ON CONFLICT(instance_id, entity_kind, source_id) DO UPDATE SET canonical_namespace='client', canonical_id=excluded.canonical_id, disposition='mapped'`,
				w.SourceID, strings.Repeat("d", 64), newID, strings.Repeat("e", 64)); err != nil {
				return err
			}
			w.LocalID = newID
		}
		if w.SecretAction == "set" {
			for field := range w.Secrets {
				if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO client_config_credential (client_id, field, secret_id, secret_version, purpose)
					VALUES (?, ?, 70, 1, ?)`, w.LocalID, field, "test-"+field); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func nullString(s string) sql.NullString {
	return sql.NullString{String: s, Valid: s != ""}
}

func optBool(b *bool) sql.NullInt64 {
	if b == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: int64(boolToInt(*b)), Valid: true}
}

type clientsRemoteFake struct{ calls []interop.ClientRemoteWrite }

func (f *clientsRemoteFake) SendClient(_ context.Context, w interop.ClientRemoteWrite) error {
	f.calls = append(f.calls, w)
	return nil
}

type clientsReaderFake struct{ rows []interop.ClientRow }

func (f *clientsReaderFake) FetchClients(_ context.Context, _ string) ([]interop.ClientRow, error) {
	return f.rows, nil
}

type clientsCheckerFake struct {
	calls int
	check interop.ClientCategoryCheck
}

func (f *clientsCheckerFake) CheckClientCategory(_ context.Context, _ string) (interop.ClientCategoryCheck, error) {
	f.calls++
	return f.check, nil
}

var clientsReqSeq int

func clientsReqID() string {
	clientsReqSeq++
	return fmt.Sprintf("%032x", 41000+clientsReqSeq)
}

func clientSeedRow(id, name, kind, host string, port int, secrets []interop.ClientSecretState) interop.ClientRow {
	impl := kind
	version, apiVersion := "5.0.0", "2"
	if kind == "sabnzbd" {
		version, apiVersion = "4.0.0", "3"
	}
	return interop.ClientRow{
		SourceID: id, Kind: kind, Name: name, Implementation: impl, Version: version, APIVersion: apiVersion,
		Enabled: true, Priority: 5, OriginScheme: "http", OriginHost: host, OriginPort: port,
		Secrets: secrets,
	}
}

func qbitSecrets(state string) []interop.ClientSecretState {
	return []interop.ClientSecretState{{Field: "username", State: state}, {Field: "password", State: state}}
}

// TestInteropSyncClients proves the clients Service seam on the real
// store: category-bearing writes block on unknown or equal category
// evidence at preview and again at execute (late change), a pull
// applies through the bound writer leaving the local category column
// untouched and absent from every preview, payload, snapshot and
// audit artifact, a pull-create without usable secrets blocks, a
// supplied secret reaches only the writer in memory, a push spends
// at most one physical send per unchanged baseline, and a preview
// without a bound canonical reader refuses instead of inventing a
// source wire. The HTTP tail is the wiring slice's: no production
// route or writer binding is claimed here.
func TestInteropSyncClients(t *testing.T) {
	in, header, fake := interopWorld(t)
	delete(fake.sections, "/api/v3/series")
	code, out := interopConnect(t, in, header, fmt.Sprintf("%032x", 381), "5.10.0", fake)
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
		VALUES (70, 1, 'client.test', ?, X'000000000000000000000000', X'000102030405060708090a0b0c0d0e0f', 1, 1)`,
		strings.Repeat("a", 64))
	exec(`INSERT INTO client_config (id, revision, kind, name, enabled, protocol, priority,
		implementation, version, api_version, origin_scheme, origin_host, origin_port,
		category, scope_revision, settings, created_at, updated_at)
		VALUES ('cl1', 3, 'qbittorrent', 'QBit', 1, 'torrent', 5,
		'qbittorrent', '5.0.0', '2', 'http', '127.0.0.1', 8080,
		'boxset-cat', 1, '{}', 1, 1)`)
	exec(`INSERT INTO client_config_credential (client_id, field, secret_id, secret_version, purpose)
		VALUES ('cl1', 'username', 70, 1, 'test-username'), ('cl1', 'password', 70, 1, 'test-password')`)
	exec(`INSERT INTO client_config (id, revision, kind, name, enabled, protocol, priority,
		implementation, version, api_version, origin_scheme, origin_host, origin_port,
		category, scope_revision, settings, created_at, updated_at)
		VALUES ('cl9', 1, 'sabnzbd', 'Mine', 1, 'usenet', 5,
		'sabnzbd', '4.0.0', '3', 'http', '127.0.0.1', 8090,
		'boxset-cat', 1, '{}', 1, 1)`)
	exec(`INSERT INTO interop_entity (revision, instance_id, entity_kind, source_id, identity_digest,
		canonical_namespace, canonical_id, disposition, evidence_digest)
		VALUES (1, ?, 'clients', '1', ?, 'client', 'cl1', 'mapped', ?)`,
		instanceID, strings.Repeat("b", 64), strings.Repeat("c", 64))

	svc := in.s.interopServiceOf()
	if svc == nil {
		t.Fatal("interop service not attached")
	}
	local := &clientsLocalFake{}
	local.db = in.db
	remote := &clientsRemoteFake{}
	reader := &clientsReaderFake{rows: []interop.ClientRow{
		clientSeedRow("1", "QBit", "qbittorrent", "10.0.0.9", 8080, qbitSecrets("configured")),
		clientSeedRow("4", "Fresh", "sabnzbd", "127.0.0.1", 8085, []interop.ClientSecretState{{Field: "apiKey", State: "missing"}}),
		clientSeedRow("5", "Mystery", "whatwg", "127.0.0.1", 9000, nil),
	}}
	checker := &clientsCheckerFake{check: interop.ClientCategoryCheck{Known: true, Distinct: true}}
	ctx := interop.WithClientWriters(t.Context(), local, remote, reader, checker)
	noCheckerCtx := interop.WithClientWriters(t.Context(), local, remote, reader, nil)
	actor := auth.Actor{}

	preview := func(c context.Context, mode string) interop.ClientPreview {
		t.Helper()
		pv, err := svc.InteropPreviewClientsSync(c, actor, interop.ClientPreviewInput{InstanceID: instanceID, Mode: mode})
		if err != nil {
			t.Fatalf("clients preview %s: %v", mode, err)
		}
		return pv
	}
	execute := func(c context.Context, pv interop.ClientPreview, mode string, decisions []interop.ClientDecision) interop.ClientOperation {
		t.Helper()
		op, err := svc.InteropExecuteClientsSync(c, actor, interop.ClientExecuteInput{
			RequestID: clientsReqID(), PreviewID: pv.ID, ExpectedPreviewRevision: pv.Revision,
			Mode: mode, Decisions: decisions,
		})
		if err != nil {
			t.Fatalf("clients execute %s: %v", mode, err)
		}
		return op
	}
	findOutcome := func(op interop.ClientOperation, sourceID, outcome string) *interop.ClientFieldOutcome {
		t.Helper()
		for i := range op.Outcomes {
			if op.Outcomes[i].SourceID == sourceID && op.Outcomes[i].Outcome == outcome {
				return &op.Outcomes[i]
			}
		}
		t.Fatalf("outcome %s/%s missing in %+v", sourceID, outcome, op.Outcomes)
		return nil
	}
	assertNoCategory := func(label string, payload []byte) {
		t.Helper()
		if strings.Contains(string(payload), `"category":`) || strings.Contains(string(payload), "boxset-cat") {
			t.Fatalf("%s carries category: %s", label, payload)
		}
	}

	// Without a bound canonical reader, preview refuses: no wire is
	// invented and nothing is enabled implicitly.
	if _, err := svc.InteropPreviewClientsSync(t.Context(), actor, interop.ClientPreviewInput{InstanceID: instanceID, Mode: "pull"}); err == nil {
		t.Fatal("preview without reader admitted, want refusal")
	}
	// Empty mode refuses (defaultOff is not implicit permission).
	if _, err := svc.InteropPreviewClientsSync(ctx, actor, interop.ClientPreviewInput{InstanceID: instanceID}); err == nil {
		t.Fatal("preview with empty mode admitted, want refusal")
	}

	// Unknown evidence (no checker bound) blocks the previewed write
	// and the execute: zero writer calls, zero sends.
	pv := preview(noCheckerCtx, "pull")
	blocked := false
	for _, d := range pv.Diffs {
		if d.SourceID == "1" && d.CategoryBlock == "category_unknown" {
			blocked = true
		}
	}
	if !blocked {
		t.Fatalf("no-checker preview diffs = %+v, want category_unknown on id1", pv.Diffs)
	}
	assertNoCategory("preview", mustJSON(pv))
	op := execute(noCheckerCtx, pv, "pull", nil)
	if o := findOutcome(op, "1", "blocked"); o.Reason != "category_unknown" {
		t.Fatalf("no-checker execute = %+v, want blocked/category_unknown", o)
	}
	if len(local.calls) != 0 || len(remote.calls) != 0 {
		t.Fatalf("unknown-evidence writes = local %+v remote %+v, want none", local.calls, remote.calls)
	}

	// Late change: distinct at preview, equal at execute. The fresh
	// recheck blocks before any write.
	pv = preview(ctx, "pull")
	assertNoCategory("preview", mustJSON(pv))
	checker.check = interop.ClientCategoryCheck{Known: true, Distinct: false}
	op = execute(ctx, pv, "pull", nil)
	if o := findOutcome(op, "1", "blocked"); o.Reason != "category_not_distinct" {
		t.Fatalf("late-change execute = %+v, want blocked/category_not_distinct", o)
	}
	if len(local.calls) != 0 {
		t.Fatalf("late-change writer calls = %+v, want none", local.calls)
	}
	checker.check = interop.ClientCategoryCheck{Known: true, Distinct: true}

	// Distinct evidence: id1 pulls through the bound writer; the
	// create (id4) blocks without a usable secret; unknown kind (5)
	// blocks. The local category column is untouched.
	pv = preview(ctx, "pull")
	op = execute(ctx, pv, "pull", nil)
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
	if call.SourceID != "1" || call.Row.OriginHost != "10.0.0.9" ||
		call.LocalID != "cl1" || call.ExpectedRevision != 3 || call.SecretAction != "keep" {
		t.Fatalf("writer call = %+v, want CAS pull of id1 keeping its secret", call)
	}
	assertNoCategory("writer row", mustJSON(call.Row))
	var host, category string
	if err := in.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT origin_host, category FROM client_config WHERE id = 'cl1'`).Scan(&host, &category)
	}); err != nil {
		t.Fatal(err)
	}
	if host != "10.0.0.9" || category != "boxset-cat" {
		t.Fatalf("local client after pull = host %q category %q, want pulled host with category untouched", host, category)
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

	// Owner supplies the usable secret for the create: it reaches
	// only the bound writer in memory and appears in no preview,
	// operation, snapshot row, audit row or baseline.
	reader.rows = reader.rows[:2]
	pv = preview(ctx, "pull")
	op = execute(ctx, pv, "pull", []interop.ClientDecision{
		{SourceID: "4", Choice: "keep_remote", Secrets: map[string]string{"apiKey": "fresh-secret-value"}},
	})
	if op.State != "complete" {
		t.Fatalf("secret pull op = %+v, want complete", op)
	}
	findOutcome(op, "4", "applied")
	findOutcome(op, "local:cl9", "retained")
	createSeen := false
	for _, c := range local.calls {
		if c.SourceID == "4" {
			createSeen = true
			if c.SecretAction != "set" || c.Secrets["apiKey"] != "fresh-secret-value" || c.LocalID != "" {
				t.Fatalf("create call = %+v, want set with supplied secret", c)
			}
		}
		if c.SourceID == "cl9" || c.LocalID == "cl9" {
			t.Fatalf("writer touched unmanaged client: %+v", c)
		}
	}
	if !createSeen {
		t.Fatalf("no create call in %+v", local.calls)
	}
	assertNoCategory("operation", mustJSON(op))
	var leaked int
	if err := in.db.Read(t.Context(), func(tx *sql.Tx) error {
		queries := []string{
			`SELECT count(*) FROM interop_snapshot_item WHERE typed_observation LIKE '%' || ? || '%'`,
			`SELECT count(*) FROM interop_field_baseline WHERE baseline_value LIKE '%' || ? || '%'`,
			`SELECT count(*) FROM interop_snapshot_item WHERE typed_observation LIKE '%' || ? || '%'`,
		}
		for _, q := range queries {
			var n int
			if err := tx.QueryRowContext(t.Context(), q, "fresh-secret-value").Scan(&n); err != nil {
				return err
			}
			leaked += n
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if leaked != 0 {
		t.Fatalf("secret material persisted in %d stored rows, want 0", leaked)
	}
	var catInSnapshot int
	if err := in.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM interop_snapshot_item si
			JOIN interop_snapshot s ON s.id = si.snapshot_id
			WHERE s.group_code = 'clients' AND si.typed_observation LIKE '%"category"%'`).Scan(&catInSnapshot)
	}); err != nil {
		t.Fatal(err)
	}
	if catInSnapshot != 0 {
		t.Fatalf("category persisted in %d snapshot rows, want 0", catInSnapshot)
	}

	// Push spends at most one physical send for the unchanged
	// baseline: a fresh preview+execute after a local move replays
	// instead of sending again. The send payload is category-free.
	exec(`UPDATE client_config SET name = 'QBit Local', revision = revision + 1 WHERE id = 'cl1'`)
	pv = preview(ctx, "two_way")
	op = execute(ctx, pv, "two_way", nil)
	if op.State != "complete" {
		t.Fatalf("push op = %+v, want complete", op)
	}
	findOutcome(op, "1", "applied")
	if len(remote.calls) != 1 {
		t.Fatalf("remote sends = %+v, want exactly 1", remote.calls)
	}
	if remote.calls[0].Row.Name != "QBit Local" || !remote.calls[0].SecretsConfigured {
		t.Fatalf("remote send = %+v, want local row with configured secret state only", remote.calls[0])
	}
	assertNoCategory("remote send row", mustJSON(remote.calls[0].Row))
	pv = preview(ctx, "two_way")
	op = execute(ctx, pv, "two_way", nil)
	findOutcome(op, "1", "applied")
	if len(remote.calls) != 1 {
		t.Fatalf("remote sends after re-execute = %+v, want still exactly 1 (baseline spent)", remote.calls)
	}

	// Remote deletion of the baselined client needs explicit
	// confirmation; confirmed, it writes only the delete intent and
	// never touches the unmanaged local client.
	exec(`UPDATE client_config SET name = 'QBit', revision = revision + 1 WHERE id = 'cl1'`)
	reader.rows = []interop.ClientRow{reader.rows[1]}
	pv = preview(ctx, "pull")
	op = execute(ctx, pv, "pull", nil)
	if o := findOutcome(op, "1", "blocked"); o.Reason != "needs_confirm_soft_delete" {
		t.Fatalf("unconfirmed deletion = %+v, want blocked/needs_confirm_soft_delete", o)
	}
	callsBefore := len(local.calls)
	op = execute(ctx, preview(ctx, "pull"), "pull", []interop.ClientDecision{
		{SourceID: "1", Choice: "confirm_soft_delete"},
	})
	findOutcome(op, "1", "applied")
	deleted := false
	for _, c := range local.calls[callsBefore:] {
		if c.SourceID == "1" && c.Delete && c.LocalID == "cl1" {
			deleted = true
		}
	}
	if !deleted {
		t.Fatalf("no confirmed soft-delete write in %+v", local.calls[callsBefore:])
	}
	if checker.calls < 6 {
		t.Fatalf("category checker calls = %d, want rechecked at every preview/execute", checker.calls)
	}
}

func mustJSON(v any) []byte {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return raw
}
