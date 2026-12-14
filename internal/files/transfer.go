package files

// Truthful transfer admission: one preview of what a transfer would
// actually do and what it would cost, decided from current rooted
// evidence — never from the requested mode alone. A hardlink-only request
// on a root that cannot link is refused, never silently downgraded to a
// copy; a copy is charged its real staging+bin headroom; unknown capacity
// is unknown, never sufficient; a root whose identity changed since the
// preview was taken must be re-admitted before any effect.

import (
	"context"
	"syscall"

	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
)

// Transfer modes a preview can admit.
const (
	TransferHardlink = "hardlink"
	TransferCopy     = "copy"
	TransferRename   = "rename"
	TransferNone     = "none"
)

// AdmissionInput is one requested transfer, before any effect.
type AdmissionInput struct {
	RootPath           string
	SourcePath         string
	DestinationPath    string
	SizeBytes          int64
	RequestedMode      string // auto | hardlink | copy | rename
	HardlinkOnly       bool
	ExpectedRootDigest string // optional: the identity the caller previewed under
}

// TransferPreview is the admitted truth of one transfer: the actual mode
// it would run, the bytes it would additionally allocate, and whether the
// current capacity is known to suffice. Mode none always carries a reason.
type TransferPreview struct {
	Mode              string     `json:"mode"`
	RequestedMode     string     `json:"requestedMode"`
	HardlinkOnly      bool       `json:"hardlinkOnly"`
	Reason            string     `json:"reason,omitempty"`
	SizeBytes         int64      `json:"sizeBytes"`
	RequiredBytes     int64      `json:"requiredBytes"`
	FreeBytes         *int64     `json:"freeBytes,omitempty"`
	Sufficient        bool       `json:"sufficient"`
	SufficientKnown   bool       `json:"sufficientKnown"`
	HardlinkSupported bool       `json:"hardlinkSupported"`
	ObservedAt        int64      `json:"observedAt"`
	RootDigest        string     `json:"rootDigest,omitempty"`
	Diagnosis         PathReport `json:"diagnosis"`
}

// PreviewTransfer diagnoses the root live, reads current free space, and
// admits (or refuses) the requested transfer under that evidence.
func (s *Service) PreviewTransfer(ctx context.Context, in AdmissionInput) (TransferPreview, error) {
	report, err := s.DiagnosePath(ctx, in.RootPath)
	if err != nil {
		return TransferPreview{}, err
	}
	free := freeBytes(in.RootPath)
	if report.State == "unavailable" {
		free = nil
	}
	return Admit(report, free, in), nil
}

// Admit decides one preview from already-observed evidence. It is pure:
// the same diagnosis, capacity and request always yield the same preview,
// so every refusal branch is testable without a filesystem.
func Admit(report PathReport, free *int64, in AdmissionInput) TransferPreview {
	mode := in.RequestedMode
	if mode == "" {
		mode = "auto"
	}
	p := TransferPreview{
		Mode: TransferNone, RequestedMode: mode, HardlinkOnly: in.HardlinkOnly,
		SizeBytes: in.SizeBytes, FreeBytes: free, ObservedAt: report.ObservedAt,
		RootDigest: report.RootDigest, Diagnosis: report,
	}
	hardlinkOK := report.Hardlink == "supported" && report.InodeStable
	p.HardlinkSupported = hardlinkOK

	if report.State == "unavailable" {
		p.Reason = "root_unavailable"
		return p
	}
	if report.State == "read_only" {
		p.Reason = "read_only"
		return p
	}
	if in.ExpectedRootDigest != "" && in.ExpectedRootDigest != report.RootDigest {
		p.Reason = "root_changed"
		return p
	}

	// Capacity gate for a mode that allocates: known free space must cover
	// the charge. Unknown capacity is never sufficient.
	gateCopy := func(reason string) TransferPreview {
		required := fileplace.RequiredSpace(fileplace.ModeCopy, in.SizeBytes, false)
		p.RequiredBytes = required
		if free == nil {
			p.Reason = "capacity_unknown"
			return p
		}
		p.SufficientKnown = true
		if *free < required {
			p.Reason = "insufficient_capacity"
			return p
		}
		p.Mode = TransferCopy
		p.Sufficient = true
		p.Reason = reason
		return p
	}

	switch {
	case in.HardlinkOnly:
		if !hardlinkOK {
			// No silent fallback: hardlink-only on a root that cannot
			// link (or whose inode identity is unknown) is refused even
			// when a copy would fit.
			p.Reason = "hardlink_unavailable"
			return p
		}
		p.Mode, p.Sufficient, p.SufficientKnown = TransferHardlink, true, true
		return p
	case mode == "rename":
		if report.BinRename != "same_filesystem" {
			p.Reason = "rename_cross_filesystem"
			return p
		}
		p.Mode, p.Sufficient, p.SufficientKnown = TransferRename, true, true
		return p
	case mode == "hardlink":
		if !hardlinkOK {
			p.Reason = "hardlink_unavailable"
			return p
		}
		p.Mode, p.Sufficient, p.SufficientKnown = TransferHardlink, true, true
		return p
	case mode == "copy":
		return gateCopy("copied_not_linked")
	default: // auto
		if hardlinkOK {
			p.Mode, p.Sufficient, p.SufficientKnown = TransferHardlink, true, true
			return p
		}
		return gateCopy("copied_not_linked")
	}
}

// TransferOutcome is the truth of one governed transfer: the preview it
// was admitted under, the producer's actual result, and the mode the
// receipt proves actually ran. A copy that ran where a link or move was
// previewed is labelled copied-not-linked and flagged as a fallback —
// never reported as the previewed mode.
type TransferOutcome struct {
	Preview    TransferPreview  `json:"preview"`
	Result     fileplace.Result `json:"result"`
	ActualMode string           `json:"actualMode"`
	Label      string           `json:"label,omitempty"`
	Reason     string           `json:"reason,omitempty"`
	Fallback   bool             `json:"fallback"`
}

// OutcomeFromReceipt derives the actual-mode truth from a producer receipt.
func OutcomeFromReceipt(preview TransferPreview, result fileplace.Result) TransferOutcome {
	o := TransferOutcome{Preview: preview, Result: result, ActualMode: TransferNone}
	if result.Transfer == nil {
		o.Reason = "transfer_blocked"
		if len(result.Reasons) > 0 {
			o.Reason = result.Reasons[0].Code
		}
		return o
	}
	o.ActualMode = result.Transfer.Mode
	switch result.Transfer.Mode {
	case fileplace.ModeCopy:
		o.Label, o.Reason = "copied_not_linked", "copied_not_linked"
		if preview.HardlinkOnly {
			o.Reason = "hardlink_only_fallback"
		}
	case TransferHardlink:
		o.Label = "linked"
	case TransferRename:
		o.Label = "moved"
	case "already_in_place":
		o.Label = "already_in_place"
	default:
		o.Label = result.Transfer.Mode
	}
	o.Fallback = result.Transfer.Mode != "already_in_place" && preview.Mode != result.Transfer.Mode
	return o
}

// PublishTransfer governs one actual transfer: it re-diagnoses the root
// and re-reads current free space immediately before any effect, maps the
// admitted mode onto the sole producer without an auto fallback path for
// link/copy admissions, and reports the receipt's actual mode. A preview
// refusal (including a changed root or insufficient current headroom)
// makes no placement attempt, so source and destination stay untouched.
// Rename admission additionally requires the copy-fallback charge to fit
// current free space before work starts, since the producer may fall back
// to a copy inside the placement.
func (s *Service) PublishTransfer(ctx context.Context, placer *fileplace.Placer, in AdmissionInput, req fileplace.Request) (TransferOutcome, error) {
	if placer == nil {
		return TransferOutcome{}, ErrPlacerUnavailable
	}
	if req.SourceIdentity.SizeBytes > 0 {
		in.SizeBytes = req.SourceIdentity.SizeBytes
	}
	preview, err := s.PreviewTransfer(ctx, in)
	if err != nil {
		return TransferOutcome{}, err
	}
	if preview.Mode == TransferNone {
		return TransferOutcome{Preview: preview, ActualMode: TransferNone, Reason: preview.Reason}, nil
	}
	switch preview.Mode {
	case TransferHardlink:
		// Never ModeAuto: the producer refuses a failed link instead of
		// silently copying, so hardlink-only intent cannot downgrade.
		req.Mode = fileplace.ModeHardlink
	case TransferCopy:
		req.Mode = fileplace.ModeCopy
	case TransferRename:
		if req.WorkKind != fileplace.WorkRename || !req.CanMoveFiles {
			return TransferOutcome{Preview: preview, ActualMode: TransferNone, Reason: "rename_not_admitted"}, nil
		}
		need := fileplace.RequiredSpace(fileplace.ModeCopy, in.SizeBytes, false)
		if preview.FreeBytes == nil {
			return TransferOutcome{Preview: preview, ActualMode: TransferNone, Reason: "capacity_unknown"}, nil
		}
		if *preview.FreeBytes < need {
			return TransferOutcome{Preview: preview, ActualMode: TransferNone, Reason: "insufficient_capacity"}, nil
		}
		req.Mode = fileplace.ModeAuto
	}
	result, err := placer.Place(ctx, req)
	outcome := OutcomeFromReceipt(preview, result)
	if err != nil {
		return outcome, err
	}
	return outcome, nil
}

// freeBytes reads the filesystem's current free bytes for path, or nil
// when the kernel cannot say (unknown, never zero).
func freeBytes(path string) *int64 {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return nil
	}
	if st.Frsize == 0 && st.Bsize == 0 {
		return nil
	}
	unit := int64(st.Frsize)
	if unit == 0 {
		unit = int64(st.Bsize)
	}
	free := int64(st.Bavail) * unit
	return &free
}
