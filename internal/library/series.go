package library

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/ingest"
	"github.com/ViktorsBaikers/Boxset/internal/metadata"
)

const (
	maxSeasonEpisodes = 500
	tmdbDefaultOrder  = "tmdb_default"
	tmdbProvider      = "tmdb"
)

var (
	// ErrSeriesUnsupported: the requested provider order or profile is outside
	// the one supported TMDB default-season shape. Authority is never switched.
	ErrSeriesUnsupported = errors.New("library: series profile unsupported")
	// ErrSeriesPayload: the provider bytes are malformed, hostile or out of bounds.
	ErrSeriesPayload = errors.New("library: series payload refused")
	// ErrSeriesEvidence: the acquisition lineage is missing or does not match the
	// exact request it claims to answer.
	ErrSeriesEvidence = errors.New("library: series evidence refused")
)

// tmdbSeasonPage is the declared TMDB v3 season-details subset. Identities are
// decoded from their exact JSON number token, never through float64, so a
// quoted or fractional token cannot become an identity.
type tmdbSeasonPage struct {
	ID           json.RawMessage `json:"id"`
	SeasonNumber json.RawMessage `json:"season_number"`
	Episodes     json.RawMessage `json:"episodes"`
}

type tmdbEpisode struct {
	ID            json.RawMessage `json:"id"`
	ShowID        json.RawMessage `json:"show_id"`
	SeasonNumber  json.RawMessage `json:"season_number"`
	EpisodeNumber json.RawMessage `json:"episode_number"`
	AirDate       *string         `json:"air_date"`
	Name          *string         `json:"name"`
	Overview      *string         `json:"overview"`
}

// rawToken is the exact JSON token of one identity field; a missing field has none.
func rawToken(raw json.RawMessage) string { return string(raw) }

func (r SeriesReadContext) pageRequest(sourceRef string) metadata.SeriesPageRequest {
	return metadata.SeriesPageRequest{
		Provider: r.Series.Provider, ProviderID: r.Series.ID,
		Order: r.RequestedOrder, Season: r.RequestedSeason,
		Language: r.Language, Representation: r.Representation,
		ConfigRevision: r.ConfigRevision, SourceRef: sourceRef,
	}
}

func (r SeriesReadContext) sourceID() string {
	return "series:" + r.Series.ID + ":season:" + strconv.Itoa(r.RequestedSeason)
}

func (r SeriesReadContext) validate() (int64, error) {
	if r.Series.Provider != tmdbProvider || r.RequestedOrder != tmdbDefaultOrder {
		return 0, fmt.Errorf("%w: %s/%s", ErrSeriesUnsupported, r.Series.Provider, r.RequestedOrder)
	}
	seriesID, ok := canonicalPositive(r.Series.ID)
	if !ok {
		return 0, fmt.Errorf("%w: series identity", ErrSeriesPayload)
	}
	if r.RequestedSeason < 0 || r.RequestedSeason > maxSeason ||
		r.Language == "" || r.Representation == "" || r.ConfigRevision < 0 {
		return 0, fmt.Errorf("%w: request scope out of range", ErrSeriesPayload)
	}
	return seriesID, nil
}

// canonicalPositive reads one positive canonical decimal identity.
func canonicalPositive(value string) (int64, bool) {
	if value == "" || len(value) > 19 || value[0] < '1' || value[0] > '9' {
		return 0, false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n < 1 {
		return 0, false
	}
	return n, true
}

// canonicalCoordinate reads one nonnegative bounded coordinate token.
func canonicalCoordinate(value string, max int) (int, bool) {
	if value == "" || len(value) > 9 || (len(value) > 1 && value[0] == '0') {
		return 0, false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n < 0 || n > int64(max) {
		return 0, false
	}
	return int(n), true
}

// DecodeTMDBSeason turns one bounded TMDB season page into a precision-safe
// catalogue observation. It never persists, claims completeness or switches
// authority; a single season page is always partial enumeration.
func DecodeTMDBSeason(ctx context.Context, page metadata.SeriesPageResult, read SeriesReadContext) (CatalogueObservation, error) {
	if err := ctx.Err(); err != nil {
		return CatalogueObservation{}, err
	}
	seriesID, err := read.validate()
	if err != nil {
		return CatalogueObservation{}, err
	}
	sourceRef := read.SourceRef
	if sourceRef == "" {
		sourceRef = read.sourceID()
	}
	if page.Request != read.pageRequest(sourceRef) {
		return CatalogueObservation{}, fmt.Errorf("%w: request scope mismatch", ErrSeriesEvidence)
	}
	evidence, err := sourceEvidence(page, read, sourceRef)
	if err != nil {
		return CatalogueObservation{}, err
	}
	digest := sha256.Sum256(page.Body)
	if hex.EncodeToString(digest[:]) != evidence.InputSHA256 {
		return CatalogueObservation{}, fmt.Errorf("%w: body does not match its evidence", ErrSeriesEvidence)
	}
	var raw tmdbSeasonPage
	if err := ingest.JSON(page.Body, &raw); err != nil {
		return CatalogueObservation{}, fmt.Errorf("%w: %v", ErrSeriesPayload, err)
	}
	if _, ok := canonicalPositive(rawToken(raw.ID)); !ok {
		return CatalogueObservation{}, fmt.Errorf("%w: season identity", ErrSeriesPayload)
	}
	season, ok := canonicalCoordinate(rawToken(raw.SeasonNumber), maxSeason)
	if !ok || season != read.RequestedSeason {
		return CatalogueObservation{}, fmt.Errorf("%w: season number", ErrSeriesPayload)
	}
	if len(raw.Episodes) == 0 || string(raw.Episodes) == "null" {
		return CatalogueObservation{}, fmt.Errorf("%w: episodes", ErrSeriesPayload)
	}
	var episodes []tmdbEpisode
	if err := json.Unmarshal(raw.Episodes, &episodes); err != nil {
		return CatalogueObservation{}, fmt.Errorf("%w: episodes shape", ErrSeriesPayload)
	}
	if len(episodes) > maxSeasonEpisodes {
		return CatalogueObservation{}, fmt.Errorf("%w: %d episodes over the bound", ErrSeriesPayload, len(episodes))
	}
	observed := make([]EpisodeObservation, 0, len(episodes))
	ids := make(map[string]bool, len(episodes))
	coordinates := make(map[string]bool, len(episodes))
	for _, episode := range episodes {
		id, ok := canonicalPositive(rawToken(episode.ID))
		if !ok {
			return CatalogueObservation{}, fmt.Errorf("%w: episode identity", ErrSeriesPayload)
		}
		show, ok := canonicalPositive(rawToken(episode.ShowID))
		if !ok || show != seriesID {
			return CatalogueObservation{}, fmt.Errorf("%w: episode series", ErrSeriesPayload)
		}
		episodeSeason, ok := canonicalCoordinate(rawToken(episode.SeasonNumber), maxSeason)
		if !ok || episodeSeason != read.RequestedSeason {
			return CatalogueObservation{}, fmt.Errorf("%w: episode season", ErrSeriesPayload)
		}
		number, ok := canonicalCoordinate(rawToken(episode.EpisodeNumber), maxNumber)
		if !ok {
			return CatalogueObservation{}, fmt.Errorf("%w: episode number", ErrSeriesPayload)
		}
		air, err := decodeAir(episode.AirDate, evidence)
		if err != nil {
			return CatalogueObservation{}, err
		}
		providerID := strconv.FormatInt(id, 10)
		coordinate := strconv.Itoa(episodeSeason) + ":" + strconv.Itoa(number)
		if ids[providerID] || coordinates[coordinate] {
			return CatalogueObservation{}, fmt.Errorf("%w: duplicate episode identity", ErrSeriesPayload)
		}
		ids[providerID] = true
		coordinates[coordinate] = true
		observed = append(observed, EpisodeObservation{
			ProviderID: providerID, Season: episodeSeason, Number: number,
			Air: air, Name: episode.Name, Overview: episode.Overview,
		})
	}
	sort.Slice(observed, func(i, j int) bool {
		a, b := observed[i], observed[j]
		if a.Season != b.Season {
			return a.Season < b.Season
		}
		if a.Number != b.Number {
			return a.Number < b.Number
		}
		return a.ProviderID < b.ProviderID
	})
	return CatalogueObservation{
		Series:         ProviderRef{Provider: tmdbProvider, ID: strconv.FormatInt(seriesID, 10)},
		RequestedOrder: read.RequestedOrder,
		ObservedOrder:  "",
		Episodes:       observed,
		Enumeration:    EnumerationPartial,
		Evidence:       evidence,
	}, nil
}

// sourceEvidence maps one transport result onto the normalized lineage and
// refuses any scope that does not answer exactly this request.
func sourceEvidence(page metadata.SeriesPageResult, read SeriesReadContext, sourceRef string) (SourceEvidence, error) {
	body := page.Evidence
	evidence := SourceEvidence{
		Provider:              body.Provider,
		APIVersion:            body.APIVersion,
		SourceRef:             body.SourceRef,
		InputSHA256:           body.Provenance.InputSHA256,
		FetchedAt:             body.ObservedAt,
		ProviderRevision:      body.SourceRevision,
		ConfigurationRevision: body.ConfigurationRevision,
		Language:              body.Language,
		Representation:        body.Representation,
		CacheState:            string(body.CacheState),
		RevalidatedAt:         body.RevalidatedAt,
	}
	if err := validateSourceEvidence(evidence); err != nil {
		return SourceEvidence{}, err
	}
	switch {
	case evidence.Provider != tmdbProvider:
		return SourceEvidence{}, fmt.Errorf("%w: provider", ErrSeriesEvidence)
	case evidence.SourceRef != sourceRef, page.SourceRef != sourceRef:
		return SourceEvidence{}, fmt.Errorf("%w: source reference", ErrSeriesEvidence)
	case page.APIVersion != evidence.APIVersion:
		return SourceEvidence{}, fmt.Errorf("%w: api version", ErrSeriesEvidence)
	case body.Provenance.Owner != "provider", body.Provenance.Source != tmdbProvider:
		return SourceEvidence{}, fmt.Errorf("%w: provenance owner", ErrSeriesEvidence)
	case body.Provenance.SourceID != read.sourceID():
		return SourceEvidence{}, fmt.Errorf("%w: provenance subject", ErrSeriesEvidence)
	case evidence.ConfigurationRevision != read.ConfigRevision,
		evidence.Language != read.Language,
		evidence.Representation != read.Representation:
		return SourceEvidence{}, fmt.Errorf("%w: acquisition scope", ErrSeriesEvidence)
	}
	return evidence, nil
}

// validateSourceEvidence checks the lineage of one normalized fact: a known
// cache state, a real acquisition time, a bounded digest and a revalidation
// that never precedes acquisition.
func validateSourceEvidence(evidence SourceEvidence) error {
	switch evidence.CacheState {
	case string(metadata.CacheNetwork), string(metadata.CacheHit),
		string(metadata.CacheRevalidated), string(metadata.CacheStale):
	default:
		return fmt.Errorf("%w: cache state", ErrSeriesEvidence)
	}
	if evidence.Provider == "" || evidence.APIVersion == "" || evidence.SourceRef == "" {
		return fmt.Errorf("%w: source identity", ErrSeriesEvidence)
	}
	if evidence.FetchedAt <= 0 {
		return fmt.Errorf("%w: acquisition time", ErrSeriesEvidence)
	}
	if evidence.RevalidatedAt != 0 && evidence.RevalidatedAt < evidence.FetchedAt {
		return fmt.Errorf("%w: revalidation time", ErrSeriesEvidence)
	}
	if len(evidence.InputSHA256) != 64 || strings.ToLower(evidence.InputSHA256) != evidence.InputSHA256 {
		return fmt.Errorf("%w: input digest", ErrSeriesEvidence)
	}
	if _, err := hex.DecodeString(evidence.InputSHA256); err != nil {
		return fmt.Errorf("%w: input digest", ErrSeriesEvidence)
	}
	return nil
}

// decodeAir classifies one provider air date. A calendar-valid date is date
// precision; absent, null or empty is unknown; anything else refuses. No
// midnight, zone or instant is invented.
func decodeAir(value *string, evidence SourceEvidence) (Air, error) {
	air := Air{Precision: AirUnknown, Evidence: evidence}
	if value == nil || *value == "" {
		return air, nil
	}
	date := *value
	if len(date) != len("2006-01-02") {
		return Air{}, fmt.Errorf("%w: air date %q", ErrSeriesPayload, date)
	}
	parsed, err := time.Parse("2006-01-02", date)
	if err != nil || parsed.Format("2006-01-02") != date {
		return Air{}, fmt.Errorf("%w: air date %q", ErrSeriesPayload, date)
	}
	air.Precision = AirDate
	air.SourceDate = date
	return air, nil
}

// PrepareSeriesCatalogue compares one decoded observation with the canonical
// authority snapshot and returns bounded correspondence entries. Verified
// provider identity alone identifies an existing episode; equal numbers never
// merge. Partial observations produce no removals and no activation.
func PrepareSeriesCatalogue(ctx context.Context, observation CatalogueObservation, snapshot SeriesAuthoritySnapshot) (CatalogueProposal, error) {
	if err := ctx.Err(); err != nil {
		return CatalogueProposal{}, err
	}
	if err := validateObservation(observation); err != nil {
		return CatalogueProposal{}, err
	}
	if err := validateSnapshot(snapshot); err != nil {
		return CatalogueProposal{}, err
	}
	proposal := CatalogueProposal{BaseRevision: snapshot.Revision, Admission: AdmissionStage}
	if observation.RequestedOrder != tmdbDefaultOrder {
		proposal.Admission = AdmissionUnsupported
		proposal.Reason = "unsupported_order"
		return proposal, nil
	}
	byProvider := make(map[string]CanonicalEpisode, len(snapshot.Episodes))
	for _, episode := range snapshot.Episodes {
		if episode.ProviderID != "" {
			byProvider[episode.Provider+"\x00"+episode.ProviderID] = episode
		}
	}
	observed := make(map[string]bool, len(observation.Episodes))
	review := false
	reason := ""
	for _, episode := range observation.Episodes {
		observed[episode.ProviderID] = true
		entry := ProposalEntry{Season: episode.Season, Number: episode.Number, ProviderID: episode.ProviderID}
		if match, ok := byProvider[observation.Series.Provider+"\x00"+episode.ProviderID]; ok {
			entry.EpisodeID = match.EpisodeID
			if match.Season == episode.Season && match.Number == episode.Number {
				entry.Disposition = DispositionMatched
			} else {
				entry.Disposition = DispositionAmbiguous
				review = true
				reason = "ambiguous_coordinates"
			}
		} else {
			// A canonical row with the same coordinates but another or no
			// provider identity is a different episode, never a merge.
			entry.Disposition = DispositionNew
		}
		proposal.Entries = append(proposal.Entries, entry)
	}
	if observation.Enumeration == EnumerationComplete {
		for _, episode := range snapshot.Episodes {
			if episode.Provider != observation.Series.Provider || episode.ProviderID == "" {
				continue
			}
			if observed[episode.ProviderID] {
				continue
			}
			proposal.Entries = append(proposal.Entries, ProposalEntry{
				Disposition: DispositionRemoved,
				Season:      episode.Season,
				Number:      episode.Number,
				ProviderID:  episode.ProviderID,
				EpisodeID:   episode.EpisodeID,
			})
			review = true
			if reason == "" {
				reason = "removed_entries"
			}
		}
	}
	sort.Slice(proposal.Entries, func(i, j int) bool {
		a, b := proposal.Entries[i], proposal.Entries[j]
		if a.Season != b.Season {
			return a.Season < b.Season
		}
		if a.Number != b.Number {
			return a.Number < b.Number
		}
		if a.ProviderID != b.ProviderID {
			return a.ProviderID < b.ProviderID
		}
		return a.EpisodeID < b.EpisodeID
	})
	if snapshot.ActiveOrder != "" && snapshot.ActiveOrder != observation.RequestedOrder {
		review = true
		reason = "authority_review"
	}
	if review {
		proposal.Admission = AdmissionReview
		proposal.Reason = reason
	} else if observation.Enumeration == EnumerationPartial {
		proposal.Reason = "partial_observation"
	}
	return proposal, nil
}

// InitializeSeriesRequest is one admitted series initialization. The exact
// decoded observation is the sole catalogue input; CallerVerified and inferred
// order/newness do not exist.
type InitializeSeriesRequest struct {
	TitleID     TitleID
	LibraryID   LibraryID
	Candidate   ProviderRef
	Order       string
	SeriesType  string
	RequestID   string
	Observation CatalogueObservation
}

// SeriesInitialization reports the proposal that was prepared and, when it was
// admissible and complete, the committed operation and new authority revision.
type SeriesInitialization struct {
	Proposal    CatalogueProposal
	OperationID OperationID
	Revision    int64
}

// InitializeSeries reuses PrepareSeriesCatalogue against the stored authority
// snapshot. Only a complete observation whose proposal needs no review writes:
// it persists the selected authority, the verified provider links, canonical
// episodes and their accepted Air in one transaction. Partial or conflicting
// input returns its proposal and writes nothing.
func (l *Library) InitializeSeries(ctx context.Context, req InitializeSeriesRequest) (SeriesInitialization, error) {
	if req.TitleID < 1 || req.LibraryID < 1 {
		return SeriesInitialization{}, invalid("title or library", "must be positive")
	}
	if req.RequestID == "" || len(req.RequestID) > 128 {
		return SeriesInitialization{}, invalid("request_id", "must be 1-128 bytes")
	}
	switch req.SeriesType {
	case "", "standard", "daily", "anime":
	default:
		return SeriesInitialization{}, invalid("series_type", "must be standard, daily or anime")
	}
	if req.Observation.Series != req.Candidate || req.Order == "" || req.Observation.RequestedOrder != req.Order {
		return SeriesInitialization{}, fmt.Errorf("%w: candidate or order does not answer the observation", ErrSeriesEvidence)
	}
	var result SeriesInitialization
	err := l.db.Write(ctx, func(tx *sql.Tx) error {
		if err := l.authorize(ctx, tx); err != nil {
			return err
		}
		var kind string
		if err := tx.QueryRowContext(ctx, `SELECT kind FROM title WHERE id = ?`, int64(req.TitleID)).Scan(&kind); err != nil {
			return notFound(err, "title "+strconv.FormatInt(int64(req.TitleID), 10))
		}
		if kind != kindSeries {
			return invalid("title", strconv.FormatInt(int64(req.TitleID), 10)+" is not a series")
		}
		var member bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM library_title WHERE library_id = ? AND title_id = ?)`,
			int64(req.LibraryID), int64(req.TitleID)).Scan(&member); err != nil {
			return err
		}
		if !member {
			return notFound(nil, "library membership")
		}
		snapshot, err := storedSeriesSnapshot(ctx, tx, int64(req.TitleID))
		if err != nil {
			return err
		}
		proposal, err := PrepareSeriesCatalogue(ctx, req.Observation, snapshot)
		if err != nil {
			return err
		}
		result.Proposal = proposal
		if proposal.Admission != AdmissionStage || req.Observation.Enumeration != EnumerationComplete {
			return nil
		}
		revision := snapshot.Revision + 1
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO series_authority (title_id, revision, state, selected_provider, selected_order, mapping_revision, source_health)
			VALUES (?, ?, 'active', ?, ?, 1, '{"state":"current"}')
			ON CONFLICT (title_id) DO UPDATE SET revision = excluded.revision, state = 'active',
				selected_provider = excluded.selected_provider, selected_order = excluded.selected_order,
				source_health = excluded.source_health`,
			int64(req.TitleID), revision, req.Candidate.Provider, req.Order); err != nil {
			return err
		}
		if err := upsertSeriesProviderLink(ctx, tx, int64(req.TitleID), req.Candidate.ID, req.Observation.Evidence); err != nil {
			return err
		}
		airByProvider := make(map[string]Air, len(req.Observation.Episodes))
		for _, episode := range req.Observation.Episodes {
			airByProvider[episode.ProviderID] = episode.Air
		}
		var lastID, ord int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(max(id), 0) FROM episode`).Scan(&lastID); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(max(ord), 0) FROM episode WHERE title_id = ?`, int64(req.TitleID)).Scan(&ord); err != nil {
			return err
		}
		created := false
		for i := range proposal.Entries {
			entry := &proposal.Entries[i]
			air, ok := airByProvider[entry.ProviderID]
			if !ok {
				return fmt.Errorf("%w: proposal entry has no observed air", ErrSeriesPayload)
			}
			if entry.Disposition == DispositionNew {
				spec := EpisodeSpec{Season: entry.Season, Number: entry.Number, Air: air,
					Provider: ProviderRef{Provider: req.Candidate.Provider, ID: entry.ProviderID},
					Evidence: req.Observation.Evidence}
				if episode, isNew, err := addEpisode(ctx, tx, int64(req.TitleID), spec, ord); err != nil {
					return err
				} else {
					if !isNew {
						return fmt.Errorf("%w: legacy episode %d at S%dE%d needs reviewed provider association",
							ErrIdentityConflict, episode.ID, entry.Season, entry.Number)
					}
					entry.EpisodeID = int64(episode.ID)
					ord++
					created = true
				}
				continue
			}
			if entry.Disposition != DispositionMatched {
				return fmt.Errorf("%w: inadmissible proposal disposition %q", ErrIdentityConflict, entry.Disposition)
			}
			if _, err := setEpisodeAirTx(ctx, tx, int64(req.TitleID), entry.EpisodeID, air, 0); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `
				UPDATE episode_coordinate SET active = 0 WHERE episode_id = ? AND title_id = ? AND active = 1`,
				entry.EpisodeID, int64(req.TitleID)); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO episode_coordinate (episode_id, title_id, authority_revision, mapping_revision, season, number, active)
				VALUES (?, ?, ?, 1, ?, ?, 1)`,
				entry.EpisodeID, int64(req.TitleID), revision, entry.Season, entry.Number); err != nil {
				return err
			}
		}
		if created {
			if err := fillEpisodeRows(ctx, tx, int64(req.TitleID), lastID); err != nil {
				return err
			}
		}
		var operationID int64
		if err := tx.QueryRowContext(ctx, `
			INSERT INTO series_operation (revision, title_id, action, state, applied, total, request_id, created_at, updated_at)
			VALUES (1, ?, 'series_initialize.associate', 'succeeded', ?, ?, ?, ?, ?)
			RETURNING id`,
			int64(req.TitleID), len(proposal.Entries), len(proposal.Entries), req.RequestID,
			req.Observation.Evidence.FetchedAt, req.Observation.Evidence.FetchedAt).Scan(&operationID); err != nil {
			return err
		}
		result.Proposal = proposal
		result.OperationID = OperationID(operationID)
		result.Revision = revision
		return nil
	})
	if err != nil {
		return SeriesInitialization{}, err
	}
	return result, nil
}

// storedSeriesSnapshot reads the sole authority/crosswalk proposal input.
func storedSeriesSnapshot(ctx context.Context, tx *sql.Tx, titleID int64) (SeriesAuthoritySnapshot, error) {
	snapshot := SeriesAuthoritySnapshot{TitleID: titleID}
	var provider, order sql.NullString
	err := tx.QueryRowContext(ctx, `
		SELECT revision, state, selected_provider, selected_order FROM series_authority WHERE title_id = ?`, titleID).
		Scan(&snapshot.Revision, &snapshot.State, &provider, &order)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return snapshot, err
	}
	if errors.Is(err, sql.ErrNoRows) {
		snapshot.State = "legacy_unverified"
	}
	snapshot.SelectedProvider = provider.String
	snapshot.ActiveOrder = order.String
	rows, err := tx.QueryContext(ctx, `
		SELECT e.id, e.season, e.number,
		       COALESCE((SELECT l.provider FROM episode_provider_link l
		                 WHERE l.episode_id = e.id AND l.title_id = e.title_id AND l.eligibility = 'current'
		                 ORDER BY l.id LIMIT 1), ''),
		       COALESCE((SELECT l.provider_id FROM episode_provider_link l
		                 WHERE l.episode_id = e.id AND l.title_id = e.title_id AND l.eligibility = 'current'
		                 ORDER BY l.id LIMIT 1), '')
		FROM episode e WHERE e.title_id = ? ORDER BY e.ord, e.id`, titleID)
	if err != nil {
		return snapshot, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var episode CanonicalEpisode
		if err := rows.Scan(&episode.EpisodeID, &episode.Season, &episode.Number, &episode.Provider, &episode.ProviderID); err != nil {
			return snapshot, err
		}
		snapshot.Episodes = append(snapshot.Episodes, episode)
	}
	return snapshot, rows.Err()
}

// upsertSeriesProviderLink stores one current admitted series correspondence.
func upsertSeriesProviderLink(ctx context.Context, tx *sql.Tx, titleID int64, providerID string, evidence SourceEvidence) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO series_provider_link (revision, title_id, provider, provider_id, verified_at, payload,
			origin, admission_ref, admission_revision, access_partition_digest, configuration_revision,
			eligibility, eligibility_revision, acquired_at)
		VALUES (1, ?, ?, ?, ?, '{}', 'source', ?, ?, NULL, ?, 'current', 1, ?)
		ON CONFLICT (title_id, provider, provider_id) DO UPDATE SET
			revision = revision + 1, verified_at = excluded.verified_at, payload = excluded.payload,
			origin = excluded.origin, admission_ref = excluded.admission_ref,
			admission_revision = excluded.admission_revision,
			configuration_revision = excluded.configuration_revision,
			eligibility = 'current', eligibility_revision = eligibility_revision + 1,
			acquired_at = excluded.acquired_at`,
		titleID, evidence.Provider, providerID, evidence.FetchedAt,
		evidence.SourceRef, evidence.FetchedAt, evidence.ConfigurationRevision, evidence.FetchedAt)
	return err
}

func validateObservation(observation CatalogueObservation) error {
	if observation.Series.Provider == "" {
		return fmt.Errorf("%w: series provider", ErrSeriesPayload)
	}
	if _, ok := canonicalPositive(observation.Series.ID); !ok {
		return fmt.Errorf("%w: series identity", ErrSeriesPayload)
	}
	if observation.RequestedOrder == "" {
		return fmt.Errorf("%w: requested order", ErrSeriesPayload)
	}
	if observation.Enumeration != EnumerationPartial && observation.Enumeration != EnumerationComplete {
		return fmt.Errorf("%w: enumeration", ErrSeriesPayload)
	}
	if err := validateSourceEvidence(observation.Evidence); err != nil {
		return err
	}
	if observation.Evidence.Provider != observation.Series.Provider {
		return fmt.Errorf("%w: evidence provider", ErrSeriesEvidence)
	}
	if len(observation.Episodes) > maxSeasonEpisodes {
		return fmt.Errorf("%w: %d episodes over the bound", ErrSeriesPayload, len(observation.Episodes))
	}
	ids := make(map[string]bool, len(observation.Episodes))
	coordinates := make(map[string]bool, len(observation.Episodes))
	for _, episode := range observation.Episodes {
		if _, ok := canonicalPositive(episode.ProviderID); !ok {
			return fmt.Errorf("%w: episode identity", ErrSeriesPayload)
		}
		if episode.Season < 0 || episode.Season > maxSeason || episode.Number < 0 || episode.Number > maxNumber {
			return fmt.Errorf("%w: episode coordinates", ErrSeriesPayload)
		}
		if ids[episode.ProviderID] || coordinates[strconv.Itoa(episode.Season)+":"+strconv.Itoa(episode.Number)] {
			return fmt.Errorf("%w: duplicate episode identity", ErrSeriesPayload)
		}
		ids[episode.ProviderID] = true
		coordinates[strconv.Itoa(episode.Season)+":"+strconv.Itoa(episode.Number)] = true
		if err := validateAir(episode.Air, observation.Evidence); err != nil {
			return err
		}
	}
	return nil
}

func validateAir(air Air, evidence SourceEvidence) error {
	switch air.Precision {
	case AirInstant:
		if air.SourceUTC <= 0 || air.SourceDate != "" {
			return fmt.Errorf("%w: instant air", ErrSeriesPayload)
		}
	case AirDate:
		if air.SourceUTC != 0 || air.SourceZone != "" || len(air.SourceDate) != len("2006-01-02") {
			return fmt.Errorf("%w: date air", ErrSeriesPayload)
		}
		if _, err := time.Parse("2006-01-02", air.SourceDate); err != nil {
			return fmt.Errorf("%w: date air", ErrSeriesPayload)
		}
	case AirUnknown:
		if air.SourceUTC != 0 || air.SourceDate != "" {
			return fmt.Errorf("%w: unknown air", ErrSeriesPayload)
		}
	default:
		return fmt.Errorf("%w: air precision", ErrSeriesPayload)
	}
	if air.Evidence != evidence {
		return fmt.Errorf("%w: air evidence", ErrSeriesEvidence)
	}
	return nil
}

func validateSnapshot(snapshot SeriesAuthoritySnapshot) error {
	if snapshot.TitleID < 1 || snapshot.Revision < 0 {
		return fmt.Errorf("%w: snapshot identity", ErrSeriesPayload)
	}
	ids := make(map[int64]bool, len(snapshot.Episodes))
	for _, episode := range snapshot.Episodes {
		if episode.EpisodeID < 1 || ids[episode.EpisodeID] {
			return fmt.Errorf("%w: canonical episode identity", ErrSeriesPayload)
		}
		ids[episode.EpisodeID] = true
		if episode.Season < 0 || episode.Season > maxSeason || episode.Number < 0 || episode.Number > maxNumber {
			return fmt.Errorf("%w: canonical coordinates", ErrSeriesPayload)
		}
		if (episode.Provider == "") != (episode.ProviderID == "") {
			return fmt.Errorf("%w: canonical provider identity", ErrSeriesPayload)
		}
		if episode.ProviderID != "" {
			if _, ok := canonicalPositive(episode.ProviderID); !ok {
				return fmt.Errorf("%w: canonical provider identity", ErrSeriesPayload)
			}
		}
	}
	return nil
}
