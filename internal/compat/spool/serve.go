package spool

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// ServeBufferBytes bounds one serve copy chunk. Serving a 10k dump
// allocates this once per request, never a whole-body buffer.
const ServeBufferBytes = 32 << 10

// NotModified reports whether an If-None-Match value matches the
// strong ETag exactly (or is "*"), per HTTP conditional semantics.
func NotModified(ifNoneMatch, etag string) bool {
	if ifNoneMatch == "" || etag == "" {
		return false
	}
	for _, part := range strings.Split(ifNoneMatch, ",") {
		part = strings.TrimSpace(part)
		if part == "*" || part == etag {
			return true
		}
	}
	return false
}

// Serve streams one spooled entry to w. Gzip callers receive the
// stored body as-is; other callers receive a streamed decompression
// (never a whole-body buffer). A matching If-None-Match writes
// nothing and reports notModified. Serve holds only the payload
// file descriptor: cancellation closes it between chunks, so a
// slow or vanished socket releases everything serve ever held.
func (s *Store) Serve(ctx context.Context, meta Meta, acceptGzip bool, ifNoneMatch string, w io.Writer) (notModified bool, written int64, err error) {
	if NotModified(ifNoneMatch, meta.ETag) {
		return true, 0, nil
	}
	f, err := os.Open(s.gzPath(meta.Hash)) //nolint:gosec // hash is our own SHA-256 hex, joined under dir
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			s.mu.Lock()
			s.lru.remove(meta.Hash)
			s.mu.Unlock()
			return false, 0, fmt.Errorf("spooled payload %s: %w", meta.Hash, ErrSpoolCorrupt)
		}
		return false, 0, err
	}
	defer func() { _ = f.Close() }()

	s.mu.Lock()
	s.lru.get(meta.Hash) // touch: a served entry is recently used
	s.mu.Unlock()

	var r io.Reader = f
	if !acceptGzip {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return false, 0, fmt.Errorf("spooled payload %s: %w", meta.Hash, ErrSpoolCorrupt)
		}
		defer func() { _ = gz.Close() }()
		r = gz
	}
	buf := make([]byte, ServeBufferBytes)
	for {
		if err := ctx.Err(); err != nil {
			return false, written, err
		}
		nr, er := r.Read(buf)
		if nr > 0 {
			nw, ew := w.Write(buf[:nr])
			written += int64(nw)
			if ew != nil {
				return false, written, ew
			}
			if nw != nr {
				return false, written, io.ErrShortWrite
			}
			if err := ctx.Err(); err != nil {
				return false, written, err
			}
		}
		if errors.Is(er, io.EOF) {
			return false, written, nil
		}
		if er != nil {
			return false, written, er
		}
	}
}
