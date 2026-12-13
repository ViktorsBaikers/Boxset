// Package collection builds the represented collection the spool
// serves: every field in testdata/represented-fields.json, read in
// one short transaction and returned as plain rows. The returned
// value holds no store handle, so a slow reader of the spool can
// never hold a DB snapshot (AC-016/AC-019).
package collection

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// Revision row names in the existing collection_revision table
// (migration 00005). No new table: the landed ordinal space is
// capped and the trigger migration is blocked (see the inventory).
const (
	RepresentedRevisionName = "compat-represented"
	EpochRevisionName       = "compat-spool-epoch"
)

// ErrPersonaUnknown: no persona row maps the key. Mirrors the
// compat package refusal; collection cannot import it (compat
// imports spool, and the handler seam wires the two), so the
// caller maps it back at the seam.
var ErrPersonaUnknown = errors.New("compat_persona_unknown")

// Tx runs fn inside one short transaction.
type Tx func(ctx context.Context, fn func(*db.Queries) error) error

// WireID allocates/looks up one stable wire ID (compat.AllocateWireID
// behind this seam; collection must not import compat).
type WireID func(ctx context.Context, q *db.Queries, kind string, canonicalID int64) (int64, error)

// RepresentedFile is one file of the persona slot.
type RepresentedFile struct {
	WireID       int64  `json:"wire_id"`
	RootKey      string `json:"root_key"`
	RelativePath string `json:"relative_path"`
	SizeBytes    int64  `json:"size_bytes"`
}

// RepresentedEpisode is one slot_episode of the persona slot.
type RepresentedEpisode struct {
	WireID    int64  `json:"wire_id"`
	Season    int64  `json:"season"`
	Number    int64  `json:"number"`
	Monitored bool   `json:"monitored"`
	State     string `json:"state"`
	SizeBytes int64  `json:"size_bytes"`
}

// RepresentedSlot is the persona's slot of one title. Every field
// is represented: a change to any of them must bump the revision.
type RepresentedSlot struct {
	WireID     int64                `json:"wire_id"`
	Key        string               `json:"key"`
	Label      string               `json:"label"`
	Profile    string               `json:"profile"`
	Monitored  bool                 `json:"monitored"`
	MediaState string               `json:"media_state"`
	SizeBytes  int64                `json:"size_bytes"`
	HasFile    bool                 `json:"has_file"`
	Files      []RepresentedFile    `json:"files"`
	Episodes   []RepresentedEpisode `json:"episodes"`
}

// RepresentedTitle is one title as the persona's slot represents it.
type RepresentedTitle struct {
	WireID     int64           `json:"wire_id"`
	MetadataID string          `json:"metadata_id"`
	Kind       string          `json:"kind"`
	Name       string          `json:"name"`
	Slot       RepresentedSlot `json:"slot"`
}

// EnsureRepresentedRevision creates the revision/epoch rows once,
// inside the caller's transaction. Readers never invent a bump.
func EnsureRepresentedRevision(ctx context.Context, q *db.Queries) error {
	for _, name := range []string{RepresentedRevisionName, EpochRevisionName} {
		if _, err := q.EnsureCollectionRevision(ctx, name); err != nil {
			return err
		}
	}
	return nil
}

// ReadRepresentedRevision returns the current represented revision
// and epoch. This is the repeat-poll fast path (AC-018): one
// indexed lookup per row name, no title rows read.
func ReadRepresentedRevision(ctx context.Context, q *db.Queries) (revision, epoch int64, err error) {
	if err := EnsureRepresentedRevision(ctx, q); err != nil {
		return 0, 0, err
	}
	revision, err = q.ReadCollectionRevision(ctx, RepresentedRevisionName)
	if err != nil {
		return 0, 0, err
	}
	epoch, err = q.ReadCollectionRevision(ctx, EpochRevisionName)
	return revision, epoch, err
}

// BumpRepresentedRevision advances the represented revision by one.
// Every represented-field mutation must call this in the SAME
// transaction as the mutation; progress-only writes (job rows,
// in-memory percentages) must not. A trigger-based bump is the
// blocked migration part (see inventory); until it lands, a writer
// that forgets the bump serves a stale spool, which the fresh-build
// oracle in tests proves detectable rather than hideable.
func BumpRepresentedRevision(ctx context.Context, q *db.Queries) error {
	n, err := q.BumpCollectionRevision(ctx, RepresentedRevisionName)
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("represented revision row missing (ensure first)")
	}
	return nil
}

// Build reads the persona's whole represented collection in ONE
// short transaction: revision first, then titles for the persona's
// slot key (never a label/profile guess), then per-slot files and
// episodes, allocating stable wire IDs once. The transaction ends
// before encoding or serving begins.
func Build(ctx context.Context, run Tx, wire WireID, persona string) ([]RepresentedTitle, int64, error) {
	if run == nil || wire == nil {
		return nil, 0, fmt.Errorf("collection build seam unavailable: %w", ErrPersonaUnknown)
	}
	key := strings.ToLower(persona)
	var (
		out      []RepresentedTitle
		revision int64
	)
	err := run(ctx, func(q *db.Queries) error {
		if err := EnsureRepresentedRevision(ctx, q); err != nil {
			return err
		}
		rev, err := q.ReadCollectionRevision(ctx, RepresentedRevisionName)
		if err != nil {
			return err
		}
		revision = rev
		slotKey, err := q.ReadPersonaSlotKey(ctx, key)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("persona %q: %w", key, ErrPersonaUnknown)
		}
		if err != nil {
			return err
		}
		rows, err := q.ListRepresentedTitles(ctx, slotKey)
		if err != nil {
			return err
		}
		out = make([]RepresentedTitle, 0, len(rows))
		for _, r := range rows {
			titleWire, err := wire(ctx, q, "title", r.ID)
			if err != nil {
				return err
			}
			slotWire, err := wire(ctx, q, "slot", r.SlotID)
			if err != nil {
				return err
			}
			t := RepresentedTitle{
				WireID: titleWire, MetadataID: r.MetadataID, Kind: r.Kind, Name: r.Name,
				Slot: RepresentedSlot{
					WireID: slotWire, Key: r.SlotKey, Label: r.Label, Profile: r.Profile,
					Monitored: r.Monitored == 1, MediaState: r.MediaState.String,
					SizeBytes: r.SizeBytes.Int64,
				},
			}
			files, err := q.ListPersonaSlotFiles(ctx, r.SlotID)
			if err != nil {
				return err
			}
			for _, f := range files {
				fw, err := wire(ctx, q, "file", f.ID)
				if err != nil {
					return err
				}
				t.Slot.Files = append(t.Slot.Files, RepresentedFile{
					WireID: fw, RootKey: f.RootKey, RelativePath: f.RelativePath, SizeBytes: f.SizeBytes,
				})
			}
			t.Slot.HasFile = len(t.Slot.Files) > 0
			episodes, err := q.ListPersonaSlotEpisodes(ctx, r.SlotID)
			if err != nil {
				return err
			}
			for _, e := range episodes {
				ew, err := wire(ctx, q, "episode", e.EpisodeID)
				if err != nil {
					return err
				}
				t.Slot.Episodes = append(t.Slot.Episodes, RepresentedEpisode{
					WireID: ew, Season: e.Season, Number: e.Number,
					Monitored: e.Monitored == 1, State: e.State, SizeBytes: e.SizeBytes,
				})
			}
			out = append(out, t)
		}
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	return out, revision, nil
}
