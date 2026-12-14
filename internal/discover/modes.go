package discover

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// The six Discover modes.
const (
	ModeTrending       = "trending"
	ModeUpcoming       = "upcoming"
	ModePopular        = "popular"
	ModeNetworkStudio  = "network-studio"
	ModeSeasonalAnime  = "seasonal-anime"
	ModeRecommendation = "recommendation"
)

// Modes lists every Discover mode in display order.
func Modes() []string {
	return []string{ModeTrending, ModeUpcoming, ModePopular, ModeNetworkStudio, ModeSeasonalAnime, ModeRecommendation}
}

func validMode(mode string) bool {
	switch mode {
	case ModeTrending, ModeUpcoming, ModePopular, ModeNetworkStudio, ModeSeasonalAnime, ModeRecommendation:
		return true
	}
	return false
}

type modeQuery struct {
	mode  string
	scope string
	seed  string
}

// SeasonLabel names the season of t as `winter-2027` and the like.
func SeasonLabel(t time.Time) string {
	var season string
	switch m := t.Month(); {
	case m == time.December || m == time.January || m == time.February:
		season = "winter"
	case m >= time.March && m <= time.May:
		season = "spring"
	case m >= time.June && m <= time.August:
		season = "summer"
	default:
		season = "fall"
	}
	return fmt.Sprintf("%s-%d", season, t.Year())
}

func applyMode(items []Item, q modeQuery, now time.Time) ([]Item, error) {
	out := make([]Item, 0, len(items))
	switch q.mode {
	case ModeTrending:
		for _, it := range items {
			if it.TrendScore > 0 {
				out = append(out, it)
			}
		}
		sortByScore(out, func(it Item) int64 { return it.TrendScore })
	case ModePopular:
		for _, it := range items {
			if it.Popularity > 0 {
				out = append(out, it)
			}
		}
		sortByScore(out, func(it Item) int64 { return it.Popularity })
	case ModeUpcoming:
		today := now.Format("2006-01-02")
		for _, it := range items {
			if validDate(it.AirsOn) && it.AirsOn >= today {
				out = append(out, it)
			}
		}
		slices.SortFunc(out, func(a, b Item) int {
			if c := strings.Compare(a.AirsOn, b.AirsOn); c != 0 {
				return c
			}
			return tieBreak(a, b)
		})
	case ModeNetworkStudio:
		for _, it := range items {
			if matchesScope(it, q.scope) {
				out = append(out, it)
			}
		}
		sortByScore(out, func(it Item) int64 { return it.Popularity })
	case ModeSeasonalAnime:
		label := SeasonLabel(now)
		for _, it := range items {
			if strings.EqualFold(it.Kind, "anime") && strings.EqualFold(it.Season, label) {
				out = append(out, it)
			}
		}
		sortByScore(out, func(it Item) int64 { return it.Popularity })
	case ModeRecommendation:
		var seedItem *Item
		for i := range items {
			if items[i].Key == q.seed {
				seedItem = &items[i]
				break
			}
		}
		if seedItem == nil {
			return nil, fmt.Errorf("%w: %q", ErrSeedNotFound, q.seed)
		}
		type scored struct {
			it     Item
			shared int
		}
		var scoredItems []scored
		for _, it := range items {
			if it.Key == seedItem.Key {
				continue
			}
			shared := sharedCount(it, *seedItem)
			if shared > 0 {
				scoredItems = append(scoredItems, scored{it: it, shared: shared})
			}
		}
		slices.SortFunc(scoredItems, func(a, b scored) int {
			if a.shared != b.shared {
				return b.shared - a.shared
			}
			return tieBreak(a.it, b.it)
		})
		for _, s := range scoredItems {
			out = append(out, s.it)
		}
	default:
		return nil, fmt.Errorf("%w: %q", ErrInvalidMode, q.mode)
	}
	return out, nil
}

func sortByScore(items []Item, score func(Item) int64) {
	slices.SortFunc(items, func(a, b Item) int {
		sa, sb := score(a), score(b)
		if sa != sb {
			if sa > sb {
				return -1
			}
			return 1
		}
		return tieBreak(a, b)
	})
}

func tieBreak(a, b Item) int {
	if a.Popularity != b.Popularity {
		if a.Popularity > b.Popularity {
			return -1
		}
		return 1
	}
	return strings.Compare(a.Key, b.Key)
}

func matchesScope(it Item, scope string) bool {
	for _, name := range append(slices.Clone(it.Networks), it.Studios...) {
		if strings.EqualFold(strings.TrimSpace(name), scope) {
			return true
		}
	}
	return false
}

func sharedCount(a, b Item) int {
	n := 0
	if a.Kind != "" && strings.EqualFold(a.Kind, b.Kind) {
		n++
	}
	for _, name := range a.Networks {
		if slices.ContainsFunc(b.Networks, func(s string) bool { return strings.EqualFold(s, name) }) {
			n++
		}
	}
	for _, name := range a.Studios {
		if slices.ContainsFunc(b.Studios, func(s string) bool { return strings.EqualFold(s, name) }) {
			n++
		}
	}
	return n
}

func validDate(s string) bool {
	if _, err := time.Parse("2006-01-02", s); err != nil {
		return false
	}
	return len(s) == 10
}
