package media

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/ViktorsBaikers/Boxset/internal/child"
)

// AttemptState is the durable ownership of one artwork attempt.
type AttemptState string

const (
	// StateRunning means the attempt was admitted and has no matching completion.
	StateRunning AttemptState = "running"
	// StateComplete means a matching TreeQuiescent completion was recorded.
	StateComplete AttemptState = "complete"
	// StateUnknown means containment was not established; redispatch stays refused.
	StateUnknown AttemptState = "unknown"
	// StateReleased means the attempt ended without a retained usable batch:
	// either no child effect happened, or a quiescent child produced no
	// accepted output.
	StateReleased AttemptState = "released"
)

// ErrBusy reports that another writer holds the attempt directory's admission
// lock; it is a live-busy signal, not prior-attempt uncertainty.
var ErrBusy = errors.New("media: attempt_busy")

// UncertaintyError names the attempt whose containment is not established.
type UncertaintyError struct {
	AttemptID child.AttemptID
	State     AttemptState
}

func (e *UncertaintyError) Error() string {
	return fmt.Sprintf("media: attempt_uncertain: attempt=%x state=%s", e.AttemptID[:], e.State)
}

// Unwrap makes the uncertainty class reachable through errors.Is.
func (e *UncertaintyError) Unwrap() error { return ErrUncertain }

// Attempts is the durable attempt ownership record. One attempt is outstanding
// per installation; a surviving running or unknown record blocks the next one
// until matching completion is established.
type Attempts struct {
	dir string
}

// NewAttempts opens or creates the attempt directory (0700).
func NewAttempts(dir string) (*Attempts, error) {
	if dir == "" {
		return nil, errors.New("media: attempt directory is empty")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &Attempts{dir: dir}, nil
}

// Begin admits id as the one outstanding attempt. A terminal lock is cleared, an
// orphan lock with no record is removed, a prepared attempt that never launched
// is reconciled as released, and anything else refuses without writing. Begin
// and every resolve are serialized by a kernel lock the OS releases on death.
func (a *Attempts) Begin(id child.AttemptID) error {
	if id == (child.AttemptID{}) {
		return errors.New("media: attempt id is empty")
	}
	return a.withMutex(func() error {
		if err := a.clearResolvedLock(); err != nil {
			return err
		}
		if err := a.reconcilePreLaunch(); err != nil {
			return err
		}
		if blocking := a.blocking(); blocking != nil {
			return blocking
		}
		if err := a.writeLock(id); err != nil {
			if errors.Is(err, os.ErrExist) {
				return &UncertaintyError{AttemptID: id, State: StateUnknown}
			}
			return err
		}
		owner := currentOwner()
		if err := a.writeRecord(attemptRecord{AttemptID: id, State: StateRunning, PID: owner.PID, Start: owner.Start, Boot: owner.Boot}); err != nil {
			_ = os.Remove(a.lockPath())
			_ = os.Remove(a.recordPath(id))
			return err
		}
		return nil
	})
}

// MarkLaunched durably records the launch intent for id before any child is
// started, and returns the launch identity a completion must carry. An attempt
// that dies before this marker is reconciled as a pre-launch release; one that
// dies after it stays uncertain. A second mark is refused, so only the one
// launch this record admitted can later complete it.
func (a *Attempts) MarkLaunched(id child.AttemptID) (child.AttemptID, error) {
	var launch child.AttemptID
	err := a.withMutex(func() error {
		record, err := a.readRecord(id)
		if err != nil {
			return err
		}
		if record.State != StateRunning || record.Launched {
			return &UncertaintyError{AttemptID: id, State: record.State}
		}
		token, err := NewAttemptID()
		if err != nil {
			return err
		}
		record.Launched = true
		record.Launch = token
		if err := a.writeRecord(record); err != nil {
			return err
		}
		launch = token
		return nil
	})
	return launch, err
}

// RecordReservation persists the bytes this attempt still reserves, so a
// survivor's accounting outlives the process that held it.
func (a *Attempts) RecordReservation(id child.AttemptID, bytes int64) error {
	return a.withMutex(func() error {
		record, err := a.readRecord(id)
		if err != nil {
			return err
		}
		record.Reserved = bytes
		return a.writeRecord(record)
	})
}

// Reserved reads the persisted reservation of id.
func (a *Attempts) Reserved(id child.AttemptID) (int64, error) {
	record, err := a.readRecord(id)
	if err != nil {
		return 0, err
	}
	return record.Reserved, nil
}

// OutstandingReservation sums the bytes of every non-terminal attempt still
// holding work, so a fresh admission budget can include the survivor's cost.
// A terminal record's reservation is no longer surviving work.
func (a *Attempts) OutstandingReservation() (int64, error) {
	entries, err := os.ReadDir(a.dir)
	if err != nil {
		return 0, err
	}
	var reserved int64
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		record, err := a.readRecordFile(filepath.Join(a.dir, entry.Name()))
		if err != nil {
			return 0, err
		}
		if record.State == StateRunning || record.State == StateUnknown {
			reserved += record.Reserved
		}
	}
	return reserved, nil
}

// Complete records a matching guardian TreeQuiescent completion and releases the
// lock. Only a result with known exit and timeout knowledge, as the guardian
// reports it, and the launch identity this record issued are accepted; a
// caller-supplied state or a completion from another process is not proof.
func (a *Attempts) Complete(id, launch child.AttemptID, result child.Result) error {
	if !guardianKnown(result) || result.Completion.AttemptID != id || result.Completion.State != child.TreeQuiescent {
		return &UncertaintyError{AttemptID: id, State: StateUnknown}
	}
	return a.withMutex(func() error {
		record, err := a.readRecord(id)
		if err != nil {
			return err
		}
		if record.State != StateRunning || !record.Launched || launch == (child.AttemptID{}) || record.Launch != launch {
			return &UncertaintyError{AttemptID: id, State: record.State}
		}
		return a.resolveLocked(id, StateComplete)
	})
}

// Release records an attempt that ended before any child effect and before its
// launch intent was written; a supervisor that finds such an interrupted
// admission uses it. The Runner's pre-start path must use releasePreEffect
// instead, because its record is already launched. A launched or unknown
// attempt never releases here: only a matching completion establishes
// containment.
func (a *Attempts) Release(id child.AttemptID) error {
	return a.withMutex(func() error {
		record, err := a.readRecord(id)
		if err != nil {
			return err
		}
		if record.State == StateUnknown || record.Launched {
			return &UncertaintyError{AttemptID: id, State: record.State}
		}
		return a.resolveLocked(id, StateReleased)
	})
}

// releasePreEffect resolves an attempt whose child never started. It is the
// Runner's pre-start path, where no effect can exist yet; an unknown attempt
// still refuses.
func (a *Attempts) releasePreEffect(id child.AttemptID) error {
	return a.withMutex(func() error {
		record, err := a.readRecord(id)
		if err != nil {
			return err
		}
		if record.State == StateUnknown {
			return &UncertaintyError{AttemptID: id, State: record.State}
		}
		return a.resolveLocked(id, StateReleased)
	})
}

// ReleaseQuiescent releases an attempt whose matching completion is quiescent
// but produced no usable batch. Any other result is refused.
func (a *Attempts) ReleaseQuiescent(id child.AttemptID, result child.Result) error {
	if !guardianKnown(result) || result.Completion.AttemptID != id || result.Completion.State != child.TreeQuiescent {
		return &UncertaintyError{AttemptID: id, State: StateUnknown}
	}
	return a.resolve(id, StateReleased)
}

// recordCommitted reports whether a resolve that returned an error had in fact
// committed its state write: the rename makes the record terminal, and only the
// directory sync after it can fail. The check reads the record after the fact, so
// it does not distinguish this call's commit from a pre-existing terminal state.
// That is safe at the Complete site because Encode's Begin writes a fresh running
// record before launch, and Complete refuses any record whose Launch differs from
// the launch it issued, so a pre-existing complete record cannot reach the check.
func (a *Attempts) recordCommitted(id child.AttemptID, state AttemptState) bool {
	record, err := a.readRecord(id)
	return err == nil && record.State == state
}

// Observe records a guardian completion that is not the bound completion. A
// result naming another attempt is refused without touching the active record,
// so a foreign result cannot poison a live attempt; a matching non-quiescent
// result leaves the attempt unknown and keeps redispatch refused. Observe never
// completes an attempt: only the launch identity holder can do that.
func (a *Attempts) Observe(result child.Result) (AttemptState, error) {
	completion := result.Completion
	var state AttemptState
	err := a.withMutex(func() error {
		active, err := a.activeID()
		if err != nil {
			return err
		}
		if active == (child.AttemptID{}) {
			return &UncertaintyError{State: StateUnknown}
		}
		if completion.AttemptID != active {
			return &UncertaintyError{AttemptID: completion.AttemptID, State: StateUnknown}
		}
		if err := a.resolveLocked(active, StateUnknown); err != nil {
			return err
		}
		state = StateUnknown
		return nil
	})
	if err != nil {
		return StateUnknown, err
	}
	return state, nil
}

// State reads the durable state of id.
func (a *Attempts) State(id child.AttemptID) (AttemptState, error) {
	record, err := a.readRecord(id)
	if err != nil {
		return "", err
	}
	return record.State, nil
}

type attemptRecord struct {
	AttemptID child.AttemptID
	State     AttemptState
	Launched  bool
	Launch    child.AttemptID
	Reserved  int64
	PID       int
	Start     uint64
	Boot      string
}

// ownerIdentity is the durable owner of a record: a PID alone can be
// reused, so the process start time and boot identity qualify it.
type ownerIdentity struct {
	PID   int    `json:"pid"`
	Start uint64 `json:"start,omitempty"`
	Boot  string `json:"boot,omitempty"`
}

// currentOwner identifies this process for a durable record.
func currentOwner() ownerIdentity {
	owner := ownerIdentity{PID: os.Getpid()}
	if start, boot, ok, _ := processStart(owner.PID); ok {
		owner.Start, owner.Boot = start, boot
	}
	return owner
}

// guardianKnown reports whether a result carries the knowledge a guardian run
// sets; a struct literal cannot forge these flags outside package child.
func guardianKnown(result child.Result) bool {
	_, exitKnown, _, timeoutKnown := result.DiagnosticResult()
	return exitKnown && timeoutKnown
}

func (a *Attempts) resolve(id child.AttemptID, state AttemptState) error {
	return a.withMutex(func() error {
		return a.resolveLocked(id, state)
	})
}

func (a *Attempts) resolveLocked(id child.AttemptID, state AttemptState) error {
	// Read the active lock before the state write: after the write commits, a
	// read failure must not report a refused completion.
	active, err := a.activeID()
	if err != nil {
		return err
	}
	record, err := a.readRecord(id)
	if err != nil {
		record = attemptRecord{AttemptID: id}
	}
	record.State = state
	if err := a.writeRecord(record); err != nil {
		return err
	}
	if active == id {
		// The state write above is the durable commit. Lock removal and its
		// directory sync are cleanup: a failure here must not report a refused
		// completion while the record is already terminal.
		_ = os.Remove(a.lockPath())
		_ = syncDir(a.dir)
	}
	return nil
}

// blocking returns the first running or unknown attempt, or nil. Every state
// but the two terminal ones blocks, and an unreadable state fails closed.
func (a *Attempts) blocking() error {
	entries, err := os.ReadDir(a.dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		record, err := a.readRecordFile(filepath.Join(a.dir, entry.Name()))
		if err != nil {
			return err
		}
		switch record.State {
		case StateComplete, StateReleased:
			continue
		case StateRunning, StateUnknown:
			return &UncertaintyError{AttemptID: record.AttemptID, State: record.State}
		default:
			return &UncertaintyError{AttemptID: record.AttemptID, State: StateUnknown}
		}
	}
	return nil
}

// reconcilePreLaunch resolves a running record whose child never launched. A
// parent that died between admission and launch leaves exactly that evidence.
func (a *Attempts) reconcilePreLaunch() error {
	for {
		entries, err := os.ReadDir(a.dir)
		if err != nil {
			return err
		}
		reconciled := false
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
				continue
			}
			record, err := a.readRecordFile(filepath.Join(a.dir, entry.Name()))
			if err != nil {
				return err
			}
			if record.State == StateRunning && !record.Launched && !ownerAlive(ownerIdentity{PID: record.PID, Start: record.Start, Boot: record.Boot}) {
				if err := a.resolveLocked(record.AttemptID, StateReleased); err != nil {
					return err
				}
				reconciled = true
				break
			}
		}
		if !reconciled {
			return nil
		}
	}
}

// clearResolvedLock removes a lock left behind after its record resolved. The
// lock must still name that record; the caller holds the admission lock.
func (a *Attempts) clearResolvedLock() error {
	active, err := a.activeID()
	if err != nil || active == (child.AttemptID{}) {
		return err
	}
	record, err := a.readRecord(active)
	if errors.Is(err, os.ErrNotExist) {
		// A crash between writing the lock and its record leaves an orphan
		// lock that names no child; removing it is the only safe reading.
		if err := os.Remove(a.lockPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return syncDir(a.dir)
	}
	if err != nil {
		return err
	}
	if record.State == StateComplete || record.State == StateReleased {
		again, err := a.activeID()
		if err != nil {
			return err
		}
		if again != active {
			return nil
		}
		if err := os.Remove(a.lockPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return syncDir(a.dir)
	}
	return nil
}

// readActiveLock is the admission-lock read seam: a test injects the read
// failure that must be observed before a terminal state write.
var readActiveLock = os.ReadFile

// activeID reads the attempt named by the lock, or zero when no lock exists.
func (a *Attempts) activeID() (child.AttemptID, error) {
	raw, err := readActiveLock(a.lockPath())
	if errors.Is(err, os.ErrNotExist) {
		return child.AttemptID{}, nil
	}
	if err != nil {
		return child.AttemptID{}, err
	}
	return parseAttemptID(strings.TrimSpace(string(raw)))
}

func (a *Attempts) writeRecord(record attemptRecord) error {
	raw, err := json.Marshal(struct {
		AttemptID string       `json:"attemptId"`
		State     AttemptState `json:"state"`
		Launched  bool         `json:"launched"`
		Launch    string       `json:"launch"`
		Reserved  int64        `json:"reserved"`
		PID       int          `json:"pid"`
		Start     uint64       `json:"start"`
		Boot      string       `json:"boot"`
	}{hex.EncodeToString(record.AttemptID[:]), record.State, record.Launched, hex.EncodeToString(record.Launch[:]), record.Reserved, record.PID, record.Start, record.Boot})
	if err != nil {
		return err
	}
	name := a.recordPath(record.AttemptID)
	temp := name + ".tmp"
	file, err := os.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	removeTemp := true
	defer func() {
		if removeTemp {
			_ = os.Remove(temp)
		}
	}()
	if _, err := file.Write(append(raw, '\n')); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(temp, name); err != nil {
		return err
	}
	removeTemp = false
	return syncRecordDir(a.dir)
}

func (a *Attempts) readRecord(id child.AttemptID) (attemptRecord, error) {
	return a.readRecordFile(a.recordPath(id))
}

func (a *Attempts) readRecordFile(name string) (attemptRecord, error) {
	raw, err := os.ReadFile(name)
	if err != nil {
		return attemptRecord{}, err
	}
	var stored struct {
		AttemptID string       `json:"attemptId"`
		State     AttemptState `json:"state"`
		Launched  bool         `json:"launched"`
		Launch    string       `json:"launch"`
		Reserved  int64        `json:"reserved"`
		PID       int          `json:"pid"`
		Start     uint64       `json:"start"`
		Boot      string       `json:"boot"`
	}
	if err := json.Unmarshal(raw, &stored); err != nil {
		return attemptRecord{}, err
	}
	id, err := parseAttemptID(stored.AttemptID)
	if err != nil {
		return attemptRecord{}, err
	}
	var launch child.AttemptID
	if stored.Launch != "" {
		if launch, err = parseAttemptID(stored.Launch); err != nil {
			return attemptRecord{}, err
		}
	}
	return attemptRecord{AttemptID: id, State: stored.State, Launched: stored.Launched, Launch: launch, Reserved: stored.Reserved, PID: stored.PID, Start: stored.Start, Boot: stored.Boot}, nil
}

func (a *Attempts) lockPath() string { return filepath.Join(a.dir, "active.lock") }

func (a *Attempts) recordPath(id child.AttemptID) string {
	return filepath.Join(a.dir, hex.EncodeToString(id[:])+".json")
}

// withMutex serializes an admission mutation with a kernel lock on the
// persistent admission.lock inode. The inode is never unlinked, so every writer
// locks the same identity; the kernel releases it when the holder exits, and a
// inherited descriptor cannot keep it locked after exec because it is
// close-on-exec.
func (a *Attempts) withMutex(fn func() error) error {
	lock, err := lockAdmission(filepath.Join(a.dir, "admission.lock"))
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	return fn()
}

// writeLock atomically publishes the attempt id as the active lock, so a crash
// can never leave a partially written lock that names no attempt.
func (a *Attempts) writeLock(id child.AttemptID) error {
	temp, err := os.CreateTemp(a.dir, "active.lock.*")
	if err != nil {
		return err
	}
	tempName := temp.Name()
	defer func() { _ = os.Remove(tempName) }()
	if _, err := temp.WriteString(hex.EncodeToString(id[:]) + "\n"); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Link(tempName, a.lockPath())
}

func parseAttemptID(value string) (child.AttemptID, error) {
	var id child.AttemptID
	raw, err := hex.DecodeString(value)
	if err != nil || len(raw) != len(id) {
		return id, fmt.Errorf("media: attempt id %q is invalid", value)
	}
	copy(id[:], raw)
	return id, nil
}

// NewAttemptID returns a random nonzero attempt identity.
func NewAttemptID() (child.AttemptID, error) {
	for range 4 {
		var id child.AttemptID
		if _, err := rand.Read(id[:]); err != nil {
			return id, err
		}
		if id != (child.AttemptID{}) {
			return id, nil
		}
	}
	return child.AttemptID{}, errors.New("media: random attempt id was empty")
}

// processStart reads a Linux process's start time and this boot's identity.
// ok reports a complete reading; decided reports a definitive answer even when
// the process is gone.
func processStart(pid int) (start uint64, boot string, ok, decided bool) {
	if runtime.GOOS != "linux" {
		return 0, "", false, false
	}
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, "", false, errors.Is(err, os.ErrNotExist)
	}
	end := bytes.LastIndexByte(raw, ')')
	if end < 0 {
		return 0, "", false, false
	}
	fields := strings.Fields(string(raw[end+1:]))
	// Fields after the command name start at state (field 3); starttime is 22.
	if len(fields) < 20 {
		return 0, "", false, false
	}
	start, err = strconv.ParseUint(fields[19], 10, 64)
	if err != nil || start == 0 {
		return 0, "", false, false
	}
	bootRaw, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return 0, "", false, false
	}
	return start, strings.TrimSpace(string(bootRaw)), true, true
}

// ownerAlive reports whether the recorded owner is the same live process. A
// start time and boot identity make PID reuse and a restarted PID 1 read as
// dead; an unreadable identity is indeterminate and stays alive.
func ownerAlive(owner ownerIdentity) bool {
	if owner.PID <= 0 {
		return false
	}
	if owner.Start != 0 && owner.Boot != "" {
		start, boot, ok, decided := processStart(owner.PID)
		if decided {
			return ok && start == owner.Start && boot == owner.Boot
		}
	}
	return processAlive(owner.PID)
}

// syncDir is the directory-sync seam: only the post-commit cleanup cell ignores
// its error, because a sync failure after a durable state write never retracts
// that write.
var syncDir = syncDirectory

// syncRecordDir is the seam for the directory sync that follows a record's
// rename. Only it can fail after a state write has already committed.
var syncRecordDir = syncDirectory

func syncDirectory(dir string) error {
	if runtime.GOOS == "windows" {
		// Windows has no directory fsync; the rename is the durable step there.
		return nil
	}
	handle, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer func() { _ = handle.Close() }()
	return handle.Sync()
}
