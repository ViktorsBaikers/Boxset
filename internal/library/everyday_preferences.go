package library

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/language"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
)

// ErrEverydayReplayConflict is a replay request id reused with a different
// payload. It also wraps ErrEverydayConflict.
var ErrEverydayReplayConflict = errors.New("library: everyday replay conflict")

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
	// Shortcuts is configured only when SingleKeyEnabled is non-NULL: a
	// NULL single-key override projects null shortcuts, never an invented map.
	Shortcuts *EverydayShortcutPreference
}

// EverydayShortcutBinding is one delivered command's chord. Modifiers are
// drawn from ctrl, meta, alt and shift.
type EverydayShortcutBinding struct {
	Command   string   `json:"command"`
	Key       string   `json:"key"`
	Modifiers []string `json:"modifiers"`
	Enabled   bool     `json:"enabled"`
}

// EverydayShortcutPreference is the configured shortcut slice. Its revision
// always equals the parent preference revision.
type EverydayShortcutPreference struct {
	Revision         int64                     `json:"revision"`
	SingleKeyEnabled bool                      `json:"singleKeyEnabled"`
	Bindings         []EverydayShortcutBinding `json:"bindings"`
}

// EverydayShortcutPatch is the shortcut slice of a preference patch.
type EverydayShortcutPatch struct {
	SingleKeyEnabled bool                      `json:"singleKeyEnabled"`
	Bindings         []EverydayShortcutBinding `json:"bindings"`
}

// EverydayPreferencePatch supplies any subset of the preference fields.
// Omission preserves the current value or unconfigured NULL.
type EverydayPreferencePatch struct {
	DisplayLanguage *string                `json:"displayLanguage,omitempty"`
	CalendarZone    *string                `json:"calendarZone,omitempty"`
	Shortcuts       *EverydayShortcutPatch `json:"shortcuts,omitempty"`
	FirstWeekday    *int64                 `json:"firstWeekday,omitempty"`
	WeekHeaderKey   *string                `json:"weekHeaderKey,omitempty"`
}

// deliveredShortcutCommands is the fixed delivered command registry a
// binding may name: the A008 action surface, the same source palette
// activation uses. Settings destinations are found through search, not
// bound as commands.
func deliveredShortcutCommands() map[string]bool {
	out := make(map[string]bool, len(everydaySearchActions))
	for _, e := range everydaySearchActions {
		out[e.slug] = true
	}
	return out
}

var everydayModifierOrder = []string{"ctrl", "meta", "alt", "shift"}

func everydayModifierMask(modifiers []string) (int64, []string, error) {
	seen := map[string]bool{}
	for _, m := range modifiers {
		switch m {
		case "ctrl", "meta", "alt", "shift":
			seen[m] = true
		default:
			return 0, nil, fmt.Errorf("%w: shortcut modifier %q", ErrInvalidInput, m)
		}
	}
	var mask int64
	out := []string{}
	for i, m := range everydayModifierOrder {
		if seen[m] {
			mask |= 1 << i
			out = append(out, m)
		}
	}
	return mask, out, nil
}

func everydayModifiersForMask(mask int64) []string {
	out := []string{}
	for i, m := range everydayModifierOrder {
		if mask&(1<<i) != 0 {
			out = append(out, m)
		}
	}
	return out
}

// NormalizeShortcutKey lowercases a key name so stored chords compare
// identically whatever casing a keyboard event carried.
func NormalizeShortcutKey(key string) string {
	if key == " " {
		return "space"
	}
	return strings.ToLower(key)
}

var everydayRejectedKeys = map[string]bool{
	"": true, "dead": true, "process": true, "unidentified": true,
	"control": true, "shift": true, "alt": true, "meta": true,
	"capslock": true, "numlock": true, "scrolllock": true,
	"pause": true, "contextmenu": true,
}

func normalizeShortcutBindings(bindings []EverydayShortcutBinding) ([]EverydayShortcutBinding, error) {
	if len(bindings) > 64 {
		return nil, fmt.Errorf("%w: shortcut bindings", ErrInvalidInput)
	}
	commands := deliveredShortcutCommands()
	seenCommand := map[string]bool{}
	seenChord := map[string]bool{}
	out := make([]EverydayShortcutBinding, 0, len(bindings))
	for _, b := range bindings {
		if !validToken(b.Command) || !commands[b.Command] {
			return nil, fmt.Errorf("%w: shortcut command %q", ErrInvalidInput, b.Command)
		}
		if seenCommand[b.Command] {
			return nil, fmt.Errorf("%w: shortcut command %q duplicated", ErrInvalidInput, b.Command)
		}
		seenCommand[b.Command] = true
		key := NormalizeShortcutKey(b.Key)
		if b.Key != strings.TrimSpace(b.Key) || everydayRejectedKeys[key] || len(key) > 128 ||
			utf8.RuneCountInString(key) > 32 || !utf8.ValidString(key) {
			return nil, fmt.Errorf("%w: shortcut key", ErrInvalidInput)
		}
		for _, r := range key {
			if r < 0x20 || r == 0x7f {
				return nil, fmt.Errorf("%w: shortcut key", ErrInvalidInput)
			}
		}
		mask, modifiers, err := everydayModifierMask(b.Modifiers)
		if err != nil {
			return nil, err
		}
		if b.Enabled {
			// Reserved delivered chords: search/palette focus (ctrl/meta+K,
			// the shell stub) and bare Escape (contextual dialog close).
			if key == "k" && mask&(1|2) != 0 && mask&(4|8) == 0 {
				return nil, fmt.Errorf("%w: shortcut chord reserved", ErrInvalidInput)
			}
			if key == "escape" && mask == 0 {
				return nil, fmt.Errorf("%w: shortcut chord reserved", ErrInvalidInput)
			}
			chord := fmt.Sprintf("%s\x00%d", key, mask)
			if seenChord[chord] {
				return nil, fmt.Errorf("%w: shortcut chord collides", ErrInvalidInput)
			}
			seenChord[chord] = true
		}
		out = append(out, EverydayShortcutBinding{Command: b.Command, Key: key, Modifiers: modifiers, Enabled: b.Enabled})
	}
	slices.SortFunc(out, func(a, b EverydayShortcutBinding) int { return strings.Compare(a.Command, b.Command) })
	return out, nil
}

func normalizePreferencePatch(patch EverydayPreferencePatch) (EverydayPreferencePatch, error) {
	if patch.DisplayLanguage == nil && patch.CalendarZone == nil && patch.Shortcuts == nil &&
		patch.FirstWeekday == nil && patch.WeekHeaderKey == nil {
		return EverydayPreferencePatch{}, fmt.Errorf("%w: preference patch has no fields", ErrInvalidInput)
	}
	out := patch
	if patch.DisplayLanguage != nil {
		v := strings.TrimSpace(*patch.DisplayLanguage)
		tag, err := language.Parse(v)
		if v == "" || len(v) > 64 || err != nil {
			return EverydayPreferencePatch{}, fmt.Errorf("%w: display language", ErrInvalidInput)
		}
		canonical := tag.String()
		out.DisplayLanguage = &canonical
	}
	if patch.CalendarZone != nil {
		if err := ValidateZone(*patch.CalendarZone); err != nil {
			return EverydayPreferencePatch{}, err
		}
		v := *patch.CalendarZone
		out.CalendarZone = &v
	}
	if patch.Shortcuts != nil {
		bindings, err := normalizeShortcutBindings(patch.Shortcuts.Bindings)
		if err != nil {
			return EverydayPreferencePatch{}, err
		}
		out.Shortcuts = &EverydayShortcutPatch{SingleKeyEnabled: patch.Shortcuts.SingleKeyEnabled, Bindings: bindings}
	}
	if patch.FirstWeekday != nil {
		if *patch.FirstWeekday < 1 || *patch.FirstWeekday > 7 {
			return EverydayPreferencePatch{}, fmt.Errorf("%w: first weekday", ErrInvalidInput)
		}
		v := *patch.FirstWeekday
		out.FirstWeekday = &v
	}
	if patch.WeekHeaderKey != nil {
		if !validToken(*patch.WeekHeaderKey) {
			return EverydayPreferencePatch{}, fmt.Errorf("%w: week header key", ErrInvalidInput)
		}
		v := *patch.WeekHeaderKey
		out.WeekHeaderKey = &v
	}
	return out, nil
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
	if p.SingleKeyEnabled != nil {
		bindings, err := readEverydayShortcuts(ctx, tx, p.SubjectKey)
		if err != nil {
			return EverydayPreference{}, false, err
		}
		p.Shortcuts = &EverydayShortcutPreference{
			Revision: p.Revision, SingleKeyEnabled: *p.SingleKeyEnabled, Bindings: bindings,
		}
	}
	return p, true, nil
}

func readEverydayShortcuts(ctx context.Context, tx *sql.Tx, subjectKey string) ([]EverydayShortcutBinding, error) {
	rows, err := tx.QueryContext(ctx, `SELECT command, key, modifier_mask, enabled FROM everyday_shortcut
		WHERE subject_key = ? ORDER BY ordinal`, subjectKey)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []EverydayShortcutBinding{}
	for rows.Next() {
		var b EverydayShortcutBinding
		var mask, enabled int64
		if err := rows.Scan(&b.Command, &b.Key, &mask, &enabled); err != nil {
			return nil, err
		}
		b.Modifiers = everydayModifiersForMask(mask)
		b.Enabled = enabled != 0
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// preferenceResult is the exact stored representation of one accepted
// preference patch. Revision travels as text, as the API renders it.
type preferenceResult struct {
	State            string                    `json:"state"`
	Revision         string                    `json:"revision"`
	DisplayLanguage  *string                   `json:"displayLanguage"`
	CalendarZone     *string                   `json:"calendarZone"`
	SingleKeyEnabled *bool                     `json:"singleKeyEnabled"`
	FirstWeekday     *int64                    `json:"firstWeekday"`
	WeekHeaderKey    *string                   `json:"weekHeaderKey"`
	Shortcuts        *preferenceShortcutResult `json:"shortcuts"`
}

type preferenceShortcutResult struct {
	Revision         string                    `json:"revision"`
	SingleKeyEnabled bool                      `json:"singleKeyEnabled"`
	Bindings         []EverydayShortcutBinding `json:"bindings"`
}

func encodePreferenceResult(p EverydayPreference) []byte {
	r := preferenceResult{
		State: "configured", Revision: fmt.Sprint(p.Revision),
		DisplayLanguage: p.DisplayLanguage, CalendarZone: p.CalendarZone,
		SingleKeyEnabled: p.SingleKeyEnabled, FirstWeekday: p.FirstWeekday,
		WeekHeaderKey: p.WeekHeaderKey,
	}
	if p.Shortcuts != nil {
		bindings := p.Shortcuts.Bindings
		if bindings == nil {
			bindings = []EverydayShortcutBinding{}
		}
		r.Shortcuts = &preferenceShortcutResult{
			Revision: fmt.Sprint(p.Shortcuts.Revision), SingleKeyEnabled: p.Shortcuts.SingleKeyEnabled, Bindings: bindings,
		}
	}
	body, _ := json.Marshal(r)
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
	if r.Shortcuts != nil {
		if r.Shortcuts.Revision != r.Revision {
			return EverydayPreference{}, fmt.Errorf("%w: stored shortcut revision", ErrInvalidInput)
		}
		bindings := r.Shortcuts.Bindings
		if bindings == nil {
			bindings = []EverydayShortcutBinding{}
		}
		p.Shortcuts = &EverydayShortcutPreference{
			Revision: rev, SingleKeyEnabled: r.Shortcuts.SingleKeyEnabled, Bindings: bindings,
		}
		if p.SingleKeyEnabled == nil {
			v := r.Shortcuts.SingleKeyEnabled
			p.SingleKeyEnabled = &v
		}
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

func preferencePatchDigest(patch EverydayPreferencePatch, expected *int64) string {
	exp := "absent"
	if expected != nil {
		exp = fmt.Sprint(*expected)
	}
	body, _ := json.Marshal(struct {
		Expected string                  `json:"expected"`
		Patch    EverydayPreferencePatch `json:"patch"`
	}{Expected: exp, Patch: patch})
	sum := sha256.Sum256(append([]byte("everyday.preference_patch\x00"), body...))
	return hex.EncodeToString(sum[:])
}

func strPtrEq(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func intPtrEq(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func boolPtrEq(a, b *bool) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func shortcutsEq(a *EverydayShortcutPreference, b *EverydayShortcutPatch) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if a.SingleKeyEnabled != b.SingleKeyEnabled || len(a.Bindings) != len(b.Bindings) {
		return false
	}
	for i := range a.Bindings {
		x, y := a.Bindings[i], b.Bindings[i]
		if x.Command != y.Command || x.Key != y.Key || x.Enabled != y.Enabled ||
			!slices.Equal(x.Modifiers, y.Modifiers) {
			return false
		}
	}
	return true
}

func insertPreferenceRequest(ctx context.Context, tx *sql.Tx, subjectKey, requestID, digest string, p EverydayPreference, now int64) error {
	body := encodePreferenceResult(p)
	bodyDigest := sha256.Sum256(body)
	_, err := tx.ExecContext(ctx, `INSERT INTO everyday_request
		(subject_key, operation, resource_kind, resource_key, request_id, payload_digest, state,
		 result_namespace, result_id, result_revision, result_digest, result_kind, result_schema,
		 result_status, result_body, created_at)
		VALUES (?, 'preference_patch', 'preference', 'preference', ?, ?, 'completed',
		 'everyday.preference', NULL, ?, ?, 'user_preference', 1, 200, ?, ?)`,
		subjectKey, requestID, digest, p.Revision, hex.EncodeToString(bodyDigest[:]), string(body), now)
	return err
}

func replaceEverydayShortcuts(ctx context.Context, tx *sql.Tx, subjectKey string, bindings []EverydayShortcutBinding) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM everyday_shortcut WHERE subject_key = ?`, subjectKey); err != nil {
		return err
	}
	for i, b := range bindings {
		mask, _, err := everydayModifierMask(b.Modifiers)
		if err != nil {
			return err
		}
		enabled := int64(0)
		if b.Enabled {
			enabled = 1
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO everyday_shortcut
			(subject_key, command, ordinal, key, modifier_mask, enabled) VALUES (?, ?, ?, ?, ?, ?)`,
			subjectKey, b.Command, i, b.Key, mask, enabled); err != nil {
			return err
		}
	}
	return nil
}

// PatchEverydayPreferences applies one subject preference patch inside tx
// with exact replay before any absence/CAS rule: the same request id and
// payload returns the originally accepted preference even after a later
// edit; the same id with a different payload conflicts. expected nil
// requires the row absent; a non-nil expected requires that exact revision.
// An existing-parent no-op retains its revision.
func PatchEverydayPreferences(ctx context.Context, tx *sql.Tx, subject auth.PersistentSubject,
	patch EverydayPreferencePatch, expected *int64, requestID string, now int64) (EverydayPreference, bool, error) {
	if err := validateSubjectShape(subject); err != nil {
		return EverydayPreference{}, false, err
	}
	if len(requestID) < 1 || len(requestID) > 128 || now < 0 || (expected != nil && *expected <= 0) {
		return EverydayPreference{}, false, fmt.Errorf("%w: preference patch request", ErrInvalidInput)
	}
	normalized, err := normalizePreferencePatch(patch)
	if err != nil {
		return EverydayPreference{}, false, err
	}
	digest := preferencePatchDigest(normalized, expected)

	var storedDigest, storedBody string
	err = tx.QueryRowContext(ctx, `SELECT payload_digest, COALESCE(result_body, '') FROM everyday_request
		WHERE subject_key = ? AND operation = 'preference_patch' AND request_id = ?`,
		string(subject.Key), requestID).Scan(&storedDigest, &storedBody)
	if err == nil {
		if storedDigest != digest {
			return EverydayPreference{}, false, fmt.Errorf("%w: %w: request id reused with a different payload", ErrEverydayConflict, ErrEverydayReplayConflict)
		}
		p, derr := decodePreferenceResult([]byte(storedBody), string(subject.Key), string(subject.Kind), subject.UserID, subject.BypassScopeDigest)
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
	if expected == nil && present {
		return EverydayPreference{}, false, fmt.Errorf("%w: preference already configured at revision %d", ErrEverydayConflict, current.Revision)
	}
	if expected != nil && (!present || current.Revision != *expected) {
		return EverydayPreference{}, false, fmt.Errorf("%w: preference revision", ErrEverydayConflict)
	}

	next := current
	if !present {
		next = EverydayPreference{
			SubjectKey: string(subject.Key), SubjectKind: string(subject.Kind),
			UserID: intPtrOrNil(subject.UserID), BypassScopeDigest: strPtrOrNil(subject.BypassScopeDigest),
			Revision: 1, UpdatedAt: now,
		}
	}
	changed := !present
	if normalized.DisplayLanguage != nil {
		if !present || !strPtrEq(current.DisplayLanguage, normalized.DisplayLanguage) {
			changed = true
		}
		next.DisplayLanguage = normalized.DisplayLanguage
	}
	if normalized.CalendarZone != nil {
		if !present || !strPtrEq(current.CalendarZone, normalized.CalendarZone) {
			changed = true
		}
		next.CalendarZone = normalized.CalendarZone
	}
	if normalized.FirstWeekday != nil {
		if !present || !intPtrEq(current.FirstWeekday, normalized.FirstWeekday) {
			changed = true
		}
		next.FirstWeekday = normalized.FirstWeekday
	}
	if normalized.WeekHeaderKey != nil {
		if !present || !strPtrEq(current.WeekHeaderKey, normalized.WeekHeaderKey) {
			changed = true
		}
		next.WeekHeaderKey = normalized.WeekHeaderKey
	}
	if normalized.Shortcuts != nil {
		v := normalized.Shortcuts.SingleKeyEnabled
		if !present || !boolPtrEq(current.SingleKeyEnabled, &v) || !shortcutsEq(current.Shortcuts, normalized.Shortcuts) {
			changed = true
		}
		next.SingleKeyEnabled = &v
		next.Shortcuts = &EverydayShortcutPreference{
			SingleKeyEnabled: v, Bindings: normalized.Shortcuts.Bindings,
		}
	}

	var uid, bypass any
	if subject.Kind == auth.SubjectUser {
		uid = subject.UserID
	} else {
		bypass = subject.BypassScopeDigest
	}
	if !present {
		var single any
		if next.SingleKeyEnabled != nil {
			if *next.SingleKeyEnabled {
				single = int64(1)
			} else {
				single = int64(0)
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO everyday_preference (`+everydayPrefColumns+`)
			VALUES (?, ?, ?, ?, 1, ?, ?, ?, ?, ?, ?)`,
			next.SubjectKey, next.SubjectKind, uid, bypass, next.DisplayLanguage, next.CalendarZone,
			single, next.FirstWeekday, next.WeekHeaderKey, now); err != nil {
			return EverydayPreference{}, false, err
		}
		if next.Shortcuts != nil {
			next.Shortcuts.Revision = 1
			if err := replaceEverydayShortcuts(ctx, tx, next.SubjectKey, next.Shortcuts.Bindings); err != nil {
				return EverydayPreference{}, false, err
			}
		}
	} else if !changed {
		if err := insertPreferenceRequest(ctx, tx, string(subject.Key), requestID, digest, current, now); err != nil {
			return EverydayPreference{}, false, err
		}
		return current, false, nil
	} else {
		var single any
		if next.SingleKeyEnabled != nil {
			if *next.SingleKeyEnabled {
				single = int64(1)
			} else {
				single = int64(0)
			}
		}
		res, err := tx.ExecContext(ctx, `UPDATE everyday_preference SET display_language = ?, calendar_zone = ?,
			single_key_enabled = ?, first_weekday = ?, week_header_key = ?, revision = revision + 1, updated_at = ?
			WHERE subject_key = ? AND revision = ?`,
			next.DisplayLanguage, next.CalendarZone, single, next.FirstWeekday, next.WeekHeaderKey,
			now, string(subject.Key), *expected)
		if err != nil {
			return EverydayPreference{}, false, err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return EverydayPreference{}, false, fmt.Errorf("%w: preference revision", ErrEverydayConflict)
		}
		next.Revision = current.Revision + 1
		next.UpdatedAt = now
		if normalized.Shortcuts != nil {
			next.Shortcuts.Revision = next.Revision
			if err := replaceEverydayShortcuts(ctx, tx, next.SubjectKey, next.Shortcuts.Bindings); err != nil {
				return EverydayPreference{}, false, err
			}
		}
	}
	if err := insertPreferenceRequest(ctx, tx, string(subject.Key), requestID, digest, next, now); err != nil {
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
