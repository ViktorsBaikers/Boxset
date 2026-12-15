package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/client"
	"github.com/ViktorsBaikers/Boxset/internal/profile"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

type profileService struct {
	fakeService
	db *store.DB
}

func (s *profileService) ListProfiles(ctx context.Context) ([]Profile, error) {
	var out []Profile
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		profiles, err := profile.List(ctx, tx)
		if err != nil {
			return err
		}
		out = make([]Profile, 0, len(profiles))
		for _, p := range profiles {
			out = append(out, profileOf(p))
		}
		return nil
	})
	return out, err
}

func (s *profileService) UpdateProfile(ctx context.Context, name string, patch ProfilePatch) (Profile, error) {
	var out Profile
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		updated, err := profile.Update(ctx, tx, name, profile.Patch{
			ExpectedRevision: patch.ExpectedRevision,
			Cutoff:           patch.Cutoff,
			SizeMinMiB:       patch.SizeMinMiB,
			SizeMaxMiB:       patch.SizeMaxMiB,
			Items:            profileItems(patch.Items),
		})
		if err != nil {
			return err
		}
		out = profileOf(updated)
		return nil
	})
	return out, err
}

func profileOf(p profile.Profile) Profile {
	out := Profile{Name: p.Name, Cutoff: p.Cutoff, SizeMinMiB: p.SizeMinMiB, SizeMaxMiB: p.SizeMaxMiB, Revision: p.Revision}
	for _, item := range p.Items {
		out.Items = append(out.Items, ProfileQuality{Quality: item.Quality, Allowed: item.Allowed, CustomFormatScore: item.CustomFormatScore})
	}
	return out
}

func profileItems(items []ProfileQuality) []profile.Item {
	out := make([]profile.Item, 0, len(items))
	for _, item := range items {
		out = append(out, profile.Item{Quality: item.Quality, Allowed: item.Allowed, CustomFormatScore: item.CustomFormatScore})
	}
	return out
}

func profileFixture(t *testing.T) http.Handler {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	mux := http.NewServeMux()
	New(mux, &profileService{db: db})
	return mux
}

func settingsRequest(t *testing.T, h http.Handler, method, target, body string, rights []string, credential string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, Prefix+target, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	ctx := r.Context()
	if rights != nil {
		ctx = auth.WithPrincipal(ctx, auth.Principal{Rights: rights})
	}
	if credential != "" {
		ctx = auth.WithSession(ctx, auth.Session{Credential: credential})
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r.WithContext(ctx))
	return w
}

var profileRead = []string{auth.RightStatusRead, auth.RightLibraryRead}

func problemCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var p Problem
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
		t.Fatalf("problem body %q: %v", w.Body.String(), err)
	}
	return p.Code
}

func profileList(t *testing.T, h http.Handler) []Profile {
	t.Helper()
	w := settingsRequest(t, h, "GET", "/settings/profiles", "", profileRead, "cookie")
	if w.Code != http.StatusOK {
		t.Fatalf("list profiles = %d %s", w.Code, w.Body.String())
	}
	var out []Profile
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestProfileReadAndEditContract(t *testing.T) {
	h := profileFixture(t)
	profiles := profileList(t, h)
	if len(profiles) != 3 {
		t.Fatalf("profiles = %d, want the three seeds", len(profiles))
	}
	names := []string{profiles[0].Name, profiles[1].Name, profiles[2].Name}
	if !slices.Equal(names, []string{"any", "HD-1080p", "HD-720p/SD"}) {
		t.Fatalf("profile order = %v", names)
	}

	if w := settingsRequest(t, h, "GET", "/settings/profiles", "", nil, ""); w.Code != http.StatusUnauthorized || problemCode(t, w) != "unauthenticated" {
		t.Fatalf("unauthenticated list = %d %s", w.Code, w.Body.String())
	}

	var target Profile
	for _, p := range profiles {
		if p.Name == "HD-1080p" {
			target = p
		}
	}
	if len(target.Items) != 19 || target.Cutoff != "bluray-1080p" {
		t.Fatalf("HD-1080p = %+v", target)
	}
	patchBody := func(p Profile, revision int64, cutoff string) string {
		t.Helper()
		body, err := json.Marshal(ProfilePatch{ExpectedRevision: revision, Cutoff: cutoff, SizeMinMiB: p.SizeMinMiB, SizeMaxMiB: p.SizeMaxMiB, Items: p.Items})
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}

	if w := settingsRequest(t, h, "PATCH", "/settings/profiles/HD-1080p", patchBody(target, target.Revision, target.Cutoff), profileRead, "key"); w.Code != http.StatusForbidden || problemCode(t, w) != "forbidden" {
		t.Fatalf("read-scope edit = %d %s", w.Code, w.Body.String())
	}
	if w := settingsRequest(t, h, "PATCH", "/settings/profiles/HD-1080p", patchBody(target, target.Revision+1, target.Cutoff), append(profileRead, auth.RightLibraryManage), "cookie"); w.Code != http.StatusConflict || problemCode(t, w) != "revision_conflict" {
		t.Fatalf("stale edit = %d %s", w.Code, w.Body.String())
	}
	if w := settingsRequest(t, h, "PATCH", "/settings/profiles/HD-1080p", patchBody(target, target.Revision, "not-a-quality"), append(profileRead, auth.RightLibraryManage), "cookie"); w.Code != http.StatusUnprocessableEntity || problemCode(t, w) != "profile_invalid" {
		t.Fatalf("invalid cutoff = %d %s", w.Code, w.Body.String())
	}
	if w := settingsRequest(t, h, "PATCH", "/settings/profiles/unknown", patchBody(target, target.Revision, target.Cutoff), append(profileRead, auth.RightLibraryManage), "cookie"); w.Code != http.StatusNotFound || problemCode(t, w) != "profile_not_found" {
		t.Fatalf("unknown profile = %d %s", w.Code, w.Body.String())
	}

	w := settingsRequest(t, h, "PATCH", "/settings/profiles/HD-1080p", patchBody(target, target.Revision, target.Cutoff), append(profileRead, auth.RightLibraryManage), "cookie")
	if w.Code != http.StatusOK {
		t.Fatalf("edit = %d %s", w.Code, w.Body.String())
	}
	var updated Profile
	if err := json.Unmarshal(w.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if updated.Revision != target.Revision+1 || updated.Cutoff != target.Cutoff || len(updated.Items) != 19 {
		t.Fatalf("updated = %+v", updated)
	}
}

type clientFake struct {
	fakeService
	schema ClientSchema
	view   ClientView
	save   client.ConfigSave
	tested string
	err    error
}

func (f *clientFake) ClientSchema(context.Context, client.ConfigSchemaQuery) (ClientSchema, error) {
	return f.schema, f.err
}

func (f *clientFake) SaveClientConfig(_ context.Context, save client.ConfigSave) (ClientView, error) {
	f.save = save
	return f.view, f.err
}

func (f *clientFake) ClientConfig(context.Context, string) (ClientView, error) {
	return f.view, f.err
}

func (f *clientFake) TestClientConfig(_ context.Context, id string) (ClientTest, error) {
	f.tested = id
	return ClientTest{State: "ok"}, f.err
}

func TestClientConfigHTTP(t *testing.T) {
	digest := strings.Repeat("a", 64)
	view := ClientView{
		ID: "cinema", Revision: 1, Kind: "qbittorrent", Name: "Cinema", Enabled: true,
		Protocol: "torrent", Priority: 5, Implementation: "qbittorrent", Version: "5.0.0", APIVersion: "2",
		OriginScheme: "https", OriginHost: "127.0.0.1", OriginPort: 8443, Category: "movies",
		PinConfigured: true, Credentials: []string{"password", "username"},
	}
	svc := &clientFake{
		schema: ClientSchema{ID: "qbittorrent.qbittorrent", Revision: 1, Digest: digest, Implementation: "qbittorrent", Version: "5.0.0", APIVersion: "2",
			Fields: []ClientField{{Field: "username", Type: "text", Required: true, Masked: true}}},
		view: view,
	}
	mux := http.NewServeMux()
	New(mux, svc)
	manage := []string{auth.RightProvidersManage}

	w := settingsRequest(t, mux, "GET", "/settings/clients/schema?kind=qbittorrent", "", manage, "cookie")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"masked":true`) {
		t.Fatalf("schema = %d %s", w.Code, w.Body.String())
	}

	const password = "s3cret-credential"
	const pin = "cGlucGlu"
	body := `{"clientId":"cinema","requestId":"` + strings.Repeat("b", 32) + `","kind":"qbittorrent","implementation":"qbittorrent","version":"5.0.0","apiVersion":"2","schemaRevision":1,"schemaDigest":"` + digest + `","fields":["username","name","originScheme","originHost","originPort","tlsPin"],"values":{"name":"Cinema","originScheme":"https","originHost":"127.0.0.1","originPort":8443,"tlsPinSPKI":"` + pin + `"},"secrets":[{"field":"username","action":"replace","value":"` + password + `"}]}`
	w = settingsRequest(t, mux, "POST", "/settings/clients", body, manage, "cookie")
	if w.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", w.Code, w.Body.String())
	}
	if svc.save.Request.Mode != client.ModeCreate || svc.save.Request.ClientID != "cinema" ||
		len(svc.save.Secrets) != 1 || string(svc.save.Secrets[0].Value) != password {
		t.Fatalf("saved = %+v", svc.save)
	}
	if strings.Contains(w.Body.String(), password) || strings.Contains(w.Body.String(), pin) {
		t.Fatal("client response echoed a credential or pin")
	}

	w = settingsRequest(t, mux, "PATCH", "/settings/clients/cinema", `{"requestId":"`+strings.Repeat("c", 32)+`","expectedRevision":1,"schemaRevision":1,"schemaDigest":"`+digest+`","fields":["password"],"values":{},"secrets":[{"field":"password","action":"replace","value":"next-credential"}]}`, manage, "cookie")
	if w.Code != http.StatusOK || svc.save.Request.Mode != client.ModePatch || svc.save.Request.ClientID != "cinema" ||
		svc.save.ExpectedRevision == nil || *svc.save.ExpectedRevision != 1 || string(svc.save.Secrets[0].Value) != "next-credential" {
		t.Fatalf("patch = %d %+v %s", w.Code, svc.save, w.Body.String())
	}

	w = settingsRequest(t, mux, "PATCH", "/settings/clients/cinema", `{"requestId":"`+strings.Repeat("e", 32)+`","expectedRevision":1,"schemaRevision":1,"schemaDigest":"`+digest+`","fields":["password"],"values":{},"secrets":[{"field":"password","action":"keep","value":"dropped-value"}]}`, manage, "cookie")
	if w.Code != http.StatusOK || len(svc.save.Secrets) != 1 || string(svc.save.Secrets[0].Value) != "dropped-value" {
		t.Fatalf("keep value = %d %+v %s", w.Code, svc.save.Secrets, w.Body.String())
	}

	w = settingsRequest(t, mux, "POST", "/settings/clients/cinema/test", "", manage, "cookie")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"state":"ok"`) || svc.tested != "cinema" {
		t.Fatalf("test = %d %s", w.Code, w.Body.String())
	}

	svc.err = client.ErrConfigConflict
	if w := settingsRequest(t, mux, "PATCH", "/settings/clients/cinema", `{"requestId":"`+strings.Repeat("d", 32)+`","expectedRevision":2,"schemaRevision":1,"schemaDigest":"`+digest+`","fields":["category"],"values":{"category":"other"},"secrets":[]}`, manage, "cookie"); w.Code != http.StatusConflict || problemCode(t, w) != "client_conflict" {
		t.Fatalf("conflict = %d %s", w.Code, w.Body.String())
	}
	svc.err = client.ErrPinMismatch
	if w := settingsRequest(t, mux, "POST", "/settings/clients/cinema/test", "", manage, "cookie"); w.Code != http.StatusConflict || problemCode(t, w) != "client_pin_mismatch" {
		t.Fatalf("pin = %d %s", w.Code, w.Body.String())
	}
	svc.err = auth.ErrForbidden
	if w := settingsRequest(t, mux, "GET", "/settings/clients/cinema", "", manage, "cookie"); w.Code != http.StatusForbidden || problemCode(t, w) != "forbidden" {
		t.Fatalf("denied = %d %s", w.Code, w.Body.String())
	}
}

type settingsFake struct {
	fakeService
	err error
}

func testSubject() SettingsSubject {
	return SettingsSubject{
		Kind: "user", PermissionKey: strings.Repeat("a", 64), InstallID: "123456abcdef",
		URLBase: "", RestoreEpoch: "1", SubjectID: "7", UserRevision: "2", Role: "admin",
	}
}

func (f *settingsFake) SettingsCatalog(context.Context) (SettingsCatalog, error) {
	if f.err != nil {
		return SettingsCatalog{}, f.err
	}
	groups := make([]SettingsGroupDescriptor, 0, 8)
	for _, id := range []string{"libraries", "quality", "sources", "downloaders", "lists", "connections", "users_access", "general"} {
		groups = append(groups, SettingsGroupDescriptor{ID: id, Resources: []SettingsResourceSummary{}})
	}
	groups[3].Resources = []SettingsResourceSummary{{Kind: "client", ID: "cinema", SchemaID: "s1", Revision: "3", State: "configured"}}
	return SettingsCatalog{Subject: testSubject(), Contract: "settings.1", Revision: "1", Groups: groups}, nil
}

func (f *settingsFake) SettingsResources(context.Context, string, string, int) (SettingsResourcePage, error) {
	if f.err != nil {
		return SettingsResourcePage{}, f.err
	}
	return SettingsResourcePage{Subject: testSubject(), Items: []SettingsResourceSummary{{Kind: "client", ID: "cinema", SchemaID: "s1", Revision: "3", State: "configured"}}, Total: 1, CollectionRevision: "1", Changed: true}, nil
}

func (f *settingsFake) SettingsSchema(context.Context, string, string) (SettingsSchema, error) {
	if f.err != nil {
		return SettingsSchema{}, f.err
	}
	return SettingsSchema{Subject: testSubject(), ID: "s1", Revision: "1", ProviderKind: "qbittorrent.qbittorrent", ResourceKind: "client", Group: "downloaders", Digest: strings.Repeat("a", 64), Fields: []SettingsField{{ID: "password", Kind: "secret", Masked: true}}}, nil
}

func (f *settingsFake) SettingsRead(context.Context, string, string) (SettingsSnapshot, error) {
	if f.err != nil {
		return SettingsSnapshot{}, f.err
	}
	return SettingsSnapshot{Subject: testSubject(), Kind: "client", ID: "cinema", Revision: "3", SchemaID: "s1", SchemaRevision: "1", Values: []SettingsSafeValue{}, SecretStates: []SettingsSecretState{{FieldID: "password", Configured: true}}}, nil
}

func (f *settingsFake) SettingsSave(_ context.Context, _, _ string, in SettingsSaveBody) (SettingsResult, error) {
	if f.err != nil {
		return SettingsResult{}, f.err
	}
	op := SettingsOperation{Subject: testSubject(), ID: "9", Revision: "1", ResourceKind: "client", ResourceID: "cinema", RequestID: in.RequestID, State: "committed", Effect: "accepted", ConfigRevision: "4", Decisions: []SettingsDecision{{Sequence: 1, Origin: in.Origin, Phase: "commit", ReasonCode: "config_committed", Outcome: "committed", BoundaryID: "settings.client_save"}}}
	snap, _ := f.SettingsRead(context.Background(), "client", "cinema")
	return SettingsResult{Subject: testSubject(), Snapshot: snap, Operation: op}, nil
}

func (f *settingsFake) SettingsOperation(context.Context, string, string, string) (SettingsOperation, error) {
	if f.err != nil {
		return SettingsOperation{}, f.err
	}
	return SettingsOperation{Subject: testSubject(), ID: "9", Revision: "1", ResourceKind: "client", ResourceID: "cinema", RequestID: strings.Repeat("b", 32), State: "committed", Effect: "accepted", Decisions: []SettingsDecision{}}, nil
}

func (f *settingsFake) SettingsOperations(context.Context, string, string, string, int) (SettingsOperationPage, error) {
	if f.err != nil {
		return SettingsOperationPage{}, f.err
	}
	return SettingsOperationPage{Subject: testSubject(), Items: []SettingsOperation{}, Total: 0}, nil
}

// TestM14Settings proves the generic settings operations ride the same guard,
// subject carrier and problem model as the client operations.
func TestM14Settings(t *testing.T) {
	svc := &settingsFake{}
	mux := http.NewServeMux()
	New(mux, svc)
	manage := []string{auth.RightProvidersManage}

	w := settingsRequest(t, mux, "GET", "/settings/catalog", "", manage, "cookie")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"contract":"settings.1"`) || !strings.Contains(w.Body.String(), `"permissionKey"`) {
		t.Fatalf("catalog = %d %s", w.Code, w.Body.String())
	}
	w = settingsRequest(t, mux, "GET", "/settings/resources/client/cinema", "", manage, "cookie")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"configured":true`) {
		t.Fatalf("read = %d %s", w.Code, w.Body.String())
	}
	body := `{"requestId":"` + strings.Repeat("b", 32) + `","expectedRevision":"3","schemaRevision":"1","schemaDigest":"` + strings.Repeat("a", 64) + `","values":[{"fieldId":"password","kind":"secret","action":"replace","value":"never-echo-this"}],"origin":"settings.downloaders"}`
	w = settingsRequest(t, mux, "POST", "/settings/resources/client/cinema/save", body, manage, "cookie")
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "never-echo-this") {
		t.Fatalf("save = %d %s", w.Code, w.Body.String())
	}
	w = settingsRequest(t, mux, "GET", "/settings/resources/client/cinema/operations", "", manage, "cookie")
	if w.Code != http.StatusOK {
		t.Fatalf("operations = %d %s", w.Code, w.Body.String())
	}
	w = settingsRequest(t, mux, "GET", "/settings/operations/9?kind=client&id=cinema", "", manage, "cookie")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"state":"committed"`) {
		t.Fatalf("operation = %d %s", w.Code, w.Body.String())
	}

	svc.err = client.ErrConfigConflict
	w = settingsRequest(t, mux, "POST", "/settings/resources/client/cinema/save", body, manage, "cookie")
	if w.Code != http.StatusConflict || problemCode(t, w) != "revision_conflict" {
		t.Fatalf("conflict = %d %s", w.Code, w.Body.String())
	}

	// A service without the settings capability refuses honestly.
	bare := http.NewServeMux()
	New(bare, fakeService{})
	w = settingsRequest(t, bare, "GET", "/settings/catalog", "", manage, "cookie")
	if w.Code != http.StatusServiceUnavailable || problemCode(t, w) != "recovering" {
		t.Fatalf("unavailable = %d %s", w.Code, w.Body.String())
	}
	m14Census010(t, "TestM14Settings", 1)
}

// TestSettingsContract proves the generated document carries every
// settings operation with its required subject carrier.
func TestSettingsContract(t *testing.T) {
	raw, err := Document()
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Paths      map[string]json.RawMessage `json:"paths"`
		Components struct {
			Schemas map[string]json.RawMessage `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		"/api/v1/settings/catalog",
		"/api/v1/settings/resources",
		"/api/v1/settings/schemas/{kind}/{id}",
		"/api/v1/settings/resources/{kind}/{id}",
		"/api/v1/settings/resources/{kind}/{id}/save",
		"/api/v1/settings/resources/{kind}/{id}/operations",
		"/api/v1/settings/operations/{operationId}",
	} {
		if _, ok := doc.Paths[path]; !ok {
			t.Fatalf("document missing %s: %v", path, keysOf(doc.Paths))
		}
	}
	for _, name := range []string{"SettingsCatalog", "SettingsSchema", "SettingsSnapshot", "SettingsResult", "SettingsOperation", "SettingsOperationPage", "SettingsSubject"} {
		if _, ok := doc.Components.Schemas[name]; !ok {
			t.Fatalf("document missing schema %s", name)
		}
	}
	subject := doc.Components.Schemas["SettingsSnapshot"]
	if !strings.Contains(string(subject), "\"subject\"") {
		t.Fatalf("snapshot schema lacks subject: %s", subject)
	}
	m14Census010(t, "TestSettingsContract", 1)
}

func keysOf(m map[string]json.RawMessage) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
