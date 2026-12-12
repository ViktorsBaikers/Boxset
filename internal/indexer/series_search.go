package indexer

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ViktorsBaikers/Boxset/internal/parse"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// Series search freezes one scoped desired set (episode, season or series)
// before any physical send, then runs it on the existing finite campaign
// ledger. The frozen targets are the search's denominator: a release is
// accepted only when its parsed episodes are all inside that set, and every
// other retained release keeps an explicit reason instead of vanishing.

// SeriesScopeKind names the frozen scope a series search runs over.
type SeriesScopeKind string

const (
	SeriesScopeEpisode SeriesScopeKind = "episode"
	SeriesScopeSeason  SeriesScopeKind = "season"
	SeriesScopeSeries  SeriesScopeKind = "series"
)

// SeriesScope is the exact requested scope. Season is required for a season
// scope; EpisodeIDs is required (and bounded) for an episode scope.
type SeriesScope struct {
	Kind       SeriesScopeKind
	Season     int
	EpisodeIDs []int64
}

// SeriesTarget is one frozen desired episode of a series search.
type SeriesTarget struct {
	EpisodeID int64 `json:"episodeId"`
	Season    int   `json:"season"`
	Number    int   `json:"number"`
}

// ErrSeriesScopeNotFound names a scope that resolves to no desired episode
// of the addressed slot, or an episode id outside that desired set.
var ErrSeriesScopeNotFound = errors.New("indexer: series_scope_not_found")

const maxSeriesEpisodeScope = 500
const maxSeriesSearchQueryBytes = 480

// ResolveSeriesScope freezes the desired targets of one scope inside tx.
// Only monitored, missing or cutoff-unmet episodes of the slot are desired;
// an explicit episode scope must name only desired episodes, so a stale or
// foreign id refuses the whole acceptance before any send.
func ResolveSeriesScope(ctx context.Context, tx *sql.Tx, titleID, slotID int64, scope SeriesScope) ([]SeriesTarget, error) {
	if tx == nil || titleID <= 0 || slotID <= 0 {
		return nil, ErrInvalidInput
	}
	switch scope.Kind {
	case SeriesScopeEpisode:
		if len(scope.EpisodeIDs) == 0 || len(scope.EpisodeIDs) > maxSeriesEpisodeScope {
			return nil, ErrInvalidInput
		}
		seen := make(map[int64]bool, len(scope.EpisodeIDs))
		for _, id := range scope.EpisodeIDs {
			if id <= 0 || seen[id] {
				return nil, ErrInvalidInput
			}
			seen[id] = true
		}
	case SeriesScopeSeason:
		if scope.Season < 0 || scope.Season > 9999 {
			return nil, ErrInvalidInput
		}
	case SeriesScopeSeries:
	default:
		return nil, ErrInvalidInput
	}
	rows, err := storedb.New(tx).ListSeriesSearchTargets(ctx, storedb.ListSeriesSearchTargetsParams{
		TitleID: titleID, SlotID: slotID,
	})
	if err != nil {
		return nil, err
	}
	var targets []SeriesTarget
	for _, row := range rows {
		target := SeriesTarget{EpisodeID: row.ID, Season: int(row.Season), Number: int(row.Number)}
		switch scope.Kind {
		case SeriesScopeEpisode:
			if !containsEpisodeID(scope.EpisodeIDs, row.ID) {
				continue
			}
		case SeriesScopeSeason:
			if target.Season != scope.Season {
				continue
			}
		}
		targets = append(targets, target)
	}
	if scope.Kind == SeriesScopeEpisode && len(targets) != len(scope.EpisodeIDs) {
		return nil, ErrSeriesScopeNotFound
	}
	if len(targets) == 0 {
		return nil, ErrSeriesScopeNotFound
	}
	sort.Slice(targets, func(i, j int) bool {
		if targets[i].Season != targets[j].Season {
			return targets[i].Season < targets[j].Season
		}
		if targets[i].Number != targets[j].Number {
			return targets[i].Number < targets[j].Number
		}
		return targets[i].EpisodeID < targets[j].EpisodeID
	})
	return targets, nil
}

func containsEpisodeID(ids []int64, id int64) bool {
	for _, candidate := range ids {
		if candidate == id {
			return true
		}
	}
	return false
}

// SeriesTitleName reads the canonical series title name a search freezes its
// query text from.
func SeriesTitleName(ctx context.Context, tx *sql.Tx, titleID int64) (string, error) {
	if tx == nil || titleID <= 0 {
		return "", ErrInvalidInput
	}
	name, err := storedb.New(tx).GetSeriesSearchTitleName(ctx, titleID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrSeriesScopeNotFound
	}
	return name, err
}

// SeriesQueryTexts derives the frozen query text set of one scope: one text
// per episode for an episode scope, one per season for a season scope and
// the bare title for a series scope. Texts are bounds-checked and deduped.
func SeriesQueryTexts(titleName string, scope SeriesScope, targets []SeriesTarget) ([]string, error) {
	titleName = strings.TrimSpace(titleName)
	if titleName == "" || len(targets) == 0 {
		return nil, ErrInvalidInput
	}
	var texts []string
	seen := make(map[string]bool)
	add := func(text string) error {
		text = truncateQueryText(text)
		if strings.TrimSpace(text) == "" {
			return ErrInvalidInput
		}
		if !seen[text] {
			seen[text] = true
			texts = append(texts, text)
		}
		return nil
	}
	switch scope.Kind {
	case SeriesScopeEpisode:
		for _, target := range targets {
			if err := add(fmt.Sprintf("%s S%02dE%02d", titleName, target.Season, target.Number)); err != nil {
				return nil, err
			}
		}
	case SeriesScopeSeason:
		if err := add(fmt.Sprintf("%s S%02d", titleName, targets[0].Season)); err != nil {
			return nil, err
		}
	case SeriesScopeSeries:
		// A series search freezes the bare title once; season packs still
		// match through the frozen target set, not through extra sends.
		if err := add(titleName); err != nil {
			return nil, err
		}
	default:
		return nil, ErrInvalidInput
	}
	return texts, nil
}

func truncateQueryText(text string) string {
	for len(text) > maxSeriesSearchQueryBytes {
		_, size := utf8.DecodeLastRuneInString(text)
		text = text[:len(text)-size]
	}
	return text
}

// SeriesReleaseEvaluation is one retained release judged against the frozen
// targets: accepted only when every parsed episode is in scope.
type SeriesReleaseEvaluation struct {
	ReleaseID  int64   `json:"releaseId"`
	SearchID   int64   `json:"searchId"`
	QueryID    int64   `json:"queryId"`
	SourceID   int64   `json:"sourceId"`
	Key        string  `json:"key"`
	Outcome    string  `json:"outcome"`
	Reason     string  `json:"reason"`
	EpisodeIDs []int64 `json:"episodeIds"`
	Seasons    []int   `json:"seasons,omitempty"`
}

// EvaluateSeriesReleases parses each retained release title once and judges
// it against the frozen targets. A daily or unparsed title stays reviewable
// (never accepted, never dropped); an out-of-scope episode is rejected with
// its reason. The parser is built once for the whole batch.
func EvaluateSeriesReleases(ctx context.Context, releases []Release, targets []SeriesTarget) ([]SeriesReleaseEvaluation, error) {
	if len(targets) == 0 {
		return nil, ErrInvalidInput
	}
	parser, err := parse.NewParser(parse.Options{Now: time.Now, Location: time.UTC})
	if err != nil {
		return nil, err
	}
	bySeasonNumber := make(map[[2]int]int64, len(targets))
	seasonsInScope := make(map[int]bool)
	for _, target := range targets {
		bySeasonNumber[[2]int{target.Season, target.Number}] = target.EpisodeID
		seasonsInScope[target.Season] = true
	}
	out := make([]SeriesReleaseEvaluation, 0, len(releases))
	for _, release := range releases {
		evaluation := SeriesReleaseEvaluation{
			ReleaseID: int64(release.Ref.ID), SearchID: int64(release.Ref.SearchID),
			QueryID: int64(release.Ref.QueryID), SourceID: int64(release.Ref.SourceID),
			Key: release.Ref.Key, EpisodeIDs: []int64{},
		}
		parsed, parseErr := parser.ParseTitle(ctx, release.Title, parse.KindSeries)
		if parseErr != nil || parsed.Episode == nil {
			evaluation.Outcome = "review"
			evaluation.Reason = "release_unparsed"
			out = append(out, evaluation)
			continue
		}
		episode := parsed.Episode
		if episode.IsDaily() {
			evaluation.Outcome = "review"
			evaluation.Reason = "daily_needs_date_scope"
			out = append(out, evaluation)
			continue
		}
		season, hasSeason := episode.SeasonNumber()
		if len(episode.EpisodeNumbers) == 0 && len(episode.AbsoluteEpisodeNumbers) == 0 {
			if episode.FullSeason && hasSeason && seasonsInScope[season] {
				evaluation.Outcome = "accepted"
				evaluation.Reason = "season_pack_in_scope"
				evaluation.Seasons = []int{season}
				for _, target := range targets {
					if target.Season == season {
						evaluation.EpisodeIDs = append(evaluation.EpisodeIDs, target.EpisodeID)
					}
				}
			} else {
				evaluation.Outcome = "review"
				evaluation.Reason = "no_episode_evidence"
			}
			out = append(out, evaluation)
			continue
		}
		if !hasSeason {
			evaluation.Outcome = "review"
			evaluation.Reason = "season_unknown"
			out = append(out, evaluation)
			continue
		}
		rejected := false
		topics := append([]int(nil), episode.EpisodeNumbers...)
		topics = append(topics, episode.AbsoluteEpisodeNumbers...)
		for _, number := range topics {
			if episodeID, ok := bySeasonNumber[[2]int{season, number}]; ok {
				evaluation.EpisodeIDs = append(evaluation.EpisodeIDs, episodeID)
			} else {
				rejected = true
			}
		}
		evaluation.Seasons = []int{season}
		sort.Slice(evaluation.EpisodeIDs, func(i, j int) bool { return evaluation.EpisodeIDs[i] < evaluation.EpisodeIDs[j] })
		if rejected {
			evaluation.Outcome = "rejected"
			evaluation.Reason = "episode_out_of_scope"
		} else {
			evaluation.Outcome = "accepted"
			evaluation.Reason = "in_scope"
		}
		out = append(out, evaluation)
	}
	return out, nil
}
