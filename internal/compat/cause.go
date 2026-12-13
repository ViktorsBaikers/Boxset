package compat

import (
	"errors"
	"fmt"
)

// Cause/ingress refusals. Each names one recorded boundary in
// proof/reasons.json.
var (
	// ErrIngressInvalid: the ingress observation is malformed
	// (empty/oversize scope, correlation or cause code, or no
	// presenting user); nothing is projected.
	ErrIngressInvalid = errors.New("compat_ingress_invalid")
	// ErrIngressUnavailable: the scope is outside the recorded
	// available ingress scope; no authority or correlation is
	// fabricated for it.
	ErrIngressUnavailable = errors.New("compat_ingress_unavailable")
)

// IngressObservation is one supported-caller ingress or work-area
// inspection as recorded: its available scope, current presenting
// user, correlation, the recorded cause code, and what is being
// inspected (a replacement, a completed subset, seeding/cleanup
// activity).
type IngressObservation struct {
	ScopeKey       string
	UserID         int64
	CorrelationID  string
	AvailableScope bool
	CauseCode      string
	Replacement    bool
	// CompletedSubset: a completed subset is being inspected
	// (not the whole, and not a claim about the rest).
	CompletedSubset  bool
	SeedingOrCleanup bool
}

// CauseSnapshot is the cause truth projected for one inspection.
// The recorded available scope, presenting user and correlation
// are preserved verbatim. Replacement is recorded as replacement
// only — it never resolves the underlying symptom. Seeding or
// cleanup activity is recorded as itself; it is never an import
// wait. Unbuilt M12/M13 state is never certified here.
type CauseSnapshot struct {
	ScopeKey                 string
	UserID                   int64
	CorrelationID            string
	AvailableScope           bool
	CauseCode                string
	ReplacementRecorded      bool
	SeedingOrCleanupRecorded bool
	CompletedSubsetInspected bool
	SymptomResolved          bool
	ImportWait               bool
	UnbuiltCertified         bool
}

// ProjectCause projects one ingress/inspection observation into
// its cause truth. A malformed observation refuses as invalid; a
// scope outside the recorded available ingress refuses as
// unavailable. Neither refusal certifies anything.
func ProjectCause(in IngressObservation) (CauseSnapshot, error) {
	if len(in.ScopeKey) < 1 || len(in.ScopeKey) > 256 ||
		len(in.CorrelationID) < 1 || len(in.CorrelationID) > 256 ||
		len(in.CauseCode) < 1 || len(in.CauseCode) > 256 || in.UserID <= 0 {
		return CauseSnapshot{}, fmt.Errorf("ingress observation: %w", ErrIngressInvalid)
	}
	if !in.AvailableScope {
		return CauseSnapshot{}, fmt.Errorf("scope %q: %w", in.ScopeKey, ErrIngressUnavailable)
	}
	return CauseSnapshot{
		ScopeKey:                 in.ScopeKey,
		UserID:                   in.UserID,
		CorrelationID:            in.CorrelationID,
		AvailableScope:           true,
		CauseCode:                in.CauseCode,
		ReplacementRecorded:      in.Replacement,
		SeedingOrCleanupRecorded: in.SeedingOrCleanup,
		CompletedSubsetInspected: in.CompletedSubset,
		// SymptomResolved, ImportWait and UnbuiltCertified stay
		// false by construction: replacement is not resolution,
		// seeding/cleanup is not an import wait, and unbuilt
		// M12/M13 state is detected, never certified, here.
	}, nil
}
