package client

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func blackholeDriver(t *testing.T, dir string, settings map[string]string) *TorrentBlackhole {
	t.Helper()
	if settings == nil {
		settings = map[string]string{}
	}
	if _, ok := settings["watchDirectory"]; !ok {
		settings["watchDirectory"] = dir
	}
	cfg := ClientConfig{
		ID: "hole", Kind: ClientTorrentBlackhole, Name: "Hole", Enabled: true,
		Protocol: ProtocolTorrent, Priority: 5, Implementation: "torrent_blackhole",
		Version: "1", APIVersion: "1", OriginScheme: "https", OriginHost: "blackhole.invalid",
		OriginPort: 443, ScopeRevision: 1, Settings: settings,
	}
	driver, err := NewTorrentBlackhole(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return driver
}

func artifactOf(body []byte) Artifact {
	return Artifact{Kind: "torrent", SizeBytes: int64(len(body)), Open: func(context.Context) (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(body)), nil
	}}
}

func TestTorrentBlackholeHandoff(t *testing.T) {
	ctx := t.Context()
	submission := Submission{ReleaseKey: "rel-1", Title: "Dune", Protocol: ProtocolTorrent, ClientID: "hole"}

	t.Run("torrent publish is exact, durable and replayable", func(t *testing.T) {
		dir := t.TempDir()
		driver := blackholeDriver(t, dir, nil)
		body := []byte("d8:announce35:https://tracker.test/announce4:infod6:lengthi42ee")
		sum := sha256.Sum256(body)
		result, err := driver.Handoff(ctx, submission, artifactOf(body))
		if err != nil {
			t.Fatalf("handoff: %v", err)
		}
		if result.SHA256 != hex.EncodeToString(sum[:]) || result.SizeBytes != int64(len(body)) || result.Kind != "torrent" {
			t.Fatalf("result = %+v", result)
		}
		got, err := os.ReadFile(filepath.Join(dir, result.RelativePath))
		if err != nil || !bytes.Equal(got, body) {
			t.Fatalf("published = %q, %v", got, err)
		}
		if result.RelativePath != HandoffObjectName("rel-1", "torrent") {
			t.Fatalf("path = %q, want deterministic name", result.RelativePath)
		}
		again, err := driver.Handoff(ctx, submission, artifactOf(body))
		if err != nil || !again.Replayed {
			t.Fatalf("replay = %+v, %v; want replayed", again, err)
		}
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 1 {
			t.Fatalf("dir entries = %v, %v; want exactly the published object", entries, err)
		}
	})

	t.Run("different bytes at the same key collide without overwrite", func(t *testing.T) {
		dir := t.TempDir()
		driver := blackholeDriver(t, dir, nil)
		if _, err := driver.Handoff(ctx, submission, artifactOf([]byte("first"))); err != nil {
			t.Fatal(err)
		}
		if _, err := driver.Handoff(ctx, submission, artifactOf([]byte("second"))); !errors.Is(err, ErrHandoffCollision) {
			t.Fatalf("collision err = %v, want ErrHandoffCollision", err)
		}
		got, _ := os.ReadFile(filepath.Join(dir, HandoffObjectName("rel-1", "torrent")))
		if string(got) != "first" {
			t.Fatalf("object = %q, want original bytes", got)
		}
	})

	t.Run("magnet publishes a magnet object and refuses non-magnets", func(t *testing.T) {
		dir := t.TempDir()
		driver := blackholeDriver(t, dir, nil)
		magnet := "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567"
		result, err := driver.HandoffMagnet(ctx, submission, magnet)
		if err != nil {
			t.Fatalf("magnet handoff: %v", err)
		}
		got, err := os.ReadFile(filepath.Join(dir, result.RelativePath))
		if err != nil || string(got) != magnet+"\n" || result.Kind != "magnet" {
			t.Fatalf("object = %q (%+v), %v", got, result, err)
		}
		if _, err := driver.HandoffMagnet(ctx, Submission{ReleaseKey: "rel-2", ClientID: "hole"}, "https://example.test/x.torrent"); !errors.Is(err, ErrHandoffUnsupported) {
			t.Fatalf("non-magnet err = %v, want unsupported", err)
		}
	})

	t.Run("read-only refuses before any write", func(t *testing.T) {
		dir := t.TempDir()
		driver := blackholeDriver(t, dir, map[string]string{"readOnly": "true"})
		if _, err := driver.Handoff(ctx, submission, artifactOf([]byte("x"))); !errors.Is(err, ErrHandoffUnsupported) {
			t.Fatalf("read-only err = %v, want unsupported", err)
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 0 {
			t.Fatalf("read-only wrote %v", entries)
		}
	})

	t.Run("missing watch directory refuses Test", func(t *testing.T) {
		driver := blackholeDriver(t, filepath.Join(t.TempDir(), "absent"), nil)
		if err := driver.Test(ctx); !errors.Is(err, ErrHandoffUnsupported) {
			t.Fatalf("Test err = %v, want unsupported", err)
		}
	})

	t.Run("relative watch path stays inside the root", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "watch"), 0o700); err != nil {
			t.Fatal(err)
		}
		driver := blackholeDriver(t, dir, map[string]string{"watchRelativePath": "watch"})
		result, err := driver.Handoff(ctx, submission, artifactOf([]byte("bytes")))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(result.RelativePath, "watch/") {
			t.Fatalf("path = %q, want inside watch/", result.RelativePath)
		}
		if _, err := os.Stat(filepath.Join(dir, "watch", HandoffObjectName("rel-1", "torrent"))); err != nil {
			t.Fatalf("object missing: %v", err)
		}
	})
}
