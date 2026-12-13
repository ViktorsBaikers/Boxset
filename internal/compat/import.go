package compat

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// Import refusals. Each names one recorded boundary in
// proof/reasons.json.
var (
	// ErrImportInvalid: scope/operation/file identity empty or
	// oversize, a non-canonical path, a malformed root or size, a
	// duplicate file in one request, or provenance presented at
	// the wrong level (a client/download key on an untracked
	// import). Refusal happens before any operation row or file
	// effect.
	ErrImportInvalid = errors.New("compat_import_invalid")
	// ErrImportProvenanceMissing: a tracked import file lacks its
	// client, download or slot association. Refused before any
	// file effect; no provenance is inferred from a name, quality
	// or folder, and no tracked success is recorded.
	ErrImportProvenanceMissing = errors.New("compat_import_provenance_missing")
	// ErrImportSlotUnknown: no slot row carries a per-file slot
	// identity. Refused before any file effect.
	ErrImportSlotUnknown = errors.New("compat_import_slot_unknown")
	// ErrImportConfirmationMissing: an explicitly untracked import
	// was presented without its preview confirmation. Nothing is
	// invented to fill the gap.
	ErrImportConfirmationMissing = errors.New("compat_import_confirmation_missing")
	// ErrOperationConflict: the (scope, operation) identity was
	// already accepted with a different payload hash. The changed
	// payload cannot borrow the accepted identity; no file effect.
	ErrOperationConflict = errors.New("compat_operation_conflict")
	// ErrImportFailed: the canonical seam refused one file after
	// the operation row was accepted. Earlier per-file receipts
	// stay durable; the failed file and the operation carry the
	// reason, and a same-payload replay reconciles the remainder.
	ErrImportFailed = errors.New("compat_import_failed")
)

// Bounds mirror the landed columns and the canonical library caps:
// compat_operation scope/operation keys (1-256), library file
// paths (1024) and root/client tokens (64); download keys mirror
// the library release-key cap (256).
const (
	maxImportKey      = 256
	maxImportDownload = 256
	maxImportClient   = 64
	maxImportRoot     = 64
	maxImportPath     = 1024
	maxImportFiles    = 256
)

// ImportCanonical is the canonical seam an import goes through.
// Compat cannot import the library package (store's internal tests
// import compat, and library imports auth which imports store), so
// the caller injects the canonical writer with primitive
// signatures; file-touching publication and acquisition checks are
// never duplicated here. The seam is called only after the
// per-file association validates, and only once per not-yet-
// completed file: it returns the canonical receipt reference of
// the verified publication. The production adapter lands with the
// dispatch wiring, as with PersonaCanonical.
type ImportCanonical interface {
	RecordImportFile(ctx context.Context, tracked bool, f ImportFile) (string, error)
}

// ImportFile is one file of an import command with its required
// association. ClientKey/DownloadKey identify the download
// client/acquisition for a tracked file and must be empty for an
// explicitly untracked one; SlotID is always the selected slot.
type ImportFile struct {
	ClientKey   string
	DownloadKey string
	SlotID      int64
	RootKey     string
	Path        string
	SizeBytes   int64
}

// ImportRequest is one versioned manual-import command at the
// service seam. ScopeKey binds the operation to its presenting
// principal/persona/slot scope (constructed by the dispatcher from
// current authority); OperationKey is the client's operation
// identity within that scope. Tracked selects the tracked path;
// an untracked import must additionally carry UntrackedConfirmed
// (the preview/confirmation step) and invents no client or
// acquisition identity.
type ImportRequest struct {
	ScopeKey           string
	OperationKey       string
	Tracked            bool
	UntrackedConfirmed bool
	Files              []ImportFile
}

// ImportFileResult is the durable per-file outcome: its recorded
// association, terminal state and, once completed, the canonical
// receipt JSON. A receipt is recorded only after the canonical
// seam confirms verified publication — never before.
type ImportFileResult struct {
	Ordinal     int64
	ClientKey   string
	DownloadKey string
	SlotID      int64
	Path        string
	State       string
	Receipt     string
	ReasonCode  string
}

// ImportSnapshot is the correlated operation outcome: the accepted
// operation identity, its payload hash, state and per-file
// results. State is pending while files remain, completed when
// every file carries a receipt, failed when the canonical seam
// refused one file.
type ImportSnapshot struct {
	OperationID  int64
	ScopeKey     string
	OperationKey string
	PayloadHash  string
	State        string
	Tracked      bool
	Files        []ImportFileResult
}

// payloadHashInput is the canonical encoding hashed for replay
// identity: mode, confirmation and every file field in order.
type payloadHashInput struct {
	Tracked            bool         `json:"tracked"`
	UntrackedConfirmed bool         `json:"untrackedConfirmed"`
	Files              []ImportFile `json:"files"`
}

func importPayloadHash(in ImportRequest) (string, error) {
	raw, err := json.Marshal(payloadHashInput{
		Tracked: in.Tracked, UntrackedConfirmed: in.UntrackedConfirmed, Files: in.Files,
	})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func validateImportBytes(s string, max int) bool { return len(s) >= 1 && len(s) <= max }

// validateImportRequest performs every check that must precede any
// durable row or file effect: identity bounds, per-file path/root/
// size shape and the tracked/untracked provenance level.
func validateImportRequest(in ImportRequest) error {
	if !validateImportBytes(in.ScopeKey, maxImportKey) {
		return fmt.Errorf("import scopeKey: %w", ErrImportInvalid)
	}
	if !validateImportBytes(in.OperationKey, maxImportKey) {
		return fmt.Errorf("import operationKey: %w", ErrImportInvalid)
	}
	if len(in.Files) == 0 || len(in.Files) > maxImportFiles {
		return fmt.Errorf("import files %d: %w", len(in.Files), ErrImportInvalid)
	}
	if !in.Tracked && !in.UntrackedConfirmed {
		return fmt.Errorf("untracked import without confirmation: %w", ErrImportConfirmationMissing)
	}
	seen := map[string]bool{}
	for _, f := range in.Files {
		if !validateImportBytes(f.RootKey, maxImportRoot) {
			return fmt.Errorf("import rootKey %q: %w", f.RootKey, ErrImportInvalid)
		}
		if !validateImportBytes(f.Path, maxImportPath) || strings.HasPrefix(f.Path, "/") ||
			f.Path == "." || path.Clean(f.Path) != f.Path {
			return fmt.Errorf("import path %q: %w", f.Path, ErrImportInvalid)
		}
		if f.SizeBytes < 0 {
			return fmt.Errorf("import path %q size %d: %w", f.Path, f.SizeBytes, ErrImportInvalid)
		}
		key := f.RootKey + "\x00" + f.Path
		if seen[key] {
			return fmt.Errorf("import file %q repeated: %w", f.Path, ErrImportInvalid)
		}
		seen[key] = true
		if in.Tracked {
			if !validateImportBytes(f.ClientKey, maxImportClient) ||
				!validateImportBytes(f.DownloadKey, maxImportDownload) || f.SlotID <= 0 {
				return fmt.Errorf("tracked import file %q lacks client/download/slot: %w", f.Path, ErrImportProvenanceMissing)
			}
			continue
		}
		// Untracked: explicit slot selection is required, and any
		// client/download identity is provenance at the wrong
		// level — refused, never silently dropped or invented.
		if f.SlotID <= 0 {
			return fmt.Errorf("untracked import file %q lacks slot selection: %w", f.Path, ErrImportProvenanceMissing)
		}
		if f.ClientKey != "" || f.DownloadKey != "" {
			return fmt.Errorf("untracked import file %q carries client/download identity: %w", f.Path, ErrImportInvalid)
		}
	}
	return nil
}

func requireCanonicalImport(c ImportCanonical) error {
	if c == nil {
		return fmt.Errorf("canonical import seam unavailable: %w", ErrWireBlocked)
	}
	return nil
}

func importFileResults(rows []db.ReadCompatImportFilesRow) []ImportFileResult {
	out := make([]ImportFileResult, 0, len(rows))
	for _, r := range rows {
		slot := int64(0)
		if r.SlotID.Valid {
			slot = r.SlotID.Int64
		}
		out = append(out, ImportFileResult{
			Ordinal: r.Ordinal, ClientKey: r.ClientKey, DownloadKey: r.DownloadKey,
			SlotID: slot, Path: r.Path, State: r.State, Receipt: r.ReceiptJSON,
			ReasonCode: r.ReasonCode,
		})
	}
	return out
}

func snapshotOfOperation(op db.ReadCompatOperationRow, files []ImportFileResult, tracked bool) ImportSnapshot {
	return ImportSnapshot{
		OperationID: op.ID, ScopeKey: op.ScopeKey, OperationKey: op.OperationKey,
		PayloadHash: op.PayloadHash, State: op.State, Tracked: tracked, Files: files,
	}
}

// importReceiptJSON is the durable per-file receipt recorded after
// the canonical seam confirms publication: the association it
// completed, the canonical receipt reference and the file identity.
func importReceiptJSON(f ImportFile, canonicalReceipt string) (string, error) {
	raw, err := json.Marshal(map[string]any{
		"clientKey": f.ClientKey, "downloadKey": f.DownloadKey, "slotId": f.SlotID,
		"rootKey": f.RootKey, "path": f.Path, "sizeBytes": f.SizeBytes,
		"receipt": canonicalReceipt,
	})
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// ExecuteImport runs one manual-import command end to end at the
// service seam, in two phases mirroring AddViaPersona: a short
// transaction accepts the operation identity and its per-file
// pending rows (or reconciles a replay), then the canonical seam
// records each not-yet-completed file outside that transaction
// and a short transaction durably receipts each verified file.
// A duplicate submission with the same scope, operation identity
// and payload returns the accepted outcome without re-effecting
// completed files; the same identity under a changed payload
// refuses with ErrOperationConflict; a crash between acceptance
// and completion leaves pending rows that a same-payload replay
// reconciles through the idempotent canonical seam before any
// file is reported completed. No tracked success, receipt or
// terminal outcome is ever recorded before the canonical seam
// confirms the file.
func ExecuteImport(ctx context.Context, run PersonaTx, c ImportCanonical, in ImportRequest) (ImportSnapshot, error) {
	if err := validateImportRequest(in); err != nil {
		return ImportSnapshot{}, err
	}
	if err := requireTx(run); err != nil {
		return ImportSnapshot{}, err
	}
	if err := requireCanonicalImport(c); err != nil {
		return ImportSnapshot{}, err
	}
	hash, err := importPayloadHash(in)
	if err != nil {
		return ImportSnapshot{}, err
	}
	// Slot identities must resolve before the operation row is
	// accepted, so an unknown slot creates nothing.
	err = run(ctx, func(q *db.Queries) error {
		for _, f := range in.Files {
			if _, serr := q.ReadCompatImportSlot(ctx, f.SlotID); serr != nil {
				if errors.Is(serr, sql.ErrNoRows) {
					return fmt.Errorf("import slot %d: %w", f.SlotID, ErrImportSlotUnknown)
				}
				return serr
			}
		}
		return nil
	})
	if err != nil {
		return ImportSnapshot{}, err
	}

	now := time.Now().Unix()
	var opID int64
	err = run(ctx, func(q *db.Queries) error {
		op, rerr := q.ReadCompatOperation(ctx, in.ScopeKey, in.OperationKey)
		if rerr == nil {
			if op.PayloadHash != hash {
				return fmt.Errorf("import operation %q under scope %q: %w", in.OperationKey, in.ScopeKey, ErrOperationConflict)
			}
			opID = op.ID
			return nil
		}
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
		for i, f := range in.Files {
			clientKey, downloadKey := f.ClientKey, f.DownloadKey
			slot := sql.NullInt64{Int64: f.SlotID, Valid: true}
			if _, ferr := q.CreateCompatImportFile(ctx, db.CreateCompatImportFileParams{
				OperationID: id, Ordinal: int64(i),
				ClientKey: clientKey, DownloadKey: downloadKey, SlotID: slot,
				Path: f.Path, State: "pending", ReceiptJSON: "", ReasonCode: "",
			}); ferr != nil {
				return ferr
			}
		}
		return nil
	})
	if err != nil {
		return ImportSnapshot{}, err
	}

	// Read the durable per-file rows: completed files keep their
	// receipts untouched; pending/failed files reconcile through
	// the canonical seam on this (possibly replayed) call.
	var rows []db.ReadCompatImportFilesRow
	if err := run(ctx, func(q *db.Queries) error {
		var rerr error
		rows, rerr = q.ReadCompatImportFiles(ctx, opID)
		return rerr
	}); err != nil {
		return ImportSnapshot{}, err
	}
	if len(rows) != len(in.Files) {
		return ImportSnapshot{}, fmt.Errorf("import operation %d holds %d files, request %d: %w", opID, len(rows), len(in.Files), ErrOperationConflict)
	}

	for i, row := range rows {
		if row.State == "completed" {
			continue
		}
		f := in.Files[i]
		receiptRef, cerr := c.RecordImportFile(ctx, in.Tracked, f)
		if cerr != nil {
			rows[i].State = "failed"
			rows[i].ReasonCode = ErrImportFailed.Error()
			snap := snapshotOfOperation(db.ReadCompatOperationRow{
				ID: opID, ScopeKey: in.ScopeKey, OperationKey: in.OperationKey,
				PayloadHash: hash, State: "failed",
			}, importFileResults(rows), in.Tracked)
			return snap, importFail(ctx, run, opID, row, in, cerr)
		}
		receipt, rerr := importReceiptJSON(f, receiptRef)
		if rerr != nil {
			return ImportSnapshot{}, fmt.Errorf("import receipt %q: %w", f.Path, ErrImportInvalid)
		}
		if err := run(ctx, func(q *db.Queries) error {
			n, uerr := q.UpdateCompatImportFileState(ctx, db.UpdateCompatImportFileStateParams{
				State: "completed", ReceiptJSON: receipt, ReasonCode: "",
				ID: row.ID, OperationID: opID,
			})
			if uerr != nil {
				return uerr
			}
			if n != 1 {
				return fmt.Errorf("import file row %d: %w", row.ID, ErrImportInvalid)
			}
			return nil
		}); err != nil {
			return ImportSnapshot{}, err
		}
		rows[i].State = "completed"
		rows[i].ReceiptJSON = receipt
	}

	snap, err := finishImport(ctx, run, opID, in, hash, rows)
	if err != nil {
		return ImportSnapshot{}, err
	}
	return snap, nil
}

// importFail durably marks one file and its operation failed with
// the canonical reason and returns the wrapped refusal. Earlier
// completed files keep their receipts.
func importFail(ctx context.Context, run PersonaTx, opID int64, row db.ReadCompatImportFilesRow, in ImportRequest, cause error) error {
	now := time.Now().Unix()
	reason := ErrImportFailed.Error()
	_ = run(ctx, func(q *db.Queries) error {
		if _, err := q.UpdateCompatImportFileState(ctx, db.UpdateCompatImportFileStateParams{
			State: "failed", ReceiptJSON: "", ReasonCode: reason,
			ID: row.ID, OperationID: opID,
		}); err != nil {
			return err
		}
		_, err := q.UpdateCompatOperationState(ctx, db.UpdateCompatOperationStateParams{
			State: "failed", ResultJSON: "", ReasonCode: reason,
			UpdatedAt: now, ID: opID,
		})
		return err
	})
	return fmt.Errorf("import file %q: %w: %w", row.Path, ErrImportFailed, cause)
}

func finishImport(ctx context.Context, run PersonaTx, opID int64, in ImportRequest, hash string, rows []db.ReadCompatImportFilesRow) (ImportSnapshot, error) {
	files := importFileResults(rows)
	snap := snapshotOfOperation(db.ReadCompatOperationRow{
		ID: opID, ScopeKey: in.ScopeKey, OperationKey: in.OperationKey,
		PayloadHash: hash, State: "completed",
	}, files, in.Tracked)
	resultJSON, err := json.Marshal(snap)
	if err != nil {
		return ImportSnapshot{}, err
	}
	now := time.Now().Unix()
	err = run(ctx, func(q *db.Queries) error {
		_, uerr := q.UpdateCompatOperationState(ctx, db.UpdateCompatOperationStateParams{
			State: "completed", ResultJSON: string(resultJSON), ReasonCode: "",
			UpdatedAt: now, ID: opID,
		})
		return uerr
	})
	if err != nil {
		return ImportSnapshot{}, err
	}
	return snap, nil
}

// ReadImport returns the durable outcome of one accepted operation
// under its scope: per-file association, state and receipts. An
// unknown operation refuses; nothing is created.
func ReadImport(ctx context.Context, run PersonaTx, scopeKey, operationKey string) (ImportSnapshot, error) {
	if !validateImportBytes(scopeKey, maxImportKey) || !validateImportBytes(operationKey, maxImportKey) {
		return ImportSnapshot{}, fmt.Errorf("import scope/operation key: %w", ErrImportInvalid)
	}
	if err := requireTx(run); err != nil {
		return ImportSnapshot{}, err
	}
	var snap ImportSnapshot
	err := run(ctx, func(q *db.Queries) error {
		op, rerr := q.ReadCompatOperation(ctx, scopeKey, operationKey)
		if errors.Is(rerr, sql.ErrNoRows) {
			return fmt.Errorf("import operation %q under scope %q: %w", operationKey, scopeKey, ErrImportInvalid)
		}
		if rerr != nil {
			return rerr
		}
		rows, rerr := q.ReadCompatImportFiles(ctx, op.ID)
		if rerr != nil {
			return rerr
		}
		// Tracked is read back from the stored association: any
		// file carrying a client key was a tracked import.
		tracked := len(rows) > 0 && rows[0].ClientKey != ""
		snap = snapshotOfOperation(op, importFileResults(rows), tracked)
		return nil
	})
	if err != nil {
		return ImportSnapshot{}, err
	}
	return snap, nil
}
