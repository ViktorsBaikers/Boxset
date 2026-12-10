package metadata

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/fnv"
	"sync"
	"time"
)

// Series refresh policy. Local-title changes refresh at once; a series within
// fourteen days of an airing refreshes daily; other continuing series refresh
// weekly; an ended series refreshes on the same calendar day next month. The
// monthly case is a due instant, never an interval rule: the persisted schedule
// interval reserved by the job owner tops out at twenty-five days.
const (
	SeriesTierLocal      SeriesRefreshTier = "local_change"
	SeriesTierNearAiring SeriesRefreshTier = "near_airing"
	SeriesTierContinuing SeriesRefreshTier = "continuing"
	SeriesTierEnded      SeriesRefreshTier = "ended"
	seriesNearAirWindow                    = 14 * 24 * time.Hour
	seriesDailyInterval                    = 24 * time.Hour
	seriesWeeklyInterval                   = 7 * 24 * time.Hour
	// SeriesDispatchInterval is the one persisted dispatcher cadence; the
	// stored per-title due instant decides whether this title runs.
	SeriesDispatchInterval = 24 * time.Hour
)

// SeriesRefreshTier is one refresh cadence class.
type SeriesRefreshTier string

// Budget bounds for one refresh operation. A retry in the same operation shares
// the same allowance: three physical safe-read sends in any fifteen seconds.
const (
	SeriesBudgetSends  = 3
	SeriesBudgetWindow = 15 * time.Second
)

var (
	// ErrSeriesBudgetExhausted: the operation already spent its physical sends.
	ErrSeriesBudgetExhausted = errors.New("metadata: series_budget_exhausted")
	// ErrSeriesFeedUnsupported: no admitted change-feed binding exists, so the
	// feed branch is explicitly unavailable rather than an empty success.
	ErrSeriesFeedUnsupported = errors.New("metadata: series_feed_unsupported")
)

// SeriesTierFor classifies one title from its established status and next known
// airing. An airing inside the fourteen-day window precedes the status class;
// unknown status behaves like a continuing series.
func SeriesTierFor(status string, nextAir time.Time, now time.Time) SeriesRefreshTier {
	if !nextAir.IsZero() {
		delta := nextAir.Sub(now)
		if delta <= seriesNearAirWindow && delta >= -seriesNearAirWindow {
			return SeriesTierNearAiring
		}
	}
	if status == "ended" {
		return SeriesTierEnded
	}
	return SeriesTierContinuing
}

// SeriesRefreshInterval is the rule's repeat when the tier is one the schedule
// can express as a fixed interval. The ended tier returns zero because a month
// is not an interval rule; its due instant is checked by the daily dispatcher.
func SeriesRefreshInterval(tier SeriesRefreshTier) time.Duration {
	switch tier {
	case SeriesTierLocal:
		return 0
	case SeriesTierNearAiring:
		return seriesDailyInterval
	case SeriesTierContinuing:
		return seriesWeeklyInterval
	case SeriesTierEnded:
		return 0
	default:
		return 0
	}
}

// SeriesInstallOffset spreads due work deterministically over one day. The same
// installation seed and title always produce the same offset, and no offset
// exceeds the dispatch interval.
func SeriesInstallOffset(seed string, titleID int64) time.Duration {
	hash := fnv.New64a()
	_, _ = hash.Write([]byte(seed))
	_, _ = hash.Write([]byte(":"))
	_, _ = fmt.Fprint(hash, titleID)
	return time.Duration(hash.Sum64()%uint64(SeriesDispatchInterval/time.Second)) * time.Second
}

// NextSeriesRefreshDue returns the first due instant after now for one tier.
// A zero anchor uses now. The caller stores the result; a restart therefore
// keeps the same due instant instead of recomputing a fresh one.
func NextSeriesRefreshDue(now, anchor time.Time, tier SeriesRefreshTier, zone *time.Location, offset time.Duration) time.Time {
	if zone == nil {
		zone = time.UTC
	}
	if tier == SeriesTierLocal {
		// A local change refreshes now, then rejoins the daily dispatcher; it
		// never stores a due instant equal to the completion instant.
		return now.Add(SeriesDispatchInterval)
	}
	if offset < 0 {
		offset = 0
	}
	if offset >= SeriesDispatchInterval {
		offset %= SeriesDispatchInterval
	}
	if anchor.IsZero() {
		anchor = now
	}
	switch tier {
	case SeriesTierNearAiring:
		return nextFixedDue(now, anchor, seriesDailyInterval, offset)
	case SeriesTierContinuing:
		return nextFixedDue(now, anchor, seriesWeeklyInterval, offset)
	case SeriesTierEnded:
		local := now.In(zone)
		year, month, day := local.Date()
		targetMonth := month + 1
		targetYear := year
		if targetMonth > time.December {
			targetMonth = time.January
			targetYear++
		}
		day = min(day, daysInMonth(targetYear, targetMonth))
		due := time.Date(targetYear, targetMonth, day, 0, 0, 0, 0, zone).Add(offset)
		if !due.After(now) {
			due = due.AddDate(0, 1, 0)
		}
		return due
	default:
		return now
	}
}

// nextFixedDue removes the install offset from the anchor before walking the
// interval chain and adds it back once, so consecutive applies keep exact
// 24-hour or 7-day cadence.
func nextFixedDue(now, anchor time.Time, interval, offset time.Duration) time.Time {
	logicalNow := now.Add(-offset)
	if anchor.IsZero() {
		anchor = logicalNow
	}
	logicalAnchor := anchor.Add(-offset)
	if !logicalAnchor.Before(logicalNow) {
		logicalAnchor = logicalAnchor.Add(-interval)
	}
	steps := int64(logicalNow.Sub(logicalAnchor)/interval) + 1
	if steps < 1 {
		steps = 1
	}
	return logicalAnchor.Add(time.Duration(steps) * interval).Add(offset)
}

func daysInMonth(year int, month time.Month) int {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

// SeriesAttemptBudget is one refresh operation's physical-send allowance. The
// adapter and every job retry inside that operation share the same value.
type SeriesAttemptBudget struct {
	mu    sync.Mutex
	sends []time.Time
}

// Take spends one send at now, or refuses when three sends remain inside the
// sliding fifteen-second window.
func (b *SeriesAttemptBudget) Take(now time.Time) error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.sends) > 0 && now.Before(b.sends[len(b.sends)-1]) {
		now = b.sends[len(b.sends)-1]
	}
	cutoff := now.Add(-SeriesBudgetWindow)
	recent := b.sends[:0]
	for _, at := range b.sends {
		if at.After(cutoff) {
			recent = append(recent, at)
		}
	}
	b.sends = recent
	if len(b.sends) >= SeriesBudgetSends {
		return ErrSeriesBudgetExhausted
	}
	b.sends = append(b.sends, now)
	return nil
}

// RefreshSeriesPage reads one season page under the operation budget. A fresh
// scoped cache entry answers without a send and without spending the budget;
// any other path spends one send before the shared outbound client is asked.
func (c *Client) RefreshSeriesPage(ctx context.Context, cache *SeriesCache, req SeriesPageRequest, budget *SeriesAttemptBudget) (SeriesPageResult, error) {
	if err := req.validate(); err != nil {
		return SeriesPageResult{}, err
	}
	key, err := c.ReadKey(ctx)
	if err != nil {
		return SeriesPageResult{}, err
	}
	digest := sha256.Sum256([]byte(key))
	scope := seriesPageKey{
		provider: req.Provider, providerID: req.ProviderID, order: req.Order,
		season: req.Season, language: req.Language, representation: req.Representation,
		configRevision: req.ConfigRevision, credential: hex.EncodeToString(digest[:]),
	}
	now := c.now().Unix()
	if entry, ok := cache.lookup(scope); ok && cache.fresh(entry, now) {
		return entry.result(CacheHit), nil
	}
	if err := budget.Take(c.now()); err != nil {
		return SeriesPageResult{}, err
	}
	return c.ReadSeriesPage(ctx, cache, req)
}

// SeriesFeedCheckpoint is one observed change-feed position. No feed binding has
// been admitted, so validation always names the unsupported branch; a caller
// must not turn that into an empty successful refresh.
type SeriesFeedCheckpoint struct {
	Kind       string
	Token      string
	ObservedAt int64
}

// ValidateSeriesFeedCheckpoint refuses every feed until an admitted binding
// names its terminal and checkpoint semantics.
func ValidateSeriesFeedCheckpoint(checkpoint SeriesFeedCheckpoint) error {
	return fmt.Errorf("%w: %s", ErrSeriesFeedUnsupported, checkpoint.Kind)
}
