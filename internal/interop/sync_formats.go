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
	"unicode/utf8"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// Complete custom-format reconcile in four modes over one complete
// remote snapshot. The unit is the whole format: every condition body
// (all eleven kinds), Required/Negate, grouping order and
// includeWhenRenaming survive typed snapshot, diff and merge; nothing
// is narrowed to the regex-only evaluator shape. Pull saves only
// through the bound canonical writer (the original M04 format writer)
// in the same transaction as its reserve and audit rows; push writes
// only through the bound remote sender, reserved and audited before
// the single physical send. A nil writer or sender stops the effect
// truthfully with zero sends and nothing spent. No canonical format
// store or writer is built yet (configuration-adoption SLICE-010 /
// M04 SLICE-005 unbuilt), so production binds neither seam: preview
// shows every condition faithfully and pull/push stop. Condition
// kinds the canonical evaluator cannot yet evaluate (every kind
// except ReleaseTitle, which the regex evaluator in internal/parse
// evaluates) mark the format unsupported explicitly; an unsupported
// format is never saved with a defaulted, dropped or emptied
// condition. Identity is the source format id; the name only joins a
// local canonical format to that id. No media file is ever touched.

const formatsGroup = "custom_formats"

const maxFormatRows = 5000

// Canonical condition kinds. Each is distinct: historical quality is
// not QualityModifier, and no kind aliases another.
var formatConditionKinds = map[string]bool{
	"ReleaseTitle": true, "Edition": true, "Language": true,
	"IndexerFlag": true, "Source": true, "Resolution": true,
	"QualityModifier": true, "Size": true, "ReleaseGroup": true,
	"ReleaseType": true, "Year": true,
}

func formatPatternKind(kind string) bool {
	switch kind {
	case "ReleaseTitle", "Edition", "ReleaseGroup":
		return true
	}
	return false
}

func formatValueKind(kind string) bool {
	switch kind {
	case "Language", "IndexerFlag", "Source", "Resolution", "QualityModifier", "ReleaseType":
		return true
	}
	return false
}

// FormatConditionRow is one complete condition in canonical shape.
// Pattern carries the regex bodies (ReleaseTitle, Edition,
// ReleaseGroup); Values carries the dictionary bodies (Language,
// IndexerFlag, Source, Resolution, QualityModifier, ReleaseType);
// Min/Max carry inclusive numeric bounds (Year) and exact Size
// bounds. An absent body the kind needs is recorded as an
// unsupported reason on the format, never silently filled.
type FormatConditionRow struct {
	ID       string   `json:"id,omitempty"`
	Name     string   `json:"name"`
	Kind     string   `json:"kind"`
	Required bool     `json:"required"`
	Negate   bool     `json:"negate"`
	Pattern  string   `json:"pattern,omitempty"`
	Values   []string `json:"values,omitempty"`
	Min      *int64   `json:"min,omitempty"`
	Max      *int64   `json:"max,omitempty"`
}

// FormatRow is one complete custom format in canonical shape.
type FormatRow struct {
	SourceID            string               `json:"sourceId"`
	Name                string               `json:"name"`
	IncludeWhenRenaming bool                 `json:"includeWhenRenaming"`
	Conditions          []FormatConditionRow `json:"conditions"`
	Unsupported         []string             `json:"unsupported,omitempty"`
}

// formatDigest digests the synced content of one format: rename flag,
// every ordered condition body with Required/Negate, plus unsupported
// markers. Mutating any one of those changes the digest.
func formatDigest(r FormatRow) string {
	raw, _ := json.Marshal(struct {
		IncludeWhenRenaming bool                 `json:"includeWhenRenaming"`
		Conditions          []FormatConditionRow `json:"conditions"`
		Unsupported         []string             `json:"unsupported,omitempty"`
	}{r.IncludeWhenRenaming, r.Conditions, r.Unsupported})
	return digestOf(raw)
}

// BuildFormatsSnapshot validates and digests a complete format set.
// A non-complete set, a duplicate source id or an over-bound set is
// refused: partial input never activates as an empty format set.
// Hard canonical bounds (1..32 conditions per format, pattern at
// most 8192 UTF-8 bytes) refuse with ErrInvalid; semantic oddities
// are unsupported reasons recorded on the row instead.
func BuildFormatsSnapshot(instanceID string, rows []FormatRow, complete bool) (FormatsSnapshot, error) {
	if instanceID == "" || len(instanceID) > 128 || !complete || len(rows) > maxFormatRows {
		return FormatsSnapshot{}, ErrInvalid
	}
	sorted := make([]FormatRow, len(rows))
	copy(sorted, rows)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].SourceID < sorted[j].SourceID })
	var b strings.Builder
	seen := map[string]bool{}
	for _, r := range sorted {
		if r.SourceID == "" || len(r.SourceID) > 128 || r.Name == "" || len(r.Name) > 128 || len(r.Conditions) > 32 || seen[r.SourceID] {
			return FormatsSnapshot{}, ErrInvalid
		}
		seen[r.SourceID] = true
		for _, c := range r.Conditions {
			if len(c.Name) > 128 || len(c.Kind) > 64 || len(c.Pattern) > 8192 || !utf8.ValidString(c.Pattern) || len(c.Values) > 1000 {
				return FormatsSnapshot{}, ErrInvalid
			}
			for _, v := range c.Values {
				if len(v) > 256 || !utf8.ValidString(v) {
					return FormatsSnapshot{}, ErrInvalid
				}
			}
		}
		b.WriteString(formatDigest(r))
		b.WriteByte('\n')
	}
	return FormatsSnapshot{InstanceID: instanceID, Rows: sorted, Digest: digestOf([]byte(b.String())), Complete: true}, nil
}

// FormatsSnapshot is a sorted, digested complete format set.
type FormatsSnapshot struct {
	InstanceID string
	Rows       []FormatRow
	Digest     string
	Complete   bool
}

// FormatLocalRow is the current canonical format joined to a remote
// source id, or to the "local:<name>" unmanaged sentinel.
type FormatLocalRow struct {
	SourceID string
	Name     string
	Row      FormatRow
	Revision int64
}

// FormatsFieldChange is one structural field difference between the
// local and remote whole format, for exact preview inspection.
type FormatsFieldChange struct {
	Field  string `json:"field"`
	Local  string `json:"local,omitempty"`
	Remote string `json:"remote,omitempty"`
}

// FormatsFieldDiff is one planned whole-format change with its mode
// action. Baseline/Local/Remote are content digests; nil is unknown
// (absent on that side), never a known-empty format.
type FormatsFieldDiff struct {
	SourceID      string               `json:"sourceId"`
	Name          string               `json:"name"`
	FormatKey     string               `json:"formatKey"`
	Baseline      *string              `json:"baseline"`
	Local         *string              `json:"local"`
	Remote        *string              `json:"remote"`
	Change        string               `json:"change"` // unchanged|remote_only|local_only|both_changed|unmanaged|unmapped
	Action        string               `json:"action"` // none|pull|push|conflict|blocked_unmapped|blocked_unsupported|none_retained|skip_mode
	Mapped        bool                 `json:"mapped"`
	Unmanaged     bool                 `json:"unmanaged"`
	LocalRevision int64                `json:"localRevision,omitempty"`
	Unsupported   []string             `json:"unsupported,omitempty"`
	Fields        []FormatsFieldChange `json:"fields,omitempty"`
	Conditions    []FormatConditionRow `json:"conditions,omitempty"`
}

func formatConditionSummary(c FormatConditionRow) string {
	parts := []string{"kind=" + c.Kind}
	if c.Required {
		parts = append(parts, "required")
	}
	if c.Negate {
		parts = append(parts, "negate")
	}
	switch {
	case formatPatternKind(c.Kind):
		parts = append(parts, "pattern="+c.Pattern)
	case formatValueKind(c.Kind):
		parts = append(parts, "values="+strings.Join(c.Values, ","))
	case c.Kind == "Year" || c.Kind == "Size":
		lo, hi := "any", "any"
		if c.Min != nil {
			lo = strconv.FormatInt(*c.Min, 10)
		}
		if c.Max != nil {
			hi = strconv.FormatInt(*c.Max, 10)
		}
		parts = append(parts, "min="+lo, "max="+hi)
	default:
		parts = append(parts, "pattern="+c.Pattern, "values="+strings.Join(c.Values, ","))
	}
	return strings.Join(parts, " ")
}

func formatFieldChanges(local, remote FormatRow) []FormatsFieldChange {
	var out []FormatsFieldChange
	if local.IncludeWhenRenaming != remote.IncludeWhenRenaming {
		out = append(out, FormatsFieldChange{
			Field:  "includeWhenRenaming",
			Local:  strconv.FormatBool(local.IncludeWhenRenaming),
			Remote: strconv.FormatBool(remote.IncludeWhenRenaming),
		})
	}
	if len(local.Conditions) != len(remote.Conditions) {
		out = append(out, FormatsFieldChange{
			Field: "conditions.count",
			Local: strconv.Itoa(len(local.Conditions)), Remote: strconv.Itoa(len(remote.Conditions)),
		})
	}
	n := len(local.Conditions)
	if len(remote.Conditions) > n {
		n = len(remote.Conditions)
	}
	for i := range n {
		var l, r FormatConditionRow
		ls, rs := "absent", "absent"
		if i < len(local.Conditions) {
			l = local.Conditions[i]
			ls = formatConditionSummary(l)
		}
		if i < len(remote.Conditions) {
			r = remote.Conditions[i]
			rs = formatConditionSummary(r)
		}
		if ls != rs || l.ID != r.ID || l.Name != r.Name {
			field := "conditions." + strconv.Itoa(i)
			if r.ID != "" {
				field = "conditions." + r.ID
			} else if l.ID != "" {
				field = "conditions." + l.ID
			}
			out = append(out, FormatsFieldChange{Field: field, Local: ls, Remote: rs})
		}
	}
	return out
}

// PlanFormats computes per-format diffs for the selected mode and
// format scope (empty selected means every discovered format). The
// first sync adopts the local row as baseline, so only remote
// movement shows. An unmapped remote format blocks pull (the
// canonical writer cannot create formats); a remote deletion of a
// baselined format is blocked_unsupported because the writer cannot
// delete one. It performs no I/O and writes nothing.
func PlanFormats(instanceID, mode string, selected []string, baseline []FormatRow, local []FormatLocalRow, remote []FormatRow) ([]FormatsFieldDiff, error) {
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
	baseBy := map[string]FormatRow{}
	for _, r := range baseline {
		baseBy[r.SourceID] = r
	}
	remoteBy := map[string]FormatRow{}
	for _, r := range remote {
		remoteBy[r.SourceID] = r
	}
	localBy := map[string]FormatLocalRow{}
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

	digestPtr := func(row FormatRow, ok bool) *string {
		if !ok {
			return nil
		}
		d := formatDigest(row)
		return &d
	}
	diffs := make([]FormatsFieldDiff, 0, len(sortedKeys))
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
		d := FormatsFieldDiff{
			SourceID: id, Name: name, FormatKey: instanceID + "|format|" + id,
			Mapped: lOK && !strings.HasPrefix(id, "local:"), Unmanaged: unmanaged,
			Conditions: rRow.Conditions,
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
			// First sync for this format: local is the baseline.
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
			d.Fields = formatFieldChanges(lRow.Row, rRow)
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

// FormatLocalWrite is one whole-format canonical apply through the
// bound writer, inside the caller's transaction. ExpectedRevision is
// the format revision the preview planned against (CAS).
type FormatLocalWrite struct {
	Name              string
	ExpectedRevision  int64
	Row               FormatRow
	CorrelationDigest string
}

// FormatLocalWriter is the bound canonical format writer seam (the
// original M04 format writer once built). Nil means no writer is
// bound: pull stops truthfully and spends nothing.
type FormatLocalWriter interface {
	ApplyLocalFormat(ctx context.Context, tx *sql.Tx, w FormatLocalWrite) error
}

// FormatRemoteWrite is one physical remote send through the bound
// sender. Row carries the whole desired format.
type FormatRemoteWrite struct {
	InstanceID        string
	SourceID          string
	FormatKey         string
	Name              string
	Row               FormatRow
	DesiredDigest     string
	BaselineDigest    string
	CorrelationDigest string
}

// FormatRemoteSender is the bound remote format writer seam. Nil
// means no sender is bound: push stops truthfully, sends nothing,
// spends nothing.
type FormatRemoteSender interface {
	SendFormat(ctx context.Context, w FormatRemoteWrite) error
}

type formatsWritersKey struct{}

type formatsWriters struct {
	local  FormatLocalWriter
	remote FormatRemoteSender
}

// WithFormatsWriters binds the canonical format writers for one
// request.
func WithFormatsWriters(ctx context.Context, local FormatLocalWriter, remote FormatRemoteSender) context.Context {
	return context.WithValue(ctx, formatsWritersKey{}, formatsWriters{local: local, remote: remote})
}

func formatLocalWriter(ctx context.Context) FormatLocalWriter {
	if w, ok := ctx.Value(formatsWritersKey{}).(formatsWriters); ok {
		return w.local
	}
	return nil
}

func formatRemoteSender(ctx context.Context) FormatRemoteSender {
	if w, ok := ctx.Value(formatsWritersKey{}).(formatsWriters); ok {
		return w.remote
	}
	return nil
}

// FormatsPreviewInput previews format reconcile for one instance.
type FormatsPreviewInput struct {
	InstanceID      string   `json:"instanceId"`
	Mode            string   `json:"mode"`
	FormatSourceIDs []string `json:"formatSourceIds,omitempty"`
}

// FormatsPreview is a sealed first preview. It writes no canonical row.
type FormatsPreview struct {
	ID             string             `json:"id"`
	Revision       string             `json:"revision"`
	InstanceID     string             `json:"instanceId"`
	Mode           string             `json:"mode"`
	SnapshotDigest string             `json:"snapshotDigest"`
	Diffs          []FormatsFieldDiff `json:"diffs"`
	ExpiresAt      string             `json:"expiresAt"`
	Complete       bool               `json:"complete"`
}

// FormatsDecision is one explicit owner choice for one format diff.
type FormatsDecision struct {
	SourceID string `json:"sourceId"`
	Choice   string `json:"choice"` // keep_local|keep_remote|skip
}

// FormatsExecuteInput executes one sealed preview with explicit
// decisions.
type FormatsExecuteInput struct {
	RequestID               string            `json:"requestId"`
	PreviewID               string            `json:"previewId"`
	ExpectedPreviewRevision string            `json:"expectedPreviewRevision"`
	Mode                    string            `json:"mode"`
	FormatSourceIDs         []string          `json:"formatSourceIds,omitempty"`
	Decisions               []FormatsDecision `json:"decisions,omitempty"`
	instanceID              string
}

// FormatsFieldOutcome is the per-format durable outcome of one
// execution.
type FormatsFieldOutcome struct {
	SourceID  string `json:"sourceId"`
	Name      string `json:"name"`
	FormatKey string `json:"formatKey"`
	Action    string `json:"action"`
	Outcome   string `json:"outcome"` // applied|rejected|unknown|blocked|conflict|skipped|retained|stopped
	Reason    string `json:"reason,omitempty"`
}

// FormatsOperation is the execution result over one sealed preview.
type FormatsOperation struct {
	ID       string                `json:"id"`
	Revision string                `json:"revision"`
	State    string                `json:"state"` // complete|review
	Applied  int                   `json:"applied"`
	Total    int                   `json:"total"`
	Outcomes []FormatsFieldOutcome `json:"outcomes"`
}

type rawRemoteFormatCondition struct {
	ID       *int64   `json:"id"`
	Name     string   `json:"name"`
	Type     string   `json:"type"`
	Required *bool    `json:"required"`
	Negate   *bool    `json:"negate"`
	Pattern  string   `json:"pattern"`
	Values   []string `json:"values"`
	Min      *int64   `json:"min"`
	Max      *int64   `json:"max"`
}

type rawRemoteFormat struct {
	ID                  *int64                     `json:"id"`
	Name                string                     `json:"name"`
	IncludeWhenRenaming *bool                      `json:"includeWhenRenaming"`
	Specifications      []rawRemoteFormatCondition `json:"specifications"`
	Conditions          []rawRemoteFormatCondition `json:"conditions"`
}

// translateRemoteFormat converts one decoded remote format to
// canonical shape, recording every condition the canonical
// evaluator/writer cannot yet honor as an unsupported reason
// instead of dropping, defaulting or emptying it. Unknown kinds
// survive verbatim as explicit unsupported, never as false.
func translateRemoteFormat(raw rawRemoteFormat) (FormatRow, error) {
	if raw.ID == nil || raw.Name == "" || len(raw.Name) > 128 {
		return FormatRow{}, ErrInvalid
	}
	conds := raw.Specifications
	if conds == nil {
		conds = raw.Conditions
	}
	if len(conds) > 32 {
		return FormatRow{}, ErrInvalid
	}
	row := FormatRow{SourceID: strconv.FormatInt(*raw.ID, 10), Name: raw.Name}
	add := func(code string) { row.Unsupported = appendUnique(row.Unsupported, code) }
	if raw.IncludeWhenRenaming != nil {
		row.IncludeWhenRenaming = *raw.IncludeWhenRenaming
	}
	if len(conds) == 0 {
		add("conditions_empty")
	}
	seenIDs := map[string]bool{}
	evaluatorUnbuilt := false
	for _, rc := range conds {
		kind := rc.Type
		if kind == "" {
			kind = rc.Name
		}
		c := FormatConditionRow{
			Name: rc.Name, Kind: kind, Pattern: rc.Pattern,
			Values: rc.Values, Min: rc.Min, Max: rc.Max,
		}
		if rc.ID != nil {
			c.ID = strconv.FormatInt(*rc.ID, 10)
			if seenIDs[c.ID] {
				add("duplicate_condition_id")
			}
			seenIDs[c.ID] = true
		}
		if rc.Required == nil {
			add("required_missing")
		} else {
			c.Required = *rc.Required
		}
		if rc.Negate == nil {
			add("negate_missing")
		} else {
			c.Negate = *rc.Negate
		}
		switch {
		case !formatConditionKinds[kind]:
			add("unknown_condition_kind")
		case formatPatternKind(kind):
			if kind != "ReleaseTitle" {
				evaluatorUnbuilt = true
			}
			if rc.Pattern == "" {
				add("pattern_empty")
			}
		case formatValueKind(kind):
			evaluatorUnbuilt = true
			if len(rc.Values) == 0 {
				add("values_empty")
			}
		case kind == "Year" || kind == "Size":
			evaluatorUnbuilt = true
			if rc.Min == nil && rc.Max == nil {
				add("bounds_missing")
			} else if rc.Min != nil && rc.Max != nil && *rc.Min > *rc.Max {
				add("bounds_inverted")
			}
		}
		row.Conditions = append(row.Conditions, c)
	}
	if evaluatorUnbuilt {
		add("condition_evaluator_unbuilt")
	}
	return row, nil
}

// formatsLocalState is the current canonical format set. No canonical
// format store exists yet (the M04 format schema/writer is unbuilt),
// so the local side is honestly empty: remote formats plan as
// unmapped and pull is blocked, never invented from previews. Local
// rows appear here once that store lands, keyed by joinMap.
func (s *Service) formatsLocalState(ctx context.Context, nameToSourceID map[string]string) ([]FormatLocalRow, error) {
	_ = nameToSourceID
	return nil, nil
}

func formatsJoinMap(groups ...[]FormatRow) map[string]string {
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

func (s *Service) formatsSnapshotRows(ctx context.Context, tx *sql.Tx, snapshotID int64) ([]FormatRow, error) {
	var rows []FormatRow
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
			var row FormatRow
			if err := json.Unmarshal([]byte(it.TypedObservation), &row); err != nil || it.SourceID == "" || row.SourceID != it.SourceID {
				return nil, ErrInvalid
			}
			rows = append(rows, row)
			after = it.Ordinal
		}
	}
}

func (s *Service) formatsBaseline(ctx context.Context, tx *sql.Tx, instanceID string) ([]FormatRow, error) {
	snap, err := storedb.New(tx).GetActiveInteropSnapshot(ctx, storedb.GetActiveInteropSnapshotParams{
		InstanceID: instanceID, GroupCode: formatsGroup,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return s.formatsSnapshotRows(ctx, tx, snap.ID)
}

func formatsDiffDigest(instanceID, mode string, selected []string, snapDigest string, diffs []FormatsFieldDiff) string {
	sel := append([]string{}, selected...)
	sort.Strings(sel)
	raw, _ := json.Marshal(struct {
		Instance string             `json:"instance"`
		Mode     string             `json:"mode"`
		Selected []string           `json:"selected"`
		Snapshot string             `json:"snapshot"`
		Diffs    []FormatsFieldDiff `json:"diffs"`
	}{Instance: instanceID, Mode: mode, Selected: sel, Snapshot: snapDigest, Diffs: diffs})
	return digestOf(raw)
}

// InteropPreviewFormatsSync fetches the complete remote format list
// GET-only, seals it as a formats snapshot and returns the exact
// first-preview diff for the selected mode and format scope. A failed
// or partial read refuses and preserves the last-good active snapshot.
func (s *Service) InteropPreviewFormatsSync(ctx context.Context, actor auth.Actor, in FormatsPreviewInput) (FormatsPreview, error) {
	if s.DB == nil || s.Secrets == nil {
		return FormatsPreview{}, ErrUnavailable
	}
	mode, err := membershipMode(in.Mode)
	if err != nil || in.InstanceID == "" || len(in.FormatSourceIDs) > 500 {
		return FormatsPreview{}, ErrInvalid
	}
	rec, err := s.findConnection(ctx, in.InstanceID)
	if err != nil {
		return FormatsPreview{}, err
	}
	if rec.State != "supported" || rec.Profile == nil {
		return FormatsPreview{}, ErrUnsupported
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
		return FormatsPreview{}, ErrUnavailable
	}
	body, err := readSource(ctx, f, "/api/v3/customformat")
	if err != nil {
		return FormatsPreview{}, err
	}
	var rawFormats []rawRemoteFormat
	if err := decodeSource(body, &rawFormats); err != nil || len(rawFormats) > MaxRecords {
		return FormatsPreview{}, ErrInvalid
	}
	remoteRows := make([]FormatRow, 0, len(rawFormats))
	for _, raw := range rawFormats {
		row, terr := translateRemoteFormat(raw)
		if terr != nil {
			return FormatsPreview{}, terr
		}
		remoteRows = append(remoteRows, row)
	}
	nameCount := map[string]int{}
	for _, r := range remoteRows {
		nameCount[r.Name]++
	}
	for i := range remoteRows {
		if nameCount[remoteRows[i].Name] > 1 {
			remoteRows[i].Unsupported = appendUnique(remoteRows[i].Unsupported, "ambiguous_name")
		}
	}
	snap, err := BuildFormatsSnapshot(in.InstanceID, remoteRows, true)
	if err != nil {
		return FormatsPreview{}, err
	}
	var baseline []FormatRow
	if err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		var berr error
		baseline, berr = s.formatsBaseline(ctx, tx, in.InstanceID)
		return berr
	}); err != nil {
		return FormatsPreview{}, err
	}
	joinMap := formatsJoinMap(snap.Rows, baseline)
	localRows, err := s.formatsLocalState(ctx, joinMap)
	if err != nil {
		return FormatsPreview{}, err
	}
	diffs, err := PlanFormats(in.InstanceID, mode, in.FormatSourceIDs, baseline, localRows, snap.Rows)
	if err != nil {
		return FormatsPreview{}, err
	}
	reportDigest := formatsDiffDigest(in.InstanceID, mode, in.FormatSourceIDs, snap.Digest, diffs)
	now := s.now().UTC()
	subject := digestOf([]byte(fmt.Sprintf("%#v", actor)))
	out := FormatsPreview{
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
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(revision), 0) + 1 FROM interop_snapshot WHERE instance_id = ? AND group_code = ?`, in.InstanceID, formatsGroup).Scan(&snapRevision); err != nil {
			return err
		}
		encoded, _ := json.Marshal(snap.Rows)
		snapRow, err := q.InsertInteropSnapshot(ctx, storedb.InsertInteropSnapshotParams{
			Revision: snapRevision, InstanceID: in.InstanceID, GroupCode: formatsGroup,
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
				SnapshotID: snapRow.ID, Ordinal: int64(i), EntityKind: "custom_formats",
				SourceID: row.SourceID, IdentityDigest: digestOf([]byte(in.InstanceID + "|custom_formats|" + row.SourceID)),
				TypedObservation: string(raw), ObservationDigest: digestOf(raw),
			}); err != nil {
				return err
			}
			if _, err := q.FindInteropEntityBySource(ctx, storedb.FindInteropEntityBySourceParams{
				InstanceID: in.InstanceID, EntityKind: "custom_formats", SourceID: row.SourceID,
			}); err != nil {
				if _, ierr := q.InsertInteropEntity(ctx, storedb.InsertInteropEntityParams{
					Revision: 1, InstanceID: in.InstanceID, EntityKind: "custom_formats",
					SourceID:           row.SourceID,
					IdentityDigest:     digestOf([]byte(in.InstanceID + "|custom_formats|" + row.SourceID)),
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
		return FormatsPreview{}, err
	}
	return out, nil
}

func formatsFieldID(d FormatsFieldDiff) string { return "format:" + d.SourceID }

func (s *Service) formatsEntity(ctx context.Context, tx *sql.Tx, instanceID, sourceID string) (storedb.InteropEntity, error) {
	q := storedb.New(tx)
	entity, err := q.FindInteropEntityBySource(ctx, storedb.FindInteropEntityBySourceParams{
		InstanceID: instanceID, EntityKind: "custom_formats", SourceID: sourceID,
	})
	if err == nil {
		return entity, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return storedb.InteropEntity{}, err
	}
	return q.InsertInteropEntity(ctx, storedb.InsertInteropEntityParams{
		Revision: 1, InstanceID: instanceID, EntityKind: "custom_formats",
		SourceID: sourceID, IdentityDigest: digestOf([]byte(instanceID + "|custom_formats|" + sourceID)),
		CanonicalNamespace: sql.NullString{}, CanonicalID: sql.NullString{},
		SourceIncarnationDigest: sql.NullString{}, Disposition: "review",
		ProfileID: sql.NullString{}, ProfileRevision: sql.NullInt64{},
		EvidenceDigest: digestOf([]byte(sourceID)),
	})
}

func (s *Service) formatsBaselineRow(ctx context.Context, tx *sql.Tx, instanceID string, entityID int64, fieldID, fb string, opID int64, d FormatsFieldDiff, desired FormatRow) (int64, error) {
	q := storedb.New(tx)
	var foundID int64
	berr := tx.QueryRowContext(ctx, `SELECT id FROM interop_field_baseline WHERE instance_id = ? AND group_code = ? AND entity_id = ? AND field_id = ? AND accepted_baseline_digest = ?`,
		instanceID, formatsGroup, entityID, fieldID, fb).Scan(&foundID)
	if berr == nil {
		return foundID, nil
	}
	if !errors.Is(berr, sql.ErrNoRows) {
		return 0, berr
	}
	desiredRaw, _ := json.Marshal(desired)
	bl, ierr := q.InsertInteropFieldBaseline(ctx, storedb.InsertInteropFieldBaselineParams{
		Revision: 1, InstanceID: instanceID, GroupCode: formatsGroup,
		EntityID: entityID, FieldID: fieldID, AcceptedBaselineDigest: fb,
		BaselineValue: sql.NullString{String: string(desiredRaw), Valid: true},
		LocalRevision: d.LocalRevision, RemoteDigest: sql.NullString{String: formatDigest(desired), Valid: true},
		State: "known", ManagedScopeID: sql.NullInt64{}, AcceptedByOperationID: opID,
	})
	if ierr != nil {
		return 0, ierr
	}
	return bl.ID, nil
}

type formatsReserve struct {
	opID         int64
	baselineID   int64
	sendID       int64
	auditID1     int64
	itemRevision int64
	correlation  string
	replayed     string
}

// applyFormatsPull performs the whole pull in one transaction:
// reserve, canonical whole-format save, terminal audit. Any failure
// rolls back every row including the format save. A pull audit is a
// single applied transition (seq 1) by the audit trigger rules.
func (s *Service) applyFormatsPull(ctx context.Context, actor auth.Actor, subject string, in FormatsExecuteInput, previewID int64, d FormatsFieldDiff, desired FormatRow, local FormatLocalRow, nowUnix int64) (string, string) {
	writer := formatLocalWriter(ctx)
	fieldID := formatsFieldID(d)
	desiredDigest := formatDigest(desired)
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
			SubjectDigest: subject, Kind: "sync", ResourceNamespace: "formats_sync",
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
		entity, ferr := s.formatsEntity(ctx, tx, in.instanceID, d.SourceID)
		if ferr != nil {
			return ferr
		}
		op, oerr := q.InsertInteropOperation(ctx, storedb.InsertInteropOperationParams{
			Revision: 1, SubjectDigest: subject, Kind: "sync", RequestID: reqKey,
			PayloadDigest: payloadD, ResourceNamespace: "formats_sync",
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
		baselineID, berr := s.formatsBaselineRow(ctx, tx, in.instanceID, entity.ID, fieldID, fb, op.ID, d, desired)
		if berr != nil {
			return berr
		}
		ordinal := int64(0)
		if err := q.InsertInteropOperationItem(ctx, storedb.InsertInteropOperationItemParams{
			OperationID: op.ID, Ordinal: ordinal,
			CanonicalItemNamespace: "format", CanonicalItemID: d.FormatKey,
			SelectedMembershipDigest: fb,
			ExpectedFenceID:          "formats-sync", ExpectedFenceRevision: 0,
			ExpectedFenceDigest: digestOf([]byte("formats-sync")),
			Outcome:             "pending", OwnerRef: sql.NullString{}, Revision: 1, Reason: sql.NullString{},
			SyncFieldBaselineID: sql.NullInt64{Int64: baselineID, Valid: true},
			SyncFieldID:         sql.NullString{String: fieldID, Valid: true},
			SyncDirection:       sql.NullString{String: "pull", Valid: true},
			AuditSequence:       0, AuditState: sql.NullString{}, LastAuditID: sql.NullInt64{},
		}); err != nil {
			return err
		}
		writerErr = writer.ApplyLocalFormat(ctx, tx, FormatLocalWrite{
			Name: local.Name, ExpectedRevision: local.Revision, Row: desired,
			CorrelationDigest: correlation,
		})
		if writerErr != nil {
			return writerErr
		}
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
		if errors.Is(writerErr, ErrConflict) {
			return "blocked", "revision_conflict"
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

// reserveFormatsPush reserves the send and its audit transition in
// one transaction. A prior send for the same field and accepted
// baseline (any request) replays instead of spending a second
// physical send.
func (s *Service) reserveFormatsPush(ctx context.Context, actor auth.Actor, subject string, in FormatsExecuteInput, previewID int64, d FormatsFieldDiff, desired FormatRow, nowUnix int64) (formatsReserve, error) {
	var res formatsReserve
	fieldID := formatsFieldID(d)
	desiredDigest := formatDigest(desired)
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
			SubjectDigest: subject, Kind: "sync", ResourceNamespace: "formats_sync",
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
		var priorState string
		perr := tx.QueryRowContext(ctx, `SELECT s.state FROM interop_send s WHERE s.effect_kind = 'formats_sync' AND s.baseline_digest = ? AND s.target_source_id = ? AND s.target_instance_id = ? ORDER BY s.id LIMIT 1`,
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
		entity, ferr := s.formatsEntity(ctx, tx, in.instanceID, d.SourceID)
		if ferr != nil {
			return ferr
		}
		op, oerr := q.InsertInteropOperation(ctx, storedb.InsertInteropOperationParams{
			Revision: 1, SubjectDigest: subject, Kind: "sync", RequestID: reqKey,
			PayloadDigest: payloadD, ResourceNamespace: "formats_sync",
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
		baselineID, berr := s.formatsBaselineRow(ctx, tx, in.instanceID, entity.ID, fieldID, fb, op.ID, d, desired)
		if berr != nil {
			return berr
		}
		res.baselineID = baselineID
		ordinal := int64(0)
		if err := q.InsertInteropOperationItem(ctx, storedb.InsertInteropOperationItemParams{
			OperationID: op.ID, Ordinal: ordinal,
			CanonicalItemNamespace: "format", CanonicalItemID: d.FormatKey,
			SelectedMembershipDigest: fb,
			ExpectedFenceID:          "formats-sync", ExpectedFenceRevision: 0,
			ExpectedFenceDigest: digestOf([]byte("formats-sync")),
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
			EffectKind: "formats_sync", TargetInstanceID: in.instanceID,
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

func (s *Service) finishFormatsPush(ctx context.Context, actor auth.Actor, res formatsReserve, d FormatsFieldDiff, desired FormatRow, outcome string, nowUnix int64) error {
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
		desiredDigest := formatDigest(desired)
		eventDigest := digestOf([]byte(fmt.Sprintf("%d|0|2|%s|push|%s", res.opID, res.correlation, outcome)))
		observed := sql.NullString{}
		if outcome == "applied" {
			observed = sql.NullString{String: desiredDigest, Valid: true}
		}
		audit2, aerr := q.InsertInteropWriteAudit(ctx, storedb.InsertInteropWriteAuditParams{
			OperationID: res.opID, ItemOrdinal: 0, TransitionSequence: 2,
			PreviousSequence: sql.NullInt64{Int64: 1, Valid: true}, PreviousAuditID: sql.NullInt64{Int64: res.auditID1, Valid: true},
			SendID:          sql.NullInt64{Int64: res.sendID, Valid: res.sendID > 0},
			FieldBaselineID: res.baselineID, FieldID: formatsFieldID(d), Direction: "push",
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

// InteropExecuteFormatsSync executes one sealed preview. Current
// local formats and the sealed snapshot are re-planned and the diff
// digest recomputed: any drift or scope change since the preview
// refuses as stale. Formats progress independently; a failed pull
// rolls back only its own format and audit rows.
func (s *Service) InteropExecuteFormatsSync(ctx context.Context, actor auth.Actor, in FormatsExecuteInput) (FormatsOperation, error) {
	if s.DB == nil {
		return FormatsOperation{}, ErrUnavailable
	}
	mode, err := membershipMode(in.Mode)
	if err != nil || !validRequestID(in.RequestID) || len(in.Decisions) > 500 || len(in.FormatSourceIDs) > 500 {
		return FormatsOperation{}, ErrInvalid
	}
	previewID, err := parsePositive(in.PreviewID)
	if err != nil {
		return FormatsOperation{}, ErrInvalid
	}
	previewRev, err := strconv.ParseInt(in.ExpectedPreviewRevision, 10, 64)
	if err != nil || previewRev <= 0 {
		return FormatsOperation{}, ErrInvalid
	}
	now := s.now().UTC()
	subject := digestOf([]byte(fmt.Sprintf("%#v", actor)))

	var preview storedb.InteropPreview
	var remoteRows, baselineRows []FormatRow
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
		remoteRows, rerr = s.formatsSnapshotRows(ctx, tx, pv.SnapshotID.Int64)
		if rerr != nil {
			return rerr
		}
		baselineRows, rerr = s.formatsBaseline(ctx, tx, pv.InstanceID)
		return rerr
	})
	if err != nil {
		return FormatsOperation{}, err
	}
	in.instanceID = preview.InstanceID
	joinMap := formatsJoinMap(remoteRows, baselineRows)
	localRows, err := s.formatsLocalState(ctx, joinMap)
	if err != nil {
		return FormatsOperation{}, err
	}
	snap, err := BuildFormatsSnapshot(preview.InstanceID, remoteRows, true)
	if err != nil {
		return FormatsOperation{}, err
	}
	diffs, err := PlanFormats(preview.InstanceID, mode, in.FormatSourceIDs, baselineRows, localRows, remoteRows)
	if err != nil {
		return FormatsOperation{}, err
	}
	if formatsDiffDigest(preview.InstanceID, mode, in.FormatSourceIDs, snap.Digest, diffs) != preview.ReportDigest {
		return FormatsOperation{}, ErrConflict
	}
	remoteBy := map[string]FormatRow{}
	for _, r := range remoteRows {
		remoteBy[r.SourceID] = r
	}
	localBy := map[string]FormatLocalRow{}
	for _, r := range localRows {
		localBy[r.SourceID] = r
	}

	decisionBy := map[string]string{}
	for _, dec := range in.Decisions {
		if dec.SourceID == "" {
			return FormatsOperation{}, ErrInvalid
		}
		decisionBy[dec.SourceID] = dec.Choice
	}

	out := FormatsOperation{ID: in.PreviewID, Revision: "1", State: "complete"}
	blockers := 0
	for _, d := range diffs {
		if d.Change == "unchanged" {
			continue
		}
		outcome := FormatsFieldOutcome{SourceID: d.SourceID, Name: d.Name, FormatKey: d.FormatKey, Action: d.Action}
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
				outcome.Reason = "unsupported_format"
			}
			blockers++
		default:
			o, reason := s.applyFormatsField(ctx, actor, subject, in, previewID, d, action, remoteBy, localBy, now.Unix())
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
			InstanceID: preview.InstanceID, GroupCode: formatsGroup,
			SnapshotID: preview.SnapshotID.Int64, SnapshotRevision: snapRev, ScopeDigest: snap.Digest,
		})
	}); err != nil {
		return FormatsOperation{}, err
	}
	return out, nil
}

func (s *Service) applyFormatsField(ctx context.Context, actor auth.Actor, subject string, in FormatsExecuteInput, previewID int64, d FormatsFieldDiff, direction string, remoteBy map[string]FormatRow, localBy map[string]FormatLocalRow, nowUnix int64) (string, string) {
	local, lok := localBy[d.SourceID]
	if direction == "pull" {
		if formatLocalWriter(ctx) == nil {
			return "stopped", "no_local_writer"
		}
		desired, rok := remoteBy[d.SourceID]
		if !rok || !lok {
			return "blocked", "blocked_unmapped"
		}
		if len(desired.Unsupported) > 0 {
			return "blocked", desired.Unsupported[0]
		}
		return s.applyFormatsPull(ctx, actor, subject, in, previewID, d, desired, local, nowUnix)
	}
	if formatRemoteSender(ctx) == nil {
		return "stopped", "no_remote_sender"
	}
	if !lok {
		return "blocked", "blocked_unmapped"
	}
	desired := local.Row
	res, err := s.reserveFormatsPush(ctx, actor, subject, in, previewID, d, desired, nowUnix)
	if err != nil {
		if errors.Is(err, ErrConflict) {
			return "blocked", "revision_conflict"
		}
		return "rejected", "reserve_failed"
	}
	if res.replayed != "" {
		return res.replayed, "replayed"
	}
	desiredDigest := formatDigest(desired)
	fb := digestOf([]byte(fmt.Sprintf("%s|%s|%s|%s", d.SourceID, formatsFieldID(d), valStr(d.Baseline), desiredDigest)))
	sendErr := formatRemoteSender(ctx).SendFormat(ctx, FormatRemoteWrite{
		InstanceID: in.instanceID, SourceID: d.SourceID, FormatKey: d.FormatKey,
		Name: d.Name, Row: desired,
		DesiredDigest:     desiredDigest,
		BaselineDigest:    fb,
		CorrelationDigest: res.correlation,
	})
	outcome := "applied"
	if sendErr != nil {
		outcome = "unknown"
	}
	if ferr := s.finishFormatsPush(ctx, actor, res, d, desired, outcome, nowUnix); ferr != nil {
		return "unknown", "finish_failed"
	}
	if outcome == "applied" {
		return outcome, ""
	}
	return outcome, "send_unknown"
}
