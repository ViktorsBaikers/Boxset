package library

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// Durable Follow. One accepted scope revision freezes one occurrence; a finite
// search accepts that occurrence once and retains the exact indexer search row.
// The automation owner is an additive auth relation, not a browser credential.
const (
	FollowDue         = "due"
	FollowAccepted    = "accepted"
	FollowRunning     = "running"
	FollowReconciling = "reconciling"
	FollowComplete    = "complete"
	FollowUnavailable = "unavailable"
	FollowExhausted   = "exhausted"
	FollowReview      = "review"

	followDispatchAction = "series_follow.dispatch"
)

var (
	// ErrFollowNotFound: the named Follow work does not exist.
	ErrFollowNotFound = errors.New("library: follow work not found")
	// ErrFollowStale: the accepted work, scope or search link moved.
	ErrFollowStale = errors.New("library: follow work stale")
	// ErrFollowForbidden: current persisted policy denies new Follow work.
	ErrFollowForbidden = errors.New("library: follow forbidden")
	// ErrFollowDependency: the finite-search or current-authority delegate is absent.
	ErrFollowDependency = errors.New("library: follow dependency unavailable")
	// ErrFollowConflict: the same occurrence resolved to a different binding.
	ErrFollowConflict = errors.New("library: follow conflict")
)

// FollowWork is the durable handoff of one accepted scope revision. Revision
// moves only when the work state or search link changes.
type FollowWork struct {
	ID                 int64
	Revision           int64
	ScopeID            int64
	ScopeRevision      int64
	TitleID            int64
	SlotID             int64
	MappingRevision    int64
	Occurrence         string
	SearchID           *int64
	CheckpointRevision int64
	State              string
	Reason             string
	NextDueAt          *int64
}

// FollowSearch is the injected finite-search owner. AcceptFollow runs in the
// caller's transaction and returns the exact linked indexer search ID.
type FollowSearch interface {
	AcceptFollow(context.Context, *sql.Tx, int64, int64) (int64, error)
}

// FollowDispatch is the durable acceptance a dispatch returns.
type FollowDispatch struct {
	Work      FollowWork
	Operation ScopeOperation
	SearchID  int64
}

// DispatchFollow accepts one finite Follow occurrence for an applied scope
// preview. It creates or reuses the work, accepts the exact finite search and
// captures the standing automation owner in one transaction. A replayed
// occurrence returns the original work, operation and search ID.
func (l *Library) DispatchFollow(ctx context.Context, principal ScopePrincipal, search FollowSearch, authority auth.CurrentAuthority, scopeID int64) (FollowDispatch, error) {
	if !principal.allowed() {
		return FollowDispatch{}, ErrFollowForbidden
	}
	if search == nil || authority == nil {
		return FollowDispatch{}, ErrFollowDependency
	}
	if scopeID <= 0 {
		return FollowDispatch{}, invalid("scope", "must be positive")
	}
	var out FollowDispatch
	err := l.db.Write(ctx, func(tx *sql.Tx) error {
		if err := l.authorize(ctx, tx); err != nil {
			return err
		}
		var titleID, slotID, revision, selectedCount int64
		var payloadText, selectedDigest string
		var sealed int64
		if err := tx.QueryRowContext(ctx, `
			SELECT title_id, slot_id, revision, payload, selected_count, selected_digest, sealed
			FROM scope_operation WHERE id = ?`, scopeID).
			Scan(&titleID, &slotID, &revision, &payloadText, &selectedCount, &selectedDigest, &sealed); err != nil {
			return notFound(err, "scope operation "+strconv.FormatInt(scopeID, 10))
		}
		if sealed != 1 {
			return fmt.Errorf("%w: scope preview is not sealed", ErrFollowStale)
		}
		var payload scopePayload
		if err := json.Unmarshal([]byte(payloadText), &payload); err != nil {
			return fmt.Errorf("%w: scope payload", ErrFollowStale)
		}
		if payload.Change.SlotID != slotID || payload.Change.ExpectedRevision < 0 {
			return fmt.Errorf("%w: scope change", ErrFollowStale)
		}
		if err := followPolicyCurrent(ctx, tx, titleID, slotID, payload.Change.ExpectedRevision); err != nil {
			return err
		}
		mapping, err := scopeMappingRevision(ctx, tx, titleID)
		if err != nil {
			return err
		}
		// Replay finds retained work by scope identity before any occurrence
		// is recomputed from the fresh mapping; a moved mapping is stale.
		work, err := followWorkByScope(ctx, tx, scopeID, revision)
		if err != nil {
			return err
		}
		if work.ID != 0 {
			if work.TitleID != titleID || work.SlotID != slotID || work.MappingRevision != mapping ||
				work.Occurrence != followOccurrence(scopeID, revision, selectedDigest, work.MappingRevision) {
				return fmt.Errorf("%w: follow occurrence moved", ErrFollowStale)
			}
		} else {
			occurrence := followOccurrence(scopeID, revision, selectedDigest, mapping)
			var next int64
			if err := tx.QueryRowContext(ctx, `
				INSERT INTO series_follow_work
					(revision, scope_id, scope_revision, title_id, slot_id, mapping_revision, occurrence, search_id, state, reason, next_due_at)
				VALUES (1, ?, ?, ?, ?, ?, ?, NULL, ?, NULL, NULL)
				RETURNING id`,
				scopeID, revision, titleID, slotID, mapping, occurrence, FollowDue).Scan(&next); err != nil {
				return fmt.Errorf("library: insert follow work: %w", err)
			}
			work, err = followWorkByID(ctx, tx, next)
			if err != nil {
				return err
			}
		}
		op, err := followOperation(ctx, tx, titleID, slotID, scopeID, revision)
		if err != nil {
			return err
		}
		if work.SearchID == nil {
			searchID, err := search.AcceptFollow(ctx, tx, work.ID, work.Revision)
			if err != nil {
				return err
			}
			if searchID <= 0 {
				return fmt.Errorf("%w: search id", ErrFollowConflict)
			}
			work, err = followWorkByID(ctx, tx, work.ID)
			if err != nil {
				return err
			}
			if work.SearchID == nil || *work.SearchID != searchID {
				return fmt.Errorf("%w: search link", ErrFollowConflict)
			}
		}
		ref := auth.AutomationSlotRef{
			ScopeNamespace: auth.AutomationScopeNamespace,
			ScopeID:        scopeID,
			ScopeRevision:  revision,
			TitleID:        titleID,
			SlotID:         slotID,
			RestoreEpoch:   followRestoreEpoch(ctx, tx),
		}
		if ref.RestoreEpoch <= 0 {
			return fmt.Errorf("%w: restore epoch", ErrFollowStale)
		}
		binding := followBinding(ref, work.Occurrence, *work.SearchID)
		if _, err := auth.CaptureAutomationExecution(ctx, tx, ref, binding, time.Now().UTC(), authority); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE series_operation SET state = 'succeeded', applied = 1, updated_at = ?
			WHERE id = ? AND title_id = ?`, time.Now().Unix(), int64(op.ID), titleID); err != nil {
			return err
		}
		if work, err = followWorkByID(ctx, tx, work.ID); err != nil {
			return err
		}
		out = FollowDispatch{Work: work, Operation: op, SearchID: *work.SearchID}
		out.Operation.State = "succeeded"
		out.Operation.Applied = 1
		return nil
	})
	if err != nil {
		return FollowDispatch{}, err
	}
	return out, nil
}

// ReadFollowWork loads one retained work row and its linked search checkpoint
// revision. A work whose linkage disappeared is stale, never a new occurrence.
func (l *Library) ReadFollowWork(ctx context.Context, tx *sql.Tx, workID int64) (FollowWork, error) {
	if tx == nil || workID <= 0 {
		return FollowWork{}, ErrFollowNotFound
	}
	work, err := followWorkByID(ctx, tx, workID)
	if err != nil {
		return FollowWork{}, err
	}
	if work.SearchID != nil {
		search, err := storedb.New(tx).GetIndexerSearch(ctx, *work.SearchID)
		if err != nil {
			return FollowWork{}, fmt.Errorf("%w: search link", ErrFollowStale)
		}
		work.CheckpointRevision = search.Revision
	}
	return work, nil
}

// ReconcileFollow projects the exact linked search state back onto the retained
// work. It never creates a second search, consumes a new occurrence or resets
// the linked ledger.
func (l *Library) ReconcileFollow(ctx context.Context, tx *sql.Tx, workID, expectedRevision, actualSearchID int64) (FollowWork, error) {
	if tx == nil || workID <= 0 || actualSearchID <= 0 {
		return FollowWork{}, ErrFollowNotFound
	}
	work, err := followWorkByID(ctx, tx, workID)
	if err != nil {
		return FollowWork{}, err
	}
	if work.Revision != expectedRevision {
		return FollowWork{}, fmt.Errorf("%w: revision %d, want %d", ErrFollowStale, work.Revision, expectedRevision)
	}
	if work.SearchID == nil || *work.SearchID != actualSearchID {
		return FollowWork{}, fmt.Errorf("%w: search link", ErrFollowStale)
	}
	search, err := storedb.New(tx).GetIndexerSearch(ctx, actualSearchID)
	if err != nil {
		return FollowWork{}, fmt.Errorf("%w: search link", ErrFollowStale)
	}
	state, reason := followSearchState(search.State)
	work.CheckpointRevision = search.Revision
	if work.State == state && work.Reason == reason {
		return work, nil
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE series_follow_work SET state = ?, reason = ?, revision = revision + 1
		WHERE id = ? AND revision = ?`, state, nullString(reason), workID, work.Revision); err != nil {
		return FollowWork{}, err
	}
	return followWorkByID(ctx, tx, workID)
}

// RecheckFollowAuthority is the sole domain validator behind the concrete
// current-authority delegate. Every new physical Follow step runs it in the
// caller's transaction after the writer wait.
func (l *Library) RecheckFollowAuthority(ctx context.Context, tx *sql.Tx, ref auth.AutomationSlotRef, binding auth.ExecutionBinding, now time.Time) error {
	if tx == nil {
		return fmt.Errorf("%w: transaction", ErrFollowDependency)
	}
	if err := ref.Validate(); err != nil {
		return fmt.Errorf("%w: reference", ErrFollowForbidden)
	}
	var epoch int64
	if err := tx.QueryRowContext(ctx, `SELECT restore_epoch FROM installation WHERE id = 1`).Scan(&epoch); err != nil {
		return fmt.Errorf("%w: restore epoch", ErrFollowDependency)
	}
	if epoch != ref.RestoreEpoch {
		return fmt.Errorf("%w: restore epoch", ErrFollowForbidden)
	}
	var automationID int64
	var ns string
	var scopeID, scopeRevision, titleID, slotID, rowEpoch int64
	var state string
	var expires sql.NullInt64
	if err := tx.QueryRowContext(ctx, `
		SELECT id, scope_namespace, scope_id, scope_revision, title_id, slot_id, restore_epoch, state, expires_at
		FROM auth_automation_slot WHERE title_id = ? AND slot_id = ? AND state = 'active'`,
		ref.TitleID, ref.SlotID).
		Scan(&automationID, &ns, &scopeID, &scopeRevision, &titleID, &slotID, &rowEpoch, &state, &expires); err != nil {
		return fmt.Errorf("%w: automation owner", ErrFollowForbidden)
	}
	if automationID <= 0 || ns != ref.ScopeNamespace || scopeID != ref.ScopeID || scopeRevision != ref.ScopeRevision ||
		titleID != ref.TitleID || slotID != ref.SlotID || rowEpoch != ref.RestoreEpoch ||
		state != "active" || (expires.Valid && expires.Int64 <= now.Unix()) {
		return fmt.Errorf("%w: automation owner moved", ErrFollowForbidden)
	}
	if binding.OperationKind != "search" || binding.ResourceKind != "indexer.search_campaign" ||
		binding.OperationID <= 0 || binding.ResourceID <= 0 || binding.OperationID != binding.ResourceID {
		return fmt.Errorf("%w: binding", ErrFollowForbidden)
	}
	var work FollowWork
	var occurrence, workState string
	var searchID sql.NullInt64
	err := tx.QueryRowContext(ctx, `
		SELECT id, revision, scope_id, scope_revision, title_id, slot_id, mapping_revision, occurrence, search_id, state
		FROM series_follow_work WHERE search_id = ?`, binding.ResourceID).
		Scan(&work.ID, &work.Revision, &work.ScopeID, &work.ScopeRevision, &work.TitleID, &work.SlotID,
			&work.MappingRevision, &occurrence, &searchID, &workState)
	if err != nil {
		return fmt.Errorf("%w: work link", ErrFollowForbidden)
	}
	work.Occurrence = occurrence
	work.SearchID = &binding.ResourceID
	work.State = workState
	if work.ScopeID != ref.ScopeID || work.ScopeRevision != ref.ScopeRevision ||
		work.TitleID != ref.TitleID || work.SlotID != ref.SlotID {
		return fmt.Errorf("%w: work identity", ErrFollowForbidden)
	}
	if binding.PayloadSHA256 != followDigest(occurrence) ||
		binding.BindingSHA256 != followBindingDigest(ref, occurrence, binding.ResourceID) {
		return fmt.Errorf("%w: binding digest", ErrFollowForbidden)
	}
	if workState != FollowAccepted && workState != FollowRunning && workState != FollowComplete &&
		workState != FollowReconciling && workState != FollowUnavailable && workState != FollowExhausted &&
		workState != FollowReview {
		return fmt.Errorf("%w: work state", ErrFollowForbidden)
	}
	var policyRevision int64
	var follow, futureRuleText string
	var monitored int64
	var owner, profile string
	if err := tx.QueryRowContext(ctx, `
		SELECT p.revision, p.follow, p.future_rule, s.monitored, s.owner, s.profile
		FROM series_scope_policy p JOIN slot s ON s.id = p.slot_id AND s.title_id = p.title_id
		WHERE p.title_id = ? AND p.slot_id = ?`, ref.TitleID, ref.SlotID).
		Scan(&policyRevision, &follow, &futureRuleText, &monitored, &owner, &profile); err != nil {
		return fmt.Errorf("%w: scope policy", ErrFollowForbidden)
	}
	if follow != "enabled" || monitored != 1 || owner != OwnerLocal {
		return fmt.Errorf("%w: follow policy", ErrFollowForbidden)
	}
	var profileCount int64
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM profile WHERE name = ?`, profile).Scan(&profileCount); err != nil {
		return err
	}
	if profileCount != 1 {
		return fmt.Errorf("%w: profile", ErrFollowForbidden)
	}
	var held int64
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM review_hold
		WHERE reason_code = 'identity_conflict' AND (slot_id = ? OR (title_id = ? AND slot_id IS NULL))`,
		ref.SlotID, ref.TitleID).Scan(&held); err != nil {
		return err
	}
	if held != 0 {
		return fmt.Errorf("%w: protection", ErrFollowForbidden)
	}
	var payloadText, selectedDigest string
	var selectedCount, sealed, scopeRev int64
	if err := tx.QueryRowContext(ctx, `
		SELECT payload, selected_count, selected_digest, sealed, revision
		FROM scope_operation WHERE id = ?`, ref.ScopeID).
		Scan(&payloadText, &selectedCount, &selectedDigest, &sealed, &scopeRev); err != nil {
		return fmt.Errorf("%w: scope", ErrFollowForbidden)
	}
	if sealed != 1 || scopeRev != ref.ScopeRevision {
		return fmt.Errorf("%w: scope revision", ErrFollowForbidden)
	}
	var payload scopePayload
	if err := json.Unmarshal([]byte(payloadText), &payload); err != nil {
		return fmt.Errorf("%w: scope payload", ErrFollowStale)
	}
	if payload.Change.SlotID != ref.SlotID || payload.Change.ExpectedRevision < 0 {
		return fmt.Errorf("%w: scope change", ErrFollowForbidden)
	}
	if payloadRevision := payload.Change.ExpectedRevision + 1; policyRevision != payloadRevision {
		return fmt.Errorf("%w: policy revision", ErrFollowForbidden)
	}
	var storedRule FutureRule
	if err := json.Unmarshal([]byte(futureRuleText), &storedRule); err != nil {
		return fmt.Errorf("%w: future rule", ErrFollowForbidden)
	}
	storedBytes, _ := json.Marshal(normalizeFutureRule(storedRule))
	payloadBytes, _ := json.Marshal(normalizeFutureRule(payload.Change.FutureRule))
	if string(storedBytes) != string(payloadBytes) {
		return fmt.Errorf("%w: future rule moved", ErrFollowForbidden)
	}
	var itemCount int64
	if err := tx.QueryRowContext(ctx, `
		SELECT count(*) FROM scope_operation_item
		WHERE operation_id = ? AND operation_revision = ?`,
		ref.ScopeID, ref.ScopeRevision).Scan(&itemCount); err != nil {
		return err
	}
	if itemCount != selectedCount || selectedCount <= 0 || followMembershipDigest(ctx, tx, ref.ScopeID, ref.ScopeRevision) != selectedDigest {
		return fmt.Errorf("%w: targets", ErrFollowForbidden)
	}
	var mapping int64
	if err := tx.QueryRowContext(ctx, `SELECT mapping_revision FROM series_authority WHERE title_id = ?`, ref.TitleID).Scan(&mapping); err != nil {
		return fmt.Errorf("%w: mapping", ErrFollowForbidden)
	}
	if mapping != work.MappingRevision {
		return fmt.Errorf("%w: mapping revision", ErrFollowStale)
	}
	var sourceEnabled, sourceConfig, statusConfig int64
	var sourceState string
	if err := tx.QueryRowContext(ctx, `
		SELECT c.enabled, c.config_revision, st.state, st.config_revision
		FROM indexer_search sc
		JOIN indexer_config c ON c.id = sc.source_id
		JOIN indexer_status st ON st.source_id = c.id
		JOIN slot_indexer si ON si.slot_id = ? AND si.indexer_key = c.key
		WHERE sc.id = ?`, ref.SlotID, binding.ResourceID).
		Scan(&sourceEnabled, &sourceConfig, &sourceState, &statusConfig); err != nil {
		return fmt.Errorf("%w: source policy", ErrFollowForbidden)
	}
	if sourceEnabled != 1 || sourceState != "ok" || sourceConfig != statusConfig {
		return fmt.Errorf("%w: source policy", ErrFollowForbidden)
	}
	return nil
}

// RecheckFollowStep is the per-send guard the finite-search worker runs before
// every new physical reservation. It reloads the retained owner and binding;
// no cached decision or old browser grant is consulted.
func (l *Library) RecheckFollowStep(ctx context.Context, workID int64, now time.Time, authority auth.CurrentAuthority) error {
	if workID <= 0 || authority == nil {
		return ErrFollowDependency
	}
	return l.db.Read(ctx, func(tx *sql.Tx) error {
		work, err := followWorkByID(ctx, tx, workID)
		if err != nil {
			return err
		}
		if work.SearchID == nil {
			return fmt.Errorf("%w: search link", ErrFollowStale)
		}
		if work.State == FollowComplete || work.State == FollowExhausted {
			return fmt.Errorf("%w: follow work is terminal", ErrFollowForbidden)
		}
		var epoch int64
		if err := tx.QueryRowContext(ctx, `SELECT restore_epoch FROM installation WHERE id = 1`).Scan(&epoch); err != nil {
			return err
		}
		var id, scopeID, scopeRevision int64
		if err := tx.QueryRowContext(ctx, `
			SELECT id, scope_id, scope_revision FROM auth_automation_slot
			WHERE title_id = ? AND slot_id = ? AND state = 'active'`,
			work.TitleID, work.SlotID).Scan(&id, &scopeID, &scopeRevision); err != nil {
			return fmt.Errorf("%w: automation owner", ErrFollowForbidden)
		}
		if scopeID != work.ScopeID || scopeRevision != work.ScopeRevision {
			return fmt.Errorf("%w: automation scope", ErrFollowForbidden)
		}
		ref := auth.AutomationSlotRef{
			ScopeNamespace: auth.AutomationScopeNamespace,
			ScopeID:        work.ScopeID,
			ScopeRevision:  work.ScopeRevision,
			TitleID:        work.TitleID,
			SlotID:         work.SlotID,
			RestoreEpoch:   epoch,
		}
		binding := followBinding(ref, work.Occurrence, *work.SearchID)
		return auth.RecheckAutomationExecution(ctx, tx, auth.ExecutionID(id), binding, now, authority)
	})
}

func followSearchState(state string) (string, string) {
	switch state {
	case "complete":
		return FollowComplete, ""
	case "exhausted":
		return FollowExhausted, "physical_budget"
	case "unavailable":
		return FollowUnavailable, "source_unavailable"
	case "cancelled":
		return FollowReview, "authority_denied"
	case "partial":
		return FollowReview, "partial"
	case "reconciling":
		return FollowReconciling, ""
	case "running":
		return FollowRunning, ""
	default:
		return FollowAccepted, ""
	}
}

func followPolicyCurrent(ctx context.Context, tx *sql.Tx, titleID, slotID, expectedRevision int64) error {
	var follow string
	var revision int64
	if err := tx.QueryRowContext(ctx, `
		SELECT follow, revision FROM series_scope_policy WHERE title_id = ? AND slot_id = ?`,
		titleID, slotID).Scan(&follow, &revision); err != nil {
		return notFound(err, "series scope")
	}
	if follow != "enabled" {
		return fmt.Errorf("%w: follow is %s", ErrFollowForbidden, follow)
	}
	if revision != expectedRevision+1 {
		return fmt.Errorf("%w: policy revision %d, want %d", ErrFollowStale, revision, expectedRevision+1)
	}
	return nil
}

func followWorkByID(ctx context.Context, tx *sql.Tx, id int64) (FollowWork, error) {
	var out FollowWork
	var searchID, nextDue sql.NullInt64
	var reason sql.NullString
	if err := tx.QueryRowContext(ctx, `
		SELECT id, revision, scope_id, scope_revision, title_id, slot_id, mapping_revision, occurrence,
			search_id, state, reason, next_due_at
		FROM series_follow_work WHERE id = ?`, id).
		Scan(&out.ID, &out.Revision, &out.ScopeID, &out.ScopeRevision, &out.TitleID, &out.SlotID,
			&out.MappingRevision, &out.Occurrence, &searchID, &out.State, &reason, &nextDue); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return FollowWork{}, ErrFollowNotFound
		}
		return FollowWork{}, err
	}
	if searchID.Valid {
		out.SearchID = &searchID.Int64
	}
	if nextDue.Valid {
		out.NextDueAt = &nextDue.Int64
	}
	out.Reason = reason.String
	return out, nil
}

func followWorkByScope(ctx context.Context, tx *sql.Tx, scopeID, scopeRevision int64) (FollowWork, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `
		SELECT id FROM series_follow_work
		WHERE scope_id = ? AND scope_revision = ?`, scopeID, scopeRevision).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return FollowWork{}, nil
	}
	if err != nil {
		return FollowWork{}, err
	}
	return followWorkByID(ctx, tx, id)
}

func followOperation(ctx context.Context, tx *sql.Tx, titleID, slotID, scopeID, scopeRevision int64) (ScopeOperation, error) {
	requestID := "follow:" + strconv.FormatInt(scopeID, 10) + ":" + strconv.FormatInt(scopeRevision, 10)
	var out ScopeOperation
	var reason sql.NullString
	err := tx.QueryRowContext(ctx, `
		SELECT id, revision, action, state, applied, total, reason, created_at
		FROM series_operation WHERE title_id = ? AND request_id = ? AND action = ?`,
		titleID, requestID, followDispatchAction).
		Scan(&out.ID, &out.Revision, &out.Action, &out.State, &out.Applied, &out.Total, &reason, &out.CreatedAt)
	if err == nil {
		out.Reason = reason.String
		return out, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return ScopeOperation{}, err
	}
	now := time.Now().Unix()
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO series_operation
			(revision, title_id, slot_id, action, state, applied, total, reason, request_id, created_at, updated_at)
		VALUES (1, ?, ?, ?, 'running', 0, 1, NULL, ?, ?, ?)
		RETURNING id`,
		titleID, slotID, followDispatchAction, requestID, now, now).Scan(&out.ID); err != nil {
		return ScopeOperation{}, err
	}
	out.Revision, out.Action, out.State, out.Total, out.CreatedAt = 1, followDispatchAction, "running", 1, now
	return out, nil
}

func followOccurrence(scopeID, scopeRevision int64, selectedDigest string, mappingRevision int64) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("boxset.series-follow-occurrence/1\n%d\n%d\n%s\n%d",
		scopeID, scopeRevision, selectedDigest, mappingRevision)))
	return hex.EncodeToString(sum[:16])
}

func followDigest(occurrence string) string {
	sum := sha256.Sum256([]byte("boxset.series-follow-payload/1\n" + occurrence))
	return hex.EncodeToString(sum[:])
}

func followBinding(ref auth.AutomationSlotRef, occurrence string, searchID int64) auth.ExecutionBinding {
	return auth.ExecutionBinding{
		OperationKind: "search",
		OperationID:   searchID,
		ResourceKind:  "indexer.search_campaign",
		ResourceID:    searchID,
		PayloadSHA256: followDigest(occurrence),
		BindingSHA256: followBindingDigest(ref, occurrence, searchID),
	}
}

func followBindingDigest(ref auth.AutomationSlotRef, occurrence string, searchID int64) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("boxset.series-follow-binding/1\n%s\n%d\n%d\n%d\n%d\n%d\n%d\n%s",
		ref.ScopeNamespace, ref.ScopeID, ref.ScopeRevision, ref.TitleID, ref.SlotID, ref.RestoreEpoch,
		searchID, occurrence)))
	return hex.EncodeToString(sum[:])
}

func followRestoreEpoch(ctx context.Context, tx *sql.Tx) int64 {
	var epoch int64
	_ = tx.QueryRowContext(ctx, `SELECT restore_epoch FROM installation WHERE id = 1`).Scan(&epoch)
	return epoch
}

func followMembershipDigest(ctx context.Context, tx *sql.Tx, scopeID, scopeRevision int64) string {
	rows, err := tx.QueryContext(ctx, `
		SELECT episode_id FROM scope_operation_item
		WHERE operation_id = ? AND operation_revision = ? ORDER BY ordinal`, scopeID, scopeRevision)
	if err != nil {
		return ""
	}
	defer func() { _ = rows.Close() }()
	h := sha256.New()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return ""
		}
		_, _ = fmt.Fprintf(h, "%d\n", id)
	}
	if rows.Err() != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

func nullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}
