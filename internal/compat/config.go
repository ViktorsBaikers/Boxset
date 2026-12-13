package compat

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// Config refusals. Each names one recorded boundary in
// proof/reasons.json.
var (
	// ErrConfigInvalid: scope or durable location empty/oversize, no
	// declared managed fields, a non-positive (unbounded) reapply
	// bound, or Current/Incoming is not a JSON object.
	ErrConfigInvalid = errors.New("compat_config_invalid")
	// ErrConfigUnknown: no compat_config_scope row owns the scope.
	// A read/preview never invents one.
	ErrConfigUnknown = errors.New("compat_config_unknown")
	// ErrConfigConflict: identical reapplies of the accepted managed
	// baseline spent the finite configured bound. The accepted
	// managed intent is retained; no external winner is guessed.
	ErrConfigConflict = errors.New("compat_config_conflict")
	// ErrConfigStopped: a further reapply after conflict stops
	// affected new writes for the scope. Retained accepted intent
	// stays; a genuinely changed managed baseline is a fresh
	// assignment and clears the stop.
	ErrConfigStopped = errors.New("compat_config_stopped")
)

// Scope and location bounds mirror the compat_config_scope column
// check (1-256) and the native manager edit-location cap (512).
const (
	maxConfigScopeKey   = 256
	maxConfigLocation   = 512
	maxConfigFieldName  = 128
	maxConfigReapplyCap = 1000
)

// ConfigWrite is one managed-configuration write attempt. Current is
// the canonical local field object (local preset plus prior accepted
// values). Incoming is the declared manager's proposed object: only
// ManagedFields may land; every other incoming key is ignored, so
// unmanaged values always survive from Current. MaxReapply is the
// finite configured bound on identical reapplies of one accepted
// managed baseline; zero is invalid, never unbounded.
type ConfigWrite struct {
	ScopeKey        string
	DurableLocation string
	ManagedFields   []string
	Current         json.RawMessage
	Incoming        json.RawMessage
	MaxReapply      int64
}

// ConfigSnapshot is the durable scope ledger plus the effective
// merge for this attempt: Managed is the retained accepted subset,
// Effective is Current with managed fields overlaid. ConflictState
// is none|conflict|stopped, visible instead of a guessed winner.
type ConfigSnapshot struct {
	ScopeKey        string
	DurableLocation string
	Managed         json.RawMessage
	Effective       json.RawMessage
	ConflictState   string
	ReapplyCount    int64
	UpdatedAt       int64
}

func parseConfigObject(raw json.RawMessage) (map[string]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, fmt.Errorf("config fields not a JSON object: %w", ErrConfigInvalid)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &m); err != nil {
		return nil, fmt.Errorf("config fields: %w", ErrConfigInvalid)
	}
	if m == nil {
		m = map[string]json.RawMessage{}
	}
	return m, nil
}
func validateConfigWrite(in ConfigWrite) (map[string]bool, map[string]json.RawMessage, map[string]json.RawMessage, error) {
	if len(in.ScopeKey) < 1 || len(in.ScopeKey) > maxConfigScopeKey {
		return nil, nil, nil, fmt.Errorf("config scopeKey: %w", ErrConfigInvalid)
	}
	if len(in.DurableLocation) < 1 || len(in.DurableLocation) > maxConfigLocation {
		return nil, nil, nil, fmt.Errorf("config durableLocation: %w", ErrConfigInvalid)
	}
	if in.MaxReapply < 1 || in.MaxReapply > maxConfigReapplyCap {
		return nil, nil, nil, fmt.Errorf("config maxReapply %d: %w", in.MaxReapply, ErrConfigInvalid)
	}
	managed := map[string]bool{}
	for _, f := range in.ManagedFields {
		if len(f) < 1 || len(f) > maxConfigFieldName {
			return nil, nil, nil, fmt.Errorf("config managed field %q: %w", f, ErrConfigInvalid)
		}
		managed[f] = true
	}
	if len(managed) == 0 {
		return nil, nil, nil, fmt.Errorf("config managed fields empty: %w", ErrConfigInvalid)
	}
	current := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(in.Current)) > 0 {
		var err error
		current, err = parseConfigObject(in.Current)
		if err != nil {
			return nil, nil, nil, err
		}
	}
	incoming, err := parseConfigObject(in.Incoming)
	if err != nil {
		return nil, nil, nil, err
	}
	return managed, current, incoming, nil
}

// mergeConfig overlays only declared managed fields from incoming
// onto current; unmanaged local values survive verbatim and
// unmanaged incoming keys never land. The accepted managed subset
// and the effective object are key-sorted canonical JSON.
func mergeConfig(managed map[string]bool, current, incoming map[string]json.RawMessage) (effective, subset json.RawMessage, err error) {
	merged := make(map[string]json.RawMessage, len(current)+len(managed))
	for k, v := range current {
		merged[k] = v
	}
	for f := range managed {
		if v, ok := incoming[f]; ok {
			merged[f] = v
		}
	}
	sub := map[string]json.RawMessage{}
	for f := range managed {
		if v, ok := merged[f]; ok {
			sub[f] = v
		}
	}
	effective, err = json.Marshal(merged)
	if err != nil {
		return nil, nil, err
	}
	subset, err = json.Marshal(sub)
	if err != nil {
		return nil, nil, err
	}
	return effective, subset, nil
}

func normalizeConflictState(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

func snapshotFromRow(row db.ReadCompatConfigScopeRow, effective json.RawMessage) ConfigSnapshot {
	return ConfigSnapshot{
		ScopeKey: row.ScopeKey, DurableLocation: row.DurableLocation,
		Managed: json.RawMessage(row.ManagedJSON), Effective: effective,
		ConflictState: normalizeConflictState(row.ConflictState),
		ReapplyCount:  row.ReapplyCount, UpdatedAt: row.UpdatedAt,
	}
}

// PreviewConfig computes the would-be merge against the stored
// ledger, naming the durable edit location. It spends nothing and
// creates no scope row; unmanaged incoming keys never appear.
func PreviewConfig(ctx context.Context, run PersonaTx, in ConfigWrite) (ConfigSnapshot, error) {
	managed, current, incoming, err := validateConfigWrite(in)
	if err != nil {
		return ConfigSnapshot{}, err
	}
	if err := requireTx(run); err != nil {
		return ConfigSnapshot{}, err
	}
	effective, _, err := mergeConfig(managed, current, incoming)
	if err != nil {
		return ConfigSnapshot{}, err
	}
	var snap ConfigSnapshot
	err = run(ctx, func(q *db.Queries) error {
		row, rerr := q.ReadCompatConfigScope(ctx, in.ScopeKey)
		if errors.Is(rerr, sql.ErrNoRows) {
			snap = ConfigSnapshot{
				ScopeKey: in.ScopeKey, DurableLocation: in.DurableLocation,
				Managed: json.RawMessage(`{}`), Effective: effective,
				ConflictState: "none",
			}
			return nil
		}
		if rerr != nil {
			return rerr
		}
		snap = snapshotFromRow(row, effective)
		// Preview names the caller's durable location; stored state wins.
		snap.DurableLocation = in.DurableLocation
		return nil
	})
	if err != nil {
		return ConfigSnapshot{}, err
	}
	return snap, nil
}

// ReadConfigScope is the audit read: the retained accepted managed
// intent, its durable edit location, conflict state and reapply
// spend for one scope. An unknown scope refuses; nothing is created.
func ReadConfigScope(ctx context.Context, run PersonaTx, scopeKey string) (ConfigSnapshot, error) {
	if len(scopeKey) < 1 || len(scopeKey) > maxConfigScopeKey {
		return ConfigSnapshot{}, fmt.Errorf("config scopeKey: %w", ErrConfigInvalid)
	}
	if err := requireTx(run); err != nil {
		return ConfigSnapshot{}, err
	}
	var snap ConfigSnapshot
	err := run(ctx, func(q *db.Queries) error {
		row, rerr := q.ReadCompatConfigScope(ctx, scopeKey)
		if errors.Is(rerr, sql.ErrNoRows) {
			return fmt.Errorf("config scope %q: %w", scopeKey, ErrConfigUnknown)
		}
		if rerr != nil {
			return rerr
		}
		snap = snapshotFromRow(row, json.RawMessage(row.ManagedJSON))
		return nil
	})
	if err != nil {
		return ConfigSnapshot{}, err
	}
	return snap, nil
}

// ApplyConfig accepts a managed write against the durable ledger.
// The first write of a managed baseline — or a genuinely changed
// one — accepts its managed subset (unmanaged values survive from
// Current) and resets the reapply spend. Identical reapplies of the
// accepted baseline spend the finite MaxReapply bound; spending it
// persists a visible conflict (ErrConfigConflict) retaining the
// accepted intent, and a further reapply stops affected new writes
// (ErrConfigStopped). No external winner is ever guessed.
func ApplyConfig(ctx context.Context, run PersonaTx, in ConfigWrite) (ConfigSnapshot, error) {
	managed, current, incoming, err := validateConfigWrite(in)
	if err != nil {
		return ConfigSnapshot{}, err
	}
	if err := requireTx(run); err != nil {
		return ConfigSnapshot{}, err
	}
	effective, subset, err := mergeConfig(managed, current, incoming)
	if err != nil {
		return ConfigSnapshot{}, err
	}
	var snap ConfigSnapshot
	var outcome error
	err = run(ctx, func(q *db.Queries) error {
		row, rerr := q.ReadCompatConfigScope(ctx, in.ScopeKey)
		exists := rerr == nil
		if rerr != nil && !errors.Is(rerr, sql.ErrNoRows) {
			return rerr
		}
		now := time.Now().Unix()
		upsert := func(managedJSON, state string, count int64) error {
			_, uerr := q.UpsertCompatConfigScope(ctx, db.UpsertCompatConfigScopeParams{
				ScopeKey: in.ScopeKey, ManagedJSON: managedJSON,
				DurableLocation: in.DurableLocation, ConflictState: state,
				ReapplyCount: count, UpdatedAt: now,
			})
			return uerr
		}
		retained := func() ConfigSnapshot {
			// Effective on refusal: Current with retained accepted managed.
			retainedEff, _, merr := mergeConfig(managed, current, map[string]json.RawMessage{})
			if merr != nil {
				return snapshotFromRow(row, effective)
			}
			if exists {
				var accepted map[string]json.RawMessage
				if jerr := json.Unmarshal([]byte(row.ManagedJSON), &accepted); jerr == nil {
					merged := map[string]json.RawMessage{}
					for k, v := range current {
						merged[k] = v
					}
					for k, v := range accepted {
						merged[k] = v
					}
					if enc, merr2 := json.Marshal(merged); merr2 == nil {
						retainedEff = enc
					}
				}
			}
			s := snapshotFromRow(row, retainedEff)
			s.DurableLocation = in.DurableLocation
			if exists && row.DurableLocation != "" {
				s.DurableLocation = row.DurableLocation
			}
			return s
		}
		if exists && bytes.Equal(subset, []byte(row.ManagedJSON)) {
			// Identical reapply of the accepted baseline spends the bound.
			count := row.ReapplyCount + 1
			state := normalizeConflictState(row.ConflictState)
			switch {
			case state == "stopped":
				snap = retained()
				outcome = fmt.Errorf("config scope %q: %w", in.ScopeKey, ErrConfigStopped)
				return nil
			case count > in.MaxReapply && state == "conflict":
				if uerr := upsert(row.ManagedJSON, "stopped", count); uerr != nil {
					return uerr
				}
				snap = retained()
				snap.ConflictState = "stopped"
				snap.ReapplyCount = count
				outcome = fmt.Errorf("config scope %q: %w", in.ScopeKey, ErrConfigStopped)
				return nil
			case count > in.MaxReapply:
				if uerr := upsert(row.ManagedJSON, "conflict", count); uerr != nil {
					return uerr
				}
				snap = retained()
				snap.ConflictState = "conflict"
				snap.ReapplyCount = count
				snap.Managed = subset
				outcome = fmt.Errorf("config scope %q: %w", in.ScopeKey, ErrConfigConflict)
				return nil
			default:
				if uerr := upsert(row.ManagedJSON, "none", count); uerr != nil {
					return uerr
				}
				snap = retained()
				snap.ConflictState = "none"
				snap.ReapplyCount = count
				snap.Managed = subset
				return nil
			}
		}
		// First write or a genuinely changed baseline: fresh allowance.
		if uerr := upsert(string(subset), "none", 0); uerr != nil {
			return uerr
		}
		snap = ConfigSnapshot{
			ScopeKey: in.ScopeKey, DurableLocation: in.DurableLocation,
			Managed: subset, Effective: effective, ConflictState: "none",
			ReapplyCount: 0, UpdatedAt: now,
		}
		return nil
	})
	if err != nil {
		return ConfigSnapshot{}, err
	}
	if outcome != nil {
		return snap, outcome
	}
	return snap, nil
}
