package interop

import (
	"bytes"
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

// Complete delay/release policy reconcile in four modes over one
// complete remote snapshot. The unit is the whole profile: delay
// global/enables/preference/separate minute delays/bypasses/minimum
// score/order/tags and release enabled/kind/typed terms/indexers/
// tags/excluded/air-grace/early-pack fields survive snapshot, diff
// and merge; nothing is defaulted, rounded or dropped to fit. Pull
// saves only through the bound canonical writer (the original M04
// delay/release writers) in the same transaction as its reserve and
// audit rows; push writes only through the bound remote sender,
// reserved and audited before the single physical send. A nil writer
// or sender stops the effect truthfully with zero sends and nothing
// spent. No canonical delay/release store or writer exists yet
// (configuration-adoption SLICE-011 / M04 SLICE-007+008 unbuilt:
// internal/profile has no delay or release owner), so production
// binds neither seam: preview shows every field faithfully with
// exact units and pull/push stop. Source-only semantics with no
// demonstrated canonical mapping (minimum age, preferred terms)
// mark the profile unsupported explicitly; an unsupported profile
// is never saved with the semantics silently discarded. Release
// terms are download-side restrictions only: no path here applies
// them at import. Identity is kind + source id (delay and release
// ids live in separate namespaces); the name only joins a local
// canonical profile to that identity. No media file is ever touched.

const delayReleaseGroup = "delay_release_profiles"

const maxDelayReleaseRows = 5000

const maxDelayMinutes = 10080 // 604800 seconds, the canonical delay bound

// DelayReleaseKind values: delay and release profiles are distinct
// entity families sharing one sync group; their source ids never join.
const (
	delayKind   = "delay"
	releaseKind = "release"
)

// DelayTermRow is one typed release term. Match is "substring" or
// "regex"; an unknown source match value survives verbatim and is
// recorded as an unsupported reason on the profile. Flags carries
// the source regex flags verbatim (empty for substring terms).
type DelayTermRow struct {
	Text  string `json:"text"`
	Match string `json:"match"`
	Flags string `json:"flags,omitempty"`
}

// DelayReleaseRow is one complete delay or release profile in
// canonical shape. Delay-only fields are zero on release rows and
// release-only fields are zero/nil on delay rows; the digest covers
// every field, so a dropped field on either kind moves it.
type DelayReleaseRow struct {
	Kind        string   `json:"kind"` // delay|release
	SourceID    string   `json:"sourceId"`
	Name        string   `json:"name"`
	Unsupported []string `json:"unsupported,omitempty"`

	// Delay profile fields. Delays are exact minutes, never guessed
	// seconds; MinimumFormatScore nil is absent, distinct from 0.
	Global               bool   `json:"global"`
	UsenetEnabled        bool   `json:"usenetEnabled"`
	TorrentEnabled       bool   `json:"torrentEnabled"`
	PreferredProtocol    string `json:"preferredProtocol,omitempty"` // ""|torrent|usenet
	UsenetDelayMinutes   int64  `json:"usenetDelayMinutes"`
	TorrentDelayMinutes  int64  `json:"torrentDelayMinutes"`
	BypassHighestQuality bool   `json:"bypassHighestQuality"`
	BypassFormatScore    bool   `json:"bypassFormatScore"`
	MinimumFormatScore   *int64 `json:"minimumFormatScore,omitempty"`
	Order                int64  `json:"order"`

	// Release profile fields. ReleaseKind is the applicability kind
	// (movie|series): movie references at most one indexer, series
	// a set. AirDateGraceHours/EarlyPackDays nil is omitted, distinct
	// from a signed zero.
	Enabled           bool           `json:"enabled"`
	ReleaseKind       string         `json:"releaseKind,omitempty"` // movie|series
	RequiredTerms     []DelayTermRow `json:"requiredTerms,omitempty"`
	IgnoredTerms      []DelayTermRow `json:"ignoredTerms,omitempty"`
	IndexerSourceIDs  []string       `json:"indexerSourceIds,omitempty"`
	Tags              []string       `json:"tags,omitempty"`
	ExcludedTags      []string       `json:"excludedTags,omitempty"`
	AirDateGraceHours *int64         `json:"airDateGraceHours,omitempty"`
	EarlyPackDays     *int64         `json:"earlyPackDays,omitempty"`
}

// DelayReleaseKey is the planner identity of one profile: kind and
// source id in separate namespaces, never a bare numeric id.
func delayReleaseKey(r DelayReleaseRow) string { return r.Kind + ":" + r.SourceID }

// delayReleaseDigest digests the synced content of one profile:
// kind, name, every delay/release field with exact units, plus
// unsupported markers. Mutating any one changes the digest.
func delayReleaseDigest(r DelayReleaseRow) string {
	raw, _ := json.Marshal(struct {
		Kind                 string         `json:"kind"`
		Name                 string         `json:"name"`
		Unsupported          []string       `json:"unsupported,omitempty"`
		Global               bool           `json:"global"`
		UsenetEnabled        bool           `json:"usenetEnabled"`
		TorrentEnabled       bool           `json:"torrentEnabled"`
		PreferredProtocol    string         `json:"preferredProtocol,omitempty"`
		UsenetDelayMinutes   int64          `json:"usenetDelayMinutes"`
		TorrentDelayMinutes  int64          `json:"torrentDelayMinutes"`
		BypassHighestQuality bool           `json:"bypassHighestQuality"`
		BypassFormatScore    bool           `json:"bypassFormatScore"`
		MinimumFormatScore   *int64         `json:"minimumFormatScore,omitempty"`
		Order                int64          `json:"order"`
		Enabled              bool           `json:"enabled"`
		ReleaseKind          string         `json:"releaseKind,omitempty"`
		RequiredTerms        []DelayTermRow `json:"requiredTerms,omitempty"`
		IgnoredTerms         []DelayTermRow `json:"ignoredTerms,omitempty"`
		IndexerSourceIDs     []string       `json:"indexerSourceIds,omitempty"`
		Tags                 []string       `json:"tags,omitempty"`
		ExcludedTags         []string       `json:"excludedTags,omitempty"`
		AirDateGraceHours    *int64         `json:"airDateGraceHours,omitempty"`
		EarlyPackDays        *int64         `json:"earlyPackDays,omitempty"`
	}{r.Kind, r.Name, r.Unsupported,
		r.Global, r.UsenetEnabled, r.TorrentEnabled, r.PreferredProtocol,
		r.UsenetDelayMinutes, r.TorrentDelayMinutes, r.BypassHighestQuality,
		r.BypassFormatScore, r.MinimumFormatScore, r.Order,
		r.Enabled, r.ReleaseKind, r.RequiredTerms, r.IgnoredTerms,
		r.IndexerSourceIDs, r.Tags, r.ExcludedTags, r.AirDateGraceHours, r.EarlyPackDays})
	return digestOf(raw)
}

// DelayReleaseSnapshot is a sorted, digested complete profile set.
type DelayReleaseSnapshot struct {
	InstanceID string
	Rows       []DelayReleaseRow
	Digest     string
	Complete   bool
}

// BuildDelayReleaseSnapshot validates and digests a complete profile
// set. A non-complete set, a duplicate kind+source id or an
// over-bound set is refused: partial input never activates as an
// empty set. Hard canonical bounds (minute delays 0..10080, term
// text at most 4096 UTF-8 bytes, at most 256 terms/tags/indexers,
// int32 minimum score) refuse with ErrInvalid; semantic oddities
// are unsupported reasons recorded on the row instead.
func BuildDelayReleaseSnapshot(instanceID string, rows []DelayReleaseRow, complete bool) (DelayReleaseSnapshot, error) {
	if instanceID == "" || len(instanceID) > 128 || !complete || len(rows) > maxDelayReleaseRows {
		return DelayReleaseSnapshot{}, ErrInvalid
	}
	sorted := make([]DelayReleaseRow, len(rows))
	copy(sorted, rows)
	sort.Slice(sorted, func(i, j int) bool { return delayReleaseKey(sorted[i]) < delayReleaseKey(sorted[j]) })
	var b strings.Builder
	seen := map[string]bool{}
	for _, r := range sorted {
		if (r.Kind != delayKind && r.Kind != releaseKind) || r.SourceID == "" || len(r.SourceID) > 128 ||
			r.Name == "" || len(r.Name) > 128 || seen[delayReleaseKey(r)] {
			return DelayReleaseSnapshot{}, ErrInvalid
		}
		seen[delayReleaseKey(r)] = true
		if r.UsenetDelayMinutes < 0 || r.UsenetDelayMinutes > maxDelayMinutes ||
			r.TorrentDelayMinutes < 0 || r.TorrentDelayMinutes > maxDelayMinutes ||
			r.Order < 0 || len(r.PreferredProtocol) > 64 || len(r.ReleaseKind) > 64 {
			return DelayReleaseSnapshot{}, ErrInvalid
		}
		if r.MinimumFormatScore != nil && (*r.MinimumFormatScore < -2147483648 || *r.MinimumFormatScore > 2147483647) {
			return DelayReleaseSnapshot{}, ErrInvalid
		}
		terms := append(append([]DelayTermRow{}, r.RequiredTerms...), r.IgnoredTerms...)
		if len(r.RequiredTerms) > 256 || len(r.IgnoredTerms) > 256 {
			return DelayReleaseSnapshot{}, ErrInvalid
		}
		for _, t := range terms {
			if len(t.Text) > 4096 || !utf8.ValidString(t.Text) || len(t.Match) > 64 || len(t.Flags) > 16 || !utf8.ValidString(t.Flags) {
				return DelayReleaseSnapshot{}, ErrInvalid
			}
		}
		for _, list := range [][]string{r.IndexerSourceIDs, r.Tags, r.ExcludedTags} {
			if len(list) > 256 {
				return DelayReleaseSnapshot{}, ErrInvalid
			}
			for _, s := range list {
				if s == "" || len(s) > 128 {
					return DelayReleaseSnapshot{}, ErrInvalid
				}
			}
		}
		b.WriteString(delayReleaseDigest(r))
		b.WriteByte('\n')
	}
	return DelayReleaseSnapshot{InstanceID: instanceID, Rows: sorted, Digest: digestOf([]byte(b.String())), Complete: true}, nil
}

// DelayReleaseLocalRow is the current canonical profile joined to a
// remote kind+source id, or to the "local:<kind>:<name>" unmanaged
// sentinel. Key is that join identity.
type DelayReleaseLocalRow struct {
	Key      string
	Kind     string
	SourceID string
	Name     string
	Row      DelayReleaseRow
	Revision int64
}

// DelayReleaseFieldChange is one structural field difference between
// the local and remote whole profile, for exact preview inspection.
// Field names carry exact units (minutes, hours, days).
type DelayReleaseFieldChange struct {
	Field  string `json:"field"`
	Local  string `json:"local,omitempty"`
	Remote string `json:"remote,omitempty"`
}

// DelayReleaseFieldDiff is one planned whole-profile change with its
// mode action. Baseline/Local/Remote are content digests; nil is
// unknown (absent on that side), never a known-empty profile.
type DelayReleaseFieldDiff struct {
	SourceID      string                    `json:"sourceId"`
	Kind          string                    `json:"kind"`
	Name          string                    `json:"name"`
	PolicyKey     string                    `json:"policyKey"`
	Baseline      *string                   `json:"baseline"`
	Local         *string                   `json:"local"`
	Remote        *string                   `json:"remote"`
	Change        string                    `json:"change"` // unchanged|remote_only|local_only|both_changed|unmanaged|unmapped
	Action        string                    `json:"action"` // none|pull|push|conflict|blocked_unmapped|blocked_unsupported|none_retained|skip_mode
	Mapped        bool                      `json:"mapped"`
	Unmanaged     bool                      `json:"unmanaged"`
	LocalRevision int64                     `json:"localRevision,omitempty"`
	Unsupported   []string                  `json:"unsupported,omitempty"`
	Fields        []DelayReleaseFieldChange `json:"fields,omitempty"`
	Row           *DelayReleaseRow          `json:"row,omitempty"`
}

func delayTermSummary(t DelayTermRow) string {
	s := t.Match + ":" + t.Text
	if t.Flags != "" {
		s += " flags=" + t.Flags
	}
	return s
}

func delayTermListSummary(terms []DelayTermRow) string {
	parts := make([]string, len(terms))
	for i, t := range terms {
		parts[i] = delayTermSummary(t)
	}
	return strings.Join(parts, ",")
}

func optInt64Summary(v *int64) string {
	if v == nil {
		return "absent"
	}
	return strconv.FormatInt(*v, 10)
}

func delayReleaseFieldChanges(local, remote DelayReleaseRow) []DelayReleaseFieldChange {
	var out []DelayReleaseFieldChange
	add := func(field string, l, r string) {
		if l != r {
			out = append(out, DelayReleaseFieldChange{Field: field, Local: l, Remote: r})
		}
	}
	b := strconv.FormatBool
	if local.Kind == delayKind {
		add("global", b(local.Global), b(remote.Global))
		add("usenetEnabled", b(local.UsenetEnabled), b(remote.UsenetEnabled))
		add("torrentEnabled", b(local.TorrentEnabled), b(remote.TorrentEnabled))
		add("preferredProtocol", local.PreferredProtocol, remote.PreferredProtocol)
		add("usenetDelayMinutes", strconv.FormatInt(local.UsenetDelayMinutes, 10), strconv.FormatInt(remote.UsenetDelayMinutes, 10))
		add("torrentDelayMinutes", strconv.FormatInt(local.TorrentDelayMinutes, 10), strconv.FormatInt(remote.TorrentDelayMinutes, 10))
		add("bypassHighestQuality", b(local.BypassHighestQuality), b(remote.BypassHighestQuality))
		add("bypassFormatScore", b(local.BypassFormatScore), b(remote.BypassFormatScore))
		add("minimumFormatScore", optInt64Summary(local.MinimumFormatScore), optInt64Summary(remote.MinimumFormatScore))
		add("order", strconv.FormatInt(local.Order, 10), strconv.FormatInt(remote.Order, 10))
		add("tags", strings.Join(local.Tags, ","), strings.Join(remote.Tags, ","))
	}
	if local.Kind == releaseKind {
		add("enabled", b(local.Enabled), b(remote.Enabled))
		add("releaseKind", local.ReleaseKind, remote.ReleaseKind)
		add("requiredTerms", delayTermListSummary(local.RequiredTerms), delayTermListSummary(remote.RequiredTerms))
		add("ignoredTerms", delayTermListSummary(local.IgnoredTerms), delayTermListSummary(remote.IgnoredTerms))
		add("indexerSourceIds", strings.Join(local.IndexerSourceIDs, ","), strings.Join(remote.IndexerSourceIDs, ","))
		add("tags", strings.Join(local.Tags, ","), strings.Join(remote.Tags, ","))
		add("excludedTags", strings.Join(local.ExcludedTags, ","), strings.Join(remote.ExcludedTags, ","))
		add("airDateGraceHours", optInt64Summary(local.AirDateGraceHours), optInt64Summary(remote.AirDateGraceHours))
		add("earlyPackDays", optInt64Summary(local.EarlyPackDays), optInt64Summary(remote.EarlyPackDays))
	}
	return out
}

// PlanDelayRelease computes per-profile diffs for the selected mode
// and profile scope (empty selected means every discovered profile,
// identified by kind:sourceId). The first sync adopts the local row
// as baseline, so only remote movement shows. An unmapped remote
// profile blocks pull (the canonical writer cannot create profiles);
// a remote deletion of a baselined profile is blocked_unsupported
// because the writer cannot delete one. It performs no I/O and
// writes nothing.
func PlanDelayRelease(instanceID, mode string, selected []string, baseline []DelayReleaseRow, local []DelayReleaseLocalRow, remote []DelayReleaseRow) ([]DelayReleaseFieldDiff, error) {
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
	baseBy := map[string]DelayReleaseRow{}
	for _, r := range baseline {
		baseBy[delayReleaseKey(r)] = r
	}
	remoteBy := map[string]DelayReleaseRow{}
	for _, r := range remote {
		remoteBy[delayReleaseKey(r)] = r
	}
	localBy := map[string]DelayReleaseLocalRow{}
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

	digestPtr := func(row DelayReleaseRow, ok bool) *string {
		if !ok {
			return nil
		}
		d := delayReleaseDigest(row)
		return &d
	}
	diffs := make([]DelayReleaseFieldDiff, 0, len(sortedKeys))
	for _, id := range sortedKeys {
		if len(sel) > 0 && !sel[id] {
			continue
		}
		bRow, bOK := baseBy[id]
		rRow, rOK := remoteBy[id]
		lRow, lOK := localBy[id]
		unmanaged := lOK && !bOK && !rOK && strings.HasPrefix(id, "local:")
		kind := rRow.Kind
		if kind == "" {
			kind = bRow.Kind
		}
		if kind == "" {
			kind = lRow.Kind
		}
		if strings.HasPrefix(id, "local:") {
			parts := strings.SplitN(id, ":", 3)
			if len(parts) == 3 {
				kind = parts[1]
			}
		}
		name := rRow.Name
		if name == "" {
			name = bRow.Name
		}
		if name == "" {
			name = lRow.Name
		}
		if strings.HasPrefix(id, "local:") {
			parts := strings.SplitN(id, ":", 3)
			if len(parts) == 3 {
				name = parts[2]
			}
		}
		d := DelayReleaseFieldDiff{
			SourceID: id, Kind: kind, Name: name, PolicyKey: instanceID + "|delay_release_profile|" + id,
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
		if rOK && len(rRow.Unsupported) > 0 {
			d.Unsupported = append(d.Unsupported, rRow.Unsupported...)
		}
		if d.Mapped && rOK {
			d.Fields = delayReleaseFieldChanges(lRow.Row, rRow)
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

// DelayReleaseLocalWrite is one whole-profile canonical apply
// through the bound writer, inside the caller's transaction.
// ExpectedRevision is the profile revision the preview planned
// against (CAS).
type DelayReleaseLocalWrite struct {
	Name              string
	ExpectedRevision  int64
	Row               DelayReleaseRow
	CorrelationDigest string
}

// DelayReleaseLocalWriter is the bound canonical delay/release
// writer seam (the original M04 writers once built). Nil means no
// writer is bound: pull stops truthfully and spends nothing.
type DelayReleaseLocalWriter interface {
	ApplyLocalDelayRelease(ctx context.Context, tx *sql.Tx, w DelayReleaseLocalWrite) error
}

// DelayReleaseRemoteWrite is one physical remote send through the
// bound sender. Row carries the whole desired profile.
type DelayReleaseRemoteWrite struct {
	InstanceID        string
	SourceID          string
	Kind              string
	PolicyKey         string
	Name              string
	Row               DelayReleaseRow
	DesiredDigest     string
	BaselineDigest    string
	CorrelationDigest string
}

// DelayReleaseRemoteSender is the bound remote delay/release
// writer seam. Nil means no sender is bound: push stops truthfully,
// sends nothing, spends nothing.
type DelayReleaseRemoteSender interface {
	SendDelayRelease(ctx context.Context, w DelayReleaseRemoteWrite) error
}

type delayReleaseWritersKey struct{}

type delayReleaseWriters struct {
	local  DelayReleaseLocalWriter
	remote DelayReleaseRemoteSender
}

// WithDelayReleaseWriters binds the canonical delay/release writers
// for one request.
func WithDelayReleaseWriters(ctx context.Context, local DelayReleaseLocalWriter, remote DelayReleaseRemoteSender) context.Context {
	return context.WithValue(ctx, delayReleaseWritersKey{}, delayReleaseWriters{local: local, remote: remote})
}

func delayReleaseLocalWriter(ctx context.Context) DelayReleaseLocalWriter {
	if w, ok := ctx.Value(delayReleaseWritersKey{}).(delayReleaseWriters); ok {
		return w.local
	}
	return nil
}

func delayReleaseRemoteSender(ctx context.Context) DelayReleaseRemoteSender {
	if w, ok := ctx.Value(delayReleaseWritersKey{}).(delayReleaseWriters); ok {
		return w.remote
	}
	return nil
}

// DelayReleasePreviewInput previews delay/release reconcile for one
// instance. PolicySourceIDs are kind:sourceId identities; empty
// means every discovered profile.
type DelayReleasePreviewInput struct {
	InstanceID      string   `json:"instanceId"`
	Mode            string   `json:"mode"`
	PolicySourceIDs []string `json:"policySourceIds,omitempty"`
}

// DelayReleasePreview is a sealed first preview. It writes no
// canonical row.
type DelayReleasePreview struct {
	ID             string                  `json:"id"`
	Revision       string                  `json:"revision"`
	InstanceID     string                  `json:"instanceId"`
	Mode           string                  `json:"mode"`
	SnapshotDigest string                  `json:"snapshotDigest"`
	Diffs          []DelayReleaseFieldDiff `json:"diffs"`
	ExpiresAt      string                  `json:"expiresAt"`
	Complete       bool                    `json:"complete"`
}

// DelayReleaseDecision is one explicit owner choice for one diff.
type DelayReleaseDecision struct {
	SourceID string `json:"sourceId"`
	Choice   string `json:"choice"` // keep_local|keep_remote|skip
}

// DelayReleaseExecuteInput executes one sealed preview with
// explicit decisions.
type DelayReleaseExecuteInput struct {
	RequestID               string                 `json:"requestId"`
	PreviewID               string                 `json:"previewId"`
	ExpectedPreviewRevision string                 `json:"expectedPreviewRevision"`
	Mode                    string                 `json:"mode"`
	PolicySourceIDs         []string               `json:"policySourceIds,omitempty"`
	Decisions               []DelayReleaseDecision `json:"decisions,omitempty"`
	instanceID              string
}

// DelayReleaseFieldOutcome is the per-profile durable outcome of
// one execution.
type DelayReleaseFieldOutcome struct {
	SourceID  string `json:"sourceId"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	PolicyKey string `json:"policyKey"`
	Action    string `json:"action"`
	Outcome   string `json:"outcome"` // applied|rejected|unknown|blocked|conflict|skipped|retained|stopped
	Reason    string `json:"reason,omitempty"`
}

// DelayReleaseOperation is the execution result over one sealed
// preview.
type DelayReleaseOperation struct {
	ID       string                     `json:"id"`
	Revision string                     `json:"revision"`
	State    string                     `json:"state"` // complete|review
	Applied  int                        `json:"applied"`
	Total    int                        `json:"total"`
	Outcomes []DelayReleaseFieldOutcome `json:"outcomes"`
}

// Raw remote delay profile. Delay seconds convert to canonical
// minutes only by exact checked arithmetic: a nonintegral or
// out-of-range conversion is recorded unsupported, never rounded.
// MinimumAgeSeconds is source-only semantics with no demonstrated
// canonical mapping: a present nonzero value marks the profile
// unsupported instead of being silently discarded. The wire shape
// stays provisional until the B011 source translation lands; the
// preview decoder refuses unknown fields rather than guessing.
type rawRemoteDelay struct {
	ID                   *int64  `json:"id"`
	Name                 string  `json:"name"`
	Global               *bool   `json:"global"`
	UsenetEnabled        *bool   `json:"usenetEnabled"`
	TorrentEnabled       *bool   `json:"torrentEnabled"`
	PreferredProtocol    string  `json:"preferredProtocol"`
	UsenetDelaySeconds   *int64  `json:"usenetDelaySeconds"`
	TorrentDelaySeconds  *int64  `json:"torrentDelaySeconds"`
	BypassHighestQuality *bool   `json:"bypassHighestQuality"`
	BypassFormatScore    *bool   `json:"bypassFormatScore"`
	MinimumFormatScore   *int64  `json:"minimumFormatScore"`
	MinimumAgeSeconds    *int64  `json:"minimumAgeSeconds"`
	Order                *int64  `json:"order"`
	Tags                 []int64 `json:"tags"`
}

// Raw remote release term: a bare string is a substring term; an
// object carries text with an explicit match kind and flags.
// Unknown match kinds and flags survive verbatim on the row and
// mark the profile unsupported; unknown object keys refuse decode.
type rawRemoteTerm struct {
	Text  string
	Match string
	Flags string
}

func (t *rawRemoteTerm) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		*t = rawRemoteTerm{Text: s, Match: "substring"}
		return nil
	}
	var obj struct {
		Text  *string `json:"text"`
		Value *string `json:"value"`
		Term  *string `json:"term"`
		Match *string `json:"match"`
		Type  *string `json:"type"`
		Flags *string `json:"flags"`
		Score *int64  `json:"score"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&obj); err != nil {
		return err
	}
	*t = rawRemoteTerm{Match: "substring"}
	for _, p := range []*string{obj.Text, obj.Value, obj.Term} {
		if p != nil {
			t.Text = *p
			break
		}
	}
	if obj.Match != nil {
		t.Match = *obj.Match
	}
	if obj.Type != nil {
		if obj.Match != nil && *obj.Type != *obj.Match {
			return ErrInvalid
		}
		t.Match = *obj.Type
	}
	if obj.Flags != nil {
		t.Flags = *obj.Flags
	}
	return nil
}

type rawRemoteRelease struct {
	ID                *int64          `json:"id"`
	Name              string          `json:"name"`
	Enabled           *bool           `json:"enabled"`
	Kind              *string         `json:"kind"`
	RequiredTerms     []rawRemoteTerm `json:"requiredTerms"`
	IgnoredTerms      []rawRemoteTerm `json:"ignoredTerms"`
	PreferredTerms    []rawRemoteTerm `json:"preferredTerms"`
	IndexerIDs        []int64         `json:"indexerIds"`
	IndexerID         *int64          `json:"indexerId"`
	Tags              []int64         `json:"tags"`
	ExcludedTags      []int64         `json:"excludedTags"`
	AirDateGraceHours *int64          `json:"airDateGraceHours"`
	EarlyPackDays     *int64          `json:"earlyPackDays"`
}

func idStrings(ids []int64) []string {
	if len(ids) == 0 {
		return nil
	}
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = strconv.FormatInt(id, 10)
	}
	return out
}

func boolOr(p *bool) bool { return p != nil && *p }

// secondsToMinutes converts an exact source delay in seconds to
// canonical minutes. Nonintegral, negative or over-bound values
// clamp to the nearest bound for display only and report false:
// the unsupported reason blocks any write, so the clamped value is
// never applied.
func secondsToMinutes(sec int64) (int64, bool) {
	if sec < 0 || sec%60 != 0 || sec/60 > maxDelayMinutes {
		clamped := sec / 60
		if clamped < 0 {
			clamped = 0
		}
		if clamped > maxDelayMinutes {
			clamped = maxDelayMinutes
		}
		return clamped, false
	}
	return sec / 60, true
}

func translateRemoteDelay(raw rawRemoteDelay) (DelayReleaseRow, error) {
	if raw.ID == nil || raw.Name == "" || len(raw.Name) > 128 {
		return DelayReleaseRow{}, ErrInvalid
	}
	row := DelayReleaseRow{
		Kind: delayKind, SourceID: strconv.FormatInt(*raw.ID, 10), Name: raw.Name,
		Global:               boolOr(raw.Global),
		UsenetEnabled:        boolOr(raw.UsenetEnabled),
		TorrentEnabled:       boolOr(raw.TorrentEnabled),
		PreferredProtocol:    raw.PreferredProtocol,
		BypassHighestQuality: boolOr(raw.BypassHighestQuality),
		BypassFormatScore:    boolOr(raw.BypassFormatScore),
		MinimumFormatScore:   raw.MinimumFormatScore,
		Tags:                 idStrings(raw.Tags),
	}
	add := func(code string) { row.Unsupported = appendUnique(row.Unsupported, code) }
	if raw.Global == nil {
		add("global_missing")
	}
	if raw.UsenetEnabled == nil {
		add("usenet_enabled_missing")
	}
	if raw.TorrentEnabled == nil {
		add("torrent_enabled_missing")
	}
	switch raw.PreferredProtocol {
	case "", "torrent", "usenet":
	default:
		add("preferred_protocol_unsupported")
	}
	if raw.UsenetDelaySeconds != nil {
		m, ok := secondsToMinutes(*raw.UsenetDelaySeconds)
		row.UsenetDelayMinutes = m
		if !ok {
			add("usenet_delay_seconds_unsupported")
		}
	}
	if raw.TorrentDelaySeconds != nil {
		m, ok := secondsToMinutes(*raw.TorrentDelaySeconds)
		row.TorrentDelayMinutes = m
		if !ok {
			add("torrent_delay_seconds_unsupported")
		}
	}
	if raw.MinimumAgeSeconds != nil && *raw.MinimumAgeSeconds != 0 {
		add("minimum_age_unsupported")
	}
	if raw.Order != nil {
		if *raw.Order < 0 {
			add("order_unsupported")
		} else {
			row.Order = *raw.Order
		}
	}
	return row, nil
}

func translateRemoteTerm(raw rawRemoteTerm, add func(string)) DelayTermRow {
	t := DelayTermRow(raw)
	switch raw.Match {
	case "substring":
		if raw.Flags != "" {
			add("term_flags_unsupported")
		}
	case "regex":
		for _, f := range raw.Flags {
			switch f {
			case 'i', 'm', 's':
			default:
				add("term_flags_unsupported")
			}
		}
	default:
		add("term_match_unsupported")
	}
	if raw.Text == "" {
		add("term_text_empty")
	}
	return t
}

func translateRemoteRelease(raw rawRemoteRelease) (DelayReleaseRow, error) {
	if raw.ID == nil || raw.Name == "" || len(raw.Name) > 128 {
		return DelayReleaseRow{}, ErrInvalid
	}
	row := DelayReleaseRow{
		Kind: releaseKind, SourceID: strconv.FormatInt(*raw.ID, 10), Name: raw.Name,
		Enabled: boolOr(raw.Enabled), Tags: idStrings(raw.Tags), ExcludedTags: idStrings(raw.ExcludedTags),
		AirDateGraceHours: raw.AirDateGraceHours, EarlyPackDays: raw.EarlyPackDays,
	}
	add := func(code string) { row.Unsupported = appendUnique(row.Unsupported, code) }
	if raw.Enabled == nil {
		add("enabled_missing")
	}
	if raw.Kind == nil || *raw.Kind == "" {
		add("release_kind_missing")
	} else {
		row.ReleaseKind = *raw.Kind
		if *raw.Kind != "movie" && *raw.Kind != "series" {
			add("release_kind_unsupported")
		}
	}
	for _, rt := range raw.RequiredTerms {
		row.RequiredTerms = append(row.RequiredTerms, translateRemoteTerm(rt, add))
	}
	for _, rt := range raw.IgnoredTerms {
		row.IgnoredTerms = append(row.IgnoredTerms, translateRemoteTerm(rt, add))
	}
	// Historical preferred terms have no demonstrated canonical
	// translation: explicit unsupported, never silent deletion.
	if len(raw.PreferredTerms) > 0 {
		add("preferred_terms_unsupported")
	}
	indexers := idStrings(raw.IndexerIDs)
	if raw.IndexerID != nil {
		if row.ReleaseKind == "movie" {
			indexers = append(indexers, strconv.FormatInt(*raw.IndexerID, 10))
		} else {
			// A single-indexer field on a series profile is a
			// different shape from the series indexer set.
			add("series_single_indexer_unsupported")
		}
	}
	row.IndexerSourceIDs = indexers
	// Movie profiles reference one indexer; a series set on a movie
	// profile is distinct semantics the canonical form cannot hold.
	if row.ReleaseKind == "movie" && len(indexers) > 1 {
		add("movie_indexer_set_unsupported")
	}
	return row, nil
}

// decodeDelaySource strictly decodes one remote delay/release list:
// unknown fields refuse the whole preview (preserving the last-good
// snapshot) instead of being guessed at or dropped.
func decodeDelaySource(body []byte, v any) error {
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

// delayReleaseLocalState is the current canonical profile set. No
// canonical delay/release store exists yet (the M04 delay/release
// schema/writer is unbuilt), so the local side is honestly empty:
// remote profiles plan as unmapped and pull is blocked, never
// invented from previews. Local rows appear here once that store
// lands, keyed by joinMap.
func (s *Service) delayReleaseLocalState(ctx context.Context, nameToSourceID map[string]string) ([]DelayReleaseLocalRow, error) {
	_ = nameToSourceID
	return nil, nil
}

func delayReleaseJoinMap(groups ...[]DelayReleaseRow) map[string]string {
	joinMap := map[string]string{}
	ambiguous := map[string]bool{}
	for _, rows := range groups {
		for _, r := range rows {
			key := delayReleaseKey(r)
			if prev, ok := joinMap[r.Kind+"|"+r.Name]; ok && prev != key {
				ambiguous[r.Kind+"|"+r.Name] = true
			} else {
				joinMap[r.Kind+"|"+r.Name] = key
			}
		}
	}
	for name := range ambiguous {
		delete(joinMap, name)
	}
	return joinMap
}

func (s *Service) delayReleaseSnapshotRows(ctx context.Context, tx *sql.Tx, snapshotID int64) ([]DelayReleaseRow, error) {
	var rows []DelayReleaseRow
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
			var row DelayReleaseRow
			if err := json.Unmarshal([]byte(it.TypedObservation), &row); err != nil || it.SourceID == "" || delayReleaseKey(row) != it.SourceID {
				return nil, ErrInvalid
			}
			rows = append(rows, row)
			after = it.Ordinal
		}
	}
}

func (s *Service) delayReleaseBaseline(ctx context.Context, tx *sql.Tx, instanceID string) ([]DelayReleaseRow, error) {
	snap, err := storedb.New(tx).GetActiveInteropSnapshot(ctx, storedb.GetActiveInteropSnapshotParams{
		InstanceID: instanceID, GroupCode: delayReleaseGroup,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return s.delayReleaseSnapshotRows(ctx, tx, snap.ID)
}

func delayReleaseDiffDigest(instanceID, mode string, selected []string, snapDigest string, diffs []DelayReleaseFieldDiff) string {
	sel := append([]string{}, selected...)
	sort.Strings(sel)
	raw, _ := json.Marshal(struct {
		Instance string                  `json:"instance"`
		Mode     string                  `json:"mode"`
		Selected []string                `json:"selected"`
		Snapshot string                  `json:"snapshot"`
		Diffs    []DelayReleaseFieldDiff `json:"diffs"`
	}{Instance: instanceID, Mode: mode, Selected: sel, Snapshot: snapDigest, Diffs: diffs})
	return digestOf(raw)
}

func delayReleaseEntityKind(kind string) string {
	if kind == delayKind {
		return "delay_profiles"
	}
	return "release_profiles"
}

// InteropPreviewDelayReleaseSync fetches the complete remote delay
// and release profile lists GET-only, seals them as one delay/
// release snapshot and returns the exact first-preview diff for
// the selected mode and profile scope. A failed or partial read
// of either list refuses and preserves the last-good active
// snapshot.
func (s *Service) InteropPreviewDelayReleaseSync(ctx context.Context, actor auth.Actor, in DelayReleasePreviewInput) (DelayReleasePreview, error) {
	if s.DB == nil || s.Secrets == nil {
		return DelayReleasePreview{}, ErrUnavailable
	}
	mode, err := membershipMode(in.Mode)
	if err != nil || in.InstanceID == "" || len(in.PolicySourceIDs) > 500 {
		return DelayReleasePreview{}, ErrInvalid
	}
	rec, err := s.findConnection(ctx, in.InstanceID)
	if err != nil {
		return DelayReleasePreview{}, err
	}
	if rec.State != "supported" || rec.Profile == nil {
		return DelayReleasePreview{}, ErrUnsupported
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
		return DelayReleasePreview{}, ErrUnavailable
	}
	delayBody, err := readSource(ctx, f, "/api/v3/delayprofile")
	if err != nil {
		return DelayReleasePreview{}, err
	}
	releaseBody, err := readSource(ctx, f, "/api/v3/releaseprofile")
	if err != nil {
		return DelayReleasePreview{}, err
	}
	var rawDelays []rawRemoteDelay
	if err := decodeDelaySource(delayBody, &rawDelays); err != nil || len(rawDelays) > MaxRecords {
		return DelayReleasePreview{}, ErrInvalid
	}
	var rawReleases []rawRemoteRelease
	if err := decodeDelaySource(releaseBody, &rawReleases); err != nil || len(rawReleases) > MaxRecords {
		return DelayReleasePreview{}, ErrInvalid
	}
	remoteRows := make([]DelayReleaseRow, 0, len(rawDelays)+len(rawReleases))
	for _, raw := range rawDelays {
		row, terr := translateRemoteDelay(raw)
		if terr != nil {
			return DelayReleasePreview{}, terr
		}
		remoteRows = append(remoteRows, row)
	}
	for _, raw := range rawReleases {
		row, terr := translateRemoteRelease(raw)
		if terr != nil {
			return DelayReleasePreview{}, terr
		}
		remoteRows = append(remoteRows, row)
	}
	nameCount := map[string]int{}
	for _, r := range remoteRows {
		nameCount[r.Kind+"|"+r.Name]++
	}
	for i := range remoteRows {
		if nameCount[remoteRows[i].Kind+"|"+remoteRows[i].Name] > 1 {
			remoteRows[i].Unsupported = appendUnique(remoteRows[i].Unsupported, "ambiguous_name")
		}
	}
	snap, err := BuildDelayReleaseSnapshot(in.InstanceID, remoteRows, true)
	if err != nil {
		return DelayReleasePreview{}, err
	}
	var baseline []DelayReleaseRow
	if err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		var berr error
		baseline, berr = s.delayReleaseBaseline(ctx, tx, in.InstanceID)
		return berr
	}); err != nil {
		return DelayReleasePreview{}, err
	}
	joinMap := delayReleaseJoinMap(snap.Rows, baseline)
	localRows, err := s.delayReleaseLocalState(ctx, joinMap)
	if err != nil {
		return DelayReleasePreview{}, err
	}
	diffs, err := PlanDelayRelease(in.InstanceID, mode, in.PolicySourceIDs, baseline, localRows, snap.Rows)
	if err != nil {
		return DelayReleasePreview{}, err
	}
	reportDigest := delayReleaseDiffDigest(in.InstanceID, mode, in.PolicySourceIDs, snap.Digest, diffs)
	now := s.now().UTC()
	subject := digestOf([]byte(fmt.Sprintf("%#v", actor)))
	out := DelayReleasePreview{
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
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(revision), 0) + 1 FROM interop_snapshot WHERE instance_id = ? AND group_code = ?`, in.InstanceID, delayReleaseGroup).Scan(&snapRevision); err != nil {
			return err
		}
		encoded, _ := json.Marshal(snap.Rows)
		snapRow, err := q.InsertInteropSnapshot(ctx, storedb.InsertInteropSnapshotParams{
			Revision: snapRevision, InstanceID: in.InstanceID, GroupCode: delayReleaseGroup,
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
			entityKind := delayReleaseEntityKind(row.Kind)
			key := delayReleaseKey(row)
			if err := q.InsertInteropSnapshotItem(ctx, storedb.InsertInteropSnapshotItemParams{
				SnapshotID: snapRow.ID, Ordinal: int64(i), EntityKind: entityKind,
				SourceID: key, IdentityDigest: digestOf([]byte(in.InstanceID + "|" + entityKind + "|" + key)),
				TypedObservation: string(raw), ObservationDigest: digestOf(raw),
			}); err != nil {
				return err
			}
			if _, err := q.FindInteropEntityBySource(ctx, storedb.FindInteropEntityBySourceParams{
				InstanceID: in.InstanceID, EntityKind: entityKind, SourceID: key,
			}); err != nil {
				if _, ierr := q.InsertInteropEntity(ctx, storedb.InsertInteropEntityParams{
					Revision: 1, InstanceID: in.InstanceID, EntityKind: entityKind,
					SourceID:           key,
					IdentityDigest:     digestOf([]byte(in.InstanceID + "|" + entityKind + "|" + key)),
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
		return DelayReleasePreview{}, err
	}
	return out, nil
}

func delayReleaseFieldID(d DelayReleaseFieldDiff) string { return "policy:" + d.SourceID }

func (s *Service) delayReleaseEntity(ctx context.Context, tx *sql.Tx, instanceID string, d DelayReleaseFieldDiff) (storedb.InteropEntity, error) {
	q := storedb.New(tx)
	entityKind := delayReleaseEntityKind(d.Kind)
	entity, err := q.FindInteropEntityBySource(ctx, storedb.FindInteropEntityBySourceParams{
		InstanceID: instanceID, EntityKind: entityKind, SourceID: d.SourceID,
	})
	if err == nil {
		return entity, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return storedb.InteropEntity{}, err
	}
	return q.InsertInteropEntity(ctx, storedb.InsertInteropEntityParams{
		Revision: 1, InstanceID: instanceID, EntityKind: entityKind,
		SourceID: d.SourceID, IdentityDigest: digestOf([]byte(instanceID + "|" + entityKind + "|" + d.SourceID)),
		CanonicalNamespace: sql.NullString{}, CanonicalID: sql.NullString{},
		SourceIncarnationDigest: sql.NullString{}, Disposition: "review",
		ProfileID: sql.NullString{}, ProfileRevision: sql.NullInt64{},
		EvidenceDigest: digestOf([]byte(d.SourceID)),
	})
}

func (s *Service) delayReleaseBaselineRow(ctx context.Context, tx *sql.Tx, instanceID string, entityID int64, fieldID, fb string, opID int64, d DelayReleaseFieldDiff, desired DelayReleaseRow) (int64, error) {
	q := storedb.New(tx)
	var foundID int64
	berr := tx.QueryRowContext(ctx, `SELECT id FROM interop_field_baseline WHERE instance_id = ? AND group_code = ? AND entity_id = ? AND field_id = ? AND accepted_baseline_digest = ?`,
		instanceID, delayReleaseGroup, entityID, fieldID, fb).Scan(&foundID)
	if berr == nil {
		return foundID, nil
	}
	if !errors.Is(berr, sql.ErrNoRows) {
		return 0, berr
	}
	desiredRaw, _ := json.Marshal(desired)
	bl, ierr := q.InsertInteropFieldBaseline(ctx, storedb.InsertInteropFieldBaselineParams{
		Revision: 1, InstanceID: instanceID, GroupCode: delayReleaseGroup,
		EntityID: entityID, FieldID: fieldID, AcceptedBaselineDigest: fb,
		BaselineValue: sql.NullString{String: string(desiredRaw), Valid: true},
		LocalRevision: d.LocalRevision, RemoteDigest: sql.NullString{String: delayReleaseDigest(desired), Valid: true},
		State: "known", ManagedScopeID: sql.NullInt64{}, AcceptedByOperationID: opID,
	})
	if ierr != nil {
		return 0, ierr
	}
	return bl.ID, nil
}

type delayReleaseReserve struct {
	opID         int64
	baselineID   int64
	sendID       int64
	auditID1     int64
	itemRevision int64
	correlation  string
	replayed     string
}

// applyDelayReleasePull performs the whole pull in one transaction:
// reserve, canonical whole-profile save, terminal audit. Any
// failure rolls back every row including the profile save. A pull
// audit is a single applied transition (seq 1) by the audit trigger
// rules.
func (s *Service) applyDelayReleasePull(ctx context.Context, actor auth.Actor, subject string, in DelayReleaseExecuteInput, previewID int64, d DelayReleaseFieldDiff, desired DelayReleaseRow, local DelayReleaseLocalRow, nowUnix int64) (string, string) {
	writer := delayReleaseLocalWriter(ctx)
	fieldID := delayReleaseFieldID(d)
	desiredDigest := delayReleaseDigest(desired)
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
			SubjectDigest: subject, Kind: "sync", ResourceNamespace: "delay_release_sync",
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
		entity, ferr := s.delayReleaseEntity(ctx, tx, in.instanceID, d)
		if ferr != nil {
			return ferr
		}
		op, oerr := q.InsertInteropOperation(ctx, storedb.InsertInteropOperationParams{
			Revision: 1, SubjectDigest: subject, Kind: "sync", RequestID: reqKey,
			PayloadDigest: payloadD, ResourceNamespace: "delay_release_sync",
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
		baselineID, berr := s.delayReleaseBaselineRow(ctx, tx, in.instanceID, entity.ID, fieldID, fb, op.ID, d, desired)
		if berr != nil {
			return berr
		}
		ordinal := int64(0)
		if err := q.InsertInteropOperationItem(ctx, storedb.InsertInteropOperationItemParams{
			OperationID: op.ID, Ordinal: ordinal,
			CanonicalItemNamespace: "delay_release_profile", CanonicalItemID: d.PolicyKey,
			SelectedMembershipDigest: fb,
			ExpectedFenceID:          "delay-release-sync", ExpectedFenceRevision: 0,
			ExpectedFenceDigest: digestOf([]byte("delay-release-sync")),
			Outcome:             "pending", OwnerRef: sql.NullString{}, Revision: 1, Reason: sql.NullString{},
			SyncFieldBaselineID: sql.NullInt64{Int64: baselineID, Valid: true},
			SyncFieldID:         sql.NullString{String: fieldID, Valid: true},
			SyncDirection:       sql.NullString{String: "pull", Valid: true},
			AuditSequence:       0, AuditState: sql.NullString{}, LastAuditID: sql.NullInt64{},
		}); err != nil {
			return err
		}
		writerErr = writer.ApplyLocalDelayRelease(ctx, tx, DelayReleaseLocalWrite{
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

// reserveDelayReleasePush reserves the send and its audit
// transition in one transaction. A prior send for the same field
// and accepted baseline (any request) replays instead of spending
// a second physical send.
func (s *Service) reserveDelayReleasePush(ctx context.Context, actor auth.Actor, subject string, in DelayReleaseExecuteInput, previewID int64, d DelayReleaseFieldDiff, desired DelayReleaseRow, nowUnix int64) (delayReleaseReserve, error) {
	var res delayReleaseReserve
	fieldID := delayReleaseFieldID(d)
	desiredDigest := delayReleaseDigest(desired)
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
			SubjectDigest: subject, Kind: "sync", ResourceNamespace: "delay_release_sync",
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
		perr := tx.QueryRowContext(ctx, `SELECT s.state FROM interop_send s WHERE s.effect_kind = 'delay_release_sync' AND s.baseline_digest = ? AND s.target_source_id = ? AND s.target_instance_id = ? ORDER BY s.id LIMIT 1`,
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
		entity, ferr := s.delayReleaseEntity(ctx, tx, in.instanceID, d)
		if ferr != nil {
			return ferr
		}
		op, oerr := q.InsertInteropOperation(ctx, storedb.InsertInteropOperationParams{
			Revision: 1, SubjectDigest: subject, Kind: "sync", RequestID: reqKey,
			PayloadDigest: payloadD, ResourceNamespace: "delay_release_sync",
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
		baselineID, berr := s.delayReleaseBaselineRow(ctx, tx, in.instanceID, entity.ID, fieldID, fb, op.ID, d, desired)
		if berr != nil {
			return berr
		}
		res.baselineID = baselineID
		ordinal := int64(0)
		if err := q.InsertInteropOperationItem(ctx, storedb.InsertInteropOperationItemParams{
			OperationID: op.ID, Ordinal: ordinal,
			CanonicalItemNamespace: "delay_release_profile", CanonicalItemID: d.PolicyKey,
			SelectedMembershipDigest: fb,
			ExpectedFenceID:          "delay-release-sync", ExpectedFenceRevision: 0,
			ExpectedFenceDigest: digestOf([]byte("delay-release-sync")),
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
			EffectKind: "delay_release_sync", TargetInstanceID: in.instanceID,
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

func (s *Service) finishDelayReleasePush(ctx context.Context, actor auth.Actor, res delayReleaseReserve, d DelayReleaseFieldDiff, desired DelayReleaseRow, outcome string, nowUnix int64) error {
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
		desiredDigest := delayReleaseDigest(desired)
		eventDigest := digestOf([]byte(fmt.Sprintf("%d|0|2|%s|push|%s", res.opID, res.correlation, outcome)))
		observed := sql.NullString{}
		if outcome == "applied" {
			observed = sql.NullString{String: desiredDigest, Valid: true}
		}
		audit2, aerr := q.InsertInteropWriteAudit(ctx, storedb.InsertInteropWriteAuditParams{
			OperationID: res.opID, ItemOrdinal: 0, TransitionSequence: 2,
			PreviousSequence: sql.NullInt64{Int64: 1, Valid: true}, PreviousAuditID: sql.NullInt64{Int64: res.auditID1, Valid: true},
			SendID:          sql.NullInt64{Int64: res.sendID, Valid: res.sendID > 0},
			FieldBaselineID: res.baselineID, FieldID: delayReleaseFieldID(d), Direction: "push",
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

// InteropExecuteDelayReleaseSync executes one sealed preview.
// Current local profiles and the sealed snapshot are re-planned
// and the diff digest recomputed: any drift or scope change since
// the preview refuses as stale. Profiles progress independently;
// a failed pull rolls back only its own profile and audit rows.
func (s *Service) InteropExecuteDelayReleaseSync(ctx context.Context, actor auth.Actor, in DelayReleaseExecuteInput) (DelayReleaseOperation, error) {
	if s.DB == nil {
		return DelayReleaseOperation{}, ErrUnavailable
	}
	mode, err := membershipMode(in.Mode)
	if err != nil || !validRequestID(in.RequestID) || len(in.Decisions) > 500 || len(in.PolicySourceIDs) > 500 {
		return DelayReleaseOperation{}, ErrInvalid
	}
	previewID, err := parsePositive(in.PreviewID)
	if err != nil {
		return DelayReleaseOperation{}, ErrInvalid
	}
	previewRev, err := strconv.ParseInt(in.ExpectedPreviewRevision, 10, 64)
	if err != nil || previewRev <= 0 {
		return DelayReleaseOperation{}, ErrInvalid
	}
	now := s.now().UTC()
	subject := digestOf([]byte(fmt.Sprintf("%#v", actor)))

	var preview storedb.InteropPreview
	var remoteRows, baselineRows []DelayReleaseRow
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
		remoteRows, rerr = s.delayReleaseSnapshotRows(ctx, tx, pv.SnapshotID.Int64)
		if rerr != nil {
			return rerr
		}
		baselineRows, rerr = s.delayReleaseBaseline(ctx, tx, pv.InstanceID)
		return rerr
	})
	if err != nil {
		return DelayReleaseOperation{}, err
	}
	in.instanceID = preview.InstanceID
	joinMap := delayReleaseJoinMap(remoteRows, baselineRows)
	localRows, err := s.delayReleaseLocalState(ctx, joinMap)
	if err != nil {
		return DelayReleaseOperation{}, err
	}
	snap, err := BuildDelayReleaseSnapshot(preview.InstanceID, remoteRows, true)
	if err != nil {
		return DelayReleaseOperation{}, err
	}
	diffs, err := PlanDelayRelease(preview.InstanceID, mode, in.PolicySourceIDs, baselineRows, localRows, remoteRows)
	if err != nil {
		return DelayReleaseOperation{}, err
	}
	if delayReleaseDiffDigest(preview.InstanceID, mode, in.PolicySourceIDs, snap.Digest, diffs) != preview.ReportDigest {
		return DelayReleaseOperation{}, ErrConflict
	}
	remoteBy := map[string]DelayReleaseRow{}
	for _, r := range remoteRows {
		remoteBy[delayReleaseKey(r)] = r
	}
	localBy := map[string]DelayReleaseLocalRow{}
	for _, r := range localRows {
		localBy[r.Key] = r
	}

	decisionBy := map[string]string{}
	for _, dec := range in.Decisions {
		if dec.SourceID == "" {
			return DelayReleaseOperation{}, ErrInvalid
		}
		decisionBy[dec.SourceID] = dec.Choice
	}

	out := DelayReleaseOperation{ID: in.PreviewID, Revision: "1", State: "complete"}
	blockers := 0
	for _, d := range diffs {
		if d.Change == "unchanged" {
			continue
		}
		outcome := DelayReleaseFieldOutcome{SourceID: d.SourceID, Kind: d.Kind, Name: d.Name, PolicyKey: d.PolicyKey, Action: d.Action}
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
			o, reason := s.applyDelayReleaseField(ctx, actor, subject, in, previewID, d, action, remoteBy, localBy, now.Unix())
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
			InstanceID: preview.InstanceID, GroupCode: delayReleaseGroup,
			SnapshotID: preview.SnapshotID.Int64, SnapshotRevision: snapRev, ScopeDigest: snap.Digest,
		})
	}); err != nil {
		return DelayReleaseOperation{}, err
	}
	return out, nil
}

func (s *Service) applyDelayReleaseField(ctx context.Context, actor auth.Actor, subject string, in DelayReleaseExecuteInput, previewID int64, d DelayReleaseFieldDiff, direction string, remoteBy map[string]DelayReleaseRow, localBy map[string]DelayReleaseLocalRow, nowUnix int64) (string, string) {
	local, lok := localBy[d.SourceID]
	if direction == "pull" {
		if delayReleaseLocalWriter(ctx) == nil {
			return "stopped", "no_local_writer"
		}
		desired, rok := remoteBy[d.SourceID]
		if !rok || !lok {
			return "blocked", "blocked_unmapped"
		}
		if len(desired.Unsupported) > 0 {
			return "blocked", desired.Unsupported[0]
		}
		return s.applyDelayReleasePull(ctx, actor, subject, in, previewID, d, desired, local, nowUnix)
	}
	if delayReleaseRemoteSender(ctx) == nil {
		return "stopped", "no_remote_sender"
	}
	if !lok {
		return "blocked", "blocked_unmapped"
	}
	desired := local.Row
	res, err := s.reserveDelayReleasePush(ctx, actor, subject, in, previewID, d, desired, nowUnix)
	if err != nil {
		if errors.Is(err, ErrConflict) {
			return "blocked", "revision_conflict"
		}
		return "rejected", "reserve_failed"
	}
	if res.replayed != "" {
		return res.replayed, "replayed"
	}
	desiredDigest := delayReleaseDigest(desired)
	fb := digestOf([]byte(fmt.Sprintf("%s|%s|%s|%s", d.SourceID, delayReleaseFieldID(d), valStr(d.Baseline), desiredDigest)))
	sendErr := delayReleaseRemoteSender(ctx).SendDelayRelease(ctx, DelayReleaseRemoteWrite{
		InstanceID: in.instanceID, SourceID: d.SourceID, Kind: d.Kind, PolicyKey: d.PolicyKey,
		Name: d.Name, Row: desired,
		DesiredDigest:     desiredDigest,
		BaselineDigest:    fb,
		CorrelationDigest: res.correlation,
	})
	outcome := "applied"
	if sendErr != nil {
		outcome = "unknown"
	}
	if ferr := s.finishDelayReleasePush(ctx, actor, res, d, desired, outcome, nowUnix); ferr != nil {
		return "unknown", "finish_failed"
	}
	if outcome == "applied" {
		return outcome, ""
	}
	return outcome, "send_unknown"
}
