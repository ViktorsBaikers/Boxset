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
	"strconv"
)

// ErrRevisionConflict is returned when an update names a stale configuration
// revision. Nothing is changed.
var ErrRevisionConflict = errors.New("library: revision conflict")

// ErrRequestConflict is returned when a request id is replayed with a
// different payload. Nothing is changed.
var ErrRequestConflict = errors.New("library: request conflict")

// CreationDefaults seed a slot when it is created. They never change an
// existing slot. ProfileName is the canonical profile name stored on the
// slot; no profile id or revision shadow is kept.
type CreationDefaults struct {
	Monitored      bool   `json:"monitored"`
	ProfileName    string `json:"profileName"`
	NamingLanguage string `json:"namingLanguage"`
	SearchLanguage string `json:"searchLanguage"`
}

func (d CreationDefaults) libraryDefaults() LibraryDefaults {
	return LibraryDefaults{Monitored: d.Monitored, NamingLanguage: d.NamingLanguage, SearchLanguage: d.SearchLanguage, Profile: d.ProfileName}
}

func defaultsOf(d LibraryDefaults) CreationDefaults {
	return CreationDefaults{Monitored: d.Monitored, ProfileName: d.Profile, NamingLanguage: d.NamingLanguage, SearchLanguage: d.SearchLanguage}
}

func (d CreationDefaults) validate() error { return d.libraryDefaults().validate() }

// VersionTemplate is one slot key a library selects for every title added to
// it, with the library's creation defaults applied to a slot it creates.
type VersionTemplate struct {
	Key     string `json:"key"`
	Primary bool   `json:"primary"`
}

// LibrarySettings is the full editable configuration of one library.
type LibrarySettings struct {
	Name         string            `json:"name"`
	Templates    []VersionTemplate `json:"templates"`
	Defaults     CreationDefaults  `json:"defaults"`
	Restrictions []string          `json:"restrictions"`
}

// LibraryConfiguration is LibrarySettings plus the server-owned identity and
// revision. A library created before configuration revisions existed reads
// at revision 1.
type LibraryConfiguration struct {
	ID       LibraryID       `json:"id"`
	Revision int64           `json:"revision"`
	Settings LibrarySettings `json:"settings"`
}

// LibraryCreate creates one library. It carries no record id or revision: the
// server allocates both after the replay lookup.
type LibraryCreate struct {
	RequestID string          `json:"requestId"`
	Settings  LibrarySettings `json:"configuration"`
}

// LibraryChanges is a typed partial update: a nil field is unchanged, a
// non-nil field replaces the whole value. At least one field is required.
type LibraryChanges struct {
	Name         *string            `json:"name,omitempty"`
	Templates    *[]VersionTemplate `json:"templates,omitempty"`
	Defaults     *CreationDefaults  `json:"defaults,omitempty"`
	Restrictions *[]string          `json:"restrictions,omitempty"`
}

func (c LibraryChanges) empty() bool {
	return c.Name == nil && c.Templates == nil && c.Defaults == nil && c.Restrictions == nil
}

// LibraryUpdate configures one library by route id and expected revision.
type LibraryUpdate struct {
	RequestID        string         `json:"requestId"`
	ExpectedRevision int64          `json:"expectedRevision"`
	Changes          LibraryChanges `json:"changes"`
}

// PolicyComparison is the retained explicit policy of one existing slot of a
// title against the library's proposed creation defaults, keyed to the slot.
// Computing it changes neither side.
type PolicyComparison struct {
	SlotID          SlotID       `json:"slotId"`
	SlotRevision    int64        `json:"slotRevision"`
	LibraryID       LibraryID    `json:"libraryId"`
	LibraryRevision int64        `json:"libraryRevision"`
	Differences     []PolicyDiff `json:"differences"`
}

const (
	maxConfigurationTemplates = 64
	maxLibraryRestrictions    = 256
	libraryCreateOperation    = "library_create"
	libraryConfigureOperation = "library_configure"
	requestIDBytes            = 32
)

func checkRequestID(s string) error {
	if len(s) != requestIDBytes {
		return invalid("request_id", "must be 32 lowercase hex characters")
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return invalid("request_id", "must be 32 lowercase hex characters")
		}
	}
	return nil
}

func payloadDigest(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

func validateRestrictions(in []string) ([]string, error) {
	if len(in) > maxLibraryRestrictions {
		return nil, invalid("restrictions", fmt.Sprintf("must have at most %d entries", maxLibraryRestrictions))
	}
	out := slices.Clone(in)
	slices.Sort(out)
	for i, k := range out {
		if err := checkToken("restrictions", k, maxText, false, "._:-"); err != nil {
			return nil, err
		}
		if i > 0 && out[i-1] == k {
			return nil, invalid("restrictions", "repeats indexer "+k)
		}
	}
	return out, nil
}

func validateTemplates(in []VersionTemplate) ([]TemplateSlot, error) {
	if len(in) == 0 || len(in) > maxConfigurationTemplates {
		return nil, invalid("templates", fmt.Sprintf("must have 1-%d entries", maxConfigurationTemplates))
	}
	tpl := make([]TemplateSlot, len(in))
	for i, t := range in {
		tpl[i] = TemplateSlot(t)
	}
	spec := LibrarySpec{Template: tpl}
	// Reuse the one template validation: unique keys, at most one primary,
	// first entry becomes primary when none is marked.
	_, err := spec.validateTemplatesOnly()
	return tpl, err
}

// validateTemplatesOnly validates just the template list of a spec.
func (s LibrarySpec) validateTemplatesOnly() ([]TemplateSlot, error) {
	if len(s.Template) == 0 || len(s.Template) > maxTemplate {
		return nil, invalid("template", "must have 1-"+strconv.Itoa(maxTemplate)+" slots")
	}
	tpl := append([]TemplateSlot(nil), s.Template...)
	seen := make(map[string]bool, len(tpl))
	primaries := 0
	for _, t := range tpl {
		if err := checkKey("template slot_key", t.Key); err != nil {
			return nil, err
		}
		if seen[t.Key] {
			return nil, invalid("template", "repeats slot_key "+t.Key)
		}
		seen[t.Key] = true
		if t.Primary {
			primaries++
		}
	}
	switch {
	case primaries > 1:
		return nil, invalid("template", "has more than one primary slot")
	case primaries == 0:
		tpl[0].Primary = true
	}
	return tpl, nil
}

func normalizeSettings(s LibrarySettings) (LibrarySettings, []string, error) {
	if err := checkText("name", s.Name, maxText); err != nil {
		return s, nil, err
	}
	if err := s.Defaults.validate(); err != nil {
		return s, nil, err
	}
	tpl, err := validateTemplates(s.Templates)
	if err != nil {
		return s, nil, err
	}
	restrictions, err := validateRestrictions(s.Restrictions)
	if err != nil {
		return s, nil, err
	}
	out := s
	out.Templates = make([]VersionTemplate, len(tpl))
	for i, t := range tpl {
		out.Templates[i] = VersionTemplate(t)
	}
	out.Restrictions = restrictions
	return out, restrictions, nil
}

// CreateLibrary creates a library from settings, allocating its id and
// revision 1. Replaying the same request id with the same settings returns
// the original configuration; the same request id with different settings is
// ErrRequestConflict. A lost response therefore recovers the created library,
// never a second one.
func (l *Library) CreateLibrary(ctx context.Context, in LibraryCreate) (LibraryConfiguration, string, error) {
	if err := checkRequestID(in.RequestID); err != nil {
		return LibraryConfiguration{}, "", err
	}
	settings, _, err := normalizeSettings(in.Settings)
	if err != nil {
		return LibraryConfiguration{}, "", err
	}
	digest, err := payloadDigest(settings)
	if err != nil {
		return LibraryConfiguration{}, "", err
	}
	var out LibraryConfiguration
	replayed := false
	err = l.db.Write(ctx, func(tx *sql.Tx) error {
		if err := l.authorize(ctx, tx); err != nil {
			return err
		}
		inst, err := installationID(ctx, tx)
		if err != nil {
			return err
		}
		if prior, found, err := replayLookup(ctx, tx, inst, libraryCreateOperation, in.RequestID, digest); err != nil {
			return err
		} else if found {
			out, replayed = prior, true
			return nil
		}
		spec := LibrarySpec{Name: settings.Name, Defaults: settings.Defaults.libraryDefaults()}
		for _, t := range settings.Templates {
			spec.Template = append(spec.Template, TemplateSlot(t))
		}
		id, err := addLibraryTx(ctx, tx, spec)
		if err != nil {
			return err
		}
		if err := replaceIndexersTx(ctx, tx, id, settings.Restrictions); err != nil {
			return err
		}
		out = LibraryConfiguration{ID: id, Revision: 1, Settings: settings}
		return storeReplay(ctx, tx, inst, libraryCreateOperation, in.RequestID, digest, 1, out)
	})
	if err != nil {
		return LibraryConfiguration{}, "", err
	}
	return out, replayStatus(replayed), nil
}

// ConfigureLibrary applies typed changes to one library at its expected
// revision. Creation defaults in the change seed only slots created later;
// existing slots are never touched. A replay returns the original result.
func (l *Library) ConfigureLibrary(ctx context.Context, id LibraryID, in LibraryUpdate) (LibraryConfiguration, string, error) {
	if id <= 0 {
		return LibraryConfiguration{}, "", invalid("library_id", "must be positive")
	}
	if err := checkRequestID(in.RequestID); err != nil {
		return LibraryConfiguration{}, "", err
	}
	if in.ExpectedRevision <= 0 {
		return LibraryConfiguration{}, "", invalid("expected_revision", "must be positive")
	}
	if in.Changes.empty() {
		return LibraryConfiguration{}, "", invalid("changes", "must change at least one field")
	}
	digest, err := payloadDigest(in)
	if err != nil {
		return LibraryConfiguration{}, "", err
	}
	var out LibraryConfiguration
	replayed := false
	err = l.db.Write(ctx, func(tx *sql.Tx) error {
		if err := l.authorize(ctx, tx); err != nil {
			return err
		}
		inst, err := installationID(ctx, tx)
		if err != nil {
			return err
		}
		if prior, found, err := replayLookup(ctx, tx, inst, libraryConfigureOperation, in.RequestID, digest); err != nil {
			return err
		} else if found {
			out, replayed = prior, true
			return nil
		}
		current, err := loadConfiguration(ctx, tx, id)
		if err != nil {
			return err
		}
		if current.Revision != in.ExpectedRevision {
			return fmt.Errorf("%w: library %d is at revision %d", ErrRevisionConflict, id, current.Revision)
		}
		next := current.Settings
		if in.Changes.Name != nil {
			if err := checkText("name", *in.Changes.Name, maxText); err != nil {
				return err
			}
			next.Name = *in.Changes.Name
		}
		if in.Changes.Templates != nil {
			tpl, err := validateTemplates(*in.Changes.Templates)
			if err != nil {
				return err
			}
			next.Templates = make([]VersionTemplate, len(tpl))
			for i, t := range tpl {
				next.Templates[i] = VersionTemplate(t)
			}
		}
		if in.Changes.Defaults != nil {
			if err := in.Changes.Defaults.validate(); err != nil {
				return err
			}
			next.Defaults = *in.Changes.Defaults
		}
		if in.Changes.Restrictions != nil {
			r, err := validateRestrictions(*in.Changes.Restrictions)
			if err != nil {
				return err
			}
			next.Restrictions = r
		}
		d := next.Defaults.libraryDefaults()
		if _, err := tx.ExecContext(ctx, `UPDATE library SET name = ?, default_monitored = ?,
			default_naming_language = ?, default_search_language = ?, default_profile = ? WHERE id = ?`,
			next.Name, b2i(d.Monitored), d.NamingLanguage, d.SearchLanguage, d.Profile, int64(id)); err != nil {
			return err
		}
		// Templates replace wholesale. Existing slots keep their keys and
		// policy; only later enrollments select the new keys.
		if _, err := tx.ExecContext(ctx, `DELETE FROM library_template WHERE library_id = ?`, int64(id)); err != nil {
			return err
		}
		for _, t := range next.Templates {
			if _, err := tx.ExecContext(ctx, `INSERT INTO library_template (library_id, slot_key, is_primary) VALUES (?, ?, ?)`,
				int64(id), t.Key, b2i(t.Primary)); err != nil {
				return err
			}
		}
		if in.Changes.Restrictions != nil {
			if err := replaceIndexersTx(ctx, tx, id, next.Restrictions); err != nil {
				return err
			}
		}
		out = LibraryConfiguration{ID: id, Revision: current.Revision + 1, Settings: next}
		return storeReplay(ctx, tx, inst, libraryConfigureOperation, in.RequestID, digest, out.Revision, out)
	})
	if err != nil {
		return LibraryConfiguration{}, "", err
	}
	return out, replayStatus(replayed), nil
}

func replayStatus(replayed bool) string {
	if replayed {
		return "replayed"
	}
	return "created"
}

// ReadLibraryConfiguration returns the current configuration of one library.
func (l *Library) ReadLibraryConfiguration(ctx context.Context, id LibraryID) (LibraryConfiguration, error) {
	var out LibraryConfiguration
	err := l.db.Read(ctx, func(tx *sql.Tx) error {
		cfg, err := loadConfiguration(ctx, tx, id)
		out = cfg
		return err
	})
	return out, err
}

// ListLibraryConfigurations returns every library configuration in id order.
func (l *Library) ListLibraryConfigurations(ctx context.Context) ([]LibraryConfiguration, error) {
	var out []LibraryConfiguration
	err := l.db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id FROM library ORDER BY id`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		var ids []LibraryID
		for rows.Next() {
			var id LibraryID
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, id := range ids {
			cfg, err := loadConfiguration(ctx, tx, id)
			if err != nil {
				return err
			}
			out = append(out, cfg)
		}
		return nil
	})
	if out == nil {
		out = []LibraryConfiguration{}
	}
	return out, err
}

// CompareMembership reports, per existing slot the library's templates select
// for the title, how the slot's retained policy differs from the library's
// current creation defaults. Slots the templates would create are absent:
// there is no retained policy to compare. Nothing is mutated.
func (l *Library) CompareMembership(ctx context.Context, lib LibraryID, title TitleID) ([]PolicyComparison, error) {
	out := []PolicyComparison{}
	err := l.db.Read(ctx, func(tx *sql.Tx) error {
		cfg, err := loadConfiguration(ctx, tx, lib)
		if err != nil {
			return err
		}
		var one int
		if err := tx.QueryRowContext(ctx, `SELECT 1 FROM title WHERE id = ?`, int64(title)).Scan(&one); err != nil {
			return notFound(err, "title "+strconv.FormatInt(int64(title), 10))
		}
		def := cfg.Settings.Defaults.libraryDefaults()
		rows, err := tx.QueryContext(ctx, `SELECT s.id, s.slot_key, s.profile, s.monitored, s.naming_language, s.search_language
			FROM slot s JOIN library_template t ON t.slot_key = s.slot_key
			WHERE s.title_id = ? AND t.library_id = ? ORDER BY s.id`, int64(title), int64(lib))
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var s Slot
			if err := rows.Scan(&s.ID, &s.Key, &s.Profile, &s.Monitored, &s.NamingLanguage, &s.SearchLanguage); err != nil {
				return err
			}
			diffs := []PolicyDiff{}
			add := func(field, have, want string) {
				if have != want {
					diffs = append(diffs, PolicyDiff{SlotID: s.ID, Field: field, Have: have, Want: want})
				}
			}
			add("monitored", strconv.FormatBool(s.Monitored), strconv.FormatBool(def.Monitored))
			add("naming_language", s.NamingLanguage, def.NamingLanguage)
			add("search_language", s.SearchLanguage, def.SearchLanguage)
			add("profile", s.Profile, def.Profile)
			// Slot revision: the schema has no per-slot policy revision yet, so
			// the comparison carries the configuration revision it read against
			// for the library side and revision 1 for the retained slot row.
			out = append(out, PolicyComparison{
				SlotID: s.ID, SlotRevision: 1, LibraryID: lib,
				LibraryRevision: cfg.Revision, Differences: diffs,
			})
		}
		return rows.Err()
	})
	return out, err
}

func loadConfiguration(ctx context.Context, tx *sql.Tx, id LibraryID) (LibraryConfiguration, error) {
	def, err := loadDefaults(ctx, tx, id)
	if err != nil {
		return LibraryConfiguration{}, err
	}
	var name string
	if err := tx.QueryRowContext(ctx, `SELECT name FROM library WHERE id = ?`, int64(id)).Scan(&name); err != nil {
		return LibraryConfiguration{}, notFound(err, "library "+strconv.FormatInt(int64(id), 10))
	}
	keys, err := templateKeys(ctx, tx, id)
	if err != nil {
		return LibraryConfiguration{}, err
	}
	primary := ""
	rows, err := tx.QueryContext(ctx, `SELECT slot_key FROM library_template WHERE library_id = ? AND is_primary = 1`, int64(id))
	if err != nil {
		return LibraryConfiguration{}, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if err := rows.Scan(&primary); err != nil {
			return LibraryConfiguration{}, err
		}
	}
	if err := rows.Err(); err != nil {
		return LibraryConfiguration{}, err
	}
	restrictions, err := libraryIndexers(ctx, tx, id)
	if err != nil {
		return LibraryConfiguration{}, err
	}
	tpl := make([]VersionTemplate, len(keys))
	for i, k := range keys {
		tpl[i] = VersionTemplate{Key: k, Primary: k == primary}
	}
	rev, err := configurationRevision(ctx, tx, id)
	if err != nil {
		return LibraryConfiguration{}, err
	}
	return LibraryConfiguration{
		ID: id, Revision: rev,
		Settings: LibrarySettings{Name: name, Templates: tpl, Defaults: defaultsOf(def), Restrictions: restrictions},
	}, nil
}

// configurationRevision is 1 plus the number of recorded configuration
// updates for the library. Libraries created before replay recording read at
// revision 1, and each ConfigureLibrary records exactly one action row.
func configurationRevision(ctx context.Context, tx *sql.Tx, id LibraryID) (int64, error) {
	var n int64
	err := tx.QueryRowContext(ctx, `SELECT count(*) FROM library_movie_action
		WHERE operation_kind = ? AND state = 'complete' AND json_extract(result_body, '$.id') = ?`,
		libraryConfigureOperation, int64(id)).Scan(&n)
	if err != nil {
		return 1, nil // pre-configuration rows have no recorded updates
	}
	return n + 1, nil
}

func libraryIndexers(ctx context.Context, tx *sql.Tx, id LibraryID) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT indexer_key FROM library_indexer WHERE library_id = ? ORDER BY indexer_key`, int64(id))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []string{}
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func replaceIndexersTx(ctx context.Context, tx *sql.Tx, id LibraryID, keys []string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM library_indexer WHERE library_id = ?`, int64(id)); err != nil {
		return err
	}
	for _, k := range keys {
		if _, err := tx.ExecContext(ctx, `INSERT INTO library_indexer (library_id, indexer_key) VALUES (?, ?)`, int64(id), k); err != nil {
			return err
		}
	}
	return nil
}

func installationID(ctx context.Context, tx *sql.Tx) (string, error) {
	var inst string
	if err := tx.QueryRowContext(ctx, `SELECT install_id FROM installation WHERE id = 1`).Scan(&inst); err != nil {
		return "", err
	}
	return inst, nil
}

// replayLookup returns the original result for an exact request replay.
// Changed payload for the same request is ErrRequestConflict. The caller
// reauthorizes before this lookup inside its write, so a replay never
// bypasses current authority.
func replayLookup(ctx context.Context, tx *sql.Tx, inst, op, requestID, digest string) (LibraryConfiguration, bool, error) {
	var storedDigest, body string
	err := tx.QueryRowContext(ctx, `SELECT payload_digest, COALESCE(result_body, '')
		FROM library_movie_action WHERE installation_id = ? AND operation_kind = ? AND request_id = ?`,
		inst, op, requestID).Scan(&storedDigest, &body)
	if errors.Is(err, sql.ErrNoRows) {
		return LibraryConfiguration{}, false, nil
	}
	if err != nil {
		return LibraryConfiguration{}, false, err
	}
	if storedDigest != digest {
		return LibraryConfiguration{}, false, fmt.Errorf("%w: request_id was used with a different payload", ErrRequestConflict)
	}
	if body == "" {
		return LibraryConfiguration{}, false, fmt.Errorf("%w: request_id is still pending", ErrRequestConflict)
	}
	var cfg LibraryConfiguration
	if err := json.Unmarshal([]byte(body), &cfg); err != nil {
		return LibraryConfiguration{}, false, err
	}
	return cfg, true, nil
}

func storeReplay(ctx context.Context, tx *sql.Tx, inst, op, requestID, digest string, revision int64, cfg LibraryConfiguration) error {
	body, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO library_movie_action
		(installation_id, subject_kind, subject_id, operation_kind, request_id, payload_digest,
		 title_id, slot_id, revision, state, result_kind, result_body, result_revision, created_at, updated_at)
		VALUES (?, 'local_bypass', NULL, ?, ?, ?, NULL, NULL, 1, 'complete', 'library_configuration', ?, ?, strftime('%s','now'), strftime('%s','now'))
		ON CONFLICT (installation_id, operation_kind, request_id) DO NOTHING`,
		inst, op, requestID, digest, string(body), revision)
	return err
}
