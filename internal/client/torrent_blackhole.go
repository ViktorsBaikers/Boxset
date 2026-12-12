package client

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Torrent blackhole: a configured local watch directory is the client. The
// driver publishes one validated object per accepted submission into that
// directory and reports a local handoff, never a remote item. The downstream
// consumer's state stays unknown to this driver by construction.

var (
	// ErrHandoffUnsupported: this driver or configuration cannot hand off
	// (read-only, unsupported magnet, or no watch root).
	ErrHandoffUnsupported = errors.New("client: handoff_unsupported")
	// ErrHandoffCollision: the deterministic destination already holds
	// different bytes; nothing was overwritten.
	ErrHandoffCollision = errors.New("client: handoff_collision")
	// ErrHandoffUnknown: the publish may have landed but its outcome could
	// not be confirmed. Reconcile the same destination, never republish
	// under a new name.
	ErrHandoffUnknown = errors.New("client: handoff_unknown")
)

// HandoffResult is the exact local publication one handoff performed.
type HandoffResult struct {
	Kind         string `json:"kind"`
	RelativePath string `json:"relativePath"`
	SHA256       string `json:"sha256"`
	SizeBytes    int64  `json:"sizeBytes"`
	Replayed     bool   `json:"replayed,omitempty"`
}

// HandoffDriver is the optional capability a blackhole driver exposes. The
// grab owner dispatches through it instead of Add, so a handed-off submission
// never acquires a remote item identity.
type HandoffDriver interface {
	Handoff(ctx context.Context, submission Submission, artifact Artifact) (HandoffResult, error)
	HandoffMagnet(ctx context.Context, submission Submission, magnet string) (HandoffResult, error)
	HandoffPresent(ctx context.Context, relativePath string) (bool, error)
}

// TorrentBlackhole is the torrent watch-directory driver.
type TorrentBlackhole struct {
	cfg ClientConfig
	dir string
	rel string
}

// NewTorrentBlackhole builds the driver from one loaded configuration. The
// watch directory is owner-configured settings; every object still goes
// through an os.Root rooted there.
func NewTorrentBlackhole(cfg ClientConfig) (*TorrentBlackhole, error) {
	if cfg.Kind != ClientTorrentBlackhole || cfg.Protocol != ProtocolTorrent {
		return nil, ErrConfigField
	}
	dir := cfg.Settings["watchDirectory"]
	if dir == "" || !filepath.IsAbs(dir) {
		return nil, ErrConfigField
	}
	rel := cfg.Settings["watchRelativePath"]
	if rel == "" {
		rel = "."
	}
	return &TorrentBlackhole{cfg: cfg, dir: dir, rel: rel}, nil
}

func (b *TorrentBlackhole) readOnly() bool { return b.cfg.Settings["readOnly"] == "true" }

// Test proves the configured watch root opens and the relative directory is
// present. It writes nothing.
func (b *TorrentBlackhole) Test(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	root, err := os.OpenRoot(b.dir)
	if err != nil {
		return ErrHandoffUnsupported
	}
	defer func() { _ = root.Close() }()
	if _, err := root.Stat(b.rel); err != nil {
		return ErrHandoffUnsupported
	}
	return nil
}

// Add publishes through the handoff path. It returns no item identity: a
// blackhole has no remote item to name.
func (b *TorrentBlackhole) Add(ctx context.Context, submission Submission, artifact Artifact) (ItemRef, error) {
	if _, err := b.Handoff(ctx, submission, artifact); err != nil {
		return ItemRef{}, err
	}
	return ItemRef{ClientID: b.cfg.ID}, nil
}

// Handoff streams the validated artifact to a staged sibling, fsyncs it,
// links it to the deterministic destination without overwriting, and syncs
// the directory. A replay with identical bytes reports the existing object.
func (b *TorrentBlackhole) Handoff(ctx context.Context, submission Submission, artifact Artifact) (HandoffResult, error) {
	if submission.ClientID != "" && submission.ClientID != b.cfg.ID {
		return HandoffResult{}, ErrConfigField
	}
	if b.readOnly() {
		return HandoffResult{}, ErrHandoffUnsupported
	}
	name := handoffName(submission.ReleaseKey, ".torrent")
	src, err := artifact.Open(ctx)
	if err != nil {
		return HandoffResult{}, err
	}
	defer func() { _ = src.Close() }()
	return b.publish(ctx, name, "torrent", src)
}

// HandoffMagnet publishes a magnet link as a .magnet object for the watcher.
// A non-magnet locator is refused before anything is written.
func (b *TorrentBlackhole) HandoffMagnet(_ context.Context, submission Submission, magnet string) (HandoffResult, error) {
	if b.readOnly() || !strings.HasPrefix(magnet, "magnet:?xt=urn:btih:") || len(magnet) > 4096 {
		return HandoffResult{}, ErrHandoffUnsupported
	}
	name := handoffName(submission.ReleaseKey, ".magnet")
	return b.publish(context.Background(), name, "magnet", strings.NewReader(magnet+"\n"))
}

// HandoffPresent reports whether the exact relative object is present now.
func (b *TorrentBlackhole) HandoffPresent(_ context.Context, relativePath string) (bool, error) {
	if !strings.HasPrefix(relativePath, path.Clean(b.rel)+"/") && b.rel != "." {
		return false, ErrConfigField
	}
	root, err := os.OpenRoot(b.dir)
	if err != nil {
		return false, ErrHandoffUnsupported
	}
	defer func() { _ = root.Close() }()
	if _, err := root.Stat(relativePath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, ErrHandoffUnknown
	}
	return true, nil
}

func handoffName(releaseKey, ext string) string {
	sum := sha256.Sum256([]byte(releaseKey))
	return hex.EncodeToString(sum[:]) + ext
}

// HandoffObjectName is the deterministic watch-directory object name of one
// release key: sha256(releaseKey) plus the kind extension. The same key
// always names the same object, so a replay cannot publish a second copy.
func HandoffObjectName(releaseKey, kind string) string {
	ext := ".torrent"
	if kind == "magnet" {
		ext = ".magnet"
	}
	return handoffName(releaseKey, ext)
}

func (b *TorrentBlackhole) publish(ctx context.Context, name, kind string, src io.Reader) (HandoffResult, error) {
	if err := ctx.Err(); err != nil {
		return HandoffResult{}, err
	}
	root, err := os.OpenRoot(b.dir)
	if err != nil {
		return HandoffResult{}, ErrHandoffUnsupported
	}
	defer func() { _ = root.Close() }()
	finalPath := name
	if b.rel != "." {
		finalPath = path.Join(b.rel, name)
	}

	var rand4 [4]byte
	if _, err := rand.Read(rand4[:]); err != nil {
		return HandoffResult{}, ErrHandoffUnknown
	}
	stageName := ".boxset-stage-" + hex.EncodeToString(rand4[:])
	stagePath := stageName
	if b.rel != "." {
		stagePath = path.Join(b.rel, stageName)
	}
	stage, err := root.Create(stagePath)
	if err != nil {
		return HandoffResult{}, ErrHandoffUnsupported
	}
	stageName2 := stagePath
	cleanup := func() { _ = root.Remove(stageName2) }
	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(stage, hash), src)
	if err != nil {
		_ = stage.Close()
		cleanup()
		return HandoffResult{}, errors.Join(ErrHandoffUnknown, err)
	}
	if err := stage.Sync(); err != nil {
		_ = stage.Close()
		cleanup()
		return HandoffResult{}, ErrHandoffUnknown
	}
	if err := stage.Close(); err != nil {
		cleanup()
		return HandoffResult{}, ErrHandoffUnknown
	}
	digest := hex.EncodeToString(hash.Sum(nil))
	result := HandoffResult{Kind: kind, RelativePath: finalPath, SHA256: digest, SizeBytes: size}
	if existing, err := hashFile(root, finalPath); err == nil {
		cleanup()
		if existing.digest == digest {
			result.Replayed = true
			return result, nil
		}
		return HandoffResult{}, ErrHandoffCollision
	}
	if err := root.Link(stagePath, finalPath); err != nil {
		cleanup()
		if existing, herr := hashFile(root, finalPath); herr == nil && existing.digest == digest {
			result.Replayed = true
			return result, nil
		}
		if errors.Is(err, os.ErrExist) {
			return HandoffResult{}, ErrHandoffCollision
		}
		return HandoffResult{}, ErrHandoffUnknown
	}
	cleanup()
	dirPath := "."
	if b.rel != "." {
		dirPath = b.rel
	}
	dir, err := root.Open(dirPath)
	if err != nil {
		return HandoffResult{}, ErrHandoffUnknown
	}
	syncErr := dir.Sync()
	_ = dir.Close()
	if syncErr != nil {
		return HandoffResult{}, ErrHandoffUnknown
	}
	if err := ctx.Err(); err != nil {
		return HandoffResult{}, ErrHandoffUnknown
	}
	return result, nil
}

type fileDigest struct{ digest string }

func hashFile(root *os.Root, rel string) (fileDigest, error) {
	f, err := root.Open(rel)
	if err != nil {
		return fileDigest{}, err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return fileDigest{}, err
	}
	return fileDigest{digest: hex.EncodeToString(h.Sum(nil))}, nil
}

// Locate never finds a remote item: a blackhole keeps no item namespace.
func (b *TorrentBlackhole) Locate(context.Context, ItemRef) (SelectedMember, error) {
	return SelectedMember{}, ErrItemNotFound
}

// Sync observes nothing: watcher-consumed objects are not polled items.
func (b *TorrentBlackhole) Sync(context.Context) ([]SelectedMember, error) { return nil, nil }

// Remove refuses: a handed-off object belongs to the watcher now, and local
// removal is a separate protected disposal, never this driver's effect.
func (b *TorrentBlackhole) Remove(context.Context, ItemRef) error {
	return ErrHandoffUnsupported
}
