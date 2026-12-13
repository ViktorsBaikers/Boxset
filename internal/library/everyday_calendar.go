package library

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// EverydayCalendarQuery is one bounded aggregate agenda window. From/To are
// inclusive civil dates (at most 93 days); instants fall inside the selected
// zone's civil span, dates stay date-only, unknowns never gain a date.
type EverydayCalendarQuery struct {
	From      string
	To        string
	Zone      string
	Kind      string // "", "all", "movie" or "series"
	LibraryID *int64
	SlotID    *int64
	Limit     int
	Cursor    string
}

// EverydayEvent is one authorized agenda member. Precision is the source
// precision: instant carries UTCSeconds, date carries SourceDate, unknown
// carries neither. CivilDate is the event's date in the selected zone for
// dated events and empty for unknowns.
type EverydayEvent struct {
	Kind         string `json:"kind"`
	TitleID      int64  `json:"titleId"`
	TitleName    string `json:"titleName"`
	SlotID       int64  `json:"slotId,omitempty"`
	EpisodeID    int64  `json:"episodeId,omitempty"`
	Season       int    `json:"season,omitempty"`
	Number       int    `json:"number,omitempty"`
	ReleaseType  string `json:"releaseType,omitempty"`
	Precision    string `json:"precision"`
	SourceDate   string `json:"sourceDate,omitempty"`
	UTCSeconds   *int64 `json:"utcSeconds,omitempty"`
	SourceZone   string `json:"sourceZone,omitempty"`
	CivilDate    string `json:"civilDate,omitempty"`
	Premiere     *bool  `json:"premiere,omitempty"`
	Finale       *bool  `json:"finale,omitempty"`
	Special      *bool  `json:"special,omitempty"`
	PremiereFact string `json:"premiereFact,omitempty"`
	FinaleFact   string `json:"finaleFact,omitempty"`
	PresenceFact string `json:"presenceFact,omitempty"`
	StatusFact   string `json:"statusFact,omitempty"`
	CommittedAt  int64  `json:"committedAt,omitempty"`
}

// EverydayCalendarPage is one bounded page plus the window totals. Total
// counts dated events; UnknownTotal counts precision-unknown events, which
// page after every dated event and never count as released.
type EverydayCalendarPage struct {
	Events       []EverydayEvent  `json:"events"`
	Total        int64            `json:"total"`
	UnknownTotal int64            `json:"unknownTotal"`
	DayCounts    map[string]int64 `json:"dayCounts"`
	NextCursor   string           `json:"nextCursor,omitempty"`
	Zone         string           `json:"zone"`
	From         string           `json:"from"`
	To           string           `json:"to"`
}

type everydayCursor struct {
	V     int    `json:"v"`
	FP    string `json:"fp"`
	Sort  int64  `json:"s"`
	Kind  string `json:"k"`
	Title int64  `json:"t"`
	Sub   string `json:"u"`
}

func calendarFingerprint(q EverydayCalendarQuery) string {
	lib, slot := int64(0), int64(0)
	if q.LibraryID != nil {
		lib = *q.LibraryID
	}
	if q.SlotID != nil {
		slot = *q.SlotID
	}
	sum := sha256.Sum256([]byte(strings.Join([]string{q.From, q.To, q.Zone, q.Kind,
		fmt.Sprint(lib), fmt.Sprint(slot)}, "\x00")))
	return hex.EncodeToString(sum[:])
}

func eventSubKey(ev EverydayEvent) string {
	if ev.Kind == "movie" {
		return ev.ReleaseType
	}
	return fmt.Sprint(ev.EpisodeID)
}

func eventSortInstant(ev EverydayEvent, loc *time.Location) int64 {
	switch ev.Precision {
	case "instant":
		if ev.UTCSeconds != nil {
			return *ev.UTCSeconds
		}
	case "date":
		if d, err := time.ParseInLocation("2006-01-02", ev.SourceDate, loc); err == nil {
			return d.Unix()
		}
	}
	return math.MaxInt64
}

func eventCivilDate(ev EverydayEvent, loc *time.Location) string {
	switch ev.Precision {
	case "instant":
		if ev.UTCSeconds != nil {
			return time.Unix(*ev.UTCSeconds, 0).In(loc).Format("2006-01-02")
		}
	case "date":
		return ev.SourceDate
	}
	return ""
}

// factLabel renders one stored movie classification fact JSON as a stable
// label: known_true, known_false, or its raw state (unknown, conflict,
// unobserved).
func factLabel(raw string) string {
	if raw == "" {
		return ""
	}
	var f struct {
		State string          `json:"state"`
		Value json.RawMessage `json:"value"`
	}
	if err := json.Unmarshal([]byte(raw), &f); err != nil {
		return "unknown"
	}
	if f.State == "known" {
		if string(f.Value) == "true" {
			return "known_true"
		}
		if string(f.Value) == "false" {
			return "known_false"
		}
		return "known"
	}
	if f.State == "" {
		return "unknown"
	}
	return f.State
}

func readMovieCalendarEvents(ctx context.Context, tx *sql.Tx, w SeriesCalendarWindow) ([]EverydayEvent, error) {
	query := `
		SELECT m.title_id, t.name, m.release_type, m.precision, COALESCE(m.source_date, ''),
			m.utc_seconds, m.presence_fact, COALESCE(m.status_fact, ''),
			COALESCE(m.premiere_fact, ''), COALESCE(m.finale_fact, ''), m.committed_at,
			COALESCE((SELECT s.id FROM slot s WHERE s.title_id = m.title_id AND s.is_primary = 1), 0)
		FROM metadata_movie_release_event m
		JOIN title t ON t.id = m.title_id AND t.kind = 'movie'
		WHERE ((m.precision = 'instant' AND m.utc_seconds >= ? AND m.utc_seconds < ?)
			OR (m.precision = 'date' AND m.source_date BETWEEN ? AND ?)
			OR m.precision = 'unknown')`
	args := []any{w.FromUTC, w.ToUTCExcl, w.FromDate, w.ToDate}
	if w.LibraryID != nil {
		query += ` AND EXISTS (SELECT 1 FROM library_title lt WHERE lt.library_id = ? AND lt.title_id = m.title_id)`
		args = append(args, *w.LibraryID)
	}
	if w.SlotID != nil {
		query += ` AND EXISTS (SELECT 1 FROM slot s WHERE s.id = ? AND s.title_id = m.title_id)`
		args = append(args, *w.SlotID)
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("movie calendar: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []EverydayEvent
	for rows.Next() {
		var ev EverydayEvent
		var utc sql.NullInt64
		var presence, status, premiere, finale string
		if err := rows.Scan(&ev.TitleID, &ev.TitleName, &ev.ReleaseType, &ev.Precision, &ev.SourceDate,
			&utc, &presence, &status, &premiere, &finale, &ev.CommittedAt, &ev.SlotID); err != nil {
			return nil, err
		}
		ev.Kind = "movie"
		if utc.Valid {
			v := utc.Int64
			ev.UTCSeconds = &v
		}
		ev.PresenceFact = factLabel(presence)
		ev.StatusFact = factLabel(status)
		ev.PremiereFact = factLabel(premiere)
		ev.FinaleFact = factLabel(finale)
		out = append(out, ev)
	}
	return out, rows.Err()
}

// EverydayCalendar reads the bounded authorized aggregate agenda in the
// caller's transaction: movie release events and episode airings under one
// civil window, one stable order, keyset pages.
func (l *Library) EverydayCalendar(ctx context.Context, tx *sql.Tx, q EverydayCalendarQuery) (EverydayCalendarPage, error) {
	if err := ValidateZone(q.Zone); err != nil {
		return EverydayCalendarPage{}, err
	}
	loc, _ := time.LoadLocation(q.Zone)
	from, err := time.ParseInLocation("2006-01-02", q.From, loc)
	if err != nil {
		return EverydayCalendarPage{}, fmt.Errorf("%w: from date", ErrInvalidInput)
	}
	to, err := time.ParseInLocation("2006-01-02", q.To, loc)
	if err != nil {
		return EverydayCalendarPage{}, fmt.Errorf("%w: to date", ErrInvalidInput)
	}
	if to.Before(from) || to.Sub(from) > 92*24*time.Hour {
		return EverydayCalendarPage{}, fmt.Errorf("%w: calendar window exceeds 93 days", ErrInvalidInput)
	}
	kind := q.Kind
	if kind == "" {
		kind = "all"
	}
	if kind != "all" && kind != "movie" && kind != "series" {
		return EverydayCalendarPage{}, fmt.Errorf("%w: calendar kind", ErrInvalidInput)
	}
	limit := q.Limit
	if limit == 0 {
		limit = 50
	}
	if limit < 1 || limit > 500 {
		return EverydayCalendarPage{}, fmt.Errorf("%w: calendar limit", ErrInvalidInput)
	}
	fp := calendarFingerprint(q)
	var after *everydayCursor
	if q.Cursor != "" {
		raw, err := base64.RawURLEncoding.DecodeString(q.Cursor)
		if err != nil {
			return EverydayCalendarPage{}, fmt.Errorf("%w: calendar cursor", ErrInvalidInput)
		}
		var c everydayCursor
		if err := json.Unmarshal(raw, &c); err != nil || c.V != 1 || c.FP != fp {
			return EverydayCalendarPage{}, fmt.Errorf("%w: calendar cursor", ErrInvalidInput)
		}
		after = &c
	}
	w := SeriesCalendarWindow{
		FromDate: q.From, ToDate: q.To,
		FromUTC: from.Unix(), ToUTCExcl: to.AddDate(0, 0, 1).Unix(),
		LibraryID: q.LibraryID, SlotID: q.SlotID,
	}
	var events []EverydayEvent
	if kind == "all" || kind == "movie" {
		movies, err := readMovieCalendarEvents(ctx, tx, w)
		if err != nil {
			return EverydayCalendarPage{}, err
		}
		events = append(events, movies...)
	}
	if kind == "all" || kind == "series" {
		series, err := ReadSeriesCalendarEvents(ctx, tx, w)
		if err != nil {
			return EverydayCalendarPage{}, err
		}
		events = append(events, series...)
	}
	for i := range events {
		events[i].CivilDate = eventCivilDate(events[i], loc)
	}
	sort.SliceStable(events, func(a, b int) bool {
		ea, eb := events[a], events[b]
		sa, sb := eventSortInstant(ea, loc), eventSortInstant(eb, loc)
		if sa != sb {
			return sa < sb
		}
		if ea.Kind != eb.Kind {
			return ea.Kind < eb.Kind
		}
		if ea.TitleID != eb.TitleID {
			return ea.TitleID < eb.TitleID
		}
		return eventSubKey(ea) < eventSubKey(eb)
	})
	page := EverydayCalendarPage{
		Zone: q.Zone, From: q.From, To: q.To,
		DayCounts: map[string]int64{}, Events: []EverydayEvent{},
	}
	start := 0
	if after != nil {
		start = len(events)
		for i, ev := range events {
			s := eventSortInstant(ev, loc)
			past := s > after.Sort
			if s == after.Sort {
				if ev.Kind != after.Kind {
					past = ev.Kind > after.Kind
				} else if ev.TitleID != after.Title {
					past = ev.TitleID > after.Title
				} else {
					past = eventSubKey(ev) > after.Sub
				}
			}
			if past {
				start = i
				break
			}
		}
	}
	for _, ev := range events {
		if ev.Precision == "unknown" {
			page.UnknownTotal++
		} else {
			page.Total++
			page.DayCounts[ev.CivilDate]++
		}
	}
	end := start + limit
	if end > len(events) {
		end = len(events)
	}
	page.Events = append(page.Events, events[start:end]...)
	if end < len(events) {
		last := events[end-1]
		c := everydayCursor{V: 1, FP: fp, Sort: eventSortInstant(last, loc),
			Kind: last.Kind, Title: last.TitleID, Sub: eventSubKey(last)}
		raw, _ := json.Marshal(c)
		page.NextCursor = base64.RawURLEncoding.EncodeToString(raw)
	}
	return page, nil
}
