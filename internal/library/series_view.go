package library

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Selected-slot series detail reads over canonical facts. Both reads run in
// the caller's transaction: the Server is the only caller, and it authorizes
// before opening the snapshot. Provider-derived fields (source identity,
// episode names, air) are withheld whole when the title header denies at
// the captured boundary; local slot/Wanted facts stand regardless.

// SeriesDetailQuery selects one slot of one series. SlotID 0 selects the
// primary slot. EvaluatedAt 0 means now; EvaluationZone "" means UTC.
type SeriesDetailQuery struct {
	TitleID        int64
	SlotID         int64
	Season         *int
	Limit          int
	Cursor         string
	EvaluatedAt    int64
	EvaluationZone string
}

// SeriesSeason is one season's selected-slot counts.
type SeriesSeason struct {
	Season         int
	Total          int64
	Monitored      int64
	Available      int64
	Remaining      int64
	UnknownAir     int64
	ConflictingAir int64
}

// SeriesCastMember is one source-qualified cast fact. No cast fact is stored
// today, so reads return an empty list with CastKnown false; the shape is
// the projection a future admitted cast fact fills without a wire change.
type SeriesCastMember struct {
	Name       string
	Character  string
	Provider   string
	ProviderID string
}

// SeriesDetail is the detail read: identity, selected slot, source state,
// per-season counts, cast label and the slot's statistics at one boundary.
type SeriesDetail struct {
	TitleID           int64
	Name              string
	MetadataID        string
	SlotID            int64
	SlotLabel         string
	SlotProfile       string
	Primary           bool
	Provider          string
	ProviderID        string
	SourceState       string // current | denied | unavailable
	HeaderDenied      bool
	Partial           bool
	AuthorityRevision int64
	MappingRevision   int64
	Seasons           []SeriesSeason
	SlotStats         SeriesSlotStatistics
	Cast              []SeriesCastMember
	CastKnown         bool
}

// SeriesEpisodeRow is one episode of the selected slot. Name/Overview are
// nil when the source fact is absent or withheld; AirConflict marks an
// episode air that disagrees with its accepted observation.
type SeriesEpisodeRow struct {
	EpisodeID    int64
	RowRevision  int64
	Season       int
	Number       int
	Name         *string
	Overview     *string
	Air          Air
	Desired      bool
	Available    bool
	Remaining    bool
	State        string
	Reason       string
	Premiere     Fact[bool]
	Finale       Fact[bool]
	Special      Fact[bool]
	AirConflict  bool
	HeaderDenied bool
}

// EpisodePage is one keyset page of a series' episodes for one slot.
type EpisodePage struct {
	Items        []SeriesEpisodeRow
	Total        int64
	SlotID       int64
	NextCursor   string
	HeaderDenied bool
}

const (
	seriesDetailDefaultLimit = 50
	seriesDetailMaxLimit     = 500
)

type seriesDetailNorm struct {
	titleID, slotID int64
	season          *int
	limit           int
	cursor          string
	evaluatedAt     int64
	zone            string
}

func (in SeriesDetailQuery) normalize() (seriesDetailNorm, error) {
	q := seriesDetailNorm{titleID: in.TitleID, slotID: in.SlotID, season: in.Season,
		limit: in.Limit, cursor: in.Cursor, evaluatedAt: in.EvaluatedAt, zone: in.EvaluationZone}
	if q.titleID < 1 {
		return q, invalid("title", "must be positive")
	}
	if q.slotID < 0 {
		return q, invalid("slot", "must not be negative")
	}
	if q.season != nil && (*q.season < 0 || *q.season > maxSeason) {
		return q, invalid("season", "out of range")
	}
	if q.limit == 0 {
		q.limit = seriesDetailDefaultLimit
	}
	if q.limit < 1 || q.limit > seriesDetailMaxLimit {
		return q, invalid("limit", fmt.Sprintf("must be 1-%d", seriesDetailMaxLimit))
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
	if _, err := time.LoadLocation(q.zone); err != nil && q.zone != "UTC" {
		return q, invalid("evaluationZone", "unknown zone")
	}
	return q, nil
}

// resolveSeriesSlot binds the query to one series title and one of its
// slots (0 = primary), returning the slot facts.
func resolveSeriesSlot(ctx context.Context, tx *sql.Tx, q seriesDetailNorm) (detailSeriesSlot, error) {
	var slot detailSeriesSlot
	var kind string
	err := tx.QueryRowContext(ctx, `SELECT name, metadata_id, kind FROM title WHERE id = ?`, q.titleID).
		Scan(&slot.name, &slot.metadataID, &kind)
	if err != nil {
		return slot, notFound(err, "series title")
	}
	if kind != kindSeries {
		return slot, notFound(errors.New("title is not a series"), "series title")
	}
	slot.titleID = q.titleID
	if q.slotID == 0 {
		err = tx.QueryRowContext(ctx, `SELECT id, label, profile, is_primary FROM slot WHERE title_id = ? AND is_primary = 1`, q.titleID).
			Scan(&slot.slotID, &slot.label, &slot.profile, &slot.primary)
	} else {
		err = tx.QueryRowContext(ctx, `SELECT id, label, profile, is_primary FROM slot WHERE id = ? AND title_id = ?`, q.slotID, q.titleID).
			Scan(&slot.slotID, &slot.label, &slot.profile, &slot.primary)
	}
	if err != nil {
		return slot, invalid("slot", "does not belong to this series")
	}
	return slot, nil
}

type detailSeriesSlot struct {
	titleID    int64
	name       string
	metadataID string
	slotID     int64
	label      string
	profile    string
	primary    int64
}

// seriesSourceGate folds the selected provider link header: denied when no
// current link grants the source fact at the boundary.
func seriesSourceGate(ctx context.Context, tx *sql.Tx, titleID, evaluatedAt int64) (provider, providerID, state string, denied bool, err error) {
	var selProvider, selOrder sql.NullString
	var authorityRevision int64
	err = tx.QueryRowContext(ctx, `SELECT revision, selected_provider, selected_order FROM series_authority WHERE title_id = ?`, titleID).
		Scan(&authorityRevision, &selProvider, &selOrder)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", "unavailable", true, nil
	}
	if err != nil {
		return "", "", "", false, err
	}
	if !selProvider.Valid || selProvider.String == "" {
		return "", "", "unavailable", true, nil
	}
	provider = selProvider.String
	var eligibility, origin string
	var expires sql.NullInt64
	linkErr := tx.QueryRowContext(ctx, `SELECT provider_id, eligibility, origin, expires_at FROM series_provider_link
		WHERE title_id = ? AND provider = ? ORDER BY id LIMIT 1`, titleID, provider).
		Scan(&providerID, &eligibility, &origin, &expires)
	if errors.Is(linkErr, sql.ErrNoRows) {
		return provider, "", "unavailable", true, nil
	}
	if linkErr != nil {
		return "", "", "", false, linkErr
	}
	if headerDenied(eligibility, origin, expires, evaluatedAt) {
		return provider, "", "denied", true, nil
	}
	return provider, providerID, "current", false, nil
}

// titleHeaderDenied reports the title-level facet denial (any link denies).
func titleHeaderDenied(ctx context.Context, tx *sql.Tx, titleID, evaluatedAt int64) (bool, error) {
	gate := headerGate{denied: map[int64]bool{}}
	return readTitleHeaderGate(ctx, tx, titleID, evaluatedAt, &gate)
}

// seriesEpisodeNames maps canonical episode ids to their source names from
// the active series observation, joined through verified provider links of
// the selected provider. Empty when the header denies.
func seriesEpisodeNames(ctx context.Context, tx *sql.Tx, titleID int64, provider string, denied bool) (map[int64]EpisodeObservation, error) {
	out := map[int64]EpisodeObservation{}
	if denied || provider == "" {
		return out, nil
	}
	var payload []byte
	err := tx.QueryRowContext(ctx, `
		SELECT o.payload FROM series_metadata_active a
		JOIN series_metadata_observation o ON o.id = a.observation_id AND o.revision = a.observation_revision AND o.title_id = a.title_id
		WHERE a.title_id = ?`, titleID).Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	var obs CatalogueObservation
	if err := json.Unmarshal(payload, &obs); err != nil {
		return out, fmt.Errorf("%w: stored metadata payload", ErrSeriesPayload)
	}
	byProvider := map[string]EpisodeObservation{}
	for _, e := range obs.Episodes {
		byProvider[e.ProviderID] = e
	}
	rows, err := tx.QueryContext(ctx, `SELECT episode_id, provider_id FROM episode_provider_link
		WHERE title_id = ? AND provider = ?`, titleID, provider)
	if err != nil {
		return out, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var epID int64
		var pid string
		if err := rows.Scan(&epID, &pid); err != nil {
			return out, err
		}
		if e, ok := byProvider[pid]; ok {
			out[epID] = e
		}
	}
	return out, rows.Err()
}

// SeriesDetail reads the selected-slot detail in the caller's transaction.
func (l *Library) SeriesDetail(ctx context.Context, tx *sql.Tx, query SeriesDetailQuery) (SeriesDetail, error) {
	q, err := query.normalize()
	if err != nil {
		return SeriesDetail{}, err
	}
	slot, err := resolveSeriesSlot(ctx, tx, q)
	if err != nil {
		return SeriesDetail{}, err
	}
	provider, providerID, sourceState, _, err := seriesSourceGate(ctx, tx, q.titleID, q.evaluatedAt)
	if err != nil {
		return SeriesDetail{}, err
	}
	denied, err := titleHeaderDenied(ctx, tx, q.titleID, q.evaluatedAt)
	if err != nil {
		return SeriesDetail{}, err
	}
	mapping, err := scopeMappingRevision(ctx, tx, q.titleID)
	if err != nil {
		return SeriesDetail{}, err
	}
	var authorityRevision int64
	_ = tx.QueryRowContext(ctx, `SELECT revision FROM series_authority WHERE title_id = ?`, q.titleID).Scan(&authorityRevision)
	stats, err := slotStatisticsOne(ctx, tx, q.titleID, slot.slotID, mapping, nil, q.evaluatedAt, q.zone)
	if err != nil {
		return SeriesDetail{}, err
	}
	seasons, err := seriesSeasonCounts(ctx, tx, q.titleID, slot.slotID)
	if err != nil {
		return SeriesDetail{}, err
	}
	out := SeriesDetail{
		TitleID: q.titleID, Name: slot.name, MetadataID: slot.metadataID,
		SlotID: slot.slotID, SlotLabel: slot.label, SlotProfile: slot.profile, Primary: slot.primary == 1,
		Provider: provider, ProviderID: providerID, SourceState: sourceState,
		HeaderDenied: denied, AuthorityRevision: authorityRevision, MappingRevision: mapping,
		Seasons: seasons, SlotStats: stats,
		Cast: []SeriesCastMember{}, CastKnown: false,
	}
	if denied || sourceState == "denied" {
		out.ProviderID = ""
		out.Partial = true
	}
	if stats.ConflictingAirEpisodes > 0 {
		out.Partial = true
	}
	return out, nil
}

func seriesSeasonCounts(ctx context.Context, tx *sql.Tx, titleID, slotID int64) ([]SeriesSeason, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT e.season, count(*),
			COALESCE(sum(se.monitored), 0),
			COALESCE(sum(w.available), 0),
			COALESCE(sum(w.remaining), 0),
			COALESCE(sum(CASE WHEN e.air_precision = 'unknown' THEN 1 ELSE 0 END), 0),
			COALESCE(sum(CASE WHEN o.id IS NOT NULL AND (
				o.air_precision <> e.air_precision
				OR (e.air_precision = 'instant' AND o.air_utc_seconds IS NOT e.air_utc)
				OR (e.air_precision = 'date' AND o.air_source_date IS NOT e.air_source_date)
			) THEN 1 ELSE 0 END), 0)
		FROM episode e
		JOIN slot_episode se ON se.episode_id = e.id AND se.title_id = e.title_id AND se.slot_id = ?
		LEFT JOIN series_wanted_projection w ON w.episode_id = e.id AND w.title_id = e.title_id AND w.slot_id = ?
		LEFT JOIN episode_metadata_active a ON a.episode_id = e.id AND a.title_id = e.title_id
		LEFT JOIN episode_metadata_observation o ON o.id = a.observation_id AND o.revision = a.observation_revision
		WHERE e.title_id = ?
		GROUP BY e.season ORDER BY e.season`, slotID, slotID, titleID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	seasons := []SeriesSeason{}
	for rows.Next() {
		var s SeriesSeason
		if err := rows.Scan(&s.Season, &s.Total, &s.Monitored, &s.Available, &s.Remaining, &s.UnknownAir, &s.ConflictingAir); err != nil {
			return nil, err
		}
		seasons = append(seasons, s)
	}
	return seasons, rows.Err()
}

type seriesEpisodeCursor struct {
	V           int    `json:"v"`
	TitleID     int64  `json:"titleId"`
	SlotID      int64  `json:"slotId"`
	Season      int    `json:"season"`
	EvaluatedAt int64  `json:"evaluatedAt"`
	Zone        string `json:"zone"`
	LastID      int64  `json:"lastId"`
}

func encodeSeriesEpisodeCursor(c seriesEpisodeCursor) string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeSeriesEpisodeCursor(token string) (seriesEpisodeCursor, error) {
	if len(token) > 8192 {
		return seriesEpisodeCursor{}, invalid("cursor", "invalid")
	}
	b, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(b) == 0 || b[0] != '{' {
		return seriesEpisodeCursor{}, invalid("cursor", "invalid")
	}
	var out seriesEpisodeCursor
	if err := json.Unmarshal(b, &out); err != nil || out.V != 1 {
		return seriesEpisodeCursor{}, invalid("cursor", "invalid")
	}
	return out, nil
}

func cursorSeason(s *int) int {
	if s == nil {
		return -1
	}
	return *s
}

// SeriesEpisodes reads one keyset page of the selected slot's episodes in
// the caller's transaction.
func (l *Library) SeriesEpisodes(ctx context.Context, tx *sql.Tx, query SeriesDetailQuery) (EpisodePage, error) {
	q, err := query.normalize()
	if err != nil {
		return EpisodePage{}, err
	}
	slot, err := resolveSeriesSlot(ctx, tx, q)
	if err != nil {
		return EpisodePage{}, err
	}
	provider, _, sourceState, _, err := seriesSourceGate(ctx, tx, q.titleID, q.evaluatedAt)
	if err != nil {
		return EpisodePage{}, err
	}
	denied, err := titleHeaderDenied(ctx, tx, q.titleID, q.evaluatedAt)
	if err != nil {
		return EpisodePage{}, err
	}
	namesDenied := denied || sourceState == "denied"
	names, err := seriesEpisodeNames(ctx, tx, q.titleID, provider, namesDenied)
	if err != nil {
		return EpisodePage{}, err
	}
	var afterID int64
	if q.cursor != "" {
		c, derr := decodeSeriesEpisodeCursor(q.cursor)
		if derr != nil {
			return EpisodePage{}, derr
		}
		if c.TitleID != q.titleID || c.SlotID != slot.slotID || c.Season != cursorSeason(q.season) ||
			c.EvaluatedAt != q.evaluatedAt || c.Zone != q.zone {
			return EpisodePage{}, invalid("cursor", "stale")
		}
		afterID = c.LastID
	}
	seasonArg := int64(-1)
	if q.season != nil {
		seasonArg = int64(*q.season)
	}
	var total int64
	if err := tx.QueryRowContext(ctx, `
		SELECT count(*) FROM episode e
		JOIN slot_episode se ON se.episode_id = e.id AND se.title_id = e.title_id AND se.slot_id = ?
		WHERE e.title_id = ? AND (?3 = -1 OR e.season = ?3)`, slot.slotID, q.titleID, seasonArg).Scan(&total); err != nil {
		return EpisodePage{}, err
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT e.id, e.season, e.number, e.air_precision, e.air_source_date, e.air_utc, e.air_source_zone,
			se.monitored, se.state,
			COALESCE(w.row_revision, 0), COALESCE(w.desired, se.monitored), COALESCE(w.available, 0), COALESCE(w.remaining, 0),
			COALESCE(w.state, ''), COALESCE(w.reason, ''),
			o.id, o.air_precision, o.air_source_date, o.air_utc_seconds, o.air_source_zone, o.premiere, o.finale, o.special,
			o.eligibility, o.origin, o.expires_at
		FROM episode e
		JOIN slot_episode se ON se.episode_id = e.id AND se.title_id = e.title_id AND se.slot_id = ?
		LEFT JOIN series_wanted_projection w ON w.episode_id = e.id AND w.title_id = e.title_id AND w.slot_id = ?
		LEFT JOIN episode_metadata_active a ON a.episode_id = e.id AND a.title_id = e.title_id
		LEFT JOIN episode_metadata_observation o ON o.id = a.observation_id AND o.revision = a.observation_revision
		WHERE e.title_id = ? AND (?4 = -1 OR e.season = ?4) AND e.id > ?
		ORDER BY e.id LIMIT ?`, slot.slotID, slot.slotID, q.titleID, seasonArg, afterID, q.limit+1)
	if err != nil {
		return EpisodePage{}, err
	}
	defer func() { _ = rows.Close() }()
	items := []SeriesEpisodeRow{}
	for rows.Next() {
		var r SeriesEpisodeRow
		var monitored int64
		var utc, oUTC sql.NullInt64
		var date, zoneCol sql.NullString
		var oID sql.NullInt64
		var oPrec, oDate, oZone sql.NullString
		var premiere, finale, special sql.NullInt64
		var oElig, oOrigin sql.NullString
		var oExpires sql.NullInt64
		var desired, available, remaining int64
		var slotState string
		if err := rows.Scan(&r.EpisodeID, &r.Season, &r.Number, &r.Air.Precision, &date, &utc, &zoneCol,
			&monitored, &slotState, &r.RowRevision, &desired, &available, &remaining, &r.State, &r.Reason,
			&oID, &oPrec, &oDate, &oUTC, &oZone, &premiere, &finale, &special, &oElig, &oOrigin, &oExpires); err != nil {
			return EpisodePage{}, err
		}
		setAirScalars(&r.Air, utc, date, zoneCol)
		r.Desired = desired == 1
		r.Available = available == 1
		r.Remaining = remaining == 1
		r.Premiere = factBool(premiere)
		r.Finale = factBool(finale)
		r.Special = factBool(special)
		epDenied := namesDenied
		var obsAir *Air
		if oID.Valid {
			oa := Air{Precision: oPrec.String}
			setAirScalars(&oa, oUTC, oDate, oZone)
			obsAir = &oa
			if headerDenied(oElig.String, oOrigin.String, oExpires, q.evaluatedAt) {
				epDenied = true
			}
		}
		released, conflict := releaseFact(r.Air, obsAir, q.evaluatedAt, q.zone, epDenied)
		r.AirConflict = conflict
		r.HeaderDenied = epDenied
		if r.State == "" {
			wr := WantedRow{Desired: r.Desired, Available: r.Available, Released: released, Reason: r.Reason}
			r.State = wantedState(wr, slotState, false)
		}
		if epDenied {
			r.Air = Air{Precision: "unknown"}
		} else if obs, ok := names[r.EpisodeID]; ok {
			r.Name = obs.Name
			r.Overview = obs.Overview
		}
		if strings.TrimSpace(r.Reason) == "" && epDenied {
			r.Reason = reasonHeaderDenied
		}
		items = append(items, r)
	}
	if err := rows.Err(); err != nil {
		return EpisodePage{}, err
	}
	page := EpisodePage{Items: items, Total: total, SlotID: slot.slotID, HeaderDenied: denied}
	if len(items) > q.limit {
		last := items[q.limit-1]
		page.Items = items[:q.limit]
		page.NextCursor = encodeSeriesEpisodeCursor(seriesEpisodeCursor{
			V: 1, TitleID: q.titleID, SlotID: slot.slotID, Season: cursorSeason(q.season),
			EvaluatedAt: q.evaluatedAt, Zone: q.zone, LastID: last.EpisodeID,
		})
	}
	return page, nil
}

func factBool(v sql.NullInt64) Fact[bool] {
	if !v.Valid {
		return Fact[bool]{}
	}
	return Fact[bool]{Known: true, Value: v.Int64 != 0}
}
