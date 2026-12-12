package metadata

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// MovieFacts are the provider-owned scalar facts of one movie. They are written
// beside the canonical title and never override its identity, memberships,
// monitoring or media. Year and runtime are absent when the provider did not
// state them.
type MovieFacts struct {
	TMDBID         int64
	Title          string
	Year           *int
	Overview       string
	PosterPath     string
	BackdropPath   string
	RuntimeMinutes int
}

// MetadataID is the canonical title metadata id of a TMDB movie.
func MetadataID(tmdbID int64) string { return "tmdb:" + strconv.FormatInt(tmdbID, 10) }

// ParseTMDBID reads the numeric TMDB id of a canonical movie metadata id.
func ParseTMDBID(metadataID string) (int64, bool) {
	provider, id, ok := strings.Cut(metadataID, ":")
	if !ok || provider != "tmdb" {
		return 0, false
	}
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

// The refresh window and the two admitted source bindings. A provider fact is
// usable only while the current observation is inside this window and the
// stored binding matches the request that asks for it.
const (
	RefreshInterval              = 180 * 24 * time.Hour
	DefaultConfigurationRevision = 1
	MovieRepresentation          = "tmdb.movie.v1"
)

// refreshWindowSeconds is the one admitted window every writer stores, derived
// from RefreshInterval so the read, the writer and the scheduled sweep cannot
// disagree about when source content closes.
const refreshWindowSeconds = int64(RefreshInterval / time.Second)

type sourceBinding struct {
	ConfigurationRevision int64
	Representation        string
}

func defaultBinding() sourceBinding {
	return sourceBinding{ConfigurationRevision: DefaultConfigurationRevision, Representation: MovieRepresentation}
}

// ApplyMovieFacts writes the provider projection in the caller's transaction.
// The canonical name follows the provider title; identity, membership,
// monitoring and media are untouched.
func ApplyMovieFacts(ctx context.Context, tx *sql.Tx, titleID int64, facts MovieFacts) error {
	return applyMovieFactsAt(ctx, tx, titleID, facts, defaultBinding(), time.Now())
}

func applyMovieFactsAt(ctx context.Context, tx *sql.Tx, titleID int64, facts MovieFacts, binding sourceBinding, now time.Time) error {
	current, err := readRefreshHeader(ctx, tx, titleID)
	if err != nil {
		return err
	}
	// A terminated source window never reopens, and an independently owned
	// observation never becomes source authority. A first apply and an expired
	// reacquisition both pass; termination and independence are refused before
	// the title row is touched.
	if current.observationID != 0 && (current.eligibility == "terminated" || current.origin == "independent") {
		return ErrRightsUnavailable
	}
	var year sql.NullInt64
	if facts.Year != nil {
		year = sql.NullInt64{Int64: int64(*facts.Year), Valid: true}
	}
	res, err := tx.ExecContext(ctx, `UPDATE title
		SET name = ?, year = ?, overview = ?, poster_path = ?, backdrop_path = ?, metadata_state = 'known', revision = revision + 1
		WHERE id = ? AND kind = 'movie'`, facts.Title, year, facts.Overview, facts.PosterPath, facts.BackdropPath, titleID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return fmt.Errorf("%w: title %d", ErrNotFound, titleID)
	}
	return refreshTitleEligibility(ctx, tx, titleID, MetadataID(facts.TMDBID), binding, now)
}

// refreshTitleEligibility advances the one selected provider-identity
// observation and its window. A refresh, a first apply and a successful
// reacquisition all pass through this writer; an expiry is written separately
// and never renewed here.
func refreshTitleEligibility(ctx context.Context, tx *sql.Tx, titleID int64, metadataID string, binding sourceBinding, now time.Time) error {
	if binding.ConfigurationRevision < 1 || binding.Representation == "" {
		return fmt.Errorf("%w: source binding", ErrProvider)
	}
	fact, err := json.Marshal(Fact[string]{State: FactKnown, Value: metadataID, Source: "tmdb"})
	if err != nil {
		return err
	}
	sourceContext, err := json.Marshal(map[string]any{
		"provider": "tmdb", "endpoint": "movie", "representation": binding.Representation,
		"configurationRevision": binding.ConfigurationRevision,
	})
	if err != nil {
		return err
	}
	nowUnix := now.Unix()
	if err := advanceSourceClock(ctx, tx, nowUnix); err != nil {
		return err
	}
	expiresAt := nowUnix + refreshWindowSeconds
	var id, revision int64
	err = tx.QueryRowContext(ctx, `SELECT id, revision FROM metadata_title_observation
		WHERE title_id = ? AND field = 'metadata_id' ORDER BY id DESC LIMIT 1`, titleID).Scan(&id, &revision)
	switch {
	case err == nil:
		res, err := tx.ExecContext(ctx, `UPDATE metadata_title_observation
			SET revision = revision + 1, fact = ?, source_context = ?, eligibility = 'current',
				eligibility_revision = eligibility_revision + 1,
				acquired_at = ?, expires_at = ?,
				origin = 'source', admission_ref = 'tmdb.movie', configuration_revision = ?
			WHERE id = ? AND origin != 'independent' AND eligibility != 'terminated'`,
			string(fact), string(sourceContext), nowUnix, expiresAt, binding.ConfigurationRevision, id)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return ErrRightsUnavailable
		}
	case errors.Is(err, sql.ErrNoRows):
		res, err := tx.ExecContext(ctx, `INSERT INTO metadata_title_observation
			(revision, title_id, field, fact, source_context, eligibility, eligibility_revision,
			 acquired_at, expires_at, origin, admission_ref, configuration_revision)
			VALUES (1, ?, 'metadata_id', ?, ?, 'current', 1, ?, ?, 'source', 'tmdb.movie', ?)`,
			titleID, string(fact), string(sourceContext), nowUnix, expiresAt, binding.ConfigurationRevision)
		if err != nil {
			return err
		}
		if id, err = res.LastInsertId(); err != nil {
			return err
		}
	default:
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE title SET metadata_observation_id = ?, metadata_field = 'metadata_id'
		WHERE id = ? AND kind = 'movie'`, id, titleID)
	return err
}

// advanceSourceClock retains the latest wall-clock instant a source-bearing
// write observed. A clock that later falls behind this floor is uncertain and
// never reopens an expired or terminated observation.
func advanceSourceClock(ctx context.Context, tx *sql.Tx, at int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO metadata_source_clock (id, revision, high_water_utc)
		VALUES (1, 1, ?)
		ON CONFLICT (id) DO UPDATE SET
			revision = revision + 1,
			high_water_utc = MAX(high_water_utc, excluded.high_water_utc)`, at)
	return err
}

// ReadMovieFacts reads the stored provider projection.
func ReadMovieFacts(ctx context.Context, tx *sql.Tx, titleID int64) (MovieFacts, error) {
	var metadataID, title sql.NullString
	var year sql.NullInt64
	var overview, poster, backdrop string
	err := tx.QueryRowContext(ctx, `SELECT metadata_id, name, year, overview, poster_path, backdrop_path
		FROM title WHERE id = ? AND kind = 'movie'`, titleID).
		Scan(&metadataID, &title, &year, &overview, &poster, &backdrop)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return MovieFacts{}, fmt.Errorf("%w: title %d", ErrNotFound, titleID)
		}
		return MovieFacts{}, err
	}
	facts := MovieFacts{Title: title.String, Overview: overview, PosterPath: poster, BackdropPath: backdrop}
	if metadataID.Valid {
		if id, ok := ParseTMDBID(metadataID.String); ok {
			facts.TMDBID = id
		}
	}
	if year.Valid {
		y := int(year.Int64)
		facts.Year = &y
	}
	return facts, nil
}

// SetMetadataState marks the source projection stale or unavailable without
// touching any independent local state. A stale projection stays readable; an
// unavailable one keeps the last independent values and withholds provider
// content from a refresh until valid access returns.
func SetMetadataState(ctx context.Context, tx *sql.Tx, titleID int64, state string) error {
	switch state {
	case "known", "stale", "unavailable":
	default:
		return fmt.Errorf("metadata: unknown state %q", state)
	}
	_, err := tx.ExecContext(ctx, `UPDATE title SET metadata_state = ?, revision = revision + 1
		WHERE id = ? AND kind = 'movie'`, state, titleID)
	return err
}

// ReleaseType is one observed release channel. The provider names many finer
// kinds; this owner keeps the three a movie schedule needs.
type ReleaseType string

const (
	ReleaseCinema   ReleaseType = "cinema"
	ReleaseDigital  ReleaseType = "digital"
	ReleasePhysical ReleaseType = "physical"
)

// ReleaseFact is one provider release observation. Known false means the
// provider stated no usable date for that channel; no date is invented.
type ReleaseFact struct {
	Type     ReleaseType
	Known    bool
	Date     string // UTC calendar day, YYYY-MM-DD
	Premiere int64  // unix seconds, zero when absent
}

// DecodeReleaseDates parses one bounded TMDB release_dates payload. The first
// observation of each channel wins; a malformed date leaves that channel
// unknown instead of becoming a fabricated instant.
func DecodeReleaseDates(body []byte) ([]ReleaseFact, error) {
	var out struct {
		Results []struct {
			Dates []struct {
				Type  int    `json:"type"`
				Value string `json:"release_date"`
			} `json:"release_dates"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProvider, err)
	}
	seen := make(map[ReleaseType]bool, 3)
	var facts []ReleaseFact
	for _, region := range out.Results {
		for _, d := range region.Dates {
			channel, ok := releaseChannel(d.Type)
			if !ok || seen[channel] {
				continue
			}
			fact := ReleaseFact{Type: channel}
			if day, at, ok := releaseDay(d.Value); ok {
				fact.Known, fact.Date, fact.Premiere = true, day, at
			}
			seen[channel] = true
			facts = append(facts, fact)
		}
	}
	return facts, nil
}

// releaseChannel maps the provider's numeric kinds onto the three channels.
func releaseChannel(kind int) (ReleaseType, bool) {
	switch kind {
	case 1, 2, 3: // premiere and theatrical
		return ReleaseCinema, true
	case 4:
		return ReleaseDigital, true
	case 5:
		return ReleasePhysical, true
	}
	return "", false
}

// releaseDay splits one provider timestamp into its UTC day and unix seconds.
func releaseDay(value string) (string, int64, bool) {
	if len(value) < 10 {
		return "", 0, false
	}
	day := value[:10]
	at, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return "", 0, false
	}
	return day, at.UTC().Unix(), true
}

// MovieReleaseObservation is one release channel as one accepted response
// classified it. A nil field is unobserved by that response; a non-nil unknown
// Fact keeps its explicit unknown state.
type MovieReleaseObservation struct {
	Type     ReleaseType
	Moment   ReleaseFact
	Presence *Fact[bool]
	Status   *Fact[string]
	Premiere *Fact[bool]
	Finale   *Fact[bool]
}

// Fact is one attributed observation. The zero value is unobserved.
type Fact[T any] struct {
	State  string `json:"state"`
	Value  T      `json:"value,omitempty"`
	Source string `json:"source,omitempty"`
}

const (
	FactKnown    = "known"
	FactUnknown  = "unknown"
	FactConflict = "conflict"
)

// MovieObservation is one accepted provider response for a canonical title.
type MovieObservation struct {
	TitleID                int64
	ProviderID             string
	ConfigurationRevision  int64
	RequestedLanguage      string
	Representation         string
	AccessPartitionDigest  string
	EndpointRef            string
	AdmissionRef           string
	InputSHA256            string
	ObservedAt             int64
	AcceptedAt             int64
	SourceRevision         string
	EvidenceOwner          string
	Source                 string
	ReasonCode             string
	ReleaseClassifications []MovieReleaseObservation
}

func factJSON[T any](fact *Fact[T]) (string, error) {
	if fact == nil {
		// A nil field is unobserved by this response, distinct from an explicit
		// unknown the provider stated. The NOT NULL presence column needs valid
		// JSON either way, so the absence carries its own state.
		return `{"state":"unobserved"}`, nil
	}
	if fact.State != FactKnown && fact.State != FactUnknown && fact.State != FactConflict {
		return "", fmt.Errorf("%w: fact state %q", ErrProvider, fact.State)
	}
	body, err := json.Marshal(fact)
	if err != nil {
		return "", err
	}
	if len(body) > 4096 {
		return "", fmt.Errorf("%w: fact exceeds its bound", ErrProvider)
	}
	return string(body), nil
}

// ApplyMovieObservation writes one accepted observation and its release
// classifications in the caller's transaction. An identical accepted input is a
// no-op: it adds no observation and advances no event revision.
func ApplyMovieObservation(ctx context.Context, tx *sql.Tx, obs MovieObservation) error {
	if obs.TitleID < 1 || obs.ProviderID == "" || obs.ConfigurationRevision < 1 || obs.RequestedLanguage == "" ||
		obs.Representation == "" || len(obs.AccessPartitionDigest) != 64 || obs.EndpointRef == "" ||
		obs.AdmissionRef == "" || len(obs.InputSHA256) != 64 || len(obs.ReleaseClassifications) < 1 || len(obs.ReleaseClassifications) > 3 {
		return fmt.Errorf("%w: incomplete movie observation", ErrProvider)
	}
	seen := map[ReleaseType]bool{}
	for _, rel := range obs.ReleaseClassifications {
		if seen[rel.Type] || (rel.Type != ReleaseCinema && rel.Type != ReleaseDigital && rel.Type != ReleasePhysical) {
			return fmt.Errorf("%w: release type %q", ErrProvider, rel.Type)
		}
		seen[rel.Type] = true
	}
	// Read the current rows and decide whether this accepted input changes
	// anything. Presence is never dropped, so a differing accepted observation
	// always advances the affected release row.
	changed := false
	changes := map[ReleaseType]bool{}
	current := map[ReleaseType]struct {
		presence, status, premiere, finale string
		precision, date                    string
		utc                                sql.NullInt64
		revision                           int64
	}{}
	rows, err := tx.QueryContext(ctx, `SELECT release_type, presence_fact, COALESCE(status_fact, ''), COALESCE(premiere_fact, ''), COALESCE(finale_fact, ''),
		precision, COALESCE(source_date, ''), utc_seconds, revision FROM metadata_movie_release_event WHERE title_id = ?`, obs.TitleID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var kind string
		var row struct {
			presence, status, premiere, finale string
			precision, date                    string
			utc                                sql.NullInt64
			revision                           int64
		}
		if err := rows.Scan(&kind, &row.presence, &row.status, &row.premiere, &row.finale, &row.precision, &row.date, &row.utc, &row.revision); err != nil {
			_ = rows.Close()
			return err
		}
		current[ReleaseType(kind)] = row
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, rel := range obs.ReleaseClassifications {
		presence, err := factJSON(rel.Presence)
		if err != nil {
			return err
		}
		status, err := factJSON(rel.Status)
		if err != nil {
			return err
		}
		premiere, err := factJSON(rel.Premiere)
		if err != nil {
			return err
		}
		finale, err := factJSON(rel.Finale)
		if err != nil {
			return err
		}
		precision, date, utc := "unknown", "", sql.NullInt64{}
		if rel.Moment.Known {
			precision, date = "date", rel.Moment.Date
			if rel.Moment.Premiere > 0 {
				precision, date, utc = "instant", "", sql.NullInt64{Int64: rel.Moment.Premiere, Valid: true}
			}
		}
		have, ok := current[rel.Type]
		if ok && have.presence == presence && have.status == status && have.premiere == premiere &&
			have.finale == finale && have.precision == precision && have.date == date && have.utc == utc {
			continue
		}
		changes[rel.Type] = true
		changed = true
	}
	if !changed {
		return nil
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO metadata_movie_observation
		(revision, title_id, provider, provider_id, configuration_revision, requested_language, representation,
		 access_partition_digest, endpoint_ref, admission_ref, input_sha256, observed_at, accepted_at, source_revision)
		VALUES (1, ?, 'tmdb', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''))`,
		obs.TitleID, obs.ProviderID, obs.ConfigurationRevision, obs.RequestedLanguage, obs.Representation,
		obs.AccessPartitionDigest, obs.EndpointRef, obs.AdmissionRef, obs.InputSHA256, obs.ObservedAt, obs.AcceptedAt, obs.SourceRevision)
	if err != nil {
		return err
	}
	observationID, err := res.LastInsertId()
	if err != nil {
		return err
	}
	for _, rel := range obs.ReleaseClassifications {
		if !changes[rel.Type] {
			continue
		}
		presence, err := factJSON(rel.Presence)
		if err != nil {
			return err
		}
		status, err := factJSON(rel.Status)
		if err != nil {
			return err
		}
		premiere, err := factJSON(rel.Premiere)
		if err != nil {
			return err
		}
		finale, err := factJSON(rel.Finale)
		if err != nil {
			return err
		}
		precision, date, utc := "unknown", "", sql.NullInt64{}
		if rel.Moment.Known {
			precision, date = "date", rel.Moment.Date
			if rel.Moment.Premiere > 0 {
				precision, date, utc = "instant", "", sql.NullInt64{Int64: rel.Moment.Premiere, Valid: true}
			}
		}
		var revision int64 = 1
		if have, ok := current[rel.Type]; ok {
			revision = have.revision + 1
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO metadata_movie_release_event
			(title_id, release_type, revision, precision, source_date, utc_seconds, source_zone, evidence_owner, source,
			 source_id, source_revision, input_sha256, observed_at, reason_code, source_observation_id,
			 source_observation_revision, committed_at, presence_fact, status_fact, premiere_fact, finale_fact)
			VALUES (?, ?, ?, ?, NULLIF(?, ''), ?, NULL, ?, ?, ?, NULLIF(?, ''), ?, ?, NULLIF(?, ''), ?, 1, ?, ?, NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''))
			ON CONFLICT (title_id, release_type) DO UPDATE SET
				revision = excluded.revision, precision = excluded.precision, source_date = excluded.source_date,
				utc_seconds = excluded.utc_seconds, source_zone = excluded.source_zone, evidence_owner = excluded.evidence_owner,
				source = excluded.source, source_id = excluded.source_id, source_revision = excluded.source_revision,
				input_sha256 = excluded.input_sha256, observed_at = excluded.observed_at, reason_code = excluded.reason_code,
				source_observation_id = excluded.source_observation_id,
				source_observation_revision = excluded.source_observation_revision, committed_at = excluded.committed_at,
				presence_fact = excluded.presence_fact, status_fact = excluded.status_fact,
				premiere_fact = excluded.premiere_fact, finale_fact = excluded.finale_fact`,
			obs.TitleID, string(rel.Type), revision, precision, date, utc, obs.EvidenceOwner, obs.Source,
			obs.ProviderID, obs.SourceRevision, obs.InputSHA256, obs.ObservedAt, obs.ReasonCode, observationID,
			obs.AcceptedAt, presence, status, premiere, finale); err != nil {
			return err
		}
	}
	return nil
}

// MovieReleaseEvent is one stored release classification with its source and
// accepted-observation identity.
type MovieReleaseEvent struct {
	TitleID             int64
	Type                ReleaseType
	Revision            int64
	Precision           string
	Date                string
	UTC                 *int64
	Presence            string
	Status              string
	Premiere            string
	Finale              string
	CommittedAt         int64
	SourceObservationID int64
}

// ReadMovieReleaseEvents reads 1..500 distinct checked canonical title IDs in
// the caller's transaction, in stable title/release order.
func ReadMovieReleaseEvents(ctx context.Context, tx *sql.Tx, titleIDs []int64) ([]MovieReleaseEvent, error) {
	if len(titleIDs) < 1 || len(titleIDs) > 500 {
		return nil, fmt.Errorf("%w: %d title ids", ErrProvider, len(titleIDs))
	}
	args := make([]any, 0, len(titleIDs))
	for _, id := range titleIDs {
		if id < 1 {
			return nil, fmt.Errorf("%w: title id %d", ErrProvider, id)
		}
		args = append(args, id)
	}
	query := `SELECT title_id, release_type, revision, precision, COALESCE(source_date, ''), utc_seconds,
		presence_fact, COALESCE(status_fact, ''), COALESCE(premiere_fact, ''), COALESCE(finale_fact, ''),
		committed_at, source_observation_id
		FROM metadata_movie_release_event WHERE title_id IN (?` + strings.Repeat(",?", len(args)-1) + `)
		ORDER BY title_id, release_type`
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []MovieReleaseEvent
	for rows.Next() {
		var e MovieReleaseEvent
		var kind string
		var utc sql.NullInt64
		if err := rows.Scan(&e.TitleID, &kind, &e.Revision, &e.Precision, &e.Date, &utc, &e.Presence, &e.Status,
			&e.Premiere, &e.Finale, &e.CommittedAt, &e.SourceObservationID); err != nil {
			return nil, err
		}
		e.Type = ReleaseType(kind)
		if utc.Valid {
			value := utc.Int64
			e.UTC = &value
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
