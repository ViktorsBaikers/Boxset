// SPDX-License-Identifier: GPL-3.0

package identify

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// Semantic correspondence consumption (AC-016): the parent reviewed mapping
// (library series_mapping) is the sole correspondence writer. Import only
// consumes its outcome: the active generation's entries, fenced by the
// series authority mapping revision. A descriptive_only or known_whole entry
// covering exactly the claimed episodes preserves the assignment; an
// unknown-equivalence (recut-uncertain) entry naming a claimed episode
// refuses it even when season/number coincide, and an entry spanning beyond
// the claim refuses as partial. Episodes no active entry names keep the
// numbered/date evidence path unchanged (absence of a reviewed recut is not
// itself a recut). Equal numbers or provider IDs alone never prove footage
// equivalence; only the reviewed entry's equivalence class does.
const (
	CodeSeriesCorrespondenceUnknown = "correspondence_unknown_recut"
	CodeSeriesCorrespondencePartial = "correspondence_partial"
	CodeSeriesCorrespondenceStale   = "correspondence_stale_generation"
)

// seriesCorrespondenceEntry is the downward projection of one reviewed
// mapping entry's retained evidence (library MappingEvidence). Only the
// fields the fence decides on are read; unknown fields are ignored.
type seriesCorrespondenceEntry struct {
	EpisodeIDs  []int64 `json:"episodeIds"`
	Season      int     `json:"season"`
	Number      int     `json:"number"`
	Equivalence string  `json:"equivalence"`
}

// seriesCorrespondenceRefusal decides one resolved claim set against the
// active generation's entries. Claims carry resolved episode IDs.
func seriesCorrespondenceRefusal(entries []seriesCorrespondenceEntry, claims []SeriesEpisodeClaim) string {
	claimSet := make(map[int64]bool, len(claims))
	claimCoord := make(map[[2]int]int64, len(claims)) // season/number -> episode
	for _, c := range claims {
		claimSet[c.EpisodeID] = true
		claimCoord[[2]int{c.Season, c.Number}] = c.EpisodeID
	}
	covered := map[int64]bool{}
	named := map[int64]bool{}
	for _, e := range entries {
		var ids []int64
		if len(e.EpisodeIDs) == 0 {
			// An entry naming no canonical episode can only speak by its
			// coordinates; mapping_revision-scoped entries with IDs are
			// the normal reviewed form.
			if ep, ok := claimCoord[[2]int{e.Season, e.Number}]; ok {
				ids = []int64{ep}
			} else {
				continue
			}
		} else {
			for _, id := range e.EpisodeIDs {
				if claimSet[id] {
					ids = append(ids, id)
				}
			}
			if len(ids) == 0 {
				continue
			}
		}
		for _, id := range ids {
			named[id] = true
		}
		switch e.Equivalence {
		case "descriptive_only", "known_whole":
		default:
			// Unknown or unrecognised equivalence is recut uncertainty:
			// fail closed, never treat coincident numbers as footage.
			return CodeSeriesCorrespondenceUnknown
		}
		if len(e.EpisodeIDs) > 0 {
			for _, id := range e.EpisodeIDs {
				if !claimSet[id] {
					return CodeSeriesCorrespondencePartial
				}
			}
		}
		for _, id := range ids {
			covered[id] = true
		}
	}
	for id := range named {
		if !covered[id] {
			return CodeSeriesCorrespondencePartial
		}
	}
	return ""
}

// loadSeriesCorrespondence reads the current authority mapping revision
// (1 when the title has no authority row, the house default) and the active
// reviewed generation's entries. hasAuthority distinguishes a real parent
// fence from the legacy no-authority fixture state.
func loadSeriesCorrespondence(ctx context.Context, tx *sql.Tx, titleID int64) (entries []seriesCorrespondenceEntry, authorityRev int64, hasAuthority bool, err error) {
	authorityRev = 1
	err = tx.QueryRowContext(ctx, `SELECT mapping_revision FROM series_authority WHERE title_id = ?`, titleID).Scan(&authorityRev)
	switch {
	case err == nil:
		hasAuthority = true
	case !errors.Is(err, sql.ErrNoRows):
		return nil, 0, false, err
	}
	var genID, genRev int64
	err = tx.QueryRowContext(ctx, `SELECT id, revision FROM mapping_generation WHERE title_id = ? AND active = 1`, titleID).Scan(&genID, &genRev)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, authorityRev, hasAuthority, nil
	}
	if err != nil {
		return nil, 0, false, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT evidence FROM mapping_entry WHERE generation_id = ? AND generation_revision = ? ORDER BY ordinal`, genID, genRev)
	if err != nil {
		return nil, 0, false, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, 0, false, err
		}
		var e seriesCorrespondenceEntry
		if err := json.Unmarshal([]byte(raw), &e); err != nil {
			return nil, 0, false, fmt.Errorf("%w: reviewed correspondence evidence", ErrSeriesAssignment)
		}
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, false, err
	}
	return entries, authorityRev, hasAuthority, nil
}

// checkSeriesCorrespondence fences one resolved claim set against the
// active reviewed mapping. It returns the refusal reason ("" to proceed)
// and the fence revision to store on target rows: the authority mapping
// revision when an authority row exists, else the caller's coordinate
// revision remains authoritative (hasAuthority false).
func checkSeriesCorrespondence(ctx context.Context, tx *sql.Tx, titleID int64, claims []SeriesEpisodeClaim) (authorityRev int64, hasAuthority bool, reason string, err error) {
	entries, rev, has, err := loadSeriesCorrespondence(ctx, tx, titleID)
	if err != nil {
		return 0, false, "", err
	}
	return rev, has, seriesCorrespondenceRefusal(entries, claims), nil
}

// seriesCorrespondenceCurrentRev returns the live fence revision for a
// title (authority mapping revision, or 1 with hasAuthority false).
func seriesCorrespondenceCurrentRev(ctx context.Context, tx *sql.Tx, titleID int64) (int64, bool, error) {
	var rev int64 = 1
	err := tx.QueryRowContext(ctx, `SELECT mapping_revision FROM series_authority WHERE title_id = ?`, titleID).Scan(&rev)
	switch {
	case err == nil:
		return rev, true, nil
	case errors.Is(err, sql.ErrNoRows):
		return 1, false, nil
	default:
		return 0, false, err
	}
}
