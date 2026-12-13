// Package identify decides whether one completed download member may import.
// It aggregates the durable source, member, observation, material and
// target/fence evidence, evaluates the material through the production
// decision engine and never derives canonical identity from a file name.
package identify

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/client"
	"github.com/ViktorsBaikers/Boxset/internal/decision"
	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/metadata"
	"github.com/ViktorsBaikers/Boxset/internal/naming"
	"github.com/ViktorsBaikers/Boxset/internal/parse"
	"github.com/ViktorsBaikers/Boxset/internal/queue"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// Outcome is the one identity decision for a completed member.
const (
	OutcomeAccepted = "accepted"
	OutcomeReview   = "review"
	OutcomeNonMedia = "non_media"
)

// Stable reason codes the review surface renders as words.
const (
	CodeUniqueContext    = "unique_context"
	CodeOrphan           = "orphan_file"
	CodeWrongClient      = "wrong_client_observation"
	CodeMultipleFeatures = "multiple_features"
	CodeConflict         = "identity_conflict"
	CodeOrdinalAmbiguous = "ordinal_ambiguous"
	CodeTechnicalUnknown = "technical_unknown"
	CodeProbeUnadmitted  = "probe_admission_missing"
	CodeProbeFailed      = "probe_failed"
	CodeTargetStale      = "target_stale"
	CodeFenceConflict    = "fence_conflict"
	CodeNotMedia         = "not_media"
	CodeFileQuality      = "file_quality_not_allowed"
)

// Input is the complete accepted evidence one completed member carries. The
// identity fields are durable selected-work facts, never a parsed file name.
type Input struct {
	SelectedWorkID        int64
	SelectionRevision     int64
	TitleID               int64
	SlotID                int64
	Ordinal               int64
	MemberCount           int
	ClientID              string
	ObservationClientID   string
	ObservationID         int64
	CompletedObservations int
	MaterialCount         int
	ReleaseName           string
	Filename              string
	ContentPath           string
	SizeBytes             int64
	ExecutionID           int64
	MaterialFileID        int64
	TargetSetID           int64
	TargetSetRevision     int64
	CurrentTargetSetID    int64
	CurrentTargetRevision int64
	FenceSetID            int64
	FenceSetRevision      int64
	CurrentFenceSetID     int64
	CurrentFenceRevision  int64
}

// TechnicalFacts are the material fields the release name or an admitted
// inspection produced. Provenance names the actual source of every value; an
// unknown field stays empty.
type TechnicalFacts struct {
	Quality      string
	Edition      string
	ReleaseGroup string
	Provenance   map[string]string
}

// ProbeResult is one bounded inspection attempt. Admitted reports whether the
// exact packaged admission and the executable's build bytes were proven; an
// unadmitted or failed attempt carries no technical value.
type ProbeResult struct {
	Admitted bool
	Reason   string
	Facts    TechnicalFacts
	Fields   TechnicalFields
}

// Binding is the immutable accepted evidence a placement carries. It names no
// file name and no parsed title.
type Binding struct {
	SelectedWorkID    int64
	SelectionRevision int64
	TitleID           int64
	SlotID            int64
	Ordinal           int64
	ObservationID     int64
	ExecutionID       int64
	EvidenceSHA256    string
}

// Result is one identify decision with the actual decision-engine evaluation
// when the material was evaluated.
type Result struct {
	Outcome    string
	Code       string
	Reason     string
	Facts      TechnicalFacts
	Binding    Binding
	Evaluation *decision.FileResult
}

// Identifier decides one member. Its parser and engine are fixed at
// construction; no method invents identity from a name.
type Identifier struct {
	Parser *parse.Parser
	Engine *decision.Engine
}

// NewIdentifier builds the identifier over the production parser and engine.
func NewIdentifier(parser *parse.Parser, engine *decision.Engine) *Identifier {
	return &Identifier{Parser: parser, Engine: engine}
}

// Assess classifies one member from its durable evidence and the release facts.
// A missing technical field requests the bounded probe; an unadmitted probe
// keeps the field unknown and the member reviewable.
func (i *Identifier) Assess(ctx context.Context, in Input, probe ProbeResult) Result {
	result := Result{
		Facts: TechnicalFacts{Provenance: map[string]string{}},
		Binding: Binding{
			SelectedWorkID: in.SelectedWorkID, SelectionRevision: in.SelectionRevision,
			TitleID: in.TitleID, SlotID: in.SlotID, Ordinal: in.Ordinal,
			ObservationID: in.ObservationID, ExecutionID: in.ExecutionID,
		},
	}
	result.Binding.EvidenceSHA256 = evidenceDigest(in)
	base := materialName(in)
	if base == "" {
		return review(result, CodeConflict, "the completed item carries no media name")
	}
	if code, ok := nonMediaReason(base); ok {
		return nonMedia(result, code, base)
	}
	facts, err := i.facts(ctx, in, base)
	if err != nil {
		return review(result, CodeTechnicalUnknown, "the media facts could not be parsed")
	}
	result.Facts = facts
	if probe.Admitted {
		recordProbeProvenance(result.Facts.Provenance, probe.Fields)
	}
	switch {
	case in.SelectedWorkID <= 0 || in.MemberCount == 0:
		return review(result, CodeOrphan, "no selected member owns this completed file")
	case in.ClientID != "" && in.ObservationClientID != "" && in.ClientID != in.ObservationClientID:
		return review(result, CodeWrongClient, "the completing client is not the selected work's client")
	case in.MemberCount > 1:
		return review(result, CodeMultipleFeatures, "the selected work names more than one feature")
	case in.MaterialCount > 1:
		return review(result, CodeMultipleFeatures, "the download holds more than one main feature")
	case in.CompletedObservations > 1:
		return review(result, CodeMultipleFeatures, "more than one completed feature is observed for this item")
	case in.SlotID <= 0 || in.TitleID <= 0:
		return review(result, CodeConflict, "the selected member has no canonical slot")
	case staleTarget(in):
		return review(result, CodeTargetStale, "the selected target changed after the work was accepted")
	case staleFence(in):
		return review(result, CodeFenceConflict, "another accepted effect owns the selected fence")
	case leadingOrdinal(base) && !ordinalHasMovieContext(in, base):
		return review(result, CodeOrdinalAmbiguous, "the leading ordinal does not resolve to the tracked movie")
	}
	if result.Facts.Quality == "" {
		if probe.Admitted {
			return review(result, CodeProbeFailed, "the admitted inspection recovered no quality")
		}
		if probe.Reason != "" {
			return review(result, probe.Reason, "technical fields stay unknown without an admitted inspection")
		}
		return review(result, CodeTechnicalUnknown, "the file name and release carry no technical fields")
	}
	result.Outcome = OutcomeAccepted
	result.Code = CodeUniqueContext
	return result
}

// Evaluate persists the material decision through the production engine and
// folds its outcome into the identify result. The caller supplies the stored
// material file.
func (i *Identifier) Evaluate(ctx context.Context, tx *sql.Tx, in Input, result Result) (Result, error) {
	if i.Engine == nil {
		return result, errors.New("identify: decision engine is required")
	}
	if result.Outcome != OutcomeAccepted || in.TitleID <= 0 || in.MaterialFileID <= 0 {
		return result, nil
	}
	evaluation, err := i.Engine.EvaluateFile(ctx, tx, decision.FileRequest{TitleID: in.TitleID, FileID: in.MaterialFileID})
	if err != nil {
		return result, err
	}
	result.Evaluation = &evaluation
	switch evaluation.Outcome {
	case decision.TraceAccept:
		return result, nil
	case decision.TraceReview:
		result.Outcome = OutcomeReview
		if evaluation.Code == "file_quality_unknown" {
			result.Code, result.Reason = CodeTechnicalUnknown, "the material quality is unknown"
		} else {
			result.Code, result.Reason = evaluation.Code, "the material needs review"
		}
	case decision.TraceReject:
		result.Outcome = OutcomeReview
		result.Code, result.Reason = CodeFileQuality, "the material quality is not allowed by the profile"
	default:
		result.Outcome = OutcomeReview
		result.Code, result.Reason = CodeConflict, "the decision engine returned no file outcome"
	}
	return result, nil
}

// facts parses the release name first because it is the acquisition's own
// source fact; the file name is a fallback and never supplies identity.
func (i *Identifier) facts(ctx context.Context, in Input, base string) (TechnicalFacts, error) {
	out := TechnicalFacts{Provenance: map[string]string{}}
	source := in.ReleaseName
	if source == "" {
		source = base
	}
	if i.Parser != nil {
		if parsed, err := i.Parser.ParseTitle(ctx, source, parse.KindMovie); err == nil && parsed.Movie != nil {
			if quality := usableQuality(parsed.Movie.Quality); quality != "" {
				out.Quality = quality
				out.Provenance["quality"] = "release_name"
			}
			out.Edition = parsed.Movie.Edition
			out.ReleaseGroup = parsed.Movie.ReleaseGroup
			if out.Edition != "" {
				out.Provenance["edition"] = "release_name"
			}
			if out.ReleaseGroup != "" {
				out.Provenance["releaseGroup"] = "release_name"
			}
			return out, nil
		}
		if quality := usableQuality(mustQuality(i.Parser.ParseQuality(ctx, source, parse.KindMovie))); quality != "" {
			out.Quality = quality
			out.Provenance["quality"] = "release_name"
		}
	}
	if out.Quality == "" && base != source && i.Parser != nil {
		if quality := usableQuality(mustQuality(i.Parser.ParseQuality(ctx, base, parse.KindMovie))); quality != "" {
			out.Quality = quality
			out.Provenance["quality"] = "file_name"
		}
	}
	return out, nil
}

// recordProbeProvenance names the admitted inspection as the source of the
// container and codec facts. It never supplies identity or spoken language.
func recordProbeProvenance(provenance map[string]string, fields TechnicalFields) {
	if fields.Container != "" {
		provenance["container"] = "probe"
	}
	if fields.Codec != "" {
		provenance["codec"] = "probe"
	}
	if fields.Width > 0 && fields.Height > 0 {
		provenance["resolution"] = "probe"
	}
	if fields.Duration != "" {
		provenance["duration"] = "probe"
	}
}

// usableQuality rejects the parser's unknown placeholder and a quality whose
// only evidence is the file extension: neither is a recovered technical field.
func usableQuality(quality parse.Quality) string {
	if quality.Code == "" || quality.Code == "unknown" {
		return ""
	}
	if quality.SourceDetection == "extension" && quality.ResolutionDetection == "extension" {
		return ""
	}
	return quality.Code
}

func mustQuality(quality parse.Quality, err error) parse.Quality {
	if err != nil {
		return parse.Quality{}
	}
	return quality
}

// nonMediaReason classifies sample, trailer, extra and non-video files before
// any identity work. The words are matched in the base name only.
func nonMediaReason(base string) (string, bool) {
	lower := strings.ToLower(base)
	ext := strings.ToLower(path.Ext(lower))
	switch ext {
	case ".mp4", ".mkv", ".avi", ".mov", ".m4v", ".webm", ".ts", ".m2ts", ".mpg", ".mpeg", ".wmv", ".flv":
	default:
		return CodeNotMedia, true
	}
	stem := strings.TrimSuffix(lower, ext)
	for _, marker := range []string{"sample", "trailer", "featurette", "extras", "behind.the.scenes", "behind_the_scenes"} {
		if strings.Contains(stem, marker) {
			return marker, true
		}
	}
	return "", false
}

func materialName(in Input) string {
	name := in.Filename
	if name == "" {
		name = path.Base(strings.ReplaceAll(in.ContentPath, "\\", "/"))
	}
	if name == "." || name == "/" {
		return ""
	}
	return path.Base(name)
}

// leadingOrdinal reports a leading 1-3 digit ordinal followed by a separator.
func leadingOrdinal(base string) bool {
	digits := 0
	for digits < len(base) && base[digits] >= '0' && base[digits] <= '9' {
		digits++
	}
	if digits == 0 || digits > 3 || digits == len(base) {
		return false
	}
	switch base[digits] {
	case '.', ' ', '-', '_':
		return true
	}
	return false
}

// ordinalHasMovieContext keeps the ordinal when the tracked movie's own year
// and title still appear in the name; an ordinal alone is never stripped.
func ordinalHasMovieContext(in Input, base string) bool {
	if in.ReleaseName != "" && strings.Contains(strings.ToLower(in.ReleaseName), strings.ToLower(strings.TrimPrefix(strings.TrimSuffix(base, path.Ext(base)), ordinalPrefix(base)))) {
		return true
	}
	// A parsed movie year is sufficient context: the movie parser already
	// refused to treat the ordinal as an episode number.
	if in.ReleaseName != "" {
		trimmed := strings.TrimLeft(base, "0123456789.-_ ")
		return trimmed != "" && strings.Contains(strings.ToLower(in.ReleaseName), strings.ToLower(strings.TrimSuffix(trimmed, path.Ext(trimmed))))
	}
	return false
}

func ordinalPrefix(base string) string {
	i := 0
	for i < len(base) && base[i] >= '0' && base[i] <= '9' {
		i++
	}
	for i < len(base) && (base[i] == '.' || base[i] == '-' || base[i] == '_' || base[i] == ' ') {
		i++
	}
	return base[:i]
}

func staleTarget(in Input) bool {
	if in.TargetSetID == 0 && in.CurrentTargetSetID == 0 {
		return false
	}
	return in.TargetSetID != in.CurrentTargetSetID || in.TargetSetRevision != in.CurrentTargetRevision
}

func staleFence(in Input) bool {
	if in.FenceSetID == 0 && in.CurrentFenceSetID == 0 {
		return false
	}
	return in.FenceSetID != in.CurrentFenceSetID || in.FenceSetRevision != in.CurrentFenceRevision
}

func review(result Result, code, reason string) Result {
	result.Outcome = OutcomeReview
	result.Code = code
	result.Reason = reason
	return result
}

func nonMedia(result Result, code, base string) Result {
	result.Outcome = OutcomeNonMedia
	result.Code = code
	result.Reason = "this file is not a main feature"
	return result
}

func evidenceDigest(in Input) string {
	h := sha256.New()
	for _, value := range []string{
		strconv.FormatInt(in.SelectedWorkID, 10), strconv.FormatInt(in.SelectionRevision, 10),
		strconv.FormatInt(in.TitleID, 10), strconv.FormatInt(in.SlotID, 10), strconv.FormatInt(in.Ordinal, 10),
		strconv.Itoa(in.MemberCount), in.ClientID, in.ObservationClientID, strconv.FormatInt(in.ObservationID, 10),
		strconv.Itoa(in.CompletedObservations), strconv.Itoa(in.MaterialCount), in.ReleaseName, in.Filename,
		in.ContentPath, strconv.FormatInt(in.SizeBytes, 10), strconv.FormatInt(in.ExecutionID, 10),
		strconv.FormatInt(in.TargetSetID, 10), strconv.FormatInt(in.TargetSetRevision, 10),
		strconv.FormatInt(in.CurrentTargetSetID, 10), strconv.FormatInt(in.CurrentTargetRevision, 10),
		strconv.FormatInt(in.FenceSetID, 10), strconv.FormatInt(in.FenceSetRevision, 10),
		strconv.FormatInt(in.CurrentFenceSetID, 10), strconv.FormatInt(in.CurrentFenceRevision, 10),
	} {
		_, _ = fmt.Fprintf(h, "%s\x00", value)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// BasicResult is the pre-enhancement import observation: the file name alone,
// with no acquisition context and no inspection.
type BasicResult struct {
	Outcome      string
	Code         string
	Title        string
	Year         int
	Quality      string
	Edition      string
	ReleaseGroup string
}

// Basic is the original basic import path the AC-024 baseline records before
// contextual identification and admitted inspection are enabled. It never
// reads acquisition context and never probes.
func (i *Identifier) Basic(ctx context.Context, filename string) BasicResult {
	base := path.Base(filename)
	if code, ok := nonMediaReason(base); ok {
		return BasicResult{Outcome: OutcomeNonMedia, Code: code}
	}
	if i.Parser == nil {
		return BasicResult{Outcome: OutcomeReview, Code: "filename_unrecognized"}
	}
	parsed, err := i.Parser.ParseTitle(ctx, base, parse.KindMovie)
	if err != nil || parsed.Movie == nil || len(parsed.Movie.MovieTitles) == 0 || parsed.Movie.Year == 0 {
		return BasicResult{Outcome: OutcomeReview, Code: "filename_unrecognized"}
	}
	return BasicResult{
		Outcome: OutcomeAccepted, Code: "basic_title_parsed",
		Title: parsed.Movie.MovieTitles[0], Year: parsed.Movie.Year,
		Quality: parsed.Movie.Quality.Code, Edition: parsed.Movie.Edition,
		ReleaseGroup: parsed.Movie.ReleaseGroup,
	}
}

// LocateFunc reads one completed client item's current content path through
// the configured driver. The importer never treats the persisted display name
// as a path.
type LocateFunc func(context.Context, string, string) (client.SelectedMember, error)

// Importer starts the import of every completed member the queue marked
// pending. It records Importing before the first physical effect and then
// places the same accepted binding.
type Importer struct {
	DB         *store.DB
	Identifier *Identifier
	Library    *library.Library
	Roots      *fileplace.Registry
	Placer     *fileplace.Placer
	Locate     LocateFunc
	Prober     Prober
	Now        func() time.Time
}

// ImportReport counts one client's bounded pass.
type ImportReport struct {
	Started int
	Placed  int
	Blocked int
}

// StartClient starts the import of the client's pending completed items. One
// member refusing never stops its siblings.
func (im *Importer) StartClient(ctx context.Context, clientID string) (ImportReport, error) {
	if im.DB == nil || im.Identifier == nil {
		return ImportReport{}, errors.New("identify: importer is not composed")
	}
	var items []pendingImport
	if err := im.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, client_id, selected_work_id, item_id
			FROM download_item WHERE client_id = ? AND state = 'import_pending'
			AND selected_work_id IS NOT NULL ORDER BY id LIMIT 100`, clientID)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var item pendingImport
			if err := rows.Scan(&item.ID, &item.ClientID, &item.WorkID, &item.ItemID); err != nil {
				return err
			}
			items = append(items, item)
		}
		return rows.Err()
	}); err != nil {
		return ImportReport{}, err
	}
	var report ImportReport
	for _, item := range items {
		outcome := im.startItem(ctx, item)
		switch outcome {
		case queue.OutcomeImporting:
			report.Started++
		case queue.OutcomeImported:
			report.Started++
			report.Placed++
		default:
			report.Blocked++
		}
	}
	return report, nil
}

type pendingImport struct {
	ID       int64
	ClientID string
	WorkID   int64
	ItemID   string
}

type importEvidence struct {
	Input      Input
	Content    string
	FileID     int64
	Operation  int64
	WorkRev    int64
	MemberSlot int64
}

// startItem resolves one member, records Importing and places the accepted
// binding. A review or non-media decision records the member's blocked
// outcome with its own reason and opens no physical path.
func (im *Importer) startItem(ctx context.Context, item pendingImport) string {
	evidence, err := im.evidence(ctx, item)
	if err != nil {
		im.block(ctx, item, evidence.MemberSlot, codeForError(err))
		return queue.OutcomeBlocked
	}
	if im.Locate == nil || im.Placer == nil {
		im.block(ctx, item, evidence.MemberSlot, "client_locate_unavailable")
		return queue.OutcomeBlocked
	}
	member, err := im.Locate(ctx, item.ClientID, item.ItemID)
	if err != nil || member.State != client.ItemCompleted || member.ContentPath == "" {
		im.block(ctx, item, evidence.MemberSlot, "client_item_not_completed")
		return queue.OutcomeBlocked
	}
	rootAbsolute, relative, rootRevision, err := im.sourcePath(member.ContentPath)
	if err != nil {
		im.block(ctx, item, evidence.MemberSlot, codeForError(err))
		return queue.OutcomeBlocked
	}
	entries, complete, isDir := enumerateRooted(rootAbsolute, relative)
	currentRevision := rootRevision
	if rootID, hasRoot := im.Roots.Default(); hasRoot {
		if _, revision, ok := im.Roots.Lookup(rootID); ok {
			currentRevision = revision
		}
	}
	verdict := client.AssessReadiness(client.ReadinessInput{
		ItemRef: member.ItemRef, State: member.State, Reason: member.Reason,
		ContentPath: member.ContentPath, RootRevision: currentRevision,
		ExpectedRootRevision: rootRevision, ManifestComplete: complete, Entries: entries,
	})
	if verdict.Readiness != client.ReadinessReady {
		im.block(ctx, item, evidence.MemberSlot, verdict.Code)
		return queue.OutcomeBlocked
	}
	effective := relative
	effectiveContent := member.ContentPath
	if isDir {
		effective = path.Join(relative, verdict.Members[0])
		effectiveContent = filepath.Join(rootAbsolute, filepath.FromSlash(effective))
	}
	evidence.Content = effectiveContent
	evidence.Input.ContentPath = effectiveContent
	evidence.Input.ObservationClientID = member.ClientID
	evidence.Input.SizeBytes = memberSize(entries, verdict.Members[0])
	evidence.Input.Filename = path.Base(effective)
	evidence.Input.MaterialCount = len(verdict.Members)

	probe := ProbeResult{Reason: CodeProbeUnadmitted}
	if im.Prober.Admission.Executable != "" {
		probe = im.Prober.Inspect(ctx, member.ContentPath)
	}
	result := im.Identifier.Assess(ctx, evidence.Input, probe)
	if result.Outcome != OutcomeAccepted {
		im.block(ctx, item, evidence.MemberSlot, result.Code)
		return queue.OutcomeBlocked
	}
	destination, fileID, err := im.destination(ctx, evidence)
	if err != nil {
		im.block(ctx, item, evidence.MemberSlot, codeForError(err))
		return queue.OutcomeBlocked
	}
	evidence.FileID = fileID
	evidence.Input.MaterialFileID = fileID
	if evidence.Operation, err = im.operation(ctx, item.WorkID, evidence.Input.ExecutionID); err != nil {
		im.block(ctx, item, evidence.MemberSlot, codeForError(err))
		return queue.OutcomeBlocked
	}

	importing := false
	if err := im.DB.Write(ctx, func(tx *sql.Tx) error {
		result, err := im.Identifier.Evaluate(ctx, tx, evidence.Input, result)
		if err != nil {
			return err
		}
		if result.Outcome == OutcomeAccepted {
			if _, err := queue.AdvanceOutcome(ctx, tx, item.WorkID, evidence.MemberSlot, queue.OutcomeImporting, "", queue.Placement{}, im.now()); err != nil {
				return err
			}
			importing = true
		} else {
			if _, err := queue.AdvanceOutcome(ctx, tx, item.WorkID, evidence.MemberSlot, queue.OutcomeBlocked, result.Code, queue.Placement{}, im.now()); err != nil {
				return err
			}
		}
		return recordAdmission(ctx, tx, item.WorkID, evidence.MemberSlot, evidence.Input.ObservationID, result, im.now())
	}); err != nil {
		im.block(ctx, item, evidence.MemberSlot, codeForError(err))
		return queue.OutcomeBlocked
	}
	if !importing {
		im.block(ctx, item, evidence.MemberSlot, result.Code)
		return queue.OutcomeBlocked
	}
	placed, err := im.Placer.Place(ctx, fileplace.Request{
		OperationID: evidence.Operation,
		WorkKind:    fileplace.WorkImport,
		Selection: &fileplace.SelectionBinding{
			SelectionID: item.WorkID, SelectionRevision: evidence.WorkRev, SelectedFileID: fileID,
			AdmissionID: evidence.Input.ObservationID,
		},
		FileID: &fileID,
		Source: fileplace.PathRef{
			RootID: fileplace.RootID(destination.RootID), RootRevision: destination.RootRevision,
			RelativePath: relativeSource(destination.RootID, im.Roots, evidence.Content),
		},
		Destination: fileplace.PathRef{
			RootID: destination.RootID, RootRevision: destination.RootRevision, RelativePath: destination.RelativePath,
		},
		Mode: fileplace.ModeAuto,
	})
	if err != nil {
		im.block(ctx, item, evidence.MemberSlot, codeForError(err))
		return queue.OutcomeBlocked
	}
	if err := im.finish(ctx, item, evidence, placed); err != nil {
		im.block(ctx, item, evidence.MemberSlot, codeForError(err))
		return queue.OutcomeBlocked
	}
	return queue.OutcomeImported
}

func (im *Importer) now() int64 {
	if im.Now == nil {
		return time.Now().UTC().Unix()
	}
	return im.Now().UTC().Unix()
}

func (im *Importer) operation(ctx context.Context, workID, executionID int64) (int64, error) {
	var id int64
	err := im.DB.Write(ctx, func(tx *sql.Tx) error {
		var err error
		id, err = ensureOperation(ctx, tx, workID, executionID)
		return err
	})
	return id, err
}

// evidence reads one member's durable source, member, observation and
// target/fence rows in one snapshot.
func (im *Importer) evidence(ctx context.Context, item pendingImport) (importEvidence, error) {
	var out importEvidence
	err := im.DB.Read(ctx, func(tx *sql.Tx) error {
		var clientID, releaseName string
		var executionID sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT w.client_id, w.execution_id, w.revision, COALESCE(r.name, '')
			FROM selected_work w LEFT JOIN release_cache r ON r.id = w.release_id
			WHERE w.id = ? AND w.state NOT IN ('removed', 'failed')`, item.WorkID).
			Scan(&clientID, &executionID, &out.WorkRev, &releaseName); err != nil {
			return err
		}
		out.Input.ClientID = clientID
		out.Input.ReleaseName = releaseName
		if executionID.Valid {
			out.Input.ExecutionID = executionID.Int64
		}
		rows, err := tx.QueryContext(ctx, `SELECT slot_id, ordinal FROM selected_member
			WHERE selected_work_id = ? ORDER BY ordinal`, item.WorkID)
		if err != nil {
			return err
		}
		var slots []int64
		for rows.Next() {
			var slot, ordinal int64
			if err := rows.Scan(&slot, &ordinal); err != nil {
				_ = rows.Close()
				return err
			}
			if len(slots) == 0 {
				out.MemberSlot = slot
				out.Input.SlotID = slot
				out.Input.Ordinal = ordinal
			}
			slots = append(slots, slot)
		}
		_ = rows.Close()
		out.Input.MemberCount = len(slots)
		out.Input.SelectedWorkID = item.WorkID
		out.Input.SelectionRevision = out.WorkRev
		out.Input.TargetSetID, out.Input.TargetSetRevision = acceptedTarget(ctx, tx, item.WorkID, out.Input.SlotID)
		out.Input.CurrentTargetSetID, out.Input.CurrentTargetRevision = currentTarget(ctx, tx, out.Input.SlotID)
		out.Input.FenceSetID, out.Input.FenceSetRevision = acceptedFence(ctx, tx, item.WorkID)
		out.Input.CurrentFenceSetID, out.Input.CurrentFenceRevision = currentFence(ctx, tx, out.Input.SlotID)
		if err := tx.QueryRowContext(ctx, `SELECT title_id FROM slot WHERE id = ?`, out.Input.SlotID).Scan(&out.Input.TitleID); err != nil {
			return err
		}
		var completed int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM download_observation
			WHERE client_id = ? AND item_id = ? AND state = 'completed'`,
			item.ClientID, item.ItemID).Scan(&completed); err != nil {
			return err
		}
		out.Input.CompletedObservations = completed
		var observation sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT o.id FROM grab_observation o
			JOIN grab_submission s ON s.id = o.submission_id
			JOIN grab_intent i ON i.id = s.intent_id
			WHERE i.selected_work_id = ? ORDER BY o.id DESC LIMIT 1`, item.WorkID).Scan(&observation); err == nil && observation.Valid {
			out.Input.ObservationID = observation.Int64
		}
		return nil
	})
	return out, err
}

// acceptedTarget reads the target set the accepted selection was fenced
// under: the selection's own fence entry links the target set through
// library_target_fence. A missing row stays zero and is not invented.
func acceptedTarget(ctx context.Context, tx *sql.Tx, workID, slotID int64) (int64, int64) {
	var id, rev int64
	err := tx.QueryRowContext(ctx, `SELECT t.target_set_id, t.target_set_revision
		FROM library_fence_entry e
		JOIN library_target_fence tf ON tf.fence_set_id = e.fence_set_id AND tf.fence_set_revision = e.fence_set_revision
		JOIN library_target t ON t.id = tf.target_id AND t.target_set_id = tf.target_set_id
			AND t.target_set_revision = tf.target_set_revision
		WHERE e.resource_kind = 'selection' AND e.local_id = ? AND t.slot_id = ?
		ORDER BY e.id DESC LIMIT 1`, workID, slotID).Scan(&id, &rev)
	if err != nil {
		return 0, 0
	}
	return id, rev
}

// acceptedFence reads the fence set that carries the accepted selection entry.
func acceptedFence(ctx context.Context, tx *sql.Tx, workID int64) (int64, int64) {
	var id, rev int64
	err := tx.QueryRowContext(ctx, `SELECT e.fence_set_id, e.fence_set_revision
		FROM library_fence_entry e
		WHERE e.resource_kind = 'selection' AND e.local_id = ?
		ORDER BY e.id DESC LIMIT 1`, workID).Scan(&id, &rev)
	if err != nil {
		return 0, 0
	}
	return id, rev
}

func currentTarget(ctx context.Context, tx *sql.Tx, slotID int64) (int64, int64) {
	var id, rev int64
	err := tx.QueryRowContext(ctx, `SELECT t.target_set_id, t.target_set_revision
		FROM library_target t JOIN library_target_set s ON s.id = t.target_set_id AND s.revision = t.target_set_revision
		WHERE t.slot_id = ? AND s.state = 'sealed' ORDER BY t.target_set_id DESC LIMIT 1`, slotID).Scan(&id, &rev)
	if err != nil {
		return 0, 0
	}
	return id, rev
}

func currentFence(ctx context.Context, tx *sql.Tx, slotID int64) (int64, int64) {
	var id, rev int64
	err := tx.QueryRowContext(ctx, `SELECT e.fence_set_id, e.fence_set_revision
		FROM library_fence_entry e JOIN library_fence_set s ON s.id = e.fence_set_id AND s.revision = e.fence_set_revision
		WHERE e.resource_kind = 'slot' AND e.local_id = ? AND s.state = 'sealed' ORDER BY e.fence_set_id DESC LIMIT 1`, slotID).Scan(&id, &rev)
	if err != nil {
		return 0, 0
	}
	return id, rev
}

func ensureOperation(ctx context.Context, tx *sql.Tx, workID, executionID int64) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM fileplace_file_operation
		WHERE work_kind = 'import' AND source_root = 'selected' AND source_path = ? ORDER BY id DESC LIMIT 1`,
		strconv.FormatInt(workID, 10)).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO fileplace_file_operation
		(revision, work_kind, state, authority_id, source_root, source_path, destination_root, destination_path, created_at, updated_at)
		VALUES (1, 'import', 'accepted', ?, 'selected', ?, '', 'pending', strftime('%s','now'), strftime('%s','now'))`,
		executionID, strconv.FormatInt(workID, 10))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// sourcePath proves the client's content path is absolute, inside the default
// media root, and not a symlink before any Stat, ReadDir or child opens it.
func (im *Importer) sourcePath(content string) (string, string, int64, error) {
	if im.Roots == nil {
		return "", "", 0, ErrRoot
	}
	if !filepath.IsAbs(content) {
		return "", "", 0, errSourceNotRooted
	}
	rootID, ok := im.Roots.Default()
	if !ok {
		return "", "", 0, ErrRoot
	}
	absolute, revision, ok := im.Roots.Lookup(rootID)
	if !ok {
		return "", "", 0, ErrRoot
	}
	relative, ok := rootedRelative(absolute, content)
	if !ok {
		return "", "", 0, errSourceOutsideRoot
	}
	root, err := os.OpenRoot(absolute)
	if err != nil {
		return "", "", 0, err
	}
	defer func() { _ = root.Close() }()
	info, err := root.Lstat(relative)
	if err != nil {
		return "", "", 0, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", "", 0, errSourceSymlink
	}
	return absolute, relative, revision, nil
}

// destination renders the current naming configuration over the canonical
// title facts and registers the material file the placement will link.
func (im *Importer) destination(ctx context.Context, ev importEvidence) (fileplace.Destination, int64, error) {
	if im.Library == nil || im.Roots == nil || im.Placer == nil {
		return fileplace.Destination{}, 0, errors.New("import destination is not composed")
	}
	rootID, ok := im.Roots.Default()
	if !ok {
		return fileplace.Destination{}, 0, ErrRoot
	}
	absolute, rootRevision, ok := im.Roots.Lookup(rootID)
	if !ok {
		return fileplace.Destination{}, 0, ErrRoot
	}
	if _, ok := rootedRelative(absolute, ev.Content); !ok {
		return fileplace.Destination{}, 0, errSourceOutsideRoot
	}
	var name sql.NullString
	var year sql.NullInt64
	var cfg naming.NamingConfig
	if err := im.DB.Read(ctx, func(tx *sql.Tx) error {
		var err error
		cfg, err = naming.ReadConfig(ctx, tx)
		if err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT name, year FROM title WHERE id = ? AND kind = 'movie'`, ev.Input.TitleID).
			Scan(&name, &year)
	}); err != nil {
		return fileplace.Destination{}, 0, err
	}
	if !name.Valid || name.String == "" {
		return fileplace.Destination{}, 0, errIdentityUnavailable
	}
	input := naming.MovieInput{NamingLanguage: "en"}
	input.Title = metadata.Fact[string]{State: metadata.FactKnown, Value: name.String}
	if year.Valid {
		input.Year = metadata.Fact[int32]{State: metadata.FactKnown, Value: int32(year.Int64)}
	}
	if ev.Input.ReleaseName != "" {
		if parsed, err := im.Identifier.Parser.ParseTitle(ctx, ev.Input.ReleaseName, parse.KindMovie); err == nil && parsed.Movie != nil && usableQuality(parsed.Movie.Quality) != "" {
			input.Quality = metadata.Fact[parse.Quality]{State: metadata.FactKnown, Value: parsed.Movie.Quality}
		}
	}
	folder, err := naming.CompileMovie(naming.MovieFolder, cfg.Movie.Folder)
	if err != nil {
		return fileplace.Destination{}, 0, err
	}
	file, err := naming.CompileMovie(naming.MovieFile, cfg.Movie.File)
	if err != nil {
		return fileplace.Destination{}, 0, err
	}
	renderedFolder, err := folder.Render(input)
	if err != nil {
		return fileplace.Destination{}, 0, err
	}
	renderedFile, err := file.Render(input)
	if err != nil {
		return fileplace.Destination{}, 0, err
	}
	ext := filepath.Ext(ev.Content)
	if ext == "" {
		return fileplace.Destination{}, 0, errNoExtension
	}
	destination, err := im.Roots.ResolveMovieDestination(ctx, rootID, rootRevision, renderedFolder.Component, renderedFile.Component+ext, cfg.Revision)
	if err != nil {
		return fileplace.Destination{}, 0, err
	}
	fileID, err := im.Library.RecordMediaFile(ctx, library.MediaFileRecord{
		SlotID: library.SlotID(ev.Input.SlotID), RootKey: string(rootID), RelativePath: destination.RelativePath,
		SizeBytes: ev.Input.SizeBytes, Quality: im.qualityCode(ctx, ev.Input.ReleaseName),
	})
	if err != nil {
		return fileplace.Destination{}, 0, err
	}
	return destination, fileID, nil
}

// qualityCode reads the release name's technical quality. An absent quality
// stays empty so the decision engine records an unknown fact, never a guess.
func (im *Importer) qualityCode(ctx context.Context, release string) string {
	if im.Identifier == nil || im.Identifier.Parser == nil || release == "" {
		return ""
	}
	if parsed, err := im.Identifier.Parser.ParseTitle(ctx, release, parse.KindMovie); err == nil && parsed.Movie != nil {
		return usableQuality(parsed.Movie.Quality)
	}
	if quality, err := im.Identifier.Parser.ParseQuality(ctx, release, parse.KindMovie); err == nil {
		return usableQuality(quality)
	}
	return ""
}

func (im *Importer) finish(ctx context.Context, item pendingImport, ev importEvidence, result fileplace.Result) error {
	evidence := ev.Input.Binding()
	placement := queue.Placement{CheckState: "verified", EvidenceSHA256: evidence.EvidenceSHA256}
	if result.Publication != nil {
		placement.PublicationReceiptID = &result.Publication.ID
	}
	operation := result.OperationID
	placement.OperationID = &operation
	return im.DB.Write(ctx, func(tx *sql.Tx) error {
		if _, err := queue.AdvanceOutcome(ctx, tx, item.WorkID, ev.MemberSlot, queue.OutcomeImported, "imported", placement, im.now()); err != nil {
			return err
		}
		_, err := queue.CompleteSelectedWork(ctx, tx, item.WorkID, im.now())
		return err
	})
}

func (im *Importer) block(ctx context.Context, item pendingImport, slotID int64, code string) {
	if code == "" {
		code = "import_blocked"
	}
	if len(code) > 64 {
		code = code[:64]
	}
	_ = im.DB.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE download_item SET state = 'import_blocked', reason = ?,
			revision = revision + 1, updated_at = ? WHERE id = ? AND state NOT IN ('imported', 'ignored')`,
			code, im.now(), item.ID); err != nil {
			return err
		}
		if slotID <= 0 {
			return nil
		}
		_, err := tx.ExecContext(ctx, `UPDATE download_outcome SET state = 'blocked', reason = ?,
			revision = revision + 1, updated_at = ? WHERE selected_work_id = ? AND slot_id = ?
			AND state IN ('pending', 'importing')`, code, im.now(), item.WorkID, slotID)
		return err
	})
}

func recordAdmission(ctx context.Context, tx *sql.Tx, workID, slotID, observationID int64, result Result, now int64) error {
	if observationID <= 0 {
		return nil
	}
	decisionValue := "review"
	if result.Outcome == OutcomeAccepted {
		decisionValue = "admitted"
	}
	inserted, err := tx.ExecContext(ctx, `INSERT INTO member_admission
		(selected_work_id, slot_id, observation_id, decision, reason, evidence_sha256, admitted_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (selected_work_id, slot_id) DO NOTHING`,
		workID, slotID, observationID, decisionValue, result.Code, result.Binding.EvidenceSHA256, now)
	if err != nil {
		return err
	}
	rows, err := inserted.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 1 {
		return nil
	}
	// An admitted member is final: a later write never rewrites its accepted
	// evidence. A review or conflict decision may still be replaced.
	var current string
	if err := tx.QueryRowContext(ctx, `SELECT decision FROM member_admission
		WHERE selected_work_id = ? AND slot_id = ?`, workID, slotID).Scan(&current); err != nil {
		return err
	}
	if current == "admitted" {
		return errAdmissionFinal
	}
	_, err = tx.ExecContext(ctx, `UPDATE member_admission SET
		observation_id = ?, decision = ?, reason = ?, evidence_sha256 = ?, admitted_at = ?
		WHERE selected_work_id = ? AND slot_id = ?`,
		observationID, decisionValue, result.Code, result.Binding.EvidenceSHA256, now, workID, slotID)
	return err
}

// Binding returns the immutable accepted evidence one placement carries.
func (in Input) Binding() Binding {
	return Binding{
		SelectedWorkID: in.SelectedWorkID, SelectionRevision: in.SelectionRevision,
		TitleID: in.TitleID, SlotID: in.SlotID, Ordinal: in.Ordinal,
		ObservationID: in.ObservationID, ExecutionID: in.ExecutionID,
		EvidenceSHA256: evidenceDigest(in),
	}
}

func relativeSource(rootID fileplace.RootID, roots *fileplace.Registry, content string) string {
	absolute, _, ok := roots.Lookup(rootID)
	if !ok {
		return ""
	}
	relative, ok := rootedRelative(absolute, content)
	if !ok {
		return ""
	}
	return relative
}

func rootedRelative(rootAbsolute, content string) (string, bool) {
	rootAbsolute = filepath.Clean(rootAbsolute)
	content = filepath.Clean(content)
	relative, err := filepath.Rel(rootAbsolute, content)
	if err != nil || relative == "." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) || relative == ".." {
		return "", false
	}
	return filepath.ToSlash(relative), true
}

// maxMaterialEntries bounds the directory scan one completed member may cause.
const maxMaterialEntries = 1000

// enumerateRooted walks one completed content path inside its root and
// returns the complete manifest relative to that path. A file is its own
// single-entry manifest; a directory is walked recursively through the
// rooted handle, symlinks recorded but never followed. Any error, an
// over-bound walk or a vanished entry makes the manifest incomplete.
func enumerateRooted(rootAbsolute, relative string) ([]client.ManifestEntry, bool, bool) {
	root, err := os.OpenRoot(rootAbsolute)
	if err != nil {
		return nil, false, false
	}
	defer func() { _ = root.Close() }()
	info, err := root.Lstat(relative)
	if err != nil {
		return nil, false, false
	}
	if !info.IsDir() {
		return []client.ManifestEntry{{
			Path: path.Base(relative), SizeBytes: info.Size(),
			Symlink: info.Mode()&os.ModeSymlink != 0,
		}}, true, false
	}
	var entries []client.ManifestEntry
	complete := true
	err = fs.WalkDir(root.FS(), relative, func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if name == relative {
			return nil
		}
		rel := strings.TrimPrefix(name, relative+"/")
		fileInfo, infoErr := entry.Info()
		if infoErr != nil {
			return infoErr
		}
		symlink := entry.Type()&os.ModeSymlink != 0 || fileInfo.Mode()&os.ModeSymlink != 0
		entries = append(entries, client.ManifestEntry{
			Path: filepath.ToSlash(rel), SizeBytes: fileInfo.Size(),
			Dir: entry.IsDir(), Symlink: symlink,
		})
		if len(entries) > maxMaterialEntries {
			complete = false
			return fs.SkipAll
		}
		if symlink && entry.IsDir() {
			return fs.SkipDir
		}
		return nil
	})
	if err != nil {
		return nil, false, true
	}
	return entries, complete, true
}

func memberSize(entries []client.ManifestEntry, member string) int64 {
	for _, entry := range entries {
		if entry.Path == member {
			return entry.SizeBytes
		}
	}
	return 0
}

func codeForError(err error) string {
	if reason, ok := fileplace.ReasonOf(err); ok {
		return reason.Code
	}
	switch {
	case errors.Is(err, ErrRoot):
		return "root_unavailable"
	case errors.Is(err, errSourceOutsideRoot):
		return "source_outside_root"
	case errors.Is(err, errSourceNotRooted):
		return "source_not_rooted"
	case errors.Is(err, errSourceSymlink):
		return "source_symlink"
	case errors.Is(err, errIdentityUnavailable):
		return "identity_unavailable"
	case errors.Is(err, errNoExtension):
		return "media_extension_missing"
	case errors.Is(err, errAdmissionFinal):
		return "admission_final"
	case errors.Is(err, library.ErrIdentityConflict):
		return "identity_conflict"
	}
	return "import_failed"
}

var (
	ErrRoot                = errors.New("identify: media root required")
	errSourceOutsideRoot   = errors.New("identify: source is outside the media root")
	errSourceNotRooted     = errors.New("identify: source path is not absolute")
	errSourceSymlink       = errors.New("identify: source path is a symbolic link")
	errIdentityUnavailable = errors.New("identify: canonical identity unavailable")
	errNoExtension         = errors.New("identify: media file has no extension")
	errAdmissionFinal      = errors.New("identify: the admitted member is append-only")
)
