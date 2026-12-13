package library

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// Protection is the complete active-need / exact-keep consequence boundary
// over migration 30. EvaluateProtection is the sole SQL-only evaluator:
// a removal that would lose a previously satisfied active need, or an
// exact-kept artifact, blocks unless an exact LossGrant authorizes that
// precise loss. Unknown coverage blocks (never allows) and overbound
// scopes fail closed — never allow-by-truncation. Nothing here touches
// media; bin-first physical removal stays with the effect owners.
const (
	needCreateOperation  = "need_create"
	needUpdateOperation  = "need_update"
	keepCreateOperation  = "keep_create"
	keepUpdateOperation  = "keep_update"
	lossGrantOperation   = "loss_authorize"
	maxProtectionMembers = 500
)

var lossNamespaces = map[string]bool{
	"library.movie_action": true, "library.bulk_operation": true,
	"fileplace.file_operation": true, "grab.grabbing": true, "client.removal": true,
}

// Need is one active standing predicate of a slot (contract §Protection).
type Need struct {
	ID                int64    `json:"id"`
	Revision          int64    `json:"revision"`
	SlotID            SlotID   `json:"slotId"`
	TitleID           TitleID  `json:"titleId"`
	TargetSetID       int64    `json:"targetSetId"`
	TargetSetRevision int64    `json:"targetSetRevision"`
	State             string   `json:"state"`
	QualityPolicyID   int64    `json:"qualityPolicyId"`
	QualityRevision   int64    `json:"qualityRevision"`
	Edition           Edition  `json:"edition"`
	AudioLanguages    []string `json:"audioLanguages"`
	SubtitleLanguages []string `json:"subtitleLanguages"`
	SourceKind        string   `json:"sourceKind"`
	SourceReference   string   `json:"sourceReference"`
	SourceRevision    int64    `json:"sourceRevision"`
}

// NeedCreate adds one need; the server allocates id/revision 1.
type NeedCreate struct {
	RequestID         string   `json:"requestId"`
	SlotID            SlotID   `json:"slotId"`
	TargetSetID       int64    `json:"targetSetId"`
	TargetSetRevision int64    `json:"targetSetRevision"`
	QualityPolicyID   int64    `json:"qualityPolicyId"`
	QualityRevision   int64    `json:"qualityRevision"`
	Edition           *Edition `json:"edition,omitempty"`
	AudioLanguages    []string `json:"audioLanguages,omitempty"`
	SubtitleLanguages []string `json:"subtitleLanguages,omitempty"`
	SourceKind        string   `json:"sourceKind"`
	SourceReference   string   `json:"sourceReference"`
	SourceRevision    int64    `json:"sourceRevision"`
}

// NeedUpdate CAS-changes mutable need fields. Nil pointers keep the stored
// value; a non-nil empty language slice clears that constraint. Target
// set and source identity are immutable scope facts.
type NeedUpdate struct {
	RequestID         string   `json:"requestId"`
	ExpectedRevision  int64    `json:"expectedRevision"`
	State             *string  `json:"state,omitempty"`
	QualityPolicyID   *int64   `json:"qualityPolicyId,omitempty"`
	QualityRevision   *int64   `json:"qualityRevision,omitempty"`
	Edition           *Edition `json:"edition,omitempty"`
	AudioLanguages    []string `json:"audioLanguages,omitempty"`
	SubtitleLanguages []string `json:"subtitleLanguages,omitempty"`
}

// ExactKeep pins one exact artifact identity of one file.
type ExactKeep struct {
	ID                     int64  `json:"id"`
	Revision               int64  `json:"revision"`
	FileID                 int64  `json:"fileId"`
	ArtifactIdentityDigest string `json:"artifactIdentityDigest"`
	State                  string `json:"state"`
	OwnerAuthorityRef      int64  `json:"ownerAuthorityRef"`
}

// KeepCreate adds one exact keep; the server allocates id/revision 1.
type KeepCreate struct {
	RequestID              string `json:"requestId"`
	FileID                 int64  `json:"fileId"`
	ArtifactIdentityDigest string `json:"artifactIdentityDigest"`
	OwnerAuthorityRef      int64  `json:"ownerAuthorityRef"`
}

// KeepUpdate CAS-changes keep state (release/reactivate).
type KeepUpdate struct {
	RequestID        string  `json:"requestId"`
	ExpectedRevision int64   `json:"expectedRevision"`
	State            *string `json:"state,omitempty"`
}

// LossGrant authorizes one exact operation's precise protected loss.
type LossGrant struct {
	ID                 int64   `json:"id"`
	Revision           int64   `json:"revision"`
	ExecutionRef       *int64  `json:"executionRef,omitempty"`
	OperationNamespace string  `json:"operationNamespace"`
	OperationID        int64   `json:"operationId"`
	NeedIDs            []int64 `json:"needIds"`
	KeepIDs            []int64 `json:"keepIds"`
	ArtifactIDs        []int64 `json:"artifactIds"`
	ProtectedSetDigest string  `json:"protectedSetDigest"`
	ConsequenceDigest  string  `json:"consequenceDigest"`
	Consumed           bool    `json:"consumed"`
}

// LossGrantCreate binds an exact prepared/accepted operation to the
// precise needs, keeps and artifacts whose loss it authorizes.
type LossGrantCreate struct {
	RequestID          string  `json:"requestId"`
	OperationNamespace string  `json:"operationNamespace"`
	OperationID        int64   `json:"operationId"`
	NeedIDs            []int64 `json:"needIds,omitempty"`
	KeepIDs            []int64 `json:"keepIds,omitempty"`
	ArtifactIDs        []int64 `json:"artifactIds"`
}

// ProtectionInput is one proposed removal evaluated against current needs.
type ProtectionInput struct {
	OperationID               int64   `json:"operationId"`
	OperationNamespace        string  `json:"operationNamespace,omitempty"`
	AcceptedTargetSetID       int64   `json:"acceptedTargetSetId,omitempty"`
	AcceptedTargetSetRevision int64   `json:"acceptedTargetSetRevision,omitempty"`
	RemovedArtifacts          []int64 `json:"removedArtifacts,omitempty"`
	CandidateReceiptIDs       []int64 `json:"candidateReceiptIds,omitempty"`
	LossGrantID               *int64  `json:"lossGrantId,omitempty"`
}

// ProtectionResult is the complete evaluated consequence. Lists are
// non-nil and sorted; an unknown decision never authorizes the removal.
type ProtectionResult struct {
	Decision        string   `json:"decision"` // allow|block|unknown
	Revision        int64    `json:"revision"`
	LostNeeds       []int64  `json:"lostNeeds"`
	KeptArtifacts   []int64  `json:"keptArtifacts"`
	RemainingWanted int64    `json:"remainingWanted"`
	Reason          []string `json:"reason"`
}

func protectionReplay[T any](ctx context.Context, tx *sql.Tx, inst, op, requestID, digest string) (T, bool, error) {
	var zero T
	var stored, body string
	err := tx.QueryRowContext(ctx, `SELECT payload_digest, COALESCE(result_body, '')
		FROM library_movie_action WHERE installation_id = ? AND operation_kind = ? AND request_id = ?`,
		inst, op, requestID).Scan(&stored, &body)
	if errors.Is(err, sql.ErrNoRows) {
		return zero, false, nil
	}
	if err != nil {
		return zero, false, err
	}
	if stored != digest {
		return zero, false, fmt.Errorf("%w: request_id was used with a different payload", ErrRequestConflict)
	}
	if body == "" {
		return zero, false, fmt.Errorf("%w: request_id is still pending", ErrRequestConflict)
	}
	var out T
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		return zero, false, err
	}
	return out, true, nil
}

func storeProtectionReplay[T any](ctx context.Context, tx *sql.Tx, inst, op, requestID, digest, resultKind string, slotID, resourceID, rev int64, out T) error {
	body, err := json.Marshal(out)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO library_movie_action
		(installation_id, subject_kind, subject_id, operation_kind, request_id, payload_digest,
		 slot_id, revision, state, result_kind, result_body, result_revision, created_at, updated_at)
		VALUES (?, 'local_bypass', NULL, ?, ?, ?, ?, 1, 'complete', ?, ?, ?, strftime('%s','now'), strftime('%s','now'))
		ON CONFLICT (installation_id, operation_kind, request_id) DO NOTHING`,
		inst, op, requestID, digest, slotID, resultKind, string(body), rev)
	return err
}

func (n NeedCreate) validate() error {
	if err := checkRequestID(n.RequestID); err != nil {
		return err
	}
	if n.SlotID <= 0 || n.TargetSetID <= 0 || n.TargetSetRevision <= 0 ||
		n.QualityPolicyID <= 0 || n.QualityRevision <= 0 || n.SourceRevision <= 0 {
		return invalid("need", "slot, target set, quality policy and source revision must be positive")
	}
	switch n.SourceKind {
	case "owner", "standing_interest", "accepted_request":
	default:
		return invalid("source_kind", "must be owner, standing_interest or accepted_request")
	}
	if err := checkSourceToken("source_reference", n.SourceReference); err != nil {
		return err
	}
	if n.Edition != nil {
		if err := n.Edition.validate(); err != nil {
			return err
		}
	}
	return checkLangs(n.AudioLanguages, n.SubtitleLanguages)
}

func checkLangs(audio, subtitle []string) error {
	for name, list := range map[string][]string{"audio_languages": audio, "subtitle_languages": subtitle} {
		if len(list) > 32 {
			return invalid(name, "at most 32 languages")
		}
		seen := map[string]bool{}
		for _, l := range list {
			if len(l) == 0 || len(l) > 64 || seen[l] {
				return invalid(name, "languages must be unique, 1..64 bytes")
			}
			seen[l] = true
		}
	}
	return nil
}

func checkSourceToken(field, s string) error {
	if len(s) < 1 || len(s) > 128 {
		return invalid(field, "must be 1..128 bytes")
	}
	for _, r := range s {
		if (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '.' && r != '_' && r != ':' && r != '-' {
			return invalid(field, "must be a token")
		}
	}
	return nil
}

func checkDigest(field, s string) error {
	if len(s) != 64 {
		return invalid(field, "must be 64 lowercase hex characters")
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return invalid(field, "must be 64 lowercase hex characters")
		}
	}
	return nil
}

func bumpProtectionRevision(ctx context.Context, tx *sql.Tx, slotID SlotID, column string) error {
	res, err := tx.ExecContext(ctx, `UPDATE version_policy SET `+column+` = `+column+`+1 WHERE slot_id = ?`, int64(slotID))
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		if err != nil {
			return err
		}
		return fmt.Errorf("%w: version policy of slot %d", ErrNotFound, int64(slotID))
	}
	return nil
}

// CreateNeed inserts one active need at revision 1 and bumps the slot's
// needs_revision in the same transaction — including the first insert
// into an empty set. Replay of the same request returns the original.
func (l *Library) CreateNeed(ctx context.Context, in NeedCreate) (Need, string, error) {
	if err := in.validate(); err != nil {
		return Need{}, "", err
	}
	digest, err := payloadDigest(in)
	if err != nil {
		return Need{}, "", err
	}
	edition := Edition{State: "unknown"}
	if in.Edition != nil {
		edition = *in.Edition
	}
	var out Need
	replayed := false
	err = l.db.Write(ctx, func(tx *sql.Tx) error {
		if err := l.authorize(ctx, tx); err != nil {
			return err
		}
		inst, err := installationID(ctx, tx)
		if err != nil {
			return err
		}
		if prior, found, err := protectionReplay[Need](ctx, tx, inst, needCreateOperation, in.RequestID, digest); err != nil {
			return err
		} else if found {
			out, replayed = prior, true
			return nil
		}
		var titleID int64
		if err := tx.QueryRowContext(ctx, `SELECT title_id FROM slot WHERE id = ?`, int64(in.SlotID)).Scan(&titleID); err != nil {
			return notFound(err, "slot "+strconv.FormatInt(int64(in.SlotID), 10))
		}
		var id int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) + 1 FROM version_need`).Scan(&id); err != nil {
			return err
		}
		var edValue any
		if edition.Value != nil {
			edValue = *edition.Value
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO version_need
			(id, revision, slot_id, title_id, target_set_id, target_set_revision, state,
			 quality_policy_id, quality_revision, edition_state, edition_value,
			 source_kind, source_reference, source_revision)
			VALUES (?, 1, ?, ?, ?, ?, 'active', ?, ?, ?, ?, ?, ?, ?)`,
			id, int64(in.SlotID), titleID, in.TargetSetID, in.TargetSetRevision,
			in.QualityPolicyID, in.QualityRevision, edition.State, edValue,
			in.SourceKind, in.SourceReference, in.SourceRevision); err != nil {
			return err
		}
		if err := insertNeedLanguages(ctx, tx, id, in.AudioLanguages, in.SubtitleLanguages); err != nil {
			return err
		}
		if err := bumpProtectionRevision(ctx, tx, in.SlotID, "needs_revision"); err != nil {
			return err
		}
		out = Need{ID: id, Revision: 1, SlotID: in.SlotID, TitleID: TitleID(titleID),
			TargetSetID: in.TargetSetID, TargetSetRevision: in.TargetSetRevision, State: "active",
			QualityPolicyID: in.QualityPolicyID, QualityRevision: in.QualityRevision, Edition: edition,
			AudioLanguages: nonNil(in.AudioLanguages), SubtitleLanguages: nonNil(in.SubtitleLanguages),
			SourceKind: in.SourceKind, SourceReference: in.SourceReference, SourceRevision: in.SourceRevision}
		return storeProtectionReplay(ctx, tx, inst, needCreateOperation, in.RequestID, digest, "need", int64(in.SlotID), id, 1, out)
	})
	if err != nil {
		return Need{}, "", err
	}
	return out, replayStatus(replayed), nil
}

func insertNeedLanguages(ctx context.Context, tx *sql.Tx, needID int64, audio, subtitle []string) error {
	for i, l := range audio {
		if _, err := tx.ExecContext(ctx, `INSERT INTO version_need_language (need_id, kind, language, ordinal) VALUES (?, 'audio', ?, ?)`, needID, l, i); err != nil {
			return err
		}
	}
	for i, l := range subtitle {
		if _, err := tx.ExecContext(ctx, `INSERT INTO version_need_language (need_id, kind, language, ordinal) VALUES (?, 'subtitle', ?, ?)`, needID, l, i); err != nil {
			return err
		}
	}
	return nil
}

func nonNil(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

// UpdateNeed CAS-changes one need and bumps needs_revision atomically.
func (l *Library) UpdateNeed(ctx context.Context, needID int64, in NeedUpdate) (Need, string, error) {
	if needID <= 0 || in.ExpectedRevision <= 0 {
		return Need{}, "", invalid("need", "id and expected revision must be positive")
	}
	if err := checkRequestID(in.RequestID); err != nil {
		return Need{}, "", err
	}
	if in.State != nil && *in.State != "active" && *in.State != "retired" {
		return Need{}, "", invalid("state", "must be active or retired")
	}
	if in.Edition != nil {
		if err := in.Edition.validate(); err != nil {
			return Need{}, "", err
		}
	}
	if err := checkLangs(in.AudioLanguages, in.SubtitleLanguages); err != nil {
		return Need{}, "", err
	}
	digest, err := payloadDigest(struct {
		ID int64
		NeedUpdate
	}{needID, in})
	if err != nil {
		return Need{}, "", err
	}
	var out Need
	replayed := false
	err = l.db.Write(ctx, func(tx *sql.Tx) error {
		if err := l.authorize(ctx, tx); err != nil {
			return err
		}
		inst, err := installationID(ctx, tx)
		if err != nil {
			return err
		}
		if prior, found, err := protectionReplay[Need](ctx, tx, inst, needUpdateOperation, in.RequestID, digest); err != nil {
			return err
		} else if found {
			out, replayed = prior, true
			return nil
		}
		cur, err := loadNeed(ctx, tx, needID)
		if err != nil {
			return err
		}
		if cur.Revision != in.ExpectedRevision {
			return fmt.Errorf("%w: need %d is at revision %d", ErrRequestConflict, needID, cur.Revision)
		}
		if in.State != nil {
			cur.State = *in.State
		}
		if in.QualityPolicyID != nil {
			cur.QualityPolicyID = *in.QualityPolicyID
		}
		if in.QualityRevision != nil {
			cur.QualityRevision = *in.QualityRevision
		}
		if in.Edition != nil {
			cur.Edition = *in.Edition
		}
		if in.AudioLanguages != nil {
			cur.AudioLanguages = in.AudioLanguages
		}
		if in.SubtitleLanguages != nil {
			cur.SubtitleLanguages = in.SubtitleLanguages
		}
		var edValue any
		if cur.Edition.Value != nil {
			edValue = *cur.Edition.Value
		}
		res, err := tx.ExecContext(ctx, `UPDATE version_need SET revision = revision + 1, state = ?,
			quality_policy_id = ?, quality_revision = ?, edition_state = ?, edition_value = ?
			WHERE id = ? AND revision = ?`, cur.State, cur.QualityPolicyID, cur.QualityRevision,
			cur.Edition.State, edValue, needID, in.ExpectedRevision)
		if err != nil {
			return err
		}
		if err := needRow(res, nil, "need"); err != nil {
			return fmt.Errorf("%w: need %d changed concurrently", ErrRequestConflict, needID)
		}
		if in.AudioLanguages != nil || in.SubtitleLanguages != nil {
			if _, err := tx.ExecContext(ctx, `DELETE FROM version_need_language WHERE need_id = ?`, needID); err != nil {
				return err
			}
			if err := insertNeedLanguages(ctx, tx, needID, cur.AudioLanguages, cur.SubtitleLanguages); err != nil {
				return err
			}
		}
		if err := bumpProtectionRevision(ctx, tx, cur.SlotID, "needs_revision"); err != nil {
			return err
		}
		cur.Revision++
		cur.AudioLanguages, cur.SubtitleLanguages = nonNil(cur.AudioLanguages), nonNil(cur.SubtitleLanguages)
		out = cur
		return storeProtectionReplay(ctx, tx, inst, needUpdateOperation, in.RequestID, digest, "need", int64(cur.SlotID), needID, cur.Revision, out)
	})
	if err != nil {
		return Need{}, "", err
	}
	return out, replayStatus(replayed), nil
}

func loadNeed(ctx context.Context, tx *sql.Tx, id int64) (Need, error) {
	var n Need
	var edValue sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT id, revision, slot_id, title_id, target_set_id, target_set_revision,
		state, quality_policy_id, quality_revision, edition_state, edition_value,
		source_kind, source_reference, source_revision FROM version_need WHERE id = ?`, id).
		Scan(&n.ID, &n.Revision, &n.SlotID, &n.TitleID, &n.TargetSetID, &n.TargetSetRevision,
			&n.State, &n.QualityPolicyID, &n.QualityRevision, &n.Edition.State, &edValue,
			&n.SourceKind, &n.SourceReference, &n.SourceRevision)
	if err != nil {
		return n, notFound(err, "need "+strconv.FormatInt(id, 10))
	}
	if edValue.Valid {
		v := edValue.String
		n.Edition.Value = &v
	}
	for _, kind := range []struct {
		name string
		dst  *[]string
	}{{"audio", &n.AudioLanguages}, {"subtitle", &n.SubtitleLanguages}} {
		rows, err := tx.QueryContext(ctx, `SELECT language FROM version_need_language WHERE need_id = ? AND kind = ? ORDER BY ordinal`, id, kind.name)
		if err != nil {
			return n, err
		}
		list := []string{}
		for rows.Next() {
			var l string
			if err := rows.Scan(&l); err != nil {
				_ = rows.Close()
				return n, err
			}
			list = append(list, l)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return n, err
		}
		_ = rows.Close()
		*kind.dst = list
	}
	return n, nil
}

// ListNeeds returns active (or all when includeRetired) needs of one slot.
func (l *Library) ListNeeds(ctx context.Context, slotID SlotID, includeRetired bool) ([]Need, error) {
	var out []Need
	err := l.db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id FROM version_need WHERE slot_id = ?
			AND (? OR state = 'active') ORDER BY id`, int64(slotID), b2i(includeRetired))
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		var ids []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, id := range ids {
			n, err := loadNeed(ctx, tx, id)
			if err != nil {
				return err
			}
			out = append(out, n)
		}
		return nil
	})
	if out == nil {
		out = []Need{}
	}
	return out, err
}

// CreateKeep inserts one active exact keep at revision 1 and bumps the
// owning slot's keeps_revision (file → slot) in the same transaction.
func (l *Library) CreateKeep(ctx context.Context, in KeepCreate) (ExactKeep, string, error) {
	if err := checkRequestID(in.RequestID); err != nil {
		return ExactKeep{}, "", err
	}
	if in.FileID <= 0 || in.OwnerAuthorityRef <= 0 {
		return ExactKeep{}, "", invalid("keep", "file and owner authority ref must be positive")
	}
	if err := checkDigest("artifact_identity_digest", in.ArtifactIdentityDigest); err != nil {
		return ExactKeep{}, "", err
	}
	digest, err := payloadDigest(in)
	if err != nil {
		return ExactKeep{}, "", err
	}
	var out ExactKeep
	replayed := false
	err = l.db.Write(ctx, func(tx *sql.Tx) error {
		if err := l.authorize(ctx, tx); err != nil {
			return err
		}
		inst, err := installationID(ctx, tx)
		if err != nil {
			return err
		}
		if prior, found, err := protectionReplay[ExactKeep](ctx, tx, inst, keepCreateOperation, in.RequestID, digest); err != nil {
			return err
		} else if found {
			out, replayed = prior, true
			return nil
		}
		var slotID int64
		if err := tx.QueryRowContext(ctx, `SELECT slot_id FROM file WHERE id = ?`, in.FileID).Scan(&slotID); err != nil {
			return notFound(err, "file "+strconv.FormatInt(in.FileID, 10))
		}
		var id int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) + 1 FROM version_exact_keep`).Scan(&id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO version_exact_keep
			(id, revision, file_id, artifact_identity_digest, state, owner_authority_ref)
			VALUES (?, 1, ?, ?, 'active', ?)`, id, in.FileID, in.ArtifactIdentityDigest, in.OwnerAuthorityRef); err != nil {
			return err
		}
		if err := bumpProtectionRevision(ctx, tx, SlotID(slotID), "keeps_revision"); err != nil {
			return err
		}
		out = ExactKeep{ID: id, Revision: 1, FileID: in.FileID,
			ArtifactIdentityDigest: in.ArtifactIdentityDigest, State: "active", OwnerAuthorityRef: in.OwnerAuthorityRef}
		return storeProtectionReplay(ctx, tx, inst, keepCreateOperation, in.RequestID, digest, "exact_keep", slotID, id, 1, out)
	})
	if err != nil {
		return ExactKeep{}, "", err
	}
	return out, replayStatus(replayed), nil
}

// UpdateKeep CAS-changes keep state and bumps keeps_revision atomically.
func (l *Library) UpdateKeep(ctx context.Context, keepID int64, in KeepUpdate) (ExactKeep, string, error) {
	if keepID <= 0 || in.ExpectedRevision <= 0 || in.State == nil {
		return ExactKeep{}, "", invalid("keep_update", "id, expected revision and state are required")
	}
	if *in.State != "active" && *in.State != "released" {
		return ExactKeep{}, "", invalid("state", "must be active or released")
	}
	if err := checkRequestID(in.RequestID); err != nil {
		return ExactKeep{}, "", err
	}
	digest, err := payloadDigest(struct {
		ID int64
		KeepUpdate
	}{keepID, in})
	if err != nil {
		return ExactKeep{}, "", err
	}
	var out ExactKeep
	replayed := false
	err = l.db.Write(ctx, func(tx *sql.Tx) error {
		if err := l.authorize(ctx, tx); err != nil {
			return err
		}
		inst, err := installationID(ctx, tx)
		if err != nil {
			return err
		}
		if prior, found, err := protectionReplay[ExactKeep](ctx, tx, inst, keepUpdateOperation, in.RequestID, digest); err != nil {
			return err
		} else if found {
			out, replayed = prior, true
			return nil
		}
		var cur ExactKeep
		var slotID int64
		err = tx.QueryRowContext(ctx, `SELECT k.id, k.revision, k.file_id, k.artifact_identity_digest, k.state,
			k.owner_authority_ref, f.slot_id FROM version_exact_keep k JOIN file f ON f.id = k.file_id WHERE k.id = ?`, keepID).
			Scan(&cur.ID, &cur.Revision, &cur.FileID, &cur.ArtifactIdentityDigest, &cur.State, &cur.OwnerAuthorityRef, &slotID)
		if err != nil {
			return notFound(err, "keep "+strconv.FormatInt(keepID, 10))
		}
		if cur.Revision != in.ExpectedRevision {
			return fmt.Errorf("%w: keep %d is at revision %d", ErrRequestConflict, keepID, cur.Revision)
		}
		res, err := tx.ExecContext(ctx, `UPDATE version_exact_keep SET revision = revision + 1, state = ?
			WHERE id = ? AND revision = ?`, *in.State, keepID, in.ExpectedRevision)
		if err != nil {
			return err
		}
		if err := needRow(res, nil, "keep"); err != nil {
			return fmt.Errorf("%w: keep %d changed concurrently", ErrRequestConflict, keepID)
		}
		if err := bumpProtectionRevision(ctx, tx, SlotID(slotID), "keeps_revision"); err != nil {
			return err
		}
		cur.State, cur.Revision = *in.State, cur.Revision+1
		out = cur
		return storeProtectionReplay(ctx, tx, inst, keepUpdateOperation, in.RequestID, digest, "exact_keep", slotID, keepID, cur.Revision, out)
	})
	if err != nil {
		return ExactKeep{}, "", err
	}
	return out, replayStatus(replayed), nil
}

func memberDigest(kind string, id, rev int64) string {
	sum := sha256.Sum256([]byte(kind + ":" + strconv.FormatInt(id, 10) + ":" + strconv.FormatInt(rev, 10)))
	return hex.EncodeToString(sum[:])
}

func lossDigests(needs, keeps, artifacts []int64, needRevs, keepRevs map[int64]int64) (string, string) {
	part := func(kind string, ids []int64, revs map[int64]int64) string {
		sorted := slices.Clone(ids)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
		var b strings.Builder
		for _, id := range sorted {
			b.WriteString(memberDigest(kind, id, revs[id]))
		}
		return b.String()
	}
	protected := sha256.Sum256([]byte(part("need", needs, needRevs) + part("keep", keeps, keepRevs)))
	artRevs := map[int64]int64{}
	for _, a := range artifacts {
		artRevs[a] = 1
	}
	consequence := sha256.Sum256([]byte(part("need", needs, needRevs) + part("keep", keeps, keepRevs) + part("artifact", artifacts, artRevs)))
	return hex.EncodeToString(protected[:]), hex.EncodeToString(consequence[:])
}

// CreateLossGrant binds one exact operation to the precise loss. Members
// must exist in the named state at their current revisions; the digests
// freeze the set so any later need/keep change invalidates the grant.
func (l *Library) CreateLossGrant(ctx context.Context, in LossGrantCreate) (LossGrant, string, error) {
	if err := checkRequestID(in.RequestID); err != nil {
		return LossGrant{}, "", err
	}
	if !lossNamespaces[in.OperationNamespace] || in.OperationID <= 0 || len(in.ArtifactIDs) < 1 ||
		len(in.ArtifactIDs) > maxProtectionMembers || len(in.NeedIDs) > maxProtectionMembers || len(in.KeepIDs) > maxProtectionMembers {
		return LossGrant{}, "", invalid("loss_grant", "namespace, operation and 1..500 artifacts are required")
	}
	digest, err := payloadDigest(in)
	if err != nil {
		return LossGrant{}, "", err
	}
	var out LossGrant
	replayed := false
	err = l.db.Write(ctx, func(tx *sql.Tx) error {
		if err := l.authorize(ctx, tx); err != nil {
			return err
		}
		inst, err := installationID(ctx, tx)
		if err != nil {
			return err
		}
		if prior, found, err := protectionReplay[LossGrant](ctx, tx, inst, lossGrantOperation, in.RequestID, digest); err != nil {
			return err
		} else if found {
			out, replayed = prior, true
			return nil
		}
		needRevs := map[int64]int64{}
		for _, id := range in.NeedIDs {
			var rev int64
			var state string
			if err := tx.QueryRowContext(ctx, `SELECT revision, state FROM version_need WHERE id = ?`, id).Scan(&rev, &state); err != nil {
				return notFound(err, "need "+strconv.FormatInt(id, 10))
			}
			if state != "active" {
				return fmt.Errorf("%w: need %d is not active", ErrIdentityConflict, id)
			}
			needRevs[id] = rev
		}
		keepRevs := map[int64]int64{}
		for _, id := range in.KeepIDs {
			var rev int64
			var state string
			if err := tx.QueryRowContext(ctx, `SELECT revision, state FROM version_exact_keep WHERE id = ?`, id).Scan(&rev, &state); err != nil {
				return notFound(err, "keep "+strconv.FormatInt(id, 10))
			}
			if state != "active" {
				return fmt.Errorf("%w: keep %d is not active", ErrIdentityConflict, id)
			}
			keepRevs[id] = rev
		}
		for _, id := range in.ArtifactIDs {
			var one int64
			if err := tx.QueryRowContext(ctx, `SELECT 1 FROM file WHERE id = ?`, id).Scan(&one); err != nil {
				return notFound(err, "artifact file "+strconv.FormatInt(id, 10))
			}
		}
		protected, consequence := lossDigests(in.NeedIDs, in.KeepIDs, in.ArtifactIDs, needRevs, keepRevs)
		var id int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) + 1 FROM version_loss_grant`).Scan(&id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO version_loss_grant
			(id, revision, operation_namespace, operation_id, protected_set_digest, consequence_digest, consumed)
			VALUES (?, 1, ?, ?, ?, ?, 0)`, id, in.OperationNamespace, in.OperationID, protected, consequence); err != nil {
			return err
		}
		ord := 0
		insert := func(kind string, mid, rev int64) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO version_loss_member
				(grant_id, kind, ordinal, member_id, expected_revision, identity_digest) VALUES (?, ?, ?, ?, ?, ?)`,
				id, kind, ord, mid, rev, memberDigest(kind, mid, rev))
			ord++
			return err
		}
		for _, mid := range in.NeedIDs {
			if err := insert("need", mid, needRevs[mid]); err != nil {
				return err
			}
		}
		for _, mid := range in.KeepIDs {
			if err := insert("keep", mid, keepRevs[mid]); err != nil {
				return err
			}
		}
		for _, mid := range in.ArtifactIDs {
			if err := insert("artifact", mid, 1); err != nil {
				return err
			}
		}
		out = LossGrant{ID: id, Revision: 1, OperationNamespace: in.OperationNamespace, OperationID: in.OperationID,
			NeedIDs: nonNilInt(in.NeedIDs), KeepIDs: nonNilInt(in.KeepIDs), ArtifactIDs: nonNilInt(in.ArtifactIDs),
			ProtectedSetDigest: protected, ConsequenceDigest: consequence}
		return storeProtectionReplay(ctx, tx, inst, lossGrantOperation, in.RequestID, digest, "loss_grant", 0, id, 1, out)
	})
	if err != nil {
		return LossGrant{}, "", err
	}
	return out, replayStatus(replayed), nil
}

func nonNilInt(v []int64) []int64 {
	if v == nil {
		return []int64{}
	}
	return v
}

// ConsumeLossGrantTx stores the exact accepted execution once, inside the
// owning protected transition's transaction. The consumed-once trigger
// refuses any second or altered consumption.
func (l *Library) ConsumeLossGrantTx(ctx context.Context, tx *sql.Tx, grantID, executionRef int64) error {
	if grantID <= 0 || executionRef <= 0 {
		return invalid("loss_grant", "grant and execution ref must be positive")
	}
	res, err := tx.ExecContext(ctx, `UPDATE version_loss_grant SET consumed = 1, execution_ref = ?, revision = revision + 1
		WHERE id = ? AND consumed = 0`, executionRef, grantID)
	if err != nil {
		return err
	}
	if err := needRow(res, nil, "loss grant"); err != nil {
		return fmt.Errorf("%w: loss grant %d is consumed or absent", ErrRequestConflict, grantID)
	}
	return nil
}

// EvaluateProtection is the SQL-only consequence evaluator over complete
// active needs/keeps, inside the caller's transaction so the caller can
// fence each physical phase on the current revisions it returns.
func (l *Library) EvaluateProtection(ctx context.Context, tx *sql.Tx, in ProtectionInput) (ProtectionResult, error) {
	base := ProtectionResult{Decision: "unknown", LostNeeds: []int64{}, KeptArtifacts: []int64{}, Reason: []string{}}
	if tx == nil || in.OperationID <= 0 {
		return base, invalid("protection", "transaction and positive operation id are required")
	}
	if len(in.RemovedArtifacts) > maxProtectionMembers || len(in.CandidateReceiptIDs) > maxProtectionMembers {
		base.Reason = []string{"selection_too_large"}
		return base, nil
	}
	removed := map[int64]bool{}
	var removedList []int64
	for _, id := range in.RemovedArtifacts {
		if id <= 0 {
			return base, invalid("removed_artifacts", "ids must be positive")
		}
		if !removed[id] {
			removed[id] = true
			removedList = append(removedList, id)
		}
	}
	slotOf := map[int64]int64{}
	affectedSlots := map[int64]bool{}
	for _, id := range removedList {
		var slotID int64
		if err := tx.QueryRowContext(ctx, `SELECT slot_id FROM file WHERE id = ?`, id).Scan(&slotID); err != nil {
			base.Reason = []string{"artifact_unknown"}
			return base, notFound(err, "artifact file "+strconv.FormatInt(id, 10))
		}
		slotOf[id] = slotID
		affectedSlots[slotID] = true
	}
	// Current protection revisions of affected slots fence the phase.
	var maxRev int64
	for slotID := range affectedSlots {
		var nr, kr int64
		if err := tx.QueryRowContext(ctx, `SELECT needs_revision, keeps_revision FROM version_policy WHERE slot_id = ?`, slotID).Scan(&nr, &kr); err == nil {
			maxRev = max(maxRev, nr, kr)
		}
	}
	base.Revision = maxRev

	var needIDs []int64
	for slotID := range affectedSlots {
		rows, err := tx.QueryContext(ctx, `SELECT id FROM version_need WHERE slot_id = ? AND state = 'active' ORDER BY id`, slotID)
		if err != nil {
			return base, err
		}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return base, err
			}
			needIDs = append(needIDs, id)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return base, err
		}
		_ = rows.Close()
	}
	sort.Slice(needIDs, func(i, j int) bool { return needIDs[i] < needIDs[j] })

	needRev := map[int64]int64{}
	var remaining int64
	for _, id := range needIDs {
		n, err := loadNeed(ctx, tx, id)
		if err != nil {
			return base, err
		}
		needRev[id] = n.Revision
		if in.AcceptedTargetSetID > 0 && n.TargetSetID == in.AcceptedTargetSetID &&
			n.TargetSetRevision != in.AcceptedTargetSetRevision {
			base.Reason = []string{"stale_target_set"}
			return base, nil
		}
		witnessRows, err := tx.QueryContext(ctx, `SELECT file_id, state FROM version_coverage_witness
			WHERE need_id = ? AND need_revision = ? AND covered_target_set_id = ? AND covered_target_set_revision = ?`,
			id, n.Revision, n.TargetSetID, n.TargetSetRevision)
		if err != nil {
			return base, err
		}
		satisfiedOutside, satisfiedRemoved, unknownRemoved := false, false, false
		for witnessRows.Next() {
			var fileID int64
			var state string
			if err := witnessRows.Scan(&fileID, &state); err != nil {
				_ = witnessRows.Close()
				return base, err
			}
			switch state {
			case "satisfied":
				if removed[fileID] {
					satisfiedRemoved = true
				} else {
					satisfiedOutside = true
				}
			case "unknown":
				if removed[fileID] {
					unknownRemoved = true
				}
			}
		}
		if err := witnessRows.Err(); err != nil {
			_ = witnessRows.Close()
			return base, err
		}
		_ = witnessRows.Close()
		if unknownRemoved {
			base.Reason = []string{"coverage_unknown"}
			return base, nil
		}
		if !satisfiedOutside {
			remaining++
		}
		if satisfiedRemoved && !satisfiedOutside {
			base.LostNeeds = append(base.LostNeeds, id)
		}
	}
	// Exact keeps: a general replacement never waives an exact keep.
	keepRev := map[int64]int64{}
	for _, fileID := range removedList {
		rows, err := tx.QueryContext(ctx, `SELECT id, revision FROM version_exact_keep
			WHERE file_id = ? AND state = 'active' ORDER BY id`, fileID)
		if err != nil {
			return base, err
		}
		for rows.Next() {
			var kid, krev int64
			if err := rows.Scan(&kid, &krev); err != nil {
				_ = rows.Close()
				return base, err
			}
			keepRev[kid] = krev
			base.KeptArtifacts = append(base.KeptArtifacts, fileID)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return base, err
		}
		_ = rows.Close()
	}
	sort.Slice(base.KeptArtifacts, func(i, j int) bool { return base.KeptArtifacts[i] < base.KeptArtifacts[j] })
	base.RemainingWanted = remaining
	if len(base.LostNeeds) == 0 && len(base.KeptArtifacts) == 0 {
		base.Decision = "allow"
		base.Reason = []string{}
		return base, nil
	}
	if len(base.LostNeeds) > maxProtectionMembers || len(base.KeptArtifacts) > maxProtectionMembers {
		base.Reason = []string{"selection_too_large"}
		return base, nil
	}
	if in.LossGrantID == nil {
		base.Decision = "block"
		base.Reason = []string{"protection_loss"}
		return base, nil
	}
	// Exact grant: same operation, unconsumed, members and digests equal
	// to the currently evaluated loss — any drift blocks.
	var g LossGrant
	var consumed int64
	err := tx.QueryRowContext(ctx, `SELECT id, revision, operation_namespace, operation_id,
		protected_set_digest, consequence_digest, consumed FROM version_loss_grant WHERE id = ?`, *in.LossGrantID).
		Scan(&g.ID, &g.Revision, &g.OperationNamespace, &g.OperationID, &g.ProtectedSetDigest, &g.ConsequenceDigest, &consumed)
	if err != nil {
		base.Decision = "block"
		base.Reason = []string{"loss_grant_unknown"}
		return base, notFound(err, "loss grant")
	}
	g.Consumed = consumed == 1
	memberErr := func(kind string, want map[int64]int64, got *[]int64) error {
		rows, err := tx.QueryContext(ctx, `SELECT member_id, expected_revision FROM version_loss_member WHERE grant_id = ? AND kind = ? ORDER BY ordinal`, g.ID, kind)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var mid, rev int64
			if err := rows.Scan(&mid, &rev); err != nil {
				return err
			}
			if wr, ok := want[mid]; !ok || wr != rev {
				return fmt.Errorf("member mismatch")
			}
			*got = append(*got, mid)
		}
		return rows.Err()
	}
	grantNeeds := map[int64]int64{}
	for _, id := range base.LostNeeds {
		grantNeeds[id] = needRev[id]
	}
	grantKeeps := map[int64]int64{}
	// KeptArtifacts lists files; grant keep members are keep ids. Rebuild
	// the exact keep-id set from the files actually kept.
	{
		seen := map[int64]bool{}
		for kid := range keepRev {
			if !seen[kid] {
				seen[kid] = true
				grantKeeps[kid] = keepRev[kid]
			}
		}
	}
	grantArtifacts := map[int64]int64{}
	for _, id := range removedList {
		grantArtifacts[id] = 1
	}
	var gotNeeds, gotKeeps, gotArtifacts []int64
	match := !g.Consumed && g.OperationID == in.OperationID &&
		(in.OperationNamespace == "" || in.OperationNamespace == g.OperationNamespace)
	if match {
		match = memberErr("need", grantNeeds, &gotNeeds) == nil && len(gotNeeds) == len(grantNeeds) &&
			memberErr("keep", grantKeeps, &gotKeeps) == nil && len(gotKeeps) == len(grantKeeps) &&
			memberErr("artifact", grantArtifacts, &gotArtifacts) == nil && len(gotArtifacts) == len(grantArtifacts)
	}
	if match {
		keepIDs := make([]int64, 0, len(grantKeeps))
		for kid := range grantKeeps {
			keepIDs = append(keepIDs, kid)
		}
		protected, consequence := lossDigests(base.LostNeeds, keepIDs, removedList, needRev, grantKeeps)
		match = protected == g.ProtectedSetDigest && consequence == g.ConsequenceDigest
	}
	if !match {
		base.Decision = "block"
		base.Reason = []string{"loss_grant_mismatch"}
		return base, nil
	}
	base.Decision = "allow"
	base.Reason = []string{"loss_authorized"}
	return base, nil
}
