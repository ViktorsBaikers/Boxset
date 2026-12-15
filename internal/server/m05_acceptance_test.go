//go:build e2e && unix

package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/metadata"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
)

// m05World is one signed-in installation with the real Library owner and a
// registered media root attached. Requests go through the production
// handler; library-owner calls seed or exercise the same canonical owner
// the handler delegates to.
type m05World struct {
	in      *installation
	cookie  *http.Cookie
	lib     *library.Library
	roots   *fileplace.Registry
	rootDir string
	seq     int
	metaSeq int
}

func newM05World(t *testing.T) *m05World {
	t.Helper()
	w := &m05World{rootDir: t.TempDir(), metaSeq: 910000}
	w.in, w.cookie = signedIn(t, "")
	w.lib = library.New(w.in.db)
	w.roots = fileplace.NewRegistry()
	if err := w.roots.Register("media", w.rootDir); err != nil {
		t.Fatal(err)
	}
	if _, err := w.roots.ObserveRoot(t.Context(), "media"); err != nil {
		t.Fatal(err)
	}
	b := *w.in.s.backend.Load()
	b.Library = w.lib
	b.Roots = w.roots
	b.Metadata = metadata.NewClient(w.in.db, nil, secret.New(w.in.db, filepath.Dir(w.in.path)), metadata.Config{})
	w.in.s.Attach(b)
	return w
}

func (w *m05World) req() string {
	w.seq++
	return fmt.Sprintf("%032x", 0xa000+w.seq)
}

func (w *m05World) meta() string {
	w.metaSeq++
	return fmt.Sprintf("tmdb:%d", w.metaSeq)
}

func (w *m05World) do(t *testing.T, method, target, body string) (int, []byte, string) {
	t.Helper()
	wr := request(w.in.h, method, target, body, "Cookie", w.cookie.Name+"="+w.cookie.Value)
	return wr.Code, wr.Body.Bytes(), code(t, wr)
}

func (w *m05World) write(t *testing.T, stmt string, args ...any) {
	t.Helper()
	if err := w.in.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), stmt, args...)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func (w *m05World) queryInt(t *testing.T, stmt string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := w.in.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), stmt, args...).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

func m05Settings(name string) library.LibrarySettings {
	return library.LibrarySettings{
		Name:      name,
		Templates: []library.VersionTemplate{{Key: "hd", Primary: true}, {Key: "uhd"}},
		Defaults: library.CreationDefaults{
			Monitored: true, ProfileName: "any", NamingLanguage: "en", SearchLanguage: "en",
		},
		Restrictions: []string{"idx-a"},
	}
}

// createOverHTTP creates one library through the versions API.
func (w *m05World) createOverHTTP(t *testing.T, settings library.LibrarySettings) (int64, int64) {
	t.Helper()
	body, err := json.Marshal(map[string]any{"requestId": w.req(), "configuration": settings})
	if err != nil {
		t.Fatal(err)
	}
	st, raw, prob := w.do(t, http.MethodPost, "/api/v1/libraries", string(body))
	if st != http.StatusCreated {
		t.Fatalf("create library status=%d code=%s body=%s", st, prob, raw)
	}
	var cfg struct {
		ID       int64 `json:"id"`
		Revision int64 `json:"revision"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("decode library: %v (%s)", err, raw)
	}
	return cfg.ID, cfg.Revision
}

func (w *m05World) addTitle(t *testing.T, libID int64, name string) (library.TitleID, []library.SlotID) {
	t.Helper()
	res, err := w.lib.AddMembership(t.Context(), library.MembershipRequest{
		LibraryID: library.LibraryID(libID), MetadataID: w.meta(), Kind: "movie", Name: name,
	})
	if err != nil {
		t.Fatalf("AddMembership %s: %v", name, err)
	}
	if len(res.SlotIDs) != 2 {
		t.Fatalf("slots = %v, want template slots hd+uhd", res.SlotIDs)
	}
	return res.TitleID, res.SlotIDs
}

func (w *m05World) readVersion(t *testing.T, slotID library.SlotID) library.VersionSummary {
	t.Helper()
	st, raw, prob := w.do(t, http.MethodGet, fmt.Sprintf("/api/v1/versions/%d", int64(slotID)), "")
	if st != http.StatusOK {
		t.Fatalf("read version status=%d code=%s body=%s", st, prob, raw)
	}
	var sum library.VersionSummary
	if err := json.Unmarshal(raw, &sum); err != nil {
		t.Fatalf("decode version: %v (%s)", err, raw)
	}
	return sum
}

func (w *m05World) policySeed(t *testing.T, slotID library.SlotID, titleID library.TitleID, finiteID any, finiteState string) {
	t.Helper()
	w.write(t, `INSERT INTO version_policy (slot_id, title_id, edition_state, edition_value,
		wanted_kind, wanted_existing, wanted_future, target_set_id, target_set_revision, upgrades_allowed,
		cutoff_policy_id, cutoff_revision, finite_search_id, finite_state,
		ownership_revision, restriction_revision, retirement_revision, coverage_revision, needs_revision, keeps_revision, retired)
		VALUES (?, ?, 'unknown', NULL, 'movie', 1, 0, NULL, NULL, 1, 1, 1, ?, ?, 1, 1, 1, 1, 1, 1, 0)`,
		int64(slotID), int64(titleID), finiteID, finiteState)
}

func (w *m05World) evaluate(t *testing.T, in library.ProtectionInput) library.ProtectionResult {
	t.Helper()
	var res library.ProtectionResult
	if err := w.in.db.Read(t.Context(), func(tx *sql.Tx) error {
		var err error
		res, err = w.lib.EvaluateProtection(t.Context(), tx, in)
		return err
	}); err != nil {
		t.Fatalf("EvaluateProtection: %v", err)
	}
	return res
}

// protWorld builds a monitored slot with a policy row, two real files and
// one active need satisfied solely by the first file.
func (w *m05World) protWorld(t *testing.T, name string) (library.TitleID, library.SlotID, int64, int64, library.Need) {
	t.Helper()
	libID, _ := w.createOverHTTP(t, m05Settings(name))
	titleID, slots := w.addTitle(t, libID, name)
	hd := slots[0]
	w.policySeed(t, hd, titleID, nil, "none")
	ids := make([]int64, 0, 2)
	for _, rel := range []string{name + "/hd.mkv", name + "/hd-alt.mkv"} {
		abs := filepath.Join(w.rootDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := w.lib.RecordFile(t.Context(), library.FileRecord{
			SlotID: hd, RootKey: "media", RelativePath: rel, SizeBytes: 700,
		}); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, w.queryInt(t, `SELECT id FROM file WHERE slot_id = ? AND relative_path = ?`, int64(hd), rel))
	}
	need, status, err := w.lib.CreateNeed(t.Context(), library.NeedCreate{
		RequestID: w.req(), SlotID: hd, TargetSetID: 1, TargetSetRevision: 1,
		QualityPolicyID: 1, QualityRevision: 1, SourceKind: "owner",
		SourceReference: "owner-1", SourceRevision: 1,
		AudioLanguages: []string{"en"}, SubtitleLanguages: []string{"fr"},
	})
	if err != nil || status != "created" {
		t.Fatalf("CreateNeed = %+v %q err %v, want created", need, status, err)
	}
	w.write(t, `INSERT INTO version_coverage_witness
		(need_id, need_revision, file_id, publication_receipt_id, assignment_revision,
		 facts_revision, covered_target_set_id, covered_target_set_revision, state)
		VALUES (?, 1, ?, 1, 1, 1, 1, 1, 'satisfied')`, need.ID, ids[0])
	return titleID, hd, ids[0], ids[1], need
}

func m05Blocked(t *testing.T, reason string) {
	t.Helper()
	t.Fatalf("BLOCKED: %s", reason)
}

// TestM05Acceptance is the assembled consumer for the libraries/versions
// owner: one subtest per accepted criterion (AC-001..AC-026, mapping to
// P01..P26 in test-plan.md), each over the real handler and canonical
// Library owner. A criterion whose producer body is absent fails with an
// explicit BLOCKED reason instead of a fabricated pass.
func TestM05Acceptance(t *testing.T) {
	w := newM05World(t)
	ctx := t.Context()

	t.Run("AC-001", func(t *testing.T) {
		ids := map[string]int64{}
		for _, name := range []string{"AccMovies", "AccKids", "Acc4K"} {
			id, rev := w.createOverHTTP(t, m05Settings(name))
			if id <= 0 || rev != 1 {
				t.Fatalf("%s id=%d revision=%d, want positive id revision 1", name, id, rev)
			}
			ids[name] = id
		}
		// Invalid configuration (duplicate template key) refuses and the
		// library count does not move.
		before := w.queryInt(t, `SELECT count(*) FROM library`)
		bad := m05Settings("AccBad")
		bad.Templates = []library.VersionTemplate{{Key: "hd", Primary: true}, {Key: "hd"}}
		body, _ := json.Marshal(map[string]any{"requestId": w.req(), "configuration": bad})
		st, _, _ := w.do(t, http.MethodPost, "/api/v1/libraries", string(body))
		if st != http.StatusUnprocessableEntity {
			t.Fatalf("invalid create status=%d, want 422", st)
		}
		if got := w.queryInt(t, `SELECT count(*) FROM library`); got != before {
			t.Fatalf("libraries after invalid create = %d, want %d preserved", got, before)
		}
		// One title in all three libraries: one canonical title, shared
		// slot identities.
		meta := w.meta()
		var titleID library.TitleID
		var slots []library.SlotID
		for _, name := range []string{"AccMovies", "AccKids", "Acc4K"} {
			res, err := w.lib.AddMembership(ctx, library.MembershipRequest{
				LibraryID: library.LibraryID(ids[name]), MetadataID: meta, Kind: "movie", Name: "Shared Film",
			})
			if err != nil {
				t.Fatalf("AddMembership %s: %v", name, err)
			}
			if titleID == 0 {
				titleID, slots = res.TitleID, res.SlotIDs
			} else if res.TitleID != titleID || !slices.Equal(res.SlotIDs, slots) {
				t.Fatalf("%s diverged: title %d/%d slots %v/%v", name, res.TitleID, titleID, res.SlotIDs, slots)
			}
		}
		if got := w.queryInt(t, `SELECT count(*) FROM title WHERE metadata_id = ?`, meta); got != 1 {
			t.Fatalf("canonical titles = %d, want 1", got)
		}
		if got := w.queryInt(t, `SELECT count(*) FROM library_title WHERE title_id = ?`, int64(titleID)); got != 3 {
			t.Fatalf("memberships = %d, want 3", got)
		}
		// The versions surface shows the same two slots for the title.
		st, raw, _ := w.do(t, http.MethodGet, fmt.Sprintf("/api/v1/titles/%d/versions", int64(titleID)), "")
		if st != http.StatusOK {
			t.Fatalf("list versions status=%d body=%s", st, raw)
		}
		var list struct {
			Items []library.VersionSummary `json:"items"`
		}
		if err := json.Unmarshal(raw, &list); err != nil {
			t.Fatalf("decode versions: %v", err)
		}
		if len(list.Items) != 2 {
			t.Fatalf("versions = %d, want 2 shared slots", len(list.Items))
		}
	})

	t.Run("AC-002", func(t *testing.T) {
		libID, libRev := w.createOverHTTP(t, m05Settings("AccDefaults"))
		titleID, slots := w.addTitle(t, libID, "Defaults Film")
		before := w.readVersion(t, slots[0])
		newDefaults := library.CreationDefaults{
			Monitored: false, ProfileName: "HD-1080p", NamingLanguage: "de", SearchLanguage: "de",
		}
		patch, _ := json.Marshal(map[string]any{
			"requestId": w.req(), "expectedRevision": libRev,
			"changes": map[string]any{"defaults": newDefaults},
		})
		st, raw, prob := w.do(t, http.MethodPatch, fmt.Sprintf("/api/v1/libraries/%d", libID), string(patch))
		if st != http.StatusOK {
			t.Fatalf("configure status=%d code=%s body=%s", st, prob, raw)
		}
		if after := w.readVersion(t, slots[0]); !reflect.DeepEqual(before.Policy, after.Policy) {
			t.Fatalf("existing slot changed by defaults edit:\nbefore %+v\nafter  %+v", before.Policy, after.Policy)
		}
		// Stale configure refuses with revision_conflict.
		stalePatch, _ := json.Marshal(map[string]any{
			"requestId": w.req(), "expectedRevision": libRev,
			"changes": map[string]any{"defaults": newDefaults},
		})
		st, _, prob = w.do(t, http.MethodPatch, fmt.Sprintf("/api/v1/libraries/%d", libID), string(stalePatch))
		if st != http.StatusConflict || prob != "revision_conflict" {
			t.Fatalf("stale configure status=%d code=%s, want 409 revision_conflict", st, prob)
		}
		// Retained-versus-proposed comparison over HTTP names differences
		// and mutates nothing.
		st, raw, _ = w.do(t, http.MethodGet,
			fmt.Sprintf("/api/v1/libraries/%d/memberships/%d/comparison", libID, int64(titleID)), "")
		if st != http.StatusOK {
			t.Fatalf("comparison status=%d body=%s", st, raw)
		}
		var cmp struct {
			Items []library.PolicyComparison `json:"items"`
		}
		if err := json.Unmarshal(raw, &cmp); err != nil {
			t.Fatalf("decode comparison: %v", err)
		}
		if len(cmp.Items) != 2 {
			t.Fatalf("comparisons = %d, want 2", len(cmp.Items))
		}
		for _, c := range cmp.Items {
			fields := map[string]bool{}
			for _, d := range c.Differences {
				if d.SlotID != c.SlotID {
					t.Fatalf("diff slot %d != comparison slot %d", d.SlotID, c.SlotID)
				}
				fields[d.Field] = true
			}
			for _, want := range []string{"profile", "monitored", "naming_language", "search_language"} {
				if !fields[want] {
					t.Fatalf("comparison slot %d missing field %q in %v", c.SlotID, want, fields)
				}
			}
		}
		if after := w.readVersion(t, slots[0]); !reflect.DeepEqual(before.Policy, after.Policy) {
			t.Fatal("comparison mutated the retained slot policy")
		}
		// Only later-created slots receive the new defaults.
		_, lateSlots := w.addTitle(t, libID, "Late Film")
		for _, s := range lateSlots {
			got := w.readVersion(t, s)
			if got.Policy.ProfileName != "HD-1080p" || got.Policy.Monitored ||
				got.Policy.NamingLanguage != "de" || got.Policy.SearchLanguage != "de" {
				t.Fatalf("later slot = %+v, want new defaults", got.Policy)
			}
		}
	})

	t.Run("AC-003", func(t *testing.T) {
		libID, _ := w.createOverHTTP(t, m05Settings("AccPersona"))
		titleID, slots := w.addTitle(t, libID, "Persona Film")
		meta := w.metaOf(t, titleID)
		if err := w.lib.AddPersona(ctx, "uhd-user", "uhd"); err != nil {
			t.Fatalf("AddPersona: %v", err)
		}
		for _, inst := range []string{"instance-a", "instance-b"} {
			rec := library.SourceRecord{
				InstanceID: inst, SourceID: "42", LibraryID: library.LibraryID(libID),
				MetadataID: meta, Kind: "movie", Name: "Persona Film", SlotKey: "uhd",
			}
			if _, err := w.lib.ImportSource(ctx, rec); err != nil {
				t.Fatalf("ImportSource %s: %v", inst, err)
			}
		}
		persona, err := w.lib.ApplyPersona(ctx, library.PersonaRequest{
			LibraryID: library.LibraryID(libID), Persona: "uhd-user",
			MetadataID: meta, Kind: "movie", Name: "Persona Film",
		})
		if err != nil {
			t.Fatalf("ApplyPersona: %v", err)
		}
		if len(persona.SlotIDs) != 1 || !slices.Contains(slots, persona.SlotIDs[0]) {
			t.Fatalf("persona slots %v not in template slots %v", persona.SlotIDs, slots)
		}
		if got := w.queryInt(t, `SELECT count(*) FROM title WHERE metadata_id = ?`, meta); got != 1 {
			t.Fatalf("canonical titles = %d, want 1", got)
		}
		if got := w.queryInt(t, `SELECT count(*) FROM slot WHERE title_id = ?`, int64(titleID)); got != 2 {
			t.Fatalf("slots = %d, want 2 (no duplicate or accidental slot)", got)
		}
	})

	t.Run("AC-004", func(t *testing.T) {
		libID, _ := w.createOverHTTP(t, m05Settings("AccRemove"))
		titleID, slots := w.addTitle(t, libID, "Remove Film")
		rel := "Remove/Remove.mkv"
		abs := filepath.Join(w.rootDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		payload := []byte("remove-bytes")
		if err := os.WriteFile(abs, payload, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := w.lib.RecordFile(ctx, library.FileRecord{
			SlotID: slots[0], RootKey: "media", RelativePath: rel, SizeBytes: int64(len(payload)),
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.lib.RequestAcquisition(ctx, library.AcquisitionRequest{
			ClientID: "client-a", ReleaseKey: "rel-remove", Slots: []library.SlotID{slots[0]},
		}); err != nil {
			t.Fatal(err)
		}
		cfg, err := w.lib.ReadLibraryConfiguration(ctx, library.LibraryID(libID))
		if err != nil {
			t.Fatal(err)
		}
		body, _ := json.Marshal(map[string]any{"requestId": w.req(), "expectedRevision": cfg.Revision})
		st, raw, prob := w.do(t, http.MethodDelete,
			fmt.Sprintf("/api/v1/libraries/%d/memberships/%d", libID, int64(titleID)), string(body))
		if st != http.StatusOK {
			t.Fatalf("remove status=%d code=%s body=%s", st, prob, raw)
		}
		// Last membership removed: title, slots, file, acquisition and
		// physical bytes all remain.
		for stmt, want := range map[string]int64{
			`SELECT count(*) FROM library_title WHERE title_id = ?`: 0,
			`SELECT count(*) FROM title WHERE id = ?`:               1,
			`SELECT count(*) FROM slot WHERE title_id = ?`:          2,
			`SELECT count(*) FROM download_slot WHERE slot_id = ?`:  1,
		} {
			arg := int64(titleID)
			if strings.Contains(stmt, "download_slot") {
				arg = int64(slots[0])
			}
			if got := w.queryInt(t, stmt, arg); got != want {
				t.Fatalf("%s = %d, want %d", stmt, got, want)
			}
		}
		raw2, err := os.ReadFile(abs)
		if err != nil || string(raw2) != string(payload) {
			t.Fatalf("bytes after removal = %q err %v, want untouched", raw2, err)
		}
		// Second removal refuses rather than silently no-ops.
		st, _, _ = w.do(t, http.MethodDelete,
			fmt.Sprintf("/api/v1/libraries/%d/memberships/%d", libID, int64(titleID)), string(body))
		if st != http.StatusNotFound {
			t.Fatalf("second remove status=%d, want 404", st)
		}
	})

	t.Run("AC-005", func(t *testing.T) {
		libID, _ := w.createOverHTTP(t, m05Settings("AccVersion"))
		titleID, slots := w.addTitle(t, libID, "Version Film")
		siblingBefore := w.readVersion(t, slots[1])
		edition := "Director's Cut"
		create := library.VersionCreate{
			RequestID: w.req(), Key: "directors", Label: "Director's",
			Policy: library.CreationDefaults{
				Monitored: true, ProfileName: "HD-1080p", NamingLanguage: "en", SearchLanguage: "de",
			},
			Edition: &library.Edition{State: "exact", Value: &edition},
		}
		body, _ := json.Marshal(create)
		st, raw, prob := w.do(t, http.MethodPost,
			fmt.Sprintf("/api/v1/titles/%d/versions", int64(titleID)), string(body))
		if st != http.StatusCreated {
			t.Fatalf("create version status=%d code=%s body=%s", st, prob, raw)
		}
		var created library.VersionSummary
		if err := json.Unmarshal(raw, &created); err != nil {
			t.Fatalf("decode created: %v", err)
		}
		if created.Policy.Revision != 1 || created.Policy.Key != "directors" ||
			created.Policy.Edition.Value == nil || *created.Policy.Edition.Value != edition {
			t.Fatalf("created = %+v, want revision-1 directors with exact edition", created.Policy)
		}
		createdSlot := created.Policy.SlotID
		// Exact replay allocates nothing new.
		st, raw, _ = w.do(t, http.MethodPost,
			fmt.Sprintf("/api/v1/titles/%d/versions", int64(titleID)), string(body))
		if st != http.StatusOK {
			t.Fatalf("replay status=%d body=%s, want 200 replay", st, raw)
		}
		if got := w.queryInt(t, `SELECT count(*) FROM slot WHERE title_id = ?`, int64(titleID)); got != 3 {
			t.Fatalf("slots after replay = %d, want 3", got)
		}
		// Duplicate key refuses as identity conflict; forged profile as
		// validation failure. Neither allocates.
		dup := create
		dup.RequestID = w.req()
		dupBody, _ := json.Marshal(dup)
		st, _, prob = w.do(t, http.MethodPost,
			fmt.Sprintf("/api/v1/titles/%d/versions", int64(titleID)), string(dupBody))
		if st != http.StatusConflict || prob != "identity_conflict" {
			t.Fatalf("duplicate key status=%d code=%s, want 409 identity_conflict", st, prob)
		}
		forged := create
		forged.RequestID = w.req()
		forged.Key = "forged"
		forged.Policy.ProfileName = "no-such-profile"
		forgedBody, _ := json.Marshal(forged)
		st, _, _ = w.do(t, http.MethodPost,
			fmt.Sprintf("/api/v1/titles/%d/versions", int64(titleID)), string(forgedBody))
		if st != http.StatusUnprocessableEntity {
			t.Fatalf("forged profile status=%d, want 422", st)
		}
		if got := w.queryInt(t, `SELECT count(*) FROM slot WHERE title_id = ?`, int64(titleID)); got != 3 {
			t.Fatalf("slots after refusals = %d, want 3", got)
		}
		// Relabel + profile patch at the current revision advances once;
		// stale CAS refuses and changes nothing; sibling untouched.
		patchBody, _ := json.Marshal(map[string]any{
			"requestId": w.req(), "expectedRevision": 1,
			"label": "Main HD", "profileName": "HD-720p/SD",
		})
		st, raw, prob = w.do(t, http.MethodPatch,
			fmt.Sprintf("/api/v1/versions/%d", int64(slots[0])), string(patchBody))
		if st != http.StatusOK {
			t.Fatalf("patch status=%d code=%s body=%s", st, prob, raw)
		}
		var patched library.VersionSummary
		if err := json.Unmarshal(raw, &patched); err != nil {
			t.Fatalf("decode patched: %v", err)
		}
		if patched.Policy.Revision != 2 || patched.Policy.Key != "hd" || patched.Policy.Label != "Main HD" {
			t.Fatalf("patched = %+v, want revision 2 with stable key hd relabelled", patched.Policy)
		}
		stalePatchBody, _ := json.Marshal(map[string]any{
			"requestId": w.req(), "expectedRevision": 1,
			"label": "Main HD", "profileName": "HD-720p/SD",
		})
		st, _, prob = w.do(t, http.MethodPatch,
			fmt.Sprintf("/api/v1/versions/%d", int64(slots[0])), string(stalePatchBody))
		if st != http.StatusConflict || prob != "revision_conflict" {
			t.Fatalf("stale patch status=%d code=%s, want 409 revision_conflict", st, prob)
		}
		// Unmonitoring through the plain patch is retirement, not a
		// patch: refused with retirement_required at the same revision.
		falseVal := false
		unmon, _ := json.Marshal(library.VersionPatch{
			RequestID: w.req(), ExpectedRevision: 2, Monitored: &falseVal,
		})
		st, _, prob = w.do(t, http.MethodPatch,
			fmt.Sprintf("/api/v1/versions/%d", int64(slots[0])), string(unmon))
		if st != http.StatusConflict || prob != "retirement_required" {
			t.Fatalf("unmonitor patch status=%d code=%s, want 409 retirement_required", st, prob)
		}
		if got := w.readVersion(t, slots[0]); got.Policy.Revision != 2 {
			t.Fatalf("guarded patch moved revision to %d, want 2", got.Policy.Revision)
		}
		if after := w.readVersion(t, slots[1]); !reflect.DeepEqual(siblingBefore.Policy, after.Policy) {
			t.Fatalf("sibling redirected by version edits:\nbefore %+v\nafter  %+v", siblingBefore.Policy, after.Policy)
		}
		_ = createdSlot
	})

	t.Run("AC-006", func(t *testing.T) {
		libID, _ := w.createOverHTTP(t, m05Settings("AccDest"))
		_, slots := w.addTitle(t, libID, "Dest Film")
		abs := filepath.Join(w.rootDir, "Movies", "Dest Film", "Dest.mkv")
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := w.lib.RecordFile(ctx, library.FileRecord{
			SlotID: slots[0], RootKey: "media", RelativePath: "Movies/Dest Film/Dest.mkv", SizeBytes: 1,
		}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := w.lib.BackfillVersions(ctx); err != nil {
			t.Fatal(err)
		}
		st, raw, _ := w.do(t, http.MethodGet,
			fmt.Sprintf("/api/v1/versions/%d/destination", int64(slots[0])), "")
		if st != http.StatusOK {
			t.Fatalf("destination status=%d body=%s", st, raw)
		}
		var binding library.DestinationBinding
		if err := json.Unmarshal(raw, &binding); err != nil {
			t.Fatalf("decode binding: %v", err)
		}
		if binding.State != "resolved" || binding.RootID != "media" ||
			binding.TitleRelativeFolder != "Movies/Dest Film" {
			t.Fatalf("binding = %+v, want resolved media Movies/Dest Film", binding)
		}
		// Unavailable root pauses as unavailable, never an empty folder.
		w.write(t, `UPDATE version_destination SET root_id = 'gone', title_relative_folder = 'Movies/Dest Film' WHERE slot_id = ?`,
			int64(slots[0]))
		got, err := w.lib.VersionDestination(ctx, w.roots, slots[0])
		if err != nil {
			t.Fatal(err)
		}
		if got.State != "unavailable" || got.Reason != "root_unavailable" || got.TitleRelativeFolder != "Movies/Dest Film" {
			t.Fatalf("unavailable binding = %+v, want unavailable/root_unavailable retaining folder", got)
		}
		// No destination row at all stays reviewable, with no fabricated root.
		got, err = w.lib.VersionDestination(ctx, w.roots, slots[1])
		if err != nil {
			t.Fatal(err)
		}
		if got.State != "review" || got.Reason != "destination_unknown" || got.RootID != "" {
			t.Fatalf("unknown binding = %+v, want review/destination_unknown with empty root", got)
		}
	})

	t.Run("AC-007", func(t *testing.T) {
		libA, _ := w.createOverHTTP(t, m05Settings("AccCollA"))
		other := m05Settings("AccCollB")
		other.Templates = []library.VersionTemplate{{Key: "uhd", Primary: true}}
		libB, _ := w.createOverHTTP(t, other)
		titleID, slotsA := w.addTitle(t, libA, "Coll Film")
		res, err := w.lib.AddMembership(ctx, library.MembershipRequest{
			LibraryID: library.LibraryID(libB), MetadataID: w.metaOf(t, titleID),
			Kind: "movie", Name: "Coll Film",
		})
		if err != nil {
			t.Fatal(err)
		}
		// The title already owns the uhd template slot from library A;
		// enrolling it in library B adds the second membership on the
		// same two stable slots.
		otherSlot := slotsA[1]
		_ = res
		for slot, rel := range map[library.SlotID]string{
			slotsA[0]: "Movies/Coll/Coll.mkv", otherSlot: "Movies/Coll 4K/Coll.mkv",
		} {
			abs := filepath.Join(w.rootDir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(abs, []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := w.lib.RecordFile(ctx, library.FileRecord{
				SlotID: slot, RootKey: "media", RelativePath: rel, SizeBytes: 1,
			}); err != nil {
				t.Fatal(err)
			}
		}
		if _, _, err := w.lib.BackfillVersions(ctx); err != nil {
			t.Fatal(err)
		}
		for _, id := range []library.SlotID{slotsA[0], otherSlot} {
			w.write(t, `UPDATE version_destination SET root_id = 'media', root_revision = 1,
				title_relative_folder = 'Movies/Coll', state = 'resolved' WHERE slot_id = ?`, int64(id))
		}
		st, raw, _ := w.do(t, http.MethodGet,
			fmt.Sprintf("/api/v1/versions/%d/destination", int64(otherSlot)), "")
		if st != http.StatusOK {
			t.Fatalf("destination status=%d body=%s", st, raw)
		}
		var binding library.DestinationBinding
		if err := json.Unmarshal(raw, &binding); err != nil {
			t.Fatalf("decode binding: %v", err)
		}
		if binding.State != "review" || binding.Reason != "destination_collision" {
			t.Fatalf("binding = %+v, want review/destination_collision", binding)
		}
		// Distinct hardlink paths sharing one inode are not a collision.
		folderB := filepath.Join(w.rootDir, "Movies", "Coll 4K")
		fileA := filepath.Join(w.rootDir, "Movies", "Coll", "Coll.mkv")
		if err := os.Remove(filepath.Join(folderB, "Coll.mkv")); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(fileA, filepath.Join(folderB, "Coll.mkv")); err != nil {
			t.Fatal(err)
		}
		w.write(t, `UPDATE version_destination SET title_relative_folder = 'Movies/Coll 4K' WHERE slot_id = ?`,
			int64(otherSlot))
		got, err := w.lib.VersionDestination(ctx, w.roots, otherSlot)
		if err != nil {
			t.Fatal(err)
		}
		if got.State != "resolved" {
			t.Fatalf("hardlink binding = %+v, want resolved for distinct path", got)
		}
		info, err := os.Stat(fileA)
		if err != nil {
			t.Fatal(err)
		}
		if info.Sys() == nil {
			t.Fatal("no stat sys for link count")
		}
	})

	t.Run("AC-008", func(t *testing.T) {
		libID, _ := w.createOverHTTP(t, m05Settings("AccState"))
		titleID, slots := w.addTitle(t, libID, "State Film")
		hd, dc := slots[0], slots[1]
		if err := w.lib.SetMovieSlot(ctx, library.MovieSlotChange{SlotID: hd, State: "on_disk", SizeBytes: 700}); err != nil {
			t.Fatal(err)
		}
		if err := w.lib.RecordFile(ctx, library.FileRecord{
			SlotID: hd, RootKey: "media", RelativePath: "State/hd.mkv", SizeBytes: 700,
		}); err != nil {
			t.Fatal(err)
		}
		st, raw, _ := w.do(t, http.MethodGet, fmt.Sprintf("/api/v1/versions/%d/state", int64(hd)), "")
		if st != http.StatusOK {
			t.Fatalf("state status=%d body=%s", st, raw)
		}
		var state library.VersionState
		if err := json.Unmarshal(raw, &state); err != nil {
			t.Fatalf("decode state: %v", err)
		}
		if state.Status != "satisfied" || !state.Standing || !state.Satisfied ||
			state.OnDisk != 1 || state.Files != 1 || state.SizeBytes != 700 {
			t.Fatalf("hd state = %+v, want satisfied standing with 1 file", state)
		}
		// Independent recount from the slot's own file rows.
		if got := w.queryInt(t, `SELECT count(*) FROM file WHERE slot_id = ?`, int64(hd)); got != state.Files {
			t.Fatalf("file recount %d != state files %d", got, state.Files)
		}
		dcState, err := w.lib.ReadVersionState(ctx, dc)
		if err != nil || dcState.Status != "wanted" || dcState.Files != 0 {
			t.Fatalf("dc state = %+v err %v, want wanted sibling untouched", dcState, err)
		}
		// Verified missing changes coverage only: standing intent and the
		// policy revision stay exactly as they were.
		polRev := state.Policy.Revision
		if err := w.lib.SetMovieSlot(ctx, library.MovieSlotChange{SlotID: hd, State: "missing", SizeBytes: 0}); err != nil {
			t.Fatal(err)
		}
		missing, err := w.lib.ReadVersionState(ctx, hd)
		if err != nil {
			t.Fatal(err)
		}
		if missing.Status != "wanted" || missing.Satisfied || !missing.Standing ||
			missing.Policy.Revision != polRev {
			t.Fatalf("missing state = %+v, want wanted at unchanged policy revision %d", missing, polRev)
		}
		dcFinal, err := w.lib.ReadVersionState(ctx, dc)
		if err != nil || !reflect.DeepEqual(dcState, dcFinal) {
			t.Fatalf("sibling moved by hd work: %+v vs %+v", dcFinal, dcState)
		}
		_ = titleID
	})

	t.Run("AC-009", func(t *testing.T) {
		libA, _ := w.createOverHTTP(t, m05Settings("AccIdxA"))
		libBSettings := m05Settings("AccIdxB")
		libBSettings.Templates = []library.VersionTemplate{{Key: "hd", Primary: true}}
		libB, _ := w.createOverHTTP(t, libBSettings)
		titleID, slots := w.addTitle(t, libA, "Idx Film")
		hd := slots[0]
		if _, err := w.lib.AddMembership(ctx, library.MembershipRequest{
			LibraryID: library.LibraryID(libB), MetadataID: w.metaOf(t, titleID),
			Kind: "movie", Name: "Idx Film",
		}); err != nil {
			t.Fatal(err)
		}
		if err := w.lib.SetLibraryIndexers(ctx, library.LibraryID(libA), []string{"idx-a", "idx-b"}); err != nil {
			t.Fatal(err)
		}
		if err := w.lib.SetLibraryIndexers(ctx, library.LibraryID(libB), []string{"idx-c"}); err != nil {
			t.Fatal(err)
		}
		holdsBefore := w.queryInt(t, `SELECT count(*) FROM review_hold WHERE reason_code = 'restriction_empty_intersection'`)
		st, raw, _ := w.do(t, http.MethodGet, fmt.Sprintf("/api/v1/versions/%d/state", int64(hd)), "")
		if st != http.StatusOK {
			t.Fatalf("state status=%d body=%s", st, raw)
		}
		var paused library.VersionState
		if err := json.Unmarshal(raw, &paused); err != nil {
			t.Fatalf("decode state: %v", err)
		}
		if paused.Status != "restricted" || !paused.Restrictions.Paused || !paused.Standing ||
			len(paused.Restrictions.Allowed) != 0 {
			t.Fatalf("paused = %+v, want restricted paused with standing intent kept", paused)
		}
		wantSources := []string{
			fmt.Sprintf("library:%d", libA), fmt.Sprintf("library:%d", libB),
		}
		slices.Sort(wantSources)
		var gotSources []string
		for _, c := range paused.Restrictions.Causes {
			gotSources = append(gotSources, c.Source)
			if c.Reason != string(library.ReasonRestrictionEmptyIntersection) || len(c.Indexers) == 0 {
				t.Fatalf("cause = %+v, want restriction_empty_intersection with indexers", c)
			}
		}
		slices.Sort(gotSources)
		if !slices.Equal(gotSources, wantSources) {
			t.Fatalf("cause sources = %v, want %v", gotSources, wantSources)
		}
		if got := w.queryInt(t, `SELECT count(*) FROM review_hold WHERE reason_code = 'restriction_empty_intersection'`); got != holdsBefore {
			t.Fatalf("read wrote holds: %d -> %d, want read-only", holdsBefore, got)
		}
		// A shared indexer lifts the pause: nonempty valid controls work.
		if err := w.lib.SetLibraryIndexers(ctx, library.LibraryID(libB), []string{"idx-b", "idx-c"}); err != nil {
			t.Fatal(err)
		}
		lifted, err := w.lib.ReadVersionState(ctx, hd)
		if err != nil || lifted.Restrictions.Paused ||
			!slices.Equal(lifted.Restrictions.Allowed, []string{"idx-b"}) {
			t.Fatalf("lifted = %+v err %v, want allowed [idx-b] unpaused", lifted, err)
		}
	})

	t.Run("AC-010", func(t *testing.T) {
		m05Blocked(t, "no per-language descriptive-metadata cache producer (metadata identity x language) exists; "+
			"metadata facts are stored per title under one configured language and there is no TestM05Description body")
	})

	t.Run("AC-011", func(t *testing.T) {
		m05Blocked(t, "no rename-preview producer binds a slot naming-language change to proposed paths/collisions; "+
			"PreviewRename renders the global naming config, ignores the request query, and is not keyed to a slot policy change")
	})

	t.Run("AC-012", func(t *testing.T) {
		_, hd, fileID, altID, need := w.protWorld(t, "AccProt12")
		_ = hd
		res := w.evaluate(t, library.ProtectionInput{OperationID: 42, RemovedArtifacts: []int64{fileID}})
		if res.Decision != "block" || !slices.Contains(res.LostNeeds, need.ID) {
			t.Fatalf("sole bilingual coverage removal = %+v, want block losing need %d", res, need.ID)
		}
		// Independent safe work continues: the unprotected artifact may go.
		res = w.evaluate(t, library.ProtectionInput{OperationID: 44, RemovedArtifacts: []int64{altID}})
		if res.Decision != "allow" || len(res.LostNeeds) != 0 {
			t.Fatalf("safe sibling removal = %+v, want allow with no losses", res)
		}
	})

	t.Run("AC-013", func(t *testing.T) {
		_, _, fileID, _, need := w.protWorld(t, "AccProt13")
		keep, _, err := w.lib.CreateKeep(ctx, library.KeepCreate{
			RequestID: w.req(), FileID: fileID,
			ArtifactIdentityDigest: strings.Repeat("a", 64), OwnerAuthorityRef: 1,
		})
		if err != nil {
			t.Fatalf("CreateKeep: %v", err)
		}
		res := w.evaluate(t, library.ProtectionInput{OperationID: 42, RemovedArtifacts: []int64{fileID}})
		if res.Decision != "block" || !slices.Contains(res.KeptArtifacts, fileID) {
			t.Fatalf("exact-keep removal = %+v, want block naming kept artifact %d", res, fileID)
		}
		grant, _, err := w.lib.CreateLossGrant(ctx, library.LossGrantCreate{
			RequestID: w.req(), OperationNamespace: "client.removal", OperationID: 42,
			NeedIDs: []int64{need.ID}, KeepIDs: []int64{keep.ID}, ArtifactIDs: []int64{fileID},
		})
		if err != nil {
			t.Fatalf("CreateLossGrant: %v", err)
		}
		res = w.evaluate(t, library.ProtectionInput{
			OperationID: 42, OperationNamespace: "client.removal",
			RemovedArtifacts: []int64{fileID}, LossGrantID: &grant.ID,
		})
		if res.Decision != "allow" || len(res.LostNeeds) != 1 || len(res.KeptArtifacts) != 1 {
			t.Fatalf("granted removal = %+v, want allow with disclosed loss", res)
		}
		res = w.evaluate(t, library.ProtectionInput{
			OperationID: 43, OperationNamespace: "client.removal",
			RemovedArtifacts: []int64{fileID}, LossGrantID: &grant.ID,
		})
		if res.Decision != "block" {
			t.Fatalf("wrong-operation grant = %+v, want block", res)
		}
	})

	t.Run("AC-014", func(t *testing.T) {
		_, hd, fileID, altID, _ := w.protWorld(t, "AccProt14")
		// A target set that moved after planning: unknown, never allow.
		res := w.evaluate(t, library.ProtectionInput{
			OperationID: 42, AcceptedTargetSetID: 1, AcceptedTargetSetRevision: 99,
			RemovedArtifacts: []int64{fileID},
		})
		if res.Decision != "unknown" || !slices.Contains(res.Reason, "stale_target_set") {
			t.Fatalf("stale target set = %+v, want unknown stale_target_set", res)
		}
		// A need that appeared after planning with unknown coverage
		// blocks the same stale approval as unknown.
		need2, _, err := w.lib.CreateNeed(ctx, library.NeedCreate{
			RequestID: w.req(), SlotID: hd, TargetSetID: 1, TargetSetRevision: 1,
			QualityPolicyID: 1, QualityRevision: 1, SourceKind: "standing_interest",
			SourceReference: "interest-1", SourceRevision: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		w.write(t, `INSERT INTO version_coverage_witness
			(need_id, need_revision, file_id, publication_receipt_id, assignment_revision,
			 facts_revision, covered_target_set_id, covered_target_set_revision, state)
			VALUES (?, 1, ?, 1, 1, 1, 1, 1, 'unknown')`, need2.ID, fileID)
		res = w.evaluate(t, library.ProtectionInput{OperationID: 46, RemovedArtifacts: []int64{fileID}})
		if res.Decision != "unknown" || !slices.Contains(res.Reason, "coverage_unknown") {
			t.Fatalf("late unknown need = %+v, want unknown coverage_unknown", res)
		}
		// A need also satisfied by a surviving artifact is not lost when
		// the other artifact goes: current coverage is re-evaluated.
		need3, _, err := w.lib.CreateNeed(ctx, library.NeedCreate{
			RequestID: w.req(), SlotID: hd, TargetSetID: 1, TargetSetRevision: 1,
			QualityPolicyID: 1, QualityRevision: 1, SourceKind: "owner",
			SourceReference: "owner-3", SourceRevision: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, fid := range []int64{fileID, altID} {
			w.write(t, `INSERT INTO version_coverage_witness
				(need_id, need_revision, file_id, publication_receipt_id, assignment_revision,
				 facts_revision, covered_target_set_id, covered_target_set_revision, state)
				VALUES (?, 1, ?, 1, 1, 1, 1, 1, 'satisfied')`, need3.ID, fid)
		}
		w.write(t, `DELETE FROM version_coverage_witness WHERE need_id = ? AND state = 'unknown'`, need2.ID)
		res = w.evaluate(t, library.ProtectionInput{OperationID: 47, RemovedArtifacts: []int64{fileID}})
		if slices.Contains(res.LostNeeds, need3.ID) {
			t.Fatalf("re-satisfied need lost = %+v, want preserved by surviving coverage", res)
		}
	})

	t.Run("AC-015", func(t *testing.T) {
		selSettings := m05Settings("AccSel15")
		selSettings.Defaults.Monitored = false
		libID, _ := w.createOverHTTP(t, selSettings)
		titleA, slotsA := w.addTitle(t, libID, "Sel A")
		titleB, slotsB := w.addTitle(t, libID, "Sel B")
		one := library.SelectionMemberRef{TitleID: titleA, SlotID: slotsA[0]}
		two := library.SelectionMemberRef{TitleID: titleB, SlotID: slotsB[0]}
		otherBefore := w.readVersion(t, slotsB[1])
		tru := true
		previewBody, _ := json.Marshal(map[string]any{
			"requestId": w.req(), "operation": "monitor", "monitored": tru,
			"explicit": []map[string]any{
				{"titleId": int64(one.TitleID), "slotId": int64(one.SlotID)},
				{"titleId": int64(two.TitleID), "slotId": int64(two.SlotID)},
				{"titleId": int64(one.TitleID), "slotId": int64(one.SlotID)},
			},
		})
		st, raw, prob := w.do(t, http.MethodPost, "/api/v1/library/selections", string(previewBody))
		if st != http.StatusOK && st != http.StatusCreated {
			t.Fatalf("preview status=%d code=%s body=%s", st, prob, raw)
		}
		var preview library.SelectionPreview
		if err := json.Unmarshal(raw, &preview); err != nil {
			t.Fatalf("decode preview: %v (%s)", err, raw)
		}
		if preview.ResolvedCount != 2 || len(preview.Items) != 2 || preview.PayloadDigest == "" {
			t.Fatalf("preview = %+v, want server-deduped 2 items with digest", preview)
		}
		// Cancel: never executing leaves every slot at its prior revision.
		revBefore := w.readVersion(t, one.SlotID).Policy.Revision
		// Wrong digest refuses before any effect.
		badExec, _ := json.Marshal(map[string]any{
			"expectedRevision": preview.Revision, "requestId": w.req(),
			"payloadDigest": strings.Repeat("0", 64), "operation": "monitor", "monitored": tru,
		})
		st, _, prob = w.do(t, http.MethodPost,
			fmt.Sprintf("/api/v1/library/selections/%d/execute", preview.SelectionID), string(badExec))
		if st != http.StatusConflict || prob != "request_conflict" {
			t.Fatalf("wrong-digest execute status=%d code=%s, want 409 request_conflict", st, prob)
		}
		if got := w.readVersion(t, one.SlotID).Policy.Revision; got != revBefore {
			t.Fatalf("refused execute moved revision %d -> %d", revBefore, got)
		}
		// Forged explicit refs are denied at preview resolution itself:
		// no stored selection is created for them and the genuine
		// sibling is untouched.
		if _, err := w.lib.PreviewSelection(ctx, library.SelectionRequest{
			RequestID: w.req(), Operation: library.SelectionMonitor, Monitored: &tru,
			Explicit: []library.SelectionMemberRef{
				one, {TitleID: titleB, SlotID: library.SlotID(999999)},
			},
		}); !errors.Is(err, library.ErrNotFound) {
			t.Fatalf("forged preview err = %v, want ErrNotFound denial", err)
		}
		if after := w.readVersion(t, slotsB[1]); !reflect.DeepEqual(otherBefore.Policy, after.Policy) {
			t.Fatal("forged execute touched an unselected sibling slot")
		}
		// Correct execution applies exactly the reviewed membership once.
		execBody, _ := json.Marshal(map[string]any{
			"expectedRevision": preview.Revision, "requestId": w.req(),
			"payloadDigest": preview.PayloadDigest, "operation": "monitor", "monitored": tru,
		})
		st, raw, prob = w.do(t, http.MethodPost,
			fmt.Sprintf("/api/v1/library/selections/%d/execute", preview.SelectionID), string(execBody))
		if st != http.StatusOK {
			t.Fatalf("execute status=%d code=%s body=%s", st, prob, raw)
		}
		var receipt library.SelectionReceipt
		if err := json.Unmarshal(raw, &receipt); err != nil {
			t.Fatalf("decode receipt: %v", err)
		}
		if receipt.State != "complete" || receipt.AppliedCount != 2 {
			t.Fatalf("receipt = %+v, want complete applied 2", receipt)
		}
	})

	t.Run("AC-016", func(t *testing.T) {
		settings := m05Settings("AccSel16")
		settings.Defaults.Monitored = false
		libID, _ := w.createOverHTTP(t, settings)
		w.addTitle(t, libID, "Frozen A")
		w.addTitle(t, libID, "Frozen B")
		tru := true
		// Filter-preview the unmonitored slots of this library.
		query := &library.BrowseQuery{
			LibraryID: library.LibraryID(libID), Language: "en", Kind: "movie", Limit: 500,
			Filter: `{"predicates":[{"property":"monitored","operator":"is","value":false}]}`,
		}
		preview, err := w.lib.PreviewSelection(ctx, library.SelectionRequest{
			RequestID: w.req(), Operation: library.SelectionMonitor, Monitored: &tru, Query: query,
		})
		if err != nil {
			t.Fatalf("filter preview: %v", err)
		}
		// Browse walks one member per title (its primary slot), so the
		// two seeded titles resolve to two members.
		if preview.ResolvedCount != 2 || len(preview.Items) != 2 {
			t.Fatalf("preview resolved %d items %d, want the 2 unmonitored titles of this library",
				preview.ResolvedCount, len(preview.Items))
		}
		wantRefs := make([]library.SlotID, 0, 2)
		for _, item := range preview.Items {
			wantRefs = append(wantRefs, item.SlotID)
		}
		// Own-effect drift: monitor every previewed slot through the
		// direct writer, so a re-evaluated filter would now resolve
		// nothing. Execution must still consume the stored membership.
		for _, item := range preview.Items {
			cur := w.libReadVersion(t, item.SlotID)
			if _, _, err := w.lib.PatchVersion(ctx, item.SlotID, library.VersionPatch{
				RequestID: w.req(), ExpectedRevision: cur.Policy.Revision, Monitored: &tru,
			}); err != nil {
				t.Fatal(err)
			}
		}
		receipt, err := w.lib.ExecuteSelection(ctx, library.SelectionExecute{
			SelectionID: preview.SelectionID, ExpectedRevision: preview.Revision,
			RequestID: w.req(), PayloadDigest: preview.PayloadDigest,
			Operation: library.SelectionMonitor, Monitored: &tru,
		})
		if err != nil {
			t.Fatalf("execute frozen selection: %v", err)
		}
		if receipt.ReviewedCount != preview.ResolvedCount || len(receipt.Items) != len(preview.Items) {
			t.Fatalf("receipt reviewed %d items %d, want stored membership %d/%d (filter not re-evaluated)",
				receipt.ReviewedCount, len(receipt.Items), preview.ResolvedCount, len(preview.Items))
		}
		for i, item := range receipt.Items {
			if item.SlotID != wantRefs[i] {
				t.Fatalf("receipt item %d slot %d, want stored slot %d", i, int64(item.SlotID), int64(wantRefs[i]))
			}
		}
		// Stale range revision refuses before activation.
		if _, err := w.lib.PreviewSelection(ctx, library.SelectionRequest{
			RequestID: w.req(), Operation: library.SelectionMonitor, Monitored: &tru,
			Range: &library.SelectionRange{
				Query:            &library.BrowseQuery{Language: "en", Kind: "movie", Limit: 500},
				ExpectedRevision: 987654321,
			},
		}); !errors.Is(err, library.ErrRevisionConflict) {
			t.Fatalf("stale range err = %v, want ErrRevisionConflict", err)
		}
	})

	t.Run("AC-017", func(t *testing.T) {
		m05Blocked(t, "no interruptible per-item bulk execution/checkpoint-resume producer exists; "+
			"ExecuteSelection is a single atomic transaction (all items validated, then all applied), "+
			"so partial progress, crash-resume and per-item revocation cannot be exercised over a real body")
	})

	t.Run("AC-018", func(t *testing.T) {
		_, hd, fileID, altID, need := w.protWorld(t, "AccRetire18")
		titleID := w.libSlotTitle(t, hd)
		keep, _, err := w.lib.CreateKeep(ctx, library.KeepCreate{
			RequestID: w.req(), FileID: fileID,
			ArtifactIdentityDigest: strings.Repeat("a", 64), OwnerAuthorityRef: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		var genuineHist int64
		w.in.db.Write(ctx, func(tx *sql.Tx) error {
			r, err := tx.ExecContext(ctx, `INSERT INTO movie_history (title_id, slot_id, kind, detail, created_at)
				VALUES (?, ?, 'grabbed', 'synthetic', 1)`, int64(titleID), int64(hd))
			if err != nil {
				return err
			}
			genuineHist, _ = r.LastInsertId()
			return nil
		})
		preview, err := w.lib.PreviewRetirement(ctx, library.RetirementPreviewInput{
			RequestID: w.req(), SlotID: hd, OperationID: 1001,
			SourceKind: "owner", SourceIdentity: "owner-1",
		})
		if err != nil {
			t.Fatalf("PreviewRetirement: %v", err)
		}
		if !preview.Sealed || preview.ScopeKind != "entire_version" ||
			!slices.Contains(preview.LostNeeds, need.ID) ||
			!slices.Contains(preview.KeptArtifacts, fileID) {
			t.Fatalf("preview = %+v, want sealed entire_version disclosing lost need %d and kept %d",
				preview, need.ID, fileID)
		}
		grant, _, err := w.lib.CreateLossGrant(ctx, library.LossGrantCreate{
			RequestID: w.req(), OperationNamespace: "library.movie_action", OperationID: 1001,
			NeedIDs: []int64{need.ID}, KeepIDs: []int64{keep.ID}, ArtifactIDs: []int64{fileID, altID},
		})
		if err != nil {
			t.Fatal(err)
		}
		execID := w.authExecSeed(t, 1001, int64(hd))
		monitored := func() int64 {
			return w.queryInt(t, `SELECT monitored FROM slot WHERE id = ?`, int64(hd))
		}
		// Ungranted accept refuses and changes nothing.
		if _, err := w.lib.RetireVersion(ctx, library.RetirementAccept{
			RequestID: w.req(), PreviewID: preview.ID, PreviewRevision: preview.Revision,
			ExecutionRef: execID, SourceKind: "owner", SourceIdentity: "owner-1",
		}); !errors.Is(err, library.ErrRequestConflict) {
			t.Fatalf("ungranted accept err = %v, want ErrRequestConflict", err)
		}
		if monitored() != 1 {
			t.Fatal("refused accept unmonitored the slot")
		}
		hist := genuineHist
		receipt, err := w.lib.RetireVersion(ctx, library.RetirementAccept{
			RequestID: w.req(), PreviewID: preview.ID, PreviewRevision: preview.Revision,
			ExecutionRef: execID, LossGrantID: &grant.ID, HistoryRef: &hist,
			SourceKind: "owner", SourceIdentity: "owner-1",
		})
		if err != nil {
			t.Fatalf("RetireVersion: %v", err)
		}
		if receipt.HistoryRef == nil || *receipt.HistoryRef != genuineHist {
			t.Fatalf("receipt = %+v, want genuine history ref %d", receipt, genuineHist)
		}
		if monitored() != 0 {
			t.Fatal("accepted retirement did not stop standing acquisition intent")
		}
		if got := w.queryInt(t, `SELECT count(*) FROM file WHERE slot_id = ?`, int64(hd)); got != 2 {
			t.Fatalf("files after retire = %d, want 2 preserved (intent only)", got)
		}
		if got := w.queryInt(t, `SELECT count(*) FROM slot WHERE id = ? AND monitored = 0`, int64(hd)); got != 1 {
			t.Fatalf("retired slot rows = %d, want 1", got)
		}
		// Unchanged recurring echo from the same source is suppressed:
		// it cannot immediately reacquire the retired version.
		if _, err := w.lib.PreviewRetirement(ctx, library.RetirementPreviewInput{
			RequestID: w.req(), SlotID: hd, OperationID: 1002,
			SourceKind: "owner", SourceIdentity: "owner-1",
		}); !errors.Is(err, library.ErrRetirementSuppressed) {
			t.Fatalf("echo preview err = %v, want ErrRetirementSuppressed", err)
		}
	})

	t.Run("AC-019", func(t *testing.T) {
		libID, _ := w.createOverHTTP(t, m05Settings("AccFinite19"))
		titleID, slots := w.addTitle(t, libID, "Finite Film")
		hd := slots[0]
		// Exhausted finite search state must survive retirement and the
		// explicit renewal that restores standing intent (spent search
		// authority is never renewed by either transition).
		w.policySeed(t, hd, titleID, int64(7), "exhausted")
		finite := func() (int64, string) {
			var id int64
			var st string
			if err := w.in.db.Read(ctx, func(tx *sql.Tx) error {
				return tx.QueryRowContext(ctx,
					`SELECT finite_search_id, finite_state FROM version_policy WHERE slot_id = ?`,
					int64(hd)).Scan(&id, &st)
			}); err != nil {
				t.Fatal(err)
			}
			return id, st
		}
		preview, err := w.lib.PreviewRetirement(ctx, library.RetirementPreviewInput{
			RequestID: w.req(), SlotID: hd, OperationID: 2001,
			SourceKind: "owner", SourceIdentity: "owner-1",
		})
		if err != nil {
			t.Fatalf("PreviewRetirement: %v", err)
		}
		execID := w.authExecSeed(t, 2001, int64(hd))
		// No needs are lost here, so no grant is required.
		if _, err := w.lib.RetireVersion(ctx, library.RetirementAccept{
			RequestID: w.req(), PreviewID: preview.ID, PreviewRevision: preview.Revision,
			ExecutionRef: execID, SourceKind: "owner", SourceIdentity: "owner-1",
		}); err != nil {
			t.Fatalf("RetireVersion: %v", err)
		}
		if id, st := finite(); id != 7 || st != "exhausted" {
			t.Fatalf("finite after retire = %d/%s, want untouched 7/exhausted", id, st)
		}
		sum := w.libReadVersion(t, hd)
		if sum.Policy.Stopping.FiniteState != "exhausted" {
			t.Fatalf("stopping = %+v, want finite state exhausted retained", sum.Policy.Stopping)
		}
		if _, err := w.lib.RenewRetirementIntent(ctx, library.RetirementRenew{
			RequestID: w.req(), SlotID: hd,
		}); err != nil {
			t.Fatalf("RenewRetirementIntent: %v", err)
		}
		if id, st := finite(); id != 7 || st != "exhausted" {
			t.Fatalf("finite after renew = %d/%s, want untouched 7/exhausted (authority not renewed)", id, st)
		}
		if got := w.queryInt(t, `SELECT monitored FROM slot WHERE id = ?`, int64(hd)); got != 1 {
			t.Fatalf("monitored after renew = %d, want standing intent restored", got)
		}
	})

	t.Run("AC-020", func(t *testing.T) {
		libA, _ := w.createOverHTTP(t, m05Settings("AccAssignA"))
		other := m05Settings("AccAssignB")
		other.Templates = []library.VersionTemplate{{Key: "uhd", Primary: true}}
		libB, _ := w.createOverHTTP(t, other)
		titleID, slotsA := w.addTitle(t, libA, "Assign Film")
		slotA := slotsA[0]
		res, err := w.lib.AddMembership(ctx, library.MembershipRequest{
			LibraryID: library.LibraryID(libB), MetadataID: w.metaOf(t, titleID),
			Kind: "movie", Name: "Assign Film",
		})
		if err != nil {
			t.Fatal(err)
		}
		// As in AC-007: the uhd template slot already exists on the
		// title; the second library adds a membership, not a slot.
		slotB := slotsA[1]
		_ = res
		folder := filepath.Join(w.rootDir, "Movies", "Assign Film")
		if err := os.MkdirAll(folder, 0o755); err != nil {
			t.Fatal(err)
		}
		for name, payload := range map[string]string{"FilmHD.mkv": "x", "FilmUHD.mkv": "uu", "Film.srt": "x"} {
			if err := os.WriteFile(filepath.Join(folder, name), []byte(payload), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.lib.RecordFile(ctx, library.FileRecord{
			SlotID: slotA, RootKey: "media", RelativePath: "Movies/Assign Film/FilmHD.mkv", SizeBytes: 1,
		}); err != nil {
			t.Fatal(err)
		}
		if err := w.lib.RecordFile(ctx, library.FileRecord{
			SlotID: slotB, RootKey: "media", RelativePath: "Movies/Assign Film/Film.srt", SizeBytes: 1,
		}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := w.lib.BackfillVersions(ctx); err != nil {
			t.Fatal(err)
		}
		assign := func(cands []map[string]any) []library.AssignmentOutcome {
			body, _ := json.Marshal(map[string]any{"candidates": cands})
			st, raw, prob := w.do(t, http.MethodPost, "/api/v1/versions/assignments", string(body))
			if st != http.StatusOK {
				t.Fatalf("assign status=%d code=%s body=%s", st, prob, raw)
			}
			var out struct {
				Items []library.AssignmentOutcome `json:"items"`
			}
			if err := json.Unmarshal(raw, &out); err != nil {
				t.Fatalf("decode outcomes: %v (%s)", err, raw)
			}
			return out.Items
		}
		good := assign([]map[string]any{
			{"slotId": int64(slotA), "rootKey": "media",
				"relativePath": "Movies/Assign Film/FilmHD.mkv", "sizeBytes": 1, "correspondenceRef": "sel:hd"},
			{"slotId": int64(slotB), "rootKey": "media",
				"relativePath": "Movies/Assign Film/FilmUHD.mkv", "sizeBytes": 2, "correspondenceRef": "sel:uhd"},
		})
		if len(good) != 2 || good[0].State != "assigned" || good[1].State != "assigned" ||
			good[0].Receipt == "" || good[1].Receipt == "" || good[0].Receipt == good[1].Receipt {
			t.Fatalf("verified outcomes = %+v, want distinct assigned receipts", good)
		}
		unsafe := assign([]map[string]any{
			{"slotId": int64(slotB), "rootKey": "media",
				"relativePath": "Movies/Assign Film/FilmHD.mkv", "sizeBytes": 1, "correspondenceRef": "sel:steal"},
			{"slotId": int64(slotB), "rootKey": "media",
				"relativePath": "Movies/Assign Film/Guessed.mkv", "sizeBytes": 1, "correspondenceRef": ""},
		})
		if len(unsafe) != 2 || unsafe[0].State != "ambiguous" || unsafe[1].State != "ambiguous" ||
			unsafe[0].Receipt != "" || unsafe[1].Receipt != "" {
			t.Fatalf("unsafe outcomes = %+v, want ambiguous with no receipts", unsafe)
		}
		// Ownership and bytes: HD stays with slotA, UHD joins slotB, the
		// guessed path is never recorded, nothing moved or overwritten.
		owner := func(rel string) int64 {
			return w.queryInt(t, `SELECT slot_id FROM file WHERE root_key = 'media' AND relative_path = ?`, rel)
		}
		if got := owner("Movies/Assign Film/FilmHD.mkv"); got != int64(slotA) {
			t.Fatalf("HD owner = %d, want %d (no theft)", got, int64(slotA))
		}
		if got := owner("Movies/Assign Film/FilmUHD.mkv"); got != int64(slotB) {
			t.Fatalf("UHD owner = %d, want %d", got, int64(slotB))
		}
		if got := w.queryInt(t, `SELECT count(*) FROM file WHERE relative_path = 'Movies/Assign Film/Guessed.mkv'`); got != 0 {
			t.Fatalf("guessed file recorded %d rows, want 0", got)
		}
		for rel, want := range map[string]string{
			"Movies/Assign Film/FilmHD.mkv": "x", "Movies/Assign Film/FilmUHD.mkv": "uu",
		} {
			b, err := os.ReadFile(filepath.Join(w.rootDir, filepath.FromSlash(rel)))
			if err != nil || string(b) != want {
				t.Fatalf("%s bytes = %q err %v, want %q", rel, b, err, want)
			}
		}
	})

	t.Run("AC-021", func(t *testing.T) {
		m05Blocked(t, "no accepted destination-naming preset producer exists (no Plex edition / Jellyfin resolution preset enum, "+
			"render arm or template registry); the naming package renders only configured templates")
	})

	t.Run("AC-022", func(t *testing.T) {
		m05Blocked(t, "no expected destination-semantics producer exists (no provider/version/layout scope record or "+
			"source-provenance statement for version naming); filename-shape acknowledgement cannot be promoted to confirmation")
	})

	t.Run("AC-023", func(t *testing.T) {
		m05Blocked(t, "no browser/UI producer runs in this handler-level e2e harness; the full viewport/input/focus/RTL matrix "+
			"requires the built SPA under a real browser, which this test does not drive")
	})

	t.Run("AC-024", func(t *testing.T) {
		m05Blocked(t, "no M05-scoped current-authority-before-restoration/304 or SSE-gap producer is assembled for the versions "+
			"surface; restore-epoch recheck and last-mutation invalidation over version reads are not exercised by any real body")
	})

	t.Run("AC-025", func(t *testing.T) {
		m05Blocked(t, "no eligible inherited production profile cohort is available to this harness (real list50/Wanted150k p95<=20ms "+
			"measurement requires the admitted host benchmark orchestration); a synthetic local run must not claim the budget")
	})

	t.Run("AC-026", func(t *testing.T) {
		m05Blocked(t, "no assembled real upgrade/assignment/retirement consumer drives collision/ENOSPC/EXDEV/root-loss/cancel/uncertain-"+
			"publication faults through mandatory recycle/stage/verify/flush/publish; destination and assignment bodies alone cannot prove it")
	})
}

func (w *m05World) metaOf(t *testing.T, titleID library.TitleID) string {
	t.Helper()
	var meta string
	if err := w.in.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT metadata_id FROM title WHERE id = ?`, int64(titleID)).Scan(&meta)
	}); err != nil {
		t.Fatal(err)
	}
	return meta
}

func (w *m05World) libSlotTitle(t *testing.T, slotID library.SlotID) library.TitleID {
	t.Helper()
	sum := w.libReadVersion(t, slotID)
	return sum.Policy.TitleID
}

func (w *m05World) libReadVersion(t *testing.T, slotID library.SlotID) library.VersionSummary {
	t.Helper()
	sum, err := w.lib.ReadVersion(t.Context(), slotID)
	if err != nil {
		t.Fatalf("ReadVersion %d: %v", int64(slotID), err)
	}
	return sum
}

// authExecSeed inserts one accepted execution row for a retirement accept.
func (w *m05World) authExecSeed(t *testing.T, operationID int64, slotID int64) int64 {
	t.Helper()
	// auth_execution.installation_id is a 12-hex label by schema CHECK.
	inst := "0123456789ab"
	id := w.queryInt(t, `SELECT COALESCE(MAX(id), 0) + 1 FROM auth_execution`)
	hex64 := strings.Repeat("b", 64)
	w.write(t, `INSERT INTO auth_execution
		(id, installation_id, origin, operation_kind, operation_id, resource_kind, resource_id,
		 subject_kind, subject_key, subject_user_id, credential_kind, credential_revision,
		 permission_revision, identity_config_revision, restore_epoch, accepted_rights, payload_sha256, binding_sha256, expires_at, created_at)
		VALUES (?, ?, 'user_execution', 'library.retire', ?, 'slot', ?,
		 'user', ?, 1, 'key', 1, 1, 1, 1, '{}', ?, ?, 4102444800, 1)`,
		id, inst, operationID, slotID, strings.Repeat("c", 64), hex64, hex64)
	return id
}
