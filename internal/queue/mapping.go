package queue

// Verified remote-to-root path mapping and real transfer capacity. A claimed
// remote prefix is only a suggestion: it becomes transfer authority solely
// when the current rooted source identity, destination root revision,
// capabilities and headroom all agree through the fileplace registry's real
// directory handles. No qualified client custody producer exists yet (the
// drivers expose only an unbound remote content-path string), so a mapping
// claimed for a remote client is held with custody_unavailable instead of
// being promoted by prefix matching. A changed or inaccessible root holds
// only the mapping that names it; unrelated mappings keep verifying.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
)

// Mapping states. Only verified may feed a transfer.
const (
	MappingSuggested   = "suggested"
	MappingVerified    = "verified"
	MappingConflict    = "conflict"
	MappingUnavailable = "unavailable"
	MappingInvalid     = "invalid"
)

// MappingReason is one structured hold code with its field (P-10).
type MappingReason struct {
	Code  string `json:"code"`
	Field string `json:"field"`
}

// MappingRequest claims one remote file renders under one local root and
// publishes into another (or the same) root. ClientID names a remote-client
// custody claim; empty means the source is rooted-local output already
// inside SourceRoot. Expected revisions and size, when positive, pin the
// observation the caller verified against.
type MappingRequest struct {
	ClientID                    string           `json:"clientId,omitempty"`
	RemotePrefix                string           `json:"remotePrefix"`
	RemotePath                  string           `json:"remotePath"`
	SourceRoot                  fileplace.RootID `json:"sourceRoot"`
	DestinationRoot             fileplace.RootID `json:"destinationRoot"`
	DestinationPath             string           `json:"destinationPath"`
	SizeBytes                   int64            `json:"sizeBytes,omitempty"`
	ExpectedSourceRevision      int64            `json:"expectedSourceRevision,omitempty"`
	ExpectedDestinationRevision int64            `json:"expectedDestinationRevision,omitempty"`
}

// MappingDecision is the current verified (or held) mapping. Revisions bind
// the observations it was taken from; RevalidateMapping refuses a stale one.
type MappingDecision struct {
	State            string                 `json:"state"`
	ClientID         string                 `json:"clientId,omitempty"`
	RemotePrefix     string                 `json:"remotePrefix"`
	RemotePath       string                 `json:"remotePath"`
	RelativePath     string                 `json:"relativePath,omitempty"`
	Source           fileplace.PathRef      `json:"source"`
	Destination      fileplace.PathRef      `json:"destination"`
	SourceIdentity   fileplace.FileIdentity `json:"sourceIdentity,omitempty"`
	Mode             string                 `json:"mode,omitempty"`
	RequiredBytes    int64                  `json:"requiredBytes"`
	FreeBytes        int64                  `json:"freeBytes"`
	DatabaseHeadroom string                 `json:"databaseHeadroom"`
	ObservedAt       time.Time              `json:"observedAt"`
	Reasons          []MappingReason        `json:"reasons,omitempty"`
	// request kept for RevalidateMapping.
	request MappingRequest
}

// Verified reports whether the mapping passed every current check.
func (d MappingDecision) Verified() bool { return d.State == MappingVerified }

// Transferable reports whether the real placer can execute this decision
// today. The placer publishes inside one root, so a verified cross-root
// copy mapping is truthful but not yet executable by it.
func (d MappingDecision) Transferable() bool {
	return d.Verified() && d.Source.RootID == d.Destination.RootID && d.Mode != ""
}

// SuggestMapping shapes a claimed remote prefix/path into a relative path.
// It performs no I/O and can never authorize a transfer.
func SuggestMapping(req MappingRequest) MappingDecision {
	d := MappingDecision{
		State: MappingSuggested, ClientID: req.ClientID,
		RemotePrefix: req.RemotePrefix, RemotePath: req.RemotePath,
		DatabaseHeadroom: "unverified", ObservedAt: time.Now().UTC(), request: req,
	}
	bad := func(code, field string) MappingDecision {
		d.State = MappingInvalid
		d.Reasons = []MappingReason{{Code: code, Field: field}}
		return d
	}
	if !strings.HasPrefix(req.RemotePrefix, "/") || strings.Contains(req.RemotePrefix, "..") {
		return bad("remote_prefix_invalid", "remotePrefix")
	}
	if !strings.HasPrefix(req.RemotePath, "/") || !fileplace.Inside(req.RemotePrefix, req.RemotePath) {
		return bad("remote_path_invalid", "remotePath")
	}
	rest, ok := strings.CutPrefix(req.RemotePath, strings.TrimRight(req.RemotePrefix, "/")+"/")
	if !ok || rest == "" {
		return bad("remote_path_invalid", "remotePath")
	}
	if req.SourceRoot == "" || req.DestinationRoot == "" {
		return bad("root_invalid", "sourceRoot")
	}
	if !fileplace.Inside("", req.DestinationPath) {
		return bad("destination_invalid", "destinationPath")
	}
	d.RelativePath = filepath.ToSlash(rest)
	return d
}

// VerifyMapping probes both roots through the registry, takes the actual
// source identity through the rooted handle and prices the transfer against
// the observed free headroom. Any failure holds only this mapping.
func VerifyMapping(ctx context.Context, reg *fileplace.Registry, req MappingRequest) (MappingDecision, error) {
	if err := ctx.Err(); err != nil {
		return MappingDecision{}, err
	}
	d := SuggestMapping(req)
	if d.State == MappingInvalid {
		return d, nil
	}
	// No qualified custody producer exists for a remote client branch: the
	// drivers' content-path string is unbound to any root identity, so a
	// prefix match must not promote it. Hold instead of guessing.
	if req.ClientID != "" {
		d.State = MappingUnavailable
		d.Reasons = []MappingReason{{Code: "custody_unavailable", Field: "clientId"}}
		return d, nil
	}
	hold := func(state, code, field string) MappingDecision {
		d.State = state
		d.Reasons = []MappingReason{{Code: code, Field: field}}
		return d
	}

	srcObs, err := reg.ObserveRoot(ctx, req.SourceRoot)
	// A read-only source root still verifies: placement only reads it. The
	// destination below separately requires a writable, available root.
	if err != nil || (srcObs.State != "available" && srcObs.State != "read_only") {
		return hold(MappingUnavailable, "source_root_unavailable", "sourceRoot"), nil
	}
	dstObs, err := reg.ObserveRoot(ctx, req.DestinationRoot)
	if err != nil || dstObs.State != "available" {
		return hold(MappingUnavailable, "destination_root_unavailable", "destinationRoot"), nil
	}
	if req.ExpectedSourceRevision > 0 && req.ExpectedSourceRevision != srcObs.Revision {
		return hold(MappingConflict, "root_changed", "sourceRoot"), nil
	}
	if req.ExpectedDestinationRevision > 0 && req.ExpectedDestinationRevision != dstObs.Revision {
		return hold(MappingConflict, "root_changed", "destinationRoot"), nil
	}
	if !dstObs.Writable {
		return hold(MappingUnavailable, "destination_not_writable", "destinationRoot"), nil
	}
	if dstObs.BinRename != "same_filesystem" {
		return hold(MappingUnavailable, "bin_unavailable", "destinationRoot"), nil
	}

	identity, err := statRootedFile(reg, req.SourceRoot, srcObs.Revision, d.RelativePath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return hold(MappingUnavailable, "source_not_found", "remotePath"), nil
		}
		return hold(MappingUnavailable, "source_root_unavailable", "sourceRoot"), nil
	}
	identity.InodeStable = identity.InodeStable && srcObs.InodeStable
	if req.SizeBytes > 0 && req.SizeBytes != identity.SizeBytes {
		return hold(MappingConflict, "identity_changed", "sizeBytes"), nil
	}

	sameRoot := req.SourceRoot == req.DestinationRoot
	if !sameRoot {
		if verdict := rootAlias(reg, req, srcObs, dstObs); verdict != "" {
			return hold(MappingConflict, verdict, "destinationRoot"), nil
		}
	}
	mode := fileplace.ModeCopy
	hardlinkOK := sameRoot && srcObs.Hardlink == "supported"
	if hardlinkOK {
		mode = fileplace.ModeHardlink
	}

	// Capacity oracle: the placer's own RequiredSpace, plus the existing
	// destination bytes the bin must preserve before publishing over them.
	needed := fileplace.RequiredSpace(mode, identity.SizeBytes, hardlinkOK)
	if existing, err := statRootedFile(reg, req.DestinationRoot, dstObs.Revision, req.DestinationPath); err == nil {
		needed += existing.SizeBytes
	}
	if dstObs.FreeBytes <= 0 || needed > dstObs.FreeBytes {
		d.RequiredBytes, d.FreeBytes, d.Mode = needed, dstObs.FreeBytes, mode
		return hold(MappingUnavailable, "space_insufficient", "destinationRoot"), nil
	}

	d.State = MappingVerified
	d.Source = fileplace.PathRef{RootID: req.SourceRoot, RootRevision: srcObs.Revision, RelativePath: d.RelativePath}
	d.Destination = fileplace.PathRef{RootID: req.DestinationRoot, RootRevision: dstObs.Revision, RelativePath: filepath.ToSlash(req.DestinationPath)}
	d.SourceIdentity = identity
	d.Mode = mode
	d.RequiredBytes, d.FreeBytes = needed, dstObs.FreeBytes
	d.Reasons = nil
	return d, nil
}

// RevalidateMapping re-probes a verified decision against current roots and
// identity. A stale revision or refreshed source bytes downgrade it to a
// conflict; the caller must verify afresh instead of transferring on it.
func RevalidateMapping(ctx context.Context, reg *fileplace.Registry, d MappingDecision) (MappingDecision, error) {
	if d.State != MappingVerified {
		return d, nil
	}
	req := d.request
	req.ExpectedSourceRevision = d.Source.RootRevision
	req.ExpectedDestinationRevision = d.Destination.RootRevision
	req.SizeBytes = d.SourceIdentity.SizeBytes
	fresh, err := VerifyMapping(ctx, reg, req)
	if err != nil || fresh.State != MappingVerified {
		return fresh, err
	}
	if fileplace.Refreshed(d.SourceIdentity, fresh.SourceIdentity, d.SourceIdentity.InodeStable) {
		fresh.State = MappingConflict
		fresh.Reasons = []MappingReason{{Code: "identity_changed", Field: "remotePath"}}
	}
	return fresh, nil
}

// statRootedFile reads one file's identity through its registered root.
func statRootedFile(reg *fileplace.Registry, id fileplace.RootID, revision int64, relative string) (fileplace.FileIdentity, error) {
	path, current, ok := reg.Lookup(id)
	if !ok {
		return fileplace.FileIdentity{}, fmt.Errorf("%w: unknown root", fs.ErrNotExist)
	}
	if current != revision {
		return fileplace.FileIdentity{}, errors.New("queue: root revision changed")
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return fileplace.FileIdentity{}, err
	}
	defer func() { _ = root.Close() }()
	info, err := root.Stat(filepath.ToSlash(relative))
	if err != nil {
		return fileplace.FileIdentity{}, err
	}
	if !info.Mode().IsRegular() {
		return fileplace.FileIdentity{}, fmt.Errorf("%w: not a regular file", fs.ErrInvalid)
	}
	out := fileplace.FileIdentity{
		Root: id, Relative: filepath.ToSlash(relative),
		SizeBytes: info.Size(), MTimeNS: info.ModTime().UnixNano(),
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Nlink > 0 {
		out.Device, out.Inode, out.InodeStable = uint64(st.Dev), uint64(st.Ino), true
	}
	return out, nil
}

// rootAlias reports aliased_roots when two root ids name one physical
// directory and nested_roots when one registered path contains the other.
func rootAlias(reg *fileplace.Registry, req MappingRequest, srcObs, dstObs fileplace.RootObservation) string {
	srcPath, _, _ := reg.Lookup(req.SourceRoot)
	dstPath, _, _ := reg.Lookup(req.DestinationRoot)
	srcInfo, srcErr := os.Stat(srcPath)
	dstInfo, dstErr := os.Stat(dstPath)
	if srcErr == nil && dstErr == nil && os.SameFile(srcInfo, dstInfo) {
		return "aliased_roots"
	}
	equal := srcPath == dstPath
	if srcObs.Case == "insensitive" || dstObs.Case == "insensitive" {
		equal = strings.EqualFold(srcPath, dstPath)
	}
	if equal {
		return "aliased_roots"
	}
	nested := strings.HasPrefix(dstPath+"/", srcPath+"/") || strings.HasPrefix(srcPath+"/", dstPath+"/")
	if nested {
		return "nested_roots"
	}
	return ""
}
