package metadata

import (
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

func TestSeriesRefresh(t *testing.T) {
	t.Run("tiers", func(t *testing.T) {
		now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
		boundary := 14 * 24 * time.Hour
		cases := []struct {
			name string
			air  time.Time
			want SeriesRefreshTier
		}{
			{"plus fourteen days", now.Add(boundary), SeriesTierNearAiring},
			{"minus fourteen days", now.Add(-boundary), SeriesTierNearAiring},
			{"plus fourteen days one second", now.Add(boundary + time.Second), SeriesTierContinuing},
			{"minus fourteen days one second", now.Add(-boundary - time.Second), SeriesTierContinuing},
		}
		for _, c := range cases {
			if got := SeriesTierFor("continuing", c.air, now); got != c.want {
				t.Errorf("%s tier = %q, want %q", c.name, got, c.want)
			}
		}
		if got := SeriesTierFor("ended", now.Add(30*24*time.Hour), now); got != SeriesTierEnded {
			t.Fatalf("ended tier = %q", got)
		}
		if got := SeriesTierFor("unknown", time.Time{}, now); got != SeriesTierContinuing {
			t.Fatalf("unknown status tier = %q", got)
		}
		if SeriesRefreshInterval(SeriesTierNearAiring) != 24*time.Hour ||
			SeriesRefreshInterval(SeriesTierContinuing) != 7*24*time.Hour {
			t.Fatal("fixed tier intervals changed")
		}
		if SeriesRefreshInterval(SeriesTierEnded) != 0 {
			t.Fatal("a month became an interval rule")
		}
		if SeriesDispatchInterval > 25*24*time.Hour {
			t.Fatal("dispatcher exceeds the twenty-five-day persisted interval clamp")
		}
	})

	t.Run("monthly due clamps to the target month", func(t *testing.T) {
		now := time.Date(2026, 1, 31, 12, 0, 0, 0, time.UTC)
		due := NextSeriesRefreshDue(now, now, SeriesTierEnded, time.UTC, 0)
		if want := time.Date(2026, 2, 28, 0, 0, 0, 0, time.UTC); !due.Equal(want) {
			t.Fatalf("ended due = %v, want %v", due, want)
		}
		leap := time.Date(2028, 1, 31, 12, 0, 0, 0, time.UTC)
		if want := time.Date(2028, 2, 29, 0, 0, 0, 0, time.UTC); !NextSeriesRefreshDue(leap, leap, SeriesTierEnded, time.UTC, 0).Equal(want) {
			t.Fatal("leap-day monthly clamp changed")
		}
	})

	t.Run("install spreading is stable and bounded", func(t *testing.T) {
		first := SeriesInstallOffset("installation-a", 1)
		if first != SeriesInstallOffset("installation-a", 1) {
			t.Fatal("install offset is not deterministic")
		}
		if first < 0 || first >= 24*time.Hour {
			t.Fatalf("install offset = %v", first)
		}
		if first == SeriesInstallOffset("installation-b", 1) {
			t.Fatal("installation seed did not change the offset")
		}
	})

	t.Run("three physical sends per fifteen seconds", func(t *testing.T) {
		now := new(atomic.Int64)
		now.Store(seriesT0)
		var sends atomic.Int64
		client := seriesClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			sends.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(seriesBody))
		}), now)
		cache := NewSeriesCache()
		var budget SeriesAttemptBudget
		for season := 1; season <= 3; season++ {
			request := seriesRequest()
			request.Season = season
			if _, err := client.RefreshSeriesPage(t.Context(), cache, request, &budget); err != nil {
				t.Fatalf("season %d: %v", season, err)
			}
		}
		if got := sends.Load(); got != 3 {
			t.Fatalf("physical sends = %d, want exactly 3", got)
		}
		request := seriesRequest()
		request.Season = 4
		if _, err := client.RefreshSeriesPage(t.Context(), cache, request, &budget); !errors.Is(err, ErrSeriesBudgetExhausted) {
			t.Fatalf("fourth cold call = %v, want ErrSeriesBudgetExhausted", err)
		}
		if got := sends.Load(); got != 3 {
			t.Fatalf("exhausted call sent: %d physical sends", got)
		}
	})

	t.Run("cache hit leaves the budget unspent", func(t *testing.T) {
		now := new(atomic.Int64)
		now.Store(seriesT0)
		var sends atomic.Int64
		client := seriesClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			sends.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(seriesBody))
		}), now)
		cache := NewSeriesCache()
		var budget SeriesAttemptBudget
		request := seriesRequest()
		if _, err := client.RefreshSeriesPage(t.Context(), cache, request, &budget); err != nil {
			t.Fatal(err)
		}
		if _, err := client.RefreshSeriesPage(t.Context(), cache, request, &budget); err != nil {
			t.Fatal(err)
		}
		for season := 3; season <= 4; season++ {
			changed := request
			changed.Season = season
			if _, err := client.RefreshSeriesPage(t.Context(), cache, changed, &budget); err != nil {
				t.Fatalf("season %d: %v", season, err)
			}
		}
		if got := sends.Load(); got != 3 {
			t.Fatalf("physical sends = %d, want one per cold season and none for the hit", got)
		}
		changed := request
		changed.Season = 5
		if _, err := client.RefreshSeriesPage(t.Context(), cache, changed, &budget); !errors.Is(err, ErrSeriesBudgetExhausted) {
			t.Fatalf("cold call after the free hit = %v, want exhausted", err)
		}
	})

	t.Run("window refills after fifteen seconds", func(t *testing.T) {
		var budget SeriesAttemptBudget
		now := time.Unix(seriesT0, 0)
		for i := range 3 {
			if err := budget.Take(now); err != nil {
				t.Fatalf("send %d: %v", i+1, err)
			}
		}
		if err := budget.Take(now); !errors.Is(err, ErrSeriesBudgetExhausted) {
			t.Fatalf("fourth send = %v", err)
		}
		if err := budget.Take(now.Add(15 * time.Second)); err != nil {
			t.Fatalf("send after fifteen seconds = %v", err)
		}
	})

	t.Run("window slides after fifteen seconds", func(t *testing.T) {
		var budget SeriesAttemptBudget
		now := time.Unix(seriesT0, 0)
		for i := range 3 {
			if err := budget.Take(now.Add(time.Duration(i) * time.Second)); err != nil {
				t.Fatalf("send %d: %v", i+1, err)
			}
		}
		if err := budget.Take(now.Add(3 * time.Second)); !errors.Is(err, ErrSeriesBudgetExhausted) {
			t.Fatalf("fourth send inside the sliding window = %v", err)
		}
		if err := budget.Take(now.Add(16 * time.Second)); err != nil {
			t.Fatalf("send after the sliding window = %v", err)
		}
	})

	t.Run("local tier never stores an immediate re-due", func(t *testing.T) {
		now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
		due := NextSeriesRefreshDue(now, now, SeriesTierLocal, time.UTC, 0)
		if !due.After(now) {
			t.Fatalf("local due = %v, want after %v", due, now)
		}
	})

	t.Run("ended monthly uses the configured zone", func(t *testing.T) {
		zone := time.FixedZone("UTC-5", -5*60*60)
		now := time.Date(2026, 1, 31, 23, 0, 0, 0, time.UTC)
		due := NextSeriesRefreshDue(now, now, SeriesTierEnded, zone, 0)
		local := due.In(zone)
		if local.Month() != time.February || local.Day() != 28 {
			t.Fatalf("zone month-end due = %v in %v", due, zone)
		}
		if NextSeriesRefreshDue(now, now, SeriesTierEnded, time.UTC, 0).Equal(due) {
			t.Fatal("configured zone did not move the month-end due")
		}
	})

	t.Run("unsupported feed is explicit", func(t *testing.T) {
		err := ValidateSeriesFeedCheckpoint(SeriesFeedCheckpoint{Kind: "tmdb.changed", Token: "t1"})
		if !errors.Is(err, ErrSeriesFeedUnsupported) {
			t.Fatalf("feed validation = %v, want ErrSeriesFeedUnsupported", err)
		}
	})
}

func TestSeriesRefreshOutageAndReturn(t *testing.T) {
	now := new(atomic.Int64)
	now.Store(seriesT0)
	var sends atomic.Int64
	var status atomic.Int64
	status.Store(http.StatusOK)
	client := seriesClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sends.Add(1)
		switch status.Load() {
		case http.StatusNotModified:
			w.WriteHeader(http.StatusNotModified)
		case http.StatusInternalServerError:
			w.WriteHeader(http.StatusInternalServerError)
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(seriesBody))
		}
	}), now)
	cache := NewSeriesCache()
	request := seriesRequest()
	first, err := client.RefreshSeriesPage(t.Context(), cache, request, &SeriesAttemptBudget{})
	if err != nil {
		t.Fatalf("first read: %v", err)
	}
	if first.Evidence.CacheState != CacheNetwork || first.Evidence.ObservedAt != seriesT0 {
		t.Fatalf("first evidence = %+v", first.Evidence)
	}

	now.Store(seriesT0 + 121)
	status.Store(http.StatusInternalServerError)
	stale, err := client.RefreshSeriesPage(t.Context(), cache, request, &SeriesAttemptBudget{})
	if err != nil {
		t.Fatalf("outage returned an error instead of retained evidence: %v", err)
	}
	if stale.Evidence.CacheState != CacheStale || stale.Evidence.ObservedAt != seriesT0 {
		t.Fatalf("stale evidence = %+v", stale.Evidence)
	}
	if string(stale.Body) != seriesBody {
		t.Fatal("stale retention replaced the body")
	}

	now.Store(seriesT0 + 242)
	status.Store(http.StatusNotModified)
	revalidated, err := client.RefreshSeriesPage(t.Context(), cache, request, &SeriesAttemptBudget{})
	if err != nil {
		t.Fatalf("304: %v", err)
	}
	// The shared outbound client classifies 304 as a rejected read, so the body
	// survives as stale evidence: no acquisition or revalidation time moves.
	if revalidated.Evidence.CacheState != CacheStale ||
		revalidated.Evidence.ObservedAt != seriesT0 ||
		revalidated.Evidence.RevalidatedAt != 0 {
		t.Fatalf("304 evidence = %+v", revalidated.Evidence)
	}

	now.Store(seriesT0 + 363)
	status.Store(http.StatusOK)
	returned, err := client.RefreshSeriesPage(t.Context(), cache, request, &SeriesAttemptBudget{})
	if err != nil {
		t.Fatalf("return: %v", err)
	}
	if returned.Evidence.CacheState != CacheNetwork || returned.Evidence.ObservedAt != seriesT0+363 {
		t.Fatalf("return evidence = %+v", returned.Evidence)
	}
}

func TestSeriesRefreshTiersAndCheckpoint(t *testing.T) {
	now := time.Date(2026, 3, 31, 18, 30, 0, 0, time.UTC)
	offset := 2 * time.Hour
	daily := NextSeriesRefreshDue(now, now, SeriesTierNearAiring, time.UTC, offset)
	if !daily.After(now) || daily.Sub(now) > 24*time.Hour+offset {
		t.Fatalf("daily due = %v", daily)
	}
	weekly := NextSeriesRefreshDue(now, now, SeriesTierContinuing, time.UTC, offset)
	if !weekly.After(daily) {
		t.Fatalf("weekly due %v does not follow daily due %v", weekly, daily)
	}
}
