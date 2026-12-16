package library

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sort"
	"time"
)

// SeriesCalendarWindow is the bounded scalar window both precision arms
// read: instants by UTC seconds, dates by civil source date.
type SeriesCalendarWindow struct {
	FromDate  string
	ToDate    string
	FromUTC   int64
	ToUTCExcl int64
	LibraryID *int64
	SlotID    *int64
}

// ReadSeriesCalendarEvents reads episode airings in the window through the
// caller transaction: instants inside the UTC window, dates inside the
// civil window, unknowns separate (precision unknown, no date invented).
// Premiere/finale/special come from the episode's accepted observation and
// stay nil when that classification is unobserved.
func ReadSeriesCalendarEvents(ctx context.Context, tx *sql.Tx, w SeriesCalendarWindow) ([]EverydayEvent, error) {
	query := `
		SELECT e.id, e.title_id, t.name, e.season, e.number, e.air_precision,
			COALESCE(e.air_source_date, ''), e.air_utc, COALESCE(e.air_source_zone, ''),
			o.premiere, o.finale, o.special, COALESCE(e.air_committed_at, 0)
		FROM episode e
		JOIN title t ON t.id = e.title_id AND t.kind = 'series'
		LEFT JOIN episode_metadata_observation o
			ON o.id = e.air_observation_id AND o.revision = e.air_observation_revision
			AND o.episode_id = e.id AND o.title_id = e.title_id
		WHERE ((e.air_precision = 'instant' AND e.air_utc >= ? AND e.air_utc < ?)
			OR (e.air_precision = 'date' AND e.air_source_date BETWEEN ? AND ?)
			OR e.air_precision = 'unknown')`
	args := []any{w.FromUTC, w.ToUTCExcl, w.FromDate, w.ToDate}
	if w.LibraryID != nil {
		query += ` AND EXISTS (SELECT 1 FROM library_title lt WHERE lt.library_id = ? AND lt.title_id = e.title_id)`
		args = append(args, *w.LibraryID)
	}
	if w.SlotID != nil {
		query += ` AND EXISTS (SELECT 1 FROM slot_episode se WHERE se.slot_id = ? AND se.episode_id = e.id AND se.title_id = e.title_id)`
		args = append(args, *w.SlotID)
	}
	query += ` ORDER BY e.title_id, e.season, e.number, e.id`
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("series calendar: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []EverydayEvent
	for rows.Next() {
		var ev EverydayEvent
		var utc sql.NullInt64
		var premiere, finale, special sql.NullInt64
		if err := rows.Scan(&ev.EpisodeID, &ev.TitleID, &ev.TitleName, &ev.Season, &ev.Number,
			&ev.Precision, &ev.SourceDate, &utc, &ev.SourceZone, &premiere, &finale, &special, &ev.CommittedAt); err != nil {
			return nil, err
		}
		ev.Kind = "series"
		if w.SlotID != nil {
			ev.SlotID = *w.SlotID
		}
		if utc.Valid {
			v := utc.Int64
			ev.UTCSeconds = &v
		}
		ev.Premiere = nullBoolPtr(premiere)
		ev.Finale = nullBoolPtr(finale)
		ev.Special = nullBoolPtr(special)
		out = append(out, ev)
	}
	return out, rows.Err()
}

func nullBoolPtr(v sql.NullInt64) *bool {
	if !v.Valid {
		return nil
	}
	b := v.Int64 != 0
	return &b
}

// CalendarQuery selects one bounded civil window of series airings.
// View week allows 1-7 days, agenda 1-31. State all|desired|remaining
// (empty = all) and Precision scheduled|unknown (empty = scheduled)
// reach the same SQL as the counts: no post-page filtering.
type CalendarQuery struct {
	View        string
	StartDate   string
	Days        int
	Zone        string
	LibraryID   int64
	SlotKey     string
	TitleID     int64
	State       string
	Precision   string
	Limit       int
	Cursor      string
	EvaluatedAt int64
}

// CalendarInterval is the civil window resolved in Zone. StartUTC and
// EndUTCExcl come from civil midnights (AddDate), never start+days*24h.
// A nonexistent civil start day (skipped date-line day) yields an empty
// interval instead of shifting the date.
type CalendarInterval struct {
	StartDate        string
	EndDateExclusive string
	Zone             string
	StartUTC         int64
	EndUTCExcl       int64
}

// CalendarItem is one airing. Group timed carries a viewer-zone
// DisplayDay/DisplayTime from the real UTC instant; date_only keeps the
// source date unchanged with no time; unknown omits both and only ever
// appears in the separate unknown scope.
type CalendarItem struct {
	TitleID      int64
	TitleName    string
	SlotID       int64
	EpisodeID    int64
	RowRevision  int64
	Season       int
	Number       int
	Name         *string
	Air          Air
	DisplayDay   string
	DisplayTime  string
	DisplayZone  string
	Group        string // timed | date_only | unknown
	Desired      bool
	Available    bool
	Remaining    bool
	State        string
	HeaderDenied bool
}

// CalendarPage is one keyset page plus exact totals in the same snapshot.
type CalendarPage struct {
	Items        []CalendarItem
	Total        int64
	UnknownTotal int64
	Interval     CalendarInterval
	EvaluatedAt  int64
	NextCursor   string
}

type calendarNorm struct {
	view, startDate, zone, slotKey, state, precision string
	days                                             int
	libraryID, titleID                               int64
	limit                                            int
	cursor                                           string
	evaluatedAt                                      int64
	interval                                         CalendarInterval
}

const (
	calendarDefaultLimit = 50
	calendarMaxLimit     = 500
)

func (in CalendarQuery) normalize() (calendarNorm, error) {
	q := calendarNorm{view: in.View, startDate: in.StartDate, zone: in.Zone,
		slotKey: in.SlotKey, state: in.State, precision: in.Precision,
		days: in.Days, libraryID: in.LibraryID, titleID: in.TitleID,
		limit: in.Limit, cursor: in.Cursor, evaluatedAt: in.EvaluatedAt}
	if q.view == "" {
		q.view = "agenda"
	}
	if q.view != "week" && q.view != "agenda" {
		return q, invalid("view", "must be week or agenda")
	}
	maxDays := 31
	if q.view == "week" {
		maxDays = 7
	}
	if q.days == 0 {
		q.days = maxDays
	}
	if q.days < 1 || q.days > maxDays {
		return q, invalid("days", fmt.Sprintf("must be 1-%d for %s view", maxDays, q.view))
	}
	if q.state == "" {
		q.state = "all"
	}
	if q.state != "all" && q.state != "desired" && q.state != "remaining" {
		return q, invalid("state", "must be all, desired or remaining")
	}
	if q.precision == "" {
		q.precision = "scheduled"
	}
	if q.precision != "scheduled" && q.precision != "unknown" {
		return q, invalid("precision", "must be scheduled or unknown")
	}
	if q.libraryID < 0 || q.titleID < 0 {
		return q, invalid("scope", "must not be negative")
	}
	if len(q.slotKey) > 32 {
		return q, invalid("slotKey", "must be at most 32 characters")
	}
	if q.limit == 0 {
		q.limit = calendarDefaultLimit
	}
	if q.limit < 1 || q.limit > calendarMaxLimit {
		return q, invalid("limit", fmt.Sprintf("must be 1-%d", calendarMaxLimit))
	}
	if q.evaluatedAt < 0 {
		return q, invalid("evaluatedAt", "must not be negative")
	}
	if q.evaluatedAt == 0 {
		q.evaluatedAt = time.Now().Unix()
	}
	if q.zone == "" {
		q.zone = "UTC"
	}
	loc, err := time.LoadLocation(q.zone)
	if err != nil && q.zone != "UTC" {
		return q, invalid("zone", "unknown zone")
	}
	if loc == nil {
		loc = time.UTC
	}
	start, err := time.ParseInLocation("2006-01-02", q.startDate, loc)
	if err != nil {
		return q, invalid("startDate", "must be a civil date")
	}
	end := start.AddDate(0, 0, q.days)
	q.interval = CalendarInterval{
		StartDate: q.startDate, EndDateExclusive: end.Format("2006-01-02"),
		Zone: q.zone, StartUTC: start.Unix(), EndUTCExcl: end.Unix(),
	}
	if start.Format("2006-01-02") != q.startDate {
		q.interval.EndUTCExcl = q.interval.StartUTC
	}
	return q, nil
}

type calendarCursor struct {
	V           int    `json:"v"`
	Fingerprint string `json:"fp"`
	Day         string `json:"day"`
	GroupRank   int    `json:"grp"`
	UTC         int64  `json:"utc"`
	TitleID     int64  `json:"titleId"`
	SlotID      int64  `json:"slotId"`
	EpisodeID   int64  `json:"episodeId"`
}

func seriesCalendarFingerprint(q calendarNorm) string {
	b, _ := json.Marshal([]any{q.view, q.startDate, q.days, q.zone, q.libraryID, q.slotKey,
		q.titleID, q.state, q.precision, q.limit, q.evaluatedAt})
	return fmt.Sprintf("%x", b)
}

func encodeCalendarCursor(c calendarCursor) string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeCalendarCursor(token string) (calendarCursor, error) {
	if len(token) > 8192 {
		return calendarCursor{}, invalid("cursor", "invalid")
	}
	b, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(b) == 0 || b[0] != '{' {
		return calendarCursor{}, invalid("cursor", "invalid")
	}
	var out calendarCursor
	if err := json.Unmarshal(b, &out); err != nil || out.V != 1 {
		return calendarCursor{}, invalid("cursor", "invalid")
	}
	return out, nil
}

func calendarGroupRank(group string) int {
	if group == "timed" {
		return 0
	}
	if group == "date_only" {
		return 1
	}
	return 2
}

// SeriesCalendar reads one bounded civil window in the caller's
// transaction. It performs no writes: membership, counts and the page
// all come from indexed episode/slot/projection facts in this snapshot.
func (l *Library) SeriesCalendar(ctx context.Context, tx *sql.Tx, query CalendarQuery) (CalendarPage, error) {
	q, err := query.normalize()
	if err != nil {
		return CalendarPage{}, err
	}
	loc, _ := time.LoadLocation(q.zone)
	if loc == nil {
		loc = time.UTC
	}
	fp := seriesCalendarFingerprint(q)
	var seek *calendarCursor
	if q.cursor != "" {
		c, derr := decodeCalendarCursor(q.cursor)
		if derr != nil {
			return CalendarPage{}, derr
		}
		if c.Fingerprint != fp {
			return CalendarPage{}, invalid("cursor", "stale")
		}
		seek = &c
	}
	where := `FROM episode e
		JOIN title t ON t.id = e.title_id AND t.kind = 'series'
		JOIN slot_episode se ON se.episode_id = e.id AND se.title_id = e.title_id
		JOIN slot s ON s.id = se.slot_id AND s.title_id = e.title_id
		LEFT JOIN series_wanted_projection w ON w.episode_id = e.id AND w.title_id = e.title_id AND w.slot_id = se.slot_id
		WHERE 1=1`
	args := []any{}
	add := func(cond string, vals ...any) {
		where += cond
		args = append(args, vals...)
	}
	if q.titleID > 0 {
		add(` AND e.title_id = ?`, q.titleID)
	}
	if q.slotKey != "" {
		add(` AND s.slot_key = ?`, q.slotKey)
	}
	if q.libraryID > 0 {
		add(` AND EXISTS (SELECT 1 FROM library_title lt WHERE lt.library_id = ? AND lt.title_id = e.title_id)`, q.libraryID)
	}
	switch q.state {
	case "desired":
		add(` AND COALESCE(w.desired, se.monitored) = 1`)
	case "remaining":
		add(` AND COALESCE(w.remaining, 0) = 1`)
	}
	scheduledCond := `((e.air_precision = 'instant' AND e.air_utc >= ? AND e.air_utc < ?)
		OR (e.air_precision = 'date' AND e.air_source_date >= ? AND e.air_source_date < ?))`
	unknownCond := `e.air_precision = 'unknown'`
	var total, unknownTotal int64
	if err := tx.QueryRowContext(ctx, `SELECT count(*) `+where+` AND `+scheduledCond,
		append(append([]any{}, args...), q.interval.StartUTC, q.interval.EndUTCExcl, q.interval.StartDate, q.interval.EndDateExclusive)...).Scan(&total); err != nil {
		return CalendarPage{}, err
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) `+where+` AND `+unknownCond,
		[]any(args)...).Scan(&unknownTotal); err != nil {
		return CalendarPage{}, err
	}
	cond := scheduledCond
	condArgs := []any{q.interval.StartUTC, q.interval.EndUTCExcl, q.interval.StartDate, q.interval.EndDateExclusive}
	if q.precision == "unknown" {
		cond = unknownCond
		condArgs = nil
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT e.id, e.title_id, t.name, se.slot_id, e.season, e.number,
			e.air_precision, e.air_source_date, e.air_utc, e.air_source_zone,
			se.monitored, se.state,
			COALESCE(w.row_revision, 0), COALESCE(w.desired, se.monitored), COALESCE(w.available, 0), COALESCE(w.remaining, 0),
			COALESCE(w.state, '')
		`+where+` AND `+cond+` ORDER BY e.title_id, se.slot_id, e.id`,
		append(append([]any{}, args...), condArgs...)...)
	if err != nil {
		return CalendarPage{}, err
	}
	defer func() { _ = rows.Close() }()
	items := []CalendarItem{}
	for rows.Next() {
		var it CalendarItem
		var utc sql.NullInt64
		var date, zoneCol sql.NullString
		var monitored, desired, available, remaining int64
		var slotState, projState string
		if err := rows.Scan(&it.EpisodeID, &it.TitleID, &it.TitleName, &it.SlotID, &it.Season, &it.Number,
			&it.Air.Precision, &date, &utc, &zoneCol, &monitored, &slotState,
			&it.RowRevision, &desired, &available, &remaining, &projState); err != nil {
			return CalendarPage{}, err
		}
		setAirScalars(&it.Air, utc, date, zoneCol)
		it.Desired = desired == 1
		it.Available = available == 1
		it.Remaining = remaining == 1
		it.State = projState
		if it.State == "" {
			it.State = wantedState(WantedRow{Desired: it.Desired, Available: it.Available}, slotState, false)
		}
		switch it.Air.Precision {
		case AirInstant:
			it.Group = "timed"
			if utc.Valid {
				atLoc := time.Unix(utc.Int64, 0).In(loc)
				it.DisplayDay = atLoc.Format("2006-01-02")
				it.DisplayTime = atLoc.Format("15:04")
			}
			it.DisplayZone = q.zone
		case AirDate:
			it.Group = "date_only"
			it.DisplayDay = it.Air.SourceDate
			it.DisplayZone = it.Air.SourceZone
		default:
			it.Group = "unknown"
			it.DisplayZone = q.zone
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return CalendarPage{}, err
	}
	if err := calendarGateNames(ctx, tx, q, &items); err != nil {
		return CalendarPage{}, err
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.DisplayDay != b.DisplayDay {
			return a.DisplayDay < b.DisplayDay
		}
		if calendarGroupRank(a.Group) != calendarGroupRank(b.Group) {
			return calendarGroupRank(a.Group) < calendarGroupRank(b.Group)
		}
		if a.Air.SourceUTC != b.Air.SourceUTC {
			return a.Air.SourceUTC < b.Air.SourceUTC
		}
		if a.TitleID != b.TitleID {
			return a.TitleID < b.TitleID
		}
		if a.SlotID != b.SlotID {
			return a.SlotID < b.SlotID
		}
		return a.EpisodeID < b.EpisodeID
	})
	if seek != nil {
		kept := items[:0]
		for _, it := range items {
			if calendarAfter(it, *seek) {
				kept = append(kept, it)
			}
		}
		items = kept
	}
	page := CalendarPage{Items: []CalendarItem{}, UnknownTotal: unknownTotal, Interval: q.interval, EvaluatedAt: q.evaluatedAt}
	if q.precision == "unknown" {
		page.Total = unknownTotal
	} else {
		page.Total = total
	}
	if len(items) > q.limit {
		last := items[q.limit-1]
		page.Items = items[:q.limit]
		page.NextCursor = encodeCalendarCursor(calendarCursor{
			V: 1, Fingerprint: fp, Day: last.DisplayDay, GroupRank: calendarGroupRank(last.Group),
			UTC: last.Air.SourceUTC, TitleID: last.TitleID, SlotID: last.SlotID, EpisodeID: last.EpisodeID,
		})
	} else {
		page.Items = items
	}
	if page.Items == nil {
		page.Items = []CalendarItem{}
	}
	return page, nil
}

func calendarAfter(it CalendarItem, c calendarCursor) bool {
	if it.DisplayDay != c.Day {
		return it.DisplayDay > c.Day
	}
	if calendarGroupRank(it.Group) != c.GroupRank {
		return calendarGroupRank(it.Group) > c.GroupRank
	}
	if it.Air.SourceUTC != c.UTC {
		return it.Air.SourceUTC > c.UTC
	}
	if it.TitleID != c.TitleID {
		return it.TitleID > c.TitleID
	}
	if it.SlotID != c.SlotID {
		return it.SlotID > c.SlotID
	}
	return it.EpisodeID > c.EpisodeID
}

func calendarGateNames(ctx context.Context, tx *sql.Tx, q calendarNorm, items *[]CalendarItem) error {
	deniedByTitle := map[int64]bool{}
	providerByTitle := map[int64]string{}
	for _, it := range *items {
		if _, ok := deniedByTitle[it.TitleID]; ok {
			continue
		}
		denied, err := titleHeaderDenied(ctx, tx, it.TitleID, q.evaluatedAt)
		if err != nil {
			return err
		}
		provider, _, _, _, err := seriesSourceGate(ctx, tx, it.TitleID, q.evaluatedAt)
		if err != nil {
			return err
		}
		deniedByTitle[it.TitleID] = denied
		providerByTitle[it.TitleID] = provider
	}
	namesByTitle := map[int64]map[int64]EpisodeObservation{}
	for titleID, denied := range deniedByTitle {
		if denied {
			continue
		}
		names, err := seriesEpisodeNames(ctx, tx, titleID, providerByTitle[titleID], false)
		if err != nil {
			return err
		}
		namesByTitle[titleID] = names
	}
	for i := range *items {
		it := &(*items)[i]
		if deniedByTitle[it.TitleID] {
			it.HeaderDenied = true
			it.Air = Air{Precision: "unknown"}
			it.DisplayTime = ""
			it.Name = nil
		} else if obs, ok := namesByTitle[it.TitleID][it.EpisodeID]; ok {
			it.Name = obs.Name
		}
	}
	return nil
}
