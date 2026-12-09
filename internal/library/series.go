package library

import (
	"context"
	"crypto/sha256"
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
