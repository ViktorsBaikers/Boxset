package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/files"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// composedFiles is the real catalogue service behind the real handlers, so
// the HTTP surface reads the same rows a scan wrote.
type composedFiles struct {
	fakeService
	svc *files.Service
}

func (c composedFiles) Catalogue(ctx context.Context) (files.Catalogue, error) {
	return c.svc.Catalogue(ctx)
}

func (c composedFiles) ScanCatalogue(ctx context.Context, rootPath string) (files.Generation, error) {
	return c.svc.Scan(ctx, rootPath)
}

func (c composedFiles) DiagnosePath(ctx context.Context, rootPath string) (files.PathReport, error) {
	return c.svc.DiagnosePath(ctx, rootPath)
}

func (c composedFiles) PreviewTransfer(ctx context.Context, in files.AdmissionInput) (files.TransferPreview, error) {
	return c.svc.PreviewTransfer(ctx, in)
}

func (c composedFiles) ResolveBinScope(ctx context.Context, in files.BinScopeInput) (files.BinScope, error) {
	return c.svc.ResolveBinScope(ctx, in)
}

func (c composedFiles) Excludes(scope files.BinScope, candidate string) (bool, bool) {
	return c.svc.Excludes(scope, candidate)
}

func (c composedFiles) Verify(ctx context.Context, rootPath string) (files.ScanDelta, error) {
	return c.svc.Verify(ctx, rootPath)
}

func (c composedFiles) Inspect(ctx context.Context, rootPath, relativePath string) (files.InspectionResult, error) {
	return c.svc.Inspect(ctx, rootPath, relativePath)
}

func filesHTTPServer(t *testing.T, rights ...string) *httptest.Server {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(t.Context(), filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	svc := &composedFiles{svc: files.New(db, files.Config{Now: func() time.Time { return time.Unix(1705028645, 0) }})}
	mux := http.NewServeMux()
	New(mux, svc)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mux.ServeHTTP(w, r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: rights})))
	}))
	t.Cleanup(ts.Close)
	return ts
}

// TestM07CatalogueHTTP proves the authorized catalogue surface: an empty
// view before any scan, a typed refusal for an unavailable root, then the
// scanned inventory read back through the same handlers.
func TestM07CatalogueHTTP(t *testing.T) {
	ts := filesHTTPServer(t, auth.RightLibraryRead, auth.RightLibraryManage)

	var empty files.Catalogue
	if code := doJSON(t, http.MethodGet, ts.URL+"/api/v1/files/catalogue", nil, &empty); code != http.StatusOK {
		t.Fatalf("empty catalogue = %d %+v", code, empty)
	}
	if empty.Generation != nil || len(empty.Observations) != 0 {
		t.Fatalf("empty catalogue = %+v, want no generation and no rows", empty)
	}

	var problem Problem
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/files/catalogue/scan", map[string]any{
		"rootPath": filepath.Join(t.TempDir(), "missing"),
	}, &problem); code != http.StatusUnprocessableEntity || problem.Code != "root_unavailable" {
		t.Fatalf("missing root scan = %d %+v, want 422 root_unavailable", code, problem)
	}

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "Movie.2024.mkv"), []byte("movie"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("notes"), 0o644); err != nil {
		t.Fatal(err)
	}
	var gen files.Generation
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/files/catalogue/scan", map[string]any{
		"rootPath": root,
	}, &gen); code != http.StatusOK {
		t.Fatalf("scan = %d %+v", code, gen)
	}
	if gen.State != "complete" || gen.ActivatedAt == nil || gen.EntryCount != 2 || gen.CandidateCount != 1 {
		t.Fatalf("scan generation = %+v", gen)
	}

	var view files.Catalogue
	if code := doJSON(t, http.MethodGet, ts.URL+"/api/v1/files/catalogue", nil, &view); code != http.StatusOK {
		t.Fatalf("catalogue = %d %+v", code, view)
	}
	if view.Generation == nil || view.Generation.ID != gen.ID || len(view.Observations) != 2 {
		t.Fatalf("catalogue view = %+v", view)
	}
	byPath := map[string]files.Observation{}
	for _, o := range view.Observations {
		byPath[o.RawRelativePath] = o
	}
	if o := byPath["Movie.2024.mkv"]; o.Kind != "media" || o.Classification != "candidate" {
		t.Fatalf("movie observation = %+v", o)
	}
	if o := byPath["notes.txt"]; o.Kind != "unknown" || o.Classification != "unmatched" {
		t.Fatalf("notes observation = %+v", o)
	}

	var report files.PathReport
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/files/path/diagnose", map[string]any{
		"rootPath": root,
	}, &report); code != http.StatusOK {
		t.Fatalf("diagnose = %d %+v", code, report)
	}
	if report.State != "available" || report.Case != "sensitive" || report.RootDigest == "" {
		t.Fatalf("diagnosis = %+v", report)
	}
	var unavailable files.PathReport
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/files/path/diagnose", map[string]any{
		"rootPath": filepath.Join(root, "missing"),
	}, &unavailable); code != http.StatusOK || unavailable.State != "unavailable" {
		t.Fatalf("missing diagnosis = %d %+v, want a 200 unavailable report", code, unavailable)
	}

	var preview files.TransferPreview
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/files/transfer/preview", map[string]any{
		"rootPath": root, "sourcePath": "Movie.2024.mkv", "destinationPath": "copy.mkv",
		"sizeBytes": 830512414, "mode": "auto",
	}, &preview); code != http.StatusOK {
		t.Fatalf("preview = %d %+v", code, preview)
	}
	if preview.Mode != "hardlink" || preview.RequiredBytes != 0 || !preview.Sufficient {
		t.Fatalf("transfer preview = %+v, want zero-charge hardlink on this root", preview)
	}
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/files/transfer/preview", map[string]any{
		"rootPath": root, "sourcePath": "Movie.2024.mkv", "destinationPath": "copy.mkv",
		"sizeBytes": 1, "mode": "copy", "expectedRootDigest": "stale",
	}, &preview); code != http.StatusOK || preview.Mode != "none" || preview.Reason != "root_changed" {
		t.Fatalf("stale preview = %d %+v, want root_changed refusal", code, preview)
	}

	var binReport BinScopeReport
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/files/bin/scope", map[string]any{
		"rootPath":   root,
		"candidates": []string{".boxset-recycle/movie-placeholder", "Movie.2024.mkv"},
	}, &binReport); code != http.StatusOK {
		t.Fatalf("bin scope = %d %+v", code, binReport)
	}
	if binReport.Scope.Mode != "default" || binReport.Scope.State != "resolved" || len(binReport.Exclusions) != 2 {
		t.Fatalf("bin report = %+v", binReport)
	}
	if !binReport.Exclusions[0].Excluded || !binReport.Exclusions[0].Known {
		t.Fatalf("bin member verdict = %+v, want excluded+known", binReport.Exclusions[0])
	}
	if binReport.Exclusions[1].Excluded {
		t.Fatalf("library media verdict = %+v, want not excluded", binReport.Exclusions[1])
	}
	for _, w := range binReport.Scope.Readers {
		if w.RuntimeProved {
			t.Fatalf("reader witness %+v claims runtime proof", w)
		}
	}

	var delta files.ScanDelta
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/files/scan/verify", map[string]any{
		"rootPath": root,
	}, &delta); code != http.StatusOK {
		t.Fatalf("verify = %d %+v", code, delta)
	}
	if delta.State != "complete" || !delta.CoverageComplete || delta.Enumerated != 2 || delta.Statted != 2 {
		t.Fatalf("verify delta = %+v, want complete coverage of both files", delta)
	}
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/files/scan/verify", map[string]any{
		"rootPath": root,
	}, &delta); code != http.StatusOK || delta.Probed != 0 || delta.ProbeSkipped != 2 {
		t.Fatalf("re-verify = %d %+v, want all probes skipped unchanged", code, delta)
	}

	var inspected files.InspectionResult
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/files/inspection", map[string]any{
		"rootPath": root, "relativePath": "Movie.2024.mkv",
	}, &inspected); code != http.StatusOK {
		t.Fatalf("inspect = %d %+v", code, inspected)
	}
	// No producer is wired in this composition: the honest answer is
	// unsupported with the rooted facts preserved, never fabricated streams.
	if inspected.State != "unsupported" || inspected.Reason != "producer_unavailable" || len(inspected.Streams) != 0 {
		t.Fatalf("inspection = %+v, want unsupported/producer_unavailable", inspected)
	}
	if inspected.SizeBytes == 0 || inspected.SHA256 == "" || !inspected.Seekable {
		t.Fatalf("inspection facts = %+v", inspected)
	}

	// A principal without the manage right is refused before any scan.
	denied := filesHTTPServer(t, auth.RightLibraryRead)
	var deniedProblem Problem
	if code := doJSON(t, http.MethodPost, denied.URL+"/api/v1/files/catalogue/scan", map[string]any{
		"rootPath": root,
	}, &deniedProblem); code != http.StatusForbidden {
		t.Fatalf("scan without manage right = %d %+v, want 403", code, deniedProblem)
	}
}
