package grab

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/client"
	"github.com/ViktorsBaikers/Boxset/internal/indexer"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/store"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

const validNZB = `<?xml version="1.0"?><nzb xmlns="http://www.newzbin.com/DTD/2003/nzb">
<file poster="x" date="1" subject="Dune 2021 1080p"><groups><group>alt.binaries</group></groups>
<segments><segment bytes="10" number="1">abc@example</segment></segments></file></nzb>`

type grabAuthority struct{ cfg auth.BypassConfig }

func (a grabAuthority) CurrentBypass() (auth.BypassConfig, bool) { return a.cfg, true }
func (a grabAuthority) RecheckSlotAutomation(context.Context, *sql.Tx, auth.AutomationSlotRef, auth.ExecutionBinding, time.Time) error {
	return auth.ErrAutomationUnavailable
}

type grabFixture struct {
	db        *store.DB
	path      string
	dir       string
	hasher    *auth.Hasher
	actor     auth.Actor
	current   auth.CurrentAuthority
	execution Execution
	release   Release
	slots     []int64
}

func newGrabFixture(t *testing.T) *grabFixture {
	t.Helper()
	dir := t.TempDir()
	path := dir + "/store.db"
	db, err := store.Open(t.Context(), path, store.Options{})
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
	principal, err := auth.SessionPrincipal(session)
	if err != nil {
		t.Fatal(err)
	}
	subject, err := auth.PersistentSubjectFor(principal)
	if err != nil {
		t.Fatal(err)
	}
	var installation string
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT install_id FROM installation WHERE id = 1`).Scan(&installation)
	}); err != nil {
		t.Fatal(err)
	}
	key := string(subject.Key)
	execution := Execution{ID: 6, InstallationID: installation, SubjectKind: "user", SubjectKey: key}
	slots := []int64{1, 2}
	release := Release{
		ID: 1, Revision: 5, SearchID: 2, QueryID: 3, ArtifactID: 4, ArtifactKind: "nzb",
		Key: "rel-1", Title: "Dune 2021 1080p", Protocol: client.ProtocolUsenet,
	}
	scope := grabExecutionScope(Request{Execution: execution, ClientID: "cinema", Release: release, Slots: slots})
	binding := executionBindingDigest(execution, scope)
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		for _, query := range []string{
			`INSERT INTO client_config (id, revision, kind, name, enabled, protocol, priority, implementation, version, api_version,
				origin_scheme, origin_host, origin_port, tls_pin_spki, category, scope_revision, settings,
				remove_completed_downloads, remove_failed_downloads, created_at, updated_at)
			 VALUES ('cinema', 1, 'qbittorrent', 'Cinema', 1, 'torrent', 5, 'qbittorrent', '5.0', '2.8',
				'http', '127.0.0.1', 8080, NULL, '', 1, '{}', NULL, NULL, 1, 1)`,
			`INSERT INTO indexer_config (key, name, kind, base_url, api_path, secret_id, enabled, priority,
				config_revision, capability_revision, api_limit, api_window_s, grab_limit, grab_window_s, created_at, updated_at)
			 VALUES ('news', 'News', 'newznab', 'https://indexer.test', '/api', 1, 1, 5, 1, 1, 10, 60, 5, 60, 1, 1)`,
			`INSERT INTO indexer_search (id, source_id, mode, state, accepted_at, completed_queries, total_queries,
				physical_reserved, physical_finished, revision)
			 VALUES (2, 1, 'interactive', 'complete', 1, 1, 1, 1, 1, 1)`,
			`INSERT INTO indexer_query (id, search_id, mode, query, state, physical_used, result_count, reason, revision)
			 VALUES (3, 2, 'movie', 'Dune', 'complete', 1, 1, '', 1)`,
			`INSERT INTO release_artifact (id, kind, sha256, infohash_v1, infohash_v2, size_bytes, expires_at, staging, locator, decoded_length, created_at)
			 VALUES (4, 'nzb', NULL, NULL, NULL, NULL, NULL, 'unknown', '', NULL, 1)`,
			`INSERT INTO release_cache (id, source_id, search_id, query_id, key, revision, protocol, name, artifact_id, body, created_at)
			 VALUES (1, 1, 2, 3, 'rel-1', 5, 'usenet', 'Dune 2021 1080p', 4,
			 '{"title":"Dune 2021 1080p","protocol":"usenet"}', 1)`,
			`INSERT INTO title (id, metadata_id, kind, name) VALUES (1, 'tmdb:1', 'movie', 'Dune')`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			 VALUES (1, 1, 'primary', 'Dune', 'HD-1080p', 1, 'local', 1, 'en', 'en', 'missing', NULL)`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			 VALUES (2, 1, 'alternate', 'Dune', 'any', 0, 'local', 1, 'en', 'en', 'missing', NULL)`,
			`INSERT INTO auth_execution (id, installation_id, origin, operation_kind, operation_id, resource_kind, resource_id,
				subject_kind, subject_key, subject_user_id, credential_kind, credential_revision, permission_revision,
				identity_config_revision, restore_epoch, accepted_rights, payload_sha256, binding_sha256, expires_at, created_at)
			 VALUES (6, '` + installation + `', 'user_execution', 'grab', 1, 'release', 1, 'user', '` + key + `', 7,
				'key', 1, 1, 1, 1, '["library:read"]', '` + scope.payload + `', '` + binding + `', 999999, 1)`,
			`INSERT INTO grab_selection (search_id, release_id, release_revision, config_revision, expires_at, revision, created_at)
			 VALUES (2, 1, 5, 1, 999999, 1, 1)`,
		} {
			if _, err := tx.ExecContext(t.Context(), query); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return &grabFixture{
		db:        db,
		path:      path,
		dir:       dir,
		hasher:    hasher,
		actor:     auth.ActorOf(session),
		current:   grabAuthority{cfg: cfg},
		execution: execution,
		release:   release,
		slots:     slots,
	}
}

func (f *grabFixture) service(t *testing.T, fetcher ArtifactFetcher, drivers DriverSource) *Service {
	t.Helper()
	spool, err := OpenSpool(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = spool.Close() })
	return New(f.db, Config{Spool: spool, Fetcher: fetcher, Drivers: drivers, Current: f.current, Now: func() time.Time { return time.Unix(1000, 0) }})
}

func (f *grabFixture) request() Request {
	return Request{Execution: f.execution, ClientID: "cinema", Release: f.release, Slots: f.slots}
}

// authorize records the execution binding for the fixture's current release
// identity, so a test that rewrites the release re-authorizes the same row.
func (f *grabFixture) authorize(t *testing.T) {
	t.Helper()
	scope := grabExecutionScope(f.request())
	if err := f.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE auth_execution SET payload_sha256 = ?, binding_sha256 = ? WHERE id = ?`,
			scope.payload, executionBindingDigest(f.execution, scope), f.execution.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

// setArtifactKind changes the retained artifact's kind and the request that
// selects it, so a magnet arm names a row the store actually carries.
func (f *grabFixture) setArtifactKind(t *testing.T, kind string) {
	t.Helper()
	if err := f.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE release_artifact SET kind = ? WHERE id = ?`, kind, f.release.ArtifactID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f.release.ArtifactKind = kind
	f.authorize(t)
}

type fakeFetcher struct {
	body   []byte
	magnet string
	err    error
	calls  int
}

func (f *fakeFetcher) FetchArtifact(ctx context.Context, ref indexer.ReleaseRef, sink *outbound.BodySink) (indexer.ArtifactFetch, error) {
	f.calls++
	if f.err != nil {
		return indexer.ArtifactFetch{}, f.err
	}
	if f.magnet != "" {
		return indexer.ArtifactFetch{Magnet: f.magnet}, nil
	}
	if sink == nil || sink.Consume == nil {
		return indexer.ArtifactFetch{}, errors.New("no sink")
	}
	if err := sink.Consume(ctx, bytes.NewReader(f.body)); err != nil {
		return indexer.ArtifactFetch{}, err
	}
	return indexer.ArtifactFetch{}, nil
}

type barrierFetcher struct {
	body    []byte
	mu      sync.Mutex
	arrived int
	ready   chan struct{}
}

func (f *barrierFetcher) FetchArtifact(_ context.Context, _ indexer.ReleaseRef, sink *outbound.BodySink) (indexer.ArtifactFetch, error) {
	f.mu.Lock()
	if f.ready == nil {
		f.ready = make(chan struct{})
	}
	f.arrived++
	if f.arrived == 2 {
		close(f.ready)
	}
	f.mu.Unlock()
	<-f.ready
	if err := sink.Consume(context.Background(), bytes.NewReader(f.body)); err != nil {
		return indexer.ArtifactFetch{}, err
	}
	return indexer.ArtifactFetch{}, nil
}

type fakeDriver struct {
	mu       sync.Mutex
	adds     int
	removes  int
	locates  int
	syncs    int
	addErr   error
	ref      client.ItemRef
	members  []client.SelectedMember
	onAdd    func()
	artifact []byte
}

func (d *fakeDriver) Test(context.Context) error { return nil }

func (d *fakeDriver) Add(_ context.Context, submission client.Submission, artifact client.Artifact) (client.ItemRef, error) {
	d.mu.Lock()
	d.adds++
	d.mu.Unlock()
	if d.onAdd != nil {
		d.onAdd()
	}
	if d.addErr != nil {
		return client.ItemRef{}, d.addErr
	}
	if artifact.Open != nil {
		reader, err := artifact.Open(context.Background())
		if err != nil {
			return client.ItemRef{}, err
		}
		defer func() { _ = reader.Close() }()
		buf := new(bytes.Buffer)
		if _, err := buf.ReadFrom(reader); err != nil {
			return client.ItemRef{}, err
		}
		d.artifact = buf.Bytes()
	}
	return d.ref, nil
}

func (d *fakeDriver) Locate(ctx context.Context, ref client.ItemRef) (client.SelectedMember, error) {
	d.mu.Lock()
	d.locates++
	d.mu.Unlock()
	for _, member := range d.members {
		if member.ItemID == ref.ItemID {
			return member, nil
		}
	}
	return client.SelectedMember{}, client.ErrItemNotFound
}

func (d *fakeDriver) Sync(context.Context) ([]client.SelectedMember, error) {
	d.mu.Lock()
	d.syncs++
	d.mu.Unlock()
	return d.members, nil
}

func (d *fakeDriver) Remove(context.Context, client.ItemRef) error {
	d.mu.Lock()
	d.removes++
	d.mu.Unlock()
	return d.addErr
}

func (d *fakeDriver) addCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.adds
}

func (d *fakeDriver) removeCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.removes
}

func (d *fakeDriver) lookupCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.locates + d.syncs
}

type fakeMagnetDriver struct {
	*fakeDriver
	magnet string
}

func (d *fakeMagnetDriver) AddMagnet(_ context.Context, _ client.Submission, magnet string) (client.ItemRef, error) {
	d.magnet = magnet
	return d.ref, nil
}

func (d *fakeMagnetDriver) DriverSource() DriverSource {
	return DriverFunc(func(context.Context, string) (client.Driver, error) { return d, nil })
}

func driverOf(d *fakeDriver) DriverSource {
	return DriverFunc(func(context.Context, string) (client.Driver, error) { return d, nil })
}

func countRows(t *testing.T, db *store.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), query, args...).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

// otherGrabActor creates a second user, logs it in and returns its actor, so
// a test can drive an operation as a principal other than the grab owner.
func otherGrabActor(t *testing.T, fx *grabFixture) auth.Actor {
	t.Helper()
	if _, err := auth.CreateUser(t.Context(), fx.db, fx.hasher, "other", "correct horse battery", auth.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	other, _, _, err := auth.NewSetup(fx.db, fx.hasher, fx.dir).Sessions().Login(t.Context(), "other", "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	return auth.ActorOf(other)
}

// TestGrabReconcileRefusesOtherActor proves a grab submitted by another
// principal creates no intent or submission and never reaches the client.
func TestGrabReconcileRefusesOtherActor(t *testing.T) {
	fx := newGrabFixture(t)
	driver := &fakeDriver{}
	svc := fx.service(t, &fakeFetcher{body: []byte(validNZB)}, driverOf(driver))
	if _, err := svc.Grab(t.Context(), otherGrabActor(t, fx), fx.request()); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("other-actor grab = %v, want ErrInvalidRequest", err)
	}
	if driver.addCount() != 0 {
		t.Fatalf("refused grab reached the client %d times", driver.addCount())
	}
	if n := countRows(t, fx.db, `SELECT count(*) FROM grab_intent`); n != 0 {
		t.Fatalf("refused grab created %d intents, want 0", n)
	}
	if n := countRows(t, fx.db, `SELECT count(*) FROM grab_submission`); n != 0 {
		t.Fatalf("refused grab created %d submissions, want 0", n)
	}
}

// insertExecution records one durable execution binding for the exact operation
// a request will name.
func insertExecution(t *testing.T, db *store.DB, execution Execution, scope executionScope, operationID int64) {
	t.Helper()
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `INSERT INTO auth_execution (id, installation_id, origin, operation_kind,
			operation_id, resource_kind, resource_id, subject_kind, subject_key, subject_user_id, credential_kind,
			credential_revision, permission_revision, identity_config_revision, restore_epoch, accepted_rights,
			payload_sha256, binding_sha256, expires_at, created_at)
			VALUES (?, ?, 'user_execution', ?, ?, ?, ?, 'user', ?, 7, 'key', 1, 1, 1, 1,
			'["library:read"]', ?, ?, 999999, 1)`, execution.ID, execution.InstallationID, scope.kind, operationID,
			scope.resource, scope.resourceID, execution.SubjectKey, scope.payload, executionBindingDigest(execution, scope))
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSubmission(t *testing.T) {
	fx := newGrabFixture(t)
	driver := &fakeDriver{ref: client.ItemRef{ClientID: "cinema", ItemID: "nzo-1"}}
	var intent, submission int
	driver.onAdd = func() {
		intent = countRows(t, fx.db, `SELECT count(*) FROM grab_intent`)
		submission = countRows(t, fx.db, `SELECT count(*) FROM grab_submission WHERE state = 'pending'`)
		var seal string
		if err := fx.db.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(t.Context(), `SELECT sha256 FROM release_artifact WHERE id = ?`, fx.release.ArtifactID).Scan(&seal)
		}); err != nil {
			t.Fatal(err)
		}
		if seal == "" {
			t.Fatal("the artifact seal is not written before the client add")
		}
	}
	svc := fx.service(t, &fakeFetcher{body: []byte(validNZB)}, driverOf(driver))
	receipt, err := svc.Grab(t.Context(), fx.actor, fx.request())
	if err != nil {
		t.Fatal(err)
	}
	if receipt.State != "submitted" || receipt.ItemID != "nzo-1" {
		t.Fatalf("receipt = %+v", receipt)
	}
	if intent != 1 || submission != 1 {
		t.Fatalf("intent/submission at add = %d/%d, want 1/1", intent, submission)
	}
	if driver.addCount() != 1 {
		t.Fatalf("adds = %d", driver.addCount())
	}
	if !bytes.Equal(driver.artifact, []byte(validNZB)) {
		t.Fatalf("the driver read %d bytes", len(driver.artifact))
	}
}

func TestGrab(t *testing.T) {
	t.Run("success, replay and expiry", func(t *testing.T) {
		fx := newGrabFixture(t)
		driver := &fakeDriver{ref: client.ItemRef{ClientID: "cinema", ItemID: "nzo-1"}}
		svc := fx.service(t, &fakeFetcher{body: []byte(validNZB)}, driverOf(driver))
		receipt, err := svc.Grab(t.Context(), fx.actor, fx.request())
		if err != nil || receipt.State != "submitted" || receipt.Replayed {
			t.Fatalf("grab = %+v, %v", receipt, err)
		}
		replay, err := svc.Grab(t.Context(), fx.actor, fx.request())
		if err != nil || !replay.Replayed || replay.IntentID != receipt.IntentID {
			t.Fatalf("replay = %+v, %v", replay, err)
		}
		if driver.addCount() != 1 {
			t.Fatalf("a replay sent a second add: %d", driver.addCount())
		}
		// A replay resolves the old receipt even after the selection expires.
		if err := fx.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `UPDATE grab_selection SET expires_at = 1`)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Grab(t.Context(), fx.actor, fx.request()); err != nil {
			t.Fatalf("expired replay = %v", err)
		}
	})
	t.Run("an expired or missing selection is release_expired", func(t *testing.T) {
		fx := newGrabFixture(t)
		if err := fx.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `UPDATE grab_selection SET expires_at = 1`)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		svc := fx.service(t, &fakeFetcher{body: []byte(validNZB)}, driverOf(&fakeDriver{}))
		if _, err := svc.Grab(t.Context(), fx.actor, fx.request()); !errors.Is(err, ErrReleaseExpired) {
			t.Fatalf("expired = %v, want ErrReleaseExpired", err)
		}
	})
	t.Run("an active blocklist entry refuses before intent and add", func(t *testing.T) {
		fx := newGrabFixture(t)
		if err := fx.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `INSERT INTO blocklist
				(release_key, title, protocol, indexer, reason, origin, state, created_at)
				VALUES ('blocked-1', 'Dune 2021 1080p', 'usenet', '', 'quality', 'native', 'active', 1)`)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		req := fx.request()
		// A rewritten request title must not escape the retained release's row.
		req.Release.Title = "Rewritten 2160p"
		driver := &fakeDriver{ref: client.ItemRef{ClientID: "cinema", ItemID: "nzo-1"}}
		svc := fx.service(t, &fakeFetcher{body: []byte(validNZB)}, driverOf(driver))
		if _, err := svc.Grab(t.Context(), fx.actor, req); !errors.Is(err, ErrReleaseBlocked) {
			t.Fatalf("blocked = %v, want ErrReleaseBlocked", err)
		}
		if driver.addCount() != 0 || countRows(t, fx.db, `SELECT count(*) FROM grab_intent`) != 0 {
			t.Fatal("a blocked release reached intent or a client add")
		}
	})
	t.Run("an infohash blocklist entry refuses the magnet", func(t *testing.T) {
		fx := newGrabFixture(t)
		fx.setArtifactKind(t, "magnet")
		magnet := "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567&dn=Dune"
		if err := fx.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `INSERT INTO blocklist
				(release_key, title, protocol, indexer, infohash, reason, origin, state, created_at)
				VALUES ('blocked-hash', 'Other title', 'torrent', 'other', '0123456789abcdef0123456789abcdef01234567', 'quality', 'native', 'active', 1)`)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		driver := &fakeMagnetDriver{fakeDriver: &fakeDriver{}}
		svc := fx.service(t, &fakeFetcher{magnet: magnet}, driver.DriverSource())
		if _, err := svc.Grab(t.Context(), fx.actor, fx.request()); !errors.Is(err, ErrReleaseBlocked) {
			t.Fatalf("blocked = %v, want ErrReleaseBlocked", err)
		}
		if driver.magnet != "" || countRows(t, fx.db, `SELECT count(*) FROM grab_intent`) != 0 {
			t.Fatal("an infohash-blocked magnet reached intent or a client add")
		}
	})
	t.Run("an undecodable retained body refuses the grab", func(t *testing.T) {
		fx := newGrabFixture(t)
		if err := fx.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `UPDATE release_cache SET body = '[1,2,3]' WHERE id = ?`, fx.release.ID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		driver := &fakeDriver{ref: client.ItemRef{ClientID: "cinema", ItemID: "nzo-1"}}
		svc := fx.service(t, &fakeFetcher{body: []byte(validNZB)}, driverOf(driver))
		_, err := svc.Grab(t.Context(), fx.actor, fx.request())
		var typeErr *json.UnmarshalTypeError
		if !errors.As(err, &typeErr) {
			t.Fatalf("wrong-shape body = %v, want the decode error", err)
		}
		if driver.addCount() != 0 || countRows(t, fx.db, `SELECT count(*) FROM grab_intent`) != 0 {
			t.Fatal("an undecodable retained body reached intent or a client add")
		}
	})
	t.Run("a failed durable failure write never returns a terminal receipt", func(t *testing.T) {
		refused := errors.New("client refused the add")
		noDriver := errors.New("driver unavailable")
		magnet := "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567&dn=Dune"
		for _, tc := range []struct {
			name        string
			arm         func(t *testing.T, fx *grabFixture) (ArtifactFetcher, DriverSource)
			clientErr   error
			wantUnknown bool
		}{
			{
				name: "refused add",
				arm: func(*testing.T, *grabFixture) (ArtifactFetcher, DriverSource) {
					return &fakeFetcher{body: []byte(validNZB)}, driverOf(&fakeDriver{addErr: refused})
				},
				clientErr: refused,
			},
			{
				name: "unknown add",
				arm: func(*testing.T, *grabFixture) (ArtifactFetcher, DriverSource) {
					return &fakeFetcher{body: []byte(validNZB)},
						driverOf(&fakeDriver{addErr: &outbound.Error{Reason: "mutation_timeout", Unknown: true}})
				},
				wantUnknown: true,
			},
			{
				name: "unavailable driver",
				arm: func(*testing.T, *grabFixture) (ArtifactFetcher, DriverSource) {
					return &fakeFetcher{body: []byte(validNZB)}, DriverFunc(func(context.Context, string) (client.Driver, error) {
						return nil, noDriver
					})
				},
				clientErr: noDriver,
			},
			{
				name: "magnet without a magnet driver",
				arm: func(t *testing.T, fx *grabFixture) (ArtifactFetcher, DriverSource) {
					fx.setArtifactKind(t, "magnet")
					return &fakeFetcher{magnet: magnet}, driverOf(&fakeDriver{})
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				fx := newGrabFixture(t)
				if err := fx.db.Write(t.Context(), func(tx *sql.Tx) error {
					_, err := tx.ExecContext(t.Context(), `CREATE TRIGGER fail_submission_write
						BEFORE UPDATE ON grab_submission BEGIN SELECT RAISE(ABORT, 'durable_write_failed'); END`)
					return err
				}); err != nil {
					t.Fatal(err)
				}
				fetcher, drivers := tc.arm(t, fx)
				svc := fx.service(t, fetcher, drivers)
				receipt, err := svc.Grab(t.Context(), fx.actor, fx.request())
				if err == nil {
					t.Fatalf("a failed durable write returned receipt %+v", receipt)
				}
				if tc.wantUnknown && errors.Is(err, ErrUnknownOutcome) {
					t.Fatalf("a failed durable write reported a reconciling outcome: %v", err)
				}
				if tc.clientErr != nil && !errors.Is(err, tc.clientErr) {
					t.Fatalf("the client error was dropped: %v", err)
				}
				var state string
				if err := fx.db.Read(t.Context(), func(tx *sql.Tx) error {
					return tx.QueryRowContext(t.Context(), `SELECT state FROM grab_submission WHERE intent_id = ?`, receipt.IntentID).Scan(&state)
				}); err != nil {
					t.Fatal(err)
				}
				if state != "pending" {
					t.Fatalf("submission state = %q, want the durable pending row", state)
				}
			})
		}
	})
	t.Run("a changed retained revision is release_expired", func(t *testing.T) {
		fx := newGrabFixture(t)
		if err := fx.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `UPDATE grab_selection SET release_revision = 2`)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		svc := fx.service(t, &fakeFetcher{body: []byte(validNZB)}, driverOf(&fakeDriver{}))
		if _, err := svc.Grab(t.Context(), fx.actor, fx.request()); !errors.Is(err, ErrReleaseExpired) {
			t.Fatalf("revision = %v, want ErrReleaseExpired", err)
		}
	})
	t.Run("a wrong principal or mismatched execution is refused", func(t *testing.T) {
		fx := newGrabFixture(t)
		driver := &fakeDriver{}
		svc := fx.service(t, &fakeFetcher{body: []byte(validNZB)}, driverOf(driver))
		if _, err := auth.CreateUser(t.Context(), fx.db, fx.hasher, "other", "correct horse battery", auth.RoleAdmin); err != nil {
			t.Fatal(err)
		}
		other, _, _, err := auth.NewSetup(fx.db, fx.hasher, fx.dir).Sessions().Login(t.Context(), "other", "correct horse battery")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Grab(t.Context(), auth.ActorOf(other), fx.request()); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("wrong principal = %v, want ErrInvalidRequest", err)
		}
		mismatched := Execution{ID: 8, InstallationID: fx.execution.InstallationID, SubjectKind: "user", SubjectKey: fx.execution.SubjectKey}
		otherRelease := fx.request()
		otherRelease.Release.ID = 2
		insertExecution(t, fx.db, mismatched, grabExecutionScope(otherRelease), 2)
		req := fx.request()
		req.Execution = Execution{ID: mismatched.ID}
		if _, err := svc.Grab(t.Context(), fx.actor, req); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("mismatched execution = %v, want ErrInvalidRequest", err)
		}
		if err := fx.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `UPDATE auth_execution SET expires_at = 1 WHERE id = ?`, fx.execution.ID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Grab(t.Context(), fx.actor, fx.request()); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("expired execution = %v, want ErrInvalidRequest", err)
		}
		if driver.addCount() != 0 || countRows(t, fx.db, `SELECT count(*) FROM grab_intent`) != 0 {
			t.Fatal("a refused execution reached intent or a client add")
		}
	})
	t.Run("an execution payload that is not the selected slot set is refused", func(t *testing.T) {
		fx := newGrabFixture(t)
		driver := &fakeDriver{}
		svc := fx.service(t, &fakeFetcher{body: []byte(validNZB)}, driverOf(driver))
		for _, slots := range [][]int64{{1}, {1, 3}} {
			req := fx.request()
			req.Slots = slots
			if _, err := svc.Grab(t.Context(), fx.actor, req); !errors.Is(err, ErrInvalidRequest) {
				t.Fatalf("payload slots %v = %v, want ErrInvalidRequest", slots, err)
			}
		}
		if driver.addCount() != 0 || countRows(t, fx.db, `SELECT count(*) FROM grab_intent`) != 0 {
			t.Fatal("a mismatched payload reached intent or a client add")
		}
	})
	t.Run("a request artifact that is not the retained binding is refused", func(t *testing.T) {
		fx := newGrabFixture(t)
		svc := fx.service(t, &fakeFetcher{body: []byte(validNZB)}, driverOf(&fakeDriver{}))
		req := fx.request()
		req.Release.ArtifactID = 2
		if _, err := svc.Grab(t.Context(), fx.actor, req); !errors.Is(err, ErrArtifactUnavailable) {
			t.Fatalf("artifact id = %v, want ErrArtifactUnavailable", err)
		}
		if err := fx.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `UPDATE release_artifact SET kind = 'torrent' WHERE id = ?`, fx.release.ArtifactID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Grab(t.Context(), fx.actor, fx.request()); !errors.Is(err, ErrArtifactUnavailable) {
			t.Fatalf("artifact kind = %v, want ErrArtifactUnavailable", err)
		}
		if err := fx.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `UPDATE release_cache SET revision = 2 WHERE id = ?`, fx.release.ID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Grab(t.Context(), fx.actor, fx.request()); !errors.Is(err, ErrReleaseExpired) {
			t.Fatalf("retained revision = %v, want ErrReleaseExpired", err)
		}
	})
	t.Run("an unknown add is retained and never resent", func(t *testing.T) {
		fx := newGrabFixture(t)
		driver := &fakeDriver{addErr: &outbound.Error{Reason: "mutation_timeout", Unknown: true}}
		svc := fx.service(t, &fakeFetcher{body: []byte(validNZB)}, driverOf(driver))
		receipt, err := svc.Grab(t.Context(), fx.actor, fx.request())
		if !errors.Is(err, ErrUnknownOutcome) || receipt.State != "unknown" {
			t.Fatalf("unknown grab = %+v, %v", receipt, err)
		}
		if driver.addCount() != 1 {
			t.Fatalf("adds = %d", driver.addCount())
		}
		replay, err := svc.Grab(t.Context(), fx.actor, fx.request())
		if err != nil || !replay.Replayed || replay.State != "unknown" {
			t.Fatalf("unknown replay = %+v, %v", replay, err)
		}
		if driver.addCount() != 1 {
			t.Fatalf("unknown replay resent the add: %d", driver.addCount())
		}
		driver.members = []client.SelectedMember{{
			ItemRef: client.ItemRef{ClientID: "cinema", ItemID: "nzo-1"}, Name: "Dune 2021 1080p", SizeBytes: 10,
		}}
		reconciled, err := svc.Reconcile(t.Context(), fx.actor, receipt.SelectedWorkID)
		if err != nil || reconciled.State != "submitted" || reconciled.ItemID != "nzo-1" {
			t.Fatalf("reconcile = %+v, %v", reconciled, err)
		}
		if driver.addCount() != 1 {
			t.Fatalf("reconcile resent the add: %d", driver.addCount())
		}
		if driver.lookupCount() != 1 {
			t.Fatalf("reconcile locates = %d, want 1", driver.lookupCount())
		}
	})
	t.Run("a reconciliation rechecks the intent execution before dialling", func(t *testing.T) {
		fx := newGrabFixture(t)
		driver := &fakeDriver{addErr: &outbound.Error{Reason: "mutation_timeout", Unknown: true}}
		svc := fx.service(t, &fakeFetcher{body: []byte(validNZB)}, driverOf(driver))
		receipt, err := svc.Grab(t.Context(), fx.actor, fx.request())
		if !errors.Is(err, ErrUnknownOutcome) || receipt.State != "unknown" {
			t.Fatalf("unknown grab = %+v, %v", receipt, err)
		}
		if _, err := svc.Reconcile(t.Context(), auth.Actor{}, receipt.SelectedWorkID); !errors.Is(err, auth.ErrSessionInvalid) {
			t.Fatalf("reconcile without the intent's actor = %v, want ErrSessionInvalid", err)
		}
		if driver.lookupCount() != 0 {
			t.Fatalf("a refused reconcile dialled the client: locates=%d", driver.lookupCount())
		}
		if err := fx.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `UPDATE auth_execution SET expires_at = 1 WHERE id = ?`, fx.execution.ID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Reconcile(t.Context(), fx.actor, receipt.SelectedWorkID); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("reconcile under an expired execution = %v, want ErrInvalidRequest", err)
		}
		if driver.lookupCount() != 0 {
			t.Fatalf("an expired reconcile dialled the client: locates=%d", driver.lookupCount())
		}
	})
	t.Run("an interactive search selection resolves a real grab", func(t *testing.T) {
		fx := newGrabFixture(t)
		feed := `<rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel>
<item><title>Dune 2021 1080p</title><guid>g-1</guid><link>http://peer/1</link>
<enclosure url="http://peer/1" length="10" type="application/x-nzb"/>
<newznab:attr name="size" value="10"/></item>
</channel></rss>`
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, feed)
		}))
		defer server.Close()
		source := indexer.New(fx.db, outbound.New(outbound.Config{
			Slot:    func(context.Context) (func(), error) { return func() {}, nil },
			Version: "test",
		}), secret.New(fx.db, t.TempDir()), indexer.Config{Now: func() time.Time { return time.Unix(1000, 0) }})
		saved, err := source.Save(t.Context(), indexer.SaveInput{
			Key: "feed", Name: "Feed", Kind: "newznab", BaseURL: server.URL, APIPath: "/api",
			APIKey: "secret-key", APILimit: 10, APIWindowSeconds: 60,
			GrabLimit: 5, GrabWindowSeconds: 60,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := fx.db.Write(t.Context(), func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(t.Context(), `UPDATE indexer_config SET enabled = 1 WHERE id = ?`, saved.ID); err != nil {
				return err
			}
			return storedb.New(tx).UpsertIndexerStatus(t.Context(), storedb.UpsertIndexerStatusParams{
				SourceID: int64(saved.ID), State: "ok", ConfigRevision: saved.ConfigRevision,
			})
		}); err != nil {
			t.Fatal(err)
		}
		result, err := source.Search(t.Context(), saved.ID, "Dune")
		if err != nil || len(result.Releases) != 1 {
			t.Fatalf("search = %+v, %v", result, err)
		}
		release := result.Releases[0]
		if release.Artifact == nil {
			t.Fatal("the search release carries no artifact")
		}
		req := fx.request()
		req.Release = Release{
			ID: release.Ref.ID, Revision: release.Ref.Revision,
			SearchID: release.Ref.SearchID, QueryID: release.Ref.QueryID,
			ArtifactID: release.Artifact.ID, ArtifactKind: release.Artifact.Kind,
			Key: release.Key, Title: release.Title, Protocol: client.Protocol(release.Protocol),
		}
		if n := countRows(t, fx.db, `SELECT count(*) FROM grab_selection WHERE search_id = ? AND release_id = ?`,
			int64(release.Ref.SearchID), int64(release.Ref.ID)); n != 1 {
			t.Fatalf("the interactive search persisted %d selections", n)
		}
		driver := &fakeDriver{ref: client.ItemRef{ClientID: "cinema", ItemID: "nzo-1"}}
		svc := fx.service(t, &fakeFetcher{body: []byte(validNZB)}, driverOf(driver))
		req.Execution = Execution{ID: 8, InstallationID: fx.execution.InstallationID, SubjectKind: "user", SubjectKey: fx.execution.SubjectKey}
		insertExecution(t, fx.db, req.Execution, grabExecutionScope(req), 1)
		receipt, err := svc.Grab(t.Context(), fx.actor, req)
		if err != nil || receipt.State != "submitted" {
			t.Fatalf("search-to-grab = %+v, %v", receipt, err)
		}
	})
	t.Run("equivalent concurrent grabs converge on one work and one add", func(t *testing.T) {
		fx := newGrabFixture(t)
		release := make(chan struct{})
		driver := &fakeDriver{ref: client.ItemRef{ClientID: "cinema", ItemID: "nzo-1"}, onAdd: func() { <-release }}
		svc := fx.service(t, &barrierFetcher{body: []byte(validNZB)}, driverOf(driver))
		type result struct {
			receipt Receipt
			err     error
		}
		results := make(chan result, 2)
		start := func() {
			go func() {
				receipt, err := svc.Grab(t.Context(), fx.actor, fx.request())
				results <- result{receipt, err}
			}()
		}
		start()
		start()
		// The loser resolves from the committed receipt while the winner's add
		// is still blocked, so the second answer proves convergence.
		loser := <-results
		close(release)
		winner := <-results
		for _, got := range []result{loser, winner} {
			if got.err != nil {
				t.Fatal(got.err)
			}
		}
		if loser.receipt.SelectedWorkID != winner.receipt.SelectedWorkID {
			t.Fatalf("receipts name works %d and %d", loser.receipt.SelectedWorkID, winner.receipt.SelectedWorkID)
		}
		if driver.addCount() != 1 {
			t.Fatalf("equivalent grabs made %d adds, want 1", driver.addCount())
		}
	})
	t.Run("the committed intent keeps the accepted binding", func(t *testing.T) {
		fx := newGrabFixture(t)
		driver := &fakeDriver{ref: client.ItemRef{ClientID: "cinema", ItemID: "nzo-1"}}
		svc := fx.service(t, &fakeFetcher{body: []byte(validNZB)}, driverOf(driver))
		receipt, err := svc.Grab(t.Context(), fx.actor, fx.request())
		if err != nil {
			t.Fatal(err)
		}
		var search, query, artifact, revision, execution, workExecution int64
		var kind, title, protocol string
		if err := fx.db.Read(t.Context(), func(tx *sql.Tx) error {
			if err := tx.QueryRowContext(t.Context(), `SELECT search_id, query_id, artifact_id, release_revision,
				execution_id, kind, title, protocol FROM grab_intent WHERE selected_work_id = ?`, receipt.SelectedWorkID).
				Scan(&search, &query, &artifact, &revision, &execution, &kind, &title, &protocol); err != nil {
				return err
			}
			return tx.QueryRowContext(t.Context(), `SELECT execution_id FROM selected_work WHERE id = ?`, receipt.SelectedWorkID).
				Scan(&workExecution)
		}); err != nil {
			t.Fatal(err)
		}
		if search != int64(fx.release.SearchID) || query != int64(fx.release.QueryID) ||
			artifact != fx.release.ArtifactID || revision != fx.release.Revision ||
			execution != fx.execution.ID || workExecution != fx.execution.ID {
			t.Fatalf("intent binding = %d/%d/%d/%d/%d work=%d", search, query, artifact, revision, execution, workExecution)
		}
		if search == query || query == artifact || artifact == revision || revision == execution {
			t.Fatalf("the fixture ids are not distinct: %d/%d/%d/%d/%d", search, query, artifact, revision, execution)
		}
		if kind != "nzb" || title != fx.release.Title || protocol != string(fx.release.Protocol) {
			t.Fatalf("retained identity = %q/%q/%q", kind, title, protocol)
		}
	})
	t.Run("a rewritten request title never becomes durable", func(t *testing.T) {
		fx := newGrabFixture(t)
		driver := &fakeDriver{ref: client.ItemRef{ClientID: "cinema", ItemID: "nzo-1"}}
		svc := fx.service(t, &fakeFetcher{body: []byte(validNZB)}, driverOf(driver))
		req := fx.request()
		req.Release.Title = "Rewritten 2160p"
		receipt, err := svc.Grab(t.Context(), fx.actor, req)
		if err != nil {
			t.Fatal(err)
		}
		var title string
		if err := fx.db.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(t.Context(), `SELECT title FROM grab_intent WHERE selected_work_id = ?`, receipt.SelectedWorkID).Scan(&title)
		}); err != nil {
			t.Fatal(err)
		}
		if title != fx.release.Title {
			t.Fatalf("durable title = %q, want the retained %q", title, fx.release.Title)
		}
	})
	t.Run("a wrong release or operation binding is refused", func(t *testing.T) {
		fx := newGrabFixture(t)
		driver := &fakeDriver{}
		svc := fx.service(t, &fakeFetcher{body: []byte(validNZB)}, driverOf(driver))
		wrongRelease := fx.request()
		wrongRelease.Release.ID = 2
		if _, err := svc.Grab(t.Context(), fx.actor, wrongRelease); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("wrong release = %v, want ErrInvalidRequest", err)
		}
		if err := fx.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `UPDATE auth_execution SET operation_kind = 'removal' WHERE id = ?`, fx.execution.ID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Grab(t.Context(), fx.actor, fx.request()); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("wrong operation = %v, want ErrInvalidRequest", err)
		}
		if driver.addCount() != 0 || countRows(t, fx.db, `SELECT count(*) FROM grab_intent`) != 0 {
			t.Fatal("a refused execution binding reached intent or a client add")
		}
	})
	t.Run("a replay with a different member set is an intent conflict", func(t *testing.T) {
		fx := newGrabFixture(t)
		driver := &fakeDriver{ref: client.ItemRef{ClientID: "cinema", ItemID: "nzo-1"}}
		svc := fx.service(t, &fakeFetcher{body: []byte(validNZB)}, driverOf(driver))
		if _, err := svc.Grab(t.Context(), fx.actor, fx.request()); err != nil {
			t.Fatal(err)
		}
		for i, slots := range [][]int64{{1}, {1, 2, 3}} {
			req := fx.request()
			req.Slots = slots
			execution := Execution{ID: int64(25 + i), InstallationID: fx.execution.InstallationID, SubjectKind: "user", SubjectKey: fx.execution.SubjectKey}
			insertExecution(t, fx.db, execution, grabExecutionScope(req), 1)
			req.Execution = execution
			if _, err := svc.Grab(t.Context(), fx.actor, req); !errors.Is(err, ErrIntentConflict) {
				t.Fatalf("replay slots %v = %v, want ErrIntentConflict", slots, err)
			}
		}
		if driver.addCount() != 1 {
			t.Fatalf("a mismatched replay added the release: %d", driver.addCount())
		}
	})
	t.Run("a withdrawn credential is refused as a credential", func(t *testing.T) {
		fx := newGrabFixture(t)
		driver := &fakeDriver{}
		svc := fx.service(t, &fakeFetcher{body: []byte(validNZB)}, driverOf(driver))
		if err := fx.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `DELETE FROM session`)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Grab(t.Context(), fx.actor, fx.request()); !errors.Is(err, auth.ErrSessionInvalid) {
			t.Fatalf("withdrawn credential = %v, want ErrSessionInvalid", err)
		}
		if driver.addCount() != 0 {
			t.Fatalf("a withdrawn credential reached the client: %d", driver.addCount())
		}
	})
	t.Run("an expired selection names the durable retained title", func(t *testing.T) {
		fx := newGrabFixture(t)
		svc := fx.service(t, &fakeFetcher{body: []byte(validNZB)}, driverOf(&fakeDriver{}))
		if err := fx.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `UPDATE grab_selection SET expires_at = 1`)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		req := fx.request()
		req.Release.Title = "Rewritten 2160p"
		_, err := svc.Grab(t.Context(), fx.actor, req)
		var expired *ReleaseExpiredError
		if !errors.As(err, &expired) || expired.Title != fx.release.Title {
			t.Fatalf("expired title = %+v, %v, want the retained %q", expired, err, fx.release.Title)
		}
	})
}

func TestSelectedWork(t *testing.T) {
	fx := newGrabFixture(t)
	driver := &fakeDriver{ref: client.ItemRef{ClientID: "cinema", ItemID: "nzo-1"}}
	svc := fx.service(t, &fakeFetcher{body: []byte(validNZB)}, driverOf(driver))
	receipt, err := svc.Grab(t.Context(), fx.actor, fx.request())
	if err != nil {
		t.Fatal(err)
	}
	var observation int64
	if err := fx.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT id FROM grab_observation WHERE submission_id = ?`, receipt.SubmissionID).Scan(&observation)
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Admit(t.Context(), receipt.SelectedWorkID, 1, observation, "admitted", ""); err != nil {
		t.Fatal(err)
	}
	if err := svc.Custody(t.Context(), receipt.SelectedWorkID, 1, "movies", "Dune/Dune.mkv", "held"); err != nil {
		t.Fatal(err)
	}
	view, err := svc.SelectedWork(t.Context(), receipt.SelectedWorkID)
	if err != nil {
		t.Fatal(err)
	}
	if view.State != "submitted" || len(view.Members) != 2 {
		t.Fatalf("view = %+v", view)
	}
	states := map[int64]string{}
	for _, member := range view.Members {
		states[member.SlotID] = member.State
	}
	if states[1] != "admitted" || states[2] != "pending" {
		t.Fatalf("member states = %v, want slot 1 admitted and slot 2 pending", states)
	}
	if view.Members[0].Admission != "admitted" || view.Members[0].Custody != "held" ||
		view.Members[0].RootKey != "movies" || view.Members[0].RelativePath != "Dune/Dune.mkv" {
		t.Fatalf("member evidence = %+v", view.Members[0])
	}
	if countRows(t, fx.db, `SELECT count(*) FROM selected_work WHERE state = 'completed'`) != 0 {
		t.Fatal("one admitted member promoted the whole work")
	}

	t.Run("a failed member evidence read is returned, not read as absence", func(t *testing.T) {
		ctx := t.Context()
		for _, tc := range []struct {
			name  string
			table string
			admit bool
		}{
			{name: "admission", table: "member_admission"},
			{name: "observation", table: "grab_observation", admit: true},
			{name: "custody", table: "member_custody"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				fx := newGrabFixture(t)
				driver := &fakeDriver{ref: client.ItemRef{ClientID: "cinema", ItemID: "nzo-1"}}
				svc := fx.service(t, &fakeFetcher{body: []byte(validNZB)}, driverOf(driver))
				receipt, err := svc.Grab(ctx, fx.actor, fx.request())
				if err != nil {
					t.Fatal(err)
				}
				if tc.admit {
					var observation int64
					if err := fx.db.Read(ctx, func(tx *sql.Tx) error {
						return tx.QueryRowContext(ctx, `SELECT id FROM grab_observation WHERE submission_id = ?`, receipt.SubmissionID).Scan(&observation)
					}); err != nil {
						t.Fatal(err)
					}
					if err := svc.Admit(ctx, receipt.SelectedWorkID, 1, observation, "admitted", ""); err != nil {
						t.Fatal(err)
					}
				}
				if err := fx.db.Write(ctx, func(tx *sql.Tx) error {
					_, err := tx.ExecContext(ctx, `ALTER TABLE `+tc.table+` RENAME TO `+tc.table+`_moved`)
					return err
				}); err != nil {
					t.Fatal(err)
				}
				if _, err := svc.SelectedWork(ctx, receipt.SelectedWorkID); err == nil {
					t.Fatalf("a failed %s read was reported as an absent member", tc.name)
				}
			})
		}
	})
}

func TestMemberAdmission(t *testing.T) {
	fx := newGrabFixture(t)
	driver := &fakeDriver{ref: client.ItemRef{ClientID: "cinema", ItemID: "nzo-1"}}
	svc := fx.service(t, &fakeFetcher{body: []byte(validNZB)}, driverOf(driver))
	receipt, err := svc.Grab(t.Context(), fx.actor, fx.request())
	if err != nil {
		t.Fatal(err)
	}
	var observation int64
	if err := fx.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT id FROM grab_observation WHERE submission_id = ?`, receipt.SubmissionID).Scan(&observation)
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Admit(t.Context(), receipt.SelectedWorkID, 1, observation, "review", "identity_conflict"); err != nil {
		t.Fatal(err)
	}
	if err := svc.Admit(t.Context(), receipt.SelectedWorkID, 1, observation+99, "admitted", ""); !errors.Is(err, ErrMemberNotFound) {
		t.Fatalf("foreign observation = %v, want ErrMemberNotFound", err)
	}
	if err := svc.Admit(t.Context(), receipt.SelectedWorkID, 99, observation, "admitted", ""); !errors.Is(err, ErrMemberNotFound) {
		t.Fatalf("non-member slot = %v, want ErrMemberNotFound", err)
	}
	// A real second submission's observation is foreign to this work.
	if err := fx.db.Write(t.Context(), func(tx *sql.Tx) error {
		statements := []string{
			`INSERT INTO client_config (id, revision, kind, name, enabled, protocol, priority, implementation, version, api_version,
				origin_scheme, origin_host, origin_port, tls_pin_spki, category, scope_revision, settings,
				remove_completed_downloads, remove_failed_downloads, created_at, updated_at)
			 VALUES ('other', 1, 'qbittorrent', 'Other', 1, 'torrent', 5, 'qbittorrent', '5.0', '2.8',
				'http', '127.0.0.1', 8081, NULL, '', 1, '{}', NULL, NULL, 1, 1)`,
			`INSERT INTO selected_work (id, client_id, release_id, execution_id, installation_id, subject_kind,
				subject_key, protocol, release_key, state, revision, created_at, updated_at)
			 VALUES (2, 'other', 1, ` + fmt.Sprint(fx.execution.ID) + `, '` + fx.execution.InstallationID + `', 'user',
				'` + fx.execution.SubjectKey + `', 'usenet', 'rel-1', 'accepted', 1, 1, 1)`,
			`INSERT INTO grab_intent (id, selected_work_id, client_id, release_id, release_revision, search_id, query_id,
				artifact_id, execution_id, protocol, kind, title, manifest_sha256, intent_sha256, state, revision, created_at, updated_at)
			 VALUES (2, 2, 'other', 1, 5, 2, 3, 4, ` + fmt.Sprint(fx.execution.ID) + `, 'usenet', 'nzb', 'Other',
				'` + strings.Repeat("c", 64) + `', '` + strings.Repeat("d", 64) + `', 'pending', 1, 1, 1)`,
			`INSERT INTO grab_submission (id, intent_id, attempt, state, revision, created_at, updated_at)
			 VALUES (2, 2, 1, 'pending', 1, 1, 1)`,
			`INSERT INTO grab_observation (id, submission_id, ordinal, item_id, name, size_bytes, state, observed_at)
			 VALUES (2, 2, 0, 'nzo-foreign', 'Foreign', 10, 'observed', 1)`,
		}
		for _, statement := range statements {
			if _, err := tx.ExecContext(t.Context(), statement); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Admit(t.Context(), receipt.SelectedWorkID, 1, 2, "admitted", ""); !errors.Is(err, ErrIntentConflict) {
		t.Fatalf("foreign observation = %v, want ErrIntentConflict", err)
	}
}

func TestGrabCorrection(t *testing.T) {
	fx := newGrabFixture(t)
	driver := &fakeDriver{ref: client.ItemRef{ClientID: "cinema", ItemID: "nzo-1"}}
	svc := fx.service(t, &fakeFetcher{body: []byte(validNZB)}, driverOf(driver))
	receipt, err := svc.Grab(t.Context(), fx.actor, fx.request())
	if err != nil {
		t.Fatal(err)
	}
	t.Run("a slot outside the work is member_not_found", func(t *testing.T) {
		if err := svc.Custody(t.Context(), receipt.SelectedWorkID, 99, "", "", "held"); !errors.Is(err, ErrMemberNotFound) {
			t.Fatalf("non-member custody = %v, want ErrMemberNotFound", err)
		}
		execution := Execution{ID: 33, InstallationID: fx.execution.InstallationID, SubjectKind: "user", SubjectKey: fx.execution.SubjectKey}
		foreign := RemovalRequest{SelectedWorkID: receipt.SelectedWorkID, SlotID: 99, Execution: execution, Effect: "record_only"}
		insertExecution(t, fx.db, execution, removalExecutionScope(foreign), 33)
		if _, err := svc.Remove(t.Context(), fx.actor, foreign); !errors.Is(err, ErrMemberNotFound) {
			t.Fatalf("non-member removal = %v, want ErrMemberNotFound", err)
		}
		if countRows(t, fx.db, `SELECT count(*) FROM member_custody WHERE slot_id = 99`) != 0 ||
			countRows(t, fx.db, `SELECT count(*) FROM grab_removal WHERE slot_id = 99`) != 0 {
			t.Fatal("a foreign slot reached custody or a removal row")
		}
	})
	members := []CorrectionMember{{SlotID: 1, Outcome: "succeeded"}, {SlotID: 2, Outcome: "remaining_fault", Evidence: "pending"}}
	binding := CorrectionBinding{
		Namespace: "grab", OperationID: receipt.IntentID, MemberDenominator: 2,
		PayloadSHA256: strings.Repeat("c", 64),
		Execution:     Execution{ID: 30, InstallationID: fx.execution.InstallationID, SubjectKind: "user", SubjectKey: fx.execution.SubjectKey},
	}
	insertExecution(t, fx.db, binding.Execution, correctionExecutionScope(binding, members, receipt.SelectedWorkID), receipt.IntentID)
	id, err := svc.RecordCorrection(t.Context(), fx.actor, binding, members)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := svc.RecordCorrection(t.Context(), fx.actor, binding, members)
	if err != nil || replay != id {
		t.Fatalf("replay = %d, %v", replay, err)
	}
	changed := binding
	changed.PayloadSHA256 = strings.Repeat("d", 64)
	changed.Execution = Execution{ID: 31, InstallationID: fx.execution.InstallationID, SubjectKind: "user", SubjectKey: fx.execution.SubjectKey}
	insertExecution(t, fx.db, changed.Execution, correctionExecutionScope(changed, members, receipt.SelectedWorkID), receipt.IntentID)
	secondID, err := svc.RecordCorrection(t.Context(), fx.actor, changed, members)
	if err != nil || secondID == id {
		t.Fatalf("changed payload = %d, %v, want a second correction for the same operation", secondID, err)
	}
	replaySecond, err := svc.RecordCorrection(t.Context(), fx.actor, changed, members)
	if err != nil || replaySecond != secondID {
		t.Fatalf("changed payload replay = %d, %v", replaySecond, err)
	}
	reworded := []CorrectionMember{{SlotID: 1, Outcome: "succeeded", Evidence: "rechecked"}, {SlotID: 2, Outcome: "remaining_fault", Evidence: "pending"}}
	changedEvidence := binding
	changedEvidence.Execution = Execution{ID: 32, InstallationID: fx.execution.InstallationID, SubjectKind: "user", SubjectKey: fx.execution.SubjectKey}
	insertExecution(t, fx.db, changedEvidence.Execution, correctionExecutionScope(changedEvidence, reworded, receipt.SelectedWorkID), receipt.IntentID)
	if _, err := svc.RecordCorrection(t.Context(), fx.actor, changedEvidence, reworded); !errors.Is(err, ErrCorrectionConflict) {
		t.Fatalf("changed member evidence = %v, want ErrCorrectionConflict", err)
	}
	view, err := svc.Correction(t.Context(), "grab", receipt.IntentID)
	if err != nil || view.ID != secondID || view.MemberDenominator != 2 || len(view.Members) != 2 || view.Members[1].Outcome != "remaining_fault" {
		t.Fatalf("view = %+v, %v, want the latest correction", view, err)
	}

	t.Run("a record-only removal is durable, replayed and applies no client payload", func(t *testing.T) {
		recordExecution := Execution{ID: 7, InstallationID: fx.execution.InstallationID, SubjectKind: "user", SubjectKey: fx.execution.SubjectKey}
		removal := RemovalRequest{SelectedWorkID: receipt.SelectedWorkID, SlotID: 1, Execution: recordExecution, Effect: "record_only"}
		insertExecution(t, fx.db, recordExecution, removalExecutionScope(removal), 1)
		first, err := svc.Remove(t.Context(), fx.actor, removal)
		if err != nil || first.State != "removed" {
			t.Fatalf("remove = %+v, %v", first, err)
		}
		second, err := svc.Remove(t.Context(), fx.actor, removal)
		if err != nil || !second.Replayed || second.State != "removed" {
			t.Fatalf("removal replay = %+v, %v", second, err)
		}
		changedEffect := removal
		changedEffect.Effect = "record_and_payload"
		if _, err := svc.Remove(t.Context(), fx.actor, changedEffect); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("changed effect replay = %v, want ErrInvalidRequest", err)
		}
		if driver.removeCount() != 0 {
			t.Fatalf("a record-only removal touched the client: %d", driver.removeCount())
		}
	})

	t.Run("a removal execution refuses the other effect", func(t *testing.T) {
		for _, bound := range []string{"record_only", "record_and_payload"} {
			fresh := newGrabFixture(t)
			freshDriver := &fakeDriver{ref: client.ItemRef{ClientID: "cinema", ItemID: "nzo-1"}}
			freshService := fresh.service(t, &fakeFetcher{body: []byte(validNZB)}, driverOf(freshDriver))
			grab, err := freshService.Grab(t.Context(), fresh.actor, fresh.request())
			if err != nil {
				t.Fatal(err)
			}
			execution := Execution{ID: 12, InstallationID: fresh.execution.InstallationID, SubjectKind: "user", SubjectKey: fresh.execution.SubjectKey}
			authorized := RemovalRequest{SelectedWorkID: grab.SelectedWorkID, SlotID: 1, Execution: execution, Effect: bound}
			insertExecution(t, fresh.db, execution, removalExecutionScope(authorized), 12)
			attempted := authorized
			if bound == "record_only" {
				attempted.Effect = "record_and_payload"
			} else {
				attempted.Effect = "record_only"
			}
			if _, err := freshService.Remove(t.Context(), fresh.actor, attempted); !errors.Is(err, ErrInvalidRequest) {
				t.Fatalf("%s execution authorised %s: %v", bound, attempted.Effect, err)
			}
			if freshDriver.removeCount() != 0 || countRows(t, fresh.db, `SELECT count(*) FROM grab_removal`) != 0 {
				t.Fatal("an effect-mismatched removal reached the client or a removal row")
			}
		}
	})

	// A payload removal is final when the client answers and unknown when it
	// does not; the unknown row is retained, never resent.
	payload := RemovalRequest{
		SelectedWorkID: receipt.SelectedWorkID, SlotID: 2, Effect: "record_and_payload",
		Execution: Execution{ID: 2, InstallationID: fx.execution.InstallationID, SubjectKind: "user", SubjectKey: fx.execution.SubjectKey},
	}
	insertExecution(t, fx.db, payload.Execution, removalExecutionScope(payload), 2)
	driver.addErr = nil
	done, err := svc.Remove(t.Context(), fx.actor, payload)
	if err != nil || done.State != "removed" || driver.removeCount() != 1 {
		t.Fatalf("payload removal = %+v, %v removes=%d", done, err, driver.removeCount())
	}
	unknownRequest := payload
	unknownRequest.Execution = Execution{ID: 3, InstallationID: fx.execution.InstallationID, SubjectKind: "user", SubjectKey: fx.execution.SubjectKey}
	insertExecution(t, fx.db, unknownRequest.Execution, removalExecutionScope(unknownRequest), 3)
	driver.addErr = &outbound.Error{Reason: "remove_timeout", Unknown: true}
	unknown, err := svc.Remove(t.Context(), fx.actor, unknownRequest)
	if err != nil || unknown.State != "unknown" || driver.removeCount() != 2 {
		t.Fatalf("unknown removal = %+v, %v removes=%d", unknown, err, driver.removeCount())
	}
	unknownReplay, err := svc.Remove(t.Context(), fx.actor, unknownRequest)
	if err != nil || !unknownReplay.Replayed || unknownReplay.State != "unknown" || driver.removeCount() != 2 {
		t.Fatalf("unknown replay = %+v, %v removes=%d", unknownReplay, err, driver.removeCount())
	}

	t.Run("a payload removal updates only the removed member's state", func(t *testing.T) {
		fx := newGrabFixture(t)
		driver := &fakeDriver{ref: client.ItemRef{ClientID: "cinema", ItemID: "nzo-1"}}
		svc := fx.service(t, &fakeFetcher{body: []byte(validNZB)}, driverOf(driver))
		receipt, err := svc.Grab(t.Context(), fx.actor, fx.request())
		if err != nil {
			t.Fatal(err)
		}
		removal := RemovalRequest{
			SelectedWorkID: receipt.SelectedWorkID, SlotID: 2, Effect: "record_and_payload",
			Execution: Execution{ID: 2, InstallationID: fx.execution.InstallationID, SubjectKind: "user", SubjectKey: fx.execution.SubjectKey},
		}
		insertExecution(t, fx.db, removal.Execution, removalExecutionScope(removal), 2)
		if _, err := svc.Remove(t.Context(), fx.actor, removal); err != nil {
			t.Fatal(err)
		}
		view, err := svc.SelectedWork(t.Context(), receipt.SelectedWorkID)
		if err != nil {
			t.Fatal(err)
		}
		states := map[int64]string{}
		for _, member := range view.Members {
			states[member.SlotID] = member.State
		}
		if states[1] != "pending" || states[2] != "removed" {
			t.Fatalf("member states after payload removal = %v, want slot 1 pending and slot 2 removed", states)
		}
	})
}

func TestGrabStream(t *testing.T) {
	t.Run("a validated spool seals and reopens the exact bytes", func(t *testing.T) {
		spool, err := OpenSpool(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = spool.Close() }()
		writer, err := spool.Begin("nzb")
		if err != nil {
			t.Fatal(err)
		}
		if err := writer.Consume(t.Context(), strings.NewReader(validNZB)); err != nil {
			t.Fatal(err)
		}
		artifact, manifest, err := writer.Finish()
		if err != nil {
			t.Fatal(err)
		}
		defer writer.Cleanup()
		if manifest.Kind != "nzb" || artifact.SizeBytes != int64(len(validNZB)) {
			t.Fatalf("manifest = %+v artifact = %+v", manifest, artifact)
		}
		for i := 0; i < 2; i++ {
			reader, err := artifact.Open(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			body := new(bytes.Buffer)
			if _, err := body.ReadFrom(reader); err != nil {
				t.Fatal(err)
			}
			_ = reader.Close()
			if !bytes.Equal(body.Bytes(), []byte(validNZB)) {
				t.Fatalf("reopen %d changed the artifact", i)
			}
		}
	})
	t.Run("a refused decode leaves no artifact, intent or add", func(t *testing.T) {
		root := t.TempDir()
		fx := newGrabFixture(t)
		spool, err := OpenSpool(root)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = spool.Close() }()
		driver := &fakeDriver{ref: client.ItemRef{ClientID: "cinema", ItemID: "nzo-1"}}
		svc := New(fx.db, Config{Spool: spool, Fetcher: &fakeFetcher{body: []byte("<nzb></nzb>")}, Drivers: driverOf(driver), Current: fx.current, Now: func() time.Time { return time.Unix(1000, 0) }})
		if _, err := svc.Grab(t.Context(), fx.actor, fx.request()); err == nil {
			t.Fatal("an invalid NZB was accepted")
		}
		if driver.addCount() != 0 {
			t.Fatalf("adds = %d, want 0", driver.addCount())
		}
		if n := countRows(t, fx.db, `SELECT count(*) FROM grab_intent`); n != 0 {
			t.Fatalf("intents = %d, want 0", n)
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("refused spool left %d files", len(entries))
		}
	})
	t.Run("a magnet redirect is recorded and only a capable driver receives it", func(t *testing.T) {
		fx := newGrabFixture(t)
		fx.setArtifactKind(t, "magnet")
		magnet := "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567&dn=Dune"
		driver := &fakeDriver{ref: client.ItemRef{ClientID: "cinema", ItemID: "hash"}}
		svc := fx.service(t, &fakeFetcher{magnet: magnet}, driverOf(driver))
		receipt, err := svc.Grab(t.Context(), fx.actor, fx.request())
		if err != nil {
			t.Fatal(err)
		}
		if receipt.Kind != "magnet" || receipt.Magnet != magnet || receipt.State != "magnet" || receipt.Reason != "magnet_unsupported" {
			t.Fatalf("magnet receipt = %+v", receipt)
		}
		if driver.addCount() != 0 {
			t.Fatalf("a non-magnet driver received %d adds", driver.addCount())
		}
	})
	t.Run("a magnet-capable driver receives the recorded redirect", func(t *testing.T) {
		fx := newGrabFixture(t)
		fx.setArtifactKind(t, "magnet")
		magnet := "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567&dn=Dune"
		driver := &fakeMagnetDriver{fakeDriver: &fakeDriver{ref: client.ItemRef{ClientID: "cinema", ItemID: "hash"}}}
		svc := fx.service(t, &fakeFetcher{magnet: magnet}, driver.DriverSource())
		receipt, err := svc.Grab(t.Context(), fx.actor, fx.request())
		if err != nil || receipt.State != "submitted" || driver.magnet != magnet {
			t.Fatalf("magnet handoff = %+v magnet=%q err=%v", receipt, driver.magnet, err)
		}
		var infohash sql.NullString
		if err := fx.db.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(t.Context(), `SELECT infohash_v1 FROM release_artifact WHERE id = ?`,
				fx.release.ArtifactID).Scan(&infohash)
		}); err != nil {
			t.Fatal(err)
		}
		if !infohash.Valid || infohash.String != "0123456789abcdef0123456789abcdef01234567" {
			t.Fatalf("retained magnet infohash = %+v", infohash)
		}
	})
	t.Run("a non-magnet fetch that redirects to a magnet hands off without a spool", func(t *testing.T) {
		fx := newGrabFixture(t)
		magnet := "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567&dn=Dune"
		root := t.TempDir()
		spool, err := OpenSpool(root)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = spool.Close() }()
		driver := &fakeMagnetDriver{fakeDriver: &fakeDriver{ref: client.ItemRef{ClientID: "cinema", ItemID: "hash"}}}
		svc := New(fx.db, Config{Spool: spool, Fetcher: &fakeFetcher{magnet: magnet}, Drivers: driver.DriverSource(), Current: fx.current,
			Now: func() time.Time { return time.Unix(1000, 0) }})
		receipt, err := svc.Grab(t.Context(), fx.actor, fx.request())
		if err != nil || receipt.Kind != "magnet" || receipt.Magnet != magnet || receipt.State != "submitted" {
			t.Fatalf("redirect receipt = %+v, %v", receipt, err)
		}
		if driver.magnet != magnet || driver.addCount() != 0 {
			t.Fatalf("capable driver magnet=%q adds=%d", driver.magnet, driver.addCount())
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("a magnet redirect left %d spool files", len(entries))
		}
	})
	t.Run("a redirect magnet is persisted and returned on replay", func(t *testing.T) {
		fx := newGrabFixture(t)
		magnet := "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567&dn=Dune"
		fetcher := &fakeFetcher{magnet: magnet}
		driver := &fakeMagnetDriver{fakeDriver: &fakeDriver{ref: client.ItemRef{ClientID: "cinema", ItemID: "hash"}}}
		svc := fx.service(t, fetcher, driver.DriverSource())
		first, err := svc.Grab(t.Context(), fx.actor, fx.request())
		if err != nil || first.Kind != "magnet" || first.Magnet != magnet || first.State != "submitted" || fetcher.calls != 1 {
			t.Fatalf("first grab = %+v calls=%d err=%v", first, fetcher.calls, err)
		}
		replay, err := svc.Grab(t.Context(), fx.actor, fx.request())
		if err != nil || !replay.Replayed || replay.Magnet != magnet || fetcher.calls != 1 || driver.addCount() != 0 {
			t.Fatalf("replay = %+v calls=%d adds=%d err=%v", replay, fetcher.calls, driver.addCount(), err)
		}

		// The replay resolves the magnet through the retained artifact row; a
		// read that cannot answer is an error, never an empty magnet.
		if err := fx.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `ALTER TABLE release_artifact RENAME TO release_artifact_unread`)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if receipt, err := svc.Grab(t.Context(), fx.actor, fx.request()); err == nil {
			t.Fatalf("a failed magnet replay read returned receipt %+v", receipt)
		}
	})
}

// TestCorrectionBinding proves the immutable binding rejects a member set that is
// not the recorded denominator, a duplicate slot and an unknown outcome, and
// keeps the accepted bytes across a reopen.
func TestCorrectionBinding(t *testing.T) {
	fx := newGrabFixture(t)
	svc := fx.service(t, &fakeFetcher{body: []byte(validNZB)}, driverOf(&fakeDriver{ref: client.ItemRef{ClientID: "cinema", ItemID: "nzo-1"}}))
	receipt, err := svc.Grab(t.Context(), fx.actor, fx.request())
	if err != nil {
		t.Fatal(err)
	}
	binding := CorrectionBinding{
		Namespace: "grab", OperationID: receipt.IntentID, MemberDenominator: 2,
		PayloadSHA256: strings.Repeat("e", 64),
		Execution:     Execution{ID: 40, InstallationID: fx.execution.InstallationID, SubjectKind: "user", SubjectKey: fx.execution.SubjectKey},
	}
	if _, err := svc.RecordCorrection(t.Context(), fx.actor, binding, []CorrectionMember{{SlotID: 1, Outcome: "succeeded"}}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("short member set = %v", err)
	}
	if _, err := svc.RecordCorrection(t.Context(), fx.actor, binding, []CorrectionMember{
		{SlotID: 1, Outcome: "succeeded"}, {SlotID: 1, Outcome: "failed"},
	}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("duplicate slot = %v", err)
	}
	if _, err := svc.RecordCorrection(t.Context(), fx.actor, binding, []CorrectionMember{
		{SlotID: 1, Outcome: "succeeded"}, {SlotID: 2, Outcome: "skipped"},
	}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("unknown outcome = %v", err)
	}
	members := []CorrectionMember{{SlotID: 1, Outcome: "succeeded"}, {SlotID: 2, Outcome: "reconciling"}}

	t.Run("a member scope that is not the corrected work is refused", func(t *testing.T) {
		foreign := []CorrectionMember{{SlotID: 1, Outcome: "succeeded"}, {SlotID: 3, Outcome: "failed"}}
		if _, err := svc.RecordCorrection(t.Context(), fx.actor, binding, foreign); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("foreign slot = %v, want ErrInvalidRequest", err)
		}
		missing := binding
		missing.OperationID = 999
		if _, err := svc.RecordCorrection(t.Context(), fx.actor, missing, members); !errors.Is(err, ErrIntentConflict) {
			t.Fatalf("absent operation = %v, want ErrIntentConflict", err)
		}
	})
	t.Run("an execution bound to another operation or resource is refused", func(t *testing.T) {
		cases := []struct {
			name  string
			bound func(executionScope) executionScope
		}{
			{name: "wrong operation", bound: func(scope executionScope) executionScope { scope.kind = "removal"; return scope }},
			{name: "wrong resource", bound: func(scope executionScope) executionScope { scope.resource = "release"; return scope }},
			{name: "wrong work", bound: func(scope executionScope) executionScope { scope.resourceID = 2; return scope }},
		}
		for i, tc := range cases {
			execution := Execution{ID: int64(41 + i), InstallationID: fx.execution.InstallationID, SubjectKind: "user", SubjectKey: fx.execution.SubjectKey}
			attempted := binding
			attempted.Execution = execution
			scope := tc.bound(correctionExecutionScope(attempted, members, receipt.SelectedWorkID))
			insertExecution(t, fx.db, execution, scope, receipt.IntentID)
			if _, err := svc.RecordCorrection(t.Context(), fx.actor, attempted, members); !errors.Is(err, ErrInvalidRequest) {
				t.Fatalf("%s = %v, want ErrInvalidRequest", tc.name, err)
			}
		}
	})

	insertExecution(t, fx.db, binding.Execution, correctionExecutionScope(binding, members, receipt.SelectedWorkID), receipt.IntentID)
	id, err := svc.RecordCorrection(t.Context(), fx.actor, binding, members)
	if err != nil {
		t.Fatal(err)
	}
	if err := fx.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(t.Context(), fx.path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	again, err := New(reopened, Config{}).Correction(t.Context(), "grab", receipt.IntentID)
	if err != nil || again.ID != id || again.Members[1].Outcome != "reconciling" {
		t.Fatalf("reopened correction = %+v, %v", again, err)
	}
}

// TestGrabArtifactAdapter drives the production source adapter: the reference's
// id and revision reach indexer.Source.FetchArtifact exactly, and the validated
// stream seals into the grab spool.
func TestGrabArtifactAdapter(t *testing.T) {
	fx := newGrabFixture(t)
	payload := []byte(validNZB)
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		_, _ = w.Write(payload)
	}))
	defer server.Close()
	if err := fx.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE release_artifact SET locator = ? WHERE id = ?`,
			server.URL+"/get/1", fx.release.ArtifactID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	source := indexer.New(fx.db, outbound.New(outbound.Config{
		Slot:    func(context.Context) (func(), error) { return func() {}, nil },
		Version: "test",
	}), secret.New(fx.db, t.TempDir()), indexer.Config{Now: func() time.Time { return time.Unix(1000, 0) }})
	saved, err := source.Save(t.Context(), indexer.SaveInput{
		Key: "artifact", Name: "Artifact", Kind: "newznab", BaseURL: server.URL, APIPath: "/api",
		APIKey: "secret-key", APILimit: 10, APIWindowSeconds: 60,
		GrabLimit: 5, GrabWindowSeconds: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := fx.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE release_cache SET source_id = ? WHERE id = ?`, saved.ID, fx.release.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	spool, err := OpenSpool(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = spool.Close() }()
	writer, err := spool.Begin("nzb")
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Cleanup()
	sink := &outbound.BodySink{MaxDecodedBytes: writer.Max(), Consume: writer.Consume}
	result, err := NewSourceFetcher(source).FetchArtifact(t.Context(), indexer.ReleaseRef{ID: fx.release.ID, Revision: fx.release.Revision}, sink)
	if err != nil || result.Magnet != "" {
		t.Fatalf("adapter fetch = %+v, %v", result, err)
	}
	artifact, manifest, err := writer.Finish()
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Kind != "nzb" || artifact.SizeBytes != int64(len(payload)) {
		t.Fatalf("manifest = %+v artifact = %+v", manifest, artifact)
	}
	reader, err := artifact.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(reader)
	if closeErr := reader.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(body, payload) {
		t.Fatalf("sealed spool holds %d bytes, want %d", len(body), len(payload))
	}
	if calls != 1 {
		t.Fatalf("artifact requests = %d, want 1", calls)
	}
	if _, err := NewSourceFetcher(source).FetchArtifact(t.Context(), indexer.ReleaseRef{ID: fx.release.ID, Revision: 2}, nil); !errors.Is(err, indexer.ErrReleaseRevisionGone) {
		t.Fatalf("revision mapping = %v, want ErrReleaseRevisionGone", err)
	}
	if _, err := NewSourceFetcher(source).FetchArtifact(t.Context(), indexer.ReleaseRef{ID: 99, Revision: 1}, nil); !errors.Is(err, indexer.ErrArtifactUnavailable) {
		t.Fatalf("id mapping = %v, want ErrArtifactUnavailable", err)
	}
}

func pinnedCertificate(t *testing.T, cert *x509.Certificate) string {
	t.Helper()
	sum := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	return base64.StdEncoding.EncodeToString(sum[:])
}

// TestGrabMagnetHandoff drives the real qBittorrent driver through
// Service.Grab, then proves a driver without AddMagnet records the magnet and
// failed submission and never reaches the client.
func TestGrabMagnetHandoff(t *testing.T) {
	magnet := "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567&dn=Dune"
	t.Run("the real qBittorrent driver receives the magnet", func(t *testing.T) {
		fx := newGrabFixture(t)
		fx.setArtifactKind(t, "magnet")
		fx.release.Protocol = client.ProtocolTorrent
		if err := fx.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `UPDATE release_cache SET protocol = 'torrent' WHERE id = ?`, fx.release.ID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		fx.authorize(t)
		var mu sync.Mutex
		var addBody string
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v2/auth/login":
				http.SetCookie(w, &http.Cookie{Name: "SID", Value: "session"})
				_, _ = io.WriteString(w, "Ok.")
			case "/api/v2/torrents/add":
				body, _ := io.ReadAll(r.Body)
				mu.Lock()
				addBody = string(body)
				mu.Unlock()
				_, _ = io.WriteString(w, "Ok.")
			default:
				http.NotFound(w, r)
			}
		}))
		defer server.Close()
		pin := pinnedCertificate(t, server.Certificate())
		transport := client.PinnedTransport(pin)
		httpClient := outbound.New(outbound.Config{
			Slot:      func(context.Context) (func(), error) { return func() {}, nil },
			Version:   "test",
			Transport: transport,
		})
		cfg := client.ClientConfig{
			ID: "cinema", Kind: client.ClientQBittorrent, Name: "Cinema", Enabled: true,
			Protocol: client.ProtocolTorrent, Priority: 5, Implementation: "qbittorrent",
			Version: "5.0.0", APIVersion: "2", OriginScheme: "https", OriginHost: "127.0.0.1",
			OriginPort: server.Listener.Addr().(*net.TCPAddr).Port, TLSPinSPKI: pin,
			ScopeRevision: 1, Settings: map[string]string{},
		}
		driver, err := client.NewQBittorrent(cfg, httpClient, map[string][]byte{
			"username": []byte("admin"), "password": []byte("s3cret"),
		})
		if err != nil {
			t.Fatal(err)
		}
		svc := fx.service(t, &fakeFetcher{magnet: magnet}, DriverFunc(func(context.Context, string) (client.Driver, error) {
			return driver, nil
		}))
		receipt, err := svc.Grab(t.Context(), fx.actor, fx.request())
		if err != nil || receipt.State != "submitted" {
			t.Fatalf("handoff = %+v, %v", receipt, err)
		}
		mu.Lock()
		gotBody := addBody
		mu.Unlock()
		if want := (url.Values{"urls": []string{magnet}}).Encode(); gotBody != want {
			t.Fatalf("add body = %q, want %q", gotBody, want)
		}
		var state, reason string
		if err := fx.db.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(t.Context(), `SELECT state, reason FROM grab_submission WHERE intent_id = ?`, receipt.IntentID).
				Scan(&state, &reason)
		}); err != nil {
			t.Fatal(err)
		}
		if state != "submitted" || reason != "" {
			t.Fatalf("submission = %q/%q, want submitted/empty", state, reason)
		}
	})
	t.Run("a driver without AddMagnet records the magnet and sends nothing", func(t *testing.T) {
		fx := newGrabFixture(t)
		fx.setArtifactKind(t, "magnet")
		var mu sync.Mutex
		hits := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			mu.Lock()
			hits++
			mu.Unlock()
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer server.Close()
		cfg := client.ClientConfig{
			ID: "cinema", Kind: client.ClientSABnzbd, Name: "Cinema", Enabled: true,
			Protocol: client.ProtocolUsenet, Priority: 5, Implementation: "sabnzbd",
			Version: "5.0.0", APIVersion: "2", OriginScheme: "http", OriginHost: "127.0.0.1",
			OriginPort: server.Listener.Addr().(*net.TCPAddr).Port, ScopeRevision: 1,
			Settings: map[string]string{},
		}
		driver, err := client.NewSABnzbd(cfg, outbound.New(outbound.Config{
			Slot:    func(context.Context) (func(), error) { return func() {}, nil },
			Version: "test",
		}), map[string][]byte{"apiKey": []byte("secret-key")})
		if err != nil {
			t.Fatal(err)
		}
		svc := fx.service(t, &fakeFetcher{magnet: magnet}, DriverFunc(func(context.Context, string) (client.Driver, error) {
			return driver, nil
		}))
		receipt, err := svc.Grab(t.Context(), fx.actor, fx.request())
		if err != nil {
			t.Fatalf("no-adder handoff = %+v, %v", receipt, err)
		}
		if receipt.State != "magnet" || receipt.Reason != "magnet_unsupported" {
			t.Fatalf("receipt = %+v, want magnet/magnet_unsupported", receipt)
		}
		var state, reason string
		if err := fx.db.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(t.Context(), `SELECT state, reason FROM grab_submission WHERE intent_id = ?`, receipt.IntentID).
				Scan(&state, &reason)
		}); err != nil {
			t.Fatal(err)
		}
		if state != "failed" || reason != "magnet_unsupported" {
			t.Fatalf("submission = %q/%q, want failed/magnet_unsupported", state, reason)
		}
		mu.Lock()
		got := hits
		mu.Unlock()
		if got != 0 {
			t.Fatalf("a driver without AddMagnet made %d client requests", got)
		}
	})
}

// TestCorrectionRecorderMatrix proves the recorder accepts exactly the four
// member outcomes, refuses the others, and rejects an unbounded evidence body.
func TestCorrectionRecorderMatrix(t *testing.T) {
	for _, outcome := range []string{"succeeded", "failed", "remaining_fault", "reconciling"} {
		t.Run(outcome, func(t *testing.T) {
			fx := newGrabFixture(t)
			svc := fx.service(t, &fakeFetcher{body: []byte(validNZB)}, driverOf(&fakeDriver{ref: client.ItemRef{ClientID: "cinema", ItemID: "nzo-1"}}))
			receipt, err := svc.Grab(t.Context(), fx.actor, fx.request())
			if err != nil {
				t.Fatal(err)
			}
			binding := CorrectionBinding{
				Namespace: "grab", OperationID: receipt.IntentID, MemberDenominator: 2,
				PayloadSHA256: strings.Repeat("a", 64),
				Execution:     Execution{ID: 50, InstallationID: fx.execution.InstallationID, SubjectKind: "user", SubjectKey: fx.execution.SubjectKey},
			}
			members := []CorrectionMember{{SlotID: 1, Outcome: outcome}, {SlotID: 2, Outcome: "succeeded"}}
			insertExecution(t, fx.db, binding.Execution, correctionExecutionScope(binding, members, receipt.SelectedWorkID), receipt.IntentID)
			id, err := svc.RecordCorrection(t.Context(), fx.actor, binding, members)
			if err != nil {
				t.Fatal(err)
			}
			view, err := svc.Correction(t.Context(), "grab", receipt.IntentID)
			if err != nil || view.ID != id || view.Members[0].Outcome != outcome {
				t.Fatalf("recorded %s = %+v, %v", outcome, view, err)
			}
		})
	}
	fx := newGrabFixture(t)
	svc := fx.service(t, &fakeFetcher{body: []byte(validNZB)}, driverOf(&fakeDriver{ref: client.ItemRef{ClientID: "cinema", ItemID: "nzo-1"}}))
	receipt, err := svc.Grab(t.Context(), fx.actor, fx.request())
	if err != nil {
		t.Fatal(err)
	}
	binding := CorrectionBinding{
		Namespace: "grab", OperationID: receipt.IntentID, MemberDenominator: 2,
		PayloadSHA256: strings.Repeat("b", 64),
		Execution:     Execution{ID: 51, InstallationID: fx.execution.InstallationID, SubjectKind: "user", SubjectKey: fx.execution.SubjectKey},
	}
	for _, outcome := range []string{"skipped", "", "SUCCEEDED"} {
		if _, err := svc.RecordCorrection(t.Context(), fx.actor, binding, []CorrectionMember{
			{SlotID: 1, Outcome: outcome}, {SlotID: 2, Outcome: "succeeded"},
		}); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("outcome %q = %v, want ErrInvalidRequest", outcome, err)
		}
	}
	if _, err := svc.RecordCorrection(t.Context(), fx.actor, binding, []CorrectionMember{
		{SlotID: 1, Outcome: "succeeded", Evidence: strings.Repeat("e", 4097)}, {SlotID: 2, Outcome: "succeeded"},
	}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("oversized evidence = %v, want ErrInvalidRequest", err)
	}
}

// TestSelectedCorrection proves a correction records the whole selected scope,
// including a failed member, without fabricating completion of the selected
// work or rewriting the accepted queue outcomes.
func TestSelectedCorrection(t *testing.T) {
	fx := newGrabFixture(t)
	svc := fx.service(t, &fakeFetcher{body: []byte(validNZB)}, driverOf(&fakeDriver{ref: client.ItemRef{ClientID: "cinema", ItemID: "nzo-1"}}))
	receipt, err := svc.Grab(t.Context(), fx.actor, fx.request())
	if err != nil {
		t.Fatal(err)
	}
	members := []CorrectionMember{
		{SlotID: 1, Outcome: "succeeded", Evidence: "placed"},
		{SlotID: 2, Outcome: "failed", Evidence: "checksum"},
	}
	binding := CorrectionBinding{
		Namespace: "grab", OperationID: receipt.IntentID, MemberDenominator: 2,
		PayloadSHA256: strings.Repeat("f", 64),
		Execution:     Execution{ID: 52, InstallationID: fx.execution.InstallationID, SubjectKind: "user", SubjectKey: fx.execution.SubjectKey},
	}
	insertExecution(t, fx.db, binding.Execution, correctionExecutionScope(binding, members, receipt.SelectedWorkID), receipt.IntentID)
	id, err := svc.RecordCorrection(t.Context(), fx.actor, binding, members)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := svc.RecordCorrection(t.Context(), fx.actor, binding, members)
	if err != nil || replay != id {
		t.Fatalf("selected correction replay = %d, %v", replay, err)
	}
	if got := countRows(t, fx.db, `SELECT COUNT(*) FROM grab_correction_member WHERE correction_id = ?`, id); got != 2 {
		t.Fatalf("correction members = %d, want the whole selected scope", got)
	}
	if got := countRows(t, fx.db, `SELECT COUNT(*) FROM selected_work WHERE id = ? AND state = 'completed'`, receipt.SelectedWorkID); got != 0 {
		t.Fatal("a recorded correction completed the selected work")
	}
	// A changed payload for the same operation is a second accepted
	// correction; the same payload under a changed binding is a conflict.
	changed := binding
	changed.PayloadSHA256 = strings.Repeat("e", 64)
	changed.Execution = Execution{ID: 53, InstallationID: fx.execution.InstallationID, SubjectKind: "user", SubjectKey: fx.execution.SubjectKey}
	insertExecution(t, fx.db, changed.Execution, correctionExecutionScope(changed, members, receipt.SelectedWorkID), receipt.IntentID)
	secondID, err := svc.RecordCorrection(t.Context(), fx.actor, changed, members)
	if err != nil || secondID == id {
		t.Fatalf("changed selected correction = %d, %v, want a second correction", secondID, err)
	}
	reworded := []CorrectionMember{
		{SlotID: 1, Outcome: "succeeded", Evidence: "placed"},
		{SlotID: 2, Outcome: "failed", Evidence: "rechecked"},
	}
	samePayload := binding
	samePayload.Execution = Execution{ID: 54, InstallationID: fx.execution.InstallationID, SubjectKind: "user", SubjectKey: fx.execution.SubjectKey}
	insertExecution(t, fx.db, samePayload.Execution, correctionExecutionScope(samePayload, reworded, receipt.SelectedWorkID), receipt.IntentID)
	if _, err := svc.RecordCorrection(t.Context(), fx.actor, samePayload, reworded); !errors.Is(err, ErrCorrectionConflict) {
		t.Fatalf("same payload, changed binding = %v, want ErrCorrectionConflict", err)
	}
	view, err := svc.Correction(t.Context(), "grab", receipt.IntentID)
	if err != nil || view.ID != secondID {
		t.Fatalf("latest selected correction = %+v, %v, want id %d", view, err, secondID)
	}
}

// fakeHandoffDriver is a blackhole-capable driver double: it records every
// physical call so the dispatch test can prove Add is never used and an
// unknown outcome is never republished.
type fakeHandoffDriver struct {
	*fakeDriver
	mu         sync.Mutex
	handoffs   int
	magnetHits int
	err        error
}

func (d *fakeHandoffDriver) Handoff(_ context.Context, sub client.Submission, artifact client.Artifact) (client.HandoffResult, error) {
	d.mu.Lock()
	d.handoffs++
	d.mu.Unlock()
	if d.err != nil {
		return client.HandoffResult{}, d.err
	}
	var body []byte
	if artifact.Open != nil {
		r, err := artifact.Open(context.Background())
		if err != nil {
			return client.HandoffResult{}, err
		}
		defer func() { _ = r.Close() }()
		body, _ = io.ReadAll(r)
	}
	sum := sha256.Sum256(body)
	return client.HandoffResult{Kind: "torrent", RelativePath: client.HandoffObjectName(sub.ReleaseKey, "torrent"), SHA256: hex.EncodeToString(sum[:]), SizeBytes: int64(len(body))}, nil
}

func (d *fakeHandoffDriver) HandoffMagnet(_ context.Context, sub client.Submission, magnet string) (client.HandoffResult, error) {
	d.mu.Lock()
	d.magnetHits++
	d.mu.Unlock()
	if d.err != nil {
		return client.HandoffResult{}, d.err
	}
	sum := sha256.Sum256([]byte(magnet + "\n"))
	return client.HandoffResult{Kind: "magnet", RelativePath: client.HandoffObjectName(sub.ReleaseKey, "magnet"), SHA256: hex.EncodeToString(sum[:]), SizeBytes: int64(len(magnet) + 1)}, nil
}

func (d *fakeHandoffDriver) HandoffPresent(context.Context, string) (bool, error) { return false, nil }

func (d *fakeHandoffDriver) handoffCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.handoffs + d.magnetHits
}

func TestHandoffDispatch(t *testing.T) {
	magnet := "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567&dn=Dune"
	newSvc := func(t *testing.T, hd *fakeHandoffDriver) (*grabFixture, *Service) {
		t.Helper()
		fx := newGrabFixture(t)
		fx.setArtifactKind(t, "magnet")
		fx.release.Protocol = client.ProtocolTorrent
		if err := fx.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `UPDATE release_cache SET protocol = 'torrent' WHERE id = ?`, fx.release.ID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		fx.authorize(t)
		svc := fx.service(t, &fakeFetcher{magnet: magnet}, DriverFunc(func(context.Context, string) (client.Driver, error) {
			return hd, nil
		}))
		return fx, svc
	}

	t.Run("handed off once with no Add and exact receipt read", func(t *testing.T) {
		hd := &fakeHandoffDriver{fakeDriver: &fakeDriver{}}
		fx, svc := newSvc(t, hd)
		receipt, err := svc.Grab(t.Context(), fx.actor, fx.request())
		if err != nil {
			t.Fatalf("grab: %v", err)
		}
		if receipt.State != "handed_off" || receipt.Reason != "downstream_unknown" || receipt.HandoffID <= 0 || receipt.ItemID != "" {
			t.Fatalf("receipt = %+v, want handed_off/downstream_unknown/no item", receipt)
		}
		if hd.addCount() != 0 || hd.handoffCount() != 1 {
			t.Fatalf("adds=%d handoffs=%d, want 0/1", hd.addCount(), hd.handoffCount())
		}
		view, err := svc.ReadHandoff(t.Context(), receipt.HandoffID)
		if err != nil || view.State != "handed_off" || view.DownstreamState != "unknown" || len(view.Objects) != 1 {
			t.Fatalf("view = %+v, %v", view, err)
		}
		if view.Objects[0].RelativePath != client.HandoffObjectName(fx.release.Key, "magnet") {
			t.Fatalf("object path = %q", view.Objects[0].RelativePath)
		}
		replay, err := svc.Grab(t.Context(), fx.actor, fx.request())
		if err != nil || !replay.Replayed || replay.State != "handed_off" || replay.HandoffID != receipt.HandoffID {
			t.Fatalf("replay = %+v, %v", replay, err)
		}
		if hd.handoffCount() != 1 || hd.addCount() != 0 {
			t.Fatalf("replay published again: adds=%d handoffs=%d", hd.addCount(), hd.handoffCount())
		}
	})

	t.Run("unknown outcome suppresses a second publish", func(t *testing.T) {
		hd := &fakeHandoffDriver{fakeDriver: &fakeDriver{}, err: errors.New("publish ack lost")}
		fx, svc := newSvc(t, hd)
		receipt, err := svc.Grab(t.Context(), fx.actor, fx.request())
		if !errors.Is(err, ErrUnknownOutcome) || receipt.State != "unknown" {
			t.Fatalf("grab = %+v, %v; want unknown receipt + ErrUnknownOutcome", receipt, err)
		}
		if hd.handoffCount() != 1 {
			t.Fatalf("handoffs = %d, want 1", hd.handoffCount())
		}
		again, err := svc.Grab(t.Context(), fx.actor, fx.request())
		if err != nil || again.State != "unknown" {
			t.Fatalf("second grab = %+v, %v; want retained unknown", again, err)
		}
		if hd.handoffCount() != 1 || hd.addCount() != 0 {
			t.Fatalf("unknown republished: adds=%d handoffs=%d", hd.addCount(), hd.handoffCount())
		}
	})

	t.Run("unsupported handoff fails without Add fallback", func(t *testing.T) {
		hd := &fakeHandoffDriver{fakeDriver: &fakeDriver{}, err: client.ErrHandoffUnsupported}
		fx, svc := newSvc(t, hd)
		receipt, err := svc.Grab(t.Context(), fx.actor, fx.request())
		if err != nil || receipt.State != "failed" || receipt.Reason != "handoff_unsupported" {
			t.Fatalf("grab = %+v, %v", receipt, err)
		}
		if hd.addCount() != 0 {
			t.Fatalf("fallback Add called %d times", hd.addCount())
		}
	})
}
