package library

import "testing"

func TestClassifyEverydayObserved(t *testing.T) {
	for _, tc := range []struct {
		name string
		row  EverydayWorkRow
		want string
	}{
		{"restored unknown stays historical", EverydayWorkRow{Kind: "client_observation", State: "completed", Code: "unknown_after_restore", Review: true, Reconcile: true}, EverydayObservedHistoricalUnknown},
		{"untracked completed unresolved", EverydayWorkRow{Kind: "client_observation", State: "completed", Code: "unmatched", Review: true}, EverydayObservedUnresolvedReview},
		{"untracked downloading newly observed", EverydayWorkRow{Kind: "client_observation", State: "downloading"}, EverydayObservedNewlyObserved},
		{"untracked failed inaccessible", EverydayWorkRow{Kind: "client_observation", State: "failed"}, EverydayObservedInaccessible},
		{"tracked import pending matching", EverydayWorkRow{Kind: "acquisition", State: "import_pending"}, EverydayObservedMatching},
		{"tracked importing", EverydayWorkRow{Kind: "acquisition", State: "importing"}, EverydayObservedImporting},
		{"tracked imported complete", EverydayWorkRow{Kind: "acquisition", State: "imported"}, EverydayObservedComplete},
		{"tracked blocked unresolved", EverydayWorkRow{Kind: "acquisition", State: "import_blocked"}, EverydayObservedUnresolvedReview},
		{"tracked failed inaccessible", EverydayWorkRow{Kind: "acquisition", State: "failed"}, EverydayObservedInaccessible},
		{"tracked downloading newly observed", EverydayWorkRow{Kind: "acquisition", State: "downloading"}, EverydayObservedNewlyObserved},
		{"tracked ignored terminal", EverydayWorkRow{Kind: "acquisition", State: "ignored"}, EverydayObservedIgnored},
		{"unknown state with review unresolved", EverydayWorkRow{Kind: "client_observation", State: "paused", Review: true}, EverydayObservedUnresolvedReview},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassifyEverydayObserved(tc.row); got != tc.want {
				t.Fatalf("ClassifyEverydayObserved(%+v) = %q, want %q", tc.row, got, tc.want)
			}
		})
	}
	// Observation grants no authority: classification never invents a
	// target, selection or operation on an untracked row.
	row := EverydayWorkRow{Kind: "client_observation", State: "completed", Review: true}
	if got := ClassifyEverydayObserved(row); got != EverydayObservedUnresolvedReview {
		t.Fatalf("untracked completed classification = %q", got)
	}
	if row.SelectedWorkID != nil || row.Targets.TitleID != nil || row.Targets.SlotID != nil {
		t.Fatalf("classification mutated authority fields: %+v", row)
	}
}
