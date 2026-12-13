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

// Membership/monitoring reconcile in four modes over one complete remote
// snapshot. Pull writes only through the bound canonical local writer;
// push writes only through the bound remote sender. A nil writer means the
// effect stops truthfully with zero sends and nothing spent. Automatic
// push never fires for a slot whose owner is not local; only an explicit
// forward_monitor decision (rechecked under the caller's right) may send
// to a remote-owned slot. A retired slot's unchanged echo can never
// reacquire it. Every physical write is reserved, audited and only then
// performed; an unknown push outcome is never resent.

const membershipGroup = "membership_monitoring"

const (
	FieldMembership = "membership"
	FieldMonitored  = "monitored"
)

// MemberLocal is the current canonical row for one source entity.
type MemberLocal struct {
	SourceID     string
	Mapped       bool
	SlotID       int64
	SlotRevision int64
	Owner        string
	Retired      bool
	Present      bool
	Monitored    bool
}

// MembershipFieldDiff is one planned field change with its mode action.
type MembershipFieldDiff struct {
	SourceID string `json:"sourceId"`
	FieldID  string `json:"fieldId"`
	Baseline *bool  `json:"baseline"`
	Local    *bool  `json:"local"`
	Remote   *bool  `json:"remote"`
	Change   string `json:"change"` // unchanged|remote_only|local_only|both_changed
	Action   string `json:"action"` // none|pull|push|conflict|needs_confirm_soft_delete|blocked_*|skip_mode
	Owner    string `json:"owner"`
	Mapped   bool   `json:"mapped"`
	Retired  bool   `json:"retired"`
	SlotID   int64  `json:"slotId,omitempty"`
}

func fieldValue(present, monitored bool, field string) *bool {
	if field == FieldMembership {
		return new(present)
	}
	if !present {
		return nil
	}
	return new(monitored)
}

func equalVal(a, b *bool) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func membershipMode(mode string) (string, error) {
	switch mode {
	case "off", "pull", "push", "two_way":
		return mode, nil
	}
	return "", ErrInvalid
}

// PlanMembership computes the field diffs and the automatic action each
// mode selects. Both-changed fields stay conflicts for an explicit
// decision; destructive membership removal stays unconfirmed; retired
// echoes, unmapped pulls and remote-owned automatic pushes are blocked.
// It performs no I/O and writes nothing.
func PlanMembership(mode string, baseline []MemberRow, local []MemberLocal, remote []MemberRow) ([]MembershipFieldDiff, error) {
	mode, err := membershipMode(mode)
	if err != nil {
		return nil, err
	}
	baseBy := map[string]MemberRow{}
	for _, r := range baseline {
		baseBy[r.SourceID] = r
	}
	localBy := map[string]MemberLocal{}
	for _, r := range local {
		localBy[r.SourceID] = r
	}
	remoteBy := map[string]MemberRow{}
	for _, r := range remote {
		remoteBy[r.SourceID] = r
	}
	ids := map[string]bool{}
	for id := range baseBy {
		ids[id] = true
	}
	for id := range localBy {
		ids[id] = true
	}
	for id := range remoteBy {
		ids[id] = true
	}
	sortedIDs := make([]string, 0, len(ids))
	for id := range ids {
		sortedIDs = append(sortedIDs, id)
	}
	sort.Strings(sortedIDs)

	diffs := make([]MembershipFieldDiff, 0, len(sortedIDs)*2)
	for _, id := range sortedIDs {
		bRow, bOK := baseBy[id]
		if !bOK {
			// First sync: the accepted baseline is the local row itself,
			// so only remote movement shows as a change.
			if lRow, lok := localBy[id]; lok {
				bRow = MemberRow{SourceID: id, Present: lRow.Present, Monitored: lRow.Monitored}
				bOK = true
			}
		}
		lRow, lOK := localBy[id]
		rRow, rOK := remoteBy[id]
		owner := "unresolved"
		mapped := false
		retired := false
		var slotID int64
		if lOK {
			mapped = lRow.Mapped
			retired = lRow.Retired
			slotID = lRow.SlotID
			if lRow.Owner != "" {
				owner = lRow.Owner
			}
		}
		for _, field := range []string{FieldMembership, FieldMonitored} {
			var b, l, r *bool
			if field == FieldMembership {
				// Membership is known on every side: absent is false,
				// never nil. Only monitored keeps nil for absent.
				b = new(bOK && bRow.Present)
				l = new(lOK && lRow.Present)
				r = new(rOK && rRow.Present)
			} else {
				if bOK {
					b = fieldValue(bRow.Present, bRow.Monitored, field)
				}
				if lOK {
					l = fieldValue(lRow.Present, lRow.Monitored, field)
				}
				if rOK {
					r = fieldValue(rRow.Present, rRow.Monitored, field)
				}
			}
			d := MembershipFieldDiff{
				SourceID: id, FieldID: field, Baseline: b, Local: l, Remote: r,
				Owner: owner, Mapped: mapped, Retired: retired, SlotID: slotID,
			}
			switch {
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
			d.Action = planAction(mode, d)
			diffs = append(diffs, d)
		}
	}
	return diffs, nil
}

func planAction(mode string, d MembershipFieldDiff) string {
	if d.Change == "unchanged" {
		return "none"
	}
	if mode == "off" {
		return "skip_mode"
	}
	if d.Change == "both_changed" {
		return "conflict"
	}
	wantPull := (mode == "pull" || mode == "two_way") && d.Change == "remote_only"
	wantPush := (mode == "push" || mode == "two_way") && d.Change == "local_only"
	switch {
	case wantPull:
		return pullBlock(d, d.Remote)
	case wantPush:
		if d.Owner != "local" {
			return "blocked_remote_owned"
		}
		return "push"
	default:
		return "skip_mode"
	}
}

// pullBlock applies the retired-echo, unmapped and soft-delete guards to a
// pull of desired. It returns "pull" when every guard passes.
func pullBlock(d MembershipFieldDiff, desired *bool) string {
	if d.Retired && desired != nil && *desired {
		return "blocked_retired_echo"
	}
	if !d.Mapped {
		return "blocked_unmapped"
	}
	if d.FieldID == FieldMembership && desired != nil && !*desired {
		return "needs_confirm_soft_delete"
	}
	return "pull"
}

// MembershipLocalWrite is one canonical local apply through the bound writer.
type MembershipLocalWrite struct {
	SourceID             string
	SlotID               int64
	ExpectedSlotRevision int64
	FieldID              string
	Present              bool
	Monitored            bool
	CorrelationDigest    string
}

// MembershipLocalWriter is the bound canonical Library writer seam. Nil
// means no writer is bound: pull stops truthfully and spends nothing.
type MembershipLocalWriter interface {
	ApplyLocalMembership(ctx context.Context, w MembershipLocalWrite) error
}

// MembershipRemoteWrite is one physical remote send through the bound sender.
type MembershipRemoteWrite struct {
	InstanceID        string
	SourceID          string
	FieldID           string
	Present           bool
	Monitored         bool
	DesiredDigest     string
	BaselineDigest    string
	CorrelationDigest string
}

// MembershipRemoteSender is the bound remote writer seam. Nil means no
// sender is bound: push stops truthfully, sends nothing and spends nothing.
type MembershipRemoteSender interface {
	SendMembership(ctx context.Context, w MembershipRemoteWrite) error
}

type membershipWritersKey struct{}

type membershipWriters struct {
	local  MembershipLocalWriter
	remote MembershipRemoteSender
}

// WithMembershipWriters binds the canonical writers for one request.
func WithMembershipWriters(ctx context.Context, local MembershipLocalWriter, remote MembershipRemoteSender) context.Context {
	return context.WithValue(ctx, membershipWritersKey{}, membershipWriters{local: local, remote: remote})
}

func membershipLocalWriter(ctx context.Context) MembershipLocalWriter {
	v, _ := ctx.Value(membershipWritersKey{}).(membershipWriters)
	return v.local
}

func membershipRemoteSender(ctx context.Context) MembershipRemoteSender {
	v, _ := ctx.Value(membershipWritersKey{}).(membershipWriters)
	return v.remote
}

// MembershipPreviewInput previews membership reconcile for one instance.
type MembershipPreviewInput struct {
	InstanceID string `json:"instanceId"`
	Mode       string `json:"mode"`
}

// MembershipPreview is a sealed first preview. It writes no canonical row.
type MembershipPreview struct {
	ID             string                `json:"id"`
	Revision       string                `json:"revision"`
	InstanceID     string                `json:"instanceId"`
	Mode           string                `json:"mode"`
	SnapshotDigest string                `json:"snapshotDigest"`
	Diffs          []MembershipFieldDiff `json:"diffs"`
	ExpiresAt      string                `json:"expiresAt"`
	Complete       bool                  `json:"complete"`
}

// MembershipDecision is one explicit owner choice for one field diff.
type MembershipDecision struct {
	SourceID string `json:"sourceId"`
	FieldID  string `json:"fieldId"`
	Choice   string `json:"choice"` // keep_local|keep_remote|skip|confirm_soft_delete|forward_monitor
}

// MembershipExecuteInput executes one sealed preview with explicit decisions.
type MembershipExecuteInput struct {
	RequestID               string               `json:"requestId"`
	PreviewID               string               `json:"previewId"`
	ExpectedPreviewRevision string               `json:"expectedPreviewRevision"`
	Mode                    string               `json:"mode"`
	Decisions               []MembershipDecision `json:"decisions,omitempty"`
	instanceID              string
}

// MembershipFieldOutcome is the per-field durable outcome of one execution.
type MembershipFieldOutcome struct {
	SourceID string `json:"sourceId"`
	FieldID  string `json:"fieldId"`
	Action   string `json:"action"`
	Outcome  string `json:"outcome"` // applied|rejected|unknown|blocked|conflict|skipped|stopped
	Reason   string `json:"reason,omitempty"`
}

// MembershipOperation is the execution result over one sealed preview.
type MembershipOperation struct {
	ID       string                   `json:"id"`
	Revision string                   `json:"revision"`
	State    string                   `json:"state"` // complete|review
	Applied  int                      `json:"applied"`
	Total    int                      `json:"total"`
	Outcomes []MembershipFieldOutcome `json:"outcomes"`
}

func (s *Service) membershipLocalRows(ctx context.Context, instanceID string) ([]MemberLocal, error) {
	var rows []MemberLocal
	err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		qrows, err := tx.QueryContext(ctx, `
			SELECT e.source_id, s.id, s.owner, s.monitored, COALESCE(vp.retired, 0),
			  (SELECT count(*) FROM library_movie_action a
			   WHERE a.operation_kind = 'version_patch' AND a.state = 'complete' AND a.slot_id = s.id)
			FROM interop_entity e
			LEFT JOIN slot s ON e.canonical_namespace = 'slot' AND CAST(s.id AS TEXT) = e.canonical_id
			LEFT JOIN version_policy vp ON vp.slot_id = s.id
			WHERE e.instance_id = ? AND e.entity_kind = 'library'
			ORDER BY e.source_id`, instanceID)
		if err != nil {
			return err
		}
		defer func() { _ = qrows.Close() }()
		for qrows.Next() {
			var r MemberLocal
			var slotID sql.NullInt64
			var owner sql.NullString
			var monitored, retired, patches sql.NullInt64
			if err := qrows.Scan(&r.SourceID, &slotID, &owner, &monitored, &retired, &patches); err != nil {
				return err
			}
			if slotID.Valid && slotID.Int64 > 0 {
				r.Mapped = true
				r.SlotID = slotID.Int64
				r.Present = true
				r.Monitored = monitored.Int64 == 1
				r.Retired = retired.Int64 == 1
				r.SlotRevision = patches.Int64 + 1
			}
			if owner.Valid && owner.String != "" {
				r.Owner = owner.String
			}
			rows = append(rows, r)
		}
		return qrows.Err()
	})
	return rows, err
}

func (s *Service) membershipSnapshotRows(ctx context.Context, tx *sql.Tx, snapshotID int64) ([]MemberRow, error) {
	var rows []MemberRow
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
			var r MemberRow
			if err := json.Unmarshal([]byte(it.TypedObservation), &r); err != nil || r.SourceID == "" {
				return nil, ErrInvalid
			}
			rows = append(rows, r)
			after = it.Ordinal
		}
	}
}

func (s *Service) membershipBaseline(ctx context.Context, tx *sql.Tx, instanceID string) ([]MemberRow, error) {
	snap, err := storedb.New(tx).GetActiveInteropSnapshot(ctx, storedb.GetActiveInteropSnapshotParams{
		InstanceID: instanceID, GroupCode: membershipGroup,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return s.membershipSnapshotRows(ctx, tx, snap.ID)
}

func membershipDiffDigest(mode string, snapDigest string, diffs []MembershipFieldDiff) string {
	raw, _ := json.Marshal(struct {
		Mode     string                `json:"mode"`
		Snapshot string                `json:"snapshot"`
		Diffs    []MembershipFieldDiff `json:"diffs"`
	}{Mode: mode, Snapshot: snapDigest, Diffs: diffs})
	return digestOf(raw)
}

func valDigest(v *bool) string {
	if v == nil {
		return digestOf([]byte("absent"))
	}
	if *v {
		return digestOf([]byte("true"))
	}
	return digestOf([]byte("false"))
}

// InteropPreviewMembershipSync fetches the complete remote roster GET-only,
// seals it as a membership_monitoring snapshot and returns the exact
// first-preview diff for the selected mode. A failed or partial read
// refuses and preserves the last-good active snapshot.
func (s *Service) InteropPreviewMembershipSync(ctx context.Context, actor auth.Actor, in MembershipPreviewInput) (MembershipPreview, error) {
	if s.DB == nil || s.Secrets == nil {
		return MembershipPreview{}, ErrUnavailable
	}
	mode, err := membershipMode(in.Mode)
	if err != nil || in.InstanceID == "" {
		return MembershipPreview{}, ErrInvalid
	}
	rec, err := s.findConnection(ctx, in.InstanceID)
	if err != nil {
		return MembershipPreview{}, err
	}
	if rec.State != "supported" || rec.Profile == nil {
		return MembershipPreview{}, ErrUnsupported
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
		return MembershipPreview{}, ErrUnavailable
	}
	listPath := "/api/v3/movie"
	if profile.Family == "series" {
		listPath = "/api/v3/series"
	}
	body, err := readSource(ctx, f, listPath)
	if err != nil {
		return MembershipPreview{}, err
	}
	evidenceDigest := digestOf([]byte(rec.InstanceID + "|" + profile.ID + "|" + profile.AppBuild))
	titles, _, _, err := decodeTitles(body, profile.Family, evidenceDigest)
	if err != nil {
		return MembershipPreview{}, err
	}
	remoteRows := make([]MemberRow, 0, len(titles))
	for _, t := range titles {
		remoteRows = append(remoteRows, MemberRow{SourceID: t.SourceID, Present: true, Monitored: t.Monitored})
	}
	snap, err := BuildMembershipSnapshot(in.InstanceID, remoteRows, true)
	if err != nil {
		return MembershipPreview{}, err
	}
	localRows, err := s.membershipLocalRows(ctx, in.InstanceID)
	if err != nil {
		return MembershipPreview{}, err
	}
	var baseline []MemberRow
	if err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		var berr error
		baseline, berr = s.membershipBaseline(ctx, tx, in.InstanceID)
		return berr
	}); err != nil {
		return MembershipPreview{}, err
	}
	diffs, err := PlanMembership(mode, baseline, localRows, snap.Rows)
	if err != nil {
		return MembershipPreview{}, err
	}
	reportDigest := membershipDiffDigest(mode, snap.Digest, diffs)
	now := s.now().UTC()
	subject := digestOf([]byte(fmt.Sprintf("%#v", actor)))
	out := MembershipPreview{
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
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(revision), 0) + 1 FROM interop_snapshot WHERE instance_id = ? AND group_code = ?`, in.InstanceID, membershipGroup).Scan(&snapRevision); err != nil {
			return err
		}
		encoded, _ := json.Marshal(snap.Rows)
		snapRow, err := q.InsertInteropSnapshot(ctx, storedb.InsertInteropSnapshotParams{
			Revision: snapRevision, InstanceID: in.InstanceID, GroupCode: membershipGroup,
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
		for i, r := range snap.Rows {
			raw, _ := json.Marshal(r)
			if err := q.InsertInteropSnapshotItem(ctx, storedb.InsertInteropSnapshotItemParams{
				SnapshotID: snapRow.ID, Ordinal: int64(i), EntityKind: "library",
				SourceID: r.SourceID, IdentityDigest: digestOf([]byte(in.InstanceID + "|library|" + r.SourceID)),
				TypedObservation: string(raw), ObservationDigest: digestOf(raw),
			}); err != nil {
				return err
			}
			if _, err := q.FindInteropEntityBySource(ctx, storedb.FindInteropEntityBySourceParams{
				InstanceID: in.InstanceID, EntityKind: "library", SourceID: r.SourceID,
			}); err != nil {
				if _, ierr := q.InsertInteropEntity(ctx, storedb.InsertInteropEntityParams{
					Revision: 1, InstanceID: in.InstanceID, EntityKind: "library",
					SourceID:           r.SourceID,
					IdentityDigest:     digestOf([]byte(in.InstanceID + "|library|" + r.SourceID)),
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
		return MembershipPreview{}, err
	}
	return out, nil
}

type membershipReserve struct {
	opID         int64
	baselineID   int64
	sendID       int64
	auditID1     int64
	itemRevision int64
	correlation  string
	replayed     string // applied|unknown when replayed, else ""
}

func (s *Service) reserveMembershipField(ctx context.Context, actor auth.Actor, subject string, in MembershipExecuteInput, previewID int64, d MembershipFieldDiff, desired *bool, direction string, nowUnix int64) (membershipReserve, error) {
	var res membershipReserve
	fb := digestOf([]byte(fmt.Sprintf("%s|%s|%s|%s", d.SourceID, d.FieldID, valDigest(d.Baseline), valDigest(desired))))
	correlation := digestOf([]byte(fmt.Sprintf("%s|%s|%s|%s|%s", in.RequestID, d.SourceID, d.FieldID, fb, valDigest(desired))))
	res.correlation = correlation
	reqKey := digestOf([]byte(in.RequestID + "|" + d.SourceID + "|" + d.FieldID))[:32]
	payloadD := digestOf([]byte(correlation))
	err := s.DB.Write(ctx, func(tx *sql.Tx) error {
		if err := s.authorize(ctx, tx, auth.RightLibraryManage); err != nil {
			return err
		}
		q := storedb.New(tx)
		if existing, ferr := q.FindInteropOperationRequest(ctx, storedb.FindInteropOperationRequestParams{
			SubjectDigest: subject, Kind: "sync", ResourceNamespace: "membership_sync",
			ResourceID: dOwnerInstance(in, d), RequestID: reqKey,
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
			InstanceID: dOwnerInstance(in, d), EntityKind: "library", SourceID: d.SourceID,
		})
		if ferr != nil {
			if !errors.Is(ferr, sql.ErrNoRows) {
				return ferr
			}
			ent, ierr := q.InsertInteropEntity(ctx, storedb.InsertInteropEntityParams{
				Revision: 1, InstanceID: dOwnerInstance(in, d), EntityKind: "library",
				SourceID: d.SourceID, IdentityDigest: digestOf([]byte(dOwnerInstance(in, d) + "|library|" + d.SourceID)),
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
			PayloadDigest: payloadD, ResourceNamespace: "membership_sync",
			ResourceID: dOwnerInstance(in, d), ExecutionID: sql.NullInt64{},
			PreviewID:   sql.NullInt64{Int64: previewID, Valid: true},
			SelectionID: sql.NullInt64{}, SelectionRevision: sql.NullInt64{}, SelectionDigest: sql.NullString{},
			InstanceID: sql.NullString{String: dOwnerInstance(in, d), Valid: true},
			Direction:  sql.NullString{String: dir, Valid: true},
			FromOwner:  sql.NullString{}, ToOwner: sql.NullString{},
			State: "reserved", Checkpoint: sql.NullString{}, Applied: 0, Total: 1,
			Reason: sql.NullString{}, CreatedAt: nowUnix, UpdatedAt: nowUnix,
		})
		if oerr != nil {
			return oerr
		}
		res.opID = op.ID
		desiredRaw, _ := json.Marshal(desired)
		var baselineID int64
		var foundID int64
		berr := tx.QueryRowContext(ctx, `SELECT id FROM interop_field_baseline WHERE instance_id = ? AND group_code = ? AND entity_id = ? AND field_id = ? AND accepted_baseline_digest = ?`,
			dOwnerInstance(in, d), membershipGroup, entity.ID, d.FieldID, fb).Scan(&foundID)
		if berr == nil {
			baselineID = foundID
		} else if errors.Is(berr, sql.ErrNoRows) {
			state := "known"
			bl, ierr := q.InsertInteropFieldBaseline(ctx, storedb.InsertInteropFieldBaselineParams{
				Revision: 1, InstanceID: dOwnerInstance(in, d), GroupCode: membershipGroup,
				EntityID: entity.ID, FieldID: d.FieldID, AcceptedBaselineDigest: fb,
				BaselineValue: sql.NullString{String: string(desiredRaw), Valid: true},
				LocalRevision: d.SlotID, RemoteDigest: sql.NullString{String: valDigest(desired), Valid: true},
				State: state, ManagedScopeID: sql.NullInt64{}, AcceptedByOperationID: op.ID,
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
			CanonicalItemNamespace: "library", CanonicalItemID: d.SourceID,
			SelectedMembershipDigest: fb,
			ExpectedFenceID:          "membership-sync", ExpectedFenceRevision: 0,
			ExpectedFenceDigest: digestOf([]byte("membership-sync")),
			Outcome:             "pending", OwnerRef: sql.NullString{}, Revision: 1, Reason: sql.NullString{},
			SyncFieldBaselineID: sql.NullInt64{Int64: baselineID, Valid: true},
			SyncFieldID:         sql.NullString{String: d.FieldID, Valid: true},
			SyncDirection:       sql.NullString{String: direction, Valid: true},
			AuditSequence:       0, AuditState: sql.NullString{}, LastAuditID: sql.NullInt64{},
		}); err != nil {
			return err
		}
		var sendID sql.NullInt64
		if direction == "push" {
			send, serr := q.ReserveInteropSend(ctx, storedb.ReserveInteropSendParams{
				OperationID: op.ID, ItemOrdinal: ordinal, EffectOrdinal: 0,
				EffectKind: "membership_sync", TargetInstanceID: dOwnerInstance(in, d),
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
		// Push reserves sequence 1 before the physical send. Pull's
		// sequence 1 is terminal (applied|rejected), written in the
		// finish transaction after the canonical local write settles.
		if direction == "push" {
			eventDigest := digestOf([]byte(fmt.Sprintf("%d|0|1|%s|reserved|%s", op.ID, correlation, direction)))
			audit, aerr := q.InsertInteropWriteAudit(ctx, storedb.InsertInteropWriteAuditParams{
				OperationID: op.ID, ItemOrdinal: ordinal, TransitionSequence: 1,
				PreviousSequence: sql.NullInt64{}, PreviousAuditID: sql.NullInt64{},
				SendID: sendID, FieldBaselineID: baselineID, FieldID: d.FieldID, Direction: direction,
				BeforeDigest: valDigest(d.Baseline), DesiredDigest: valDigest(desired),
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

func dOwnerInstance(in MembershipExecuteInput, d MembershipFieldDiff) string {
	return in.instanceID
}

func (s *Service) finishMembershipField(ctx context.Context, actor auth.Actor, res membershipReserve, d MembershipFieldDiff, desired *bool, direction, outcome string, nowUnix int64) error {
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
		eventDigest := digestOf([]byte(fmt.Sprintf("%d|0|%d|%s|%s|%s", res.opID, seq, res.correlation, direction, outcome)))
		observed := sql.NullString{}
		if outcome == "applied" {
			observed = sql.NullString{String: valDigest(desired), Valid: true}
		}
		audit2, aerr := q.InsertInteropWriteAudit(ctx, storedb.InsertInteropWriteAuditParams{
			OperationID: res.opID, ItemOrdinal: 0, TransitionSequence: seq,
			PreviousSequence: prevSeq,
			PreviousAuditID:  prevAudit,
			SendID:           sql.NullInt64{Int64: res.sendID, Valid: direction == "push" && res.sendID > 0},
			FieldBaselineID:  res.baselineID, FieldID: d.FieldID, Direction: direction,
			BeforeDigest: valDigest(d.Baseline), DesiredDigest: valDigest(desired),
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

func localRowFor(rows []MemberLocal, sourceID string) (MemberLocal, bool) {
	for _, r := range rows {
		if r.SourceID == sourceID {
			return r, true
		}
	}
	return MemberLocal{}, false
}

// InteropExecuteMembershipSync executes one sealed preview. Current local
// and remote rows are reloaded and the diff digest recomputed: any drift
// since the preview refuses as stale instead of writing on old facts.
// Fields progress independently; one failure never rolls back siblings.
func (s *Service) InteropExecuteMembershipSync(ctx context.Context, actor auth.Actor, in MembershipExecuteInput) (MembershipOperation, error) {
	if s.DB == nil {
		return MembershipOperation{}, ErrUnavailable
	}
	mode, err := membershipMode(in.Mode)
	if err != nil || !validRequestID(in.RequestID) || len(in.Decisions) > 500 {
		return MembershipOperation{}, ErrInvalid
	}
	previewID, err := parsePositive(in.PreviewID)
	if err != nil {
		return MembershipOperation{}, ErrInvalid
	}
	previewRev, err := strconv.ParseInt(in.ExpectedPreviewRevision, 10, 64)
	if err != nil || previewRev <= 0 {
		return MembershipOperation{}, ErrInvalid
	}
	now := s.now().UTC()
	subject := digestOf([]byte(fmt.Sprintf("%#v", actor)))

	var preview storedb.InteropPreview
	var remoteRows []MemberRow
	var baselineRows []MemberRow
	var localRows []MemberLocal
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
		remoteRows, rerr = s.membershipSnapshotRows(ctx, tx, pv.SnapshotID.Int64)
		if rerr != nil {
			return rerr
		}
		baselineRows, rerr = s.membershipBaseline(ctx, tx, pv.InstanceID)
		return rerr
	})
	if err != nil {
		return MembershipOperation{}, err
	}
	in.instanceID = preview.InstanceID
	localRows, err = s.membershipLocalRows(ctx, preview.InstanceID)
	if err != nil {
		return MembershipOperation{}, err
	}
	snap, err := BuildMembershipSnapshot(preview.InstanceID, remoteRows, true)
	if err != nil {
		return MembershipOperation{}, err
	}
	diffs, err := PlanMembership(mode, baselineRows, localRows, remoteRows)
	if err != nil {
		return MembershipOperation{}, err
	}
	if membershipDiffDigest(mode, snap.Digest, diffs) != preview.ReportDigest {
		return MembershipOperation{}, ErrConflict
	}

	decisionBy := map[string]string{}
	for _, dec := range in.Decisions {
		if dec.SourceID == "" || dec.FieldID == "" {
			return MembershipOperation{}, ErrInvalid
		}
		decisionBy[dec.SourceID+"|"+dec.FieldID] = dec.Choice
	}

	out := MembershipOperation{ID: in.PreviewID, Revision: "1", State: "complete"}
	blockers := 0
	for _, d := range diffs {
		if d.Change == "unchanged" {
			continue
		}
		outcome := MembershipFieldOutcome{SourceID: d.SourceID, FieldID: d.FieldID, Action: d.Action}
		choice := decisionBy[d.SourceID+"|"+d.FieldID]
		action := d.Action
		forwarded := false
		var desired *bool
		switch choice {
		case "keep_remote":
			action = "pull"
		case "keep_local":
			action = "push"
		case "forward_monitor":
			action = "push"
			forwarded = true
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
		if choice == "forward_monitor" && d.FieldID != FieldMonitored {
			outcome.Outcome = "blocked"
			outcome.Reason = "forward_monitored_only"
			blockers++
			out.Outcomes = append(out.Outcomes, outcome)
			continue
		}
		// Re-derive guards for decision-resolved actions.
		if action == "pull" {
			desired = d.Remote
			if choice == "confirm_soft_delete" && d.Action != "needs_confirm_soft_delete" {
				outcome.Outcome = "blocked"
				outcome.Reason = "nothing_to_confirm"
				blockers++
				out.Outcomes = append(out.Outcomes, outcome)
				continue
			}
			blocked := pullBlock(d, desired)
			if blocked != "pull" {
				// A confirmed soft delete passes its own guard only.
				if choice != "confirm_soft_delete" || blocked != "needs_confirm_soft_delete" {
					outcome.Outcome = "blocked"
					outcome.Reason = blocked
					blockers++
					out.Outcomes = append(out.Outcomes, outcome)
					continue
				}
				desired = d.Remote
			}
		} else if action == "push" {
			desired = d.Local
			if !forwarded && d.Owner != "local" {
				outcome.Outcome = "blocked"
				outcome.Reason = "blocked_remote_owned"
				blockers++
				out.Outcomes = append(out.Outcomes, outcome)
				continue
			}
		}
		outcome.Action = action
		switch action {
		case "none", "skip_mode":
			outcome.Outcome = "skipped"
		case "conflict":
			outcome.Outcome = "conflict"
			outcome.Reason = "both_changed"
			blockers++
		case "needs_confirm_soft_delete":
			outcome.Outcome = "skipped"
			outcome.Reason = "needs_confirm_soft_delete"
		default:
			if strings.HasPrefix(action, "blocked_") {
				outcome.Outcome = "blocked"
				outcome.Reason = action
				blockers++
				break
			}
			o, reason := s.applyMembershipField(ctx, actor, subject, in, previewID, d, desired, action, localRows, now.Unix())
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
		// Any unresolved write leaves the preview unaccepted and the
		// last-good snapshot active, so the next round re-plans it.
		out.State = "review"
		return out, nil
	}
	// Every changed field resolved: accept the preview and activate this
	// complete snapshot as the next baseline, atomically.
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
			InstanceID: preview.InstanceID, GroupCode: membershipGroup,
			SnapshotID: preview.SnapshotID.Int64, SnapshotRevision: snapRev, ScopeDigest: snap.Digest,
		})
	}); err != nil {
		return MembershipOperation{}, err
	}
	return out, nil
}

func (s *Service) applyMembershipField(ctx context.Context, actor auth.Actor, subject string, in MembershipExecuteInput, previewID int64, d MembershipFieldDiff, desired *bool, direction string, localRows []MemberLocal, nowUnix int64) (string, string) {
	if direction == "pull" && membershipLocalWriter(ctx) == nil {
		return "stopped", "no_local_writer"
	}
	if direction == "push" && membershipRemoteSender(ctx) == nil {
		return "stopped", "no_remote_sender"
	}
	res, err := s.reserveMembershipField(ctx, actor, subject, in, previewID, d, desired, direction, nowUnix)
	if err != nil {
		if errors.Is(err, ErrConflict) {
			return "blocked", "revision_conflict"
		}
		return "rejected", "reserve_failed"
	}
	if res.replayed != "" {
		return res.replayed, "replayed"
	}
	lrow, _ := localRowFor(localRows, d.SourceID)
	var effectErr error
	if direction == "pull" {
		w := MembershipLocalWrite{
			SourceID: d.SourceID, SlotID: d.SlotID, ExpectedSlotRevision: lrow.SlotRevision,
			FieldID: d.FieldID, CorrelationDigest: res.correlation,
		}
		if desired != nil {
			if d.FieldID == FieldMembership {
				w.Present = *desired
				w.Monitored = lrow.Monitored
			} else {
				w.Present = true
				w.Monitored = *desired
			}
		}
		effectErr = membershipLocalWriter(ctx).ApplyLocalMembership(ctx, w)
	} else {
		w := MembershipRemoteWrite{
			InstanceID: in.instanceID, SourceID: d.SourceID, FieldID: d.FieldID,
			DesiredDigest: valDigest(desired), BaselineDigest: digestOf([]byte(d.SourceID + "|" + d.FieldID + "|" + valDigest(d.Baseline) + "|" + valDigest(desired))),
			CorrelationDigest: res.correlation,
		}
		if desired != nil {
			if d.FieldID == FieldMembership {
				w.Present = *desired
				w.Monitored = lrow.Monitored
			} else {
				w.Present = true
				w.Monitored = *desired
			}
		}
		effectErr = membershipRemoteSender(ctx).SendMembership(ctx, w)
	}
	outcome := "applied"
	if effectErr != nil {
		if direction == "push" {
			outcome = "unknown"
		} else {
			outcome = "rejected"
		}
	}
	if ferr := s.finishMembershipField(ctx, actor, res, d, desired, direction, outcome, nowUnix); ferr != nil {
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
