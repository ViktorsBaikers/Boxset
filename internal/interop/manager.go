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
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// Declared-manager contention: an owner previews and assigns actual managed
// fields. One physical corrective send may spend the allowance for one
// (entity, field, accepted baseline) triple — across every scope alias,
// restart and re-preview. Unknown spends permanently. A fresh allowance
// needs an explicit reassignment onto a genuinely changed baseline; empty
// fields unmanage without touching slot ownership or accepted work. No
// external fencing is claimed: a declared manager may still reapply, and
// Boxset then shows conflict/stopped instead of sending again.

var managerGroups = map[string]bool{
	"membership_monitoring": true, "tags": true,
	"quality_profiles_definitions": true, "custom_formats": true,
	"delay_release_profiles": true, "roots": true,
	"indexers": true, "clients": true,
}

// ManagerFieldInput is one requested managed field. DesiredValue is a
// bounded non-secret setting value; secret-bearing and category fields are
// refused by the field grammar below, never echoed.
type ManagerFieldInput struct {
	EntityID     string `json:"entityId"`
	FieldID      string `json:"fieldId"`
	DesiredValue string `json:"desiredValue"`
}

// ManagerField is the durable per-field outcome shown to the owner.
type ManagerField struct {
	EntityID        string  `json:"entityId"`
	FieldID         string  `json:"fieldId"`
	BaselineDigest  string  `json:"baselineDigest"`
	DesiredDigest   string  `json:"desiredDigest"`
	CorrectionSpent bool    `json:"correctionSpent"`
	CorrectionState string  `json:"correctionState"` // pending|applied|unknown|stopped|spent
	SendID          *string `json:"sendId,omitempty"`
	CorrectionSends int     `json:"correctionSends"`
}

// ManagerScope is the wire shape of one declared manager scope.
type ManagerScope struct {
	ID                      string         `json:"id"`
	Revision                string         `json:"revision"`
	InstanceID              string         `json:"instanceId"`
	GroupCode               string         `json:"groupCode"`
	DeclaredManager         string         `json:"declaredManager"`
	Fields                  []ManagerField `json:"fields"`
	EditLocation            string         `json:"editLocation"`
	BaselineDigest          string         `json:"baselineDigest"`
	CorrectionSends         int            `json:"correctionSends"`
	State                   string         `json:"state"` // active|conflict|stopped
	ReassignmentOperationID *string        `json:"reassignmentOperationId,omitempty"`
}

// SyncInput previews manager assignment for one instance/group.
type SyncInput struct {
	InstanceID      string              `json:"instanceId"`
	GroupCode       string              `json:"groupCode"`
	DeclaredManager string              `json:"declaredManager"`
	EditLocation    string              `json:"editLocation"`
	ScopeID         *string             `json:"scopeId,omitempty"`
	Fields          []ManagerFieldInput `json:"fields"`
}

// SyncPreview is a sealed, expiring preview. It spends nothing.
type SyncPreview struct {
	ID                     string         `json:"id"`
	Revision               string         `json:"revision"`
	InstanceID             string         `json:"instanceId"`
	GroupCode              string         `json:"groupCode"`
	DeclaredManager        string         `json:"declaredManager"`
	EditLocation           string         `json:"editLocation"`
	BaselineDigest         string         `json:"baselineDigest"`
	Fields                 []ManagerField `json:"fields"`
	State                  string         `json:"state"`
	PausedAdoptionProved   bool           `json:"pausedAdoptionProved"`
	BehavioralPolicyProved bool           `json:"behavioralPolicyProved"`
	StoppedReason          *string        `json:"stoppedReason,omitempty"`
	ExpiresAt              string         `json:"expiresAt"`
}

// ManagerReassignment binds one explicit assignment/reassignment/unmanagement
// to a fresh sealed preview. Empty NewManagedFields unmanages.
type ManagerReassignment struct {
	RequestID               string              `json:"requestId"`
	ScopeID                 *string             `json:"scopeId,omitempty"` // nil creates a scope
	ExpectedRevision        *string             `json:"expectedRevision,omitempty"`
	PreviewID               string              `json:"previewId"`
	ExpectedPreviewRevision string              `json:"expectedPreviewRevision"`
	Mode                    string              `json:"mode,omitempty"` // off|pull|push|two_way; "" = push
	InstanceID              string              `json:"instanceId"`
	GroupCode               string              `json:"groupCode"`
	DeclaredManager         string              `json:"declaredManager"`
	EditLocation            string              `json:"editLocation"`
	NewBaselineDigest       string              `json:"newBaselineDigest"`
	NewManagedFields        []ManagerFieldInput `json:"newManagedFields"`
}

// SyncConfigPatch updates mode and managed fields of one scope. The baseline
// is recomputed server-side from the patched fields.
type SyncConfigPatch struct {
	RequestID        string              `json:"requestId"`
	ExpectedRevision string              `json:"expectedRevision"`
	Mode             string              `json:"mode"`
	ManagedFields    []ManagerFieldInput `json:"managedFields"`
}

// CorrectionRequest is the one physical corrective send. DesiredValue rides
// only to the bound writer; it is never persisted raw or returned.
type CorrectionRequest struct {
	InstanceID        string
	EntityKind        string
	EntitySourceID    string
	FieldID           string
	DesiredValue      string
	DesiredDigest     string
	BaselineDigest    string
	CorrelationDigest string
}

// CorrectionSender is the bound original writer seam. A nil sender means no
// writer is bound: correction stops truthfully and spends nothing. An error
// is an unknown outcome and the allowance stays spent.
type CorrectionSender interface {
	SendCorrection(ctx context.Context, req CorrectionRequest) error
}

// WithCorrectionSender binds the physical writer for one request. The
// production composition attaches its bound writer in the server wrapper;
// absent sender means correction stops truthfully and spends nothing.
type correctionSenderKey struct{}

func WithCorrectionSender(ctx context.Context, sender CorrectionSender) context.Context {
	if sender == nil {
		return ctx
	}
	return context.WithValue(ctx, correctionSenderKey{}, sender)
}

func correctionSender(ctx context.Context) CorrectionSender {
	v, _ := ctx.Value(correctionSenderKey{}).(CorrectionSender)
	return v
}
func validFieldID(s string) bool {
	if len(s) < 1 || len(s) > 64 || s == "category" {
		return false
	}
	for i, r := range s {
		switch {
		case r >= 'a' && r <= 'z':
		case i > 0 && ((r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '.'):
		default:
			return false
		}
	}
	low := strings.ToLower(s)
	for _, bad := range []string{"secret", "apikey", "password", "passwd", "token", "credential"} {
		if strings.Contains(low, bad) {
			return false
		}
	}
	return true
}

func parsePositive(s string) (int64, error) {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 || strconv.FormatInt(n, 10) != s {
		return 0, ErrInvalid
	}
	return n, nil
}

type managerFieldReq struct {
	entityID int64
	sourceID string
	kind     string
	fieldID  string
	desired  string
	desiredD string
}

func (s *Service) resolveManagerFields(ctx context.Context, tx *sql.Tx, instanceID string, in []ManagerFieldInput) ([]managerFieldReq, error) {
	if len(in) > 500 {
		return nil, ErrInvalid
	}
	q := storedb.New(tx)
	seen := map[string]bool{}
	out := make([]managerFieldReq, 0, len(in))
	for _, f := range in {
		eid, err := parsePositive(f.EntityID)
		if err != nil || !validFieldID(f.FieldID) || len(f.DesiredValue) > 512 {
			return nil, ErrInvalid
		}
		key := strconv.FormatInt(eid, 10) + "|" + f.FieldID
		if seen[key] {
			return nil, ErrInvalid
		}
		seen[key] = true
		ent, err := q.GetInteropEntity(ctx, eid)
		if err != nil || ent.InstanceID != instanceID {
			return nil, ErrNotFound
		}
		out = append(out, managerFieldReq{
			entityID: eid, sourceID: ent.SourceID, kind: ent.EntityKind,
			fieldID: f.FieldID, desired: f.DesiredValue, desiredD: digestOf([]byte(f.DesiredValue)),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].entityID != out[j].entityID {
			return out[i].entityID < out[j].entityID
		}
		return out[i].fieldID < out[j].fieldID
	})
	return out, nil
}

func managerBaselineDigest(fields []managerFieldReq) string {
	var b strings.Builder
	for _, f := range fields {
		fmt.Fprintf(&b, "%d|%s|%s;", f.entityID, f.fieldID, f.desiredD)
	}
	return digestOf([]byte(b.String()))
}

// fieldBaseline is the per-field accepted-baseline digest: the spend key.
// A scope alias naming the same field with the same desired value shares
// this digest, so the allowance cannot refill under a new scope; the
// combined scope baseline above only binds preview freshness.
func fieldBaseline(r managerFieldReq) string {
	return digestOf([]byte(fmt.Sprintf("%d|%s|%s", r.entityID, r.fieldID, r.desiredD)))
}

func fieldKeep(reqs []managerFieldReq) map[string]bool {
	keep := make(map[string]bool, len(reqs))
	for _, r := range reqs {
		keep[fmt.Sprintf("%d|%s|%s", r.entityID, r.fieldID, fieldBaseline(r))] = true
	}
	return keep
}

// globalSpend reports whether any scope alias already spent (or inherited)
// the allowance for this triple. The bound keys on the triple, never on the
// scope alias, so a renamed scope cannot refill it.
func globalSpend(ctx context.Context, tx *sql.Tx, entityID int64, fieldID, baseline string) (spent bool, sendID sql.NullInt64, err error) {
	row := tx.QueryRowContext(ctx,
		`SELECT correction_spent, send_id FROM interop_manager_field
		 WHERE entity_id = ? AND field_id = ? AND accepted_baseline_digest = ?
		 ORDER BY correction_spent DESC, scope_id LIMIT 1`, entityID, fieldID, baseline)
	var spentN int64
	err = row.Scan(&spentN, &sendID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, sql.NullInt64{}, nil
	}
	return spentN == 1, sendID, err
}

// adoptionGate is the AC-015 contribution: correction is admitted only after
// a paused-adoption preview exists for the instance whose snapshot completed
// (which required the bounded quality-policy list to decode). A partial or
// absent preview holds the effect only; preview/assignment still work.
func adoptionGate(ctx context.Context, tx *sql.Tx, instanceID string) (paused, behavioral bool, err error) {
	var pausedN, behavioralN int64
	err = tx.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(SUM(CASE WHEN s.completeness = 'complete' THEN 1 ELSE 0 END), 0)
		 FROM interop_preview p JOIN interop_snapshot s ON s.id = p.snapshot_id
		 WHERE p.instance_id = ? AND p.kind = 'import' AND p.state IN ('sealed', 'accepted')`,
		instanceID).Scan(&pausedN, &behavioralN)
	if err != nil {
		return false, false, err
	}
	return pausedN > 0, behavioralN > 0, nil
}

func (s *Service) loadScopeFields(ctx context.Context, tx *sql.Tx, scopeID int64, keep map[string]bool) ([]ManagerField, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT scope_id, entity_id, field_id, accepted_baseline_digest, correction_spent, send_id
		 FROM interop_manager_field WHERE scope_id = ? ORDER BY entity_id, field_id LIMIT 501`, scopeID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []ManagerField{}
	for rows.Next() {
		var r storedb.InteropManagerField
		if err := rows.Scan(&r.ScopeID, &r.EntityID, &r.FieldID, &r.AcceptedBaselineDigest, &r.CorrectionSpent, &r.SendID); err != nil {
			return nil, err
		}
		if keep != nil && !keep[fmt.Sprintf("%d|%s|%s", r.EntityID, r.FieldID, r.AcceptedBaselineDigest)] {
			continue // dormant spend tombstone for an older baseline
		}
		mf := ManagerField{
			EntityID: strconv.FormatInt(r.EntityID, 10), FieldID: r.FieldID,
			BaselineDigest: r.AcceptedBaselineDigest, CorrectionState: "pending",
		}
		if r.CorrectionSpent == 1 {
			mf.CorrectionSpent, mf.CorrectionState, mf.CorrectionSends = true, "spent", 1
			if r.SendID.Valid {
				v := strconv.FormatInt(r.SendID.Int64, 10)
				mf.SendID = &v
			}
		}
		out = append(out, mf)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Reflect each send's durable outcome: applied stays applied, an
	// unknown send stays unknown (spent, never retried).
	for i := range out {
		if !out[i].CorrectionSpent || out[i].SendID == nil {
			continue
		}
		sid, _ := strconv.ParseInt(*out[i].SendID, 10, 64)
		var st string
		if err := tx.QueryRowContext(ctx, `SELECT state FROM interop_send WHERE id = ?`, sid).Scan(&st); err != nil {
			continue
		}
		if st == "applied" || st == "unknown" {
			out[i].CorrectionState = st
		}
	}
	return out, nil
}

func scopeView(sc storedb.InteropManagerScope, fields []ManagerField) ManagerScope {
	out := ManagerScope{
		ID: strconv.FormatInt(sc.ID, 10), Revision: strconv.FormatInt(sc.Revision, 10),
		InstanceID: sc.InstanceID, GroupCode: sc.GroupCode, DeclaredManager: sc.DeclaredManager,
		Fields: fields, EditLocation: sc.EditLocation, BaselineDigest: sc.BaselineDigest,
		State: sc.State,
	}
	if fields == nil {
		out.Fields = []ManagerField{}
	}
	for _, f := range fields {
		out.CorrectionSends += f.CorrectionSends
	}
	if sc.ReassignmentOperationID.Valid {
		v := strconv.FormatInt(sc.ReassignmentOperationID.Int64, 10)
		out.ReassignmentOperationID = &v
	}
	return out
}

func validateManagerCommon(instanceID, group, manager, editLocation string, fields []ManagerFieldInput) error {
	if !managerGroups[group] || len(instanceID) < 1 || len(instanceID) > 128 ||
		len(manager) < 1 || len(manager) > 128 || len(editLocation) < 1 || len(editLocation) > 512 ||
		len(fields) > 500 {
		return ErrInvalid
	}
	return nil
}

// InteropPreviewSync seals a bounded preview. It reads authority and the
// adoption gate, shows per-field spend state and the durable edit location,
// and spends nothing.
func (s *Service) InteropPreviewSync(ctx context.Context, actor auth.Actor, in SyncInput) (SyncPreview, error) {
	if s.DB == nil {
		return SyncPreview{}, ErrUnavailable
	}
	if err := validateManagerCommon(in.InstanceID, in.GroupCode, in.DeclaredManager, in.EditLocation, in.Fields); err != nil {
		return SyncPreview{}, err
	}
	now := s.now().UTC()
	subject := digestOf([]byte(fmt.Sprintf("%#v", actor)))
	var preview SyncPreview
	err := s.DB.Write(ctx, func(tx *sql.Tx) error {
		if err := s.authorize(ctx, tx, auth.RightProvidersManage); err != nil {
			return err
		}
		q := storedb.New(tx)
		reqs, err := s.resolveManagerFields(ctx, tx, in.InstanceID, in.Fields)
		if err != nil {
			return err
		}
		baseline := managerBaselineDigest(reqs)
		var scopeRev int64
		state := "active"
		if in.ScopeID != nil {
			sid, err := parsePositive(*in.ScopeID)
			if err != nil {
				return err
			}
			sc, err := q.GetInteropManagerScope(ctx, sid)
			if err != nil || sc.InstanceID != in.InstanceID {
				return ErrNotFound
			}
			scopeRev, state = sc.Revision, sc.State
			if len(reqs) == 0 {
				baseline = sc.BaselineDigest
			}
		}
		fields := make([]ManagerField, 0, len(reqs))
		sends := 0
		for _, r := range reqs {
			fb := fieldBaseline(r)
			spent, sendID, err := globalSpend(ctx, tx, r.entityID, r.fieldID, fb)
			if err != nil {
				return err
			}
			mf := ManagerField{
				EntityID: strconv.FormatInt(r.entityID, 10), FieldID: r.fieldID,
				BaselineDigest: fb, DesiredDigest: r.desiredD, CorrectionState: "pending",
			}
			if spent {
				mf.CorrectionSpent, mf.CorrectionState, mf.CorrectionSends = true, "spent", 1
				sends++
				if sendID.Valid {
					v := strconv.FormatInt(sendID.Int64, 10)
					mf.SendID = &v
				}
			}
			fields = append(fields, mf)
		}
		paused, behavioral, err := adoptionGate(ctx, tx, in.InstanceID)
		if err != nil {
			return err
		}
		stopped := (*string)(nil)
		if !paused || !behavioral {
			v := "adoption_unproved"
			stopped = &v
			state = "stopped"
		} else if correctionSender(ctx) == nil && len(fields) > 0 {
			v := "writer_unavailable"
			stopped = &v
			state = "stopped"
		}
		_ = sends
		reportRaw, _ := json.Marshal(map[string]any{"baseline": baseline, "fields": len(fields)})
		row, err := q.InsertInteropPreview(ctx, storedb.InsertInteropPreviewParams{
			Revision: 1, SubjectDigest: subject, Kind: "sync", InstanceID: in.InstanceID,
			SnapshotID: sql.NullInt64{}, SelectionID: sql.NullInt64{}, SelectionRevision: sql.NullInt64{},
			SelectionDigest: sql.NullString{}, SourceDigest: baseline,
			TargetFenceID: "manager-scope", TargetFenceRevision: scopeRev,
			TargetFenceDigest: digestOf([]byte(in.InstanceID + "|" + in.GroupCode)),
			ConfigRevision:    scopeRev, ReportDigest: digestOf(reportRaw),
			ExpiresAt: now.Add(15 * time.Minute).Unix(), State: "draft",
		})
		if err != nil {
			return err
		}
		if _, err := q.SealInteropPreview(ctx, storedb.SealInteropPreviewParams{ID: row.ID, Revision: 1}); err != nil {
			return err
		}
		preview = SyncPreview{
			ID: strconv.FormatInt(row.ID, 10), Revision: "2", InstanceID: in.InstanceID,
			GroupCode: in.GroupCode, DeclaredManager: in.DeclaredManager, EditLocation: in.EditLocation,
			BaselineDigest: baseline, Fields: fields, State: state,
			PausedAdoptionProved: paused, BehavioralPolicyProved: behavioral,
			StoppedReason: stopped, ExpiresAt: now.Add(15 * time.Minute).Format(time.RFC3339),
		}
		return nil
	})
	if err != nil {
		return SyncPreview{}, err
	}
	return preview, nil
}

func managerMode(in string) (string, error) {
	switch in {
	case "", "push":
		return "push", nil
	case "off", "pull", "two_way":
		return in, nil
	}
	return "", ErrInvalid
}

// InteropReassignManager assigns/reassigns/unmanages through a fresh sealed
// preview, then attempts at most one corrective send per unspent
// field+baseline. Reservation, spend and the reserved audit event commit
// before the physical send; the outcome commits after it.
func (s *Service) InteropReassignManager(ctx context.Context, actor auth.Actor, in ManagerReassignment) (ManagerScope, error) {
	if s.DB == nil {
		return ManagerScope{}, ErrUnavailable
	}
	if err := validateManagerCommon(in.InstanceID, in.GroupCode, in.DeclaredManager, in.EditLocation, in.NewManagedFields); err != nil {
		return ManagerScope{}, err
	}
	mode, err := managerMode(in.Mode)
	if err != nil {
		return ManagerScope{}, err
	}
	if !validRequestID(in.RequestID) {
		return ManagerScope{}, ErrInvalid
	}
	previewID, err := parsePositive(in.PreviewID)
	if err != nil {
		return ManagerScope{}, err
	}
	previewRev, err := strconv.ParseInt(in.ExpectedPreviewRevision, 10, 64)
	if err != nil || previewRev <= 0 {
		return ManagerScope{}, ErrInvalid
	}
	now := s.now().UTC()
	subject := digestOf([]byte(fmt.Sprintf("%#v", actor)))
	payload := digestOf([]byte(strings.Join([]string{
		in.InstanceID, in.GroupCode, in.DeclaredManager, in.EditLocation, in.NewBaselineDigest, mode,
		fmt.Sprintf("%#v", in.NewManagedFields),
	}, "|")))
	scopeIDStr := "new"
	if in.ScopeID != nil {
		scopeIDStr = *in.ScopeID
	}
	requestKey := digestOf([]byte(in.RequestID))[:32]

	var scope ManagerScope
	var reqs []managerFieldReq
	var baseline string
	var targetScopeID int64
	var stoppedReason string

	// Phase 1: durable assignment only. No send happens inside the writer.
	err = s.DB.Write(ctx, func(tx *sql.Tx) error {
		if err := s.authorize(ctx, tx, auth.RightProvidersManage); err != nil {
			return err
		}
		q := storedb.New(tx)
		// Idempotent replay: same subject+request+payload returns the scope.
		if existing, ferr := q.FindInteropOperationRequest(ctx, storedb.FindInteropOperationRequestParams{
			SubjectDigest: subject, Kind: "sync", ResourceNamespace: "manager",
			ResourceID: scopeIDStr, RequestID: requestKey,
		}); ferr == nil {
			if existing.PayloadDigest != payload {
				return ErrConflict
			}
			var sc storedb.InteropManagerScope
			if in.ScopeID != nil {
				sid, perr := parsePositive(*in.ScopeID)
				if perr != nil {
					return perr
				}
				var gerr error
				sc, gerr = q.GetInteropManagerScope(ctx, sid)
				if gerr != nil {
					return gerr
				}
			} else if serr := tx.QueryRowContext(ctx,
				`SELECT id, revision, instance_id, group_code, declared_manager, edit_location, baseline_digest, state, reassignment_operation_id
				 FROM interop_manager_scope WHERE reassignment_operation_id = ?`, existing.ID,
			).Scan(&sc.ID, &sc.Revision, &sc.InstanceID, &sc.GroupCode, &sc.DeclaredManager, &sc.EditLocation, &sc.BaselineDigest, &sc.State, &sc.ReassignmentOperationID); serr != nil {
				return serr
			}
			var keep map[string]bool
			if resolvedReplay, rerr := s.resolveManagerFields(ctx, tx, in.InstanceID, in.NewManagedFields); rerr == nil {
				keep = fieldKeep(resolvedReplay)
			}
			fields, lerr := s.loadScopeFields(ctx, tx, sc.ID, keep)
			if lerr != nil {
				return lerr
			}
			targetScopeID = sc.ID
			scope = scopeView(sc, fields)
			return nil
		}
		preview, err := q.GetInteropPreview(ctx, previewID)
		if err != nil || preview.Kind != "sync" || preview.InstanceID != in.InstanceID ||
			preview.State != "sealed" || preview.Revision != previewRev || preview.ExpiresAt <= now.Unix() ||
			preview.SubjectDigest != subject {
			return ErrConflict
		}
		resolved, err := s.resolveManagerFields(ctx, tx, in.InstanceID, in.NewManagedFields)
		if err != nil {
			return err
		}
		reqs = resolved
		baseline = managerBaselineDigest(reqs)
		if in.NewBaselineDigest != "" && in.NewBaselineDigest != baseline && len(reqs) > 0 {
			return ErrConflict
		}
		if in.NewBaselineDigest != "" && len(reqs) == 0 {
			baseline = in.NewBaselineDigest
		}
		paused, behavioral, gerr := adoptionGate(ctx, tx, in.InstanceID)
		if gerr != nil {
			return gerr
		}
		admitted := paused && behavioral && correctionSender(ctx) != nil && mode != "off" && mode != "pull"
		state := "active"
		if len(reqs) == 0 {
			state = "stopped" // unmanaged: scope stopped, spend tombstones retained
			stoppedReason = "unmanaged"
		} else if !admitted {
			state = "stopped"
			switch {
			case !paused || !behavioral:
				stoppedReason = "adoption_unproved"
			case mode == "off" || mode == "pull":
				stoppedReason = "mode_" + mode
			default:
				stoppedReason = "writer_unavailable"
			}
		}

		var sc storedb.InteropManagerScope
		if in.ScopeID == nil {
			if len(reqs) == 0 {
				return ErrInvalid // nothing to create and nothing to unmanage
			}
			sc, err = q.InsertInteropManagerScope(ctx, storedb.InsertInteropManagerScopeParams{
				Revision: 1, InstanceID: in.InstanceID, GroupCode: in.GroupCode,
				DeclaredManager: in.DeclaredManager, EditLocation: in.EditLocation,
				BaselineDigest: baseline, State: state, ReassignmentOperationID: sql.NullInt64{},
			})
			if err != nil {
				return err
			}
		} else {
			sid, perr := parsePositive(*in.ScopeID)
			if perr != nil {
				return perr
			}
			expRev, rerr := strconv.ParseInt(deref(in.ExpectedRevision), 10, 64)
			if rerr != nil || expRev <= 0 {
				return ErrInvalid
			}
			existing, gerr := q.GetInteropManagerScope(ctx, sid)
			if gerr != nil || existing.InstanceID != in.InstanceID || existing.GroupCode != in.GroupCode {
				return ErrNotFound
			}
			if existing.DeclaredManager != in.DeclaredManager {
				return ErrConflict
			}
			n, cerr := q.CASInteropManagerScope(ctx, storedb.CASInteropManagerScopeParams{
				State: state, BaselineDigest: baseline, EditLocation: in.EditLocation,
				ID: sid, Revision: expRev,
			})
			if cerr != nil {
				return cerr
			}
			if n == 0 {
				return ErrConflict
			}
			sc, err = q.GetInteropManagerScope(ctx, sid)
			if err != nil {
				return err
			}
		}
		targetScopeID = sc.ID

		op, oerr := q.InsertInteropOperation(ctx, storedb.InsertInteropOperationParams{
			Revision: 1, SubjectDigest: subject, Kind: "sync", RequestID: requestKey,
			PayloadDigest: payload, ResourceNamespace: "manager",
			ResourceID:  scopeIDStr,
			ExecutionID: sql.NullInt64{}, PreviewID: sql.NullInt64{Int64: previewID, Valid: true},
			SelectionID: sql.NullInt64{}, SelectionRevision: sql.NullInt64{}, SelectionDigest: sql.NullString{},
			InstanceID: sql.NullString{String: in.InstanceID, Valid: true},
			Direction:  sql.NullString{String: "local_to_remote", Valid: true},
			FromOwner:  sql.NullString{}, ToOwner: sql.NullString{},
			State: "accepted", Checkpoint: sql.NullString{}, Applied: 0, Total: int64(len(reqs)),
			Reason: sql.NullString{}, CreatedAt: now.Unix(), UpdatedAt: now.Unix(),
		})
		if oerr != nil {
			// Lost a replay race: same request identity already recorded.
			if existing, ferr := q.FindInteropOperationRequest(ctx, storedb.FindInteropOperationRequestParams{
				SubjectDigest: subject, Kind: "sync", ResourceNamespace: "manager",
				ResourceID: scopeIDStr, RequestID: requestKey,
			}); ferr == nil && existing.PayloadDigest == payload {
				_ = existing
				return nil
			}
			return oerr
		}
		// Point the scope at this reassignment operation.
		if _, uerr := tx.ExecContext(ctx,
			`UPDATE interop_manager_scope SET reassignment_operation_id = ? WHERE id = ?`, op.ID, sc.ID); uerr != nil {
			return uerr
		}
		// Per-field durable rows. A field whose triple was spent under any
		// alias scope inherits the spend; unchanged baselines never refill.
		for _, r := range reqs {
			spent, sendID, serr := globalSpend(ctx, tx, r.entityID, r.fieldID, fieldBaseline(r))
			if serr != nil {
				return serr
			}
			spentN := int64(0)
			if spent {
				spentN = 1
			}
			if _, ierr := tx.ExecContext(ctx,
				`INSERT INTO interop_manager_field (scope_id, entity_id, field_id, accepted_baseline_digest, correction_spent, send_id)
				 VALUES (?, ?, ?, ?, ?, ?)
				 ON CONFLICT (scope_id, entity_id, field_id, accepted_baseline_digest) DO NOTHING`,
				sc.ID, r.entityID, r.fieldID, fieldBaseline(r), spentN, sendID); ierr != nil {
				return ierr
			}
		}
		fields, lerr := s.loadScopeFields(ctx, tx, sc.ID, fieldKeep(reqs))
		if lerr != nil {
			return lerr
		}
		sc.ReassignmentOperationID = sql.NullInt64{Int64: op.ID, Valid: true}
		scope = scopeView(sc, fields)
		return nil
	})
	if err != nil {
		return ManagerScope{}, err
	}
	_ = stoppedReason

	// Phase 2: bounded correction. Pull/off and unadmitted scopes send
	// nothing; each unspent field gets at most one reserved physical send.
	if correctionSender(ctx) != nil && len(reqs) > 0 && scope.State == "active" {
		scope = s.correctManagerFields(ctx, actor, scope, targetScopeID, in, reqs, baseline, previewID, subject, now)
	}
	return scope, nil
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// correctManagerFields reserves then sends once per unspent field. Failures
// here never unspend: the reservation transaction is the bound.
func (s *Service) correctManagerFields(ctx context.Context, actor auth.Actor, scope ManagerScope, scopeID int64, in ManagerReassignment, reqs []managerFieldReq, baseline string, previewID int64, subject string, now time.Time) ManagerScope {

	for idx, r := range reqs {
		// Re-read current spend after any prior field's writer wait.
		fb := fieldBaseline(r)
		var sendID, opID, auditID1, itemRevision int64
		var correlation string
		reserved := false
		err := s.DB.Write(ctx, func(tx *sql.Tx) error {
			if err := s.authorize(ctx, tx, auth.RightProvidersManage); err != nil {
				return err
			}
			q := storedb.New(tx)
			spent, _, serr := globalSpend(ctx, tx, r.entityID, r.fieldID, fb)
			if serr != nil {
				return serr
			}
			if spent {
				return nil // already spent under this or an alias scope
			}
			desiredRaw, _ := json.Marshal(r.desired)
			correlation = digestOf([]byte(fmt.Sprintf("%d|%d|%s|%s|%s", scopeID, r.entityID, r.fieldID, fb, r.desiredD)))
			reqID := digestOf([]byte(in.RequestID + "|" + r.fieldID + "|" + strconv.FormatInt(r.entityID, 10)))[:32]
			payloadD := digestOf([]byte(correlation))
			op, oerr := q.InsertInteropOperation(ctx, storedb.InsertInteropOperationParams{
				Revision: 1, SubjectDigest: subject, Kind: "sync", RequestID: reqID,
				PayloadDigest: payloadD, ResourceNamespace: "manager_correction",
				ResourceID:  strconv.FormatInt(scopeID, 10),
				ExecutionID: sql.NullInt64{}, PreviewID: sql.NullInt64{Int64: previewID, Valid: true},
				SelectionID: sql.NullInt64{}, SelectionRevision: sql.NullInt64{}, SelectionDigest: sql.NullString{},
				InstanceID: sql.NullString{String: in.InstanceID, Valid: true},
				Direction:  sql.NullString{String: "local_to_remote", Valid: true},
				FromOwner:  sql.NullString{}, ToOwner: sql.NullString{},
				State: "reserved", Checkpoint: sql.NullString{}, Applied: 0, Total: 1,
				Reason: sql.NullString{}, CreatedAt: now.Unix(), UpdatedAt: now.Unix(),
			})
			if oerr != nil {
				return oerr
			}
			opID = op.ID
			// Baseline row (one per instance/group/entity/field/digest).
			var baselineID int64
			var found int64
			ferr := tx.QueryRowContext(ctx,
				`SELECT id FROM interop_field_baseline WHERE instance_id = ? AND group_code = ? AND entity_id = ? AND field_id = ? AND accepted_baseline_digest = ?`,
				in.InstanceID, in.GroupCode, r.entityID, r.fieldID, fb).Scan(&found)
			if ferr == nil {
				baselineID = found
			} else if errors.Is(ferr, sql.ErrNoRows) {
				bl, berr := q.InsertInteropFieldBaseline(ctx, storedb.InsertInteropFieldBaselineParams{
					Revision: 1, InstanceID: in.InstanceID, GroupCode: in.GroupCode,
					EntityID: r.entityID, FieldID: r.fieldID, AcceptedBaselineDigest: fb,
					BaselineValue: sql.NullString{String: string(desiredRaw), Valid: true},
					LocalRevision: 0, RemoteDigest: sql.NullString{},
					State: "known", ManagedScopeID: sql.NullInt64{Int64: scopeID, Valid: true},
					AcceptedByOperationID: op.ID,
				})
				if berr != nil {
					return berr
				}
				baselineID = bl.ID
			} else {
				return ferr
			}
			ordinal := int64(idx)
			if err := q.InsertInteropOperationItem(ctx, storedb.InsertInteropOperationItemParams{
				OperationID: op.ID, Ordinal: ordinal,
				CanonicalItemNamespace: r.kind, CanonicalItemID: r.sourceID,
				SelectedMembershipDigest: fb,
				ExpectedFenceID:          "manager-scope", ExpectedFenceRevision: 0,
				ExpectedFenceDigest: digestOf([]byte("manager-scope")),
				Outcome:             "pending", OwnerRef: sql.NullString{}, Revision: 1,
				Reason:              sql.NullString{},
				SyncFieldBaselineID: sql.NullInt64{Int64: baselineID, Valid: true},
				SyncFieldID:         sql.NullString{String: r.fieldID, Valid: true},
				SyncDirection:       sql.NullString{String: "push", Valid: true},
				AuditSequence:       0, AuditState: sql.NullString{}, LastAuditID: sql.NullInt64{},
			}); err != nil {
				return err
			}
			send, serr := q.ReserveInteropSend(ctx, storedb.ReserveInteropSendParams{
				OperationID: op.ID, ItemOrdinal: ordinal, EffectOrdinal: 0,
				EffectKind: "manager_correction", TargetInstanceID: in.InstanceID,
				TargetSourceID: sql.NullString{String: r.sourceID, Valid: true},
				RequestDigest:  payloadD, CorrelationDigest: correlation,
				AuthorityID: subject, BaselineDigest: sql.NullString{String: fb, Valid: true},
				State: "reserved", ReservedAt: now.Unix(),
				SentAt: sql.NullInt64{}, ObservedAt: sql.NullInt64{},
				ResultDigest: sql.NullString{}, Reason: sql.NullString{},
			})
			if serr != nil {
				return serr
			}
			sendID = send.ID
			// The spend itself: CAS 0->1 on this scope's field row. Losing
			// (already spent) aborts the whole reservation — no send occurs.
			n, rerr := q.ReserveInteropManagerCorrection(ctx, storedb.ReserveInteropManagerCorrectionParams{
				SendID: sql.NullInt64{Int64: sendID, Valid: true}, ScopeID: scopeID, EntityID: r.entityID,
				FieldID: r.fieldID, AcceptedBaselineDigest: fb,
			})
			if rerr != nil {
				return rerr
			}
			if n == 0 {
				return ErrConflict
			}
			eventDigest := digestOf([]byte(fmt.Sprintf("%d|%d|1|%s|reserved", op.ID, ordinal, correlation)))
			audit, aerr := q.InsertInteropWriteAudit(ctx, storedb.InsertInteropWriteAuditParams{
				OperationID: op.ID, ItemOrdinal: ordinal, TransitionSequence: 1,
				PreviousSequence: sql.NullInt64{}, PreviousAuditID: sql.NullInt64{},
				SendID:          sql.NullInt64{Int64: sendID, Valid: true},
				FieldBaselineID: baselineID, FieldID: r.fieldID, Direction: "push",
				BeforeDigest: fb, DesiredDigest: r.desiredD,
				ObservedAfterDigest: sql.NullString{}, State: "reserved",
				Reason: sql.NullString{}, At: now.Unix(), EventDigest: eventDigest,
			})
			if aerr != nil {
				return aerr
			}
			auditID1 = audit.ID
			hn, herr := q.CASInteropItemAuditHead(ctx, storedb.CASInteropItemAuditHeadParams{
				AuditSequence: 1, AuditState: sql.NullString{String: "reserved", Valid: true},
				LastAuditID: sql.NullInt64{Int64: audit.ID, Valid: true},
				OperationID: op.ID, Ordinal: ordinal, Revision: 1, AuditSequence2: 0,
			})
			if herr != nil {
				return herr
			}
			if hn == 0 {
				return ErrConflict
			}
			itemRevision = 2
			reserved = true
			return nil
		})
		if err != nil || !reserved {
			continue
		}
		// Physical send outside every transaction.
		sendErr := correctionSender(ctx).SendCorrection(ctx, CorrectionRequest{
			InstanceID: in.InstanceID, EntityKind: r.kind, EntitySourceID: r.sourceID,
			FieldID: r.fieldID, DesiredValue: r.desired, DesiredDigest: r.desiredD,
			BaselineDigest: fb, CorrelationDigest: correlation,
		})
		outcome := "applied"
		if sendErr != nil {
			outcome = "unknown" // spent, never retried blindly
		}
		_ = s.DB.Write(ctx, func(tx *sql.Tx) error {
			if err := s.authorize(ctx, tx, auth.RightProvidersManage); err != nil {
				return err
			}
			q := storedb.New(tx)
			observed := sql.NullString{}
			if outcome == "applied" {
				observed = sql.NullString{String: r.desiredD, Valid: true}
			}
			n, cerr := q.CASInteropSend(ctx, storedb.CASInteropSendParams{
				State: outcome, SentAt: sql.NullInt64{Int64: now.Unix(), Valid: true},
				ObservedAt:   sql.NullInt64{Int64: now.Unix(), Valid: true},
				ResultDigest: sql.NullString{String: digestOf([]byte(outcome + "|" + correlation)), Valid: true},
				Reason:       sql.NullString{}, ID: sendID, State2: "reserved",
			})
			if cerr != nil {
				return cerr
			}
			if n == 0 {
				return ErrConflict
			}
			eventDigest := digestOf([]byte(fmt.Sprintf("%d|%d|2|%s|%s", opID, idx, correlation, outcome)))
			audit, aerr := q.InsertInteropWriteAudit(ctx, storedb.InsertInteropWriteAuditParams{
				OperationID: opID, ItemOrdinal: int64(idx), TransitionSequence: 2,
				PreviousSequence: sql.NullInt64{Int64: 1, Valid: true},
				PreviousAuditID:  sql.NullInt64{Int64: auditID1, Valid: true},
				SendID:           sql.NullInt64{Int64: sendID, Valid: true},
				FieldBaselineID: func() int64 {
					var id int64
					_ = tx.QueryRowContext(ctx, `SELECT sync_field_baseline_id FROM interop_operation_item WHERE operation_id = ? AND ordinal = ?`, opID, idx).Scan(&id)
					return id
				}(),
				FieldID: r.fieldID, Direction: "push",
				BeforeDigest: fb, DesiredDigest: r.desiredD,
				ObservedAfterDigest: observed, State: outcome,
				Reason: sql.NullString{}, At: now.Unix(), EventDigest: eventDigest,
			})
			if aerr != nil {
				return aerr
			}
			hn, herr := q.CASInteropItemAuditHead(ctx, storedb.CASInteropItemAuditHeadParams{
				AuditSequence: 2, AuditState: sql.NullString{String: outcome, Valid: true},
				LastAuditID: sql.NullInt64{Int64: audit.ID, Valid: true},
				OperationID: opID, Ordinal: int64(idx), Revision: itemRevision, AuditSequence2: 1,
			})
			if herr != nil {
				return herr
			}
			if hn == 0 {
				return ErrConflict
			}
			opState, applied := "complete", int64(1)
			if outcome == "unknown" {
				opState, applied = "review", int64(0)
			}
			if _, oerr := q.CASInteropOperation(ctx, storedb.CASInteropOperationParams{
				State: opState, Checkpoint: sql.NullString{}, Applied: applied,
				Reason: sql.NullString{}, UpdatedAt: now.Unix(), ID: opID, Revision: 1,
			}); oerr != nil {
				return oerr
			}
			if outcome == "unknown" {
				scNow, serr := q.GetInteropManagerScope(ctx, scopeID)
				if serr != nil {
					return serr
				}
				if scNow.State == "active" {
					if _, cerr := q.CASInteropManagerScope(ctx, storedb.CASInteropManagerScopeParams{
						State: "stopped", BaselineDigest: scNow.BaselineDigest, EditLocation: scNow.EditLocation,
						ID: scNow.ID, Revision: scNow.Revision,
					}); cerr != nil {
						return cerr
					}
				}
			}
			return nil
		})

	}
	// Reload the scope view after sends.
	_ = s.DB.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		sc, err := q.GetInteropManagerScope(ctx, scopeID)
		if err != nil {
			return err
		}

		fields, err := s.loadScopeFields(ctx, tx, scopeID, fieldKeep(reqs))
		if err != nil {
			return err
		}
		scope = scopeView(sc, fields)
		return nil
	})

	return scope
}

// InteropSyncConfig patches mode/fields of an existing scope. Off stops new
// sends; pull assigns without sending; push/two_way attempt the bounded
// correction. A fresh preview is required through InteropPreviewSync first
// by the UI flow; here the baseline is recomputed and unchanged baselines
// cannot refill spent fields.
func (s *Service) InteropSyncConfig(ctx context.Context, actor auth.Actor, scopeID string, patch SyncConfigPatch) (ManagerScope, error) {
	if s.DB == nil {
		return ManagerScope{}, ErrUnavailable
	}
	sid, err := parsePositive(scopeID)
	if err != nil {
		return ManagerScope{}, err
	}
	mode, err := managerMode(patch.Mode)
	if err != nil {
		return ManagerScope{}, err
	}
	// Load scope identity to build a preview-bound reassignment.
	var in ManagerReassignment
	err = s.DB.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		sc, err := q.GetInteropManagerScope(ctx, sid)
		if err != nil {
			return ErrNotFound
		}
		in = ManagerReassignment{
			RequestID: patch.RequestID, ExpectedRevision: &patch.ExpectedRevision,
			Mode: mode, InstanceID: sc.InstanceID, GroupCode: sc.GroupCode,
			DeclaredManager: sc.DeclaredManager, EditLocation: sc.EditLocation,
			NewManagedFields: patch.ManagedFields,
		}
		sidStr := strconv.FormatInt(sid, 10)
		in.ScopeID = &sidStr
		// Seal a fresh preview for this patch inside the reassignment call
		// by previewing first (same writer discipline, no spend).
		return nil
	})
	if err != nil {
		return ManagerScope{}, err
	}
	preview, err := s.InteropPreviewSync(ctx, actor, SyncInput{
		InstanceID: in.InstanceID, GroupCode: in.GroupCode,
		DeclaredManager: in.DeclaredManager, EditLocation: in.EditLocation,
		ScopeID: in.ScopeID, Fields: patch.ManagedFields,
	})
	if err != nil {
		return ManagerScope{}, err
	}
	in.PreviewID = preview.ID
	in.ExpectedPreviewRevision = preview.Revision
	in.NewBaselineDigest = preview.BaselineDigest
	if len(preview.Fields) > 0 {
		// Recompute from requested fields: preview baseline is the scope's
		// when a scope exists, so derive the patch baseline directly.
		err = s.DB.Read(ctx, func(tx *sql.Tx) error {
			_, rerr := s.resolveManagerFields(ctx, tx, in.InstanceID, patch.ManagedFields)
			return rerr
		})
		if err != nil {
			return ManagerScope{}, err
		}
	}
	// ManagerReassignment recomputes and compares; pass empty to accept the
	// server-computed baseline for a changed field set.
	in.NewBaselineDigest = ""
	return s.InteropReassignManager(ctx, actor, in)
}
