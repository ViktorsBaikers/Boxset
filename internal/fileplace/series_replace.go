// SPDX-License-Identifier: GPL-3.0

package fileplace

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
)

// Split/merge replacement (AC-015): two single-episode files upgrade to one
// combined file, or one combined file is replaced by two singles. The
// complete affected fence is validated before any physical effect, new files
// publish and verify beside the still-live old files, episode links commit
// only after verification, and only then are the old destinations preserved
// into the bin (never deleted). An interruption at any barrier leaves either
// the complete old set or the complete new set linked, with every prior byte
// still on disk, and ReconcileSeriesReplacement finishes or holds that exact
// state from the filesystem alone.

// Replacement directions.
const (
	ReplaceMerge = "merge" // two singles -> one combined
	ReplaceSplit = "split" // one combined -> two singles
)

// Barrier phases a replacement stops at, in protocol order. A barrier error
// simulates an interruption: the caller gets no ack and must reconcile.
const (
	ReplaceBeforePublish = "before_publish"
	ReplaceAfterPublish  = "after_publish"
	ReplaceAfterVerify   = "after_verify"
	ReplaceAfterLink     = "after_link"
	ReplaceAfterPreserve = "after_preserve"
	ReplaceAfterAck      = "after_ack"
)

// SeriesLinkKey names one covered episode part of one slot.
type SeriesLinkKey struct {
	SlotID         int64 `json:"slotId"`
	EpisodeID      int64 `json:"episodeId"`
	RequiredPartID int64 `json:"requiredPartId"`
}

// SeriesLinkAssignment is one committed episode-part -> file link.
type SeriesLinkAssignment struct {
	Key        SeriesLinkKey `json:"key"`
	RootID     RootID        `json:"rootId"`
	Path       string        `json:"path"`
	SizeBytes  int64         `json:"sizeBytes"`
	SHA256     string        `json:"sha256"`
	ReceiptSHA string        `json:"receiptSha256,omitempty"`
}

// SeriesReplacedFile is one new file of a replacement set.
type SeriesReplacedFile struct {
	OperationID    int64
	Source         PathRef
	Destination    PathRef
	SourceIdentity FileIdentity
	Links          []SeriesLinkKey
}

// SeriesRetiredFile is one old file a replacement retires into the bin.
type SeriesRetiredFile struct {
	Path     PathRef
	Identity FileIdentity // expected size and digest of the old bytes
	Links    []SeriesLinkKey
}

// SeriesReplaceRequest is one whole split/merge replacement. Selection is
// the checked binding every new file publishes under. LinkCommit, when set,
// durably commits the new assignments; it must be idempotent because
// reconciliation replays it after a lost ack.
type SeriesReplaceRequest struct {
	Direction  string
	Selection  *SelectionBinding
	Mode       string
	NewFiles   []SeriesReplacedFile
	OldFiles   []SeriesRetiredFile
	LinkCommit func(ctx context.Context, assignments []SeriesLinkAssignment) error
	Barrier    func(phase string) error
}

// SeriesReplaceResult is the outcome of a replacement or its reconciliation.
type SeriesReplaceResult struct {
	Direction string                 `json:"direction"`
	State     string                 `json:"state"` // "replaced" or "old_intact"
	Links     []SeriesLinkAssignment `json:"links"`
	Receipts  []string               `json:"receipts"`
	Binned    []BinReceiptRef        `json:"binned,omitempty"`
}

func (r SeriesReplaceRequest) barrier(phase string) error {
	if r.Barrier == nil {
		return nil
	}
	if err := r.Barrier(phase); err != nil {
		return fmt.Errorf("fileplace: series replacement stopped at %s: %w", phase, err)
	}
	return nil
}

func linkKeyLess(a, b SeriesLinkKey) bool {
	if a.SlotID != b.SlotID {
		return a.SlotID < b.SlotID
	}
	if a.EpisodeID != b.EpisodeID {
		return a.EpisodeID < b.EpisodeID
	}
	return a.RequiredPartID < b.RequiredPartID
}

func sortedLinks(keys []SeriesLinkKey) []SeriesLinkKey {
	out := append([]SeriesLinkKey(nil), keys...)
	sort.Slice(out, func(i, j int) bool { return linkKeyLess(out[i], out[j]) })
	return out
}

// validateSeriesReplace proves the whole fence before any effect: shape,
// coverage equality, distinct rooted paths, one root revision, known bytes.
func validateSeriesReplace(req SeriesReplaceRequest) error {
	switch req.Direction {
	case ReplaceMerge:
		if len(req.OldFiles) != 2 || len(req.NewFiles) != 1 {
			return errInvalid("direction", "merge needs two old singles and one new combined file")
		}
	case ReplaceSplit:
		if len(req.OldFiles) != 1 || len(req.NewFiles) != 2 {
			return errInvalid("direction", "split needs one old combined file and two new singles")
		}
	default:
		return errInvalid("direction", "unknown replacement direction")
	}
	paths := map[string]bool{}
	rootID, revision := RootID(""), int64(0)
	claimRoot := func(ref PathRef) error {
		if !relativeInside(ref.RelativePath) {
			return errInvalid("path", "must stay relative")
		}
		if ref.RootID == "" {
			return errInvalid("root", "path needs a root")
		}
		if rootID == "" {
			rootID, revision = ref.RootID, ref.RootRevision
		} else if ref.RootID != rootID || ref.RootRevision != revision {
			return errInvalid("root", "replacement set must share one root revision")
		}
		return nil
	}
	claimPath := func(ref PathRef) error {
		key := string(ref.RootID) + "\x00" + filepath.ToSlash(ref.RelativePath)
		if paths[key] {
			return errConflict("replacement paths must be distinct")
		}
		paths[key] = true
		return nil
	}
	ops := map[int64]bool{}
	for _, f := range req.NewFiles {
		if err := claimRoot(f.Source); err != nil {
			return err
		}
		if err := claimRoot(f.Destination); err != nil {
			return err
		}
		if filepath.ToSlash(f.Source.RelativePath) == filepath.ToSlash(f.Destination.RelativePath) {
			return errInvalid("path", "source and destination must differ")
		}
		if err := claimPath(f.Source); err != nil {
			return err
		}
		if err := claimPath(f.Destination); err != nil {
			return err
		}
		if f.OperationID <= 0 || ops[f.OperationID] {
			return errInvalid("operationId", "each new file needs a distinct operation")
		}
		ops[f.OperationID] = true
		if f.SourceIdentity.SizeBytes <= 0 || f.SourceIdentity.SHA256 == "" {
			return errInvalid("sourceIdentity", "new file bytes must be known before effects")
		}
		if len(f.Links) == 0 {
			return errInvalid("links", "each new file needs episode links")
		}
	}
	for _, f := range req.OldFiles {
		if err := claimRoot(f.Path); err != nil {
			return err
		}
		if err := claimPath(f.Path); err != nil {
			return err
		}
		if f.Identity.SizeBytes <= 0 || f.Identity.SHA256 == "" {
			return errInvalid("identity", "old file bytes must be known before effects")
		}
		if len(f.Links) == 0 {
			return errInvalid("links", "each old file needs episode links")
		}
	}
	var oldKeys, newKeys []SeriesLinkKey
	for _, f := range req.OldFiles {
		oldKeys = append(oldKeys, f.Links...)
	}
	for _, f := range req.NewFiles {
		newKeys = append(newKeys, f.Links...)
	}
	oldKeys, newKeys = sortedLinks(oldKeys), sortedLinks(newKeys)
	if len(oldKeys) != len(newKeys) {
		return errConflict("replacement coverage differs")
	}
	seen := map[SeriesLinkKey]bool{}
	for i := range oldKeys {
		if oldKeys[i] != newKeys[i] {
			return errConflict("replacement coverage differs")
		}
		if seen[oldKeys[i]] {
			return errConflict("duplicate episode link in replacement set")
		}
		seen[oldKeys[i]] = true
	}
	return nil
}

func (p *Placer) seriesReplaceRoot(req SeriesReplaceRequest) (*os.Root, RootID, string, error) {
	var ref PathRef
	if len(req.NewFiles) > 0 {
		ref = req.NewFiles[0].Destination
	} else {
		ref = req.OldFiles[0].Path
	}
	path, revision, ok := p.Roots.Lookup(ref.RootID)
	if !ok || ref.RootRevision != revision {
		return nil, "", "", errStale("root changed")
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, "", "", errUnavailable("root unavailable")
	}
	return root, ref.RootID, path, nil
}

// verifySeriesFile hashes one rooted file and compares the expected size and
// digest. A missing file reports ok=false with no error.
func verifySeriesFile(root *os.Root, rootID RootID, relative string, size int64, sha string) (bool, error) {
	rel := filepath.ToSlash(relative)
	if _, err := root.Stat(rel); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, errUnavailable("file unavailable")
	}
	info, err := observe(root, rootID, rel)
	if err != nil {
		return false, errUnavailable("file unavailable")
	}
	if info.SizeBytes != size {
		return false, nil
	}
	sum, err := digest(root, rel)
	if err != nil {
		return false, errUnavailable("file unreadable")
	}
	return sum == sha, nil
}

func (p *Placer) seriesAssignments(req SeriesReplaceRequest, receipts map[string]string) []SeriesLinkAssignment {
	var out []SeriesLinkAssignment
	for _, f := range req.NewFiles {
		// Receipts are keyed by destination path; fall back to the verified
		// source digest (the bytes are identical by construction).
		receipt := receipts[filepath.ToSlash(f.Destination.RelativePath)]
		if receipt == "" {
			receipt = f.SourceIdentity.SHA256
		}
		for _, k := range f.Links {
			out = append(out, SeriesLinkAssignment{
				Key: k, RootID: f.Destination.RootID, Path: filepath.ToSlash(f.Destination.RelativePath),
				SizeBytes: f.SourceIdentity.SizeBytes, SHA256: f.SourceIdentity.SHA256, ReceiptSHA: receipt,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return linkKeyLess(out[i].Key, out[j].Key) })
	return out
}

func (p *Placer) seriesOldAssignments(req SeriesReplaceRequest) []SeriesLinkAssignment {
	var out []SeriesLinkAssignment
	for _, f := range req.OldFiles {
		for _, k := range f.Links {
			out = append(out, SeriesLinkAssignment{
				Key: k, RootID: f.Path.RootID, Path: filepath.ToSlash(f.Path.RelativePath),
				SizeBytes: f.Identity.SizeBytes, SHA256: f.Identity.SHA256, ReceiptSHA: f.Identity.SHA256,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return linkKeyLess(out[i].Key, out[j].Key) })
	return out
}

// binSeriesOld preserves every old destination that is still in place into
// the bin (verified bytes only, never a delete). An old path already gone is
// accepted only when its exact bytes are found in the bin, which is how a
// resumed reconciliation proves an earlier preservation actually happened.
func (p *Placer) binSeriesOld(root *os.Root, req SeriesReplaceRequest) ([]BinReceiptRef, error) {
	var binned []BinReceiptRef
	for _, f := range req.OldFiles {
		rel := filepath.ToSlash(f.Path.RelativePath)
		ok, err := verifySeriesFile(root, f.Path.RootID, rel, f.Identity.SizeBytes, f.Identity.SHA256)
		if err != nil {
			return binned, err
		}
		if !ok {
			if _, statErr := root.Stat(rel); statErr == nil {
				return binned, errStale("old media changed before preservation")
			}
			found, binErr := seriesBytesInBin(root, f.Identity.SizeBytes, f.Identity.SHA256)
			if binErr != nil {
				return binned, binErr
			}
			if !found {
				return binned, errStale("old media missing before preservation")
			}
			continue
		}
		name, err := plannedBin(root, rel, p.Now())
		if err != nil {
			return binned, errBin("bin name unavailable")
		}
		bin, err := p.preserve(root, Request{}, preservationPlan{dst: rel, name: name, digest: f.Identity.SHA256, size: f.Identity.SizeBytes})
		if err != nil {
			return binned, err
		}
		binned = append(binned, bin)
	}
	return binned, nil
}

func seriesBytesInBin(root *os.Root, size int64, sha string) (bool, error) {
	dir, err := root.Open(BinDirectory)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, errUnavailable("bin unavailable")
	}
	defer func() { _ = dir.Close() }()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return false, errUnavailable("bin unavailable")
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		rel := BinDirectory + "/" + e.Name()
		ok, err := verifySeriesFile(root, "", rel, size, sha)
		if err != nil {
			continue
		}
		if ok {
			return true, nil
		}
	}
	return false, nil
}

// ReplaceSeriesFiles publishes a whole split/merge set: fence first, publish
// and verify every new file beside the live old files, commit links, then
// preserve the old files into the bin. It never deletes media.
func (p *Placer) ReplaceSeriesFiles(ctx context.Context, req SeriesReplaceRequest) (SeriesReplaceResult, error) {
	if p == nil || p.Roots == nil {
		return SeriesReplaceResult{}, errUnavailable("placer not composed")
	}
	if err := ctx.Err(); err != nil {
		return SeriesReplaceResult{}, err
	}
	if err := validateSeriesReplace(req); err != nil {
		return SeriesReplaceResult{}, err
	}
	root, rootID, _, err := p.seriesReplaceRoot(req)
	if err != nil {
		return SeriesReplaceResult{}, err
	}
	defer func() { _ = root.Close() }()

	// Fence proof before any effect: every old file still holds its exact
	// bytes and every new source holds its planned bytes.
	for _, f := range req.OldFiles {
		ok, err := verifySeriesFile(root, rootID, f.Path.RelativePath, f.Identity.SizeBytes, f.Identity.SHA256)
		if err != nil {
			return SeriesReplaceResult{}, err
		}
		if !ok {
			return SeriesReplaceResult{}, errStale("old media changed")
		}
	}
	for _, f := range req.NewFiles {
		ok, err := verifySeriesFile(root, rootID, f.Source.RelativePath, f.SourceIdentity.SizeBytes, f.SourceIdentity.SHA256)
		if err != nil {
			return SeriesReplaceResult{}, err
		}
		if !ok {
			return SeriesReplaceResult{}, errStale("new source changed")
		}
	}
	if err := req.barrier(ReplaceBeforePublish); err != nil {
		return SeriesReplaceResult{}, err
	}

	receipts := map[string]string{}
	for _, f := range req.NewFiles {
		placed, err := p.Place(ctx, Request{
			OperationID: f.OperationID, WorkKind: WorkImport, Selection: req.Selection,
			Source: f.Source, Destination: f.Destination,
			SourceIdentity: f.SourceIdentity, Mode: req.Mode,
		})
		if err != nil {
			return SeriesReplaceResult{}, err
		}
		if placed.Transfer == nil || placed.Transfer.Destination.SHA256 != f.SourceIdentity.SHA256 {
			return SeriesReplaceResult{}, errStale("published bytes do not match plan")
		}
		receipt := placed.Transfer.Destination.SHA256
		if placed.Publication != nil {
			receipt = placed.Publication.SHA256
		}
		receipts[filepath.ToSlash(f.Destination.RelativePath)] = receipt
	}
	if err := req.barrier(ReplaceAfterPublish); err != nil {
		return SeriesReplaceResult{}, err
	}
	for _, f := range req.NewFiles {
		ok, err := verifySeriesFile(root, rootID, f.Destination.RelativePath, f.SourceIdentity.SizeBytes, f.SourceIdentity.SHA256)
		if err != nil {
			return SeriesReplaceResult{}, err
		}
		if !ok {
			return SeriesReplaceResult{}, errStale("published media failed verification")
		}
	}
	if err := req.barrier(ReplaceAfterVerify); err != nil {
		return SeriesReplaceResult{}, err
	}

	assignments := p.seriesAssignments(req, receipts)
	if req.LinkCommit != nil {
		if err := req.LinkCommit(ctx, assignments); err != nil {
			return SeriesReplaceResult{}, fmt.Errorf("fileplace: series replacement link commit: %w", err)
		}
	}
	if err := req.barrier(ReplaceAfterLink); err != nil {
		return SeriesReplaceResult{}, err
	}

	binned, err := p.binSeriesOld(root, req)
	if err != nil {
		return SeriesReplaceResult{}, err
	}
	if err := req.barrier(ReplaceAfterPreserve); err != nil {
		return SeriesReplaceResult{}, err
	}

	result := SeriesReplaceResult{Direction: req.Direction, State: "replaced", Links: assignments, Binned: binned}
	for _, f := range req.NewFiles {
		result.Receipts = append(result.Receipts, receipts[filepath.ToSlash(f.Destination.RelativePath)])
	}
	if err := req.barrier(ReplaceAfterAck); err != nil {
		return result, err
	}
	return result, nil
}

// ReconcileSeriesReplacement finishes or holds an interrupted replacement
// from the filesystem alone. Complete verified new files win: links commit
// (idempotent replay) and old media is binned. Otherwise, when every old
// file is intact, the old links stand and nothing is touched.
func (p *Placer) ReconcileSeriesReplacement(ctx context.Context, req SeriesReplaceRequest) (SeriesReplaceResult, error) {
	if p == nil || p.Roots == nil {
		return SeriesReplaceResult{}, errUnavailable("placer not composed")
	}
	if err := ctx.Err(); err != nil {
		return SeriesReplaceResult{}, err
	}
	if err := validateSeriesReplace(req); err != nil {
		return SeriesReplaceResult{}, err
	}
	root, rootID, _, err := p.seriesReplaceRoot(req)
	if err != nil {
		return SeriesReplaceResult{}, err
	}
	defer func() { _ = root.Close() }()

	newComplete := true
	for _, f := range req.NewFiles {
		ok, err := verifySeriesFile(root, rootID, f.Destination.RelativePath, f.SourceIdentity.SizeBytes, f.SourceIdentity.SHA256)
		if err != nil {
			return SeriesReplaceResult{}, err
		}
		if !ok {
			newComplete = false
			break
		}
	}
	if !newComplete {
		for _, f := range req.OldFiles {
			ok, err := verifySeriesFile(root, rootID, f.Path.RelativePath, f.Identity.SizeBytes, f.Identity.SHA256)
			if err != nil {
				return SeriesReplaceResult{}, err
			}
			if !ok {
				return SeriesReplaceResult{}, errStale("replacement neither published nor intact; manual review needed")
			}
		}
		return SeriesReplaceResult{Direction: req.Direction, State: "old_intact", Links: p.seriesOldAssignments(req)}, nil
	}

	assignments := p.seriesAssignments(req, nil)
	if req.LinkCommit != nil {
		if err := req.LinkCommit(ctx, assignments); err != nil {
			return SeriesReplaceResult{}, fmt.Errorf("fileplace: series replacement link commit: %w", err)
		}
	}
	binned, err := p.binSeriesOld(root, req)
	if err != nil {
		return SeriesReplaceResult{}, err
	}
	result := SeriesReplaceResult{Direction: req.Direction, State: "replaced", Links: assignments, Binned: binned}
	for _, f := range req.NewFiles {
		result.Receipts = append(result.Receipts, f.SourceIdentity.SHA256)
	}
	return result, nil
}
