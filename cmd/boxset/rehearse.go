package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/install"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/redact"
)

// rehearseMaxInventoryBytes bounds one explicit inventory file. A larger
// world is inventoried in bounded pages by its owner, never read whole.
const rehearseMaxInventoryBytes = 1 << 20

// rehearseInventory is the explicit current inventory file: the operator
// names every newer-work item to classify. Nothing is discovered from
// the older backup's configuration, so an endpoint it omits stays
// unknown instead of being inferred.
type rehearseInventory struct {
	BackupTakenAt time.Time             `json:"backupTakenAt"`
	Items         []library.HorizonItem `json:"items"`
}

// rehearseReport is the durable outer report. It is published before the
// isolated work directory is cleaned up, so it survives cleanup. It
// carries digests and buckets only: no path, title, key or URL.
type rehearseReport struct {
	Outcome       string                 `json:"outcome"`
	ReasonCode    string                 `json:"reasonCode"`
	BackupSHA256  string                 `json:"backupSha256,omitempty"`
	BackupEpoch   int64                  `json:"backupEpoch,omitempty"`
	RestoredEpoch int64                  `json:"restoredEpoch,omitempty"`
	CheckedAt     time.Time              `json:"checkedAt"`
	Horizon       *library.HorizonReport `json:"horizon,omitempty"`
	LiveEffects   int                    `json:"liveEffects"`
	Phases        []string               `json:"phases"`
}

// rehearseNow is the checked-at clock, a seam for tests.
var rehearseNow = time.Now

// rehearse runs `boxset rehearse --from BACKUP --current CURRENT
// --inventory FILE --report FILE [--work-dir DIR]`. The older backup is
// restored only into a fresh isolated fixture seeded with a copy of the
// explicitly named current file; the current file is read, never
// written, and no live installation is locked, journaled or replaced.
func rehearse(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("rehearse", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var from, current, inventoryPath, reportPath, workDir string
	flags.StringVar(&from, "from", "", "")
	flags.StringVar(&current, "current", "", "")
	flags.StringVar(&inventoryPath, "inventory", "", "")
	flags.StringVar(&reportPath, "report", "", "")
	flags.StringVar(&workDir, "work-dir", "", "")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 ||
		from == "" || current == "" || inventoryPath == "" || reportPath == "" {
		return exitUsage
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	report := rehearseReport{CheckedAt: rehearseNow().UTC().Truncate(time.Second), LiveEffects: 0}
	fail := func(code int, reason string, err error) int {
		report.Outcome, report.ReasonCode = "refused", reason
		if writeErr := writeRehearseReport(reportPath, report); writeErr != nil {
			say(stderr, "boxset: rehearse_report_failed stage=%s: %s\n", reason, redact.String(writeErr.Error()))
			return 1
		}
		return refuseCode(stderr, code, reason, err)
	}

	inventory, err := readRehearseInventory(inventoryPath)
	if err != nil {
		return fail(exitUsage, "inventory_invalid", err)
	}
	report.Phases = append(report.Phases, "inventory_read")
	for _, path := range []string{from, current} {
		if err := requireRegularFile(path); err != nil {
			return fail(exitUsage, "input_invalid", err)
		}
	}
	backupSHA, err := fileSHA256(from)
	if err != nil {
		return fail(1, "backup_unreadable", err)
	}
	report.BackupSHA256 = backupSHA
	before, err := install.ReadAuthority(ctx, from)
	if err != nil || before.InstallID == "" {
		if err == nil {
			err = errors.New("backup carries no installation identity")
		}
		return fail(1, "backup_unreadable", err)
	}
	report.BackupEpoch = before.Epoch
	currentSHA, err := fileSHA256(current)
	if err != nil {
		return fail(1, "current_unreadable", err)
	}
	currentAuth, err := install.ReadAuthority(ctx, current)
	if err != nil || currentAuth.InstallID != before.InstallID {
		if err == nil {
			err = errors.New("current file is a different installation")
		}
		return fail(exitUsage, "installation_mismatch", err)
	}
	report.Phases = append(report.Phases, "backup_read")

	work, cleanup, err := rehearseWorkDir(workDir)
	if err != nil {
		return fail(exitUsage, "work_dir_invalid", err)
	}
	rehearsed := func() error {
		fixture := install.Layout{Dir: work}
		if err := copyFileExact(current, fixture.DB()); err != nil {
			return fmt.Errorf("seed_fixture: %w", err)
		}
		cleanLog := slog.New(slog.DiscardHandler)
		opts := restoreOptions(cleanLog)
		opts.RestoredFiles = nil
		if _, err := install.Restore(ctx, fixture, from, opts); err != nil {
			return err
		}
		if _, err := install.Resume(ctx, fixture, opts); err != nil {
			return err
		}
		after, err := install.ReadAuthority(ctx, fixture.DB())
		if err != nil {
			return err
		}
		if after.InstallID != before.InstallID || after.Epoch < before.Epoch {
			return errors.New("restored authority mismatch")
		}
		if _, err := os.Lstat(fixture.Journal()); !errors.Is(err, fs.ErrNotExist) {
			return errors.New("fixture journal left after resume")
		}
		report.RestoredEpoch = after.Epoch
		return nil
	}
	runErr := rehearsed()
	report.Phases = append(report.Phases, "isolated_restore")
	afterSHA, shaErr := fileSHA256(current)
	liveUnchanged := shaErr == nil && afterSHA == currentSHA
	if runErr == nil && !liveUnchanged {
		runErr = errors.New("current file changed during rehearsal")
	}
	horizon, classifyErr := library.ClassifyHorizon(library.HorizonInput{
		BackupTakenAt: inventory.BackupTakenAt,
		CheckedAt:     report.CheckedAt,
		Items:         inventory.Items,
	})
	if classifyErr != nil {
		report.Outcome, report.ReasonCode = "refused", "inventory_invalid"
		_ = writeRehearseReport(reportPath, report)
		cleanup()
		return refuseCode(stderr, exitUsage, "inventory_invalid", classifyErr)
	}
	report.Horizon = &horizon
	if runErr != nil {
		report.Outcome, report.ReasonCode = "failed", "rehearsal_failed"
		if writeErr := writeRehearseReport(reportPath, report); writeErr != nil {
			cleanup()
			say(stderr, "boxset: rehearse_report_failed: %s\n", redact.String(writeErr.Error()))
			return 1
		}
		cleanup()
		return refuse(stderr, "rehearsal_failed", runErr)
	}
	report.Phases = append(report.Phases, "horizon_classified")
	report.Outcome, report.ReasonCode = "rehearsed", "rehearsal_passed"
	if err := writeRehearseReport(reportPath, report); err != nil {
		cleanup()
		say(stderr, "boxset: rehearse_report_failed: %s\n", redact.String(err.Error()))
		return 1
	}
	// The durable report exists before cleanup; cleanup failure changes
	// nothing already proven, but is never hidden.
	cleanup()
	say(stdout, "rehearsed backupSha256=%s checked=%d excluded=%d unknown=%d liveEffects=%d\n",
		report.BackupSHA256, len(horizon.Checked), len(horizon.Excluded), len(horizon.Unknown), report.LiveEffects)
	return 0
}

func requireRegularFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&fs.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", filepath.Base(path))
	}
	return nil
}

func readRehearseInventory(path string) (rehearseInventory, error) {
	var inv rehearseInventory
	if info, err := os.Stat(path); err != nil {
		return inv, err
	} else if info.Size() > rehearseMaxInventoryBytes {
		return inv, fmt.Errorf("inventory exceeds %d bytes", rehearseMaxInventoryBytes)
	}
	if err := requireRegularFile(path); err != nil {
		return inv, err
	}
	f, err := os.Open(path)
	if err != nil {
		return inv, err
	}
	defer func() { _ = f.Close() }()
	dec := json.NewDecoder(io.LimitReader(f, rehearseMaxInventoryBytes+1))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&inv); err != nil {
		return inv, err
	}
	if inv.BackupTakenAt.IsZero() {
		return inv, errors.New("backupTakenAt is required")
	}
	// One value only: trailing data makes the inventory ambiguous.
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return inv, errors.New("trailing data after inventory")
		}
		return inv, err
	}
	return inv, nil
}

func rehearseWorkDir(workDir string) (string, func(), error) {
	if workDir == "" {
		dir, err := os.MkdirTemp("", "boxset-rehearse-*")
		if err != nil {
			return "", func() {}, err
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			_ = os.RemoveAll(dir)
			return "", func() {}, err
		}
		return dir, func() { _ = os.RemoveAll(dir) }, nil
	}
	if err := os.Mkdir(workDir, 0o700); err != nil {
		return "", func() {}, err
	}
	return workDir, func() { _ = os.RemoveAll(workDir) }, nil
}

func copyFileExact(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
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

// writeRehearseReport publishes one report with no replacement: a flushed
// temporary file beside the target, renamed only onto an absent name,
// then the directory flush. An existing report is never overwritten.
func writeRehearseReport(path string, report rehearseReport) error {
	if err := requireAbsentDir(path); err != nil {
		return err
	}
	data, err := json.Marshal(report)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".rehearse-report-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Link(tmpName, path); err != nil {
		return err
	}
	_ = os.Remove(tmpName)
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	return d.Sync()
}

func requireAbsentDir(path string) error {
	if strings.TrimSpace(path) == "" || filepath.Base(path) == "." || filepath.Base(path) == string(filepath.Separator) {
		return errors.New("report path is required")
	}
	info, err := os.Lstat(filepath.Dir(path))
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&fs.ModeSymlink != 0 {
		return errors.New("report directory is not a plain directory")
	}
	if _, err := os.Lstat(path); err == nil {
		return errors.New("report already exists")
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
