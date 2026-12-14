package library

import "fmt"

// Observed-state classification over the rows SLICE-004 already
// projects. This file owns only the everyday label a row carries:
// it reads the producer's own kind/state/code/review fields and
// invents no title, slot, selection, operation or eligibility. An
// untracked client observation therefore stays review-only forever
// in this projection; the automatic external-import admission and
// the typed manual-review consumer are M07 owners that have not
// landed, so no state here claims they ran. Conflict has no
// producer field on either row kind and is never emitted.

// EverydayObserved* are the closed observed-state labels.
const (
	EverydayObservedNewlyObserved     = "newly_observed"
	EverydayObservedMatching          = "matching"
	EverydayObservedImporting         = "importing"
	EverydayObservedUnresolvedReview  = "unresolved_review"
	EverydayObservedInaccessible      = "inaccessible"
	EverydayObservedHistoricalUnknown = "historical_unknown"
	EverydayObservedComplete          = "complete"
	EverydayObservedIgnored           = "ignored"
)

// ClassifyEverydayObserved derives one row's observed state from its
// own producer fields only. Tracked acquisition rows follow their
// queue state; untracked client observations follow the restored
// review code first, then their client state. An unrecognised state
// falls back to review when the producer flagged the row for
// review, else to newly observed — never to a grant.
func ClassifyEverydayObserved(row EverydayWorkRow) string {
	if row.Kind == "client_observation" {
		switch {
		case row.Code == "unknown_after_restore":
			return EverydayObservedHistoricalUnknown
		case row.State == "failed":
			return EverydayObservedInaccessible
		case row.State == "downloading":
			return EverydayObservedNewlyObserved
		case row.Review:
			return EverydayObservedUnresolvedReview
		default:
			return EverydayObservedNewlyObserved
		}
	}
	switch row.State {
	case "imported":
		return EverydayObservedComplete
	case "importing":
		return EverydayObservedImporting
	case "import_pending":
		return EverydayObservedMatching
	case "import_blocked":
		return EverydayObservedUnresolvedReview
	case "failed":
		return EverydayObservedInaccessible
	case "ignored":
		return EverydayObservedIgnored
	case "downloading":
		return EverydayObservedNewlyObserved
	default:
		if row.Review {
			return EverydayObservedUnresolvedReview
		}
		return EverydayObservedNewlyObserved
	}
}

// EverydayObservedQuery is one bounded observed read: tracked items
// by After, untracked observations by ReviewAfter.
type EverydayObservedQuery struct {
	After       int64
	Limit       int
	ReviewAfter int64
	ReviewLimit int
}

// ValidateEverydayObservedQuery refuses an unbounded page before
// any row is read.
func ValidateEverydayObservedQuery(q EverydayObservedQuery) error {
	if q.Limit <= 0 || q.Limit > 500 || q.ReviewLimit < 0 || q.ReviewLimit > 500 ||
		q.After < 0 || q.ReviewAfter < 0 {
		return fmt.Errorf("%w: observed page", ErrInvalidInput)
	}
	return nil
}

// EverydayObservedRow is one projected queue item or untracked
// client observation with its producer-derived observed state.
// Untracked rows carry no selected work, title, slot or operation:
// observation grants no authority and this row invents none.
type EverydayObservedRow struct {
	Kind           string `json:"kind"`
	ID             int64  `json:"id,omitempty"`
	ClientID       string `json:"clientId"`
	SelectedWorkID *int64 `json:"selectedWorkId,omitempty"`
	ItemID         string `json:"itemId"`
	Name           string `json:"name,omitempty"`
	State          string `json:"state"`
	ObservedState  string `json:"observedState"`
	Code           string `json:"code,omitempty"`
	Reason         string `json:"reason,omitempty"`
	Review         bool   `json:"review"`
	Reconcile      bool   `json:"reconcile"`
}

// EverydayObservedPage is one bounded observed read over both arms.
type EverydayObservedPage struct {
	Items       []EverydayObservedRow `json:"items"`
	Review      []EverydayObservedRow `json:"review,omitempty"`
	Total       int64                 `json:"total"`
	More        bool                  `json:"more"`
	ReviewTotal int64                 `json:"reviewTotal"`
	ReviewMore  bool                  `json:"reviewMore"`
	ReviewNext  int64                 `json:"reviewNext,omitempty"`
}
