package interop

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/profile"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// Complete quality-profile reconcile in four modes over one complete
// remote snapshot. The unit is the whole profile: pull saves it through
// the bound canonical writer (the original M04 profile writer) inside
// the same transaction as its reserve and audit rows, so a failed save
// or a failed audit rolls the whole profile back — never a partial
// policy. Push writes only through the bound remote sender, reserved
// and audited before the single physical send; a repeated send for the
// same field and accepted baseline is replayed, never resent. A nil
// writer or sender stops the effect truthfully with zero sends and
// nothing spent. Identity is the source profile id; the name only joins
// a local canonical profile to that id. Local profiles with no remote
// join are unmanaged and retained untouched. Remote fields the
// canonical writer cannot store (non-zero per-item scores, unknown
// quality names, upgrade toggles) mark the profile unsupported: it is
// shown explicitly and never saved with a defaulted or dropped field.
// No media file is ever touched.

const profilesGroup = "quality_profiles_definitions"

const maxProfileRows = 5000

// ProfileItemRow is one ordered quality fact of a remote or local
// profile in canonical shape.
type ProfileItemRow struct {
	Quality           string `json:"quality"`
	Allowed           bool   `json:"allowed"`
	CustomFormatScore int32  `json:"customFormatScore,omitempty"`
}

// ProfileRow is one complete profile in canonical shape. Size bounds
// are local-only facts: the remote profile schema carries none, so
// they are retained on pull (passed through unchanged) and excluded
// from the sync digest.
type ProfileRow struct {
	SourceID    string           `json:"sourceId"`
	Name        string           `json:"name"`
	Cutoff      string           `json:"cutoff"`
	SizeMinMiB  int64            `json:"sizeMinMiB,omitempty"`
	SizeMaxMiB  *int64           `json:"sizeMaxMiB,omitempty"`
	Items       []ProfileItemRow `json:"items"`
	Unsupported []string         `json:"unsupported,omitempty"`
}

// profileDigest digests the synced content of one profile: cutoff and
// ordered items (allowed flags and scores) plus unsupported markers.
// Sizes are excluded (retained local-only, see ProfileRow).
func profileDigest(r ProfileRow) string {
	raw, _ := json.Marshal(struct {
		Cutoff      string           `json:"cutoff"`
		Items       []ProfileItemRow `json:"items"`
		Unsupported []string         `json:"unsupported,omitempty"`
	}{r.Cutoff, r.Items, r.Unsupported})
	return digestOf(raw)
}

// BuildProfilesSnapshot validates and digests a complete profile set.
// A non-complete set, a duplicate source id or an over-bound set is
// refused: partial input never activates as an empty profile set.
func BuildProfilesSnapshot(instanceID string, rows []ProfileRow, complete bool) (ProfilesSnapshot, error) {
	if instanceID == "" || len(instanceID) > 128 || !complete || len(rows) > maxProfileRows {
		return ProfilesSnapshot{}, ErrInvalid
	}
	sorted := make([]ProfileRow, len(rows))
	copy(sorted, rows)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].SourceID < sorted[j].SourceID })
	var b strings.Builder
	seen := map[string]bool{}
	for _, r := range sorted {
		if r.SourceID == "" || len(r.SourceID) > 128 || r.Name == "" || len(r.Name) > 128 || len(r.Cutoff) > 64 || len(r.Items) > 500 || seen[r.SourceID] {
			return ProfilesSnapshot{}, ErrInvalid
		}
		seen[r.SourceID] = true
		b.WriteString(profileDigest(r))
		b.WriteByte('\n')
	}
	return ProfilesSnapshot{InstanceID: instanceID, Rows: sorted, Digest: digestOf([]byte(b.String())), Complete: true}, nil
}

// ProfilesSnapshot is a sorted, digested complete profile set.
type ProfilesSnapshot struct {
	InstanceID string
	Rows       []ProfileRow
	Digest     string
	Complete   bool
}

// ProfileLocalRow is the current canonical profile joined to a remote
// source id, or to the "local:<name>" unmanaged sentinel.
type ProfileLocalRow struct {
	SourceID string
	Name     string
	Row      ProfileRow
	Revision int64
}

// ProfilesFieldChange is one structural field difference between the
// local and remote whole profile, for exact preview inspection.
type ProfilesFieldChange struct {
	Field  string `json:"field"`
	Local  string `json:"local,omitempty"`
	Remote string `json:"remote,omitempty"`
}

// ProfilesFieldDiff is one planned whole-profile change with its mode
// action. Baseline/Local/Remote are content digests; nil is unknown
// (absent on that side), never a known-empty profile.
type ProfilesFieldDiff struct {
	SourceID      string                `json:"sourceId"`
	Name          string                `json:"name"`
	ProfileKey    string                `json:"profileKey"`
	Baseline      *string               `json:"baseline"`
	Local         *string               `json:"local"`
	Remote        *string               `json:"remote"`
	Change        string                `json:"change"` // unchanged|remote_only|local_only|both_changed|unmanaged|unmapped
	Action        string                `json:"action"` // none|pull|push|conflict|blocked_unmapped|blocked_unsupported|none_retained|skip_mode
	Mapped        bool                  `json:"mapped"`
	Unmanaged     bool                  `json:"unmanaged"`
	LocalRevision int64                 `json:"localRevision,omitempty"`
	Unsupported   []string              `json:"unsupported,omitempty"`
	Fields        []ProfilesFieldChange `json:"fields,omitempty"`
}

// canonicalProfileQuality mirrors the ordered canonical quality names
// the M04 writer accepts (internal/profile). A remote quality outside
// this list is unsupported, never renamed or defaulted.
func canonicalProfileQuality(name string) bool {
	switch name {
	case "sdtv", "dvd", "web-rip-480p", "web-dl-480p", "bluray-480p", "hdtv-720p",
		"web-rip-720p", "web-dl-720p", "bluray-720p", "hdtv-1080p", "web-rip-1080p",
		"web-dl-1080p", "bluray-1080p", "remux-1080p", "hdtv-2160p", "web-rip-2160p",
		"web-dl-2160p", "bluray-2160p", "remux-2160p":
		return true
	}
	return false
}

func profileFieldChanges(local, remote ProfileRow) []ProfilesFieldChange {
	var out []ProfilesFieldChange
	if local.Cutoff != remote.Cutoff {
		out = append(out, ProfilesFieldChange{Field: "cutoff", Local: local.Cutoff, Remote: remote.Cutoff})
	}
	lBy := map[string]ProfileItemRow{}
	for _, it := range local.Items {
		lBy[it.Quality] = it
	}
	rBy := map[string]ProfileItemRow{}
	for _, it := range remote.Items {
		rBy[it.Quality] = it
	}
	seenQ := map[string]bool{}
	var qualities []string
	for _, it := range append(append([]ProfileItemRow{}, local.Items...), remote.Items...) {
		if !seenQ[it.Quality] {
			seenQ[it.Quality] = true
			qualities = append(qualities, it.Quality)
		}
	}
	format := func(it ProfileItemRow, ok bool) string {
		if !ok {
			return "absent"
		}
		return fmt.Sprintf("allowed=%t score=%d", it.Allowed, it.CustomFormatScore)
	}
	for _, q := range qualities {
		l, lok := lBy[q]
		r, rok := rBy[q]
		if lok != rok || (lok && r != l) {
			out = append(out, ProfilesFieldChange{Field: "items." + q, Local: format(l, lok), Remote: format(r, rok)})
		}
	}
	if len(out) == 0 && len(local.Items) == len(remote.Items) {
		for i := range local.Items {
			if local.Items[i].Quality != remote.Items[i].Quality {
				out = append(out, ProfilesFieldChange{Field: "items.order", Local: joinQualities(local.Items), Remote: joinQualities(remote.Items)})
				break
			}
		}
	}
	if local.SizeMinMiB != 0 || local.SizeMaxMiB != nil {
		max := "unbounded"
		if local.SizeMaxMiB != nil {
			max = strconv.FormatInt(*local.SizeMaxMiB, 10)
		}
		out = append(out, ProfilesFieldChange{Field: "sizes", Local: fmt.Sprintf("%d..%s MiB", local.SizeMinMiB, max), Remote: "retained"})
	}
	return out
}

func joinQualities(items []ProfileItemRow) string {
	names := make([]string, len(items))
	for i, it := range items {
		names[i] = it.Quality
	}
	return strings.Join(names, ">")
}

// PlanProfiles computes per-profile diffs for the selected mode and
// profile scope (empty selected means every discovered profile). The
// first sync adopts the local row as baseline, so only remote movement
// shows. An unmapped remote profile blocks pull (the canonical writer
// cannot create profiles); a remote deletion of a baselined profile is
// blocked_unsupported because the writer cannot delete one. It
// performs no I/O and writes nothing.
func PlanProfiles(instanceID, mode string, selected []string, baseline []ProfileRow, local []ProfileLocalRow, remote []ProfileRow) ([]ProfilesFieldDiff, error) {
	if len(instanceID) > 128 {
		return nil, ErrInvalid
	}
	m, err := membershipMode(mode)
	if err != nil {
		return nil, err
	}
	sel := map[string]bool{}
	for _, s := range selected {
		if s == "" || len(s) > 128 {
			return nil, ErrInvalid
		}
		sel[s] = true
	}
	baseBy := map[string]ProfileRow{}
	for _, r := range baseline {
		baseBy[r.SourceID] = r
	}
	remoteBy := map[string]ProfileRow{}
	for _, r := range remote {
		remoteBy[r.SourceID] = r
	}
	localBy := map[string]ProfileLocalRow{}
	for _, r := range local {
		localBy[r.SourceID] = r
	}
	keys := map[string]bool{}
	for k := range baseBy {
		keys[k] = true
	}
	for k := range remoteBy {
		keys[k] = true
	}
	for k := range localBy {
		keys[k] = true
	}
	sortedKeys := make([]string, 0, len(keys))
	for k := range keys {
		sortedKeys = append(sortedKeys, k)
	}
	sort.Strings(sortedKeys)

	digestPtr := func(row ProfileRow, ok bool) *string {
		if !ok {
			return nil
		}
		d := profileDigest(row)
		return &d
	}
	diffs := make([]ProfilesFieldDiff, 0, len(sortedKeys))
	for _, id := range sortedKeys {
		if len(sel) > 0 && !sel[id] {
			continue
		}
		bRow, bOK := baseBy[id]
		rRow, rOK := remoteBy[id]
		lRow, lOK := localBy[id]
		unmanaged := lOK && !bOK && !rOK && strings.HasPrefix(id, "local:")
		name := rRow.Name
		if name == "" {
			name = bRow.Name
		}
		if name == "" {
			name = lRow.Name
		}
		if strings.HasPrefix(id, "local:") {
			name = strings.TrimPrefix(id, "local:")
		}
		d := ProfilesFieldDiff{
			SourceID: id, Name: name, ProfileKey: instanceID + "|profile|" + id,
			Mapped: lOK && !strings.HasPrefix(id, "local:"), Unmanaged: unmanaged,
		}
		if lOK {
			d.LocalRevision = lRow.Revision
		}
		var b, l, r *string
		if bOK {
			b = digestPtr(bRow, true)
		}
		if rOK {
			r = digestPtr(rRow, true)
		}
		if d.Mapped {
			l = digestPtr(lRow.Row, true)
		}
		same := func(a, c *string) bool {
			if a == nil || c == nil {
				return a == c
			}
			return *a == *c
		}
		switch {
		case unmanaged:
			d.Change = "unmanaged"
		case !d.Mapped:
			d.Change = "unmapped"
		case len(baseline) == 0 && !bOK:
			// First sync for this profile: local is the baseline.
			b = l
			bOK = true
			fallthrough
		default:
			switch {
			case same(l, b) && same(r, b):
				d.Change = "unchanged"
			case same(l, r):
				d.Change = "unchanged"
			case same(l, b):
				d.Change = "remote_only"
			case same(r, b):
				d.Change = "local_only"
			default:
				d.Change = "both_changed"
			}
		}
		d.Baseline, d.Local, d.Remote = b, l, r
		if rOK && len(rRow.Unsupported) > 0 {
			d.Unsupported = append(d.Unsupported, rRow.Unsupported...)
		}
		if d.Mapped && rOK {
			d.Fields = profileFieldChanges(lRow.Row, rRow)
		}
		remoteDeleted := bOK && !rOK && d.Mapped && d.Change == "remote_only"
		switch {
		case d.Unmanaged:
			d.Action = "none_retained"
		case d.Change == "unchanged":
			d.Action = "none"
		case m == "off":
			d.Action = "skip_mode"
		case d.Change == "unmapped":
			if (m == "pull" || m == "two_way") && rOK {
				d.Action = "blocked_unmapped"
			} else {
				d.Action = "skip_mode"
			}
		case remoteDeleted:
			if m == "pull" || m == "two_way" {
				d.Action = "blocked_unsupported"
				d.Unsupported = appendUnique(d.Unsupported, "remote_deletion_unsupported")
			} else {
				d.Action = "skip_mode"
			}
		case d.Change == "both_changed":
			d.Action = "conflict"
		case (m == "pull" || m == "two_way") && d.Change == "remote_only":
			d.Action = "pull"
		case (m == "push" || m == "two_way") && d.Change == "local_only":
			d.Action = "push"
		default:
			d.Action = "skip_mode"
		}
		if len(d.Unsupported) > 0 && (d.Action == "pull" || d.Action == "conflict") {
			d.Action = "blocked_unsupported"
		}
		diffs = append(diffs, d)
	}
	return diffs, nil
}

func appendUnique(list []string, code string) []string {
	for _, c := range list {
		if c == code {
			return list
		}
	}
	return append(list, code)
}

// ProfileLocalWrite is one whole-profile canonical apply through the
// bound writer, inside the caller's transaction. ExpectedRevision is
// the profile revision the preview planned against (CAS).
type ProfileLocalWrite struct {
	Name              string
	ExpectedRevision  int64
	Row               ProfileRow
	CorrelationDigest string
}

// ProfileLocalWriter is the bound canonical profile writer seam (the
// original M04 writer in production). Nil means no writer is bound:
// pull stops truthfully and spends nothing.
type ProfileLocalWriter interface {
	ApplyLocalProfile(ctx context.Context, tx *sql.Tx, w ProfileLocalWrite) error
}

// ProfileRemoteWrite is one physical remote send through the bound
// sender. Row carries the whole desired profile.
type ProfileRemoteWrite struct {
	InstanceID        string
	SourceID          string
	ProfileKey        string
	Name              string
	Row               ProfileRow
	DesiredDigest     string
	BaselineDigest    string
	CorrelationDigest string
}

// ProfileRemoteSender is the bound remote profile writer seam. Nil
// means no sender is bound: push stops truthfully, sends nothing,
// spends nothing.
type ProfileRemoteSender interface {
	SendProfile(ctx context.Context, w ProfileRemoteWrite) error
}

type profilesWritersKey struct{}

type profilesWriters struct {
	local  ProfileLocalWriter
	remote ProfileRemoteSender
}

// WithProfilesWriters binds the canonical profile writers for one
// request.
func WithProfilesWriters(ctx context.Context, local ProfileLocalWriter, remote ProfileRemoteSender) context.Context {
	return context.WithValue(ctx, profilesWritersKey{}, profilesWriters{local: local, remote: remote})
}

func profileLocalWriter(ctx context.Context) ProfileLocalWriter {
	if w, ok := ctx.Value(profilesWritersKey{}).(profilesWriters); ok {
		return w.local
	}
	return nil
}

func profileRemoteSender(ctx context.Context) ProfileRemoteSender {
	if w, ok := ctx.Value(profilesWritersKey{}).(profilesWriters); ok {
		return w.remote
	}
	return nil
}

// ProfilesPreviewInput previews profile reconcile for one instance.
type ProfilesPreviewInput struct {
	InstanceID       string   `json:"instanceId"`
	Mode             string   `json:"mode"`
	ProfileSourceIDs []string `json:"profileSourceIds,omitempty"`
}

// ProfilesPreview is a sealed first preview. It writes no canonical row.
type ProfilesPreview struct {
	ID             string              `json:"id"`
	Revision       string              `json:"revision"`
	InstanceID     string              `json:"instanceId"`
	Mode           string              `json:"mode"`
	SnapshotDigest string              `json:"snapshotDigest"`
	Diffs          []ProfilesFieldDiff `json:"diffs"`
	ExpiresAt      string              `json:"expiresAt"`
	Complete       bool                `json:"complete"`
}

// ProfilesDecision is one explicit owner choice for one profile diff.
type ProfilesDecision struct {
	SourceID string `json:"sourceId"`
	Choice   string `json:"choice"` // keep_local|keep_remote|skip
}

// ProfilesExecuteInput executes one sealed preview with explicit
// decisions.
type ProfilesExecuteInput struct {
	RequestID               string             `json:"requestId"`
	PreviewID               string             `json:"previewId"`
	ExpectedPreviewRevision string             `json:"expectedPreviewRevision"`
	Mode                    string             `json:"mode"`
	ProfileSourceIDs        []string           `json:"profileSourceIds,omitempty"`
	Decisions               []ProfilesDecision `json:"decisions,omitempty"`
	instanceID              string
}

// ProfilesFieldOutcome is the per-profile durable outcome of one
// execution.
type ProfilesFieldOutcome struct {
	SourceID   string `json:"sourceId"`
	Name       string `json:"name"`
	ProfileKey string `json:"profileKey"`
	Action     string `json:"action"`
	Outcome    string `json:"outcome"` // applied|rejected|unknown|blocked|conflict|skipped|retained|stopped
	Reason     string `json:"reason,omitempty"`
}

// ProfilesOperation is the execution result over one sealed preview.
type ProfilesOperation struct {
	ID       string                 `json:"id"`
	Revision string                 `json:"revision"`
	State    string                 `json:"state"` // complete|review
	Applied  int                    `json:"applied"`
	Total    int                    `json:"total"`
	Outcomes []ProfilesFieldOutcome `json:"outcomes"`
}

type rawProfileQuality struct {
	Name string `json:"name"`
}

type rawRemoteProfileItem struct {
	Quality           *rawProfileQuality `json:"quality"`
	Allowed           *bool              `json:"allowed"`
	AverageScore      *int32             `json:"averageCustomFormatsScore"`
	CustomFormatScore *int32             `json:"customFormatScore"`
}

type rawRemoteProfile struct {
	ID                    *int64                 `json:"id"`
	Name                  string                 `json:"name"`
	Cutoff                string                 `json:"cutoff"`
	UpgradeAllowed        *bool                  `json:"upgradeAllowed"`
	MinFormatScore        *int32                 `json:"minFormatScore"`
	UpgradeUntilQualityID *int64                 `json:"upgradeUntilQualityId"`
	Items                 []rawRemoteProfileItem `json:"items"`
}

// translateRemoteProfile converts one decoded remote profile to
// canonical shape, recording every field the canonical writer cannot
// store as an unsupported reason instead of dropping it.
func translateRemoteProfile(raw rawRemoteProfile) (ProfileRow, error) {
	if raw.ID == nil || raw.Name == "" || len(raw.Name) > 128 || len(raw.Items) > 500 {
		return ProfileRow{}, ErrInvalid
	}
	row := ProfileRow{SourceID: strconv.FormatInt(*raw.ID, 10), Name: raw.Name, Cutoff: raw.Cutoff}
	add := func(code string) { row.Unsupported = appendUnique(row.Unsupported, code) }
	if raw.Cutoff == "" {
		add("cutoff_missing")
	} else if !canonicalProfileQuality(raw.Cutoff) {
		add("unsupported_quality")
	}
	if raw.UpgradeAllowed != nil && *raw.UpgradeAllowed {
		add("upgrade_allowed_unsupported")
	}
	if raw.MinFormatScore != nil && *raw.MinFormatScore != 0 {
		add("min_format_score_unsupported")
	}
	if raw.UpgradeUntilQualityID != nil && *raw.UpgradeUntilQualityID > 0 {
		add("upgrade_until_unsupported")
	}
	if len(raw.Items) == 0 {
		add("items_empty")
	}
	seenQ := map[string]bool{}
	cutoffInItems := false
	for _, it := range raw.Items {
		if it.Quality == nil || it.Quality.Name == "" {
			add("unsupported_quality")
			continue
		}
		q := it.Quality.Name
		if !canonicalProfileQuality(q) {
			add("unsupported_quality")
		}
		if seenQ[q] {
			add("duplicate_quality")
			continue
		}
		seenQ[q] = true
		if q == raw.Cutoff {
			cutoffInItems = true
		}
		var score int32
		if it.AverageScore != nil {
			score = *it.AverageScore
		}
		if it.CustomFormatScore != nil {
			score = *it.CustomFormatScore
		}
		if score != 0 {
			add("score_unsupported")
		}
		allowed := false
		if it.Allowed == nil {
			add("allowed_missing")
		} else {
			allowed = *it.Allowed
		}
		row.Items = append(row.Items, ProfileItemRow{Quality: q, Allowed: allowed, CustomFormatScore: score})
	}
	if raw.Cutoff != "" && canonicalProfileQuality(raw.Cutoff) && !cutoffInItems {
		add("cutoff_not_in_items")
	}
	return row, nil
}

func (s *Service) profilesLocalState(ctx context.Context, nameToSourceID map[string]string) ([]ProfileLocalRow, error) {
	var local []ProfileLocalRow
	err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		profiles, err := profile.List(ctx, tx)
		if err != nil {
			return err
		}
		for _, p := range profiles {
			row := ProfileRow{
				Name: p.Name, Cutoff: p.Cutoff, SizeMinMiB: p.SizeMinMiB, SizeMaxMiB: p.SizeMaxMiB,
			}
			for _, it := range p.Items {
				row.Items = append(row.Items, ProfileItemRow{Quality: it.Quality, Allowed: it.Allowed, CustomFormatScore: it.CustomFormatScore})
			}
			id, ok := nameToSourceID[p.Name]
			if !ok {
				id = "local:" + p.Name
			}
			row.SourceID = id
			local = append(local, ProfileLocalRow{SourceID: id, Name: p.Name, Row: row, Revision: p.Revision})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(local, func(i, j int) bool { return local[i].SourceID < local[j].SourceID })
	return local, nil
}

func profilesJoinMap(groups ...[]ProfileRow) map[string]string {
	joinMap := map[string]string{}
	ambiguous := map[string]bool{}
	for _, rows := range groups {
		for _, r := range rows {
			if prev, ok := joinMap[r.Name]; ok && prev != r.SourceID {
				ambiguous[r.Name] = true
			} else {
				joinMap[r.Name] = r.SourceID
			}
		}
	}
	for name := range ambiguous {
		delete(joinMap, name)
	}
	return joinMap
}

func (s *Service) profilesSnapshotRows(ctx context.Context, tx *sql.Tx, snapshotID int64) ([]ProfileRow, error) {
	var rows []ProfileRow
	var after int64 = -1
	for {
		items, err := storedb.New(tx).ListInteropSnapshotItems(ctx, storedb.ListInteropSnapshotItemsParams{
			SnapshotID: snapshotID, Ordinal: after, Limit: 500,
		})
		if err != nil {
			return nil, err
		}
		if len(items) == 0 {
			return rows, nil
		}
		for _, it := range items {
			var row ProfileRow
			if err := json.Unmarshal([]byte(it.TypedObservation), &row); err != nil || it.SourceID == "" || row.SourceID != it.SourceID {
				return nil, ErrInvalid
			}
			rows = append(rows, row)
			after = it.Ordinal
		}
	}
}

func (s *Service) profilesBaseline(ctx context.Context, tx *sql.Tx, instanceID string) ([]ProfileRow, error) {
	snap, err := storedb.New(tx).GetActiveInteropSnapshot(ctx, storedb.GetActiveInteropSnapshotParams{
		InstanceID: instanceID, GroupCode: profilesGroup,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return s.profilesSnapshotRows(ctx, tx, snap.ID)
}

func profilesDiffDigest(instanceID, mode string, selected []string, snapDigest string, diffs []ProfilesFieldDiff) string {
	sel := append([]string{}, selected...)
	sort.Strings(sel)
	raw, _ := json.Marshal(struct {
		Instance string              `json:"instance"`
		Mode     string              `json:"mode"`
		Selected []string            `json:"selected"`
		Snapshot string              `json:"snapshot"`
		Diffs    []ProfilesFieldDiff `json:"diffs"`
	}{Instance: instanceID, Mode: mode, Selected: sel, Snapshot: snapDigest, Diffs: diffs})
	return digestOf(raw)
}

// InteropPreviewProfilesSync fetches the complete remote profile list
// GET-only, seals it as a profiles snapshot and returns the exact
// first-preview diff for the selected mode and profile scope. A failed
// or partial read refuses and preserves the last-good active snapshot.
func (s *Service) InteropPreviewProfilesSync(ctx context.Context, actor auth.Actor, in ProfilesPreviewInput) (ProfilesPreview, error) {
	if s.DB == nil || s.Secrets == nil {
		return ProfilesPreview{}, ErrUnavailable
	}
	mode, err := membershipMode(in.Mode)
	if err != nil || in.InstanceID == "" || len(in.ProfileSourceIDs) > 500 {
		return ProfilesPreview{}, ErrInvalid
	}
	rec, err := s.findConnection(ctx, in.InstanceID)
	if err != nil {
		return ProfilesPreview{}, err
	}
	if rec.State != "supported" || rec.Profile == nil {
		return ProfilesPreview{}, ErrUnsupported
	}
	prof := *rec.Profile
	var apiKeyFn func(context.Context) ([]byte, error)
	if rec.SecretID > 0 {
		id, purpose := rec.SecretID, fmt.Sprintf("interop-connection/%d", rec.SnapshotID)
		apiKeyFn = func(context.Context) ([]byte, error) { return s.openCredential(id, purpose) }
	}
	ot := &outbound.Target{ID: rec.InstanceID, Origin: outbound.Origin{Scheme: rec.Scheme, Host: rec.Host, Port: rec.Port}, Private: true}
	f := s.fetcher(rec.URL, ot, apiKeyFn)
	if f == nil {
		return ProfilesPreview{}, ErrUnavailable
	}
	body, err := readSource(ctx, f, "/api/v3/qualityprofile")
	if err != nil {
		return ProfilesPreview{}, err
	}
	var rawProfiles []rawRemoteProfile
	if err := decodeSource(body, &rawProfiles); err != nil || len(rawProfiles) > MaxRecords {
		return ProfilesPreview{}, ErrInvalid
	}
	remoteRows := make([]ProfileRow, 0, len(rawProfiles))
	for _, raw := range rawProfiles {
		row, terr := translateRemoteProfile(raw)
		if terr != nil {
			return ProfilesPreview{}, terr
		}
		remoteRows = append(remoteRows, row)
	}
	// A name claimed by two source ids cannot join locally; mark both
	// unsupported instead of guessing one.
	nameCount := map[string]int{}
	nameSource := map[string]string{}
	for _, r := range remoteRows {
		nameCount[r.Name]++
		nameSource[r.Name] = r.SourceID
	}
	for i := range remoteRows {
		if nameCount[remoteRows[i].Name] > 1 {
			remoteRows[i].Unsupported = appendUnique(remoteRows[i].Unsupported, "ambiguous_name")
		}
	}
	_ = nameSource
	snap, err := BuildProfilesSnapshot(in.InstanceID, remoteRows, true)
	if err != nil {
		return ProfilesPreview{}, err
	}
	var baseline []ProfileRow
	if err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		var berr error
		baseline, berr = s.profilesBaseline(ctx, tx, in.InstanceID)
		return berr
	}); err != nil {
		return ProfilesPreview{}, err
	}
	joinMap := profilesJoinMap(snap.Rows, baseline)
	localRows, err := s.profilesLocalState(ctx, joinMap)
	if err != nil {
		return ProfilesPreview{}, err
	}
	diffs, err := PlanProfiles(in.InstanceID, mode, in.ProfileSourceIDs, baseline, localRows, snap.Rows)
	if err != nil {
		return ProfilesPreview{}, err
	}
	reportDigest := profilesDiffDigest(in.InstanceID, mode, in.ProfileSourceIDs, snap.Digest, diffs)
	now := s.now().UTC()
	subject := digestOf([]byte(fmt.Sprintf("%#v", actor)))
	out := ProfilesPreview{
		InstanceID: in.InstanceID, Mode: mode, SnapshotDigest: snap.Digest,
		Diffs: diffs, Complete: true,
		ExpiresAt: now.Add(15 * time.Minute).Format(time.RFC3339),
	}
	err = s.DB.Write(ctx, func(tx *sql.Tx) error {
		if err := s.authorize(ctx, tx, auth.RightLibraryManage); err != nil {
			return err
		}
		q := storedb.New(tx)
		var snapRevision int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(revision), 0) + 1 FROM interop_snapshot WHERE instance_id = ? AND group_code = ?`, in.InstanceID, profilesGroup).Scan(&snapRevision); err != nil {
			return err
		}
		encoded, _ := json.Marshal(snap.Rows)
		snapRow, err := q.InsertInteropSnapshot(ctx, storedb.InsertInteropSnapshotParams{
			Revision: snapRevision, InstanceID: in.InstanceID, GroupCode: profilesGroup,
			ProfileID:       sql.NullString{String: prof.ID, Valid: true},
			ProfileRevision: sql.NullInt64{Int64: int64(prof.AppMajor), Valid: true},
			ScopeDigest:     snap.Digest, ContentDigest: snap.Digest, ObservedAt: now.Unix(),
			Completeness: "complete", State: "staging", RowCount: int64(len(snap.Rows)),
			EncodedBytes:      int64(len(encoded)),
			OriginOperationID: sql.NullInt64{}, OriginBaselineDigest: sql.NullString{},
			OriginSide: "remote",
		})
		if err != nil {
			return err
		}
		evidenceDigest := digestOf([]byte(rec.InstanceID + "|" + prof.ID + "|" + prof.AppBuild))
		for i, row := range snap.Rows {
			raw, _ := json.Marshal(row)
			if err := q.InsertInteropSnapshotItem(ctx, storedb.InsertInteropSnapshotItemParams{
				SnapshotID: snapRow.ID, Ordinal: int64(i), EntityKind: "quality_profiles",
				SourceID: row.SourceID, IdentityDigest: digestOf([]byte(in.InstanceID + "|quality_profiles|" + row.SourceID)),
				TypedObservation: string(raw), ObservationDigest: digestOf(raw),
			}); err != nil {
				return err
			}
			if _, err := q.FindInteropEntityBySource(ctx, storedb.FindInteropEntityBySourceParams{
				InstanceID: in.InstanceID, EntityKind: "quality_profiles", SourceID: row.SourceID,
			}); err != nil {
				if _, ierr := q.InsertInteropEntity(ctx, storedb.InsertInteropEntityParams{
					Revision: 1, InstanceID: in.InstanceID, EntityKind: "quality_profiles",
					SourceID:           row.SourceID,
					IdentityDigest:     digestOf([]byte(in.InstanceID + "|quality_profiles|" + row.SourceID)),
					CanonicalNamespace: sql.NullString{}, CanonicalID: sql.NullString{},
					SourceIncarnationDigest: sql.NullString{String: evidenceDigest, Valid: true},
					Disposition:             "review", ProfileID: sql.NullString{String: prof.ID, Valid: true},
					ProfileRevision: sql.NullInt64{Int64: int64(prof.AppMajor), Valid: true},
					EvidenceDigest:  evidenceDigest,
				}); ierr != nil {
					return ierr
				}
			}
		}
		preview, err := q.InsertInteropPreview(ctx, storedb.InsertInteropPreviewParams{
			Revision: 1, SubjectDigest: subject, Kind: "sync", InstanceID: in.InstanceID,
			SnapshotID:  sql.NullInt64{Int64: snapRow.ID, Valid: true},
			SelectionID: sql.NullInt64{}, SelectionRevision: sql.NullInt64{}, SelectionDigest: sql.NullString{},
			SourceDigest: snap.Digest, TargetFenceID: "installation", TargetFenceRevision: 0,
			TargetFenceDigest: digestOf([]byte("installation")), ConfigRevision: 0,
			ReportDigest: reportDigest, ExpiresAt: now.Add(15 * time.Minute).Unix(), State: "draft",
		})
		if err != nil {
			return err
		}
		if _, err := q.SealInteropSnapshot(ctx, storedb.SealInteropSnapshotParams{
			ContentDigest: snap.Digest, RowCount: int64(len(snap.Rows)),
			EncodedBytes: int64(len(encoded)), ID: snapRow.ID, Revision: snapRevision,
		}); err != nil {
			return err
		}
		if _, err := q.SealInteropPreview(ctx, storedb.SealInteropPreviewParams{ID: preview.ID, Revision: 1}); err != nil {
			return err
		}
		out.ID = strconv.FormatInt(preview.ID, 10)
		out.Revision = "2"
		return nil
	})
	if err != nil {
		return ProfilesPreview{}, err
	}
	return out, nil
}

func profilesFieldID(d ProfilesFieldDiff) string { return "profile:" + d.SourceID }

func (s *Service) profilesEntity(ctx context.Context, tx *sql.Tx, instanceID, sourceID string) (storedb.InteropEntity, error) {
	q := storedb.New(tx)
	entity, err := q.FindInteropEntityBySource(ctx, storedb.FindInteropEntityBySourceParams{
		InstanceID: instanceID, EntityKind: "quality_profiles", SourceID: sourceID,
	})
	if err == nil {
		return entity, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return storedb.InteropEntity{}, err
	}
	return q.InsertInteropEntity(ctx, storedb.InsertInteropEntityParams{
		Revision: 1, InstanceID: instanceID, EntityKind: "quality_profiles",
		SourceID: sourceID, IdentityDigest: digestOf([]byte(instanceID + "|quality_profiles|" + sourceID)),
		CanonicalNamespace: sql.NullString{}, CanonicalID: sql.NullString{},
		SourceIncarnationDigest: sql.NullString{}, Disposition: "review",
		ProfileID: sql.NullString{}, ProfileRevision: sql.NullInt64{},
		EvidenceDigest: digestOf([]byte(sourceID)),
	})
}

func (s *Service) profilesBaselineRow(ctx context.Context, tx *sql.Tx, instanceID string, entityID int64, fieldID, fb string, opID int64, d ProfilesFieldDiff, desired ProfileRow) (int64, error) {
	q := storedb.New(tx)
	var foundID int64
	berr := tx.QueryRowContext(ctx, `SELECT id FROM interop_field_baseline WHERE instance_id = ? AND group_code = ? AND entity_id = ? AND field_id = ? AND accepted_baseline_digest = ?`,
		instanceID, profilesGroup, entityID, fieldID, fb).Scan(&foundID)
	if berr == nil {
		return foundID, nil
	}
	if !errors.Is(berr, sql.ErrNoRows) {
		return 0, berr
	}
	desiredRaw, _ := json.Marshal(desired)
	bl, ierr := q.InsertInteropFieldBaseline(ctx, storedb.InsertInteropFieldBaselineParams{
		Revision: 1, InstanceID: instanceID, GroupCode: profilesGroup,
		EntityID: entityID, FieldID: fieldID, AcceptedBaselineDigest: fb,
		BaselineValue: sql.NullString{String: string(desiredRaw), Valid: true},
		LocalRevision: d.LocalRevision, RemoteDigest: sql.NullString{String: profileDigest(desired), Valid: true},
		State: "known", ManagedScopeID: sql.NullInt64{}, AcceptedByOperationID: opID,
	})
	if ierr != nil {
		return 0, ierr
	}
	return bl.ID, nil
}

type profilesReserve struct {
	opID         int64
	baselineID   int64
	sendID       int64
	auditID1     int64
	itemRevision int64
	correlation  string
	replayed     string
}

// applyProfilesPull performs the whole pull in one transaction:
// reserve, canonical whole-profile save, terminal audit. Any failure
// rolls back every row including the policy save. A pull audit is a
// single applied transition (seq 1) by the audit trigger rules.
func (s *Service) applyProfilesPull(ctx context.Context, actor auth.Actor, subject string, in ProfilesExecuteInput, previewID int64, d ProfilesFieldDiff, desired ProfileRow, local ProfileLocalRow, nowUnix int64) (string, string) {
	writer := profileLocalWriter(ctx)
	fieldID := profilesFieldID(d)
	desiredDigest := profileDigest(desired)
	fb := digestOf([]byte(fmt.Sprintf("%s|%s|%s|%s", d.SourceID, fieldID, valStr(d.Baseline), desiredDigest)))
	correlation := digestOf([]byte(fmt.Sprintf("%s|%s|%s|%s|%s", in.RequestID, d.SourceID, fieldID, fb, desiredDigest)))
	reqKey := digestOf([]byte(in.RequestID + "|" + d.SourceID + "|" + fieldID))[:32]
	payloadD := digestOf([]byte(correlation))
	replayed := ""
	var writerErr error
	err := s.DB.Write(ctx, func(tx *sql.Tx) error {
		if err := s.authorize(ctx, tx, auth.RightLibraryManage); err != nil {
			return err
		}
		q := storedb.New(tx)
		if existing, ferr := q.FindInteropOperationRequest(ctx, storedb.FindInteropOperationRequestParams{
			SubjectDigest: subject, Kind: "sync", ResourceNamespace: "profiles_sync",
			ResourceID: in.instanceID, RequestID: reqKey,
		}); ferr == nil {
			if existing.PayloadDigest != payloadD {
				return ErrConflict
			}
			if existing.State == "complete" {
				replayed = "applied"
			} else {
				replayed = "unknown"
			}
			return nil
		}
		entity, ferr := s.profilesEntity(ctx, tx, in.instanceID, d.SourceID)
		if ferr != nil {
			return ferr
		}
		op, oerr := q.InsertInteropOperation(ctx, storedb.InsertInteropOperationParams{
			Revision: 1, SubjectDigest: subject, Kind: "sync", RequestID: reqKey,
			PayloadDigest: payloadD, ResourceNamespace: "profiles_sync",
			ResourceID: in.instanceID, ExecutionID: sql.NullInt64{},
			PreviewID:   sql.NullInt64{Int64: previewID, Valid: true},
			SelectionID: sql.NullInt64{}, SelectionRevision: sql.NullInt64{}, SelectionDigest: sql.NullString{},
			InstanceID: sql.NullString{String: in.instanceID, Valid: true},
			Direction:  sql.NullString{String: "remote_to_local", Valid: true},
			FromOwner:  sql.NullString{}, ToOwner: sql.NullString{},
			State: "reserved", Checkpoint: sql.NullString{}, Applied: 0, Total: 1,
			Reason: sql.NullString{}, CreatedAt: nowUnix, UpdatedAt: nowUnix,
		})
		if oerr != nil {
			return oerr
		}
		baselineID, berr := s.profilesBaselineRow(ctx, tx, in.instanceID, entity.ID, fieldID, fb, op.ID, d, desired)
		if berr != nil {
			return berr
		}
		ordinal := int64(0)
		if err := q.InsertInteropOperationItem(ctx, storedb.InsertInteropOperationItemParams{
			OperationID: op.ID, Ordinal: ordinal,
			CanonicalItemNamespace: "profile", CanonicalItemID: d.ProfileKey,
			SelectedMembershipDigest: fb,
			ExpectedFenceID:          "profiles-sync", ExpectedFenceRevision: 0,
			ExpectedFenceDigest: digestOf([]byte("profiles-sync")),
			Outcome:             "pending", OwnerRef: sql.NullString{}, Revision: 1, Reason: sql.NullString{},
			SyncFieldBaselineID: sql.NullInt64{Int64: baselineID, Valid: true},
			SyncFieldID:         sql.NullString{String: fieldID, Valid: true},
			SyncDirection:       sql.NullString{String: "pull", Valid: true},
			AuditSequence:       0, AuditState: sql.NullString{}, LastAuditID: sql.NullInt64{},
		}); err != nil {
			return err
		}
		// Whole-profile save through the original writer, same tx.
		// Local size bounds pass through unchanged (retained).
		pass := desired
		pass.SizeMinMiB = local.Row.SizeMinMiB
		pass.SizeMaxMiB = local.Row.SizeMaxMiB
		writerErr = writer.ApplyLocalProfile(ctx, tx, ProfileLocalWrite{
			Name: local.Name, ExpectedRevision: local.Revision, Row: pass,
			CorrelationDigest: correlation,
		})
		if writerErr != nil {
			return writerErr
		}
		// Terminal pull audit in the same tx: if this insert fails the
		// whole transaction (including the save above) rolls back.
		event2 := digestOf([]byte(fmt.Sprintf("%d|0|1|%s|pull|applied", op.ID, correlation)))
		audit2, aerr := q.InsertInteropWriteAudit(ctx, storedb.InsertInteropWriteAuditParams{
			OperationID: op.ID, ItemOrdinal: ordinal, TransitionSequence: 1,
			PreviousSequence: sql.NullInt64{}, PreviousAuditID: sql.NullInt64{},
			SendID: sql.NullInt64{}, FieldBaselineID: baselineID, FieldID: fieldID, Direction: "pull",
			BeforeDigest: valStr(d.Baseline), DesiredDigest: desiredDigest,
			ObservedAfterDigest: sql.NullString{String: desiredDigest, Valid: true}, State: "applied",
			Reason: sql.NullString{}, At: nowUnix, EventDigest: event2,
		})
		if aerr != nil {
			return aerr
		}
		hn, herr := q.CASInteropItemAuditHead(ctx, storedb.CASInteropItemAuditHeadParams{
			AuditSequence: 1, AuditState: sql.NullString{String: "applied", Valid: true},
			LastAuditID: sql.NullInt64{Int64: audit2.ID, Valid: true},
			OperationID: op.ID, Ordinal: ordinal, Revision: 1, AuditSequence2: 0,
		})
		if herr != nil {
			return herr
		}
		if hn == 0 {
			return ErrConflict
		}
		if _, oerr := q.CASInteropOperation(ctx, storedb.CASInteropOperationParams{
			State: "complete", Checkpoint: sql.NullString{}, Applied: 1,
			Reason: sql.NullString{}, UpdatedAt: nowUnix, ID: op.ID, Revision: 1,
		}); oerr != nil {
			return oerr
		}
		return nil
	})
	if replayed != "" {
		return replayed, "replayed"
	}
	if writerErr != nil {
		var conflict *profile.RevisionConflict
		if errors.As(writerErr, &conflict) {
			return "blocked", "revision_conflict"
		}
		if errors.Is(writerErr, profile.ErrProfileInvalid) {
			return "rejected", "invalid_profile"
		}
		if errors.Is(writerErr, profile.ErrProfileNotFound) {
			return "blocked", "blocked_unmapped"
		}
		return "rejected", "local_rejected"
	}
	if err != nil {
		if errors.Is(err, ErrConflict) {
			return "blocked", "revision_conflict"
		}
		return "rejected", "audit_failed"
	}
	return "applied", ""
}

func valStr(v *string) string {
	if v == nil {
		return digestOf(nil)
	}
	return *v
}

// reserveProfilesPush reserves the send and its audit transition in
// one transaction. A prior send for the same field and accepted
// baseline (any request) replays instead of spending a second
// physical send.
func (s *Service) reserveProfilesPush(ctx context.Context, actor auth.Actor, subject string, in ProfilesExecuteInput, previewID int64, d ProfilesFieldDiff, desired ProfileRow, nowUnix int64) (profilesReserve, error) {
	var res profilesReserve
	fieldID := profilesFieldID(d)
	desiredDigest := profileDigest(desired)
	fb := digestOf([]byte(fmt.Sprintf("%s|%s|%s|%s", d.SourceID, fieldID, valStr(d.Baseline), desiredDigest)))
	correlation := digestOf([]byte(fmt.Sprintf("%s|%s|%s|%s|%s", in.RequestID, d.SourceID, fieldID, fb, desiredDigest)))
	res.correlation = correlation
	reqKey := digestOf([]byte(in.RequestID + "|" + d.SourceID + "|" + fieldID))[:32]
	payloadD := digestOf([]byte(correlation))
	err := s.DB.Write(ctx, func(tx *sql.Tx) error {
		if err := s.authorize(ctx, tx, auth.RightLibraryManage); err != nil {
			return err
		}
		q := storedb.New(tx)
		if existing, ferr := q.FindInteropOperationRequest(ctx, storedb.FindInteropOperationRequestParams{
			SubjectDigest: subject, Kind: "sync", ResourceNamespace: "profiles_sync",
			ResourceID: in.instanceID, RequestID: reqKey,
		}); ferr == nil {
			if existing.PayloadDigest != payloadD {
				return ErrConflict
			}
			if existing.State == "complete" {
				res.replayed = "applied"
			} else {
				res.replayed = "unknown"
			}
			res.opID = existing.ID
			return nil
		}
		// Manager bound: one physical send per field/baseline.
		var priorState string
		perr := tx.QueryRowContext(ctx, `SELECT s.state FROM interop_send s WHERE s.effect_kind = 'profiles_sync' AND s.baseline_digest = ? AND s.target_source_id = ? AND s.target_instance_id = ? ORDER BY s.id LIMIT 1`,
			fb, d.SourceID, in.instanceID).Scan(&priorState)
		if perr == nil {
			if priorState == "applied" {
				res.replayed = "applied"
			} else {
				res.replayed = "unknown"
			}
			return nil
		} else if !errors.Is(perr, sql.ErrNoRows) {
			return perr
		}
		entity, ferr := s.profilesEntity(ctx, tx, in.instanceID, d.SourceID)
		if ferr != nil {
			return ferr
		}
		op, oerr := q.InsertInteropOperation(ctx, storedb.InsertInteropOperationParams{
			Revision: 1, SubjectDigest: subject, Kind: "sync", RequestID: reqKey,
			PayloadDigest: payloadD, ResourceNamespace: "profiles_sync",
			ResourceID: in.instanceID, ExecutionID: sql.NullInt64{},
			PreviewID:   sql.NullInt64{Int64: previewID, Valid: true},
			SelectionID: sql.NullInt64{}, SelectionRevision: sql.NullInt64{}, SelectionDigest: sql.NullString{},
			InstanceID: sql.NullString{String: in.instanceID, Valid: true},
			Direction:  sql.NullString{String: "local_to_remote", Valid: true},
			FromOwner:  sql.NullString{}, ToOwner: sql.NullString{},
			State: "reserved", Checkpoint: sql.NullString{}, Applied: 0, Total: 1,
			Reason: sql.NullString{}, CreatedAt: nowUnix, UpdatedAt: nowUnix,
		})
		if oerr != nil {
			return oerr
		}
		res.opID = op.ID
		baselineID, berr := s.profilesBaselineRow(ctx, tx, in.instanceID, entity.ID, fieldID, fb, op.ID, d, desired)
		if berr != nil {
			return berr
		}
		res.baselineID = baselineID
		ordinal := int64(0)
		if err := q.InsertInteropOperationItem(ctx, storedb.InsertInteropOperationItemParams{
			OperationID: op.ID, Ordinal: ordinal,
			CanonicalItemNamespace: "profile", CanonicalItemID: d.ProfileKey,
			SelectedMembershipDigest: fb,
			ExpectedFenceID:          "profiles-sync", ExpectedFenceRevision: 0,
			ExpectedFenceDigest: digestOf([]byte("profiles-sync")),
			Outcome:             "pending", OwnerRef: sql.NullString{}, Revision: 1, Reason: sql.NullString{},
			SyncFieldBaselineID: sql.NullInt64{Int64: baselineID, Valid: true},
			SyncFieldID:         sql.NullString{String: fieldID, Valid: true},
			SyncDirection:       sql.NullString{String: "push", Valid: true},
			AuditSequence:       0, AuditState: sql.NullString{}, LastAuditID: sql.NullInt64{},
		}); err != nil {
			return err
		}
		send, serr := q.ReserveInteropSend(ctx, storedb.ReserveInteropSendParams{
			OperationID: op.ID, ItemOrdinal: ordinal, EffectOrdinal: 0,
			EffectKind: "profiles_sync", TargetInstanceID: in.instanceID,
			TargetSourceID: sql.NullString{String: d.SourceID, Valid: true},
			RequestDigest:  payloadD, CorrelationDigest: correlation,
			AuthorityID: subject, BaselineDigest: sql.NullString{String: fb, Valid: true},
			State: "reserved", ReservedAt: nowUnix,
			SentAt: sql.NullInt64{}, ObservedAt: sql.NullInt64{},
			ResultDigest: sql.NullString{}, Reason: sql.NullString{},
		})
		if serr != nil {
			return serr
		}
		res.sendID = send.ID
		eventDigest := digestOf([]byte(fmt.Sprintf("%d|0|1|%s|reserved|push", op.ID, correlation)))
		audit, aerr := q.InsertInteropWriteAudit(ctx, storedb.InsertInteropWriteAuditParams{
			OperationID: op.ID, ItemOrdinal: ordinal, TransitionSequence: 1,
			PreviousSequence: sql.NullInt64{}, PreviousAuditID: sql.NullInt64{},
			SendID: sql.NullInt64{Int64: send.ID, Valid: true}, FieldBaselineID: baselineID, FieldID: fieldID, Direction: "push",
			BeforeDigest: valStr(d.Baseline), DesiredDigest: desiredDigest,
			ObservedAfterDigest: sql.NullString{}, State: "reserved",
			Reason: sql.NullString{}, At: nowUnix, EventDigest: eventDigest,
		})
		if aerr != nil {
			return aerr
		}
		res.auditID1 = audit.ID
		hn, herr := q.CASInteropItemAuditHead(ctx, storedb.CASInteropItemAuditHeadParams{
			AuditSequence: 1, AuditState: sql.NullString{String: "reserved", Valid: true},
			LastAuditID: sql.NullInt64{Int64: audit.ID, Valid: true},
			OperationID: op.ID, Ordinal: ordinal, Revision: 1, AuditSequence2: 0,
		})
		if herr != nil || hn == 0 {
			if herr != nil {
				return herr
			}
			return ErrConflict
		}
		res.itemRevision = 2
		return nil
	})
	return res, err
}

func (s *Service) finishProfilesPush(ctx context.Context, actor auth.Actor, res profilesReserve, d ProfilesFieldDiff, desired ProfileRow, outcome string, nowUnix int64) error {
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		if err := s.authorize(ctx, tx, auth.RightLibraryManage); err != nil {
			return err
		}
		q := storedb.New(tx)
		n, cerr := q.CASInteropSend(ctx, storedb.CASInteropSendParams{
			State: outcome, SentAt: sql.NullInt64{Int64: nowUnix, Valid: true},
			ObservedAt:   sql.NullInt64{Int64: nowUnix, Valid: true},
			ResultDigest: sql.NullString{String: digestOf([]byte(outcome + "|" + res.correlation)), Valid: true},
			Reason:       sql.NullString{}, ID: res.sendID, State2: "reserved",
		})
		if cerr != nil {
			return cerr
		}
		if n == 0 {
			return ErrConflict
		}
		desiredDigest := profileDigest(desired)
		eventDigest := digestOf([]byte(fmt.Sprintf("%d|0|2|%s|push|%s", res.opID, res.correlation, outcome)))
		observed := sql.NullString{}
		if outcome == "applied" {
			observed = sql.NullString{String: desiredDigest, Valid: true}
		}
		audit2, aerr := q.InsertInteropWriteAudit(ctx, storedb.InsertInteropWriteAuditParams{
			OperationID: res.opID, ItemOrdinal: 0, TransitionSequence: 2,
			PreviousSequence: sql.NullInt64{Int64: 1, Valid: true}, PreviousAuditID: sql.NullInt64{Int64: res.auditID1, Valid: true},
			SendID:          sql.NullInt64{Int64: res.sendID, Valid: res.sendID > 0},
			FieldBaselineID: res.baselineID, FieldID: profilesFieldID(d), Direction: "push",
			BeforeDigest: valStr(d.Baseline), DesiredDigest: desiredDigest,
			ObservedAfterDigest: observed, State: outcome,
			Reason: sql.NullString{}, At: nowUnix, EventDigest: eventDigest,
		})
		if aerr != nil {
			return aerr
		}
		hn, herr := q.CASInteropItemAuditHead(ctx, storedb.CASInteropItemAuditHeadParams{
			AuditSequence: 2, AuditState: sql.NullString{String: outcome, Valid: true},
			LastAuditID: sql.NullInt64{Int64: audit2.ID, Valid: true}, OperationID: res.opID, Ordinal: 0,
			Revision: res.itemRevision, AuditSequence2: 1,
		})
		if herr != nil {
			return herr
		}
		if hn == 0 {
			return ErrConflict
		}
		opState, applied := "complete", int64(1)
		if outcome != "applied" {
			opState, applied = "review", int64(0)
		}
		if _, oerr := q.CASInteropOperation(ctx, storedb.CASInteropOperationParams{
			State: opState, Checkpoint: sql.NullString{}, Applied: applied,
			Reason: sql.NullString{}, UpdatedAt: nowUnix, ID: res.opID, Revision: 1,
		}); oerr != nil {
			return oerr
		}
		return nil
	})
}

// InteropExecuteProfilesSync executes one sealed preview. Current
// local profiles and the sealed snapshot are re-planned and the diff
// digest recomputed: any drift or scope change since the preview
// refuses as stale. Profiles progress independently; a failed pull
// rolls back only its own profile and audit rows.
func (s *Service) InteropExecuteProfilesSync(ctx context.Context, actor auth.Actor, in ProfilesExecuteInput) (ProfilesOperation, error) {
	if s.DB == nil {
		return ProfilesOperation{}, ErrUnavailable
	}
	mode, err := membershipMode(in.Mode)
	if err != nil || !validRequestID(in.RequestID) || len(in.Decisions) > 500 || len(in.ProfileSourceIDs) > 500 {
		return ProfilesOperation{}, ErrInvalid
	}
	previewID, err := parsePositive(in.PreviewID)
	if err != nil {
		return ProfilesOperation{}, ErrInvalid
	}
	previewRev, err := strconv.ParseInt(in.ExpectedPreviewRevision, 10, 64)
	if err != nil || previewRev <= 0 {
		return ProfilesOperation{}, ErrInvalid
	}
	now := s.now().UTC()
	subject := digestOf([]byte(fmt.Sprintf("%#v", actor)))

	var preview storedb.InteropPreview
	var remoteRows, baselineRows []ProfileRow
	err = s.DB.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		pv, perr := q.GetInteropPreview(ctx, previewID)
		if perr != nil {
			if errors.Is(perr, sql.ErrNoRows) {
				return ErrNotFound
			}
			return perr
		}
		preview = pv
		if pv.Kind != "sync" || pv.State != "sealed" || pv.Revision != previewRev || !pv.SnapshotID.Valid {
			return ErrConflict
		}
		if pv.ExpiresAt <= now.Unix() {
			return ErrConflict
		}
		var rerr error
		remoteRows, rerr = s.profilesSnapshotRows(ctx, tx, pv.SnapshotID.Int64)
		if rerr != nil {
			return rerr
		}
		baselineRows, rerr = s.profilesBaseline(ctx, tx, pv.InstanceID)
		return rerr
	})
	if err != nil {
		return ProfilesOperation{}, err
	}
	in.instanceID = preview.InstanceID
	joinMap := profilesJoinMap(remoteRows, baselineRows)
	localRows, err := s.profilesLocalState(ctx, joinMap)
	if err != nil {
		return ProfilesOperation{}, err
	}
	snap, err := BuildProfilesSnapshot(preview.InstanceID, remoteRows, true)
	if err != nil {
		return ProfilesOperation{}, err
	}
	diffs, err := PlanProfiles(preview.InstanceID, mode, in.ProfileSourceIDs, baselineRows, localRows, remoteRows)
	if err != nil {
		return ProfilesOperation{}, err
	}
	if profilesDiffDigest(preview.InstanceID, mode, in.ProfileSourceIDs, snap.Digest, diffs) != preview.ReportDigest {
		return ProfilesOperation{}, ErrConflict
	}
	remoteBy := map[string]ProfileRow{}
	for _, r := range remoteRows {
		remoteBy[r.SourceID] = r
	}
	localBy := map[string]ProfileLocalRow{}
	for _, r := range localRows {
		localBy[r.SourceID] = r
	}

	decisionBy := map[string]string{}
	for _, dec := range in.Decisions {
		if dec.SourceID == "" {
			return ProfilesOperation{}, ErrInvalid
		}
		decisionBy[dec.SourceID] = dec.Choice
	}

	out := ProfilesOperation{ID: in.PreviewID, Revision: "1", State: "complete"}
	blockers := 0
	for _, d := range diffs {
		if d.Change == "unchanged" {
			continue
		}
		outcome := ProfilesFieldOutcome{SourceID: d.SourceID, Name: d.Name, ProfileKey: d.ProfileKey, Action: d.Action}
		choice := decisionBy[d.SourceID]
		action := d.Action
		switch choice {
		case "keep_remote":
			action = "pull"
		case "keep_local":
			action = "push"
		case "skip":
			action = "none"
		case "":
		default:
			outcome.Outcome = "blocked"
			outcome.Reason = "invalid_decision"
			blockers++
			out.Outcomes = append(out.Outcomes, outcome)
			continue
		}
		outcome.Action = action
		switch action {
		case "none", "skip_mode":
			outcome.Outcome = "skipped"
		case "none_retained":
			outcome.Outcome = "retained"
			outcome.Reason = "unmanaged"
		case "conflict":
			outcome.Outcome = "conflict"
			outcome.Reason = "both_changed"
			blockers++
		case "blocked_unmapped":
			outcome.Outcome = "blocked"
			outcome.Reason = "blocked_unmapped"
			blockers++
		case "blocked_unsupported":
			outcome.Outcome = "blocked"
			if len(d.Unsupported) > 0 {
				outcome.Reason = d.Unsupported[0]
			} else {
				outcome.Reason = "unsupported_profile"
			}
			blockers++
		default:
			o, reason := s.applyProfilesField(ctx, actor, subject, in, previewID, d, action, remoteBy, localBy, now.Unix())
			outcome.Outcome = o
			outcome.Reason = reason
			if o != "applied" {
				blockers++
			}
		}
		out.Outcomes = append(out.Outcomes, outcome)
	}
	out.Total = len(out.Outcomes)
	for _, o := range out.Outcomes {
		if o.Outcome == "applied" {
			out.Applied++
		}
	}
	if blockers > 0 {
		out.State = "review"
		return out, nil
	}
	if err := s.DB.Write(ctx, func(tx *sql.Tx) error {
		if err := s.authorize(ctx, tx, auth.RightLibraryManage); err != nil {
			return err
		}
		q := storedb.New(tx)
		if _, err := q.AcceptInteropPreview(ctx, storedb.AcceptInteropPreviewParams{ID: previewID, Revision: previewRev}); err != nil {
			return err
		}
		var snapRev int64
		if err := tx.QueryRowContext(ctx, `SELECT revision FROM interop_snapshot WHERE id = ?`, preview.SnapshotID.Int64).Scan(&snapRev); err != nil {
			return err
		}
		return q.ActivateInteropSnapshot(ctx, storedb.ActivateInteropSnapshotParams{
			InstanceID: preview.InstanceID, GroupCode: profilesGroup,
			SnapshotID: preview.SnapshotID.Int64, SnapshotRevision: snapRev, ScopeDigest: snap.Digest,
		})
	}); err != nil {
		return ProfilesOperation{}, err
	}
	return out, nil
}

func (s *Service) applyProfilesField(ctx context.Context, actor auth.Actor, subject string, in ProfilesExecuteInput, previewID int64, d ProfilesFieldDiff, direction string, remoteBy map[string]ProfileRow, localBy map[string]ProfileLocalRow, nowUnix int64) (string, string) {
	local, lok := localBy[d.SourceID]
	if direction == "pull" {
		if profileLocalWriter(ctx) == nil {
			return "stopped", "no_local_writer"
		}
		desired, rok := remoteBy[d.SourceID]
		if !rok || !lok {
			return "blocked", "blocked_unmapped"
		}
		if len(desired.Unsupported) > 0 {
			return "blocked", desired.Unsupported[0]
		}
		return s.applyProfilesPull(ctx, actor, subject, in, previewID, d, desired, local, nowUnix)
	}
	// push
	if profileRemoteSender(ctx) == nil {
		return "stopped", "no_remote_sender"
	}
	if !lok {
		return "blocked", "blocked_unmapped"
	}
	desired := local.Row
	res, err := s.reserveProfilesPush(ctx, actor, subject, in, previewID, d, desired, nowUnix)
	if err != nil {
		if errors.Is(err, ErrConflict) {
			return "blocked", "revision_conflict"
		}
		return "rejected", "reserve_failed"
	}
	if res.replayed != "" {
		return res.replayed, "replayed"
	}
	desiredDigest := profileDigest(desired)
	fb := digestOf([]byte(fmt.Sprintf("%s|%s|%s|%s", d.SourceID, profilesFieldID(d), valStr(d.Baseline), desiredDigest)))
	sendErr := profileRemoteSender(ctx).SendProfile(ctx, ProfileRemoteWrite{
		InstanceID: in.instanceID, SourceID: d.SourceID, ProfileKey: d.ProfileKey,
		Name: d.Name, Row: desired,
		DesiredDigest:     desiredDigest,
		BaselineDigest:    fb,
		CorrelationDigest: res.correlation,
	})
	outcome := "applied"
	if sendErr != nil {
		outcome = "unknown"
	}
	if ferr := s.finishProfilesPush(ctx, actor, res, d, desired, outcome, nowUnix); ferr != nil {
		return "unknown", "finish_failed"
	}
	if outcome == "applied" {
		return outcome, ""
	}
	return outcome, "send_unknown"
}
