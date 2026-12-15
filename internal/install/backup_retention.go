package install

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Scheduled-backup retention: after a durable scheduled publication, remove
// only the eligible excess of owned scheduled copies. The retain count is the
// caller's committed setting; retention itself never invents one, so a keep
// below one refuses instead of deleting the newest copy too.
//
// Eligibility is decided over the whole owned scheduled cohort, newest
// first. Only a copy that passes its own integrity check, is not named by
// the protected set (a live holder: a pin, a restore test, an in-flight
// read), and sits beyond the newest keep unprotected copies may be removed.
// Manual, pre-migration, invalid, foreign, symlinked and otherwise unknown
// entries are never candidates and never consume a keep slot, so they all
// survive. A copy changed between verification and removal is preserved,
// and an unlink or directory sync whose outcome cannot be confirmed is
// reported reconciling, never counted as a completed deletion.
var ErrRetainInvalid = errors.New("install: retain_invalid")

// RetainResult names every owned scheduled copy by its outcome, each list
// newest first. A token appears in exactly one list.
type RetainResult struct {
	Kept        []string
	Deleted     []string
	Preserved   []string
	Reconciling []string
}

// retentionFS is the filesystem seam of retention, for the same
// fault-injection role backupFS has for publication.
type retentionFS struct {
	namespaceBarrier func() error
	lstat            func(path string) (os.FileInfo, error)
	remove           func(path string) error
	syncDir          func(path string) error
}

var osRetentionFS = retentionFS{
	namespaceBarrier: namespaceBarrier,
	lstat:            os.Lstat,
	remove:           os.Remove,
	syncDir:          syncDir,
}

// RetainScheduledBackups removes eligible scheduled excess in l's backups
// directory, keeping the newest keep unprotected valid copies. protected
// names scheduled-copy tokens a live holder still needs; they survive
// without consuming a keep slot.
func RetainScheduledBackups(ctx context.Context, l Layout, keep int, protected map[string]bool) (RetainResult, error) {
	return retainScheduledBackups(ctx, osRetentionFS, l, keep, protected)
}

func retainScheduledBackups(ctx context.Context, fsys retentionFS, l Layout, keep int, protected map[string]bool) (RetainResult, error) {
	if keep < 1 {
		return RetainResult{}, fmt.Errorf("%w: keep %d", ErrRetainInvalid, keep)
	}
	if err := fsys.namespaceBarrier(); err != nil {
		return RetainResult{}, err
	}
	dir := l.Backups()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return RetainResult{}, nil
		}
		return RetainResult{}, fmt.Errorf("install: retention_scan: %w", err)
	}
	type candidate struct {
		token string
		path  string
		info  os.FileInfo
	}
	var candidates []candidate
	for _, e := range entries {
		name := e.Name()
		m := scheduledBackupName.FindStringSubmatch(name)
		if m == nil || !e.Type().IsRegular() {
			continue
		}
		info, err := fsys.lstat(filepath.Join(dir, name))
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		candidates = append(candidates, candidate{
			token: strings.TrimSuffix(name, ".db"),
			path:  filepath.Join(dir, name),
			info:  info,
		})
	}
	if len(candidates) > backupExamineLimit {
		// A cohort too large to verify whole cannot prove which copies are
		// excess; deleting from a partial view could remove a kept copy.
		return RetainResult{}, fmt.Errorf("install: retention_scan: %d scheduled copies exceed the %d examination bound", len(candidates), backupExamineLimit)
	}
	slices.SortFunc(candidates, func(a, b candidate) int {
		if c := b.info.ModTime().Compare(a.info.ModTime()); c != 0 {
			return c
		}
		return strings.Compare(b.token, a.token)
	})

	var result RetainResult
	slots := keep
	for _, c := range candidates {
		// The protected set is re-read for this copy right before its
		// outcome is decided: the reserve check precedes any removal.
		if protected[c.token] {
			result.Preserved = append(result.Preserved, c.token)
			continue
		}
		record, err := inspectBackupFile(ctx, c.path, c.token, BackupScheduled)
		if err != nil || record.Validation != BackupValid {
			result.Preserved = append(result.Preserved, c.token)
			continue
		}
		if slots > 0 {
			slots--
			result.Kept = append(result.Kept, c.token)
			continue
		}
		// Eligible excess: confirm the exact file verified is still the
		// file about to be unlinked, then unlink and flush the directory.
		// Anything unconfirmed is reconciling, never a deletion.
		now, err := fsys.lstat(c.path)
		if err != nil || now.Size() != c.info.Size() || !now.ModTime().Equal(c.info.ModTime()) {
			result.Preserved = append(result.Preserved, c.token)
			continue
		}
		if protected[c.token] {
			result.Preserved = append(result.Preserved, c.token)
			continue
		}
		if err := fsys.remove(c.path); err != nil {
			result.Reconciling = append(result.Reconciling, c.token)
			continue
		}
		if err := fsys.syncDir(dir); err != nil {
			result.Reconciling = append(result.Reconciling, c.token)
			continue
		}
		result.Deleted = append(result.Deleted, c.token)
	}
	return result, nil
}
