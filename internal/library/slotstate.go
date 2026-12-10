package library

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
)

// This file is the only writer of slot_episode rows and movie-slot state,
// including the rows a new slot starts with.

const (
	maxEpisodesPerCall = 20000
	maxSeason          = 9999
	maxNumber          = 99999
)

// Media states of a movie slot or a slot_episode row.
const (
	stateMissing = "missing"
	stateOnDisk  = "on_disk"
	stateUpgrade = "upgrade"
	stateLive    = "live"
	stateUnaired = "unaired"
)

// Canonical series and episode identities. Every one is a positive local
// integer; a provider identity never becomes a canonical ID.
type (
	EpisodeID   int64
	AuthorityID int64
	MappingID   int64
	PartID      int64
	ScopeID     int64
	OperationID int64
)

// Episode is one canonical episode. Identity is ID, not the recorded
// coordinate; Season and Number are the coordinate accepted for this episode.
type Episode struct {
	ID       EpisodeID
	TitleID  TitleID
	Ord      int64
	Revision int64
	Season   int
	Number   int
	Air      Air
}

// EpisodeSpec is one episode to append or match. Provider with its evidence is
// the admitted identity; an existing provider link returns the stable episode
// and equal coordinates alone never merge.
type EpisodeSpec struct {
	Season   int
	Number   int
	Air      Air
	Provider ProviderRef
	Evidence SourceEvidence
}

// SlotEpisodeChange sets the state of one slot's row for one canonical episode.
type SlotEpisodeChange struct {
	SlotID           SlotID
	EpisodeID        EpisodeID
	Monitored        bool
	State            string
	SizeBytes        int64
	ExpectedRevision int64
}

// MovieSlotChange sets the state of a movie slot.
type MovieSlotChange struct {
	SlotID    SlotID
	State     string
	SizeBytes int64
}

// AddEpisodes appends the admitted provider episodes of a series and gives
// every slot of the title a missing row for each new one, in the same
// transaction. A verified provider identity returns the stable existing
// episode; a coordinate that already names another episode is a conflict and
// writes nothing.
func (l *Library) AddEpisodes(ctx context.Context, id TitleID, eps []EpisodeSpec) ([]Episode, error) {
	if len(eps) == 0 || len(eps) > maxEpisodesPerCall {
		return nil, invalid("episodes", "must be 1-"+strconv.Itoa(maxEpisodesPerCall))
	}
	for _, e := range eps {
		if err := e.validate(); err != nil {
			return nil, err
		}
	}
	var out []Episode
	err := l.db.Write(ctx, func(tx *sql.Tx) error {
		out = make([]Episode, 0, len(eps))
		var kind string
		if err := tx.QueryRowContext(ctx, `SELECT kind FROM title WHERE id = ?`, int64(id)).Scan(&kind); err != nil {
			return notFound(err, "title "+strconv.FormatInt(int64(id), 10))
		}
		if kind != kindSeries {
			return invalid("title", strconv.FormatInt(int64(id), 10)+" is not a series")
		}
		var lastID, ord int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(max(id), 0) FROM episode`).Scan(&lastID); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(max(ord), 0) FROM episode WHERE title_id = ?`, int64(id)).Scan(&ord); err != nil {
			return err
		}
		created := false
		for _, e := range eps {
			episode, isNew, err := addEpisode(ctx, tx, int64(id), e, ord)
			if err != nil {
				return err
			}
			if isNew {
				ord++
				created = true
			}
			out = append(out, episode)
		}
		if !created {
			return nil
		}
		return fillEpisodeRows(ctx, tx, int64(id), lastID)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// addEpisode matches one verified provider identity or allocates one stable
// episode with its coordinate and source observation. It returns created false
// for an existing link.
func addEpisode(ctx context.Context, tx *sql.Tx, titleID int64, e EpisodeSpec, ord int64) (Episode, bool, error) {
	var episode Episode
	var airUTC sql.NullInt64
	var sourceDate, sourceZone sql.NullString
	err := tx.QueryRowContext(ctx, `
		SELECT e.id, e.title_id, e.ord, e.revision, e.season, e.number, e.air_precision,
		       e.air_utc, e.air_source_date, e.air_source_zone
		FROM episode_provider_link l JOIN episode e ON e.id = l.episode_id AND e.title_id = l.title_id
		WHERE l.title_id = ? AND l.provider = ? AND l.provider_id = ?
		ORDER BY l.id LIMIT 1`, titleID, e.Provider.Provider, e.Provider.ID).
		Scan(&episode.ID, &episode.TitleID, &episode.Ord, &episode.Revision, &episode.Season,
			&episode.Number, &episode.Air.Precision, &airUTC, &sourceDate, &sourceZone)
	if err == nil {
		setAirScalars(&episode.Air, airUTC, sourceDate, sourceZone)
		return episode, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Episode{}, false, err
	}
	var other int64
	err = tx.QueryRowContext(ctx, `
		SELECT e.id FROM episode_coordinate c JOIN episode e ON e.id = c.episode_id
		WHERE c.title_id = ? AND c.authority_revision = ? AND c.season = ? AND c.number = ? AND c.active = 1`,
		titleID, 1, e.Season, e.Number).Scan(&other)
	if err == nil {
		// A legacy row with no verified link stays unresolved: the coordinate
		// admits no provider identity and no new episode is allocated.
		var links int64
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM episode_provider_link WHERE episode_id = ? AND title_id = ?`,
			other, titleID).Scan(&links); err != nil {
			return Episode{}, false, err
		}
		if links == 0 {
			episode, err := readEpisode(ctx, tx, titleID, other)
			return episode, false, err
		}
		return Episode{}, false, fmt.Errorf("%w: episode coordinate S%dE%d already names episode %d",
			ErrIdentityConflict, e.Season, e.Number, other)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Episode{}, false, err
	}
	// An adopted predecessor has no coordinate rows. Its legacy episode at the
	// same coordinate stays unresolved until a reviewed provider match links it.
	err = tx.QueryRowContext(ctx, `SELECT id FROM episode WHERE title_id = ? AND season = ? AND number = ?`,
		titleID, e.Season, e.Number).Scan(&other)
	if err == nil {
		var links int64
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM episode_provider_link WHERE episode_id = ? AND title_id = ?`,
			other, titleID).Scan(&links); err != nil {
			return Episode{}, false, err
		}
		if links == 0 {
			episode, err := readEpisode(ctx, tx, titleID, other)
			return episode, false, err
		}
		return Episode{}, false, fmt.Errorf("%w: episode coordinate S%dE%d already names episode %d",
			ErrIdentityConflict, e.Season, e.Number, other)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Episode{}, false, err
	}
	utc, date, zone := airColumns(e.Air)
	res, err := tx.ExecContext(ctx, `
		INSERT INTO episode (title_id, ord, season, number, revision, air_utc, air_precision, air_source_date, air_source_zone)
		VALUES (?, ?, ?, ?, 1, ?, ?, ?, ?)`,
		titleID, ord+1, e.Season, e.Number, utc, e.Air.Precision, date, zone)
	if err != nil {
		return Episode{}, false, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Episode{}, false, err
	}
	episode = Episode{ID: EpisodeID(id), TitleID: TitleID(titleID), Ord: ord + 1, Revision: 1,
		Season: e.Season, Number: e.Number, Air: e.Air}
	if err := insertProviderLink(ctx, tx, titleID, id, e); err != nil {
		return Episode{}, false, err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO series_authority (title_id, revision, state, selected_provider, selected_order, mapping_revision, source_health)
		VALUES (?, 1, 'legacy_unverified', NULL, NULL, 1, '{}')
		ON CONFLICT (title_id) DO NOTHING`, titleID); err != nil {
		return Episode{}, false, err
	}
	var authorityRevision, mappingRevision int64
	if err := tx.QueryRowContext(ctx, `SELECT revision, mapping_revision FROM series_authority WHERE title_id = ?`, titleID).
		Scan(&authorityRevision, &mappingRevision); err != nil {
		return Episode{}, false, err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO episode_coordinate (episode_id, title_id, authority_revision, mapping_revision, season, number, active)
		VALUES (?, ?, ?, ?, ?, ?, 1)`, id, titleID, authorityRevision, mappingRevision, e.Season, e.Number); err != nil {
		return Episode{}, false, err
	}
	if err := persistEpisodeObservation(ctx, tx, titleID, id, e.Air, e.Provider.ID); err != nil {
		return Episode{}, false, err
	}
	return episode, true, nil
}

// persistEpisodeObservation stores the accepted Air observation for one
// admitted catalogue episode and binds the exact local observation identity.
func persistEpisodeObservation(ctx context.Context, tx *sql.Tx, titleID, episodeID int64, air Air, providerID string) error {
	observationID, err := insertAirObservation(ctx, tx, titleID, episodeID, air, providerID)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE episode SET air_observation_id = ?, air_observation_revision = 1,
		air_committed_at = ? WHERE id = ? AND title_id = ?`,
		observationID, air.Evidence.FetchedAt, episodeID, titleID)
	return err
}

// readEpisode loads one canonical episode row.
func readEpisode(ctx context.Context, tx *sql.Tx, titleID, episodeID int64) (Episode, error) {
	var episode Episode
	var utc sql.NullInt64
	var date, zone sql.NullString
	err := tx.QueryRowContext(ctx, `
		SELECT id, title_id, ord, revision, season, number, air_precision, air_utc, air_source_date, air_source_zone
		FROM episode WHERE title_id = ? AND id = ?`, titleID, episodeID).
		Scan(&episode.ID, &episode.TitleID, &episode.Ord, &episode.Revision, &episode.Season,
			&episode.Number, &episode.Air.Precision, &utc, &date, &zone)
	setAirScalars(&episode.Air, utc, date, zone)
	return episode, err
}

// SetEpisodeAir sets one accepted Air on the stable episode. The episode row,
// its exact accepted observation, every slot copy and each rollup change in
// one transaction. A call that stores the same air writes nothing.
func (l *Library) SetEpisodeAir(ctx context.Context, id TitleID, episodeID EpisodeID, air Air, expectedRevision int64) (Episode, error) {
	if err := validateAir(air, air.Evidence); err != nil {
		return Episode{}, invalid("episode air", err.Error())
	}
	var out Episode
	err := l.db.Write(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = setEpisodeAirTx(ctx, tx, int64(id), int64(episodeID), air, expectedRevision)
		return err
	})
	return out, err
}

// setEpisodeAirTx stores one accepted Air observation and scalar on the exact
// canonical episode inside the caller's transaction.
func setEpisodeAirTx(ctx context.Context, tx *sql.Tx, titleID, episodeID int64, air Air, expectedRevision int64) (Episode, error) {
	var out Episode
	var airUTC sql.NullInt64
	var sourceDate, sourceZone sql.NullString
	err := tx.QueryRowContext(ctx, `
		SELECT id, title_id, ord, revision, season, number, air_precision, air_utc, air_source_date, air_source_zone
		FROM episode WHERE title_id = ? AND id = ?`, titleID, episodeID).
		Scan(&out.ID, &out.TitleID, &out.Ord, &out.Revision, &out.Season, &out.Number,
			&out.Air.Precision, &airUTC, &sourceDate, &sourceZone)
	if err != nil {
		return out, notFound(err, "title "+strconv.FormatInt(titleID, 10)+" episode "+strconv.FormatInt(episodeID, 10))
	}
	if expectedRevision > 0 && expectedRevision != out.Revision {
		return out, fmt.Errorf("%w: episode %d revision %d, want %d", ErrIdentityConflict, episodeID, out.Revision, expectedRevision)
	}
	if sameAir(out.Air, air, airUTC, sourceDate, sourceZone) {
		return out, nil
	}
	observationID, err := insertAirObservation(ctx, tx, titleID, episodeID, air, "")
	if err != nil {
		return out, err
	}
	utc, date, zone := airColumns(air)
	if _, err := tx.ExecContext(ctx, `
		UPDATE episode SET air_utc = ?, air_precision = ?, air_source_date = ?, air_source_zone = ?,
			air_observation_id = ?, air_observation_revision = 1, air_committed_at = ?, revision = revision + 1
		WHERE id = ? AND title_id = ?`,
		utc, air.Precision, date, zone, observationID, air.Evidence.FetchedAt, episodeID, titleID); err != nil {
		return out, err
	}
	out.Air = air
	out.Revision++
	slots, err := titleSlots(ctx, tx, titleID)
	if err != nil {
		return out, err
	}
	for _, s := range slots {
		if _, err := tx.ExecContext(ctx, qSlotEpisodeAirSet, utc, s.id, episodeID); err != nil {
			return out, err
		}
		if err := applyRollup(ctx, tx, titleID, s.id, counts{}); err != nil {
			return out, err
		}
	}
	return out, nil
}

// insertProviderLink records the admitted provider episode identity with the
// exact evidence it was accepted under.
func insertProviderLink(ctx context.Context, tx *sql.Tx, titleID, episodeID int64, e EpisodeSpec) error {
	payload := `{}`
	origin, admission, admissionRevision := "source", e.Evidence.SourceRef, e.Evidence.FetchedAt
	if admission == "" {
		admission = e.Provider.Provider + ":season"
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO episode_provider_link (revision, title_id, episode_id, provider, provider_id, verified_at,
			payload, origin, admission_ref, admission_revision, access_partition_digest, configuration_revision,
			eligibility, eligibility_revision, acquired_at)
		VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, ?, 'current', 1, ?)
		ON CONFLICT (title_id, provider, provider_id) DO UPDATE SET revision = revision + 1`,
		titleID, episodeID, e.Provider.Provider, e.Provider.ID, e.Evidence.FetchedAt,
		payload, origin, admission, admissionRevision, e.Evidence.ConfigurationRevision, e.Evidence.FetchedAt)
	return err
}

// insertAirObservation stores the accepted Air observation for the episode and
// returns its stable id.
func insertAirObservation(ctx context.Context, tx *sql.Tx, titleID, episodeID int64, air Air, providerID string) (int64, error) {
	provider := air.Evidence.Provider
	if providerID == "" {
		if err := tx.QueryRowContext(ctx, `
			SELECT provider, provider_id FROM episode_provider_link
			WHERE title_id = ? AND episode_id = ? AND provider = ? ORDER BY id LIMIT 1`,
			titleID, episodeID, air.Evidence.Provider).
			Scan(&provider, &providerID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return 0, fmt.Errorf("%w: episode %d has no verified provider identity", ErrIdentityConflict, episodeID)
			}
			return 0, err
		}
	}
	utc, date, zone := airColumns(air)
	res, err := tx.ExecContext(ctx, `
		INSERT INTO episode_metadata_observation (revision, title_id, episode_id, provider, provider_id,
			air_precision, air_source_date, air_utc_seconds, air_source_zone, air_committed_at,
			payload, origin, admission_ref, admission_revision, access_partition_digest,
			configuration_revision, eligibility, eligibility_revision, acquired_at)
		VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, '{}', 'source', ?, ?, NULL, ?, 'current', 1, ?)`,
		titleID, episodeID, provider, providerID,
		air.Precision, date, utc, zone, air.Evidence.FetchedAt,
		air.Evidence.SourceRef, air.Evidence.FetchedAt, air.Evidence.ConfigurationRevision, air.Evidence.FetchedAt)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO episode_metadata_active (episode_id, title_id, observation_id, observation_revision)
		VALUES (?, ?, ?, 1)
		ON CONFLICT (episode_id) DO UPDATE SET observation_id = excluded.observation_id`,
		episodeID, titleID, id); err != nil {
		return 0, err
	}
	return id, nil
}

func airColumns(air Air) (utc, date, zone any) {
	switch air.Precision {
	case AirInstant:
		return air.SourceUTC, nil, nullableText(air.SourceZone)
	case AirDate:
		return nil, air.SourceDate, nil
	default:
		return nil, nil, nil
	}
}

func nullableText(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func setAirScalars(air *Air, utc sql.NullInt64, date, zone sql.NullString) {
	if air.Precision == AirInstant && utc.Valid {
		air.SourceUTC = utc.Int64
	}
	if air.Precision == AirDate && date.Valid {
		air.SourceDate = date.String
	}
	if zone.Valid {
		air.SourceZone = zone.String
	}
}

func sameAir(stored, want Air, utc sql.NullInt64, date, zone sql.NullString) bool {
	storedAir := stored
	setAirScalars(&storedAir, utc, date, zone)
	return storedAir.Precision == want.Precision && storedAir.SourceUTC == want.SourceUTC &&
		storedAir.SourceDate == want.SourceDate && storedAir.SourceZone == want.SourceZone
}

// The slot-state statements; TestIndexedQueryPlans reads their plans.
const (
	qSlotEpisodeRow = `SELECT se.title_id, se.monitored, se.state, se.size_bytes, e.revision
		FROM slot_episode se JOIN episode e ON e.id = se.episode_id AND e.title_id = se.title_id
		WHERE se.slot_id = ? AND se.episode_id = ?`
	qSlotEpisodeSet = `UPDATE slot_episode SET monitored = ?, state = ?, size_bytes = ?
		WHERE slot_id = ? AND episode_id = ?`
	qMovieRow = `SELECT s.title_id, s.monitored, s.media_state, COALESCE(s.size_bytes, 0)
		FROM slot s JOIN title t ON t.id = s.title_id WHERE s.id = ? AND t.kind = 'movie'`
	qMovieSet          = `UPDATE slot SET media_state = ?, size_bytes = ? WHERE id = ?`
	qSlotEpisodeAirSet = `UPDATE slot_episode SET air_utc = ? WHERE slot_id = ? AND episode_id = ?`
)

// SetSlotEpisode sets monitoring, state and size of one slot's episode row. Other slots are untouched.
// A call that changes nothing writes nothing.
func (l *Library) SetSlotEpisode(ctx context.Context, c SlotEpisodeChange) error {
	if err := checkState(c.State, c.SizeBytes); err != nil {
		return err
	}
	if c.EpisodeID < 1 {
		return invalid("episode", "a positive canonical episode id is required")
	}
	return l.db.Write(ctx, func(tx *sql.Tx) error { return setSlotEpisode(ctx, tx, c) })
}

// setSlotEpisode is SetSlotEpisode inside the caller's transaction: the row
// and its slot's rollup change together.
func setSlotEpisode(ctx context.Context, tx *sql.Tx, c SlotEpisodeChange) error {
	titleID, delta, changed, err := setSlotEpisodeRow(ctx, tx, c)
	if err != nil || !changed {
		return err
	}
	return applyRollup(ctx, tx, titleID, int64(c.SlotID), delta)
}

// setSlotEpisodeRow writes one slot_episode row inside the caller's
// transaction and returns the rollup count delta it adds; changed is false
// when the stored values already match and nothing was written. The caller
// applies the rollup, alone or coalesced with sibling changes.
func setSlotEpisodeRow(ctx context.Context, tx *sql.Tx, c SlotEpisodeChange) (titleID int64, delta counts, changed bool, err error) {
	var monitored, size, revision int64
	var state string
	err = tx.QueryRowContext(ctx, qSlotEpisodeRow, int64(c.SlotID), int64(c.EpisodeID)).
		Scan(&titleID, &monitored, &state, &size, &revision)
	if err != nil {
		return 0, counts{}, false, notFound(err, fmt.Sprintf("slot %d episode %d", c.SlotID, c.EpisodeID))
	}
	if c.ExpectedRevision > 0 && c.ExpectedRevision != revision {
		return 0, counts{}, false, fmt.Errorf("%w: slot %d episode %d revision %d, want %d",
			ErrIdentityConflict, c.SlotID, c.EpisodeID, revision, c.ExpectedRevision)
	}
	if monitored == int64(b2i(c.Monitored)) && state == c.State && size == c.SizeBytes {
		return titleID, counts{}, false, nil
	}
	if _, err := tx.ExecContext(ctx, qSlotEpisodeSet,
		b2i(c.Monitored), c.State, c.SizeBytes, int64(c.SlotID), int64(c.EpisodeID)); err != nil {
		return 0, counts{}, false, err
	}
	delta = markCounts(int64(b2i(c.Monitored)), c.State, c.SizeBytes).minus(markCounts(monitored, state, size))
	return titleID, delta, true, nil
}

// setSlotEpisodes writes many slot_episode changes inside the caller's
// transaction, coalescing each affected slot to one applyRollup: rows are
// written first, their deltas summed per slot, and the rollup applied once.
// A slot whose changes are all already stored gets no rollup update.
func setSlotEpisodes(ctx context.Context, tx *sql.Tx, changes []SlotEpisodeChange) error {
	type pending struct {
		title   int64
		delta   counts
		changed bool
	}
	bySlot := make(map[int64]*pending, len(changes))
	var order []int64
	for _, c := range changes {
		titleID, delta, changed, err := setSlotEpisodeRow(ctx, tx, c)
		if err != nil {
			return err
		}
		p, ok := bySlot[int64(c.SlotID)]
		if !ok {
			p = &pending{title: titleID}
			bySlot[int64(c.SlotID)] = p
			order = append(order, int64(c.SlotID))
		}
		p.delta = p.delta.plus(delta)
		p.changed = p.changed || changed
	}
	for _, slotID := range order {
		p := bySlot[slotID]
		if p.changed {
			if err := applyRollup(ctx, tx, p.title, slotID, p.delta); err != nil {
				return err
			}
		}
	}
	return nil
}

// SetMovieSlot sets the media state and size of a movie slot. A call that
// changes nothing writes nothing.
func (l *Library) SetMovieSlot(ctx context.Context, c MovieSlotChange) error {
	if err := checkState(c.State, c.SizeBytes); err != nil {
		return err
	}
	return l.db.Write(ctx, func(tx *sql.Tx) error { return setMovieSlot(ctx, tx, c) })
}

// setMovieSlot is SetMovieSlot inside the caller's transaction.
func setMovieSlot(ctx context.Context, tx *sql.Tx, c MovieSlotChange) error {
	var titleID, monitored, size int64
	var state sql.NullString
	err := tx.QueryRowContext(ctx, qMovieRow, int64(c.SlotID)).
		Scan(&titleID, &monitored, &state, &size)
	if err != nil {
		return notFound(err, "movie slot "+strconv.FormatInt(int64(c.SlotID), 10))
	}
	if state.String == c.State && size == c.SizeBytes {
		return nil
	}
	if _, err := tx.ExecContext(ctx, qMovieSet, c.State, c.SizeBytes, int64(c.SlotID)); err != nil {
		return err
	}
	delta := markCounts(monitored, c.State, c.SizeBytes)
	if state.Valid { // a slot that never had a state contributes nothing yet
		delta = delta.minus(markCounts(monitored, state.String, size))
	}
	return applyRollup(ctx, tx, titleID, int64(c.SlotID), delta)
}

// initSlotState starts a new slot: a movie slot is missing, a series slot gets
// one row per existing episode. The slot's rollup row already exists (the slot
// trigger made it); this brings it up to the rows written here.
func initSlotState(ctx context.Context, tx *sql.Tx, slotID, titleID int64, kind string) error {
	var monitored int64
	if err := tx.QueryRowContext(ctx, `SELECT monitored FROM slot WHERE id = ?`, slotID).Scan(&monitored); err != nil {
		return err
	}
	if kind == kindMovie {
		if _, err := tx.ExecContext(ctx, `UPDATE slot SET media_state = 'missing', size_bytes = 0 WHERE id = ?`, slotID); err != nil {
			return err
		}
		return applyRollup(ctx, tx, titleID, slotID, markCounts(monitored, stateMissing, 0))
	}
	return fillSlotEpisodes(ctx, tx, titleID, slotID, monitored, 0)
}

// slotMonitor is a slot of a title with its monitoring.
type slotMonitor struct{ id, monitored int64 }

// titleSlots lists the slots of the title.
func titleSlots(ctx context.Context, tx *sql.Tx, titleID int64) ([]slotMonitor, error) {
	var slots []slotMonitor
	rows, err := tx.QueryContext(ctx, `SELECT id, monitored FROM slot WHERE title_id = ?`, titleID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var s slotMonitor
		if err := rows.Scan(&s.id, &s.monitored); err != nil {
			_ = rows.Close()
			return nil, err
		}
		slots = append(slots, s)
	}
	return slots, errors.Join(rows.Err(), rows.Close())
}

// fillEpisodeRows gives every slot of the title a missing row for each
// episode with id > afterEpisodeID.
func fillEpisodeRows(ctx context.Context, tx *sql.Tx, titleID, afterEpisodeID int64) error {
	slots, err := titleSlots(ctx, tx, titleID)
	if err != nil {
		return err
	}
	for _, s := range slots {
		if err := fillSlotEpisodes(ctx, tx, titleID, s.id, s.monitored, afterEpisodeID); err != nil {
			return err
		}
	}
	return nil
}

// fillSlotEpisodes inserts a missing, unsized row into slotID for every
// episode of its title with id > afterEpisodeID and adds those rows to the
// slot's rollup. Rows start monitored as their slot is.
func fillSlotEpisodes(ctx context.Context, tx *sql.Tx, titleID, slotID, monitored, afterEpisodeID int64) error {
	res, err := tx.ExecContext(ctx, `INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state, size_bytes, air_utc)
		SELECT s.id, e.id, e.title_id, e.ord, s.monitored, 'missing', 0, e.air_utc
		FROM slot s JOIN episode e ON e.title_id = s.title_id
		WHERE s.id = ? AND e.id > ?`, slotID, afterEpisodeID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return err
	}
	return applyRollup(ctx, tx, titleID, slotID, counts{episodes: n, monitored: n * monitored, missing: n})
}

func checkState(state string, size int64) error {
	switch state {
	case stateMissing, stateOnDisk, stateUpgrade, stateLive, stateUnaired:
	default:
		return invalid("state", "must be missing, on_disk, upgrade, live or unaired")
	}
	if size < 0 {
		return invalid("size_bytes", "is negative")
	}
	return nil
}

// ProviderRef is one verified provider identity for a series or an episode.
// ID is a canonical positive decimal string; no floating-point form exists.
type ProviderRef struct {
	Provider string
	ID       string
}

// SeriesReadContext is the exact resolved scope a provider page was requested
// under. The adapter builds it from the endpoint and configuration, never from
// a browser request body.
type SeriesReadContext struct {
	Series          ProviderRef
	RequestedOrder  string
	RequestedSeason int
	Language        string
	Representation  string
	ConfigRevision  int64
	SourceRef       string
}

// Enumeration values of one catalogue observation. A single season page is
// always partial; complete requires adapter-owned whole-catalogue evidence.
const (
	EnumerationPartial  = "partial"
	EnumerationComplete = "complete"
)

// Air precision values. An instant carries UTC seconds; a date carries a
// calendar source date and no instant; unknown carries neither and never
// implies a release.
const (
	AirInstant = "instant"
	AirDate    = "date"
	AirUnknown = "unknown"
)

// SourceEvidence is the acquisition lineage one normalized fact retains. The
// transport facts map exactly from metadata.SeriesPageEvidence; a decoder
// timestamp or local revision never substitutes for them.
type SourceEvidence struct {
	Provider              string
	APIVersion            string
	SourceRef             string
	InputSHA256           string
	FetchedAt             int64
	ProviderRevision      string
	ConfigurationRevision int64
	Language              string
	Representation        string
	CacheState            string
	RevalidatedAt         int64
}

// Air is one episode airing with its precision and source lineage.
type Air struct {
	Precision  string
	SourceDate string
	SourceUTC  int64
	SourceZone string
	Evidence   SourceEvidence
}

// EpisodeObservation is one decoded provider episode.
type EpisodeObservation struct {
	ProviderID string
	Season     int
	Number     int
	Air        Air
	Name       *string
	Overview   *string
}

// CatalogueObservation is one decoded provider season page. It is a proposal
// input, not an authority: no observed order, complete enumeration or removal
// is inferred from a single page.
type CatalogueObservation struct {
	Series         ProviderRef
	RequestedOrder string
	ObservedOrder  string
	Episodes       []EpisodeObservation
	Enumeration    string
	Evidence       SourceEvidence
}

// CanonicalEpisode is one existing canonical episode with its verified
// provider crosswalk. ProviderID is empty for a legacy unverified row.
type CanonicalEpisode struct {
	EpisodeID  int64
	Season     int
	Number     int
	Provider   string
	ProviderID string
}

// SeriesAuthoritySnapshot is the canonical authority and crosswalk a proposal
// is prepared against. It is input only; preparation never writes it.
type SeriesAuthoritySnapshot struct {
	TitleID          int64
	Revision         int64
	State            string
	SelectedProvider string
	ActiveOrder      string
	Episodes         []CanonicalEpisode
}

// Dispositions of one proposed correspondence entry.
const (
	DispositionMatched   = "matched"
	DispositionNew       = "new"
	DispositionAmbiguous = "ambiguous"
	DispositionRemoved   = "removed"
)

// Proposal admission values. A proposal grants no write or activation.
const (
	AdmissionStage       = "stage"
	AdmissionReview      = "review"
	AdmissionUnsupported = "unsupported"
)

// ProposalEntry is one observed episode and how it corresponds to canonical
// state. EpisodeID is set only for a provider-identity match.
type ProposalEntry struct {
	Disposition string
	Season      int
	Number      int
	ProviderID  string
	EpisodeID   int64
}

// CatalogueProposal is a bounded correspondence proposal prepared from one
// observation and the current authority snapshot. Review blocks activation.
type CatalogueProposal struct {
	BaseRevision int64
	Admission    string
	Reason       string
	Entries      []ProposalEntry
}

// Token is one bounded configuration identity used by a resource key.
type Token string

// ResourceKind is one closed keyed-fence resource kind.
type ResourceKind string

// ResourceKey names one fenced resource and the revision the writer expects.
// Exactly one identity arm is present: a rooted token for root/path_mapping,
// otherwise the owning local ID.
type ResourceKey struct {
	Kind             ResourceKind
	LocalID          *int64
	TokenID          *Token
	ExpectedRevision int64
}

func (e EpisodeSpec) validate() error {
	if e.Season < 0 || e.Season > maxSeason || e.Number < 0 || e.Number > maxNumber {
		return invalid("episode", "season or number out of range")
	}
	if e.Provider.Provider == "" {
		return invalid("episode provider", "a provider identity is required")
	}
	if _, ok := canonicalPositive(e.Provider.ID); !ok {
		return invalid("episode provider id", "must be a positive canonical decimal")
	}
	if err := validateAir(e.Air, e.Evidence); err != nil {
		return invalid("episode air", err.Error())
	}
	if err := validateSourceEvidence(e.Evidence); err != nil {
		return invalid("episode evidence", err.Error())
	}
	return nil
}
