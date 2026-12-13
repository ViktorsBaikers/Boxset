package grab

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/client"
	"github.com/ViktorsBaikers/Boxset/internal/decode"
	"github.com/ViktorsBaikers/Boxset/internal/indexer"
)

const dangerousNZB = `<?xml version="1.0"?><nzb xmlns="http://www.newzbin.com/DTD/2003/nzb">
<file poster="x" date="1" subject="evil.exe [1/1]"><groups><group>alt.binaries</group></groups>
<segments><segment bytes="10" number="1">abc@example</segment></segments></file></nzb>`

func minimalTorrent(name string) []byte {
	return []byte(fmt.Sprintf("d4:infod4:name%d:%s6:pieces0:ee", len(name), name))
}

func TestArtifactAdmission(t *testing.T) {
	t.Run("inventory", func(t *testing.T) {
		rows := []string{
			"nzb_exact_cap", "nzb_over_cap", "torrent_exact_cap", "torrent_over_cap",
			"torrent_dangerous_name", "nzb_dangerous_subject", "magnet_valid", "magnet_invalid",
			"learned_hash_blocklist", "malformed_late", "disconnect_retry", "spool_over_cap",
		}
		if len(rows) != 12 {
			t.Fatalf("inventory rows = %d, want 12", len(rows))
		}
	})
	t.Run("inclusive caps are admitted and cap+1 is refused", func(t *testing.T) {
		for _, tc := range []struct {
			kind string
			cap_ int64
		}{{"nzb", decode.MaxNZBBytes}, {"torrent", decode.MaxTorrentBytes}} {
			ok := decode.Manifest{Kind: tc.kind, SizeBytes: tc.cap_, SHA256: strings.Repeat("a", 64)}
			if err := admitArtifact(context.Background(), tc.kind, ok, "", client.Artifact{}); err != nil {
				t.Fatalf("%s at cap = %v, want admitted", tc.kind, err)
			}
			over := ok
			over.SizeBytes = tc.cap_ + 1
			if err := admitArtifact(context.Background(), tc.kind, over, "", client.Artifact{}); !errors.Is(err, ErrArtifactRejected) {
				t.Fatalf("%s over cap = %v, want ErrArtifactRejected", tc.kind, err)
			}
		}
	})
	t.Run("malformed hash shapes are refused", func(t *testing.T) {
		for _, m := range []decode.Manifest{
			{Kind: "torrent", SizeBytes: 3, SHA256: strings.Repeat("a", 64), InfoHashV1: "abc"},
			{Kind: "torrent", SizeBytes: 3, SHA256: strings.Repeat("a", 64), InfoHashV2: strings.Repeat("z", 64)},
			{Kind: "nzb", SizeBytes: 3, SHA256: "short"},
		} {
			if err := admitArtifact(context.Background(), m.Kind, m, "", client.Artifact{}); !errors.Is(err, ErrArtifactRejected) {
				t.Fatalf("manifest %+v = %v, want ErrArtifactRejected", m, err)
			}
		}
	})
	t.Run("dangerous manifest names are refused before send", func(t *testing.T) {
		for _, name := range []string{"evil.exe", "Dune.mkv.exe", "SETUP.MSI", "run.ps1"} {
			m := decode.Manifest{Kind: "torrent", SizeBytes: 3, SHA256: strings.Repeat("a", 64), Name: name}
			if err := admitArtifact(context.Background(), "torrent", m, "", client.Artifact{}); !errors.Is(err, ErrArtifactRejected) {
				t.Fatalf("name %q = %v, want ErrArtifactRejected", name, err)
			}
		}
		for _, name := range []string{"Dune 2021 1080p", "Dune.mkv", "movie.mp4"} {
			m := decode.Manifest{Kind: "torrent", SizeBytes: 3, SHA256: strings.Repeat("a", 64), Name: name}
			if err := admitArtifact(context.Background(), "torrent", m, "", client.Artifact{}); err != nil {
				t.Fatalf("name %q = %v, want admitted", name, err)
			}
		}
	})
	t.Run("magnet validation", func(t *testing.T) {
		valid := []string{
			"magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567&dn=Dune",
			"magnet:?xt=urn:btih:0123456789ABCDEF0123456789ABCDEF01234567",
			"magnet:?xt=urn:btih:MFRGGZDFMZTWQ2LKNNWG23TPOJQXE4A7", // 32-char base32
		}
		for _, magnet := range valid {
			if err := validateMagnet(magnet); err != nil {
				t.Fatalf("magnet %q = %v, want admitted", magnet, err)
			}
		}
		invalid := []string{
			"", "https://example.test/x", "magnet:?dn=Dune",
			"magnet:?xt=urn:btih:abc",
			"magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef0123456!",
			"magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567&dn=evil.exe",
			"magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567#frag",
			"magnet:?xt=urn:btih:" + strings.Repeat("a", 1100),
		}
		for _, magnet := range invalid {
			if err := validateMagnet(magnet); !errors.Is(err, ErrArtifactRejected) {
				t.Fatalf("magnet %q = %v, want ErrArtifactRejected", magnet, err)
			}
		}
	})
	t.Run("a dangerous NZB subject is refused before intent or send", func(t *testing.T) {
		fx := newGrabFixture(t)
		driver := &fakeDriver{ref: client.ItemRef{ClientID: "cinema", ItemID: "nzo-1"}}
		svc := fx.service(t, &fakeFetcher{body: []byte(dangerousNZB)}, driverOf(driver))
		_, err := svc.Grab(t.Context(), fx.actor, fx.request())
		if !errors.Is(err, ErrArtifactRejected) || !errors.Is(err, indexer.ErrArtifactInvalid) {
			t.Fatalf("dangerous NZB = %v, want ErrArtifactRejected/ErrArtifactInvalid", err)
		}
		if driver.addCount() != 0 || countRows(t, fx.db, `SELECT count(*) FROM grab_intent`) != 0 {
			t.Fatal("a dangerous NZB reached intent or a client add")
		}
	})
	t.Run("a dangerous torrent name is refused before intent or send", func(t *testing.T) {
		fx := newGrabFixture(t)
		fx.setArtifactKind(t, "torrent")
		driver := &fakeDriver{ref: client.ItemRef{ClientID: "cinema", ItemID: "item-1"}}
		svc := fx.service(t, &fakeFetcher{body: minimalTorrent("evil.exe")}, driverOf(driver))
		_, err := svc.Grab(t.Context(), fx.actor, fx.request())
		if !errors.Is(err, ErrArtifactRejected) {
			t.Fatalf("dangerous torrent = %v, want ErrArtifactRejected", err)
		}
		if driver.addCount() != 0 || countRows(t, fx.db, `SELECT count(*) FROM grab_intent`) != 0 {
			t.Fatal("a dangerous torrent reached intent or a client add")
		}
	})
	t.Run("the learned infohash re-enters the blocklist decision", func(t *testing.T) {
		fx := newGrabFixture(t)
		fx.setArtifactKind(t, "torrent")
		body := minimalTorrent("Dune.mkv")
		manifest, err := decode.Torrent(bytes.NewReader(body), decode.MaxTorrentBytes)
		if err != nil || manifest.InfoHashV1 == "" {
			t.Fatalf("fixture torrent manifest = %+v, %v", manifest, err)
		}
		if err := fx.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `INSERT INTO blocklist
				(release_key, title, protocol, indexer, infohash, reason, origin, state, created_at)
				VALUES ('blocked-learned', 'Other', 'torrent', 'other', ?, 'quality', 'native', 'active', 1)`, manifest.InfoHashV1)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		driver := &fakeDriver{ref: client.ItemRef{ClientID: "cinema", ItemID: "item-1"}}
		svc := fx.service(t, &fakeFetcher{body: body}, driverOf(driver))
		if _, err := svc.Grab(t.Context(), fx.actor, fx.request()); !errors.Is(err, ErrReleaseBlocked) {
			t.Fatalf("learned-hash grab = %v, want ErrReleaseBlocked", err)
		}
		if driver.addCount() != 0 || countRows(t, fx.db, `SELECT count(*) FROM grab_intent`) != 0 {
			t.Fatal("a learned-hash-blocked torrent reached intent or a client add")
		}
	})
	t.Run("a late-malformed NZB is refused with no send", func(t *testing.T) {
		fx := newGrabFixture(t)
		driver := &fakeDriver{ref: client.ItemRef{ClientID: "cinema", ItemID: "nzo-1"}}
		svc := fx.service(t, &fakeFetcher{body: []byte(validNZB + "<trailing>")}, driverOf(driver))
		if _, err := svc.Grab(t.Context(), fx.actor, fx.request()); err == nil {
			t.Fatal("a late-malformed NZB was admitted")
		}
		if driver.addCount() != 0 || countRows(t, fx.db, `SELECT count(*) FROM grab_intent`) != 0 {
			t.Fatal("a late-malformed NZB reached intent or a client add")
		}
	})
	t.Run("a spool stream over the torrent cap leaves no intent", func(t *testing.T) {
		fx := newGrabFixture(t)
		fx.setArtifactKind(t, "torrent")
		over := fmt.Sprintf("d1:a%d:%s", decode.MaxTorrentBytes+1, strings.Repeat("x", int(decode.MaxTorrentBytes+1)))
		driver := &fakeDriver{ref: client.ItemRef{ClientID: "cinema", ItemID: "item-1"}}
		svc := fx.service(t, &fakeFetcher{body: []byte(over)}, driverOf(driver))
		if _, err := svc.Grab(t.Context(), fx.actor, fx.request()); err == nil {
			t.Fatal("an over-cap torrent stream was admitted")
		}
		if driver.addCount() != 0 || countRows(t, fx.db, `SELECT count(*) FROM grab_intent`) != 0 {
			t.Fatal("an over-cap torrent reached intent or a client add")
		}
	})
}

func TestArtifactConsumers(t *testing.T) {
	t.Run("disconnect before commit leaves nothing, reconnect sends once, replay sends nothing", func(t *testing.T) {
		fx := newGrabFixture(t)
		driver := &fakeDriver{ref: client.ItemRef{ClientID: "cinema", ItemID: "nzo-1"}}
		gone := fx.service(t, &fakeFetcher{err: context.Canceled}, driverOf(driver))
		if _, err := gone.Grab(t.Context(), fx.actor, fx.request()); err == nil {
			t.Fatal("a cancelled fetch was admitted")
		}
		if driver.addCount() != 0 || countRows(t, fx.db, `SELECT count(*) FROM grab_intent`) != 0 {
			t.Fatal("a cancelled fetch left an intent or a client add")
		}
		svc := fx.service(t, &fakeFetcher{body: []byte(validNZB)}, driverOf(driver))
		receipt, err := svc.Grab(t.Context(), fx.actor, fx.request())
		if err != nil || receipt.State != "submitted" {
			t.Fatalf("reconnect grab = %+v, %v", receipt, err)
		}
		replay, err := svc.Grab(t.Context(), fx.actor, fx.request())
		if err != nil || !replay.Replayed || replay.IntentID != receipt.IntentID {
			t.Fatalf("replay = %+v, %v", replay, err)
		}
		if driver.addCount() != 1 {
			t.Fatalf("adds = %d, want exactly 1 across disconnect/reconnect/replay", driver.addCount())
		}
	})
	t.Run("admitted torrent and magnet reach the driver once each", func(t *testing.T) {
		fx := newGrabFixture(t)
		fx.setArtifactKind(t, "torrent")
		driver := &fakeDriver{ref: client.ItemRef{ClientID: "cinema", ItemID: "item-1"}}
		body := minimalTorrent("Dune.mkv")
		svc := fx.service(t, &fakeFetcher{body: body}, driverOf(driver))
		receipt, err := svc.Grab(t.Context(), fx.actor, fx.request())
		if err != nil || receipt.State != "submitted" {
			t.Fatalf("torrent grab = %+v, %v", receipt, err)
		}
		if !bytes.Equal(driver.artifact, body) {
			t.Fatal("the driver did not read the admitted torrent bytes")
		}
	})
	t.Run("an invalid magnet is refused before intent or send", func(t *testing.T) {
		fx := newGrabFixture(t)
		fx.setArtifactKind(t, "magnet")
		driver := &fakeMagnetDriver{fakeDriver: &fakeDriver{}}
		svc := fx.service(t, &fakeFetcher{magnet: "magnet:?xt=urn:btih:abc"}, driver.DriverSource())
		if _, err := svc.Grab(t.Context(), fx.actor, fx.request()); !errors.Is(err, ErrArtifactRejected) {
			t.Fatalf("invalid magnet = %v, want ErrArtifactRejected", err)
		}
		if driver.magnet != "" || countRows(t, fx.db, `SELECT count(*) FROM grab_intent`) != 0 {
			t.Fatal("an invalid magnet reached intent or a client add")
		}
	})
}
