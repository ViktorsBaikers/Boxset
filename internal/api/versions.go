package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/profile"
)

// LibraryConfigurationService is the library-configuration capability behind
// the version operations. A composition without it answers recovering, never
// a fabricated library.
type LibraryConfigurationService interface {
	CreateLibrary(context.Context, library.LibraryCreate) (library.LibraryConfiguration, string, error)
	ConfigureLibrary(context.Context, library.LibraryID, library.LibraryUpdate) (library.LibraryConfiguration, string, error)
	ReadLibraryConfiguration(context.Context, library.LibraryID) (library.LibraryConfiguration, error)
	ListLibraryConfigurations(context.Context) ([]library.LibraryConfiguration, error)
	CompareMembership(context.Context, library.LibraryID, library.TitleID) ([]library.PolicyComparison, error)
	AddMembership(context.Context, library.MembershipRequest) (library.MembershipResult, error)
	RemoveMembership(context.Context, library.LibraryID, library.TitleID) error
	TitleSlots(context.Context, library.TitleID) ([]library.Slot, error)
}

// LibraryConfigurationBody is one library configuration on the wire.
type LibraryConfigurationBody struct {
	ID       int64                   `json:"id" minimum:"1"`
	Revision int64                   `json:"revision" minimum:"1"`
	Settings library.LibrarySettings `json:"configuration"`
}

func configurationBody(cfg library.LibraryConfiguration) LibraryConfigurationBody {
	if cfg.Settings.Restrictions == nil {
		cfg.Settings.Restrictions = []string{}
	}
	if cfg.Settings.Templates == nil {
		cfg.Settings.Templates = []library.VersionTemplate{}
	}
	return LibraryConfigurationBody{ID: int64(cfg.ID), Revision: cfg.Revision, Settings: cfg.Settings}
}

type libraryListInput struct{}
type libraryListOutput struct {
	Body struct {
		Items []LibraryConfigurationBody `json:"items" nullable:"false"`
	}
}

type libraryCreateInput struct {
	Body library.LibraryCreate
}
type libraryCreateOutput struct {
	Status int
	Body   LibraryConfigurationBody
}

type libraryReadInput struct {
	ID int64 `path:"id" minimum:"1"`
}
type libraryReadOutput struct {
	Body LibraryConfigurationBody
}

type libraryUpdateInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body library.LibraryUpdate
}
type libraryUpdateOutput struct {
	Body LibraryConfigurationBody
}

type membershipInput struct {
	LibraryID int64 `path:"id" minimum:"1"`
	TitleID   int64 `path:"titleId" minimum:"1"`
}
type membershipComparisonOutput struct {
	Body struct {
		Items []library.PolicyComparison `json:"items" nullable:"false"`
	}
}

type membershipAddInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body struct {
		RequestID        string `json:"requestId" minLength:"32" maxLength:"32"`
		ExpectedRevision int64  `json:"expectedRevision" minimum:"1"`
		MetadataID       string `json:"metadataId" minLength:"1" maxLength:"128"`
		Kind             string `json:"kind" enum:"movie,series"`
		Name             string `json:"name" minLength:"1" maxLength:"4096"`
	}
}
type membershipBody struct {
	LibraryID int64 `path:"id" minimum:"1"`
	TitleID   int64 `path:"titleId" minimum:"1"`
	Body      struct {
		RequestID        string `json:"requestId" minLength:"32" maxLength:"32"`
		ExpectedRevision int64  `json:"expectedRevision" minimum:"1"`
	}
}
type membershipOutput struct {
	Body library.MembershipResult
}

func versionsService(h *handlers) (LibraryConfigurationService, error) {
	svc, ok := h.svc.(LibraryConfigurationService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return svc, nil
}

func versionsProblem(err error) error {
	switch {
	case errors.Is(err, library.ErrNotFound):
		return NewProblem(http.StatusNotFound, "resource_not_found")
	case errors.Is(err, library.ErrRevisionConflict):
		return NewProblem(http.StatusConflict, "revision_conflict")
	case errors.Is(err, library.ErrRequestConflict):
		return NewProblem(http.StatusConflict, "request_conflict")
	case errors.Is(err, library.ErrIdentityConflict):
		return NewProblem(http.StatusConflict, "identity_conflict")
	case errors.Is(err, library.ErrRetirementRequired):
		return NewProblem(http.StatusConflict, "retirement_required")
	case errors.Is(err, library.ErrPatchEmpty):
		return NewProblem(http.StatusUnprocessableEntity, "patch_empty")
	case errors.Is(err, library.ErrInvalidInput):
		return NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	case errors.Is(err, profile.ErrProfileNotFound):
		return NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	return NewProblem(http.StatusInternalServerError, "internal_error")
}

func (h *handlers) listLibraryConfigurations(ctx context.Context, in *libraryListInput) (*libraryListOutput, error) {
	svc, err := versionsService(h)
	if err != nil {
		return nil, err
	}
	cfgs, err := svc.ListLibraryConfigurations(ctx)
	if err != nil {
		return nil, versionsProblem(err)
	}
	out := &libraryListOutput{}
	out.Body.Items = make([]LibraryConfigurationBody, 0, len(cfgs))
	for _, cfg := range cfgs {
		out.Body.Items = append(out.Body.Items, configurationBody(cfg))
	}
	return out, nil
}

func (h *handlers) createLibrary(ctx context.Context, in *libraryCreateInput) (*libraryCreateOutput, error) {
	svc, err := versionsService(h)
	if err != nil {
		return nil, err
	}
	cfg, status, err := svc.CreateLibrary(ctx, in.Body)
	if err != nil {
		return nil, versionsProblem(err)
	}
	out := &libraryCreateOutput{Status: http.StatusCreated, Body: configurationBody(cfg)}
	if status == "replayed" {
		out.Status = http.StatusOK
	}
	return out, nil
}

func (h *handlers) readLibraryConfiguration(ctx context.Context, in *libraryReadInput) (*libraryReadOutput, error) {
	svc, err := versionsService(h)
	if err != nil {
		return nil, err
	}
	cfg, err := svc.ReadLibraryConfiguration(ctx, library.LibraryID(in.ID))
	if err != nil {
		return nil, versionsProblem(err)
	}
	return &libraryReadOutput{Body: configurationBody(cfg)}, nil
}

func (h *handlers) configureLibrary(ctx context.Context, in *libraryUpdateInput) (*libraryUpdateOutput, error) {
	svc, err := versionsService(h)
	if err != nil {
		return nil, err
	}
	cfg, _, err := svc.ConfigureLibrary(ctx, library.LibraryID(in.ID), in.Body)
	if err != nil {
		return nil, versionsProblem(err)
	}
	return &libraryUpdateOutput{Body: configurationBody(cfg)}, nil
}

func (h *handlers) membershipComparison(ctx context.Context, in *membershipInput) (*membershipComparisonOutput, error) {
	svc, err := versionsService(h)
	if err != nil {
		return nil, err
	}
	items, err := svc.CompareMembership(ctx, library.LibraryID(in.LibraryID), library.TitleID(in.TitleID))
	if err != nil {
		return nil, versionsProblem(err)
	}
	if items == nil {
		items = []library.PolicyComparison{}
	}
	out := &membershipComparisonOutput{}
	out.Body.Items = items
	return out, nil
}

func (h *handlers) addMembership(ctx context.Context, in *membershipAddInput) (*membershipOutput, error) {
	svc, err := versionsService(h)
	if err != nil {
		return nil, err
	}
	cfg, err := svc.ReadLibraryConfiguration(ctx, library.LibraryID(in.ID))
	if err != nil {
		return nil, versionsProblem(err)
	}
	if cfg.Revision != in.Body.ExpectedRevision {
		return nil, NewProblem(http.StatusConflict, "revision_conflict")
	}
	res, err := svc.AddMembership(ctx, library.MembershipRequest{
		LibraryID: library.LibraryID(in.ID), MetadataID: in.Body.MetadataID,
		Kind: in.Body.Kind, Name: in.Body.Name,
	})
	if err != nil {
		return nil, versionsProblem(err)
	}
	return &membershipOutput{Body: res}, nil
}

func (h *handlers) removeMembership(ctx context.Context, in *membershipBody) (*membershipOutput, error) {
	svc, err := versionsService(h)
	if err != nil {
		return nil, err
	}
	cfg, err := svc.ReadLibraryConfiguration(ctx, library.LibraryID(in.LibraryID))
	if err != nil {
		return nil, versionsProblem(err)
	}
	if cfg.Revision != in.Body.ExpectedRevision {
		return nil, NewProblem(http.StatusConflict, "revision_conflict")
	}
	slots, err := svc.TitleSlots(ctx, library.TitleID(in.TitleID))
	if err != nil {
		return nil, versionsProblem(err)
	}
	if err := svc.RemoveMembership(ctx, library.LibraryID(in.LibraryID), library.TitleID(in.TitleID)); err != nil {
		return nil, versionsProblem(err)
	}
	res := library.MembershipResult{
		TitleID: library.TitleID(in.TitleID), Created: false,
		SlotIDs: make([]library.SlotID, 0, len(slots)), PolicyDiffs: []library.PolicyDiff{},
	}
	for _, s := range slots {
		res.SlotIDs = append(res.SlotIDs, s.ID)
	}
	return &membershipOutput{Body: res}, nil
}

// VersionsService is the version-policy capability. The composition
// supplies it when the Library owner is attached; operations refuse
// recovering without it.
type VersionsService interface {
	VersionDestination(ctx context.Context, slotID library.SlotID) (library.DestinationBinding, error)
	CreateVersion(ctx context.Context, titleID library.TitleID, in library.VersionCreate) (library.VersionSummary, string, error)
	PatchVersion(ctx context.Context, slotID library.SlotID, patch library.VersionPatch) (library.VersionSummary, string, error)
	ReadVersion(ctx context.Context, slotID library.SlotID) (library.VersionSummary, error)
	ListTitleVersions(ctx context.Context, titleID library.TitleID) ([]library.VersionSummary, error)
}

// VersionStateService is the read-only wanted/restriction projection
// capability. It is asserted separately so compositions without it answer
// recovering for the state operations only.
type VersionStateService interface {
	ReadVersionState(ctx context.Context, slotID library.SlotID) (library.VersionState, error)
	ListTitleVersionStates(ctx context.Context, titleID library.TitleID) ([]library.VersionState, error)
}

func versionStateService(h *handlers) (VersionStateService, error) {
	svc, ok := h.svc.(VersionStateService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return svc, nil
}

// AssignmentService is the same-folder version assignment capability. It
// is asserted separately so compositions without it answer recovering for
// the assignment operation only.
type AssignmentService interface {
	AssignVersions(ctx context.Context, candidates []library.AssignmentCandidate) ([]library.AssignmentOutcome, error)
}

func assignmentService(h *handlers) (AssignmentService, error) {
	svc, ok := h.svc.(AssignmentService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return svc, nil
}

func versionPolicyService(h *handlers) (VersionsService, error) {
	svc, ok := h.svc.(VersionsService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return svc, nil
}

// VersionListInput addresses one title's versions.
type VersionListInput struct {
	ID int64 `path:"id" minimum:"1" doc:"The stable title id."`
}

// VersionListOutput is one title's version policies.
type VersionListOutput struct {
	Body struct {
		Items []library.VersionSummary `json:"items" nullable:"false"`
	}
}

// VersionCreateInput creates one version of a title.
type VersionCreateInput struct {
	ID   int64 `path:"id" minimum:"1" doc:"The stable title id."`
	Body library.VersionCreate
}

// VersionCreateOutput is the created or replayed version.
type VersionCreateOutput struct {
	Status int
	Body   library.VersionSummary
}

// VersionPatchInput patches one version by stable slot id.
type VersionPatchInput struct {
	ID   int64 `path:"id" minimum:"1" doc:"The stable slot id."`
	Body library.VersionPatch
}

// VersionPatchOutput is the patched version summary.
type VersionPatchOutput struct {
	Body library.VersionSummary
}

// VersionReadOutput is one version summary.
type VersionReadOutput struct {
	Body library.VersionSummary
}

func (h *handlers) listTitleVersions(ctx context.Context, in *VersionListInput) (*VersionListOutput, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return nil, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	if !p.Has(auth.RightLibraryRead) {
		return nil, NewProblem(http.StatusForbidden, "forbidden")
	}
	svc, err := versionPolicyService(h)
	if err != nil {
		return nil, err
	}
	items, err := svc.ListTitleVersions(ctx, library.TitleID(in.ID))
	if err != nil {
		return nil, versionsProblem(err)
	}
	if items == nil {
		items = []library.VersionSummary{}
	}
	out := &VersionListOutput{}
	out.Body.Items = items
	return out, nil
}

func (h *handlers) createVersion(ctx context.Context, in *VersionCreateInput) (*VersionCreateOutput, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return nil, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	if !p.Has(auth.RightLibraryManage) {
		return nil, NewProblem(http.StatusForbidden, "forbidden")
	}
	svc, err := versionPolicyService(h)
	if err != nil {
		return nil, err
	}
	sum, status, err := svc.CreateVersion(ctx, library.TitleID(in.ID), in.Body)
	if err != nil {
		return nil, versionsProblem(err)
	}
	code := http.StatusCreated
	if status == "replayed" {
		code = http.StatusOK
	}
	return &VersionCreateOutput{Status: code, Body: sum}, nil
}

func (h *handlers) readVersion(ctx context.Context, in *VersionDestinationInput) (*VersionReadOutput, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return nil, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	if !p.Has(auth.RightLibraryRead) {
		return nil, NewProblem(http.StatusForbidden, "forbidden")
	}
	svc, err := versionPolicyService(h)
	if err != nil {
		return nil, err
	}
	sum, err := svc.ReadVersion(ctx, library.SlotID(in.ID))
	if err != nil {
		return nil, versionsProblem(err)
	}
	return &VersionReadOutput{Body: sum}, nil
}

// VersionStateOutput is one slot's wanted/restriction projection.
type VersionStateOutput struct {
	Body library.VersionState
}

// VersionStateListOutput is one title's slot projections.
type VersionStateListOutput struct {
	Body struct {
		Items []library.VersionState `json:"items" nullable:"false"`
	}
}

func (h *handlers) readVersionState(ctx context.Context, in *VersionDestinationInput) (*VersionStateOutput, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return nil, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	if !p.Has(auth.RightLibraryRead) {
		return nil, NewProblem(http.StatusForbidden, "forbidden")
	}
	svc, err := versionStateService(h)
	if err != nil {
		return nil, err
	}
	st, err := svc.ReadVersionState(ctx, library.SlotID(in.ID))
	if err != nil {
		return nil, versionsProblem(err)
	}
	return &VersionStateOutput{Body: st}, nil
}

func (h *handlers) listTitleVersionStates(ctx context.Context, in *VersionListInput) (*VersionStateListOutput, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return nil, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	if !p.Has(auth.RightLibraryRead) {
		return nil, NewProblem(http.StatusForbidden, "forbidden")
	}
	svc, err := versionStateService(h)
	if err != nil {
		return nil, err
	}
	items, err := svc.ListTitleVersionStates(ctx, library.TitleID(in.ID))
	if err != nil {
		return nil, versionsProblem(err)
	}
	if items == nil {
		items = []library.VersionState{}
	}
	out := &VersionStateListOutput{}
	out.Body.Items = items
	return out, nil
}

func (h *handlers) patchVersion(ctx context.Context, in *VersionPatchInput) (*VersionPatchOutput, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return nil, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	if !p.Has(auth.RightLibraryManage) {
		return nil, NewProblem(http.StatusForbidden, "forbidden")
	}
	svc, err := versionPolicyService(h)
	if err != nil {
		return nil, err
	}
	sum, _, err := svc.PatchVersion(ctx, library.SlotID(in.ID), in.Body)
	if err != nil {
		return nil, versionsProblem(err)
	}
	return &VersionPatchOutput{Body: sum}, nil
}

// VersionDestinationInput addresses one slot's destination admission.
type VersionDestinationInput struct {
	ID int64 `path:"id" minimum:"1" doc:"The stable slot id."`
}

// VersionDestinationOutput is the current destination binding.
type VersionDestinationOutput struct {
	Body library.DestinationBinding
}

func (h *handlers) versionDestination(ctx context.Context, in *VersionDestinationInput) (*VersionDestinationOutput, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return nil, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	if !p.Has(auth.RightLibraryRead) {
		return nil, NewProblem(http.StatusForbidden, "forbidden")
	}
	svc, ok := h.svc.(VersionsService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	binding, err := svc.VersionDestination(ctx, library.SlotID(in.ID))
	if err != nil {
		if errors.Is(err, library.ErrNotFound) {
			return nil, NewProblem(http.StatusNotFound, "resource_not_found")
		}
		if errors.Is(err, library.ErrInvalidInput) {
			return nil, NewProblem(http.StatusUnprocessableEntity, "validation_failed")
		}
		return nil, NewProblem(http.StatusInternalServerError, "internal_error")
	}
	return &VersionDestinationOutput{Body: binding}, nil
}

// VersionAssignmentInput assigns verified same-folder version files.
type VersionAssignmentInput struct {
	Body struct {
		Candidates []library.AssignmentCandidate `json:"candidates"`
	}
}

// VersionAssignmentOutput is the per-candidate assignment outcomes.
type VersionAssignmentOutput struct {
	Body struct {
		Items []library.AssignmentOutcome `json:"items" nullable:"false"`
	}
}

func (h *handlers) assignVersions(ctx context.Context, in *VersionAssignmentInput) (*VersionAssignmentOutput, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return nil, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	if !p.Has(auth.RightLibraryManage) {
		return nil, NewProblem(http.StatusForbidden, "forbidden")
	}
	svc, err := assignmentService(h)
	if err != nil {
		return nil, err
	}
	items, err := svc.AssignVersions(ctx, in.Body.Candidates)
	if err != nil {
		if errors.Is(err, library.ErrIdentityConflict) {
			return nil, NewProblem(http.StatusConflict, "identity_conflict")
		}
		return nil, versionsProblem(err)
	}
	out := &VersionAssignmentOutput{}
	out.Body.Items = items
	return out, nil
}

func versionsOperations(h *handlers) []operation {
	errorsFor := func(extra map[int][]string) map[int][]string {
		base := map[int][]string{
			http.StatusBadRequest:          {"body_invalid", "secret_in_url"},
			http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
			http.StatusForbidden:           {"forbidden", "cross_origin_denied"},
			http.StatusNotFound:            {"resource_not_found"},
			http.StatusConflict:            {"revision_conflict", "request_conflict", "identity_conflict", "retirement_required"},
			http.StatusUnprocessableEntity: {"validation_failed", "patch_empty"},
			http.StatusServiceUnavailable:  {"draining", "recovering"},
		}
		return operationErrors(base, extra)
	}
	return []operation{
		{
			// The plain GET /libraries list belongs to the movie add flow and stays; configurations list beside it.
			op:       huma.Operation{OperationID: "listLibraryConfigurations", Method: http.MethodGet, Path: Prefix + "/libraries/configurations", Summary: "List library configurations", Tags: []string{"versions"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.listLibraryConfigurations) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: errorsFor(nil),
		},
		{
			op:       huma.Operation{OperationID: "createLibrary", Method: http.MethodPost, Path: Prefix + "/libraries", Summary: "Create a library", Tags: []string{"versions"}, DefaultStatus: http.StatusCreated, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.createLibrary) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: errorsFor(nil),
		},
		{
			op:       huma.Operation{OperationID: "readLibrary", Method: http.MethodGet, Path: Prefix + "/libraries/{id}", Summary: "Read one library configuration", Tags: []string{"versions"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.readLibraryConfiguration) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: errorsFor(nil),
		},
		{
			op:       huma.Operation{OperationID: "configureLibrary", Method: http.MethodPatch, Path: Prefix + "/libraries/{id}", Summary: "Configure one library", Tags: []string{"versions"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.configureLibrary) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: errorsFor(nil),
		},
		{
			op:       huma.Operation{OperationID: "addMembership", Method: http.MethodPost, Path: Prefix + "/libraries/{id}/memberships", Summary: "Add a title membership", Tags: []string{"versions"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.addMembership) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: errorsFor(nil),
		},
		{
			op:       huma.Operation{OperationID: "compareMembership", Method: http.MethodGet, Path: Prefix + "/libraries/{id}/memberships/{titleId}/comparison", Summary: "Compare retained slot policy with library defaults", Tags: []string{"versions"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.membershipComparison) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: errorsFor(nil),
		},
		{
			op:       huma.Operation{OperationID: "removeMembership", Method: http.MethodDelete, Path: Prefix + "/libraries/{id}/memberships/{titleId}", Summary: "Remove a title membership", Tags: []string{"versions"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.removeMembership) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: errorsFor(nil),
		},
		{
			op:       huma.Operation{OperationID: "getVersionDestination", Method: http.MethodGet, Path: Prefix + "/versions/{id}/destination", Summary: "Resolve the current rooted destination admission for one version", Tags: []string{"versions"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.versionDestination) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: map[int][]string{
				http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
				http.StatusForbidden:           {"forbidden"},
				http.StatusNotFound:            {"resource_not_found"},
				http.StatusUnprocessableEntity: {"validation_failed"},
				http.StatusServiceUnavailable:  {"draining", "recovering"},
			},
		},
		{
			op:       huma.Operation{OperationID: "listTitleVersions", Method: http.MethodGet, Path: Prefix + "/titles/{id}/versions", Summary: "List one title's explicit version policies", Tags: []string{"versions"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.listTitleVersions) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: errorsFor(nil),
		},
		{
			op:       huma.Operation{OperationID: "createVersion", Method: http.MethodPost, Path: Prefix + "/titles/{id}/versions", Summary: "Add an explicit version to a title", Tags: []string{"versions"}, DefaultStatus: http.StatusCreated, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.createVersion) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: errorsFor(nil),
		},
		{
			op:       huma.Operation{OperationID: "readVersion", Method: http.MethodGet, Path: Prefix + "/versions/{id}", Summary: "Read one version policy", Tags: []string{"versions"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.readVersion) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: errorsFor(nil),
		},
		{
			op:       huma.Operation{OperationID: "readVersionState", Method: http.MethodGet, Path: Prefix + "/versions/{id}/state", Summary: "Read one version's wanted and restriction state", Tags: []string{"versions"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.readVersionState) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: errorsFor(nil),
		},
		{
			op:       huma.Operation{OperationID: "listTitleVersionStates", Method: http.MethodGet, Path: Prefix + "/titles/{id}/versions/state", Summary: "List one title's version states", Tags: []string{"versions"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.listTitleVersionStates) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: errorsFor(nil),
		},
		{
			op:       huma.Operation{OperationID: "patchVersion", Method: http.MethodPatch, Path: Prefix + "/versions/{id}", Summary: "Patch one version policy at its expected revision", Tags: []string{"versions"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.patchVersion) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: errorsFor(nil),
		},
		{
			op:       huma.Operation{OperationID: "assignVersions", Method: http.MethodPost, Path: Prefix + "/versions/assignments", Summary: "Assign verified same-folder version files to their slots", Tags: []string{"versions"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.assignVersions) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: errorsFor(nil),
		},
	}
}
