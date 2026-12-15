package onboarding

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/interop"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// managerFetcher serves the recorded source fixture sections. It has no
// method parameter: a non-GET call is unrepresentable through Fetcher, so
// every source read is a GET by construction.
type managerFetcher struct {
	sections map[string]json.RawMessage
	paths    []string
}

func (f *managerFetcher) Get(_ context.Context, path string) ([]byte, error) {
	f.paths = append(f.paths, path)
	raw, ok := f.sections[path]
	if !ok {
		return nil, &interop.SourceFailure{Boundary: interop.BoundarySourceRead, Reason: "source_unavailable"}
	}
	return raw, nil
}

// TestM14ManagerImport proves the reachable manager-configuration import
// chain behind the onboarding step: the original source preview reads the
// connected manager over GET only, distinguishes checked, excluded and
// unknown scopes plus selected, preserved, conflicted, unmapped, missing-
// path and unsupported counts, and seals a dated report. Repeating the
// preview over unchanged source evidence converges to the same digest and
// counts — the duplicate source identity keeps holding as a conflict —
// while a source whose profile list can no longer be read reads partial,
// never complete. The preview imports nothing: no canonical title is
// created and the source media tree is byte-identical throughout. There
// is no accept/hydration producer behind this step yet (checkpoint), so
// this test claims the dry preview only, never a confirmation.
func TestM14ManagerImport(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(t.Context(), filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	raw, err := os.ReadFile(filepath.Join("..", "interop", "testdata", "source.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	fake := &managerFetcher{sections: map[string]json.RawMessage{
		"/api/v3/system/status":  doc["status"],
		"/api/v3/movie":          doc["movie"],
		"/api/v3/qualityprofile": doc["qualityprofile"],
		"/api/v3/tag":            doc["tag"],
	}}

	// The source media tree the manager describes: preview must never
	// write to it.
	mediaPath := filepath.Join(dir, "source-media", "Gamma", "Gamma.mkv")
	if err := os.MkdirAll(filepath.Dir(mediaPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mediaPath, []byte("source-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(mediaPath)
	if err != nil {
		t.Fatal(err)
	}

	svc := &interop.Service{
		DB:      db,
		Secrets: secret.New(db, dir),
		NewFetcher: func(string, *outbound.Target, func(context.Context) ([]byte, error)) interop.Fetcher {
			return fake
		},
	}
	conn, err := svc.InteropConnect(t.Context(), auth.Actor{}, interop.InteropConnectionCreate{
		RequestID: "00000000000000000000000000000001",
		Label:     "other box",
		URL:       "http://127.0.0.1:8989",
		APIKey:    "sentinel-secret",
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if conn.State != "supported" || conn.Profile == nil || conn.Profile.Family != "movie" {
		t.Fatalf("connection = %+v, want supported movie profile", conn)
	}

	in := interop.SelectionInput{
		Source:   interop.SourceInput{ConnectionID: &conn.ID},
		Entities: []string{"library", "tags", "quality_profiles"},
	}
	first, err := svc.InteropPreview(t.Context(), auth.Actor{}, in)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if first.Completeness != "complete" || first.SourceDigest == "" || first.ID == "" {
		t.Fatalf("first report = %+v, want complete sealed report", first)
	}
	// Movie fixture after dedupe: one kept title, one duplicate-source
	// conflict. The kept title and its tag/profile read checked; scopes
	// never selected read excluded; history reads unknown, never 0-read.
	if first.Counts.Selected != "1" || first.Counts.Preserve != "1" || first.Counts.Conflict != "1" {
		t.Fatalf("counts = %+v, want selected/preserve 1, conflict 1", first.Counts)
	}
	if first.Counts.UnmappedProfiles != "0" || first.Counts.Unsupported != "0" {
		t.Fatalf("counts = %+v, want unmapped/unsupported 0 on this fixture", first.Counts)
	}
	checkedCount := ""
	unknownHistory := false
	for _, c := range first.Checked {
		if c.Entity == "library" {
			checkedCount = c.Count
		}
	}
	for _, c := range first.Unknown {
		if c.Entity == "history" {
			unknownHistory = true
		}
	}
	if checkedCount != "1" || !unknownHistory || len(first.Excluded) == 0 {
		t.Fatalf("checked=%v unknown-history=%v excluded=%v, want library read, history unknown, rest excluded", first.Checked, unknownHistory, first.Excluded)
	}
	kinds := map[string]bool{}
	for _, issue := range first.Issues {
		kinds[issue.Kind] = true
	}
	if !kinds["identity_conflict"] {
		t.Fatalf("issues = %+v, want identity_conflict held", first.Issues)
	}

	// Repeat over unchanged evidence converges: same digest, same counts,
	// conflict still held — never a silent merge.
	second, err := svc.InteropPreview(t.Context(), auth.Actor{}, in)
	if err != nil {
		t.Fatalf("repeat preview: %v", err)
	}
	if second.SourceDigest != first.SourceDigest || second.Counts != first.Counts || second.Completeness != "complete" {
		t.Fatalf("repeat = digest %q counts %+v completeness %q, want convergence on %q %+v", second.SourceDigest, second.Counts, second.Completeness, first.SourceDigest, first.Counts)
	}
	if len(second.Issues) != len(first.Issues) {
		t.Fatalf("repeat issues = %d, want %d (conflict holds)", len(second.Issues), len(first.Issues))
	}

	// Partial: with the profile list unreadable the report says partial,
	// never complete — a partial count cannot seal a full confirmation.
	delete(fake.sections, "/api/v3/qualityprofile")
	partial, err := svc.InteropPreview(t.Context(), auth.Actor{}, in)
	if err != nil {
		t.Fatalf("partial preview: %v", err)
	}
	if partial.Completeness != "partial" {
		t.Fatalf("completeness = %q, want partial without profiles", partial.Completeness)
	}

	// Dry: every source read was a GET path, no canonical title exists,
	// and the source media bytes and mtime are unchanged.
	if len(fake.paths) == 0 {
		t.Fatal("preview performed no source reads")
	}
	for _, p := range fake.paths {
		if len(p) < 8 || p[:8] != "/api/v3/" {
			t.Fatalf("non-read path %q", p)
		}
	}
	var titles, previews int
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(t.Context(), `SELECT count(*) FROM title`).Scan(&titles); err != nil {
			return err
		}
		return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM interop_preview WHERE state = 'sealed'`).Scan(&previews)
	}); err != nil {
		t.Fatal(err)
	}
	if titles != 0 {
		t.Fatalf("titles = %d, want 0: a preview imports nothing", titles)
	}
	if previews != 3 {
		t.Fatalf("sealed previews = %d, want 3 (one per preview call)", previews)
	}
	body, err := os.ReadFile(mediaPath)
	if err != nil || string(body) != "source-bytes" {
		t.Fatalf("source media = %q err %v, want unchanged", body, err)
	}
	after, err := os.Stat(mediaPath)
	if err != nil || !after.ModTime().Equal(st.ModTime()) {
		t.Fatalf("source mtime changed: %v err %v", after.ModTime(), err)
	}
	marker(t, "M14-I2-PASS")
}
