// Package onboarding owns installation setup progress: the seven ordered
// steps, their explicit marks and the receipt ancestry behind a commit.
//
// A mark is not a capability. Committing or skipping a step records that the
// operator acted; whether the current configuration actually works is a
// separate, observed fact (Project). Nothing here certifies a step whose
// owner check has not been observed current, and a skip never certifies.
package onboarding

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"
)

// Step is one setup step. The order is the product order; Steps returns it.
type Step string

const (
	StepFolders       Step = "folders"
	StepDownloader    Step = "downloader"
	StepIndexers      Step = "indexers"
	StepQuality       Step = "quality"
	StepMediaServer   Step = "media_server"
	StepLibraryImport Step = "library_import"
	StepHealth        Step = "health"
)

// Steps returns the seven steps in exact order.
func Steps() []Step {
	return []Step{
		StepFolders, StepDownloader, StepIndexers, StepQuality,
		StepMediaServer, StepLibraryImport, StepHealth,
	}
}

// Valid reports whether s is one of the seven steps.
func (s Step) Valid() bool { return slices.Contains(Steps(), s) }

// ActionKey is the message key of the step's named commit action. There is
// no generic "next" action.
func (s Step) ActionKey() string {
	switch s {
	case StepFolders:
		return "onboarding_action_folders"
	case StepDownloader:
		return "onboarding_action_downloader"
	case StepIndexers:
		return "onboarding_action_indexers"
	case StepQuality:
		return "onboarding_action_quality"
	case StepMediaServer:
		return "onboarding_action_media_server"
	case StepLibraryImport:
		return "onboarding_action_library_import"
	case StepHealth:
		return "onboarding_action_health"
	default:
		return ""
	}
}

// Mark is the operator's explicit disposition of a step.
type Mark string

const (
	MarkUnvisited Mark = "unvisited"
	MarkCommitted Mark = "committed"
	MarkSkipped   Mark = "skipped"
)

// Capability is the observed state of a step's configuration, independent
// of its mark. Only Current certifies; it requires current bindings and a
// passed check, both observed by the composition.
type Capability string

const (
	CapabilityUnchecked Capability = "unchecked"
	CapabilityPending   Capability = "pending"
	CapabilityCurrent   Capability = "current"
	CapabilityStale     Capability = "stale"
	CapabilityFailed    Capability = "failed"
	CapabilityUnknown   Capability = "unknown"
	CapabilityPartial   Capability = "partial"
)

// CheckState is one observed owner check result.
type CheckState string

const (
	CheckUnchecked CheckState = "unchecked"
	CheckPending   CheckState = "pending"
	CheckPassed    CheckState = "passed"
	CheckFailed    CheckState = "failed"
	CheckPartial   CheckState = "partial"
	CheckUnknown   CheckState = "unknown"
)

// ResourceBinding ties a committed step to one original configuration
// resource at the revision that was committed.
type ResourceBinding struct {
	Kind     string `json:"kind"`
	ID       string `json:"id"`
	Revision string `json:"revision"`
}

// OperationRef references the original owner's operation behind a commit.
// The original owner owns its state.
type OperationRef struct {
	Owner    string `json:"owner"`
	ID       string `json:"id"`
	Revision string `json:"revision"`
	State    string `json:"state"`
}

// StepState is the durable form of one step.
type StepState struct {
	Step        Step              `json:"step"`
	Mark        Mark              `json:"mark"`
	Revision    int64             `json:"revision"`
	CommittedAt *time.Time        `json:"committedAt,omitempty"`
	SkippedAt   *time.Time        `json:"skippedAt,omitempty"`
	Operation   *OperationRef     `json:"operation,omitempty"`
	Bindings    []ResourceBinding `json:"bindings,omitempty"`
}

// RequestRecord is the ancestry of one accepted transition request: the
// same request with the same payload digest converges on it, a changed
// payload conflicts.
type RequestRecord struct {
	RequestID      string        `json:"requestId"`
	Digest         string        `json:"digest"`
	Step           Step          `json:"step"`
	Action         string        `json:"action"`
	ResultRevision int64         `json:"resultRevision"`
	Operation      *OperationRef `json:"operation,omitempty"`
}

// State is the durable installation progress. It is the value a restart
// reloads; JSON round-trip is the persistence seam until the store-backed
// queries land with their migration.
type State struct {
	Revision int64           `json:"revision"`
	Steps    []StepState     `json:"steps"`
	Requests []RequestRecord `json:"requests,omitempty"`
}

// NewState returns fresh progress: revision 1, every step unvisited.
func NewState() State {
	steps := make([]StepState, 0, len(Steps()))
	for _, s := range Steps() {
		steps = append(steps, StepState{Step: s, Mark: MarkUnvisited, Revision: 1})
	}
	return State{Revision: 1, Steps: steps}
}

// Errors carried across the API as fixed reason codes.
var (
	ErrInvalidTransition = errors.New("onboarding: invalid transition")
	ErrProgressConflict  = errors.New("onboarding: progress conflict")
	ErrRequestConflict   = errors.New("onboarding: request conflict")
	ErrReceiptInvalid    = errors.New("onboarding: step receipt invalid")
	ErrOperationPending  = errors.New("onboarding: operation pending")
	// ErrUnavailable marks a composition with no durable progress owner.
	ErrUnavailable = errors.New("onboarding: progress owner unavailable")
)

// Transition is one skip or acknowledge request. Acknowledge carries the
// original operation ref as loaded by the server from its owner; an empty
// operation state means unverified and is refused.
type Transition struct {
	RequestID        string
	ExpectedRevision int64
	Action           string // "skip" | "acknowledge"
	Operation        *OperationRef
}

func (s State) index(step Step) int {
	for i := range s.Steps {
		if s.Steps[i].Step == step {
			return i
		}
	}
	return -1
}

func (s State) clone() State {
	out := State{Revision: s.Revision}
	out.Steps = make([]StepState, len(s.Steps))
	for i, st := range s.Steps {
		out.Steps[i] = st
		if st.CommittedAt != nil {
			t := *st.CommittedAt
			out.Steps[i].CommittedAt = &t
		}
		if st.SkippedAt != nil {
			t := *st.SkippedAt
			out.Steps[i].SkippedAt = &t
		}
		if st.Operation != nil {
			op := *st.Operation
			out.Steps[i].Operation = &op
		}
		out.Steps[i].Bindings = slices.Clone(st.Bindings)
	}
	out.Requests = make([]RequestRecord, len(s.Requests))
	for i, r := range s.Requests {
		out.Requests[i] = r
		if r.Operation != nil {
			op := *r.Operation
			out.Requests[i].Operation = &op
		}
	}
	return out
}

func validRequestID(id string) bool {
	if len(id) != 32 {
		return false
	}
	for _, c := range id {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func validToken(v string) bool {
	if len(v) < 1 || len(v) > 128 {
		return false
	}
	for _, c := range v {
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '.' || c == '_' || c == ':' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}

// validDecimalID is a canonical positive decimal string.
func validDecimalID(v string) bool {
	if v == "" || (len(v) > 1 && v[0] == '0') {
		return false
	}
	for _, c := range v {
		if c < '0' || c > '9' {
			return false
		}
	}
	n, err := strconv.ParseInt(v, 10, 64)
	return err == nil && n > 0
}

// validRevision is a canonical nonnegative decimal string.
func validRevision(v string) bool {
	if v == "0" {
		return true
	}
	return validDecimalID(v)
}

func validOperation(op *OperationRef) error {
	if op == nil || !validToken(op.Owner) || !validDecimalID(op.ID) || !validRevision(op.Revision) {
		return fmt.Errorf("%w: operation reference malformed", ErrReceiptInvalid)
	}
	switch op.State {
	case "completed", "partial":
		return nil
	case "pending", "running", "reconciling":
		return fmt.Errorf("%w: original effect not settled", ErrOperationPending)
	default:
		// Empty or unrecognised state is unverified, never success.
		return fmt.Errorf("%w: operation state unverified", ErrReceiptInvalid)
	}
}

func digestOf(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		_, _ = h.Write([]byte(p))
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// sameOperation reports the unique-receipt identity.
func sameOperation(a, b *OperationRef) bool {
	return a != nil && b != nil && a.Owner == b.Owner && a.ID == b.ID
}

// Transition applies one skip/acknowledge to a copy of the state. The
// second return reports a replay: same request, same payload, already
// accepted — the state is returned unchanged and newer accepted work is
// never undone.
func (s State) Transition(step Step, tr Transition, now time.Time) (State, bool, error) {
	if !step.Valid() {
		return s, false, fmt.Errorf("%w: unknown step", ErrInvalidTransition)
	}
	if !validRequestID(tr.RequestID) {
		return s, false, fmt.Errorf("%w: requestId malformed", ErrInvalidTransition)
	}
	if tr.Action != "skip" && tr.Action != "acknowledge" {
		return s, false, fmt.Errorf("%w: unknown action", ErrInvalidTransition)
	}

	digest := digestOf("transition", string(step), tr.Action)
	if tr.Action == "acknowledge" && tr.Operation != nil {
		digest = digestOf("transition", string(step), tr.Action,
			tr.Operation.Owner, tr.Operation.ID, tr.Operation.Revision, tr.Operation.State)
	}
	for _, r := range s.Requests {
		if r.RequestID != tr.RequestID {
			continue
		}
		if r.Digest != digest {
			return s, false, ErrRequestConflict
		}
		return s, true, nil
	}
	if tr.ExpectedRevision != s.Revision {
		return s, false, ErrProgressConflict
	}

	out := s.clone()
	i := out.index(step)
	if i < 0 {
		return s, false, fmt.Errorf("%w: step missing from state", ErrInvalidTransition)
	}
	st := &out.Steps[i]
	switch tr.Action {
	case "skip":
		// Skip neither cancels nor certifies: bindings and any accepted
		// operation reference stay; the mark alone changes.
		st.Mark = MarkSkipped
		at := now
		st.SkippedAt = &at
		st.CommittedAt = nil
	case "acknowledge":
		if err := validOperation(tr.Operation); err != nil {
			return s, false, err
		}
		// Unique receipt ancestry: one original operation certifies at
		// most one step, and re-acknowledging the same receipt on its
		// own step converges.
		for j, other := range out.Steps {
			if j != i && sameOperation(other.Operation, tr.Operation) {
				return s, false, fmt.Errorf("%w: receipt already linked to another step", ErrReceiptInvalid)
			}
		}
		op := *tr.Operation
		st.Mark = MarkCommitted
		at := now
		st.CommittedAt = &at
		st.SkippedAt = nil
		st.Operation = &op
	}
	st.Revision++
	out.Revision++
	rec := RequestRecord{
		RequestID: tr.RequestID, Digest: digest, Step: step, Action: tr.Action,
		ResultRevision: out.Revision,
	}
	if tr.Operation != nil {
		op := *tr.Operation
		rec.Operation = &op
	}
	out.Requests = append(out.Requests, rec)
	return out, false, nil
}

// LinkReceipt is the caller-transaction participation an original owner
// uses when it commits configuration, secret version, required intent and
// its operation in the owner's own transaction: the progress mark and the
// bindings land under the same expected-revision CAS. It never performs
// the owner's effect itself.
func (s State) LinkReceipt(step Step, bindings []ResourceBinding, op OperationRef, expectedRevision int64, requestID string, now time.Time) (State, bool, error) {
	if !step.Valid() {
		return s, false, fmt.Errorf("%w: unknown step", ErrInvalidTransition)
	}
	if !validRequestID(requestID) {
		return s, false, fmt.Errorf("%w: requestId malformed", ErrInvalidTransition)
	}
	if len(bindings) > 32 {
		return s, false, fmt.Errorf("%w: too many bindings", ErrInvalidTransition)
	}
	seen := map[string]bool{}
	for _, b := range bindings {
		if !validToken(b.Kind) || !validToken(b.ID) || !validRevision(b.Revision) {
			return s, false, fmt.Errorf("%w: binding malformed", ErrInvalidTransition)
		}
		key := b.Kind + "/" + b.ID
		if seen[key] {
			return s, false, fmt.Errorf("%w: duplicate binding", ErrInvalidTransition)
		}
		seen[key] = true
	}
	if err := validOperation(&op); err != nil {
		return s, false, err
	}
	parts := []string{"link", string(step), op.Owner, op.ID, op.Revision, op.State}
	for _, b := range bindings {
		parts = append(parts, b.Kind, b.ID, b.Revision)
	}
	digest := digestOf(parts...)
	for _, r := range s.Requests {
		if r.RequestID != requestID {
			continue
		}
		if r.Digest != digest {
			return s, false, ErrRequestConflict
		}
		return s, true, nil
	}
	if expectedRevision != s.Revision {
		return s, false, ErrProgressConflict
	}
	out := s.clone()
	i := out.index(step)
	if i < 0 {
		return s, false, fmt.Errorf("%w: step missing from state", ErrInvalidTransition)
	}
	for j, other := range out.Steps {
		if j != i && sameOperation(other.Operation, &op) {
			return s, false, fmt.Errorf("%w: receipt already linked to another step", ErrReceiptInvalid)
		}
	}
	st := &out.Steps[i]
	opCopy := op
	at := now
	st.Mark = MarkCommitted
	st.CommittedAt = &at
	st.SkippedAt = nil
	st.Operation = &opCopy
	st.Bindings = slices.Clone(bindings)
	st.Revision++
	out.Revision++
	out.Requests = append(out.Requests, RequestRecord{
		RequestID: requestID, Digest: digest, Step: step, Action: "acknowledge",
		ResultRevision: out.Revision, Operation: &opCopy,
	})
	return out, false, nil
}

// Observed is what the composition currently knows about the original
// owners: each binding's current revision and each step's latest check.
type Observed struct {
	BindingRevisions map[string]string // kind+"/"+id -> current revision
	Checks           map[Step]CheckState
}

// Reason is a bounded, non-secret explanation code.
type Reason struct {
	Code   string   `json:"code"`
	Params []string `json:"params,omitempty"`
}

// NextAction is a guided next step; it never carries a URL or command.
type NextAction struct {
	Kind       string `json:"kind"`
	Step       *Step  `json:"step,omitempty"`
	Group      string `json:"group,omitempty"`
	ResourceID string `json:"resourceId,omitempty"`
}

// StepProgress is one step projected against current observations.
type StepProgress struct {
	Step        Step              `json:"step"`
	Mark        Mark              `json:"mark"`
	Revision    string            `json:"revision"`
	CommittedAt *time.Time        `json:"committedAt,omitempty"`
	SkippedAt   *time.Time        `json:"skippedAt,omitempty"`
	Operation   *OperationRef     `json:"operation,omitempty"`
	Bindings    []ResourceBinding `json:"bindings,omitempty"`
	Capability  Capability        `json:"capability"`
	Reasons     []Reason          `json:"reasons,omitempty"`
	Actions     []NextAction      `json:"actions,omitempty"`
}

// Snapshot is the full progress projection.
type Snapshot struct {
	Revision   string         `json:"revision"`
	Steps      []StepProgress `json:"steps"`
	ResumeStep Step           `json:"resumeStep"`
	Configured bool           `json:"configured"`
	Completed  bool           `json:"completed"`
}

func capabilityFor(st StepState, obs Observed) (Capability, []Reason) {
	if st.Mark != MarkCommitted {
		// Unvisited and skipped certify nothing, whatever was once saved.
		return CapabilityUnchecked, nil
	}
	if st.Operation != nil {
		switch st.Operation.State {
		case "pending", "running":
			return CapabilityPending, []Reason{{Code: "operation_pending"}}
		case "reconciling":
			return CapabilityUnknown, []Reason{{Code: "operation_reconciling"}}
		}
	}
	if len(st.Bindings) == 0 {
		return CapabilityUnknown, []Reason{{Code: "binding_missing"}}
	}
	for _, b := range st.Bindings {
		cur, ok := obs.BindingRevisions[b.Kind+"/"+b.ID]
		if !ok {
			return CapabilityUnknown, []Reason{{Code: "binding_unobserved", Params: []string{b.Kind}}}
		}
		if cur != b.Revision {
			return CapabilityStale, []Reason{{Code: "binding_stale", Params: []string{b.Kind}}}
		}
	}
	switch obs.Checks[st.Step] {
	case CheckPassed:
		return CapabilityCurrent, nil
	case CheckFailed:
		return CapabilityFailed, []Reason{{Code: "check_failed"}}
	case CheckPartial:
		return CapabilityPartial, []Reason{{Code: "check_partial"}}
	case CheckPending:
		return CapabilityPending, []Reason{{Code: "check_pending"}}
	case CheckUnknown:
		return CapabilityUnknown, []Reason{{Code: "check_unknown"}}
	default:
		return CapabilityUnknown, []Reason{{Code: "check_unobserved"}}
	}
}

func actionsFor(st StepState, cap Capability) []NextAction {
	step := st.Step
	switch {
	case st.Mark == MarkUnvisited || st.Mark == MarkSkipped:
		return []NextAction{{Kind: "configure", Step: &step}}
	case cap == CapabilityStale:
		return []NextAction{{Kind: "review", Step: &step}}
	case cap == CapabilityPending || cap == CapabilityUnknown || cap == CapabilityPartial:
		return []NextAction{{Kind: "recheck", Step: &step}}
	case cap == CapabilityFailed:
		return []NextAction{{Kind: "owner_action", Step: &step}}
	default:
		return nil
	}
}

// Project derives the snapshot from durable state and current observed
// facts. configured means at least one original configuration binding
// exists; completed means every step is committed or explicitly skipped
// (not that every check passed). resumeStep is the first unvisited step,
// else the first committed step needing recovery, else health.
func (s State) Project(obs Observed) Snapshot {
	snap := Snapshot{
		Revision:   strconv.FormatInt(s.Revision, 10),
		ResumeStep: StepHealth,
	}
	allMarked := true
	resumeFound := false
	for _, st := range s.Steps {
		capability, reasons := capabilityFor(st, obs)
		sp := StepProgress{
			Step: st.Step, Mark: st.Mark, Revision: strconv.FormatInt(st.Revision, 10),
			CommittedAt: st.CommittedAt, SkippedAt: st.SkippedAt,
			Operation: st.Operation, Bindings: st.Bindings,
			Capability: capability, Reasons: reasons, Actions: actionsFor(st, capability),
		}
		snap.Steps = append(snap.Steps, sp)
		if len(st.Bindings) > 0 {
			snap.Configured = true
		}
		if st.Mark == MarkUnvisited {
			allMarked = false
		}
		if !resumeFound && st.Mark == MarkUnvisited {
			snap.ResumeStep = st.Step
			resumeFound = true
		}
	}
	snap.Completed = allMarked && len(s.Steps) == len(Steps())
	if !resumeFound {
		for _, sp := range snap.Steps {
			if sp.Mark == MarkCommitted {
				switch sp.Capability {
				case CapabilityStale, CapabilityFailed, CapabilityUnknown, CapabilityPartial, CapabilityPending:
					snap.ResumeStep = sp.Step
					resumeFound = true
				}
				if resumeFound {
					break
				}
			}
		}
	}
	// Reasons/params stay within the wire bounds.
	for i := range snap.Steps {
		if len(snap.Steps[i].Reasons) > 16 {
			snap.Steps[i].Reasons = snap.Steps[i].Reasons[:16]
		}
		for j := range snap.Steps[i].Reasons {
			if len(snap.Steps[i].Reasons[j].Params) > 8 {
				snap.Steps[i].Reasons[j].Params = snap.Steps[i].Reasons[j].Params[:8]
			}
		}
	}
	return snap
}
