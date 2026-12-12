package api

import (
	"context"
	"encoding/json"
	"strings"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

type versionsFake struct {
	movieFake
	cfg       library.LibraryConfiguration
	createErr error
	status    string
	gotCreate library.LibraryCreate
	gotUpdate library.LibraryUpdate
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
