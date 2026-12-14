package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
)

type keyService struct {
	fakeService
	items []auth.KeyMetadata
}

func (s *keyService) ListKeyMetadata(_ context.Context, _ auth.Actor, q auth.KeyQuery) ([]auth.KeyMetadata, error) {
	out := []auth.KeyMetadata{}
	for _, m := range s.items {
		if m.ID > q.AfterID {
			out = append(out, m)
		}
	}
	if len(out) > q.Limit+1 {
		out = out[:q.Limit+1]
	}
	return out, nil
}

func (s *keyService) UpdateKeyMetadata(_ context.Context, _ auth.Actor, id int64, patch auth.KeyPatch) (auth.KeyMetadata, error) {
	for i := range s.items {
		if s.items[i].ID == id {
			if s.items[i].Revision != patch.ExpectedRevision {
				return auth.KeyMetadata{}, &auth.RevisionConflict{CurrentRevision: s.items[i].Revision}
			}
			if patch.Name != nil {
				s.items[i].Name = *patch.Name
			}
			if patch.Scope != nil {
				s.items[i].Scope = *patch.Scope
			}
			s.items[i].Revision++
			return s.items[i], nil
		}
	}
	return auth.KeyMetadata{}, auth.ErrKeyNotFound
}

func (s *keyService) RevokeKeyAuthorized(_ context.Context, _ auth.Actor, id int64, in auth.KeyRevoke) (auth.KeyMetadata, error) {
	for i := range s.items {
		if s.items[i].ID == id {
			if s.items[i].Revision != in.ExpectedRevision {
				return auth.KeyMetadata{}, &auth.RevisionConflict{CurrentRevision: s.items[i].Revision}
			}
			m := s.items[i]
			s.items = append(s.items[:i], s.items[i+1:]...)
			m.Revision++
			m.Rights = nil
			return m, nil
		}
	}
	return auth.KeyMetadata{}, auth.ErrKeyNotFound
}

func keysFixture(t *testing.T) (*keyService, http.Handler) {
	t.Helper()
	svc := &keyService{items: []auth.KeyMetadata{
		{ID: 1, UserID: 1, Username: "owner", UserRole: "admin", Name: "automation", Scope: "read", Rights: []string{"library:read"}, Revision: 1, CreatedAt: 10},
		{ID: 2, UserID: 1, Username: "owner", UserRole: "admin", Name: "ci", Scope: "write", Rights: []string{"library:manage"}, Revision: 3, CreatedAt: 20, LastUsedAt: 30},
	}}
	mux := http.NewServeMux()
	New(mux, svc)
	return svc, mux
}

func keysRequest(t *testing.T, h http.Handler, method, target, body string, rights []string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, Prefix+target, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	ctx := auth.WithPrincipal(r.Context(), auth.Principal{Rights: rights})
	ctx = auth.WithSession(ctx, auth.Session{Credential: "cookie"})
	ctx = auth.WithActor(ctx, auth.ActorOf(auth.Session{Credential: "cookie", User: auth.User{ID: 1}}))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r.WithContext(ctx))
	return w
}

// The key surface lists masked metadata, patches under revision CAS and
// revokes, all behind keys:manage; no response carries token material
// and there is no HTTP create or reveal operation.
func TestKeyMetadataOperations(t *testing.T) {
	_, h := keysFixture(t)
	manage := []string{auth.RightKeysManage}
	readOnly := []string{auth.RightStatusRead}

	if w := keysRequest(t, h, http.MethodGet, "/keys", "", readOnly); w.Code != 403 {
		t.Fatalf("list without keys:manage = %d %q, want 403", w.Code, w.Body.String())
	}
	if w := keysRequest(t, h, http.MethodPatch, "/keys/1", `{"expectedRevision":1,"name":"x"}`, readOnly); w.Code != 403 {
		t.Fatalf("patch without keys:manage = %d %q, want 403", w.Code, w.Body.String())
	}
	if w := keysRequest(t, h, http.MethodPost, "/keys/1/revoke", `{"expectedRevision":1,"requestId":"r1"}`, readOnly); w.Code != 403 {
		t.Fatalf("revoke without keys:manage = %d %q, want 403", w.Code, w.Body.String())
	}

	w := keysRequest(t, h, http.MethodGet, "/keys?limit=1", "", manage)
	if w.Code != 200 {
		t.Fatalf("list = %d %q", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "bxk_") {
		t.Fatalf("list leaked token material: %s", w.Body.String())
	}
	var page KeyPage
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].Name != "automation" || page.NextCursor == "" {
		t.Fatalf("page = %+v", page)
	}

	w = keysRequest(t, h, http.MethodGet, "/keys?limit=1&cursor="+page.NextCursor, "", manage)
	if w.Code != 200 {
		t.Fatalf("page2 = %d %q", w.Code, w.Body.String())
	}
	page = KeyPage{}
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].ID != 2 || page.NextCursor != "" {
		t.Fatalf("page2 = %+v", page)
	}

	if w := keysRequest(t, h, http.MethodGet, "/keys?cursor=bogus", "", manage); w.Code != 400 {
		t.Fatalf("bad cursor = %d %q, want 400", w.Code, w.Body.String())
	}

	w = keysRequest(t, h, http.MethodPatch, "/keys/1", `{"expectedRevision":1,"scope":"write"}`, manage)
	if w.Code != 200 {
		t.Fatalf("patch = %d %q", w.Code, w.Body.String())
	}
	var patched KeyMetadata
	if err := json.Unmarshal(w.Body.Bytes(), &patched); err != nil {
		t.Fatal(err)
	}
	if patched.Scope != "write" || patched.Revision != 2 {
		t.Fatalf("patched = %+v", patched)
	}

	if w := keysRequest(t, h, http.MethodPatch, "/keys/1", `{"expectedRevision":1,"scope":"read"}`, manage); w.Code != 409 {
		t.Fatalf("stale patch = %d %q, want 409", w.Code, w.Body.String())
	}
	if w := keysRequest(t, h, http.MethodPatch, "/keys/99", `{"expectedRevision":1,"scope":"read"}`, manage); w.Code != 404 {
		t.Fatalf("missing patch = %d %q, want 404", w.Code, w.Body.String())
	}

	w = keysRequest(t, h, http.MethodPost, "/keys/1/revoke", `{"expectedRevision":2,"requestId":"req-9"}`, manage)
	if w.Code != 200 {
		t.Fatalf("revoke = %d %q", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "bxk_") {
		t.Fatalf("revoke leaked token material: %s", w.Body.String())
	}
	if w := keysRequest(t, h, http.MethodPost, "/keys/1/revoke", `{"expectedRevision":2,"requestId":"req-9"}`, manage); w.Code != 404 {
		t.Fatalf("revoke replay = %d %q, want 404", w.Code, w.Body.String())
	}

	// No HTTP mint or reveal exists on this surface.
	for _, attempt := range [][2]string{
		{http.MethodPost, "/keys"},
		{http.MethodGet, "/keys/2/reveal"},
		{http.MethodPost, "/keys/2/reveal"},
	} {
		if w := keysRequest(t, h, attempt[0], attempt[1], `{}`, manage); w.Code == 200 || w.Code == 201 {
			t.Fatalf("%s %s = %d, want no mint/reveal operation", attempt[0], attempt[1], w.Code)
		}
	}
}
