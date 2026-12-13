package compat

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// Indexer refusals. Each names one recorded boundary in
// proof/reasons.json.
var (
	// ErrIndexerInvalid: the shared identity (sourceURL/externalID)
	// is empty or oversize, the field set is not a JSON object, or a
	// category field is not an integer array.
	ErrIndexerInvalid = errors.New("compat_indexer_invalid")
	// ErrIndexerUnknown: no compat_indexer row carries the pushed
	// identity. A pull never invents one.
	ErrIndexerUnknown = errors.New("compat_indexer_unknown")
	// ErrIndexerMembershipUnavailable: no durable persona-indexer
	// membership table exists in the landed schema (compat_indexer
	// has no persona column, and library_indexer/slot_indexer are
	// canonical allowlist restrictions, not memberships), so a
	// persona DELETE cannot yet drop only its membership. The
	// shared row is never deleted on this refusal.
	ErrIndexerMembershipUnavailable = errors.New("compat_indexer_membership_unavailable")
)

// Indexer identity bounds mirror the canonical base_url column cap.
const maxIndexerIdentity = 2048

// IndexerPush is one service-level push of the external field set for
// one shared identity. Fields is preserved as an opaque JSON object:
// unknown keys round-trip untouched. ForceSave writes (and bumps the
// revision) even when the merged field set equals the stored one;
// without it an identical push is a no-op.
type IndexerPush struct {
	SourceURL  string
	ExternalID string
	Fields     json.RawMessage
	ForceSave  bool
}

// IndexerSnapshot is the canonical shared indexer: one row per
// (sourceURL, externalID), with the unioned canonical categories.
type IndexerSnapshot struct {
	ID              int64
	WireID          int64
	SourceURL       string
	ExternalID      string
	Fields          json.RawMessage
	Categories      []int64
	AnimeCategories []int64
	Revision        int64
	CreatedAt       int64
	UpdatedAt       int64
}

// IndexerView is one persona's view of a shared indexer: the
// persona's immutable slot key plus the canonical snapshot. There is
// one snapshot per identity, so no persona view can carry another
// persona's separate indexer row.
type IndexerView struct {
	Persona string
	SlotKey string
	Indexer IndexerSnapshot
}

// categoryKeys are the field names whose values union canonically
// across pushes (research-named fields; values are integer arrays).
var categoryKeys = []string{"categories", "animeCategories"}

func validateIndexerIdentity(sourceURL, externalID string) error {
	if sourceURL == "" || len(sourceURL) > maxIndexerIdentity {
		return fmt.Errorf("indexer sourceURL: %w", ErrIndexerInvalid)
	}
	if externalID == "" || len(externalID) > maxIndexerIdentity {
		return fmt.Errorf("indexer externalID: %w", ErrIndexerInvalid)
	}
	return nil
}

func parseFieldObject(raw json.RawMessage) (map[string]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, fmt.Errorf("indexer fields not a JSON object: %w", ErrIndexerInvalid)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &m); err != nil {
		return nil, fmt.Errorf("indexer fields: %w", ErrIndexerInvalid)
	}
	if m == nil {
		m = map[string]json.RawMessage{}
	}
	return m, nil
}

func parseCategories(raw json.RawMessage, key string) ([]int64, bool, error) {
	if raw == nil {
		return nil, false, nil
	}
	var cats []int64
	if err := json.Unmarshal(raw, &cats); err != nil {
		return nil, true, fmt.Errorf("indexer field %q not an integer array: %w", key, ErrIndexerInvalid)
	}
	return cats, true, nil
}

// mergeIndexerFields unions the canonical category fields of the
// stored and pushed objects, lets pushed keys win otherwise, and
// preserves stored keys the push did not name (unknown fields are
// never dropped). The result is key-sorted canonical JSON.
func mergeIndexerFields(existing, pushed json.RawMessage) (json.RawMessage, []int64, []int64, error) {
	oldFields, err := parseFieldObject(existing)
	if err != nil {
		if existing == nil {
			oldFields = map[string]json.RawMessage{}
		} else {
			return nil, nil, nil, err
		}
	}
	newFields, err := parseFieldObject(pushed)
	if err != nil {
		return nil, nil, nil, err
	}
	merged := make(map[string]json.RawMessage, len(oldFields)+len(newFields))
	for k, v := range oldFields {
		merged[k] = v
	}
	for k, v := range newFields {
		merged[k] = v
	}
	var unions [2][]int64
	for i, key := range categoryKeys {
		oldCats, oldOK, err := parseCategories(oldFields[key], key)
		if err != nil {
			return nil, nil, nil, err
		}
		newCats, newOK, err := parseCategories(newFields[key], key)
		if err != nil {
			return nil, nil, nil, err
		}
		if !oldOK && !newOK {
			continue
		}
		union := sortedUniqueInt64(append(slices.Clone(oldCats), newCats...))
		unions[i] = union
		encoded, err := json.Marshal(union)
		if err != nil {
			return nil, nil, nil, err
		}
		merged[key] = encoded
	}
	encoded, err := json.Marshal(merged)
	if err != nil {
		return nil, nil, nil, err
	}
	return encoded, unions[0], unions[1], nil
}

func sortedUniqueInt64(in []int64) []int64 {
	out := slices.Clone(in)
	slices.Sort(out)
	return slices.Compact(out)
}

func snapshotOf(row db.ReadCompatIndexerRow, wireID int64) (IndexerSnapshot, error) {
	_, cats, anime, err := mergeIndexerFields(json.RawMessage(row.FieldsJSON), json.RawMessage(`{}`))
	if err != nil {
		return IndexerSnapshot{}, err
	}
	return IndexerSnapshot{
		ID: row.ID, WireID: wireID, SourceURL: row.SourceURL, ExternalID: row.ExternalID,
		Fields: json.RawMessage(row.FieldsJSON), Categories: cats, AnimeCategories: anime,
		Revision: row.Revision, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}, nil
}

func readIndexerSnapshot(ctx context.Context, q *db.Queries, sourceURL, externalID string) (IndexerSnapshot, error) {
	row, err := q.ReadCompatIndexer(ctx, sourceURL, externalID)
	if errors.Is(err, sql.ErrNoRows) {
		return IndexerSnapshot{}, fmt.Errorf("indexer %s/%s: %w", sourceURL, externalID, ErrIndexerUnknown)
	}
	if err != nil {
		return IndexerSnapshot{}, err
	}
	wireID, err := AllocateWireID(ctx, q, "indexer", row.ID)
	if err != nil {
		return IndexerSnapshot{}, err
	}
	return snapshotOf(row, wireID)
}

// PushIndexer upserts the external field set for one shared
// (sourceURL, externalID) identity: repeated pushes through any
// persona land on the one canonical row (no duplicate poller), the
// canonical categories union, and an identical push without
// ForceSave leaves the revision unchanged.
func PushIndexer(ctx context.Context, run PersonaTx, push IndexerPush) (IndexerSnapshot, error) {
	if err := validateIndexerIdentity(push.SourceURL, push.ExternalID); err != nil {
		return IndexerSnapshot{}, err
	}
	if _, err := parseFieldObject(push.Fields); err != nil {
		return IndexerSnapshot{}, err
	}
	if err := requireTx(run); err != nil {
		return IndexerSnapshot{}, err
	}
	var snap IndexerSnapshot
	err := run(ctx, func(q *db.Queries) error {
		row, err := q.ReadCompatIndexer(ctx, push.SourceURL, push.ExternalID)
		exists := err == nil
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var existing json.RawMessage
		if exists {
			existing = json.RawMessage(row.FieldsJSON)
		}
		merged, _, _, err := mergeIndexerFields(existing, push.Fields)
		if err != nil {
			return err
		}
		if exists && !push.ForceSave && bytes.Equal(merged, existing) {
			snap, err = readIndexerSnapshot(ctx, q, push.SourceURL, push.ExternalID)
			return err
		}
		now := time.Now().Unix()
		if _, err := q.UpsertCompatIndexer(ctx, db.UpsertCompatIndexerParams{
			SourceURL: push.SourceURL, ExternalID: push.ExternalID,
			FieldsJSON: string(merged), CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return err
		}
		snap, err = readIndexerSnapshot(ctx, q, push.SourceURL, push.ExternalID)
		return err
	})
	if err != nil {
		return IndexerSnapshot{}, err
	}
	return snap, nil
}

// PullIndexer reads the canonical snapshot for one shared identity.
// Repeated pulls deduplicate against push: same row, same wire ID,
// no new row and no revision change. An unknown identity refuses.
func PullIndexer(ctx context.Context, run PersonaTx, sourceURL, externalID string) (IndexerSnapshot, error) {
	if err := validateIndexerIdentity(sourceURL, externalID); err != nil {
		return IndexerSnapshot{}, err
	}
	if err := requireTx(run); err != nil {
		return IndexerSnapshot{}, err
	}
	var snap IndexerSnapshot
	err := run(ctx, func(q *db.Queries) error {
		var err error
		snap, err = readIndexerSnapshot(ctx, q, sourceURL, externalID)
		return err
	})
	if err != nil {
		return IndexerSnapshot{}, err
	}
	return snap, nil
}

// PersonaIndexerView resolves the persona to its immutable slot key
// and returns that persona's view of the shared indexer. An unknown
// persona or indexer refuses; neither creates anything.
func PersonaIndexerView(ctx context.Context, run PersonaTx, persona, sourceURL, externalID string) (IndexerView, error) {
	if err := validateIndexerIdentity(sourceURL, externalID); err != nil {
		return IndexerView{}, err
	}
	if err := requireTx(run); err != nil {
		return IndexerView{}, err
	}
	var view IndexerView
	err := run(ctx, func(q *db.Queries) error {
		slotKey, err := ResolvePersonaSlotKey(ctx, q, persona)
		if err != nil {
			return err
		}
		snap, err := readIndexerSnapshot(ctx, q, sourceURL, externalID)
		if err != nil {
			return err
		}
		folded, err := FoldPersonaKey(persona)
		if err != nil {
			return err
		}
		view = IndexerView{Persona: folded, SlotKey: slotKey, Indexer: snap}
		return nil
	})
	if err != nil {
		return IndexerView{}, err
	}
	return view, nil
}

// DeleteIndexerMembership is the persona DELETE seam. It refuses
// with ErrIndexerMembershipUnavailable: the landed schema has no
// persona-indexer membership table to drop one membership from, and
// deleting the shared compat_indexer row would delete it for every
// persona. The refusal leaves the shared row intact.
func DeleteIndexerMembership(ctx context.Context, run PersonaTx, persona, sourceURL, externalID string) error {
	if err := validateIndexerIdentity(sourceURL, externalID); err != nil {
		return err
	}
	if err := requireTx(run); err != nil {
		return err
	}
	return run(ctx, func(q *db.Queries) error {
		if _, err := ResolvePersonaSlotKey(ctx, q, persona); err != nil {
			return err
		}
		if _, err := q.ReadCompatIndexer(ctx, sourceURL, externalID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("indexer %s/%s: %w", sourceURL, externalID, ErrIndexerUnknown)
			}
			return err
		}
		return fmt.Errorf("persona %q indexer %s/%s: %w",
			strings.ToLower(persona), sourceURL, externalID, ErrIndexerMembershipUnavailable)
	})
}
