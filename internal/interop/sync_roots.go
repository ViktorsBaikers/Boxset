package interop

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// Complete root-configuration reconcile in four modes over one
// complete remote snapshot. A root row is configuration only: the
// source path text (at most 4096 bytes, the source cap) plus its
// verified mapping onto one admitted local root (root id, relative
// path at most 1024 bytes, captured root revision). The source cap
// never widens the rooted PathRef capability: len>1024 relative
// paths, paths escaping their root, unmapped roots and unverified
// mappings are explicit unsupported reasons, never grants. The
// comparison key is never used for I/O and a path or name is never
// canonical identity: rows join only on source id. Pull saves only
// through the bound rooted configuration writer (configuration
// adoption SLICE-012) in the same transaction as its reserve and
// audit rows; push writes only through the bound remote sender.
// A nil writer or sender stops the effect truthfully with zero
// sends and nothing spent. No rooted configuration writer or
// canonical root-config store exists yet (paths.go unbuilt), so
// production binds neither seam: preview shows every field with
// its verified/unsupported status and pull/push stop. Remote
// deletion of a baselined root is blocked_unsupported: deletion
// here may only ever be soft and confirmed (config only), never a
// filesystem effect. No file is created, moved, renamed, chmodded,
// probed or deleted by anything in this file.

const rootsGroup = "roots"

const maxRootRows = 5000

// maxRootSourcePathBytes is the source path-text cap. It does not
// widen the 1024-byte rooted PathRef capability below.
const maxRootSourcePathBytes = 4096

// maxRootRelativeBytes is the rooted PathRef capability (the
// fileplace relative-path bound). Longer relative paths refuse.
const maxRootRelativeBytes = 1024

// RootRow is one complete root configuration in canonical shape:
// source path text plus its verified mapping onto one admitted
// local root. The digest covers every field, so a dropped mapping
// or flipped verified flag moves it.
type RootRow struct {
	SourceID     string   `json:"sourceId"`
	Name         string   `json:"name,omitempty"`
	Path         string   `json:"path"`
	RootID       string   `json:"rootId,omitempty"`
	RelativePath string   `json:"relativePath,omitempty"`
	RootRevision int64    `json:"rootRevision,omitempty"`
	Verified     bool     `json:"verified"`
	Host         string   `json:"host,omitempty"`
	Unsupported  []string `json:"unsupported,omitempty"`
}

// RootKey is the planner identity of one root: its source id.
func RootKey(r RootRow) string { return "root:" + r.SourceID }

func rootLabel(r RootRow) string {
	if r.Name != "" {
		return r.Name
	}
	return r.SourceID
}

func rootDigest(r RootRow) string {
	raw, _ := json.Marshal(struct {
		SourceID     string   `json:"sourceId"`
		Name         string   `json:"name,omitempty"`
		Path         string   `json:"path"`
		RootID       string   `json:"rootId,omitempty"`
		RelativePath string   `json:"relativePath,omitempty"`
		RootRevision int64    `json:"rootRevision,omitempty"`
		Verified     bool     `json:"verified"`
		Host         string   `json:"host,omitempty"`
		Unsupported  []string `json:"unsupported,omitempty"`
	}{r.SourceID, r.Name, r.Path, r.RootID, r.RelativePath, r.RootRevision, r.Verified, r.Host, r.Unsupported})
	return digestOf(raw)
}

// rootCapabilityIssues reports why one row's mapping cannot be
// used: unmapped, unverified, stale-revisionless or outside the
// admitted root capability. Empty means the rooted mapping is
// admissible for planning (the writer still rechecks currency).
func rootCapabilityIssues(r RootRow) []string {
	var out []string
	add := func(code string) { out = appendUnique(out, code) }
	if r.Path == "" {
		add("path_missing")
	}
	switch {
	case r.RootID == "":
		add("root_unmapped")
	case r.RootRevision <= 0:
		add("root_revision_missing")
	}
	if r.RootID != "" && !r.Verified {
		add("root_unverified")
	}
	rel := r.RelativePath
	switch {
	case rel == "" && r.RootID != "":
		add("relative_path_missing")
	case len(rel) > maxRootRelativeBytes:
		add("path_over_capability")
	case !relativeInsideRoot(rel):
		add("path_outside_root")
	}
	return out
}

// relativeInsideRoot reports whether rel is a clean slash relative
// path staying inside its root. The comparison happens on the
// slash form only; the bytes are never rewritten for I/O here.
func relativeInsideRoot(rel string) bool {
	if rel == "" || strings.Contains(rel, "\\") || strings.IndexByte(rel, 0) >= 0 {
		return false
	}
	if strings.HasPrefix(rel, "/") {
		return false
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return path.Clean(rel) == rel
}

// RootSnapshot is a sorted, digested complete root set.
type RootSnapshot struct {
	InstanceID string
	Rows       []RootRow
	Digest     string
	Complete   bool
}

// BuildRootSnapshot validates and digests a complete root set. A
// non-complete set, a duplicate source id or an over-bound set is
// refused: partial input never activates as an empty set. Hard
// bounds (source path at most 4096 bytes, ids/labels bounded,
// valid UTF-8) refuse with ErrInvalid; capability violations are
// unsupported reasons recorded on the row instead.
func BuildRootSnapshot(instanceID string, rows []RootRow, complete bool) (RootSnapshot, error) {
	if instanceID == "" || len(instanceID) > 128 || !complete || len(rows) > maxRootRows {
		return RootSnapshot{}, ErrInvalid
	}
	sorted := make([]RootRow, len(rows))
	copy(sorted, rows)
	sort.Slice(sorted, func(i, j int) bool { return RootKey(sorted[i]) < RootKey(sorted[j]) })
	var b strings.Builder
	seen := map[string]bool{}
	for _, r := range sorted {
		if r.SourceID == "" || len(r.SourceID) > 128 || len(r.Name) > 128 ||
			len(r.Path) == 0 || len(r.Path) > maxRootSourcePathBytes || !utf8.ValidString(r.Path) ||
			len(r.RootID) > 128 || len(r.RelativePath) > 4096 || r.RootRevision < 0 ||
			len(r.Host) > 255 || !utf8.ValidString(r.Host) || seen[RootKey(r)] {
			return RootSnapshot{}, ErrInvalid
		}
		seen[RootKey(r)] = true
		b.WriteString(rootDigest(r))
		b.WriteByte('\n')
	}
	return RootSnapshot{InstanceID: instanceID, Rows: sorted, Digest: digestOf([]byte(b.String())), Complete: true}, nil
}

// RootLocalRow is the current canonical root joined to a remote
// source id, or to the "local:<name>" unmanaged sentinel.
type RootLocalRow struct {
	Key      string
	SourceID string
	Name     string
	Row      RootRow
	Revision int64
}

// RootFieldChange is one structural field difference for preview.
type RootFieldChange struct {
	Field  string `json:"field"`
	Local  string `json:"local,omitempty"`
	Remote string `json:"remote,omitempty"`
}

// RootFieldDiff is one planned whole-root change with its mode
// action. Baseline/Local/Remote are content digests; nil is
// unknown (absent on that side), never a known-empty root.
type RootFieldDiff struct {
	SourceID      string            `json:"sourceId"`
	Name          string            `json:"name"`
	PolicyKey     string            `json:"policyKey"`
	Baseline      *string           `json:"baseline"`
	Local         *string           `json:"local"`
	Remote        *string           `json:"remote"`
	Change        string            `json:"change"` // unchanged|remote_only|local_only|both_changed|unmanaged|unmapped
	Action        string            `json:"action"` // none|pull|push|conflict|blocked_unmapped|blocked_unsupported|none_retained|skip_mode
	Mapped        bool              `json:"mapped"`
	Unmanaged     bool              `json:"unmanaged"`
	LocalRevision int64             `json:"localRevision,omitempty"`
	Unsupported   []string          `json:"unsupported,omitempty"`
	Fields        []RootFieldChange `json:"fields,omitempty"`
	Row           *RootRow          `json:"row,omitempty"`
}

func rootFieldChanges(local, remote RootRow) []RootFieldChange {
	var out []RootFieldChange
	add := func(field string, l, r string) {
		if l != r {
			out = append(out, RootFieldChange{Field: field, Local: l, Remote: r})
		}
	}
	b := strconv.FormatBool
	add("path", local.Path, remote.Path)
	add("rootId", local.RootID, remote.RootID)
	add("relativePath", local.RelativePath, remote.RelativePath)
	add("rootRevision", strconv.FormatInt(local.RootRevision, 10), strconv.FormatInt(remote.RootRevision, 10))
	add("verified", b(local.Verified), b(remote.Verified))
	add("host", local.Host, remote.Host)
	return out
}

// PlanRoots computes per-root diffs for the selected mode and
// root scope (empty selected means every discovered root). The
// first sync adopts the local row as baseline, so only remote
// movement shows. An unmapped remote root blocks pull; a remote
// deletion of a baselined root is blocked_unsupported (soft,
// confirmed config deletion only — never automatic, never a
// filesystem effect). Any capability issue on a mapped remote
// row blocks pull/conflict. It performs no I/O and writes nothing.
func PlanRoots(instanceID, mode string, selected []string, baseline []RootRow, local []RootLocalRow, remote []RootRow) ([]RootFieldDiff, error) {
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
	baseBy := map[string]RootRow{}
	for _, r := range baseline {
		baseBy[RootKey(r)] = r
	}
	remoteBy := map[string]RootRow{}
	for _, r := range remote {
		remoteBy[RootKey(r)] = r
	}
	localBy := map[string]RootLocalRow{}
	for _, r := range local {
		localBy[r.Key] = r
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

	digestPtr := func(row RootRow, ok bool) *string {
		if !ok {
			return nil
		}
		d := rootDigest(row)
		return &d
	}
	diffs := make([]RootFieldDiff, 0, len(sortedKeys))
	for _, id := range sortedKeys {
		if len(sel) > 0 && !sel[id] {
			continue
		}
		bRow, bOK := baseBy[id]
		rRow, rOK := remoteBy[id]
		lRow, lOK := localBy[id]
		unmanaged := lOK && !bOK && !rOK && strings.HasPrefix(id, "local:")
		name := ""
		if rOK {
			name = rootLabel(rRow)
		}
		if name == "" && bOK {
			name = rootLabel(bRow)
		}
		if name == "" && lOK {
			name = lRow.Name
		}
		if strings.HasPrefix(id, "local:") {
			name = strings.TrimPrefix(id, "local:")
		}
		d := RootFieldDiff{
			SourceID: id, Name: name, PolicyKey: instanceID + "|root|" + id,
			Mapped: lOK && !strings.HasPrefix(id, "local:"), Unmanaged: unmanaged,
		}
		if rOK {
			row := rRow
			d.Row = &row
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
		if rOK {
			d.Unsupported = append(d.Unsupported, rRow.Unsupported...)
			for _, code := range rootCapabilityIssues(rRow) {
				d.Unsupported = appendUnique(d.Unsupported, code)
			}
		}
		if d.Mapped && rOK {
			d.Fields = rootFieldChanges(lRow.Row, rRow)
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

// RootLocalWrite is one whole-root canonical apply through the
// bound rooted configuration writer, inside the caller's
// transaction. ExpectedRevision is the root-config revision the
// preview planned against (CAS); the writer rechecks the current
// root revision before applying.
type RootLocalWrite struct {
	Name              string
	ExpectedRevision  int64
	Row               RootRow
	CorrelationDigest string
}

// RootLocalWriter is the bound rooted configuration writer seam
// (configuration-adoption SLICE-012, unbuilt: no paths.go in the
// tree). Nil means no writer is bound: pull stops truthfully and
// spends nothing.
type RootLocalWriter interface {
	ApplyLocalRoot(ctx context.Context, tx *sql.Tx, w RootLocalWrite) error
}

// RootRemoteWrite is one physical remote send through the bound
// sender. Row carries the whole desired root configuration.
type RootRemoteWrite struct {
	InstanceID        string
	SourceID          string
	PolicyKey         string
	Name              string
	Row               RootRow
	DesiredDigest     string
	BaselineDigest    string
	CorrelationDigest string
}

// RootRemoteSender is the bound remote root-config sender seam.
// Nil means push stops truthfully and spends nothing.
type RootRemoteSender interface {
	SendRoot(ctx context.Context, w RootRemoteWrite) error
}

type rootWritersKey struct{}

type rootWriters struct {
	local  RootLocalWriter
	remote RootRemoteSender
}

// WithRootWriters binds the rooted configuration writers for one
// request.
func WithRootWriters(ctx context.Context, local RootLocalWriter, remote RootRemoteSender) context.Context {
	return context.WithValue(ctx, rootWritersKey{}, rootWriters{local: local, remote: remote})
}

func rootLocalWriter(ctx context.Context) RootLocalWriter {
	if w, ok := ctx.Value(rootWritersKey{}).(rootWriters); ok {
		return w.local
	}
	return nil
}

func rootRemoteSender(ctx context.Context) RootRemoteSender {
	if w, ok := ctx.Value(rootWritersKey{}).(rootWriters); ok {
		return w.remote
	}
	return nil
}

// RootMappingInput is one owner-selected verified mapping of a
// remote root onto an admitted local root. It carries no raw
// filesystem authority: the bound writer rechecks the admitted
// root and its current revision at apply time.
type RootMappingInput struct {
	SourceID     string `json:"sourceId"`
	RootID       string `json:"rootId"`
	RelativePath string `json:"relativePath"`
	RootRevision int64  `json:"rootRevision"`
	Verified     bool   `json:"verified"`
	Host         string `json:"host,omitempty"`
}

// RootPreviewInput previews root-configuration reconcile for one
// instance. PolicySourceIDs are root:<sourceId> identities; empty
// means every discovered root.
type RootPreviewInput struct {
	InstanceID      string             `json:"instanceId"`
	Mode            string             `json:"mode"`
	PolicySourceIDs []string           `json:"policySourceIds,omitempty"`
	Mappings        []RootMappingInput `json:"mappings,omitempty"`
}

// RootPreview is a sealed first preview. It writes no canonical
// row and performs no filesystem effect.
type RootPreview struct {
	ID             string          `json:"id"`
	Revision       string          `json:"revision"`
	InstanceID     string          `json:"instanceId"`
	Mode           string          `json:"mode"`
	SnapshotDigest string          `json:"snapshotDigest"`
	Diffs          []RootFieldDiff `json:"diffs"`
	ExpiresAt      string          `json:"expiresAt"`
	Complete       bool            `json:"complete"`
}

// RootDecision is one explicit owner choice for one diff.
type RootDecision struct {
	SourceID string `json:"sourceId"`
	Choice   string `json:"choice"` // keep_local|keep_remote|skip
}

// RootExecuteInput executes one sealed preview with decisions.
type RootExecuteInput struct {
	RequestID               string             `json:"requestId"`
	PreviewID               string             `json:"previewId"`
	ExpectedPreviewRevision string             `json:"expectedPreviewRevision"`
	Mode                    string             `json:"mode"`
	PolicySourceIDs         []string           `json:"policySourceIds,omitempty"`
	Decisions               []RootDecision     `json:"decisions,omitempty"`
	Mappings                []RootMappingInput `json:"mappings,omitempty"`
	instanceID              string
}

// RootFieldOutcome is the per-root durable outcome of one execution.
type RootFieldOutcome struct {
	SourceID  string `json:"sourceId"`
	Name      string `json:"name"`
	PolicyKey string `json:"policyKey"`
	Action    string `json:"action"`
	Outcome   string `json:"outcome"` // applied|rejected|unknown|blocked|conflict|skipped|retained|stopped
	Reason    string `json:"reason,omitempty"`
}

// RootOperation is the execution result over one sealed preview.
type RootOperation struct {
	ID       string             `json:"id"`
	Revision string             `json:"revision"`
	State    string             `json:"state"` // complete|review
	Applied  int                `json:"applied"`
	Total    int                `json:"total"`
	Outcomes []RootFieldOutcome `json:"outcomes"`
}

// Raw remote root folder. The wire shape stays provisional until
// the B012 source translation lands; the preview decoder refuses
// unknown fields rather than guessing. Only id and path are
// demonstrated root-folder semantics; every mapping onto an
// admitted local root arrives separately as verified input.
type rawRemoteRoot struct {
	ID   *int64 `json:"id"`
	Path string `json:"path"`
}

func decodeRootSource(body []byte, v any) error {
	if err := checkJSONShape(body); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return ErrInvalid
	}
	return nil
}

func translateRemoteRoot(raw rawRemoteRoot) (RootRow, error) {
	if raw.ID == nil || raw.Path == "" || len(raw.Path) > maxRootSourcePathBytes || !utf8.ValidString(raw.Path) {
		return RootRow{}, ErrInvalid
	}
	return RootRow{SourceID: strconv.FormatInt(*raw.ID, 10), Path: raw.Path}, nil
}

// applyRootMappings overlays owner-selected verified mappings on
// remote rows by source id. Unmapped rows stay unmapped and plan
// as unsupported; a mapping never invents a root capability.
func applyRootMappings(rows []RootRow, mappings []RootMappingInput) {
	by := map[string]RootMappingInput{}
	for _, m := range mappings {
		if m.SourceID != "" {
			by[m.SourceID] = m
		}
	}
	for i := range rows {
		m, ok := by[rows[i].SourceID]
		if !ok {
			continue
		}
		rows[i].RootID = m.RootID
		rows[i].RelativePath = m.RelativePath
		rows[i].RootRevision = m.RootRevision
		rows[i].Verified = m.Verified
		rows[i].Host = m.Host
	}
}

// rootLocalState is the current canonical root set. No rooted
// configuration store exists yet (configuration-adoption
// SLICE-012 unbuilt), so the local side is honestly empty: remote
// roots plan as unmapped and pull is blocked, never invented from
// previews. Local rows appear here once that store lands.
func (s *Service) rootLocalState(ctx context.Context, nameToKey map[string]string) ([]RootLocalRow, error) {
	_ = nameToKey
	return nil, nil
}

func rootJoinMap(groups ...[]RootRow) map[string]string {
	joinMap := map[string]string{}
	ambiguous := map[string]bool{}
	for _, rows := range groups {
		for _, r := range rows {
			key := RootKey(r)
			name := rootLabel(r)
			if prev, ok := joinMap[name]; ok && prev != key {
				ambiguous[name] = true
			} else {
				joinMap[name] = key
			}
		}
	}
	for name := range ambiguous {
		delete(joinMap, name)
	}
	return joinMap
}

func (s *Service) rootSnapshotRows(ctx context.Context, tx *sql.Tx, snapshotID int64) ([]RootRow, error) {
	var rows []RootRow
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
			var row RootRow
			if err := json.Unmarshal([]byte(it.TypedObservation), &row); err != nil || it.SourceID == "" || RootKey(row) != it.SourceID {
				return nil, ErrInvalid
			}
			rows = append(rows, row)
			after = it.Ordinal
		}
	}
}

func (s *Service) rootBaseline(ctx context.Context, tx *sql.Tx, instanceID string) ([]RootRow, error) {
	snap, err := storedb.New(tx).GetActiveInteropSnapshot(ctx, storedb.GetActiveInteropSnapshotParams{
		InstanceID: instanceID, GroupCode: rootsGroup,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return s.rootSnapshotRows(ctx, tx, snap.ID)
}

func rootDiffDigest(instanceID, mode string, selected []string, snapDigest string, diffs []RootFieldDiff) string {
	sel := append([]string{}, selected...)
	sort.Strings(sel)
	raw, _ := json.Marshal(struct {
		Instance string          `json:"instance"`
		Mode     string          `json:"mode"`
		Selected []string        `json:"selected"`
		Snapshot string          `json:"snapshot"`
		Diffs    []RootFieldDiff `json:"diffs"`
	}{Instance: instanceID, Mode: mode, Selected: sel, Snapshot: snapDigest, Diffs: diffs})
	return digestOf(raw)
}

// InteropPreviewRootSync fetches the complete remote root list
// GET-only, seals it as one root snapshot and returns the exact
// first-preview diff for the selected mode and root scope. A
// failed or partial read refuses and preserves the last-good
// active snapshot. It writes no canonical row, sends nothing and
// performs no filesystem effect.
func (s *Service) InteropPreviewRootSync(ctx context.Context, actor auth.Actor, in RootPreviewInput) (RootPreview, error) {
	if s.DB == nil || s.Secrets == nil {
		return RootPreview{}, ErrUnavailable
	}
	mode, err := membershipMode(in.Mode)
	if err != nil || in.InstanceID == "" || len(in.PolicySourceIDs) > 500 || len(in.Mappings) > 500 {
		return RootPreview{}, ErrInvalid
	}
	rec, err := s.findConnection(ctx, in.InstanceID)
	if err != nil {
		return RootPreview{}, err
	}
	if rec.State != "supported" || rec.Profile == nil {
		return RootPreview{}, ErrUnsupported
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
		return RootPreview{}, ErrUnavailable
	}
	body, err := readSource(ctx, f, "/api/v3/rootfolder")
	if err != nil {
		return RootPreview{}, err
	}
	var rawRoots []rawRemoteRoot
	if err := decodeRootSource(body, &rawRoots); err != nil || len(rawRoots) > MaxRecords {
		return RootPreview{}, ErrInvalid
	}
	remoteRows := make([]RootRow, 0, len(rawRoots))
	for _, raw := range rawRoots {
		row, terr := translateRemoteRoot(raw)
		if terr != nil {
			return RootPreview{}, terr
		}
		remoteRows = append(remoteRows, row)
	}
	applyRootMappings(remoteRows, in.Mappings)
	snap, err := BuildRootSnapshot(in.InstanceID, remoteRows, true)
	if err != nil {
		return RootPreview{}, err
	}
	var baseline []RootRow
	if err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		var berr error
		baseline, berr = s.rootBaseline(ctx, tx, in.InstanceID)
		return berr
	}); err != nil {
		return RootPreview{}, err
	}
	localRows, err := s.rootLocalState(ctx, rootJoinMap(snap.Rows, baseline))
	if err != nil {
		return RootPreview{}, err
	}
	diffs, err := PlanRoots(in.InstanceID, mode, in.PolicySourceIDs, baseline, localRows, snap.Rows)
	if err != nil {
		return RootPreview{}, err
	}
	reportDigest := rootDiffDigest(in.InstanceID, mode, in.PolicySourceIDs, snap.Digest, diffs)
	now := s.now().UTC()
	subject := digestOf([]byte(fmt.Sprintf("%#v", actor)))
	out := RootPreview{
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
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(revision), 0) + 1 FROM interop_snapshot WHERE instance_id = ? AND group_code = ?`, in.InstanceID, rootsGroup).Scan(&snapRevision); err != nil {
			return err
		}
		encoded, _ := json.Marshal(snap.Rows)
		snapRow, err := q.InsertInteropSnapshot(ctx, storedb.InsertInteropSnapshotParams{
			Revision: snapRevision, InstanceID: in.InstanceID, GroupCode: rootsGroup,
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
			key := RootKey(row)
			if err := q.InsertInteropSnapshotItem(ctx, storedb.InsertInteropSnapshotItemParams{
				SnapshotID: snapRow.ID, Ordinal: int64(i), EntityKind: "roots",
				SourceID: key, IdentityDigest: digestOf([]byte(in.InstanceID + "|roots|" + key)),
				TypedObservation: string(raw), ObservationDigest: digestOf(raw),
			}); err != nil {
				return err
			}
			if _, err := q.FindInteropEntityBySource(ctx, storedb.FindInteropEntityBySourceParams{
				InstanceID: in.InstanceID, EntityKind: "roots", SourceID: key,
			}); err != nil {
				if _, ierr := q.InsertInteropEntity(ctx, storedb.InsertInteropEntityParams{
					Revision: 1, InstanceID: in.InstanceID, EntityKind: "roots",
					SourceID:           key,
					IdentityDigest:     digestOf([]byte(in.InstanceID + "|roots|" + key)),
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
		return RootPreview{}, err
	}
	return out, nil
}

func rootFieldID(d RootFieldDiff) string { return "policy:" + d.SourceID }

func (s *Service) rootEntity(ctx context.Context, tx *sql.Tx, instanceID string, d RootFieldDiff) (storedb.InteropEntity, error) {
	q := storedb.New(tx)
	entity, err := q.FindInteropEntityBySource(ctx, storedb.FindInteropEntityBySourceParams{
		InstanceID: instanceID, EntityKind: "roots", SourceID: d.SourceID,
	})
	if err == nil {
		return entity, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return storedb.InteropEntity{}, err
	}
	return q.InsertInteropEntity(ctx, storedb.InsertInteropEntityParams{
		Revision: 1, InstanceID: instanceID, EntityKind: "roots",
		SourceID: d.SourceID, IdentityDigest: digestOf([]byte(instanceID + "|roots|" + d.SourceID)),
		CanonicalNamespace: sql.NullString{}, CanonicalID: sql.NullString{},
		SourceIncarnationDigest: sql.NullString{}, Disposition: "review",
		ProfileID: sql.NullString{}, ProfileRevision: sql.NullInt64{},
		EvidenceDigest: digestOf([]byte(d.SourceID)),
	})
}

func (s *Service) rootBaselineRow(ctx context.Context, tx *sql.Tx, instanceID string, entityID int64, fieldID, fb string, opID int64, d RootFieldDiff, desired RootRow) (int64, error) {
	q := storedb.New(tx)
	var foundID int64
	berr := tx.QueryRowContext(ctx, `SELECT id FROM interop_field_baseline WHERE instance_id = ? AND group_code = ? AND entity_id = ? AND field_id = ? AND accepted_baseline_digest = ?`,
		instanceID, rootsGroup, entityID, fieldID, fb).Scan(&foundID)
	if berr == nil {
		return foundID, nil
	}
	if !errors.Is(berr, sql.ErrNoRows) {
		return 0, berr
	}
	desiredRaw, _ := json.Marshal(desired)
	bl, ierr := q.InsertInteropFieldBaseline(ctx, storedb.InsertInteropFieldBaselineParams{
		Revision: 1, InstanceID: instanceID, GroupCode: rootsGroup,
		EntityID: entityID, FieldID: fieldID, AcceptedBaselineDigest: fb,
		BaselineValue: sql.NullString{String: string(desiredRaw), Valid: true},
		LocalRevision: d.LocalRevision, RemoteDigest: sql.NullString{String: rootDigest(desired), Valid: true},
		State: "known", ManagedScopeID: sql.NullInt64{}, AcceptedByOperationID: opID,
	})
	if ierr != nil {
		return 0, ierr
	}
	return bl.ID, nil
}

type rootReserve struct {
	opID         int64
	baselineID   int64
	sendID       int64
	auditID1     int64
	itemRevision int64
	correlation  string
	replayed     string
}

// applyRootPull performs the whole pull in one transaction:
// reserve, canonical rooted-config save, terminal audit. Any
// failure rolls back every row including the config save. The
// bound writer performs no filesystem effect: it saves verified
// configuration only.
func (s *Service) applyRootPull(ctx context.Context, actor auth.Actor, subject string, in RootExecuteInput, previewID int64, d RootFieldDiff, desired RootRow, local RootLocalRow, nowUnix int64) (string, string) {
	writer := rootLocalWriter(ctx)
	fieldID := rootFieldID(d)
	desiredDigest := rootDigest(desired)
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
			SubjectDigest: subject, Kind: "sync", ResourceNamespace: "root_sync",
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
		entity, ferr := s.rootEntity(ctx, tx, in.instanceID, d)
		if ferr != nil {
			return ferr
		}
		op, oerr := q.InsertInteropOperation(ctx, storedb.InsertInteropOperationParams{
			Revision: 1, SubjectDigest: subject, Kind: "sync", RequestID: reqKey,
			PayloadDigest: payloadD, ResourceNamespace: "root_sync",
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
		baselineID, berr := s.rootBaselineRow(ctx, tx, in.instanceID, entity.ID, fieldID, fb, op.ID, d, desired)
		if berr != nil {
			return berr
		}
		ordinal := int64(0)
		if err := q.InsertInteropOperationItem(ctx, storedb.InsertInteropOperationItemParams{
			OperationID: op.ID, Ordinal: ordinal,
			CanonicalItemNamespace: "root_folder", CanonicalItemID: d.PolicyKey,
			SelectedMembershipDigest: fb,
			ExpectedFenceID:          "root-sync", ExpectedFenceRevision: 0,
			ExpectedFenceDigest: digestOf([]byte("root-sync")),
			Outcome:             "pending", OwnerRef: sql.NullString{}, Revision: 1, Reason: sql.NullString{},
			SyncFieldBaselineID: sql.NullInt64{Int64: baselineID, Valid: true},
			SyncFieldID:         sql.NullString{String: fieldID, Valid: true},
			SyncDirection:       sql.NullString{String: "pull", Valid: true},
			AuditSequence:       0, AuditState: sql.NullString{}, LastAuditID: sql.NullInt64{},
		}); err != nil {
			return err
		}
		writerErr = writer.ApplyLocalRoot(ctx, tx, RootLocalWrite{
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

// reserveRootPush reserves the send and its audit transition in
// one transaction. A prior send for the same field and accepted
// baseline (any request) replays instead of spending a second
// physical send.
func (s *Service) reserveRootPush(ctx context.Context, actor auth.Actor, subject string, in RootExecuteInput, previewID int64, d RootFieldDiff, desired RootRow, nowUnix int64) (rootReserve, error) {
	var res rootReserve
	fieldID := rootFieldID(d)
	desiredDigest := rootDigest(desired)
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
			SubjectDigest: subject, Kind: "sync", ResourceNamespace: "root_sync",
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
		perr := tx.QueryRowContext(ctx, `SELECT s.state FROM interop_send s WHERE s.effect_kind = 'root_sync' AND s.baseline_digest = ? AND s.target_source_id = ? AND s.target_instance_id = ? ORDER BY s.id LIMIT 1`,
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
		entity, ferr := s.rootEntity(ctx, tx, in.instanceID, d)
		if ferr != nil {
			return ferr
		}
		op, oerr := q.InsertInteropOperation(ctx, storedb.InsertInteropOperationParams{
			Revision: 1, SubjectDigest: subject, Kind: "sync", RequestID: reqKey,
			PayloadDigest: payloadD, ResourceNamespace: "root_sync",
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
		baselineID, berr := s.rootBaselineRow(ctx, tx, in.instanceID, entity.ID, fieldID, fb, op.ID, d, desired)
		if berr != nil {
			return berr
		}
		res.baselineID = baselineID
		ordinal := int64(0)
		if err := q.InsertInteropOperationItem(ctx, storedb.InsertInteropOperationItemParams{
			OperationID: op.ID, Ordinal: ordinal,
			CanonicalItemNamespace: "root_folder", CanonicalItemID: d.PolicyKey,
			SelectedMembershipDigest: fb,
			ExpectedFenceID:          "root-sync", ExpectedFenceRevision: 0,
			ExpectedFenceDigest: digestOf([]byte("root-sync")),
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
			EffectKind: "root_sync", TargetInstanceID: in.instanceID,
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

func (s *Service) finishRootPush(ctx context.Context, actor auth.Actor, res rootReserve, d RootFieldDiff, desired RootRow, outcome string, nowUnix int64) error {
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
		desiredDigest := rootDigest(desired)
		eventDigest := digestOf([]byte(fmt.Sprintf("%d|0|2|%s|push|%s", res.opID, res.correlation, outcome)))
		observed := sql.NullString{}
		if outcome == "applied" {
			observed = sql.NullString{String: desiredDigest, Valid: true}
		}
		audit2, aerr := q.InsertInteropWriteAudit(ctx, storedb.InsertInteropWriteAuditParams{
			OperationID: res.opID, ItemOrdinal: 0, TransitionSequence: 2,
			PreviousSequence: sql.NullInt64{Int64: 1, Valid: true}, PreviousAuditID: sql.NullInt64{Int64: res.auditID1, Valid: true},
			SendID:          sql.NullInt64{Int64: res.sendID, Valid: res.sendID > 0},
			FieldBaselineID: res.baselineID, FieldID: rootFieldID(d), Direction: "push",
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

// InteropExecuteRootSync executes one sealed preview. Current
// local roots and the sealed snapshot are re-planned and the diff
// digest recomputed: any drift or scope change since the preview
// refuses as stale. Roots progress independently; a failed pull
// rolls back only its own root and audit rows. No filesystem
// effect occurs on any path.
func (s *Service) InteropExecuteRootSync(ctx context.Context, actor auth.Actor, in RootExecuteInput) (RootOperation, error) {
	if s.DB == nil {
		return RootOperation{}, ErrUnavailable
	}
	mode, err := membershipMode(in.Mode)
	if err != nil || !validRequestID(in.RequestID) || len(in.Decisions) > 500 || len(in.PolicySourceIDs) > 500 {
		return RootOperation{}, ErrInvalid
	}
	previewID, err := parsePositive(in.PreviewID)
	if err != nil {
		return RootOperation{}, ErrInvalid
	}
	previewRev, err := strconv.ParseInt(in.ExpectedPreviewRevision, 10, 64)
	if err != nil || previewRev <= 0 {
		return RootOperation{}, ErrInvalid
	}
	now := s.now().UTC()
	subject := digestOf([]byte(fmt.Sprintf("%#v", actor)))

	var preview storedb.InteropPreview
	var remoteRows, baselineRows []RootRow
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
		remoteRows, rerr = s.rootSnapshotRows(ctx, tx, pv.SnapshotID.Int64)
		if rerr != nil {
			return rerr
		}
		baselineRows, rerr = s.rootBaseline(ctx, tx, pv.InstanceID)
		return rerr
	})
	if err != nil {
		return RootOperation{}, err
	}
	in.instanceID = preview.InstanceID
	applyRootMappings(remoteRows, in.Mappings)
	localRows, err := s.rootLocalState(ctx, rootJoinMap(remoteRows, baselineRows))
	if err != nil {
		return RootOperation{}, err
	}
	snap, err := BuildRootSnapshot(preview.InstanceID, remoteRows, true)
	if err != nil {
		return RootOperation{}, err
	}
	diffs, err := PlanRoots(preview.InstanceID, mode, in.PolicySourceIDs, baselineRows, localRows, remoteRows)
	if err != nil {
		return RootOperation{}, err
	}
	if rootDiffDigest(preview.InstanceID, mode, in.PolicySourceIDs, snap.Digest, diffs) != preview.ReportDigest {
		return RootOperation{}, ErrConflict
	}
	remoteBy := map[string]RootRow{}
	for _, r := range remoteRows {
		remoteBy[RootKey(r)] = r
	}
	localBy := map[string]RootLocalRow{}
	for _, r := range localRows {
		localBy[r.Key] = r
	}

	decisionBy := map[string]string{}
	for _, dec := range in.Decisions {
		if dec.SourceID == "" {
			return RootOperation{}, ErrInvalid
		}
		decisionBy[dec.SourceID] = dec.Choice
	}

	out := RootOperation{ID: in.PreviewID, Revision: "1", State: "complete"}
	blockers := 0
	for _, d := range diffs {
		if d.Change == "unchanged" {
			continue
		}
		outcome := RootFieldOutcome{SourceID: d.SourceID, Name: d.Name, PolicyKey: d.PolicyKey, Action: d.Action}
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
				outcome.Reason = "unsupported_root"
			}
			blockers++
		default:
			o, reason := s.applyRootField(ctx, actor, subject, in, previewID, d, action, remoteBy, localBy, now.Unix())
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
			InstanceID: preview.InstanceID, GroupCode: rootsGroup,
			SnapshotID: preview.SnapshotID.Int64, SnapshotRevision: snapRev, ScopeDigest: snap.Digest,
		})
	}); err != nil {
		return RootOperation{}, err
	}
	return out, nil
}

func (s *Service) applyRootField(ctx context.Context, actor auth.Actor, subject string, in RootExecuteInput, previewID int64, d RootFieldDiff, direction string, remoteBy map[string]RootRow, localBy map[string]RootLocalRow, nowUnix int64) (string, string) {
	local, lok := localBy[d.SourceID]
	if direction == "pull" {
		if rootLocalWriter(ctx) == nil {
			return "stopped", "no_local_writer"
		}
		desired, rok := remoteBy[d.SourceID]
		if !rok || !lok {
			return "blocked", "blocked_unmapped"
		}
		if issues := rootCapabilityIssues(desired); len(issues) > 0 {
			return "blocked", issues[0]
		}
		if len(desired.Unsupported) > 0 {
			return "blocked", desired.Unsupported[0]
		}
		return s.applyRootPull(ctx, actor, subject, in, previewID, d, desired, local, nowUnix)
	}
	if rootRemoteSender(ctx) == nil {
		return "stopped", "no_remote_sender"
	}
	if !lok {
		return "blocked", "blocked_unmapped"
	}
	desired := local.Row
	if issues := rootCapabilityIssues(desired); len(issues) > 0 {
		return "blocked", issues[0]
	}
	res, err := s.reserveRootPush(ctx, actor, subject, in, previewID, d, desired, nowUnix)
	if err != nil {
		if errors.Is(err, ErrConflict) {
			return "blocked", "revision_conflict"
		}
		return "rejected", "reserve_failed"
	}
	if res.replayed != "" {
		return res.replayed, "replayed"
	}
	desiredDigest := rootDigest(desired)
	fb := digestOf([]byte(fmt.Sprintf("%s|%s|%s|%s", d.SourceID, rootFieldID(d), valStr(d.Baseline), desiredDigest)))
	sendErr := rootRemoteSender(ctx).SendRoot(ctx, RootRemoteWrite{
		InstanceID: in.instanceID, SourceID: d.SourceID, PolicyKey: d.PolicyKey,
		Name: d.Name, Row: desired,
		DesiredDigest:     desiredDigest,
		BaselineDigest:    fb,
		CorrelationDigest: res.correlation,
	})
	outcome := "applied"
	if sendErr != nil {
		outcome = "unknown"
	}
	if ferr := s.finishRootPush(ctx, actor, res, d, desired, outcome, nowUnix); ferr != nil {
		return "unknown", "finish_failed"
	}
	if outcome == "applied" {
		return outcome, ""
	}
	return outcome, "send_unknown"
}
