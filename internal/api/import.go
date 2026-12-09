package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/naming"
)

// ManagementService is the physical management and read-only naming capability.
// A composition that does not attach it answers recovering.
type ManagementService interface {
	GetMovieManagement(context.Context, auth.Actor, library.TitleID, MovieReadQuery) (MovieManagement, error)
	PreviewRename(context.Context, auth.Actor, library.TitleID, RenameQuery) (RenamePreview, error)
	ApplyRename(context.Context, auth.Actor, library.TitleID, RenameApply) (Operation, error)
	PreviewImport(context.Context, auth.Actor, ImportQuery) (ImportReviewPage, error)
	ApplyImport(context.Context, auth.Actor, ImportApply) (Operation, error)
	ImportCorrection(context.Context, auth.Actor, ImportCorrectionQuery) (AcceptedCorrection, error)
	NamingSettings(context.Context, auth.Actor, NamingQuery) (NamingView, error)
}

// MovieReadQuery addresses one membership for the management read.
type MovieReadQuery struct {
	LibraryID int64 `query:"libraryId" minimum:"0"`
	SlotID    int64 `query:"slotId" minimum:"0"`
}

// MoviePolicy is the current per-title management policy projection.
type MoviePolicy struct {
	Profile             string  `json:"profile"`
	Monitored           bool    `json:"monitored"`
	MinimumAvailability string  `json:"minimumAvailability" enum:"announced,in_cinemas,released"`
	RootID              *string `json:"rootId,omitempty"`
	RootRevision        *int64  `json:"rootRevision,omitempty" minimum:"1"`
	NamingRevision      int64   `json:"namingRevision" minimum:"1"`
}

// Destination is one validated current placement target.
type Destination struct {
	RootID         string `json:"rootId"`
	RelativePath   string `json:"relativePath"`
	RootRevision   int64  `json:"rootRevision" minimum:"1"`
	NamingRevision int64  `json:"namingRevision" minimum:"1"`
}

// ClientRef is the retained client item a current selection points at.
type ClientRef struct {
	ClientID string `json:"clientId"`
	ItemID   string `json:"itemId"`
}

// Operation is one durable operation projection.
type Operation struct {
	ID         int64   `json:"id" minimum:"1"`
	Revision   int64   `json:"revision" minimum:"1"`
	State      string  `json:"state" enum:"pending,running,reconciling,succeeded,failed,review"`
	Applied    int     `json:"applied" minimum:"0"`
	Total      int     `json:"total" minimum:"0"`
	Reason     *string `json:"reason,omitempty"`
	RetryAt    *int64  `json:"retryAt,omitempty"`
	Checkpoint *string `json:"checkpoint,omitempty"`
}

// MovieManagement is the management read of one movie.
type MovieManagement struct {
	LibraryID        int64        `json:"libraryId" minimum:"1"`
	TitleID          int64        `json:"titleId" minimum:"1"`
	SlotID           int64        `json:"slotId" minimum:"1"`
	Revision         int64        `json:"revision" minimum:"1"`
	AddedAt          int64        `json:"addedAt"`
	Policy           MoviePolicy  `json:"policy"`
	Destination      *Destination `json:"destination,omitempty"`
	Client           *ClientRef   `json:"client,omitempty"`
	CurrentOperation *Operation   `json:"currentOperation,omitempty"`
}

// PathRef is one rooted path on the wire.
type PathRef struct {
	RootID       string `json:"rootId"`
	RelativePath string `json:"relativePath"`
}

// RenameItem is one changed preview row.
type RenameItem struct {
	FileID int64   `json:"fileId" minimum:"1"`
	From   PathRef `json:"from"`
	To     PathRef `json:"to"`
	Reason *string `json:"reason,omitempty"`
}

// RenamePreview is the preview of one movie rename.
type RenamePreview struct {
	ID                int64        `json:"id" minimum:"1"`
	Revision          int64        `json:"revision" minimum:"1"`
	RenameEnabled     bool         `json:"renameEnabled"`
	UnavailableReason *string      `json:"unavailableReason,omitempty"`
	ChangedCount      int          `json:"changedCount" minimum:"0"`
	Items             []RenameItem `json:"items" nullable:"false"`
	NextCursor        *string      `json:"nextCursor,omitempty"`
}

// RenameQuery is one rename preview/apply request.
type RenameQuery struct {
	Action           string `json:"action" enum:"preview,apply"`
	PreviewID        int64  `json:"previewId,omitempty" minimum:"0"`
	SlotID           int64  `json:"slotId,omitempty" minimum:"0"`
	ExpectedRevision int64  `json:"expectedRevision,omitempty" minimum:"0"`
	RequestID        string `json:"requestId,omitempty" maxLength:"64"`
}

// RenameApply is the accepted rename identity.
type RenameApply struct {
	PreviewID        int64  `json:"previewId" minimum:"1"`
	SlotID           int64  `json:"slotId" minimum:"1"`
	ExpectedRevision int64  `json:"expectedRevision" minimum:"1"`
	RequestID        string `json:"requestId" minLength:"1" maxLength:"64"`
}

// RenameResult carries exactly one of the preview or apply results.
type RenameResult struct {
	Preview   *RenamePreview `json:"preview,omitempty"`
	Operation *Operation     `json:"operation,omitempty"`
}

// SelectionRef is one retained selected-work reference.
type SelectionRef struct {
	ID       int64 `json:"id" minimum:"1"`
	Revision int64 `json:"revision" minimum:"1"`
	Count    int   `json:"count" minimum:"0"`
}

// ImportReviewItem is one member of the current import review.
type ImportReviewItem struct {
	SlotID  int64   `json:"slotId" minimum:"1"`
	Ordinal int     `json:"ordinal" minimum:"1"`
	State   string  `json:"state" enum:"pending,admitted,blocked,removed"`
	Kind    string  `json:"kind" enum:"matched,unmatched,conflicting,technical_unknown,blocked,removed"`
	Reason  *string `json:"reason,omitempty"`
}

// ImportReviewPage is one page of the current import review.
type ImportReviewPage struct {
	OperationID int64               `json:"operationId" minimum:"1"`
	Revision    int64               `json:"revision" minimum:"1"`
	Selection   *SelectionRef       `json:"selection,omitempty"`
	Items       []ImportReviewItem  `json:"items" nullable:"false"`
	Total       int                 `json:"total" minimum:"0"`
	NextCursor  *string             `json:"nextCursor,omitempty"`
	Correction  *AcceptedCorrection `json:"correction,omitempty"`
}

// ImportCorrectionQuery addresses one accepted correction by its unique id
// and the original namespace and operation.
type ImportCorrectionQuery struct {
	OperationID  int64  `query:"operationId" minimum:"1"`
	Namespace    string `query:"namespace" enum:"grab,removal"`
	CorrectionID int64  `query:"correctionId" minimum:"1"`
	After        int64  `query:"after" minimum:"0"`
	Limit        int    `query:"limit" minimum:"0" maximum:"500"`
}

// ImportCorrectionMember is one accepted correction member.
type ImportCorrectionMember struct {
	SlotID   int64  `json:"slotId" minimum:"1"`
	Outcome  string `json:"outcome" enum:"succeeded,failed,remaining_fault,reconciling"`
	Evidence string `json:"evidence" maxLength:"4096"`
}

// AcceptedCorrection is the immutable accepted correction projection. The
// unique id selects exactly this record even after a later correction exists;
// the projection carries no cursor.
type AcceptedCorrection struct {
	ID                int64                    `json:"id" minimum:"1"`
	Namespace         string                   `json:"namespace" enum:"grab,removal"`
	OperationID       int64                    `json:"operationId" minimum:"1"`
	MemberDenominator int64                    `json:"memberDenominator" minimum:"1"`
	State             string                   `json:"state" enum:"accepted,recorded,unknown"`
	Members           []ImportCorrectionMember `json:"members" nullable:"false"`
}

// ImportQuery is one preview/apply request.
type ImportQuery struct {
	Action            string `json:"action" enum:"preview,apply"`
	OperationID       int64  `json:"operationId" minimum:"0"`
	SelectionID       int64  `json:"selectionId,omitempty" minimum:"0"`
	SelectionRevision int64  `json:"selectionRevision,omitempty" minimum:"0"`
	ExpectedRevision  int64  `json:"expectedRevision,omitempty" minimum:"0"`
	RequestID         string `json:"requestId,omitempty" maxLength:"64"`
	After             int64  `json:"after,omitempty" minimum:"0"`
	Limit             int    `json:"limit,omitempty" minimum:"0" maximum:"500"`
}

// ImportApply is the accepted import identity.
type ImportApply struct {
	OperationID       int64  `json:"operationId" minimum:"1"`
	SelectionID       int64  `json:"selectionId" minimum:"1"`
	SelectionRevision int64  `json:"selectionRevision" minimum:"1"`
	ExpectedRevision  int64  `json:"expectedRevision" minimum:"1"`
	RequestID         string `json:"requestId" minLength:"1" maxLength:"64"`
}

// ImportResult carries exactly one of the review or apply results.
type ImportResult struct {
	Review    *ImportReviewPage `json:"review,omitempty"`
	Operation *Operation        `json:"operation,omitempty"`
}

// NamingQuery addresses the optional root/title/slot context of the naming view.
type NamingQuery struct {
	RootID  string `query:"rootId" maxLength:"128"`
	TitleID int64  `query:"titleId" minimum:"0"`
	SlotID  int64  `query:"slotId" minimum:"0"`
}

// NamingExample is one extensionless rendered example.
type NamingExample struct {
	Field          naming.MovieField `json:"field" enum:"movie.file,movie.folder"`
	Component      string            `json:"component"`
	RelativePath   *string           `json:"relativePath,omitempty"`
	ConfigRevision int64             `json:"configRevision" minimum:"1"`
	RootRevision   int64             `json:"rootRevision"`
	Basis          string            `json:"basis" enum:"synthetic,current"`
}

// NamingView is the read-only naming settings response.
type NamingView struct {
	Config            naming.NamingConfig `json:"config"`
	ReadOnly          bool                `json:"readOnly"`
	Examples          []NamingExample     `json:"examples" nullable:"false"`
	UnavailableReason *string             `json:"unavailableReason,omitempty"`
	RootID            *string             `json:"rootId,omitempty"`
	RootRevision      *int64              `json:"rootRevision,omitempty" minimum:"1"`
	TitleID           *int64              `json:"titleId,omitempty" minimum:"1"`
	SlotID            *int64              `json:"slotId,omitempty" minimum:"1"`
	NamingLanguage    *string             `json:"namingLanguage,omitempty"`
	FactsRevision     *int64              `json:"factsRevision,omitempty" minimum:"1"`
}

type ManagementInput struct {
	ID    int64 `path:"id" minimum:"1"`
	Query MovieReadQuery
}

type ManagementOutput struct {
	Body MovieManagement
}

type RenameInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body RenameQuery
}

type RenameOutput struct {
	Body RenameResult
}

type ImportInput struct {
	Body ImportQuery
}

type ImportOutput struct {
	Body ImportResult
}

type NamingOutput struct {
	Body NamingView
}

func (h *handlers) getMovieManagement(ctx context.Context, in *ManagementInput) (*ManagementOutput, error) {
	if err := movieManager(ctx); err != nil {
		return nil, err
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return nil, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	svc, ok := h.svc.(ManagementService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	view, err := svc.GetMovieManagement(ctx, actor, library.TitleID(in.ID), in.Query)
	if err != nil {
		return nil, managementProblem(err)
	}
	return &ManagementOutput{Body: view}, nil
}

func (h *handlers) renameMovie(ctx context.Context, in *RenameInput) (*RenameOutput, error) {
	if err := movieManager(ctx); err != nil {
		return nil, err
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return nil, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	svc, ok := h.svc.(ManagementService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	switch in.Body.Action {
	case "preview":
		preview, err := svc.PreviewRename(ctx, actor, library.TitleID(in.ID), in.Body)
		if err != nil {
			return nil, managementProblem(err)
		}
		return &RenameOutput{Body: RenameResult{Preview: &preview}}, nil
	case "apply":
		operation, err := svc.ApplyRename(ctx, actor, library.TitleID(in.ID), RenameApply{
			PreviewID: in.Body.PreviewID, SlotID: in.Body.SlotID,
			ExpectedRevision: in.Body.ExpectedRevision, RequestID: in.Body.RequestID,
		})
		if err != nil {
			return nil, managementProblem(err)
		}
		return &RenameOutput{Body: RenameResult{Operation: &operation}}, nil
	default:
		return nil, NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
}

func (h *handlers) importMovie(ctx context.Context, in *ImportInput) (*ImportOutput, error) {
	if err := movieManager(ctx); err != nil {
		return nil, err
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return nil, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	svc, ok := h.svc.(ManagementService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	switch in.Body.Action {
	case "preview":
		page, err := svc.PreviewImport(ctx, actor, in.Body)
		if err != nil {
			return nil, managementProblem(err)
		}
		return &ImportOutput{Body: ImportResult{Review: &page}}, nil
	case "apply":
		operation, err := svc.ApplyImport(ctx, actor, ImportApply{
			OperationID: in.Body.OperationID, SelectionID: in.Body.SelectionID,
			SelectionRevision: in.Body.SelectionRevision, ExpectedRevision: in.Body.ExpectedRevision,
			RequestID: in.Body.RequestID,
		})
		if err != nil {
			return nil, managementProblem(err)
		}
		return &ImportOutput{Body: ImportResult{Operation: &operation}}, nil
	default:
		return nil, NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
}

func (h *handlers) getImportReview(ctx context.Context, in *ImportCorrectionQuery) (*struct{ Body ImportReviewPage }, error) {
	if err := movieManager(ctx); err != nil {
		return nil, err
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return nil, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	svc, ok := h.svc.(ManagementService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	if in.CorrectionID > 0 {
		correction, err := svc.ImportCorrection(ctx, actor, *in)
		if err != nil {
			return nil, managementProblem(err)
		}
		return &struct{ Body ImportReviewPage }{Body: ImportReviewPage{
			OperationID: in.OperationID, Revision: 1, Items: []ImportReviewItem{}, Correction: &correction,
		}}, nil
	}
	page, err := svc.PreviewImport(ctx, actor, ImportQuery{
		Action: "preview", OperationID: in.OperationID, After: in.After, Limit: in.Limit,
	})
	if err != nil {
		return nil, managementProblem(err)
	}
	return &struct{ Body ImportReviewPage }{Body: page}, nil
}

func (h *handlers) namingSettings(ctx context.Context, in *NamingQuery) (*NamingOutput, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return nil, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	if !p.Has(auth.RightLibraryManage) {
		return nil, NewProblem(http.StatusForbidden, "forbidden")
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return nil, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	svc, ok := h.svc.(ManagementService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	view, err := svc.NamingSettings(ctx, actor, *in)
	if err != nil {
		return nil, managementProblem(err)
	}
	return &NamingOutput{Body: view}, nil
}

func managementProblem(err error) error {
	var problem *Problem
	if errors.As(err, &problem) {
		return err
	}
	switch {
	case errors.Is(err, auth.ErrSessionInvalid):
		return NewProblem(http.StatusUnauthorized, "credential_invalid")
	case errors.Is(err, auth.ErrForbidden):
		return NewProblem(http.StatusForbidden, "forbidden")
	case errors.Is(err, library.ErrNotFound):
		return NewProblem(http.StatusNotFound, "movie_not_found")
	case errors.Is(err, library.ErrIdentityConflict):
		return NewProblem(http.StatusConflict, "identity_conflict")
	case errors.Is(err, library.ErrEffectConflict):
		return NewProblem(http.StatusConflict, "effect_conflict")
	case errors.Is(err, fileplace.ErrConflict):
		return NewProblem(http.StatusConflict, "identity_conflict")
	case errors.Is(err, fileplace.ErrStale):
		return NewProblem(http.StatusConflict, "preview_stale")
	case errors.Is(err, fileplace.ErrInvalid):
		return NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	case errors.Is(err, fileplace.ErrUnavailable), errors.Is(err, fileplace.ErrBin), errors.Is(err, fileplace.ErrNoSpace), errors.Is(err, fileplace.ErrCrossDevice):
		return NewProblem(http.StatusServiceUnavailable, "dependency_unavailable")
	case errors.Is(err, library.ErrInvalidInput):
		return NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	case errors.Is(err, ErrNoRoot):
		return NewProblem(http.StatusServiceUnavailable, "dependency_unavailable")
	}
	return NewProblem(http.StatusInternalServerError, "internal_error")
}

// ErrNoRoot is returned when naming or placement needs a configured root.
var ErrNoRoot = errors.New("api: root required")

var managementErrors = map[int][]string{
	400: {"secret_in_url", "query_invalid"},
	401: {"unauthenticated", "credential_invalid"},
	403: {"forbidden", "cross_origin_denied"},
	404: {"movie_not_found", "resource_not_found"},
	409: {"revision_conflict", "identity_conflict", "effect_conflict", "preview_stale", "root_changed"},
	413: {"body_too_large"},
	422: {"validation_failed"},
	503: {"dependency_unavailable", "draining", "recovering"},
}

// managementOperations registers the management, import/rename and naming
// surface.
func managementOperations(h *handlers) []operation {
	return []operation{
		{
			op:       huma.Operation{OperationID: "getMovieManagement", Method: http.MethodGet, Path: Prefix + "/movies/{id}/management", Summary: "Read movie management", Tags: []string{"movies"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getMovieManagement) },
			class:    ClassPrincipal, right: auth.RightLibraryManage, errors: managementErrors,
		},
		{
			op:       huma.Operation{OperationID: "renameMovie", Method: http.MethodPost, Path: Prefix + "/movies/{id}/rename", Summary: "Preview or apply a movie rename", Tags: []string{"movies"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.renameMovie) },
			class:    ClassPrincipal, right: auth.RightLibraryManage, errors: managementErrors,
		},
		{
			op:       huma.Operation{OperationID: "importMovie", Method: http.MethodPost, Path: Prefix + "/import", Summary: "Preview or apply an import", Tags: []string{"movies"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.importMovie) },
			class:    ClassPrincipal, right: auth.RightLibraryManage, errors: managementErrors,
		},
		{
			op:       huma.Operation{OperationID: "getImportReview", Method: http.MethodGet, Path: Prefix + "/import", Summary: "Read the import review or one accepted correction", Tags: []string{"movies"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getImportReview) },
			class:    ClassPrincipal, right: auth.RightLibraryManage, errors: managementErrors,
		},
		{
			op:       huma.Operation{OperationID: "getNamingSettings", Method: http.MethodGet, Path: Prefix + "/settings/naming", Summary: "Read the movie naming configuration", Tags: []string{"settings"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.namingSettings) },
			class:    ClassPrincipal, right: auth.RightLibraryManage, errors: managementErrors,
		},
	}
}
