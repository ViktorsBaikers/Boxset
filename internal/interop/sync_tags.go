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
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// Tag reconcile in four modes over one complete remote snapshot. Tag
// identity is the SourceKey (instance|tag|source tag id), never the name:
// the remote dictionary label only joins a local canonical tag to that
// SourceKey for display and for the bound local writer. A local tag whose
// name is absent from the dictionary (or whose label is ambiguous) is
// unmanaged: it is retained untouched in every mode. Pull writes only
// through the bound canonical local writer (attach/detach by title; the
// tag row itself is never hard-deleted); push writes only through the
// bound remote sender. A nil writer stops the effect truthfully with
// zero sends and nothing spent. Every physical write is reserved,
// audited and only then performed; an unknown push outcome is never
// resent. No media file is ever touched.

const tagsGroup = "tags"

const maxTagRows = 500000

// TagRow is one present tag attachment in a complete snapshot: source
// title id plus source tag id. Absence from a complete snapshot is the
// known-empty value false; a failed or partial read never becomes a
// snapshot at all.
type TagRow struct {
	SourceID    string `json:"sourceId"`
	TagSourceID string `json:"tagSourceId"`
	TagName     string `json:"tagName,omitempty"`
}

// TagsSnapshot is a sorted, digested complete attachment set.
type TagsSnapshot struct {
	InstanceID string
	Rows       []TagRow
	Digest     string
	Complete   bool
}

func tagRowDigest(r TagRow) string {
	return digestOf([]byte(fmt.Sprintf("%s|%s|%s", r.SourceID, r.TagSourceID, r.TagName)))
}

// BuildTagsSnapshot validates and digests a complete attachment set. A
// non-complete set, a duplicate (title, tag) pair or an over-bound set
// is refused: partial input never activates as an empty tag set.
func BuildTagsSnapshot(instanceID string, rows []TagRow, complete bool) (TagsSnapshot, error) {
	if instanceID == "" || len(instanceID) > 128 || !complete || len(rows) > maxTagRows {
		return TagsSnapshot{}, ErrInvalid
	}
	sorted := make([]TagRow, len(rows))
	copy(sorted, rows)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].SourceID != sorted[j].SourceID {
			return sorted[i].SourceID < sorted[j].SourceID
		}
		return sorted[i].TagSourceID < sorted[j].TagSourceID
	})
	var b strings.Builder
	seen := map[string]bool{}
	for _, r := range sorted {
		key := r.SourceID + "|" + r.TagSourceID
		if r.SourceID == "" || len(r.SourceID) > 128 || r.TagSourceID == "" || len(r.TagSourceID) > 128 || len(r.TagName) > 64 || seen[key] {
			return TagsSnapshot{}, ErrInvalid
		}
		seen[key] = true
		b.WriteString(tagRowDigest(r))
		b.WriteByte('\n')
	}
	return TagsSnapshot{InstanceID: instanceID, Rows: sorted, Digest: digestOf([]byte(b.String())), Complete: true}, nil
}

// TagTitle is the local mapping state for one source title.
type TagTitle struct {
	SourceID string
	Mapped   bool
	TitleID  int64
}

// TagLocalRow is one local attachment keyed by source tag id, or by the
// "local:<name>" unmanaged sentinel when no dictionary label joins it.
type TagLocalRow struct {
	SourceID    string
	TagSourceID string
	TagName     string
}

// TagsFieldDiff is one planned attachment change with its mode action.
type TagsFieldDiff struct {
	SourceID    string `json:"sourceId"`
	TagSourceID string `json:"tagSourceId"`
	TagKey      string `json:"tagKey"`
	TagName     string `json:"tagName,omitempty"`
	Baseline    *bool  `json:"baseline"`
	Local       *bool  `json:"local"`
	Remote      *bool  `json:"remote"`
	Change      string `json:"change"` // unchanged|remote_only|local_only|both_changed|unmanaged|unmapped
	Action      string `json:"action"` // none|pull|push|conflict|needs_confirm_soft_delete|blocked_unmapped|none_retained|skip_mode
	Mapped      bool   `json:"mapped"`
	Unmanaged   bool   `json:"unmanaged"`
	TitleID     int64  `json:"titleId,omitempty"`
}

func boolDigest(v *bool) string { return valDigest(v) }

func attachmentSet(rows []TagRow) map[string]TagRow {
	out := make(map[string]TagRow, len(rows))
	for _, r := range rows {
		out[r.SourceID+"|"+r.TagSourceID] = r
	}
	return out
}

// PlanTags computes per-attachment diffs for the selected mode and tag
// scope (empty selected means every discovered tag). Values are
// tri-state: a title absent on a side is nil (unknown), a present title
// with the tag is true, without it false — so known-empty differs from
// unknown and both-changed is reachable. Both-changed attachments stay
// conflicts for an explicit decision; a remote removal needs an explicit
// soft-delete confirmation; unmanaged local tags are retained in every
// mode; an unmapped title blocks pull. First sync (no baseline titles)
// adopts the local row as baseline, so only remote movement shows. It
// performs no I/O and writes nothing.
func PlanTags(instanceID, mode string, selected []string, baseline []TagRow, baseTitles []string, localTitles []TagTitle, local []TagLocalRow, remote []TagRow, remoteTitles []string) ([]TagsFieldDiff, error) {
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
	baseBy := attachmentSet(baseline)
	remoteBy := attachmentSet(remote)
	localBy := map[string]TagLocalRow{}
	for _, r := range local {
		localBy[r.SourceID+"|"+r.TagSourceID] = r
	}
	titleBy := map[string]TagTitle{}
	for _, t := range localTitles {
		titleBy[t.SourceID] = t
	}
	baseTitleSet := map[string]bool{}
	for _, t := range baseTitles {
		baseTitleSet[t] = true
	}
	remoteTitleSet := map[string]bool{}
	for _, t := range remoteTitles {
		remoteTitleSet[t] = true
	}
	firstSync := len(baseTitles) == 0 && len(baseline) == 0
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

	diffs := make([]TagsFieldDiff, 0, len(sortedKeys))
	for _, k := range sortedKeys {
		parts := strings.SplitN(k, "|", 2)
		titleID, tagID := parts[0], parts[1]
		if len(sel) > 0 && !sel[tagID] {
			continue
		}
		bRow, bOK := baseBy[k]
		rRow, rOK := remoteBy[k]
		lRow, lOK := localBy[k]
		tt, mapped := titleBy[titleID]
		unmanaged := lOK && !bOK && !rOK && strings.HasPrefix(tagID, "local:")
		name := rRow.TagName
		if name == "" {
			name = bRow.TagName
		}
		if name == "" {
			name = lRow.TagName
		}
		if strings.HasPrefix(tagID, "local:") {
			name = strings.TrimPrefix(tagID, "local:")
		}
		d := TagsFieldDiff{
			SourceID: titleID, TagSourceID: tagID,
			TagKey: instanceID + "|tag|" + tagID, TagName: name,
			Mapped: mapped && tt.Mapped, Unmanaged: unmanaged,
		}
		if d.Mapped {
			d.TitleID = tt.TitleID
		}
		var b, r, l *bool
		if remoteTitleSet[titleID] {
			r = new(rOK)
		}
		if baseTitleSet[titleID] {
			b = new(bOK)
		}
		if !d.Mapped {
			d.Change = "unmapped"
		} else {
			l = new(lOK)
			if firstSync {
				b = new(*l)
			}
			switch {
			case unmanaged:
				d.Change = "unmanaged"
			case equalVal(l, b) && equalVal(r, b):
				d.Change = "unchanged"
			case equalVal(l, r):
				d.Change = "unchanged"
			case equalVal(l, b):
				d.Change = "remote_only"
			case equalVal(r, b):
				d.Change = "local_only"
			default:
				d.Change = "both_changed"
			}
		}
		d.Baseline, d.Local, d.Remote = b, l, r
		switch {
		case d.Unmanaged:
			d.Action = "none_retained"
		case d.Change == "unchanged":
			d.Action = "none"
		case m == "off":
			d.Action = "skip_mode"
		case d.Change == "both_changed":
			d.Action = "conflict"
		case d.Change == "unmapped":
			if (m == "pull" || m == "two_way") && rOK && !bOK {
				d.Action = "blocked_unmapped"
			} else {
				d.Action = "skip_mode"
			}
		case (m == "pull" || m == "two_way") && d.Change == "remote_only":
			if r != nil && *r {
				d.Action = "pull"
			} else {
				// Source removal of a baselined tag (or of its whole
				// title): soft detach only, after explicit confirmation.
				d.Action = "needs_confirm_soft_delete"
			}
		case (m == "push" || m == "two_way") && d.Change == "local_only":
			d.Action = "push"
		default:
			d.Action = "skip_mode"
		}
		diffs = append(diffs, d)
	}
	return diffs, nil
}

// TagLocalWrite is one canonical local apply through the bound writer.
// Present=false detaches the tag from the title only; the canonical tag
// row is never deleted by sync.
type TagLocalWrite struct {
	SourceID          string
	TagSourceID       string
	TagKey            string
	TagName           string
	TitleID           int64
	Present           bool
	CorrelationDigest string
}

// TagLocalWriter is the bound canonical tag writer seam. Nil means no
// writer is bound: pull stops truthfully and spends nothing.
type TagLocalWriter interface {
	ApplyLocalTag(ctx context.Context, w TagLocalWrite) error
}

// TagRemoteWrite is one physical remote send through the bound sender.
type TagRemoteWrite struct {
	InstanceID        string
	SourceID          string
	TagSourceID       string
	TagKey            string
	TagName           string
	Present           bool
	DesiredDigest     string
	BaselineDigest    string
	CorrelationDigest string
}

// TagRemoteSender is the bound remote tag writer seam. Nil means no
// sender is bound: push stops truthfully, sends nothing, spends nothing.
type TagRemoteSender interface {
	SendTag(ctx context.Context, w TagRemoteWrite) error
}

type tagsWritersKey struct{}

type tagsWriters struct {
	local  TagLocalWriter
	remote TagRemoteSender
}

// WithTagsWriters binds the canonical tag writers for one request.
func WithTagsWriters(ctx context.Context, local TagLocalWriter, remote TagRemoteSender) context.Context {
	return context.WithValue(ctx, tagsWritersKey{}, tagsWriters{local: local, remote: remote})
}

func tagLocalWriter(ctx context.Context) TagLocalWriter {
	if w, ok := ctx.Value(tagsWritersKey{}).(tagsWriters); ok {
		return w.local
	}
	return nil
}

func tagRemoteSender(ctx context.Context) TagRemoteSender {
	if w, ok := ctx.Value(tagsWritersKey{}).(tagsWriters); ok {
		return w.remote
	}
	return nil
}

// TagsPreviewInput previews tag reconcile for one instance.
type TagsPreviewInput struct {
	InstanceID   string   `json:"instanceId"`
	Mode         string   `json:"mode"`
	TagSourceIDs []string `json:"tagSourceIds,omitempty"`
}

// TagsPreview is a sealed first preview. It writes no canonical row.
type TagsPreview struct {
	ID             string          `json:"id"`
	Revision       string          `json:"revision"`
	InstanceID     string          `json:"instanceId"`
	Mode           string          `json:"mode"`
	SnapshotDigest string          `json:"snapshotDigest"`
	Diffs          []TagsFieldDiff `json:"diffs"`
	ExpiresAt      string          `json:"expiresAt"`
	Complete       bool            `json:"complete"`
}

// TagsDecision is one explicit owner choice for one attachment diff.
type TagsDecision struct {
	SourceID    string `json:"sourceId"`
	TagSourceID string `json:"tagSourceId"`
	Choice      string `json:"choice"` // keep_local|keep_remote|skip|confirm_soft_delete
}

// TagsExecuteInput executes one sealed preview with explicit decisions.
type TagsExecuteInput struct {
	RequestID               string         `json:"requestId"`
	PreviewID               string         `json:"previewId"`
	ExpectedPreviewRevision string         `json:"expectedPreviewRevision"`
	Mode                    string         `json:"mode"`
	TagSourceIDs            []string       `json:"tagSourceIds,omitempty"`
	Decisions               []TagsDecision `json:"decisions,omitempty"`
	instanceID              string
}

// TagsFieldOutcome is the per-attachment durable outcome of one execution.
type TagsFieldOutcome struct {
	SourceID    string `json:"sourceId"`
	TagSourceID string `json:"tagSourceId"`
	TagKey      string `json:"tagKey"`
	Action      string `json:"action"`
	Outcome     string `json:"outcome"` // applied|rejected|unknown|blocked|conflict|skipped|retained|stopped
	Reason      string `json:"reason,omitempty"`
}

// TagsOperation is the execution result over one sealed preview.
type TagsOperation struct {
	ID       string             `json:"id"`
	Revision string             `json:"revision"`
	State    string             `json:"state"` // complete|review
	Applied  int                `json:"applied"`
	Total    int                `json:"total"`
	Outcomes []TagsFieldOutcome `json:"outcomes"`
}

type rawTagDict struct {
	ID    *int64 `json:"id"`
	Label string `json:"label"`
	Name  string `json:"name"`
}

func (s *Service) tagLocalState(ctx context.Context, instanceID string, labelToSourceID map[string]string) ([]TagTitle, []TagLocalRow, error) {
	var titles []TagTitle
	var local []TagLocalRow
	err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
			SELECT e.source_id, s.id, t.id, tg.name
			FROM interop_entity e
			LEFT JOIN slot s ON e.canonical_namespace = 'slot' AND CAST(s.id AS TEXT) = e.canonical_id
			LEFT JOIN title t ON t.id = s.title_id
			LEFT JOIN library_tag lt ON lt.title_id = t.id
			LEFT JOIN tag tg ON tg.id = lt.tag_id
			WHERE e.instance_id = ? AND e.entity_kind = 'library'
			ORDER BY e.source_id, tg.name`, instanceID)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		seenTitle := map[string]bool{}
		for rows.Next() {
			var src string
			var slotID, titleID sql.NullInt64
			var name sql.NullString
			if err := rows.Scan(&src, &slotID, &titleID, &name); err != nil {
				return err
			}
			if !seenTitle[src] {
				seenTitle[src] = true
				tt := TagTitle{SourceID: src}
				if slotID.Valid && slotID.Int64 > 0 && titleID.Valid && titleID.Int64 > 0 {
					tt.Mapped = true
					tt.TitleID = titleID.Int64
				}
				titles = append(titles, tt)
			}
			if name.Valid && name.String != "" {
				tagID, ok := labelToSourceID[name.String]
				if !ok {
					tagID = "local:" + name.String
				}
				local = append(local, TagLocalRow{SourceID: src, TagSourceID: tagID, TagName: name.String})
			}
		}
		return rows.Err()
	})
	return titles, local, err
}

// tagsSnapshotRows reads per-title items: one "tags" item per remote
// title whose observation is that title's attachment array (empty for a
// known-empty title). Titles are the item source ids.
func (s *Service) tagsSnapshotRows(ctx context.Context, tx *sql.Tx, snapshotID int64) ([]TagRow, []string, error) {
	var rows []TagRow
	var titles []string
	var after int64 = -1
	for {
		items, err := storedb.New(tx).ListInteropSnapshotItems(ctx, storedb.ListInteropSnapshotItemsParams{
			SnapshotID: snapshotID, Ordinal: after, Limit: 500,
		})
		if err != nil {
			return nil, nil, err
		}
		if len(items) == 0 {
			return rows, titles, nil
		}
		for _, it := range items {
			var titleRows []TagRow
			if err := json.Unmarshal([]byte(it.TypedObservation), &titleRows); err != nil || it.SourceID == "" {
				return nil, nil, ErrInvalid
			}
			for _, r := range titleRows {
				if r.SourceID == "" || r.TagSourceID == "" {
					return nil, nil, ErrInvalid
				}
			}
			rows = append(rows, titleRows...)
			titles = append(titles, it.SourceID)
			after = it.Ordinal
		}
	}
}

func (s *Service) tagsBaseline(ctx context.Context, tx *sql.Tx, instanceID string) ([]TagRow, []string, error) {
	snap, err := storedb.New(tx).GetActiveInteropSnapshot(ctx, storedb.GetActiveInteropSnapshotParams{
		InstanceID: instanceID, GroupCode: tagsGroup,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	return s.tagsSnapshotRows(ctx, tx, snap.ID)
}

func tagsDiffDigest(instanceID, mode string, selected []string, snapDigest string, diffs []TagsFieldDiff) string {
	sel := append([]string{}, selected...)
	sort.Strings(sel)
	raw, _ := json.Marshal(struct {
		Instance string          `json:"instance"`
		Mode     string          `json:"mode"`
		Selected []string        `json:"selected"`
		Snapshot string          `json:"snapshot"`
		Diffs    []TagsFieldDiff `json:"diffs"`
	}{Instance: instanceID, Mode: mode, Selected: sel, Snapshot: snapDigest, Diffs: diffs})
	return digestOf(raw)
}

// InteropPreviewTagsSync fetches the complete remote title list and tag
// dictionary GET-only, seals them as a tags snapshot and returns the
// exact first-preview diff for the selected mode and tag scope. A failed
// or partial read refuses and preserves the last-good active snapshot.
func (s *Service) InteropPreviewTagsSync(ctx context.Context, actor auth.Actor, in TagsPreviewInput) (TagsPreview, error) {
	if s.DB == nil || s.Secrets == nil {
		return TagsPreview{}, ErrUnavailable
	}
	mode, err := membershipMode(in.Mode)
	if err != nil || in.InstanceID == "" || len(in.TagSourceIDs) > 500 {
		return TagsPreview{}, ErrInvalid
	}
	rec, err := s.findConnection(ctx, in.InstanceID)
	if err != nil {
		return TagsPreview{}, err
	}
	if rec.State != "supported" || rec.Profile == nil {
		return TagsPreview{}, ErrUnsupported
	}
	profile := *rec.Profile
	var apiKeyFn func(context.Context) ([]byte, error)
	if rec.SecretID > 0 {
		id, purpose := rec.SecretID, fmt.Sprintf("interop-connection/%d", rec.SnapshotID)
		apiKeyFn = func(context.Context) ([]byte, error) { return s.openCredential(id, purpose) }
	}
	ot := &outbound.Target{ID: rec.InstanceID, Origin: outbound.Origin{Scheme: rec.Scheme, Host: rec.Host, Port: rec.Port}, Private: true}
	f := s.fetcher(rec.URL, ot, apiKeyFn)
	if f == nil {
		return TagsPreview{}, ErrUnavailable
	}
	listPath := "/api/v3/movie"
	if profile.Family == "series" {
		listPath = "/api/v3/series"
	}
	body, err := readSource(ctx, f, listPath)
	if err != nil {
		return TagsPreview{}, err
	}
	tagBody, err := readSource(ctx, f, "/api/v3/tag")
	if err != nil {
		// Unknown dictionary is not a known-empty one: refuse.
		return TagsPreview{}, err
	}
	var dict []rawTagDict
	if err := decodeSource(tagBody, &dict); err != nil || len(dict) > MaxRecords {
		return TagsPreview{}, ErrInvalid
	}
	labels := map[string]string{}
	for _, d := range dict {
		if d.ID == nil {
			return TagsPreview{}, ErrInvalid
		}
		id := strconv.FormatInt(*d.ID, 10)
		label := d.Label
		if label == "" {
			label = d.Name
		}
		if label == "" || len(label) > 64 {
			return TagsPreview{}, ErrInvalid
		}
		labels[id] = label
	}
	evidenceDigest := digestOf([]byte(rec.InstanceID + "|" + profile.ID + "|" + profile.AppBuild))
	titles, _, _, err := decodeTitles(body, profile.Family, evidenceDigest)
	if err != nil {
		return TagsPreview{}, err
	}
	remoteRows := make([]TagRow, 0)
	for _, t := range titles {
		for _, tagID := range t.TagIDs {
			label, ok := labels[tagID]
			if !ok {
				// Title names a tag the dictionary does not know:
				// partial evidence, never an empty tag set.
				return TagsPreview{}, ErrInvalid
			}
			remoteRows = append(remoteRows, TagRow{SourceID: t.SourceID, TagSourceID: tagID, TagName: label})
		}
	}
	snap, err := BuildTagsSnapshot(in.InstanceID, remoteRows, true)
	if err != nil {
		return TagsPreview{}, err
	}
	var baseline []TagRow
	var baseTitles []string
	if err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		var berr error
		baseline, baseTitles, berr = s.tagsBaseline(ctx, tx, in.InstanceID)
		return berr
	}); err != nil {
		return TagsPreview{}, err
	}
	remoteTitles := make([]string, 0, len(titles))
	for _, t := range titles {
		remoteTitles = append(remoteTitles, t.SourceID)
	}
	// Join only labels the remote titles or the baseline reference, so
	// execute can rebuild the same map from sealed rows. Every other
	// local tag stays unmanaged and is retained.
	joinMap := map[string]string{}
	joinAmbiguous := map[string]bool{}
	join := func(name, id string) {
		if prev, ok := joinMap[name]; ok && prev != id {
			joinAmbiguous[name] = true
		} else {
			joinMap[name] = id
		}
	}
	for _, r := range snap.Rows {
		join(r.TagName, r.TagSourceID)
	}
	for _, r := range baseline {
		join(r.TagName, r.TagSourceID)
	}
	for name := range joinAmbiguous {
		delete(joinMap, name)
	}
	localTitles, localRows, err := s.tagLocalState(ctx, in.InstanceID, joinMap)
	if err != nil {
		return TagsPreview{}, err
	}
	diffs, err := PlanTags(in.InstanceID, mode, in.TagSourceIDs, baseline, baseTitles, localTitles, localRows, snap.Rows, remoteTitles)
	if err != nil {
		return TagsPreview{}, err
	}
	reportDigest := tagsDiffDigest(in.InstanceID, mode, in.TagSourceIDs, snap.Digest, diffs)
	now := s.now().UTC()
	subject := digestOf([]byte(fmt.Sprintf("%#v", actor)))
	out := TagsPreview{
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
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(revision), 0) + 1 FROM interop_snapshot WHERE instance_id = ? AND group_code = ?`, in.InstanceID, tagsGroup).Scan(&snapRevision); err != nil {
			return err
		}
		encoded, _ := json.Marshal(snap.Rows)
		snapRow, err := q.InsertInteropSnapshot(ctx, storedb.InsertInteropSnapshotParams{
			Revision: snapRevision, InstanceID: in.InstanceID, GroupCode: tagsGroup,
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
		byTitle := map[string][]TagRow{}
		for _, r := range snap.Rows {
			byTitle[r.SourceID] = append(byTitle[r.SourceID], r)
		}
		for i, titleID := range remoteTitles {
			titleRows := byTitle[titleID]
			if titleRows == nil {
				titleRows = []TagRow{}
			}
			raw, _ := json.Marshal(titleRows)
			if err := q.InsertInteropSnapshotItem(ctx, storedb.InsertInteropSnapshotItemParams{
				SnapshotID: snapRow.ID, Ordinal: int64(i), EntityKind: "tags",
				SourceID: titleID, IdentityDigest: digestOf([]byte(in.InstanceID + "|library|" + titleID)),
				TypedObservation: string(raw), ObservationDigest: digestOf(raw),
			}); err != nil {
				return err
			}
			if _, err := q.FindInteropEntityBySource(ctx, storedb.FindInteropEntityBySourceParams{
				InstanceID: in.InstanceID, EntityKind: "library", SourceID: titleID,
			}); err != nil {
				if _, ierr := q.InsertInteropEntity(ctx, storedb.InsertInteropEntityParams{
					Revision: 1, InstanceID: in.InstanceID, EntityKind: "library",
					SourceID:           titleID,
					IdentityDigest:     digestOf([]byte(in.InstanceID + "|library|" + titleID)),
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
		return TagsPreview{}, err
	}
	return out, nil
}

type tagsReserve struct {
	opID         int64
	baselineID   int64
	sendID       int64
	auditID1     int64
	itemRevision int64
	correlation  string
	replayed     string
}

func tagsFieldID(d TagsFieldDiff) string { return "tag:" + d.TagSourceID }

func (s *Service) reserveTagsField(ctx context.Context, actor auth.Actor, subject string, in TagsExecuteInput, previewID int64, d TagsFieldDiff, desired bool, direction string, nowUnix int64) (tagsReserve, error) {
	var res tagsReserve
	fieldID := tagsFieldID(d)
	desiredPtr := &desired
	fb := digestOf([]byte(fmt.Sprintf("%s|%s|%s|%s", d.SourceID, fieldID, boolDigest(d.Baseline), boolDigest(desiredPtr))))
	correlation := digestOf([]byte(fmt.Sprintf("%s|%s|%s|%s|%s", in.RequestID, d.SourceID, fieldID, fb, boolDigest(desiredPtr))))
	res.correlation = correlation
	reqKey := digestOf([]byte(in.RequestID + "|" + d.SourceID + "|" + fieldID))[:32]
	payloadD := digestOf([]byte(correlation))
	err := s.DB.Write(ctx, func(tx *sql.Tx) error {
		if err := s.authorize(ctx, tx, auth.RightLibraryManage); err != nil {
			return err
		}
		q := storedb.New(tx)
		if existing, ferr := q.FindInteropOperationRequest(ctx, storedb.FindInteropOperationRequestParams{
			SubjectDigest: subject, Kind: "sync", ResourceNamespace: "tags_sync",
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
		entity, ferr := q.FindInteropEntityBySource(ctx, storedb.FindInteropEntityBySourceParams{
			InstanceID: in.instanceID, EntityKind: "library", SourceID: d.SourceID,
		})
		if ferr != nil {
			if !errors.Is(ferr, sql.ErrNoRows) {
				return ferr
			}
			ent, ierr := q.InsertInteropEntity(ctx, storedb.InsertInteropEntityParams{
				Revision: 1, InstanceID: in.instanceID, EntityKind: "library",
				SourceID: d.SourceID, IdentityDigest: digestOf([]byte(in.instanceID + "|library|" + d.SourceID)),
				CanonicalNamespace: sql.NullString{}, CanonicalID: sql.NullString{},
				SourceIncarnationDigest: sql.NullString{}, Disposition: "review",
				ProfileID: sql.NullString{}, ProfileRevision: sql.NullInt64{},
				EvidenceDigest: digestOf([]byte(d.SourceID)),
			})
			if ierr != nil {
				return ierr
			}
			entity = ent
		}
		dir := "local_to_remote"
		if direction == "pull" {
			dir = "remote_to_local"
		}
		op, oerr := q.InsertInteropOperation(ctx, storedb.InsertInteropOperationParams{
			Revision: 1, SubjectDigest: subject, Kind: "sync", RequestID: reqKey,
			PayloadDigest: payloadD, ResourceNamespace: "tags_sync",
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
		desiredRaw, _ := json.Marshal(desiredPtr)
		var baselineID, foundID int64
		berr := tx.QueryRowContext(ctx, `SELECT id FROM interop_field_baseline WHERE instance_id = ? AND group_code = ? AND entity_id = ? AND field_id = ? AND accepted_baseline_digest = ?`,
			in.instanceID, tagsGroup, entity.ID, fieldID, fb).Scan(&foundID)
		if berr == nil {
			baselineID = foundID
		} else if errors.Is(berr, sql.ErrNoRows) {
			bl, ierr := q.InsertInteropFieldBaseline(ctx, storedb.InsertInteropFieldBaselineParams{
				Revision: 1, InstanceID: in.instanceID, GroupCode: tagsGroup,
				EntityID: entity.ID, FieldID: fieldID, AcceptedBaselineDigest: fb,
				BaselineValue: sql.NullString{String: string(desiredRaw), Valid: true},
				LocalRevision: d.TitleID, RemoteDigest: sql.NullString{String: boolDigest(desiredPtr), Valid: true},
				State: "known", ManagedScopeID: sql.NullInt64{}, AcceptedByOperationID: op.ID,
			})
			if ierr != nil {
				return ierr
			}
			baselineID = bl.ID
		} else {
			return berr
		}
		res.baselineID = baselineID
		ordinal := int64(0)
		if err := q.InsertInteropOperationItem(ctx, storedb.InsertInteropOperationItemParams{
			OperationID: op.ID, Ordinal: ordinal,
			CanonicalItemNamespace: "tag", CanonicalItemID: d.TagKey,
			SelectedMembershipDigest: fb,
			ExpectedFenceID:          "tags-sync", ExpectedFenceRevision: 0,
			ExpectedFenceDigest: digestOf([]byte("tags-sync")),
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
				EffectKind: "tags_sync", TargetInstanceID: in.instanceID,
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
				BeforeDigest: boolDigest(d.Baseline), DesiredDigest: boolDigest(desiredPtr),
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

func (s *Service) finishTagsField(ctx context.Context, actor auth.Actor, res tagsReserve, d TagsFieldDiff, desired bool, direction, outcome string, nowUnix int64) error {
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		if err := s.authorize(ctx, tx, auth.RightLibraryManage); err != nil {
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
		desiredPtr := &desired
		eventDigest := digestOf([]byte(fmt.Sprintf("%d|0|%d|%s|%s|%s", res.opID, seq, res.correlation, direction, outcome)))
		observed := sql.NullString{}
		if outcome == "applied" {
			observed = sql.NullString{String: boolDigest(desiredPtr), Valid: true}
		}
		audit2, aerr := q.InsertInteropWriteAudit(ctx, storedb.InsertInteropWriteAuditParams{
			OperationID: res.opID, ItemOrdinal: 0, TransitionSequence: seq,
			PreviousSequence: prevSeq, PreviousAuditID: prevAudit,
			SendID:          sql.NullInt64{Int64: res.sendID, Valid: direction == "push" && res.sendID > 0},
			FieldBaselineID: res.baselineID, FieldID: tagsFieldID(d), Direction: direction,
			BeforeDigest: boolDigest(d.Baseline), DesiredDigest: boolDigest(desiredPtr),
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

// InteropExecuteTagsSync executes one sealed preview. Current local state
// and the sealed snapshot are re-planned and the diff digest recomputed:
// any drift or scope change since the preview refuses as stale. Fields
// progress independently; one failure never rolls back siblings.
func (s *Service) InteropExecuteTagsSync(ctx context.Context, actor auth.Actor, in TagsExecuteInput) (TagsOperation, error) {
	if s.DB == nil {
		return TagsOperation{}, ErrUnavailable
	}
	mode, err := membershipMode(in.Mode)
	if err != nil || !validRequestID(in.RequestID) || len(in.Decisions) > 500 || len(in.TagSourceIDs) > 500 {
		return TagsOperation{}, ErrInvalid
	}
	previewID, err := parsePositive(in.PreviewID)
	if err != nil {
		return TagsOperation{}, ErrInvalid
	}
	previewRev, err := strconv.ParseInt(in.ExpectedPreviewRevision, 10, 64)
	if err != nil || previewRev <= 0 {
		return TagsOperation{}, ErrInvalid
	}
	now := s.now().UTC()
	subject := digestOf([]byte(fmt.Sprintf("%#v", actor)))

	var preview storedb.InteropPreview
	var remoteRows, baselineRows []TagRow
	var remoteTitles, baseTitles []string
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
		remoteRows, remoteTitles, rerr = s.tagsSnapshotRows(ctx, tx, pv.SnapshotID.Int64)
		if rerr != nil {
			return rerr
		}
		baselineRows, baseTitles, rerr = s.tagsBaseline(ctx, tx, pv.InstanceID)
		return rerr
	})
	if err != nil {
		return TagsOperation{}, err
	}
	in.instanceID = preview.InstanceID
	// Local rows are recomputed with the sealed snapshot's dictionary so
	// the digest is comparable; the label map is rebuilt from the rows.
	labelToSourceID := map[string]string{}
	ambiguous := map[string]bool{}
	for _, r := range remoteRows {
		if r.TagName == "" {
			continue
		}
		if prev, ok := labelToSourceID[r.TagName]; ok && prev != r.TagSourceID {
			ambiguous[r.TagName] = true
		} else {
			labelToSourceID[r.TagName] = r.TagSourceID
		}
	}
	for _, r := range baselineRows {
		if r.TagName == "" {
			continue
		}
		if prev, ok := labelToSourceID[r.TagName]; ok && prev != r.TagSourceID {
			ambiguous[r.TagName] = true
		} else if _, exists := labelToSourceID[r.TagName]; !exists {
			labelToSourceID[r.TagName] = r.TagSourceID
		}
	}
	for label := range ambiguous {
		delete(labelToSourceID, label)
	}
	localTitles, localRows, err := s.tagLocalState(ctx, preview.InstanceID, labelToSourceID)
	if err != nil {
		return TagsOperation{}, err
	}
	snap, err := BuildTagsSnapshot(preview.InstanceID, remoteRows, true)
	if err != nil {
		return TagsOperation{}, err
	}
	diffs, err := PlanTags(preview.InstanceID, mode, in.TagSourceIDs, baselineRows, baseTitles, localTitles, localRows, remoteRows, remoteTitles)
	if err != nil {
		return TagsOperation{}, err
	}
	if tagsDiffDigest(preview.InstanceID, mode, in.TagSourceIDs, snap.Digest, diffs) != preview.ReportDigest {
		return TagsOperation{}, ErrConflict
	}

	decisionBy := map[string]string{}
	for _, dec := range in.Decisions {
		if dec.SourceID == "" || dec.TagSourceID == "" {
			return TagsOperation{}, ErrInvalid
		}
		decisionBy[dec.SourceID+"|"+dec.TagSourceID] = dec.Choice
	}

	out := TagsOperation{ID: in.PreviewID, Revision: "1", State: "complete"}
	blockers := 0
	for _, d := range diffs {
		if d.Change == "unchanged" {
			continue
		}
		outcome := TagsFieldOutcome{SourceID: d.SourceID, TagSourceID: d.TagSourceID, TagKey: d.TagKey, Action: d.Action}
		choice := decisionBy[d.SourceID+"|"+d.TagSourceID]
		action := d.Action
		var desired bool
		switch choice {
		case "keep_remote":
			action = "pull"
		case "keep_local":
			action = "push"
		case "confirm_soft_delete":
			action = "pull"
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
		if action == "pull" {
			if d.Remote == nil {
				outcome.Outcome = "blocked"
				outcome.Reason = "blocked_unmapped"
				blockers++
				out.Outcomes = append(out.Outcomes, outcome)
				continue
			}
			desired = *d.Remote
			if !d.Mapped {
				outcome.Outcome = "blocked"
				outcome.Reason = "blocked_unmapped"
				blockers++
				out.Outcomes = append(out.Outcomes, outcome)
				continue
			}
			if choice == "confirm_soft_delete" && d.Action != "needs_confirm_soft_delete" {
				outcome.Outcome = "blocked"
				outcome.Reason = "nothing_to_confirm"
				blockers++
				out.Outcomes = append(out.Outcomes, outcome)
				continue
			}
			if choice != "confirm_soft_delete" && d.Action == "needs_confirm_soft_delete" {
				outcome.Outcome = "blocked"
				outcome.Reason = "needs_confirm_soft_delete"
				blockers++
				out.Outcomes = append(out.Outcomes, outcome)
				continue
			}
		} else if action == "push" {
			if d.Local == nil {
				outcome.Outcome = "blocked"
				outcome.Reason = "blocked_unmapped"
				blockers++
				out.Outcomes = append(out.Outcomes, outcome)
				continue
			}
			desired = *d.Local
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
			outcome.Outcome = "skipped"
			outcome.Reason = "needs_confirm_soft_delete"
			blockers++
		default:
			if strings.HasPrefix(action, "blocked_") {
				outcome.Outcome = "blocked"
				outcome.Reason = action
				blockers++
				break
			}
			o, reason := s.applyTagsField(ctx, actor, subject, in, previewID, d, desired, action, now.Unix())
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
			InstanceID: preview.InstanceID, GroupCode: tagsGroup,
			SnapshotID: preview.SnapshotID.Int64, SnapshotRevision: snapRev, ScopeDigest: snap.Digest,
		})
	}); err != nil {
		return TagsOperation{}, err
	}
	return out, nil
}

func (s *Service) applyTagsField(ctx context.Context, actor auth.Actor, subject string, in TagsExecuteInput, previewID int64, d TagsFieldDiff, desired bool, direction string, nowUnix int64) (string, string) {
	if direction == "pull" && tagLocalWriter(ctx) == nil {
		return "stopped", "no_local_writer"
	}
	if direction == "push" && tagRemoteSender(ctx) == nil {
		return "stopped", "no_remote_sender"
	}
	res, err := s.reserveTagsField(ctx, actor, subject, in, previewID, d, desired, direction, nowUnix)
	if err != nil {
		if errors.Is(err, ErrConflict) {
			return "blocked", "revision_conflict"
		}
		return "rejected", "reserve_failed"
	}
	if res.replayed != "" {
		return res.replayed, "replayed"
	}
	var effectErr error
	if direction == "pull" {
		effectErr = tagLocalWriter(ctx).ApplyLocalTag(ctx, TagLocalWrite{
			SourceID: d.SourceID, TagSourceID: d.TagSourceID, TagKey: d.TagKey,
			TagName: d.TagName, TitleID: d.TitleID, Present: desired,
			CorrelationDigest: res.correlation,
		})
	} else {
		desiredPtr := &desired
		effectErr = tagRemoteSender(ctx).SendTag(ctx, TagRemoteWrite{
			InstanceID: in.instanceID, SourceID: d.SourceID, TagSourceID: d.TagSourceID,
			TagKey: d.TagKey, TagName: d.TagName, Present: desired,
			DesiredDigest:     boolDigest(desiredPtr),
			BaselineDigest:    digestOf([]byte(d.SourceID + "|" + tagsFieldID(d) + "|" + boolDigest(d.Baseline) + "|" + boolDigest(desiredPtr))),
			CorrelationDigest: res.correlation,
		})
	}
	outcome := "applied"
	if effectErr != nil {
		if direction == "push" {
			outcome = "unknown"
		} else {
			outcome = "rejected"
		}
	}
	if ferr := s.finishTagsField(ctx, actor, res, d, desired, direction, outcome, nowUnix); ferr != nil {
		return "unknown", "finish_failed"
	}
	if outcome == "applied" {
		return outcome, ""
	}
	if direction == "push" {
		return outcome, "send_unknown"
	}
	return outcome, "local_rejected"
}
