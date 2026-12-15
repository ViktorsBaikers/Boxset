package settings

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/client"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

type fixedAuthority struct{ cfg auth.BypassConfig }

func (f fixedAuthority) CurrentBypass() (auth.BypassConfig, bool) { return f.cfg, true }
func (f fixedAuthority) RecheckSlotAutomation(context.Context, *sql.Tx, auth.AutomationSlotRef, auth.ExecutionBinding, time.Time) error {
	return auth.ErrAutomationUnavailable
}

type fixture struct {
	db      *store.DB
	keys    *secret.Store
	actor   auth.Actor
	current auth.CurrentAuthority
	svc     *Service
	parts   *client.ConfigService
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(t.Context(), filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	hasher := auth.NewHasher()
	if _, err := auth.CreateUser(t.Context(), db, hasher, "owner", "correct horse battery", auth.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	var cfg auth.BypassConfig
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		var err error
		cfg, err = auth.ReconcileCurrentConfiguration(t.Context(), tx, auth.BypassConfig{})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	session, _, _, err := auth.NewSetup(db, hasher, dir).Sessions().Login(t.Context(), "owner", "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	keys := secret.New(db, dir)
	if reason, err := keys.Check(t.Context()); err != nil || reason != "" {
		t.Fatalf("key check = %q, %v", reason, err)
	}
	parts := client.NewConfigService(db, keys)
	fx := fixture{db: db, keys: keys, actor: auth.ActorOf(session), current: fixedAuthority{cfg: cfg}, parts: parts}
	fx.svc = New(db, parts, func(ctx context.Context) (client.ConfigKey, error) {
		id, ok, err := keys.CurrentKeyID(ctx)
		if err != nil || !ok {
			return client.ConfigKey{}, client.ErrConfigKey
		}
		body, err := keys.ReadKey(id)
		if err != nil {
			return client.ConfigKey{}, err
		}
		return client.ConfigKey{ID: id, Bytes: body}, nil
	})
	return fx
}

func (f fixture) createClient(t *testing.T) client.ConfigSchema {
	t.Helper()
	ctx := t.Context()
	schema, err := f.parts.ReadSchema(ctx, f.actor, client.ConfigSchemaQuery{
		Kind: client.ClientQBittorrent, Implementation: "qbittorrent", Version: "5.0.0", APIVersion: "2",
	}, f.current)
	if err != nil {
		t.Fatal(err)
	}
	pin := base64.StdEncoding.EncodeToString(make([]byte, 32))
	id, ok, err := f.keys.CurrentKeyID(ctx)
	if err != nil || !ok {
		t.Fatal(err)
	}
	body, err := f.keys.ReadKey(id)
	if err != nil {
		t.Fatal(err)
	}
	save := client.ConfigSave{
		Request: client.ConfigRequest{Mode: client.ModeCreate, ClientID: "cinema", RequestID: strings.Repeat("a", 32)},
		Kind:    client.ClientQBittorrent, Implementation: "qbittorrent", Version: "5.0.0", APIVersion: "2",
		SchemaRevision: schema.Revision, SchemaDigest: schema.Digest,
		Fields: []string{"name", "enabled", "priority", "originScheme", "originHost", "originPort", "tlsPin", "category", "startPaused"},
		Values: client.ConfigValues{
			Name: new("Cinema"), Enabled: new(true), Priority: new(5),
			OriginScheme: new("https"), OriginHost: new("127.0.0.1"), OriginPort: new(8080),
			TLSPinSPKI: new(pin), Category: new("movies"),
			Settings: map[string]string{"startPaused": "true"},
		},
		Secrets: []client.ConfigSecretWrite{
			{Field: "username", Action: client.SecretReplace, Value: []byte("admin")},
			{Field: "password", Action: client.SecretReplace, Value: []byte("correct horse battery")},
		},
	}
	if _, err := f.parts.Save(ctx, f.actor, save, client.ConfigKey{ID: id, Bytes: body}, f.current); err != nil {
		t.Fatal(err)
	}
	return schema
}

// TestProviderSchemaAcceptance consumes the actual owner declaration and
// binds every admitted field into the generic grammar: nothing is dropped
// and no owner type becomes a text fallback.
func TestProviderSchemaAcceptance(t *testing.T) {
	fx := newFixture(t)
	owner := fx.createClient(t)
	got, err := fx.svc.Schema(t.Context(), fx.actor, fx.current, KindClient, "cinema")
	if err != nil {
		t.Fatal(err)
	}
	if got.Digest != owner.Digest || got.Revision != owner.Revision {
		t.Fatalf("schema binding = %+v, owner revision/digest %d/%s", got, owner.Revision, owner.Digest)
	}
	want := map[string]string{"name": "string", "enabled": "boolean", "priority": "integer",
		"originScheme": "enum", "originHost": "string", "originPort": "integer",
		"tlsPinSPKI": "secret", "username": "secret", "password": "secret",
		"startPaused": "boolean", "category": "string",
		"removeCompletedDownloads": "boolean", "removeFailedDownloads": "boolean"}
	if len(got.Fields) != len(want) {
		t.Fatalf("field count = %d (%+v), want %d", len(got.Fields), got.Fields, len(want))
	}
	for _, field := range got.Fields {
		if want[field.ID] != field.Kind {
			t.Fatalf("field %s kind = %s, want %s", field.ID, field.Kind, want[field.ID])
		}
	}
	if _, err := fx.svc.Schema(t.Context(), fx.actor, fx.current, "unknown-kind", "cinema"); err == nil {
		t.Fatal("unknown kind must refuse, not fall back")
	}
	// The committed case inventory must match the live owner inventory.
	raw, err := os.ReadFile("testdata/settings-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases struct {
		Fields map[string]string `json:"fields"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases.Fields) != len(want) {
		t.Fatalf("cases inventory = %d fields, want %d", len(cases.Fields), len(want))
	}
	for id, kind := range want {
		if cases.Fields[id] != kind {
			t.Fatalf("case %s = %s, want %s", id, cases.Fields[id], kind)
		}
	}
}

// TestM14Settings proves the current-authorized CAS save, replay and
// refusal reconstruction against the real owner transaction.
func TestM14Settings(t *testing.T) {
	fx := newFixture(t)
	owner := fx.createClient(t)
	ctx := t.Context()

	snap, err := fx.svc.Read(ctx, fx.actor, fx.current, KindClient, "cinema")
	if err != nil {
		t.Fatal(err)
	}
	if marshaled, _ := json.Marshal(snap); strings.Contains(string(marshaled), "correct horse battery") {
		t.Fatalf("snapshot leaks secret: %s", marshaled)
	}
	foundPassword := false
	for _, st := range snap.SecretStates {
		if st.FieldID == "password" && st.Configured {
			foundPassword = true
		}
	}
	if !foundPassword {
		t.Fatalf("password state = %+v, want configured", snap.SecretStates)
	}

	req := SaveRequest{
		RequestID: strings.Repeat("b", 32), ExpectedRevision: snap.Revision,
		SchemaRevision: owner.Revision, SchemaDigest: owner.Digest,
		Origin: OriginSettingsDownloaders,
		Values: []Value{
			{FieldID: "priority", Kind: "integer", Value: "9"},
			{FieldID: "password", Kind: "secret", Action: "replace", Value: "new passphrase value"},
		},
	}
	result, err := fx.svc.Save(ctx, fx.actor, fx.current, KindClient, "cinema", req)
	if err != nil {
		t.Fatal(err)
	}
	if result.Operation.State != "committed" || result.Snapshot.Revision != snap.Revision+1 {
		t.Fatalf("result = %+v revision %d, want committed/%d", result.Operation, result.Snapshot.Revision, snap.Revision+1)
	}
	if marshaled, _ := json.Marshal(result); strings.Contains(string(marshaled), "new passphrase value") {
		t.Fatalf("result leaks replaced secret: %s", marshaled)
	}

	// Same request, same payload: replay converges on the same operation.
	replay, err := fx.svc.Save(ctx, fx.actor, fx.current, KindClient, "cinema", req)
	if err != nil {
		t.Fatal(err)
	}
	if !replay.Operation.Replayed || replay.Operation.ID != result.Operation.ID {
		t.Fatalf("replay = %+v, want same operation %s replayed", replay.Operation, result.Operation.ID)
	}

	// Same request, changed payload: conflict, recorded as refused.
	changed := req
	changed.Values = []Value{{FieldID: "priority", Kind: "integer", Value: "10"}}
	if _, err := fx.svc.Save(ctx, fx.actor, fx.current, KindClient, "cinema", changed); err == nil {
		t.Fatal("changed payload under same request must conflict")
	}

	// Stale expected revision: CAS refusal, no new revision.
	stale := req
	stale.RequestID = strings.Repeat("d", 32)
	if _, err := fx.svc.Save(ctx, fx.actor, fx.current, KindClient, "cinema", stale); err == nil {
		t.Fatal("stale revision must refuse")
	}
	after, err := fx.svc.Read(ctx, fx.actor, fx.current, KindClient, "cinema")
	if err != nil {
		t.Fatal(err)
	}
	if after.Revision != result.Snapshot.Revision {
		t.Fatalf("revision after refusals = %d, want %d", after.Revision, result.Snapshot.Revision)
	}

	// Unknown field refuses before the owner transaction.
	bad := SaveRequest{
		RequestID: strings.Repeat("e", 32), ExpectedRevision: after.Revision,
		SchemaRevision: owner.Revision, SchemaDigest: owner.Digest,
		Origin: OriginSettingsDownloaders,
		Values: []Value{{FieldID: "nope", Kind: "string", Value: "x"}},
	}
	if _, err := fx.svc.Save(ctx, fx.actor, fx.current, KindClient, "cinema", bad); err == nil {
		t.Fatal("unknown field must refuse")
	}

	// History: committed receipt plus refused ledger head.
	history, err := fx.svc.Operations(ctx, fx.actor, fx.current, KindClient, "cinema", "", 20)
	if err != nil {
		t.Fatal(err)
	}
	states := map[string]int{}
	for _, op := range history.Items {
		states[op.State]++
	}
	if states["refused"] == 0 || states["committed"] == 0 {
		t.Fatalf("history states = %v, want refused and committed present (%+v)", states, history.Items)
	}
	one, err := fx.svc.Operation(ctx, fx.actor, fx.current, KindClient, "cinema", result.Operation.ID)
	if err != nil || one.State != "committed" {
		t.Fatalf("operation by id = %+v, %v", one, err)
	}
	// Lost-ack reconciliation via the owner receipt index.
	reconciled, err := fx.svc.Receipt(ctx, fx.actor, fx.current, KindClient, "cinema", req.RequestID)
	if err != nil || reconciled.State != "committed" {
		t.Fatalf("receipt = %+v, %v", reconciled, err)
	}
	m14Census010(t, "TestM14Settings", 1)
}

// TestSettingsRace proves two concurrent saves at one expected revision
// settle exactly once: one commits, the other refuses, and the revision
// advances by exactly one.
func TestSettingsRace(t *testing.T) {
	fx := newFixture(t)
	owner := fx.createClient(t)
	ctx := t.Context()
	snap, err := fx.svc.Read(ctx, fx.actor, fx.current, KindClient, "cinema")
	if err != nil {
		t.Fatal(err)
	}
	mk := func(id, prio string) SaveRequest {
		return SaveRequest{
			RequestID: id, ExpectedRevision: snap.Revision,
			SchemaRevision: owner.Revision, SchemaDigest: owner.Digest,
			Origin: OriginSettingsDownloaders,
			Values: []Value{{FieldID: "priority", Kind: "integer", Value: prio}},
		}
	}
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for _, tc := range []struct{ id, prio string }{
		{strings.Repeat("3", 32), "9"},
		{strings.Repeat("4", 32), "10"},
	} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := fx.svc.Save(ctx, fx.actor, fx.current, KindClient, "cinema", mk(tc.id, tc.prio))
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	wins, refusals := 0, 0
	for err := range results {
		if err == nil {
			wins++
		} else {
			refusals++
		}
	}
	if wins != 1 || refusals != 1 {
		t.Fatalf("concurrent saves wins=%d refusals=%d, want exactly one of each", wins, refusals)
	}
	after, err := fx.svc.Read(ctx, fx.actor, fx.current, KindClient, "cinema")
	if err != nil {
		t.Fatal(err)
	}
	if after.Revision != snap.Revision+1 {
		t.Fatalf("revision after race = %d, want %d", after.Revision, snap.Revision+1)
	}
	m14Census010(t, "TestSettingsRace", 2)
}
