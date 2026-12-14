package connections

import (
	"strconv"
	"time"
)

// Degradation projection over committed records. Pure: producers hand
// their current destination rows and the local-inventory answer in, and
// the projection labels every dependency with the state its last
// committed outcome actually earned. A failed destination never flips
// a delivered sibling or the local inventory; it only degrades the
// overall label. Unknown stays unknown — never available, never failed.

// Dependency states. An enabled destination is available only on a
// delivered attempt; refused/failed/pin_changed are failed; an
// outcome_unknown attempt is unknown; no attempt yet is untested.
const (
	DepAvailable = "available"
	DepFailed    = "failed"
	DepUnknown   = "unknown"
	DepUntested  = "untested"
	DepDisabled  = "disabled"
)

// Dependency kinds.
const (
	DepDestination    = "destination"
	DepLocalInventory = "local-inventory"
)

// Overall health labels.
const (
	OverallOperational  = "operational"
	OverallDegraded     = "degraded"
	OverallUnconfigured = "unconfigured"
)

// Dependency is one labelled dependency of the health surface. It
// carries an id key, the owner's destination name and a reason token
// only: no URL, no credential, no provider body.
type Dependency struct {
	Key    string
	Name   string
	Kind   string
	State  string
	Reason string
	At     time.Time
}

// Degradation is the honest health snapshot: overall label, whether
// known local inventory stays usable, whether independent delivered
// work exists, how many enabled destinations are failed, and every
// dependency's own label.
type Degradation struct {
	Overall                 string
	LocalInventoryUsable    bool
	IndependentWorkAdvances bool
	FailedDestinations      int
	Dependencies            []Dependency
}

// DegradationInputs are the committed producer answers the projection
// consumes. IndependentDelivered reports a real delivered attempt on
// some enabled destination (a committed producer effect, never a
// generic job success).
type DegradationInputs struct {
	Destinations         []Connection
	InventoryUsable      bool
	InventoryReason      string
	IndependentDelivered bool
}

// ProjectDegradation labels each destination from its last recorded
// attempt, labels local inventory from its own answer, and derives
// the overall state. Failures stay isolated to their dependency.
func ProjectDegradation(in DegradationInputs) Degradation {
	deps := make([]Dependency, 0, len(in.Destinations)+1)
	invState := DepAvailable
	if !in.InventoryUsable {
		invState = DepFailed
	}
	invReason := ""
	if !in.InventoryUsable {
		invReason = in.InventoryReason
		if invReason == "" {
			invReason = "local_inventory_unavailable"
		}
	}
	deps = append(deps, Dependency{
		Key: "local-inventory", Kind: DepLocalInventory,
		State: invState, Reason: invReason,
	})

	enabled, bad, failed := 0, 0, 0
	available := false
	for _, row := range in.Destinations {
		dep := Dependency{
			Key:  "destination:" + strconv.FormatInt(row.ID, 10),
			Name: row.Name, Kind: DepDestination,
		}
		switch {
		case !row.Enabled:
			dep.State = DepDisabled
		case row.LastTest == nil:
			dep.State = DepUntested
			enabled++
			bad++
		default:
			dep.At = row.LastTest.At
			enabled++
			switch row.LastTest.Status {
			case AttemptDelivered:
				dep.State = DepAvailable
				available = true
			case AttemptUnknown:
				dep.State = DepUnknown
				dep.Reason = reasonOf(row.LastTest)
				bad++
			default: // refused, failed, pin_changed
				dep.State = DepFailed
				dep.Reason = reasonOf(row.LastTest)
				bad++
				failed++
			}
		}
		deps = append(deps, dep)
	}

	var overall string
	switch {
	case !in.InventoryUsable:
		overall = OverallDegraded
	case enabled == 0:
		overall = OverallUnconfigured
	case bad > 0:
		overall = OverallDegraded
	default:
		overall = OverallOperational
	}

	return Degradation{
		Overall:                 overall,
		LocalInventoryUsable:    in.InventoryUsable,
		IndependentWorkAdvances: in.IndependentDelivered && available,
		FailedDestinations:      failed,
		Dependencies:            deps,
	}
}

func reasonOf(a *Attempt) string {
	if a.Reason != "" {
		return a.Reason
	}
	return a.Status
}
