package api

// The activity surface: the tracked queue, durable history and active
// blocklist. Every operation is a bounded keyset read over the rows the queue
// and history owners wrote; the handlers decide no state and run no effect.

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/queue"
)

// ActivityService is the queue read capability the composition attaches.
type ActivityService interface {
	Queue(context.Context, int64, int, int64, int) (queue.QueuePage, error)
	History(context.Context, queue.HistoryQuery) (queue.HistoryPage, error)
	Blocklist(context.Context, int64, int) (queue.BlocklistPage, error)
}

// RecoveryService is the optional affected-recovery ledger read. It rides
// beside ActivityService instead of widening it, so compositions without
// the ledger keep answering the activity reads.
type RecoveryService interface {
	Recoveries(context.Context, int) (queue.RecoveryPage, error)
}

// MappingService is the optional path-mapping capability. It rides beside
// ActivityService like RecoveryService, so compositions without the rooted
// registry keep answering the activity reads.
type MappingService interface {
	SuggestMapping(queue.MappingRequest) queue.MappingDecision
	VerifyMapping(context.Context, queue.MappingRequest) (queue.MappingDecision, error)
}

// HandlingService is the optional acquisition-handling settings capability.
// It rides beside ActivityService like MappingService, so compositions
// without the queue machine keep answering the activity reads.
type HandlingService interface {
	ReadAcquisitionHandling(context.Context) (queue.AcquisitionHandlingSettings, error)
	SaveAcquisitionHandling(context.Context, int64, queue.AcquisitionHandlingPatch) (queue.AcquisitionHandlingSettings, error)
}

// AcquisitionHandlingPatch is one settings save: a nil field preserves the
// stored choice, a present field replaces only that field.
type AcquisitionHandlingPatch struct {
	ExpectedRevision                  int64 `json:"expectedRevision" minimum:"0"`
	CompletedHandling                 *bool `json:"completedHandling,omitempty"`
	AutoRedownloadFailed              *bool `json:"autoRedownloadFailed,omitempty"`
	AutoRedownloadInteractiveFailures *bool `json:"autoRedownloadInteractiveFailures,omitempty"`
}

func (p AcquisitionHandlingPatch) queuePatch() queue.AcquisitionHandlingPatch {
	return queue.AcquisitionHandlingPatch{
		CompletedHandling:                 p.CompletedHandling,
		AutoRedownloadFailed:              p.AutoRedownloadFailed,
		AutoRedownloadInteractiveFailures: p.AutoRedownloadInteractiveFailures,
	}
}

type AcquisitionHandlingOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         queue.AcquisitionHandlingSettings
}

type AcquisitionHandlingPatchInput struct {
	Body AcquisitionHandlingPatch
}

// PathMappingRequest claims one remote file renders under one local root and
// publishes into another (or the same) root. An empty clientId means the
// source is rooted-local output already inside sourceRoot.
type PathMappingRequest struct {
	ClientID                    string `json:"clientId,omitempty" maxLength:"128"`
	RemotePrefix                string `json:"remotePrefix" minLength:"1" maxLength:"1024"`
	RemotePath                  string `json:"remotePath" minLength:"1" maxLength:"2048"`
	SourceRoot                  string `json:"sourceRoot" minLength:"1" maxLength:"128"`
	DestinationRoot             string `json:"destinationRoot" minLength:"1" maxLength:"128"`
	DestinationPath             string `json:"destinationPath" maxLength:"2048"`
	SizeBytes                   int64  `json:"sizeBytes,omitempty" minimum:"0"`
	ExpectedSourceRevision      int64  `json:"expectedSourceRevision,omitempty" minimum:"0"`
	ExpectedDestinationRevision int64  `json:"expectedDestinationRevision,omitempty" minimum:"0"`
}

func (r PathMappingRequest) queueRequest() queue.MappingRequest {
	return queue.MappingRequest{
		ClientID: r.ClientID, RemotePrefix: r.RemotePrefix, RemotePath: r.RemotePath,
		SourceRoot: fileplace.RootID(r.SourceRoot), DestinationRoot: fileplace.RootID(r.DestinationRoot),
		DestinationPath: r.DestinationPath, SizeBytes: r.SizeBytes,
		ExpectedSourceRevision:      r.ExpectedSourceRevision,
		ExpectedDestinationRevision: r.ExpectedDestinationRevision,
	}
}

// PathMappingDecision is the published mapping truth. Transferable is the
// queue decision's own verdict: a verified cross-root mapping is truthful
// but not yet executable by the same-root placer, and says so.
type PathMappingDecision struct {
	State            string                `json:"state"`
	Verified         bool                  `json:"verified"`
	Transferable     bool                  `json:"transferable"`
	ClientID         string                `json:"clientId,omitempty"`
	RemotePrefix     string                `json:"remotePrefix"`
	RemotePath       string                `json:"remotePath"`
	RelativePath     string                `json:"relativePath,omitempty"`
	Source           PathMappingRef        `json:"source"`
	Destination      PathMappingRef        `json:"destination"`
	SourceIdentity   PathMappingIdentity   `json:"sourceIdentity"`
	Mode             string                `json:"mode,omitempty"`
	RequiredBytes    int64                 `json:"requiredBytes"`
	FreeBytes        int64                 `json:"freeBytes"`
	DatabaseHeadroom string                `json:"databaseHeadroom"`
	ObservedAt       time.Time             `json:"observedAt"`
	Reasons          []queue.MappingReason `json:"reasons,omitempty"`
}

func pathMappingDecision(d queue.MappingDecision) PathMappingDecision {
	id := d.SourceIdentity
	return PathMappingDecision{
		State: d.State, Verified: d.Verified(), Transferable: d.Transferable(),
		ClientID: d.ClientID, RemotePrefix: d.RemotePrefix, RemotePath: d.RemotePath,
		RelativePath: d.RelativePath, Source: pathMappingRef(d.Source),
		Destination: pathMappingRef(d.Destination),
		SourceIdentity: PathMappingIdentity{
			Root: string(id.Root), Relative: id.Relative, SizeBytes: id.SizeBytes,
			MTimeNS: id.MTimeNS, Device: id.Device, Inode: id.Inode,
			InodeStable: id.InodeStable, SHA256: id.SHA256,
		},
		Mode:          d.Mode,
		RequiredBytes: d.RequiredBytes, FreeBytes: d.FreeBytes,
		DatabaseHeadroom: d.DatabaseHeadroom, ObservedAt: d.ObservedAt, Reasons: d.Reasons,
	}
}

// PathMappingRef is one rooted path with its observed root revision.
type PathMappingRef struct {
	RootID       string `json:"rootId"`
	RootRevision int64  `json:"rootRevision"`
	RelativePath string `json:"relativePath"`
}

// PathMappingIdentity is the rooted source file identity the decision took.
type PathMappingIdentity struct {
	Root        string `json:"root"`
	Relative    string `json:"relative"`
	SizeBytes   int64  `json:"sizeBytes"`
	MTimeNS     int64  `json:"mtimeNs"`
	Device      uint64 `json:"device,omitempty"`
	Inode       uint64 `json:"inode,omitempty"`
	InodeStable bool   `json:"inodeStable"`
	SHA256      string `json:"sha256,omitempty"`
}

func pathMappingRef(r fileplace.PathRef) PathMappingRef {
	return PathMappingRef{RootID: string(r.RootID), RootRevision: r.RootRevision, RelativePath: r.RelativePath}
}

type PathMappingPreviewInput struct {
	Body PathMappingRequest
}

type PathMappingDecisionOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         PathMappingDecision
}

type QueueListInput struct {
	After       int64 `query:"after" minimum:"0" default:"0"`
	Limit       int   `query:"limit" minimum:"1" maximum:"500" default:"50"`
	ReviewAfter int64 `query:"reviewAfter" minimum:"0" default:"0"`
	ReviewLimit int   `query:"reviewLimit" minimum:"1" maximum:"500" default:"50"`
}

type QueueListOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         library.EverydayWorkGroupPage
}

type HistoryListInput struct {
	TitleID    int64 `query:"titleId" minimum:"0" default:"0"`
	After      int64 `query:"after" minimum:"0" default:"0"`
	BeforeTime int64 `query:"beforeTime" minimum:"0" default:"0"`
	BeforeID   int64 `query:"beforeId" minimum:"0" default:"0"`
	Limit      int   `query:"limit" minimum:"1" maximum:"500" default:"50"`
}

type HistoryListOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         library.EverydayWorkGroupPage
}

type BlocklistListInput struct {
	After int64 `query:"after" minimum:"0" default:"0"`
	Limit int   `query:"limit" minimum:"1" maximum:"500" default:"50"`
}

type BlocklistListOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         library.EverydayWorkGroupPage
}

type RecoveryListInput struct {
	Limit int `query:"limit" minimum:"1" maximum:"500" default:"50"`
}

type RecoveryListOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         queue.RecoveryPage
}

func (h *handlers) getAcquisitionHandling(ctx context.Context, _ *struct{}) (*AcquisitionHandlingOutput, error) {
	if err := activityManager(ctx); err != nil {
		return nil, err
	}
	svc, ok := h.svc.(HandlingService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	settings, err := svc.ReadAcquisitionHandling(ctx)
	if err != nil {
		if problem := handlingProblem(err); problem != nil {
			return nil, problem
		}
		return nil, err
	}
	return &AcquisitionHandlingOutput{CacheControl: "no-store", Body: settings}, nil
}

func (h *handlers) saveAcquisitionHandling(ctx context.Context, in *AcquisitionHandlingPatchInput) (*AcquisitionHandlingOutput, error) {
	if err := activityManager(ctx); err != nil {
		return nil, err
	}
	svc, ok := h.svc.(HandlingService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	settings, err := svc.SaveAcquisitionHandling(ctx, in.Body.ExpectedRevision, in.Body.queuePatch())
	if err != nil {
		if problem := handlingProblem(err); problem != nil {
			return nil, problem
		}
		return nil, err
	}
	return &AcquisitionHandlingOutput{CacheControl: "no-store", Body: settings}, nil
}

func activityService(svc Service) (ActivityService, bool) {
	activity, ok := svc.(ActivityService)
	return activity, ok
}

func (h *handlers) listRecoveries(ctx context.Context, in *RecoveryListInput) (*RecoveryListOutput, error) {
	if err := activityManager(ctx); err != nil {
		return nil, err
	}
	svc, ok := h.svc.(RecoveryService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	page, err := svc.Recoveries(ctx, in.Limit)
	if err != nil {
		if problem := queueProblem(err); problem != nil {
			return nil, problem
		}
		return nil, err
	}
	return &RecoveryListOutput{CacheControl: "no-store", Body: page}, nil
}

func (h *handlers) previewPathMapping(ctx context.Context, in *PathMappingPreviewInput) (*PathMappingDecisionOutput, error) {
	if err := activityManager(ctx); err != nil {
		return nil, err
	}
	svc, ok := h.svc.(MappingService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	decision := svc.SuggestMapping(in.Body.queueRequest())
	return &PathMappingDecisionOutput{CacheControl: "no-store", Body: pathMappingDecision(decision)}, nil
}

func (h *handlers) verifyPathMapping(ctx context.Context, in *PathMappingPreviewInput) (*PathMappingDecisionOutput, error) {
	if err := activityManager(ctx); err != nil {
		return nil, err
	}
	svc, ok := h.svc.(MappingService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	decision, err := svc.VerifyMapping(ctx, in.Body.queueRequest())
	if err != nil {
		if problem := queueProblem(err); problem != nil {
			return nil, problem
		}
		return nil, err
	}
	return &PathMappingDecisionOutput{CacheControl: "no-store", Body: pathMappingDecision(decision)}, nil
}

// everydayWork dispatches one group through EverydayWorkService when
// the composition attaches it (current-actor recheck in the server),
// else through the ActivityService projection below. The returned
// arm must name the requested group; a mismatch is recovering.
func (h *handlers) everydayWork(ctx context.Context, q library.EverydayWorkQuery) (library.EverydayWorkGroupPage, error) {
	if err := library.ValidateEverydayWorkQuery(q); err != nil {
		return library.EverydayWorkGroupPage{}, NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	if svc, ok := h.svc.(EverydayWorkService); ok {
		if actor, err := everydayActor(ctx); err == nil {
			page, err := svc.EverydayWork(ctx, actor, q)
			if err != nil {
				if problem := everydayCorrectionProblem(err); problem != nil {
					return library.EverydayWorkGroupPage{}, problem
				}
				return library.EverydayWorkGroupPage{}, err
			}
			if _, ok := everydayWorkPage(page, q.Group); !ok {
				return library.EverydayWorkGroupPage{}, NewProblem(http.StatusServiceUnavailable, "recovering")
			}
			return page, nil
		}
	}
	if err := activityManager(ctx); err != nil {
		return library.EverydayWorkGroupPage{}, err
	}
	svc, ok := activityService(h.svc)
	if !ok {
		return library.EverydayWorkGroupPage{}, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	switch q.Group {
	case "queue":
		page, err := svc.Queue(ctx, q.After, q.Limit, q.ReviewAfter, q.ReviewLimit)
		if err != nil {
			if problem := queueProblem(err); problem != nil {
				return library.EverydayWorkGroupPage{}, problem
			}
			return library.EverydayWorkGroupPage{}, err
		}
		projected := ProjectQueuePage(page)
		return library.EverydayWorkGroupPage{Group: "queue", Queue: &projected}, nil
	case "history":
		page, err := svc.History(ctx, queue.HistoryQuery{
			TitleID: q.TitleID, AfterID: q.After, BeforeTime: q.BeforeTime,
			BeforeID: q.BeforeID, Limit: q.Limit,
		})
		if err != nil {
			if problem := queueProblem(err); problem != nil {
				return library.EverydayWorkGroupPage{}, problem
			}
			return library.EverydayWorkGroupPage{}, err
		}
		projected := ProjectHistoryPage(page)
		return library.EverydayWorkGroupPage{Group: "history", History: &projected}, nil
	case "blocklist":
		page, err := svc.Blocklist(ctx, q.After, q.Limit)
		if err != nil {
			if problem := queueProblem(err); problem != nil {
				return library.EverydayWorkGroupPage{}, problem
			}
			return library.EverydayWorkGroupPage{}, err
		}
		projected := ProjectBlocklistPage(page)
		return library.EverydayWorkGroupPage{Group: "blocklist", Blocklist: &projected}, nil
	}
	return library.EverydayWorkGroupPage{}, NewProblem(http.StatusUnprocessableEntity, "validation_failed")
}

func (h *handlers) listQueue(ctx context.Context, in *QueueListInput) (*QueueListOutput, error) {
	reviewLimit := in.ReviewLimit
	if reviewLimit == 0 {
		reviewLimit = 50
	}
	page, err := h.everydayWork(ctx, library.EverydayWorkQuery{
		Group: "queue", After: in.After, Limit: in.Limit,
		ReviewAfter: in.ReviewAfter, ReviewLimit: reviewLimit,
	})
	if err != nil {
		return nil, err
	}
	return &QueueListOutput{CacheControl: "no-store", Body: page}, nil
}

func (h *handlers) listHistory(ctx context.Context, in *HistoryListInput) (*HistoryListOutput, error) {
	page, err := h.everydayWork(ctx, library.EverydayWorkQuery{
		Group: "history", TitleID: in.TitleID, After: in.After,
		BeforeTime: in.BeforeTime, BeforeID: in.BeforeID, Limit: in.Limit,
	})
	if err != nil {
		return nil, err
	}
	return &HistoryListOutput{CacheControl: "no-store", Body: page}, nil
}

func (h *handlers) listBlocklist(ctx context.Context, in *BlocklistListInput) (*BlocklistListOutput, error) {
	page, err := h.everydayWork(ctx, library.EverydayWorkQuery{
		Group: "blocklist", After: in.After, Limit: in.Limit,
	})
	if err != nil {
		return nil, err
	}
	return &BlocklistListOutput{CacheControl: "no-store", Body: page}, nil
}

// activityManager requires the manage right the three reads declare. The route
// guard enforces it first; this keeps a handler mounted over a service without
// a principal from answering private rows.
func activityManager(ctx context.Context) error {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	if !p.Has(auth.RightLibraryManage) {
		return NewProblem(http.StatusForbidden, "forbidden")
	}
	return nil
}

// queueProblem maps an invalid query bound to the published validation code.
func queueProblem(err error) error {
	if errors.Is(err, queue.ErrObservationInvalid) || errors.Is(err, queue.ErrHistoryInvalid) || errors.Is(err, queue.ErrBlocklistInvalid) {
		return NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	return nil
}

// handlingProblem maps a stale handling revision to the published
// revision-conflict code every other CAS settings save uses.
func handlingProblem(err error) error {
	if errors.Is(err, queue.ErrHandlingConflict) {
		return NewProblem(http.StatusConflict, "revision_conflict")
	}
	return nil
}

// activityOperations registers the three activity reads.
func activityOperations(h *handlers) []operation {
	read := map[int][]string{
		http.StatusBadRequest:          {"secret_in_url"},
		http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:           {"forbidden"},
		http.StatusUnprocessableEntity: {"validation_failed"},
		http.StatusServiceUnavailable:  {"draining", "recovering"},
	}
	return []operation{
		{
			op:       huma.Operation{OperationID: "listQueue", Method: http.MethodGet, Path: Prefix + "/activity/queue", Summary: "List tracked downloads", Tags: []string{"activity"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.listQueue) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: read,
		},
		{
			op:       huma.Operation{OperationID: "listHistory", Method: http.MethodGet, Path: Prefix + "/activity/history", Summary: "List activity history", Tags: []string{"activity"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.listHistory) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: read,
		},
		{
			op:       huma.Operation{OperationID: "listBlocklist", Method: http.MethodGet, Path: Prefix + "/activity/blocklist", Summary: "List active blocklist entries", Tags: []string{"activity"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.listBlocklist) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: read,
		},
		{
			op:       huma.Operation{OperationID: "listRecoveries", Method: http.MethodGet, Path: Prefix + "/activity/recoveries", Summary: "List affected-recovery attempts", Tags: []string{"activity"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.listRecoveries) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: read,
		},
		{
			op:       huma.Operation{OperationID: "previewPathMapping", Method: http.MethodPost, Path: Prefix + "/activity/mapping/preview", Summary: "Suggest one download path mapping without I/O", Tags: []string{"activity"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.previewPathMapping) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: map[int][]string{
				http.StatusBadRequest:          {"body_invalid", "secret_in_url"},
				http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
				http.StatusForbidden:           {"forbidden"},
				http.StatusUnprocessableEntity: {"validation_failed"},
				http.StatusServiceUnavailable:  {"draining", "recovering"},
			},
		},
		{
			op:       huma.Operation{OperationID: "verifyPathMapping", Method: http.MethodPost, Path: Prefix + "/activity/mapping/verify", Summary: "Verify one download path mapping against current roots", Tags: []string{"activity"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.verifyPathMapping) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: map[int][]string{
				http.StatusBadRequest:          {"body_invalid", "secret_in_url"},
				http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
				http.StatusForbidden:           {"forbidden"},
				http.StatusUnprocessableEntity: {"validation_failed"},
				http.StatusServiceUnavailable:  {"draining", "recovering"},
			},
		},
		{
			op:       huma.Operation{OperationID: "getAcquisitionHandlingSettings", Method: http.MethodGet, Path: Prefix + "/settings/acquisition-handling", Summary: "Read acquisition handling settings", Tags: []string{"settings"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getAcquisitionHandling) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: read,
		},
		{
			op:       huma.Operation{OperationID: "saveAcquisitionHandlingSettings", Method: http.MethodPatch, Path: Prefix + "/settings/acquisition-handling", Summary: "Edit acquisition handling settings", Tags: []string{"settings"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.saveAcquisitionHandling) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: map[int][]string{
				http.StatusBadRequest:            {"body_invalid", "secret_in_url"},
				http.StatusUnauthorized:          {"unauthenticated", "credential_invalid"},
				http.StatusForbidden:             {"forbidden", "cross_origin_denied"},
				http.StatusConflict:              {"revision_conflict"},
				http.StatusRequestEntityTooLarge: {"body_too_large"},
				http.StatusUnprocessableEntity:   {"validation_failed"},
				http.StatusServiceUnavailable:    {"draining", "recovering"},
			},
		},
	}
}
