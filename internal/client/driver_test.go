package client

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/base64"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/store"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

func TestSelectedIdentity(t *testing.T) {
	member := SelectedMember{ItemRef: ItemRef{ClientID: "qbit", ItemID: "abc"}, Name: "The Matrix.mkv", SizeBytes: 10}
	if member.ClientID != "qbit" || member.ItemID != "abc" || member.SizeBytes != 10 {
		t.Fatalf("member = %+v", member)
	}
	s := Submission{ReleaseKey: "r1", Title: "The Matrix", Protocol: ProtocolTorrent, ClientID: "qbit"}
	if s.Protocol != ProtocolTorrent {
		t.Fatalf("protocol = %q", s.Protocol)
	}
}

func TestQueueStates(t *testing.T) {
	// Completion is a status, never absence from the client's list: a seeding
	// qBittorrent torrent stays visible after its download completed.
	cases := map[string]ItemState{
		"downloading":  ItemDownloading,
		"stalledDL":    ItemDownloading,
		"metaDL":       ItemDownloading,
		"uploading":    ItemCompleted,
		"stalledUP":    ItemCompleted,
		"pausedUP":     ItemCompleted,
		"checkingUP":   ItemCompleted,
		"error":        ItemFailed,
		"missingFiles": ItemFailed,
		"futureState":  ItemDownloading,
	}
	for raw, want := range cases {
		if got, _ := qbittorrentState(raw); got != want {
			t.Fatalf("state %q = %q, want %q", raw, got, want)
		}
	}
	if _, reason := qbittorrentState("missingFiles"); reason != "missingFiles" {
		t.Fatalf("failed reason = %q", reason)
	}
	// A pre-observation driver member stays downloading instead of being read as
	// a completed item.
	var legacy SelectedMember
	if legacy.State != "" {
		t.Fatalf("zero member state = %q", legacy.State)
	}
	observation := ItemObservation{ItemRef: ItemRef{ClientID: "cinema", ItemID: "nzo-1"},
		Name: "Dune", SizeBytes: 10, State: ItemCompleted, ContentPath: "/downloads/dune"}
	if observation.State != ItemCompleted || observation.ContentPath == "" {
		t.Fatalf("observation = %+v", observation)
	}
}

// TestClientSaveMakesPollDue proves a saved client seeds the one client.poll
// schedule due now, and a later save keeps the stored interval and instant
// unless the interval itself changes.
func TestClientSaveMakesPollDue(t *testing.T) {
	fixture := newClientFixture(t)
	service := NewConfigService(fixture.db, fixture.keys)
	ctx := t.Context()
	server, _, _ := newUploadServer(t, "Ok.")
	pin := pinOf(server.Certificate())
	schema, err := service.ReadSchema(ctx, fixture.actor, ConfigSchemaQuery{Kind: ClientQBittorrent, Implementation: "qbittorrent", Version: "5.0.0", APIVersion: "2"}, fixture.current)
	if err != nil {
		t.Fatal(err)
	}
	save := qbitCreate(t, schema, "127.0.0.1", server.Listener.Addr().(*net.TCPAddr).Port, pin)
	if _, err := service.Save(ctx, fixture.actor, save, fixture.key(t), fixture.current); err != nil {
		t.Fatal(err)
	}
	read := func() storedb.Schedule {
		t.Helper()
		var row storedb.Schedule
		if err := fixture.db.Read(ctx, func(tx *sql.Tx) error {
			var err error
			row, err = storedb.New(tx).GetScheduleByName(ctx, "client.poll")
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return row
	}
	seeded := read()
	if seeded.Kind != "client.poll" || seeded.Rule != "interval" || !seeded.IntervalS.Valid || seeded.IntervalS.Int64 != 60 {
		t.Fatalf("seeded poll schedule = %+v", seeded)
	}
	if seeded.NextDueAt > time.Now().Unix() {
		t.Fatalf("saved client not due: %+v", seeded)
	}
	// A patch save leaves the accepted instant alone.
	patch := ConfigSave{
		Request:          ConfigRequest{Mode: ModePatch, ClientID: "cinema", RequestID: strings.Repeat("b", 32)},
		ExpectedRevision: ptr(int64(1)),
		SchemaRevision:   schema.Revision,
		SchemaDigest:     schema.Digest,
		Fields:           []string{"priority"},
		Values:           ConfigValues{Priority: ptr(9)},
	}
	if _, err := service.Save(ctx, fixture.actor, patch, fixture.key(t), fixture.current); err != nil {
		t.Fatal(err)
	}
	if again := read(); again.NextDueAt != seeded.NextDueAt || again.Revision != seeded.Revision {
		t.Fatalf("a patch rewrote the poll schedule: %+v, want %+v", again, seeded)
	}
}

type fixedAuthority struct {
	cfg auth.BypassConfig
	ok  bool
}

func (f fixedAuthority) CurrentBypass() (auth.BypassConfig, bool) { return f.cfg, f.ok }
func (f fixedAuthority) RecheckSlotAutomation(context.Context, *sql.Tx, auth.AutomationSlotRef, auth.ExecutionBinding, time.Time) error {
	return auth.ErrAutomationUnavailable
}

type clientFixture struct {
	db      *store.DB
	keys    *secret.Store
	dir     string
	actor   auth.Actor
	current auth.CurrentAuthority
}

func newClientFixture(t *testing.T) clientFixture {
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
	return clientFixture{db: db, keys: keys, dir: dir, actor: auth.ActorOf(session), current: fixedAuthority{cfg: cfg}}
}

func (f clientFixture) key(t *testing.T) ConfigKey {
	t.Helper()
	id, ok, err := f.keys.CurrentKeyID(t.Context())
	if err != nil || !ok {
		t.Fatalf("current key = %q, %v, %v", id, ok, err)
	}
	body, err := f.keys.ReadKey(id)
	if err != nil {
		t.Fatal(err)
	}
	return ConfigKey{ID: id, Bytes: body}
}

func ptr[T any](value T) *T { return &value }

func qbitCreate(t *testing.T, schema ConfigSchema, host string, port int, pin string) ConfigSave {
	t.Helper()
	return ConfigSave{
		Request:        ConfigRequest{Mode: ModeCreate, ClientID: "cinema", RequestID: strings.Repeat("a", 32)},
		Kind:           ClientQBittorrent,
		Implementation: "qbittorrent",
		Version:        "5.0.0",
		APIVersion:     "2",
		SchemaRevision: schema.Revision,
		SchemaDigest:   schema.Digest,
		Fields:         []string{"name", "enabled", "priority", "originScheme", "originHost", "originPort", "tlsPin", "category", "startPaused"},
		Values: ConfigValues{
			Name:         ptr("Cinema"),
			Enabled:      ptr(true),
			Priority:     ptr(5),
			OriginScheme: ptr("https"),
			OriginHost:   ptr(host),
			OriginPort:   ptr(port),
			TLSPinSPKI:   ptr(pin),
			Category:     ptr("movies"),
			Settings:     map[string]string{"startPaused": "true"},
		},
		Secrets: []ConfigSecretWrite{
			{Field: "username", Action: SecretReplace, Value: []byte("admin")},
			{Field: "password", Action: SecretReplace, Value: []byte("correct horse battery")},
		},
	}
}

func sabCreate(t *testing.T, schema ConfigSchema, host string, port int, pin string) ConfigSave {
	t.Helper()
	return ConfigSave{
		Request:        ConfigRequest{Mode: ModeCreate, ClientID: "usenet", RequestID: strings.Repeat("c", 32)},
		Kind:           ClientSABnzbd,
		Implementation: "sabnzbd",
		Version:        "4.0.0",
		APIVersion:     "2",
		SchemaRevision: schema.Revision,
		SchemaDigest:   schema.Digest,
		Fields:         []string{"name", "enabled", "priority", "originScheme", "originHost", "originPort", "tlsPin", "category"},
		Values: ConfigValues{
			Name:         ptr("Usenet"),
			Enabled:      ptr(true),
			Priority:     ptr(5),
			OriginScheme: ptr("https"),
			OriginHost:   ptr(host),
			OriginPort:   ptr(port),
			TLSPinSPKI:   ptr(pin),
			Category:     ptr("tv"),
		},
		Secrets: []ConfigSecretWrite{{Field: "apiKey", Action: SecretReplace, Value: []byte("sab-key")}},
	}
}

func newSABTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("mode") {
		case "version":
			_, _ = io.WriteString(w, `{"version":"4.0.0"}`)
		case "queue":
			_, _ = io.WriteString(w, `{"queue":{"slots":[{"nzo_id":"nzo-1","filename":"Release","mb":"1.0","status":"Downloading"}]}}`)
		default:
			body, _ := io.ReadAll(r.Body)
			_ = body
			_, _ = io.WriteString(w, `{"status":true,"nzo_ids":["nzo-1"]}`)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestClientConfigParticipant(t *testing.T) {
	fixture := newClientFixture(t)
	service := NewConfigService(fixture.db, fixture.keys)
	ctx := t.Context()
	qbitServer, _, _ := newUploadServer(t, "Ok.")
	qbitPin := pinOf(qbitServer.Certificate())
	sabServer := newSABTestServer(t)
	sabPin := pinOf(sabServer.Certificate())
	schema, err := service.ReadSchema(ctx, fixture.actor, ConfigSchemaQuery{Kind: ClientQBittorrent, Implementation: "qbittorrent", Version: "5.0.0", APIVersion: "2"}, fixture.current)
	if err != nil {
		t.Fatal(err)
	}
	save := qbitCreate(t, schema, "127.0.0.1", qbitServer.Listener.Addr().(*net.TCPAddr).Port, qbitPin)
	sabSchema, err := service.ReadSchema(ctx, fixture.actor, ConfigSchemaQuery{Kind: ClientSABnzbd, Implementation: "sabnzbd", Version: "4.0.0", APIVersion: "2"}, fixture.current)
	if err != nil {
		t.Fatal(err)
	}
	sab := sabCreate(t, sabSchema, "127.0.0.1", sabServer.Listener.Addr().(*net.TCPAddr).Port, sabPin)
	key := fixture.key(t)
	if _, err := service.Save(ctx, fixture.actor, sab, key, fixture.current); err != nil {
		t.Fatalf("save sab: %v", err)
	}
	// A create that omits a required secret is refused by reason and leaves no
	// half-written configuration behind.
	missing := qbitCreate(t, schema, "127.0.0.1", qbitServer.Listener.Addr().(*net.TCPAddr).Port, qbitPin)
	missing.Request.ClientID = "unconfigured"
	missing.Request.RequestID = strings.Repeat("7", 32)
	missing.Secrets = nil
	if _, err := service.Save(ctx, fixture.actor, missing, key, fixture.current); !errors.Is(err, ErrConfigRequired) {
		t.Fatalf("create without a required secret = %v, want ErrConfigRequired", err)
	}
	if _, _, err := service.LoadConfig(ctx, "unconfigured"); !errors.Is(err, ErrConfigNotFound) {
		t.Fatalf("refused create left a configuration: %v", err)
	}

	first, err := service.Save(ctx, fixture.actor, save, key, fixture.current)
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if first.Replayed || first.Receipt.ID <= 0 || first.Receipt.Revision != 1 || first.Receipt.ConfigRevision != 1 {
		t.Fatalf("first receipt = %+v", first.Receipt)
	}
	if first.Config.Revision != 1 || len(first.Config.Credentials) != 2 || first.Config.Name != "Cinema" {
		t.Fatalf("first config = %+v", first.Config)
	}
	var jobs int
	if err := fixture.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM job WHERE kind='client.config'`).Scan(&jobs)
	}); err != nil || jobs != 2 {
		t.Fatalf("jobs = %d, %v", jobs, err)
	}
	var installation string
	if err := fixture.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT install_id FROM installation WHERE id = 1`).Scan(&installation)
	}); err != nil {
		t.Fatal(err)
	}
	if err := fixture.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO client_config_saved_policy
			(client_id, branch, revision, config_revision, subject_kind, subject_id, installation_id, restore_epoch,
			 scope_revision, scope_digest, source_contract_sha256, capability_digest, effect, provenance_digest)
			VALUES ('cinema', 'completed', 1, 1, 'user', 1, ?, 1, 1, ?, ?, ?, 'record_only', ?)`,
			installation, strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64), strings.Repeat("d", 64))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := service.RecordCapability(ctx, "cinema", CapabilityKnowledge{Revision: 1, Digest: strings.Repeat("e", 64), Payload: `{"version":"5.0.0"}`, TestedAt: 1}); err != nil {
		t.Fatal(err)
	}
	savedPolicy := func() string {
		var row string
		if err := fixture.db.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT revision || '|' || config_revision || '|' || subject_kind || '|' ||
				scope_revision || '|' || scope_digest || '|' || source_contract_sha256 || '|' || capability_digest || '|' ||
				effect || '|' || provenance_digest FROM client_config_saved_policy WHERE client_id = 'cinema' AND branch = 'completed'`).Scan(&row)
		}); err != nil {
			t.Fatal(err)
		}
		return row
	}
	beforePolicy := savedPolicy()

	// Same request and key replay the immutable acceptance without a new config,
	// secret version or intent row.
	replay, err := service.Save(ctx, fixture.actor, save, key, fixture.current)
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if !replay.Replayed || replay.Receipt.ID != first.Receipt.ID || replay.Receipt.ConfigRevision != 1 || replay.Config.Revision != 1 {
		t.Fatalf("replay = %+v", replay)
	}
	if replay.Receipt.PayloadDigest != first.Receipt.PayloadDigest {
		t.Fatal("replay changed the accepted payload digest")
	}
	if err := fixture.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM job WHERE kind='client.config'`).Scan(&jobs)
	}); err != nil || jobs != 2 {
		t.Fatalf("replay jobs = %d, %v", jobs, err)
	}

	changed := save
	changed.Values.Category = ptr("other")
	if _, err := service.Save(ctx, fixture.actor, changed, key, fixture.current); !errors.Is(err, ErrConfigConflict) {
		t.Fatalf("changed payload = %v, want ErrConfigConflict", err)
	}
	// The immutable create identity is framed: a different implementation version
	// under the same request id is a conflict, not a replay.
	changedVersion := save
	changedVersion.Version = "5.0.1"
	if _, err := service.Save(ctx, fixture.actor, changedVersion, key, fixture.current); !errors.Is(err, ErrConfigConflict) {
		t.Fatalf("changed create version = %v, want ErrConfigConflict", err)
	}
	// Every immutable create frame is bound: a different kind, implementation or
	// API version under the same request id can never replay.
	for _, tc := range []struct {
		name   string
		mutate func(*ConfigSave)
	}{
		{"kind", func(s *ConfigSave) { s.Kind = ClientSABnzbd }},
		{"implementation", func(s *ConfigSave) { s.Implementation = "other" }},
		{"api version", func(s *ConfigSave) { s.APIVersion = "3" }},
	} {
		t.Run("payload frame "+tc.name, func(t *testing.T) {
			altered := save
			tc.mutate(&altered)
			if _, err := service.Save(ctx, fixture.actor, altered, key, fixture.current); !errors.Is(err, ErrConfigConflict) {
				t.Fatalf("changed %s = %v, want ErrConfigConflict", tc.name, err)
			}
		})
	}

	// A rotated installation key does not let a fresh request reuse the old
	// digest key; the retained receipt replay still works under its original key.
	rotatedID, rotated, err := fixture.keys.MintKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := fixture.db.Write(ctx, func(tx *sql.Tx) error {
		return storedb.New(tx).SetInstallationKey(ctx, rotatedID)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Save(ctx, fixture.actor, save, ConfigKey{ID: rotatedID, Bytes: rotated}, fixture.current); !errors.Is(err, ErrConfigReplayKey) {
		t.Fatalf("rotated replay = %v, want ErrConfigReplayKey", err)
	}
	receipt, err := service.FindReceipt(ctx, fixture.actor, save.Request, fixture.current)
	if err != nil || receipt.DigestKeyID != key.ID {
		t.Fatalf("find receipt = %+v, %v", receipt, err)
	}
	retained, err := fixture.keys.ReadKey(key.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Save(ctx, fixture.actor, save, ConfigKey{ID: key.ID, Bytes: retained}, fixture.current); err != nil {
		t.Fatalf("replay under retained key: %v", err)
	}
	currentID, _, err := fixture.keys.CurrentKeyID(ctx)
	if err != nil || currentID != rotatedID {
		t.Fatalf("current key = %q, %v; want the rotated key unchanged", currentID, err)
	}

	patch := ConfigSave{
		Request:          ConfigRequest{Mode: ModePatch, ClientID: "cinema", RequestID: strings.Repeat("b", 32)},
		ExpectedRevision: ptr(int64(1)),
		SchemaRevision:   schema.Revision,
		SchemaDigest:     schema.Digest,
		Fields:           []string{"priority"},
		Values:           ConfigValues{Priority: ptr(7)},
	}
	patched, err := service.Save(ctx, fixture.actor, patch, ConfigKey{ID: rotatedID, Bytes: rotated}, fixture.current)
	if err != nil {
		t.Fatalf("patch: %v", err)
	}
	if patched.Config.Revision != 2 || patched.Config.Priority != 7 || patched.Config.Name != "Cinema" {
		t.Fatalf("patched config = %+v", patched.Config)
	}
	if afterPolicy := savedPolicy(); afterPolicy != beforePolicy {
		t.Fatalf("unrelated save changed the saved policy: %q -> %q", beforePolicy, afterPolicy)
	}
	// A patch that only keeps a secret and changes nothing else is empty.
	empty := ConfigSave{
		Request:          ConfigRequest{Mode: ModePatch, ClientID: "cinema", RequestID: strings.Repeat("f", 32)},
		ExpectedRevision: ptr(int64(2)),
		SchemaRevision:   schema.Revision,
		SchemaDigest:     schema.Digest,
		Secrets:          []ConfigSecretWrite{{Field: "username", Action: SecretKeep}},
	}
	if _, err := service.Save(ctx, fixture.actor, empty, ConfigKey{ID: rotatedID, Bytes: rotated}, fixture.current); !errors.Is(err, ErrConfigEmptyPatch) {
		t.Fatalf("keep-only patch = %v, want ErrConfigEmptyPatch", err)
	}
	// Replaying the older request returns its immutable receipt and the newer
	// authorized configuration, never rewinding the later acceptance.
	oldReplay, err := service.Save(ctx, fixture.actor, save, ConfigKey{ID: key.ID, Bytes: retained}, fixture.current)
	if err != nil || !oldReplay.Replayed || oldReplay.Receipt.ConfigRevision != 1 || oldReplay.Config.Revision != 2 {
		t.Fatalf("older replay = %+v, %v", oldReplay, err)
	}

	// A patch carrying a stale ExpectedRevision is a conflict, not a replay, and
	// leaves the newer configuration in place at revision 2.
	stale := ConfigSave{
		Request:          ConfigRequest{Mode: ModePatch, ClientID: "cinema", RequestID: strings.Repeat("d", 32)},
		ExpectedRevision: ptr(int64(1)),
		SchemaRevision:   schema.Revision,
		SchemaDigest:     schema.Digest,
		Fields:           []string{"priority"},
		Values:           ConfigValues{Priority: ptr(9)},
	}
	if _, err := service.Save(ctx, fixture.actor, stale, ConfigKey{ID: rotatedID, Bytes: rotated}, fixture.current); !errors.Is(err, ErrConfigConflict) {
		t.Fatalf("stale patch = %v, want ErrConfigConflict", err)
	}
	if loadedAt2, _, err := service.LoadConfig(ctx, "cinema"); err != nil || loadedAt2.Revision != 2 || loadedAt2.Priority != 7 {
		t.Fatalf("stale patch changed config: %+v, %v", loadedAt2, err)
	}

	// A patch may replace a required credential: the old binding is replaced, not
	// collided with, so rotation commits at the next revision and resolves to the
	// new secret while the untouched credential stays valid.
	beforeRotate, _, err := service.LoadConfig(ctx, "cinema")
	if err != nil {
		t.Fatal(err)
	}
	var oldUsername ConfigCredentialBinding
	for _, binding := range beforeRotate.Credentials {
		if binding.Field == "username" {
			oldUsername = binding
		}
	}
	if oldUsername.SecretID == 0 {
		t.Fatal("no username binding before rotation")
	}
	rotate := ConfigSave{
		Request:          ConfigRequest{Mode: ModePatch, ClientID: "cinema", RequestID: strings.Repeat("e", 32)},
		ExpectedRevision: ptr(int64(2)),
		SchemaRevision:   schema.Revision,
		SchemaDigest:     schema.Digest,
		Secrets:          []ConfigSecretWrite{{Field: "username", Action: SecretReplace, Value: []byte("new-admin")}},
	}
	rotatedCred, err := service.Save(ctx, fixture.actor, rotate, ConfigKey{ID: rotatedID, Bytes: rotated}, fixture.current)
	if err != nil {
		t.Fatalf("replace username: %v", err)
	}
	if rotatedCred.Config.Revision != 3 || rotatedCred.Config.Priority != 7 {
		t.Fatalf("rotated config = %+v", rotatedCred.Config)
	}
	rotatedCreds, err := service.OpenCredentials(ctx, rotatedCred.Config)
	if err != nil {
		t.Fatalf("open rotated credentials: %v", err)
	}
	if string(rotatedCreds["username"]) != "new-admin" || string(rotatedCreds["password"]) != "correct horse battery" {
		t.Fatalf("rotated credentials = %v", rotatedCreds)
	}
	var newUsername ConfigCredentialBinding
	for _, binding := range rotatedCred.Config.Credentials {
		if binding.Field == "username" {
			newUsername = binding
		}
	}
	if newUsername.SecretID == 0 || newUsername.SecretID == oldUsername.SecretID {
		t.Fatalf("rotated username binding = %+v, want a new secret id", newUsername)
	}
	var oldCurrent, newCurrent int
	if err := fixture.db.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT is_current FROM secret WHERE id = ? AND version = ?`, oldUsername.SecretID, oldUsername.SecretVersion).Scan(&oldCurrent); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT is_current FROM secret WHERE id = ? AND version = ?`, newUsername.SecretID, newUsername.SecretVersion).Scan(&newCurrent)
	}); err != nil {
		t.Fatal(err)
	}
	if oldCurrent != 0 || newCurrent != 1 {
		t.Fatalf("secret currency old=%d new=%d, want the replaced row retired", oldCurrent, newCurrent)
	}

	// Close and reopen the installation: the configuration, schema, credential
	// bindings and receipt reconstruct from the one store.
	if err := fixture.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(ctx, filepath.Join(fixture.dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	keys := secret.New(reopened, fixture.dir)
	if reason, err := keys.Check(ctx); err != nil || reason != "" {
		t.Fatalf("reopened key check = %q, %v", reason, err)
	}
	loadedService := NewConfigService(reopened, keys)
	loaded, loadedSchema, err := loadedService.LoadConfig(ctx, "cinema")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Revision != 3 || loaded.Priority != 7 || loaded.Kind != ClientQBittorrent || loadedSchema.ID != schema.ID || loadedSchema.Digest != schema.Digest {
		t.Fatalf("loaded = %+v schema=%+v", loaded, loadedSchema)
	}
	if err := reopened.Read(ctx, func(tx *sql.Tx) error {
		var revision, testedAt int64
		var payload string
		if err := tx.QueryRowContext(ctx, `SELECT revision, payload, tested_at FROM client_config_capability WHERE client_id = 'cinema'`).Scan(&revision, &payload, &testedAt); err != nil {
			return err
		}
		if revision != 1 || payload != `{"version":"5.0.0"}` || testedAt != 1 {
			t.Fatalf("reopened capability = %d %q %d", revision, payload, testedAt)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	credentials, err := loadedService.OpenCredentials(ctx, loaded)
	if err != nil || string(credentials["username"]) != "new-admin" || string(credentials["password"]) != "correct horse battery" {
		t.Fatalf("credentials = %v, %v", credentials, err)
	}
	// A stored confirmed pin refuses an outbound client composed without it.
	if _, err := NewDriver(ctx, loadedService, newUploadClient(t, ""), "", "cinema"); !errors.Is(err, ErrPinRequired) {
		t.Fatalf("unpinned NewDriver = %v, want ErrPinRequired", err)
	}
	qbitDriver, err := NewDriver(ctx, loadedService, newUploadClient(t, qbitPin), qbitPin, "cinema")
	if err != nil {
		t.Fatalf("reconstruct qbit: %v", err)
	}
	if err := qbitDriver.Test(ctx); err != nil {
		t.Fatalf("reconstructed qbit test: %v", err)
	}
	sabLoaded, _, err := loadedService.LoadConfig(ctx, "usenet")
	if err != nil || sabLoaded.Kind != ClientSABnzbd || sabLoaded.OriginPort != sabServer.Listener.Addr().(*net.TCPAddr).Port {
		t.Fatalf("loaded sab = %+v, %v", sabLoaded, err)
	}
	sabKey, err := loadedService.OpenCredentials(ctx, sabLoaded)
	if err != nil || string(sabKey["apiKey"]) != "sab-key" {
		t.Fatalf("sab credentials = %v, %v", sabKey, err)
	}
	sabDriver, err := NewDriver(ctx, loadedService, newUploadClient(t, sabPin), sabPin, "usenet")
	if err != nil {
		t.Fatalf("reconstruct sab: %v", err)
	}
	if err := sabDriver.Test(ctx); err != nil {
		t.Fatalf("reconstructed sab test: %v", err)
	}
}

type recordedRequest struct {
	path          string
	contentLength int64
	body          []byte
}

func newUploadServer(t *testing.T, artifactResponse string) (*httptest.Server, *[]recordedRequest, *sync.Mutex) {
	return newUploadServerWithCert(t, artifactResponse, nil)
}

func newUploadServerWithCert(t *testing.T, artifactResponse string, cert *tls.Certificate) (*httptest.Server, *[]recordedRequest, *sync.Mutex) {
	t.Helper()
	var mu sync.Mutex
	var requests []recordedRequest
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/auth/login":
			http.SetCookie(w, &http.Cookie{Name: "SID", Value: "session"})
			_, _ = io.WriteString(w, "Ok.")
		case "/api/v2/app/version":
			_, _ = io.WriteString(w, "v5.0.0")
		default:
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			requests = append(requests, recordedRequest{path: r.URL.Path, contentLength: r.ContentLength, body: body})
			mu.Unlock()
			_, _ = io.WriteString(w, artifactResponse)
		}
	})
	if cert == nil {
		server := httptest.NewTLSServer(handler)
		t.Cleanup(server.Close)
		return server, &requests, &mu
	}
	server := httptest.NewUnstartedServer(handler)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{*cert}}
	server.StartTLS()
	t.Cleanup(server.Close)
	return server, &requests, &mu
}

func selfSigned(t *testing.T) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "rotated.local"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		DNSNames:     []string{"rotated.local"},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func expiredSelfSigned(t *testing.T) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(3),
		Subject:      pkix.Name{CommonName: "expired.local"},
		NotBefore:    now.Add(-2 * time.Hour),
		NotAfter:     now.Add(-time.Hour),
		DNSNames:     []string{"expired.local"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// TestPinnedTransportExpiredCert proves a matching SPKI pin does not rescue an
// expired leaf, while a currently valid pinned leaf still passes.
func TestPinnedTransportExpiredCert(t *testing.T) {
	for _, tc := range []struct {
		name    string
		cert    tls.Certificate
		wantErr bool
	}{
		{"expired pinned cert refused", expiredSelfSigned(t), true},
		{"valid pinned cert passes", selfSigned(t), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, _, _ := newUploadServerWithCert(t, "Ok.", &tc.cert)
			client := newUploadClient(t, pinOf(server.Certificate()))
			cfg := ClientConfig{ID: "pin", Kind: ClientQBittorrent, Protocol: ProtocolTorrent, OriginScheme: "https", OriginHost: "127.0.0.1", OriginPort: server.Listener.Addr().(*net.TCPAddr).Port, Settings: map[string]string{}}
			driver, err := NewQBittorrent(cfg, client, map[string][]byte{"username": []byte("u"), "password": []byte("p")})
			if err != nil {
				t.Fatal(err)
			}
			err = driver.Test(t.Context())
			if tc.wantErr {
				var refusal *outbound.Error
				if !errors.As(err, &refusal) || refusal.Reason != outbound.ReasonRejected || refusal.Params["tls"] != "pin_mismatch" {
					t.Fatalf("expired pinned test = %v, want tls pin mismatch", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("valid pinned test: %v", err)
			}
		})
	}
}

func newUploadClient(t *testing.T, pin string) *outbound.Client {
	t.Helper()
	return outbound.New(outbound.Config{
		Slot:      func(context.Context) (func(), error) { return func() {}, nil },
		Version:   "test",
		Transport: PinnedTransport(pin),
	})
}

func pinOf(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	return base64.StdEncoding.EncodeToString(sum[:])
}

type plainRoundTripper struct{}

func (plainRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK}, nil
}

// TestPinnedTransportFailsClosed proves a configured pin over a base that is
// not an *http.Transport refuses instead of silently chain-verifying.
func TestPinnedTransportFailsClosed(t *testing.T) {
	pinned := PinnedTransport("cGlueA==")(plainRoundTripper{})
	req := httptest.NewRequest(http.MethodGet, "https://example.invalid/", nil)
	if _, err := pinned.RoundTrip(req); !errors.Is(err, ErrPinRequired) {
		t.Fatalf("non-transport pin err = %v, want ErrPinRequired", err)
	}
	if _, err := PinnedTransport("cGlueA==")(nil).RoundTrip(req); !errors.Is(err, ErrPinRequired) {
		t.Fatalf("nil base pin err = %v, want ErrPinRequired", err)
	}
	base := plainRoundTripper{}
	if got := PinnedTransport("")(base); got != base {
		t.Fatalf("unpinned base = %T, want the base unchanged", got)
	}
	if _, ok := PinnedTransport("cGlueA==")(&http.Transport{}).(*pinRoundTripper); !ok {
		t.Fatal("pinned *http.Transport did not yield the pin transport")
	}
}

func TestGrabStreamClient(t *testing.T) {
	artifactBytes := []byte("d4:infod4:name9:real.mkv4:piece20:" + strings.Repeat("x", 20) + "ee")
	server, requests, mu := newUploadServer(t, "Ok.")
	pin := pinOf(server.Certificate())
	client := newUploadClient(t, pin)
	cfg := ClientConfig{
		ID: "cinema", Kind: ClientQBittorrent, Name: "Cinema", Enabled: true, Protocol: ProtocolTorrent, Priority: 5,
		Implementation: "qbittorrent", Version: "5.0.0", APIVersion: "2",
		OriginScheme: "https", OriginHost: "127.0.0.1", OriginPort: server.Listener.Addr().(*net.TCPAddr).Port,
		TLSPinSPKI: pin, Category: "movies", ScopeRevision: 1, Settings: map[string]string{"startPaused": "true"},
	}
	driver, err := NewQBittorrent(cfg, client, map[string][]byte{"username": []byte("admin"), "password": []byte("secret")})
	if err != nil {
		t.Fatal(err)
	}
	opens := 0
	artifact := Artifact{Kind: "torrent", SizeBytes: int64(len(artifactBytes)), Open: func(context.Context) (io.ReadCloser, error) {
		opens++
		return io.NopCloser(bytes.NewReader(artifactBytes)), nil
	}}
	if err := driver.Test(t.Context()); err != nil {
		t.Fatalf("qbit test: %v", err)
	}
	if _, err := driver.Add(t.Context(), Submission{ReleaseKey: "r1", Title: "Release", Protocol: ProtocolTorrent, ClientID: "cinema"}, artifact); err != nil {
		t.Fatalf("qbit add: %v", err)
	}
	if opens != 3 {
		t.Fatalf("artifact opens = %d, want a hash read, a scan and one fresh stream reader", opens)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(*requests) != 1 || (*requests)[0].path != "/api/v2/torrents/add" {
		t.Fatalf("requests = %+v", *requests)
	}
	got := (*requests)[0]
	if got.contentLength != int64(len(got.body)) {
		t.Fatalf("content length = %d, body = %d", got.contentLength, len(got.body))
	}
	assertMultipartBody(t, got.body, artifactBytes, "torrents", "Release.torrent", "application/x-bittorrent", []formField{
		{name: "category", value: "movies"},
		{name: "paused", value: "true"},
	})

	// SABnzbd consumes the same validated spool through its own addfile framing.
	var sabMu sync.Mutex
	var sabBody []byte
	var sabQuery string
	sabServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("mode") {
		case "version":
			_, _ = io.WriteString(w, `{"version":"4.0.0"}`)
		default:
			body, _ := io.ReadAll(r.Body)
			sabMu.Lock()
			sabBody, sabQuery = body, r.URL.RawQuery
			sabMu.Unlock()
			_, _ = io.WriteString(w, `{"status":true,"nzo_ids":["nzo-7"]}`)
		}
	}))
	t.Cleanup(sabServer.Close)
	sabPin := pinOf(sabServer.Certificate())
	sabCfg := ClientConfig{
		ID: "usenet", Kind: ClientSABnzbd, Name: "Usenet", Enabled: true, Protocol: ProtocolUsenet, Priority: 5,
		Implementation: "sabnzbd", Version: "4.0.0", APIVersion: "2",
		OriginScheme: "https", OriginHost: "127.0.0.1", OriginPort: sabServer.Listener.Addr().(*net.TCPAddr).Port,
		TLSPinSPKI: sabPin, Category: "tv", ScopeRevision: 1, Settings: map[string]string{},
	}
	sabDriver, err := NewSABnzbd(sabCfg, newUploadClient(t, sabPin), map[string][]byte{"apiKey": []byte("key")})
	if err != nil {
		t.Fatal(err)
	}
	if err := sabDriver.Test(t.Context()); err != nil {
		t.Fatalf("sab test: %v", err)
	}
	sabOpens := 0
	sabArtifact := Artifact{Kind: "nzb", SizeBytes: int64(len(artifactBytes)), Open: func(context.Context) (io.ReadCloser, error) {
		sabOpens++
		return io.NopCloser(bytes.NewReader(artifactBytes)), nil
	}}
	ref, err := sabDriver.Add(t.Context(), Submission{ReleaseKey: "r2", Title: "Release", Protocol: ProtocolUsenet, ClientID: "usenet"}, sabArtifact)
	if err != nil || ref.ItemID != "nzo-7" {
		t.Fatalf("sab add = %+v, %v", ref, err)
	}
	sabMu.Lock()
	if sabOpens != 2 || !strings.Contains(sabQuery, "apikey=key") {
		t.Fatalf("sab stream opens=%d query=%q body=%d", sabOpens, sabQuery, len(sabBody))
	}
	assertMultipartBody(t, sabBody, artifactBytes, "name", "Release.nzb", "application/x-nzb", []formField{
		{name: "cat", value: "tv"},
	})
	sabMu.Unlock()

	// A rotated certificate stops on the old pin and succeeds after re-pinning.
	rotatedCert := selfSigned(t)
	rotated, _, _ := newUploadServerWithCert(t, "Ok.", &rotatedCert)
	rotatedCfg := cfg
	rotatedCfg.OriginPort = rotated.Listener.Addr().(*net.TCPAddr).Port
	oldPinClient := newUploadClient(t, pin)
	oldPinDriver, err := NewQBittorrent(rotatedCfg, oldPinClient, map[string][]byte{"username": []byte("admin"), "password": []byte("secret")})
	if err != nil {
		t.Fatal(err)
	}
	err = oldPinDriver.Test(t.Context())
	var refusal *outbound.Error
	if !errors.As(err, &refusal) || refusal.Reason != outbound.ReasonRejected || refusal.Params["tls"] != "pin_mismatch" {
		t.Fatalf("rotated pin test = %v, want tls pin mismatch", err)
	}
	rePinned := newUploadClient(t, pinOf(rotated.Certificate()))
	rePinnedDriver, err := NewQBittorrent(rotatedCfg, rePinned, map[string][]byte{"username": []byte("admin"), "password": []byte("secret")})
	if err != nil {
		t.Fatal(err)
	}
	if err := rePinnedDriver.Test(t.Context()); err != nil {
		t.Fatalf("re-pinned test: %v", err)
	}
}

func TestClientPin(t *testing.T) {
	server, _, _ := newUploadServer(t, "Ok.")
	client := newUploadClient(t, pinOf(server.Certificate()))
	cfg := ClientConfig{ID: "pin", Kind: ClientQBittorrent, Protocol: ProtocolTorrent, OriginScheme: "https", OriginHost: "127.0.0.1", OriginPort: server.Listener.Addr().(*net.TCPAddr).Port, Settings: map[string]string{}}
	driver, err := NewQBittorrent(cfg, client, map[string][]byte{"username": []byte("u"), "password": []byte("p")})
	if err != nil {
		t.Fatal(err)
	}
	if err := driver.Test(t.Context()); err != nil {
		t.Fatalf("confirmed pin: %v", err)
	}
}
