// Package decision owns the movie release decision pass and the file
// evaluation. It consumes the canonical state, profile and release evidence of
// the lower owners and persists one pass, its candidates, file evaluation and
// ordered traces in the caller's transaction.
package decision

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/parse"
	"github.com/ViktorsBaikers/Boxset/internal/profile"
)

// ErrNoDecision: the requested title has no persisted decision pass.
var ErrNoDecision = errors.New("decision: no persisted pass")

// Outcome is one candidate or trace outcome.
type Outcome string

const (
	OutcomeAccepted Outcome = "accepted"
	OutcomeRejected Outcome = "rejected"
	OutcomeReview   Outcome = "review"

	TraceAccept Outcome = "accept"
	TraceReject Outcome = "reject"
	TraceReview Outcome = "review"
)

// Spec types, in the order a pass records them.
const (
	SpecAllowed             = "allowed"
	SpecCutoff              = "cutoff"
	SpecSize                = "size"
	SpecAlreadyHave         = "already_have"
	SpecBlocklist           = "blocklist"
	SpecMinimumAvailability = "minimum_availability"
	SpecFile                = "file"
)

// maxMinimumAvailabilityDays bounds the caller's threshold to a century, so a
// release date plus the threshold cannot overflow the calendar.
const maxMinimumAvailabilityDays = 36500

// Release is the decision-local release input. It is not indexer.Release: the
// acquisition owner maps a retained release onto these values. The parser owns
// the title facts, this owner owns the rank and policy values.
type Release struct {
	Ref             string
	Title           string
	Protocol        string
	IndexerPriority int
	Seeders         int64
	Peers           int64
	AgeDays         int64
	SizeBytes       int64
	// AuthorizedRedownload is the caller's explicit, authorized request to
	// acquire the same release again. It never waives any other spec: it only
	// lifts the same-release loop guard below.
	AuthorizedRedownload bool
}

// DecideRequest selects one movie slot and the releases to decide.
type DecideRequest struct {
	TitleID                 int64
	Releases                []Release
	MinimumAvailabilityDays int64
}

// Candidate is one release candidate after every spec ran. The flags below are
// internal working state for the spec order; only the outcome, type, code and
// rank are persisted.
type Candidate struct {
	Release      Release
	Outcome      Outcome
	DecisionType string
	DecisionCode string
	Rank         *int64
	QualityIndex int
	AlreadyHave  bool
	Blocklisted  bool
}

// Trace is one ordered spec observation.
type Trace struct {
	Ordinal  int64
	Subject  string
	SpecType string
	Outcome  Outcome
	Code     string
	Detail   string
}

// Result is one committed release decision pass.
type Result struct {
	PassID     int64
	Kind       string
	TitleID    int64
	SlotID     int64
	Outcome    Outcome
	Candidates []Candidate
	Traces     []Trace
}

// FileRequest selects one stored file of a movie slot.
type FileRequest struct {
	TitleID int64
	FileID  int64
}

// FileResult is one committed file evaluation pass. Outcome uses the trace
// vocabulary (accept/reject/review) because decision_pass.kind "file" records no
// release outcome; the file evaluation row and its trace share that value.
type FileResult struct {
	PassID  int64
	TitleID int64
	SlotID  int64
	FileID  int64
	Outcome Outcome
	Code    string
	Traces  []Trace
}

// WhyCandidate is one candidate of the latest pass read for a movie.
type WhyCandidate struct {
	ReleaseRef   string
	Rank         *int64
	Outcome      string
	DecisionType string
	DecisionCode string
}

// WhyTrace is one trace of the latest pass read for a movie.
type WhyTrace struct {
	Ordinal  int64
	Subject  string
	SpecType string
	Outcome  string
	Code     string
	Detail   string
}

// MovieDecision is the current-authorized decision projection of one movie.
type MovieDecision struct {
	PassID      int64
	Kind        string
	TitleID     int64
	SlotID      int64
	CommittedAt int64
	Candidates  []WhyCandidate
	Traces      []WhyTrace
}

// Engine runs the production decision pass. Its parser and clock are fixed at
// construction; the stored state and profile are read from the caller's
// transaction, never from a private cache.
type Engine struct {
	parser *parse.Parser
	now    func() time.Time
}

// NewEngine builds the decision engine.
func NewEngine(parser *parse.Parser, now func() time.Time) *Engine {
	if now == nil {
		now = time.Now
	}
	return &Engine{parser: parser, now: now}
}

// Decide evaluates every release, ranks the accepted ones and persists the
// pass, candidates and traces in tx. Any error returns the zero Result and the
// caller rolls back, so a failed pass leaves no row and no prior trace changes.
func (e *Engine) Decide(ctx context.Context, tx *sql.Tx, req DecideRequest) (Result, error) {
	if req.TitleID < 1 {
		return Result{}, errors.New("decision: release decide without a title")
	}
	if len(req.Releases) > 10000 {
		return Result{}, errors.New("decision: too many releases")
	}
	if req.MinimumAvailabilityDays < 0 || req.MinimumAvailabilityDays > maxMinimumAvailabilityDays {
		return Result{}, errors.New("decision: minimum availability out of range")
	}
	state, err := readOneState(ctx, tx, req.TitleID)
	if err != nil {
		return Result{}, err
	}
	prof, err := profile.Read(ctx, tx, state.Profile)
	if err != nil {
		return Result{}, err
	}
	ref, err := profile.ReadReference(ctx, tx, state.Profile)
	if err != nil {
		return Result{}, err
	}
	events, err := ReadMovieReleaseEvents(ctx, tx, state.TitleID)
	if err != nil {
		return Result{}, err
	}
	blocked, err := readActiveBlocklist(ctx, tx, state.TitleID)
	if err != nil {
		return Result{}, err
	}
	originals, err := ReadSlotOriginals(ctx, tx, state.SlotID)
	if err != nil {
		return Result{}, err
	}
	originalByID := make(map[string]OriginalFacts, len(originals))
	for _, original := range originals {
		originalByID[original.AcquisitionID] = original
	}
	result := Result{TitleID: state.TitleID, SlotID: state.SlotID, Kind: "release"}
	positions, cutoff := profileIndex(prof)
	now := e.now().UTC()
	candidates := make([]Candidate, 0, len(req.Releases))
	traces := make([]Trace, 0, len(req.Releases)*7)
	var ordinal int64
	for _, release := range req.Releases {
		candidate, candidateTraces, parseErr := e.evaluateRelease(ctx, release, state, prof, positions, cutoff, blocked, events, originalByID, req.MinimumAvailabilityDays, now, &ordinal)
		if parseErr != nil {
			return Result{}, parseErr
		}
		candidates = append(candidates, candidate)
		traces = append(traces, candidateTraces...)
	}
	result.Candidates = candidates
	result.Traces = traces
	rankAccepted(candidates, prof)
	result.Outcome = passOutcome(candidates)
	result.PassID, err = insertPass(ctx, tx, state, "release", ref.Revision, passDigest(req.Releases), len(req.Releases), now.Unix())
	if err != nil {
		return Result{}, err
	}
	if err := insertCandidates(ctx, tx, result.PassID, candidates); err != nil {
		return Result{}, err
	}
	if err := insertReleaseTraces(ctx, tx, result.PassID, traces, now.Unix()); err != nil {
		return Result{}, err
	}
	return result, nil
}

func readOneState(ctx context.Context, tx *sql.Tx, titleID int64) (MovieState, error) {
	states, err := ReadMovieStates(ctx, tx, []int64{titleID})
	if err != nil {
		return MovieState{}, err
	}
	if len(states) != 1 {
		return MovieState{}, fmt.Errorf("decision: movie %d not found", titleID)
	}
	return states[0], nil
}

func (e *Engine) evaluateRelease(ctx context.Context, release Release, state MovieState, prof profile.Profile, positions map[string]int, cutoff int, blocked map[string]bool, events []ReleaseEvent, originals map[string]OriginalFacts, minimumDays int64, now time.Time, ordinal *int64) (Candidate, []Trace, error) {
	candidate := Candidate{Release: release}
	var traces []Trace
	add := func(spec string, outcome Outcome, code, detail string) {
		(*ordinal)++
		traces = append(traces, Trace{Ordinal: *ordinal, Subject: release.Ref, SpecType: spec, Outcome: outcome, Code: code, Detail: detail})
	}
	parsed, err := e.parser.ParseTitle(ctx, release.Title, parse.KindMovie)
	if err != nil || parsed.Movie == nil {
		candidate.Outcome = OutcomeReview
		candidate.DecisionType = SpecAllowed
		candidate.DecisionCode = "release_parse_failed"
		add(SpecAllowed, TraceReview, candidate.DecisionCode, detailJSON(map[string]string{"reason": "release title did not parse"}))
		add(SpecBlocklist, TraceAccept, "not_blocklisted", detailJSON(map[string]string{}))
		add(SpecAlreadyHave, TraceAccept, "no_matching_file", detailJSON(map[string]string{}))
		add(SpecCutoff, TraceReview, "cutoff_unknown", detailJSON(map[string]string{"reason": "release title did not parse"}))
		availOutcome, availCode, availDetail := availabilityTrace(events, minimumDays, now)
		add(SpecMinimumAvailability, availOutcome, availCode, availDetail)
		sizeOutcome, sizeCode, sizeDetail := sizeTrace(release.SizeBytes, prof)
		add(SpecSize, sizeOutcome, sizeCode, sizeDetail)
		return candidate, traces, nil
	}
	q := parsed.Movie.Quality
	candidate.QualityIndex = positions[profileQualityCode(q.Code)]
	allowed := candidate.QualityIndex > 0 && prof.Items[candidate.QualityIndex-1].Allowed
	switch {
	case candidate.QualityIndex == 0:
		candidate.Outcome = OutcomeRejected
		candidate.DecisionType = SpecAllowed
		candidate.DecisionCode = "quality_not_in_profile"
		add(SpecAllowed, TraceReject, candidate.DecisionCode, detailJSON(map[string]string{"quality": q.Code}))
	case !allowed:
		candidate.Outcome = OutcomeRejected
		candidate.DecisionType = SpecAllowed
		candidate.DecisionCode = "quality_not_allowed"
		add(SpecAllowed, TraceReject, candidate.DecisionCode, detailJSON(map[string]string{"quality": q.Code}))
	default:
		add(SpecAllowed, TraceAccept, "quality_allowed", detailJSON(map[string]string{"quality": q.Code}))
	}
	if candidate.Outcome == "" {
		candidate.Outcome = OutcomeAccepted
		candidate.DecisionType = SpecAllowed
		candidate.DecisionCode = "accepted"
	}

	if blocked[release.Ref] {
		candidate.Outcome = OutcomeRejected
		candidate.DecisionType = SpecBlocklist
		candidate.DecisionCode = "blocklisted"
		candidate.Blocklisted = true
		add(SpecBlocklist, TraceReject, candidate.DecisionCode, detailJSON(map[string]string{}))
	} else {
		add(SpecBlocklist, TraceAccept, "not_blocklisted", detailJSON(map[string]string{}))
	}

	bestFile := -1
	for _, f := range state.FileFacts {
		if f.Quality == "" {
			continue
		}
		if pos := positions[profileQualityCode(f.Quality)]; pos > bestFile {
			bestFile = pos
		}
	}
	// Same-release loop guard: a release already acquired for this slot keeps
	// its retained original identity across renames and restarts, so it can
	// never reappear as a new automatic improvement. Only an explicit
	// authorized redownload lifts this one guard; every other spec still ran.
	acquisitionID := AcquisitionIDFor(state.SlotID, release.Ref)
	retained, sameRelease := originals[acquisitionID]
	switch {
	case sameRelease && !release.AuthorizedRedownload:
		candidate.AlreadyHave = true
		candidate.Outcome = OutcomeRejected
		candidate.DecisionType = SpecAlreadyHave
		candidate.DecisionCode = "same_release_already_acquired"
		add(SpecAlreadyHave, TraceReject, candidate.DecisionCode, detailJSON(map[string]string{"acquisitionId": acquisitionID, "evidenceDigest": retained.EvidenceDigest}))
	case candidate.QualityIndex > 0 && bestFile >= candidate.QualityIndex:
		candidate.AlreadyHave = true
		candidate.Outcome = OutcomeRejected
		candidate.DecisionType = SpecAlreadyHave
		candidate.DecisionCode = "already_have"
		add(SpecAlreadyHave, TraceReject, candidate.DecisionCode, detailJSON(map[string]int{"file_quality_index": bestFile}))
	case sameRelease:
		add(SpecAlreadyHave, TraceAccept, "same_release_redownload_authorized", detailJSON(map[string]string{"acquisitionId": acquisitionID, "evidenceDigest": retained.EvidenceDigest}))
	default:
		add(SpecAlreadyHave, TraceAccept, "not_already_have", detailJSON(map[string]string{}))
	}
	if cutoff > 0 && bestFile >= cutoff {
		if !candidate.AlreadyHave {
			candidate.Outcome = OutcomeRejected
			candidate.DecisionType = SpecCutoff
			candidate.DecisionCode = "cutoff_met"
		}
		add(SpecCutoff, TraceReject, "cutoff_met", detailJSON(map[string]int{"cutoff_index": cutoff}))
	} else {
		add(SpecCutoff, TraceAccept, "cutoff_not_met", detailJSON(map[string]string{}))
	}

	availOutcome, availCode, availDetail := availabilityTrace(events, minimumDays, now)
	if availOutcome == TraceReview && candidate.Outcome == OutcomeAccepted {
		candidate.Outcome = OutcomeReview
		candidate.DecisionType = SpecMinimumAvailability
		candidate.DecisionCode = availCode
	}
	if availOutcome == TraceReject {
		candidate.Outcome = OutcomeRejected
		candidate.DecisionType = SpecMinimumAvailability
		candidate.DecisionCode = availCode
	}
	add(SpecMinimumAvailability, availOutcome, availCode, availDetail)

	sizeOutcome, sizeCode, sizeDetail := sizeTrace(release.SizeBytes, prof)
	if sizeOutcome == TraceReject {
		candidate.Outcome = OutcomeRejected
		candidate.DecisionType = SpecSize
		candidate.DecisionCode = sizeCode
	}
	add(SpecSize, sizeOutcome, sizeCode, sizeDetail)
	return candidate, traces, nil
}

func profileQualityCode(code string) string {
	if rest, ok := strings.CutPrefix(code, "webdl-"); ok {
		return "web-dl-" + rest
	}
	if rest, ok := strings.CutPrefix(code, "webrip-"); ok {
		return "web-rip-" + rest
	}
	return code
}

func profileIndex(prof profile.Profile) (map[string]int, int) {
	positions := make(map[string]int, len(prof.Items))
	var cutoff int
	for _, item := range prof.Items {
		positions[item.Quality] = int(item.Position)
		if item.Quality == prof.Cutoff {
			cutoff = int(item.Position)
		}
	}
	return positions, cutoff
}

func passOutcome(candidates []Candidate) Outcome {
	if len(candidates) == 0 {
		// No candidate was observed, so the pass cannot assert acceptance; it
		// records review rather than replacing the prior why with an empty pass.
		return OutcomeReview
	}
	outcome := OutcomeAccepted
	for _, c := range candidates {
		if c.Outcome == OutcomeRejected {
			return OutcomeRejected
		}
		if c.Outcome == OutcomeReview {
			outcome = OutcomeReview
		}
	}
	return outcome
}

// Rank returns a copy of candidates with the accepted ones ranked in the
// recorded order. It persists nothing; Decide uses the same comparator.
func (e *Engine) Rank(candidates []Candidate, prof profile.Profile) []Candidate {
	out := append([]Candidate(nil), candidates...)
	rankAccepted(out, prof)
	return out
}

func acceptedCandidates(candidates []Candidate) []Candidate {
	out := make([]Candidate, 0, len(candidates))
	for _, c := range candidates {
		if c.Outcome == OutcomeAccepted {
			out = append(out, c)
		}
	}
	return out
}

// rankAccepted orders accepted candidates by quality index, protocol, indexer
// priority, seeders, peers, age and size closeness, with release_ref as the
// final deterministic tie-break. The rank is written back into candidates.
func rankAccepted(candidates []Candidate, prof profile.Profile) {
	accepted := acceptedCandidates(candidates)
	mid := sizeMidpoint(prof)
	sort.SliceStable(accepted, func(i, j int) bool {
		a, b := accepted[i], accepted[j]
		if a.QualityIndex != b.QualityIndex {
			return a.QualityIndex > b.QualityIndex
		}
		if protocolRank(a.Release.Protocol) != protocolRank(b.Release.Protocol) {
			return protocolRank(a.Release.Protocol) < protocolRank(b.Release.Protocol)
		}
		if a.Release.IndexerPriority != b.Release.IndexerPriority {
			return a.Release.IndexerPriority < b.Release.IndexerPriority
		}
		if a.Release.Seeders != b.Release.Seeders {
			return a.Release.Seeders > b.Release.Seeders
		}
		if a.Release.Peers != b.Release.Peers {
			return a.Release.Peers > b.Release.Peers
		}
		if a.Release.AgeDays != b.Release.AgeDays {
			return a.Release.AgeDays < b.Release.AgeDays
		}
		if distance(a.Release.SizeBytes, mid) != distance(b.Release.SizeBytes, mid) {
			return distance(a.Release.SizeBytes, mid) < distance(b.Release.SizeBytes, mid)
		}
		return a.Release.Ref < b.Release.Ref
	})
	ranks := make(map[string]int64, len(accepted))
	for i := range accepted {
		ranks[accepted[i].Release.Ref] = int64(i + 1)
	}
	for i := range candidates {
		if candidates[i].Outcome != OutcomeAccepted {
			continue
		}
		rank := ranks[candidates[i].Release.Ref]
		candidates[i].Rank = &rank
	}
}

func protocolRank(protocol string) int {
	switch protocol {
	case "usenet":
		return 0
	case "torrent":
		return 1
	default:
		return 2
	}
}

func distance(a, b int64) int64 {
	if a > b {
		return a - b
	}
	return b - a
}

func sizeMidpoint(prof profile.Profile) int64 {
	if prof.SizeMaxMiB != nil {
		return (prof.SizeMinMiB + *prof.SizeMaxMiB) / 2 * 1024 * 1024
	}
	return prof.SizeMinMiB * 1024 * 1024
}

func sizeTrace(size int64, prof profile.Profile) (Outcome, string, string) {
	if size <= 0 {
		return TraceReview, "size_unknown", detailJSON(map[string]int64{"size": 0})
	}
	minBytes := prof.SizeMinMiB * 1024 * 1024
	if size < minBytes {
		return TraceReject, "size_below_min", detailJSON(map[string]int64{"size": size})
	}
	if prof.SizeMaxMiB != nil {
		maxBytes := *prof.SizeMaxMiB * 1024 * 1024
		if size > maxBytes {
			return TraceReject, "size_above_max", detailJSON(map[string]int64{"size": size})
		}
	}
	return TraceAccept, "size_in_bounds", detailJSON(map[string]int64{"size": size})
}

func availabilityTrace(events []ReleaseEvent, minimumDays int64, now time.Time) (Outcome, string, string) {
	if len(events) == 0 {
		return TraceReview, "minimum_availability_unknown", detailJSON(map[string]any{"events": 0, "reason": "no_events"})
	}
	var latest time.Time
	found := false
	incomplete := false
	for _, event := range events {
		if event.Conflict {
			return TraceReview, "minimum_availability_conflict", detailJSON(map[string]any{"events": len(events), "reason": "conflict_fact"})
		}
		moment, ok := event.Time()
		if !ok {
			incomplete = true
			continue
		}
		if !found || moment.After(latest) {
			latest = moment
			found = true
		}
	}
	if incomplete {
		return TraceReview, "minimum_availability_unknown", detailJSON(map[string]any{"events": len(events), "reason": "unknown_event"})
	}
	if !found {
		return TraceReview, "minimum_availability_unknown", detailJSON(map[string]any{"events": len(events), "reason": "no_known_event"})
	}
	ready := latest.AddDate(0, 0, int(minimumDays))
	if now.Before(ready) {
		return TraceReject, "minimum_availability_unmet", detailJSON(map[string]int64{"available_at": ready.Unix()})
	}
	return TraceAccept, "minimum_availability_met", detailJSON(map[string]int64{"available_at": ready.Unix()})
}

// detailJSON builds one trace detail from typed values, so a stored name or
// number is escaped rather than pasted into hand-written JSON.
func detailJSON(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		return "{}"
	}
	return string(data)
}

func passDigest(releases []Release) string {
	h := sha256.New()
	for _, r := range releases {
		_, _ = fmt.Fprintf(h, "%s\x00%s\x00%s\x00%d\x00%d\x00%d\x00%d\x00%d\x00%t\x00",
			r.Ref, r.Title, r.Protocol, r.IndexerPriority, r.Seeders, r.Peers, r.AgeDays, r.SizeBytes, r.AuthorizedRedownload)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// EvaluateFile evaluates one stored file against the same profile and persists
// the file pass, evaluation row and ordered traces in tx.
func (e *Engine) EvaluateFile(ctx context.Context, tx *sql.Tx, req FileRequest) (FileResult, error) {
	if req.TitleID < 1 || req.FileID < 1 {
		return FileResult{}, errors.New("decision: file evaluation needs a title and file")
	}
	state, err := readOneState(ctx, tx, req.TitleID)
	if err != nil {
		return FileResult{}, err
	}
	prof, err := profile.Read(ctx, tx, state.Profile)
	if err != nil {
		return FileResult{}, err
	}
	ref, err := profile.ReadReference(ctx, tx, state.Profile)
	if err != nil {
		return FileResult{}, err
	}
	facts, err := ReadFileFacts(ctx, tx, state.SlotID)
	if err != nil {
		return FileResult{}, err
	}
	var file *FileFacts
	for i := range facts {
		if facts[i].FileID == req.FileID {
			file = &facts[i]
			break
		}
	}
	if file == nil {
		return FileResult{}, fmt.Errorf("decision: file %d is not in slot %d", req.FileID, state.SlotID)
	}
	positions, _ := profileIndex(prof)
	result := FileResult{TitleID: state.TitleID, SlotID: state.SlotID, FileID: req.FileID}
	outcome := TraceAccept
	code := "file_quality_allowed"
	position := positions[profileQualityCode(file.Quality)]
	switch {
	case file.Quality == "":
		outcome, code = TraceReview, "file_quality_unknown"
	case position == 0:
		outcome, code = TraceReject, "file_quality_not_in_profile"
	case !prof.Items[position-1].Allowed:
		outcome, code = TraceReject, "file_quality_not_allowed"
	}
	now := e.now().UTC().Unix()
	result.Outcome = outcome
	result.Code = code
	result.Traces = []Trace{{Ordinal: 1, Subject: strconv.FormatInt(req.FileID, 10), SpecType: SpecFile, Outcome: outcome, Code: code, Detail: detailJSON(map[string]string{"quality": file.Quality})}}
	result.PassID, err = insertPass(ctx, tx, state, "file", ref.Revision, fileDigest(*file), 0, now)
	if err != nil {
		return FileResult{}, err
	}
	evaluationID, err := insertFileEvaluation(ctx, tx, result.PassID, state, *file, outcome, code, now)
	if err != nil {
		return FileResult{}, err
	}
	if err := insertFileTraces(ctx, tx, result.PassID, evaluationID, result.Traces, now); err != nil {
		return FileResult{}, err
	}
	return result, nil
}

func fileDigest(f FileFacts) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%d\x00%d\x00%s\x00%s\x00%s\x00", f.FileID, f.SizeBytes, f.Quality, f.Edition, f.ReleaseGroup)
	return hex.EncodeToString(h.Sum(nil))
}

// MarshalRankInput is the persisted decision-local release input.
func MarshalRankInput(release Release) string {
	b, _ := json.Marshal(struct {
		Protocol        string `json:"protocol"`
		IndexerPriority int    `json:"indexerPriority"`
		Seeders         int64  `json:"seeders"`
		Peers           int64  `json:"peers"`
		AgeDays         int64  `json:"ageDays"`
		SizeBytes       int64  `json:"sizeBytes"`
	}{release.Protocol, release.IndexerPriority, release.Seeders, release.Peers, release.AgeDays, release.SizeBytes})
	return string(b)
}
