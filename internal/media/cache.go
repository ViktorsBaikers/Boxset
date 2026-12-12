package media

// Owned artwork cache controls: truthful per-tier usage, an owner-saved
// cap, LRU eviction that never touches pinned current pairs or attempt
// roots, and a fenced both-tier Clear with a truthful partial outcome.
// Media and sidecars outside the owned cache root are never touched:
// every deletion names a row in the artwork index and removes exactly
// that indexed relative path beneath the publisher's root.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"path"
	"strings"
	"sync"
)

// Cache tiers, by owned-root layout.
const (
	CacheTierFinal      = "final"
	CacheTierTemporary  = "temporary"
	CacheTierOther      = "other"
	cacheControlFile    = "cache-control.json"
	cacheControlTmpFile = "cache-control.json.tmp"
)

// DefaultCacheCapBytes is the accepted default cap per tier when the
// owner has saved none: 512 MiB final, 64 MiB temporary.
const (
	DefaultFinalCacheCapBytes     int64 = 512 << 20
	DefaultTemporaryCacheCapBytes int64 = 64 << 20
	minCacheCapBytes              int64 = 1
	maxCacheCapBytes              int64 = 64 << 30
)

// CacheInventory is the actual owned usage, by tier.
type CacheInventory struct {
	FinalBytes        int64 `json:"finalBytes"`
	FinalFiles        int   `json:"finalFiles"`
	TemporaryBytes    int64 `json:"temporaryBytes"`
	TemporaryFiles    int   `json:"temporaryFiles"`
	OtherBytes        int64 `json:"otherBytes"`
	OtherFiles        int   `json:"otherFiles"`
	FinalCapBytes     int64 `json:"finalCapBytes"`
	TemporaryCapBytes int64 `json:"temporaryCapBytes"`
	PinnedGenerations int   `json:"pinnedGenerations"`
	Generations       int   `json:"generations"`
}

// CacheCap is the owner-saved per-tier cap.
type CacheCap struct {
	FinalBytes     int64 `json:"finalBytes"`
	TemporaryBytes int64 `json:"temporaryBytes"`
}

type cacheControl struct {
	FinalBytes     int64 `json:"finalBytes"`
	TemporaryBytes int64 `json:"temporaryBytes"`
}

// ClearResult is the truthful outcome of a both-tier Clear.
type ClearResult struct {
	Epoch        int64  `json:"epoch"`
	FilesRemoved int    `json:"filesRemoved"`
	FilesFailed  int    `json:"filesFailed"`
	Generations  int    `json:"generations"`
	Temporaries  int    `json:"temporaries"`
	Complete     bool   `json:"complete"`
	FirstError   string `json:"firstError,omitempty"`
}

// EvictResult is the truthful outcome of one LRU pass.
type EvictResult struct {
	EvictedGenerations int    `json:"evictedGenerations"`
	FilesRemoved       int    `json:"filesRemoved"`
	FilesFailed        int    `json:"filesFailed"`
	FinalBytesBefore   int64  `json:"finalBytesBefore"`
	FinalBytesAfter    int64  `json:"finalBytesAfter"`
	Complete           bool   `json:"complete"`
	FirstError         string `json:"firstError,omitempty"`
}

// CacheService owns cache accounting over one Publisher. It is stateless
// between calls: the saved cap is read from the owned control file in the
// cache root, so a service constructed per request still sees it.
type CacheService struct {
	pub *Publisher
	mu  sync.Mutex

	// indexReadFault is a test seam: when set, index reads fail with its
	// error and the caller reports a bounded read_failed token instead.
	indexReadFault func() error
}

// cacheErrorToken maps a raw OS/SQL failure to its stable result token;
// raw error strings never reach an API result body.
func cacheErrorToken(err error) string {
	if err == nil {
		return ""
	}
	return "db_failed"
}

func (s *CacheService) injectedReadErr() error {
	if s.indexReadFault != nil {
		return s.indexReadFault()
	}
	return nil
}

// NewCacheService binds the controls to one publisher.
func NewCacheService(pub *Publisher) *CacheService {
	return &CacheService{pub: pub}
}

// Inventory walks the owned cache root and reports actual per-tier usage
// plus the saved caps and pinned/generation counts from the index. A
// failed walk is an error, never a zero report.
func (s *CacheService) Inventory(ctx context.Context) (CacheInventory, error) {
	inv := CacheInventory{}
	err := fs.WalkDir(s.pub.root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch top := strings.SplitN(p, "/", 2)[0]; {
		case top == "generations":
			inv.FinalBytes += info.Size()
			inv.FinalFiles++
		case top == "temporary":
			inv.TemporaryBytes += info.Size()
			inv.TemporaryFiles++
		case p == cacheControlFile || p == cacheControlTmpFile:
			// The control file is accounting metadata, not a tier.
		default:
			inv.OtherBytes += info.Size()
			inv.OtherFiles++
		}
		return nil
	})
	if err != nil {
		return CacheInventory{}, err
	}
	capv, err := s.Cap()
	if err != nil {
		return CacheInventory{}, err
	}
	inv.FinalCapBytes = capv.FinalBytes
	inv.TemporaryCapBytes = capv.TemporaryBytes
	err = s.pub.db.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM artwork_generation`).Scan(&inv.Generations); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM artwork_current WHERE pinned = 1`).Scan(&inv.PinnedGenerations)
	})
	if err != nil {
		return CacheInventory{}, err
	}
	return inv, nil
}

// Cap reads the owner-saved cap, or the defaults when none was saved.
func (s *CacheService) Cap() (CacheCap, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readCapLocked()
}

func (s *CacheService) readCapLocked() (CacheCap, error) {
	def := CacheCap{FinalBytes: DefaultFinalCacheCapBytes, TemporaryBytes: DefaultTemporaryCacheCapBytes}
	data, err := fs.ReadFile(s.pub.root.FS(), cacheControlFile)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return def, nil
		}
		return CacheCap{}, err
	}
	var c cacheControl
	if err := json.Unmarshal(data, &c); err != nil {
		return CacheCap{}, err
	}
	if c.FinalBytes <= 0 {
		c.FinalBytes = def.FinalBytes
	}
	if c.TemporaryBytes <= 0 {
		c.TemporaryBytes = def.TemporaryBytes
	}
	return CacheCap(c), nil
}

// SaveCap validates and persists the owner cap. Out-of-range values are
// refused whole; the previously saved cap stays in effect.
func (s *CacheService) SaveCap(capv CacheCap) (CacheCap, error) {
	for _, v := range []int64{capv.FinalBytes, capv.TemporaryBytes} {
		if v < minCacheCapBytes || v > maxCacheCapBytes {
			return CacheCap{}, &ArtworkError{Reason: ReasonArtworkCorrupt, Params: map[string]string{"stage": "cache_cap_invalid"}}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := json.Marshal(cacheControl(capv))
	if err != nil {
		return CacheCap{}, err
	}
	if err := s.pub.root.WriteFile(cacheControlTmpFile, data, 0o600); err != nil {
		return CacheCap{}, err
	}
	if err := s.pub.root.Rename(cacheControlTmpFile, cacheControlFile); err != nil {
		_ = s.pub.root.Remove(cacheControlTmpFile)
		return CacheCap{}, err
	}
	return capv, nil
}

// DemoteUnmembered unpins current pairs whose title is in no library
// (last-membership demotion), making them LRU-evictable. It reports how
// many were demoted.
func (s *CacheService) DemoteUnmembered(ctx context.Context) (int, error) {
	var n int64
	err := s.pub.db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE artwork_current SET pinned = 0
			WHERE pinned = 1 AND title_id NOT IN (SELECT title_id FROM library_title)`)
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		return err
	})
	return int(n), err
}

type evictCandidate struct {
	generationID int64
	titleID      int64
	kind         Kind
	bytes        int64
	createdAt    int64
	updatedAt    int64
}

// EvictLRU removes least-recently-used unpinned generations until the
// final tier fits its cap (or nothing evictable remains). Pinned current
// pairs and attempt roots are never touched. Oldest current-updated
// generations go first; a removal failure is counted and reported, never
// hidden behind a complete-looking result.
func (s *CacheService) EvictLRU(ctx context.Context) (EvictResult, error) {
	var before int64
	if err := s.pub.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT COALESCE(sum(v.byte_size), 0) FROM artwork_variant v
			JOIN artwork_generation g ON g.id = v.generation_id
			JOIN artwork_current c ON c.generation_id = g.id`).Scan(&before)
	}); err != nil {
		return EvictResult{}, err
	}
	capv, err := s.Cap()
	if err != nil {
		return EvictResult{}, err
	}
	result := EvictResult{FinalBytesBefore: before, Complete: true}
	if before <= capv.FinalBytes {
		result.FinalBytesAfter = before
		return result, nil
	}
	var candidates []evictCandidate
	err = s.pub.db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT g.id, g.title_id, g.kind, g.created_at, c.updated_at,
				COALESCE((SELECT sum(v.byte_size) FROM artwork_variant v WHERE v.generation_id = g.id), 0)
			FROM artwork_current c JOIN artwork_generation g ON g.id = c.generation_id
			WHERE c.pinned = 0
			ORDER BY c.updated_at ASC, g.created_at ASC, g.id ASC`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var cand evictCandidate
			var kindName string
			if err := rows.Scan(&cand.generationID, &cand.titleID, &kindName, &cand.createdAt, &cand.updatedAt, &cand.bytes); err != nil {
				return err
			}
			if kind, ok := ParseKind(kindName); ok {
				cand.kind = kind
				candidates = append(candidates, cand)
			}
		}
		return rows.Err()
	})
	if err != nil {
		return EvictResult{}, err
	}
	remaining := before
	for _, cand := range candidates {
		if remaining <= capv.FinalBytes {
			break
		}
		removed, failedPaths, firstErr := s.removeGenerationFiles(cand.generationID)
		result.FilesRemoved += removed
		result.FilesFailed += failedPaths
		if firstErr != "" && result.FirstError == "" {
			result.FirstError = firstErr
		}
		if failedPaths > 0 {
			result.Complete = false
			continue
		}
		if err := s.pub.db.Write(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `DELETE FROM artwork_current WHERE generation_id = ?`, cand.generationID); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, `DELETE FROM artwork_generation WHERE id = ?`, cand.generationID)
			return err
		}); err != nil {
			result.Complete = false
			if result.FirstError == "" {
				result.FirstError = cacheErrorToken(err)
			}
			continue
		}
		result.EvictedGenerations++
		remaining -= cand.bytes
	}
	result.FinalBytesAfter = remaining
	if remaining > capv.FinalBytes {
		// Everything evictable is gone; pinned content alone exceeds cap.
		result.Complete = result.FilesFailed == 0
	}
	return result, nil
}

// removeGenerationFiles removes exactly the variant files the index
// records for one generation. It returns (removed, failed, firstErr).
func (s *CacheService) removeGenerationFiles(generationID int64) (int, int, string) {
	if err := s.injectedReadErr(); err != nil {
		return 0, 1, "read_failed"
	}
	var paths []string
	readErr := s.pub.db.Read(context.Background(), func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(context.Background(), `SELECT relative_path FROM artwork_variant WHERE generation_id = ? ORDER BY ordinal`, generationID)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var p string
			if err := rows.Scan(&p); err != nil {
				return err
			}
			paths = append(paths, p)
		}
		return rows.Err()
	})
	if readErr != nil {
		return 0, 1, "read_failed"
	}
	removed, failed, firstErr := 0, 0, ""
	for _, p := range paths {
		if err := s.pub.root.Remove(path.Clean(p)); err != nil {
			failed++
			if firstErr == "" {
				firstErr = "remove_failed"
			}
			continue
		}
		removed++
	}
	return removed, failed, firstErr
}

// Clear fences both tiers with a new clear epoch, then removes every
// indexed generation and temporary file and row. Attempt roots and
// anything outside the index are untouched. A removal failure is
// reported partial (Complete=false) with the residual left in place —
// never a complete-looking success over leftover files.
func (s *CacheService) Clear(ctx context.Context) (ClearResult, error) {
	result := ClearResult{Complete: true}
	// Fence first: bump the epoch in its own committed write so no late
	// publish under the old epoch can become current during the clear.
	err := s.pub.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE artwork_clear_epoch SET epoch = epoch + 1, revision = revision + 1, updated_at = ? WHERE id = 1`, s.pub.now().Unix())
		return err
	})
	if err != nil {
		return ClearResult{}, err
	}
	err = s.pub.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT epoch FROM artwork_clear_epoch WHERE id = 1`).Scan(&result.Epoch)
	})
	if err != nil {
		return ClearResult{}, err
	}

	type genRow struct {
		id int64
	}
	var gens []genRow
	var tempPaths []string
	enumErr := s.injectedReadErr()
	if enumErr == nil {
		enumErr = s.pub.db.Read(ctx, func(tx *sql.Tx) error {
			rows, err := tx.QueryContext(ctx, `SELECT id FROM artwork_generation ORDER BY id`)
			if err != nil {
				return err
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var g genRow
				if err := rows.Scan(&g.id); err != nil {
					return err
				}
				gens = append(gens, g)
			}
			if err := rows.Err(); err != nil {
				return err
			}
			trows, err := tx.QueryContext(ctx, `SELECT relative_path FROM artwork_temporary ORDER BY title_id, kind, content_sha256`)
			if err != nil {
				return err
			}
			defer func() { _ = trows.Close() }()
			for trows.Next() {
				var p string
				if err := trows.Scan(&p); err != nil {
					return err
				}
				tempPaths = append(tempPaths, p)
			}
			return trows.Err()
		})
	}
	if enumErr != nil {
		result.FilesFailed++
		result.FirstError = "read_failed"
		result.Complete = false
		return result, nil
	}

	for _, g := range gens {
		removed, failedPaths, firstErr := s.removeGenerationFiles(g.id)
		result.FilesRemoved += removed
		result.FilesFailed += failedPaths
		if firstErr != "" && result.FirstError == "" {
			result.FirstError = firstErr
		}
		result.Generations++
	}
	for _, p := range tempPaths {
		if err := s.pub.root.Remove(path.Clean(p)); err != nil {
			result.FilesFailed++
			if result.FirstError == "" {
				result.FirstError = "remove_failed"
			}
			continue
		}
		result.FilesRemoved++
		result.Temporaries++
	}
	if result.FilesFailed > 0 {
		// Partial: leave rows for the residual files so a retry can
		// reconcile exactly them; the epoch fence already blocks stale
		// publication and descriptor reads.
		result.Complete = false
		return result, nil
	}
	err = s.pub.db.Write(ctx, func(tx *sql.Tx) error {
		for _, stmt := range []string{
			`DELETE FROM artwork_current`,
			`DELETE FROM artwork_temporary`,
			`DELETE FROM artwork_generation`,
		} {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		result.Complete = false
		if result.FirstError == "" {
			result.FirstError = cacheErrorToken(err)
		}
		return result, nil
	}
	result.Temporaries = len(tempPaths)
	return result, nil
}
