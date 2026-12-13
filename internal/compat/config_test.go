package compat_test

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/compat"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

func configWrite(scope, location string) compat.ConfigWrite {
	return compat.ConfigWrite{
		ScopeKey:        scope,
		DurableLocation: location,
		ManagedFields:   []string{"preset", "quality"},
		Current:         json.RawMessage(`{"preset":"local","quality":"hd","unmanaged-note":"mine","retention":30}`),
		// Incoming carries competing unmanaged values that must never win.
		Incoming:   json.RawMessage(`{"preset":"manager","quality":"uhd","unmanaged-note":"theirs","retention":7,"injected":true}`),
		MaxReapply: 2,
	}
}

func fieldOf(t *testing.T, raw json.RawMessage, key string) string {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	v, ok := m[key]
	if !ok {
		t.Fatalf("missing %q in %s", key, raw)
	}
	return string(v)
}

func TestCompatAC009ManagerConflict(t *testing.T) {
	w := newPersonaWorld(t)
	ctx := t.Context()
	member := w.add(t, "movie-4k", "tmdb:603", "movie", "Conflict Movie")
	slotBefore, err := personaSlotOf(t, w, member.TitleID)
	if err != nil {
		t.Fatal(err)
	}

	const scope = "preset:movie-4k"
	const location = "settings/quality-profiles/local-preset"
	write := configWrite(scope, location)

	// Preview names the durable edit location and the would-be merge,
	// spends nothing, and creates no scope row.
	preview, err := compat.PreviewConfig(ctx, w.run, write)
	if err != nil {
		t.Fatal(err)
	}
	if preview.DurableLocation != location || preview.ScopeKey != scope {
		t.Fatalf("preview = %+v, want durable location %q", preview, location)
	}
	if got := fieldOf(t, preview.Effective, "preset"); got != `"manager"` {
		t.Fatalf("preview managed preset = %s, want manager", got)
	}
	if got := fieldOf(t, preview.Effective, "unmanaged-note"); got != `"mine"` {
		t.Fatalf("preview unmanaged = %s, want local survivor", got)
	}
	if _, err := compat.ReadConfigScope(ctx, w.run, scope); !errors.Is(err, compat.ErrConfigUnknown) {
		t.Fatalf("preview created a scope row: err = %v", err)
	}

	// First apply accepts the managed subset only.
	applied, err := compat.ApplyConfig(ctx, w.run, write)
	if err != nil {
		t.Fatal(err)
	}
	if applied.ConflictState != "none" || applied.ReapplyCount != 0 {
		t.Fatalf("first apply = %+v, want none/0", applied)
	}
	if got := fieldOf(t, applied.Managed, "quality"); got != `"uhd"` {
		t.Fatalf("accepted managed quality = %s", got)
	}
	if got := fieldOf(t, applied.Effective, "retention"); got != `30` {
		t.Fatalf("unmanaged retention overwritten: %s", got)
	}
	if strings.Contains(string(applied.Effective), "injected") {
		t.Fatalf("unmanaged incoming key leaked into effective: %s", applied.Effective)
	}

	// Repeated identical reapplies spend the finite bound, then yield a
	// visible conflict whose accepted intent is retained, then stop
	// affected new writes.
	for i := int64(1); i <= write.MaxReapply; i++ {
		snap, err := compat.ApplyConfig(ctx, w.run, write)
		if err != nil {
			t.Fatalf("reapply %d err = %v, want tolerated", i, err)
		}
		if snap.ReapplyCount != i || snap.ConflictState != "none" {
			t.Fatalf("reapply %d = %+v, want count %d/none", i, snap, i)
		}
	}
	snap, err := compat.ApplyConfig(ctx, w.run, write)
	if !errors.Is(err, compat.ErrConfigConflict) {
		t.Fatalf("bound reapply err = %v snap=%+v, want conflict", err, snap)
	}
	if snap.ConflictState != "conflict" || snap.DurableLocation != location {
		t.Fatalf("conflict snap = %+v, want conflict at %q", snap, location)
	}

	// Audit/readback: accepted managed intent and durable location retained.
	audit, err := compat.ReadConfigScope(ctx, w.run, scope)
	if err != nil {
		t.Fatal(err)
	}
	if got := fieldOf(t, audit.Managed, "preset"); got != `"manager"` {
		t.Fatalf("accepted intent after conflict = %s, want manager retained", got)
	}
	if audit.DurableLocation != location || audit.ReapplyCount <= write.MaxReapply {
		t.Fatalf("audit = %+v, want location %q and spent count", audit, location)
	}

	// Next identical write stops affected new writes; a genuinely
	// changed managed baseline is a fresh assignment (new allowance).
	if _, err := compat.ApplyConfig(ctx, w.run, write); !errors.Is(err, compat.ErrConfigStopped) {
		t.Fatalf("post-conflict reapply err = %v, want stopped", err)
	}
	changed := write
	changed.Incoming = json.RawMessage(`{"preset":"manager2","quality":"uhd"}`)
	fresh, err := compat.ApplyConfig(ctx, w.run, changed)
	if err != nil {
		t.Fatalf("changed baseline err = %v", err)
	}
	if fresh.ConflictState != "none" || fresh.ReapplyCount != 0 {
		t.Fatalf("fresh assignment = %+v, want none/0", fresh)
	}
	if got := fieldOf(t, fresh.Managed, "preset"); got != `"manager2"` {
		t.Fatalf("fresh managed preset = %s", got)
	}

	// Exactly one scope row owns the scope; slot ownership untouched.
	var rows int
	if err := w.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx,
			`SELECT count(*) FROM compat_config_scope WHERE scope_key = ?`, scope).Scan(&rows)
	}); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("config scope rows = %d, want 1", rows)
	}
	slotAfter, err := personaSlotOf(t, w, member.TitleID)
	if err != nil {
		t.Fatal(err)
	}
	if slotAfter != slotBefore {
		t.Fatalf("slot ownership changed by config conflict: before %+v after %+v", slotBefore, slotAfter)
	}

	// Invalid writes refuse and create nothing: unbounded reapply,
	// missing durable location, empty managed scope, oversize scope.
	for _, bad := range []compat.ConfigWrite{
		{ScopeKey: scope, DurableLocation: location, ManagedFields: []string{"preset"}, Incoming: json.RawMessage(`{}`), MaxReapply: 0},
		{ScopeKey: scope, DurableLocation: "", ManagedFields: []string{"preset"}, Incoming: json.RawMessage(`{}`), MaxReapply: 1},
		{ScopeKey: scope, DurableLocation: location, ManagedFields: nil, Incoming: json.RawMessage(`{}`), MaxReapply: 1},
		{ScopeKey: strings.Repeat("s", 257), DurableLocation: location, ManagedFields: []string{"preset"}, Incoming: json.RawMessage(`{}`), MaxReapply: 1},
		{ScopeKey: "other", DurableLocation: location, ManagedFields: []string{"preset"}, Incoming: json.RawMessage(`[1]`), MaxReapply: 1},
	} {
		if _, err := compat.ApplyConfig(ctx, w.run, bad); !errors.Is(err, compat.ErrConfigInvalid) {
			t.Fatalf("invalid write %+v err = %v, want config-invalid", bad, err)
		}
	}
	if _, err := compat.ReadConfigScope(ctx, w.run, "other"); !errors.Is(err, compat.ErrConfigUnknown) {
		t.Fatalf("invalid write created scope: err = %v", err)
	}
}

func personaSlotOf(t *testing.T, w personaWorld, titleID int64) (compat.PersonaSlot, error) {
	t.Helper()
	v, err := compat.PersonaViewForTitle(t.Context(), w.run, "movie-4k", titleID)
	if err != nil {
		return compat.PersonaSlot{}, err
	}
	return v.Slot, nil
}

func TestCompatConfigWireRefusalAfterAuth(t *testing.T) {
	w := newIndexerWorld(t)
	svc, err := compat.NewService()
	if err != nil {
		t.Fatal(err)
	}
	// Evidenced blocker: the finite manifest carries no config record
	// (HZN-001 open), so no config DTO/status may be guessed.
	for _, rec := range svc.Records() {
		if strings.Contains(rec.Path, "config") {
			t.Fatalf("manifest unexpectedly carries a config record: %+v", rec)
		}
	}
	records := svc.Resolve("GET", "/api/v3/system/status")
	_, raw := issue(t, w.db, "owner", "admin")
	a, err := verify(t, w.db, raw)
	if err != nil {
		t.Fatal(err)
	}
	var refusal error
	if err := w.run(t.Context(), func(q *storedb.Queries) error {
		refusal = svc.ConfigWireRefusal(t.Context(), q, a, records)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(refusal, compat.ErrWireBlocked) {
		t.Fatalf("valid authority refusal = %v, want wire-blocked (HZN-001)", refusal)
	}
	if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := compat.RevokeCompatKey(t.Context(), storedb.New(tx), raw, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := w.run(t.Context(), func(q *storedb.Queries) error {
		refusal = svc.ConfigWireRefusal(t.Context(), q, a, records)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(refusal, compat.ErrCompatKeyInvalid) {
		t.Fatalf("revoked authority refusal = %v, want invalid key", refusal)
	}
}
