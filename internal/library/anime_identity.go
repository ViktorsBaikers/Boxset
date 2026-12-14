package library

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Explicit anime scope (SLICE-001): per-library defaults seed only new
// memberships, namespaced cross-IDs never merge by numeric equality across
// namespaces, and alias provenance rides beside the sole searchable
// title_alias text.

// SourceRef identifies one admitted dataset revision. LicenceID and
// AttributionID are tokens validated here; the tables store the source
// identity (family, release, schema, payload digest) it names.
type SourceRef struct {
	Family        string
	Release       string
	Schema        string
	PayloadSHA256 string
	LicenceID     string
	AttributionID string
	ObservedAt    int64
}

var sourceFamilies = map[string]bool{
	"anime_offline_database": true, "fribb_anime_lists": true, "anime_lists": true,
	"thexem": true, "anilist": true,
}

var externalNamespaces = map[string]bool{
	"anidb": true, "anilist": true, "mal": true, "tvdb": true, "tmdb": true,
}

func validDigest(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range []byte(s) {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func validToken(s string) bool {
	if len(s) < 1 || len(s) > 128 {
		return false
	}
	for _, c := range []byte(s) {
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
			c == '.' || c == '_' || c == ':' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}

func (s SourceRef) validate() error {
	if !sourceFamilies[s.Family] {
		return invalid("source_family", "is not an admitted source family")
	}
	for _, f := range []struct{ name, v string }{{"source_release", s.Release}, {"source_schema", s.Schema}} {
		if len(f.v) < 1 || len(f.v) > 128 || !utf8.ValidString(f.v) || strings.ContainsAny(f.v, "\x00\x01") {
			return invalid(f.name, "must be 1-128 bytes of clean UTF-8")
		}
	}
	if !validDigest(s.PayloadSHA256) {
		return invalid("payload_sha256", "must be 64 lowercase hex digits")
	}
	if !validToken(s.LicenceID) || !validToken(s.AttributionID) {
		return invalid("source_licence", "licence and attribution IDs must be tokens")
	}
	return nil
}


// SourceKey is the stored identity of one admitted source revision.
type SourceKey struct {
	Family        string
	Release       string
	Schema        string
	PayloadSHA256 string
}

// ExternalTitleRef is one namespaced provider ID. Equality is the exact
// (namespace, id) pair: the same digits under another namespace name a
// different provider title and never merge.
type ExternalTitleRef struct {
	Namespace string
	ID        string
}

func (r ExternalTitleRef) validate() error {
	if !externalNamespaces[r.Namespace] {
		return invalid("namespace", "is not an admitted external namespace")
	}
	if len(r.ID) < 1 || len(r.ID) > 256 || !utf8.ValidString(r.ID) || strings.ContainsAny(r.ID, "\x00\x01") {
		return invalid("external_id", "must be 1-256 bytes of clean UTF-8")
	}
	return nil
}

// CrossIDObservation links two external refs seen in one source revision.
// Only a corroborated observation may link a canonical title; unverified and
// conflict observations are records, never merges.
type CrossIDObservation struct {
	Left           ExternalTitleRef
	Right          ExternalTitleRef
	TitleID        TitleID
	Disposition    string
	Source         SourceRef
	EvidenceSHA256 string
}

func (o CrossIDObservation) validate() error {
	if err := o.Left.validate(); err != nil {
		return err
	}
	if err := o.Right.validate(); err != nil {
		return err
	}
	switch o.Disposition {
	case "corroborated":
		if o.TitleID <= 0 {
			return invalid("title_id", "a corroborated cross-ID needs its canonical title")
		}
	case "unverified", "conflict":
		if o.TitleID != 0 {
			return invalid("title_id", "only a corroborated cross-ID links a title")
		}
	default:
		return invalid("disposition", "must be corroborated, unverified or conflict")
	}
	if err := o.Source.validate(); err != nil {
		return err
	}
	if !validDigest(o.EvidenceSHA256) {
		return invalid("evidence_sha256", "must be 64 lowercase hex digits")
	}
	return nil
}

// AnimeDefaults are the explicit defaults one library seeds into new anime
// memberships. They never change a slot or property that already exists.
type AnimeDefaults struct {
	Enabled         bool
	PreferredOrder  string
	MetadataSources []string
	IndexerIDs      []string
	Revision        int64
}

func (d AnimeDefaults) validate() error {
	if d.PreferredOrder != "absolute" && d.PreferredOrder != "seasonal" {
		return invalid("preferred_order", "must be absolute or seasonal")
	}
	if len(d.MetadataSources) < 1 || len(d.MetadataSources) > 5 {
		return invalid("metadata_sources", "must name 1-5 source families")
	}
	seen := map[string]bool{}
	for _, f := range d.MetadataSources {
		if !sourceFamilies[f] || seen[f] {
			return invalid("metadata_sources", "families must be admitted and distinct")
		}
		seen[f] = true
	}
	if len(d.IndexerIDs) > 256 {
		return invalid("indexer_ids", "must be at most 256")
	}
	seen = map[string]bool{}
	for _, id := range d.IndexerIDs {
		if !validToken(id) || seen[id] {
			return invalid("indexer_ids", "entries must be distinct tokens")
		}
		seen[id] = true
	}
	return nil
}

func encodeStrings(v []string) string {
	if v == nil {
		v = []string{}
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func decodeStrings(s string) []string {
	var v []string
	_ = json.Unmarshal([]byte(s), &v)
	if v == nil {
		v = []string{}
	}
	return v
}

func loadAnimeDefaults(ctx context.Context, tx *sql.Tx, lib LibraryID) (AnimeDefaults, bool, error) {
	var d AnimeDefaults
	var enabled int
	var sources, indexers string
	err := tx.QueryRowContext(ctx, `SELECT enabled, preferred_order, metadata_sources, indexer_ids, revision
		FROM anime_library_default WHERE library_id = ?`, int64(lib)).
		Scan(&enabled, &d.PreferredOrder, &sources, &indexers, &d.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return AnimeDefaults{}, false, nil
	}
	if err != nil {
		return AnimeDefaults{}, false, err
	}
	d.Enabled, d.MetadataSources, d.IndexerIDs = enabled == 1, decodeStrings(sources), decodeStrings(indexers)
	return d, true, nil
}

// SetAnimeDefaults writes one library's anime defaults under a revision CAS:
// expectedRevision 0 creates the row, otherwise it must match the stored
// revision. Existing slots and title properties are untouched.
func (l *Library) SetAnimeDefaults(ctx context.Context, lib LibraryID, d AnimeDefaults, expectedRevision int64) (AnimeDefaults, error) {
	if lib <= 0 {
		return AnimeDefaults{}, invalid("library_id", "must be positive")
	}
	if expectedRevision < 0 {
		return AnimeDefaults{}, invalid("expected_revision", "must not be negative")
	}
	if err := d.validate(); err != nil {
		return AnimeDefaults{}, err
	}
	var out AnimeDefaults
	err := l.db.Write(ctx, func(tx *sql.Tx) error {
		if err := l.authorize(ctx, tx); err != nil {
			return err
		}
		have, ok, err := loadAnimeDefaults(ctx, tx, lib)
		if err != nil {
			return err
		}
		if ok && have.Revision != expectedRevision {
			return fmt.Errorf("%w: anime defaults revision %d, not %d", ErrIdentityConflict, have.Revision, expectedRevision)
		}
		if !ok && expectedRevision != 0 {
			return fmt.Errorf("%w: anime defaults revision 0, not %d", ErrIdentityConflict, expectedRevision)
		}
		var one int
		if err := tx.QueryRowContext(ctx, `SELECT 1 FROM library WHERE id = ?`, int64(lib)).Scan(&one); err != nil {
			return notFound(err, fmt.Sprintf("library %d", int64(lib)))
		}
		rev := expectedRevision + 1
		res, err := tx.ExecContext(ctx, `INSERT INTO anime_library_default
			(library_id, enabled, preferred_order, metadata_sources, indexer_ids, revision)
			VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(library_id) DO UPDATE SET enabled = excluded.enabled,
				preferred_order = excluded.preferred_order, metadata_sources = excluded.metadata_sources,
				indexer_ids = excluded.indexer_ids, revision = excluded.revision`,
			int64(lib), b2i(d.Enabled), d.PreferredOrder, encodeStrings(d.MetadataSources), encodeStrings(d.IndexerIDs), rev)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return err
		}
		out = d
		out.Revision = rev
		return nil
	})
	if err != nil {
		return AnimeDefaults{}, err
	}
	return out, nil
}

// AnimeDefaultsOf reads one library's anime defaults; ok is false when the
// library has none.
func (l *Library) AnimeDefaultsOf(ctx context.Context, lib LibraryID) (d AnimeDefaults, ok bool, err error) {
	err = l.db.Read(ctx, func(tx *sql.Tx) error {
		d, ok, err = loadAnimeDefaults(ctx, tx, lib)
		return err
	})
	return d, ok, err
}

// applyAnimeDefaults seeds the anime property for a title first enrolled
// through an anime-default library in this transaction, and the default
// indexer restrictions on slots this enrollment created. Reused slots and
// an existing property are never mutated.
func applyAnimeDefaults(ctx context.Context, tx *sql.Tx, lib LibraryID, titleID int64, created []SlotID) error {
	d, ok, err := loadAnimeDefaults(ctx, tx, lib)
	if err != nil || !ok || !d.Enabled {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO anime_title_property (title_id, library_id, preferred_order, revision)
		VALUES (?, ?, ?, 1) ON CONFLICT(title_id) DO NOTHING`, titleID, int64(lib), d.PreferredOrder); err != nil {
		return err
	}
	for _, slot := range created {
		for _, ix := range d.IndexerIDs {
			if _, err := tx.ExecContext(ctx, `INSERT INTO slot_indexer (slot_id, indexer_key)
				VALUES (?, ?) ON CONFLICT DO NOTHING`, int64(slot), ix); err != nil {
				return err
			}
		}
	}
	return nil
}

// AnimeProperty is the explicit anime property seeded for one title.
type AnimeProperty struct {
	LibraryID      LibraryID
	PreferredOrder string
	Revision       int64
}

// AnimePropertyOf returns the title's anime property, if one was seeded.
func (l *Library) AnimePropertyOf(ctx context.Context, title TitleID) (AnimeProperty, bool, error) {
	var p AnimeProperty
	var ok bool
	err := l.db.Read(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT library_id, preferred_order, revision
			FROM anime_title_property WHERE title_id = ?`, int64(title)).Scan(&p.LibraryID, &p.PreferredOrder, &p.Revision)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		ok = err == nil
		return err
	})
	return p, ok, err
}

// RecordCrossID stores one cross-ID observation. A corroborated observation
// that would link either ref to a different counterpart than an existing
// corroborated link is ErrIdentityConflict and writes nothing; replaying the
// same observation is a no-op.
func (l *Library) RecordCrossID(ctx context.Context, o CrossIDObservation) error {
	if err := o.validate(); err != nil {
		return err
	}
	return l.db.Write(ctx, func(tx *sql.Tx) error {
		if err := l.authorize(ctx, tx); err != nil {
			return err
		}
		if o.Disposition == "corroborated" {
			var one int
			if err := tx.QueryRowContext(ctx, `SELECT 1 FROM title WHERE id = ?`, int64(o.TitleID)).Scan(&one); err != nil {
				return notFound(err, fmt.Sprintf("title %d", int64(o.TitleID)))
			}
			var clash int
			err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM anime_cross_id WHERE disposition = 'corroborated' AND (
				(left_namespace = ? AND left_id = ? AND (right_namespace != ? OR right_id != ?))
				OR (right_namespace = ? AND right_id = ? AND (left_namespace != ? OR left_id != ?))
				OR (left_namespace = ? AND left_id = ? AND right_namespace = ? AND right_id = ? AND title_id IS NOT ?)
				OR (right_namespace = ? AND right_id = ? AND left_namespace = ? AND left_id = ? AND title_id IS NOT ?))`,
				o.Left.Namespace, o.Left.ID, o.Right.Namespace, o.Right.ID,
				o.Right.Namespace, o.Right.ID, o.Left.Namespace, o.Left.ID,
				o.Left.Namespace, o.Left.ID, o.Right.Namespace, o.Right.ID, int64(o.TitleID),
				o.Right.Namespace, o.Right.ID, o.Left.Namespace, o.Left.ID, int64(o.TitleID)).Scan(&clash)
			if err != nil {
				return err
			}
			if clash > 0 {
				return fmt.Errorf("%w: cross-ID %s:%s already corroborated otherwise", ErrIdentityConflict, o.Left.Namespace, o.Left.ID)
			}
		}
		var titleArg any
		if o.TitleID > 0 {
			titleArg = int64(o.TitleID)
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO anime_cross_id
			(title_id, left_namespace, left_id, right_namespace, right_id, disposition,
			 source_family, source_release, source_schema, payload_sha256, evidence_sha256, observed_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(left_namespace, left_id, right_namespace, right_id, source_family, source_release, source_schema, payload_sha256) DO NOTHING`,
			titleArg, o.Left.Namespace, o.Left.ID, o.Right.Namespace, o.Right.ID, o.Disposition,
			o.Source.Family, o.Source.Release, o.Source.Schema, o.Source.PayloadSHA256, o.EvidenceSHA256, o.Source.ObservedAt)
		return err
	})
}

// CrossID is one stored cross-ID observation for display.
type CrossID struct {
	Left        ExternalTitleRef
	Right       ExternalTitleRef
	Disposition string
	Source      SourceKey
}

// AnimeAliasRecord is one multilingual alias with its provenance. The text
// joins the title's searchable aliases; the provenance row keeps who
// recorded it, in which role and script.
type AnimeAliasRecord struct {
	TitleID        TitleID
	Text           string
	Role           string
	Language       string
	Script         string
	Direction      string
	Source         SourceRef
	EvidenceSHA256 string
}

func (a AnimeAliasRecord) validate() error {
	if a.TitleID <= 0 {
		return invalid("title_id", "must be positive")
	}
	if len(a.Text) < 1 || len(a.Text) > 4096 || !utf8.ValidString(a.Text) || strings.ContainsAny(a.Text, "\x00\x01") {
		return invalid("alias", "must be 1-4096 bytes of clean UTF-8")
	}
	switch a.Role {
	case "primary", "original", "localized", "romanized", "synonym":
	default:
		return invalid("role", "must be primary, original, localized, romanized or synonym")
	}
	if len(a.Language) > 64 || (a.Language != "" && !utf8.ValidString(a.Language)) {
		return invalid("language", "must be a BCP47 tag of at most 64 bytes")
	}
	if len(a.Script) > 4 {
		return invalid("script", "must be an ISO 15924 tag of at most 4 bytes")
	}
	switch a.Direction {
	case "ltr", "rtl", "auto":
	default:
		return invalid("direction", "must be ltr, rtl or auto")
	}
	if err := a.Source.validate(); err != nil {
		return err
	}
	if !validDigest(a.EvidenceSHA256) {
		return invalid("evidence_sha256", "must be 64 lowercase hex digits")
	}
	return nil
}

// RecordAnimeAlias adds one alias to a title's searchable aliases and stores
// its provenance. Replaying the same record is a no-op; the same text from
// the same source revision with different provenance is a conflict.
func (l *Library) RecordAnimeAlias(ctx context.Context, a AnimeAliasRecord) error {
	if err := a.validate(); err != nil {
		return err
	}
	return l.db.Write(ctx, func(tx *sql.Tx) error {
		if err := l.authorize(ctx, tx); err != nil {
			return err
		}
		var one int
		if err := tx.QueryRowContext(ctx, `SELECT 1 FROM title WHERE id = ?`, int64(a.TitleID)).Scan(&one); err != nil {
			return notFound(err, fmt.Sprintf("title %d", int64(a.TitleID)))
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO title_alias (title_id, generation_id, alias)
			SELECT ?, NULL, ? WHERE NOT EXISTS
			(SELECT 1 FROM title_alias WHERE title_id = ? AND generation_id IS NULL AND alias = ?)`,
			int64(a.TitleID), a.Text, int64(a.TitleID), a.Text); err != nil {
			return err
		}
		var langArg, scriptArg any
		if a.Language != "" {
			langArg = a.Language
		}
		if a.Script != "" {
			scriptArg = a.Script
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO anime_alias_provenance
			(title_id, alias_text, role, language, script, direction,
			 source_family, source_release, source_schema, payload_sha256, evidence_sha256, observed_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(title_id, alias_text, source_family, source_release, source_schema, payload_sha256) DO NOTHING`,
			int64(a.TitleID), a.Text, a.Role, langArg, scriptArg, a.Direction,
			a.Source.Family, a.Source.Release, a.Source.Schema, a.Source.PayloadSHA256,
			a.EvidenceSHA256, a.Source.ObservedAt); err != nil {
			return err
		}
		var role, dir, evidence string
		var haveLang, haveScript sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT role, language, script, direction, evidence_sha256
			FROM anime_alias_provenance WHERE title_id = ? AND alias_text = ?
			AND source_family = ? AND source_release = ? AND source_schema = ? AND payload_sha256 = ?`,
			int64(a.TitleID), a.Text, a.Source.Family, a.Source.Release, a.Source.Schema, a.Source.PayloadSHA256).
			Scan(&role, &haveLang, &haveScript, &dir, &evidence)
		if err != nil {
			return err
		}
		if role != a.Role || dir != a.Direction || evidence != a.EvidenceSHA256 ||
			haveLang.String != a.Language || haveScript.String != a.Script {
			return fmt.Errorf("%w: alias provenance for %q differs", ErrIdentityConflict, a.Text)
		}
		return nil
	})
}

// AnimeAlias is one recorded alias with provenance and collision state: an
// alias recorded for more than one title is a collision, never a merge.
type AnimeAlias struct {
	Text      string
	Role      string
	Language  string
	Script    string
	Direction string
	Source    SourceKey
	Ambiguity string
}

// AnimeFacts gathers what the anime view shows for one title and one of its
// slots. The slot must belong to the title.
type AnimeFacts struct {
	TitleID     TitleID
	Kind        string
	SlotID      SlotID
	Property    AnimeProperty
	HasProperty bool
	CrossIDs    []CrossID
	Aliases     []AnimeAlias
}

// AnimeFactsOf reads the facts transactionally in one snapshot.
func (l *Library) AnimeFactsOf(ctx context.Context, title TitleID, slot SlotID) (AnimeFacts, error) {
	f := AnimeFacts{TitleID: title, SlotID: slot, CrossIDs: []CrossID{}, Aliases: []AnimeAlias{}}
	err := l.db.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT kind FROM title WHERE id = ?`, int64(title)).Scan(&f.Kind); err != nil {
			return notFound(err, fmt.Sprintf("title %d", int64(title)))
		}
		var one int
		if err := tx.QueryRowContext(ctx, `SELECT 1 FROM slot WHERE id = ? AND title_id = ?`, int64(slot), int64(title)).Scan(&one); err != nil {
			return notFound(err, fmt.Sprintf("slot %d of title %d", int64(slot), int64(title)))
		}
		var lib int64
		err := tx.QueryRowContext(ctx, `SELECT library_id, preferred_order, revision
			FROM anime_title_property WHERE title_id = ?`, int64(title)).
			Scan(&lib, &f.Property.PreferredOrder, &f.Property.Revision)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil {
			f.Property.LibraryID, f.HasProperty = LibraryID(lib), true
		}
		rows, err := tx.QueryContext(ctx, `SELECT left_namespace, left_id, right_namespace, right_id, disposition,
			source_family, source_release, source_schema, payload_sha256
			FROM anime_cross_id WHERE title_id = ? ORDER BY id`, int64(title))
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var c CrossID
			if err := rows.Scan(&c.Left.Namespace, &c.Left.ID, &c.Right.Namespace, &c.Right.ID, &c.Disposition,
				&c.Source.Family, &c.Source.Release, &c.Source.Schema, &c.Source.PayloadSHA256); err != nil {
				return err
			}
			f.CrossIDs = append(f.CrossIDs, c)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		arows, err := tx.QueryContext(ctx, `SELECT p.alias_text, p.role, COALESCE(p.language, ''), COALESCE(p.script, ''),
			p.direction, p.source_family, p.source_release, p.source_schema, p.payload_sha256,
			(SELECT COUNT(DISTINCT title_id) FROM title_alias WHERE alias = p.alias_text)
			FROM anime_alias_provenance p WHERE p.title_id = ? ORDER BY p.id`, int64(title))
		if err != nil {
			return err
		}
		defer func() { _ = arows.Close() }()
		for arows.Next() {
			var a AnimeAlias
			var titles int
			if err := arows.Scan(&a.Text, &a.Role, &a.Language, &a.Script, &a.Direction,
				&a.Source.Family, &a.Source.Release, &a.Source.Schema, &a.Source.PayloadSHA256, &titles); err != nil {
				return err
			}
			a.Ambiguity = "unique"
			if titles > 1 {
				a.Ambiguity = "collision"
			}
			f.Aliases = append(f.Aliases, a)
		}
		return arows.Err()
	})
	if err != nil {
		return AnimeFacts{}, err
	}
	return f, nil
}

// AnimeSourcePage is one keyset page of the distinct recorded source
// revisions, with the row count its cursor binds.
type AnimeSourcePage struct {
	Sources   []SourceKey
	Total     uint32
	Revision  int64
	NextAfter *SourceKey
}

// AnimeSourcesPage lists distinct sources from cross-ID and alias
// provenance, ordered by identity, strictly after after when given.
func (l *Library) AnimeSourcesPage(ctx context.Context, after *SourceKey, limit int) (AnimeSourcePage, error) {
	if limit < 1 {
		limit = 50
	}
	page := AnimeSourcePage{Sources: []SourceKey{}}
	err := l.db.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM anime_cross_id) + (SELECT COUNT(*) FROM anime_alias_provenance)`).Scan(&page.Revision); err != nil {
			return err
		}
		// Revision binds the row population; total counts distinct sources.
		q := `SELECT family, release, schema, payload FROM (
			SELECT source_family AS family, source_release AS release, source_schema AS schema, payload_sha256 AS payload FROM anime_cross_id
			UNION
			SELECT source_family, source_release, source_schema, payload_sha256 FROM anime_alias_provenance) `
		args := []any{}
		if after != nil {
			q += `WHERE (family, release, schema, payload) > (?, ?, ?, ?) `
			args = append(args, after.Family, after.Release, after.Schema, after.PayloadSHA256)
		}
		q += `ORDER BY family, release, schema, payload LIMIT ? `
		args = append(args, limit)
		rows, err := tx.QueryContext(ctx, q, args...)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var s SourceKey
			if err := rows.Scan(&s.Family, &s.Release, &s.Schema, &s.PayloadSHA256); err != nil {
				return err
			}
			page.Sources = append(page.Sources, s)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(page.Sources) == limit {
			last := page.Sources[len(page.Sources)-1]
			page.NextAfter = &last
		}
		return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM (
			SELECT source_family, source_release, source_schema, payload_sha256 FROM anime_cross_id
			UNION
			SELECT source_family, source_release, source_schema, payload_sha256 FROM anime_alias_provenance)`).Scan(&page.Total)
	})
	if err != nil {
		return AnimeSourcePage{}, err
	}
	return page, nil
}
