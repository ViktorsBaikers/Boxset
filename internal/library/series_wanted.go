package library

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/ViktorsBaikers/Boxset/internal/store"
	"slices"
	"strings"
	"time"
)

// Indexed per-slot Wanted. The stored projection (series_wanted_projection)
// is written by coverage commits and by SyncSeriesWantedProjection; a Wanted
// read serves one snapshot of that projection joined to its episode and
// slot_episode rows, with counts and revisions from the same snapshot. Air
// and release facets pass the header gate inside that snapshot: an expired,
// terminated or unknown header, or a passed earliest deadline, removes the
// air facet (unavailable Air, unknown released) while desired, available,
// remaining and coverage survive untouched. A header that is still current
// grants the facet even when its revision moved.

// Fact is one profile-or-release owned value: known with its value, or
// unknown. Unknown is never rewritten as false.
type Fact[T any] struct {
	Known bool
	Value T
}

// Wanted states. A state is distinguishable without colour: every value is
// its own reason word.
const (
	WantedUnmonitored = "unmonitored"
	WantedUnknownAir  = "unknown_air"
	WantedUnaired     = "unaired"
	WantedMissing     = "missing"
	WantedGrabbing    = "grabbing"
	WantedPartial     = "partial"
	WantedAvailable   = "available"
	WantedUpgrade     = "upgrade"
	WantedBlocked     = "blocked"
)

const (
	wantedProjectionVersion = 1
	wantedDefaultLimit      = 50
	wantedMaxLimit          = 500
	wantedDeadline          = 5 * time.Second

	sortEpisode = "episode"
	sortAir     = "air"
	dirAsc      = "asc"
	dirDesc     = "desc"

	cutoffKnownMet   = "known_met"
	cutoffKnownUnmet = "known_unmet"
	cutoffUnknown    = "unknown"

	reasonHeaderDenied = "header_denied"
	reasonPartial      = "partial_coverage"
)

// WantedQuery selects one bounded Wanted page of one slot. EvaluatedAt zero
// means now; EvaluationZone empty means UTC.
type WantedQuery struct {
	TitleID        int64
	SlotID         int64
	Season         *int
	Desired        *bool
	Available      *bool
	Remaining      *bool
	Cutoff         string
	Sort           string
	Direction      string
	Limit          int
	Cursor         *WantedCursor
	EvaluatedAt    int64
	EvaluationZone string
}

// WantedCursor is the opaque continuation of a Wanted page.
type WantedCursor struct{ token string }

// Token is the opaque continuation string a later page presents back. It is
// bound by the library to the exact query, install and revisions that minted
// it; callers carry it verbatim and never decode it themselves.
func (c *WantedCursor) Token() string {
	if c == nil {
		return ""
	}
	return c.token
}

// ParseWantedCursor admits one presented continuation token. A malformed
// token refuses here; query or revision mismatch refuses in Wanted itself.
func ParseWantedCursor(token string) (*WantedCursor, error) {
	c := &WantedCursor{token: token}
	if _, err := c.decode(); err != nil {
		return nil, err
	}
	return c, nil
}

// WantedRow is one projected episode of one slot. Air is the observed or
// unavailable union: a denied header returns unknown precision with no
// date, instant, zone or evidence, never an omitted row.
type WantedRow struct {
	TitleID      int64
	SlotID       int64
	EpisodeID    int64
	RowRevision  int64
	Season       int
	Number       int
	Air          Air
	Desired      bool
	Available    bool
	Remaining    bool
	CutoffMet    Fact[bool]
	Released     Fact[bool]
	State        string
	Reason       string
	HeaderDenied bool
}

// WantedCounts are the slot facet counts of the addressed season scope,
// independent of the facet filters themselves.
type WantedCounts struct {
	Desired   int64
	Available int64
	Remaining int64
}

// WantedPage is one page with its same-snapshot counts and revisions.
type WantedPage struct {
	Items              []WantedRow
	Total              int64
	Counts             WantedCounts
	CollectionRevision int64
	ScopeRevision      int64
	MappingRevision    int64
	CoverageRevision   int64
	AuthorityRevision  int64
	ProjectionVersion  int64
	QueryFingerprint   string
	Changed            bool
	EarliestDeadline   *int64
	NextCursor         *WantedCursor
}

type wantedCursorBody struct {
	V                  int    `json:"v"`
	Projection         int    `json:"projection"`
	Query              string `json:"query"`
	InstallID          string `json:"installId"`
	RestoreEpoch       int64  `json:"restoreEpoch"`
	SchemaVersion      int64  `json:"schemaVersion"`
	TitleID            int64  `json:"titleId"`
	SlotID             int64  `json:"slotId"`
	CollectionRevision int64  `json:"collectionRevision"`
	ScopeRevision      int64  `json:"scopeRevision"`
	MappingRevision    int64  `json:"mappingRevision"`
	CoverageRevision   int64  `json:"coverageRevision"`
	EvaluatedAt        int64  `json:"evaluatedAt"`
	EvaluationZone     string `json:"evaluationZone"`
	LastEpisodeID      int64  `json:"lastEpisodeId"`
	LastRank           int    `json:"lastRank"`
	LastAirValue       int64  `json:"lastAirValue"`
}

type wantedQueryNorm struct {
	titleID, slotID int64
	season          *int
	desired         *bool
	available       *bool
	remaining       *bool
	cutoff          string
	sort            string
	desc            bool
	limit           int
	evaluatedAt     int64
	zone            string
}

func (in WantedQuery) normalize(now int64) (wantedQueryNorm, error) {
	q := wantedQueryNorm{
		titleID: in.TitleID, slotID: in.SlotID, season: in.Season,
		desired: in.Desired, available: in.Available, remaining: in.Remaining,
		cutoff: in.Cutoff, sort: in.Sort, limit: in.Limit,
		evaluatedAt: in.EvaluatedAt, zone: in.EvaluationZone,
	}
	if q.titleID < 1 || q.slotID < 1 {
		return q, invalid("wanted", "positive title and slot ids are required")
	}
	if q.season != nil && (*q.season < 0 || *q.season > maxSeason) {
		return q, invalid("season", "out of range")
	}
	switch q.cutoff {
	case "":
		q.cutoff = cutoffUnknown
	case cutoffKnownMet, cutoffKnownUnmet, cutoffUnknown:
	default:
		return q, invalid("cutoff", "must be known_met, known_unmet or unknown")
	}
	switch q.sort {
	case "":
		q.sort = sortEpisode
	case sortEpisode, sortAir:
	default:
		return q, invalid("sort", "must be episode or air")
	}
	switch in.Direction {
	case "", dirAsc:
	case dirDesc:
		q.desc = true
	default:
		return q, invalid("direction", "must be asc or desc")
	}
	if q.limit == 0 {
		q.limit = wantedDefaultLimit
	}
	if q.limit < 1 || q.limit > wantedMaxLimit {
		return q, invalid("limit", fmt.Sprintf("must be 1-%d", wantedMaxLimit))
	}
	if q.evaluatedAt < 0 {
		return q, invalid("evaluatedAt", "must not be negative")
	}
	if q.evaluatedAt == 0 {
		q.evaluatedAt = now
	}
	if q.zone == "" {
		q.zone = "UTC"
	}
	if _, err := time.LoadLocation(q.zone); err != nil && q.zone != "UTC" {
		// An unresolvable zone cannot stamp a civil day; refuse rather
		// than silently reading the date in UTC.
		return q, invalid("evaluationZone", "unknown zone")
	}
	return q, nil
}

func (q wantedQueryNorm) fingerprint() string {
	season := -1
	if q.season != nil {
		season = *q.season
	}
	opt := func(b *bool) int {
		if b == nil {
			return -1
		}
		return b2i(*b)
	}
	dir := dirAsc
	if q.desc {
		dir = dirDesc
	}
	body, _ := json.Marshal([]any{q.titleID, q.slotID, season, opt(q.desired), opt(q.available),
		opt(q.remaining), q.cutoff, q.sort, dir, q.limit, q.evaluatedAt, q.zone, wantedProjectionVersion})
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func (c *WantedCursor) decode() (wantedCursorBody, error) {
	if c == nil || len(c.token) > 8192 {
		return wantedCursorBody{}, errCursorInvalid
	}
	b, err := base64.RawURLEncoding.DecodeString(c.token)
	if err != nil || len(b) == 0 || b[0] != '{' {
		return wantedCursorBody{}, errCursorInvalid
	}
	var out wantedCursorBody
	if err := json.Unmarshal(b, &out); err != nil {
		return wantedCursorBody{}, errCursorInvalid
	}
	return out, nil
}

func encodeWantedCursor(body wantedCursorBody) *WantedCursor {
	b, _ := json.Marshal(body)
	return &WantedCursor{token: base64.RawURLEncoding.EncodeToString(b)}
}

// headerGate is the per-read admission of the air facet. denied names the
// episodes whose active header refuses the facet; deadline is the earliest
// applicable expiry among current headers in scope.
type headerGate struct {
	denied   map[int64]bool
	deadline *int64
}

func (g *headerGate) noteDeadline(v sql.NullInt64) {
	if !v.Valid {
		return
	}
	if g.deadline == nil || v.Int64 < *g.deadline {
		d := v.Int64
		g.deadline = &d
	}
}
func headerDenied(eligibility, origin string, expires sql.NullInt64, evaluatedAt int64) bool {
	if origin == "unclassified" {
		return true
	}
	switch eligibility {
	case "current":
	default:
		return true // expired, terminated, unknown and anything else refuse
	}
	return expires.Valid && evaluatedAt >= expires.Int64
}

// readTitleHeaderGate folds the title facet header (the selected provider
// links of this title) into gate and reports whether any link denies.
func readTitleHeaderGate(ctx context.Context, tx *sql.Tx, titleID, evaluatedAt int64, gate *headerGate) (bool, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT eligibility, origin, expires_at FROM series_provider_link
		WHERE title_id = ?`, titleID)
	if err != nil {
		return false, err
	}
	titleDenied := false
	for rows.Next() {
		var eligibility, origin string
		var expires sql.NullInt64
		if err := rows.Scan(&eligibility, &origin, &expires); err != nil {
			_ = rows.Close()
			return false, err
		}
		if headerDenied(eligibility, origin, expires, evaluatedAt) {
			titleDenied = true
		} else {
			gate.noteDeadline(expires)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return false, err
	}
	_ = rows.Close()
	return titleDenied, nil
}

// readEpisodeHeaderGate folds the active observation headers of episodeIDs
// into gate through batched IN queries instead of one query per episode.
func readEpisodeHeaderGate(ctx context.Context, tx *sql.Tx, titleID, evaluatedAt int64, episodeIDs []int64, gate *headerGate, titleDenied bool) error {
	type obsHeader struct {
		eligibility, origin string
		expires             sql.NullInt64
	}
	found := make(map[int64]obsHeader, len(episodeIDs))
	for start := 0; start < len(episodeIDs); start += 900 {
		end := min(start+900, len(episodeIDs))
		chunk := episodeIDs[start:end]
		placeholders := strings.Repeat("?,", len(chunk))
		placeholders = placeholders[:len(placeholders)-1]
		args := make([]any, 0, len(chunk)+1)
		args = append(args, titleID)
		for _, id := range chunk {
			args = append(args, id)
		}
		rows, err := tx.QueryContext(ctx, `
			SELECT a.episode_id, o.eligibility, o.origin, o.expires_at
			FROM episode_metadata_active a JOIN episode_metadata_observation o
			  ON o.id = a.observation_id AND o.revision = a.observation_revision
			WHERE a.title_id = ? AND a.episode_id IN (`+placeholders+`)`, args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id int64
			var h obsHeader
			if err := rows.Scan(&id, &h.eligibility, &h.origin, &h.expires); err != nil {
				_ = rows.Close()
				return err
			}
			found[id] = h
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		_ = rows.Close()
	}
	for _, id := range episodeIDs {
		h, ok := found[id]
		if !ok {
			continue
		}
		if titleDenied || headerDenied(h.eligibility, h.origin, h.expires, evaluatedAt) {
			gate.denied[id] = true
		} else {
			gate.noteDeadline(h.expires)
		}
	}
	if titleDenied {
		for _, id := range episodeIDs {
			gate.denied[id] = true
		}
	}
	return nil
}

// readHeaderGate reads the title header and the active episode observation
// headers of this title inside the read snapshot. It reads header columns
// only; no payload column of any observation is touched before admission.
func readHeaderGate(ctx context.Context, tx *sql.Tx, titleID, evaluatedAt int64, episodeIDs []int64) (headerGate, error) {
	gate := headerGate{denied: map[int64]bool{}}
	titleDenied, err := readTitleHeaderGate(ctx, tx, titleID, evaluatedAt, &gate)
	if err != nil {
		return gate, err
	}
	if err := readEpisodeHeaderGate(ctx, tx, titleID, evaluatedAt, episodeIDs, &gate, titleDenied); err != nil {
		return gate, err
	}
	return gate, nil
}

// releaseFact is the precision-aware release state of one episode at the
// captured boundary. conflict marks an active observation that disagrees
// with the accepted episode scalars.
func releaseFact(ep Air, obsAir *Air, evaluatedAt int64, zone string, denied bool) (released Fact[bool], conflict bool) {
	if denied {
		return Fact[bool]{}, false
	}
	if obsAir != nil {
		if obsAir.Precision != ep.Precision {
			if obsAir.Precision != AirUnknown || ep.Precision != AirUnknown {
				return Fact[bool]{}, true
			}
		}
		if ep.Precision == AirInstant && obsAir.SourceUTC != ep.SourceUTC {
			return Fact[bool]{}, true
		}
		if ep.Precision == AirDate && obsAir.SourceDate != ep.SourceDate {
			return Fact[bool]{}, true
		}
	}
	switch ep.Precision {
	case AirInstant:
		return Fact[bool]{Known: true, Value: ep.SourceUTC <= evaluatedAt}, false
	case AirDate:
		loc, err := time.LoadLocation(zone)
		if err != nil {
			loc = time.UTC
		}
		evalDay := time.Unix(evaluatedAt, 0).In(loc).Format("2006-01-02")
		switch {
		case ep.SourceDate < evalDay:
			return Fact[bool]{Known: true, Value: true}, false
		case ep.SourceDate > evalDay:
			return Fact[bool]{Known: true, Value: false}, false
		default:
			return Fact[bool]{}, false // same civil day: no release-time evidence
		}
	default:
		return Fact[bool]{}, false
	}
}

func airRank(precision string) int {
	switch precision {
	case AirInstant:
		return 0
	case AirDate:
		return 1
	default:
		return 2
	}
}

func gatedAir(row WantedRow, denied bool) string {
	if denied {
		return AirUnknown
	}
	return row.Air.Precision
}

func gatedAirValue(row WantedRow, denied bool) int64 {
	if denied {
		return 0
	}
	return airSortValue(row.Air)
}

func airSortValue(air Air) int64 {
	switch air.Precision {
	case AirInstant:
		return air.SourceUTC
	case AirDate:
		if t, err := time.Parse("2006-01-02", air.SourceDate); err == nil {
			return t.Unix()
		}
	}
	return 0
}

// Wanted returns one page of the stored projection with same-snapshot
// counts and revisions. The header gate runs inside the snapshot, before
// any predicate or count that depends on the air facet.
func (l *Library) Wanted(ctx context.Context, in WantedQuery) (WantedPage, error) {
	ctx, cancel := context.WithTimeout(ctx, wantedDeadline)
	defer cancel()
	q, err := in.normalize(time.Now().Unix())
	if err != nil {
		return WantedPage{}, err
	}
	fingerprint := q.fingerprint()
	var after wantedCursorBody
	hasAfter := in.Cursor != nil
	if hasAfter {
		if after, err = in.Cursor.decode(); err != nil {
			return WantedPage{}, err
		}
		if after.V != 1 || after.Projection != wantedProjectionVersion || after.Query != fingerprint ||
			after.TitleID != q.titleID || after.SlotID != q.slotID || after.LastEpisodeID < 1 {
			return WantedPage{}, errCursorInvalid
		}
	}
	var page WantedPage
	err = l.db.Read(ctx, func(tx *sql.Tx) error {
		var slotTitleID int64
		if err := tx.QueryRowContext(ctx, `SELECT title_id FROM slot WHERE id = ? AND title_id = ?`, q.slotID, q.titleID).Scan(&slotTitleID); err != nil {
			return notFound(err, "slot")
		}
		var installID string
		var epoch int64
		if err := tx.QueryRowContext(ctx, `SELECT install_id, restore_epoch FROM installation WHERE id = 1`).Scan(&installID, &epoch); err != nil {
			return err
		}
		if hasAfter {
			switch {
			case after.InstallID != installID:
				return ListCursorStale{Reason: "installation"}
			case after.RestoreEpoch != epoch:
				return ListCursorStale{Reason: "restore_epoch"}
			case after.SchemaVersion != storeSchemaVersion():
				return ListCursorStale{Reason: "schema_version"}
			}
		}
		mapping, err := scopeMappingRevision(ctx, tx, q.titleID)
		if err != nil {
			return err
		}
		scopeRevision, err := scopePolicyRevision(ctx, tx, q.titleID, q.slotID)
		if err != nil {
			return err
		}
		coverageRevision, err := scopeCoverageRevision(ctx, tx, q.titleID, q.slotID)
		if err != nil {
			return err
		}
		var authorityRevision int64
		_ = tx.QueryRowContext(ctx, `SELECT revision FROM series_authority WHERE title_id = ?`, q.titleID).Scan(&authorityRevision)
		collectionRevision := coverageRevision + scopeRevision + mapping + authorityRevision

		seasonArg := int64(-1)
		if q.season != nil {
			seasonArg = int64(*q.season)
		}
		// Facet counts over the season scope, same snapshot.
		var counts WantedCounts
		scopeWhere := `FROM series_wanted_projection w JOIN episode e ON e.id = w.episode_id AND e.title_id = w.title_id
			WHERE w.title_id = ? AND w.slot_id = ? AND (?3 = -1 OR e.season = ?3)`
		if err := tx.QueryRowContext(ctx, `SELECT
			COALESCE(sum(w.desired),0), COALESCE(sum(w.available),0), COALESCE(sum(w.remaining),0) `+scopeWhere,
			q.titleID, q.slotID, seasonArg).Scan(&counts.Desired, &counts.Available, &counts.Remaining); err != nil {
			return err
		}
		// Full filtered total and the page share one predicate builder.
		where, args := wantedWhere(q, after, false)
		var total int64
		if err := tx.QueryRowContext(ctx, `SELECT count(*) `+where, args...).Scan(&total); err != nil {
			return err
		}
		pageQuery, pageArgs := wantedPageQuery(q, after, hasAfter)
		pageArgs = append([]any{q.titleID, q.slotID, seasonArg}, pageArgs...)
		rows, err := tx.QueryContext(ctx, pageQuery, pageArgs...)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		type rawRow struct {
			row            WantedRow
			slotState      string
			storedState    string
			storedReason   sql.NullString
			airValue       int64
			obsPresent     bool
			obsAir         Air
			obsID          sql.NullInt64
			obsEligibility sql.NullString
			obsOrigin      sql.NullString
			obsExpires     sql.NullInt64
		}
		var raw []rawRow
		for rows.Next() {
			var r rawRow
			var utc, obsUTC sql.NullInt64
			var date, zone, obsDate, obsZone, obsPrecision sql.NullString
			var desired, available, remaining int64
			if err := rows.Scan(&r.row.EpisodeID, &r.row.RowRevision, &r.row.Season, &r.row.Number,
				&r.row.Air.Precision, &date, &utc, &zone, &desired, &available, &remaining,
				&r.slotState, &obsPrecision, &obsDate, &obsUTC, &obsZone, &r.obsID, &r.obsEligibility, &r.obsOrigin, &r.obsExpires, &r.storedState, &r.storedReason); err != nil {
				return err
			}
			r.row.TitleID = q.titleID
			r.row.SlotID = q.slotID
			setAirScalars(&r.row.Air, utc, date, zone)
			r.row.Desired = desired == 1
			r.row.Available = available == 1
			r.row.Remaining = remaining == 1
			if obsPrecision.Valid {
				r.obsPresent = true
				r.obsAir.Precision = obsPrecision.String
				setAirScalars(&r.obsAir, obsUTC, obsDate, obsZone)
			}
			r.airValue = airSortValue(r.row.Air)
			raw = append(raw, r)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		// Header gate before predicate-dependent facets (released, state).
		// Air order was already gated in SQL (wantedDeniedSQL folds the
		// same header denial into rank/value), so rows here only drop to
		// the unavailable union when their facet is removed.
		gate := headerGate{denied: map[int64]bool{}}
		titleDenied, err := readTitleHeaderGate(ctx, tx, q.titleID, q.evaluatedAt, &gate)
		if err != nil {
			return err
		}
		for _, r := range raw {
			if !r.obsID.Valid {
				continue
			}
			if titleDenied || headerDenied(r.obsEligibility.String, r.obsOrigin.String, r.obsExpires, q.evaluatedAt) {
				gate.denied[r.row.EpisodeID] = true
			} else {
				gate.noteDeadline(r.obsExpires)
			}
		}
		if titleDenied {
			for _, r := range raw {
				gate.denied[r.row.EpisodeID] = true
			}
		}
		limit := q.limit
		hasMore := len(raw) > limit
		if hasMore {
			raw = raw[:limit]
		}
		items := make([]WantedRow, 0, len(raw))
		for _, r := range raw {
			row := r.row
			denied := gate.denied[row.EpisodeID]
			row.HeaderDenied = denied
			var obsAir *Air
			if r.obsPresent {
				obsAir = &r.obsAir
			}
			row.Released, _ = releaseFact(row.Air, obsAir, q.evaluatedAt, q.zone, denied)
			if denied {
				row.Air = Air{Precision: AirUnknown}
				row.Reason = reasonHeaderDenied
			}
			row.CutoffMet = Fact[bool]{}
			row.State = wantedState(row, r.slotState, r.storedState == WantedPartial)
			if row.State == WantedPartial && row.Reason == "" {
				row.Reason = reasonPartial
			}
			items = append(items, row)
		}
		page = WantedPage{
			Items: items, Total: total, Counts: counts,
			CollectionRevision: collectionRevision, ScopeRevision: scopeRevision,
			MappingRevision: mapping, CoverageRevision: coverageRevision,
			AuthorityRevision: authorityRevision, ProjectionVersion: wantedProjectionVersion,
			QueryFingerprint: fingerprint, EarliestDeadline: gate.deadline,
			Changed: hasAfter && (after.CollectionRevision != collectionRevision || after.CoverageRevision != coverageRevision ||
				after.ScopeRevision != scopeRevision || after.MappingRevision != mapping),
		}
		if hasMore && len(raw) > 0 {
			last := raw[len(raw)-1]
			body := wantedCursorBody{
				V: 1, Projection: wantedProjectionVersion, Query: fingerprint,
				InstallID: installID, RestoreEpoch: epoch, SchemaVersion: storeSchemaVersion(),
				TitleID: q.titleID, SlotID: q.slotID,
				CollectionRevision: collectionRevision, ScopeRevision: scopeRevision,
				MappingRevision: mapping, CoverageRevision: coverageRevision,
				EvaluatedAt: q.evaluatedAt, EvaluationZone: q.zone,
				LastEpisodeID: last.row.EpisodeID,
				LastRank:      airRank(gatedAir(last.row, gate.denied[last.row.EpisodeID])),
				LastAirValue:  gatedAirValue(last.row, gate.denied[last.row.EpisodeID]),
			}
			page.NextCursor = encodeWantedCursor(body)
		}
		return nil
	})
	if err != nil {
		return WantedPage{}, err
	}
	// The bench query-slow control seam, after the read and outside the
	// snapshot, exactly as List declares it.
	if d, ok := any(l).(interface{ benchQueryDelay(context.Context) error }); ok {
		if err := d.benchQueryDelay(ctx); err != nil {
			return WantedPage{}, err
		}
	}
	return page, nil
}

func wantedState(row WantedRow, slotState string, partial bool) string {
	switch {
	case !row.Desired:
		return WantedUnmonitored
	case row.Available:
		return WantedAvailable
	case slotState == stateLive:
		return WantedGrabbing
	case slotState == stateUpgrade:
		return WantedUpgrade
	}
	if partial || row.Reason == reasonPartial {
		return WantedPartial
	}
	switch {
	case row.Released.Known && !row.Released.Value:
		return WantedUnaired
	case !row.Released.Known:
		return WantedUnknownAir
	default:
		return WantedMissing
	}
}

// wantedDeniedSQL is 1 when this row's air facet is header-denied at the
// captured boundary: the title header, or this episode's active observation
// header. The boundary is an int64 scalar formatted here, never user text.
func wantedDeniedSQL(evaluatedAt int64) string {
	return fmt.Sprintf("(CASE WHEN EXISTS(SELECT 1 FROM series_provider_link lp WHERE lp.title_id = w.title_id AND (lp.eligibility <> 'current' OR lp.origin = 'unclassified' OR (lp.expires_at IS NOT NULL AND lp.expires_at <= %d))) OR (o.id IS NOT NULL AND (o.eligibility <> 'current' OR o.origin = 'unclassified' OR (o.expires_at IS NOT NULL AND o.expires_at <= %d))) THEN 1 ELSE 0 END)", evaluatedAt, evaluatedAt)
}

func wantedAirRankSQL(evaluatedAt int64) string {
	return "(CASE WHEN " + wantedDeniedSQL(evaluatedAt) + " = 1 THEN 2 ELSE CASE w.air_precision WHEN 'instant' THEN 0 WHEN 'date' THEN 1 ELSE 2 END END)"
}

func wantedAirValueSQL(evaluatedAt int64) string {
	return "(CASE WHEN " + wantedDeniedSQL(evaluatedAt) + " = 1 THEN 0 WHEN w.air_precision = 'instant' THEN w.air_utc_seconds WHEN w.air_precision = 'date' THEN CAST(strftime('%s', w.air_source_date) AS INTEGER) ELSE 0 END)"
}

const wantedScopeWhere = `FROM series_wanted_projection w JOIN episode e ON e.id = w.episode_id AND e.title_id = w.title_id WHERE w.title_id = ? AND w.slot_id = ? AND (?3 = -1 OR e.season = ?3)`

func wantedWhere(q wantedQueryNorm, after wantedCursorBody, hasAfter bool) (string, []any) {
	args := []any{q.titleID, q.slotID}
	seasonArg := int64(-1)
	if q.season != nil {
		seasonArg = int64(*q.season)
	}
	args = append(args, seasonArg)
	where := wantedScopeWhere
	if q.desired != nil {
		where += ` AND w.desired = ?`
		args = append(args, b2i(*q.desired))
	}
	if q.available != nil {
		where += ` AND w.available = ?`
		args = append(args, b2i(*q.available))
	}
	if q.remaining != nil {
		where += ` AND w.remaining = ?`
		args = append(args, b2i(*q.remaining))
	}
	switch q.cutoff {
	case cutoffKnownMet, cutoffKnownUnmet:
		// Cutoff is profile-owned and unknown in Library: a known-side
		// filter matches nothing rather than guessing.
		where += ` AND 0`
	}
	if hasAfter {
		where, args = wantedAfter(where, args, q, after)
	}
	return where, args
}

func wantedAfter(where string, args []any, q wantedQueryNorm, after wantedCursorBody) (string, []any) {
	if q.sort == sortAir {
		if q.desc {
			unknownGroup := 0
			if after.LastRank == 2 {
				unknownGroup = 1
			}
			where += fmt.Sprintf(` AND ((CASE WHEN %s = 2 THEN 1 ELSE 0 END) > ? OR ((CASE WHEN %s = 2 THEN 1 ELSE 0 END) = ? AND (-(%s), -(%s), -w.episode_id) > (?, ?, ?)))`,
				wantedAirRankSQL(q.evaluatedAt), wantedAirRankSQL(q.evaluatedAt), wantedAirRankSQL(q.evaluatedAt), wantedAirValueSQL(q.evaluatedAt))
			args = append(args, unknownGroup, unknownGroup, -after.LastRank, -after.LastAirValue, -after.LastEpisodeID)
		} else {
			where += fmt.Sprintf(` AND ((%s), (%s), w.episode_id) > (?, ?, ?)`, wantedAirRankSQL(q.evaluatedAt), wantedAirValueSQL(q.evaluatedAt))
			args = append(args, after.LastRank, after.LastAirValue, after.LastEpisodeID)
		}
		return where, args
	}
	if q.desc {
		where += ` AND w.episode_id < ?`
	} else {
		where += ` AND w.episode_id > ?`
	}
	return where, append(args, after.LastEpisodeID)
}

const wantedPageColumns = `w.episode_id, w.row_revision, e.season, e.number,
	w.air_precision, w.air_source_date, w.air_utc_seconds, w.air_source_zone,
	w.desired, w.available, w.remaining, COALESCE(se.state, '')
	, o.air_precision, o.air_source_date, o.air_utc_seconds, o.air_source_zone, o.id, o.eligibility, o.origin, o.expires_at, w.state, w.reason`

func wantedPageQuery(q wantedQueryNorm, after wantedCursorBody, hasAfter bool) (string, []any) {
	// The caller binds title, slot, season first; the facet/cursor args from
	// wantedWhere follow (its first three args repeat those bindings).
	query := `SELECT ` + wantedPageColumns + `
		FROM series_wanted_projection w
		JOIN episode e ON e.id = w.episode_id AND e.title_id = w.title_id
		LEFT JOIN slot_episode se ON se.slot_id = w.slot_id AND se.episode_id = w.episode_id AND se.title_id = w.title_id
		LEFT JOIN episode_metadata_active a ON a.episode_id = w.episode_id AND a.title_id = w.title_id
		LEFT JOIN episode_metadata_observation o ON o.id = a.observation_id AND o.revision = a.observation_revision
		WHERE w.title_id = ? AND w.slot_id = ? AND (?3 = -1 OR e.season = ?3)`
	// Rebuild the facet/cursor predicates in page-arg position by reusing
	// wantedWhere's suffix after its three scope bindings.
	fullWhere, fullArgs := wantedWhere(q, after, hasAfter)
	suffix := strings.TrimPrefix(fullWhere, wantedScopeWhere)
	query += suffix
	args := fullArgs[3:]
	switch {
	case q.sort == sortAir && q.desc:
		query += fmt.Sprintf(` ORDER BY (CASE WHEN %s = 2 THEN 1 ELSE 0 END), -(%s), -(%s), w.episode_id DESC`, wantedAirRankSQL(q.evaluatedAt), wantedAirRankSQL(q.evaluatedAt), wantedAirValueSQL(q.evaluatedAt))
	case q.sort == sortAir:
		query += fmt.Sprintf(` ORDER BY %s, %s, w.episode_id`, wantedAirRankSQL(q.evaluatedAt), wantedAirValueSQL(q.evaluatedAt))
	case q.desc:
		query += ` ORDER BY w.episode_id DESC`
	default:
		query += ` ORDER BY w.episode_id`
	}
	query += ` LIMIT ?`
	args = append(args, q.limit+1)
	_ = fullArgs
	return query, args
}

func wantedStateForSync(desired, available, partial bool, released Fact[bool], slotState string, denied bool) (string, *string) {
	row := WantedRow{Desired: desired, Available: available, Released: released}
	if partial {
		row.Reason = reasonPartial
	}
	state := wantedState(row, slotState, partial)
	var reason *string
	switch {
	case denied:
		r := reasonHeaderDenied
		reason = &r
	case partial:
		r := reasonPartial
		reason = &r
	case state == WantedUnknownAir:
		r := "unknown_air"
		reason = &r
	}
	return state, reason
}

// wantedSyncContext carries the title-level facts every row sync of one
// title shares: the mapping revision and whether the title header denies.
type wantedSyncContext struct {
	mapping     int64
	titleDenied bool
}

func readWantedSyncContext(ctx context.Context, tx *sql.Tx, titleID, evaluatedAt int64) (wantedSyncContext, error) {
	mapping, err := scopeMappingRevision(ctx, tx, titleID)
	if err != nil {
		return wantedSyncContext{}, err
	}
	gate := headerGate{denied: map[int64]bool{}}
	titleDenied, err := readTitleHeaderGate(ctx, tx, titleID, evaluatedAt, &gate)
	if err != nil {
		return wantedSyncContext{}, err
	}
	return wantedSyncContext{mapping: mapping, titleDenied: titleDenied}, nil
}

// syncSeriesWantedRow recomputes one projection row from base facts. It
// writes only on a real change: an identical row keeps its revision and the
// write is skipped, so a no-op sync churns nothing.
func syncSeriesWantedRow(ctx context.Context, tx *sql.Tx, titleID, slotID, episodeID, evaluatedAt int64, zone string) (bool, error) {
	sc, err := readWantedSyncContext(ctx, tx, titleID, evaluatedAt)
	if err != nil {
		return false, err
	}
	return syncSeriesWantedRowScoped(ctx, tx, titleID, slotID, episodeID, evaluatedAt, zone, sc)
}

func syncSeriesWantedRowScoped(ctx context.Context, tx *sql.Tx, titleID, slotID, episodeID, evaluatedAt int64, zone string, sc wantedSyncContext) (bool, error) {
	var monitored int64
	var slotState string
	err := tx.QueryRowContext(ctx, `SELECT monitored, state FROM slot_episode WHERE slot_id = ? AND episode_id = ? AND title_id = ?`,
		slotID, episodeID, titleID).Scan(&monitored, &slotState)
	if errors.Is(err, sql.ErrNoRows) {
		_, err := tx.ExecContext(ctx, `DELETE FROM series_wanted_projection WHERE title_id = ? AND slot_id = ? AND episode_id = ?`, titleID, slotID, episodeID)
		return err == nil, err
	}
	if err != nil {
		return false, err
	}
	var ep Episode
	var utc sql.NullInt64
	var date, zoneCol sql.NullString
	if err := tx.QueryRowContext(ctx, `
		SELECT id, title_id, ord, revision, season, number, air_precision, air_utc, air_source_date, air_source_zone
		FROM episode WHERE title_id = ? AND id = ?`, titleID, episodeID).Scan(
		&ep.ID, &ep.TitleID, &ep.Ord, &ep.Revision, &ep.Season, &ep.Number, &ep.Air.Precision, &utc, &date, &zoneCol); err != nil {
		return false, err
	}
	setAirScalars(&ep.Air, utc, date, zoneCol)
	covered, total, err := coverageParts(ctx, tx, titleID, slotID, episodeID, sc.mapping)
	if err != nil {
		return false, err
	}
	knowledgeKnown := false
	var knowledge string
	err = tx.QueryRowContext(ctx, `SELECT knowledge FROM episode_requirement WHERE episode_id = ? AND title_id = ?`, episodeID, titleID).Scan(&knowledge)
	if err == nil {
		knowledgeKnown = knowledge == "known"
	} else if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	available := knowledgeKnown && total >= 1 && covered == total
	partial := covered > 0 && !available
	desired := monitored == 1
	remaining := desired && !available
	// Header gate at sync time decides the stored reason; the read gate
	// re-derives the facet per snapshot regardless of this stored reason.
	denied := sc.titleDenied
	var obsAir *Air
	var oPrec, oDate, oZone, oEligibility, oOrigin sql.NullString
	var oUTC, oExpires sql.NullInt64
	err = tx.QueryRowContext(ctx, `
		SELECT o.air_precision, o.air_source_date, o.air_utc_seconds, o.air_source_zone, o.eligibility, o.origin, o.expires_at
		FROM episode_metadata_active a JOIN episode_metadata_observation o
		  ON o.id = a.observation_id AND o.revision = a.observation_revision
		WHERE a.episode_id = ? AND a.title_id = ?`, episodeID, titleID).Scan(&oPrec, &oDate, &oUTC, &oZone, &oEligibility, &oOrigin, &oExpires)
	if err == nil {
		oa := Air{Precision: oPrec.String}
		setAirScalars(&oa, oUTC, oDate, oZone)
		obsAir = &oa
		if headerDenied(oEligibility.String, oOrigin.String, oExpires, evaluatedAt) {
			denied = true
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	released, _ := releaseFact(ep.Air, obsAir, evaluatedAt, zone, denied)
	state, reason := wantedStateForSync(desired, available, partial, released, slotState, denied)
	airUTC, airDate, airZone := airColumns(ep.Air)
	var curState string
	var curDesired, curAvailable, curRemaining int64
	var curReason sql.NullString
	var curPrec string
	var curDate, curZone sql.NullString
	var curUTC sql.NullInt64
	err = tx.QueryRowContext(ctx, `
		SELECT desired, available, remaining, state, reason, air_precision, air_source_date, air_utc_seconds, air_source_zone
		FROM series_wanted_projection WHERE title_id = ? AND slot_id = ? AND episode_id = ?`,
		titleID, slotID, episodeID).Scan(&curDesired, &curAvailable, &curRemaining, &curState, &curReason, &curPrec, &curDate, &curUTC, &curZone)
	if err == nil {
		sameReason := (reason == nil && !curReason.Valid) || (reason != nil && curReason.Valid && curReason.String == *reason)
		sameAir := curPrec == ep.Air.Precision && nullStrEq(curDate, airDate) && nullIntEq(curUTC, airUTC) && nullStrEq(curZone, airZone)
		if curDesired == int64(b2i(desired)) && curAvailable == int64(b2i(available)) && curRemaining == int64(b2i(remaining)) &&
			curState == state && sameReason && sameAir {
			return false, nil
		}
		_, err = tx.ExecContext(ctx, `
			UPDATE series_wanted_projection SET row_revision = row_revision + 1,
				air_precision = ?, air_source_date = ?, air_utc_seconds = ?, air_source_zone = ?,
				desired = ?, available = ?, remaining = ?, state = ?, reason = ?
			WHERE title_id = ? AND slot_id = ? AND episode_id = ?`,
			ep.Air.Precision, airDate, airUTC, airZone, b2i(desired), b2i(available), b2i(remaining), state, reason,
			titleID, slotID, episodeID)
		return err == nil, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO series_wanted_projection
			(title_id, slot_id, episode_id, row_revision, air_precision, air_source_date, air_utc_seconds, air_source_zone, desired, available, remaining, state, reason)
		VALUES (?, ?, ?, 1, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		titleID, slotID, episodeID, ep.Air.Precision, airDate, airUTC, airZone,
		b2i(desired), b2i(available), b2i(remaining), state, reason)
	return err == nil, err
}

func nullStrEq(v sql.NullString, anyVal any) bool {
	if anyVal == nil {
		return !v.Valid
	}
	s, ok := anyVal.(string)
	return ok && v.Valid && v.String == s
}

func nullIntEq(v sql.NullInt64, anyVal any) bool {
	if anyVal == nil {
		return !v.Valid
	}
	n, ok := anyVal.(int64)
	return ok && v.Valid && v.Int64 == n
}

// SyncSeriesWantedProjection recomputes every projection row of one slot
// from base facts in the caller's transaction. It is the repair path other
// owners call after their own committed base changes; rows that already
// match keep their revision.
func SyncSeriesWantedProjection(ctx context.Context, tx *sql.Tx, titleID, slotID, evaluatedAt int64, evaluationZone string) error {
	if evaluationZone == "" {
		evaluationZone = "UTC"
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT e.id FROM episode e JOIN slot_episode se ON se.episode_id = e.id AND se.title_id = e.title_id
		WHERE e.title_id = ? AND se.slot_id = ? ORDER BY e.id`, titleID, slotID)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()
	// Drop projection rows whose slot_episode membership disappeared.
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM series_wanted_projection WHERE title_id = ? AND slot_id = ?
		AND episode_id NOT IN (SELECT episode_id FROM slot_episode WHERE slot_id = ? AND title_id = ?)`,
		titleID, slotID, slotID, titleID); err != nil {
		return err
	}
	sc, err := readWantedSyncContext(ctx, tx, titleID, evaluatedAt)
	if err != nil {
		return err
	}
	changed := false
	for _, id := range ids {
		c, err := syncSeriesWantedRowScoped(ctx, tx, titleID, slotID, id, evaluatedAt, evaluationZone, sc)
		if err != nil {
			return err
		}
		changed = changed || c
	}
	if changed {
		if _, err := tx.ExecContext(ctx, `UPDATE title_rollup SET revision = revision + 1 WHERE title_id = ? AND slot_id = ?`, titleID, slotID); err != nil {
			return err
		}
	}
	return nil
}

func storeSchemaVersion() int64 { return store.SchemaVersion }

// SeriesStatisticsScope addresses one explicit set of slots of one title at
// one captured evaluation boundary. No sibling slot is ever unioned in.
type SeriesStatisticsScope struct {
	TitleID        int64
	SlotIDs        []int64
	Season         *int
	EvaluatedAt    int64
	EvaluationZone string
}

// WantedProgress is downloadedMonitored over monitoredAiredOrCovered. A zero
// denominator is unavailable, never a fabricated zero or hundred percent.
type WantedProgress struct {
	Numerator   int64
	Denominator int64
	Known       bool
}

// SeriesSlotStatistics is the exact per-slot measure set of S06 at one
// snapshot and boundary. D is persisted monitored membership, C is complete
// verified coverage (never file presence), R is the precision-aware release
// fact. File measures count distinct verified files once, however many
// episodes or seasons a pack file spans; partial-part files contribute
// without making an episode downloaded.
type SeriesSlotStatistics struct {
	SlotID                     int64
	MappingRevision            int64
	ScopeRevision              int64
	CoverageRevision           int64
	CollectionRevision         int64
	EvaluatedAt                int64
	EvaluationZone             string
	TotalEpisodes              int64
	MonitoredEpisodes          int64
	DownloadedEpisodes         int64
	DownloadedMonitored        int64
	DownloadedUnmonitored      int64
	MissingMonitoredReleased   int64
	MissingUnmonitoredReleased int64
	UnairedEpisodes            int64
	UnknownAirEpisodes         int64
	ConflictingAirEpisodes     int64
	AiredOrCovered             int64
	MonitoredAiredOrCovered    int64
	QueuedEpisodes             int64
	FileCount                  int64
	LogicalSizeBytes           int64
	SeasonCount                int64
	SeasonsMonitored           int64
	HasMissingSeason           bool
	Progress                   WantedProgress
	AverageEpisodeSizeBytes    Fact[int64]
	NextAiring                 *Air
	PreviousAiring             *Air
	LastAired                  *string
	ReleaseGroups              []string
	ReleaseTypes               []string
	FileQualities              []string
	ReleaseGroupsOverflow      bool
	ReleaseTypesOverflow       bool
	FileQualitiesOverflow      bool
}

const maxSeriesStatisticsSlots = 64
const maxStatisticsSet = 256

// SeriesSlotStatistics reads the exact measures of every addressed slot in
// one snapshot. The header gate is applied before any count that depends
// on the air facet; coverage-derived counts survive a denied header.
func (l *Library) SeriesSlotStatistics(ctx context.Context, scope SeriesStatisticsScope) ([]SeriesSlotStatistics, error) {
	ctx, cancel := context.WithTimeout(ctx, wantedDeadline)
	defer cancel()
	if scope.TitleID < 1 {
		return nil, invalid("title", "must be positive")
	}
	if len(scope.SlotIDs) < 1 || len(scope.SlotIDs) > maxSeriesStatisticsSlots {
		return nil, invalid("slots", "must be 1-64 slots")
	}
	if scope.Season != nil && (*scope.Season < 0 || *scope.Season > maxSeason) {
		return nil, invalid("season", "out of range")
	}
	zone := scope.EvaluationZone
	if zone == "" {
		zone = "UTC"
	}
	if _, err := time.LoadLocation(zone); err != nil && zone != "UTC" {
		return nil, invalid("evaluationZone", "unknown zone")
	}
	evaluatedAt := scope.EvaluatedAt
	if evaluatedAt < 0 {
		return nil, invalid("evaluatedAt", "must not be negative")
	}
	if evaluatedAt == 0 {
		evaluatedAt = time.Now().Unix()
	}
	seenSlots := map[int64]bool{}
	var slotIDs []int64
	for _, id := range scope.SlotIDs {
		if id < 1 {
			return nil, invalid("slot", "must be positive")
		}
		if !seenSlots[id] {
			seenSlots[id] = true
			slotIDs = append(slotIDs, id)
		}
	}
	var out []SeriesSlotStatistics
	err := l.db.Read(ctx, func(tx *sql.Tx) error {
		mapping, err := scopeMappingRevision(ctx, tx, scope.TitleID)
		if err != nil {
			return err
		}
		for _, slotID := range slotIDs {
			st, err := slotStatisticsOne(ctx, tx, scope.TitleID, slotID, mapping, scope.Season, evaluatedAt, zone)
			if err != nil {
				return err
			}
			out = append(out, st)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func slotStatisticsOne(ctx context.Context, tx *sql.Tx, titleID, slotID, mapping int64, season *int, evaluatedAt int64, zone string) (SeriesSlotStatistics, error) {
	st := SeriesSlotStatistics{SlotID: slotID, MappingRevision: mapping, EvaluatedAt: evaluatedAt, EvaluationZone: zone}
	var slotTitle int64
	if err := tx.QueryRowContext(ctx, `SELECT title_id FROM slot WHERE id = ?`, slotID).Scan(&slotTitle); err != nil {
		return st, notFound(err, "slot")
	}
	if slotTitle != titleID {
		return st, invalid("slot", "belongs to another title")
	}
	var err error
	if st.ScopeRevision, err = scopePolicyRevision(ctx, tx, titleID, slotID); err != nil {
		return st, err
	}
	if st.CoverageRevision, err = scopeCoverageRevision(ctx, tx, titleID, slotID); err != nil {
		return st, err
	}
	var authorityRevision int64
	_ = tx.QueryRowContext(ctx, `SELECT revision FROM series_authority WHERE title_id = ?`, titleID).Scan(&authorityRevision)
	st.CollectionRevision = st.CoverageRevision + st.ScopeRevision + mapping + authorityRevision
	seasonArg := int64(-1)
	if season != nil {
		seasonArg = int64(*season)
	}
	type epRow struct {
		id        int64
		season    int
		air       Air
		monitored bool
		state     string
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT e.id, e.season, e.air_precision, e.air_source_date, e.air_utc, e.air_source_zone, se.monitored, se.state
		FROM episode e JOIN slot_episode se ON se.episode_id = e.id AND se.title_id = e.title_id
		WHERE e.title_id = ? AND se.slot_id = ? AND (?3 = -1 OR e.season = ?3) ORDER BY e.id`,
		titleID, slotID, seasonArg)
	if err != nil {
		return st, err
	}
	var eps []epRow
	for rows.Next() {
		var r epRow
		var utc sql.NullInt64
		var date, zoneCol sql.NullString
		var monitored int64
		if err := rows.Scan(&r.id, &r.season, &r.air.Precision, &date, &utc, &zoneCol, &monitored, &r.state); err != nil {
			_ = rows.Close()
			return st, err
		}
		setAirScalars(&r.air, utc, date, zoneCol)
		r.monitored = monitored == 1
		eps = append(eps, r)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return st, err
	}
	_ = rows.Close()
	ids := make([]int64, len(eps))
	for i, e := range eps {
		ids[i] = e.id
	}
	gate, err := readHeaderGate(ctx, tx, titleID, evaluatedAt, ids)
	if err != nil {
		return st, err
	}
	// Batch coverage facts.
	partsCount := map[int64]int64{}
	coveredCount := map[int64]int64{}
	knowledgeKnown := map[int64]bool{}
	obsAirs := map[int64]Air{}
	collect := func(query string, target map[int64]int64, args ...any) error {
		r2, err := tx.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		defer func() { _ = r2.Close() }()
		for r2.Next() {
			var id, n int64
			if err := r2.Scan(&id, &n); err != nil {
				return err
			}
			target[id] = n
		}
		return r2.Err()
	}
	if err := collect(`SELECT episode_id, count(*) FROM episode_required_part WHERE title_id = ? GROUP BY episode_id`, partsCount, titleID); err != nil {
		return st, err
	}
	if err := collect(`
		SELECT p.episode_id, count(*) FROM episode_file_part p
		JOIN file f ON f.id = p.file_id AND f.slot_id = p.slot_id
		WHERE p.title_id = ? AND p.slot_id = ? AND p.mapping_revision = ?
		AND `+attestedLinkSQL+`
		GROUP BY p.episode_id`, coveredCount, titleID, slotID, mapping); err != nil {
		return st, err
	}
	{
		r2, err := tx.QueryContext(ctx, `SELECT episode_id, CASE WHEN knowledge = 'known' THEN 1 ELSE 0 END FROM episode_requirement WHERE title_id = ?`, titleID)
		if err != nil {
			return st, err
		}
		for r2.Next() {
			var id, known int64
			if err := r2.Scan(&id, &known); err != nil {
				_ = r2.Close()
				return st, err
			}
			knowledgeKnown[id] = known == 1
		}
		if err := r2.Err(); err != nil {
			_ = r2.Close()
			return st, err
		}
		_ = r2.Close()
	}
	{
		r2, err := tx.QueryContext(ctx, `
			SELECT a.episode_id, o.air_precision, o.air_source_date, o.air_utc_seconds, o.air_source_zone
			FROM episode_metadata_active a JOIN episode_metadata_observation o ON o.id = a.observation_id AND o.revision = a.observation_revision
			WHERE a.title_id = ?`, titleID)
		if err != nil {
			return st, err
		}
		for r2.Next() {
			var id int64
			var oa Air
			var utc sql.NullInt64
			var date, zoneCol sql.NullString
			if err := r2.Scan(&id, &oa.Precision, &date, &utc, &zoneCol); err != nil {
				_ = r2.Close()
				return st, err
			}
			setAirScalars(&oa, utc, date, zoneCol)
			obsAirs[id] = oa
		}
		if err := r2.Err(); err != nil {
			_ = r2.Close()
			return st, err
		}
		_ = r2.Close()
	}
	loc, locErr := time.LoadLocation(zone)
	if locErr != nil {
		loc = time.UTC
	}
	evalDay := time.Unix(evaluatedAt, 0).In(loc).Format("2006-01-02")
	seasons := map[int]bool{}
	seasonsMonitored := map[int]bool{}
	seasonHasDesired := map[int]bool{}
	seasonHasCovered := map[int]bool{}
	var nextAir, prevAir *Air
	var lastAired *string
	for _, e := range eps {
		st.TotalEpisodes++
		d := e.monitored
		c := knowledgeKnown[e.id] && partsCount[e.id] >= 1 && coveredCount[e.id] == partsCount[e.id] && partsCount[e.id] > 0
		if d {
			st.MonitoredEpisodes++
		}
		if c {
			st.DownloadedEpisodes++
		}
		switch {
		case d && c:
			st.DownloadedMonitored++
		case !d && c:
			st.DownloadedUnmonitored++
		}
		var oa *Air
		if v, ok := obsAirs[e.id]; ok {
			vv := v
			oa = &vv
		}
		released, conflict := releaseFact(e.air, oa, evaluatedAt, zone, gate.denied[e.id])
		switch {
		case conflict:
			st.ConflictingAirEpisodes++
		case !released.Known:
			st.UnknownAirEpisodes++
		case released.Value:
			if d && !c {
				st.MissingMonitoredReleased++
			}
			if !d && !c {
				st.MissingUnmonitoredReleased++
			}
		default:
			st.UnairedEpisodes++
		}
		if released.Known && released.Value || c {
			st.AiredOrCovered++
			if d {
				st.MonitoredAiredOrCovered++
			}
		}
		if e.state == stateLive {
			st.QueuedEpisodes++
		}
		if e.season > 0 {
			seasons[e.season] = true
			if d {
				seasonsMonitored[e.season] = true
				seasonHasDesired[e.season] = true
			}
			if c {
				seasonHasCovered[e.season] = true
			}
			if !conflict && !gate.denied[e.id] && e.air.Precision == AirDate && e.air.SourceDate <= evalDay {
				if lastAired == nil || e.air.SourceDate > *lastAired {
					v := e.air.SourceDate
					lastAired = &v
				}
			}
		}
		if d && !conflict && !gate.denied[e.id] && e.air.Precision == AirInstant {
			if e.air.SourceUTC > evaluatedAt && (nextAir == nil || e.air.SourceUTC < nextAir.SourceUTC) {
				v := e.air
				nextAir = &v
			}
			if e.air.SourceUTC <= evaluatedAt && (prevAir == nil || e.air.SourceUTC > prevAir.SourceUTC) {
				v := e.air
				prevAir = &v
			}
		}
	}
	st.SeasonCount = int64(len(seasons))
	st.SeasonsMonitored = int64(len(seasonsMonitored))
	for s := range seasonHasDesired {
		if !seasonHasCovered[s] {
			st.HasMissingSeason = true
		}
	}
	st.NextAiring = nextAir
	st.PreviousAiring = prevAir
	st.LastAired = lastAired
	st.Progress = WantedProgress{Numerator: st.DownloadedMonitored, Denominator: st.MonitoredAiredOrCovered, Known: st.MonitoredAiredOrCovered > 0}
	// File union over verified links of the addressed episodes.
	fileRows, err := tx.QueryContext(ctx, `
		SELECT DISTINCT p.file_id, f.size_bytes, f.quality, f.release_group
		FROM episode_file_part p
		JOIN file f ON f.id = p.file_id AND f.slot_id = p.slot_id
		JOIN episode e ON e.id = p.episode_id AND e.title_id = p.title_id
		WHERE p.title_id = ? AND p.slot_id = ? AND p.mapping_revision = ? AND (?4 = -1 OR e.season = ?4)
		AND `+attestedLinkSQL,
		titleID, slotID, mapping, seasonArg)
	if err != nil {
		return st, err
	}
	type fileFact struct {
		size           int64
		quality, group string
	}
	files := map[int64]fileFact{}
	for fileRows.Next() {
		var id int64
		var ff fileFact
		if err := fileRows.Scan(&id, &ff.size, &ff.quality, &ff.group); err != nil {
			_ = fileRows.Close()
			return st, err
		}
		files[id] = ff
	}
	if err := fileRows.Err(); err != nil {
		_ = fileRows.Close()
		return st, err
	}
	_ = fileRows.Close()
	st.FileCount = int64(len(files))
	groupSet := map[string]bool{}
	qualitySet := map[string]bool{}
	for _, ff := range files {
		st.LogicalSizeBytes += ff.size
		if ff.group != "" {
			groupSet[ff.group] = true
		}
		if ff.quality != "" {
			qualitySet[ff.quality] = true
		}
	}
	if st.FileCount > 0 {
		st.AverageEpisodeSizeBytes = Fact[int64]{Known: true, Value: st.LogicalSizeBytes / st.FileCount}
	}
	// Distinct sets with the 256 overflow rule: over the bound the set is
	// withheld whole, never silently truncated.
	if len(groupSet) > maxStatisticsSet {
		st.ReleaseGroupsOverflow = true
	} else {
		for g := range groupSet {
			st.ReleaseGroups = append(st.ReleaseGroups, g)
		}
		slices.Sort(st.ReleaseGroups)
	}
	if len(qualitySet) > maxStatisticsSet {
		st.FileQualitiesOverflow = true
	} else {
		st.FileQualities = orderQualities(ctx, tx, slotID, qualitySet)
	}
	// Series files carry no release-type fact column; the set stays empty
	// rather than guessing from names. Movie release types belong to the
	// movie title owner, not to episode files.
	return st, nil
}

// orderQualities puts qualities the slot profile ranks first, in profile
// order; unranked known qualities follow in canonical key order, unranked.
func orderQualities(ctx context.Context, tx *sql.Tx, slotID int64, set map[string]bool) []string {
	var profile string
	_ = tx.QueryRowContext(ctx, `SELECT profile FROM slot WHERE id = ?`, slotID).Scan(&profile)
	var ordered []string
	if profile != "" {
		rows, err := tx.QueryContext(ctx, `
			SELECT pq.quality FROM profile_quality pq JOIN profile p ON p.id = pq.profile_id
			WHERE p.name = ? ORDER BY pq.position`, profile)
		if err == nil {
			for rows.Next() {
				var q string
				if err := rows.Scan(&q); err == nil && set[q] {
					ordered = append(ordered, q)
					delete(set, q)
				}
			}
			_ = rows.Close()
		}
	}
	var rest []string
	for q := range set {
		rest = append(rest, q)
	}
	slices.Sort(rest)
	return append(ordered, rest...)
}
