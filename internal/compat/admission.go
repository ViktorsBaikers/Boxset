package compat

import (
	"context"
	"errors"
	"fmt"

	"github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// Admission refusals. Each names one recorded boundary in
// proof/reasons.json.
var (
	// ErrAdmissionInvalid: the admission observation is malformed
	// (empty/oversize scope or hash, negative revision/epoch/bytes,
	// unknown or duplicated space scope); refusal admits nothing.
	ErrAdmissionInvalid = errors.New("compat_admission_invalid")
	// ErrAdmissionStale: the previewed revision, restore epoch,
	// rights or ownership no longer matches the current one; the
	// new effect conflicts and must re-preview.
	ErrAdmissionStale = errors.New("compat_admission_stale")
	// ErrAdmissionPaused: the scope/installation is paused (a
	// paused restart fences new effects); accepted work waits.
	ErrAdmissionPaused = errors.New("compat_admission_paused")
	// ErrAdmissionSpace: a needed root/staging/bin/database scope
	// is near-full, or its capacity is unknown for an allocating
	// effect (unknown is never sufficient); the effect waits.
	ErrAdmissionSpace = errors.New("compat_admission_space")
)

// Space scopes an allocating compat effect may charge. Finite set:
// an unknown scope is invalid, never silently ignored.
const (
	SpaceRoot     = "root"
	SpaceStaging  = "staging"
	SpaceBin      = "bin"
	SpaceDatabase = "database"
)

// SpaceObservation is one currently observed capacity: FreeBytes is
// nil when the caller could not read it (unknown, never zero).
type SpaceObservation struct {
	Scope         string
	FreeBytes     *int64
	RequiredBytes int64
}

// AdmissionRequest is the current-state observation one compat
// effect is fenced against: the preview it was taken under
// (revision, restore epoch, rights and ownership hashes), the
// current values of the same, the paused flag, and the capacity
// observations for the scopes it would allocate on. The caller
// reads these from the canonical producers (the represented
// revision, current authority, ownership and live capacity); this
// fence never reads a stale snapshot as current.
type AdmissionRequest struct {
	ScopeKey                   string
	Effectful                  bool
	PreviewRevision            int64
	CurrentRevision            int64
	PreviewRestoreEpoch        int64
	CurrentRestoreEpoch        int64
	PreviewRightsHash          string
	CurrentRightsHash          string
	PreviewOwnershipHash       string
	CurrentOwnershipHash       string
	Paused                     bool
	Allocates                  bool
	Spaces                     []SpaceObservation
	ExternalProgressContinuing bool
}

// AdmissionVerdict is the fence outcome. A fenced verdict names its
// reason code and whether the caller must wait (paused/space) or
// surface a conflict (stale). PreserveExternalProgress mirrors the
// observation: a fence never stops or rolls back unrelated
// external progress, admitted or not.
type AdmissionVerdict struct {
	Admitted                 bool
	Code                     string
	ScopeKey                 string
	Wait                     bool
	Conflict                 bool
	PreserveExternalProgress bool
}

func validateAdmission(req AdmissionRequest) error {
	if len(req.ScopeKey) < 1 || len(req.ScopeKey) > 256 {
		return fmt.Errorf("scope key length: %w", ErrAdmissionInvalid)
	}
	if req.PreviewRevision < 0 || req.CurrentRevision < 0 ||
		req.PreviewRestoreEpoch < 0 || req.CurrentRestoreEpoch < 0 {
		return fmt.Errorf("negative revision or epoch: %w", ErrAdmissionInvalid)
	}
	for _, h := range []string{req.PreviewRightsHash, req.CurrentRightsHash, req.PreviewOwnershipHash, req.CurrentOwnershipHash} {
		if len(h) < 1 || len(h) > 128 {
			return fmt.Errorf("hash length: %w", ErrAdmissionInvalid)
		}
	}
	seen := map[string]bool{}
	for _, s := range req.Spaces {
		switch s.Scope {
		case SpaceRoot, SpaceStaging, SpaceBin, SpaceDatabase:
		default:
			return fmt.Errorf("space scope %q: %w", s.Scope, ErrAdmissionInvalid)
		}
		if seen[s.Scope] {
			return fmt.Errorf("duplicate space scope %q: %w", s.Scope, ErrAdmissionInvalid)
		}
		seen[s.Scope] = true
		if s.RequiredBytes < 0 || (s.FreeBytes != nil && *s.FreeBytes < 0) {
			return fmt.Errorf("negative space bytes: %w", ErrAdmissionInvalid)
		}
	}
	return nil
}

// EvaluateAdmission fences one new compat effect against current
// observed state, mirroring files.Admit's pure shape: the same
// observations always yield the same verdict. Precedence is
// invalid, then stale preview/revision/rights/ownership/epoch,
// then paused, then capacity. Only effectful requests are fenced;
// a read-only inspection admits (its observations still validate).
// Nothing here stops, rolls back or otherwise touches external
// progress: PreserveExternalProgress only records that it
// continues untouched.
func EvaluateAdmission(req AdmissionRequest) (AdmissionVerdict, error) {
	v := AdmissionVerdict{ScopeKey: req.ScopeKey, PreserveExternalProgress: req.ExternalProgressContinuing}
	if err := validateAdmission(req); err != nil {
		v.Code = ErrAdmissionInvalid.Error()
		return v, err
	}
	if !req.Effectful {
		v.Admitted = true
		return v, nil
	}
	if req.PreviewRevision != req.CurrentRevision ||
		req.PreviewRestoreEpoch != req.CurrentRestoreEpoch ||
		req.PreviewRightsHash != req.CurrentRightsHash ||
		req.PreviewOwnershipHash != req.CurrentOwnershipHash {
		v.Code = ErrAdmissionStale.Error()
		v.Conflict = true
		return v, fmt.Errorf("scope %q: %w", req.ScopeKey, ErrAdmissionStale)
	}
	if req.Paused {
		v.Code = ErrAdmissionPaused.Error()
		v.Wait = true
		return v, fmt.Errorf("scope %q: %w", req.ScopeKey, ErrAdmissionPaused)
	}
	if req.Allocates {
		for _, s := range req.Spaces {
			if s.RequiredBytes <= 0 {
				continue
			}
			if s.FreeBytes == nil || *s.FreeBytes < s.RequiredBytes {
				v.Code = ErrAdmissionSpace.Error()
				v.Wait = true
				return v, fmt.Errorf("scope %q space %q: %w", req.ScopeKey, s.Scope, ErrAdmissionSpace)
			}
		}
	}
	v.Admitted = true
	return v, nil
}

// AdmissionWireRefusal is the admission handler seam while HZN-001
// is open: no manifest record settles an admission DTO, so dispatch
// still refuses with ErrWireBlocked. Order is authority first
// (recheck against current rows, then required rights), then the
// admission fence (a fenced effect surfaces its fence, never the
// wire block), then the wire block. The fence itself is the
// service-level implementation the future transport calls.
func (s *Service) AdmissionWireRefusal(ctx context.Context, q *db.Queries, a Authority, records []Record, req AdmissionRequest) error {
	current, err := RecheckCompatAuthority(ctx, q, a)
	if err != nil {
		return err
	}
	if !Authorized(current.Rights, records) {
		return ErrCompatForbidden
	}
	if _, err := EvaluateAdmission(req); err != nil {
		return err
	}
	return fmt.Errorf("admission wire records %d blocked (HZN-001): %w", len(records), ErrWireBlocked)
}
