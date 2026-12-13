package library

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
)

// ErrEverydayConflict is a stale revision or a replay key reused with a
// different payload. Nothing it names is changed.
var ErrEverydayConflict = errors.New("library: everyday conflict")

// EverydayPreference is one subject's persisted everyday parent row. Absence
// is reported by the read's ok result, never as a zero row: no row means no
// explicit preference was ever configured.
type EverydayPreference struct {
	SubjectKey        string
	SubjectKind       string
	UserID            *int64
	BypassScopeDigest *string
	Revision          int64
	DisplayLanguage   *string
	CalendarZone      *string
	SingleKeyEnabled  *bool
	FirstWeekday      *int64
	WeekHeaderKey     *string
	UpdatedAt         int64
}

// ValidateZone refuses a zone that cannot name a civil day. "Local" never
// persists: it would silently change meaning between hosts.
func ValidateZone(zone string) error {
	if zone == "" || zone == "Local" || len(zone) > 128 {
		return fmt.Errorf("%w: calendar zone", ErrInvalidInput)
	}
	if _, err := time.LoadLocation(zone); err != nil {
		return fmt.Errorf("%w: calendar zone %q", ErrInvalidInput, zone)
	}
	return nil
}

func validateSubjectShape(s auth.PersistentSubject) error {
	if len(s.Key) != 64 {
		return fmt.Errorf("%w: subject key", ErrInvalidInput)
	}
	for _, c := range s.Key {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return fmt.Errorf("%w: subject key", ErrInvalidInput)
		}
	}
	switch s.Kind {
	case auth.SubjectUser:
		if s.UserID <= 0 || s.BypassScopeDigest != "" {
			return fmt.Errorf("%w: user subject", ErrInvalidInput)
		}
	case auth.SubjectLocalBypass:
		if s.UserID != 0 || len(s.BypassScopeDigest) != 64 {
			return fmt.Errorf("%w: bypass subject", ErrInvalidInput)
		}
	default:
		return fmt.Errorf("%w: subject kind", ErrInvalidInput)
	}
	return nil
}

const everydayPrefColumns = `subject_key, subject_kind, user_id, bypass_scope_digest, revision,
	display_language, calendar_zone, single_key_enabled, first_weekday, week_header_key, updated_at`

func scanEverydayPreference(row interface{ Scan(...any) error }) (EverydayPreference, error) {
	var p EverydayPreference
	var userID, lang, zone, header, bypass sql.NullString
	var userIDInt sql.NullInt64
	var single sql.NullInt64
	var weekday sql.NullInt64
	if err := row.Scan(&p.SubjectKey, &p.SubjectKind, &userIDInt, &bypass, &p.Revision,
		&lang, &zone, &single, &weekday, &header, &p.UpdatedAt); err != nil {
		return EverydayPreference{}, err
	}
	if userIDInt.Valid {
		v := userIDInt.Int64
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
	_ = userID
	return p, nil
}

// ReadEverydayPreference reads the subject's parent row inside tx. A missing
// row is (zero, false), never an initialized default.
func ReadEverydayPreference(ctx context.Context, tx *sql.Tx, subject auth.PersistentSubject) (EverydayPreference, bool, error) {
	if err := validateSubjectShape(subject); err != nil {
		return EverydayPreference{}, false, err
	}
	row := tx.QueryRowContext(ctx, `SELECT `+everydayPrefColumns+` FROM everyday_preference WHERE subject_key = ?`, string(subject.Key))
	p, err := scanEverydayPreference(row)
	if errors.Is(err, sql.ErrNoRows) {
		return EverydayPreference{}, false, nil
	}
	if err != nil {
		return EverydayPreference{}, false, err
	}
	return p, true, nil
}

// preferenceResult is the exact stored representation of one accepted
// preference patch. Revision travels as text, as the API renders it.
type preferenceResult struct {
	State            string  `json:"state"`
	Revision         string  `json:"revision"`
	DisplayLanguage  *string `json:"displayLanguage"`
	CalendarZone     *string `json:"calendarZone"`
	SingleKeyEnabled *bool   `json:"singleKeyEnabled"`
	FirstWeekday     *int64  `json:"firstWeekday"`
	WeekHeaderKey    *string `json:"weekHeaderKey"`
	Shortcuts        *string `json:"shortcuts"`
}

func encodePreferenceResult(p EverydayPreference) []byte {
	body, _ := json.Marshal(preferenceResult{
		State: "configured", Revision: fmt.Sprint(p.Revision),
		DisplayLanguage: p.DisplayLanguage, CalendarZone: p.CalendarZone,
		SingleKeyEnabled: p.SingleKeyEnabled, FirstWeekday: p.FirstWeekday,
		WeekHeaderKey: p.WeekHeaderKey,
	})
	return body
}

func decodePreferenceResult(body []byte, key, kind string, userID int64, bypass string) (EverydayPreference, error) {
	var r preferenceResult
	if err := json.Unmarshal(body, &r); err != nil || r.State != "configured" {
		return EverydayPreference{}, fmt.Errorf("%w: stored preference result", ErrInvalidInput)
	}
	var rev int64
	if _, err := fmt.Sscan(r.Revision, &rev); err != nil || rev <= 0 || fmt.Sprint(rev) != r.Revision {
		return EverydayPreference{}, fmt.Errorf("%w: stored preference revision", ErrInvalidInput)
	}
	p := EverydayPreference{
		SubjectKey: key, SubjectKind: kind, Revision: rev,
		DisplayLanguage: r.DisplayLanguage, CalendarZone: r.CalendarZone,
		SingleKeyEnabled: r.SingleKeyEnabled, FirstWeekday: r.FirstWeekday, WeekHeaderKey: r.WeekHeaderKey,
	}
	if userID > 0 {
		p.UserID = &userID
	}
	if bypass != "" {
		p.BypassScopeDigest = &bypass
	}
	return p, nil
}

func zonePayloadDigest(zone string, expected *int64) string {
	exp := "absent"
	if expected != nil {
		exp = fmt.Sprint(*expected)
	}
	sum := sha256.Sum256([]byte("everyday.zone\x00" + exp + "\x00" + zone))
	return hex.EncodeToString(sum[:])
}

// PatchEverydayZone sets the selected Calendar zone for the subject inside
// tx, with exact replay: the same request id and payload returns the
// originally accepted preference even after a later edit; the same id with a
// different payload conflicts. expected nil requires the row absent; a
// non-nil expected requires that exact revision. Replay is checked before
// any fresh absence/CAS rule.
func PatchEverydayZone(ctx context.Context, tx *sql.Tx, subject auth.PersistentSubject,
	zone string, expected *int64, requestID string, now int64) (EverydayPreference, bool, error) {
	if err := validateSubjectShape(subject); err != nil {
		return EverydayPreference{}, false, err
	}
	if err := ValidateZone(zone); err != nil {
		return EverydayPreference{}, false, err
	}
	if len(requestID) < 1 || len(requestID) > 128 || now < 0 {
		return EverydayPreference{}, false, fmt.Errorf("%w: zone patch request", ErrInvalidInput)
	}
	userID := subject.UserID
	digest := zonePayloadDigest(zone, expected)

	var storedDigest, storedBody string
	err := tx.QueryRowContext(ctx, `SELECT payload_digest, COALESCE(result_body, '') FROM everyday_request
		WHERE subject_key = ? AND operation = 'preference_patch' AND request_id = ?`,
		string(subject.Key), requestID).Scan(&storedDigest, &storedBody)
	if err == nil {
		if storedDigest != digest {
			return EverydayPreference{}, false, fmt.Errorf("%w: request id reused with a different payload", ErrEverydayConflict)
		}
		p, derr := decodePreferenceResult([]byte(storedBody), string(subject.Key), string(subject.Kind), userID, subject.BypassScopeDigest)
		if derr != nil {
			return EverydayPreference{}, false, derr
		}
		return p, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return EverydayPreference{}, false, err
	}

	current, present, err := ReadEverydayPreference(ctx, tx, subject)
	if err != nil {
		return EverydayPreference{}, false, err
	}
	var uid, bypass any
	if subject.Kind == auth.SubjectUser {
		uid = subject.UserID
	} else {
		bypass = subject.BypassScopeDigest
	}
	var next EverydayPreference
	if expected == nil {
		if present {
			return EverydayPreference{}, false, fmt.Errorf("%w: preference already configured at revision %d", ErrEverydayConflict, current.Revision)
		}
		next = EverydayPreference{
			SubjectKey: string(subject.Key), SubjectKind: string(subject.Kind),
			UserID: intPtrOrNil(subject.UserID), BypassScopeDigest: strPtrOrNil(subject.BypassScopeDigest),
			Revision: 1, CalendarZone: &zone, UpdatedAt: now,
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO everyday_preference (`+everydayPrefColumns+`)
			VALUES (?, ?, ?, ?, 1, NULL, ?, NULL, NULL, NULL, ?)`,
			next.SubjectKey, next.SubjectKind, uid, bypass, zone, now); err != nil {
			return EverydayPreference{}, false, err
		}
	} else {
		if !present || current.Revision != *expected {
			return EverydayPreference{}, false, fmt.Errorf("%w: preference revision", ErrEverydayConflict)
		}
		res, err := tx.ExecContext(ctx, `UPDATE everyday_preference SET calendar_zone = ?, revision = revision + 1, updated_at = ?
			WHERE subject_key = ? AND revision = ?`, zone, now, string(subject.Key), *expected)
		if err != nil {
			return EverydayPreference{}, false, err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return EverydayPreference{}, false, fmt.Errorf("%w: preference revision", ErrEverydayConflict)
		}
		next = current
		next.Revision++
		next.CalendarZone = &zone
		next.UpdatedAt = now
	}
	body := encodePreferenceResult(next)
	bodyDigest := sha256.Sum256(body)
	if _, err := tx.ExecContext(ctx, `INSERT INTO everyday_request
		(subject_key, operation, resource_kind, resource_key, request_id, payload_digest, state,
		 result_namespace, result_id, result_revision, result_digest, result_kind, result_schema,
		 result_status, result_body, created_at)
		VALUES (?, 'preference_patch', 'preference', 'preference', ?, ?, 'completed',
		 'everyday.preference', NULL, ?, ?, 'user_preference', 1, 200, ?, ?)`,
		string(subject.Key), requestID, digest, next.Revision, hex.EncodeToString(bodyDigest[:]),
		string(body), now); err != nil {
		return EverydayPreference{}, false, err
	}
	return next, false, nil
}

func strPtrOrNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func intPtrOrNil(v int64) *int64 {
	if v <= 0 {
		return nil
	}
	return &v
}
