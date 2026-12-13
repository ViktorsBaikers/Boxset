package interop

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// Client reconcile in four modes over one complete remote snapshot.
// Identity is the remote source id joined to a local client_config row
// through the interop entity mapping (canonical client id); a local
// client with no mapping is the "local:<id>" unmanaged sentinel and is
// retained untouched in every mode — sync never overwrites an
// unmanaged configured client. Rows carry configuration only: kind,
// origin, policy flags, non-secret settings and the secret STATE
// (configured|missing per credential field). A secret value is
// write-only: it enters only an execute decision, rides only to the
// bound local writer in memory, and is never persisted in a snapshot,
// diff, audit row, response or event (digests cover its hash at most).
// Pull writes only through the bound original client writer seam
// (configuration-adoption SLICE-014); push writes only through the
// bound remote sender, at most one physical send per accepted
// baseline. A nil writer, sender or reader stops the effect
// truthfully with zero sends and nothing spent. Remote deletion of a
// baselined client is a soft-delete confirmation, never automatic.
// Sync never grabs, imports media or cleans anything up: it writes
// client configuration only, through the two seams above.
//
// Category isolation: the download category is not part of the managed
// grammar. ClientRow has no category field, a "category" settings key
// is refused at snapshot build, category is never diffed, serialized
// or sent in either direction, and the local category column is read
// only to be left untouched. Enabling a category-bearing client
// (qbittorrent, sabnzbd) additionally requires fresh evidence, from
// the bound category checker (SLICE-014 CategoryCheck), that the
// Boxset category is distinct from every connected instance: missing
// or unknown evidence blocks, an equal category blocks, and the check
// is re-run at execute so a late change blocks before any write.
//
// Production seams still unbuilt (evidenced blockers, not stubs):
// configuration-adoption SLICE-014 owns the canonical client
// schema/secret writer, the remote client translation (which drops
// category before translation) and CategoryCheck. No such producer
// exists in this tree yet; until the bound reader lands, preview
// refuses ErrUnsupported instead of inventing a source wire, and
// until the checker is bound, every category-bearing pull/push is
// blocked as category_unknown. The admitted field grammar below
// mirrors the original backend schema (client.ConfigSchema) and its
// validation bounds; the bound writer revalidates.

const clientsGroup = "clients"

const maxClientRows = 5000

// admittedClientKinds is the original backend implementation
// inventory (client.ClientKind). Any other implementation is
// unsupported, never coerced.
var admittedClientKinds = map[string]bool{
	"qbittorrent": true, "sabnzbd": true, "torrent_blackhole": true,
}

// ClientSecretState is the non-secret credential state of one field:
// configured|missing. It never carries a secret value.
type ClientSecretState struct {
	Field string `json:"field"`
	State string `json:"state"`
}

// ClientRow is one client configuration in canonical shape. It has no
// category field by construction: category can neither be stored in
// a snapshot nor cross this seam in either direction.
type ClientRow struct {
	SourceID                 string              `json:"sourceId"`
	Kind                     string              `json:"kind"`
	Name                     string              `json:"name"`
	Implementation           string              `json:"implementation"`
	Version                  string              `json:"version"`
	APIVersion               string              `json:"apiVersion"`
	Enabled                  bool                `json:"enabled"`
	Priority                 int                 `json:"priority"`
	OriginScheme             string              `json:"originScheme"`
	OriginHost               string              `json:"originHost"`
	OriginPort               int                 `json:"originPort"`
	TLSPinSPKI               string              `json:"tlsPinSpki,omitempty"`
	RemoveCompletedDownloads *bool               `json:"removeCompletedDownloads,omitempty"`
	RemoveFailedDownloads    *bool               `json:"removeFailedDownloads,omitempty"`
	Settings                 map[string]string   `json:"settings,omitempty"`
	Secrets                  []ClientSecretState `json:"secrets,omitempty"`
	Unsupported              []string            `json:"unsupported,omitempty"`
}

// ClientKey is the planner identity of one client: its source id.
func ClientKey(r ClientRow) string { return "client:" + r.SourceID }

func clientLabel(r ClientRow) string {
	if r.Name != "" {
		return r.Name
	}
	return r.SourceID
}

func clientDigest(r ClientRow) string {
	raw, _ := json.Marshal(r)
	return digestOf(raw)
}

// clientSecretFields returns the required credential fields of one
// admitted kind, mirroring client.defaultSchema: qbittorrent seals a
// username/password pair, sabnzbd one apiKey, torrent_blackhole none.
func clientSecretFields(kind string) []string {
	switch kind {
	case "qbittorrent":
		return []string{"username", "password"}
	case "sabnzbd":
		return []string{"apiKey"}
	}
	return nil
}

// clientCategoryBearing reports whether one kind carries a download
// category in its original schema. Only these kinds need the
// distinctness evidence before a sync write may enable.
func clientCategoryBearing(kind string) bool {
	return kind == "qbittorrent" || kind == "sabnzbd"
}

// clientIssues reports why one row cannot be written through the
// original backend client writer: unknown implementation, field
// values outside the admitted schema bounds, an unadmitted setting, or
// an unusable secret state. Empty means the row is admissible for
// planning (the bound writer still revalidates in its own
// transaction).
func clientIssues(r ClientRow) []string {
	var out []string
	add := func(code string) { out = appendUnique(out, code) }
	if !admittedClientKinds[r.Kind] {
		add("implementation_unknown")
	}
	switch {
	case r.Name == "":
		add("name_missing")
	case len(r.Name) > 256:
		add("name_over_capability")
	}
	if len(r.Implementation) < 1 || len(r.Implementation) > 128 ||
		len(r.Version) < 1 || len(r.Version) > 128 ||
		len(r.APIVersion) < 1 || len(r.APIVersion) > 128 {
		add("implementation_incomplete")
	}
	if r.Priority < 1 || r.Priority > 1000 {
		add("priority_out_of_range")
	}
	if r.OriginScheme != "http" && r.OriginScheme != "https" {
		add("origin_scheme_invalid")
	}
	if len(r.OriginHost) < 1 || len(r.OriginHost) > 255 {
		add("origin_host_invalid")
	}
	if r.OriginPort < 1 || r.OriginPort > 65535 {
		add("origin_port_out_of_range")
	}
	if r.TLSPinSPKI != "" {
		if raw, err := base64.StdEncoding.DecodeString(r.TLSPinSPKI); err != nil || len(raw) != 32 {
			add("tls_pin_invalid")
		}
	}
	admittedSettings := clientSettingsFields(r.Kind)
	for key, value := range r.Settings {
		if key == "category" {
			// Category is never a managed setting: its presence means
			// the translation did not isolate it, so the row blocks.
			add("category_in_settings")
			continue
		}
		if !admittedSettings[key] {
			add("settings_unknown_field")
		}
		if len(key) > 128 || len(value) > 4096 {
			add("settings_over_capability")
		}
	}
	if r.Kind == "torrent_blackhole" && r.Settings["watchDirectory"] == "" {
		add("watch_directory_missing")
	}
	required := clientSecretFields(r.Kind)
	byField := map[string]string{}
	for _, s := range r.Secrets {
		byField[s.Field] = s.State
	}
	for _, field := range required {
		state, ok := byField[field]
		switch {
		case !ok:
			add("secret_field_missing")
		case state != "configured" && state != "missing":
			add("secret_state_unknown")
		}
	}
	for _, s := range r.Secrets {
		known := false
		for _, field := range required {
			if s.Field == field {
				known = true
			}
		}
		if !known {
			add("secret_field_unknown")
		}
	}
	return out
}

// clientSettingsFields is the admitted non-secret settings inventory
// per kind, mirroring the original backend schema field list with
// secret and category fields removed.
func clientSettingsFields(kind string) map[string]bool {
	switch kind {
	case "qbittorrent":
		return map[string]bool{"startPaused": true}
	case "sabnzbd":
		return map[string]bool{}
	case "torrent_blackhole":
		return map[string]bool{"watchDirectory": true, "watchRelativePath": true, "readOnly": true}
	}
	return map[string]bool{}
}

// ClientSnapshot is a sorted, digested complete client set.
type ClientSnapshot struct {
	InstanceID string
	Rows       []ClientRow
	Digest     string
	Complete   bool
}

// BuildClientsSnapshot validates and digests a complete client set.
// A non-complete set, a duplicate source id, an over-bound set, or a
// row carrying a category settings key is refused: partial input
// never activates as an empty set, and category never enters a
// snapshot. Capability violations (unknown implementation,
// out-of-range policy) are unsupported reasons recorded on the row
// instead.
func BuildClientsSnapshot(instanceID string, rows []ClientRow, complete bool) (ClientSnapshot, error) {
	if instanceID == "" || len(instanceID) > 128 || !complete || len(rows) > maxClientRows {
		return ClientSnapshot{}, ErrInvalid
	}
	sorted := make([]ClientRow, len(rows))
	copy(sorted, rows)
	sort.Slice(sorted, func(i, j int) bool { return ClientKey(sorted[i]) < ClientKey(sorted[j]) })
	var b strings.Builder
	seen := map[string]bool{}
	for _, r := range sorted {
		if r.SourceID == "" || len(r.SourceID) > 128 ||
			r.Name == "" || len(r.Name) > 256 || !utf8.ValidString(r.Name) ||
			len(r.OriginHost) > 255 || !utf8.ValidString(r.OriginHost) ||
			len(r.Settings) > 64 || seen[ClientKey(r)] {
			return ClientSnapshot{}, ErrInvalid
		}
		for key, value := range r.Settings {
			if key == "category" || len(key) > 128 || len(value) > 4096 ||
				!utf8.ValidString(key) || !utf8.ValidString(value) {
				return ClientSnapshot{}, ErrInvalid
			}
		}
		seen[ClientKey(r)] = true
		b.WriteString(clientDigest(r))
		b.WriteByte('\n')
	}
	return ClientSnapshot{InstanceID: instanceID, Rows: sorted, Digest: digestOf([]byte(b.String())), Complete: true}, nil
}

// ClientLocalRow is the current canonical client joined to a remote
// source id, or to the "local:<id>" unmanaged sentinel. Category is
// the local download category, kept outside Row: it is never diffed,
// serialized or sent, and sync writes never change it.
type ClientLocalRow struct {
	Key      string
	SourceID string
	LocalID  string
	Revision int64
	Row      ClientRow
	Category string
	Mapped   bool
}

// ClientFieldChange is one structural field difference for preview.
// Values are non-secret configuration text only; category is never a
// field here.
type ClientFieldChange struct {
	Field  string `json:"field"`
	Local  string `json:"local,omitempty"`
	Remote string `json:"remote,omitempty"`
}

// ClientFieldDiff is one planned whole-client change with its mode
// action. Baseline/Local/Remote are content digests; nil is unknown
// (absent on that side), never a known-empty client. CategoryBlock is
// the category-evidence verdict at preview time ("" when clear); it
// is rechecked at execute and never widens the action.
type ClientFieldDiff struct {
	SourceID        string              `json:"sourceId"`
	Name            string              `json:"name"`
	ClientKey       string              `json:"clientKey"`
	PolicyKey       string              `json:"policyKey"`
	Baseline        *string             `json:"baseline"`
	Local           *string             `json:"local"`
	Remote          *string             `json:"remote"`
	Change          string              `json:"change"` // unchanged|remote_only|local_only|both_changed|unmanaged
	Action          string              `json:"action"` // none|pull|push|conflict|needs_confirm_soft_delete|blocked_unsupported|none_retained|skip_mode
	Mapped          bool                `json:"mapped"`
	Unmanaged       bool                `json:"unmanaged"`
	LocalID         string              `json:"localId,omitempty"`
	LocalRevision   int64               `json:"localRevision,omitempty"`
	CategoryBearing bool                `json:"categoryBearing,omitempty"`
	CategoryBlock   string              `json:"categoryBlock,omitempty"`
	SecretRequired  bool                `json:"secretRequired,omitempty"`
	LocalSecrets    []ClientSecretState `json:"localSecrets,omitempty"`
	RemoteSecrets   []ClientSecretState `json:"remoteSecrets,omitempty"`
	Unsupported     []string            `json:"unsupported,omitempty"`
	Fields          []ClientFieldChange `json:"fields,omitempty"`
	Row             *ClientRow          `json:"row,omitempty"`
}

func clientOptBool(b *bool) string {
	if b == nil {
		return ""
	}
	return strconv.FormatBool(*b)
}

func clientFieldChanges(local, remote ClientRow) []ClientFieldChange {
	var out []ClientFieldChange
	add := func(field string, l, r string) {
		if l != r {
			out = append(out, ClientFieldChange{Field: field, Local: l, Remote: r})
		}
	}
	b := strconv.FormatBool
	add("kind", local.Kind, remote.Kind)
	add("name", local.Name, remote.Name)
	add("implementation", local.Implementation, remote.Implementation)
	add("version", local.Version, remote.Version)
	add("apiVersion", local.APIVersion, remote.APIVersion)
	add("enabled", b(local.Enabled), b(remote.Enabled))
	add("priority", strconv.Itoa(local.Priority), strconv.Itoa(remote.Priority))
	add("originScheme", local.OriginScheme, remote.OriginScheme)
	add("originHost", local.OriginHost, remote.OriginHost)
	add("originPort", strconv.Itoa(local.OriginPort), strconv.Itoa(remote.OriginPort))
	add("tlsPinSpki", local.TLSPinSPKI, remote.TLSPinSPKI)
	add("removeCompletedDownloads", clientOptBool(local.RemoveCompletedDownloads), clientOptBool(remote.RemoveCompletedDownloads))
	add("removeFailedDownloads", clientOptBool(local.RemoveFailedDownloads), clientOptBool(remote.RemoveFailedDownloads))
	keys := map[string]bool{}
	for k := range local.Settings {
		keys[k] = true
	}
	for k := range remote.Settings {
		keys[k] = true
	}
	sortedKeys := make([]string, 0, len(keys))
	for k := range keys {
		sortedKeys = append(sortedKeys, k)
	}
	sort.Strings(sortedKeys)
	for _, k := range sortedKeys {
		if k == "category" {
			continue // never surfaced in a diff
		}
		add("settings."+k, local.Settings[k], remote.Settings[k])
	}
	secretState := func(r ClientRow, field string) string {
		for _, s := range r.Secrets {
			if s.Field == field {
				return s.State
			}
		}
		return ""
	}
	secretFields := map[string]bool{}
	for _, s := range local.Secrets {
		secretFields[s.Field] = true
	}
	for _, s := range remote.Secrets {
		secretFields[s.Field] = true
	}
	sortedSecrets := make([]string, 0, len(secretFields))
	for f := range secretFields {
		sortedSecrets = append(sortedSecrets, f)
	}
	sort.Strings(sortedSecrets)
	for _, f := range sortedSecrets {
		add("secret."+f, secretState(local, f), secretState(remote, f))
	}
	return out
}

// PlanClients computes per-client diffs for the selected mode and
// client scope (empty selected means every discovered client). The
// first sync adopts the local row as baseline, so only remote
// movement shows. A remote-only client plans as a pull-create; a
// remote deletion of a baselined client needs an explicit
// soft-delete confirmation; an unsupported implementation or field
// on the desired side blocks the write. It performs no I/O and
// writes nothing, and category is part of no digest, field or row.
func PlanClients(instanceID, mode string, selected []string, baseline []ClientRow, local []ClientLocalRow, remote []ClientRow) ([]ClientFieldDiff, error) {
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
	baseBy := map[string]ClientRow{}
	for _, r := range baseline {
		baseBy[r.SourceID] = r
	}
	remoteBy := map[string]ClientRow{}
	for _, r := range remote {
		remoteBy[r.SourceID] = r
	}
	localBy := map[string]ClientLocalRow{}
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
	digestPtr := func(row ClientRow, ok bool) *string {
		if !ok {
			return nil
		}
		// Clone the slice first: row Secrets may share storage with
		// the caller's baseline, local or remote rows.
		secrets := make([]ClientSecretState, len(row.Secrets))
		copy(secrets, row.Secrets)
		for i := range secrets {
			secrets[i].State = ""
		}
		row.Secrets = secrets
		d := clientDigest(row)
		return &d
	}
	diffs := make([]ClientFieldDiff, 0, len(sortedKeys))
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
			name = clientLabel(rRow)
		}
		if name == "" && bOK {
			name = clientLabel(bRow)
		}
		if name == "" && lOK {
			name = lRow.Row.Name
		}
		if strings.HasPrefix(id, "local:") {
			name = strings.TrimPrefix(id, "local:")
		}
		d := ClientFieldDiff{
			SourceID: id, Name: name, ClientKey: id,
			PolicyKey: instanceID + "|client|" + id,
			Mapped:    lOK && !strings.HasPrefix(id, "local:"), Unmanaged: unmanaged,
		}
		if rOK {
			row := rRow
			d.Row = &row
			d.RemoteSecrets = rRow.Secrets
			d.SecretRequired = len(clientSecretFields(rRow.Kind)) > 0
			d.CategoryBearing = clientCategoryBearing(rRow.Kind)
		}
		if lOK {
			d.LocalID = lRow.LocalID
			d.LocalRevision = lRow.Revision
			d.LocalSecrets = lRow.Row.Secrets
			if !rOK {
				d.SecretRequired = len(clientSecretFields(lRow.Row.Kind)) > 0
				d.CategoryBearing = clientCategoryBearing(lRow.Row.Kind)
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
			for _, code := range clientIssues(rRow) {
				remoteIssues = appendUnique(remoteIssues, code)
			}
			d.Unsupported = append(d.Unsupported, remoteIssues...)
		}
		if d.Mapped {
			localIssues = clientIssues(lRow.Row)
			for _, code := range localIssues {
				d.Unsupported = appendUnique(d.Unsupported, code)
			}
		}
		if d.Mapped && rOK {
			d.Fields = clientFieldChanges(lRow.Row, rRow)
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

// ClientLocalWrite is one whole-client apply through the bound
// original writer. Secrets maps each credential field to write-only
// usable material: valid only with SecretAction "set", carried in
// memory to the writer, and never persisted, returned or logged by
// this branch. "keep" retains the stored credentials. Delete is the
// confirmed soft-delete of the local client configuration only; the
// local download category is never part of a write in either
// direction.
type ClientLocalWrite struct {
	SourceID          string
	ClientKey         string
	LocalID           string
	ExpectedRevision  int64
	Row               ClientRow
	Delete            bool
	SecretAction      string
	Secrets           map[string]string
	CorrelationDigest string
}

// ClientLocalWriter is the bound original client writer seam
// (configuration-adoption SLICE-014 canonical writer in production
// composition). Nil means no writer is bound: pull stops truthfully
// and spends nothing.
type ClientLocalWriter interface {
	ApplyLocalClient(ctx context.Context, w ClientLocalWrite) error
}

// ClientRemoteWrite is one physical remote send through the bound
// sender. Row carries the whole desired non-secret, category-free
// configuration; SecretsConfigured states only that every required
// local credential is configured — no secret value crosses this seam.
type ClientRemoteWrite struct {
	InstanceID        string
	SourceID          string
	ClientKey         string
	Row               ClientRow
	DesiredDigest     string
	BaselineDigest    string
	CorrelationDigest string
	SecretsConfigured bool
}

// ClientRemoteSender is the bound remote client writer seam. Nil
// means push stops truthfully and spends nothing.
type ClientRemoteSender interface {
	SendClient(ctx context.Context, w ClientRemoteWrite) error
}

// ClientRemoteReader is the bound canonical remote client reader
// (configuration-adoption SLICE-014 translation, which drops
// category). It returns translated non-secret, category-free rows
// only; a nil reader means no canonical source translation is bound
// and preview refuses ErrUnsupported rather than inventing a source
// wire.
type ClientRemoteReader interface {
	FetchClients(ctx context.Context, instanceID string) ([]ClientRow, error)
}

// ClientCategoryCheck is the distinctness evidence for one instance:
// Known reports that category evidence was actually gathered from
// every connected instance; Distinct reports that no connected
// instance shares the Boxset category. Unknown evidence is a block,
// never an assumption of distinctness.
type ClientCategoryCheck struct {
	Known    bool
	Distinct bool
}

// ClientCategoryChecker is the bound SLICE-014 CategoryCheck seam.
// Nil means no evidence source is bound: every category-bearing
// write blocks as category_unknown.
type ClientCategoryChecker interface {
	CheckClientCategory(ctx context.Context, instanceID string) (ClientCategoryCheck, error)
}

// clientCategoryBlock maps evidence to its block code: "" when the
// write may proceed, category_unknown when evidence is missing or
// the check failed, category_not_distinct when a connected instance
// shares the Boxset category.
func clientCategoryBlock(check ClientCategoryCheck, err error) string {
	if err != nil || !check.Known {
		return "category_unknown"
	}
	if !check.Distinct {
		return "category_not_distinct"
	}
	return ""
}

type clientSeamsKey struct{}

type clientSeams struct {
	local   ClientLocalWriter
	remote  ClientRemoteSender
	reader  ClientRemoteReader
	checker ClientCategoryChecker
}

// WithClientWriters binds the client writers, remote reader and
// category checker for one request.
func WithClientWriters(ctx context.Context, local ClientLocalWriter, remote ClientRemoteSender, reader ClientRemoteReader, checker ClientCategoryChecker) context.Context {
	return context.WithValue(ctx, clientSeamsKey{}, clientSeams{local: local, remote: remote, reader: reader, checker: checker})
}

func clientLocalWriter(ctx context.Context) ClientLocalWriter {
	if w, ok := ctx.Value(clientSeamsKey{}).(clientSeams); ok {
		return w.local
	}
	return nil
}

func clientRemoteSender(ctx context.Context) ClientRemoteSender {
	if w, ok := ctx.Value(clientSeamsKey{}).(clientSeams); ok {
		return w.remote
	}
	return nil
}

func clientRemoteReader(ctx context.Context) ClientRemoteReader {
	if w, ok := ctx.Value(clientSeamsKey{}).(clientSeams); ok {
		return w.reader
	}
	return nil
}

func clientCategoryChecker(ctx context.Context) ClientCategoryChecker {
	if w, ok := ctx.Value(clientSeamsKey{}).(clientSeams); ok {
		return w.checker
	}
	return nil
}

// clientCategoryCheck runs the bound checker once; an unbound checker
// or a failed check is unknown evidence, never distinctness.
func clientCategoryCheck(ctx context.Context, instanceID string) ClientCategoryCheck {
	checker := clientCategoryChecker(ctx)
	if checker == nil {
		return ClientCategoryCheck{}
	}
	check, err := checker.CheckClientCategory(ctx, instanceID)
	if err != nil {
		return ClientCategoryCheck{}
	}
	return check
}

// annotateClientCategory marks every category-bearing pull/push diff
// with its evidence block. It runs after planning and never changes
// an action: execute rechecks before any write.
func annotateClientCategory(diffs []ClientFieldDiff, check ClientCategoryCheck) {
	block := clientCategoryBlock(check, nil)
	if block == "" {
		return
	}
	for i := range diffs {
		if diffs[i].CategoryBearing && (diffs[i].Action == "pull" || diffs[i].Action == "push") {
			diffs[i].CategoryBlock = block
		}
	}
}

// ClientPreviewInput previews client reconcile for one instance.
// Mode is explicit: the empty mode is refused, never an implicit
// enable (clients default off).
type ClientPreviewInput struct {
	InstanceID      string   `json:"instanceId"`
	Mode            string   `json:"mode"`
	ClientSourceIDs []string `json:"clientSourceIds,omitempty"`
}

// ClientPreview is a sealed first preview. It writes no canonical
// row, carries no secret value and no category.
type ClientPreview struct {
	ID             string            `json:"id"`
	Revision       string            `json:"revision"`
	InstanceID     string            `json:"instanceId"`
	Mode           string            `json:"mode"`
	SnapshotDigest string            `json:"snapshotDigest"`
	Diffs          []ClientFieldDiff `json:"diffs"`
	ExpiresAt      string            `json:"expiresAt"`
	Complete       bool              `json:"complete"`
}

// ClientDecision is one explicit owner choice for one diff. Secrets
// maps credential field to write-only usable material for a pull
// create/replace; it is never persisted or returned, and it is
// complete-or-nothing per kind.
type ClientDecision struct {
	SourceID string            `json:"sourceId"`
	Choice   string            `json:"choice"` // keep_local|keep_remote|skip|confirm_soft_delete
	Secrets  map[string]string `json:"secrets,omitempty"`
}

// ClientExecuteInput executes one sealed preview with decisions.
type ClientExecuteInput struct {
	RequestID               string           `json:"requestId"`
	PreviewID               string           `json:"previewId"`
	ExpectedPreviewRevision string           `json:"expectedPreviewRevision"`
	Mode                    string           `json:"mode"`
	ClientSourceIDs         []string         `json:"clientSourceIds,omitempty"`
	Decisions               []ClientDecision `json:"decisions,omitempty"`
	instanceID              string
}

// ClientFieldOutcome is the per-client durable outcome of one
// execution. It never carries a secret value or a category.
type ClientFieldOutcome struct {
	SourceID  string `json:"sourceId"`
	Name      string `json:"name"`
	ClientKey string `json:"clientKey"`
	Action    string `json:"action"`
	Outcome   string `json:"outcome"` // applied|rejected|unknown|blocked|conflict|skipped|retained|stopped
	Reason    string `json:"reason,omitempty"`
}

// ClientOperation is the execution result over one sealed preview.
type ClientOperation struct {
	ID       string               `json:"id"`
	Revision string               `json:"revision"`
	State    string               `json:"state"` // complete|review
	Applied  int                  `json:"applied"`
	Total    int                  `json:"total"`
	Outcomes []ClientFieldOutcome `json:"outcomes"`
}

func (s *Service) clientLocalState(ctx context.Context, instanceID string) ([]ClientLocalRow, error) {
	var rows []ClientLocalRow
	err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		qrows, err := tx.QueryContext(ctx, `
			SELECT cc.id, cc.revision, cc.kind, cc.name, cc.enabled, cc.priority,
				cc.implementation, cc.version, cc.api_version,
				cc.origin_scheme, cc.origin_host, cc.origin_port, cc.tls_pin_spki,
				cc.category, cc.settings, cc.remove_completed_downloads, cc.remove_failed_downloads,
				e.source_id
			FROM client_config cc
			LEFT JOIN interop_entity e
				ON e.instance_id = ? AND e.entity_kind = 'clients'
				AND e.canonical_namespace = 'client'
				AND e.canonical_id = cc.id
			ORDER BY cc.id`, instanceID)
		if err != nil {
			return err
		}
		defer func() { _ = qrows.Close() }()
		type pending struct {
			lr       ClientLocalRow
			settings string
		}
		var pend []pending
		for qrows.Next() {
			var id, kind, name, implementation, version, apiVersion string
			var revision, enabled, priority, originPort int64
			var scheme, host, category, settings string
			var pin sql.NullString
			var remDone, remFail sql.NullInt64
			var sourceID sql.NullString
			if err := qrows.Scan(&id, &revision, &kind, &name, &enabled, &priority,
				&implementation, &version, &apiVersion,
				&scheme, &host, &originPort, &pin,
				&category, &settings, &remDone, &remFail, &sourceID); err != nil {
				return err
			}
			row := ClientRow{
				Kind: kind, Name: name, Implementation: implementation,
				Version: version, APIVersion: apiVersion,
				Enabled: enabled == 1, Priority: int(priority),
				OriginScheme: scheme, OriginHost: host, OriginPort: int(originPort),
				TLSPinSPKI: pin.String,
			}
			if remDone.Valid {
				v := remDone.Int64 == 1
				row.RemoveCompletedDownloads = &v
			}
			if remFail.Valid {
				v := remFail.Int64 == 1
				row.RemoveFailedDownloads = &v
			}
			lr := ClientLocalRow{LocalID: id, Revision: revision, Row: row, Category: category}
			if sourceID.Valid && sourceID.String != "" {
				lr.Key = sourceID.String
				lr.SourceID = sourceID.String
				lr.Mapped = true
				row.SourceID = sourceID.String
				lr.Row = row
			} else {
				lr.Key = "local:" + id
			}
			pend = append(pend, pending{lr: lr, settings: settings})
		}
		if err := qrows.Err(); err != nil {
			return err
		}
		creds := map[string]map[string]bool{}
		crows, err := tx.QueryContext(ctx, `SELECT client_id, field FROM client_config_credential`)
		if err != nil {
			return err
		}
		defer func() { _ = crows.Close() }()
		for crows.Next() {
			var clientID, field string
			if err := crows.Scan(&clientID, &field); err != nil {
				return err
			}
			if creds[clientID] == nil {
				creds[clientID] = map[string]bool{}
			}
			creds[clientID][field] = true
		}
		if err := crows.Err(); err != nil {
			return err
		}
		for _, p := range pend {
			lr := p.lr
			if p.settings != "" && p.settings != "{}" {
				var m map[string]string
				if err := json.Unmarshal([]byte(p.settings), &m); err == nil {
					// The category column is authoritative and
					// stays out of Row; a settings copy is never
					// managed grammar either.
					delete(m, "category")
					lr.Row.Settings = m
				}
			}
			for _, field := range clientSecretFields(lr.Row.Kind) {
				state := "missing"
				if creds[lr.LocalID][field] {
					state = "configured"
				}
				lr.Row.Secrets = append(lr.Row.Secrets, ClientSecretState{Field: field, State: state})
			}
			rows = append(rows, lr)
		}
		return nil
	})
	return rows, err
}

func (s *Service) clientSnapshotRows(ctx context.Context, tx *sql.Tx, snapshotID int64) ([]ClientRow, error) {
	var rows []ClientRow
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
			var row ClientRow
			if err := json.Unmarshal([]byte(it.TypedObservation), &row); err != nil || it.SourceID == "" || row.SourceID != it.SourceID {
				return nil, ErrInvalid
			}
			rows = append(rows, row)
			after = it.Ordinal
		}
	}
}

func (s *Service) clientBaseline(ctx context.Context, tx *sql.Tx, instanceID string) ([]ClientRow, error) {
	snap, err := storedb.New(tx).GetActiveInteropSnapshot(ctx, storedb.GetActiveInteropSnapshotParams{
		InstanceID: instanceID, GroupCode: clientsGroup,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return s.clientSnapshotRows(ctx, tx, snap.ID)
}

func clientDiffDigest(instanceID, mode string, selected []string, snapDigest string, diffs []ClientFieldDiff) string {
	sel := append([]string{}, selected...)
	sort.Strings(sel)
	// CategoryBlock is preview-time evidence annotation, rechecked
	// fresh at execute; it is excluded so a late evidence change
	// blocks per client instead of invalidating the sealed preview.
	plain := make([]ClientFieldDiff, len(diffs))
	copy(plain, diffs)
	for i := range plain {
		plain[i].CategoryBlock = ""
	}
	raw, _ := json.Marshal(struct {
		Instance string            `json:"instance"`
		Mode     string            `json:"mode"`
		Selected []string          `json:"selected"`
		Snapshot string            `json:"snapshot"`
		Diffs    []ClientFieldDiff `json:"diffs"`
	}{Instance: instanceID, Mode: mode, Selected: sel, Snapshot: snapDigest, Diffs: plain})
	return digestOf(raw)
}

// InteropPreviewClientsSync reads the complete remote client set
// through the bound canonical reader, seals it as one clients
// snapshot and returns the exact first-preview diff for the selected
// mode and client scope. Without a bound reader it refuses
// ErrUnsupported: no source wire is invented here. A failed or
// partial read refuses and preserves the last-good active snapshot.
// Category-bearing pull/push diffs carry their category-evidence
// block (unknown or not distinct) when the bound checker does not
// prove distinctness.
func (s *Service) InteropPreviewClientsSync(ctx context.Context, actor auth.Actor, in ClientPreviewInput) (ClientPreview, error) {
	if s.DB == nil {
		return ClientPreview{}, ErrUnavailable
	}
	mode, err := membershipMode(in.Mode)
	if err != nil || in.InstanceID == "" || len(in.ClientSourceIDs) > 500 {
		return ClientPreview{}, ErrInvalid
	}
	reader := clientRemoteReader(ctx)
	if reader == nil {
		return ClientPreview{}, ErrUnsupported
	}
	rec, err := s.findConnection(ctx, in.InstanceID)
	if err != nil {
		return ClientPreview{}, err
	}
	if rec.State != "supported" || rec.Profile == nil {
		return ClientPreview{}, ErrUnsupported
	}
	profile := *rec.Profile
	remoteRows, err := reader.FetchClients(ctx, in.InstanceID)
	if err != nil || len(remoteRows) > maxClientRows {
		return ClientPreview{}, ErrInvalid
	}
	snap, err := BuildClientsSnapshot(in.InstanceID, remoteRows, true)
	if err != nil {
		return ClientPreview{}, err
	}
	var baseline []ClientRow
	if err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		var berr error
		baseline, berr = s.clientBaseline(ctx, tx, in.InstanceID)
		return berr
	}); err != nil {
		return ClientPreview{}, err
	}
	localRows, err := s.clientLocalState(ctx, in.InstanceID)
	if err != nil {
		return ClientPreview{}, err
	}
	diffs, err := PlanClients(in.InstanceID, mode, in.ClientSourceIDs, baseline, localRows, snap.Rows)
	if err != nil {
		return ClientPreview{}, err
	}
	reportDigest := clientDiffDigest(in.InstanceID, mode, in.ClientSourceIDs, snap.Digest, diffs)
	annotateClientCategory(diffs, clientCategoryCheck(ctx, in.InstanceID))
	now := s.now().UTC()
	subject := digestOf([]byte(fmt.Sprintf("%#v", actor)))
	out := ClientPreview{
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
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(revision), 0) + 1 FROM interop_snapshot WHERE instance_id = ? AND group_code = ?`, in.InstanceID, clientsGroup).Scan(&snapRevision); err != nil {
			return err
		}
		encoded, _ := json.Marshal(snap.Rows)
		snapRow, err := q.InsertInteropSnapshot(ctx, storedb.InsertInteropSnapshotParams{
			Revision: snapRevision, InstanceID: in.InstanceID, GroupCode: clientsGroup,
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
				SnapshotID: snapRow.ID, Ordinal: int64(i), EntityKind: "clients",
				SourceID:         row.SourceID,
				IdentityDigest:   digestOf([]byte(in.InstanceID + "|clients|" + row.SourceID)),
				TypedObservation: string(raw), ObservationDigest: digestOf(raw),
			}); err != nil {
				return err
			}
			if _, err := q.FindInteropEntityBySource(ctx, storedb.FindInteropEntityBySourceParams{
				InstanceID: in.InstanceID, EntityKind: "clients", SourceID: row.SourceID,
			}); err != nil {
				if _, ierr := q.InsertInteropEntity(ctx, storedb.InsertInteropEntityParams{
					Revision: 1, InstanceID: in.InstanceID, EntityKind: "clients",
					SourceID:           row.SourceID,
					IdentityDigest:     digestOf([]byte(in.InstanceID + "|clients|" + row.SourceID)),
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
		return ClientPreview{}, err
	}
	return out, nil
}

func clientFieldID(d ClientFieldDiff) string { return "client:" + d.SourceID }

func (s *Service) clientEntity(ctx context.Context, tx *sql.Tx, instanceID string, d ClientFieldDiff) (storedb.InteropEntity, error) {
	q := storedb.New(tx)
	entity, err := q.FindInteropEntityBySource(ctx, storedb.FindInteropEntityBySourceParams{
		InstanceID: instanceID, EntityKind: "clients", SourceID: d.SourceID,
	})
	if err == nil {
		return entity, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return storedb.InteropEntity{}, err
	}
	return q.InsertInteropEntity(ctx, storedb.InsertInteropEntityParams{
		Revision: 1, InstanceID: instanceID, EntityKind: "clients",
		SourceID: d.SourceID, IdentityDigest: digestOf([]byte(instanceID + "|clients|" + d.SourceID)),
		CanonicalNamespace: sql.NullString{}, CanonicalID: sql.NullString{},
		SourceIncarnationDigest: sql.NullString{}, Disposition: "review",
		ProfileID: sql.NullString{}, ProfileRevision: sql.NullInt64{},
		EvidenceDigest: digestOf([]byte(d.SourceID)),
	})
}

type clientReserve struct {
	opID         int64
	baselineID   int64
	sendID       int64
	auditID1     int64
	itemRevision int64
	correlation  string
	replayed     string
}

// reserveClientField reserves one field operation. A replay of the
// same request returns the stored outcome without re-sending; a push
// whose accepted baseline already spent its one send (any request)
// replays instead of spending a second physical send. secretDigest
// binds a supplied write-only secret set by hash only.
func (s *Service) reserveClientField(ctx context.Context, actor auth.Actor, subject string, in ClientExecuteInput, previewID int64, d ClientFieldDiff, desiredDigest, desiredRaw, direction, secretDigest string, nowUnix int64) (clientReserve, error) {
	var res clientReserve
	fieldID := clientFieldID(d)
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
			SubjectDigest: subject, Kind: "sync", ResourceNamespace: "client_sync",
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
			perr := tx.QueryRowContext(ctx, `SELECT s.state FROM interop_send s WHERE s.effect_kind = 'client_sync' AND s.baseline_digest = ? AND s.target_source_id = ? AND s.target_instance_id = ? ORDER BY s.id LIMIT 1`,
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
		entity, ferr := s.clientEntity(ctx, tx, in.instanceID, d)
		if ferr != nil {
			return ferr
		}
		dir := "local_to_remote"
		if direction == "pull" {
			dir = "remote_to_local"
		}
		op, oerr := q.InsertInteropOperation(ctx, storedb.InsertInteropOperationParams{
			Revision: 1, SubjectDigest: subject, Kind: "sync", RequestID: reqKey,
			PayloadDigest: payloadD, ResourceNamespace: "client_sync",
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
			in.instanceID, clientsGroup, entity.ID, fieldID, fb).Scan(&baselineID)
		if errors.Is(berr, sql.ErrNoRows) {
			bl, ierr := q.InsertInteropFieldBaseline(ctx, storedb.InsertInteropFieldBaselineParams{
				Revision: 1, InstanceID: in.instanceID, GroupCode: clientsGroup,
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
			CanonicalItemNamespace: "client", CanonicalItemID: d.PolicyKey,
			SelectedMembershipDigest: fb,
			ExpectedFenceID:          "client-sync", ExpectedFenceRevision: 0,
			ExpectedFenceDigest: digestOf([]byte("client-sync")),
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
				EffectKind: "client_sync", TargetInstanceID: in.instanceID,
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

func (s *Service) finishClientField(ctx context.Context, actor auth.Actor, res clientReserve, d ClientFieldDiff, desiredDigest, direction, outcome string, nowUnix int64) error {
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
			FieldBaselineID: res.baselineID, FieldID: clientFieldID(d), Direction: direction,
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

// validClientSecrets reports whether supplied credential material
// fits the original writer grammar for one kind: exactly the
// required fields, each 1..4096 bytes without control characters.
// Bounds mirror the source owner's validation; the bound writer
// revalidates.
func validClientSecrets(kind string, secrets map[string]string) bool {
	required := clientSecretFields(kind)
	if len(required) == 0 || len(secrets) != len(required) {
		return false
	}
	for _, field := range required {
		v, ok := secrets[field]
		if !ok || v == "" || len(v) > 4096 || strings.ContainsAny(v, "\r\n\x00") {
			return false
		}
	}
	return true
}

func clientSecretDigest(secrets map[string]string) string {
	if len(secrets) == 0 {
		return ""
	}
	fields := make([]string, 0, len(secrets))
	for f := range secrets {
		fields = append(fields, f)
	}
	sort.Strings(fields)
	var b strings.Builder
	for _, f := range fields {
		b.WriteString(f)
		b.WriteByte('\x00')
		b.WriteString(secrets[f])
		b.WriteByte('\x00')
	}
	return digestOf([]byte(b.String()))
}

func clientSecretsConfigured(r ClientRow) bool {
	for _, s := range r.Secrets {
		if s.State != "configured" {
			return false
		}
	}
	return len(clientSecretFields(r.Kind)) > 0 || len(r.Secrets) == 0
}

// InteropExecuteClientsSync executes one sealed preview. Current
// local state and the sealed snapshot are re-planned and the diff
// digest recomputed: any drift or scope change since the preview
// refuses as stale. Category distinctness is rechecked fresh here:
// a category-bearing pull/push whose evidence is now unknown or
// equal blocks per client with zero writes, before any reserve or
// send. Clients progress independently; one failure never rolls
// back siblings.
func (s *Service) InteropExecuteClientsSync(ctx context.Context, actor auth.Actor, in ClientExecuteInput) (ClientOperation, error) {
	if s.DB == nil {
		return ClientOperation{}, ErrUnavailable
	}
	mode, err := membershipMode(in.Mode)
	if err != nil || !validRequestID(in.RequestID) || len(in.Decisions) > 500 || len(in.ClientSourceIDs) > 500 {
		return ClientOperation{}, ErrInvalid
	}
	previewID, err := parsePositive(in.PreviewID)
	if err != nil {
		return ClientOperation{}, ErrInvalid
	}
	previewRev, err := strconv.ParseInt(in.ExpectedPreviewRevision, 10, 64)
	if err != nil || previewRev <= 0 {
		return ClientOperation{}, ErrInvalid
	}
	now := s.now().UTC()
	subject := digestOf([]byte(fmt.Sprintf("%#v", actor)))

	var preview storedb.InteropPreview
	var remoteRows, baselineRows []ClientRow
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
		remoteRows, rerr = s.clientSnapshotRows(ctx, tx, pv.SnapshotID.Int64)
		if rerr != nil {
			return rerr
		}
		baselineRows, rerr = s.clientBaseline(ctx, tx, pv.InstanceID)
		return rerr
	})
	if err != nil {
		return ClientOperation{}, err
	}
	in.instanceID = preview.InstanceID
	localRows, err := s.clientLocalState(ctx, preview.InstanceID)
	if err != nil {
		return ClientOperation{}, err
	}
	snap, err := BuildClientsSnapshot(preview.InstanceID, remoteRows, true)
	if err != nil {
		return ClientOperation{}, err
	}
	diffs, err := PlanClients(preview.InstanceID, mode, in.ClientSourceIDs, baselineRows, localRows, remoteRows)
	if err != nil {
		return ClientOperation{}, err
	}
	if clientDiffDigest(preview.InstanceID, mode, in.ClientSourceIDs, snap.Digest, diffs) != preview.ReportDigest {
		return ClientOperation{}, ErrConflict
	}
	// Fresh category evidence for this execute: a late change since
	// preview blocks here, per client, before any write.
	categoryCheck := clientCategoryCheck(ctx, preview.InstanceID)
	remoteBy := map[string]ClientRow{}
	for _, r := range remoteRows {
		remoteBy[r.SourceID] = r
	}
	localBy := map[string]ClientLocalRow{}
	for _, r := range localRows {
		localBy[r.Key] = r
	}

	decisionBy := map[string]ClientDecision{}
	for _, dec := range in.Decisions {
		if dec.SourceID == "" {
			return ClientOperation{}, ErrInvalid
		}
		decisionBy[dec.SourceID] = dec
	}

	out := ClientOperation{ID: in.PreviewID, Revision: "1", State: "complete"}
	blockers := 0
	for _, d := range diffs {
		if d.Change == "unchanged" {
			continue
		}
		outcome := ClientFieldOutcome{SourceID: d.SourceID, Name: d.Name, ClientKey: d.ClientKey, Action: d.Action}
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
				outcome.Reason = "unsupported_client"
			}
			blockers++
		default:
			o, reason := s.applyClientField(ctx, actor, subject, in, previewID, d, action, deleteConfirm, dec, remoteBy, localBy, categoryCheck, now.Unix())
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
			InstanceID: preview.InstanceID, GroupCode: clientsGroup,
			SnapshotID: preview.SnapshotID.Int64, SnapshotRevision: snapRev, ScopeDigest: snap.Digest,
		})
	}); err != nil {
		return ClientOperation{}, err
	}
	return out, nil
}

func (s *Service) applyClientField(ctx context.Context, actor auth.Actor, subject string, in ClientExecuteInput, previewID int64, d ClientFieldDiff, direction string, deleteConfirm bool, dec ClientDecision, remoteBy map[string]ClientRow, localBy map[string]ClientLocalRow, categoryCheck ClientCategoryCheck, nowUnix int64) (string, string) {
	// Category gate first: a category-bearing write whose fresh
	// evidence is unknown or not distinct stops here, before any
	// reserve, writer call or send.
	if d.CategoryBearing {
		if block := clientCategoryBlock(categoryCheck, nil); block != "" {
			return "blocked", block
		}
	}
	if direction == "pull" {
		if clientLocalWriter(ctx) == nil {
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
			desiredDigest := digestOf([]byte("delete|" + d.SourceID + "|" + valStr(d.Baseline) + "|" + clientDigest(local.Row)))
			desiredRaw := `{"delete":` + strconv.Quote(d.SourceID) + `}`
			res, err := s.reserveClientField(ctx, actor, subject, in, previewID, d, desiredDigest, desiredRaw, "pull", "", nowUnix)
			if err != nil {
				if errors.Is(err, ErrConflict) {
					return "blocked", "revision_conflict"
				}
				return "rejected", "reserve_failed"
			}
			if res.replayed != "" {
				return res.replayed, "replayed"
			}
			werr := clientLocalWriter(ctx).ApplyLocalClient(ctx, ClientLocalWrite{
				SourceID: d.SourceID, ClientKey: d.ClientKey,
				LocalID: local.LocalID, ExpectedRevision: local.Revision,
				Delete: true, SecretAction: "skip", CorrelationDigest: res.correlation,
			})
			outcome := "applied"
			if werr != nil {
				outcome = "rejected"
			}
			if ferr := s.finishClientField(ctx, actor, res, d, desiredDigest, "pull", outcome, nowUnix); ferr != nil {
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
		if issues := clientIssues(desired); len(issues) > 0 {
			return "blocked", issues[0]
		}
		if len(desired.Unsupported) > 0 {
			return "blocked", desired.Unsupported[0]
		}
		secretAction := "keep"
		secretDigest := ""
		if len(dec.Secrets) > 0 {
			if !validClientSecrets(desired.Kind, dec.Secrets) {
				return "blocked", "invalid_secret"
			}
			secretAction = "set"
			secretDigest = clientSecretDigest(dec.Secrets)
		} else if !lok && len(clientSecretFields(desired.Kind)) > 0 {
			// A pull-create needs usable secrets: masked remote
			// text never supplies them. Explicit skip is the
			// owner's skip decision, handled before this point.
			return "blocked", "secret_missing"
		}
		desiredDigest := clientDigest(desired)
		desiredRaw, _ := json.Marshal(desired)
		res, err := s.reserveClientField(ctx, actor, subject, in, previewID, d, desiredDigest, string(desiredRaw), "pull", secretDigest, nowUnix)
		if err != nil {
			if errors.Is(err, ErrConflict) {
				return "blocked", "revision_conflict"
			}
			return "rejected", "reserve_failed"
		}
		if res.replayed != "" {
			return res.replayed, "replayed"
		}
		lid, lrev := "", int64(0)
		if lok {
			lid, lrev = local.LocalID, local.Revision
		}
		werr := clientLocalWriter(ctx).ApplyLocalClient(ctx, ClientLocalWrite{
			SourceID: d.SourceID, ClientKey: d.ClientKey,
			LocalID: lid, ExpectedRevision: lrev, Row: desired,
			SecretAction: secretAction, Secrets: dec.Secrets,
			CorrelationDigest: res.correlation,
		})
		outcome := "applied"
		if werr != nil {
			outcome = "rejected"
		}
		if ferr := s.finishClientField(ctx, actor, res, d, desiredDigest, "pull", outcome, nowUnix); ferr != nil {
			return "unknown", "finish_failed"
		}
		if outcome == "applied" {
			return outcome, ""
		}
		return outcome, "local_rejected"
	}
	// push
	if clientRemoteSender(ctx) == nil {
		return "stopped", "no_remote_sender"
	}
	local, lok := localBy[d.SourceID]
	if !lok {
		return "blocked", "blocked_unmapped"
	}
	desired := local.Row
	if issues := clientIssues(desired); len(issues) > 0 {
		return "blocked", issues[0]
	}
	if !clientSecretsConfigured(desired) {
		return "blocked", "secret_missing"
	}
	desiredDigest := clientDigest(desired)
	desiredRaw, _ := json.Marshal(desired)
	res, err := s.reserveClientField(ctx, actor, subject, in, previewID, d, desiredDigest, string(desiredRaw), "push", "", nowUnix)
	if err != nil {
		if errors.Is(err, ErrConflict) {
			return "blocked", "revision_conflict"
		}
		return "rejected", "reserve_failed"
	}
	if res.replayed != "" {
		return res.replayed, "replayed"
	}
	sendErr := clientRemoteSender(ctx).SendClient(ctx, ClientRemoteWrite{
		InstanceID: in.instanceID, SourceID: d.SourceID, ClientKey: d.ClientKey,
		Row: desired, DesiredDigest: desiredDigest,
		BaselineDigest:    digestOf([]byte(fmt.Sprintf("%s|%s|%s|%s|", d.SourceID, clientFieldID(d), valStr(d.Baseline), desiredDigest))),
		CorrelationDigest: res.correlation, SecretsConfigured: true,
	})
	outcome := "applied"
	if sendErr != nil {
		outcome = "unknown"
	}
	if ferr := s.finishClientField(ctx, actor, res, d, desiredDigest, "push", outcome, nowUnix); ferr != nil {
		return "unknown", "finish_failed"
	}
	if outcome == "applied" {
		return outcome, ""
	}
	return outcome, "send_unknown"
}
