// SPDX-License-Identifier: GPL-3.0

package identify

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Source-date daily evidence (AC-013): a daily release names its episode
// by the source civil date (and an optional part), never by an invented
// instant. Only the ISO-order civil date shape the production parser also
// reads is dated here; month-first and day-first orders are never guessed
// from the digits. Matching uses the canonical episode's retained Air
// evidence: date precision keeps its source date, an instant derives its
// civil date in its own source zone, and unknown or zoneless evidence
// derives nothing. A viewer zone is never consulted.
const (
	CodeSeriesDailyInvalidDate = "invalid_daily_date"
	CodeSeriesDailyAmbiguous   = "daily_date_ambiguous"
	CodeSeriesDailyConflicting = "conflicting_daily_dates"
)

// DailyDateKey is the reviewed source-date identity one daily file name
// carries: the civil date exactly as written and the optional part
// (0 when the name carries none).
type DailyDateKey struct {
	SourceDate string
	Part       int
}

var (
	seriesDailyDateRe = regexp.MustCompile(`(?:^|[^0-9])(\d{4})[-_. ](\d{1,2})[-_. ](\d{1,2})(?:[^0-9]|$)`)
	seriesDailyPartRe = regexp.MustCompile(`(?i)^[-_. ]*part[-_. ]?(\d{1,2})(?:[^0-9]|$)`)
	seriesDailyBareRe = regexp.MustCompile(`^\d{1,2}(?:[^0-9]|$)`)
)

// SeriesDailyKey reads the source civil date evidence from one file name.
// No date shape yields ("", ""). A calendar-impossible date, a bare
// number trailing the date, or Part.0 yields CodeSeriesDailyInvalidDate;
// two different dates yield CodeSeriesDailyConflicting. The original
// name bytes are never rewritten; scanning runs over the unicode-folded
// comparison copy, like the numbered claims.
func SeriesDailyKey(filename string) (DailyDateKey, string) {
	base := seriesUnicodeFold(path.Base(filename))
	matches := seriesDailyDateRe.FindAllStringSubmatchIndex(base, -1)
	if len(matches) == 0 {
		return DailyDateKey{}, ""
	}
	var key DailyDateKey
	for _, m := range matches {
		year, err1 := strconv.Atoi(base[m[2]:m[3]])
		month, err2 := strconv.Atoi(base[m[4]:m[5]])
		day, err3 := strconv.Atoi(base[m[6]:m[7]])
		if err1 != nil || err2 != nil || err3 != nil || month < 1 || month > 12 || day < 1 || day > 31 {
			return DailyDateKey{}, CodeSeriesDailyInvalidDate
		}
		date := fmt.Sprintf("%04d-%02d-%02d", year, month, day)
		parsed, err := time.Parse("2006-01-02", date)
		if err != nil || parsed.Format("2006-01-02") != date {
			return DailyDateKey{}, CodeSeriesDailyInvalidDate
		}
		if key.SourceDate != "" && key.SourceDate != date {
			return DailyDateKey{}, CodeSeriesDailyConflicting
		}
		key.SourceDate = date
		rest := base[m[1]:]
		if pm := seriesDailyPartRe.FindStringSubmatch(rest); pm != nil {
			part, err := strconv.Atoi(pm[1])
			if err != nil || part < 1 {
				return DailyDateKey{}, CodeSeriesDailyInvalidDate
			}
			if key.Part != 0 && key.Part != part {
				return DailyDateKey{}, CodeSeriesDailyConflicting
			}
			key.Part = part
		} else if strings.TrimSpace(rest) != "" && seriesDailyBareRe.MatchString(rest) {
			// A bare number right after the date makes the shape two
			// dates or date-plus-ordinal; never guess which.
			return DailyDateKey{}, CodeSeriesDailyInvalidDate
		}
	}
	return key, ""
}

// dailySourceDate derives the retained source civil date of one canonical
// episode. Date precision returns its validated source date; instant
// precision converts into its own source zone only (never a viewer zone,
// never UTC midnight); everything else derives nothing.
func dailySourceDate(precision string, sourceDate sql.NullString, utcSeconds sql.NullInt64, sourceZone sql.NullString) (string, bool) {
	switch precision {
	case "date":
		if !sourceDate.Valid {
			return "", false
		}
		parsed, err := time.Parse("2006-01-02", sourceDate.String)
		if err != nil || parsed.Format("2006-01-02") != sourceDate.String {
			return "", false
		}
		return sourceDate.String, true
	case "instant":
		if !utcSeconds.Valid || utcSeconds.Int64 <= 0 || !sourceZone.Valid || sourceZone.String == "" {
			return "", false
		}
		loc, err := time.LoadLocation(sourceZone.String)
		if err != nil {
			return "", false
		}
		return time.Unix(utcSeconds.Int64, 0).In(loc).Format("2006-01-02"), true
	default:
		return "", false
	}
}

// assignSeriesDailyMember resolves one retained member from its source
// civil date against the slot's canonical Air evidence in the caller's
// transaction. A unique date match with an unambiguous part installs the
// exact target row; every other outcome records the member ambiguous
// with its reason and no target row. Stored Air evidence is never
// rewritten.
func assignSeriesDailyMember(ctx context.Context, tx *sql.Tx, workID, slotID, titleID, now int64, filename string, key DailyDateKey, ambiguous func(string) (SeriesAssignment, error)) (SeriesAssignment, error) {
	type candidate struct {
		episodeID, season, number, mappingRevision, authorityRevision int64
		parts                                                         []int64
		precision                                                     string
		sourceDate                                                    sql.NullString
		utcSeconds                                                    sql.NullInt64
		sourceZone                                                    sql.NullString
	}
	byEpisode := map[int64]*candidate{}
	rows, err := tx.QueryContext(ctx, `
		SELECT e.id, p.id, e.season, e.number, e.air_precision, e.air_source_date, e.air_utc, e.air_source_zone,
		       COALESCE((SELECT mapping_revision FROM episode_coordinate c WHERE c.episode_id = e.id AND c.title_id = e.title_id AND c.active = 1 ORDER BY c.mapping_revision DESC LIMIT 1), 1),
		       COALESCE((SELECT authority_revision FROM episode_coordinate c WHERE c.episode_id = e.id AND c.title_id = e.title_id AND c.active = 1 ORDER BY c.authority_revision DESC LIMIT 1), 1)
		FROM slot_episode se
		JOIN episode e ON e.id = se.episode_id AND e.title_id = se.title_id
		JOIN episode_required_part p ON p.episode_id = e.id AND p.title_id = e.title_id
		WHERE se.slot_id = ? AND se.title_id = ? AND se.monitored = 1`, slotID, titleID)
	if err != nil {
		return SeriesAssignment{}, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var c candidate
		var partID int64
		if err := rows.Scan(&c.episodeID, &partID, &c.season, &c.number, &c.precision, &c.sourceDate, &c.utcSeconds, &c.sourceZone, &c.mappingRevision, &c.authorityRevision); err != nil {
			return SeriesAssignment{}, err
		}
		cur, ok := byEpisode[c.episodeID]
		if !ok {
			cur = &c
			byEpisode[c.episodeID] = cur
		}
		cur.parts = append(cur.parts, partID)
	}
	if err := rows.Err(); err != nil {
		return SeriesAssignment{}, err
	}
	var matches []*candidate
	for _, c := range byEpisode {
		if date, ok := dailySourceDate(c.precision, c.sourceDate, c.utcSeconds, c.sourceZone); ok && date == key.SourceDate {
			matches = append(matches, c)
		}
	}
	switch {
	case len(matches) == 0:
		return ambiguous(CodeSeriesOutsideScope)
	case len(matches) > 1:
		return ambiguous(CodeSeriesDailyAmbiguous)
	}
	match := matches[0]
	// A part number only ever selects the episode's single required
	// part. With several required parts no name evidence picks one out
	// positionally, so the member stays reviewable (SLICE-008's reviewed
	// correspondence, not row order, may one day name a part).
	if len(match.parts) != 1 || key.Part > 1 {
		return ambiguous(CodeSeriesRequiredPart)
	}
	if err := rows.Close(); err != nil {
		return SeriesAssignment{}, err
	}
	claim := SeriesEpisodeClaim{Season: int(match.season), Number: int(match.number), EpisodeID: match.episodeID, RequiredPartID: match.parts[0]}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d/%d/%s/%d/%d/%d/med:%d", workID, slotID, path.Base(filename), match.episodeID, match.parts[0], match.season, match.number)))
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO series_member_target (selected_work_id, slot_id, title_id, episode_id, required_part_id, season, number, mapping_revision, authority_revision, evidence_sha256, assigned_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, workID, slotID, titleID, match.episodeID, match.parts[0], match.season, match.number, match.mappingRevision, match.authorityRevision, hex.EncodeToString(sum[:]), now); err != nil {
		return SeriesAssignment{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE series_import_member SET state = 'assigned', reason = '', revision = revision + 1, updated_at = ? WHERE selected_work_id = ? AND slot_id = ?`, now, workID, slotID); err != nil {
		return SeriesAssignment{}, err
	}
	return SeriesAssignment{State: "assigned", Targets: []SeriesEpisodeClaim{claim}}, nil
}
