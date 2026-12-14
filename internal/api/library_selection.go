package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

// LibrarySelectionService is the resolved scoped selection surface: preview
// resolves stored membership, execute consumes exactly that membership.
type LibrarySelectionService interface {
	PreviewSelection(ctx context.Context, req library.SelectionRequest) (library.SelectionPreview, error)
	ExecuteSelection(ctx context.Context, exec library.SelectionExecute) (library.SelectionReceipt, error)
	SelectionPreviewPage(ctx context.Context, req library.SelectionPreviewPageRequest) (library.SelectionPreview, error)
	SelectionReceiptPage(ctx context.Context, req library.SelectionReceiptPageRequest) (library.SelectionReceipt, error)
}

// SelectionMemberInput addresses one explicit or excluded slot.
type SelectionMemberInput struct {
	TitleID int64 `json:"titleId" minimum:"1"`
	SlotID  int64 `json:"slotId" minimum:"1"`
}

// SelectionQueryInput is the filtered-order arm of a selection request.
type SelectionQueryInput struct {
	LibraryID int64  `json:"libraryId,omitempty" minimum:"0"`
	Kind      string `json:"kind,omitempty" enum:"movie,series"`
	Language  string `json:"language" minLength:"1" maxLength:"64"`
	Sort      string `json:"sort,omitempty" enum:"monitored,title,studio,quality-profile,added,year,cinemas,digital,physical,release-date,tmdb-rating,imdb-rating,rotten-tomatoes-rating,trakt-rating,popularity,path,size,certification,original-title,original-language,tags,collection,runtime,minimum-availability,status-bar,release-groups" default:"title"`
	Direction string `json:"direction,omitempty" enum:"asc,desc" default:"asc"`
	Q         string `json:"q,omitempty"`
	Filter    string `json:"filter,omitempty" maxLength:"16384"`
}

func (q SelectionQueryInput) browseQuery() library.BrowseQuery {
	return library.BrowseQuery{
		LibraryID: library.LibraryID(q.LibraryID), Kind: q.Kind, Language: q.Language,
		Sort: q.Sort, Desc: q.Direction == "desc", Q: q.Q, Filter: q.Filter,
	}
}

// SelectionRangeInput bounds one filtered order between two cursors.
type SelectionRangeInput struct {
	Query            SelectionQueryInput `json:"query"`
	FirstCursor      string              `json:"firstCursor,omitempty" maxLength:"8192"`
	LastCursor       string              `json:"lastCursor,omitempty" maxLength:"8192"`
	ExpectedRevision int64               `json:"expectedRevision" minimum:"1"`
}

// SelectionPreviewInput carries one membership arm plus the operation.
type SelectionPreviewInput struct {
	Body struct {
		RequestID           string                 `json:"requestId" pattern:"^[0-9a-f]{32}$"`
		Operation           string                 `json:"operation" enum:"monitor,profile,minimum_availability,tags,refresh,search,rename,remove_membership"`
		Monitored           *bool                  `json:"monitored,omitempty"`
		ProfileName         *string                `json:"profileName,omitempty"`
		MinimumAvailability *string                `json:"minimumAvailability,omitempty" enum:"announced,in_cinemas,released"`
		TagNames            []string               `json:"tagNames,omitempty" maxItems:"500"`
		Explicit            []SelectionMemberInput `json:"explicit,omitempty" maxItems:"500"`
		Exclusions          []SelectionMemberInput `json:"exclusions,omitempty" maxItems:"500"`
		Query               *SelectionQueryInput   `json:"query,omitempty"`
		Range               *SelectionRangeInput   `json:"range,omitempty"`
	}
}

// SelectionPreviewOutput is the reviewed preview.
type SelectionPreviewOutput struct {
	Body library.SelectionPreview
}

// SelectionExecuteInput activates one reviewed selection.
type SelectionExecuteInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body struct {
		ExpectedRevision    int64    `json:"expectedRevision" minimum:"1"`
		RequestID           string   `json:"requestId" pattern:"^[0-9a-f]{32}$"`
		PayloadDigest       string   `json:"payloadDigest" pattern:"^[0-9a-f]{64}$"`
		Operation           string   `json:"operation" enum:"monitor,profile,minimum_availability,tags,refresh,search,rename,remove_membership"`
		Monitored           *bool    `json:"monitored,omitempty"`
		ProfileName         *string  `json:"profileName,omitempty"`
		MinimumAvailability *string  `json:"minimumAvailability,omitempty" enum:"announced,in_cinemas,released"`
		TagNames            []string `json:"tagNames,omitempty" maxItems:"500"`
	}
}

// SelectionReceiptOutput is the bounded execution receipt.
type SelectionReceiptOutput struct {
	Body library.SelectionReceipt
}

// SelectionPreviewPageInput continues a preview by stored ordinal.
type SelectionPreviewPageInput struct {
	ID               int64  `path:"id" minimum:"1"`
	ExpectedRevision int64  `query:"expectedRevision" minimum:"1" required:"true"`
	Cursor           string `query:"cursor" minLength:"1" maxLength:"8192" required:"true"`
}

// SelectionReceiptPageInput continues a receipt; revision and cursor
// appear together for a continuation or both are absent for the first read.
type SelectionReceiptPageInput struct {
	ID               int64  `path:"id" minimum:"1"`
	ExpectedRevision int64  `query:"expectedRevision" minimum:"0" default:"0"`
	Cursor           string `query:"cursor" maxLength:"8192"`
}

func selectionMembers(in []SelectionMemberInput) []library.SelectionMemberRef {
	if len(in) == 0 {
		return nil
	}
	out := make([]library.SelectionMemberRef, len(in))
	for i, m := range in {
		out[i] = library.SelectionMemberRef{TitleID: library.TitleID(m.TitleID), SlotID: library.SlotID(m.SlotID)}
	}
	return out
}
func selectionProblem(err error) error {
	var stale library.ListCursorStale
	switch {
	case errors.As(err, &stale):
		return NewProblem(http.StatusConflict, "cursor_stale")
	case errors.Is(err, library.ErrSelectionNotFound):
		return NewProblem(http.StatusNotFound, "selection_not_found")
	case errors.Is(err, library.ErrSelectionConflict):
		return NewProblem(http.StatusConflict, "selection_conflict")
	case errors.Is(err, library.ErrSelectionTooLarge):
		return NewProblem(http.StatusUnprocessableEntity, "selection_too_large")
	case errors.Is(err, library.ErrActionUnavailable):
		return NewProblem(http.StatusConflict, "selection_conflict")
	case errors.Is(err, library.ErrCursorInvalid):
		return NewProblem(http.StatusBadRequest, "cursor_invalid")
	case errors.Is(err, library.ErrRevisionConflict):
		return NewProblem(http.StatusConflict, "revision_conflict")
	case errors.Is(err, library.ErrRequestConflict):
		return NewProblem(http.StatusConflict, "request_conflict")
	case errors.Is(err, library.ErrRetirementRequired):
		return NewProblem(http.StatusConflict, "retirement_required")
	case errors.Is(err, library.ErrNotFound):
		return NewProblem(http.StatusNotFound, "resource_not_found")
	case errors.Is(err, library.ErrInvalidInput):
		return NewProblem(http.StatusBadRequest, "query_invalid")
	}
	return NewProblem(http.StatusInternalServerError, "internal_error")
}

func (h *handlers) previewLibrarySelection(ctx context.Context, in *SelectionPreviewInput) (*SelectionPreviewOutput, error) {
	if _, ok := auth.PrincipalFrom(ctx); !ok {
		return nil, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	svc, ok := h.svc.(LibrarySelectionService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	if (in.Body.Query != nil && in.Body.Query.Kind == "series") || (in.Body.Range != nil && in.Body.Range.Query.Kind == "series") {
		return nil, NewProblem(http.StatusBadRequest, "query_invalid")
	}
	req := library.SelectionRequest{
		RequestID: in.Body.RequestID, Operation: library.SelectionOperation(in.Body.Operation),
		Monitored: in.Body.Monitored, ProfileName: in.Body.ProfileName,
		MinimumAvailability: in.Body.MinimumAvailability, TagNames: in.Body.TagNames,
		Explicit: selectionMembers(in.Body.Explicit), Exclusions: selectionMembers(in.Body.Exclusions),
	}
	if in.Body.Query != nil {
		q := in.Body.Query.browseQuery()
		req.Query = &q
	}
	if in.Body.Range != nil {
		q := in.Body.Range.Query.browseQuery()
		req.Range = &library.SelectionRange{
			Query: &q, FirstCursor: in.Body.Range.FirstCursor, LastCursor: in.Body.Range.LastCursor,
			ExpectedRevision: in.Body.Range.ExpectedRevision,
		}
	}
	preview, err := svc.PreviewSelection(ctx, req)
	if err != nil {
		return nil, selectionProblem(err)
	}
	if preview.Items == nil {
		preview.Items = []library.SelectionItem{}
	}
	return &SelectionPreviewOutput{Body: preview}, nil
}

func (h *handlers) executeLibrarySelection(ctx context.Context, in *SelectionExecuteInput) (*SelectionReceiptOutput, error) {
	if _, ok := auth.PrincipalFrom(ctx); !ok {
		return nil, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	svc, ok := h.svc.(LibrarySelectionService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	receipt, err := svc.ExecuteSelection(ctx, library.SelectionExecute{
		SelectionID: in.ID, ExpectedRevision: in.Body.ExpectedRevision,
		RequestID: in.Body.RequestID, PayloadDigest: in.Body.PayloadDigest,
		Operation: library.SelectionOperation(in.Body.Operation),
		Monitored: in.Body.Monitored, ProfileName: in.Body.ProfileName,
		MinimumAvailability: in.Body.MinimumAvailability, TagNames: in.Body.TagNames,
	})
	if err != nil {
		return nil, selectionProblem(err)
	}
	return &SelectionReceiptOutput{Body: receipt}, nil
}

func (h *handlers) getLibrarySelectionPreview(ctx context.Context, in *SelectionPreviewPageInput) (*SelectionPreviewOutput, error) {
	if _, ok := auth.PrincipalFrom(ctx); !ok {
		return nil, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	svc, ok := h.svc.(LibrarySelectionService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	preview, err := svc.SelectionPreviewPage(ctx, library.SelectionPreviewPageRequest{
		SelectionID: in.ID, ExpectedRevision: in.ExpectedRevision, Cursor: in.Cursor,
	})
	if err != nil {
		return nil, selectionProblem(err)
	}
	return &SelectionPreviewOutput{Body: preview}, nil
}

func (h *handlers) getLibrarySelectionReceipt(ctx context.Context, in *SelectionReceiptPageInput) (*SelectionReceiptOutput, error) {
	if _, ok := auth.PrincipalFrom(ctx); !ok {
		return nil, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	if (in.ExpectedRevision > 0) != (in.Cursor != "") {
		return nil, NewProblem(http.StatusBadRequest, "query_invalid")
	}
	svc, ok := h.svc.(LibrarySelectionService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	req := library.SelectionReceiptPageRequest{SelectionID: in.ID}
	if in.Cursor != "" {
		revision := in.ExpectedRevision
		cursor := in.Cursor
		req.ExpectedRevision = &revision
		req.Cursor = &cursor
	}
	receipt, err := svc.SelectionReceiptPage(ctx, req)
	if err != nil {
		return nil, selectionProblem(err)
	}
	return &SelectionReceiptOutput{Body: receipt}, nil
}

var librarySelectionErrors = map[int][]string{
	http.StatusBadRequest:          {"cursor_invalid", "query_invalid", "secret_in_url"},
	http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
	http.StatusForbidden:           {"forbidden", "cross_origin_denied"},
	http.StatusNotFound:            {"resource_not_found", "selection_not_found"},
	http.StatusConflict:            {"selection_conflict", "revision_conflict", "request_conflict", "retirement_required", "cursor_stale"},
	http.StatusUnprocessableEntity: {"validation_failed", "selection_too_large"},
	http.StatusServiceUnavailable:  {"draining", "recovering"},
}

// VersionSelectionService is the bounded bulk version-patch capability. A
// batch is validated whole before any slot changes, so the browse and bulk
// paths refuse scope reduction exactly like the direct writer.
type VersionSelectionService interface {
	PatchVersions(ctx context.Context, items []library.VersionPatchItem) ([]library.VersionSummary, error)
}

// VersionPatchBatchInput carries the bounded bulk patch items.
type VersionPatchBatchInput struct {
	Body struct {
		Items []library.VersionPatchItem `json:"items" minItems:"1" maxItems:"500"`
	}
}

// VersionPatchBatchOutput is the patched summaries in request order.
type VersionPatchBatchOutput struct {
	Body struct {
		Items []library.VersionSummary `json:"items" nullable:"false"`
	}
}

func (h *handlers) patchVersionsBatch(ctx context.Context, in *VersionPatchBatchInput) (*VersionPatchBatchOutput, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return nil, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	if !p.Has(auth.RightLibraryManage) {
		return nil, NewProblem(http.StatusForbidden, "forbidden")
	}
	svc, ok := h.svc.(VersionSelectionService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	items, err := svc.PatchVersions(ctx, in.Body.Items)
	if err != nil {
		return nil, versionsProblem(err)
	}
	if items == nil {
		items = []library.VersionSummary{}
	}
	out := &VersionPatchBatchOutput{}
	out.Body.Items = items
	return out, nil
}

func librarySelectionOperations(h *handlers) []operation {
	return []operation{
		{
			op:       huma.Operation{OperationID: "patchVersionsBatch", Method: http.MethodPost, Path: Prefix + "/versions/patch-batch", Summary: "Patch several version policies as one validated batch", Tags: []string{"versions"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.patchVersionsBatch) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: map[int][]string{
				http.StatusBadRequest:          {"body_invalid", "secret_in_url"},
				http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
				http.StatusForbidden:           {"forbidden", "cross_origin_denied"},
				http.StatusNotFound:            {"resource_not_found"},
				http.StatusConflict:            {"revision_conflict", "request_conflict", "identity_conflict", "retirement_required"},
				http.StatusUnprocessableEntity: {"validation_failed", "patch_empty"},
				http.StatusServiceUnavailable:  {"draining", "recovering"},
			},
		},
		{
			op:       huma.Operation{OperationID: "previewLibrarySelection", Method: http.MethodPost, Path: Prefix + "/library/selections", Summary: "Resolve and store one reviewed selection membership", Tags: []string{"library"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.previewLibrarySelection) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: librarySelectionErrors,
		},
		{
			op:       huma.Operation{OperationID: "executeLibrarySelection", Method: http.MethodPost, Path: Prefix + "/library/selections/{id}/execute", Summary: "Execute one reviewed selection over its stored membership", Tags: []string{"library"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.executeLibrarySelection) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: librarySelectionErrors,
		},
		{
			op:       huma.Operation{OperationID: "getLibrarySelectionPreview", Method: http.MethodGet, Path: Prefix + "/library/selections/{id}/preview", Summary: "Read the next stored preview page", Tags: []string{"library"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getLibrarySelectionPreview) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: librarySelectionErrors,
		},
		{
			op:       huma.Operation{OperationID: "getLibrarySelectionReceipt", Method: http.MethodGet, Path: Prefix + "/library/selections/{id}/receipt", Summary: "Read the stored execution receipt", Tags: []string{"library"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getLibrarySelectionReceipt) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: librarySelectionErrors,
		},
	}
}
