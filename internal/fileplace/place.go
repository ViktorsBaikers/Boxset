package fileplace

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// Stable reasons a placement refusal carries. The code is the wire reason; the
// detail is bounded and never includes a path or token value.
const (
	ReasonInvalid        = "path_invalid"
	ReasonUnsupported    = "path_unsupported"
	ReasonUnavailable    = "root_unavailable"
	ReasonStale          = "root_changed"
	ReasonCollision      = "destination_collision"
	ReasonBinUnavailable = "bin_unavailable"
	ReasonNoSpace        = "no_space"
	ReasonCrossDevice    = "cross_device"
	ReasonReadOnly       = "read_only"
)

// Reason is one bounded placement refusal.
type Reason struct {
	Code   string
	Detail string
}

func (r *Reason) Error() string { return r.Code }

// Error values the API maps. They wrap Reason.
var (
	ErrInvalid     = errors.New("fileplace: invalid")
	ErrUnavailable = errors.New("fileplace: unavailable")
	ErrStale       = errors.New("fileplace: stale")
	ErrConflict    = errors.New("fileplace: conflict")
	ErrNoSpace     = errors.New("fileplace: no space")
	ErrBin         = errors.New("fileplace: bin unavailable")
	ErrCrossDevice = errors.New("fileplace: cross device")
)

type placeError struct {
	kind   error
	reason Reason
}

func (e *placeError) Error() string { return e.reason.Code }
func (e *placeError) Unwrap() error { return e.kind }

func errInvalid(field, detail string) error {
	return &placeError{kind: ErrInvalid, reason: Reason{Code: ReasonInvalid, Detail: field + ": " + detail}}
}
func errUnavailable(detail string) error {
	return &placeError{kind: ErrUnavailable, reason: Reason{Code: ReasonUnavailable, Detail: detail}}
}
func errStale(detail string) error {
	return &placeError{kind: ErrStale, reason: Reason{Code: ReasonStale, Detail: detail}}
}
func errBin(detail string) error {
	return &placeError{kind: ErrBin, reason: Reason{Code: ReasonBinUnavailable, Detail: detail}}
}
func errUnsupported(detail string) error {
	return &placeError{kind: ErrInvalid, reason: Reason{Code: ReasonUnsupported, Detail: detail}}
}
func errConflict(detail string) error {
	return &placeError{kind: ErrConflict, reason: Reason{Code: ReasonCollision, Detail: detail}}
}

// ReasonOf extracts the bounded reason of a placement refusal.
func ReasonOf(err error) (Reason, bool) {
	var pe *placeError
	if errors.As(err, &pe) {
		return pe.reason, true
	}
	return Reason{}, false
}

// WorkKind is the physical operation kind.
const (
	WorkImport  = "import"
	WorkRename  = "rename"
	WorkRestore = "restore"
	WorkHandoff = "handoff"
)

// Transfer modes.
const (
	ModeAuto     = "auto"
	ModeCopy     = "copy"
	ModeHardlink = "hardlink"
)

// SelectionBinding is the checked scalar relationship a selected import carries.
type SelectionBinding struct {
	SelectionID       int64
	SelectionRevision int64
	SelectedFileID    int64
	AdmissionID       int64
	AdmissionRevision int64
}

// Request is one physical placement. The caller supplies the accepted
// operation identity, the rooted source and destination and the transfer mode.
type Request struct {
	OperationID      int64
	ExpectedRevision int64
	WorkKind         string
	Selection        *SelectionBinding
	FileID           *int64
	Source           PathRef
	Destination      PathRef
	SourceIdentity   FileIdentity
	Mode             string
	CanMoveFiles     bool
	AuthorityID      int64
	DecisionID       *int64
}

// TransferReceipt records the actual transfer.
type TransferReceipt struct {
	Mode           string       `json:"mode"`
	BytesRead      uint64       `json:"bytesRead"`
	BytesWritten   uint64       `json:"bytesWritten"`
	Source         FileIdentity `json:"source"`
	Destination    FileIdentity `json:"destination"`
	EvidenceDigest string       `json:"evidenceDigest"`
}

// PublicationReceiptRef and BinReceiptRef are committed receipt identities.
type PublicationReceiptRef struct {
	ID     int64  `json:"id"`
	SHA256 string `json:"sha256"`
}

// BinReceiptRef identifies one preserved file.
type BinReceiptRef struct {
	ID           int64  `json:"id"`
	BinEntryID   int64  `json:"binEntryId"`
	SHA256       string `json:"sha256"`
	RelativePath string `json:"relativePath"`
	OriginalPath string `json:"originalPath"`
	SizeBytes    int64  `json:"sizeBytes"`
}

// Result is one placement outcome.
type Result struct {
	OperationID int64                  `json:"operationId"`
	Revision    int64                  `json:"revision"`
	State       string                 `json:"state"`
	Transfer    *TransferReceipt       `json:"transfer,omitempty"`
	Publication *PublicationReceiptRef `json:"publication,omitempty"`
	Reasons     []Reason               `json:"reasons,omitempty"`
	BinEntries  []BinReceiptRef        `json:"binEntries,omitempty"`

	// The accepted pre-effect steps this placement finalizes.
	preserveStepID int64
	publishStepID  int64
}

// Placer performs the physical protocol. DB may be nil for a filesystem-only
// proof; a nil store means no durable receipt is claimed.
type Placer struct {
	Roots *Registry
	DB    *store.DB
	Now   func() time.Time
}

// NewPlacer returns a placer over the configured roots.
func NewPlacer(roots *Registry, db *store.DB) *Placer {
	return &Placer{Roots: roots, DB: db, Now: func() time.Time { return time.Now().UTC() }}
}

// RequiredSpace is the extra allocation a transfer needs beyond the bytes that
// already exist: a hardlink shares the payload, a copy holds staging and bin
// headroom beside the source.
func RequiredSpace(mode string, sizeBytes int64, hardlinkSupported bool) int64 {
	if sizeBytes < 0 {
		sizeBytes = 0
	}
	switch mode {
	case ModeHardlink:
		return 0
	case ModeAuto:
		if hardlinkSupported {
			return 0
		}
	}
	return sizeBytes + 1<<20
}

// Place validates the rooted source and destination, preserves any destination
// through the bin first and then publishes by hardlink, copy or rename. A
// refusal leaves the source and the destination untouched.
func (p *Placer) Place(ctx context.Context, req Request) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if req.WorkKind != WorkImport && req.WorkKind != WorkRename && req.WorkKind != WorkRestore {
		return Result{}, errInvalid("workKind", "unknown kind")
	}
	if req.WorkKind == WorkImport && req.Selection == nil {
		return Result{}, errInvalid("selection", "selected import needs an admission binding")
	}
	if req.WorkKind != WorkImport && req.FileID == nil {
		return Result{}, errInvalid("fileId", "rename/restore needs the registered file")
	}
	switch req.Mode {
	case "", ModeAuto:
		req.Mode = ModeAuto
	case ModeCopy, ModeHardlink:
	default:
		return Result{}, errInvalid("mode", "unknown transfer mode")
	}
	if req.Source.RootID != req.Destination.RootID {
		return Result{}, errInvalid("root", "source and destination must share the root")
	}
	if !relativeInside(req.Source.RelativePath) || !relativeInside(req.Destination.RelativePath) {
		return Result{}, errInvalid("path", "must stay relative")
	}
	path, revision, ok := p.Roots.Lookup(req.Source.RootID)
	if !ok {
		return Result{}, errInvalid("root", "unknown root")
	}
	if req.Source.RootRevision != revision || req.Destination.RootRevision != revision {
		return Result{}, errStale("root changed")
	}
	if err := p.preflight(ctx, req); err != nil {
		return Result{}, err
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return Result{}, errUnavailable("root unavailable")
	}
	defer func() { _ = root.Close() }()
	obs, ok := p.Roots.observation(req.Source.RootID)
	if !ok {
		if probed, err := p.Roots.ObserveRoot(ctx, req.Source.RootID); err == nil {
			obs = probed
		}
	}

	src := filepath.ToSlash(req.Source.RelativePath)
	dst := filepath.ToSlash(req.Destination.RelativePath)
	before, err := observe(root, req.Source.RootID, src)
	if err != nil {
		return Result{}, errUnavailable("source unavailable")
	}
	if before.SizeBytes != req.SourceIdentity.SizeBytes && req.SourceIdentity.SizeBytes != 0 {
		return Result{}, errStale("source changed")
	}
	if req.SourceIdentity.SHA256 != "" {
		if Refreshed(req.SourceIdentity, before, obs.InodeStable) {
			sum, err := digest(root, src)
			if err != nil {
				return Result{}, errUnavailable("source unreadable")
			}
			if sum != req.SourceIdentity.SHA256 {
				return Result{}, errStale("source changed")
			}
			before.SHA256 = sum
		} else {
			before.SHA256 = req.SourceIdentity.SHA256
		}
	}

	// Capture the pre-effect source digest before any file moves: it is both the
	// accepted step input and the evidence the post-move destination must match.
	if before.SHA256 == "" {
		sum, err := digest(root, src)
		if err != nil {
			return Result{}, errUnavailable("source unreadable")
		}
		before.SHA256 = sum
	}

	result := Result{OperationID: req.OperationID, Revision: 1, State: "pending"}
	var preserved []BinReceiptRef

	inPlace := func() (Result, error) {
		after, err := p.verifyInPlace(root, src, before)
		if err != nil {
			return Result{}, err
		}
		steps, err := p.intent(ctx, req, before, nil)
		if err != nil {
			return Result{}, err
		}
		result.preserveStepID, result.publishStepID = steps.preserve, steps.publish
		result.Transfer = &TransferReceipt{Mode: "already_in_place", Source: after, Destination: after}
		return p.finish(ctx, req, root, result)
	}

	// A path that the root reports as the same spelling only by case or
	// normalization is the file itself: it is never binned as its own collision.
	if string(pathKey(src, obs.Case, obs.Normalize)) == string(pathKey(dst, obs.Case, obs.Normalize)) {
		return inPlace()
	}

	destInfo, destErr := root.Stat(dst)
	var plan *preservationPlan
	switch {
	case destErr == nil:
		srcInfo, srcErr := root.Stat(src)
		if srcErr != nil {
			return Result{}, errUnavailable("source unavailable")
		}
		if os.SameFile(srcInfo, destInfo) {
			// A case-only or identical path never bins its own source.
			return inPlace()
		}
		preservedInfo, err := observe(root, req.Destination.RootID, dst)
		if err != nil {
			return Result{}, errUnavailable("destination unreadable")
		}
		dig, err := digest(root, dst)
		if err != nil {
			return Result{}, errUnavailable("destination unreadable")
		}
		name, err := plannedBin(root, dst, p.Now())
		if err != nil {
			return Result{OperationID: req.OperationID, State: "blocked", Reasons: []Reason{{Code: ReasonBinUnavailable}}}, errBin("bin name unavailable")
		}
		plan = &preservationPlan{dst: dst, name: name, digest: dig, size: preservedInfo.SizeBytes}
	case errors.Is(destErr, fs.ErrNotExist):
	default:
		return Result{}, errUnavailable("destination unavailable")
	}

	// The accepted step rows commit before the first physical effect: a crash
	// after the bin rename still leaves the original path recoverable.
	steps, err := p.intent(ctx, req, before, plan)
	if err != nil {
		return Result{}, err
	}
	result.preserveStepID, result.publishStepID = steps.preserve, steps.publish
	if plan != nil {
		bin, err := p.preserve(root, req, *plan)
		if err != nil {
			return Result{OperationID: req.OperationID, State: "blocked", Reasons: []Reason{reasonOf(err)}}, err
		}
		preserved = append(preserved, bin)
	}

	if err := mkdirAll(root, filepath.ToSlash(filepath.Dir(dst))); err != nil {
		if errors.Is(err, syscall.ENOSPC) {
			return Result{OperationID: req.OperationID, State: "blocked", Reasons: []Reason{{Code: ReasonNoSpace}}}, ErrNoSpace
		}
		if readOnly(err) {
			return Result{OperationID: req.OperationID, State: "blocked", Reasons: []Reason{{Code: ReasonReadOnly}}}, errUnavailable("destination read only")
		}
		return Result{}, errUnavailable("destination parent unavailable")
	}

	hardlinkSupported := obs.Hardlink == "supported"
	if obs.Hardlink == "" || obs.Hardlink == "unknown" {
		hardlinkSupported = probeHardlink(root) == "supported"
	}
	if req.Mode == ModeHardlink && !hardlinkSupported {
		return Result{OperationID: req.OperationID, State: "blocked", Reasons: []Reason{{Code: ReasonUnsupported}}}, errUnsupported("hardlink mode is unavailable on this root")
	}
	if need := RequiredSpace(req.Mode, before.SizeBytes, hardlinkSupported); need > 0 {
		if free := freeBytes(path); free >= 0 && free < need {
			return Result{OperationID: req.OperationID, State: "blocked", Reasons: []Reason{{Code: ReasonNoSpace}}}, ErrNoSpace
		}
	}

	// A same-root rename that may move files is the cheapest truthful publish.
	// Link then remove is atomic no-replace: a destination created after the stat
	// is never overwritten.
	if req.WorkKind == WorkRename && req.CanMoveFiles && req.Mode == ModeAuto {
		linkErr := root.Link(src, dst)
		switch {
		case linkErr == nil:
			after, err := p.verifyMoved(root, req.Destination.RootID, dst, before)
			if err != nil {
				_ = root.Remove(dst)
				return Result{}, err
			}
			if err := root.Remove(src); err != nil {
				return Result{}, errUnavailable("source removal refused")
			}
			result.Transfer = &TransferReceipt{Mode: "rename", BytesRead: uint64(before.SizeBytes),
				BytesWritten: uint64(after.SizeBytes), Source: before, Destination: after}
			result.BinEntries = preserved
			return p.finish(ctx, req, root, result)
		case errors.Is(linkErr, fs.ErrExist):
			return Result{OperationID: req.OperationID, State: "blocked", Reasons: []Reason{{Code: ReasonCollision}}}, ErrConflict
		case errors.Is(linkErr, syscall.EXDEV), errors.Is(linkErr, syscall.EPERM), errors.Is(linkErr, syscall.EOPNOTSUPP):
			// Same root on another device, or this root cannot link: the copy path
			// below also publishes without replacing.
		default:
			return Result{OperationID: req.OperationID, State: "blocked", Reasons: []Reason{{Code: ReasonUnavailable}}}, errUnavailable("rename refused")
		}
	}

	publishLink := req.Mode == ModeHardlink || (req.Mode == ModeAuto && hardlinkSupported)
	mode := ModeCopy
	if publishLink {
		if err := root.Link(src, dst); err == nil {
			mode = "hardlink"
		} else if req.Mode == ModeHardlink {
			return Result{OperationID: req.OperationID, State: "blocked", Reasons: []Reason{{Code: ReasonUnsupported}}}, errUnsupported("hardlink refused by this root")
		} else {
			// A root that claims hardlinks but refuses this pair falls back to copy.
			publishLink = false
		}
	}
	if !publishLink {
		if err := copyFile(root, src, dst, hardlinkSupported); err != nil {
			if errors.Is(err, ErrConflict) {
				return Result{OperationID: req.OperationID, State: "blocked", Reasons: []Reason{{Code: ReasonCollision}}}, ErrConflict
			}
			if errors.Is(err, syscall.ENOSPC) {
				return Result{OperationID: req.OperationID, State: "blocked", Reasons: []Reason{{Code: ReasonNoSpace}}}, ErrNoSpace
			}
			if readOnly(err) {
				return Result{OperationID: req.OperationID, State: "blocked", Reasons: []Reason{{Code: ReasonReadOnly}}}, errUnavailable("destination read only")
			}
			return Result{}, errUnavailable("copy refused")
		}
	}
	source, after, verifyErr := p.verify(root, src, dst, before)
	if verifyErr != nil {
		if req.WorkKind != WorkRename {
			_ = root.Remove(dst)
		}
		return Result{}, verifyErr
	}
	if req.WorkKind == WorkRename {
		if err := root.Remove(src); err != nil {
			return Result{}, errUnavailable("source removal refused")
		}
	}
	result.Transfer = &TransferReceipt{Mode: mode, BytesRead: uint64(source.SizeBytes), BytesWritten: uint64(after.SizeBytes), Source: source, Destination: after}
	result.BinEntries = preserved
	return p.finish(ctx, req, root, result)
}

// preflight refuses a stale operation or a selection that a live fence or a
// non-admitted member owns before any destination is preserved.
func (p *Placer) preflight(ctx context.Context, req Request) error {
	if p.DB == nil {
		return nil
	}
	return p.DB.Read(ctx, func(tx *sql.Tx) error {
		var revision, authority int64
		var state string
		err := tx.QueryRowContext(ctx, `SELECT revision, state, authority_id FROM fileplace_file_operation WHERE id = ?`, req.OperationID).
			Scan(&revision, &state, &authority)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return err
		default:
			if state != "pending" && state != "accepted" && state != "committed" {
				return errStale("operation is " + state)
			}
			if req.AuthorityID != 0 && authority != req.AuthorityID {
				return errStale("operation belongs to another authority")
			}
			if req.ExpectedRevision != 0 && revision != req.ExpectedRevision {
				return errStale("operation revision changed")
			}
		}
		if err := p.checkSelection(ctx, tx, req); err != nil {
			return err
		}
		return checkFence(ctx, tx, req)
	})
}

// verifyInPlace hashes the one file that is both source and destination; the
// alternate spelling may not exist on a case-sensitive filesystem.
func (p *Placer) verifyInPlace(root *os.Root, src string, before FileIdentity) (FileIdentity, error) {
	sum, err := digest(root, src)
	if err != nil {
		return FileIdentity{}, errUnavailable("source unreadable")
	}
	before.SHA256 = sum
	return before, nil
}

// verify reads the actual source and published bytes and refuses a size or
// digest mismatch. The caller's baseline is not trusted as evidence.
func (p *Placer) verify(root *os.Root, src, dst string, before FileIdentity) (FileIdentity, FileIdentity, error) {
	sourceSum, err := digest(root, src)
	if err != nil {
		return FileIdentity{}, FileIdentity{}, errUnavailable("source unreadable")
	}
	after, err := observe(root, before.Root, dst)
	if err != nil {
		return FileIdentity{}, FileIdentity{}, errUnavailable("destination unreadable")
	}
	sum, err := digest(root, dst)
	if err != nil {
		return FileIdentity{}, FileIdentity{}, errUnavailable("destination unreadable")
	}
	if after.SizeBytes != before.SizeBytes || sum != sourceSum {
		return FileIdentity{}, FileIdentity{}, errStale("destination bytes do not match the source")
	}
	before.SHA256, after.SHA256 = sourceSum, sum
	return before, after, nil
}

// preservationPlan names the bin target chosen before the rename, so the
// accepted step row can record where the original path went before it moves.
type preservationPlan struct {
	dst    string
	name   string
	digest string
	size   int64
}

// plannedBin chooses the collision-safe bin name for one destination without
// touching the destination.
func plannedBin(root *os.Root, dst string, now time.Time) (string, error) {
	bin := ".boxset-recycle"
	if err := root.Mkdir(bin, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", errBin("bin unavailable")
	}
	base := filepath.Base(dst)
	name := filepath.ToSlash(filepath.Join(bin, now.Format("20060102T150405.000000000")+"-"+base))
	for i := 1; ; i++ {
		if _, err := root.Lstat(name); errors.Is(err, fs.ErrNotExist) {
			break
		}
		name = filepath.ToSlash(filepath.Join(bin, now.Format("20060102T150405.000000000")+"-"+strconv.Itoa(i)+"-"+base))
		if i > 1000 {
			return "", errBin("bin name exhausted")
		}
	}
	return name, nil
}

// verifyMoved checks the published destination after the source path is gone:
// the pre-move digest is the evidence, not the vanished source.
func (p *Placer) verifyMoved(root *os.Root, id RootID, dst string, before FileIdentity) (FileIdentity, error) {
	after, err := observe(root, id, dst)
	if err != nil {
		return FileIdentity{}, errUnavailable("destination unreadable")
	}
	sum, err := digest(root, dst)
	if err != nil {
		return FileIdentity{}, errUnavailable("destination unreadable")
	}
	if after.SizeBytes != before.SizeBytes || (before.SHA256 != "" && sum != before.SHA256) {
		return FileIdentity{}, errStale("destination bytes do not match the source")
	}
	after.SHA256 = sum
	return after, nil
}

// preserve moves the planned destination into the bin. The plan was persisted
// before this call, so the original path stays recoverable across a crash.
func (p *Placer) preserve(root *os.Root, req Request, plan preservationPlan) (BinReceiptRef, error) {
	if err := root.Rename(plan.dst, plan.name); err != nil {
		if !errors.Is(err, syscall.EXDEV) {
			return BinReceiptRef{}, errBin("bin rename refused")
		}
		// A verified cross-filesystem preservation copies, flushes and only then
		// removes the destination.
		if err := copyFile(root, plan.dst, plan.name, probeHardlink(root) == "supported"); err != nil {
			return BinReceiptRef{}, errBin("bin copy refused")
		}
		if err := root.Remove(plan.dst); err != nil {
			return BinReceiptRef{}, errBin("bin source removal refused")
		}
	}
	if err := syncDir(root, filepath.ToSlash(filepath.Dir(plan.name))); err != nil {
		return BinReceiptRef{}, errBin("bin durability refused")
	}
	return BinReceiptRef{SHA256: plan.digest, RelativePath: plan.name, OriginalPath: plan.dst, SizeBytes: plan.size}, nil
}

// stepIntent is the accepted step identity pair one placement finalizes.
type stepIntent struct {
	preserve int64
	publish  int64
}

// intent commits the accepted operation and step rows before the first
// physical effect. A crash after the bin rename still leaves the original path
// in the accepted preserve step.
func (p *Placer) intent(ctx context.Context, req Request, before FileIdentity, plan *preservationPlan) (stepIntent, error) {
	if p.DB == nil {
		return stepIntent{}, nil
	}
	var out stepIntent
	err := p.DB.Write(ctx, func(tx *sql.Tx) error {
		if req.OperationID <= 0 {
			return errInvalid("operationId", "must be positive")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO fileplace_file_operation
			(id, revision, work_kind, state, authority_id, source_root, source_path, destination_root, destination_path, created_at, updated_at)
			VALUES (?, 1, ?, 'accepted', ?, ?, ?, ?, ?, strftime('%s','now'), strftime('%s','now'))
			ON CONFLICT (id) DO NOTHING`,
			req.OperationID, req.WorkKind, req.AuthorityID, string(req.Source.RootID), req.Source.RelativePath,
			string(req.Destination.RootID), req.Destination.RelativePath); err != nil {
			return err
		}
		if err := p.checkSelection(ctx, tx, req); err != nil {
			return err
		}
		if err := checkFence(ctx, tx, req); err != nil {
			return err
		}
		var ordinal int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(ordinal), 0) FROM fileplace_effect_step WHERE operation_id = ?`, req.OperationID).
			Scan(&ordinal); err != nil {
			return err
		}
		now := p.Now().Unix()
		insert := func(kind, sourceRoot, sourcePath, destinationRoot, destinationPath, input string) (int64, error) {
			ordinal++
			res, err := tx.ExecContext(ctx, `INSERT INTO fileplace_effect_step
				(operation_id, ordinal, revision, kind, state, authority_id, source_root, source_path,
				 destination_root, destination_path, input_sha256, accepted_at)
				VALUES (?, ?, 1, ?, 'accepted', ?, ?, ?, ?, ?, ?, ?)`,
				req.OperationID, ordinal, kind, req.AuthorityID, sourceRoot, sourcePath, destinationRoot, destinationPath, input, now)
			if err != nil {
				return 0, err
			}
			return res.LastInsertId()
		}
		if plan != nil {
			id, err := insert("preserve", string(req.Destination.RootID), plan.dst, string(req.Destination.RootID), plan.name, plan.digest)
			if err != nil {
				return err
			}
			out.preserve = id
		}
		kind := "publish"
		if req.WorkKind == WorkRename {
			kind = "rename"
		}
		id, err := insert(kind, string(req.Source.RootID), req.Source.RelativePath,
			string(req.Destination.RootID), req.Destination.RelativePath, before.SHA256)
		if err != nil {
			return err
		}
		out.publish = id
		return nil
	})
	return out, err
}

// finish records the receipt when a store is attached and returns the result.
func (p *Placer) finish(ctx context.Context, req Request, root *os.Root, result Result) (Result, error) {
	if result.Transfer != nil && result.Transfer.Mode != "already_in_place" {
		if err := syncDir(root, filepath.ToSlash(filepath.Dir(req.Destination.RelativePath))); err != nil {
			return result, errUnavailable("directory durability refused")
		}
	}
	result.State = "published"
	if p.DB == nil {
		return result, nil
	}
	receipt, err := p.record(ctx, req, &result)
	if err != nil {
		return result, err
	}
	result.Publication = &receipt
	return result, nil
}

// record persists one accepted operation, its step rows, any bin entries, the
// preservation joins and the publication receipt in one transaction. The
// operation row is updated by a state/authority/revision CAS; a live fence or a
// selection that is no longer admitted refuses the whole commit.
func (p *Placer) record(ctx context.Context, req Request, result *Result) (PublicationReceiptRef, error) {
	if req.OperationID <= 0 {
		return PublicationReceiptRef{}, errInvalid("operationId", "must be positive")
	}
	if req.WorkKind == WorkImport && result.Transfer == nil {
		return PublicationReceiptRef{}, errStale("no accepted transfer")
	}
	if result.Transfer != nil && result.Transfer.Mode != "already_in_place" &&
		(result.Transfer.Source.SHA256 == "" || result.Transfer.Source.SHA256 != result.Transfer.Destination.SHA256 ||
			result.Transfer.Source.SizeBytes != result.Transfer.Destination.SizeBytes) {
		return PublicationReceiptRef{}, errStale("transfer evidence does not match")
	}
	var receipt PublicationReceiptRef
	err := p.DB.Write(ctx, func(tx *sql.Tx) error {
		if err := p.checkSelection(ctx, tx, req); err != nil {
			return err
		}
		if err := checkFence(ctx, tx, req); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO fileplace_file_operation
			(id, revision, work_kind, state, authority_id, source_root, source_path, destination_root, destination_path, created_at, updated_at)
			VALUES (?, 1, ?, 'committed', ?, ?, ?, ?, ?, strftime('%s','now'), strftime('%s','now'))
			ON CONFLICT (id) DO UPDATE SET revision = fileplace_file_operation.revision + 1,
				state = 'committed', destination_root = excluded.destination_root,
				destination_path = excluded.destination_path
			WHERE fileplace_file_operation.state IN ('pending', 'accepted', 'committed')
			  AND (fileplace_file_operation.authority_id = excluded.authority_id OR excluded.authority_id = 0)`,
			req.OperationID, req.WorkKind, req.AuthorityID, string(req.Source.RootID), req.Source.RelativePath,
			string(req.Destination.RootID), req.Destination.RelativePath)
		if err != nil {
			return err
		}
		rows, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if rows != 1 {
			return errStale("operation state or authority changed")
		}
		now := p.Now().Unix()
		var ordinal int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(ordinal), 0) FROM fileplace_effect_step WHERE operation_id = ?`, req.OperationID).
			Scan(&ordinal); err != nil {
			return err
		}
		for i := range result.BinEntries {
			bin := &result.BinEntries[i]
			binRes, err := tx.ExecContext(ctx, `INSERT INTO fileplace_bin_entry
				(revision, root_id, relative_path, original_path, file_id, slot_id, size_bytes, sha256, origin, preserved_at, state)
				VALUES (1, ?, ?, ?, ?, NULL, ?, ?, 'preserved', ?, 'present')`,
				string(req.Destination.RootID), bin.RelativePath, bin.OriginalPath, req.FileID, bin.SizeBytes, bin.SHA256, now)
			if err != nil {
				return err
			}
			bin.BinEntryID, err = binRes.LastInsertId()
			if err != nil {
				return err
			}
			binRes, err = tx.ExecContext(ctx, `INSERT INTO fileplace_bin_receipt
				(bin_entry_id, operation_id, sha256, created_at) VALUES (?, ?, ?, ?)`,
				bin.BinEntryID, req.OperationID, bin.SHA256, now)
			if err != nil {
				return err
			}
			bin.ID, err = binRes.LastInsertId()
			if err != nil {
				return err
			}
			if i == 0 && result.preserveStepID != 0 {
				if _, err := tx.ExecContext(ctx, `UPDATE fileplace_effect_step
					SET state = 'applied', result_sha256 = ?, observed_at = ? WHERE id = ?`,
					bin.SHA256, now, result.preserveStepID); err != nil {
					return err
				}
				continue
			}
			ordinal++
			if _, err := tx.ExecContext(ctx, `INSERT INTO fileplace_effect_step
				(operation_id, ordinal, revision, kind, state, authority_id, source_root, source_path,
				 destination_root, destination_path, input_sha256, result_sha256, accepted_at, observed_at)
				VALUES (?, ?, 1, 'preserve', 'applied', ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				req.OperationID, ordinal, req.AuthorityID, string(req.Source.RootID), bin.OriginalPath,
				string(req.Destination.RootID), bin.RelativePath, bin.SHA256, bin.SHA256, now, now); err != nil {
				return err
			}
		}
		var transferMode string
		if result.Transfer != nil {
			transferMode = result.Transfer.Mode
		}
		insert, err := tx.ExecContext(ctx, `INSERT INTO fileplace_publication_receipt
			(operation_id, work_kind, file_id, source_root, source_path, destination_root, destination_path,
			 transfer_mode, bytes_read, bytes_written, source_sha256, destination_sha256, state, verified_at, committed_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'verified', strftime('%s','now'), strftime('%s','now'))`,
			req.OperationID, req.WorkKind, req.FileID, string(req.Source.RootID), req.Source.RelativePath,
			string(req.Destination.RootID), req.Destination.RelativePath, transferMode,
			bytesOf(*result, true), bytesOf(*result, false), nilIfEmpty(shaOf(*result, true)), nilIfEmpty(shaOf(*result, false)))
		if err != nil {
			return err
		}
		receipt.ID, err = insert.LastInsertId()
		if err != nil {
			return err
		}
		receipt.SHA256 = receiptDigest(req, *result)
		if _, err := tx.ExecContext(ctx, `UPDATE fileplace_publication_receipt
			SET sha256 = ? WHERE id = ?`, receipt.SHA256, receipt.ID); err != nil {
			return err
		}
		for _, bin := range result.BinEntries {
			if _, err := tx.ExecContext(ctx, `INSERT INTO fileplace_publication_preservation
				(receipt_id, bin_receipt_id) VALUES (?, ?) ON CONFLICT DO NOTHING`, receipt.ID, bin.ID); err != nil {
				return err
			}
		}
		stepKind := "publish"
		if req.WorkKind == WorkRename {
			stepKind = "rename"
		}
		if result.publishStepID != 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE fileplace_effect_step
				SET state = 'applied', result_sha256 = ?, observed_at = ? WHERE id = ?`,
				nilIfEmpty(shaOf(*result, false)), now, result.publishStepID); err != nil {
				return err
			}
		} else {
			ordinal++
			if _, err := tx.ExecContext(ctx, `INSERT INTO fileplace_effect_step
				(operation_id, ordinal, revision, kind, state, authority_id, source_root, source_path,
				 destination_root, destination_path, input_sha256, result_sha256, accepted_at, observed_at)
				VALUES (?, ?, 1, ?, 'applied', ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				req.OperationID, ordinal, stepKind, req.AuthorityID, string(req.Source.RootID), req.Source.RelativePath,
				string(req.Destination.RootID), req.Destination.RelativePath, receipt.SHA256,
				nilIfEmpty(shaOf(*result, false)), now, now); err != nil {
				return err
			}
		}
		if req.WorkKind == WorkRename && req.FileID != nil {
			res, err := tx.ExecContext(ctx, `UPDATE file SET root_key = ?, relative_path = ? WHERE id = ?`,
				string(req.Destination.RootID), req.Destination.RelativePath, *req.FileID)
			if err != nil {
				return err
			}
			if moved, err := res.RowsAffected(); err != nil {
				return err
			} else if moved != 1 {
				return errStale("registered file changed")
			}
		}
		if req.FileID != nil {
			var selectionID, selectionRevision, selectedFileID any
			if req.Selection != nil {
				selectionID = req.Selection.SelectionID
				selectionRevision = req.Selection.SelectionRevision
				selectedFileID = req.Selection.SelectedFileID
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO library_publication_link
				(receipt_id, operation_id, file_id, selection_id, selection_revision, selected_file_id, evidence_sha256, committed_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, strftime('%s','now'))
				ON CONFLICT (receipt_id) DO NOTHING`,
				receipt.ID, req.OperationID, *req.FileID, selectionID, selectionRevision, selectedFileID, receipt.SHA256); err != nil {
				return err
			}
		}
		return nil
	})
	return receipt, err
}

// checkSelection refuses a selected import whose selected work advanced, is
// no longer in a runnable state, or whose admission is not admitted.
func (p *Placer) checkSelection(ctx context.Context, tx *sql.Tx, req Request) error {
	if req.Selection == nil {
		return nil
	}
	var revision int64
	var state string
	err := tx.QueryRowContext(ctx, `SELECT revision, state FROM selected_work WHERE id = ?`, req.Selection.SelectionID).
		Scan(&revision, &state)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil {
		if revision != req.Selection.SelectionRevision {
			return errStale("selection revision changed")
		}
		switch state {
		case "failed", "removed":
			return errStale("selection is " + state)
		}
	}
	if req.Selection.AdmissionID > 0 {
		var decision string
		err := tx.QueryRowContext(ctx, `SELECT decision FROM member_admission
			WHERE selected_work_id = ? AND observation_id = ?`,
			req.Selection.SelectionID, req.Selection.AdmissionID).Scan(&decision)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil && decision != "admitted" {
			return errStale("admission is " + decision)
		}
	}
	return nil
}

// checkFence refuses a placement while another accepted effect owns the same
// selection revision.
func checkFence(ctx context.Context, tx *sql.Tx, req Request) error {
	if req.Selection == nil {
		return nil
	}
	var operationID, stepID int64
	var state string
	err := tx.QueryRowContext(ctx, `SELECT f.operation_id, f.step_id, f.state
		FROM library_fence_entry e JOIN library_effect_fence f ON f.fence_entry_id = e.id
		WHERE e.resource_kind = 'selection' AND e.local_id = ? AND e.expected_revision = ?
		  AND f.state IN ('accepted', 'unknown')
		LIMIT 1`, req.Selection.SelectionID, req.Selection.SelectionRevision).
		Scan(&operationID, &stepID, &state)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if operationID == req.OperationID {
		return nil
	}
	return errConflict("another effect still owns this selection")
}

func nilIfEmpty(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func bytesOf(result Result, source bool) uint64 {
	if result.Transfer == nil {
		return 0
	}
	if source {
		return uint64(result.Transfer.Source.SizeBytes)
	}
	return result.Transfer.BytesWritten
}

func shaOf(result Result, source bool) string {
	if result.Transfer == nil {
		return ""
	}
	if source {
		return result.Transfer.Source.SHA256
	}
	return result.Transfer.Destination.SHA256
}

func receiptDigest(req Request, result Result) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d|%s|%s|%s|%s|%s", req.OperationID, req.WorkKind,
		req.Source.RelativePath, req.Destination.RelativePath, shaOf(result, true), shaOf(result, false))))
	return hex.EncodeToString(sum[:])
}

func reasonOf(err error) Reason {
	if reason, ok := ReasonOf(err); ok {
		return reason
	}
	return Reason{Code: ReasonUnavailable}
}

// readOnly reports the permission failures a destination root gives when the
// operator cannot write it; the source is still intact.
func readOnly(err error) bool {
	return errors.Is(err, syscall.EROFS) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM)
}

func observe(root *os.Root, id RootID, relative string) (FileIdentity, error) {
	info, err := root.Stat(relative)
	if err != nil {
		return FileIdentity{}, err
	}
	return identityOf(info, id, relative), nil
}

func digest(root *os.Root, relative string) (string, error) {
	f, err := root.Open(relative)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func mkdirAll(root *os.Root, dir string) error {
	if dir == "." || dir == "" {
		return nil
	}
	return root.MkdirAll(dir, 0o755)
}

// copyFile writes the payload and publishes it without replacing an existing
// destination: an O_EXCL create when hardlinks are unavailable, else a unique
// staging file linked into place and then removed.
func copyFile(root *os.Root, src, dst string, hardlinkSupported bool) error {
	in, err := root.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	if !hardlinkSupported {
		out, err := root.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		created := true
		cleanup := func() {
			_ = out.Close()
			if created {
				_ = root.Remove(dst)
			}
		}
		if _, err := io.Copy(out, in); err != nil {
			cleanup()
			return err
		}
		if err := out.Sync(); err != nil {
			cleanup()
			return err
		}
		if err := out.Close(); err != nil {
			created = false
			return err
		}
		return syncDir(root, filepath.ToSlash(filepath.Dir(dst)))
	}
	staging := dst + ".boxset-" + uniqueToken() + ".tmp"
	cleanStaging(root, filepath.Dir(staging), filepath.Base(dst))
	out, err := root.OpenFile(staging, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	cleanup := func() { _ = root.Remove(staging) }
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		cleanup()
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		cleanup()
		return err
	}
	if err := out.Close(); err != nil {
		cleanup()
		return err
	}
	if err := root.Link(staging, dst); err != nil {
		cleanup()
		if errors.Is(err, fs.ErrExist) {
			return ErrConflict
		}
		return err
	}
	_ = root.Remove(staging)
	return syncDir(root, filepath.ToSlash(filepath.Dir(dst)))
}

// uniqueToken returns a random per-operation suffix, falling back to the
// process id and clock only when the platform random source fails.
func uniqueToken() string {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 36) + "-" + strconv.Itoa(os.Getpid())
	}
	return hex.EncodeToString(raw[:])
}

// cleanStaging removes stale staging files a previous interrupted copy of the
// same destination left behind.
func cleanStaging(root *os.Root, dir, base string) {
	dirFile, err := root.Open(dir)
	if err != nil {
		return
	}
	entries, err := dirFile.ReadDir(-1)
	_ = dirFile.Close()
	if err != nil {
		return
	}
	prefix := base + ".boxset-"
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, prefix) && strings.HasSuffix(name, ".tmp") {
			_ = root.Remove(filepath.Join(dir, name))
		}
	}
}

func syncDir(root *os.Root, dir string) error {
	if dir == "." || dir == "" {
		dir = "."
	}
	f, err := root.Open(dir)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return f.Sync()
}

func probeHardlink(root *os.Root) string {
	name := fmt.Sprintf(".boxset-link-%d", os.Getpid())
	if err := root.WriteFile(name, []byte("x"), 0o600); err != nil {
		return "unknown"
	}
	defer func() { _ = root.Remove(name) }()
	link := name + ".l"
	if err := root.Link(name, link); err != nil {
		return "unsupported"
	}
	_ = root.Remove(link)
	return "supported"
}

func freeBytes(path string) int64 {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return -1
	}
	return int64(st.Bavail) * int64(st.Bsize)
}

// splitComponents is used by tests and by callers that need the exact path
// components without a lexical join.
var _ = strings.Split
