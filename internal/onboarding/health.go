package onboarding

import (
	"strconv"

	"github.com/ViktorsBaikers/Boxset/internal/library"
)

// HealthKey is the exact identity of one latest-per-key observation:
// producer, resource, check and evidence/resource revisions — the
// ledger's own exact key. A newer evidence revision is a different
// observation, so a late result for an older revision resolves only
// that older row and can never clear the newer fault or a sibling.
func HealthKey(o library.EverydayHealthObservation) string {
	return o.Producer + "|" + o.ResourceID + "|" + o.CheckID + "|" +
		strconv.FormatInt(o.EvidenceRevision, 10) + "|" + strconv.FormatInt(o.ResourceRevision, 10)
}

// MergeHealth folds one incoming page into the rows already shown.
// An incoming row replaces only its own exact key; rows absent from
// a partial page, newer-revision faults and siblings stay listed
// untouched. Order is the existing order with new keys appended in
// incoming order.
func MergeHealth(existing, incoming []library.EverydayHealthObservation) []library.EverydayHealthObservation {
	out := make([]library.EverydayHealthObservation, len(existing))
	copy(out, existing)
	index := make(map[string]int, len(out))
	for i, o := range out {
		index[HealthKey(o)] = i
	}
	for _, o := range incoming {
		k := HealthKey(o)
		if i, seen := index[k]; seen {
			out[i] = o
			continue
		}
		index[k] = len(out)
		out = append(out, o)
	}
	return out
}

// CorrectionRequestFor builds the one original correction request a
// supported remedy may charge for this exact observation, copying
// the operation namespace/id and evidence/resource revisions from
// the observation itself. A configuration-only row (no operation),
// a current row, or a row with no supported remedy yields false:
// those stay honest navigation/unsupported states, never a guessed
// operation0 or a replayed charge.
func CorrectionRequestFor(o library.EverydayHealthObservation, requestID string) (library.EverydayCorrectionRequest, bool) {
	if o.Operation == nil || o.State == "current" {
		return library.EverydayCorrectionRequest{}, false
	}
	for _, r := range o.Remedies {
		if r.State != "supported" {
			continue
		}
		switch r.Kind {
		case "recheck_root", "retry_matching", "reprobe", "reconcile_client":
			return library.EverydayCorrectionRequest{
				RequestID:                   requestID,
				RemedyID:                    r.Kind,
				OperationNamespace:          o.Operation.OperationNamespace,
				OperationID:                 o.Operation.OperationID,
				ExpectedEvidenceRevision:    o.EvidenceRevision,
				ExpectedEnvironmentRevision: o.ResourceRevision,
			}, true
		}
	}
	return library.EverydayCorrectionRequest{}, false
}
