package interop

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// Indexer reconcile in four modes over one complete remote snapshot.
// Identity is the remote source id joined to a local indexer_config row
// through the interop entity mapping (canonical indexer id); a local
// indexer with no mapping is the "local:<key>" unmanaged sentinel and
// is retained untouched in every mode — sync never overwrites an
// unmanaged configured indexer. Rows carry configuration only: kind,
// base URL, API path, policy limits and the secret STATE
// (configured|missing). A secret value is write-only: it enters only
// an execute decision, rides only to the bound local writer in memory,
// and is never persisted in a snapshot, diff, audit row, response or
// event (digests cover its hash at most). Masked remote text is never
// a usable secret: a pull that creates a local indexer without an
// owner-supplied usable secret is blocked, and the owner may instead
// skip that indexer explicitly. Pull writes only through the bound
// original indexer writer seam; push writes only through the bound
// remote sender, at most one physical send per accepted baseline
// (a prior send for the same baseline replays, never spends again).
// A nil writer or sender stops the effect truthfully with zero sends
// and nothing spent. Remote deletion of a baselined indexer is a
// soft-delete confirmation, never automatic. No media file is touched.
//
// Production seams still unbuilt (evidenced blockers, not stubs):
// configuration-adoption SLICE-013 owns the canonical remote indexer
// translation and the production writer/reader bindings. Until the
// bound remote reader lands, preview refuses ErrUnsupported instead
// of inventing a source wire. The admitted field grammar below
// mirrors the original backend schema (IndexerFieldSchema) and the
// original source-owner validation; the bound writer revalidates.

const indexersGroup = "indexers"

const maxIndexerRows = 5000

// admittedIndexerKinds is the original backend implementation
// inventory. Any other implementation is unsupported, never coerced.
var admittedIndexerKinds = map[string]bool{
	"newznab": true, "torznab": true, "btn": true,
	"filelist": true, "hdbit": true, "ptp": true, "torrentpotato": true,
}

// pairIndexerKinds seal a username:passkey pair instead of one API key
// (the original source owner's credential grammar).
var pairIndexerKinds = map[string]bool{
	"filelist": true, "hdbit": true, "ptp": true, "torrentpotato": true,
}

// IndexerRow is one indexer configuration in canonical shape. It
// never carries a secret value: SecretState is configured|missing.
type IndexerRow struct {
	SourceID             string   `json:"sourceId"`
	Key                  string   `json:"key"`
	Name                 string   `json:"name"`
	Kind                 string   `json:"kind"`
	BaseURL              string   `json:"baseUrl"`
	APIPath              string   `json:"apiPath"`
	Enabled              bool     `json:"enabled"`
	Priority             int      `json:"priority"`
	APILimit             uint32   `json:"apiLimit"`
	APIWindowSeconds     uint32   `json:"apiWindowSeconds"`
	GrabLimit            uint32   `json:"grabLimit"`
	GrabWindowSeconds    uint32   `json:"grabWindowSeconds"`
	SizeUnit             string   `json:"sizeUnit,omitempty"`
	SourceContractDigest string   `json:"sourceContractDigest,omitempty"`
	SecretState          string   `json:"secretState"`
	Unsupported          []string `json:"unsupported,omitempty"`
}

// IndexerKey is the planner identity of one indexer: its source id.
func IndexerKey(r IndexerRow) string { return "indexer:" + r.SourceID }

func indexerLabel(r IndexerRow) string {
	if r.Name != "" {
		return r.Name
	}
	return r.SourceID
}

func indexerDigest(r IndexerRow) string {
	raw, _ := json.Marshal(struct {
		SourceID             string   `json:"sourceId"`
		Key                  string   `json:"key"`
		Name                 string   `json:"name"`
		Kind                 string   `json:"kind"`
		BaseURL              string   `json:"baseUrl"`
		APIPath              string   `json:"apiPath"`
		Enabled              bool     `json:"enabled"`
		Priority             int      `json:"priority"`
		APILimit             uint32   `json:"apiLimit"`
		APIWindowSeconds     uint32   `json:"apiWindowSeconds"`
		GrabLimit            uint32   `json:"grabLimit"`
		GrabWindowSeconds    uint32   `json:"grabWindowSeconds"`
		SizeUnit             string   `json:"sizeUnit,omitempty"`
		SourceContractDigest string   `json:"sourceContractDigest,omitempty"`
		SecretState          string   `json:"secretState"`
		Unsupported          []string `json:"unsupported,omitempty"`
	}{r.SourceID, r.Key, r.Name, r.Kind, r.BaseURL, r.APIPath, r.Enabled, r.Priority,
		r.APILimit, r.APIWindowSeconds, r.GrabLimit, r.GrabWindowSeconds,
		r.SizeUnit, r.SourceContractDigest, r.SecretState, r.Unsupported})
	return digestOf(raw)
}

// indexerSecretKind reports the credential shape one admitted kind
// requires: "pair", "apiKey", or "" when the kind is not admitted.
func indexerSecretKind(kind string) string {
	if !admittedIndexerKinds[kind] {
		return ""
	}
	if pairIndexerKinds[kind] {
		return "pair"
	}
	return "apiKey"
}

// indexerIssues reports why one row cannot be written through the
// original backend writer: unknown implementation, field values
// outside the admitted schema bounds, or an unusable secret state.
// Empty means the row is admissible for planning (the bound writer
// still revalidates in its own transaction).
func indexerIssues(r IndexerRow) []string {
	var out []string
	add := func(code string) { out = appendUnique(out, code) }
	secretKind := indexerSecretKind(r.Kind)
	if secretKind == "" {
		add("implementation_unknown")
	}
	switch {
	case r.Name == "":
		add("name_missing")
	case len(r.Name) > 256:
		add("name_over_capability")
	}
	if len(r.Key) > 128 {
		add("key_over_capability")
	}
	switch {
	case r.BaseURL == "":
		add("base_url_missing")
	case len(r.BaseURL) > 2048:
		add("base_url_over_capability")
	default:
		if parsed, err := url.Parse(r.BaseURL); err != nil || parsed.User != nil || parsed.RawQuery != "" || parsed.Host == "" {
			add("base_url_invalid")
		}
	}
	if len(r.APIPath) > 512 {
		add("api_path_over_capability")
	}
	if r.Priority < 1 || r.Priority > 1000 {
		add("priority_out_of_range")
	}
	if r.APILimit < 1 || r.APILimit > 1000000 || r.APIWindowSeconds < 1 || r.APIWindowSeconds > 604800 ||
		r.GrabLimit < 1 || r.GrabLimit > 1000000 || r.GrabWindowSeconds < 1 || r.GrabWindowSeconds > 604800 {
		add("policy_out_of_range")
	}
	if r.Kind == "torrentpotato" {
		if r.SizeUnit == "" || r.SourceContractDigest == "" {
			add("profile_incomplete")
		} else if r.SizeUnit != "decimal_megabytes" && r.SizeUnit != "binary_mebibytes" {
			add("profile_unknown_unit")
		}
	} else if r.SizeUnit != "" || r.SourceContractDigest != "" {
		add("profile_not_applicable")
	}
	switch r.SecretState {
	case "configured", "missing":
	default:
		add("secret_state_unknown")
	}
	return out
}

// IndexerSnapshot is a sorted, digested complete indexer set.
type IndexerSnapshot struct {
	InstanceID string
	Rows       []IndexerRow
	Digest     string
	Complete   bool
}

// BuildIndexersSnapshot validates and digests a complete indexer set.
// A non-complete set, a duplicate source id or key, an over-bound set
// or a hard-bound field violation is refused: partial input never
// activates as an empty set. Capability violations (unknown
// implementation, out-of-range policy) are unsupported reasons
// recorded on the row instead.
func BuildIndexersSnapshot(instanceID string, rows []IndexerRow, complete bool) (IndexerSnapshot, error) {
	if instanceID == "" || len(instanceID) > 128 || !complete || len(rows) > maxIndexerRows {
		return IndexerSnapshot{}, ErrInvalid
	}
	sorted := make([]IndexerRow, len(rows))
	copy(sorted, rows)
	sort.Slice(sorted, func(i, j int) bool { return IndexerKey(sorted[i]) < IndexerKey(sorted[j]) })
	var b strings.Builder
	seen := map[string]bool{}
	seenKey := map[string]bool{}
	for _, r := range sorted {
		if r.SourceID == "" || len(r.SourceID) > 128 || len(r.Key) > 128 ||
			r.Name == "" || len(r.Name) > 256 || !utf8.ValidString(r.Name) ||
			r.BaseURL == "" || len(r.BaseURL) > 2048 || !utf8.ValidString(r.BaseURL) ||
			len(r.APIPath) > 512 || len(r.SecretState) > 16 ||
			seen[IndexerKey(r)] || (r.Key != "" && seenKey[r.Key]) {
			return IndexerSnapshot{}, ErrInvalid
		}
		seen[IndexerKey(r)] = true
		if r.Key != "" {
			seenKey[r.Key] = true
		}
		b.WriteString(indexerDigest(r))
		b.WriteByte('\n')
	}
	return IndexerSnapshot{InstanceID: instanceID, Rows: sorted, Digest: digestOf([]byte(b.String())), Complete: true}, nil
}

// IndexerLocalRow is the current canonical indexer joined to a remote
// source id, or to the "local:<key>" unmanaged sentinel.
type IndexerLocalRow struct {
	Key     string
	SourceID string
	LocalID int64
	Revision int64
	Row      IndexerRow
	Mapped   bool
}

// IndexerFieldChange is one structural field difference for preview.
// Values are non-secret configuration text only.
type IndexerFieldChange struct {
	Field  string `json:"field"`
	Local  string `json:"local,omitempty"`
	Remote string `json:"remote,omitempty"`
}

// IndexerFieldDiff is one planned whole-indexer change with its mode
// action. Baseline/Local/Remote are content digests; nil is unknown
// (absent on that side), never a known-empty indexer.
type IndexerFieldDiff struct {
	SourceID           string               `json:"sourceId"`
	Name               string               `json:"name"`
	IndexerKey         string               `json:"indexerKey"`
	PolicyKey          string               `json:"policyKey"`
	Baseline           *string              `json:"baseline"`
	Local              *string              `json:"local"`
	Remote             *string              `json:"remote"`
	Change             string               `json:"change"` // unchanged|remote_only|local_only|both_changed|unmanaged
	Action             string               `json:"action"` // none|pull|push|conflict|needs_confirm_soft_delete|blocked_unsupported|none_retained|skip_mode
	Mapped             bool                 `json:"mapped"`
	Unmanaged          bool                 `json:"unmanaged"`
	LocalID            int64                `json:"localId,omitempty"`
	LocalRevision      int64                `json:"localRevision,omitempty"`
	SecretRequired     bool                 `json:"secretRequired,omitempty"`
	LocalSecretState   string               `json:"localSecretState,omitempty"`
	RemoteSecretState  string               `json:"remoteSecretState,omitempty"`
	Unsupported        []string             `json:"unsupported,omitempty"`
	Fields             []IndexerFieldChange `json:"fields,omitempty"`
	Row                *IndexerRow          `json:"row,omitempty"`
}

func indexerFieldChanges(local, remote IndexerRow) []IndexerFieldChange {
	var out []IndexerFieldChange
	add := func(field string, l, r string) {
		if l != r {
			out = append(out, IndexerFieldChange{Field: field, Local: l, Remote: r})
		}
	}
	b := strconv.FormatBool
	add("key", local.Key, remote.Key)
	add("name", local.Name, remote.Name)
	add("kind", local.Kind, remote.Kind)
	add("baseUrl", local.BaseURL, remote.BaseURL)
	add("apiPath", local.APIPath, remote.APIPath)
	add("enabled", b(local.Enabled), b(remote.Enabled))
	add("priority", strconv.Itoa(local.Priority), strconv.Itoa(remote.Priority))
	add("apiLimit", strconv.FormatUint(uint64(local.APILimit), 10), strconv.FormatUint(uint64(remote.APILimit), 10))
	add("apiWindowSeconds", strconv.FormatUint(uint64(local.APIWindowSeconds), 10), strconv.FormatUint(uint64(remote.APIWindowSeconds), 10))
	add("grabLimit", strconv.FormatUint(uint64(local.GrabLimit), 10), strconv.FormatUint(uint64(remote.GrabLimit), 10))
	add("grabWindowSeconds", strconv.FormatUint(uint64(local.GrabWindowSeconds), 10), strconv.FormatUint(uint64(remote.GrabWindowSeconds), 10))
	add("sizeUnit", local.SizeUnit, remote.SizeUnit)
	add("sourceContractDigest", local.SourceContractDigest, remote.SourceContractDigest)
	add("secretState", local.SecretState, remote.SecretState)
	return out
}

// PlanIndexers computes per-indexer diffs for the selected mode and
// indexer scope (empty selected means every discovered indexer). The
// first sync adopts the local row as baseline, so only remote
// movement shows. A remote-only indexer plans as a pull-create; a
// remote deletion of a baselined indexer needs an explicit
// soft-delete confirmation; an unsupported implementation or field
// on the desired side blocks the write. It performs no I/O and
// writes nothing.
func PlanIndexers(instanceID, mode string, selected []string, baseline []IndexerRow, local []IndexerLocalRow, remote []IndexerRow) ([]IndexerFieldDiff, error) {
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
	baseBy := map[string]IndexerRow{}
	for _, r := range baseline {
		baseBy[r.SourceID] = r
	}
	remoteBy := map[string]IndexerRow{}
	for _, r := range remote {
		remoteBy[r.SourceID] = r
	}
	localBy := map[string]IndexerLocalRow{}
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

	// Change classification ignores secret state: a pull-created
	// local secret is configured where the remote reports missing,
	// and that representation difference alone must not plan a push
	// loop. Secret state stays visible in Fields and its own keys.
	digestPtr := func(row IndexerRow, ok bool) *string {
		if !ok {
			return nil
		}
		row.SecretState = ""
		d := indexerDigest(row)
		return &d
	}
	diffs := make([]IndexerFieldDiff, 0, len(sortedKeys))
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
			name = indexerLabel(rRow)
		}
		if name == "" && bOK {
			name = indexerLabel(bRow)
		}
		if name == "" && lOK {
			name = lRow.Row.Name
		}
		if strings.HasPrefix(id, "local:") {
			name = strings.TrimPrefix(id, "local:")
		}
		d := IndexerFieldDiff{
			SourceID: id, Name: name, IndexerKey: id,
			PolicyKey: instanceID + "|indexer|" + id,
			Mapped:    lOK && !strings.HasPrefix(id, "local:"), Unmanaged: unmanaged,
		}
		if rOK {
			row := rRow
			d.Row = &row
			d.RemoteSecretState = rRow.SecretState
			d.SecretRequired = indexerSecretKind(rRow.Kind) != ""
		}
		if lOK {
			d.LocalID = lRow.LocalID
			d.LocalRevision = lRow.Revision
			d.LocalSecretState = lRow.Row.SecretState
			if !rOK {
				d.SecretRequired = indexerSecretKind(lRow.Row.Kind) != ""
			}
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
		case len(baseline) == 0 && !bOK && d.Mapped:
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
		var remoteIssues, localIssues []string
		if rOK {
			remoteIssues = append(remoteIssues, rRow.Unsupported...)
			for _, code := range indexerIssues(rRow) {
				remoteIssues = appendUnique(remoteIssues, code)
			}
			d.Unsupported = append(d.Unsupported, remoteIssues...)
		}
		if d.Mapped {
			localIssues = indexerIssues(lRow.Row)
			for _, code := range localIssues {
				d.Unsupported = appendUnique(d.Unsupported, code)
			}
		}
		if d.Mapped && rOK {
			d.Fields = indexerFieldChanges(lRow.Row, rRow)
		}
		remoteDeleted := bOK && !rOK && d.Mapped && d.Change == "remote_only"
		switch {
		case d.Unmanaged:
			d.Action = "none_retained"
		case d.Change == "unchanged":
			d.Action = "none"
		case m == "off":
			d.Action = "skip_mode"
		case remoteDeleted && (m == "pull" || m == "two_way"):
			d.Action = "needs_confirm_soft_delete"
		case d.Change == "both_changed":
			d.Action = "conflict"
		case (m == "pull" || m == "two_way") && d.Change == "remote_only":
			d.Action = "pull"
		case (m == "push" || m == "two_way") && d.Change == "local_only":
			d.Action = "push"
		default:
			d.Action = "skip_mode"
		}
		if (d.Action == "pull" || d.Action == "conflict") && len(remoteIssues) > 0 {
			d.Action = "blocked_unsupported"
		}
		if d.Action == "push" && len(localIssues) > 0 {
			d.Action = "blocked_unsupported"
		}
		diffs = append(diffs, d)
	}
	return diffs, nil
}

// IndexerLocalWrite is one whole-indexer apply through the bound
// original writer. Secret/Secret2 are write-only credential material
// (apiKey, or username/passkey for pair kinds): valid only with
// SecretAction "set", carried in memory to the writer, and never
// persisted, returned or logged by this branch. "keep" retains the
// stored credential; "skip" writes no credential (create refuses in
// the branch before this point). Delete is the confirmed soft-delete
// of the local configuration only.
type IndexerLocalWrite struct {
	SourceID          string
	IndexerKey        string
	LocalID           int64
	ExpectedRevision  int64
	Row               IndexerRow
	Delete            bool
	SecretAction      string
	Secret            string
	Secret2           string
	CorrelationDigest string
}

// IndexerLocalWriter is the bound original indexer writer seam
// (indexer.Source.Save/Delete in production composition). Nil means
// no writer is bound: pull stops truthfully and spends nothing.
type IndexerLocalWriter interface {
	ApplyLocalIndexer(ctx context.Context, w IndexerLocalWrite) error
}

// IndexerRemoteWrite is one physical remote send through the bound
// sender. Row carries the whole desired non-secret configuration;
// SecretConfigured states only that the bound sender can resolve the
// local credential itself — no secret value crosses this seam.
type IndexerRemoteWrite struct {
	InstanceID        string
	SourceID          string
	IndexerKey        string
	Row               IndexerRow
	DesiredDigest     string
	BaselineDigest    string
	CorrelationDigest string
	SecretConfigured  bool
}

// IndexerRemoteSender is the bound remote indexer writer seam. Nil
// means push stops truthfully and spends nothing.
type IndexerRemoteSender interface {
	SendIndexer(ctx context.Context, w IndexerRemoteWrite) error
}

// IndexerRemoteReader is the bound canonical remote indexer reader
// (configuration-adoption SLICE-013 translation). It returns
// translated non-secret rows only; a nil reader means no canonical
// source translation is bound and preview refuses ErrUnsupported
// rather than inventing a source wire.
type IndexerRemoteReader interface {
	FetchIndexers(ctx context.Context, instanceID string) ([]IndexerRow, error)
}

type indexerSeamsKey struct{}

type indexerSeams struct {
	local  IndexerLocalWriter
	remote IndexerRemoteSender
	reader IndexerRemoteReader
}

// WithIndexerWriters binds the indexer writers and remote reader for
// one request.
func WithIndexerWriters(ctx context.Context, local IndexerLocalWriter, remote IndexerRemoteSender, reader IndexerRemoteReader) context.Context {
	return context.WithValue(ctx, indexerSeamsKey{}, indexerSeams{local: local, remote: remote, reader: reader})
}

func indexerLocalWriter(ctx context.Context) IndexerLocalWriter {
	if w, ok := ctx.Value(indexerSeamsKey{}).(indexerSeams); ok {
		return w.local
	}
	return nil
}

func indexerRemoteSender(ctx context.Context) IndexerRemoteSender {
	if w, ok := ctx.Value(indexerSeamsKey{}).(indexerSeams); ok {
		return w.remote
	}
	return nil
}

func indexerRemoteReader(ctx context.Context) IndexerRemoteReader {
	if w, ok := ctx.Value(indexerSeamsKey{}).(indexerSeams); ok {
		return w.reader
	}
	return nil
}

// IndexerPreviewInput previews indexer reconcile for one instance.
// Mode is explicit: the empty mode is refused, never an implicit
// enable (indexers default off).
type IndexerPreviewInput struct {
	InstanceID       string   `json:"instanceId"`
	Mode             string   `json:"mode"`
	IndexerSourceIDs []string `json:"indexerSourceIds,omitempty"`
}

// IndexerPreview is a sealed first preview. It writes no canonical
// row and carries no secret value.
type IndexerPreview struct {
	ID             string             `json:"id"`
	Revision       string             `json:"revision"`
	InstanceID     string             `json:"instanceId"`
	Mode           string             `json:"mode"`
	SnapshotDigest string             `json:"snapshotDigest"`
	Diffs          []IndexerFieldDiff `json:"diffs"`
	ExpiresAt      string             `json:"expiresAt"`
	Complete       bool               `json:"complete"`
}

// IndexerDecision is one explicit owner choice for one diff. Secret
// and Secret2 are write-only usable credential material for a pull
// create/replace (apiKey, or username/passkey for pair kinds); they
// are never persisted or returned.
type IndexerDecision struct {
	SourceID string `json:"sourceId"`
	Choice   string `json:"choice"` // keep_local|keep_remote|skip|confirm_soft_delete
	Secret   string `json:"secret,omitempty"`
	Secret2  string `json:"secret2,omitempty"`
}

// IndexerExecuteInput executes one sealed preview with decisions.
type IndexerExecuteInput struct {
	RequestID               string            `json:"requestId"`
	PreviewID               string            `json:"previewId"`
	ExpectedPreviewRevision string            `json:"expectedPreviewRevision"`
	Mode                    string            `json:"mode"`
	IndexerSourceIDs        []string          `json:"indexerSourceIds,omitempty"`
	Decisions               []IndexerDecision `json:"decisions,omitempty"`
	instanceID              string
}

// IndexerFieldOutcome is the per-indexer durable outcome of one
// execution. It never carries a secret value.
type IndexerFieldOutcome struct {
	SourceID   string `json:"sourceId"`
	Name       string `json:"name"`
	IndexerKey string `json:"indexerKey"`
	Action     string `json:"action"`
	Outcome    string `json:"outcome"` // applied|rejected|unknown|blocked|conflict|skipped|retained|stopped
	Reason     string `json:"reason,omitempty"`
}

// IndexerOperation is the execution result over one sealed preview.
type IndexerOperation struct {
	ID       string                `json:"id"`
	Revision string                `json:"revision"`
	State    string                `json:"state"` // complete|review
	Applied  int                   `json:"applied"`
	Total    int                   `json:"total"`
	Outcomes []IndexerFieldOutcome `json:"outcomes"`
}

func (s *Service) indexerLocalState(ctx context.Context, instanceID string) ([]IndexerLocalRow, error) {
	var rows []IndexerLocalRow
	err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		qrows, err := tx.QueryContext(ctx, `
			SELECT ic.id, ic.key, ic.name, ic.kind, ic.base_url, ic.api_path,
				ic.secret_id, ic.enabled, ic.priority, ic.config_revision,
				ic.api_limit, ic.api_window_s, ic.grab_limit, ic.grab_window_s,
				e.source_id
			FROM indexer_config ic
			LEFT JOIN interop_entity e
				ON e.instance_id = ? AND e.entity_kind = 'indexers'
				AND e.canonical_namespace = 'indexer'
				AND e.canonical_id = CAST(ic.id AS TEXT)
			ORDER BY ic.id`, instanceID)
		if err != nil {
			return err
		}
		defer func() { _ = qrows.Close() }()
		for qrows.Next() {
			var id, secretID, enabled, priority, revision, apiLimit, apiWindow, grabLimit, grabWindow int64
			var key, name, kind, baseURL, apiPath string
			var sourceID sql.NullString
			if err := qrows.Scan(&id, &key, &name, &kind, &baseURL, &apiPath,
				&secretID, &enabled, &priority, &revision,
				&apiLimit, &apiWindow, &grabLimit, &grabWindow, &sourceID); err != nil {
				return err
			}
			secretState := "missing"
			if secretID > 0 {
				secretState = "configured"
			}
			row := IndexerRow{
				Key: key, Name: name, Kind: kind, BaseURL: baseURL, APIPath: apiPath,
				Enabled: enabled == 1, Priority: int(priority),
				APILimit: uint32(apiLimit), APIWindowSeconds: uint32(apiWindow),
				GrabLimit: uint32(grabLimit), GrabWindowSeconds: uint32(grabWindow),
				SecretState: secretState,
			}
			lr := IndexerLocalRow{LocalID: id, Revision: revision, Row: row}
			if sourceID.Valid && sourceID.String != "" {
				lr.Key = sourceID.String
				lr.SourceID = sourceID.String
				lr.Mapped = true
				row.SourceID = sourceID.String
				lr.Row = row
			} else {
				lr.Key = "local:" + key
			}
			rows = append(rows, lr)
		}
		return qrows.Err()
	})
	return rows, err
}

func (s *Service) indexerSnapshotRows(ctx context.Context, tx *sql.Tx, snapshotID int64) ([]IndexerRow, error) {
	var rows []IndexerRow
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
			var row IndexerRow
			if err := json.Unmarshal([]byte(it.TypedObservation), &row); err != nil || it.SourceID == "" || row.SourceID != it.SourceID {
				return nil, ErrInvalid
			}
			rows = append(rows, row)
			after = it.Ordinal
		}
	}
}

func (s *Service) indexerBaseline(ctx context.Context, tx *sql.Tx, instanceID string) ([]IndexerRow, error) {
	snap, err := storedb.New(tx).GetActiveInteropSnapshot(ctx, storedb.GetActiveInteropSnapshotParams{
		InstanceID: instanceID, GroupCode: indexersGroup,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return s.indexerSnapshotRows(ctx, tx, snap.ID)
}

func indexerDiffDigest(instanceID, mode string, selected []string, snapDigest string, diffs []IndexerFieldDiff) string {
	sel := append([]string{}, selected...)
	sort.Strings(sel)
	raw, _ := json.Marshal(struct {
		Instance string             `json:"instance"`
		Mode     string             `json:"mode"`
		Selected []string           `json:"selected"`
		Snapshot string             `json:"snapshot"`
		Diffs    []IndexerFieldDiff `json:"diffs"`
	}{Instance: instanceID, Mode: mode, Selected: sel, Snapshot: snapDigest, Diffs: diffs})
	return digestOf(raw)
}

// InteropPreviewIndexersSync reads the complete remote indexer set
// through the bound canonical reader, seals it as one indexers
// snapshot and returns the exact first-preview diff for the selected
// mode and indexer scope. Without a bound reader it refuses
// ErrUnsupported: no source wire is invented here. A failed or
// partial read refuses and preserves the last-good active snapshot.
func (s *Service) InteropPreviewIndexersSync(ctx context.Context, actor auth.Actor, in IndexerPreviewInput) (IndexerPreview, error) {
	if s.DB == nil {
		return IndexerPreview{}, ErrUnavailable
	}
	mode, err := membershipMode(in.Mode)
	if err != nil || in.InstanceID == "" || len(in.IndexerSourceIDs) > 500 {
		return IndexerPreview{}, ErrInvalid
	}
	reader := indexerRemoteReader(ctx)
	if reader == nil {
		return IndexerPreview{}, ErrUnsupported
	}
	rec, err := s.findConnection(ctx, in.InstanceID)
	if err != nil {
		return IndexerPreview{}, err
	}
	if rec.State != "supported" || rec.Profile == nil {
		return IndexerPreview{}, ErrUnsupported
	}
	profile := *rec.Profile
	remoteRows, err := reader.FetchIndexers(ctx, in.InstanceID)
	if err != nil || len(remoteRows) > maxIndexerRows {
		return IndexerPreview{}, ErrInvalid
	}
	snap, err := BuildIndexersSnapshot(in.InstanceID, remoteRows, true)
	if err != nil {
		return IndexerPreview{}, err
	}
	var baseline []IndexerRow
	if err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		var berr error
		baseline, berr = s.indexerBaseline(ctx, tx, in.InstanceID)
		return berr
	}); err != nil {
		return IndexerPreview{}, err
	}
	localRows, err := s.indexerLocalState(ctx, in.InstanceID)
	if err != nil {
		return IndexerPreview{}, err
	}
	diffs, err := PlanIndexers(in.InstanceID, mode, in.IndexerSourceIDs, baseline, localRows, snap.Rows)
	if err != nil {
		return IndexerPreview{}, err
	}
	reportDigest := indexerDiffDigest(in.InstanceID, mode, in.IndexerSourceIDs, snap.Digest, diffs)
	now := s.now().UTC()
	subject := digestOf([]byte(fmt.Sprintf("%#v", actor)))
	out := IndexerPreview{
		InstanceID: in.InstanceID, Mode: mode, SnapshotDigest: snap.Digest,
		Diffs: diffs, Complete: true,
		ExpiresAt: now.Add(15 * time.Minute).Format(time.RFC3339),
	}
	err = s.DB.Write(ctx, func(tx *sql.Tx) error {
		if err := s.authorize(ctx, tx, auth.RightProvidersManage); err != nil {
			return err
		}
		q := storedb.New(tx)
		var snapRevision int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(revision), 0) + 1 FROM interop_snapshot WHERE instance_id = ? AND group_code = ?`, in.InstanceID, indexersGroup).Scan(&snapRevision); err != nil {
			return err
		}
		encoded, _ := json.Marshal(snap.Rows)
		snapRow, err := q.InsertInteropSnapshot(ctx, storedb.InsertInteropSnapshotParams{
			Revision: snapRevision, InstanceID: in.InstanceID, GroupCode: indexersGroup,
			ProfileID:       sql.NullString{String: profile.ID, Valid: true},
			ProfileRevision: sql.NullInt64{Int64: int64(profile.AppMajor), Valid: true},
			ScopeDigest:     snap.Digest, ContentDigest: snap.Digest, ObservedAt: now.Unix(),
			Completeness: "complete", State: "staging", RowCount: int64(len(snap.Rows)),
			EncodedBytes:      int64(len(encoded)),
			OriginOperationID: sql.NullInt64{}, OriginBaselineDigest: sql.NullString{},
			OriginSide: "remote",
		})
		if err != nil {
			return err
		}
		evidenceDigest := digestOf([]byte(rec.InstanceID + "|" + profile.ID + "|" + profile.AppBuild))
		for i, row := range snap.Rows {
			raw, _ := json.Marshal(row)
			if err := q.InsertInteropSnapshotItem(ctx, storedb.InsertInteropSnapshotItemParams{
				SnapshotID: snapRow.ID, Ordinal: int64(i), EntityKind: "indexers",
				SourceID: row.SourceID,
				IdentityDigest:     digestOf([]byte(in.InstanceID + "|indexers|" + row.SourceID)),
				TypedObservation:   string(raw), ObservationDigest: digestOf(raw),
			}); err != nil {
				return err
			}
			if _, err := q.FindInteropEntityBySource(ctx, storedb.FindInteropEntityBySourceParams{
				InstanceID: in.InstanceID, EntityKind: "indexers", SourceID: row.SourceID,
			}); err != nil {
				if _, ierr := q.InsertInteropEntity(ctx, storedb.InsertInteropEntityParams{
					Revision: 1, InstanceID: in.InstanceID, EntityKind: "indexers",
					SourceID:           row.SourceID,
					IdentityDigest:     digestOf([]byte(in.InstanceID + "|indexers|" + row.SourceID)),
					CanonicalNamespace: sql.NullString{}, CanonicalID: sql.NullString{},
					SourceIncarnationDigest: sql.NullString{String: evidenceDigest, Valid: true},
					Disposition:             "review", ProfileID: sql.NullString{String: profile.ID, Valid: true},
					ProfileRevision: sql.NullInt64{Int64: int64(profile.AppMajor), Valid: true},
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
		return IndexerPreview{}, err
	}
	return out, nil
}

func indexerFieldID(d IndexerFieldDiff) string { return "indexer:" + d.SourceID }

func (s *Service) indexerEntity(ctx context.Context, tx *sql.Tx, instanceID string, d IndexerFieldDiff) (storedb.InteropEntity, error) {
	q := storedb.New(tx)
	entity, err := q.FindInteropEntityBySource(ctx, storedb.FindInteropEntityBySourceParams{
		InstanceID: instanceID, EntityKind: "indexers", SourceID: d.SourceID,
	})
	if err == nil {
		return entity, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return storedb.InteropEntity{}, err
	}
	return q.InsertInteropEntity(ctx, storedb.InsertInteropEntityParams{
		Revision: 1, InstanceID: instanceID, EntityKind: "indexers",
		SourceID: d.SourceID, IdentityDigest: digestOf([]byte(instanceID + "|indexers|" + d.SourceID)),
		CanonicalNamespace: sql.NullString{}, CanonicalID: sql.NullString{},
		SourceIncarnationDigest: sql.NullString{}, Disposition: "review",
		ProfileID: sql.NullString{}, ProfileRevision: sql.NullInt64{},
		EvidenceDigest: digestOf([]byte(d.SourceID)),
	})
}

type indexerReserve struct {
	opID         int64
	baselineID   int64
	sendID       int64
	auditID1     int64
	itemRevision int64
	correlation  string
	replayed     string
}

// reserveIndexerField reserves one field operation. A replay of the
// same request returns the stored outcome without re-sending; a push
// whose accepted baseline already spent its one send (any request)
// replays instead of spending a second physical send. secretDigest
// binds a supplied write-only secret by hash only.
func (s *Service) reserveIndexerField(ctx context.Context, actor auth.Actor, subject string, in IndexerExecuteInput, previewID int64, d IndexerFieldDiff, desiredDigest, desiredRaw, direction, secretDigest string, nowUnix int64) (indexerReserve, error) {
	var res indexerReserve
	fieldID := indexerFieldID(d)
	fb := digestOf([]byte(fmt.Sprintf("%s|%s|%s|%s|%s", d.SourceID, fieldID, valStr(d.Baseline), desiredDigest, secretDigest)))
	correlation := digestOf([]byte(fmt.Sprintf("%s|%s|%s|%s|%s|%s", in.RequestID, d.SourceID, fieldID, fb, desiredDigest, secretDigest)))
	res.correlation = correlation
	reqKey := digestOf([]byte(in.RequestID + "|" + d.SourceID + "|" + fieldID))[:32]
	payloadD := digestOf([]byte(correlation))
	err := s.DB.Write(ctx, func(tx *sql.Tx) error {
		if err := s.authorize(ctx, tx, auth.RightProvidersManage); err != nil {
			return err
		}
		q := storedb.New(tx)
		if existing, ferr := q.FindInteropOperationRequest(ctx, storedb.FindInteropOperationRequestParams{
			SubjectDigest: subject, Kind: "sync", ResourceNamespace: "indexer_sync",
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
		if direction == "push" {
			var priorState string
			perr := tx.QueryRowContext(ctx, `SELECT s.state FROM interop_send s WHERE s.effect_kind = 'indexer_sync' AND s.baseline_digest = ? AND s.target_source_id = ? AND s.target_instance_id = ? ORDER BY s.id LIMIT 1`,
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
		}
		entity, ferr := s.indexerEntity(ctx, tx, in.instanceID, d)
		if ferr != nil {
			return ferr
		}
		dir := "local_to_remote"
		if direction == "pull" {
			dir = "remote_to_local"
		}
		op, oerr := q.InsertInteropOperation(ctx, storedb.InsertInteropOperationParams{
			Revision: 1, SubjectDigest: subject, Kind: "sync", RequestID: reqKey,
			PayloadDigest: payloadD, ResourceNamespace: "indexer_sync",
			ResourceID: in.instanceID, ExecutionID: sql.NullInt64{},
			PreviewID:   sql.NullInt64{Int64: previewID, Valid: true},
			SelectionID: sql.NullInt64{}, SelectionRevision: sql.NullInt64{}, SelectionDigest: sql.NullString{},
			InstanceID: sql.NullString{String: in.instanceID, Valid: true},
			Direction:  sql.NullString{String: dir, Valid: true},
			FromOwner:  sql.NullString{}, ToOwner: sql.NullString{},
			State: "reserved", Checkpoint: sql.NullString{}, Applied: 0, Total: 1,
			Reason: sql.NullString{}, CreatedAt: nowUnix, UpdatedAt: nowUnix,
		})
		if oerr != nil {
			return oerr
		}
		res.opID = op.ID
		var baselineID int64
		berr := tx.QueryRowContext(ctx, `SELECT id FROM interop_field_baseline WHERE instance_id = ? AND group_code = ? AND entity_id = ? AND field_id = ? AND accepted_baseline_digest = ?`,
			in.instanceID, indexersGroup, entity.ID, fieldID, fb).Scan(&baselineID)
		if errors.Is(berr, sql.ErrNoRows) {
			bl, ierr := q.InsertInteropFieldBaseline(ctx, storedb.InsertInteropFieldBaselineParams{
				Revision: 1, InstanceID: in.instanceID, GroupCode: indexersGroup,
				EntityID: entity.ID, FieldID: fieldID, AcceptedBaselineDigest: fb,
				BaselineValue: sql.NullString{String: desiredRaw, Valid: true},
				LocalRevision: d.LocalRevision, RemoteDigest: sql.NullString{String: desiredDigest, Valid: true},
				State: "known", ManagedScopeID: sql.NullInt64{}, AcceptedByOperationID: op.ID,
			})
			if ierr != nil {
				return ierr
			}
			baselineID = bl.ID
		} else if berr != nil {
			return berr
		}
		res.baselineID = baselineID
		ordinal := int64(0)
		if err := q.InsertInteropOperationItem(ctx, storedb.InsertInteropOperationItemParams{
			OperationID: op.ID, Ordinal: ordinal,
			CanonicalItemNamespace: "indexer", CanonicalItemID: d.PolicyKey,
			SelectedMembershipDigest: fb,
			ExpectedFenceID:          "indexer-sync", ExpectedFenceRevision: 0,
			ExpectedFenceDigest: digestOf([]byte("indexer-sync")),
			Outcome:             "pending", OwnerRef: sql.NullString{}, Revision: 1, Reason: sql.NullString{},
			SyncFieldBaselineID: sql.NullInt64{Int64: baselineID, Valid: true},
			SyncFieldID:         sql.NullString{String: fieldID, Valid: true},
			SyncDirection:       sql.NullString{String: direction, Valid: true},
			AuditSequence:       0, AuditState: sql.NullString{}, LastAuditID: sql.NullInt64{},
		}); err != nil {
			return err
		}
		var sendID sql.NullInt64
		if direction == "push" {
			send, serr := q.ReserveInteropSend(ctx, storedb.ReserveInteropSendParams{
				OperationID: op.ID, ItemOrdinal: ordinal, EffectOrdinal: 0,
				EffectKind: "indexer_sync", TargetInstanceID: in.instanceID,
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
			sendID = sql.NullInt64{Int64: send.ID, Valid: true}
		}
		if direction == "push" {
			eventDigest := digestOf([]byte(fmt.Sprintf("%d|0|1|%s|reserved|%s", op.ID, correlation, direction)))
			audit, aerr := q.InsertInteropWriteAudit(ctx, storedb.InsertInteropWriteAuditParams{
				OperationID: op.ID, ItemOrdinal: ordinal, TransitionSequence: 1,
				PreviousSequence: sql.NullInt64{}, PreviousAuditID: sql.NullInt64{},
				SendID: sendID, FieldBaselineID: baselineID, FieldID: fieldID, Direction: direction,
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
		} else {
			res.itemRevision = 1
		}
		return nil
	})
	return res, err
}

func (s *Service) finishIndexerField(ctx context.Context, actor auth.Actor, res indexerReserve, d IndexerFieldDiff, desiredDigest, direction, outcome string, nowUnix int64) error {
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		if err := s.authorize(ctx, tx, auth.RightProvidersManage); err != nil {
			return err
		}
		q := storedb.New(tx)
		if direction == "push" && res.sendID > 0 {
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
		}
		seq := int64(2)
		prevSeq := sql.NullInt64{Int64: 1, Valid: true}
		prevAudit := sql.NullInt64{Int64: res.auditID1, Valid: true}
		fromSeq := int64(1)
		if direction == "pull" {
			seq = 1
			prevSeq = sql.NullInt64{}
			prevAudit = sql.NullInt64{}
			fromSeq = 0
		}
		eventDigest := digestOf([]byte(fmt.Sprintf("%d|0|%d|%s|%s|%s", res.opID, seq, res.correlation, direction, outcome)))
		observed := sql.NullString{}
		if outcome == "applied" {
			observed = sql.NullString{String: desiredDigest, Valid: true}
		}
		audit2, aerr := q.InsertInteropWriteAudit(ctx, storedb.InsertInteropWriteAuditParams{
			OperationID: res.opID, ItemOrdinal: 0, TransitionSequence: seq,
			PreviousSequence: prevSeq, PreviousAuditID: prevAudit,
			SendID:          sql.NullInt64{Int64: res.sendID, Valid: direction == "push" && res.sendID > 0},
			FieldBaselineID: res.baselineID, FieldID: indexerFieldID(d), Direction: direction,
			BeforeDigest: valStr(d.Baseline), DesiredDigest: desiredDigest,
			ObservedAfterDigest: observed, State: outcome,
			Reason: sql.NullString{}, At: nowUnix, EventDigest: eventDigest,
		})
		if aerr != nil {
			return aerr
		}
		hn, herr := q.CASInteropItemAuditHead(ctx, storedb.CASInteropItemAuditHeadParams{
			AuditSequence: seq, AuditState: sql.NullString{String: outcome, Valid: true},
			LastAuditID: sql.NullInt64{Int64: audit2.ID, Valid: true}, OperationID: res.opID, Ordinal: 0,
			Revision: res.itemRevision, AuditSequence2: fromSeq,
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

// validIndexerSecret reports whether supplied credential material
// fits the original writer grammar for one kind. Bounds mirror the
// source owner's validation; the bound writer revalidates.
func validIndexerSecret(kind, secret, secret2 string) bool {
	switch indexerSecretKind(kind) {
	case "pair":
		return secret != "" && secret2 != "" && len(secret) <= 512 && len(secret2) <= 512 &&
			!strings.ContainsAny(secret, ":\r\n\x00") && !strings.ContainsAny(secret2, "\r\n\x00")
	case "apiKey":
		return secret != "" && secret2 == "" && len(secret) <= 512 &&
			!strings.ContainsAny(secret, "\r\n\x00")
	}
	return false
}

func indexerSecretDigest(secret, secret2 string) string {
	if secret == "" && secret2 == "" {
		return ""
	}
	return digestOf([]byte(secret + "\x00" + secret2))
}

// InteropExecuteIndexersSync executes one sealed preview. Current
// local state and the sealed snapshot are re-planned and the diff
// digest recomputed: any drift or scope change since the preview
// refuses as stale. Indexers progress independently; one failure
// never rolls back siblings.
func (s *Service) InteropExecuteIndexersSync(ctx context.Context, actor auth.Actor, in IndexerExecuteInput) (IndexerOperation, error) {
	if s.DB == nil {
		return IndexerOperation{}, ErrUnavailable
	}
	mode, err := membershipMode(in.Mode)
	if err != nil || !validRequestID(in.RequestID) || len(in.Decisions) > 500 || len(in.IndexerSourceIDs) > 500 {
		return IndexerOperation{}, ErrInvalid
	}
	previewID, err := parsePositive(in.PreviewID)
	if err != nil {
		return IndexerOperation{}, ErrInvalid
	}
	previewRev, err := strconv.ParseInt(in.ExpectedPreviewRevision, 10, 64)
	if err != nil || previewRev <= 0 {
		return IndexerOperation{}, ErrInvalid
	}
	now := s.now().UTC()
	subject := digestOf([]byte(fmt.Sprintf("%#v", actor)))

	var preview storedb.InteropPreview
	var remoteRows, baselineRows []IndexerRow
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
		remoteRows, rerr = s.indexerSnapshotRows(ctx, tx, pv.SnapshotID.Int64)
		if rerr != nil {
			return rerr
		}
		baselineRows, rerr = s.indexerBaseline(ctx, tx, pv.InstanceID)
		return rerr
	})
	if err != nil {
		return IndexerOperation{}, err
	}
	in.instanceID = preview.InstanceID
	localRows, err := s.indexerLocalState(ctx, preview.InstanceID)
	if err != nil {
		return IndexerOperation{}, err
	}
	snap, err := BuildIndexersSnapshot(preview.InstanceID, remoteRows, true)
	if err != nil {
		return IndexerOperation{}, err
	}
	diffs, err := PlanIndexers(preview.InstanceID, mode, in.IndexerSourceIDs, baselineRows, localRows, remoteRows)
	if err != nil {
		return IndexerOperation{}, err
	}
	if indexerDiffDigest(preview.InstanceID, mode, in.IndexerSourceIDs, snap.Digest, diffs) != preview.ReportDigest {
		return IndexerOperation{}, ErrConflict
	}
	remoteBy := map[string]IndexerRow{}
	for _, r := range remoteRows {
		remoteBy[r.SourceID] = r
	}
	localBy := map[string]IndexerLocalRow{}
	for _, r := range localRows {
		localBy[r.Key] = r
	}

	decisionBy := map[string]IndexerDecision{}
	for _, dec := range in.Decisions {
		if dec.SourceID == "" {
			return IndexerOperation{}, ErrInvalid
		}
		decisionBy[dec.SourceID] = dec
	}

	out := IndexerOperation{ID: in.PreviewID, Revision: "1", State: "complete"}
	blockers := 0
	for _, d := range diffs {
		if d.Change == "unchanged" {
			continue
		}
		outcome := IndexerFieldOutcome{SourceID: d.SourceID, Name: d.Name, IndexerKey: d.IndexerKey, Action: d.Action}
		dec, hasDec := decisionBy[d.SourceID]
		choice := ""
		if hasDec {
			choice = dec.Choice
		}
		action := d.Action
		deleteConfirm := false
		switch choice {
		case "keep_remote", "confirm_soft_delete":
			action = "pull"
			deleteConfirm = choice == "confirm_soft_delete"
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
		case "needs_confirm_soft_delete":
			outcome.Outcome = "blocked"
			outcome.Reason = "needs_confirm_soft_delete"
			blockers++
		case "blocked_unsupported":
			outcome.Outcome = "blocked"
			if len(d.Unsupported) > 0 {
				outcome.Reason = d.Unsupported[0]
			} else {
				outcome.Reason = "unsupported_indexer"
			}
			blockers++
		default:
			o, reason := s.applyIndexerField(ctx, actor, subject, in, previewID, d, action, deleteConfirm, dec, remoteBy, localBy, now.Unix())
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
		if err := s.authorize(ctx, tx, auth.RightProvidersManage); err != nil {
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
			InstanceID: preview.InstanceID, GroupCode: indexersGroup,
			SnapshotID: preview.SnapshotID.Int64, SnapshotRevision: snapRev, ScopeDigest: snap.Digest,
		})
	}); err != nil {
		return IndexerOperation{}, err
	}
	return out, nil
}

func (s *Service) applyIndexerField(ctx context.Context, actor auth.Actor, subject string, in IndexerExecuteInput, previewID int64, d IndexerFieldDiff, direction string, deleteConfirm bool, dec IndexerDecision, remoteBy map[string]IndexerRow, localBy map[string]IndexerLocalRow, nowUnix int64) (string, string) {
	if direction == "pull" {
		if indexerLocalWriter(ctx) == nil {
			return "stopped", "no_local_writer"
		}
		local, lok := localBy[d.SourceID]
		if deleteConfirm {
			if d.Action != "needs_confirm_soft_delete" {
				return "blocked", "nothing_to_confirm"
			}
			if !lok {
				return "blocked", "blocked_unmapped"
			}
			desiredDigest := digestOf([]byte("delete|" + d.SourceID + "|" + valStr(d.Baseline) + "|" + indexerDigest(local.Row)))
			desiredRaw := `{"delete":` + strconv.Quote(d.SourceID) + `}`
			res, err := s.reserveIndexerField(ctx, actor, subject, in, previewID, d, desiredDigest, desiredRaw, "pull", "", nowUnix)
			if err != nil {
				if errors.Is(err, ErrConflict) {
					return "blocked", "revision_conflict"
				}
				return "rejected", "reserve_failed"
			}
			if res.replayed != "" {
				return res.replayed, "replayed"
			}
			werr := indexerLocalWriter(ctx).ApplyLocalIndexer(ctx, IndexerLocalWrite{
				SourceID: d.SourceID, IndexerKey: d.IndexerKey,
				LocalID: local.LocalID, ExpectedRevision: local.Revision,
				Delete: true, SecretAction: "skip", CorrelationDigest: res.correlation,
			})
			outcome := "applied"
			if werr != nil {
				outcome = "rejected"
			}
			if ferr := s.finishIndexerField(ctx, actor, res, d, desiredDigest, "pull", outcome, nowUnix); ferr != nil {
				return "unknown", "finish_failed"
			}
			if outcome == "applied" {
				return outcome, ""
			}
			return outcome, "local_rejected"
		}
		desired, rok := remoteBy[d.SourceID]
		if !rok {
			return "blocked", "blocked_unmapped"
		}
		if issues := indexerIssues(desired); len(issues) > 0 {
			return "blocked", issues[0]
		}
		if len(desired.Unsupported) > 0 {
			return "blocked", desired.Unsupported[0]
		}
		secretAction := "keep"
		secretDigest := ""
		if dec.Secret != "" || dec.Secret2 != "" {
			if !validIndexerSecret(desired.Kind, dec.Secret, dec.Secret2) {
				return "blocked", "invalid_secret"
			}
			secretAction = "set"
			secretDigest = indexerSecretDigest(dec.Secret, dec.Secret2)
		} else if !lok {
			// A pull-create needs a usable secret: masked remote
			// text never supplies one. Explicit skip is the
			// owner's skip decision, handled before this point.
			return "blocked", "secret_missing"
		}
		desiredDigest := indexerDigest(desired)
		desiredRaw, _ := json.Marshal(desired)
		res, err := s.reserveIndexerField(ctx, actor, subject, in, previewID, d, desiredDigest, string(desiredRaw), "pull", secretDigest, nowUnix)
		if err != nil {
			if errors.Is(err, ErrConflict) {
				return "blocked", "revision_conflict"
			}
			return "rejected", "reserve_failed"
		}
		if res.replayed != "" {
			return res.replayed, "replayed"
		}
		lid, lrev := int64(0), int64(0)
		if lok {
			lid, lrev = local.LocalID, local.Revision
		}
		werr := indexerLocalWriter(ctx).ApplyLocalIndexer(ctx, IndexerLocalWrite{
			SourceID: d.SourceID, IndexerKey: d.IndexerKey,
			LocalID: lid, ExpectedRevision: lrev, Row: desired,
			SecretAction: secretAction, Secret: dec.Secret, Secret2: dec.Secret2,
			CorrelationDigest: res.correlation,
		})
		outcome := "applied"
		if werr != nil {
			outcome = "rejected"
		}
		if ferr := s.finishIndexerField(ctx, actor, res, d, desiredDigest, "pull", outcome, nowUnix); ferr != nil {
			return "unknown", "finish_failed"
		}
		if outcome == "applied" {
			return outcome, ""
		}
		return outcome, "local_rejected"
	}
	// push
	if indexerRemoteSender(ctx) == nil {
		return "stopped", "no_remote_sender"
	}
	local, lok := localBy[d.SourceID]
	if !lok {
		return "blocked", "blocked_unmapped"
	}
	desired := local.Row
	if issues := indexerIssues(desired); len(issues) > 0 {
		return "blocked", issues[0]
	}
	if desired.SecretState != "configured" {
		return "blocked", "secret_missing"
	}
	desiredDigest := indexerDigest(desired)
	desiredRaw, _ := json.Marshal(desired)
	res, err := s.reserveIndexerField(ctx, actor, subject, in, previewID, d, desiredDigest, string(desiredRaw), "push", "", nowUnix)
	if err != nil {
		if errors.Is(err, ErrConflict) {
			return "blocked", "revision_conflict"
		}
		return "rejected", "reserve_failed"
	}
	if res.replayed != "" {
		return res.replayed, "replayed"
	}
	sendErr := indexerRemoteSender(ctx).SendIndexer(ctx, IndexerRemoteWrite{
		InstanceID: in.instanceID, SourceID: d.SourceID, IndexerKey: d.IndexerKey,
		Row: desired, DesiredDigest: desiredDigest,
		BaselineDigest:    digestOf([]byte(fmt.Sprintf("%s|%s|%s|%s|", d.SourceID, indexerFieldID(d), valStr(d.Baseline), desiredDigest))),
		CorrelationDigest: res.correlation, SecretConfigured: true,
	})
	outcome := "applied"
	if sendErr != nil {
		outcome = "unknown"
	}
	if ferr := s.finishIndexerField(ctx, actor, res, d, desiredDigest, "push", outcome, nowUnix); ferr != nil {
		return "unknown", "finish_failed"
	}
	if outcome == "applied" {
		return outcome, ""
	}
	return outcome, "send_unknown"
}
