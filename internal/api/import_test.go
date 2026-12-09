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
	management  MovieManagement
	preview     RenamePreview
	naming      NamingView
	operation   Operation
	review      ImportReviewPage
	lastQuery   ImportQuery
	corrections map[int64]AcceptedCorrection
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

func (s *managementService) PreviewImport(_ context.Context, _ auth.Actor, query ImportQuery) (ImportReviewPage, error) {
	s.lastQuery = query
	return s.review, nil
}

func (s *managementService) ApplyImport(context.Context, auth.Actor, ImportApply) (Operation, error) {
	return s.operation, nil
}

func (s *managementService) ImportCorrection(_ context.Context, _ auth.Actor, query ImportCorrectionQuery) (AcceptedCorrection, error) {
	correction, ok := s.corrections[query.CorrectionID]
	if !ok {
		return AcceptedCorrection{}, NewProblem(http.StatusNotFound, "resource_not_found")
	}
	return correction, nil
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

// TestImportReview proves the bounded review page keeps its complete
// denominator, that an omitted correction is inspection only, and that an
// explicit unique correction id selects exactly that record rather than the
// newest one.
func TestImportReview(t *testing.T) {
	svc := &managementService{
		review: ImportReviewPage{
			OperationID: 5, Revision: 1, Total: 3, NextCursor: new("2"),
			Items: []ImportReviewItem{
				{SlotID: 1, Ordinal: 1, State: "admitted", Kind: "matched"},
				{SlotID: 2, Ordinal: 2, State: "pending", Kind: "technical_unknown", Reason: new("probe_admission_missing")},
			},
		},
		corrections: map[int64]AcceptedCorrection{
			7: {ID: 7, Namespace: "grab", OperationID: 5, MemberDenominator: 2, State: "accepted",
				Members: []ImportCorrectionMember{{SlotID: 1, Outcome: "succeeded"}, {SlotID: 2, Outcome: "remaining_fault"}}},
			8: {ID: 8, Namespace: "grab", OperationID: 5, MemberDenominator: 2, State: "accepted",
				Members: []ImportCorrectionMember{{SlotID: 1, Outcome: "failed"}, {SlotID: 2, Outcome: "succeeded"}}},
		},
	}
	mux := http.NewServeMux()
	New(mux, svc)
	page := managementRequest(t, mux, http.MethodGet, "/import?operationId=5&after=1&limit=2", "")
	if page.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", page.Code, page.Body.String())
	}
	var review ImportReviewPage
	if err := json.Unmarshal(page.Body.Bytes(), &review); err != nil {
		t.Fatal(err)
	}
	if review.Total != 3 || len(review.Items) != 2 || review.NextCursor == nil || *review.NextCursor != "2" {
		t.Fatalf("review = %+v", review)
	}
	if review.Correction != nil {
		t.Fatal("omitted correction selected a record")
	}
	if svc.lastQuery.After != 1 || svc.lastQuery.Limit != 2 {
		t.Fatalf("cursor query = %+v", svc.lastQuery)
	}

	first := managementRequest(t, mux, http.MethodGet, "/import?operationId=5&namespace=grab&correctionId=7", "")
	if first.Code != http.StatusOK {
		t.Fatalf("correction status = %d, body = %s", first.Code, first.Body.String())
	}
	var projected ImportReviewPage
	if err := json.Unmarshal(first.Body.Bytes(), &projected); err != nil {
		t.Fatal(err)
	}
	if projected.Correction == nil || projected.Correction.ID != 7 || projected.Correction.Members[0].Outcome != "succeeded" {
		t.Fatalf("Q1 projection = %+v", projected.Correction)
	}
	if projected.NextCursor != nil {
		t.Fatal("a correction projection carries a cursor")
	}

	second := managementRequest(t, mux, http.MethodGet, "/import?operationId=5&namespace=grab&correctionId=8", "")
	if second.Code != http.StatusOK {
		t.Fatalf("Q2 status = %d", second.Code)
	}
	var after ImportReviewPage
	if err := json.Unmarshal(second.Body.Bytes(), &after); err != nil {
		t.Fatal(err)
	}
	if after.Correction == nil || after.Correction.ID != 8 {
		t.Fatalf("Q2 projection = %+v", after.Correction)
	}

	missing := managementRequest(t, mux, http.MethodGet, "/import?operationId=5&namespace=grab&correctionId=99", "")
	if missing.Code != http.StatusNotFound {
		t.Fatalf("missing correction status = %d", missing.Code)
	}
}

// TestImportReviewDenied proves the route requires the management right before
// it reads a private denominator or correction.
func TestImportReviewDenied(t *testing.T) {
	svc := &managementService{}
	mux := http.NewServeMux()
	New(mux, svc)
	r := httptest.NewRequest(http.MethodGet, Prefix+"/import?operationId=5", nil)
	ctx := auth.WithPrincipal(r.Context(), auth.Principal{})
	r = r.WithContext(ctx)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", w.Code)
	}
}

// TestCorrectionBinding proves the review route rejects an incomplete key and
// keeps the accepted correction identity unique.
func TestCorrectionBinding(t *testing.T) {
	svc := &managementService{corrections: map[int64]AcceptedCorrection{
		3: {ID: 3, Namespace: "grab", OperationID: 5, MemberDenominator: 1, State: "accepted"},
	}}
	mux := http.NewServeMux()
	New(mux, svc)
	for _, target := range []string{
		"/import?operationId=5&namespace=grab&correctionId=0",
		"/import?operationId=0&namespace=grab&correctionId=3",
		"/import?operationId=5&namespace=other&correctionId=3",
	} {
		w := managementRequest(t, mux, http.MethodGet, target, "")
		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s status = %d, want 422", target, w.Code)
		}
	}
	w := managementRequest(t, mux, http.MethodGet, "/import?operationId=5&namespace=grab&correctionId=3", "")
	if w.Code != http.StatusOK {
		t.Fatalf("accepted correction status = %d", w.Code)
	}
}
