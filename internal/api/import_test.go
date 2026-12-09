package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/naming"
)

type managementService struct {
	fakeService
	management MovieManagement
	preview    RenamePreview
	naming     NamingView
	operation  Operation
}

func (s *managementService) GetMovieManagement(context.Context, auth.Actor, library.TitleID, MovieReadQuery) (MovieManagement, error) {
	return s.management, nil
}

func (s *managementService) PreviewRename(context.Context, auth.Actor, library.TitleID, RenameQuery) (RenamePreview, error) {
	return s.preview, nil
}

func (s *managementService) ApplyRename(context.Context, auth.Actor, library.TitleID, RenameApply) (Operation, error) {
	return s.operation, nil
}

func (s *managementService) PreviewImport(context.Context, auth.Actor, ImportQuery) (ImportReviewPage, error) {
	return ImportReviewPage{OperationID: 5, Revision: 1, Items: []ImportReviewItem{}}, nil
}

func (s *managementService) ApplyImport(context.Context, auth.Actor, ImportApply) (Operation, error) {
	return s.operation, nil
}

func (s *managementService) NamingSettings(context.Context, auth.Actor, NamingQuery) (NamingView, error) {
	return s.naming, nil
}

func managementRequest(t *testing.T, h http.Handler, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, Prefix+target, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	ctx := auth.WithPrincipal(r.Context(), auth.Principal{Rights: []string{auth.RightLibraryManage}})
	ctx = auth.WithActor(ctx, auth.Actor{})
	r = r.WithContext(ctx)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// TestNamingSettings proves the read-only naming response shape through the
// actual registered operation.
func TestNamingSettings(t *testing.T) {
	svc := &managementService{naming: NamingView{
		Config: naming.DefaultConfig(), ReadOnly: true, Examples: []NamingExample{},
	}}
	mux := http.NewServeMux()
	New(mux, svc)
	w := managementRequest(t, mux, http.MethodGet, "/settings/naming", "")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	var body NamingView
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !body.ReadOnly || body.Config.Movie.Rename || body.Config.Movie.File == "" {
		t.Fatalf("naming view = %+v", body)
	}
	if body.Examples == nil {
		t.Fatal("examples must be a nonnil array")
	}
}

// TestMovieManagement proves the management read returns the policy and
// membership identity, not a fabricated summary.
func TestMovieManagement(t *testing.T) {
	svc := &managementService{management: MovieManagement{
		LibraryID: 1, TitleID: 2, SlotID: 3, Revision: 4, AddedAt: 100,
		Policy: MoviePolicy{Profile: "HD-1080p", Monitored: true, MinimumAvailability: "released", NamingRevision: 1},
	}}
	mux := http.NewServeMux()
	New(mux, svc)
	w := managementRequest(t, mux, http.MethodGet, "/movies/2/management", "")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	var body MovieManagement
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.LibraryID != 1 || body.TitleID != 2 || body.SlotID != 3 || body.AddedAt != 100 || !body.Policy.Monitored {
		t.Fatalf("management = %+v", body)
	}
}

// TestRenameSurface proves a preview and an apply both reach the typed owner and
// the apply returns the durable operation identity.
func TestRenameSurface(t *testing.T) {
	svc := &managementService{
		preview:   RenamePreview{ID: 2, Revision: 4, Items: []RenameItem{}, ChangedCount: 0},
		operation: Operation{ID: 9, Revision: 1, State: "pending"},
	}
	mux := http.NewServeMux()
	New(mux, svc)
	w := managementRequest(t, mux, http.MethodPost, "/movies/2/rename", `{"action":"preview"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("preview status = %d, body = %s", w.Code, w.Body.String())
	}
	var preview RenameResult
	if err := json.Unmarshal(w.Body.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	if preview.Preview == nil || preview.Preview.Items == nil {
		t.Fatalf("preview = %+v", preview)
	}
	w = managementRequest(t, mux, http.MethodPost, "/movies/2/rename", `{"action":"apply","previewId":2,"slotId":3,"expectedRevision":4,"requestId":"r1"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("apply status = %d, body = %s", w.Code, w.Body.String())
	}
	var applied RenameResult
	if err := json.Unmarshal(w.Body.Bytes(), &applied); err != nil {
		t.Fatal(err)
	}
	if applied.Operation == nil || applied.Operation.ID != 9 || applied.Operation.State != "pending" {
		t.Fatalf("operation = %+v", applied.Operation)
	}
}
