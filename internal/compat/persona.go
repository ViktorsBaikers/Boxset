package compat

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// Persona refusals. Each names one recorded boundary in
// proof/reasons.json; a persona or slot is never guessed from a
// label, a profile or row order.
var (
	// ErrPersonaInvalid: the persona key is not 1-32 bytes of
	// [a-z0-9-] after case folding.
	ErrPersonaInvalid = errors.New("compat_persona_invalid")
	// ErrPersonaUnknown: no immutable persona row names the folded key.
	ErrPersonaUnknown = errors.New("compat_persona_unknown")
	// ErrPersonaSlotMissing: the persona's slot key has no slot on
	// the named title. Refusing creates nothing.
	ErrPersonaSlotMissing = errors.New("compat_persona_slot_missing")
)

// PersonaCanonical is the canonical identity seam a persona write
// goes through. Compat cannot import the library package (store's
// internal tests import compat, and library imports auth which
// imports store), so the caller injects the canonical writer with
// primitive signatures; title/slot creation is never duplicated
// here. The production adapter lands with the dispatch wiring.
type PersonaCanonical interface {
	ApplyPersona(ctx context.Context, libraryID int64, persona, metadataID, kind, name string) (titleID int64, slotIDs []int64, err error)
	RelabelSlot(ctx context.Context, slotID int64, label, profile string) error
	SetSlotMonitored(ctx context.Context, slotID int64, monitored bool) error
	SetEpisodeMonitored(ctx context.Context, slotID, episodeID int64, monitored bool) error
}

// PersonaTx runs fn inside one short write transaction. Persona
// operations are two-phase: the canonical write (its own
// transaction inside the canonical writer) never runs inside
// this transaction, and the wire-ID allocation phase never runs
// inside the canonical one. Holding the single writer across
// both would deadlock.
type PersonaTx func(ctx context.Context, fn func(*db.Queries) error) error

// PersonaSlot is one slot of a title as its persona sees it. Key is
// the immutable persona slot key; Label/Profile are mutable display
// policy and never select a slot.
type PersonaSlot struct {
	ID         int64
	WireID     int64
	Key        string
	Label      string
	Profile    string
	Monitored  bool
	MediaState string
	SizeBytes  int64
}

// PersonaFile is one file recorded for the selected slot only.
type PersonaFile struct {
	ID           int64
	WireID       int64
	RootKey      string
	RelativePath string
	SizeBytes    int64
}

// PersonaEpisode is one slot_episode row of the selected slot only.
type PersonaEpisode struct {
	ID        int64
	WireID    int64
	Season    int
	Number    int
	Monitored bool
	State     string
	SizeBytes int64
}

// PersonaMembership is the canonical title and the one intended
// slot an add through a persona landed on, with stable wire IDs.
type PersonaMembership struct {
	TitleID     int64
	TitleWireID int64
	Slot        PersonaSlot
}

// PersonaView is the selected slot's file and episode/monitoring
// projection for one title. Sibling slots contribute nothing.
type PersonaView struct {
	Persona     string
	SlotKey     string
	TitleID     int64
	TitleWireID int64
	Slot        PersonaSlot
	HasFile     bool
	Files       []PersonaFile
	Episodes    []PersonaEpisode
}

// FoldPersonaKey case-folds a persona key and checks the persona
// table's own format (1-32 bytes of [a-z0-9-]). Persona bases are
// case-insensitive; the stored key is lowercase.
func FoldPersonaKey(persona string) (string, error) {
	key := strings.ToLower(persona)
	if len(key) < 1 || len(key) > 32 {
		return "", fmt.Errorf("persona key length: %w", ErrPersonaInvalid)
	}
	for _, r := range key {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return "", fmt.Errorf("persona key character %q: %w", r, ErrPersonaInvalid)
		}
	}
	return key, nil
}

// ResolvePersonaSlotKey returns the immutable slot key a persona
// maps to. An unmapped persona is ErrPersonaUnknown, never a guess.
func ResolvePersonaSlotKey(ctx context.Context, q *db.Queries, persona string) (string, error) {
	key, err := FoldPersonaKey(persona)
	if err != nil {
		return "", err
	}
	slotKey, err := q.ReadPersonaSlotKey(ctx, key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("persona %q: %w", key, ErrPersonaUnknown)
	}
	if err != nil {
		return "", err
	}
	return slotKey, nil
}

func personaSlotRow(ctx context.Context, q *db.Queries, persona string, titleID int64) (string, db.ReadPersonaSlotRowRow, error) {
	slotKey, err := ResolvePersonaSlotKey(ctx, q, persona)
	if err != nil {
		return "", db.ReadPersonaSlotRowRow{}, err
	}
	row, err := q.ReadPersonaSlotRow(ctx, titleID, slotKey)
	if errors.Is(err, sql.ErrNoRows) {
		return "", db.ReadPersonaSlotRowRow{}, fmt.Errorf("persona %q slot %q title %d: %w", persona, slotKey, titleID, ErrPersonaSlotMissing)
	}
	if err != nil {
		return "", db.ReadPersonaSlotRowRow{}, err
	}
	return slotKey, row, nil
}

func toPersonaSlot(row db.ReadPersonaSlotRowRow) PersonaSlot {
	return PersonaSlot{
		ID: row.ID, Key: row.SlotKey, Label: row.Label, Profile: row.Profile,
		Monitored: row.Monitored == 1, MediaState: row.MediaState.String, SizeBytes: row.SizeBytes.Int64,
	}
}

// PersonaSlotForTitle resolves the persona's slot on one title
// without allocating wire IDs.
func PersonaSlotForTitle(ctx context.Context, q *db.Queries, persona string, titleID int64) (PersonaSlot, error) {
	_, row, err := personaSlotRow(ctx, q, persona, titleID)
	if err != nil {
		return PersonaSlot{}, err
	}
	return toPersonaSlot(row), nil
}

func wireSlot(ctx context.Context, q *db.Queries, slot PersonaSlot) (PersonaSlot, error) {
	id, err := AllocateWireID(ctx, q, "slot", slot.ID)
	if err != nil {
		return PersonaSlot{}, err
	}
	slot.WireID = id
	return slot, nil
}

func requireCanonical(c PersonaCanonical) error {
	if c == nil {
		return fmt.Errorf("canonical persona seam unavailable: %w", ErrWireBlocked)
	}
	return nil
}

func requireTx(run PersonaTx) error {
	if run == nil {
		return fmt.Errorf("persona transaction unavailable: %w", ErrWireBlocked)
	}
	return nil
}

// AddViaPersona adds (or reuses) a title through a persona: the
// canonical writer enrolls the title once and the persona's one
// slot, in either order. Wire IDs are then allocated once for the
// title and that slot in a separate short transaction; a replay
// returns the same IDs and creates nothing. A failed allocation
// leaves a replayable canonical enrollment, never a guessed
// identity.
func AddViaPersona(ctx context.Context, run PersonaTx, c PersonaCanonical, libraryID int64, persona, metadataID, kind, name string) (PersonaMembership, error) {
	key, err := FoldPersonaKey(persona)
	if err != nil {
		return PersonaMembership{}, err
	}
	if err := requireCanonical(c); err != nil {
		return PersonaMembership{}, err
	}
	if err := requireTx(run); err != nil {
		return PersonaMembership{}, err
	}
	titleID, slotIDs, err := c.ApplyPersona(ctx, libraryID, key, metadataID, kind, name)
	if err != nil {
		return PersonaMembership{}, err
	}
	if len(slotIDs) != 1 {
		return PersonaMembership{}, fmt.Errorf("persona %q selected %d slots, want exactly 1: %w", key, len(slotIDs), ErrWireBlocked)
	}
	var m PersonaMembership
	err = run(ctx, func(q *db.Queries) error {
		slot, err := PersonaSlotForTitle(ctx, q, key, titleID)
		if err != nil {
			return err
		}
		if slot.ID != slotIDs[0] {
			return fmt.Errorf("persona %q slot mismatch canonical %d readback %d: %w", key, slotIDs[0], slot.ID, ErrWireBlocked)
		}
		slot, err = wireSlot(ctx, q, slot)
		if err != nil {
			return err
		}
		titleWireID, err := AllocateWireID(ctx, q, "title", titleID)
		if err != nil {
			return err
		}
		m = PersonaMembership{TitleID: titleID, TitleWireID: titleWireID, Slot: slot}
		return nil
	})
	if err != nil {
		return PersonaMembership{}, err
	}
	return m, nil
}

// PersonaViewForTitle projects only the persona's slot for one
// title: its files (hasFile) and, for a series, its episode
// monitoring/state. Wire IDs for title, slot, files and episodes
// are allocated once and stable across views.
func PersonaViewForTitle(ctx context.Context, run PersonaTx, persona string, titleID int64) (PersonaView, error) {
	if err := requireTx(run); err != nil {
		return PersonaView{}, err
	}
	var view PersonaView
	err := run(ctx, func(q *db.Queries) error {
		folded, err := FoldPersonaKey(persona)
		if err != nil {
			return err
		}
		slotKey, row, err := personaSlotRow(ctx, q, folded, titleID)
		if err != nil {
			return err
		}
		slot, err := wireSlot(ctx, q, toPersonaSlot(row))
		if err != nil {
			return err
		}
		titleWireID, err := AllocateWireID(ctx, q, "title", titleID)
		if err != nil {
			return err
		}
		view = PersonaView{Persona: folded, SlotKey: slotKey, TitleID: titleID, TitleWireID: titleWireID, Slot: slot}
		files, err := q.ListPersonaSlotFiles(ctx, slot.ID)
		if err != nil {
			return err
		}
		for _, f := range files {
			wireID, err := AllocateWireID(ctx, q, "file", f.ID)
			if err != nil {
				return err
			}
			view.Files = append(view.Files, PersonaFile{
				ID: f.ID, WireID: wireID, RootKey: f.RootKey,
				RelativePath: f.RelativePath, SizeBytes: f.SizeBytes,
			})
		}
		view.HasFile = len(view.Files) > 0
		episodes, err := q.ListPersonaSlotEpisodes(ctx, slot.ID)
		if err != nil {
			return err
		}
		for _, e := range episodes {
			wireID, err := AllocateWireID(ctx, q, "episode", e.EpisodeID)
			if err != nil {
				return err
			}
			view.Episodes = append(view.Episodes, PersonaEpisode{
				ID: e.EpisodeID, WireID: wireID, Season: int(e.Season), Number: int(e.Number),
				Monitored: e.Monitored == 1, State: e.State, SizeBytes: e.SizeBytes,
			})
		}
		return nil
	})
	if err != nil {
		return PersonaView{}, err
	}
	return view, nil
}

// resolveSlotID reads the persona's slot id in a short read
// transaction, before any canonical write begins.
func resolveSlotID(ctx context.Context, run PersonaTx, persona string, titleID int64) (int64, error) {
	if err := requireTx(run); err != nil {
		return 0, err
	}
	var id int64
	err := run(ctx, func(q *db.Queries) error {
		slot, err := PersonaSlotForTitle(ctx, q, persona, titleID)
		id = slot.ID
		return err
	})
	return id, err
}

// RelabelPersonaSlot changes label/profile of the persona's slot
// on one title. The slot key and identity never change, so a
// relabel can never re-select a slot; siblings are untouched.
func RelabelPersonaSlot(ctx context.Context, run PersonaTx, c PersonaCanonical, persona string, titleID int64, label, profile string) error {
	if err := requireCanonical(c); err != nil {
		return err
	}
	slotID, err := resolveSlotID(ctx, run, persona, titleID)
	if err != nil {
		return err
	}
	return c.RelabelSlot(ctx, slotID, label, profile)
}

// SetPersonaSlotMonitored edits monitoring of the persona's slot
// only (the 4K edit in AC-002); the sibling slot is untouched.
func SetPersonaSlotMonitored(ctx context.Context, run PersonaTx, c PersonaCanonical, persona string, titleID int64, monitored bool) error {
	if err := requireCanonical(c); err != nil {
		return err
	}
	slotID, err := resolveSlotID(ctx, run, persona, titleID)
	if err != nil {
		return err
	}
	return c.SetSlotMonitored(ctx, slotID, monitored)
}

// SetPersonaEpisodeMonitored edits one episode's monitoring in
// the persona's slot only; episode state and size are preserved
// by the canonical writer.
func SetPersonaEpisodeMonitored(ctx context.Context, run PersonaTx, c PersonaCanonical, persona string, titleID, episodeID int64, monitored bool) error {
	if err := requireCanonical(c); err != nil {
		return err
	}
	slotID, err := resolveSlotID(ctx, run, persona, titleID)
	if err != nil {
		return err
	}
	return c.SetEpisodeMonitored(ctx, slotID, episodeID, monitored)
}
