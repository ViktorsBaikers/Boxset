package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/files"
)

// FilesService is the catalogue capability. The composition supplies it
// when the files owner is attached; operations refuse recovering without it.
type FilesService interface {
	Catalogue(ctx context.Context) (files.Catalogue, error)
	ScanCatalogue(ctx context.Context, rootPath string) (files.Generation, error)
	DiagnosePath(ctx context.Context, rootPath string) (files.PathReport, error)
	PreviewTransfer(ctx context.Context, in files.AdmissionInput) (files.TransferPreview, error)
	ResolveBinScope(ctx context.Context, in files.BinScopeInput) (files.BinScope, error)
	Excludes(scope files.BinScope, candidate string) (bool, bool)
	Verify(ctx context.Context, rootPath string) (files.ScanDelta, error)
	Inspect(ctx context.Context, rootPath, relativePath string) (files.InspectionResult, error)
}

// CatalogueOutput is the active inventory view.
type CatalogueOutput struct {
	Body files.Catalogue
}

// ScanCatalogueInput starts one bounded rooted inventory.
type ScanCatalogueInput struct {
	Body struct {
		RootPath string `json:"rootPath" minLength:"1" maxLength:"2048"`
	}
}

// ScanCatalogueOutput is the sealed generation a scan produced.
type ScanCatalogueOutput struct {
	Body files.Generation
}

func (h *handlers) getCatalogue(ctx context.Context, _ *struct{}) (*CatalogueOutput, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return nil, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	if !p.Has(auth.RightLibraryRead) {
		return nil, NewProblem(http.StatusForbidden, "forbidden")
	}
	svc, ok := h.svc.(FilesService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	view, err := svc.Catalogue(ctx)
	if err != nil {
		return nil, filesProblem(err)
	}
	return &CatalogueOutput{Body: view}, nil
}

// DiagnosePathInput probes one rooted path live.
type DiagnosePathInput struct {
	Body struct {
		RootPath string `json:"rootPath" minLength:"1" maxLength:"2048"`
	}
}

// DiagnosePathOutput is the dated route evidence for one path.
type DiagnosePathOutput struct {
	Body files.PathReport
}

func (h *handlers) diagnosePath(ctx context.Context, in *DiagnosePathInput) (*DiagnosePathOutput, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return nil, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	if !p.Has(auth.RightLibraryRead) {
		return nil, NewProblem(http.StatusForbidden, "forbidden")
	}
	svc, ok := h.svc.(FilesService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	report, err := svc.DiagnosePath(ctx, in.Body.RootPath)
	if err != nil {
		return nil, filesProblem(err)
	}
	return &DiagnosePathOutput{Body: report}, nil
}

// PreviewTransferInput requests one truthful transfer admission.
type PreviewTransferInput struct {
	Body struct {
		RootPath           string `json:"rootPath" minLength:"1" maxLength:"2048"`
		SourcePath         string `json:"sourcePath" minLength:"1" maxLength:"1024"`
		DestinationPath    string `json:"destinationPath" minLength:"1" maxLength:"1024"`
		SizeBytes          int64  `json:"sizeBytes" minimum:"0"`
		Mode               string `json:"mode,omitempty" enum:"auto,hardlink,copy,rename"`
		HardlinkOnly       bool   `json:"hardlinkOnly,omitempty"`
		ExpectedRootDigest string `json:"expectedRootDigest,omitempty" maxLength:"64"`
	}
}

// PreviewTransferOutput is the admitted transfer truth.
type PreviewTransferOutput struct {
	Body files.TransferPreview
}

func (h *handlers) previewTransfer(ctx context.Context, in *PreviewTransferInput) (*PreviewTransferOutput, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return nil, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	if !p.Has(auth.RightLibraryRead) {
		return nil, NewProblem(http.StatusForbidden, "forbidden")
	}
	svc, ok := h.svc.(FilesService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	preview, err := svc.PreviewTransfer(ctx, files.AdmissionInput{
		RootPath: in.Body.RootPath, SourcePath: in.Body.SourcePath,
		DestinationPath: in.Body.DestinationPath, SizeBytes: in.Body.SizeBytes,
		RequestedMode: in.Body.Mode, HardlinkOnly: in.Body.HardlinkOnly,
		ExpectedRootDigest: in.Body.ExpectedRootDigest,
	})
	if err != nil {
		return nil, filesProblem(err)
	}
	return &PreviewTransferOutput{Body: preview}, nil
}

func (h *handlers) scanCatalogue(ctx context.Context, in *ScanCatalogueInput) (*ScanCatalogueOutput, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return nil, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	if !p.Has(auth.RightLibraryManage) {
		return nil, NewProblem(http.StatusForbidden, "forbidden")
	}
	svc, ok := h.svc.(FilesService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	gen, err := svc.ScanCatalogue(ctx, in.Body.RootPath)
	if err != nil {
		return nil, filesProblem(err)
	}
	return &ScanCatalogueOutput{Body: gen}, nil
}

func filesProblem(err error) error {
	var problem *Problem
	if errors.As(err, &problem) {
		return problem
	}
	if errors.Is(err, files.ErrRootUnavailable) {
		return NewProblem(http.StatusUnprocessableEntity, "root_unavailable")
	}
	return NewProblem(http.StatusInternalServerError, "internal_error")
}

// BinScopeInput resolves one actual bin scope, optionally judging
// candidate paths against it.
type BinScopeInput struct {
	Body struct {
		RootPath       string   `json:"rootPath" minLength:"1" maxLength:"2048"`
		CentralBinPath string   `json:"centralBinPath,omitempty" maxLength:"2048"`
		NestedBinRel   string   `json:"nestedBinRel,omitempty" maxLength:"1024"`
		Candidates     []string `json:"candidates,omitempty" maxItems:"512"`
	}
}

// BinExclusion is one candidate's exclusion verdict under a scope.
type BinExclusion struct {
	Candidate string `json:"candidate"`
	Excluded  bool   `json:"excluded"`
	Known     bool   `json:"known"`
}

// BinScopeReport is the resolved scope plus per-candidate verdicts.
type BinScopeReport struct {
	Scope      files.BinScope `json:"scope"`
	Exclusions []BinExclusion `json:"exclusions"`
}

// BinScopeOutput wraps the report.
type BinScopeOutput struct {
	Body BinScopeReport
}

func (h *handlers) resolveBinScope(ctx context.Context, in *BinScopeInput) (*BinScopeOutput, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return nil, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	if !p.Has(auth.RightLibraryRead) {
		return nil, NewProblem(http.StatusForbidden, "forbidden")
	}
	svc, ok := h.svc.(FilesService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	scope, err := svc.ResolveBinScope(ctx, files.BinScopeInput{
		RootPath: in.Body.RootPath, CentralBinPath: in.Body.CentralBinPath,
		NestedBinRel: in.Body.NestedBinRel,
	})
	if err != nil {
		return nil, filesProblem(err)
	}
	report := BinScopeReport{Scope: scope, Exclusions: []BinExclusion{}}
	for _, candidate := range in.Body.Candidates {
		excluded, known := svc.Excludes(scope, candidate)
		report.Exclusions = append(report.Exclusions, BinExclusion{
			Candidate: candidate, Excluded: excluded, Known: known,
		})
	}
	return &BinScopeOutput{Body: report}, nil
}

// VerifyCatalogueInput runs one bounded complete verification scan.
type VerifyCatalogueInput struct {
	Body struct {
		RootPath string `json:"rootPath" minLength:"1" maxLength:"2048"`
	}
}

// VerifyCatalogueOutput is the verified delta of the pass.
type VerifyCatalogueOutput struct {
	Body files.ScanDelta
}

func (h *handlers) verifyCatalogue(ctx context.Context, in *VerifyCatalogueInput) (*VerifyCatalogueOutput, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return nil, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	if !p.Has(auth.RightLibraryManage) {
		return nil, NewProblem(http.StatusForbidden, "forbidden")
	}
	svc, ok := h.svc.(FilesService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	delta, err := svc.Verify(ctx, in.Body.RootPath)
	if err != nil {
		return nil, filesProblem(err)
	}
	return &VerifyCatalogueOutput{Body: delta}, nil
}

// InspectInput admits one rooted file for complete-evidence display.
type InspectInput struct {
	Body struct {
		RootPath     string `json:"rootPath" minLength:"1" maxLength:"2048"`
		RelativePath string `json:"relativePath" minLength:"1" maxLength:"1024"`
	}
}

// InspectOutput is the display truth for the admitted file.
type InspectOutput struct {
	Body files.InspectionResult
}

func (h *handlers) inspectFile(ctx context.Context, in *InspectInput) (*InspectOutput, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return nil, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	if !p.Has(auth.RightLibraryRead) {
		return nil, NewProblem(http.StatusForbidden, "forbidden")
	}
	svc, ok := h.svc.(FilesService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	result, err := svc.Inspect(ctx, in.Body.RootPath, in.Body.RelativePath)
	if err != nil {
		return nil, filesProblem(err)
	}
	return &InspectOutput{Body: result}, nil
}

// filesOperations registers the read-only catalogue surface: read the last
// complete inventory, or run one bounded rooted scan that only activates
// on a complete pass.
func filesOperations(h *handlers) []operation {
	readErrors := map[int][]string{
		http.StatusUnauthorized:       {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:          {"forbidden"},
		http.StatusServiceUnavailable: {"draining", "recovering"},
	}
	scanErrors := map[int][]string{
		http.StatusBadRequest:          {"body_invalid", "secret_in_url"},
		http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:           {"forbidden"},
		http.StatusUnprocessableEntity: {"validation_failed", "root_unavailable"},
		http.StatusServiceUnavailable:  {"draining", "recovering"},
	}
	return []operation{
		{
			op:       huma.Operation{OperationID: "inspectFile", Method: http.MethodPost, Path: Prefix + "/files/inspection", Summary: "Display complete media evidence for one admitted file", Tags: []string{"files"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.inspectFile) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: map[int][]string{
				http.StatusBadRequest:          {"body_invalid", "secret_in_url"},
				http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
				http.StatusForbidden:           {"forbidden"},
				http.StatusUnprocessableEntity: {"validation_failed"},
				http.StatusServiceUnavailable:  {"draining", "recovering"},
			},
		},
		{
			op:       huma.Operation{OperationID: "verifyCatalogue", Method: http.MethodPost, Path: Prefix + "/files/scan/verify", Summary: "Verify one rooted tree with a bounded complete scan", Tags: []string{"files"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.verifyCatalogue) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: scanErrors,
		},
		{
			op:       huma.Operation{OperationID: "resolveBinScope", Method: http.MethodPost, Path: Prefix + "/files/bin/scope", Summary: "Resolve the actual bin scope for one root", Tags: []string{"files"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.resolveBinScope) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: map[int][]string{
				http.StatusBadRequest:          {"body_invalid", "secret_in_url"},
				http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
				http.StatusForbidden:           {"forbidden"},
				http.StatusUnprocessableEntity: {"validation_failed"},
				http.StatusServiceUnavailable:  {"draining", "recovering"},
			},
		},
		{
			op:       huma.Operation{OperationID: "previewTransfer", Method: http.MethodPost, Path: Prefix + "/files/transfer/preview", Summary: "Preview one truthful transfer admission", Tags: []string{"files"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.previewTransfer) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: map[int][]string{
				http.StatusBadRequest:          {"body_invalid", "secret_in_url"},
				http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
				http.StatusForbidden:           {"forbidden"},
				http.StatusUnprocessableEntity: {"validation_failed"},
				http.StatusServiceUnavailable:  {"draining", "recovering"},
			},
		},
		{
			op:       huma.Operation{OperationID: "diagnosePath", Method: http.MethodPost, Path: Prefix + "/files/path/diagnose", Summary: "Diagnose one rooted path", Tags: []string{"files"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.diagnosePath) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: map[int][]string{
				http.StatusBadRequest:          {"body_invalid", "secret_in_url"},
				http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
				http.StatusForbidden:           {"forbidden"},
				http.StatusUnprocessableEntity: {"validation_failed"},
				http.StatusServiceUnavailable:  {"draining", "recovering"},
			},
		},
		{
			op:       huma.Operation{OperationID: "getCatalogue", Method: http.MethodGet, Path: Prefix + "/files/catalogue", Summary: "Read the active media catalogue", Tags: []string{"files"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getCatalogue) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: readErrors,
		},
		{
			op:       huma.Operation{OperationID: "scanCatalogue", Method: http.MethodPost, Path: Prefix + "/files/catalogue/scan", Summary: "Scan one rooted tree into the catalogue", Tags: []string{"files"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.scanCatalogue) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: scanErrors,
		},
	}
}
