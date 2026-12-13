package install

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

var (
	// ErrEverydayCaptureMissing: the pinned current copy retains everyday
	// rows but no participant is composed, so the restore must not replace
	// the database and silently drop them.
	ErrEverydayCaptureMissing = errors.New("install: everyday_capture_missing: the current policy needs its everyday participant")
	// ErrEverydayCaptureInvalid: the pinned capture does not match its manifest.
	ErrEverydayCaptureInvalid = errors.New("install: everyday_capture_invalid: the pinned everyday capture is unusable")
	// ErrEverydayReconcileIncomplete: reconciliation stopped before the
	// captured everyday set was proven complete.
	ErrEverydayReconcileIncomplete = errors.New("install: everyday_reconcile_incomplete: the everyday capture is not fully reconciled")
	// ErrEverydayIdentityConflict: the target row under the same identity
	// retains different accepted evidence, so neither input may overwrite it.
	ErrEverydayIdentityConflict = errors.New("install: everyday_identity_conflict: the target row retains different accepted evidence")
)

// Everyday capture bounds, mirroring the imported-removal capture: one pinned
// current copy never accumulates unbounded rows or bytes before it is refused.
const (
	maxEverydayRowsPerTable = 1000000
	maxEverydayBytes        = 268435456
)

// EverydayManifest is the bounded generation-fenced capture description. It
// carries identities, counts and digests only; the complete accepted rows
// stay in the pinned current copy and are never recaptured from the
// replacement. Feed token hashes travel inside the pinned rows (hash-only at
// rest, never a raw token); the manifest itself holds no token material.
type EverydayManifest struct {
	Version          string `json:"version"`
	InstallationID   string `json:"installationId"`
	Epoch            int64  `json:"epoch"`
	Preferences      int64  `json:"preferences"`
	Shortcuts        int64  `json:"shortcuts"`
	Requests         int64  `json:"requests"`
	Feeds            int64  `json:"feeds"`
	FeedTags         int64  `json:"feedTags"`
	FeedReleaseTypes int64  `json:"feedReleaseTypes"`
	EncodedBytes     int64  `json:"encodedBytes"`
	SHA256           string `json:"sha256"`
}

func (m EverydayManifest) total() int64 {
	return m.Preferences + m.Shortcuts + m.Requests + m.Feeds + m.FeedTags + m.FeedReleaseTypes
}

// EverydayProgress binds one reconciliation to its captured manifest. The
// concrete reconciliation is one bounded transaction, so a progress is only
// ever the initial cursor or done.
type EverydayProgress struct {
	ManifestSHA256 string `json:"manifestSha256"`
	Epoch          int64  `json:"epoch"`
	Done           bool   `json:"done"`
}

// EverydayParticipant restores the current everyday rows (preferences,
// shortcuts, replay requests, calendar feeds and their children) into the
// restored store. Source is the install-opened read-only pinned current
// copy; destination is the restored store so reconciliation uses its
// admitted writer.
type EverydayParticipant interface {
	Capture(ctx context.Context, src *sql.DB, r Recovery) (EverydayManifest, error)
	Verify(ctx context.Context, src *sql.DB, r Recovery, m EverydayManifest) error
	Reconcile(ctx context.Context, src *sql.DB, dest *store.DB, r Recovery, m EverydayManifest, p EverydayProgress) (EverydayProgress, bool, error)
}

// EverydayRecoveryParticipant is the production scalar participant over the
// existing everyday rows. It reads the original explicit columns; it imports
// no domain code and never recaptures from the replacement.
type EverydayRecoveryParticipant struct{}

func validateEverydayManifest(m EverydayManifest) error {
	if m.Version != "everyday_1" {
		return fmt.Errorf("%w: manifest version", ErrEverydayCaptureInvalid)
	}
	for _, count := range []int64{m.Preferences, m.Shortcuts, m.Requests, m.Feeds, m.FeedTags, m.FeedReleaseTypes} {
		if count < 0 || count > maxEverydayRowsPerTable {
			return fmt.Errorf("%w: capture row bound", ErrEverydayCaptureInvalid)
		}
	}
	if m.EncodedBytes < 0 || m.EncodedBytes > maxEverydayBytes {
		return fmt.Errorf("%w: capture byte bound", ErrEverydayCaptureInvalid)
	}
	if len(m.SHA256) != 64 {
		return fmt.Errorf("%w: manifest digest", ErrEverydayCaptureInvalid)
	}
	return nil
}

func verifyEmptyEveryday(ctx context.Context, src *sql.DB) error {
	present, err := everydayTablePresent(ctx, src, "everyday_preference")
	if err != nil {
		return err
	}
	if !present {
		return nil
	}
	var rows int64
	for _, table := range []string{"everyday_preference", "everyday_shortcut", "everyday_request", "calendar_feed"} {
		other, err := everydayTablePresent(ctx, src, table)
		if err != nil {
			return err
		}
		if !other {
			continue
		}
		var count int64
		if err := src.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table).Scan(&count); err != nil {
			return fmt.Errorf("%w: %v", ErrEverydayCaptureInvalid, err)
		}
		rows += count
	}
	if rows > 0 {
		return ErrEverydayCaptureMissing
	}
	return nil
}

// captureEveryday reads the pinned current copy before replacement and
// publishes its bounded manifest in the reconcile journal.
func captureEveryday(ctx context.Context, opts RestoreOptions, r *Recovery) error {
	src, err := openPinned(ctx, r.RecoveryPath)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	if opts.Everyday == nil {
		return verifyEmptyEveryday(ctx, src)
	}
	manifest, err := opts.Everyday.Capture(ctx, src, *r)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrEverydayCaptureInvalid, err)
	}
	if err := validateEverydayManifest(manifest); err != nil {
		return err
	}
	if manifest.Epoch != r.Epoch {
		return fmt.Errorf("%w: manifest generation", ErrEverydayCaptureInvalid)
	}
	if err := opts.Everyday.Verify(ctx, src, *r, manifest); err != nil {
		return fmt.Errorf("%w: %v", ErrEverydayCaptureInvalid, err)
	}
	r.Everyday = &manifest
	r.EverydayProgress = &EverydayProgress{ManifestSHA256: manifest.SHA256, Epoch: manifest.Epoch}
	return nil
}

// finishEveryday reconciles the captured everyday set from the same pinned
// copy after replacement. It never reads the replacement as current data
// authority; a source without a captured manifest must prove itself empty.
func finishEveryday(ctx context.Context, opts RestoreOptions, r Recovery, dest *store.DB) error {
	src, err := openPinned(ctx, r.RecoveryPath)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	if r.Everyday == nil {
		return verifyEmptyEveryday(ctx, src)
	}
	if opts.Everyday == nil {
		return ErrEverydayCaptureMissing
	}
	manifest := *r.Everyday
	if err := validateEverydayManifest(manifest); err != nil {
		return err
	}
	if manifest.Epoch != r.Epoch {
		return fmt.Errorf("%w: manifest generation", ErrEverydayCaptureInvalid)
	}
	if err := opts.Everyday.Verify(ctx, src, r, manifest); err != nil {
		return fmt.Errorf("%w: %v", ErrEverydayCaptureInvalid, err)
	}
	if manifest.total() == 0 {
		return nil
	}
	progress := EverydayProgress{ManifestSHA256: manifest.SHA256, Epoch: manifest.Epoch}
	if r.EverydayProgress != nil {
		progress = *r.EverydayProgress
	}
	_, done, err := opts.Everyday.Reconcile(ctx, src, dest, r, manifest, progress)
	if err != nil {
		if errors.Is(err, ErrEverydayIdentityConflict) {
			return err
		}
		return fmt.Errorf("%w: %v", ErrEverydayReconcileIncomplete, err)
	}
	if !done {
		return fmt.Errorf("%w: reconciliation stopped before completion", ErrEverydayReconcileIncomplete)
	}
	return nil
}

func everydayTablePresent(ctx context.Context, src *sql.DB, name string) (bool, error) {
	var tables int
	if err := src.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&tables); err != nil {
		return false, fmt.Errorf("%w: %v", ErrEverydayCaptureInvalid, err)
	}
	return tables > 0, nil
}

// --- captured row shapes (the exact stored columns) ---

type everydayPreferenceRecord struct {
	SubjectKey        string  `json:"subjectKey"`
	SubjectKind       string  `json:"subjectKind"`
	UserID            *int64  `json:"userId,omitempty"`
	BypassScopeDigest *string `json:"bypassScopeDigest,omitempty"`
	Revision          int64   `json:"revision"`
	DisplayLanguage   *string `json:"displayLanguage,omitempty"`
	CalendarZone      *string `json:"calendarZone,omitempty"`
	SingleKeyEnabled  *bool   `json:"singleKeyEnabled,omitempty"`
	FirstWeekday      *int64  `json:"firstWeekday,omitempty"`
	WeekHeaderKey     *string `json:"weekHeaderKey,omitempty"`
	UpdatedAt         int64   `json:"updatedAt"`
}

type everydayShortcutRecord struct {
	SubjectKey   string `json:"subjectKey"`
	Command      string `json:"command"`
	Ordinal      int64  `json:"ordinal"`
	Key          string `json:"key"`
	ModifierMask int64  `json:"modifierMask"`
	Enabled      int64  `json:"enabled"`
}

type everydayFeedRecord struct {
	ID                  int64  `json:"id"`
	SubjectKey          string `json:"subjectKey"`
	Revision            int64  `json:"revision"`
	Label               string `json:"label"`
	TokenSHA256         string `json:"tokenSha256"`
	LibraryID           *int64 `json:"libraryId,omitempty"`
	SlotID              *int64 `json:"slotId,omitempty"`
	Language            string `json:"language"`
	ScopeRevision       string `json:"scopeRevision"`
	Revoked             int64  `json:"revoked"`
	IncludeUnmonitored  int64  `json:"includeUnmonitored"`
	AllDay              int64  `json:"allDay"`
	SeasonPremieresOnly int64  `json:"seasonPremieresOnly"`
	IncludeSpecials     int64  `json:"includeSpecials"`
	PastDays            int64  `json:"pastDays"`
	FutureDays          int64  `json:"futureDays"`
	Zone                string `json:"zone"`
	Kind                string `json:"kind"`
	CreatedAt           int64  `json:"createdAt"`
	UpdatedAt           int64  `json:"updatedAt"`
}

type everydayFeedTagRecord struct {
	FeedID  int64 `json:"feedId"`
	TagID   int64 `json:"tagId"`
	Ordinal int64 `json:"ordinal"`
}

type everydayFeedReleaseTypeRecord struct {
	FeedID      int64  `json:"feedId"`
	ReleaseType string `json:"releaseType"`
}

type everydayRequestRecord struct {
	SubjectKey      string  `json:"subjectKey"`
	Operation       string  `json:"operation"`
	ResourceKind    string  `json:"resourceKind"`
	ResourceKey     string  `json:"resourceKey"`
	RequestID       string  `json:"requestId"`
	PayloadDigest   string  `json:"payloadDigest"`
	State           string  `json:"state"`
	ResultNamespace string  `json:"resultNamespace"`
	ResultID        *int64  `json:"resultId,omitempty"`
	ResultRevision  *int64  `json:"resultRevision,omitempty"`
	ResultDigest    string  `json:"resultDigest"`
	ResultKind      string  `json:"resultKind"`
	ResultSchema    int64   `json:"resultSchema"`
	ResultStatus    int64   `json:"resultStatus"`
	ResultBody      *string `json:"resultBody,omitempty"`
	CreatedAt       int64   `json:"createdAt"`
}

type everydayData struct {
	preferences []everydayPreferenceRecord
	shortcuts   []everydayShortcutRecord
	requests    []everydayRequestRecord
	feeds       []everydayFeedRecord
	feedTags    []everydayFeedTagRecord
	feedTypes   []everydayFeedReleaseTypeRecord
}

const everydayPrefSelect = `subject_key, subject_kind, user_id, bypass_scope_digest, revision,
	display_language, calendar_zone, single_key_enabled, first_weekday, week_header_key, updated_at`

func scanEverydayPreferenceRow(scan func(...any) error) (everydayPreferenceRecord, error) {
	var p everydayPreferenceRecord
	var userID, weekday sql.NullInt64
	var bypass, lang, zone, header sql.NullString
	var single sql.NullInt64
	if err := scan(&p.SubjectKey, &p.SubjectKind, &userID, &bypass, &p.Revision,
		&lang, &zone, &single, &weekday, &header, &p.UpdatedAt); err != nil {
		return p, err
	}
	if userID.Valid {
		v := userID.Int64
		p.UserID = &v
	}
	if bypass.Valid {
		v := bypass.String
		p.BypassScopeDigest = &v
	}
	if lang.Valid {
		v := lang.String
		p.DisplayLanguage = &v
	}
	if zone.Valid {
		v := zone.String
		p.CalendarZone = &v
	}
	if single.Valid {
		v := single.Int64 != 0
		p.SingleKeyEnabled = &v
	}
	if weekday.Valid {
		v := weekday.Int64
		p.FirstWeekday = &v
	}
	if header.Valid {
		v := header.String
		p.WeekHeaderKey = &v
	}
	return p, nil
}

const everydayFeedSelect = `id, subject_key, revision, label, token_sha256, library_id, slot_id,
	language, scope_revision, revoked, include_unmonitored, all_day, season_premieres_only,
	include_specials, past_days, future_days, zone, kind, created_at, updated_at`

func scanEverydayFeedRow(scan func(...any) error) (everydayFeedRecord, error) {
	var f everydayFeedRecord
	var library, slot sql.NullInt64
	if err := scan(&f.ID, &f.SubjectKey, &f.Revision, &f.Label, &f.TokenSHA256, &library, &slot,
		&f.Language, &f.ScopeRevision, &f.Revoked, &f.IncludeUnmonitored, &f.AllDay,
		&f.SeasonPremieresOnly, &f.IncludeSpecials, &f.PastDays, &f.FutureDays,
		&f.Zone, &f.Kind, &f.CreatedAt, &f.UpdatedAt); err != nil {
		return f, err
	}
	if library.Valid {
		v := library.Int64
		f.LibraryID = &v
	}
	if slot.Valid {
		v := slot.Int64
		f.SlotID = &v
	}
	return f, nil
}

func loadEveryday(ctx context.Context, src *sql.DB) (everydayData, error) {
	var data everydayData
	present, err := everydayTablePresent(ctx, src, "everyday_preference")
	if err != nil || !present {
		return data, err
	}
	rows, err := src.QueryContext(ctx, `SELECT `+everydayPrefSelect+` FROM everyday_preference ORDER BY subject_key`)
	if err != nil {
		return data, fmt.Errorf("%w: %v", ErrEverydayCaptureInvalid, err)
	}
	for rows.Next() {
		if len(data.preferences) >= maxEverydayRowsPerTable {
			_ = rows.Close()
			return data, fmt.Errorf("%w: capture row bound", ErrEverydayCaptureInvalid)
		}
		p, err := scanEverydayPreferenceRow(rows.Scan)
		if err != nil {
			_ = rows.Close()
			return data, fmt.Errorf("%w: %v", ErrEverydayCaptureInvalid, err)
		}
		data.preferences = append(data.preferences, p)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return data, fmt.Errorf("%w: %v", ErrEverydayCaptureInvalid, err)
	}
	if data.shortcuts, err = loadEverydayShortcuts(ctx, src); err != nil {
		return everydayData{}, err
	}
	if data.feeds, data.feedTags, data.feedTypes, err = loadEverydayFeeds(ctx, src); err != nil {
		return everydayData{}, err
	}
	if data.requests, err = loadEverydayRequests(ctx, src); err != nil {
		return everydayData{}, err
	}
	return data, nil
}

func loadEverydayShortcuts(ctx context.Context, src *sql.DB) ([]everydayShortcutRecord, error) {
	present, err := everydayTablePresent(ctx, src, "everyday_shortcut")
	if err != nil || !present {
		return nil, err
	}
	rows, err := src.QueryContext(ctx, `SELECT subject_key, command, ordinal, key, modifier_mask, enabled
		FROM everyday_shortcut ORDER BY subject_key, command`)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrEverydayCaptureInvalid, err)
	}
	defer func() { _ = rows.Close() }()
	var out []everydayShortcutRecord
	for rows.Next() {
		if len(out) >= maxEverydayRowsPerTable {
			return nil, fmt.Errorf("%w: capture row bound", ErrEverydayCaptureInvalid)
		}
		var r everydayShortcutRecord
		if err := rows.Scan(&r.SubjectKey, &r.Command, &r.Ordinal, &r.Key, &r.ModifierMask, &r.Enabled); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrEverydayCaptureInvalid, err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrEverydayCaptureInvalid, err)
	}
	return out, nil
}

func loadEverydayFeeds(ctx context.Context, src *sql.DB) ([]everydayFeedRecord, []everydayFeedTagRecord, []everydayFeedReleaseTypeRecord, error) {
	present, err := everydayTablePresent(ctx, src, "calendar_feed")
	if err != nil || !present {
		return nil, nil, nil, err
	}
	rows, err := src.QueryContext(ctx, `SELECT `+everydayFeedSelect+` FROM calendar_feed ORDER BY id`)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("%w: %v", ErrEverydayCaptureInvalid, err)
	}
	var feeds []everydayFeedRecord
	for rows.Next() {
		if len(feeds) >= maxEverydayRowsPerTable {
			_ = rows.Close()
			return nil, nil, nil, fmt.Errorf("%w: capture row bound", ErrEverydayCaptureInvalid)
		}
		f, err := scanEverydayFeedRow(rows.Scan)
		if err != nil {
			_ = rows.Close()
			return nil, nil, nil, fmt.Errorf("%w: %v", ErrEverydayCaptureInvalid, err)
		}
		feeds = append(feeds, f)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, nil, nil, fmt.Errorf("%w: %v", ErrEverydayCaptureInvalid, err)
	}
	tagRows, err := src.QueryContext(ctx, `SELECT feed_id, tag_id, ordinal FROM calendar_feed_tag ORDER BY feed_id, tag_id`)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("%w: %v", ErrEverydayCaptureInvalid, err)
	}
	defer func() { _ = tagRows.Close() }()
	var tags []everydayFeedTagRecord
	for tagRows.Next() {
		if len(tags) >= maxEverydayRowsPerTable {
			return nil, nil, nil, fmt.Errorf("%w: capture row bound", ErrEverydayCaptureInvalid)
		}
		var r everydayFeedTagRecord
		if err := tagRows.Scan(&r.FeedID, &r.TagID, &r.Ordinal); err != nil {
			return nil, nil, nil, fmt.Errorf("%w: %v", ErrEverydayCaptureInvalid, err)
		}
		tags = append(tags, r)
	}
	if err := tagRows.Err(); err != nil {
		return nil, nil, nil, fmt.Errorf("%w: %v", ErrEverydayCaptureInvalid, err)
	}
	if err := tagRows.Close(); err != nil {
		return nil, nil, nil, fmt.Errorf("%w: %v", ErrEverydayCaptureInvalid, err)
	}
	typeRows, err := src.QueryContext(ctx, `SELECT feed_id, release_type FROM calendar_feed_release_type ORDER BY feed_id, release_type`)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("%w: %v", ErrEverydayCaptureInvalid, err)
	}
	defer func() { _ = typeRows.Close() }()
	var types []everydayFeedReleaseTypeRecord
	for typeRows.Next() {
		if len(types) >= maxEverydayRowsPerTable {
			return nil, nil, nil, fmt.Errorf("%w: capture row bound", ErrEverydayCaptureInvalid)
		}
		var r everydayFeedReleaseTypeRecord
		if err := typeRows.Scan(&r.FeedID, &r.ReleaseType); err != nil {
			return nil, nil, nil, fmt.Errorf("%w: %v", ErrEverydayCaptureInvalid, err)
		}
		types = append(types, r)
	}
	if err := typeRows.Err(); err != nil {
		return nil, nil, nil, fmt.Errorf("%w: %v", ErrEverydayCaptureInvalid, err)
	}
	return feeds, tags, types, nil
}

const everydayRequestSelect = `subject_key, operation, resource_kind, resource_key, request_id,
	payload_digest, state, result_namespace, result_id, result_revision, result_digest,
	result_kind, result_schema, result_status, result_body, created_at`

func scanEverydayRequestRow(scan func(...any) error) (everydayRequestRecord, error) {
	var r everydayRequestRecord
	var resultID, resultRevision sql.NullInt64
	var body sql.NullString
	if err := scan(&r.SubjectKey, &r.Operation, &r.ResourceKind, &r.ResourceKey, &r.RequestID,
		&r.PayloadDigest, &r.State, &r.ResultNamespace, &resultID, &resultRevision,
		&r.ResultDigest, &r.ResultKind, &r.ResultSchema, &r.ResultStatus, &body, &r.CreatedAt); err != nil {
		return r, err
	}
	if resultID.Valid {
		v := resultID.Int64
		r.ResultID = &v
	}
	if resultRevision.Valid {
		v := resultRevision.Int64
		r.ResultRevision = &v
	}
	if body.Valid {
		v := body.String
		r.ResultBody = &v
	}
	return r, nil
}

func loadEverydayRequests(ctx context.Context, src *sql.DB) ([]everydayRequestRecord, error) {
	present, err := everydayTablePresent(ctx, src, "everyday_request")
	if err != nil || !present {
		return nil, err
	}
	rows, err := src.QueryContext(ctx, `SELECT `+everydayRequestSelect+`
		FROM everyday_request ORDER BY subject_key, operation, request_id`)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrEverydayCaptureInvalid, err)
	}
	defer func() { _ = rows.Close() }()
	var out []everydayRequestRecord
	for rows.Next() {
		if len(out) >= maxEverydayRowsPerTable {
			return nil, fmt.Errorf("%w: capture row bound", ErrEverydayCaptureInvalid)
		}
		r, err := scanEverydayRequestRow(rows.Scan)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrEverydayCaptureInvalid, err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrEverydayCaptureInvalid, err)
	}
	return out, nil
}

func everydayManifestOf(data everydayData, installationID string, epoch int64) (EverydayManifest, error) {
	m := EverydayManifest{
		Version: "everyday_1", InstallationID: installationID, Epoch: epoch,
		Preferences: int64(len(data.preferences)), Shortcuts: int64(len(data.shortcuts)),
		Requests: int64(len(data.requests)), Feeds: int64(len(data.feeds)),
		FeedTags: int64(len(data.feedTags)), FeedReleaseTypes: int64(len(data.feedTypes)),
	}
	whole := sha256.New()
	add := func(record any) error {
		body, err := json.Marshal(record)
		if err != nil {
			return err
		}
		m.EncodedBytes += int64(len(body))
		if m.EncodedBytes > maxEverydayBytes {
			return fmt.Errorf("%w: capture byte bound", ErrEverydayCaptureInvalid)
		}
		whole.Write(body)
		return nil
	}
	for _, r := range data.preferences {
		if err := add(r); err != nil {
			return m, err
		}
	}
	for _, r := range data.shortcuts {
		if err := add(r); err != nil {
			return m, err
		}
	}
	for _, r := range data.feeds {
		if err := add(r); err != nil {
			return m, err
		}
	}
	for _, r := range data.feedTags {
		if err := add(r); err != nil {
			return m, err
		}
	}
	for _, r := range data.feedTypes {
		if err := add(r); err != nil {
			return m, err
		}
	}
	for _, r := range data.requests {
		if err := add(r); err != nil {
			return m, err
		}
	}
	m.SHA256 = hex.EncodeToString(whole.Sum(nil))
	return m, nil
}

func captureEverydayData(ctx context.Context, src *sql.DB, r Recovery) (everydayData, EverydayManifest, error) {
	m := EverydayManifest{Version: "everyday_1", Epoch: r.Epoch}
	if err := src.QueryRowContext(ctx, `SELECT install_id FROM installation WHERE id = 1`).Scan(&m.InstallationID); err != nil {
		return everydayData{}, m, fmt.Errorf("%w: %v", ErrEverydayCaptureInvalid, err)
	}
	data, err := loadEveryday(ctx, src)
	if err != nil {
		return everydayData{}, m, err
	}
	m, err = everydayManifestOf(data, m.InstallationID, r.Epoch)
	if err != nil {
		return everydayData{}, m, err
	}
	return data, m, nil
}

// Capture summarizes every everyday row of the pinned current copy.
func (EverydayRecoveryParticipant) Capture(ctx context.Context, src *sql.DB, r Recovery) (EverydayManifest, error) {
	_, m, err := captureEverydayData(ctx, src, r)
	return m, err
}

// Verify recomputes the manifest over the same pinned source.
func (EverydayRecoveryParticipant) Verify(ctx context.Context, src *sql.DB, r Recovery, m EverydayManifest) error {
	_, again, err := captureEverydayData(ctx, src, r)
	if err != nil {
		return err
	}
	if again != m {
		return fmt.Errorf("%w: manifest does not match the pinned copy", ErrEverydayCaptureInvalid)
	}
	return nil
}

// Reconcile merges the captured everyday set into the restored store in one
// bounded transaction: absent rows are inserted, identical rows are no-ops,
// and a row under the same identity with different accepted evidence refuses
// the whole reconciliation instead of being overwritten.
//
// shortcut: one transaction for the whole bounded capture (row and byte caps
// above bound its size) rather than a per-row cursor; a crash rolls it back
// and the retained journal replays it idempotently on resume.
func (EverydayRecoveryParticipant) Reconcile(ctx context.Context, src *sql.DB, dest *store.DB, r Recovery, m EverydayManifest, p EverydayProgress) (EverydayProgress, bool, error) {
	if p.Epoch != m.Epoch || p.ManifestSHA256 != m.SHA256 {
		return p, false, fmt.Errorf("%w: progress generation", ErrEverydayCaptureInvalid)
	}
	data, again, err := captureEverydayData(ctx, src, r)
	if err != nil {
		return p, false, err
	}
	if again != m {
		return p, false, fmt.Errorf("%w: manifest does not match the pinned copy", ErrEverydayCaptureInvalid)
	}
	if err := dest.Write(ctx, func(tx *sql.Tx) error {
		return reconcileEveryday(ctx, tx, data)
	}); err != nil {
		return p, false, err
	}
	p.Done = true
	return p, true, nil
}

func reconcileEveryday(ctx context.Context, tx *sql.Tx, data everydayData) error {
	for _, pref := range data.preferences {
		if err := reconcileEverydayPreference(ctx, tx, pref); err != nil {
			return err
		}
	}
	for _, shortcut := range data.shortcuts {
		if err := reconcileEverydayShortcut(ctx, tx, shortcut); err != nil {
			return err
		}
	}
	for _, feed := range data.feeds {
		if err := reconcileEverydayFeed(ctx, tx, feed); err != nil {
			return err
		}
	}
	for _, tag := range data.feedTags {
		if err := reconcileEverydayFeedTag(ctx, tx, tag); err != nil {
			return err
		}
	}
	for _, kind := range data.feedTypes {
		var present int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM calendar_feed_release_type
			WHERE feed_id = ? AND release_type = ?`, kind.FeedID, kind.ReleaseType).Scan(&present); err != nil {
			return err
		}
		if present == 0 {
			if _, err := tx.ExecContext(ctx, `INSERT INTO calendar_feed_release_type (feed_id, release_type)
				VALUES (?, ?)`, kind.FeedID, kind.ReleaseType); err != nil {
				return err
			}
		}
	}
	for _, req := range data.requests {
		if err := reconcileEverydayRequest(ctx, tx, req); err != nil {
			return err
		}
	}
	return nil
}

func ptrInt64Arg(v *int64) any {
	if v == nil {
		return nil
	}
	return *v
}

func ptrStringArg(v *string) any {
	if v == nil {
		return nil
	}
	return *v
}

func ptrBoolArg(v *bool) any {
	if v == nil {
		return nil
	}
	if *v {
		return int64(1)
	}
	return int64(0)
}

func reconcileEverydayPreference(ctx context.Context, tx *sql.Tx, pref everydayPreferenceRecord) error {
	var aliases int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM everyday_preference
		WHERE subject_key = ? OR (subject_kind = 'user' AND user_id = ?)
			OR (subject_kind = 'local_bypass' AND bypass_scope_digest = ?)`,
		pref.SubjectKey, ptrInt64Arg(pref.UserID), ptrStringArg(pref.BypassScopeDigest)).Scan(&aliases); err != nil {
		return err
	}
	if aliases > 1 {
		return fmt.Errorf("%w: preference identity aliases %d rows", ErrEverydayIdentityConflict, aliases)
	}
	if aliases == 1 {
		existing, err := scanEverydayPreferenceRow(tx.QueryRowContext(ctx,
			`SELECT `+everydayPrefSelect+` FROM everyday_preference WHERE subject_key = ? OR
				(subject_kind = 'user' AND user_id = ?) OR
				(subject_kind = 'local_bypass' AND bypass_scope_digest = ?) LIMIT 1`,
			pref.SubjectKey, ptrInt64Arg(pref.UserID), ptrStringArg(pref.BypassScopeDigest)).Scan)
		if err != nil {
			return err
		}
		want, _ := json.Marshal(pref)
		got, _ := json.Marshal(existing)
		if string(want) != string(got) {
			return fmt.Errorf("%w: preference %s changed", ErrEverydayIdentityConflict, pref.SubjectKey)
		}
		return nil
	}
	if pref.UserID != nil {
		var users int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM "user" WHERE id = ?`, *pref.UserID).Scan(&users); err != nil {
			return err
		}
		if users == 0 {
			return fmt.Errorf("%w: preference user %d is absent from the restored store", ErrEverydayIdentityConflict, *pref.UserID)
		}
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO everyday_preference (`+everydayPrefSelect+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		pref.SubjectKey, pref.SubjectKind, ptrInt64Arg(pref.UserID), ptrStringArg(pref.BypassScopeDigest),
		pref.Revision, ptrStringArg(pref.DisplayLanguage), ptrStringArg(pref.CalendarZone),
		ptrBoolArg(pref.SingleKeyEnabled), ptrInt64Arg(pref.FirstWeekday),
		ptrStringArg(pref.WeekHeaderKey), pref.UpdatedAt)
	return err
}

func reconcileEverydayShortcut(ctx context.Context, tx *sql.Tx, shortcut everydayShortcutRecord) error {
	var aliases int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM everyday_shortcut
		WHERE (subject_key = ? AND command = ?) OR (subject_key = ? AND ordinal = ?)`,
		shortcut.SubjectKey, shortcut.Command, shortcut.SubjectKey, shortcut.Ordinal).Scan(&aliases); err != nil {
		return err
	}
	if aliases > 1 {
		return fmt.Errorf("%w: shortcut identity aliases %d rows", ErrEverydayIdentityConflict, aliases)
	}
	if aliases == 1 {
		var existing everydayShortcutRecord
		if err := tx.QueryRowContext(ctx, `SELECT subject_key, command, ordinal, key, modifier_mask, enabled
			FROM everyday_shortcut WHERE (subject_key = ? AND command = ?) OR (subject_key = ? AND ordinal = ?) LIMIT 1`,
			shortcut.SubjectKey, shortcut.Command, shortcut.SubjectKey, shortcut.Ordinal).
			Scan(&existing.SubjectKey, &existing.Command, &existing.Ordinal, &existing.Key, &existing.ModifierMask, &existing.Enabled); err != nil {
			return err
		}
		if existing != shortcut {
			return fmt.Errorf("%w: shortcut %s/%s changed", ErrEverydayIdentityConflict, shortcut.SubjectKey, shortcut.Command)
		}
		return nil
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO everyday_shortcut
		(subject_key, command, ordinal, key, modifier_mask, enabled) VALUES (?, ?, ?, ?, ?, ?)`,
		shortcut.SubjectKey, shortcut.Command, shortcut.Ordinal, shortcut.Key, shortcut.ModifierMask, shortcut.Enabled)
	return err
}

func refPresent(ctx context.Context, tx *sql.Tx, id *int64, table string) (bool, error) {
	if id == nil {
		return false, nil
	}
	var present int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table+` WHERE id = ?`, *id).Scan(&present); err != nil {
		return false, err
	}
	return present == 1, nil
}

func reconcileEverydayFeed(ctx context.Context, tx *sql.Tx, feed everydayFeedRecord) error {
	libraryPresent, err := refPresent(ctx, tx, feed.LibraryID, "library")
	if err != nil {
		return err
	}
	slotPresent, err := refPresent(ctx, tx, feed.SlotID, "slot")
	if err != nil {
		return err
	}
	// A scope reference the restored catalogue no longer holds merges as
	// unset, the same precedent the imported-removal overlay applies to an
	// absent title; the feed row itself is never dropped.
	expected := feed
	if feed.LibraryID != nil && !libraryPresent {
		expected.LibraryID = nil
	}
	if feed.SlotID != nil && !slotPresent {
		expected.SlotID = nil
	}
	var aliases int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM calendar_feed
		WHERE id = ? OR token_sha256 = ?`, feed.ID, feed.TokenSHA256).Scan(&aliases); err != nil {
		return err
	}
	if aliases > 1 {
		return fmt.Errorf("%w: feed identity aliases %d rows", ErrEverydayIdentityConflict, aliases)
	}
	if aliases == 1 {
		existing, err := scanEverydayFeedRow(tx.QueryRowContext(ctx,
			`SELECT `+everydayFeedSelect+` FROM calendar_feed
			WHERE id = ? OR token_sha256 = ? LIMIT 1`, feed.ID, feed.TokenSHA256).Scan)
		if err != nil {
			return err
		}
		want, _ := json.Marshal(expected)
		got, _ := json.Marshal(existing)
		if string(want) != string(got) {
			return fmt.Errorf("%w: feed %d changed", ErrEverydayIdentityConflict, feed.ID)
		}
		return nil
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO calendar_feed (`+everydayFeedSelect+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		expected.ID, expected.SubjectKey, expected.Revision, expected.Label, expected.TokenSHA256,
		ptrInt64Arg(expected.LibraryID), ptrInt64Arg(expected.SlotID), expected.Language,
		expected.ScopeRevision, expected.Revoked, expected.IncludeUnmonitored, expected.AllDay,
		expected.SeasonPremieresOnly, expected.IncludeSpecials, expected.PastDays, expected.FutureDays,
		expected.Zone, expected.Kind, expected.CreatedAt, expected.UpdatedAt)
	return err
}

func reconcileEverydayFeedTag(ctx context.Context, tx *sql.Tx, tag everydayFeedTagRecord) error {
	var aliases int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM calendar_feed_tag
		WHERE (feed_id = ? AND tag_id = ?) OR (feed_id = ? AND ordinal = ?)`,
		tag.FeedID, tag.TagID, tag.FeedID, tag.Ordinal).Scan(&aliases); err != nil {
		return err
	}
	if aliases > 1 {
		return fmt.Errorf("%w: feed tag identity aliases %d rows", ErrEverydayIdentityConflict, aliases)
	}
	if aliases == 1 {
		var existing everydayFeedTagRecord
		if err := tx.QueryRowContext(ctx, `SELECT feed_id, tag_id, ordinal FROM calendar_feed_tag
			WHERE (feed_id = ? AND tag_id = ?) OR (feed_id = ? AND ordinal = ?) LIMIT 1`,
			tag.FeedID, tag.TagID, tag.FeedID, tag.Ordinal).
			Scan(&existing.FeedID, &existing.TagID, &existing.Ordinal); err != nil {
			return err
		}
		if existing != tag {
			return fmt.Errorf("%w: feed tag %d/%d changed", ErrEverydayIdentityConflict, tag.FeedID, tag.TagID)
		}
		return nil
	}
	present, err := refPresent(ctx, tx, &tag.TagID, "tag")
	if err != nil {
		return err
	}
	if !present {
		return nil // the tag is gone from the restored catalogue; the child merges as absent
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO calendar_feed_tag (feed_id, tag_id, ordinal) VALUES (?, ?, ?)`,
		tag.FeedID, tag.TagID, tag.Ordinal)
	return err
}

func reconcileEverydayRequest(ctx context.Context, tx *sql.Tx, req everydayRequestRecord) error {
	var aliases int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM everyday_request
		WHERE subject_key = ? AND operation = ? AND request_id = ?`,
		req.SubjectKey, req.Operation, req.RequestID).Scan(&aliases); err != nil {
		return err
	}
	if aliases == 1 {
		existing, err := scanEverydayRequestRow(tx.QueryRowContext(ctx,
			`SELECT `+everydayRequestSelect+` FROM everyday_request
			WHERE subject_key = ? AND operation = ? AND request_id = ?`,
			req.SubjectKey, req.Operation, req.RequestID).Scan)
		if err != nil {
			return err
		}
		want, _ := json.Marshal(req)
		got, _ := json.Marshal(existing)
		if string(want) != string(got) {
			return fmt.Errorf("%w: replay request %s/%s/%s changed",
				ErrEverydayIdentityConflict, req.SubjectKey, req.Operation, req.RequestID)
		}
		return nil
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO everyday_request (`+everydayRequestSelect+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		req.SubjectKey, req.Operation, req.ResourceKind, req.ResourceKey, req.RequestID,
		req.PayloadDigest, req.State, req.ResultNamespace, ptrInt64Arg(req.ResultID),
		ptrInt64Arg(req.ResultRevision), req.ResultDigest, req.ResultKind, req.ResultSchema,
		req.ResultStatus, ptrStringArg(req.ResultBody), req.CreatedAt)
	return err
}
