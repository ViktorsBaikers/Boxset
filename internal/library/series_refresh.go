package library

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/metadata"
)

// SourceHealth is the explicit health of one title's provider-dependent fields.
// It is persisted beside the authority revision, so a restart, a restore or a
// clock change cannot turn an outage or an expired window into a fresh grant.
type SourceHealth struct {
	State             string `json:"state"`
	AuthorityRevision int64  `json:"authorityRevision,omitempty"`
	Tier              string `json:"tier,omitempty"`
	LastAcceptedAt    int64  `json:"lastAcceptedAt,omitempty"`
	LastAttemptAt     int64  `json:"lastAttemptAt,omitempty"`
	RetryAt           int64  `json:"retryAt,omitempty"`
	NextDueAt         int64  `json:"nextDueAt,omitempty"`
	ExpiresAt         int64  `json:"expiresAt,omitempty"`
	Reason            string `json:"reason,omitempty"`
	FeedCheckpoint    string `json:"feedCheckpoint,omitempty"`
}

// Source health states. The words are stable reason codes, not display text.
const (
	SourceCurrent      = "current"
	SourceStale        = "stale"
	SourcePartial      = "partial"
	SourceAuthRequired = "auth_required"
	SourceRateLimited  = "rate_limited"
	SourceUnavailable  = "unavailable"
)

// Source-field denial reasons. They name the observed condition, never storage
// contention or a generic conflict.
const (
	ReasonExpired       = "expired"
	ReasonTerminated    = "terminated"
	ReasonRightsUnknown = "rights_unknown"
	ReasonClockRollback = "clock_rollback"
	ReasonSourceAbsent  = "source_unavailable"
	ReasonPayloadAbsent = "payload_unavailable"
)

// seriesStaleRetryDelay keeps a stale provider read due again shortly without
// treating it as accepted content.
const seriesStaleRetryDelay = 60 * time.Second

var (
	// ErrSeriesRefreshStale: the captured authority or source binding moved
	// before the writer; no accepted content is replaced.
	ErrSeriesRefreshStale = errors.New("library: series refresh stale")
	// ErrSeriesRefreshUnsupported: the stored series has no established provider
	// authority that this refresh may update.
	ErrSeriesRefreshUnsupported = errors.New("library: series refresh unsupported")
	// ErrSourceFieldDenied: current source-field admission refused the read or
	// write. The concrete reason is carried by the error value.
	ErrSourceFieldDenied = errors.New("library: source field denied")
	// ErrSourceClockRollback: the wall clock is behind the retained source
	// high-water mark, so no new rights can be minted.
	ErrSourceClockRollback = errors.New("library: source clock rollback")
	// ErrSeriesStaleSource: the provider read failed but retained a stale body.
	// It is a source-health failure, never accepted content.
	ErrSeriesStaleSource = errors.New("library: series stale source")
)

// SourceFieldDenial carries the structured reason one protected field use was
// refused. Code is the stable P-10 reason; a caller must not substitute a
// storage or conflict code.
type SourceFieldDenial struct {
	Code   string
	Target error
}

func (d *SourceFieldDenial) Error() string {
	return fmt.Sprintf("%s: %s", ErrSourceFieldDenied.Error(), d.Code)
}

// Is matches the denial class and, when set, the more specific clock-rollback
// class.
func (d *SourceFieldDenial) Is(target error) bool {
	return target == ErrSourceFieldDenied || (d.Target != nil && target == d.Target)
}

// SeriesAdmissionRequest is the header-only pre-read of one refresh. Reacquire
// marks an intended network read, the only path that may establish or renew an
// expired provider window.
type SeriesAdmissionRequest struct {
	TitleID               int64
	Provider              string
	ProviderID            string
	Order                 string
	SourceRef             string
	ConfigurationRevision int64
	Representation        string
	Reacquire             bool
	Now                   time.Time
}

// SeriesRefreshAdmission is the exact header state the later payload write must
// still find current. It carries no payload bytes.
type SeriesRefreshAdmission struct {
	TitleID               int64
	AuthorityRevision     int64
	Provider              string
	ProviderID            string
	Order                 string
	SourceRef             string
	ConfigurationRevision int64
	Representation        string
	Eligibility           string
	EligibilityRevision   int64
	AdmissionRevision     int64
	AccessPartitionDigest string
	AcquiredAt            int64
	ExpiresAt             int64
	HighWater             int64
	CapturedAt            int64
}

// SeriesRefreshApply is one observed payload offered against a captured
// admission. RightsWindow is the admitted source field window; zero keeps an
// existing window but never establishes one. Zone is the configured schedule
// zone for the month-end tier.
type SeriesRefreshApply struct {
	Admission       SeriesRefreshAdmission
	Observation     CatalogueObservation
	RightsWindow    time.Duration
	Tier            metadata.SeriesRefreshTier
	Zone            *time.Location
	LocalCheckpoint string
	FeedCheckpoint  *metadata.SeriesFeedCheckpoint
	Now             time.Time
}

// SeriesRefreshResult reports the accepted authority revision and health.
type SeriesRefreshResult struct {
	TitleID           int64
	AuthorityRevision int64
	ObservationID     int64
	Health            SourceHealth
	Tier              metadata.SeriesRefreshTier
	NextDueAt         int64
	Partial           bool
}

// StoredSeriesMetadata is one accepted series observation with the health and
// window it was read under.
type StoredSeriesMetadata struct {
	TitleID             int64
	ObservationID       int64
	ObservationRevision int64
	Observation         CatalogueObservation
	Health              SourceHealth
	ExpiresAt           int64
}

type seriesRefreshHeader struct {
	authorityRevision int64
	state             string
	selectedProvider  string
	selectedOrder     string
	sourceHealth      SourceHealth
	linkID            int64
	linkRevision      int64
	linkEligibility   string
	linkEligibilityRv int64
	linkOrigin        string
	linkAcquiredAt    int64
	linkExpiresAt     int64
	linkConfigRev     int64
	linkAdmissionRef  string
	linkAdmissionRev  int64
	linkAccessDigest  string
	highWater         int64
}

func (h seriesRefreshHeader) denied(now int64, network bool) error {
	switch {
	case h.state != "active":
		return fmt.Errorf("%w: authority state %q", ErrSeriesRefreshUnsupported, h.state)
	case h.linkOrigin == "unclassified":
		return &SourceFieldDenial{Code: ReasonRightsUnknown, Target: ErrSourceFieldDenied}
	case h.linkEligibility == "terminated":
		return &SourceFieldDenial{Code: ReasonTerminated, Target: ErrSourceFieldDenied}
	case h.linkEligibility == "unknown":
		return &SourceFieldDenial{Code: ReasonRightsUnknown, Target: ErrSourceFieldDenied}
	case h.linkEligibility == "expired":
		if !network {
			return &SourceFieldDenial{Code: ReasonExpired, Target: ErrSourceFieldDenied}
		}
	case h.linkEligibility != "current":
		return &SourceFieldDenial{Code: ReasonRightsUnknown, Target: ErrSourceFieldDenied}
	}
	if h.linkExpiresAt > 0 && now >= h.linkExpiresAt && !network {
		return &SourceFieldDenial{Code: ReasonExpired, Target: ErrSourceFieldDenied}
	}
	if h.linkExpiresAt == 0 && !network {
		return &SourceFieldDenial{Code: ReasonRightsUnknown, Target: ErrSourceFieldDenied}
	}
	if now < h.highWater {
		return &SourceFieldDenial{Code: ReasonClockRollback, Target: ErrSourceClockRollback}
	}
	return nil
}

// currentDenial names why the link no longer matches the admission captured
// five milliseconds earlier. A revoked or terminated header is a source denial,
// not generic contention.
func (h seriesRefreshHeader) currentDenial() error {
	switch h.linkEligibility {
	case "terminated":
		return &SourceFieldDenial{Code: ReasonTerminated, Target: ErrSourceFieldDenied}
	case "expired":
		return &SourceFieldDenial{Code: ReasonExpired, Target: ErrSourceFieldDenied}
	case "unknown":
		return &SourceFieldDenial{Code: ReasonRightsUnknown, Target: ErrSourceFieldDenied}
	default:
		return &SourceFieldDenial{Code: ReasonRightsUnknown, Target: ErrSourceFieldDenied}
	}
}

func readSeriesRefreshHeader(ctx context.Context, tx *sql.Tx, titleID int64, provider, providerID string) (seriesRefreshHeader, error) {
	var header seriesRefreshHeader
	var selectedProvider, selectedOrder, health sql.NullString
	err := tx.QueryRowContext(ctx, `
		SELECT revision, state, selected_provider, selected_order, source_health
		FROM series_authority WHERE title_id = ?`, titleID).
		Scan(&header.authorityRevision, &header.state, &selectedProvider, &selectedOrder, &health)
	if errors.Is(err, sql.ErrNoRows) {
		return header, fmt.Errorf("%w: no authority for title %d", ErrSeriesRefreshUnsupported, titleID)
	}
	if err != nil {
		return header, err
	}
	header.selectedProvider = selectedProvider.String
	header.selectedOrder = selectedOrder.String
	if health.Valid {
		if err := json.Unmarshal([]byte(health.String), &header.sourceHealth); err != nil {
			return header, fmt.Errorf("library: series source health: %w", err)
		}
	}
	var acquired, expires, config, admissionRev sql.NullInt64
	var admissionRef, access sql.NullString
	err = tx.QueryRowContext(ctx, `
		SELECT id, revision, eligibility, eligibility_revision, origin,
		       acquired_at, expires_at, configuration_revision,
		       admission_ref, admission_revision, access_partition_digest
		FROM series_provider_link
		WHERE title_id = ? AND provider = ? AND provider_id = ?`, titleID, provider, providerID).
		Scan(&header.linkID, &header.linkRevision, &header.linkEligibility, &header.linkEligibilityRv,
			&header.linkOrigin, &acquired, &expires, &config, &admissionRef, &admissionRev, &access)
	if errors.Is(err, sql.ErrNoRows) {
		return header, &SourceFieldDenial{Code: ReasonSourceAbsent, Target: ErrSourceFieldDenied}
	}
	if err != nil {
		return header, err
	}
	header.linkAcquiredAt = acquired.Int64
	header.linkExpiresAt = expires.Int64
	header.linkConfigRev = config.Int64
	header.linkAdmissionRef = admissionRef.String
	header.linkAdmissionRev = admissionRev.Int64
	header.linkAccessDigest = access.String
	if err := tx.QueryRowContext(ctx, `SELECT high_water_utc FROM metadata_source_clock WHERE id = 1`).
		Scan(&header.highWater); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return header, err
	}
	return header, nil
}

// AdmitSeriesRefresh reads only the routing and eligibility header. The caller
// may then read the provider payload; ApplySeriesRefresh repeats the check under
// the writer, so a revocation committed after this read is still refused.
func (l *Library) AdmitSeriesRefresh(ctx context.Context, req SeriesAdmissionRequest) (SeriesRefreshAdmission, error) {
	if req.TitleID < 1 || req.Now.IsZero() {
		return SeriesRefreshAdmission{}, invalid("series refresh", "needs a title and a captured clock")
	}
	if req.Provider == "" || req.ProviderID == "" || req.Order == "" || req.SourceRef == "" {
		return SeriesRefreshAdmission{}, invalid("series refresh", "needs provider, order and source reference")
	}
	var admission SeriesRefreshAdmission
	now := req.Now.UTC().Unix()
	err := l.db.Read(ctx, func(tx *sql.Tx) error {
		header, err := readSeriesRefreshHeader(ctx, tx, req.TitleID, req.Provider, req.ProviderID)
		if err != nil {
			return err
		}
		if header.selectedProvider != req.Provider || header.selectedOrder != req.Order {
			return fmt.Errorf("%w: established %s/%s", ErrSeriesRefreshUnsupported, header.selectedProvider, header.selectedOrder)
		}
		if header.linkAdmissionRef != "" && header.linkAdmissionRef != req.SourceRef {
			return &SourceFieldDenial{Code: ReasonSourceAbsent, Target: ErrSourceFieldDenied}
		}
		if header.linkConfigRev != req.ConfigurationRevision {
			return ErrSeriesRefreshStale
		}
		if err := header.denied(now, req.Reacquire); err != nil {
			return err
		}
		admission = SeriesRefreshAdmission{
			TitleID: req.TitleID, AuthorityRevision: header.authorityRevision,
			Provider: req.Provider, ProviderID: req.ProviderID, Order: req.Order,
			SourceRef: req.SourceRef, ConfigurationRevision: req.ConfigurationRevision,
			Representation: req.Representation, Eligibility: header.linkEligibility,
			EligibilityRevision: header.linkEligibilityRv, AdmissionRevision: header.linkAdmissionRev,
			AccessPartitionDigest: header.linkAccessDigest, AcquiredAt: header.linkAcquiredAt,
			ExpiresAt: header.linkExpiresAt, HighWater: header.highWater, CapturedAt: now,
		}
		return nil
	})
	return admission, err
}

// ApplySeriesRefresh stores one observation only after the writer finds the same
// admission it captured. A failed attempt writes no content: the last accepted
// metadata, authority, memberships and media stay untouched.
func (l *Library) ApplySeriesRefresh(ctx context.Context, req SeriesRefreshApply) (SeriesRefreshResult, error) {
	admission := req.Admission
	if admission.TitleID < 1 || req.Now.IsZero() {
		return SeriesRefreshResult{}, invalid("series refresh", "needs a title and a captured clock")
	}
	if err := validateObservation(req.Observation); err != nil {
		return SeriesRefreshResult{}, err
	}
	if req.Observation.Series.Provider != admission.Provider || req.Observation.Series.ID != admission.ProviderID ||
		req.Observation.RequestedOrder != admission.Order {
		return SeriesRefreshResult{}, fmt.Errorf("%w: observation does not answer the admission", ErrSeriesEvidence)
	}
	if req.Observation.Evidence.SourceRef != admission.SourceRef ||
		req.Observation.Evidence.Representation != admission.Representation ||
		req.Observation.Evidence.ConfigurationRevision != admission.ConfigurationRevision {
		return SeriesRefreshResult{}, fmt.Errorf("%w: observation binding", ErrSeriesEvidence)
	}
	now := req.Now.UTC().Unix()
	network := req.Observation.Evidence.CacheState == string(metadata.CacheNetwork)
	if network && req.Observation.Evidence.FetchedAt < admission.CapturedAt {
		return SeriesRefreshResult{}, fmt.Errorf("%w: body fetched before admission", ErrSeriesEvidence)
	}
	if req.FeedCheckpoint != nil {
		return SeriesRefreshResult{}, metadata.ValidateSeriesFeedCheckpoint(*req.FeedCheckpoint)
	}
	if req.Observation.Evidence.CacheState == string(metadata.CacheStale) {
		_, failure := l.RecordSeriesRefreshFailure(ctx, admission.TitleID, admission.AuthorityRevision,
			SourceStale, "stale_source", now+int64(seriesStaleRetryDelay/time.Second), now)
		if failure != nil {
			return SeriesRefreshResult{}, failure
		}
		return SeriesRefreshResult{}, ErrSeriesStaleSource
	}
	var result SeriesRefreshResult
	err := l.db.Write(ctx, func(tx *sql.Tx) error {
		if err := l.authorize(ctx, tx); err != nil {
			return err
		}
		header, err := readSeriesRefreshHeader(ctx, tx, admission.TitleID, admission.Provider, admission.ProviderID)
		if err != nil {
			return err
		}
		if header.authorityRevision != admission.AuthorityRevision {
			return ErrSeriesRefreshStale
		}
		if header.linkEligibility != admission.Eligibility {
			return header.currentDenial()
		}
		if header.selectedProvider != admission.Provider || header.selectedOrder != admission.Order ||
			header.linkAdmissionRef != admission.SourceRef ||
			header.linkAdmissionRev != admission.AdmissionRevision ||
			header.linkConfigRev != admission.ConfigurationRevision ||
			header.linkAccessDigest != admission.AccessPartitionDigest ||
			header.linkEligibilityRv != admission.EligibilityRevision {
			return ErrSeriesRefreshStale
		}
		if req.Observation.Evidence.FetchedAt > now {
			return &SourceFieldDenial{Code: ReasonClockRollback, Target: ErrSourceClockRollback}
		}
		if req.RightsWindow < 0 {
			return invalid("series refresh", "rights window must not be negative")
		}
		if err := header.denied(now, network); err != nil {
			return err
		}
		if network && req.RightsWindow == 0 && header.linkExpiresAt == 0 {
			return &SourceFieldDenial{Code: ReasonRightsUnknown, Target: ErrSourceFieldDenied}
		}
		if err := advanceSeriesSourceClock(ctx, tx, now); err != nil {
			return err
		}
		if network && req.RightsWindow > 0 {
			expires := now + int64(req.RightsWindow/time.Second)
			res, err := tx.ExecContext(ctx, `
				UPDATE series_provider_link
				SET revision = revision + 1, acquired_at = ?, expires_at = ?,
					eligibility = 'current', eligibility_revision = eligibility_revision + 1
				WHERE title_id = ? AND id = ? AND revision = ?`,
				now, expires, admission.TitleID, header.linkID, header.linkRevision)
			if err != nil {
				return err
			}
			if n, err := res.RowsAffected(); err != nil {
				return err
			} else if n == 0 {
				return ErrSeriesRefreshStale
			}
			header.linkExpiresAt = expires
			header.linkEligibilityRv++
		}
		observationID, _, err := writeSeriesMetadataObservation(ctx, tx, admission.TitleID, req.Observation, header,
			admission.AdmissionRevision, header.linkEligibilityRv, now, req.RightsWindow, network)
		if err != nil {
			return err
		}
		partial, reason, err := applySeriesObservation(ctx, tx, admission.TitleID, req.Observation, now, network)
		if err != nil {
			return err
		}
		var installID string
		if err := tx.QueryRowContext(ctx, `SELECT install_id FROM installation WHERE id = 1`).Scan(&installID); err != nil {
			return err
		}
		tier := req.Tier
		if tier == "" {
			tier = observationTier(req.Observation, time.Unix(now, 0))
		}
		anchor := time.Time{}
		if header.sourceHealth.LastAcceptedAt > 0 {
			anchor = time.Unix(header.sourceHealth.LastAcceptedAt, 0)
		}
		due := metadata.NextSeriesRefreshDue(time.Unix(now, 0), anchor, tier, req.Zone,
			metadata.SeriesInstallOffset(installID, admission.TitleID))
		health := header.sourceHealth
		health.State = SourceCurrent
		health.Tier = string(tier)
		health.LastAttemptAt = now
		health.NextDueAt = due.Unix()
		health.RetryAt = 0
		health.Reason = ""
		health.ExpiresAt = header.linkExpiresAt
		health.FeedCheckpoint = req.LocalCheckpoint
		if network {
			health.LastAcceptedAt = now
		}
		if partial {
			health.State = SourcePartial
			health.Reason = reason
		}
		health.AuthorityRevision = header.authorityRevision + 1
		if err := writeSourceHealth(ctx, tx, admission.TitleID, header.authorityRevision, health); err != nil {
			return err
		}
		result = SeriesRefreshResult{
			TitleID: admission.TitleID, AuthorityRevision: health.AuthorityRevision,
			ObservationID: observationID, Health: health, Tier: tier,
			NextDueAt: health.NextDueAt, Partial: partial,
		}
		return nil
	})
	return result, err
}

// RecordSeriesRefreshFailure stores the reason and retry instant of a failed
// attempt. It never rewrites accepted metadata, clears last success, or switches
// authority.
func (l *Library) RecordSeriesRefreshFailure(ctx context.Context, titleID, expectedRevision int64, state, reason string, retryAt, now int64) (SourceHealth, error) {
	switch state {
	case SourceStale, SourcePartial, SourceAuthRequired, SourceRateLimited, SourceUnavailable:
	default:
		return SourceHealth{}, invalid("source health", "unknown state "+state)
	}
	if retryAt <= now {
		return SourceHealth{}, invalid("source health", "retry instant must be in the future")
	}
	var health SourceHealth
	err := l.db.Write(ctx, func(tx *sql.Tx) error {
		if err := l.authorize(ctx, tx); err != nil {
			return err
		}
		var current sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT source_health FROM series_authority WHERE title_id = ? AND revision = ?`,
			titleID, expectedRevision).Scan(&current); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrSeriesRefreshStale
			}
			return err
		}
		if current.Valid {
			if err := json.Unmarshal([]byte(current.String), &health); err != nil {
				return err
			}
		}
		health.State = state
		health.Reason = reason
		health.LastAttemptAt = now
		health.RetryAt = retryAt
		health.NextDueAt = retryAt
		health.AuthorityRevision = expectedRevision + 1
		return writeSourceHealth(ctx, tx, titleID, expectedRevision, health)
	})
	return health, err
}

// DueSeriesRefresh returns the active titles whose persisted due instant has
// passed. The result is stable across restart because the instant is stored in
// the authority's source health.
func (l *Library) DueSeriesRefresh(ctx context.Context, at int64, limit int) ([]int64, error) {
	if limit < 1 || limit > 500 {
		return nil, invalid("series refresh", "limit must be 1-500")
	}
	var ids []int64
	err := l.db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
			SELECT title_id FROM series_authority
			WHERE state = 'active'
			  AND COALESCE(json_extract(source_health, '$.nextDueAt'), 0) <= ?
			ORDER BY COALESCE(json_extract(source_health, '$.nextDueAt'), 0), title_id
			LIMIT ?`, at, limit)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return rows.Err()
	})
	return ids, err
}

// AdvanceSeriesFeedCheckpoint persists one accepted feed position together with
// the authority revision it was observed against. No feed binding is admitted,
// so an unsupported checkpoint is refused before any write.
func (l *Library) AdvanceSeriesFeedCheckpoint(ctx context.Context, titleID, expectedRevision int64, checkpoint metadata.SeriesFeedCheckpoint) error {
	return metadata.ValidateSeriesFeedCheckpoint(checkpoint)
}

// ReadSeriesMetadata reads the active observation's header first and its payload
// only after the header still permits the exact current use. An expired,
// terminated or unknown window withholds the payload while leaving the stored
// row and every independent local fact untouched.
func (l *Library) ReadSeriesMetadata(ctx context.Context, titleID int64, now time.Time) (StoredSeriesMetadata, error) {
	if titleID < 1 {
		return StoredSeriesMetadata{}, invalid("series metadata", "needs a title")
	}
	var out StoredSeriesMetadata
	err := l.db.Read(ctx, func(tx *sql.Tx) error {
		var health, selectedProvider sql.NullString
		var revision int64
		var state string
		if err := tx.QueryRowContext(ctx, `SELECT revision, state, selected_provider, source_health FROM series_authority WHERE title_id = ?`, titleID).
			Scan(&revision, &state, &selectedProvider, &health); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("%w: title %d", ErrSeriesRefreshUnsupported, titleID)
			}
			return err
		}
		if health.Valid {
			if err := json.Unmarshal([]byte(health.String), &out.Health); err != nil {
				return err
			}
		}
		var highWater int64
		if err := tx.QueryRowContext(ctx, `SELECT high_water_utc FROM metadata_source_clock WHERE id = 1`).
			Scan(&highWater); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if now.UTC().Unix() < highWater {
			return &SourceFieldDenial{Code: ReasonClockRollback, Target: ErrSourceClockRollback}
		}
		// The active observation's own header names the exact admission that
		// wrote it. Only that provider link may grant or withhold the payload.
		var eligibility, origin, admissionRef sql.NullString
		var expires sql.NullInt64
		err := tx.QueryRowContext(ctx, `
			SELECT o.id, o.revision, o.eligibility, o.origin, o.expires_at, o.admission_ref
			FROM series_metadata_active a
			JOIN series_metadata_observation o
			  ON o.id = a.observation_id AND o.revision = a.observation_revision AND o.title_id = a.title_id
			WHERE a.title_id = ?`, titleID).
			Scan(&out.ObservationID, &out.ObservationRevision, &eligibility, &origin, &expires, &admissionRef)
		if errors.Is(err, sql.ErrNoRows) {
			// The observation header itself is gone. A terminated or unknown
			// provider link still names the denial before any payload question.
			var linkEligibility, linkOrigin sql.NullString
			var linkExpires sql.NullInt64
			if linkErr := tx.QueryRowContext(ctx, `
				SELECT eligibility, origin, expires_at FROM series_provider_link
				WHERE title_id = ? AND provider = ? ORDER BY id LIMIT 1`,
				titleID, selectedProvider.String).
				Scan(&linkEligibility, &linkOrigin, &linkExpires); linkErr == nil {
				header := seriesRefreshHeader{
					state: state, linkEligibility: linkEligibility.String, linkOrigin: linkOrigin.String,
					linkExpiresAt: linkExpires.Int64, highWater: highWater,
				}
				if denial := header.denied(now.UTC().Unix(), false); denial != nil {
					return denial
				}
			}
			return &SourceFieldDenial{Code: ReasonPayloadAbsent, Target: ErrSourceFieldDenied}
		}
		if err != nil {
			return err
		}
		var linkEligibility, linkOrigin sql.NullString
		var linkExpires sql.NullInt64
		err = tx.QueryRowContext(ctx, `
			SELECT eligibility, origin, expires_at FROM series_provider_link
			WHERE title_id = ? AND provider = ? AND admission_ref = ?
			ORDER BY id LIMIT 1`,
			titleID, selectedProvider.String, admissionRef.String).
			Scan(&linkEligibility, &linkOrigin, &linkExpires)
		if errors.Is(err, sql.ErrNoRows) {
			return &SourceFieldDenial{Code: ReasonSourceAbsent, Target: ErrSourceFieldDenied}
		}
		if err != nil {
			return err
		}
		linkHeader := seriesRefreshHeader{
			state: state, linkEligibility: linkEligibility.String, linkOrigin: linkOrigin.String,
			linkExpiresAt: linkExpires.Int64, highWater: highWater,
		}
		if err := linkHeader.denied(now.UTC().Unix(), false); err != nil {
			return err
		}
		observationHeader := seriesRefreshHeader{
			state: "active", linkEligibility: eligibility.String, linkOrigin: origin.String,
			linkExpiresAt: expires.Int64, highWater: highWater,
		}
		if err := observationHeader.denied(now.UTC().Unix(), false); err != nil {
			return err
		}
		var payload []byte
		if err := tx.QueryRowContext(ctx, `SELECT payload FROM series_metadata_observation WHERE id = ? AND revision = ? AND title_id = ?`,
			out.ObservationID, out.ObservationRevision, titleID).Scan(&payload); err != nil {
			return err
		}
		if err := json.Unmarshal(payload, &out.Observation); err != nil {
			return fmt.Errorf("%w: stored metadata payload", ErrSeriesPayload)
		}
		out.ExpiresAt = expires.Int64
		out.TitleID = titleID
		return nil
	})
	return out, err
}

// observationTier classifies the default tier from any episode airing inside
// the fourteen-day window, not the earliest episode ever observed.
func observationTier(observation CatalogueObservation, now time.Time) metadata.SeriesRefreshTier {
	window := 14 * 24 * time.Hour
	for _, episode := range observation.Episodes {
		if episode.Air.Precision != AirDate || episode.Air.SourceDate == "" {
			continue
		}
		at, err := time.Parse("2006-01-02", episode.Air.SourceDate)
		if err != nil {
			continue
		}
		if !at.Before(now.Add(-window)) && !at.After(now.Add(window)) {
			return metadata.SeriesTierNearAiring
		}
	}
	return metadata.SeriesTierContinuing
}

func writeSeriesMetadataObservation(ctx context.Context, tx *sql.Tx, titleID int64, observation CatalogueObservation, header seriesRefreshHeader, admissionRevision, eligibilityRevision, now int64, window time.Duration, network bool) (int64, bool, error) {
	payload, err := json.Marshal(observation)
	if err != nil {
		return 0, false, fmt.Errorf("%w: metadata payload", ErrSeriesPayload)
	}
	digest := sha256.Sum256(payload)
	var activeID int64
	var activePayload []byte
	err = tx.QueryRowContext(ctx, `
		SELECT o.id, o.payload FROM series_metadata_active a
		JOIN series_metadata_observation o ON o.id = a.observation_id AND o.revision = a.observation_revision
		WHERE a.title_id = ?`, titleID).Scan(&activeID, &activePayload)
	switch {
	case err == nil && !network && sha256.Sum256(activePayload) == digest:
		return activeID, false, nil
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		return 0, false, err
	}
	expires := header.linkExpiresAt
	if network && window > 0 {
		expires = now + int64(window/time.Second)
	}
	res, err := tx.ExecContext(ctx, `
		INSERT INTO series_metadata_observation
			(revision, title_id, payload, origin, admission_ref, admission_revision,
			 access_partition_digest, configuration_revision, eligibility,
			 eligibility_revision, acquired_at, expires_at)
		VALUES (1, ?, ?, 'source', ?, ?, NULLIF(?, ''), ?, 'current', ?, ?, NULLIF(?, 0))`,
		titleID, string(payload), observation.Evidence.SourceRef, admissionRevision,
		header.linkAccessDigest, observation.Evidence.ConfigurationRevision, eligibilityRevision,
		observation.Evidence.FetchedAt, expires)
	if err != nil {
		return 0, false, err
	}
	observationID, err := res.LastInsertId()
	if err != nil {
		return 0, false, err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO series_metadata_active (title_id, observation_id, observation_revision)
		VALUES (?, ?, 1)
		ON CONFLICT (title_id) DO UPDATE SET
			observation_id = excluded.observation_id,
			observation_revision = excluded.observation_revision`,
		titleID, observationID); err != nil {
		return 0, false, err
	}
	return observationID, true, nil
}

// applySeriesObservation applies only admitted matched episodes. A new,
// ambiguous or removed entry is review evidence: it never creates a canonical
// episode or silently changes coverage.
func applySeriesObservation(ctx context.Context, tx *sql.Tx, titleID int64, observation CatalogueObservation, now int64, network bool) (bool, string, error) {
	snapshot, err := storedSeriesSnapshot(ctx, tx, titleID)
	if err != nil {
		return false, "", err
	}
	proposal, err := PrepareSeriesCatalogue(ctx, observation, snapshot)
	if err != nil {
		return false, "", err
	}
	if proposal.Admission != AdmissionStage {
		return true, proposal.Reason, nil
	}
	partial := observation.Enumeration == EnumerationPartial
	reason := ""
	if partial {
		reason = "partial_observation"
	}
	airByProvider := make(map[string]Air, len(observation.Episodes))
	for _, episode := range observation.Episodes {
		airByProvider[episode.ProviderID] = episode.Air
	}
	for _, entry := range proposal.Entries {
		if entry.Disposition != DispositionMatched {
			partial = true
			if reason == "" || reason == "partial_observation" {
				reason = "refresh_review"
			}
			continue
		}
		air, ok := airByProvider[entry.ProviderID]
		if !ok {
			continue
		}
		if err := admitEpisodeLink(ctx, tx, titleID, entry.EpisodeID, now, network); err != nil {
			partial = true
			if reason == "" {
				reason = "episode_source_denied"
			}
			continue
		}
		if _, err := setEpisodeAirTx(ctx, tx, titleID, entry.EpisodeID, air, 0); err != nil {
			return false, "", err
		}
	}
	return partial, reason, nil
}

func admitEpisodeLink(ctx context.Context, tx *sql.Tx, titleID, episodeID, now int64, network bool) error {
	var eligibility, origin string
	var expires sql.NullInt64
	err := tx.QueryRowContext(ctx, `
		SELECT eligibility, origin, expires_at FROM episode_provider_link
		WHERE title_id = ? AND episode_id = ? ORDER BY id LIMIT 1`, titleID, episodeID).
		Scan(&eligibility, &origin, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return &SourceFieldDenial{Code: ReasonSourceAbsent, Target: ErrSourceFieldDenied}
	}
	if err != nil {
		return err
	}
	switch eligibility {
	case "current":
		if expires.Valid && now >= expires.Int64 && !network {
			return &SourceFieldDenial{Code: ReasonExpired, Target: ErrSourceFieldDenied}
		}
	case "expired":
		if !network {
			return &SourceFieldDenial{Code: ReasonExpired, Target: ErrSourceFieldDenied}
		}
	case "terminated":
		return &SourceFieldDenial{Code: ReasonTerminated, Target: ErrSourceFieldDenied}
	default:
		return &SourceFieldDenial{Code: ReasonRightsUnknown, Target: ErrSourceFieldDenied}
	}
	if origin == "unclassified" {
		return &SourceFieldDenial{Code: ReasonRightsUnknown, Target: ErrSourceFieldDenied}
	}
	return nil
}

func advanceSeriesSourceClock(ctx context.Context, tx *sql.Tx, at int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO metadata_source_clock (id, revision, high_water_utc)
		VALUES (1, 1, ?)
		ON CONFLICT (id) DO UPDATE SET
			revision = revision + 1,
			high_water_utc = MAX(high_water_utc, excluded.high_water_utc)`, at)
	return err
}

func writeSourceHealth(ctx context.Context, tx *sql.Tx, titleID, expectedRevision int64, health SourceHealth) error {
	raw, err := json.Marshal(health)
	if err != nil {
		return err
	}
	if len(raw) > 4096 {
		return fmt.Errorf("%w: source health exceeds its bound", ErrSeriesPayload)
	}
	res, err := tx.ExecContext(ctx, `UPDATE series_authority SET revision = revision + 1, source_health = ?
		WHERE title_id = ? AND revision = ?`, string(raw), titleID, expectedRevision)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrSeriesRefreshStale
	}
	return nil
}
