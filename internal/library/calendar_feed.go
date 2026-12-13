package library

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
)

// ErrFeedTokenConflict: the presented token hash already belongs to a feed.
var ErrFeedTokenConflict = errors.New("library: feed token conflict")

// ErrFeedRevoked: the addressed feed is revoked and cannot be edited.
var ErrFeedRevoked = errors.New("library: feed revoked")

// ErrFeedTooLarge: the encoded feed exceeds the event or byte cap.
var ErrFeedTooLarge = errors.New("library: feed too large")

// ErrFeedStampUnavailable: an included event carries no committed time to
// stamp; an invented DTSTAMP is refused instead.
var ErrFeedStampUnavailable = errors.New("library: feed event stamp unavailable")

const (
	FeedMaxActivePerSubject = 16
	FeedMaxEvents           = 100000
	FeedMaxBytes            = 32 << 20
	FeedLineMaxOctets       = 75
)

// FeedScope is the addressed slice of the catalogue one feed covers.
type FeedScope struct {
	LibraryID *int64 `json:"libraryId"`
	SlotID    *int64 `json:"slotId"`
	Language  string `json:"language"`
}

// FeedOptions is the sole feed presentation set. Presentation-only calendar
// display options never enter it.
type FeedOptions struct {
	IncludeUnmonitored  bool     `json:"includeUnmonitored"`
	AllDay              bool     `json:"allDay"`
	TagIds              []int64  `json:"tagIds"`
	SeasonPremieresOnly bool     `json:"seasonPremieresOnly"`
	IncludeSpecials     bool     `json:"includeSpecials"`
	ReleaseTypes        []string `json:"releaseTypes"`
	PastDays            int      `json:"pastDays"`
	FutureDays          int      `json:"futureDays"`
	Zone                string   `json:"zone"`
	Kind                string   `json:"kind"`
}

// DefaultFeedOptions is the root-selected technical default set (30/366).
func DefaultFeedOptions(zone string) FeedOptions {
	return FeedOptions{
		IncludeUnmonitored: false, AllDay: false, TagIds: []int64{},
		SeasonPremieresOnly: false, IncludeSpecials: true,
		ReleaseTypes: []string{"cinema", "digital", "physical"},
		PastDays:     30, FutureDays: 366, Zone: zone, Kind: "all",
	}
}

// FeedMeta is the credential-free representation of one feed.
type FeedMeta struct {
	ID            int64       `json:"id"`
	Revision      int64       `json:"revision"`
	Label         string      `json:"label"`
	Query         FeedScope   `json:"query"`
	Options       FeedOptions `json:"options"`
	Configured    bool        `json:"configured"`
	Revoked       bool        `json:"revoked"`
	RelativePath  string      `json:"relativePath"`
	ScopeRevision string      `json:"scopeRevision"`
}

// FeedScopeRevision is a canonical 64-lowerhex fingerprint, never a counter.
type FeedScopeRevision string

// FeedScopeReadInput carries the server-derived validated subject scalar and
// the complete normalized authorized scope/options into the fingerprint. No
// client subject, context identity or stale pre-wait carrier enters it.
type FeedScopeReadInput struct {
	InstallationID string
	SubjectKey     auth.PersistentSubjectKey
	Scope          FeedScope
	Options        FeedOptions
}

func normalizeFeedOptions(o FeedOptions) FeedOptions {
	if o.Kind == "" {
		o.Kind = "all"
	}
	if o.TagIds == nil {
		o.TagIds = []int64{}
	}
	if o.ReleaseTypes == nil {
		o.ReleaseTypes = []string{}
	}
	return o
}

func validateFeedScopeOptions(s FeedScope, o FeedOptions) error {
	if len(s.Language) < 1 || len(s.Language) > 64 || strings.IndexFunc(s.Language, unicode.IsControl) >= 0 {
		return fmt.Errorf("%w: feed language", ErrInvalidInput)
	}
	if s.LibraryID != nil && *s.LibraryID <= 0 {
		return fmt.Errorf("%w: feed library", ErrInvalidInput)
	}
	if s.SlotID != nil && *s.SlotID <= 0 {
		return fmt.Errorf("%w: feed slot", ErrInvalidInput)
	}
	if err := ValidateZone(o.Zone); err != nil {
		return err
	}
	if o.Kind != "movie" && o.Kind != "series" && o.Kind != "all" {
		return fmt.Errorf("%w: feed kind", ErrInvalidInput)
	}
	if o.PastDays < 0 || o.PastDays > 3660 || o.FutureDays < 0 || o.FutureDays > 3660 || o.PastDays+o.FutureDays <= 0 {
		return fmt.Errorf("%w: feed interval", ErrInvalidInput)
	}
	if len(o.TagIds) > 256 {
		return fmt.Errorf("%w: feed tags", ErrInvalidInput)
	}
	seen := map[int64]bool{}
	for _, id := range o.TagIds {
		if id <= 0 || seen[id] {
			return fmt.Errorf("%w: feed tags", ErrInvalidInput)
		}
		seen[id] = true
	}
	if len(o.ReleaseTypes) > 3 {
		return fmt.Errorf("%w: feed release types", ErrInvalidInput)
	}
	seenRT := map[string]bool{}
	for _, rt := range o.ReleaseTypes {
		if rt != "cinema" && rt != "digital" && rt != "physical" || seenRT[rt] {
			return fmt.Errorf("%w: feed release types", ErrInvalidInput)
		}
		seenRT[rt] = true
	}
	return nil
}

func feedPreimage(in FeedScopeReadInput) []byte {
	var b strings.Builder
	field := func(s string) {
		b.WriteString(strconv.Itoa(len(s)))
		b.WriteByte(':')
		b.WriteString(s)
		b.WriteByte(0)
	}
	field("feed_scope_1")
	field(in.InstallationID)
	field(string(in.SubjectKey))
	lib, slot := "-", "-"
	if in.Scope.LibraryID != nil {
		lib = strconv.FormatInt(*in.Scope.LibraryID, 10)
	}
	if in.Scope.SlotID != nil {
		slot = strconv.FormatInt(*in.Scope.SlotID, 10)
	}
	field(lib)
	field(slot)
	field(in.Scope.Language)
	o := in.Options
	field(strconv.FormatBool(o.IncludeUnmonitored))
	field(strconv.FormatBool(o.AllDay))
	tags := append([]int64(nil), o.TagIds...)
	sort.Slice(tags, func(i, j int) bool { return tags[i] < tags[j] })
	field(strconv.Itoa(len(tags)))
	for _, id := range tags {
		field(strconv.FormatInt(id, 10))
	}
	field(strconv.FormatBool(o.SeasonPremieresOnly))
	field(strconv.FormatBool(o.IncludeSpecials))
	for _, rt := range []string{"cinema", "digital", "physical"} {
		field(strconv.FormatBool(sortedContains(o.ReleaseTypes, rt)))
	}
	field(strconv.Itoa(o.PastDays))
	field(strconv.Itoa(o.FutureDays))
	field(o.Zone)
	field(o.Kind)
	sum := sha256.Sum256([]byte(b.String()))
	return sum[:]
}

func sortedContains(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}

// ReadCalendarFeedScope computes the current fingerprint inside tx after
// checking the addressed library/slot still exist. A missing addressed
// relationship is invalid input here; writer paths map drift to conflict by
// rechecking before effects.
func ReadCalendarFeedScope(ctx context.Context, tx *sql.Tx, in FeedScopeReadInput) (FeedScopeRevision, error) {
	if len(in.InstallationID) == 0 || !isHex64(string(in.SubjectKey)) {
		return "", fmt.Errorf("%w: feed scope identity", ErrInvalidInput)
	}
	in.Scope.Language = strings.TrimSpace(in.Scope.Language)
	in.Options = normalizeFeedOptions(in.Options)
	if err := validateFeedScopeOptions(in.Scope, in.Options); err != nil {
		return "", err
	}
	if in.Scope.LibraryID != nil {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM library WHERE id = ?`, *in.Scope.LibraryID).Scan(&n); err != nil {
			return "", err
		}
		if n != 1 {
			return "", fmt.Errorf("%w: feed library", ErrInvalidInput)
		}
	}
	if in.Scope.SlotID != nil {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM slot WHERE id = ?`, *in.Scope.SlotID).Scan(&n); err != nil {
			return "", err
		}
		if n != 1 {
			return "", fmt.Errorf("%w: feed slot", ErrInvalidInput)
		}
	}
	return FeedScopeRevision(hex.EncodeToString(feedPreimage(in))), nil
}

func isHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range []byte(s) {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// TokenHash is the only persisted form of a feed token.
func TokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func validFeedToken(token string) bool { return isHex64(token) }

func feedDigest(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		_, _ = fmt.Fprintf(h, "%d:%s\x00", len(p), p)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func scopeDigestOf(s FeedScope, o FeedOptions) string {
	lib, slot := int64(0), int64(0)
	if s.LibraryID != nil {
		lib = *s.LibraryID
	}
	if s.SlotID != nil {
		slot = *s.SlotID
	}
	raw, _ := json.Marshal(struct {
		S FeedScope   `json:"s"`
		O FeedOptions `json:"o"`
	}{s, normalizeFeedOptions(o)})
	return feedDigest(strconv.FormatInt(lib, 10), strconv.FormatInt(slot, 10), s.Language, string(raw))
}

// FeedCreate is one create request. Token is write-only: only its hash is
// persisted, hashed again into the payload digest, never stored or echoed.
type FeedCreate struct {
	RequestID             string
	Label                 string
	Token                 string
	Query                 FeedScope
	Options               FeedOptions
	ExpectedScopeRevision string
}

type FeedPatch struct {
	ID                    int64
	RequestID             string
	ExpectedRevision      int64
	ExpectedScopeRevision string
	Label                 *string
	Query                 *FeedScope
	Options               *FeedOptions
}

type FeedRevoke struct {
	ID               int64
	RequestID        string
	ExpectedRevision int64
}

func validLabel(label string) bool {
	return len(label) >= 1 && utf8.RuneCountInString(label) <= 80 && len(label) <= 320 &&
		strings.IndexFunc(label, unicode.IsControl) < 0
}

func feedRelativePath(id int64) string {
	return "/api/v1/calendar/feeds/" + strconv.FormatInt(id, 10) + "/events.ics"
}

type feedResult struct {
	ID            string      `json:"id"`
	Revision      string      `json:"revision"`
	Label         string      `json:"label"`
	Query         FeedScope   `json:"query"`
	Options       FeedOptions `json:"options"`
	Configured    bool        `json:"configured"`
	Revoked       bool        `json:"revoked"`
	RelativePath  string      `json:"relativePath"`
	ScopeRevision string      `json:"scopeRevision"`
}

func encodeFeedResult(m FeedMeta) []byte {
	body, _ := json.Marshal(feedResult{strconv.FormatInt(m.ID, 10), strconv.FormatInt(m.Revision, 10), m.Label, m.Query, normalizeFeedOptions(m.Options), m.Configured, m.Revoked, m.RelativePath, m.ScopeRevision})
	return body
}
func decodeFeedResult(body []byte, subjectKey string) (FeedMeta, error) {
	var r feedResult
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return FeedMeta{}, fmt.Errorf("%w: feed result", ErrInvalidInput)
	}
	id, err1 := strconv.ParseInt(r.ID, 10, 64)
	rev, err2 := strconv.ParseInt(r.Revision, 10, 64)
	if err1 != nil || err2 != nil || id <= 0 || rev <= 0 || strconv.FormatInt(id, 10) != r.ID || strconv.FormatInt(rev, 10) != r.Revision || !validLabel(r.Label) || r.RelativePath != feedRelativePath(id) || !isHex64(r.ScopeRevision) {
		return FeedMeta{}, fmt.Errorf("%w: feed result", ErrInvalidInput)
	}
	if err := validateFeedScopeOptions(r.Query, r.Options); err != nil {
		return FeedMeta{}, err
	}
	_ = subjectKey
	return FeedMeta{ID: id, Revision: rev, Label: r.Label, Query: r.Query, Options: normalizeFeedOptions(r.Options), Configured: r.Configured, Revoked: r.Revoked, RelativePath: r.RelativePath, ScopeRevision: r.ScopeRevision}, nil
}

func findFeedRequest(ctx context.Context, tx *sql.Tx, subjectKey, operation, requestID string) (digest, body string, found bool, err error) {
	err = tx.QueryRowContext(ctx, `SELECT payload_digest, COALESCE(result_body, '') FROM everyday_request
		WHERE subject_key = ? AND operation = ? AND request_id = ?`, subjectKey, operation, requestID).Scan(&digest, &body)
	if err == nil {
		return digest, body, true, nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	return "", "", false, err
}

func insertFeedRequest(ctx context.Context, tx *sql.Tx, subjectKey, operation, resourceKey, requestID, digest string, resultID, resultRevision *int64, kind string, status int, body []byte, now int64) error {
	var bodyArg any
	if body != nil {
		bodyArg = string(body)
	}
	bodyDigest := sha256.Sum256(body)
	_, err := tx.ExecContext(ctx, `INSERT INTO everyday_request
		(subject_key, operation, resource_kind, resource_key, request_id, payload_digest, state,
		 result_namespace, result_id, result_revision, result_digest, result_kind, result_schema,
		 result_status, result_body, created_at)
		VALUES (?, ?, 'calendar_feed', ?, ?, ?, 'completed', 'everyday.calendar_feed', ?, ?, ?, ?, 1, ?, ?, ?)`,
		subjectKey, operation, resourceKey, requestID, digest, resultID, resultRevision,
		hex.EncodeToString(bodyDigest[:]), kind, status, bodyArg, now)
	return err
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

const feedColumns = `f.id, f.revision, f.label, f.token_sha256, f.library_id, f.slot_id, f.language,
	f.scope_revision, f.revoked, f.include_unmonitored, f.all_day, f.season_premieres_only,
	f.include_specials, f.past_days, f.future_days, f.zone, f.kind`

func scanFeedRow(ctx context.Context, tx *sql.Tx, row interface {
	Scan(...any) error
}) (feedRow, error) {
	var r feedRow
	var lib, slot sql.NullInt64
	var rev, iu, ad, spo, isp int
	if err := row.Scan(&r.meta.ID, &r.meta.Revision, &r.meta.Label, &r.tokenHash, &lib, &slot,
		&r.meta.Query.Language, &r.meta.ScopeRevision, &rev, &iu, &ad, &spo, &isp,
		&r.meta.Options.PastDays, &r.meta.Options.FutureDays, &r.meta.Options.Zone, &r.meta.Options.Kind); err != nil {
		return feedRow{}, err
	}
	if lib.Valid {
		v := lib.Int64
		r.meta.Query.LibraryID = &v
	}
	if slot.Valid {
		v := slot.Int64
		r.meta.Query.SlotID = &v
	}
	r.meta.Revoked = rev != 0
	r.meta.Configured = true
	r.meta.RelativePath = feedRelativePath(r.meta.ID)
	o := &r.meta.Options
	o.IncludeUnmonitored, o.AllDay, o.SeasonPremieresOnly, o.IncludeSpecials = iu != 0, ad != 0, spo != 0, isp != 0
	tags, err := loadFeedTags(ctx, tx, r.meta.ID)
	if err != nil {
		return feedRow{}, err
	}
	rts, err := loadFeedReleaseTypes(ctx, tx, r.meta.ID)
	if err != nil {
		return feedRow{}, err
	}
	o.TagIds, o.ReleaseTypes = tags, rts
	r.meta.Options = normalizeFeedOptions(r.meta.Options)
	return r, nil
}

func loadFeedTags(ctx context.Context, tx *sql.Tx, feedID int64) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT tag_id FROM calendar_feed_tag WHERE feed_id = ? ORDER BY ordinal`, feedID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func loadFeedReleaseTypes(ctx context.Context, tx *sql.Tx, feedID int64) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT release_type FROM calendar_feed_release_type WHERE feed_id = ? ORDER BY release_type`, feedID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []string{}
	for rows.Next() {
		var rt string
		if err := rows.Scan(&rt); err != nil {
			return nil, err
		}
		out = append(out, rt)
	}
	return out, rows.Err()
}

func loadFeed(ctx context.Context, tx *sql.Tx, subjectKey string, id int64) (feedRow, error) {
	row := tx.QueryRowContext(ctx, `SELECT `+feedColumns+` FROM calendar_feed f WHERE f.id = ? AND f.subject_key = ?`, id, subjectKey)
	return scanFeedRow(ctx, tx, row)
}

// ListCalendarFeeds returns the subject's feeds in id order.
func ListCalendarFeeds(ctx context.Context, tx *sql.Tx, subject auth.PersistentSubject) ([]FeedMeta, error) {
	if err := validateSubjectShape(subject); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+feedColumns+` FROM calendar_feed f WHERE f.subject_key = ? ORDER BY f.id`, string(subject.Key))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []FeedMeta{}
	for rows.Next() {
		r, err := scanFeedRow(ctx, tx, rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r.meta)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// PatchCalendarFeed replaces supplied label/scope/options wholesale under
// revision and scope-fingerprint CAS. Replay precedes fresh checks.
func PatchCalendarFeed(ctx context.Context, tx *sql.Tx, subject auth.PersistentSubject, installationID string, in FeedPatch, now int64) (FeedMeta, bool, error) {
	if err := validateSubjectShape(subject); err != nil {
		return FeedMeta{}, false, err
	}
	if in.ID <= 0 || len(in.RequestID) < 1 || len(in.RequestID) > 128 || in.ExpectedRevision <= 0 || !isHex64(in.ExpectedScopeRevision) || now < 0 {
		return FeedMeta{}, false, fmt.Errorf("%w: feed patch", ErrInvalidInput)
	}
	if in.Label == nil && in.Query == nil && in.Options == nil {
		return FeedMeta{}, false, fmt.Errorf("%w: feed patch empty", ErrInvalidInput)
	}
	if in.Label != nil && !validLabel(*in.Label) {
		return FeedMeta{}, false, fmt.Errorf("%w: feed label", ErrInvalidInput)
	}
	parts := []string{"feed_patch", strconv.FormatInt(in.ID, 10), strconv.FormatInt(in.ExpectedRevision, 10), in.ExpectedScopeRevision}
	if in.Label != nil {
		parts = append(parts, "label:"+*in.Label)
	}
	if in.Query != nil {
		parts = append(parts, "query:"+scopeDigestOf(*in.Query, FeedOptions{}))
	}
	if in.Options != nil {
		parts = append(parts, "options:"+scopeDigestOf(FeedScope{}, normalizeFeedOptions(*in.Options)))
	}
	digest := feedDigest(parts...)
	stored, body, found, err := findFeedRequest(ctx, tx, string(subject.Key), "feed_patch", in.RequestID)
	if err != nil {
		return FeedMeta{}, false, err
	}
	if found {
		if stored != digest {
			return FeedMeta{}, false, fmt.Errorf("%w: request id reused with a different payload", ErrEverydayConflict)
		}
		m, derr := decodeFeedResult([]byte(body), string(subject.Key))
		if derr != nil {
			return FeedMeta{}, false, derr
		}
		return m, true, nil
	}
	cur, err := loadFeed(ctx, tx, string(subject.Key), in.ID)
	if err != nil {
		return FeedMeta{}, false, err
	}
	if cur.meta.Revoked {
		return FeedMeta{}, false, ErrFeedRevoked
	}
	if cur.meta.Revision != in.ExpectedRevision {
		return FeedMeta{}, false, fmt.Errorf("%w: feed revision", ErrEverydayConflict)
	}
	next := cur.meta
	if in.Label != nil {
		next.Label = *in.Label
	}
	if in.Query != nil {
		next.Query = *in.Query
	}
	if in.Options != nil {
		next.Options = normalizeFeedOptions(*in.Options)
	}
	fp, err := ReadCalendarFeedScope(ctx, tx, FeedScopeReadInput{InstallationID: installationID, SubjectKey: subject.Key, Scope: next.Query, Options: next.Options})
	if err != nil {
		return FeedMeta{}, false, err
	}
	if string(fp) != in.ExpectedScopeRevision {
		return FeedMeta{}, false, fmt.Errorf("%w: feed scope drift", ErrEverydayConflict)
	}
	if in.Options != nil {
		if err := deleteFeedChildren(ctx, tx, in.ID); err != nil {
			return FeedMeta{}, false, err
		}
		if err := insertFeedChildren(ctx, tx, in.ID, next.Options); err != nil {
			return FeedMeta{}, false, err
		}
	}
	var lib, slot any
	if next.Query.LibraryID != nil {
		lib = *next.Query.LibraryID
	}
	if next.Query.SlotID != nil {
		slot = *next.Query.SlotID
	}
	o := next.Options
	res, err := tx.ExecContext(ctx, `UPDATE calendar_feed SET revision = revision + 1, label = ?, library_id = ?, slot_id = ?,
		language = ?, scope_revision = ?, include_unmonitored = ?, all_day = ?, season_premieres_only = ?,
		include_specials = ?, past_days = ?, future_days = ?, zone = ?, kind = ?, updated_at = ?
		WHERE id = ? AND subject_key = ? AND revision = ? AND revoked = 0`,
		next.Label, lib, slot, next.Query.Language, string(fp), boolInt(o.IncludeUnmonitored), boolInt(o.AllDay),
		boolInt(o.SeasonPremieresOnly), boolInt(o.IncludeSpecials), o.PastDays, o.FutureDays, o.Zone, o.Kind, now,
		in.ID, string(subject.Key), in.ExpectedRevision)
	if err != nil {
		return FeedMeta{}, false, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return FeedMeta{}, false, fmt.Errorf("%w: feed revision", ErrEverydayConflict)
	}
	next.Revision++
	next.ScopeRevision = string(fp)
	rev := next.Revision
	idCopy := in.ID
	if err := insertFeedRequest(ctx, tx, string(subject.Key), "feed_patch", strconv.FormatInt(in.ID, 10), in.RequestID, digest, &idCopy, &rev, "feed_meta", 200, encodeFeedResult(next), now); err != nil {
		return FeedMeta{}, false, err
	}
	return next, false, nil
}

// RevokeCalendarFeed irreversibly revokes under CAS; repeats are no-effect 204s.
func RevokeCalendarFeed(ctx context.Context, tx *sql.Tx, subject auth.PersistentSubject, in FeedRevoke, now int64) (bool, error) {
	if err := validateSubjectShape(subject); err != nil {
		return false, err
	}
	if in.ID <= 0 || len(in.RequestID) < 1 || len(in.RequestID) > 128 || in.ExpectedRevision <= 0 || now < 0 {
		return false, fmt.Errorf("%w: feed revoke", ErrInvalidInput)
	}
	digest := feedDigest("feed_revoke", strconv.FormatInt(in.ID, 10), strconv.FormatInt(in.ExpectedRevision, 10))
	stored, _, found, err := findFeedRequest(ctx, tx, string(subject.Key), "feed_revoke", in.RequestID)
	if err != nil {
		return false, err
	}
	if found {
		if stored != digest {
			return false, fmt.Errorf("%w: request id reused with a different payload", ErrEverydayConflict)
		}
		return true, nil
	}
	cur, err := loadFeed(ctx, tx, string(subject.Key), in.ID)
	if err != nil {
		return false, err
	}
	if !cur.meta.Revoked {
		if cur.meta.Revision != in.ExpectedRevision {
			return false, fmt.Errorf("%w: feed revision", ErrEverydayConflict)
		}
		res, err := tx.ExecContext(ctx, `UPDATE calendar_feed SET revoked = 1, revision = revision + 1, updated_at = ?
			WHERE id = ? AND subject_key = ? AND revision = ? AND revoked = 0`, now, in.ID, string(subject.Key), in.ExpectedRevision)
		if err != nil {
			return false, err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return false, fmt.Errorf("%w: feed revision", ErrEverydayConflict)
		}
	}
	idCopy := in.ID
	if err := insertFeedRequest(ctx, tx, string(subject.Key), "feed_revoke", strconv.FormatInt(in.ID, 10), in.RequestID, digest, &idCopy, nil, "no_content", 204, nil, now); err != nil {
		return false, err
	}
	return false, nil
}

// FeedByToken resolves one delivery credential to its feed row. The caller
// compares hashes in constant time; this lookup never echoes the token.
func FeedByToken(ctx context.Context, tx *sql.Tx, token string) (FeedMeta, string, error) {
	if !validFeedToken(token) {
		return FeedMeta{}, "", sql.ErrNoRows
	}
	row := tx.QueryRowContext(ctx, `SELECT `+feedColumns+` FROM calendar_feed f WHERE f.token_sha256 = ?`, TokenHash(token))
	r, err := scanFeedRow(ctx, tx, row)
	if err != nil {
		return FeedMeta{}, "", err
	}
	return r.meta, r.tokenHash, nil
}

// TokenMatches reports the constant-time token/hash comparison.
func TokenMatches(token, storedHash string) bool {
	return subtle.ConstantTimeCompare([]byte(TokenHash(token)), []byte(storedHash)) == 1
}

// FeedOwnerSubject returns the preference row's subject for a feed id.
func FeedOwnerSubject(ctx context.Context, tx *sql.Tx, feedID int64) (auth.PersistentSubject, error) {
	var key string
	if err := tx.QueryRowContext(ctx, `SELECT subject_key FROM calendar_feed WHERE id = ?`, feedID).Scan(&key); err != nil {
		return auth.PersistentSubject{}, err
	}
	p, ok, err := readPreferenceByKey(ctx, tx, key)
	if err != nil || !ok {
		return auth.PersistentSubject{}, fmt.Errorf("%w: feed owner", ErrInvalidInput)
	}
	return p, nil
}

func readPreferenceByKey(ctx context.Context, tx *sql.Tx, key string) (auth.PersistentSubject, bool, error) {
	row := tx.QueryRowContext(ctx, `SELECT subject_kind, COALESCE(user_id, 0), COALESCE(bypass_scope_digest, '') FROM everyday_preference WHERE subject_key = ?`, key)
	var kind string
	var userID int64
	var bypass string
	if err := row.Scan(&kind, &userID, &bypass); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return auth.PersistentSubject{}, false, nil
		}
		return auth.PersistentSubject{}, false, err
	}
	return auth.PersistentSubject{Key: auth.PersistentSubjectKey(key), Kind: auth.PersistentSubjectKind(kind), UserID: userID, BypassScopeDigest: bypass}, true, nil
}

// FeedPreviewInput is the sole complete preview input.
type FeedPreviewInput struct {
	Scope   FeedScope
	Options FeedOptions
	From    string
	To      string
	Limit   int
	Cursor  string
}

// FeedPreview is one preview page plus included/excluded/unknown counts.
type FeedPreview struct {
	Events        []EverydayEvent `json:"events"`
	Included      int64           `json:"included"`
	Excluded      int64           `json:"excluded"`
	Unknown       int64           `json:"unknown"`
	Options       FeedOptions     `json:"options"`
	ScopeRevision string          `json:"scopeRevision"`
	NextCursor    string          `json:"nextCursor,omitempty"`
}

func feedPredicate(ev EverydayEvent, o FeedOptions) (included bool) {
	if ev.Precision == "unknown" {
		return false
	}
	if ev.Kind == "movie" && !sortedContains(o.ReleaseTypes, ev.ReleaseType) {
		return false
	}
	if o.SeasonPremieresOnly && ev.Kind == "series" {
		if ev.Premiere == nil || !*ev.Premiere {
			return false
		}
	}
	if !o.IncludeSpecials && ev.Special != nil && *ev.Special {
		return false
	}
	return true
}

// feedWindowEvents collects every candidate in the feed interval by paging
// the aggregate reader internally under the event cap.
func (l *Library) feedWindowEvents(ctx context.Context, tx *sql.Tx, s FeedScope, o FeedOptions, today time.Time) ([]EverydayEvent, error) {
	loc, _ := time.LoadLocation(o.Zone)
	day := today.In(loc)
	from := day.AddDate(0, 0, -o.PastDays).Format("2006-01-02")
	to := day.AddDate(0, 0, o.FutureDays).Format("2006-01-02")
	var all []EverydayEvent
	cursor := ""
	for {
		page, err := l.EverydayCalendar(ctx, tx, EverydayCalendarQuery{From: from, To: to, Zone: o.Zone, Kind: o.Kind, LibraryID: s.LibraryID, SlotID: s.SlotID, Limit: 500, Cursor: cursor})
		if err != nil {
			return nil, err
		}
		all = append(all, page.Events...)
		if len(all) > FeedMaxEvents {
			return nil, ErrFeedTooLarge
		}
		if page.NextCursor == "" {
			return all, nil
		}
		cursor = page.NextCursor
	}
}

// PreviewCalendarFeed evaluates the same predicate the serializer uses over
// an explicit 1..93-day window inside the configured feed interval. It is
// read-only: no preference or feed row is created, and the returned
// fingerprint is the actual current one even on an empty store.
func (l *Library) PreviewCalendarFeed(ctx context.Context, tx *sql.Tx, installationID string, subjectKey auth.PersistentSubjectKey, in FeedPreviewInput, now time.Time) (FeedPreview, error) {
	in.Options = normalizeFeedOptions(in.Options)
	if err := validateFeedScopeOptions(in.Scope, in.Options); err != nil {
		return FeedPreview{}, err
	}
	loc, _ := time.LoadLocation(in.Options.Zone)
	from, err := time.ParseInLocation("2006-01-02", in.From, loc)
	if err != nil {
		return FeedPreview{}, fmt.Errorf("%w: preview from", ErrInvalidInput)
	}
	to, err := time.ParseInLocation("2006-01-02", in.To, loc)
	if err != nil {
		return FeedPreview{}, fmt.Errorf("%w: preview to", ErrInvalidInput)
	}
	days := int(to.Sub(from).Hours() / 24)
	if to.Before(from) || days < 1 || days > 93 {
		return FeedPreview{}, fmt.Errorf("%w: preview interval", ErrInvalidInput)
	}
	today := now.In(loc)
	feedFrom := today.AddDate(0, 0, -in.Options.PastDays)
	feedToExcl := today.AddDate(0, 0, in.Options.FutureDays+1)
	if from.Before(feedFrom) || to.AddDate(0, 0, 1).After(feedToExcl) {
		return FeedPreview{}, fmt.Errorf("%w: preview outside feed interval", ErrInvalidInput)
	}
	limit := in.Limit
	if limit == 0 {
		limit = 50
	}
	if limit < 1 || limit > 500 || len(in.Cursor) > 8192 {
		return FeedPreview{}, fmt.Errorf("%w: preview limit", ErrInvalidInput)
	}
	fp, err := ReadCalendarFeedScope(ctx, tx, FeedScopeReadInput{InstallationID: installationID, SubjectKey: subjectKey, Scope: in.Scope, Options: in.Options})
	if err != nil {
		return FeedPreview{}, err
	}
	var all []EverydayEvent
	cursor := ""
	for {
		page, err := l.EverydayCalendar(ctx, tx, EverydayCalendarQuery{From: in.From, To: in.To, Zone: in.Options.Zone, Kind: in.Options.Kind, LibraryID: in.Scope.LibraryID, SlotID: in.Scope.SlotID, Limit: 500, Cursor: cursor})
		if err != nil {
			return FeedPreview{}, err
		}
		all = append(all, page.Events...)
		if len(all) > FeedMaxEvents {
			return FeedPreview{}, ErrFeedTooLarge
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	out := FeedPreview{Events: []EverydayEvent{}, Options: in.Options, ScopeRevision: string(fp)}
	var included []EverydayEvent
	for _, ev := range all {
		switch {
		case ev.Precision == "unknown":
			out.Unknown++
		case feedPredicate(ev, in.Options):
			out.Included++
			included = append(included, ev)
		default:
			out.Excluded++
		}
	}
	cfp := feedDigest("feed_preview", string(fp), in.From, in.To)
	start := 0
	if in.Cursor != "" {
		raw, err := base64.RawURLEncoding.DecodeString(in.Cursor)
		if err != nil {
			return FeedPreview{}, fmt.Errorf("%w: preview cursor", ErrInvalidInput)
		}
		var c everydayCursor
		if err := json.Unmarshal(raw, &c); err != nil || c.V != 1 || c.FP != cfp {
			return FeedPreview{}, fmt.Errorf("%w: preview cursor", ErrInvalidInput)
		}
		start = len(included)
		loc2 := loc
		for i, ev := range included {
			s := eventSortInstant(ev, loc2)
			past := s > c.Sort || (s == c.Sort && (ev.Kind > c.Kind || (ev.Kind == c.Kind && (ev.TitleID > c.Title || (ev.TitleID == c.Title && eventSubKey(ev) > c.Sub)))))
			if past {
				start = i
				break
			}
		}
	}
	end := start + limit
	if end > len(included) {
		end = len(included)
	}
	out.Events = append(out.Events, included[start:end]...)
	if end < len(included) && end > start {
		last := included[end-1]
		raw, _ := json.Marshal(everydayCursor{V: 1, FP: cfp, Sort: eventSortInstant(last, loc), Kind: last.Kind, Title: last.TitleID, Sub: eventSubKey(last)})
		out.NextCursor = base64.RawURLEncoding.EncodeToString(raw)
	}
	return out, nil
}

// FeedEventsForDelivery returns the included events of one feed at the
// captured instant, re-evaluated under the stored fingerprint scope.
func (l *Library) FeedEventsForDelivery(ctx context.Context, tx *sql.Tx, meta FeedMeta, now time.Time) ([]EverydayEvent, error) {
	all, err := l.feedWindowEvents(ctx, tx, meta.Query, meta.Options, now)
	if err != nil {
		return nil, err
	}
	out := []EverydayEvent{}
	for _, ev := range all {
		if feedPredicate(ev, meta.Options) {
			out = append(out, ev)
		}
	}
	if len(out) > FeedMaxEvents {
		return nil, ErrFeedTooLarge
	}
	return out, nil
}

func escapeICalText(s string) (string, error) {
	if !utf8.ValidString(s) {
		return "", fmt.Errorf("%w: feed text encoding", ErrInvalidInput)
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\\':
			b.WriteString(`\\`)
		case r == ',':
			b.WriteString(`\,`)
		case r == ';':
			b.WriteString(`\;`)
		case r == '\n':
			b.WriteString(`\n`)
		case unicode.IsControl(r):
			return "", fmt.Errorf("%w: feed text control", ErrInvalidInput)
		default:
			b.WriteRune(r)
		}
	}
	return b.String(), nil
}

func foldLine(line string) []string {
	if len(line) <= FeedLineMaxOctets {
		return []string{line}
	}
	var out []string
	rest := line
	first := true
	for len(rest) > 0 {
		budget := FeedLineMaxOctets
		if !first {
			budget = FeedLineMaxOctets - 1 // continuation space
		}
		if len(rest) <= budget {
			break
		}
		cut := budget
		for cut > 0 && !utf8.RuneStart(rest[cut]) {
			cut--
		}
		if cut == 0 {
			cut = budget
		}
		seg := rest[:cut]
		if !first {
			seg = " " + seg
		}
		out = append(out, seg)
		rest = rest[cut:]
		first = false
	}
	if !first {
		out = append(out, " "+rest)
	} else {
		out = append(out, rest)
	}
	return out
}

func feedUID(meta FeedMeta, ev EverydayEvent) string {
	sub := eventSubKey(ev)
	sum := sha256.Sum256([]byte(strings.Join([]string{
		strconv.FormatInt(meta.ID, 10), ev.Kind, strconv.FormatInt(ev.TitleID, 10), sub,
	}, "\x00")))
	return hex.EncodeToString(sum[:]) + "@boxset.invalid"
}

// SerializeCalendarFeed renders the bounded RFC5545 feed. Caps are enforced
// on the complete encoded bytes before the caller writes any header.
func SerializeCalendarFeed(meta FeedMeta, events []EverydayEvent) ([]byte, error) {
	if len(events) > FeedMaxEvents {
		return nil, ErrFeedTooLarge
	}
	loc, err := time.LoadLocation(meta.Options.Zone)
	if err != nil {
		return nil, fmt.Errorf("%w: feed zone", ErrInvalidInput)
	}
	var lines []string
	lines = append(lines, "BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//Boxset//Calendar Feed//EN")
	for _, ev := range events {
		if ev.Precision == "unknown" {
			continue
		}
		if ev.CommittedAt <= 0 {
			return nil, ErrFeedStampUnavailable
		}
		summary, err := escapeICalText(ev.TitleName)
		if err != nil {
			return nil, err
		}
		lines = append(lines, "BEGIN:VEVENT", "UID:"+feedUID(meta, ev),
			"DTSTAMP:"+time.Unix(ev.CommittedAt, 0).UTC().Format("20060102T150405Z"),
			"SUMMARY:"+summary)
		switch {
		case ev.Precision == "date" || (meta.Options.AllDay && ev.Precision == "instant"):
			day := ev.SourceDate
			if ev.Precision == "instant" {
				day = time.Unix(*ev.UTCSeconds, 0).In(loc).Format("2006-01-02")
			}
			d, err := time.ParseInLocation("2006-01-02", day, loc)
			if err != nil {
				return nil, fmt.Errorf("%w: feed date", ErrInvalidInput)
			}
			lines = append(lines, "DTSTART;VALUE=DATE:"+d.Format("20060102"),
				"DTEND;VALUE=DATE:"+d.AddDate(0, 0, 1).Format("20060102"))
		case ev.Precision == "instant":
			lines = append(lines, "DTSTART:"+time.Unix(*ev.UTCSeconds, 0).UTC().Format("20060102T150405Z"))
		default:
			return nil, fmt.Errorf("%w: feed precision", ErrInvalidInput)
		}
		switch ev.StatusFact {
		case "known_true":
			lines = append(lines, "STATUS:CONFIRMED")
		case "known_false":
			lines = append(lines, "STATUS:TENTATIVE")
		}
		lines = append(lines, "END:VEVENT")
	}
	lines = append(lines, "END:VCALENDAR")
	var b strings.Builder
	for _, line := range lines {
		for _, folded := range foldLine(line) {
			b.WriteString(folded)
			b.WriteString("\r\n")
		}
		if b.Len() > FeedMaxBytes {
			return nil, ErrFeedTooLarge
		}
	}
	out := []byte(b.String())
	if len(out) > FeedMaxBytes {
		return nil, ErrFeedTooLarge
	}
	return out, nil
}

func ensureFeedParent(ctx context.Context, tx *sql.Tx, subject auth.PersistentSubject, now int64) error {
	_, present, err := ReadEverydayPreference(ctx, tx, subject)
	if err != nil || present {
		return err
	}
	var uid, bypass any
	if subject.Kind == auth.SubjectUser {
		uid = subject.UserID
	} else {
		bypass = subject.BypassScopeDigest
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO everyday_preference (`+everydayPrefColumns+`)
		VALUES (?, ?, ?, ?, 1, NULL, NULL, NULL, NULL, NULL, ?)`,
		string(subject.Key), string(subject.Kind), uid, bypass, now)
	return err
}

func insertFeedChildren(ctx context.Context, tx *sql.Tx, feedID int64, o FeedOptions) error {
	for i, tag := range o.TagIds {
		if _, err := tx.ExecContext(ctx, `INSERT INTO calendar_feed_tag (feed_id, tag_id, ordinal) VALUES (?, ?, ?)`, feedID, tag, i); err != nil {
			return err
		}
	}
	for _, rt := range o.ReleaseTypes {
		if _, err := tx.ExecContext(ctx, `INSERT INTO calendar_feed_release_type (feed_id, release_type) VALUES (?, ?)`, feedID, rt); err != nil {
			return err
		}
	}
	return nil
}

func deleteFeedChildren(ctx context.Context, tx *sql.Tx, feedID int64) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM calendar_feed_tag WHERE feed_id = ?`, feedID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM calendar_feed_release_type WHERE feed_id = ?`, feedID)
	return err
}

type feedRow struct {
	meta      FeedMeta
	tokenHash string
}

// CreateCalendarFeed inserts feed, hash, tags, release types and the immutable
// result in the caller's transaction, initializing the structural preference
// parent (revision 1, NULL overrides) in the same transaction when absent.
// Replay precedes every fresh check.
func CreateCalendarFeed(ctx context.Context, tx *sql.Tx, subject auth.PersistentSubject, installationID string, in FeedCreate, now int64) (FeedMeta, bool, error) {
	if err := validateSubjectShape(subject); err != nil {
		return FeedMeta{}, false, err
	}
	in.Options = normalizeFeedOptions(in.Options)
	if len(in.RequestID) < 1 || len(in.RequestID) > 128 || !validLabel(in.Label) || !validFeedToken(in.Token) || !isHex64(in.ExpectedScopeRevision) || now < 0 {
		return FeedMeta{}, false, fmt.Errorf("%w: feed create", ErrInvalidInput)
	}
	tokenHash := TokenHash(in.Token)
	digest := feedDigest("feed_create", in.Label, tokenHash, in.ExpectedScopeRevision, scopeDigestOf(in.Query, in.Options))
	stored, body, found, err := findFeedRequest(ctx, tx, string(subject.Key), "feed_create", in.RequestID)
	if err != nil {
		return FeedMeta{}, false, err
	}
	if found {
		if stored != digest {
			return FeedMeta{}, false, fmt.Errorf("%w: request id reused with a different payload", ErrEverydayConflict)
		}
		m, derr := decodeFeedResult([]byte(body), string(subject.Key))
		if derr != nil {
			return FeedMeta{}, false, derr
		}
		return m, true, nil
	}
	fp, err := ReadCalendarFeedScope(ctx, tx, FeedScopeReadInput{InstallationID: installationID, SubjectKey: subject.Key, Scope: in.Query, Options: in.Options})
	if err != nil {
		return FeedMeta{}, false, err
	}
	if string(fp) != in.ExpectedScopeRevision {
		return FeedMeta{}, false, fmt.Errorf("%w: feed scope drift", ErrEverydayConflict)
	}
	var active, dup int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM calendar_feed WHERE subject_key = ? AND revoked = 0`, string(subject.Key)).Scan(&active); err != nil {
		return FeedMeta{}, false, err
	}
	if active >= FeedMaxActivePerSubject {
		return FeedMeta{}, false, fmt.Errorf("%w: feed limit", ErrInvalidInput)
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM calendar_feed WHERE token_sha256 = ?`, tokenHash).Scan(&dup); err != nil {
		return FeedMeta{}, false, err
	}
	if dup > 0 {
		return FeedMeta{}, false, ErrFeedTokenConflict
	}
	if err := ensureFeedParent(ctx, tx, subject, now); err != nil {
		return FeedMeta{}, false, err
	}
	var lib, slot any
	if in.Query.LibraryID != nil {
		lib = *in.Query.LibraryID
	}
	if in.Query.SlotID != nil {
		slot = *in.Query.SlotID
	}
	o := in.Options
	var feedID int64
	err = tx.QueryRowContext(ctx, `INSERT INTO calendar_feed
		(subject_key, revision, label, token_sha256, library_id, slot_id, language, scope_revision, revoked,
		 include_unmonitored, all_day, season_premieres_only, include_specials, past_days, future_days, zone, kind, created_at, updated_at)
		VALUES (?, 1, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		RETURNING id`, string(subject.Key), in.Label, tokenHash, lib, slot, in.Query.Language, string(fp),
		boolInt(o.IncludeUnmonitored), boolInt(o.AllDay), boolInt(o.SeasonPremieresOnly), boolInt(o.IncludeSpecials),
		o.PastDays, o.FutureDays, o.Zone, o.Kind, now, now).Scan(&feedID)
	if err != nil {
		return FeedMeta{}, false, err
	}
	if err := insertFeedChildren(ctx, tx, feedID, o); err != nil {
		return FeedMeta{}, false, err
	}
	meta := FeedMeta{ID: feedID, Revision: 1, Label: in.Label, Query: in.Query, Options: o, Configured: true, RelativePath: feedRelativePath(feedID), ScopeRevision: string(fp)}
	rev := int64(1)
	if err := insertFeedRequest(ctx, tx, string(subject.Key), "feed_create", strconv.FormatInt(feedID, 10), in.RequestID, digest, &feedID, &rev, "feed_meta", 201, encodeFeedResult(meta), now); err != nil {
		return FeedMeta{}, false, err
	}
	return meta, false, nil
}
