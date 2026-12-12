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
	"github.com/ViktorsBaikers/Boxset/internal/metadata"
)

// seriesFakeService is the canned SeriesService double for handler contracts:
// rights, required query binding and counter projection. Domain truth is
// proven against the real Library in the server integration tests.
type seriesFakeService struct {
	fakeService
	gotOperationID     int64
	gotRefreshRevision *int64
}

func (s *seriesFakeService) AddSeries(context.Context, AddSeriesRequest) (SeriesOperation, error) {
	return SeriesOperation{ID: 41, Revision: 1, TitleID: 7, Action: "series_initialize.associate", State: "succeeded", Applied: 2, Total: 2}, nil
}

func (s *seriesFakeService) SeriesOperationByID(_ context.Context, _, id int64) (SeriesOperation, error) {
	return SeriesOperation{ID: id, Revision: 3, TitleID: 7, Action: "series_scope.membership", State: "succeeded", Applied: 2, Total: 2}, nil
}

func (s *seriesFakeService) SeriesAuthority(_ context.Context, titleID int64) (SeriesAuthority, error) {
	return SeriesAuthority{TitleID: titleID, Health: SourceHealth{State: "current"},
		Slots: []SeriesSlot{{SlotID: 10, Label: "HD", Profile: "hd", Primary: true}}}, nil
}

func (s *seriesFakeService) WantedSeries(_ context.Context, q library.WantedQuery) (library.WantedPage, error) {
	return library.WantedPage{
		Items: []library.WantedRow{{
			TitleID: q.TitleID, SlotID: q.SlotID, EpisodeID: 3, Season: 1, Number: 2,
			Air: library.Air{Precision: "unknown"}, Desired: true, Remaining: true,
			State: "missing", HeaderDenied: true,
		}},
		Total: 1, Counts: library.WantedCounts{Desired: 1, Remaining: 1},
		CollectionRevision: 5, QueryFingerprint: strings.Repeat("a", 64),
	}, nil
}

func (s *seriesFakeService) PreviewSeriesScope(_ context.Context, _ int64, change library.ScopeChange) (library.ScopePreview, error) {
	return library.ScopePreview{ID: 9, Revision: 1, TitleID: 7, SlotID: change.SlotID,
		Preset: change.Preset, SelectedDigest: strings.Repeat("b", 64)}, nil
}

func (s *seriesFakeService) ApplySeriesScope(_ context.Context, _, _, _ int64, _ string) (library.ScopeOperation, error) {
	// A policy-only (none) apply commits zero membership items: counters stay
	// 0/0 with a terminal state, never a fabricated completion percentage.
	return library.ScopeOperation{ID: 41, Revision: 2, Action: "series_scope.membership", State: "succeeded", Applied: 0, Total: 0}, nil
}

func (s *seriesFakeService) FollowSeries(context.Context, int64, int64) (SeriesFollow, error) {
	return SeriesFollow{}, library.ErrFollowDependency
}

func (s *seriesFakeService) PrepareSeriesMapping(context.Context, int64, PrepareMappingRequest) (library.MappingPreparation, error) {
	return library.MappingPreparation{}, nil
}

func (s *seriesFakeService) SeriesMappingResult(_ context.Context, titleID, operationID int64, _ library.MappingPage) (library.MappingPreview, error) {
	s.gotOperationID = operationID
	// The preview identity is independent of the operation identity: equal
	// numbers must never be treated as the same relation.
	return library.MappingPreview{ID: 9001, Revision: 1, TitleID: titleID, SourceDigest: strings.Repeat("c", 64)}, nil
}

func (s *seriesFakeService) SeriesMapping(_ context.Context, titleID, previewID int64, _ library.MappingPage) (library.MappingPreview, error) {
	return library.MappingPreview{ID: previewID, TitleID: titleID, SourceDigest: strings.Repeat("c", 64)}, nil
}

func (s *seriesFakeService) ReviewSeriesMapping(_ context.Context, titleID, previewID, _ int64, _ []library.MappingDecisionInput) (library.MappingPreview, error) {
	return library.MappingPreview{ID: previewID, TitleID: titleID, SourceDigest: strings.Repeat("c", 64)}, nil
}

func (s *seriesFakeService) ApplySeriesMapping(context.Context, int64, int64, int64, string) (library.MappingOperation, error) {
	return library.MappingOperation{ID: 42, Action: "series_mapping.apply", State: "succeeded"}, nil
}

func (s *seriesFakeService) RefreshSeries(_ context.Context, _ int64, expectedRevision *int64) (SeriesRefreshResult, error) {
	s.gotRefreshRevision = expectedRevision
	return SeriesRefreshResult{TitleID: 7, Health: SourceHealth{State: "current"}}, nil
}

func (s *seriesFakeService) TVDBAccess(context.Context) (metadata.TVDBAccess, error) {
	return metadata.TVDBAccess{Mode: "project", ProjectKeyConfigured: true, Channel: "development", AccessState: "ready"}, nil
}

func (s *seriesFakeService) SaveTVDBAccess(_ context.Context, req TVDBAccessRequest) (metadata.TVDBAccess, error) {
	if req.ExpectedRevision != 3 {
		return metadata.TVDBAccess{}, NewProblem(http.StatusConflict, "revision_conflict")
	}
	if req.PIN != "" {
		return metadata.TVDBAccess{}, metadata.ErrTVDBProjectKeyMissing
	}
	return metadata.TVDBAccess{Mode: "project", ProjectKeyConfigured: true, Channel: "development", AccessState: "ready"}, nil
}

func seriesRequest(t *testing.T, svc *seriesFakeService, method, path, body string, rights []string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	New(mux, svc)
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if rights != nil {
		r = r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: rights}))
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	return w
}

func TestSeriesNativeContract(t *testing.T) {
	read := []string{auth.RightLibraryRead}
	manage := []string{auth.RightLibraryRead, auth.RightLibraryManage}

	t.Run("auth denial precedes any series read", func(t *testing.T) {
		svc := &seriesFakeService{}
		w := seriesRequest(t, svc, http.MethodGet, "/api/v1/series/7/authority", "", []string{auth.RightStatusRead})
		if w.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403; body %s", w.Code, w.Body.String())
		}
		w = seriesRequest(t, svc, http.MethodGet, "/api/v1/series/7/authority", "", nil)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("anonymous status = %d, want 401; body %s", w.Code, w.Body.String())
		}
	})

	t.Run("wanted renders a header-denied row as unavailable, never available", func(t *testing.T) {
		svc := &seriesFakeService{}
		w := seriesRequest(t, svc, http.MethodGet, "/api/v1/series/7/wanted?slotId=10", "", read)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d; body %s", w.Code, w.Body.String())
		}
		var page SeriesWantedPage
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		if len(page.Items) != 1 || !page.Items[0].HeaderDenied || page.Items[0].Air.Precision != "unknown" || page.Items[0].Air.SourceDate != "" {
			t.Fatalf("page = %+v, want one header-denied unknown-air row", page)
		}
		if page.Counts.Desired != 1 || page.Counts.Remaining != 1 || page.CollectionRevision != 5 {
			t.Fatalf("counts/revision = %+v/%d", page.Counts, page.CollectionRevision)
		}
	})

	t.Run("a malformed wanted cursor is refused, never silently restarted", func(t *testing.T) {
		svc := &seriesFakeService{}
		w := seriesRequest(t, svc, http.MethodGet, "/api/v1/series/7/wanted?slotId=10&cursor=abc", "", read)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "cursor_invalid") {
			t.Fatalf("status = %d; body %s", w.Code, w.Body.String())
		}
	})

	t.Run("an overflowing wanted season is refused as validation_failed", func(t *testing.T) {
		svc := &seriesFakeService{}
		w := seriesRequest(t, svc, http.MethodGet, "/api/v1/series/7/wanted?slotId=10&season=99999999999999999999", "", read)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "validation_failed") {
			t.Fatalf("status = %d; body %s", w.Code, w.Body.String())
		}
		w = seriesRequest(t, svc, http.MethodGet, "/api/v1/series/7/wanted?slotId=10&season=1234567", "", read)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "validation_failed") {
			t.Fatalf("seven-digit season status = %d; body %s", w.Code, w.Body.String())
		}
	})

	t.Run("refresh threads the client expected revision and absent stays nil", func(t *testing.T) {
		svc := &seriesFakeService{}
		w := seriesRequest(t, svc, http.MethodPost, "/api/v1/series/7/refresh", `{"expectedRevision":5}`, manage)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d; body %s", w.Code, w.Body.String())
		}
		if svc.gotRefreshRevision == nil || *svc.gotRefreshRevision != 5 {
			t.Fatalf("delegate revision = %v, want 5", svc.gotRefreshRevision)
		}
		w = seriesRequest(t, svc, http.MethodPost, "/api/v1/series/7/refresh", `{}`, manage)
		if w.Code != http.StatusOK {
			t.Fatalf("absent revision status = %d; body %s", w.Code, w.Body.String())
		}
		if svc.gotRefreshRevision != nil {
			t.Fatalf("delegate revision = %d, want nil for absent", *svc.gotRefreshRevision)
		}
	})

	t.Run("mapping result requires the operation id and never equates identities", func(t *testing.T) {
		svc := &seriesFakeService{}
		w := seriesRequest(t, svc, http.MethodGet, "/api/v1/series/7/mapping/result", "", read)
		if w.Code == http.StatusOK {
			t.Fatalf("missing operationId answered 200; body %s", w.Body.String())
		}
		w = seriesRequest(t, svc, http.MethodGet, "/api/v1/series/7/mapping/result?operationId=777", "", read)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d; body %s", w.Code, w.Body.String())
		}
		if svc.gotOperationID != 777 {
			t.Fatalf("delegate operationId = %d, want 777", svc.gotOperationID)
		}
		var preview MappingPreview
		if err := json.Unmarshal(w.Body.Bytes(), &preview); err != nil {
			t.Fatal(err)
		}
		if preview.ID == 777 || preview.ID != 9001 {
			t.Fatalf("preview id = %d, want the independent 9001", preview.ID)
		}
	})

	t.Run("policy-only scope apply keeps 0/0 counters", func(t *testing.T) {
		svc := &seriesFakeService{}
		body := `{"previewId":9,"expectedRevision":1,"requestId":"0123456789abcdef0123456789abcdef"}`
		w := seriesRequest(t, svc, http.MethodPost, "/api/v1/series/7/scope/apply", body, manage)
		if w.Code != http.StatusAccepted {
			t.Fatalf("status = %d; body %s", w.Code, w.Body.String())
		}
		var op SeriesOperation
		if err := json.Unmarshal(w.Body.Bytes(), &op); err != nil {
			t.Fatal(err)
		}
		if op.Applied != 0 || op.Total != 0 || op.State != "succeeded" || op.Action != "series_scope.membership" {
			t.Fatalf("operation = %+v, want terminal 0/0 membership", op)
		}
		if op.TitleID != 7 || op.ScopeOperationID == nil || *op.ScopeOperationID != 9 {
			t.Fatalf("operation ids = title %d scope %v, want title 7 and the preview scope id 9 (the Follow dispatch key)", op.TitleID, op.ScopeOperationID)
		}
		// A read-only principal cannot apply.
		w = seriesRequest(t, svc, http.MethodPost, "/api/v1/series/7/scope/apply", body, read)
		if w.Code != http.StatusForbidden {
			t.Fatalf("read-only apply status = %d, want 403", w.Code)
		}
	})

	t.Run("tvdb access needs providers:manage and an admin right, and leaks no PIN", func(t *testing.T) {
		svc := &seriesFakeService{}
		w := seriesRequest(t, svc, http.MethodGet, "/api/v1/settings/metadata/tvdb", "", []string{auth.RightProvidersManage})
		if w.Code != http.StatusForbidden {
			t.Fatalf("non-admin status = %d, want 403; body %s", w.Code, w.Body.String())
		}
		w = seriesRequest(t, svc, http.MethodGet, "/api/v1/settings/metadata/tvdb", "", []string{auth.RightProvidersManage, auth.RightAccountsManage})
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d; body %s", w.Code, w.Body.String())
		}
		var access MetadataAccess
		if err := json.Unmarshal(w.Body.Bytes(), &access); err != nil {
			t.Fatal(err)
		}
		if !access.ProjectKeyConfigured || access.Channel != "development" || access.AccessState != "ready" {
			t.Fatalf("access = %+v", access)
		}
		// PIN without a project key is a conflict, never a false success.
		body := `{"mode":"subscriber","pin":"1234","expectedRevision":3}`
		w = seriesRequest(t, svc, http.MethodPatch, "/api/v1/settings/metadata/tvdb", body, []string{auth.RightProvidersManage, auth.RightAccountsManage})
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "tvdb_project_key_missing") {
			t.Fatalf("pin-only status = %d; body %s", w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "1234") {
			t.Fatalf("response echoes the PIN: %s", w.Body.String())
		}
		// A stale expected revision conflicts instead of overwriting blindly.
		body = `{"mode":"project","expectedRevision":99}`
		w = seriesRequest(t, svc, http.MethodPatch, "/api/v1/settings/metadata/tvdb", body, []string{auth.RightProvidersManage, auth.RightAccountsManage})
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "revision_conflict") {
			t.Fatalf("stale tvdb revision status = %d; body %s", w.Code, w.Body.String())
		}
	})
}
