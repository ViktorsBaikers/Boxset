package media

// Rolling artwork refresh: the bounded due scan over already-published
// generations plus titles that have never published. Refresh goes through
// the Publisher's own Descriptor path, so a failed fetch preserves the old
// usable generation, a changed source atomically replaces it, expiry
// refuses stale use, and the same digest keeps the same immutable URL.
// Aggregate concurrency is capped at half the machine's cores — the
// publisher's per-title flights coalesce duplicates, but slots alone do
// not cap parallel encodes across titles, so the refresh owns that cap.

import (
	"context"
	"database/sql"
	"runtime"
	"sync"
	"sync/atomic"
)

// RefreshAgeSeconds is the 180-day maximum age of a usable generation
// before rolling refresh considers it due.
const RefreshAgeSeconds = 180 * 24 * 60 * 60

const maxRefreshBatch = 500

// RefreshService drives due and visible-first artwork refresh over one
// Publisher under a half-core aggregate concurrency cap.
type RefreshService struct {
	pub   *Publisher
	slots int
}

// NewRefreshService builds the service over an existing publisher. The
// concurrency cap is half the available cores (at least one).
func NewRefreshService(pub *Publisher) *RefreshService {
	slots := runtime.NumCPU() / 2
	if slots < 1 {
		slots = 1
	}
	return &RefreshService{pub: pub, slots: slots}
}

// Slots is the aggregate concurrency cap this service refreshes under.
func (s *RefreshService) Slots() int { return s.slots }

// RefreshResult is the progress truth of one refresh pass.
type RefreshResult struct {
	FirstError string `json:"firstError,omitempty"`
	Due        int    `json:"due"`
	Visible    int    `json:"visible,omitempty"`
	Final      int    `json:"final"`
	Pending    int    `json:"pending"`
	Failed     int    `json:"failed"`
}

// refreshItem is one due (title, kind) work unit.
type refreshItem struct {
	titleID int64
	kind    Kind
}

// RefreshDue refreshes every due poster/backdrop older than the 180-day
// bound (strictly), oldest first, then titles with a poster fact but no
// current generation, bounded to limit items. now is the controlled
// clock reading the caller sampled; ages compare against it exactly.
func (s *RefreshService) RefreshDue(ctx context.Context, now int64, limit int) (RefreshResult, error) {
	if limit <= 0 || limit > maxRefreshBatch {
		limit = maxRefreshBatch
	}
	cutoff := now - RefreshAgeSeconds
	var items []refreshItem
	err := s.pub.db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT c.title_id, c.kind
			FROM artwork_current c JOIN artwork_generation g ON g.id = c.generation_id
			WHERE c.kind IN ('poster', 'backdrop') AND g.created_at < ?
			ORDER BY g.created_at, c.title_id LIMIT ?`, cutoff, limit)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var it refreshItem
			var kindName string
			if err := rows.Scan(&it.titleID, &kindName); err != nil {
				return err
			}
			kind, ok := ParseKind(kindName)
			if !ok {
				continue
			}
			it.kind = kind
			items = append(items, it)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(items) >= limit {
			return nil
		}
		// Never-published titles with a stored poster fact are due too,
		// after stale generations, in identity order.
		more, err := tx.QueryContext(ctx, `SELECT t.id FROM title t
			WHERE t.kind = 'movie' AND t.poster_path <> ''
			AND NOT EXISTS (SELECT 1 FROM artwork_current c WHERE c.title_id = t.id AND c.kind = 'poster')
			ORDER BY t.id LIMIT ?`, limit-len(items))
		if err != nil {
			return err
		}
		defer func() { _ = more.Close() }()
		for more.Next() {
			var id int64
			if err := more.Scan(&id); err != nil {
				return err
			}
			items = append(items, refreshItem{titleID: id, kind: KindPoster})
		}
		return more.Err()
	})
	if err != nil {
		return RefreshResult{}, err
	}
	return s.run(ctx, items, 0), nil
}

// RefreshVisible refreshes the given titles' posters first (visible work
// plus one viewport, deduplicated), ahead of any due background pass the
// caller runs next. Duplicates and non-positive ids are dropped.
func (s *RefreshService) RefreshVisible(ctx context.Context, titleIDs []int64, kind Kind) (RefreshResult, error) {
	seen := map[int64]bool{}
	var items []refreshItem
	for _, id := range titleIDs {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		items = append(items, refreshItem{titleID: id, kind: kind})
		if len(items) >= maxRefreshBatch {
			break
		}
	}
	return s.run(ctx, items, len(items)), nil
}

// run executes the items under the half-core semaphore. Each item is one
// Descriptor call: the publisher coalesces, fences and preserves old
// usable content on failure, so a failed item never loses its generation.
func (s *RefreshService) run(ctx context.Context, items []refreshItem, visible int) RefreshResult {
	result := RefreshResult{Due: len(items), Visible: visible}
	sem := make(chan struct{}, s.slots)
	var wg sync.WaitGroup
	var final, pending, failed atomic.Int64
	var firstErr atomic.Value
	for _, it := range items {
		it := it
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				failed.Add(1)
				return
			}
			desc, err := s.pub.Descriptor(ctx, it.titleID, it.kind)
			switch {
			case err != nil:
				failed.Add(1)
				firstErr.CompareAndSwap("", err.Error())
			case desc.State == StateFinal || desc.State == StateTemporary:
				final.Add(1)
			default:
				pending.Add(1)
			}
		}()
	}
	wg.Wait()
	result.Final = int(final.Load())
	result.Pending = int(pending.Load())
	result.Failed = int(failed.Load())
	if v := firstErr.Load(); v != nil {
		result.FirstError = v.(string)
	}
	return result
}
