package metadata

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

func tvdbTestClient(t *testing.T, cfg Config) (*Client, *store.DB, string) {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(t.Context(), filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if cfg.Now == nil {
		cfg.Now = func() time.Time { return time.Unix(1700000000, 0) }
	}
	return NewClient(db, testTransport(t, nil), secret.New(db, dir), cfg), db, dir
}

func TestSeriesKeyClientUse(t *testing.T) {
	ctx := t.Context()

	t.Run("linked release key reports ready and stores the PIN encrypted", func(t *testing.T) {
		client, db, dir := tvdbTestClient(t, Config{
			TVDBProjectKey: "linked-project-key", TVDBChannel: TVDBChannelRelease,
		})
		access, err := client.TVDBAccess(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !access.ProjectKeyConfigured || access.PINConfigured || access.Channel != TVDBChannelRelease || access.AccessState != TVDBAccessReady {
			t.Fatalf("access = %+v", access)
		}
		saved, err := client.SaveTVDBPIN(ctx, "subscriber-pin-value", 0)
		if err != nil {
			t.Fatal(err)
		}
		if !saved.PINConfigured || saved.Mode != "subscriber" || saved.Revision != 1 {
			t.Fatalf("saved = %+v", saved)
		}
		if strings.Contains(saved.Channel, "subscriber-pin-value") {
			t.Fatal("access view carries the PIN")
		}
		// A fresh client over the same store and secret dir still sees the
		// configured PIN without any plaintext environment fallback.
		reopened := NewClient(db, testTransport(t, nil), secret.New(db, dir), Config{
			TVDBProjectKey: "linked-project-key", TVDBChannel: TVDBChannelRelease,
			Now: func() time.Time { return time.Unix(1700000000, 0) },
		})
		again, err := reopened.TVDBAccess(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !again.PINConfigured || again.Revision != 1 {
			t.Fatalf("reopened access = %+v, want the stored PIN at version 1", again)
		}
		cleared, err := reopened.ClearTVDBPIN(ctx, 1)
		if err != nil {
			t.Fatal(err)
		}
		if cleared.PINConfigured || cleared.Mode != "project" {
			t.Fatalf("cleared = %+v, want project mode without PIN", cleared)
		}
	})

	t.Run("PIN without a project key is refused, never a PIN-only success", func(t *testing.T) {
		client, _, _ := tvdbTestClient(t, Config{TVDBChannel: TVDBChannelUnavailable})
		if _, err := client.SaveTVDBPIN(ctx, "subscriber-pin-value", 0); !errors.Is(err, ErrTVDBProjectKeyMissing) {
			t.Fatalf("save err = %v, want project key missing", err)
		}
		access, err := client.TVDBAccess(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if access.AccessState != TVDBAccessUnavailable || access.ProjectKeyConfigured {
			t.Fatalf("access = %+v, want unavailable", access)
		}
	})

	t.Run("stale expected revision conflicts inside the write", func(t *testing.T) {
		client, _, _ := tvdbTestClient(t, Config{
			TVDBProjectKey: "linked-project-key", TVDBChannel: TVDBChannelRelease,
		})
		if _, err := client.SaveTVDBPIN(ctx, "pin-one", 7); !errors.Is(err, ErrTVDBRevisionConflict) {
			t.Fatalf("first save err = %v, want revision conflict (0 is the only pre-first-PIN revision)", err)
		}
		if _, err := client.SaveTVDBPIN(ctx, "pin-one", 0); err != nil {
			t.Fatal(err)
		}
		if _, err := client.SaveTVDBPIN(ctx, "pin-two", 0); !errors.Is(err, ErrTVDBRevisionConflict) {
			t.Fatalf("second save with stale revision err = %v, want revision conflict", err)
		}
		if _, err := client.ClearTVDBPIN(ctx, 0); !errors.Is(err, ErrTVDBRevisionConflict) {
			t.Fatalf("stale clear err = %v, want revision conflict", err)
		}
		if _, err := client.ClearTVDBPIN(ctx, 1); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("development channel names its origin without granting access", func(t *testing.T) {
		client, _, _ := tvdbTestClient(t, Config{
			TVDBProjectKey: "development-key", TVDBChannel: TVDBChannelDevelopment,
		})
		access, err := client.TVDBAccess(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if access.Channel != TVDBChannelDevelopment || !access.ProjectKeyConfigured {
			t.Fatalf("access = %+v", access)
		}
	})
}
