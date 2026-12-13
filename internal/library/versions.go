package library

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ViktorsBaikers/Boxset/internal/profile"
)

// ErrRetirementRequired refuses an ordinary unmonitor or standing-scope
// reduction. Until the accepted retirement path exists (a later slice), no
// direct, movie, browse or bulk writer may narrow wanted scope: the refusal
// is returned before any mutation.
var ErrRetirementRequired = errors.New("library: retirement_required")

// ErrPatchEmpty is returned for a patch that changes no field.
var ErrPatchEmpty = errors.New("library: patch_empty")

const (
	versionCreateOperation    = "version_create"
	versionPatchOperation     = "version_patch"
	versionPatchNoopOperation = "version_patch_noop"
	versionCreateResultKind   = "version_summary"
	maxVersionLabel           = 128
	maxProfileName            = 128
	maxEditionValue           = 256
)

// Edition is the edition/content preference of one slot. It is never an
// encoding or resolution fact.
type Edition struct {
	State string  `json:"state"`
	Value *string `json:"value,omitempty"`
}

func (e Edition) validate() error {
	switch e.State {
	case "unknown", "any":
		if e.Value != nil {
			return invalid("edition", "value is only allowed for an exact edition")
		}
	case "exact":
		if e.Value == nil || *e.Value == "" {
			return invalid("edition", "an exact edition requires a value")
		}
		if err := checkText("edition_value", *e.Value, maxEditionValue); err != nil {
			return err
		}
	default:
		return invalid("edition_state", "must be unknown, any or exact")
	}
	return nil
}

// WantedScope is the standing wanted scope of one slot.
type WantedScope struct {
	Kind              string `json:"kind"`
	Existing          bool   `json:"existing"`
	Future            bool   `json:"future"`
	TargetSetID       *int64 `json:"targetSetId,omitempty"`
	TargetSetRevision *int64 `json:"targetSetRevision,omitempty"`
}

// StoppingPolicy is the durable stopping facts of one slot.
type StoppingPolicy struct {
	UpgradesAllowed bool   `json:"upgradesAllowed"`
	CutoffPolicyID  int64  `json:"cutoffPolicyId"`
	CutoffRevision  int64  `json:"cutoffRevision"`
	FiniteSearchID  *int64 `json:"finiteSearchId,omitempty"`
	FiniteState     string `json:"finiteState"`
}

func (s StoppingPolicy) validate() error {
	if s.CutoffPolicyID <= 0 || s.CutoffRevision <= 0 {
		return invalid("stopping", "cutoff policy id and revision must be positive")
	}
	switch s.FiniteState {
	case "none":
		if s.FiniteSearchID != nil {
			return invalid("stopping", "a finite search id requires a finite state")
		}
	case "pending", "paused", "exhausted", "complete":
		if s.FiniteSearchID == nil || *s.FiniteSearchID <= 0 {
			return invalid("stopping", "a finite state requires a finite search id")
		}
	default:
		return invalid("finite_state", "must be none, pending, paused, exhausted or complete")
	}
	return nil
}

// Ownership is the slot owner projection. The stored owner column remains
// canonical; this type never becomes a second ownership authority.
type Ownership struct {
	State      string  `json:"state"`
	InstanceID *string `json:"instanceId,omitempty"`
	Revision   int64   `json:"revision"`
}

// VersionPolicy is the explicit stable policy of one slot. Revision is the
// one slot policy revision shared by the direct version writer, the movie
// patch and browse/bulk adapters: 1 plus the number of recorded version
// patches for the slot (the same derivation configurationRevision uses for
// libraries). ProfileName is the only persisted profile fact; Profile is
// derived through profile.ReadReference and never stored on the slot.
type VersionPolicy struct {
	SlotID              SlotID            `json:"slotId"`
	TitleID             TitleID           `json:"titleId"`
	Key                 string            `json:"key"`
	Label               string            `json:"label"`
	Revision            int64             `json:"revision"`
	ProfileName         string            `json:"profileName"`
	Profile             profile.Reference `json:"profile"`
	Edition             Edition           `json:"edition"`
	Monitored           bool              `json:"monitored"`
	NamingLanguage      string            `json:"namingLanguage"`
	SearchLanguage      string            `json:"searchLanguage"`
	Wanted              WantedScope       `json:"wanted"`
	Stopping            StoppingPolicy    `json:"stopping"`
	Ownership           Ownership         `json:"ownership"`
	RestrictionRevision int64             `json:"restrictionRevision"`
	RetirementRevision  int64             `json:"retirementRevision"`
}

// VersionSummary is one slot's policy plus its stable identity. Counts and
// rollups belong to the later wanted/coverage slices and are not invented
// here.
type VersionSummary struct {
	Policy VersionPolicy `json:"policy"`
}

// VersionCreate adds one explicit version to an existing title. The server
// allocates the slot id and revision 1 after the replay lookup; no owner
// override exists.
type VersionCreate struct {
	RequestID string           `json:"requestId"`
	Key       string           `json:"key"`
	Label     string           `json:"label"`
	Policy    CreationDefaults `json:"policy"`
	Edition   *Edition         `json:"edition,omitempty"`
}

// VersionPatch changes mutable policy fields of one addressed slot. A nil
// field is unchanged. Key, title and owner are never patchable here.
type VersionPatch struct {
	RequestID        string          `json:"requestId"`
	ExpectedRevision int64           `json:"expectedRevision"`
	Label            *string         `json:"label,omitempty"`
	ProfileName      *string         `json:"profileName,omitempty"`
	Monitored        *bool           `json:"monitored,omitempty"`
	Edition          *Edition        `json:"edition,omitempty"`
	NamingLanguage   *string         `json:"namingLanguage,omitempty"`
	SearchLanguage   *string         `json:"searchLanguage,omitempty"`
	Wanted           *WantedScope    `json:"wanted,omitempty"`
	Stopping         *StoppingPolicy `json:"stopping,omitempty"`
}

func (p VersionPatch) empty() bool {
	return p.Label == nil && p.ProfileName == nil && p.Monitored == nil && p.Edition == nil &&
		p.NamingLanguage == nil && p.SearchLanguage == nil && p.Wanted == nil && p.Stopping == nil
}

type slotPolicyRow struct {
	slot     Slot
	kind     string
	policy   VersionPolicy
	hasRow   bool
	edition  Edition
	wanted   WantedScope
	stopping StoppingPolicy
	ownRev   int64
	resRev   int64
	retRev   int64
}

func checkLabel(field, s string) error {
	if len(s) > maxVersionLabel || !utf8.ValidString(s) || strings.ContainsRune(s, '\x00') {
		return invalid(field, "must be at most 128 bytes of valid UTF-8 without control characters")
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return invalid(field, "must not contain control characters")
		}
	}
	return nil
}

// versionRevision is 1 plus the number of recorded real patches for the slot.
func versionRevision(ctx context.Context, tx *sql.Tx, slotID SlotID) (int64, error) {
	var n int64
	err := tx.QueryRowContext(ctx, `SELECT count(*) FROM library_movie_action
		WHERE operation_kind = ? AND state = 'complete' AND slot_id = ?`,
		versionPatchOperation, int64(slotID)).Scan(&n)
	if err != nil {
		return 1, nil
	}
	return n + 1, nil
}

func loadSlotPolicy(ctx context.Context, tx *sql.Tx, slotID SlotID) (slotPolicyRow, error) {
	var r slotPolicyRow
	s := &r.slot
	err := tx.QueryRowContext(ctx, `SELECT s.id, s.title_id, s.slot_key, s.label, s.profile, s.is_primary, s.owner, s.monitored,
		s.naming_language, s.search_language, t.kind FROM slot s JOIN title t ON t.id = s.title_id WHERE s.id = ?`, int64(slotID)).
		Scan(&s.ID, &s.TitleID, &s.Key, &s.Label, &s.Profile, &s.Primary, &s.Owner, &s.Monitored,
			&s.NamingLanguage, &s.SearchLanguage, &r.kind)
	if err != nil {
		return r, notFound(err, "slot "+strconv.FormatInt(int64(slotID), 10))
	}
	// Defaults mirror BackfillVersions for a slot with no version_policy row.
	r.edition = Edition{State: "unknown"}
	r.ownRev, r.resRev, r.retRev = 1, 1, 1
	r.stopping = StoppingPolicy{UpgradesAllowed: true, CutoffPolicyID: 1, CutoffRevision: 1, FiniteState: "none"}
	// A series default carries future scope: the version_policy CHECK
	// reserves (existing=1, future=0) for movie rows alone, so an
	// episodes row materialized from this default must not use it.
	if r.kind == kindSeries {
		r.wanted = WantedScope{Kind: "episodes", Existing: true, Future: true}
	} else {
		r.wanted = WantedScope{Kind: "movie", Existing: true}
	}
	var edState string
	var edValue sql.NullString
	var wKind string
	var wExist, wFuture, upg int64
	var tsID, tsRev, finID sql.NullInt64
	var finState string
	var cutID, cutRev int64
	err = tx.QueryRowContext(ctx, `SELECT edition_state, edition_value, wanted_kind, wanted_existing, wanted_future,
		target_set_id, target_set_revision, upgrades_allowed, cutoff_policy_id, cutoff_revision,
		finite_search_id, finite_state, ownership_revision, restriction_revision, retirement_revision
		FROM version_policy WHERE slot_id = ?`, int64(slotID)).
		Scan(&edState, &edValue, &wKind, &wExist, &wFuture, &tsID, &tsRev, &upg, &cutID, &cutRev,
			&finID, &finState, &r.ownRev, &r.resRev, &r.retRev)
	if err == nil {
		r.hasRow = true
		r.edition = Edition{State: edState}
		if edValue.Valid {
			v := edValue.String
			r.edition.Value = &v
		}
		r.wanted = WantedScope{Kind: wKind, Existing: wExist == 1, Future: wFuture == 1}
		if tsID.Valid {
			r.wanted.TargetSetID = &tsID.Int64
		}
		if tsRev.Valid {
			r.wanted.TargetSetRevision = &tsRev.Int64
		}
		r.stopping = StoppingPolicy{UpgradesAllowed: upg == 1, CutoffPolicyID: cutID, CutoffRevision: cutRev, FiniteState: finState}
		if finID.Valid {
			r.stopping.FiniteSearchID = &finID.Int64
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return r, err
	}
	rev, err := versionRevision(ctx, tx, slotID)
	if err != nil {
		return r, err
	}
	ref, refErr := profile.ReadReference(ctx, tx, s.Profile)
	if refErr != nil {
		// Legacy slots may carry a profile name the installed profiles do
		// not know; the stored name stays authoritative and the derived
		// reference is identity-less rather than invented.
		ref = profile.Reference{Name: s.Profile}
	}
	own := Ownership{Revision: r.ownRev}
	switch s.Owner {
	case OwnerLocal:
		own.State = "local"
	case OwnerUnresolved:
		own.State = "unresolved"
	default:
		own.State = "remote"
		inst := s.Owner
		own.InstanceID = &inst
	}
	r.policy = VersionPolicy{
		SlotID: s.ID, TitleID: s.TitleID, Key: s.Key, Label: s.Label, Revision: rev,
		ProfileName: s.Profile, Profile: ref, Edition: r.edition, Monitored: s.Monitored,
		NamingLanguage: s.NamingLanguage, SearchLanguage: s.SearchLanguage,
		Wanted: r.wanted, Stopping: r.stopping, Ownership: own,
		RestrictionRevision: r.resRev, RetirementRevision: r.retRev,
	}
	return r, nil
}

// ReadVersion returns the current explicit policy of one slot.
func (l *Library) ReadVersion(ctx context.Context, slotID SlotID) (VersionSummary, error) {
	var out VersionSummary
	err := l.db.Read(ctx, func(tx *sql.Tx) error {
		r, err := loadSlotPolicy(ctx, tx, slotID)
		out = VersionSummary{Policy: r.policy}
		return err
	})
	return out, err
}

// ListTitleVersions returns every version policy of a title in slot order.
func (l *Library) ListTitleVersions(ctx context.Context, titleID TitleID) ([]VersionSummary, error) {
	var out []VersionSummary
	err := l.db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id FROM slot WHERE title_id = ? ORDER BY id LIMIT 64`, int64(titleID))
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		var ids []SlotID
		for rows.Next() {
			var id SlotID
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, id := range ids {
			r, err := loadSlotPolicy(ctx, tx, id)
			if err != nil {
				return err
			}
			out = append(out, VersionSummary{Policy: r.policy})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = []VersionSummary{}
	}
	return out, nil
}

func versionReplayLookup(ctx context.Context, tx *sql.Tx, inst, op, requestID, digest string) (VersionSummary, bool, error) {
	var storedDigest, body string
	err := tx.QueryRowContext(ctx, `SELECT payload_digest, COALESCE(result_body, '')
		FROM library_movie_action WHERE installation_id = ? AND operation_kind = ? AND request_id = ?`,
		inst, op, requestID).Scan(&storedDigest, &body)
	if errors.Is(err, sql.ErrNoRows) {
		return VersionSummary{}, false, nil
	}
	if err != nil {
		return VersionSummary{}, false, err
	}
	if storedDigest != digest {
		return VersionSummary{}, false, fmt.Errorf("%w: request_id was used with a different payload", ErrRequestConflict)
	}
	if body == "" {
		return VersionSummary{}, false, fmt.Errorf("%w: request_id is still pending", ErrRequestConflict)
	}
	var sum VersionSummary
	if err := json.Unmarshal([]byte(body), &sum); err != nil {
		return VersionSummary{}, false, err
	}
	return sum, true, nil
}

func storeVersionReplay(ctx context.Context, tx *sql.Tx, inst, op, requestID, digest string, titleID TitleID, slotID SlotID, revision int64, sum VersionSummary) error {
	body, err := json.Marshal(sum)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO library_movie_action
		(installation_id, subject_kind, subject_id, operation_kind, request_id, payload_digest,
		 title_id, slot_id, revision, state, result_kind, result_body, result_revision, created_at, updated_at)
		VALUES (?, 'local_bypass', NULL, ?, ?, ?, ?, ?, 1, 'complete', ?, ?, ?, strftime('%s','now'), strftime('%s','now'))
		ON CONFLICT (installation_id, operation_kind, request_id) DO NOTHING`,
		inst, op, requestID, digest, int64(titleID), int64(slotID), versionCreateResultKind, string(body), revision)
	return err
}

func randomRequestID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// CreateVersion adds one explicit slot to an existing title with the
// supplied creation policy. Replay of the same request returns the original
// summary; a changed payload is ErrRequestConflict. The new slot starts at
// revision 1 and never disturbs a sibling.
func (l *Library) CreateVersion(ctx context.Context, titleID TitleID, in VersionCreate) (VersionSummary, string, error) {
	if titleID <= 0 {
		return VersionSummary{}, "", invalid("title_id", "must be positive")
	}
	if err := checkRequestID(in.RequestID); err != nil {
		return VersionSummary{}, "", err
	}
	if err := checkKey("key", in.Key); err != nil {
		return VersionSummary{}, "", err
	}
	if err := checkLabel("label", in.Label); err != nil {
		return VersionSummary{}, "", err
	}
	if err := in.Policy.validate(); err != nil {
		return VersionSummary{}, "", err
	}
	edition := Edition{State: "unknown"}
	if in.Edition != nil {
		edition = *in.Edition
		if err := edition.validate(); err != nil {
			return VersionSummary{}, "", err
		}
	}
	digest, err := payloadDigest(in)
	if err != nil {
		return VersionSummary{}, "", err
	}
	var out VersionSummary
	replayed := false
	err = l.db.Write(ctx, func(tx *sql.Tx) error {
		if err := l.authorize(ctx, tx); err != nil {
			return err
		}
		inst, err := installationID(ctx, tx)
		if err != nil {
			return err
		}
		if prior, found, err := versionReplayLookup(ctx, tx, inst, versionCreateOperation, in.RequestID, digest); err != nil {
			return err
		} else if found {
			out, replayed = prior, true
			return nil
		}
		var kind string
		if err := tx.QueryRowContext(ctx, `SELECT kind FROM title WHERE id = ?`, int64(titleID)).Scan(&kind); err != nil {
			return notFound(err, "title "+strconv.FormatInt(int64(titleID), 10))
		}
		if _, err := profile.ReadReference(ctx, tx, in.Policy.ProfileName); err != nil {
			return err
		}
		var clash int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM slot WHERE title_id = ? AND slot_key = ?`, int64(titleID), in.Key).Scan(&clash); err != nil {
			return err
		}
		if clash > 0 {
			return fmt.Errorf("%w: slot key %q already exists for this title", ErrIdentityConflict, in.Key)
		}
		label := in.Label
		if label == "" {
			label = in.Key
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO slot (title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language)
			VALUES (?, ?, ?, ?, NOT EXISTS (SELECT 1 FROM slot WHERE title_id = ? AND is_primary = 1), ?, ?, ?, ?)`,
			int64(titleID), in.Key, label, in.Policy.ProfileName, int64(titleID), OwnerLocal,
			b2i(in.Policy.Monitored), in.Policy.NamingLanguage, in.Policy.SearchLanguage)
		if err != nil {
			return err
		}
		slotID, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if err := initSlotState(ctx, tx, slotID, int64(titleID), kind); err != nil {
			return err
		}
		wantedKind, wExist, wFuture := "movie", int64(1), int64(0)
		if kind == kindSeries {
			wantedKind = "episodes"
			wFuture = 1
		}
		var edValue any
		if edition.Value != nil {
			edValue = *edition.Value
		}
		if err := insertVersionPolicyRow(ctx, tx, slotID, int64(titleID), edition.State, edValue,
			wantedKind, wExist, wFuture, nil, nil, 1, 1, 1, nil, "none"); err != nil {
			return err
		}
		r, err := loadSlotPolicy(ctx, tx, SlotID(slotID))
		if err != nil {
			return err
		}
		out = VersionSummary{Policy: r.policy}
		return storeVersionReplay(ctx, tx, inst, versionCreateOperation, in.RequestID, digest, titleID, SlotID(slotID), 1, out)
	})
	if err != nil {
		return VersionSummary{}, "", err
	}
	return out, replayStatus(replayed), nil
}

func insertVersionPolicyRow(ctx context.Context, tx *sql.Tx, slotID, titleID int64, edState string, edValue any,
	wKind string, wExist, wFuture int64, tsID, tsRev any, upg, cutID, cutRev int64, finID any, finState string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO version_policy (slot_id, title_id, edition_state, edition_value,
		wanted_kind, wanted_existing, wanted_future, target_set_id, target_set_revision, upgrades_allowed,
		cutoff_policy_id, cutoff_revision, finite_search_id, finite_state,
		ownership_revision, restriction_revision, retirement_revision, coverage_revision, needs_revision, keeps_revision, retired)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, 1, 1, 1, 1, 1, 0)`,
		slotID, titleID, edState, edValue, wKind, wExist, wFuture, tsID, tsRev, upg, cutID, cutRev, finID, finState)
	return err
}

func nullablePtrInt(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

func nullablePtrString(p *string) any {
	if p == nil {
		return nil
	}
	return *p
}

// retirementGuard refuses scope narrowing before any mutation.
func retirementGuard(cur VersionPolicy, p VersionPatch) error {
	if p.Monitored != nil && !*p.Monitored && cur.Monitored {
		return fmt.Errorf("%w: unmonitoring slot %d requires retirement", ErrRetirementRequired, int64(cur.SlotID))
	}
	if p.Wanted != nil {
		if cur.Wanted.Existing && !p.Wanted.Existing {
			return fmt.Errorf("%w: removing existing scope of slot %d requires retirement", ErrRetirementRequired, int64(cur.SlotID))
		}
		if cur.Wanted.Future && !p.Wanted.Future {
			return fmt.Errorf("%w: removing future scope of slot %d requires retirement", ErrRetirementRequired, int64(cur.SlotID))
		}
	}
	return nil
}

func validatePatchFields(ctx context.Context, tx *sql.Tx, r slotPolicyRow, p VersionPatch, validateProfile bool) error {
	if p.Label != nil {
		if err := checkLabel("label", *p.Label); err != nil {
			return err
		}
	}
	if p.ProfileName != nil {
		if err := checkText("profile_name", *p.ProfileName, maxProfileName); err != nil {
			return err
		}
		if validateProfile {
			if _, err := profile.ReadReference(ctx, tx, *p.ProfileName); err != nil {
				return err
			}
		}
	}
	if p.Monitored != nil && r.kind != kindMovie && r.kind != kindSeries {
		return invalid("title", "unknown title kind")
	}
	if p.Edition != nil {
		if err := p.Edition.validate(); err != nil {
			return err
		}
	}
	if p.NamingLanguage != nil {
		if err := checkText("naming_language", *p.NamingLanguage, 64); err != nil {
			return err
		}
	}
	if p.SearchLanguage != nil {
		if err := checkText("search_language", *p.SearchLanguage, 64); err != nil {
			return err
		}
	}
	if p.Wanted != nil {
		w := p.Wanted
		wantKind := "movie"
		if r.kind == kindSeries {
			wantKind = "episodes"
		}
		if w.Kind != wantKind {
			return invalid("wanted_kind", "must match the title kind")
		}
		if (w.TargetSetID == nil) != (w.TargetSetRevision == nil) {
			return invalid("wanted", "target set id and revision must be set together")
		}
		if w.TargetSetID != nil && (*w.TargetSetID <= 0 || *w.TargetSetRevision <= 0) {
			return invalid("wanted", "target set id and revision must be positive")
		}
		if r.kind == kindMovie && (!w.Existing || w.Future) {
			return invalid("wanted", "a movie wanted scope is existing only")
		}
		if r.kind == kindSeries && w.Existing && !w.Future {
			return invalid("wanted", "an episodes wanted scope cannot be existing only")
		}
	}
	if p.Stopping != nil {
		if err := p.Stopping.validate(); err != nil {
			return err
		}
	}
	return nil
}

// applyPatch computes the next policy or reports no change.
func applyPatch(cur VersionPolicy, p VersionPatch) (VersionPolicy, bool) {
	next := cur
	if p.Label != nil {
		next.Label = *p.Label
	}
	if p.ProfileName != nil {
		next.ProfileName = *p.ProfileName
	}
	if p.Monitored != nil {
		next.Monitored = *p.Monitored
	}
	if p.Edition != nil {
		next.Edition = *p.Edition
	}
	if p.NamingLanguage != nil {
		next.NamingLanguage = *p.NamingLanguage
	}
	if p.SearchLanguage != nil {
		next.SearchLanguage = *p.SearchLanguage
	}
	if p.Wanted != nil {
		next.Wanted = *p.Wanted
	}
	if p.Stopping != nil {
		next.Stopping = *p.Stopping
	}
	changed := next.Label != cur.Label || next.ProfileName != cur.ProfileName ||
		next.Monitored != cur.Monitored || !sameEdition(next.Edition, cur.Edition) ||
		next.NamingLanguage != cur.NamingLanguage || next.SearchLanguage != cur.SearchLanguage ||
		!sameWanted(next.Wanted, cur.Wanted) || !sameStopping(next.Stopping, cur.Stopping)
	return next, changed
}

func sameEdition(a, b Edition) bool {
	if a.State != b.State {
		return false
	}
	if a.Value == nil || b.Value == nil {
		return a.Value == nil && b.Value == nil
	}
	return *a.Value == *b.Value
}

func sameWanted(a, b WantedScope) bool {
	eq := func(x, y *int64) bool {
		if x == nil || y == nil {
			return x == nil && y == nil
		}
		return *x == *y
	}
	return a.Kind == b.Kind && a.Existing == b.Existing && a.Future == b.Future &&
		eq(a.TargetSetID, b.TargetSetID) && eq(a.TargetSetRevision, b.TargetSetRevision)
}

func sameStopping(a, b StoppingPolicy) bool {
	eq := func(x, y *int64) bool {
		if x == nil || y == nil {
			return x == nil && y == nil
		}
		return *x == *y
	}
	return a.UpgradesAllowed == b.UpgradesAllowed && a.CutoffPolicyID == b.CutoffPolicyID &&
		a.CutoffRevision == b.CutoffRevision && a.FiniteState == b.FiniteState && eq(a.FiniteSearchID, b.FiniteSearchID)
}

// patchVersionTx is the one canonical explicit-policy writer. Every caller
// (direct, movie, browse/bulk, relabel) funnels through it inside its own
// write transaction so revision CAS, the retirement guard and replay can
// never diverge. validateProfile distinguishes the public profile-name path
// (validated at the profile owner) from the legacy internal relabel.
func (l *Library) patchVersionTx(ctx context.Context, tx *sql.Tx, slotID SlotID, p VersionPatch, validateProfile bool) (VersionSummary, bool, bool, error) {
	inst, err := installationID(ctx, tx)
	if err != nil {
		return VersionSummary{}, false, false, err
	}
	digest, err := payloadDigest(p)
	if err != nil {
		return VersionSummary{}, false, false, err
	}
	for _, op := range []string{versionPatchOperation, versionPatchNoopOperation} {
		if prior, found, err := versionReplayLookup(ctx, tx, inst, op, p.RequestID, digest); err != nil {
			return VersionSummary{}, false, false, err
		} else if found {
			return prior, true, false, nil
		}
	}
	r, err := loadSlotPolicy(ctx, tx, slotID)
	if err != nil {
		return VersionSummary{}, false, false, err
	}
	if p.ExpectedRevision > 0 && r.policy.Revision != p.ExpectedRevision {
		return VersionSummary{}, false, false, fmt.Errorf("%w: slot %d is at revision %d", ErrRevisionConflict, int64(slotID), r.policy.Revision)
	}
	if err := retirementGuard(r.policy, p); err != nil {
		return VersionSummary{}, false, false, err
	}
	if err := validatePatchFields(ctx, tx, r, p, validateProfile); err != nil {
		return VersionSummary{}, false, false, err
	}
	if err := retirementGuard(r.policy, p); err != nil {
		return VersionSummary{}, false, false, err
	}
	next, changed := applyPatch(r.policy, p)
	if !changed {
		sum := VersionSummary{Policy: r.policy}
		if err := storeVersionReplay(ctx, tx, inst, versionPatchNoopOperation, p.RequestID, digest, r.policy.TitleID, slotID, r.policy.Revision, sum); err != nil {
			return VersionSummary{}, false, false, err
		}
		return sum, false, true, nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE slot SET label = ?, profile = ?, monitored = ?,
		naming_language = ?, search_language = ? WHERE id = ?`,
		next.Label, next.ProfileName, b2i(next.Monitored), next.NamingLanguage, next.SearchLanguage, int64(slotID)); err != nil {
		return VersionSummary{}, false, false, err
	}
	// A movie's primary slot is mirrored into movie_policy for the title
	// readers; keep that mirror current in the same write so no reader can
	// observe a stale profile or monitoring value after a version patch.
	if r.kind == kindMovie && r.slot.Primary {
		mon := 0
		if next.Monitored {
			mon = 1
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO movie_policy
			(title_id, profile, monitored, minimum_availability, revision, created_at)
			VALUES (?, ?, ?, 'released', 1, strftime('%s','now'))
			ON CONFLICT (title_id) DO UPDATE SET profile = excluded.profile, monitored = excluded.monitored,
				revision = movie_policy.revision + CASE
					WHEN movie_policy.profile = excluded.profile AND movie_policy.monitored = excluded.monitored
					THEN 0 ELSE 1 END`, int64(r.policy.TitleID), next.ProfileName, mon); err != nil {
			return VersionSummary{}, false, false, err
		}
	}
	if !r.hasRow {
		if err := insertVersionPolicyRow(ctx, tx, int64(slotID), int64(r.policy.TitleID), next.Edition.State,
			nullablePtrString(next.Edition.Value), next.Wanted.Kind, int64(b2i(next.Wanted.Existing)), int64(b2i(next.Wanted.Future)),
			nullablePtrInt(next.Wanted.TargetSetID), nullablePtrInt(next.Wanted.TargetSetRevision),
			int64(b2i(next.Stopping.UpgradesAllowed)), next.Stopping.CutoffPolicyID, next.Stopping.CutoffRevision,
			nullablePtrInt(next.Stopping.FiniteSearchID), next.Stopping.FiniteState); err != nil {
			return VersionSummary{}, false, false, err
		}
	} else if _, err := tx.ExecContext(ctx, `UPDATE version_policy SET edition_state = ?, edition_value = ?,
		wanted_kind = ?, wanted_existing = ?, wanted_future = ?, target_set_id = ?, target_set_revision = ?,
		upgrades_allowed = ?, cutoff_policy_id = ?, cutoff_revision = ?, finite_search_id = ?, finite_state = ?
		WHERE slot_id = ?`,
		next.Edition.State, nullablePtrString(next.Edition.Value), next.Wanted.Kind,
		b2i(next.Wanted.Existing), b2i(next.Wanted.Future),
		nullablePtrInt(next.Wanted.TargetSetID), nullablePtrInt(next.Wanted.TargetSetRevision),
		b2i(next.Stopping.UpgradesAllowed), next.Stopping.CutoffPolicyID, next.Stopping.CutoffRevision,
		nullablePtrInt(next.Stopping.FiniteSearchID), next.Stopping.FiniteState, int64(slotID)); err != nil {
		return VersionSummary{}, false, false, err
	}
	// The profile reference is re-derived from the stored name, never copied
	// from the request: a renamed profile cannot be smuggled in by id.
	nr, err := loadSlotPolicy(ctx, tx, slotID)
	if err != nil {
		return VersionSummary{}, false, false, err
	}
	// loadSlotPolicy derives revision from recorded patches; this patch is
	// recorded below, so advance the returned revision explicitly.
	nr.policy.Revision = r.policy.Revision + 1
	sum := VersionSummary{Policy: nr.policy}
	if err := storeVersionReplay(ctx, tx, inst, versionPatchOperation, p.RequestID, digest, r.policy.TitleID, slotID, sum.Policy.Revision, sum); err != nil {
		return VersionSummary{}, false, false, err
	}
	return sum, false, false, nil
}

// PatchVersion applies one explicit patch at the expected revision.
// Replaying the same request returns the original summary (status
// "replayed"); a patch that changes nothing returns the current summary
// without advancing the revision (status "no-op").
func (l *Library) PatchVersion(ctx context.Context, slotID SlotID, p VersionPatch) (VersionSummary, string, error) {
	if slotID <= 0 {
		return VersionSummary{}, "", invalid("slot_id", "must be positive")
	}
	if err := checkRequestID(p.RequestID); err != nil {
		return VersionSummary{}, "", err
	}
	if p.ExpectedRevision <= 0 {
		return VersionSummary{}, "", invalid("expected_revision", "must be positive")
	}
	if p.empty() {
		return VersionSummary{}, "", fmt.Errorf("%w: patch changes no field", ErrPatchEmpty)
	}
	var out VersionSummary
	status := "created"
	err := l.db.Write(ctx, func(tx *sql.Tx) error {
		if err := l.authorize(ctx, tx); err != nil {
			return err
		}
		sum, replayed, noop, err := l.patchVersionTx(ctx, tx, slotID, p, true)
		if err != nil {
			return err
		}
		out = sum
		switch {
		case replayed:
			status = "replayed"
		case noop:
			status = "no-op"
		default:
			status = "created"
		}
		return nil
	})
	if err != nil {
		return VersionSummary{}, "", err
	}
	return out, status, nil
}
