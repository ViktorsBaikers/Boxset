package connections_test

import (
	"context"
	"database/sql"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/connections"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// fakeHTTP captures the one outbound op the registry sends and answers
// like a healthy destination, without any network.
type fakeHTTP struct {
	calls    int
	op       outbound.Op
	failWith error
}

func (f *fakeHTTP) Do(_ context.Context, op outbound.Op, _ func(context.Context, func(context.Context) error) error) (outbound.Response, error) {
	f.calls++
	f.op = op
	if f.failWith != nil {
		return outbound.Response{}, f.failWith
	}
	return outbound.Response{Status: 204}, nil
}

func registryFixture(t *testing.T) (*connections.Service, *fakeHTTP, *store.DB) {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(t.Context(), filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	fake := &fakeHTTP{}
	svc := &connections.Service{DB: db, Secrets: secret.New(db, dir), HTTP: fake}
	return svc, fake, db
}

// TestConnectionConfigRoundTrip proves the registry round-trip: save with
// a sealed secret, list and read it back without the secret, rotate the
// secret, test-deliver through the shared client shape, disable (a test
// then sends nothing), and delete.
func TestConnectionConfigRoundTrip(t *testing.T) {
	ctx := t.Context()
	svc, fake, db := registryFixture(t)
	const sentinel = "s3cr3t-sentinel-value"

	created, err := svc.Create(ctx, connections.Create{
		Name: "front desk", URL: "https://hooks.example.com/notify",
		Enabled: true, Secret: sentinel,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if created.ID < 1 || !created.HasSecret || !created.Enabled || created.Revision != 1 {
		t.Fatalf("created = %+v", created)
	}
	if created.URL != "https://hooks.example.com/notify" || created.Origin.Host != "hooks.example.com" || created.Origin.Port != 443 {
		t.Fatalf("created target = %q %+v", created.URL, created.Origin)
	}

	// The secret is sealed at rest: no stored row holds its bytes.
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		var ciphertext []byte
		if err := tx.QueryRowContext(ctx, `SELECT ciphertext FROM secret ORDER BY id DESC LIMIT 1`).Scan(&ciphertext); err != nil {
			return err
		}
		if strings.Contains(string(ciphertext), sentinel) {
			t.Fatalf("stored ciphertext holds the plaintext secret")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	listed, err := svc.List(ctx)
	if err != nil || len(listed) != 1 || listed[0].ID != created.ID {
		t.Fatalf("list = %+v (err %v)", listed, err)
	}

	// A stale revision refuses before anything moves.
	stale := created.Revision + 1
	newName := "renamed"
	if _, err := svc.Update(ctx, created.ID, connections.Patch{ExpectedRevision: stale, Name: &newName}); err == nil {
		t.Fatal("stale update succeeded, want revision conflict")
	} else if err.Error() != "connection_revision_conflict" {
		t.Fatalf("stale update err = %v", err)
	}

	// Rotate the secret, then prove the next delivery carries the new one.
	rotated := "rotated-sentinel-value"
	updated, err := svc.Update(ctx, created.ID, connections.Patch{
		ExpectedRevision: created.Revision, Name: &newName, Secret: &rotated,
	})
	if err != nil {
		t.Fatalf("rotate: %v", err)
	}
	if updated.Name != "renamed" || updated.Revision != 2 || !updated.HasSecret {
		t.Fatalf("updated = %+v", updated)
	}

	attempt, err := svc.Test(ctx, created.ID)
	if err != nil {
		t.Fatalf("test delivery: %v", err)
	}
	if attempt.Status != connections.AttemptDelivered || attempt.StatusCode != http.StatusNoContent {
		t.Fatalf("attempt = %+v", attempt)
	}
	if fake.calls != 1 {
		t.Fatalf("outbound calls = %d, want 1", fake.calls)
	}
	if fake.op.Target == nil || fake.op.Target.Credential == nil {
		t.Fatal("delivery carried no credential")
	}
	value, err := fake.op.Target.Credential.Value(ctx)
	if err != nil || string(value) != "Bearer "+rotated {
		t.Fatalf("credential = %q (err %v), want the rotated secret as a bearer value", value, err)
	}
	if fake.op.Target.Origin != created.Origin || fake.op.Method != http.MethodPost {
		t.Fatalf("op = %+v", fake.op)
	}

	// Disable: the next test is refused locally and sends nothing.
	disabled := false
	updated, err = svc.Update(ctx, created.ID, connections.Patch{
		ExpectedRevision: updated.Revision, Enabled: &disabled,
	})
	if err != nil {
		t.Fatalf("disable: %v", err)
	}
	if updated.Enabled {
		t.Fatalf("updated = %+v, want disabled", updated)
	}
	attempt, err = svc.Test(ctx, created.ID)
	if err == nil {
		t.Fatal("disabled test succeeded, want refusal")
	}
	if attempt.Status != connections.AttemptRefused {
		t.Fatalf("disabled attempt = %+v (err %v)", attempt, err)
	}
	if fake.calls != 1 {
		t.Fatalf("outbound calls = %d after disabled test, want still 1", fake.calls)
	}

	// Delete removes the destination for good.
	if err := svc.Delete(ctx, created.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := svc.Get(ctx, created.ID); err != connections.ErrNotFound {
		t.Fatalf("get after delete err = %v, want ErrNotFound", err)
	}
	if listed, err := svc.List(ctx); err != nil || len(listed) != 0 {
		t.Fatalf("list after delete = %+v (err %v)", listed, err)
	}
}
