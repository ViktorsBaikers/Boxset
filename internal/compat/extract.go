package compat

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// Extract refusals. Each names one recorded boundary in
// proof/reasons.json.
var (
	// ErrExtractInvalid: extractor identity, deadline or poll
	// bound malformed/unbounded, or the selected extractor
	// reported a missing, duplicated or unknown per-file state.
	// Refusal happens before import; nothing is deleted.
	ErrExtractInvalid = errors.New("compat_extract_invalid")
	// ErrExtractUnknown: no accepted extract operation owns the
	// scope/operation identity; a read never invents one.
	ErrExtractUnknown = errors.New("compat_extract_unknown")
	// ErrExtractBlocked: every selected file is terminally
	// unimportable (proof/sample/encrypted/unsupported) or the
	// only ready set is empty. No import, no deletion.
	ErrExtractBlocked = errors.New("compat_extract_blocked")
	// ErrExtractDeadline: the finite poll count or the persisted
	// deadline was spent while files were still not ready
	// (multi-volume/growing/temporary/interrupted/delayed).
	// Uncertainty blocks import and deletion; polling stops.
	ErrExtractDeadline = errors.New("compat_extract_deadline")
	// ErrExtractFailed: the selected extractor seam or the
	// canonical import of a ready file refused. No file is
	// deleted on uncertainty.
	ErrExtractFailed = errors.New("compat_extract_failed")
)

// Bounds mirror the landed columns: scope/operation keys (1-256),
// extractor token (256); deadline and poll bounds are finite by
// construction — zero or oversize is invalid, never unbounded.
const (
	maxExtractExtractor      = 256
	maxExtractDeadlineSecs   = 86400
	maxExtractPolls          = 10000
	maxExtractImportKeyExtra = len(":import")
)

// ExtractReadiness is the selected external extractor / M06
// readiness seam. Compat never extracts anything itself and
// never guesses readiness from a name, size or folder: the
// caller injects the admitted producer with primitive
// signatures. HZN-007 (exact selected extractor/version/API
// and its production readiness adapter) is still open, so a
// nil seam refuses with ErrWireBlocked before any row exists;
// the production adapter lands with the dispatch wiring.
type ExtractReadiness interface {
	PollExtractReadiness(ctx context.Context, extractor string, files []ImportFile) ([]ExtractFileReport, error)
}

// ExtractFileReport is one file's producer-reported state.
// Importable only when State is "ready"; "multi_volume",
// "growing", "temporary", "interrupted" and "delayed" stay
// pending; "proof", "sample", "encrypted" and "unsupported"
// are terminally unimportable.
type ExtractFileReport struct {
	Path  string
	State string
}

// ExtractRequest is one selected-extractor handoff at the
// service seam. ScopeKey/OperationKey bind the handoff to its
// presenting scope; Files are the selected files with their
// import association (validated exactly as a manual import);
// DeadlineSeconds + MaxPolls + PollInterval bound polling.
type ExtractRequest struct {
	ScopeKey           string
	OperationKey       string
	Extractor          string
	Tracked            bool
	UntrackedConfirmed bool
	Files              []ImportFile
	DeadlineSeconds    int64
	MaxPolls           int64
	PollInterval       time.Duration
}

// ExtractFileResult is one selected file's durable outcome:
// the producer state at the terminal poll and, for a ready
// file, whether the canonical import completed it and with
// what receipt.
type ExtractFileResult struct {
	Path          string
	ProducerState string
	Imported      bool
	Receipt       string
	ReasonCode    string
}

// ExtractSnapshot is the correlated handoff outcome persisted
// in compat_extract (+ compat_operation.result_json).
// Readiness is the compat_extract vocabulary: pending, ready,
// blocked, failed or unsupported. Polls is the bounded poll
// spend persisted in the strikes column.
type ExtractSnapshot struct {
	OperationID  int64
	ScopeKey     string
	OperationKey string
	PayloadHash  string
	Extractor    string
	Readiness    string
	DeadlineAt   int64
	Polls        int64
	ReasonCode   string
	Files        []ExtractFileResult
}

var (
	extractReadyStates   = map[string]bool{"ready": true}
	extractPendingStates = map[string]bool{
		"multi_volume": true, "growing": true, "temporary": true,
		"interrupted": true, "delayed": true,
	}
	extractExcludedStates = map[string]bool{
		"proof": true, "sample": true, "encrypted": true, "unsupported": true,
	}
)

func extractImportKey(operationKey string) string { return operationKey + ":import" }

type extractPayloadInput struct {
	Extractor          string       `json:"extractor"`
	Tracked            bool         `json:"tracked"`
	UntrackedConfirmed bool         `json:"untrackedConfirmed"`
	Files              []ImportFile `json:"files"`
	DeadlineSeconds    int64        `json:"deadlineSeconds"`
	MaxPolls           int64        `json:"maxPolls"`
	PollIntervalMs     int64        `json:"pollIntervalMs"`
}

func extractPayloadHash(in ExtractRequest) (string, error) {
	raw, err := json.Marshal(extractPayloadInput{
		Extractor: in.Extractor, Tracked: in.Tracked,
		UntrackedConfirmed: in.UntrackedConfirmed, Files: in.Files,
		DeadlineSeconds: in.DeadlineSeconds, MaxPolls: in.MaxPolls,
		PollIntervalMs: in.PollInterval.Milliseconds(),
	})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func validateExtractRequest(in ExtractRequest) error {
	if !validateImportBytes(in.Extractor, maxExtractExtractor) {
		return fmt.Errorf("extract extractor: %w", ErrExtractInvalid)
	}
	if in.DeadlineSeconds < 1 || in.DeadlineSeconds > maxExtractDeadlineSecs {
		return fmt.Errorf("extract deadlineSeconds %d: %w", in.DeadlineSeconds, ErrExtractInvalid)
	}
	if in.MaxPolls < 1 || in.MaxPolls > maxExtractPolls {
		return fmt.Errorf("extract maxPolls %d: %w", in.MaxPolls, ErrExtractInvalid)
	}
	if in.PollInterval <= 0 {
		return fmt.Errorf("extract pollInterval: %w", ErrExtractInvalid)
	}
	if len(in.OperationKey)+maxExtractImportKeyExtra > maxImportKey {
		return fmt.Errorf("extract operationKey: %w", ErrExtractInvalid)
	}
	return validateImportRequest(ImportRequest{
		ScopeKey: in.ScopeKey, OperationKey: extractImportKey(in.OperationKey),
		Tracked: in.Tracked, UntrackedConfirmed: in.UntrackedConfirmed, Files: in.Files,
	})
}

// ExecuteExtractHandoff runs one selected-extractor handoff:
// it accepts the operation identity and its pending
// compat_extract row in a short transaction, polls the
// injected readiness seam under the finite deadline/poll
// bounds, and only once no file remains pending imports the
// ready subset through ExecuteImport (proof/sample/encrypted/
// unsupported files are excluded, never imported). A replay
// with the same payload returns the stored terminal outcome
// without re-polling or re-importing; a pending handoff
// resumes against its persisted deadline. Nothing is ever
// deleted here, and no built-in extraction exists.
func ExecuteExtractHandoff(ctx context.Context, run PersonaTx, seam ExtractReadiness, canonical ImportCanonical, in ExtractRequest) (ExtractSnapshot, error) {
	if err := validateExtractRequest(in); err != nil {
		return ExtractSnapshot{}, err
	}
	if seam == nil {
		return ExtractSnapshot{}, fmt.Errorf("selected extractor seam unavailable (HZN-007): %w", ErrWireBlocked)
	}
	if err := requireCanonicalImport(canonical); err != nil {
		return ExtractSnapshot{}, err
	}
	if err := requireTx(run); err != nil {
		return ExtractSnapshot{}, err
	}
	hash, err := extractPayloadHash(in)
	if err != nil {
		return ExtractSnapshot{}, err
	}
	now := time.Now().Unix()
	var opID, extractID, deadlineAt, polls int64
	var stored *ExtractSnapshot
	err = run(ctx, func(q *db.Queries) error {
		op, rerr := q.ReadCompatOperation(ctx, in.ScopeKey, in.OperationKey)
		if rerr != nil {
			if !errors.Is(rerr, sql.ErrNoRows) {
				return rerr
			}
			id, cerr := q.CreateCompatOperation(ctx, db.CreateCompatOperationParams{
				ScopeKey: in.ScopeKey, OperationKey: in.OperationKey, PayloadHash: hash,
				State: "pending", ResultJSON: "", ReasonCode: "",
				CreatedAt: now, UpdatedAt: now,
			})
			if cerr != nil {
				return cerr
			}
			opID = id
			deadlineAt = now + in.DeadlineSeconds
			eid, cerr := q.CreateCompatExtract(ctx, db.CreateCompatExtractParams{
				OperationID: id, Extractor: in.Extractor, Readiness: "pending",
				DeadlineAt: sql.NullInt64{Int64: deadlineAt, Valid: true},
				Strikes:    0, ReasonCode: "", UpdatedAt: now,
			})
			if cerr != nil {
				return cerr
			}
			extractID = eid
			return nil
		}
		if op.PayloadHash != hash {
			return fmt.Errorf("extract operation %q under scope %q: %w", in.OperationKey, in.ScopeKey, ErrOperationConflict)
		}
		opID = op.ID
		erow, rerr := q.ReadCompatExtractByOperation(ctx, op.ID)
		if rerr != nil {
			return rerr
		}
		extractID, polls = erow.ID, erow.Strikes
		deadlineAt = now + in.DeadlineSeconds
		if erow.DeadlineAt.Valid {
			deadlineAt = erow.DeadlineAt.Int64
		}
		if erow.Readiness != "pending" && op.ResultJSON != "" {
			var snap ExtractSnapshot
			if jerr := json.Unmarshal([]byte(op.ResultJSON), &snap); jerr == nil {
				stored = &snap
			}
		}
		return nil
	})
	if err != nil {
		return ExtractSnapshot{}, err
	}
	if stored != nil {
		return *stored, extractTerminalError(*stored)
	}

	base := ExtractSnapshot{
		OperationID: opID, ScopeKey: in.ScopeKey, OperationKey: in.OperationKey,
		PayloadHash: hash, Extractor: in.Extractor, Readiness: "pending",
		DeadlineAt: deadlineAt, Polls: polls,
		Files: make([]ExtractFileResult, len(in.Files)),
	}
	for i, f := range in.Files {
		base.Files[i].Path = f.Path
	}

	for {
		if polls >= in.MaxPolls || time.Now().Unix() >= deadlineAt {
			base.Readiness, base.Polls = "blocked", polls
			base.ReasonCode = ErrExtractDeadline.Error()
			for i := range base.Files {
				if base.Files[i].ReasonCode == "" && !base.Files[i].Imported {
					base.Files[i].ReasonCode = ErrExtractDeadline.Error()
				}
			}
			_ = finishExtract(ctx, run, opID, extractID, base, "failed")
			return base, fmt.Errorf("extract operation %q bound spent at %d polls: %w", in.OperationKey, polls, ErrExtractDeadline)
		}
		reports, perr := seam.PollExtractReadiness(ctx, in.Extractor, in.Files)
		polls++
		base.Polls = polls
		if perr != nil {
			base.Readiness, base.ReasonCode = "failed", ErrExtractFailed.Error()
			_ = finishExtract(ctx, run, opID, extractID, base, "failed")
			return base, fmt.Errorf("extract operation %q poll: %w: %w", in.OperationKey, ErrExtractFailed, perr)
		}
		states, verr := extractReportStates(in.Files, reports)
		if verr != nil {
			base.Readiness, base.ReasonCode = "failed", ErrExtractInvalid.Error()
			_ = finishExtract(ctx, run, opID, extractID, base, "failed")
			return base, verr
		}
		pending := false
		var readyFiles []ImportFile
		allUnsupported := true
		for i, f := range in.Files {
			st := states[f.Path]
			base.Files[i].ProducerState = st
			switch {
			case extractReadyStates[st]:
				allUnsupported = false
				readyFiles = append(readyFiles, f)
			case extractPendingStates[st]:
				pending, allUnsupported = true, false
			default: // excluded producer states
				base.Files[i].ReasonCode = ErrExtractBlocked.Error()
				if st != "unsupported" {
					allUnsupported = false
				}
			}
		}
		if pending {
			// Persist the bounded spend, then wait one finite
			// interval (never past ctx cancellation).
			_ = run(ctx, func(q *db.Queries) error {
				_, uerr := q.UpdateCompatExtractReadiness(ctx, db.UpdateCompatExtractReadinessParams{
					Readiness: "pending", Strikes: polls, ReasonCode: "",
					UpdatedAt: time.Now().Unix(), ID: extractID,
				})
				return uerr
			})
			timer := time.NewTimer(in.PollInterval)
			select {
			case <-ctx.Done():
				timer.Stop()
				return base, ctx.Err()
			case <-timer.C:
			}
			continue
		}
		if len(readyFiles) == 0 {
			base.Readiness = "blocked"
			if allUnsupported {
				base.Readiness = "unsupported"
			}
			base.ReasonCode = ErrExtractBlocked.Error()
			_ = finishExtract(ctx, run, opID, extractID, base, "failed")
			return base, fmt.Errorf("extract operation %q: no ready selected file: %w", in.OperationKey, ErrExtractBlocked)
		}
		// No pending file remains: import only the ready
		// subset through the canonical import path.
		snap, ierr := ExecuteImport(ctx, run, canonical, ImportRequest{
			ScopeKey: in.ScopeKey, OperationKey: extractImportKey(in.OperationKey),
			Tracked: in.Tracked, UntrackedConfirmed: in.UntrackedConfirmed, Files: readyFiles,
		})
		if ierr != nil {
			base.Readiness, base.ReasonCode = "failed", ErrExtractFailed.Error()
			_ = finishExtract(ctx, run, opID, extractID, base, "failed")
			return base, fmt.Errorf("extract operation %q import: %w: %w", in.OperationKey, ErrExtractFailed, ierr)
		}
		receipts := map[string]string{}
		for _, fr := range snap.Files {
			receipts[fr.Path] = fr.Receipt
		}
		for i, f := range in.Files {
			if extractReadyStates[states[f.Path]] {
				base.Files[i].Imported = true
				base.Files[i].Receipt = receipts[f.Path]
				base.Files[i].ReasonCode = ""
			}
		}
		base.Readiness, base.ReasonCode = "ready", ""
		if err := finishExtract(ctx, run, opID, extractID, base, "completed"); err != nil {
			return ExtractSnapshot{}, err
		}
		return base, nil
	}
}

func extractReportStates(files []ImportFile, reports []ExtractFileReport) (map[string]string, error) {
	if len(reports) != len(files) {
		return nil, fmt.Errorf("extract reports %d for %d files: %w", len(reports), len(files), ErrExtractInvalid)
	}
	states := make(map[string]string, len(reports))
	for _, r := range reports {
		if !extractReadyStates[r.State] && !extractPendingStates[r.State] && !extractExcludedStates[r.State] {
			return nil, fmt.Errorf("extract file %q state %q: %w", r.Path, r.State, ErrExtractInvalid)
		}
		if _, dup := states[r.Path]; dup {
			return nil, fmt.Errorf("extract file %q reported twice: %w", r.Path, ErrExtractInvalid)
		}
		states[r.Path] = r.State
	}
	for _, f := range files {
		if _, ok := states[f.Path]; !ok {
			return nil, fmt.Errorf("extract file %q unreported: %w", f.Path, ErrExtractInvalid)
		}
	}
	return states, nil
}

func extractTerminalError(snap ExtractSnapshot) error {
	switch snap.Readiness {
	case "ready":
		return nil
	case "blocked", "unsupported":
		if snap.ReasonCode == ErrExtractDeadline.Error() {
			return fmt.Errorf("extract operation %q: %w", snap.OperationKey, ErrExtractDeadline)
		}
		return fmt.Errorf("extract operation %q: %w", snap.OperationKey, ErrExtractBlocked)
	case "failed":
		if snap.ReasonCode == ErrExtractInvalid.Error() {
			return fmt.Errorf("extract operation %q: %w", snap.OperationKey, ErrExtractInvalid)
		}
		return fmt.Errorf("extract operation %q: %w", snap.OperationKey, ErrExtractFailed)
	default:
		return nil
	}
}

// finishExtract durably records the terminal snapshot in the
// extract row and the operation result in one short transaction.
func finishExtract(ctx context.Context, run PersonaTx, opID, extractID int64, snap ExtractSnapshot, opState string) error {
	raw, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	now := time.Now().Unix()
	return run(ctx, func(q *db.Queries) error {
		n, uerr := q.UpdateCompatExtractReadiness(ctx, db.UpdateCompatExtractReadinessParams{
			Readiness: snap.Readiness, Strikes: snap.Polls, ReasonCode: snap.ReasonCode,
			UpdatedAt: now, ID: extractID,
		})
		if uerr != nil {
			return uerr
		}
		if n != 1 {
			return fmt.Errorf("extract row %d: %w", extractID, ErrExtractInvalid)
		}
		_, uerr = q.UpdateCompatOperationState(ctx, db.UpdateCompatOperationStateParams{
			State: opState, ResultJSON: string(raw), ReasonCode: snap.ReasonCode,
			UpdatedAt: now, ID: opID,
		})
		return uerr
	})
}

// ReadExtractHandoff returns the durable outcome of one accepted
// handoff under its scope. An unknown operation refuses;
// nothing is created.
func ReadExtractHandoff(ctx context.Context, run PersonaTx, scopeKey, operationKey string) (ExtractSnapshot, error) {
	if !validateImportBytes(scopeKey, maxImportKey) || !validateImportBytes(operationKey, maxImportKey) {
		return ExtractSnapshot{}, fmt.Errorf("extract scope/operation key: %w", ErrExtractInvalid)
	}
	if err := requireTx(run); err != nil {
		return ExtractSnapshot{}, err
	}
	var snap ExtractSnapshot
	err := run(ctx, func(q *db.Queries) error {
		op, rerr := q.ReadCompatOperation(ctx, scopeKey, operationKey)
		if errors.Is(rerr, sql.ErrNoRows) {
			return fmt.Errorf("extract operation %q under scope %q: %w", operationKey, scopeKey, ErrExtractUnknown)
		}
		if rerr != nil {
			return rerr
		}
		erow, rerr := q.ReadCompatExtractByOperation(ctx, op.ID)
		if errors.Is(rerr, sql.ErrNoRows) {
			return fmt.Errorf("extract operation %q under scope %q: %w", operationKey, scopeKey, ErrExtractUnknown)
		}
		if rerr != nil {
			return rerr
		}
		if op.ResultJSON != "" {
			return json.Unmarshal([]byte(op.ResultJSON), &snap)
		}
		deadline := int64(0)
		if erow.DeadlineAt.Valid {
			deadline = erow.DeadlineAt.Int64
		}
		snap = ExtractSnapshot{
			OperationID: op.ID, ScopeKey: op.ScopeKey, OperationKey: op.OperationKey,
			PayloadHash: op.PayloadHash, Extractor: erow.Extractor,
			Readiness: erow.Readiness, DeadlineAt: deadline, Polls: erow.Strikes,
			ReasonCode: erow.ReasonCode,
		}
		return nil
	})
	if err != nil {
		return ExtractSnapshot{}, err
	}
	return snap, nil
}
