package compat_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/compat"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/store"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// libAdapter is the canonical seam in tests: compat cannot import
// library (store's internal tests import compat and library imports
// auth which imports store), so the production adapter arrives with
// the dispatch wiring slice. This adapter is that seam's proof.
type libAdapter struct {
	lib *library.Library
	db  *store.DB
}

func (a libAdapter) ApplyPersona(ctx context.Context, libraryID int64, persona, metadataID, kind, name string) (int64, []int64, error) {
	res, err := a.lib.ApplyPersona(ctx, library.PersonaRequest{
		LibraryID: library.LibraryID(libraryID), Persona: persona,
		MetadataID: metadataID, Kind: kind, Name: name,
	})
	if err != nil {
		return 0, nil, err
	}
	ids := make([]int64, len(res.SlotIDs))
	for i, id := range res.SlotIDs {
		ids[i] = int64(id)
	}
	return int64(res.TitleID), ids, nil
}

func (a libAdapter) RelabelSlot(ctx context.Context, slotID int64, label, profile string) error {
	return a.lib.RelabelSlot(ctx, library.SlotID(slotID), label, profile)
}

func (a libAdapter) SetSlotMonitored(ctx context.Context, slotID int64, monitored bool) error {
	var lastErr error
	for range 3 {
		ver, err := a.lib.ReadVersion(ctx, library.SlotID(slotID))
		if err != nil {
			return err
		}
		_, _, err = a.lib.PatchVersion(ctx, library.SlotID(slotID), library.VersionPatch{
			RequestID:        requestIDBytes(),
			ExpectedRevision: ver.Policy.Revision, Monitored: &monitored,
		})
		if err == nil {
			return nil
		}
		lastErr = err
	}
	return lastErr
}

func requestIDBytes() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (a libAdapter) SetEpisodeMonitored(ctx context.Context, slotID, episodeID int64, monitored bool) error {
	var state string
	var size int64
	err := a.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx,
			`SELECT state, size_bytes FROM slot_episode WHERE slot_id = ? AND episode_id = ?`,
			slotID, episodeID).Scan(&state, &size)
	})
	if err != nil {
		return err
	}
	return a.lib.SetSlotEpisode(ctx, library.SlotEpisodeChange{
		SlotID: library.SlotID(slotID), EpisodeID: library.EpisodeID(episodeID),
		Monitored: monitored, State: state, SizeBytes: size,
	})
}

type personaWorld struct {
	db    *store.DB
	lib   *library.Library
	ad    libAdapter
	libID int64
	run   compat.PersonaTx
	q     func(*testing.T, func(*storedb.Queries) error)
}

// tx exposes the write transaction as a PersonaTx.
func (w personaWorld) tx(ctx context.Context, fn func(*storedb.Queries) error) error {
	return w.db.Write(ctx, func(tx *sql.Tx) error { return fn(storedb.New(tx)) })
}

func newPersonaWorld(t *testing.T) personaWorld {
	db := compatFixture(t)
	lib := library.New(db)
	ctx := t.Context()
	id, err := lib.AddLibrary(ctx, library.LibrarySpec{
		Name:     "Movies",
		Defaults: library.LibraryDefaults{Monitored: false, NamingLanguage: "en", SearchLanguage: "en", Profile: "any"},
		Template: []library.TemplateSlot{{Key: "hd", Primary: true}, {Key: "uhd"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for persona, key := range map[string]string{"movie-1080p": "hd", "movie-4k": "uhd", "series-1080p": "hd", "series-4k": "uhd"} {
		if err := lib.AddPersona(ctx, persona, key); err != nil {
			t.Fatal(err)
		}
	}
	w := personaWorld{db: db, lib: lib, ad: libAdapter{lib: lib, db: db}, libID: int64(id)}
	w.run = w.tx
	w.q = func(t *testing.T, fn func(*storedb.Queries) error) {
		t.Helper()
		if err := db.Write(t.Context(), func(tx *sql.Tx) error { return fn(storedb.New(tx)) }); err != nil {
			t.Fatal(err)
		}
	}
	return w
}

func (w personaWorld) add(t *testing.T, persona, metadataID, kind, name string) compat.PersonaMembership {
	t.Helper()
	m, err := compat.AddViaPersona(t.Context(), w.run, w.ad, w.libID, persona, metadataID, kind, name)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func (w personaWorld) view(t *testing.T, persona string, titleID int64) compat.PersonaView {
	t.Helper()
	v, err := compat.PersonaViewForTitle(t.Context(), w.run, persona, titleID)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func (w personaWorld) seedFile(t *testing.T, slotID int64, path string, size int64) {
	t.Helper()
	if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(),
			`INSERT INTO file (slot_id, root_key, relative_path, size_bytes) VALUES (?, 'root1', ?, ?)`,
			slotID, path, size)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func (w personaWorld) seedSeriesEpisode(t *testing.T, titleID int64) int64 {
	t.Helper()
	var epID int64
	if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(t.Context(),
			`INSERT INTO episode (title_id, ord, season, number, air_precision) VALUES (?, 1, 1, 1, 'unknown')`, titleID)
		if err != nil {
			return err
		}
		epID, err = res.LastInsertId()
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(t.Context(), `SELECT id, slot_key FROM slot WHERE title_id = ?`, titleID)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		type slot struct {
			id  int64
			key string
		}
		var slots []slot
		for rows.Next() {
			var s slot
			if err := rows.Scan(&s.id, &s.key); err != nil {
				return err
			}
			slots = append(slots, s)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, s := range slots {
			state := "missing"
			if s.key == "uhd" {
				state = "live"
			}
			if _, err := tx.ExecContext(t.Context(),
				`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state, size_bytes) VALUES (?, ?, ?, 1, 1, ?, 0)`,
				s.id, epID, titleID, state); err != nil {
				return err
			}
			// Raw seeding bypasses the slot-state writer, so keep
			// the rollup counts it maintains by hand.
			if _, err := tx.ExecContext(t.Context(),
				`UPDATE title_rollup SET episodes = 1, monitored = 1 WHERE slot_id = ?`, s.id); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return epID
}

func TestCompatAC002PersonaMapping(t *testing.T) {
	// Order permutations: same canonical title, intended slots, either order.
	for _, order := range [][2]string{{"movie-4k", "movie-1080p"}, {"movie-1080p", "movie-4k"}} {
		w := newPersonaWorld(t)
		first := w.add(t, order[0], "tmdb:603", "movie", "Example")
		second := w.add(t, order[1], "tmdb:603", "movie", "Example")
		if first.TitleID != second.TitleID {
			t.Fatalf("order %v: titles differ %d vs %d", order, first.TitleID, second.TitleID)
		}
		if first.Slot.Key == second.Slot.Key {
			t.Fatalf("order %v: both adds landed on slot %q", order, first.Slot.Key)
		}
		// Replay: same title+slot, same wire IDs, no new slot.
		again := w.add(t, order[0], "tmdb:603", "movie", "Example")
		if again.TitleID != first.TitleID || again.Slot.ID != first.Slot.ID ||
			again.TitleWireID != first.TitleWireID || again.Slot.WireID != first.Slot.WireID {
			t.Fatalf("order %v: replay = %+v, want reuse of %+v", order, again, first)
		}
		slots, err := w.lib.TitleSlots(t.Context(), library.TitleID(first.TitleID))
		if err != nil || len(slots) != 2 {
			t.Fatalf("order %v: slots = %v err %v, want 2", order, slots, err)
		}
	}

	w := newPersonaWorld(t)
	hd := w.add(t, "movie-1080p", "tmdb:603", "movie", "Example")
	uhd := w.add(t, "movie-4k", "tmdb:603", "movie", "Example")
	if hd.Slot.Key != "hd" || uhd.Slot.Key != "uhd" {
		t.Fatalf("persona slots = %q/%q, want hd/uhd", hd.Slot.Key, uhd.Slot.Key)
	}

	// File/monitoring projection reflects only the selected slot.
	w.seedFile(t, uhd.Slot.ID, "Example.2160p.mkv", 100)
	v4 := w.view(t, "movie-4k", uhd.TitleID)
	if !v4.HasFile || len(v4.Files) != 1 || v4.Files[0].RelativePath != "Example.2160p.mkv" {
		t.Fatalf("4k view = %+v, want its file", v4)
	}
	v4again := w.view(t, "movie-4k", uhd.TitleID)
	if v4again.Files[0].WireID != v4.Files[0].WireID || v4again.Slot.WireID != v4.Slot.WireID {
		t.Fatal("wire IDs must be stable across views")
	}
	v1080 := w.view(t, "movie-1080p", hd.TitleID)
	if v1080.HasFile || len(v1080.Files) != 0 {
		t.Fatalf("1080p view leaked sibling file: %+v", v1080)
	}

	// Label/profile change: never re-selects the slot, sibling untouched.
	if err := compat.RelabelPersonaSlot(t.Context(), w.run, w.ad, "movie-4k", uhd.TitleID, "FourKay", "uhd-profile"); err != nil {
		t.Fatal(err)
	}
	after := w.view(t, "movie-4k", uhd.TitleID)
	if after.Slot.Key != "uhd" || after.Slot.Label != "FourKay" || after.Slot.Profile != "uhd-profile" {
		t.Fatalf("relabelled 4k slot = %+v", after.Slot)
	}
	if sib := w.view(t, "movie-1080p", hd.TitleID); sib.Slot.Label == "FourKay" || sib.Slot.Profile == "uhd-profile" {
		t.Fatalf("sibling changed by relabel: %+v", sib.Slot)
	}
	if after.Slot.ID != uhd.Slot.ID || after.Slot.WireID != uhd.Slot.WireID {
		t.Fatal("relabel must keep slot identity and wire ID")
	}

	// 4K monitoring edit touches only the 4K slot. (Slots start
	// unmonitored: canonical policy refuses ordinary unmonitoring
	// as retirement_required, so the reachable edit is monitoring on.)
	if err := compat.SetPersonaSlotMonitored(t.Context(), w.run, w.ad, "movie-4k", uhd.TitleID, true); err != nil {
		t.Fatal(err)
	}
	if got := w.view(t, "movie-4k", uhd.TitleID); !got.Slot.Monitored {
		t.Fatal("4k slot not monitored after edit")
	}
	if got := w.view(t, "movie-1080p", hd.TitleID); got.Slot.Monitored {
		t.Fatal("1080p sibling monitoring changed by 4k edit")
	}
	// Case-insensitive persona key resolves the same slot.
	if got := w.view(t, "MOVIE-4K", uhd.TitleID); got.Slot.ID != uhd.Slot.ID {
		t.Fatalf("case-folded persona resolved slot %d, want %d", got.Slot.ID, uhd.Slot.ID)
	}

	// Episode monitoring reflects only the selected slot, state preserved.
	series := w.add(t, "series-4k", "tvdb:9001", "series", "Show")
	w.add(t, "series-1080p", "tvdb:9001", "series", "Show")
	ep := w.seedSeriesEpisode(t, series.TitleID)
	if err := compat.SetPersonaEpisodeMonitored(t.Context(), w.run, w.ad, "series-4k", series.TitleID, ep, false); err != nil {
		t.Fatal(err)
	}
	sv4 := w.view(t, "series-4k", series.TitleID)
	if len(sv4.Episodes) != 1 || sv4.Episodes[0].Monitored || sv4.Episodes[0].State != "live" {
		t.Fatalf("4k episode view = %+v, want unmonitored live episode of its slot", sv4.Episodes)
	}
	sv1080 := w.view(t, "series-1080p", series.TitleID)
	if len(sv1080.Episodes) != 1 || !sv1080.Episodes[0].Monitored || sv1080.Episodes[0].State != "missing" {
		t.Fatalf("1080p episode sibling changed: %+v", sv1080.Episodes)
	}
	if sv4.Episodes[0].ID != ep || sv4.Episodes[0].WireID <= 0 {
		t.Fatalf("episode wire identity = %+v", sv4.Episodes[0])
	}

	// Unknown persona and persona-without-slot refuse; neither creates a slot.
	_, err := compat.PersonaViewForTitle(t.Context(), w.run, "nope", uhd.TitleID)
	if !errors.Is(err, compat.ErrPersonaUnknown) {
		t.Fatalf("unknown persona err = %v", err)
	}
	otherMembership := w.add(t, "movie-1080p", "tmdb:604", "movie", "Other")
	otherID := otherMembership.TitleID
	_, err = compat.PersonaViewForTitle(t.Context(), w.run, "movie-4k", otherID)
	if !errors.Is(err, compat.ErrPersonaSlotMissing) {
		t.Fatalf("persona without slot err = %v, want slot-missing refusal", err)
	}
	if slots, err := w.lib.TitleSlots(t.Context(), library.TitleID(otherID)); err != nil || len(slots) != 1 {
		t.Fatalf("slot-missing view created a slot: %v slots err %v", slots, err)
	}
}

func TestCompatPersonaWireRefusalAfterAuth(t *testing.T) {
	w := newPersonaWorld(t)
	svc, err := compat.NewService()
	if err != nil {
		t.Fatal(err)
	}
	records := svc.Resolve("GET", "/api/v3/system/status")
	_, raw := issue(t, w.db, "owner", "admin")
	a, err := verify(t, w.db, raw)
	if err != nil {
		t.Fatal(err)
	}
	var refusal error
	w.q(t, func(q *storedb.Queries) error {
		refusal = svc.PersonaWireRefusal(t.Context(), q, a, records)
		return nil
	})
	if !errors.Is(refusal, compat.ErrWireBlocked) {
		t.Fatalf("valid authority refusal = %v, want wire-blocked (HZN-001)", refusal)
	}
	// Revoked key: authority recheck runs first and refuses as invalid.
	if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := compat.RevokeCompatKey(t.Context(), storedb.New(tx), raw, time.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	w.q(t, func(q *storedb.Queries) error {
		refusal = svc.PersonaWireRefusal(t.Context(), q, a, records)
		return nil
	})
	if !errors.Is(refusal, compat.ErrCompatKeyInvalid) {
		t.Fatalf("revoked authority refusal = %v, want invalid key", refusal)
	}
}
