package spool

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Meta is the atomic metadata record beside one spooled body. The
// metadata rename is the commit point: a payload without metadata
// is an incomplete spool and is never served.
type Meta struct {
	Hash       string `json:"hash"`
	ETag       string `json:"etag"`
	GZBytes    int64  `json:"gz_bytes"`
	PlainBytes int64  `json:"plain_bytes"`
	Revision   int64  `json:"revision"`
	Epoch      int64  `json:"epoch"`
	CreatedAt  int64  `json:"created_at"`
}

// BuildFunc writes the plain (uncompressed) collection body. It runs
// once per equivalent key under the leader's context; concurrent
// misses for the same key wait and share the one build.
type BuildFunc func(ctx context.Context, w io.Writer) error

// call is one in-flight build shared by every concurrent miss.
type call struct {
	done chan struct{}
	meta Meta
	err  error
}

// Store is the disk spool. Directory ownership is the caller's: the
// spool dir must live outside every backup source (REQ-011 backup
// exclusion); the store never writes anywhere else.
type Store struct {
	dir      string
	capBytes int64

	mu       sync.Mutex
	epoch    int64
	lru      *lru
	inflight map[string]*call
}

// NewStore opens (creating if needed) the spool directory under cap
// bytes at restore epoch. A zero cap selects DefaultCapBytes.
func NewStore(dir string, capBytes, epoch int64) (*Store, error) {
	if capBytes <= 0 {
		capBytes = DefaultCapBytes
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}
	return &Store{dir: dir, capBytes: capBytes, epoch: epoch, lru: newLRU(capBytes), inflight: map[string]*call{}}, nil
}

// Epoch returns the store's current restore epoch.
func (s *Store) Epoch() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.epoch
}

// TotalBytes returns summed spooled gzip bytes under LRU accounting.
func (s *Store) TotalBytes() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lru.total
}

// Len returns the number of spooled entries.
func (s *Store) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lru.len()
}

func (s *Store) gzPath(hash string) string   { return filepath.Join(s.dir, hash+".gz") }
func (s *Store) metaPath(hash string) string { return filepath.Join(s.dir, hash+".json") }

// Lookup is the repeat-poll path: metadata only, no build, no body
// read. The caller has already read the revision row; an equivalent
// key with a current epoch hits here.
func (s *Store) Lookup(k Key) (Meta, bool, error) {
	key, err := k.Validate()
	if err != nil {
		return Meta{}, false, err
	}
	hash := key.Hash()
	s.mu.Lock()
	defer s.mu.Unlock()
	if key.Epoch != s.epoch {
		return Meta{}, false, nil
	}
	meta, ok := s.lru.get(hash)
	return meta, ok, nil
}

// GetOrBuild returns the spooled entry for k, building it exactly
// once per equivalent key. Concurrent equivalent misses share the
// leader's build; distinct keys build independently. A build that
// finishes under a superseded epoch is discarded, never published.
func (s *Store) GetOrBuild(ctx context.Context, k Key, build BuildFunc) (Meta, error) {
	key, err := k.Validate()
	if err != nil {
		return Meta{}, err
	}
	if build == nil {
		return Meta{}, fmt.Errorf("spool build: %w", ErrInvalidKey)
	}
	hash := key.Hash()

	s.mu.Lock()
	if key.Epoch != s.epoch {
		s.mu.Unlock()
		return Meta{}, fmt.Errorf("spool epoch %d superseded by %d: %w", key.Epoch, s.epoch, ErrStaleEpoch)
	}
	if meta, ok := s.lru.get(hash); ok {
		s.mu.Unlock()
		return meta, nil
	}
	if c, ok := s.inflight[hash]; ok {
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return Meta{}, ctx.Err()
		case <-c.done:
			return c.meta, c.err
		}
	}
	c := &call{done: make(chan struct{})}
	s.inflight[hash] = c
	s.mu.Unlock()

	meta, err := s.buildAndPublish(ctx, key, hash, build)

	s.mu.Lock()
	delete(s.inflight, hash)
	c.meta, c.err = meta, err
	close(c.done)
	s.mu.Unlock()
	return meta, err
}

// buildAndPublish spools one body: plain build -> gzip -> temp file
// (hashed as written) -> atomic payload rename -> atomic metadata
// rename (commit point) -> LRU insert with eviction. Any failure
// removes the temp file and publishes nothing.
func (s *Store) buildAndPublish(ctx context.Context, key Key, hash string, build BuildFunc) (Meta, error) {
	tmp, err := os.CreateTemp(s.dir, ".tmp-*")
	if err != nil {
		return Meta{}, err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()

	gzHash := sha256.New()
	gz := gzip.NewWriter(io.MultiWriter(tmp, gzHash))
	counter := &countWriter{w: gz}
	if err := build(ctx, counter); err != nil {
		_ = gz.Close()
		_ = tmp.Close()
		return Meta{}, fmt.Errorf("spool build %s: %w", hash, err)
	}
	// counter wraps the gzip writer, so it counts plain bytes.
	if err := gz.Close(); err != nil {
		_ = tmp.Close()
		return Meta{}, err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return Meta{}, err
	}
	info, err := tmp.Stat()
	if err != nil {
		_ = tmp.Close()
		return Meta{}, err
	}
	if err := tmp.Close(); err != nil {
		return Meta{}, err
	}
	if info.Size() > s.capBytes {
		return Meta{}, fmt.Errorf("spooled %d bytes exceeds cap %d: %w", info.Size(), s.capBytes, ErrEntryTooLarge)
	}

	meta := Meta{
		Hash:       hash,
		ETag:       `"` + hex.EncodeToString(gzHash.Sum(nil)) + `"`,
		GZBytes:    info.Size(),
		PlainBytes: counter.n,
		Revision:   key.Revision,
		Epoch:      key.Epoch,
		CreatedAt:  time.Now().Unix(),
	}
	metaBytes, err := json.Marshal(meta)
	if err != nil {
		return Meta{}, err
	}
	metaTmp, err := os.CreateTemp(s.dir, ".meta-*")
	if err != nil {
		return Meta{}, err
	}
	metaTmpName := metaTmp.Name()
	defer func() { _ = os.Remove(metaTmpName) }()
	if _, err := metaTmp.Write(metaBytes); err != nil {
		_ = metaTmp.Close()
		return Meta{}, err
	}
	if err := metaTmp.Sync(); err != nil {
		_ = metaTmp.Close()
		return Meta{}, err
	}
	if err := metaTmp.Close(); err != nil {
		return Meta{}, err
	}

	// Epoch check at publish: a restore during the build discards
	// the whole spool, including this just-finished body.
	s.mu.Lock()
	stale := key.Epoch != s.epoch
	s.mu.Unlock()
	if stale {
		return Meta{}, fmt.Errorf("build finished under epoch %d: %w", key.Epoch, ErrStaleEpoch)
	}
	if err := os.Rename(tmpName, s.gzPath(hash)); err != nil {
		return Meta{}, err
	}
	if err := os.Rename(metaTmpName, s.metaPath(hash)); err != nil {
		_ = os.Remove(s.gzPath(hash))
		return Meta{}, err
	}
	s.mu.Lock()
	evicted := s.lru.put(meta)
	s.mu.Unlock()
	for _, victim := range evicted {
		_ = os.Remove(s.gzPath(victim))
		_ = os.Remove(s.metaPath(victim))
	}
	return meta, nil
}

// ClearEpoch is the restore path: every spooled body is removed and
// the store advances to epoch, so no pre-restore body can be served
// or published afterwards. In-flight builds under the old epoch
// discard at publish.
func (s *Store) ClearEpoch(epoch int64) {
	s.mu.Lock()
	hashes := s.lru.clear()
	s.epoch = epoch
	s.mu.Unlock()
	for _, hash := range hashes {
		_ = os.Remove(s.gzPath(hash))
		_ = os.Remove(s.metaPath(hash))
	}
}

// ReadMeta reads and validates one metadata record from disk. It is
// the crash/restart recovery read: metadata present but payload
// missing (or hash mismatch) is ErrSpoolCorrupt, never a guess.
func (s *Store) ReadMeta(hash string) (Meta, error) {
	if len(hash) != 64 || strings.Contains(hash, "..") {
		return Meta{}, fmt.Errorf("spool hash %q: %w", hash, ErrInvalidKey)
	}
	data, err := os.ReadFile(s.metaPath(hash)) //nolint:gosec // hash validated hex-length above, joined under dir
	if err != nil {
		return Meta{}, err
	}
	var meta Meta
	if err := json.Unmarshal(data, &meta); err != nil {
		return Meta{}, fmt.Errorf("spool meta %s: %w", hash, ErrSpoolCorrupt)
	}
	if meta.Hash != hash {
		return Meta{}, fmt.Errorf("spool meta hash mismatch %s: %w", hash, ErrSpoolCorrupt)
	}
	if _, err := os.Stat(s.gzPath(hash)); err != nil {
		return Meta{}, fmt.Errorf("spool payload %s missing: %w", hash, ErrSpoolCorrupt)
	}
	return meta, nil
}

type countWriter struct {
	w io.Writer
	n int64
}

func (w *countWriter) Write(p []byte) (int, error) {
	n, err := w.w.Write(p)
	w.n += int64(n)
	return n, err
}
