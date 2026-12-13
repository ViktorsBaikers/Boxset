package api

// The activity surface: the tracked queue, durable history and active
// blocklist. Every operation is a bounded keyset read over the rows the queue
// and history owners wrote; the handlers decide no state and run no effect.

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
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

type QueueListInput struct {
	After       int64 `query:"after" minimum:"0" default:"0"`
	Limit       int   `query:"limit" minimum:"1" maximum:"500" default:"50"`
	ReviewAfter int64 `query:"reviewAfter" minimum:"0" default:"0"`
	ReviewLimit int   `query:"reviewLimit" minimum:"1" maximum:"500" default:"50"`
}

type QueueListOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         queue.QueuePage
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
	Body         queue.HistoryPage
}

type BlocklistListInput struct {
	After int64 `query:"after" minimum:"0" default:"0"`
	Limit int   `query:"limit" minimum:"1" maximum:"500" default:"50"`
}

type BlocklistListOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         queue.BlocklistPage
}

type RecoveryListInput struct {
	Limit int `query:"limit" minimum:"1" maximum:"500" default:"50"`
}

type RecoveryListOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         queue.RecoveryPage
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

func (h *handlers) listQueue(ctx context.Context, in *QueueListInput) (*QueueListOutput, error) {
	if err := activityManager(ctx); err != nil {
		return nil, err
	}
	svc, ok := activityService(h.svc)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	page, err := svc.Queue(ctx, in.After, in.Limit, in.ReviewAfter, in.ReviewLimit)
	if err != nil {
		if problem := queueProblem(err); problem != nil {
			return nil, problem
		}
		return nil, err
	}
	return &QueueListOutput{CacheControl: "no-store", Body: page}, nil
}

func (h *handlers) listHistory(ctx context.Context, in *HistoryListInput) (*HistoryListOutput, error) {
	if err := activityManager(ctx); err != nil {
		return nil, err
	}
	svc, ok := activityService(h.svc)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	page, err := svc.History(ctx, queue.HistoryQuery{
		TitleID: in.TitleID, AfterID: in.After, BeforeTime: in.BeforeTime,
		BeforeID: in.BeforeID, Limit: in.Limit,
	})
	if err != nil {
		if problem := queueProblem(err); problem != nil {
			return nil, problem
		}
		return nil, err
	}
	return &HistoryListOutput{CacheControl: "no-store", Body: page}, nil
}

func (h *handlers) listBlocklist(ctx context.Context, in *BlocklistListInput) (*BlocklistListOutput, error) {
	if err := activityManager(ctx); err != nil {
		return nil, err
	}
	svc, ok := activityService(h.svc)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	page, err := svc.Blocklist(ctx, in.After, in.Limit)
	if err != nil {
		if problem := queueProblem(err); problem != nil {
			return nil, problem
		}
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
	}
}
