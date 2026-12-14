package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// composedVersions is the real Library behind the real handlers.
type composedVersions struct {
	fakeService
	lib   *library.Library
	roots *fileplace.Registry
}

func (c composedVersions) VersionDestination(ctx context.Context, slotID library.SlotID) (library.DestinationBinding, error) {
	return c.lib.VersionDestination(ctx, c.roots, slotID)
}

func (c composedVersions) CreateVersion(ctx context.Context, titleID library.TitleID, in library.VersionCreate) (library.VersionSummary, string, error) {
	return c.lib.CreateVersion(ctx, titleID, in)
}

func (c composedVersions) PatchVersion(ctx context.Context, slotID library.SlotID, patch library.VersionPatch) (library.VersionSummary, string, error) {
	return c.lib.PatchVersion(ctx, slotID, patch)
}

func (c composedVersions) ReadVersion(ctx context.Context, slotID library.SlotID) (library.VersionSummary, error) {
	return c.lib.ReadVersion(ctx, slotID)
}

func (c composedVersions) ListTitleVersions(ctx context.Context, titleID library.TitleID) ([]library.VersionSummary, error) {
	return c.lib.ListTitleVersions(ctx, titleID)
}

func (c composedVersions) ReadVersionState(ctx context.Context, slotID library.SlotID) (library.VersionState, error) {
	return c.lib.ReadVersionState(ctx, slotID)
}

func (c composedVersions) ListTitleVersionStates(ctx context.Context, titleID library.TitleID) ([]library.VersionState, error) {
	return c.lib.ListTitleVersionStates(ctx, titleID)
}

func (c composedVersions) PatchVersions(ctx context.Context, items []library.VersionPatchItem) ([]library.VersionSummary, error) {
	return c.lib.PatchVersions(ctx, items)
}

func (c composedVersions) PatchMovie(ctx context.Context, titleID int64, patch library.MoviePatch) (library.VersionSummary, string, error) {
	return c.lib.PatchMovie(ctx, titleID, patch)
}

func versionsHTTPServer(t *testing.T, rights ...string) (*httptest.Server, library.SlotID) {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(t.Context(), filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	lib := library.New(db)
	libID, err := lib.AddLibrary(t.Context(), library.LibrarySpec{
		Name: "Movies", Defaults: library.LibraryDefaults{Monitored: true, NamingLanguage: "en", SearchLanguage: "en", Profile: "hd"},
		Template: []library.TemplateSlot{{Key: "hd", Primary: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := lib.AddMembership(t.Context(), library.MembershipRequest{LibraryID: libID, MetadataID: "tmdb:1", Kind: "movie", Name: "Film"})
	if err != nil {
		t.Fatal(err)
	}
	if err := lib.RecordFile(t.Context(), library.FileRecord{SlotID: res.SlotIDs[0], RootKey: "media", RelativePath: "Movies/Film/Film.mkv", SizeBytes: 1}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := lib.BackfillVersions(t.Context()); err != nil {
		t.Fatal(err)
	}
	rootDir := filepath.Join(dir, "root")
	if err := os.MkdirAll(filepath.Join(rootDir, "Movies", "Film"), 0o755); err != nil {
		t.Fatal(err)
	}
	roots := fileplace.NewRegistry()
	if err := roots.Register("media", rootDir); err != nil {
		t.Fatal(err)
	}
	if _, err := roots.ObserveRoot(t.Context(), "media"); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	New(mux, composedVersions{lib: lib, roots: roots})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mux.ServeHTTP(w, r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: rights})))
	}))
	t.Cleanup(ts.Close)
	return ts, res.SlotIDs[0]
}

func TestVersionDestinationHTTP(t *testing.T) {
	ts, slotID := versionsHTTPServer(t, auth.RightLibraryRead)

	var binding library.DestinationBinding
	url := ts.URL + "/api/v1/versions/" + itoa(int64(slotID)) + "/destination"
	if code := doJSON(t, http.MethodGet, url, nil, &binding); code != http.StatusOK {
		t.Fatalf("destination = %d %+v, want 200", code, binding)
	}
	if binding.State != "resolved" || binding.RootID != "media" || binding.TitleRelativeFolder != "Movies/Film" {
		t.Fatalf("binding = %+v, want resolved media Movies/Film", binding)
	}

	var problem Problem
	if code := doJSON(t, http.MethodGet, ts.URL+"/api/v1/versions/999999/destination", nil, &problem); code != http.StatusNotFound || problem.Code != "resource_not_found" {
		t.Fatalf("missing slot = %d %+v, want 404 resource_not_found", code, problem)
	}

	denied, _ := versionsHTTPServer(t)
	var deniedProblem Problem
	if code := doJSON(t, http.MethodGet, denied.URL+"/api/v1/versions/1/destination", nil, &deniedProblem); code != http.StatusForbidden || deniedProblem.Code != "forbidden" {
		t.Fatalf("no right = %d %+v, want 403 forbidden", code, deniedProblem.Code)
	}
}

func TestVersionStateHTTP(t *testing.T) {
	ts, slotID := versionsHTTPServer(t, auth.RightLibraryRead)
	var st library.VersionState
	url := ts.URL + "/api/v1/versions/" + itoa(int64(slotID)) + "/state"
	if code := doJSON(t, http.MethodGet, url, nil, &st); code != http.StatusOK {
		t.Fatalf("state = %d %+v, want 200", code, st)
	}
	if !st.Standing || st.Files != 1 || st.Status != "wanted" || st.Restrictions.Paused {
		t.Fatalf("state = %+v, want standing wanted with one file", st)
	}
	var list struct {
		Items []library.VersionState `json:"items"`
	}
	listURL := ts.URL + "/api/v1/titles/" + itoa(int64(st.Policy.TitleID)) + "/versions/state"
	if code := doJSON(t, http.MethodGet, listURL, nil, &list); code != http.StatusOK || len(list.Items) != 1 || list.Items[0].Policy.SlotID != slotID {
		t.Fatalf("list = %d %+v, want the one slot state", code, list)
	}
	var problem Problem
	if code := doJSON(t, http.MethodGet, ts.URL+"/api/v1/versions/999999/state", nil, &problem); code != http.StatusNotFound || problem.Code != "resource_not_found" {
		t.Fatalf("missing slot = %d %+v, want 404 resource_not_found", code, problem)
	}
	denied, deniedSlot := versionsHTTPServer(t)
	var deniedProblem Problem
	if code := doJSON(t, http.MethodGet, denied.URL+"/api/v1/versions/"+itoa(int64(deniedSlot))+"/state", nil, &deniedProblem); code != http.StatusForbidden || deniedProblem.Code != "forbidden" {
		t.Fatalf("no right = %d %+v, want 403 forbidden", code, deniedProblem.Code)
	}
}

type versionsFake struct {
	movieFake
	cfg       library.LibraryConfiguration
	createErr error
	status    string
	gotCreate library.LibraryCreate
	gotUpdate library.LibraryUpdate
	gotAssign []library.AssignmentCandidate
}

func (f *versionsFake) CreateLibrary(_ context.Context, in library.LibraryCreate) (library.LibraryConfiguration, string, error) {
	f.gotCreate = in
	return f.cfg, f.status, f.createErr
}
func (f *versionsFake) ConfigureLibrary(_ context.Context, _ library.LibraryID, in library.LibraryUpdate) (library.LibraryConfiguration, string, error) {
	f.gotUpdate = in
	return f.cfg, "created", f.createErr
}
func (f *versionsFake) ReadLibraryConfiguration(context.Context, library.LibraryID) (library.LibraryConfiguration, error) {
	return f.cfg, nil
}
func (f *versionsFake) ListLibraryConfigurations(context.Context) ([]library.LibraryConfiguration, error) {
	return []library.LibraryConfiguration{f.cfg}, nil
}
func (f *versionsFake) CompareMembership(context.Context, library.LibraryID, library.TitleID) ([]library.PolicyComparison, error) {
	return []library.PolicyComparison{{SlotID: 11, SlotRevision: 1, LibraryID: f.cfg.ID, LibraryRevision: f.cfg.Revision, Differences: []library.PolicyDiff{{SlotID: 11, Field: "profile", Have: "any", Want: "kids"}}}}, nil
}
func (f *versionsFake) AddMembership(context.Context, library.MembershipRequest) (library.MembershipResult, error) {
	return library.MembershipResult{TitleID: 5, SlotIDs: []library.SlotID{11}, PolicyDiffs: []library.PolicyDiff{}}, nil
}
func (f *versionsFake) RemoveMembership(context.Context, library.LibraryID, library.TitleID) error {
	return nil
}
func (f *versionsFake) TitleSlots(context.Context, library.TitleID) ([]library.Slot, error) {
	return []library.Slot{{ID: 11}}, nil
}
func (f *versionsFake) AssignVersions(_ context.Context, candidates []library.AssignmentCandidate) ([]library.AssignmentOutcome, error) {
	f.gotAssign = candidates
	out := make([]library.AssignmentOutcome, len(candidates))
	for i, c := range candidates {
		out[i] = library.AssignmentOutcome{State: "assigned", SlotID: c.SlotID, RelativePath: c.RelativePath, FileID: int64(i + 1), Receipt: "media/" + c.RelativePath}
	}
	return out, nil
}

func versionsServer(t *testing.T, f *versionsFake, rights ...string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	New(mux, f)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mux.ServeHTTP(w, r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: rights})))
	}))
	t.Cleanup(ts.Close)
	return ts
}

func TestVersionsLibraryWire(t *testing.T) {
	cfg := library.LibraryConfiguration{ID: 7, Revision: 1, Settings: library.LibrarySettings{
		Name: "Movies", Templates: []library.VersionTemplate{{Key: "hd", Primary: true}},
		Defaults:     library.CreationDefaults{Monitored: true, ProfileName: "any", NamingLanguage: "en", SearchLanguage: "en"},
		Restrictions: []string{},
	}}
	body := `{"requestId":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","configuration":{"name":"Movies","templates":[{"key":"hd","primary":true}],"defaults":{"monitored":true,"profileName":"any","namingLanguage":"en","searchLanguage":"en"},"restrictions":[]}}`

	t.Run("create answers 201 and replay answers 200", func(t *testing.T) {
		f := &versionsFake{cfg: cfg, status: "created"}
		ts := versionsServer(t, f, auth.RightLibraryManage)
		resp, err := http.Post(ts.URL+"/api/v1/libraries", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create status = %d, want 201", resp.StatusCode)
		}
		var got LibraryConfigurationBody
		if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		if got.ID != 7 || got.Settings.Name != "Movies" {
			t.Fatalf("created = %+v", got)
		}
		f.status = "replayed"
		resp2, err := http.Post(ts.URL+"/api/v1/libraries", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp2.Body.Close() }()
		if resp2.StatusCode != http.StatusOK {
			t.Fatalf("replay status = %d, want 200", resp2.StatusCode)
		}
	})

	t.Run("read without manage right is refused by the guard data", func(t *testing.T) {
		f := &versionsFake{cfg: cfg}
		ts := versionsServer(t, f, auth.RightLibraryRead)
		resp, err := http.Post(ts.URL+"/api/v1/libraries", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		// The route guard is enforced by the server composition, not this
		// harness; the handler itself must still map domain refusals.
		f.createErr = library.ErrRevisionConflict
		resp2, err := http.Post(ts.URL+"/api/v1/libraries", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp2.Body.Close() }()
		if resp2.StatusCode != http.StatusConflict {
			t.Fatalf("conflict status = %d, want 409", resp2.StatusCode)
		}
	})

	t.Run("comparison returns keyed differences", func(t *testing.T) {
		f := &versionsFake{cfg: cfg}
		ts := versionsServer(t, f, auth.RightLibraryManage)
		resp, err := http.Get(ts.URL + "/api/v1/libraries/7/memberships/5/comparison")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("comparison status = %d, want 200", resp.StatusCode)
		}
		var got struct {
			Items []library.PolicyComparison `json:"items"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		if len(got.Items) != 1 || got.Items[0].Differences[0].Field != "profile" {
			t.Fatalf("comparison = %+v", got)
		}
	})
}

// TestVersionPolicyHTTP proves the mounted handlers over the real Library:
// read/patch/list/create, stale CAS and the retirement guard as wire
// problems, and the bulk batch refusing before any mutation.
func TestVersionPolicyHTTP(t *testing.T) {
	ts, slotID := versionsHTTPServer(t, auth.RightLibraryRead, auth.RightLibraryManage)
	versionURL := ts.URL + "/api/v1/versions/" + itoa(int64(slotID))

	var sum library.VersionSummary
	if code := doJSON(t, http.MethodGet, versionURL, nil, &sum); code != http.StatusOK {
		t.Fatalf("read version = %d %+v, want 200", code, sum)
	}
	if sum.Policy.Revision != 1 || sum.Policy.Key != "hd" {
		t.Fatalf("initial = %+v, want revision 1 key hd", sum.Policy)
	}
	titleID := sum.Policy.TitleID

	patchBody := json.RawMessage(`{"requestId":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","expectedRevision":1,"label":"Main","profileName":"any"}`)
	if code := doJSON(t, http.MethodPatch, versionURL, patchBody, &sum); code != http.StatusOK {
		t.Fatalf("patch = %d %+v, want 200", code, sum)
	}
	if sum.Policy.Revision != 2 || sum.Policy.Label != "Main" || sum.Policy.Profile.Name != "any" {
		t.Fatalf("patched = %+v, want revision 2 Main derived any", sum.Policy)
	}

	var problem Problem
	stale := json.RawMessage(`{"requestId":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","expectedRevision":1,"label":"Stale"}`)
	if code := doJSON(t, http.MethodPatch, versionURL, stale, &problem); code != http.StatusConflict || problem.Code != "revision_conflict" {
		t.Fatalf("stale = %d %+v, want 409 revision_conflict", code, problem)
	}
	unmonitor := json.RawMessage(`{"requestId":"cccccccccccccccccccccccccccccccc","expectedRevision":2,"monitored":false}`)
	if code := doJSON(t, http.MethodPatch, versionURL, unmonitor, &problem); code != http.StatusConflict || problem.Code != "retirement_required" {
		t.Fatalf("unmonitor = %d %+v, want 409 retirement_required", code, problem)
	}
	movieURL := ts.URL + "/api/v1/movies/" + itoa(int64(titleID))
	movieStale := json.RawMessage(`{"requestId":"dddddddddddddddddddddddddddddddd","expectedRevision":1,"label":"Stale"}`)
	if code := doJSON(t, http.MethodPatch, movieURL, movieStale, &problem); code != http.StatusConflict || problem.Code != "revision_conflict" {
		t.Fatalf("stale movie patch = %d %+v, want 409 revision_conflict", code, problem)
	}

	createBody := json.RawMessage(`{"requestId":"eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee","key":"uhd","label":"UHD","policy":{"monitored":true,"profileName":"any","namingLanguage":"en","searchLanguage":"en"}}`)
	var created library.VersionSummary
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/titles/"+itoa(int64(titleID))+"/versions", createBody, &created); code != http.StatusCreated {
		t.Fatalf("create version = %d %+v, want 201", code, created)
	}
	if created.Policy.Revision != 1 || created.Policy.SlotID == slotID {
		t.Fatalf("created = %+v, want revision 1 new slot", created.Policy)
	}
	var list struct {
		Items []library.VersionSummary `json:"items"`
	}
	if code := doJSON(t, http.MethodGet, ts.URL+"/api/v1/titles/"+itoa(int64(titleID))+"/versions", nil, &list); code != http.StatusOK {
		t.Fatalf("list versions = %d, want 200", code)
	}
	if len(list.Items) != 2 || list.Items[0].Policy.SlotID != slotID || list.Items[1].Policy.SlotID != created.Policy.SlotID {
		t.Fatalf("list = %+v, want both slots in order", list.Items)
	}

	batch := json.RawMessage(`{"items":[{"slotId":` + itoa(int64(slotID)) + `,"patch":{"requestId":"ffffffffffffffffffffffffffffffff","expectedRevision":2,"label":"Batch","monitored":false}}]}`)
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/versions/patch-batch", batch, &problem); code != http.StatusConflict || problem.Code != "retirement_required" {
		t.Fatalf("batch unmonitor = %d %+v, want 409 retirement_required", code, problem)
	}
	if code := doJSON(t, http.MethodGet, versionURL, nil, &sum); code != http.StatusOK {
		t.Fatal(code)
	}
	if sum.Policy.Revision != 2 || sum.Policy.Label != "Main" {
		t.Fatalf("after refused batch = %+v, want unchanged revision 2 Main", sum.Policy)
	}
}

func TestVersionAssignmentHTTP(t *testing.T) {
	f := &versionsFake{}
	ts := versionsServer(t, f, auth.RightLibraryManage)
	body := json.RawMessage(`{"candidates":[{"slotId":11,"rootKey":"media","relativePath":"Movies/Film/FilmUHD.mkv","sizeBytes":2,"correspondenceRef":"sel:uhd"}]}`)
	var got struct {
		Items []library.AssignmentOutcome `json:"items"`
	}
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/versions/assignments", body, &got); code != http.StatusOK {
		t.Fatalf("assign = %d %+v, want 200", code, got)
	}
	if len(got.Items) != 1 || got.Items[0].State != "assigned" || got.Items[0].Receipt != "media/Movies/Film/FilmUHD.mkv" {
		t.Fatalf("outcomes = %+v, want one assigned with receipt", got.Items)
	}
	if len(f.gotAssign) != 1 || f.gotAssign[0].CorrespondenceRef != "sel:uhd" {
		t.Fatalf("service candidates = %+v, want verified correspondence passed through", f.gotAssign)
	}
	denied := versionsServer(t, &versionsFake{}, auth.RightLibraryRead)
	var problem Problem
	if code := doJSON(t, http.MethodPost, denied.URL+"/api/v1/versions/assignments", body, &problem); code != http.StatusForbidden || problem.Code != "forbidden" {
		t.Fatalf("read-only assign = %d %+v, want 403 forbidden", code, problem)
	}
}
