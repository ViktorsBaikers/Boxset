package library

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// VersionPatchItem addresses one slot's patch inside a bulk/browse request.
// The patch carries its own request id, expected revision and fields.
type VersionPatchItem struct {
	SlotID SlotID       `json:"slotId"`
	Patch  VersionPatch `json:"patch"`
}

// PatchVersions applies explicit version patches as one bounded bulk unit.
// Every item is validated first - current revision CAS, profile existence
// and the retirement guard - so an ordinary unmonitor or scope reduction
// anywhere in the batch rejects the whole batch before any mutation. A
// refused batch changes no slot.
func (l *Library) PatchVersions(ctx context.Context, items []VersionPatchItem) ([]VersionSummary, error) {
	if len(items) == 0 {
		return nil, fmt.Errorf("%w: patch changes no field", ErrPatchEmpty)
	}
	if len(items) > 500 {
		return nil, invalid("items", "must have at most 500 entries")
	}
	seen := make(map[SlotID]bool, len(items))
	for _, it := range items {
		if it.SlotID <= 0 {
			return nil, invalid("slot_id", "must be positive")
		}
		if seen[it.SlotID] {
			return nil, invalid("items", "a slot may appear only once")
		}
		seen[it.SlotID] = true
		if err := checkRequestID(it.Patch.RequestID); err != nil {
			return nil, err
		}
		if it.Patch.ExpectedRevision <= 0 {
			return nil, invalid("expected_revision", "must be positive")
		}
		if it.Patch.empty() {
			return nil, fmt.Errorf("%w: patch changes no field", ErrPatchEmpty)
		}
	}
	var out []VersionSummary
	err := l.db.Write(ctx, func(tx *sql.Tx) error {
		if err := l.authorize(ctx, tx); err != nil {
			return err
		}
		// Validate every item against current state before mutating any.
		for _, it := range items {
			r, err := loadSlotPolicy(ctx, tx, it.SlotID)
			if err != nil {
				return err
			}
			if r.policy.Revision != it.Patch.ExpectedRevision {
				return fmt.Errorf("%w: slot %d is at revision %d", ErrRevisionConflict, int64(it.SlotID), r.policy.Revision)
			}
			if err := retirementGuard(r.policy, it.Patch); err != nil {
				return err
			}
			if err := validatePatchFields(ctx, tx, r, it.Patch, true); err != nil {
				return err
			}
		}
		for _, it := range items {
			sum, _, _, err := l.patchVersionTx(ctx, tx, it.SlotID, it.Patch, true)
			if err != nil {
				if errors.Is(err, ErrRetirementRequired) || errors.Is(err, ErrRevisionConflict) {
					return err
				}
				return err
			}
			out = append(out, sum)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Resolved scoped selection (Browse007). A preview resolves membership once
// from the current snapshot and persists the exact items in the landed
// library_selection/library_selection_item rows (migration 30, mode browse).
// Execution consumes those stored items only: the original filter is never
// re-evaluated, so an item stays in scope even when an earlier write in the
// same operation moves it out of the live filter.
//
// The landed tables carry no operation, payload, subject or expiry columns
// (the full selection_request/bulk storage of the planning contract has no
// migration in this build), so the operation and digest travel in the
// server-issued continuation cursor and the execute payload digest is bound
// by recomputation over the stored membership. Persisting them server-side
// needs a schema slice outside this file set.

var (
	// ErrSelectionNotFound names an absent selection.
	ErrSelectionNotFound = errors.New("library: selection_not_found")
	// ErrSelectionConflict names a selection whose review revision, phase or
	// state no longer matches the caller's expectation.
	ErrSelectionConflict = errors.New("library: selection_conflict")
	// ErrSelectionTooLarge refuses membership over the stored cap.
	ErrSelectionTooLarge = errors.New("library: selection_too_large")
	// ErrActionUnavailable refuses an operation with no wired adapter in
	// this build. It changes nothing and credits no effect.
	ErrActionUnavailable = errors.New("library: action_unavailable")
)

const (
	maxSelectionItems   = 100000
	maxExplicitItems    = 500
	previewPageSize     = 50
	receiptPageSize     = 500
	selectionMaxRestage = 3
)

// SelectionOperation is the closed browse action registry.
type SelectionOperation string

const (
	SelectionMonitor             SelectionOperation = "monitor"
	SelectionProfile             SelectionOperation = "profile"
	SelectionMinimumAvailability SelectionOperation = "minimum_availability"
	SelectionTags                SelectionOperation = "tags"
	SelectionRefresh             SelectionOperation = "refresh"
	SelectionSearch              SelectionOperation = "search"
	SelectionRename              SelectionOperation = "rename"
	SelectionRemoveMembership    SelectionOperation = "remove_membership"
)

// SelectionMemberRef addresses one stored membership item.
type SelectionMemberRef struct {
	TitleID TitleID `json:"titleId"`
	SlotID  SlotID  `json:"slotId"`
}

// SelectionRange bounds a cursor walk inside one filtered order.
type SelectionRange struct {
	Query            *BrowseQuery `json:"query,omitempty"`
	FirstCursor      string       `json:"firstCursor,omitempty"`
	LastCursor       string       `json:"lastCursor,omitempty"`
	ExpectedRevision int64        `json:"expectedRevision"`
}

// SelectionRequest asks for one resolved preview. Exactly one membership
// arm (Explicit, Query or Range) must be present.
type SelectionRequest struct {
	RequestID           string               `json:"requestId"`
	Operation           SelectionOperation   `json:"operation"`
	Monitored           *bool                `json:"monitored,omitempty"`
	ProfileName         *string              `json:"profileName,omitempty"`
	MinimumAvailability *string              `json:"minimumAvailability,omitempty"`
	TagNames            []string             `json:"tagNames,omitempty"`
	Explicit            []SelectionMemberRef `json:"explicit,omitempty"`
	Query               *BrowseQuery         `json:"query,omitempty"`
	Exclusions          []SelectionMemberRef `json:"exclusions,omitempty"`
	Range               *SelectionRange      `json:"range,omitempty"`
}

// SelectionExecute activates one reviewed selection. The payload fields
// repeat the preview operation; PayloadDigest binds them to the review.
type SelectionExecute struct {
	SelectionID         int64              `json:"selectionId"`
	ExpectedRevision    int64              `json:"expectedRevision"`
	RequestID           string             `json:"requestId"`
	PayloadDigest       string             `json:"payloadDigest"`
	Operation           SelectionOperation `json:"operation"`
	Monitored           *bool              `json:"monitored,omitempty"`
	ProfileName         *string            `json:"profileName,omitempty"`
	MinimumAvailability *string            `json:"minimumAvailability,omitempty"`
	TagNames            []string           `json:"tagNames,omitempty"`
}

// SelectionItem is one reviewed stored item.
type SelectionItem struct {
	Ordinal int64   `json:"ordinal"`
	TitleID TitleID `json:"titleId"`
	SlotID  SlotID  `json:"slotId"`
}

// SelectionPreview is the reviewed membership, first page bounded at 50.
type SelectionPreview struct {
	SelectionID       int64              `json:"selectionId"`
	Revision          int64              `json:"revision"`
	Operation         SelectionOperation `json:"operation"`
	PayloadDigest     string             `json:"payloadDigest"`
	ResolvedCount     int64              `json:"resolvedCount"`
	Items             []SelectionItem    `json:"items"`
	NextPreviewCursor *string            `json:"nextPreviewCursor,omitempty"`
	ExpiresAt         string             `json:"expiresAt"`
}

// SelectionReceiptItem is one executed item outcome.
type SelectionReceiptItem struct {
	Ordinal int64   `json:"ordinal"`
	TitleID TitleID `json:"titleId"`
	SlotID  SlotID  `json:"slotId"`
	Outcome string  `json:"outcome"`
	Reason  *string `json:"reason,omitempty"`
}

// SelectionReceipt is the bounded execution receipt.
type SelectionReceipt struct {
	OperationID       int64                  `json:"operationId"`
	SelectionID       int64                  `json:"selectionId"`
	Revision          int64                  `json:"revision"`
	State             string                 `json:"state"`
	ReviewedCount     int64                  `json:"reviewedCount"`
	AppliedCount      int64                  `json:"appliedCount"`
	ConflictCount     int64                  `json:"conflictCount"`
	DeniedCount       int64                  `json:"deniedCount"`
	PendingCount      int64                  `json:"pendingCount"`
	Items             []SelectionReceiptItem `json:"items"`
	NextReceiptCursor *string                `json:"nextReceiptCursor,omitempty"`
}

// SelectionPreviewPageRequest continues a preview by stored ordinal.
type SelectionPreviewPageRequest struct {
	SelectionID      int64
	ExpectedRevision int64
	Cursor           string
}

// SelectionReceiptPageRequest continues a receipt by stored ordinal. The
// revision and cursor appear together or both are absent (first read).
type SelectionReceiptPageRequest struct {
	SelectionID      int64
	ExpectedRevision *int64
	Cursor           *string
}

type selectionCursor struct {
	V           int                `json:"v"`
	SelectionID int64              `json:"selectionId"`
	Revision    int64              `json:"revision"`
	Phase       string             `json:"phase"`
	Ordinal     int64              `json:"ordinal"`
	Operation   SelectionOperation `json:"operation"`
	Digest      string             `json:"digest"`
	ExpiresAt   string             `json:"expiresAt,omitempty"`
}

func encodeSelectionCursor(c selectionCursor) string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeSelectionCursor(token, phase string, selectionID int64) (selectionCursor, error) {
	if token == "" || len(token) > 8192 {
		return selectionCursor{}, errCursorInvalid
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return selectionCursor{}, errCursorInvalid
	}
	var c selectionCursor
	if err := json.Unmarshal(raw, &c); err != nil || c.V != 1 || c.Phase != phase || c.SelectionID != selectionID || c.Revision <= 0 || c.Ordinal < -1 {
		return selectionCursor{}, errCursorInvalid
	}
	return c, nil
}

func validateSelectionPayload(op SelectionOperation, monitored *bool, profile string, hasProfile bool, minAvail *string, tags []string) error {
	switch op {
	case SelectionMonitor:
		if monitored == nil {
			return invalid("monitored", "monitor operation requires the monitored value")
		}
	case SelectionProfile:
		if !hasProfile || profile == "" {
			return invalid("profile_name", "profile operation requires a profile name")
		}
	case SelectionMinimumAvailability:
		if minAvail == nil {
			return invalid("minimum_availability", "minimum_availability operation requires a value")
		}
		switch *minAvail {
		case "announced", "in_cinemas", "released":
		default:
			return invalid("minimum_availability", "must be announced, in_cinemas or released")
		}
	case SelectionTags:
		if len(tags) == 0 {
			return invalid("tag_names", "tags operation requires at least one tag name")
		}
		for _, name := range tags {
			if err := checkLabel("tag_name", name); err != nil {
				return err
			}
		}
	case SelectionRefresh, SelectionSearch, SelectionRename, SelectionRemoveMembership:
	default:
		return invalid("operation", "unknown selection operation")
	}
	return nil
}

func selectionDigest(op SelectionOperation, monitored *bool, profile *string, minAvail *string, tags []string, members []SelectionMemberRef) string {
	pairs := make([][2]int64, len(members))
	for i, m := range members {
		pairs[i] = [2]int64{int64(m.TitleID), int64(m.SlotID)}
	}
	body, _ := json.Marshal(struct {
		Operation           SelectionOperation `json:"operation"`
		Monitored           *bool              `json:"monitored,omitempty"`
		ProfileName         *string            `json:"profileName,omitempty"`
		MinimumAvailability *string            `json:"minimumAvailability,omitempty"`
		TagNames            []string           `json:"tagNames,omitempty"`
		Members             [][2]int64         `json:"members"`
	}{op, monitored, profile, minAvail, tags, pairs})
	return hex.EncodeToString(sha256Sum(body))
}

func sha256Sum(b []byte) []byte {
	sum := sha256.Sum256(b)
	return sum[:]
}

func dedupeMembers(in []SelectionMemberRef) ([]SelectionMemberRef, error) {
	seen := make(map[SelectionMemberRef]bool, len(in))
	out := make([]SelectionMemberRef, 0, len(in))
	for _, m := range in {
		if m.TitleID <= 0 || m.SlotID <= 0 {
			return nil, invalid("items", "title and slot ids must be positive")
		}
		if seen[m] {
			continue
		}
		seen[m] = true
		out = append(out, m)
	}
	return out, nil
}

// walkBrowse resolves one filtered order through the canonical Browse pages.
// A collection revision change mid-walk restages the resolution; after three
// restages the preview refuses and persists nothing.
func (l *Library) walkBrowse(ctx context.Context, query BrowseQuery, exclusions []SelectionMemberRef, rangeEnd *string, expectedRevision int64) ([]SelectionMemberRef, int64, error) {
	excluded := make(map[SelectionMemberRef]bool, len(exclusions))
	for _, m := range exclusions {
		excluded[m] = true
	}
	// A range end cursor names the last in-range row; a 500-row page can
	// overshoot it, so the walk also stops when that row is emitted.
	var rangeEndID TitleID
	if rangeEnd != nil && *rangeEnd != "" {
		decoded, err := BrowseCursorFromToken(*rangeEnd).decode()
		if err != nil {
			return nil, 0, err
		}
		rangeEndID = TitleID(decoded.ID)
	}
	for attempt := 0; attempt <= selectionMaxRestage; attempt++ {
		members := []SelectionMemberRef{}
		var revision int64 = -1
		after := query.After
		restage := false
		for {
			pageQuery := query
			pageQuery.Limit = 500
			pageQuery.After = after
			page, err := l.Browse(ctx, pageQuery)
			if err != nil {
				return nil, 0, err
			}
			if revision < 0 {
				revision = page.CollectionRevision
				if expectedRevision > 0 && revision != expectedRevision {
					return nil, 0, fmt.Errorf("%w: collection is at revision %d", ErrRevisionConflict, revision)
				}
			} else if page.CollectionRevision != revision {
				restage = true
				break
			}
			reached := false
			for _, item := range page.Items {
				ref := SelectionMemberRef{TitleID: item.ID, SlotID: item.SlotID}
				if !excluded[ref] {
					members = append(members, ref)
				}
				if len(members) > maxSelectionItems {
					return nil, 0, fmt.Errorf("%w: selection exceeds %d items", ErrSelectionTooLarge, maxSelectionItems)
				}
				if rangeEndID > 0 && item.ID == rangeEndID {
					reached = true
					break
				}
			}
			if reached {
				break
			}
			if page.Next == nil {
				if rangeEnd != nil && *rangeEnd != "" {
					return nil, 0, errCursorInvalid
				}
				break
			}
			next := page.Next.Token()
			if rangeEnd != nil && *rangeEnd != "" && next == *rangeEnd {
				break
			}
			after = page.Next
		}
		if !restage {
			return members, revision, nil
		}
	}
	return nil, 0, fmt.Errorf("%w: collection kept changing during resolution", ErrRevisionConflict)
}

func (l *Library) resolveMembers(ctx context.Context, req SelectionRequest) ([]SelectionMemberRef, LibraryID, error) {
	arms := 0
	if len(req.Explicit) > 0 {
		arms++
	}
	if req.Query != nil {
		arms++
	}
	if req.Range != nil {
		arms++
	}
	if arms != 1 {
		return nil, 0, invalid("membership", "exactly one of explicit, query or range is required")
	}
	if len(req.Exclusions) > 0 && req.Query == nil && req.Range == nil {
		return nil, 0, invalid("exclusions", "exclusions require a query or range membership")
	}
	switch {
	case len(req.Explicit) > 0:
		if len(req.Explicit) > maxExplicitItems {
			return nil, 0, invalid("explicit", "must have at most 500 entries")
		}
		members, err := dedupeMembers(req.Explicit)
		return members, 0, err
	case req.Query != nil:
		members, _, err := l.walkBrowse(ctx, *req.Query, req.Exclusions, nil, 0)
		return members, req.Query.LibraryID, err
	default:
		if req.Range.Query == nil {
			return nil, 0, invalid("range.query", "range membership requires a query")
		}
		if req.Range.ExpectedRevision <= 0 {
			return nil, 0, invalid("range.expected_revision", "must be positive")
		}
		if len(req.Range.FirstCursor) > 8192 || len(req.Range.LastCursor) > 8192 {
			return nil, 0, errCursorInvalid
		}
		query := *req.Range.Query
		if req.Range.FirstCursor != "" {
			query.After = BrowseCursorFromToken(req.Range.FirstCursor)
		}
		members, _, err := l.walkBrowse(ctx, query, req.Exclusions, &req.Range.LastCursor, req.Range.ExpectedRevision)
		return members, req.Range.Query.LibraryID, err
	}
}

// PreviewSelection resolves and persists one reviewed membership.
func (l *Library) PreviewSelection(ctx context.Context, req SelectionRequest) (SelectionPreview, error) {
	if err := checkRequestID(req.RequestID); err != nil {
		return SelectionPreview{}, err
	}
	profile := ""
	if req.ProfileName != nil {
		profile = *req.ProfileName
	}
	if err := validateSelectionPayload(req.Operation, req.Monitored, profile, req.ProfileName != nil, req.MinimumAvailability, req.TagNames); err != nil {
		return SelectionPreview{}, err
	}
	members, libraryID, err := l.resolveMembers(ctx, req)
	if err != nil {
		return SelectionPreview{}, err
	}
	digest := selectionDigest(req.Operation, req.Monitored, req.ProfileName, req.MinimumAvailability, req.TagNames, members)
	expiresAt := time.Now().UTC().Add(15 * time.Minute).Format(time.RFC3339)
	var preview SelectionPreview
	err = l.db.Write(ctx, func(tx *sql.Tx) error {
		if err := l.authorize(ctx, tx); err != nil {
			return err
		}
		var selectionID int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) + 1 FROM library_selection`).Scan(&selectionID); err != nil {
			return err
		}
		// An explicit arm names its members; storage FKs refuse a slot of a
		// different title, and this read turns that into the declared
		// not-found before any row exists.
		if len(req.Explicit) > 0 {
			for _, m := range members {
				var one int
				err := tx.QueryRowContext(ctx, `SELECT 1 FROM slot s JOIN title t ON t.id = s.title_id WHERE s.id = ? AND t.id = ?`, int64(m.SlotID), int64(m.TitleID)).Scan(&one)
				if err != nil {
					return notFound(err, fmt.Sprintf("slot %d of title %d", int64(m.SlotID), int64(m.TitleID)))
				}
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO library_selection (id, revision, mode, state) VALUES (?, 1, 'browse', 'inactive')`, selectionID); err != nil {
			return err
		}
		for i, m := range members {
			var lib any
			if libraryID > 0 {
				lib = int64(libraryID)
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO library_selection_item (selection_id, selection_revision, ordinal, title_id, slot_id, library_id) VALUES (?, 1, ?, ?, ?, ?)`,
				selectionID, i, int64(m.TitleID), int64(m.SlotID), lib); err != nil {
				return err
			}
		}
		preview = SelectionPreview{
			SelectionID: selectionID, Revision: 1, Operation: req.Operation,
			PayloadDigest: digest, ResolvedCount: int64(len(members)), ExpiresAt: expiresAt,
		}
		for i, m := range members {
			if i >= previewPageSize {
				break
			}
			preview.Items = append(preview.Items, SelectionItem{Ordinal: int64(i), TitleID: m.TitleID, SlotID: m.SlotID})
		}
		if len(members) > previewPageSize {
			cursor := encodeSelectionCursor(selectionCursor{
				V: 1, SelectionID: selectionID, Revision: 1, Phase: "preview",
				Ordinal: previewPageSize - 1, Operation: req.Operation, Digest: digest, ExpiresAt: expiresAt,
			})
			preview.NextPreviewCursor = &cursor
		}
		return nil
	})
	if err != nil {
		return SelectionPreview{}, err
	}
	if preview.Items == nil {
		preview.Items = []SelectionItem{}
	}
	return preview, nil
}

type storedSelectionItem struct {
	ref       SelectionMemberRef
	libraryID *int64
}

func loadSelectionItems(ctx context.Context, tx *sql.Tx, selectionID, revision int64) ([]storedSelectionItem, error) {
	rows, err := tx.QueryContext(ctx, `SELECT ordinal, title_id, slot_id, library_id FROM library_selection_item
		WHERE selection_id = ? AND selection_revision = ? ORDER BY ordinal`, selectionID, revision)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var items []storedSelectionItem
	for rows.Next() {
		var ordinal, titleID, slotID int64
		var lib sql.NullInt64
		if err := rows.Scan(&ordinal, &titleID, &slotID, &lib); err != nil {
			return nil, err
		}
		item := storedSelectionItem{ref: SelectionMemberRef{TitleID: TitleID(titleID), SlotID: SlotID(slotID)}}
		if lib.Valid {
			v := lib.Int64
			item.libraryID = &v
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func loadSelection(ctx context.Context, tx *sql.Tx, selectionID, revision int64) (string, error) {
	var mode, state string
	if err := tx.QueryRowContext(ctx, `SELECT mode, state FROM library_selection WHERE id = ? AND revision = ?`, selectionID, revision).Scan(&mode, &state); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", ErrSelectionNotFound
		}
		return "", err
	}
	if mode != "browse" {
		return "", ErrSelectionConflict
	}
	return state, nil
}

func receiptPage(items []storedSelectionItem, applied int64, selectionID, revision, afterOrdinal int64, cursorOf func(lastOrdinal int64) string) SelectionReceipt {
	out := SelectionReceipt{
		OperationID: selectionID, SelectionID: selectionID, Revision: revision, State: "complete",
		ReviewedCount: int64(len(items)), AppliedCount: applied,
	}
	shown := 0
	for i, item := range items {
		if int64(i) <= afterOrdinal {
			continue
		}
		if shown >= receiptPageSize {
			cursor := cursorOf(int64(shown-1) + afterOrdinal)
			out.NextReceiptCursor = &cursor
			break
		}
		out.Items = append(out.Items, SelectionReceiptItem{
			Ordinal: int64(i), TitleID: item.ref.TitleID, SlotID: item.ref.SlotID, Outcome: "success",
		})
		shown++
	}
	if out.Items == nil {
		out.Items = []SelectionReceiptItem{}
	}
	return out
}

// ExecuteSelection activates the stored reviewed membership. Policy
// operations validate every item before the first mutation, then apply
// through the canonical version writer in the same transaction; a refusal
// anywhere leaves every slot unchanged and the selection inactive.
func (l *Library) ExecuteSelection(ctx context.Context, exec SelectionExecute) (SelectionReceipt, error) {
	if err := checkRequestID(exec.RequestID); err != nil {
		return SelectionReceipt{}, err
	}
	if exec.SelectionID <= 0 || exec.ExpectedRevision <= 0 {
		return SelectionReceipt{}, invalid("selection", "selection id and expected revision must be positive")
	}
	if digestBytes, err := hex.DecodeString(exec.PayloadDigest); err != nil || len(digestBytes) != 32 || hex.EncodeToString(digestBytes) != exec.PayloadDigest {
		return SelectionReceipt{}, invalid("payload_digest", "must be lowercase 64 hex")
	}
	profile := ""
	if exec.ProfileName != nil {
		profile = *exec.ProfileName
	}
	if err := validateSelectionPayload(exec.Operation, exec.Monitored, profile, exec.ProfileName != nil, exec.MinimumAvailability, exec.TagNames); err != nil {
		return SelectionReceipt{}, err
	}
	switch exec.Operation {
	case SelectionMonitor, SelectionProfile, SelectionRemoveMembership:
	default:
		return SelectionReceipt{}, fmt.Errorf("%w: %s", ErrActionUnavailable, exec.Operation)
	}
	var receipt SelectionReceipt
	err := l.db.Write(ctx, func(tx *sql.Tx) error {
		if err := l.authorize(ctx, tx); err != nil {
			return err
		}
		state, err := loadSelection(ctx, tx, exec.SelectionID, exec.ExpectedRevision)
		if err != nil {
			return err
		}
		items, err := loadSelectionItems(ctx, tx, exec.SelectionID, exec.ExpectedRevision)
		if err != nil {
			return err
		}
		members := make([]SelectionMemberRef, len(items))
		for i, item := range items {
			members[i] = item.ref
		}
		want := selectionDigest(exec.Operation, exec.Monitored, exec.ProfileName, exec.MinimumAvailability, exec.TagNames, members)
		if want != exec.PayloadDigest {
			return fmt.Errorf("%w: payload does not match the reviewed selection", ErrRequestConflict)
		}
		if state == "active" {
			// Idempotent replay: the reviewed effects already committed.
			receipt = receiptPage(items, int64(len(items)), exec.SelectionID, exec.ExpectedRevision, -1, func(last int64) string {
				return encodeSelectionCursor(selectionCursor{V: 1, SelectionID: exec.SelectionID, Revision: exec.ExpectedRevision, Phase: "receipt", Ordinal: last, Operation: exec.Operation, Digest: exec.PayloadDigest})
			})
			return nil
		}
		if state != "inactive" {
			return ErrSelectionConflict
		}
		var applied int64
		switch exec.Operation {
		case SelectionMonitor, SelectionProfile:
			for _, item := range items {
				r, err := loadSlotPolicy(ctx, tx, item.ref.SlotID)
				if err != nil {
					return err
				}
				patch := VersionPatch{Monitored: exec.Monitored, ProfileName: exec.ProfileName}
				if err := retirementGuard(r.policy, patch); err != nil {
					return err
				}
				if err := validatePatchFields(ctx, tx, r, patch, true); err != nil {
					return err
				}
			}
			for _, item := range items {
				r, err := loadSlotPolicy(ctx, tx, item.ref.SlotID)
				if err != nil {
					return err
				}
				derived := sha256Sum([]byte(exec.RequestID + ":" + fmt.Sprint(int64(item.ref.SlotID))))
				_, _, noop, err := l.patchVersionTx(ctx, tx, item.ref.SlotID, VersionPatch{
					RequestID: hex.EncodeToString(derived)[:32], ExpectedRevision: r.policy.Revision,
					Monitored: exec.Monitored, ProfileName: exec.ProfileName,
				}, true)
				if err != nil {
					return err
				}
				if !noop {
					applied++
				}
			}
		case SelectionRemoveMembership:
			for _, item := range items {
				if item.libraryID == nil {
					return fmt.Errorf("%w: remove_membership requires a library-scoped preview", ErrActionUnavailable)
				}
				res, err := tx.ExecContext(ctx, `DELETE FROM library_title WHERE library_id = ? AND title_id = ?`, *item.libraryID, int64(item.ref.TitleID))
				if err := needRow(res, err, fmt.Sprintf("membership of title %d in library %d", int64(item.ref.TitleID), *item.libraryID)); err != nil {
					return err
				}
				applied++
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE library_selection SET state = 'active' WHERE id = ? AND revision = ?`,
			exec.SelectionID, exec.ExpectedRevision); err != nil {
			return err
		}
		receipt = receiptPage(items, applied, exec.SelectionID, exec.ExpectedRevision, -1, func(last int64) string {
			return encodeSelectionCursor(selectionCursor{V: 1, SelectionID: exec.SelectionID, Revision: exec.ExpectedRevision, Phase: "receipt", Ordinal: last, Operation: exec.Operation, Digest: exec.PayloadDigest})
		})
		return nil
	})
	if err != nil {
		return SelectionReceipt{}, err
	}
	return receipt, nil
}

func (l *Library) selectionPage(ctx context.Context, selectionID, revision, afterOrdinal int64, pageSize int) ([]SelectionItem, int64, error) {
	var items []SelectionItem
	var total int64
	err := l.db.Read(ctx, func(tx *sql.Tx) error {
		if _, err := loadSelection(ctx, tx, selectionID, revision); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM library_selection_item WHERE selection_id = ? AND selection_revision = ?`, selectionID, revision).Scan(&total); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT ordinal, title_id, slot_id FROM library_selection_item
			WHERE selection_id = ? AND selection_revision = ? AND ordinal > ? ORDER BY ordinal LIMIT ?`,
			selectionID, revision, afterOrdinal, pageSize+1)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var item SelectionItem
			if err := rows.Scan(&item.Ordinal, &item.TitleID, &item.SlotID); err != nil {
				return err
			}
			items = append(items, item)
		}
		return rows.Err()
	})
	return items, total, err
}

// SelectionPreviewPage reads the next stored preview page. Repeated reads
// create nothing and live rows never change the stored membership.
func (l *Library) SelectionPreviewPage(ctx context.Context, req SelectionPreviewPageRequest) (SelectionPreview, error) {
	cursor, err := decodeSelectionCursor(req.Cursor, "preview", req.SelectionID)
	if err != nil {
		return SelectionPreview{}, err
	}
	if cursor.Revision != req.ExpectedRevision {
		return SelectionPreview{}, ErrSelectionConflict
	}
	rows, total, err := l.selectionPage(ctx, req.SelectionID, req.ExpectedRevision, cursor.Ordinal, previewPageSize)
	if err != nil {
		return SelectionPreview{}, err
	}
	if cursor.Ordinal >= total && total > 0 {
		return SelectionPreview{}, errCursorInvalid
	}
	out := SelectionPreview{
		SelectionID: req.SelectionID, Revision: req.ExpectedRevision, Operation: cursor.Operation,
		PayloadDigest: cursor.Digest, ResolvedCount: total, ExpiresAt: cursor.ExpiresAt,
		Items: []SelectionItem{},
	}
	for i, item := range rows {
		if i >= previewPageSize {
			next := encodeSelectionCursor(selectionCursor{
				V: 1, SelectionID: req.SelectionID, Revision: req.ExpectedRevision, Phase: "preview",
				Ordinal: rows[previewPageSize-1].Ordinal, Operation: cursor.Operation, Digest: cursor.Digest, ExpiresAt: cursor.ExpiresAt,
			})
			out.NextPreviewCursor = &next
			break
		}
		out.Items = append(out.Items, item)
	}
	return out, nil
}

// SelectionReceiptPage reads the stored receipt. A cursor at or past the
// terminal ordinal is invalid; page sizes are 500 with an absent terminal
// cursor.
func (l *Library) SelectionReceiptPage(ctx context.Context, req SelectionReceiptPageRequest) (SelectionReceipt, error) {
	if (req.Cursor == nil) != (req.ExpectedRevision == nil) {
		return SelectionReceipt{}, invalid("cursor", "expectedRevision and cursor appear together or both are absent")
	}
	var afterOrdinal int64 = -1
	var revision int64
	var cursor selectionCursor
	if req.Cursor != nil {
		decoded, err := decodeSelectionCursor(*req.Cursor, "receipt", req.SelectionID)
		if err != nil {
			return SelectionReceipt{}, err
		}
		cursor = decoded
		afterOrdinal = decoded.Ordinal
		revision = *req.ExpectedRevision
		if cursor.Revision != revision {
			return SelectionReceipt{}, ErrSelectionConflict
		}
	} else {
		// First receipt read: the stored revision is the selection's own.
		var storedRevision int64
		err := l.db.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT revision FROM library_selection WHERE id = ? AND mode = 'browse'`, req.SelectionID).Scan(&storedRevision)
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return SelectionReceipt{}, ErrSelectionNotFound
			}
			return SelectionReceipt{}, err
		}
		revision = storedRevision
	}
	var items []storedSelectionItem
	var state string
	err := l.db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		state, err = loadSelection(ctx, tx, req.SelectionID, revision)
		if err != nil {
			return err
		}
		items, err = loadSelectionItems(ctx, tx, req.SelectionID, revision)
		return err
	})
	if err != nil {
		return SelectionReceipt{}, err
	}
	if state != "active" {
		return SelectionReceipt{}, ErrSelectionConflict
	}
	if afterOrdinal >= int64(len(items)) && len(items) > 0 {
		return SelectionReceipt{}, errCursorInvalid
	}
	receipt := receiptPage(items, int64(len(items)), req.SelectionID, revision, afterOrdinal, func(last int64) string {
		return encodeSelectionCursor(selectionCursor{V: 1, SelectionID: req.SelectionID, Revision: revision, Phase: "receipt", Ordinal: last, Operation: cursor.Operation, Digest: cursor.Digest})
	})
	return receipt, nil
}
