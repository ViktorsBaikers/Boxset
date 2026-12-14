// Package library owns canonical title and slot identity: one title per
// metadata_id, one slot per (title, slot_key), and the per-slot state that
// hangs off them. Every mutation is one store Write closure.
package library

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// Slot owners. Any other owner value is a connected instance id.
const (
	OwnerLocal      = "local"
	OwnerUnresolved = "unresolved"
)

const (
	kindMovie  = "movie"
	kindSeries = "series"
)

var (
	// ErrIdentityConflict is returned when an identity would merge or move: a
	// known source pointing elsewhere, a second source for one slot in one
	// instance, one metadata_id with two kinds, or a file path held by another
	// slot. Nothing it names is changed; an enrollment conflict leaves one hold
	// and an import conflict one per affected target.
	ErrIdentityConflict = errors.New("library: identity conflict")
	// ErrInvalidInput is returned before any write for malformed input.
	ErrInvalidInput = errors.New("library: invalid input")
	// ErrNotFound is returned when a named library, persona, slot or episode is absent.
	ErrNotFound = errors.New("library: not found")
	// ErrTagNotFound is returned when a named local tag is absent or not attached.
	ErrTagNotFound = errors.New("library: tag not found")
)

type (
	TitleID   int64
	LibraryID int64
	SlotID    int64
)

// Library is the identity and slot-state API over one store.
type Library struct {
	db *store.DB
	// Authorize runs the composition's use-time authority check inside each
	// mutating write transaction; nil leaves the owner open for test fixtures.
	Authorize func(ctx context.Context, tx *sql.Tx) error
}

// New returns a Library over db.
func New(db *store.DB) *Library { return &Library{db: db} }

// authorize runs the supplied use-time check inside tx.
func (l *Library) authorize(ctx context.Context, tx *sql.Tx) error {
	if l.Authorize == nil {
		return nil
	}
	return l.Authorize(ctx, tx)
}

// LibraryDefaults seed a slot when it is created. They never change a slot afterwards.
type LibraryDefaults struct {
	Monitored      bool
	NamingLanguage string
	SearchLanguage string
	Profile        string
}

// TemplateSlot is one slot key a library selects for every title added to it.
type TemplateSlot struct {
	Key     string
	Primary bool
}

// LibrarySpec describes a new library. With no Primary template slot the first one is primary.
type LibrarySpec struct {
	Name     string
	Defaults LibraryDefaults
	Template []TemplateSlot
}

// MembershipRequest adds a title to a library through the library's template.
type MembershipRequest struct {
	LibraryID  LibraryID
	MetadataID string
	Kind       string
	Name       string
}

// PersonaRequest adds a title through a persona's slot key; LibraryID supplies
// the defaults for a slot the persona creates and the membership it records.
type PersonaRequest struct {
	LibraryID  LibraryID
	Persona    string
	MetadataID string
	Kind       string
	Name       string
}

// SourceRecord is one title of a connected instance. It represents the slot SlotKey.
type SourceRecord struct {
	InstanceID string
	SourceID   string
	LibraryID  LibraryID
	MetadataID string
	Kind       string
	Name       string
	SlotKey    string
}

// PolicyDiff reports a reused slot whose explicit policy differs from the
// defaults of the library that selected it. The slot is left as it is.
type PolicyDiff struct {
	SlotID SlotID
	Field  string
	Have   string
	Want   string
}

// MembershipResult lists the slots the request selected (primary key first,
// then template order). Created reports a new title row.
type MembershipResult struct {
	TitleID     TitleID
	SlotIDs     []SlotID
	Created     bool
	PolicyDiffs []PolicyDiff
}

// ImportResult reports the title and the one slot a source record maps to.
// Pause is set, and TitleID and SlotID are 0, when the record is an identity
// conflict (the call also returns ErrIdentityConflict).
type ImportResult struct {
	TitleID      TitleID
	SlotID       SlotID
	TitleCreated bool
	SlotCreated  bool
	Pause        *Pause
}

// Slot is one wanted version of a title. MediaState and SizeBytes describe a
// movie slot and are zero on a series slot.
type Slot struct {
	ID             SlotID
	TitleID        TitleID
	Key            string
	Label          string
	Profile        string
	Primary        bool
	Owner          string
	Monitored      bool
	NamingLanguage string
	SearchLanguage string
	MediaState     string
	SizeBytes      int64
}

// ListQuery selects one page of canonical titles. A zero value means 50 rows,
// every library, both kinds, sorted by id. Sort is "id" or "kind"; the empty
// sort is "id". Name is never a sort key.
type ListQuery struct {
	Limit     int
	LibraryID LibraryID
	Kind      string
	Sort      string
	Desc      bool
	After     *ListCursor
}

// ListItem is one canonical title of a page. Overlapping memberships, repeated
// names and aliases never make a second row. MetadataID or Name is empty only
// when its unavailable flag is set; empty never stands for a missing value.
type ListItem struct {
	ID                  TitleID
	MetadataID          string
	MetadataUnavailable bool
	Kind                string
	Name                string
	NameUnavailable     bool
}

// ListPage is one page and the snapshot it came from. Total counts the current
// filter, not the page. Next is nil on the last page, including an empty one.
// Changed reports that the collection moved after the cursor's page, so a
// consumer continues the keyset walk and refreshes when it likes.
type ListPage struct {
	Items              []ListItem
	Total              int64
	Next               *ListCursor
	CollectionRevision int64
	Changed            bool
}

// ListCursor is the opaque continuation of a page. Only the value a page
// returned is usable; the zero value and any other token are refused.
type ListCursor struct{ token string }

// ListCursorStale is returned for a cursor of another installation, restore
// epoch or schema, or one issued under another cursor contract or projection.
// Reason is the fixed cause; the caller restarts the list.
type ListCursorStale struct{ Reason string }

func (e ListCursorStale) Error() string { return "library: cursor stale: " + e.Reason }

// LibraryInfo is one configured library, the identity an add resolves.
type LibraryInfo struct {
	ID   LibraryID
	Name string
}

// ListLibraries returns every configured library in id order.
func (l *Library) ListLibraries(ctx context.Context) ([]LibraryInfo, error) {
	var out []LibraryInfo
	err := l.db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, name FROM library ORDER BY id`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var info LibraryInfo
			if err := rows.Scan(&info.ID, &info.Name); err != nil {
				return err
			}
			out = append(out, info)
		}
		return rows.Err()
	})
	return out, err
}

// AddLibrary creates a library with its template.
func (l *Library) AddLibrary(ctx context.Context, spec LibrarySpec) (LibraryID, error) {
	var id LibraryID
	err := l.db.Write(ctx, func(tx *sql.Tx) error {
		var err error
		id, err = addLibraryTx(ctx, tx, spec)
		return err
	})
	if err != nil {
		return 0, err
	}
	return id, nil
}

// addLibraryTx inserts the library and its validated template in tx.
func addLibraryTx(ctx context.Context, tx *sql.Tx, spec LibrarySpec) (LibraryID, error) {
	tpl, err := spec.validate()
	if err != nil {
		return 0, err
	}
	d := spec.Defaults
	res, err := tx.ExecContext(ctx, `INSERT INTO library
		(name, default_monitored, default_naming_language, default_search_language, default_profile)
		VALUES (?, ?, ?, ?, ?)`, spec.Name, b2i(d.Monitored), d.NamingLanguage, d.SearchLanguage, d.Profile)
	if err != nil {
		return 0, err
	}
	n, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	for _, t := range tpl {
		if _, err := tx.ExecContext(ctx, `INSERT INTO library_template (library_id, slot_key, is_primary) VALUES (?, ?, ?)`,
			n, t.Key, b2i(t.Primary)); err != nil {
			return 0, err
		}
	}
	return LibraryID(n), nil
}

// AddPersona maps a persona to a slot key. The mapping is immutable: the same
// pair is a no-op and a different key for the persona is ErrIdentityConflict.
func (l *Library) AddPersona(ctx context.Context, persona, slotKey string) error {
	if err := checkKey("persona", persona); err != nil {
		return err
	}
	if err := checkKey("slot_key", slotKey); err != nil {
		return err
	}
	return l.db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO persona (key, slot_key) VALUES (?, ?) ON CONFLICT (key) DO NOTHING`, persona, slotKey)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 1 {
			return err
		}
		var have string
		if err := tx.QueryRowContext(ctx, `SELECT slot_key FROM persona WHERE key = ?`, persona).Scan(&have); err != nil {
			return err
		}
		if have != slotKey {
			return fmt.Errorf("%w: persona %q maps to slot key %q, not %q", ErrIdentityConflict, persona, have, slotKey)
		}
		return nil
	})
}

// AddMembership reuses the title with req.MetadataID (or creates it), reuses
// each template slot by (title, slot_key) and creates the missing ones from
// the library defaults with owner local. A metadata id that already exists as
// the other kind is ErrIdentityConflict: one title-wide identity_conflict hold
// is committed, so every slot of that title pauses, and nothing else changes.
func (l *Library) AddMembership(ctx context.Context, req MembershipRequest) (MembershipResult, error) {
	if err := checkTitle(req.MetadataID, req.Kind, req.Name); err != nil {
		return MembershipResult{}, err
	}
	var res MembershipResult
	var conflict error
	err := l.db.Write(ctx, func(tx *sql.Tx) error {
		def, err := loadDefaults(ctx, tx, req.LibraryID)
		if err != nil {
			return err
		}
		keys, err := templateKeys(ctx, tx, req.LibraryID)
		if err != nil {
			return err
		}
		var refs []slotRef
		res, refs, err = enroll(ctx, tx, req.LibraryID, def, req.MetadataID, req.Kind, req.Name, keys, OwnerLocal)
		if err == nil {
			var created []SlotID
			for _, r := range refs {
				if r.created {
					created = append(created, r.id)
				}
			}
			err = applyAnimeDefaults(ctx, tx, req.LibraryID, int64(res.TitleID), created)
		}
		if errors.Is(err, ErrIdentityConflict) {
			conflict = err // returned after the commit, so enroll's hold persists
			return nil
		}
		return err
	})
	if err != nil {
		return MembershipResult{}, err
	}
	if conflict != nil {
		return MembershipResult{}, conflict
	}
	return res, nil
}

// ApplyPersona is AddMembership for the one slot key the persona maps to. A
// metadata id that already exists as the other kind is ErrIdentityConflict
// with the same one committed title-wide hold.
func (l *Library) ApplyPersona(ctx context.Context, req PersonaRequest) (MembershipResult, error) {
	if err := checkKey("persona", req.Persona); err != nil {
		return MembershipResult{}, err
	}
	if err := checkTitle(req.MetadataID, req.Kind, req.Name); err != nil {
		return MembershipResult{}, err
	}
	var res MembershipResult
	var conflict error
	err := l.db.Write(ctx, func(tx *sql.Tx) error {
		def, err := loadDefaults(ctx, tx, req.LibraryID)
		if err != nil {
			return err
		}
		var key string
		if err := tx.QueryRowContext(ctx, `SELECT slot_key FROM persona WHERE key = ?`, req.Persona).Scan(&key); err != nil {
			return notFound(err, "persona "+strconv.Quote(req.Persona))
		}
		var refs []slotRef
		res, refs, err = enroll(ctx, tx, req.LibraryID, def, req.MetadataID, req.Kind, req.Name, []string{key}, OwnerLocal)
		if err == nil {
			var created []SlotID
			for _, r := range refs {
				if r.created {
					created = append(created, r.id)
				}
			}
			err = applyAnimeDefaults(ctx, tx, req.LibraryID, int64(res.TitleID), created)
		}
		if errors.Is(err, ErrIdentityConflict) {
			conflict = err // returned after the commit, so enroll's hold persists
			return nil
		}
		return err
	})
	if err != nil {
		return MembershipResult{}, err
	}
	if conflict != nil {
		return MembershipResult{}, conflict
	}
	return res, nil
}

// ImportSource maps one source title of a connected instance to its slot. A
// new slot starts unresolved; an existing slot keeps its owner. A known source
// that points elsewhere, a second source for one slot in one instance, and a
// metadata id that already exists as the other kind are identity conflicts:
// one identity_conflict hold per source and affected target is recorded (a
// replay adds none): the slot, or for a kind clash the whole title, that the conflict
// affects so that acquiring it pauses. A known source remapped to a metadata
// id that exists as the other kind affects two targets: its mapped slot and
// that whole title, both held in the one commit. The result carries the Pause
// (for that remap the source_remapped one) and the error wraps
// ErrIdentityConflict. No title, slot, sync_map or owner row changes.
// Replaying a mapped record changes no title, slot, sync_map or owner row; it
// only adds that library's membership when missing.
func (l *Library) ImportSource(ctx context.Context, rec SourceRecord) (ImportResult, error) {
	if err := rec.validate(); err != nil {
		return ImportResult{}, err
	}
	var out ImportResult
	var conflict error
	err := l.db.Write(ctx, func(tx *sql.Tx) error {
		def, err := loadDefaults(ctx, tx, rec.LibraryID)
		if err != nil {
			return err
		}
		// pause commits the hold and reports the conflict after the commit. The
		// hold names the affected title and slot (0 for none) so evaluateSlot finds it.
		pause := func(cause, msg string, title, slot int64, extra map[string]string) error {
			params := map[string]string{
				"cause": cause, "instance": rec.InstanceID, "source_kind": rec.Kind, "source_id": rec.SourceID,
				"metadata_id": rec.MetadataID, "slot_key": rec.SlotKey,
			}
			maps.Copy(params, extra)
			scope := fmt.Sprintf("import:%s/%s/%s@title:%d", rec.InstanceID, rec.Kind, rec.SourceID, title) // one hold per source and affected target
			if slot != 0 {
				scope = fmt.Sprintf("import:%s/%s/%s@slot:%d", rec.InstanceID, rec.Kind, rec.SourceID, slot)
			}
			if err := putHold(ctx, tx, ReasonIdentityConflict, scope, TitleID(title), SlotID(slot), params); err != nil {
				return err
			}
			out = ImportResult{Pause: &Pause{Reason: ReasonIdentityConflict, Params: params}}
			conflict = fmt.Errorf("%w: %s", ErrIdentityConflict, msg)
			return nil
		}
		var titleID, slotID int64
		var metadataID sql.NullString
		var kind, slotKey string
		err = tx.QueryRowContext(ctx, `SELECT m.title_id, m.slot_id, t.metadata_id, t.kind, s.slot_key
			FROM sync_map m JOIN title t ON t.id = m.title_id JOIN slot s ON s.id = m.slot_id
			WHERE m.instance_id = ? AND m.source_kind = ? AND m.source_id = ?`,
			rec.InstanceID, rec.Kind, rec.SourceID).Scan(&titleID, &slotID, &metadataID, &kind, &slotKey)
		switch {
		case err == nil:
			if !metadataID.Valid {
				return pause("source_unavailable",
					fmt.Sprintf("mapped title %d has no metadata id", titleID),
					titleID, slotID, nil)
			}
			if metadataID.String != rec.MetadataID || kind != rec.Kind || slotKey != rec.SlotKey {
				// The destination may independently be the other kind, which conflicts with
				// its whole title. Its hold goes first so that the Pause and error the
				// second pause leaves in out and conflict are the source_remapped ones.
				var otherTitle int64
				var otherKind string
				switch err := tx.QueryRowContext(ctx, `SELECT id, kind FROM title WHERE metadata_id = ?`, rec.MetadataID).Scan(&otherTitle, &otherKind); {
				case err == nil && otherKind != rec.Kind:
					if err := pause("title_kind_mismatch",
						fmt.Sprintf("%s is a %s, not a %s", rec.MetadataID, otherKind, rec.Kind),
						otherTitle, 0, map[string]string{"mapped_kind": otherKind}); err != nil {
						return err
					}
				case err != nil && !errors.Is(err, sql.ErrNoRows):
					return err
				}
				return pause("source_remapped",
					fmt.Sprintf("%s source %s of %s maps to %s/%s, not %s/%s", rec.Kind, rec.SourceID, rec.InstanceID, metadataID.String, slotKey, rec.MetadataID, rec.SlotKey),
					titleID, slotID, map[string]string{"mapped_metadata_id": metadataID.String, "mapped_slot_key": slotKey})
			}
			if _, err := addMembership(ctx, tx, rec.LibraryID, titleID); err != nil {
				return err
			}
			out = ImportResult{TitleID: TitleID(titleID), SlotID: SlotID(slotID)}
			return nil
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		// New source. The metadata id may already be the other kind: that conflicts with
		// the whole title, whether or not this instance already maps the slot it names.
		var otherTitle int64
		var otherKind string
		err = tx.QueryRowContext(ctx, `SELECT id, kind FROM title WHERE metadata_id = ?`, rec.MetadataID).Scan(&otherTitle, &otherKind)
		switch {
		case err == nil && otherKind != rec.Kind:
			return pause("title_kind_mismatch",
				fmt.Sprintf("%s is a %s, not a %s", rec.MetadataID, otherKind, rec.Kind),
				otherTitle, 0, map[string]string{"mapped_kind": otherKind})
		case err != nil && !errors.Is(err, sql.ErrNoRows):
			return err
		}
		// The slot it names may already be mapped from another source of this instance.
		var heldBy string
		var heldTitle, heldSlot int64
		err = tx.QueryRowContext(ctx, `SELECT m.source_id, m.title_id, m.slot_id FROM sync_map m
			JOIN slot s ON s.id = m.slot_id JOIN title t ON t.id = s.title_id
			WHERE m.instance_id = ? AND t.metadata_id = ? AND s.slot_key = ?`,
			rec.InstanceID, rec.MetadataID, rec.SlotKey).Scan(&heldBy, &heldTitle, &heldSlot)
		switch {
		case err == nil:
			return pause("slot_has_source",
				fmt.Sprintf("slot %s/%s already has a source in %s", rec.MetadataID, rec.SlotKey, rec.InstanceID),
				heldTitle, heldSlot, map[string]string{"mapped_source_id": heldBy})
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		res, refs, err := enroll(ctx, tx, rec.LibraryID, def, rec.MetadataID, rec.Kind, rec.Name, []string{rec.SlotKey}, OwnerUnresolved)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO sync_map (instance_id, source_kind, source_id, title_id, slot_id) VALUES (?, ?, ?, ?, ?)`,
			rec.InstanceID, rec.Kind, rec.SourceID, int64(res.TitleID), int64(refs[0].id)); err != nil {
			return err
		}
		out = ImportResult{TitleID: res.TitleID, SlotID: refs[0].id, TitleCreated: res.Created, SlotCreated: refs[0].created}
		return nil
	})
	if err != nil {
		return ImportResult{}, err
	}
	return out, conflict
}

// SetLibraryDefaults changes the defaults of slots created from now on. No existing slot changes.
func (l *Library) SetLibraryDefaults(ctx context.Context, id LibraryID, d LibraryDefaults) error {
	if err := d.validate(); err != nil {
		return err
	}
	return l.db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE library SET default_monitored = ?, default_naming_language = ?,
			default_search_language = ?, default_profile = ? WHERE id = ?`,
			b2i(d.Monitored), d.NamingLanguage, d.SearchLanguage, d.Profile, int64(id))
		return needRow(res, err, "library "+strconv.FormatInt(int64(id), 10))
	})
}

// RelabelSlot changes a slot's mutable label and profile through the one
// canonical explicit-policy writer, so a relabel advances the same slot
// policy revision every other writer CASes against. Its id and key never
// change. The profile text is not resolved here: this legacy internal path
// keeps its historical text-only validation, while the public patch paths
// validate the name at the profile owner.
func (l *Library) RelabelSlot(ctx context.Context, id SlotID, label, profile string) error {
	if err := checkText("label", label, maxText); err != nil {
		return err
	}
	if err := checkText("profile", profile, maxText); err != nil {
		return err
	}
	requestID, err := randomRequestID()
	if err != nil {
		return err
	}
	patch := VersionPatch{RequestID: requestID, Label: &label, ProfileName: &profile}
	return l.db.Write(ctx, func(tx *sql.Tx) error {
		_, _, _, err := l.patchVersionTx(ctx, tx, id, patch, false)
		return err
	})
}

// TitleSlots returns the slots of a title in creation order.
func (l *Library) TitleSlots(ctx context.Context, id TitleID) ([]Slot, error) {
	var out []Slot
	err := l.db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, title_id, slot_key, label, profile, is_primary, owner, monitored,
			naming_language, search_language, media_state, size_bytes FROM slot WHERE title_id = ? ORDER BY id`, int64(id))
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var s Slot
			var state sql.NullString
			var size sql.NullInt64
			if err := rows.Scan(&s.ID, &s.TitleID, &s.Key, &s.Label, &s.Profile, &s.Primary, &s.Owner, &s.Monitored,
				&s.NamingLanguage, &s.SearchLanguage, &state, &size); err != nil {
				return err
			}
			s.MediaState, s.SizeBytes = state.String, size.Int64
			out = append(out, s)
		}
		return rows.Err()
	})
	return out, err
}

type slotRef struct {
	id      SlotID
	created bool
}

// enroll upserts the title, reuses or creates one slot per key, and records
// the library membership. The kind mismatch, its only ErrIdentityConflict, is
// found before any title, slot or membership write. It records one title-wide
// identity_conflict hold, whichever caller asks and whichever library, so
// every slot of the title pauses and a replay adds none. A failing hold write
// is returned as itself. The caller returns the conflict after its Write has
// committed, so the hold persists.
func enroll(ctx context.Context, tx *sql.Tx, lib LibraryID, def LibraryDefaults, metadataID, kind, name string, keys []string, owner string) (MembershipResult, []slotRef, error) {
	var res MembershipResult
	var tid int64
	var have string
	err := tx.QueryRowContext(ctx, `SELECT id, kind FROM title WHERE metadata_id = ?`, metadataID).Scan(&tid, &have)
	if err == nil {
		if have != kind {
			params := map[string]string{"cause": "title_kind_mismatch", "metadata_id": metadataID, "kind": kind, "mapped_kind": have}
			if err := putHold(ctx, tx, ReasonIdentityConflict, fmt.Sprintf("enroll@title:%d", tid), TitleID(tid), 0, params); err != nil {
				return res, nil, err
			}
			return res, nil, fmt.Errorf("%w: %s is a %s, not a %s", ErrIdentityConflict, metadataID, have, kind)
		}
	} else if errors.Is(err, sql.ErrNoRows) {
		r, err := tx.ExecContext(ctx, `INSERT INTO title (metadata_id, kind, name) VALUES (?, ?, ?)`, metadataID, kind, name)
		if err != nil {
			return res, nil, err
		}
		if tid, err = r.LastInsertId(); err != nil {
			return res, nil, err
		}
		res.Created = true
	} else {
		return res, nil, err
	}
	res.TitleID = TitleID(tid)

	refs := make([]slotRef, 0, len(keys))
	for _, key := range keys {
		ref, diffs, err := ensureSlot(ctx, tx, tid, kind, key, def, owner)
		if err != nil {
			return res, nil, err
		}
		refs = append(refs, ref)
		res.SlotIDs = append(res.SlotIDs, ref.id)
		res.PolicyDiffs = append(res.PolicyDiffs, diffs...)
	}
	if _, err := addMembership(ctx, tx, lib, tid); err != nil {
		return res, nil, err
	}
	return res, refs, nil
}

// ensureSlot reuses the slot by (title, key) only; defaults apply only to a new slot.
func ensureSlot(ctx context.Context, tx *sql.Tx, titleID int64, kind, key string, def LibraryDefaults, owner string) (slotRef, []PolicyDiff, error) {
	var s Slot
	err := tx.QueryRowContext(ctx, `SELECT id, profile, monitored, naming_language, search_language
		FROM slot WHERE title_id = ? AND slot_key = ?`, titleID, key).
		Scan(&s.ID, &s.Profile, &s.Monitored, &s.NamingLanguage, &s.SearchLanguage)
	if err == nil {
		var diffs []PolicyDiff
		add := func(field, have, want string) {
			if have != want {
				diffs = append(diffs, PolicyDiff{SlotID: s.ID, Field: field, Have: have, Want: want})
			}
		}
		add("monitored", strconv.FormatBool(s.Monitored), strconv.FormatBool(def.Monitored))
		add("naming_language", s.NamingLanguage, def.NamingLanguage)
		add("search_language", s.SearchLanguage, def.SearchLanguage)
		add("profile", s.Profile, def.Profile)
		return slotRef{id: s.ID}, diffs, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return slotRef{}, nil, err
	}
	// The first slot of a title is its primary; later slots never take it over.
	res, err := tx.ExecContext(ctx, `INSERT INTO slot (title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language)
		VALUES (?, ?, ?, ?, NOT EXISTS (SELECT 1 FROM slot WHERE title_id = ? AND is_primary = 1), ?, ?, ?, ?)`,
		titleID, key, key, def.Profile, titleID, owner, b2i(def.Monitored), def.NamingLanguage, def.SearchLanguage)
	if err != nil {
		return slotRef{}, nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return slotRef{}, nil, err
	}
	if err := initSlotState(ctx, tx, id, titleID, kind); err != nil {
		return slotRef{}, nil, err
	}
	return slotRef{id: SlotID(id), created: true}, nil, nil
}

// RequestSelection is one member's public, source-qualified selection:
// a metadata title, its kind and display name, and the slot key it asks
// for. It carries no canonical title or slot identity.
type RequestSelection struct {
	MetadataID string
	Kind       string
	Name       string
	SlotKey    string
}

// RequestIdentity is the canonical identity enrolled for one selection.
type RequestIdentity struct {
	TitleID TitleID
	SlotID  SlotID
	Created bool
}

// ResolveRequestIdentityTx enrolls (or reuses) the canonical title and
// slot for sel inside the caller's transaction, under request-only
// authority: slot defaults come from the primary library when one is
// configured, otherwise passive defaults seed a new slot. No library
// membership, monitoring grant or owner transfer is implied; a kind
// mismatch is ErrIdentityConflict with no write by this participant.
func ResolveRequestIdentityTx(ctx context.Context, tx *sql.Tx, sel RequestSelection) (RequestIdentity, error) {
	if err := checkTitle(sel.MetadataID, sel.Kind, sel.Name); err != nil {
		return RequestIdentity{}, err
	}
	if err := checkKey("slot_key", sel.SlotKey); err != nil {
		return RequestIdentity{}, err
	}
	def := LibraryDefaults{Monitored: false, NamingLanguage: "en", SearchLanguage: "en", Profile: "default"}
	var libID int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM library ORDER BY id LIMIT 1`).Scan(&libID)
	if err == nil {
		def, err = loadDefaults(ctx, tx, LibraryID(libID))
		if err != nil {
			return RequestIdentity{}, err
		}
		// Request-only enrollment never grants monitoring by itself.
		def.Monitored = false
	} else if !errors.Is(err, sql.ErrNoRows) {
		return RequestIdentity{}, err
	}
	var tid int64
	var have string
	created := false
	err = tx.QueryRowContext(ctx, `SELECT id, kind FROM title WHERE metadata_id = ?`, sel.MetadataID).Scan(&tid, &have)
	if err == nil {
		if have != sel.Kind {
			return RequestIdentity{}, fmt.Errorf("%w: %s is a %s, not a %s", ErrIdentityConflict, sel.MetadataID, have, sel.Kind)
		}
	} else if errors.Is(err, sql.ErrNoRows) {
		r, err := tx.ExecContext(ctx, `INSERT INTO title (metadata_id, kind, name) VALUES (?, ?, ?)`, sel.MetadataID, sel.Kind, sel.Name)
		if err != nil {
			return RequestIdentity{}, err
		}
		if tid, err = r.LastInsertId(); err != nil {
			return RequestIdentity{}, err
		}
		created = true
	} else {
		return RequestIdentity{}, err
	}
	ref, _, err := ensureSlot(ctx, tx, tid, sel.Kind, sel.SlotKey, def, "local")
	if err != nil {
		return RequestIdentity{}, err
	}
	return RequestIdentity{TitleID: TitleID(tid), SlotID: ref.id, Created: created || ref.created}, nil
}

func addMembership(ctx context.Context, tx *sql.Tx, lib LibraryID, titleID int64) (bool, error) {
	res, err := tx.ExecContext(ctx, `INSERT INTO library_title (library_id, title_id) VALUES (?, ?) ON CONFLICT DO NOTHING`, int64(lib), titleID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	// Every writer of a movie membership also records the management rows the
	// same membership needs; the default policy copies the current primary slot
	// and never bumps a row that already exists.
	var kind string
	if err := tx.QueryRowContext(ctx, `SELECT kind FROM title WHERE id = ?`, titleID).Scan(&kind); err != nil {
		return false, err
	}
	if kind != kindMovie {
		return n > 0, nil
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO movie_membership (library_id, title_id, added_at)
		VALUES (?, ?, strftime('%s','now')) ON CONFLICT DO NOTHING`, int64(lib), titleID); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO movie_policy
		(title_id, profile, monitored, minimum_availability, revision, created_at)
		SELECT ?, s.profile, s.monitored, 'released', 1, strftime('%s','now')
		FROM slot s WHERE s.title_id = ? AND s.is_primary = 1
		ON CONFLICT (title_id) DO NOTHING`, titleID, titleID); err != nil {
		return false, err
	}
	return n > 0, nil
}

func loadDefaults(ctx context.Context, tx *sql.Tx, id LibraryID) (LibraryDefaults, error) {
	var d LibraryDefaults
	err := tx.QueryRowContext(ctx, `SELECT default_monitored, default_naming_language, default_search_language, default_profile
		FROM library WHERE id = ?`, int64(id)).Scan(&d.Monitored, &d.NamingLanguage, &d.SearchLanguage, &d.Profile)
	return d, notFound(err, "library "+strconv.FormatInt(int64(id), 10))
}

// templateKeys returns the library's slot keys, primary first, then insertion order.
func templateKeys(ctx context.Context, tx *sql.Tx, id LibraryID) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT slot_key FROM library_template WHERE library_id = ? ORDER BY is_primary DESC, rowid`, int64(id))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		keys = append(keys, k)
	}
	return keys, rows.Err()
}

func notFound(err error, what string) error {
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: %s", ErrNotFound, what)
	}
	return err
}

// needRow turns an UPDATE that matched nothing into ErrNotFound.
func needRow(res sql.Result, err error, what string) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("%w: %s", ErrNotFound, what)
	}
	return nil
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Input validation: every check runs before the first write.

const (
	maxText     = 64
	maxName     = 256
	maxTemplate = 16
)

func invalid(field, why string) error { return fmt.Errorf("%w: %s %s", ErrInvalidInput, field, why) }

// checkText accepts 1..max bytes of valid UTF-8 without control characters.
func checkText(field, s string, max int) error {
	if len(s) == 0 || len(s) > max {
		return invalid(field, "must be 1-"+strconv.Itoa(max)+" bytes")
	}
	if !utf8.ValidString(s) {
		return invalid(field, "is not valid UTF-8")
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return invalid(field, "has a control character")
		}
	}
	return nil
}

// checkToken accepts 1..max bytes drawn from ASCII letters and digits plus extra.
func checkToken(field, s string, max int, lower bool, extra string) error {
	if len(s) == 0 || len(s) > max {
		return invalid(field, "must be 1-"+strconv.Itoa(max)+" bytes")
	}
	for i := range len(s) {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'z') && (lower || c < 'A' || c > 'Z') && strings.IndexByte(extra, c) < 0 {
			return invalid(field, "has a character outside its alphabet")
		}
	}
	return nil
}

// checkKey is the slot_key and persona key format: 1-32 bytes of [a-z0-9-].
func checkKey(field, s string) error { return checkToken(field, s, 32, true, "-") }

// checkMetadataID accepts "<provider>:<id>", e.g. "tmdb:603".
func checkMetadataID(s string) error {
	provider, id, ok := strings.Cut(s, ":")
	if !ok {
		return invalid("metadata_id", "must be <provider>:<id>")
	}
	if err := checkToken("metadata_id provider", provider, 16, true, ""); err != nil {
		return err
	}
	return checkToken("metadata_id value", id, 48, false, "_-")
}

func checkKind(s string) error {
	if s != kindMovie && s != kindSeries {
		return invalid("kind", "must be movie or series")
	}
	return nil
}

func checkTitle(metadataID, kind, name string) error {
	if err := checkMetadataID(metadataID); err != nil {
		return err
	}
	if err := checkKind(kind); err != nil {
		return err
	}
	return checkText("name", name, maxName)
}

func (d LibraryDefaults) validate() error {
	for _, f := range []struct{ name, v string }{
		{"naming_language", d.NamingLanguage}, {"search_language", d.SearchLanguage}, {"profile", d.Profile},
	} {
		if err := checkText(f.name, f.v, maxText); err != nil {
			return err
		}
	}
	return nil
}

// validate checks the spec and returns the template with a primary marked.
func (s LibrarySpec) validate() ([]TemplateSlot, error) {
	if err := checkText("name", s.Name, maxText); err != nil {
		return nil, err
	}
	if err := s.Defaults.validate(); err != nil {
		return nil, err
	}
	return s.validateTemplatesOnly()
}

// instance ids share the owner column with "local" and "unresolved".
func (r SourceRecord) validate() error {
	if err := checkToken("instance_id", r.InstanceID, maxText, false, "._-"); err != nil {
		return err
	}
	if r.InstanceID == OwnerLocal || r.InstanceID == OwnerUnresolved {
		return invalid("instance_id", "is a reserved owner")
	}
	if err := checkToken("source_id", r.SourceID, maxText, false, "._-"); err != nil {
		return err
	}
	if err := checkKey("slot_key", r.SlotKey); err != nil {
		return err
	}
	return checkTitle(r.MetadataID, r.Kind, r.Name)
}
