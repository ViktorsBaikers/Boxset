package media

import (
	"bytes"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/child"
)

// TestArtworkAttemptConcurrentBegin requires serialized admission: two writers
// racing on one directory admit exactly one attempt and refuse the other.
func TestArtworkAttemptConcurrentBegin(t *testing.T) {
	attempts, err := NewAttempts(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const writers = 8
	ids := make([]child.AttemptID, writers)
	for i := range ids {
		ids[i] = mustAttemptID(t)
	}
	var wg sync.WaitGroup
	results := make([]error, writers)
	for i := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = attempts.Begin(ids[i])
		}()
	}
	wg.Wait()
	admitted, refused := 0, 0
	for _, err := range results {
		switch {
		case err == nil:
			admitted++
		case errors.Is(err, ErrUncertain), errors.Is(err, ErrBusy):
			refused++
		default:
			t.Fatalf("Begin = %v", err)
		}
	}
	if admitted != 1 || refused != writers-1 {
		t.Fatalf("admitted=%d refused=%d, want one and the rest", admitted, refused)
	}
}

// TestArtworkPreLaunchReconciliation requires a prepared attempt whose child
// never launched to be reconciled as released, while a launched attempt still
// blocks.
func TestArtworkPreLaunchReconciliation(t *testing.T) {
	attempts, err := NewAttempts(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	first := mustAttemptID(t)
	if err := attempts.Begin(first); err != nil {
		t.Fatal(err)
	}
	record, err := attempts.readRecord(first)
	if err != nil {
		t.Fatal(err)
	}
	record.PID = 1 << 30
	if err := attempts.writeRecord(record); err != nil {
		t.Fatal(err)
	}
	if err := attempts.Begin(mustAttemptID(t)); err != nil {
		t.Fatalf("pre-launch death blocked redispatch: %v", err)
	}
	second := mustAttemptID(t)
	attempts, err = NewAttempts(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := attempts.Begin(first); err != nil {
		t.Fatal(err)
	}
	if _, err := attempts.MarkLaunched(first); err != nil {
		t.Fatal(err)
	}
	if err := attempts.Begin(second); !errors.Is(err, ErrUncertain) {
		t.Fatalf("launched attempt admitted a replacement: %v", err)
	}
}

// TestArtworkBlockingFailsClosed requires an unrecognized durable state to
// block redispatch instead of reading as terminal.
func TestArtworkBlockingFailsClosed(t *testing.T) {
	dir := t.TempDir()
	attempts, err := NewAttempts(dir)
	if err != nil {
		t.Fatal(err)
	}
	id := mustAttemptID(t)
	record := `{"attemptId":"` + hex.EncodeToString(id[:]) + `","state":"garbage"}`
	if err := os.WriteFile(filepath.Join(dir, hex.EncodeToString(id[:])+".json"), []byte(record), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := attempts.Begin(mustAttemptID(t)); !errors.Is(err, ErrUncertain) {
		t.Fatalf("unrecognized state = %v, want uncertainty", err)
	}
}

// TestArtworkLaunchIntentFailClosed requires a death after the launch intent is
// durable but before any child start to block redispatch rather than release:
// intent is persisted before Start, so that window can never look pre-launch.
func TestArtworkLaunchIntentFailClosed(t *testing.T) {
	dir := t.TempDir()
	attempts, err := NewAttempts(dir)
	if err != nil {
		t.Fatal(err)
	}
	id := mustAttemptID(t)
	if err := attempts.Begin(id); err != nil {
		t.Fatal(err)
	}
	if _, err := attempts.MarkLaunched(id); err != nil {
		t.Fatal(err)
	}
	record, err := attempts.readRecord(id)
	if err != nil {
		t.Fatal(err)
	}
	record.PID = 1 << 30
	if err := attempts.writeRecord(record); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewAttempts(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := reopened.Begin(mustAttemptID(t)); !errors.Is(err, ErrUncertain) {
		t.Fatalf("post-intent death admitted a replacement: %v", err)
	}
}

// TestArtworkAdmissionLockBusy requires a held admission lock to refuse a
// second writer with the live-busy signal, never with uncertainty.
func TestArtworkAdmissionLockBusy(t *testing.T) {
	dir := t.TempDir()
	attempts, err := NewAttempts(dir)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := lockAdmission(filepath.Join(dir, "admission.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()
	if err := attempts.Begin(mustAttemptID(t)); !errors.Is(err, ErrBusy) {
		t.Fatalf("contended admission = %v, want ErrBusy", err)
	}
}

// TestArtworkAdmissionLockCrossProcess requires exclusion to hold between two
// processes: a helper that holds admission.lock keeps a second process's Begin
// at ErrBusy, and killing that owner releases exactly the lock, never the
// attempt. The persistent inode must survive the operation.
func TestArtworkAdmissionLockCrossProcess(t *testing.T) {
	if os.Getenv("BOXSET_ARTWORK_LOCK_HOLD") == "1" {
		path := os.Getenv("BOXSET_ARTWORK_LOCK_PATH")
		if path == "" {
			os.Exit(3)
		}
		lock, err := lockAdmission(path)
		if err != nil {
			os.Exit(3)
		}
		defer func() { _ = lock.Close() }()
		if err := os.WriteFile(path+".held", nil, 0o600); err != nil {
			os.Exit(3)
		}
		// Block until the parent kills this process; the kernel releases the
		// lock on death.
		for {
			time.Sleep(time.Hour)
		}
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "admission.lock")
	attempts, err := NewAttempts(dir)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestArtworkAdmissionLockCrossProcess$")
	cmd.Env = append(os.Environ(),
		"BOXSET_ARTWORK_LOCK_HOLD=1",
		"BOXSET_ARTWORK_LOCK_PATH="+path)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(path + ".held"); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("lock holder did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := attempts.Begin(mustAttemptID(t)); !errors.Is(err, ErrBusy) {
		t.Fatalf("contended Begin = %v, want ErrBusy", err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	if err := attempts.Begin(mustAttemptID(t)); err != nil {
		t.Fatalf("Begin after the lock owner died = %v", err)
	}
	after, err := os.Stat(path)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("admission.lock inode changed across an operation: %v, %v", after, err)
	}
}

// TestArtworkAdmissionLockFreeUnknownRefused requires owner death to free only
// the lock: a launched attempt with no matching completion still refuses the
// next admission, so kernel release is never attempt release.
func TestArtworkAdmissionLockFreeUnknownRefused(t *testing.T) {
	dir := t.TempDir()
	attempts, err := NewAttempts(dir)
	if err != nil {
		t.Fatal(err)
	}
	id := mustAttemptID(t)
	if err := attempts.Begin(id); err != nil {
		t.Fatal(err)
	}
	if _, err := attempts.MarkLaunched(id); err != nil {
		t.Fatal(err)
	}
	record, err := attempts.readRecord(id)
	if err != nil {
		t.Fatal(err)
	}
	record.PID, record.Start, record.Boot = 1<<30, 0, ""
	if err := attempts.writeRecord(record); err != nil {
		t.Fatal(err)
	}
	lock, err := lockAdmission(filepath.Join(dir, "admission.lock"))
	if err != nil {
		t.Fatalf("dead owner left the admission lock held: %v", err)
	}
	_ = lock.Close()
	if err := attempts.Begin(mustAttemptID(t)); !errors.Is(err, ErrUncertain) {
		t.Fatalf("free lock admitted an unknown survivor: %v", err)
	}
}

// TestArtworkAdmissionLockInheritedFD requires the lock descriptor to be
// close-on-exec: a child started while admission is held must not keep the lock
// after the parent closes it.
func TestArtworkAdmissionLockInheritedFD(t *testing.T) {
	if os.Getenv("BOXSET_ARTWORK_LOCK_INHERIT") == "1" {
		path := os.Getenv("BOXSET_ARTWORK_LOCK_PATH")
		ready := path + ".ready"
		goAhead := path + ".go"
		if err := os.WriteFile(ready, nil, 0o600); err != nil {
			os.Exit(3)
		}
		deadline := time.Now().Add(10 * time.Second)
		for {
			if _, err := os.Stat(goAhead); err == nil {
				break
			}
			if time.Now().After(deadline) {
				os.Exit(3)
			}
			time.Sleep(10 * time.Millisecond)
		}
		lock, err := lockAdmission(path)
		if err != nil {
			os.Exit(3)
		}
		_ = lock.Close()
		os.Exit(0)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "admission.lock")
	lock, err := lockAdmission(path)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestArtworkAdmissionLockInheritedFD$")
	cmd.Env = append(os.Environ(),
		"BOXSET_ARTWORK_LOCK_INHERIT=1",
		"BOXSET_ARTWORK_LOCK_PATH="+path)
	if err := cmd.Start(); err != nil {
		_ = lock.Close()
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(path + ".ready"); err == nil {
			break
		}
		if time.Now().After(deadline) {
			_ = lock.Close()
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Fatal("inherited-fd helper did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".go", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("child kept admission locked through an inherited descriptor: %v", err)
	}
}

// TestArtworkAdmissionLockThreeProcess requires the full admission critical
// section to be one-owner across three simultaneous processes on one directory:
// exactly one Begin succeeds and the others refuse with busy or uncertainty.
func TestArtworkAdmissionLockThreeProcess(t *testing.T) {
	if os.Getenv("BOXSET_ARTWORK_LOCK_RACE") == "1" {
		dir := os.Getenv("BOXSET_ARTWORK_LOCK_DIR")
		gate := os.Getenv("BOXSET_ARTWORK_LOCK_GATE")
		id, err := parseAttemptID(os.Getenv("BOXSET_ARTWORK_LOCK_ID"))
		if dir == "" || gate == "" || err != nil {
			os.Exit(3)
		}
		deadline := time.Now().Add(30 * time.Second)
		for {
			if _, err := os.Stat(gate); err == nil {
				break
			}
			if time.Now().After(deadline) {
				os.Exit(3)
			}
			time.Sleep(5 * time.Millisecond)
		}
		attempts, err := NewAttempts(dir)
		if err != nil {
			os.Exit(3)
		}
		outcome := "refused"
		switch err := attempts.Begin(id); {
		case err == nil:
			outcome = "admitted"
		case errors.Is(err, ErrBusy), errors.Is(err, ErrUncertain):
		default:
			os.Exit(3)
		}
		if err := os.WriteFile(os.Getenv("BOXSET_ARTWORK_LOCK_RESULT"), []byte(outcome), 0o600); err != nil {
			os.Exit(3)
		}
		// The admitted owner stays alive until the parent releases it, so a
		// later contender reconciles a live pre-launch record instead of
		// releasing a dead owner's admission and admitting a second attempt.
		if outcome == "admitted" {
			stop := os.Getenv("BOXSET_ARTWORK_LOCK_STOP")
			deadline = time.Now().Add(30 * time.Second)
			for {
				if _, err := os.Stat(stop); err == nil {
					break
				}
				if time.Now().After(deadline) {
					os.Exit(3)
				}
				time.Sleep(5 * time.Millisecond)
			}
		}
		os.Exit(0)
	}
	dir := t.TempDir()
	gate := filepath.Join(dir, "gate")
	stop := filepath.Join(dir, "stop")
	ids := []child.AttemptID{mustAttemptID(t), mustAttemptID(t), mustAttemptID(t)}
	var cmds []*exec.Cmd
	for _, id := range ids {
		result := filepath.Join(dir, "result-"+hex.EncodeToString(id[:]))
		cmd := exec.Command(os.Args[0], "-test.run=^TestArtworkAdmissionLockThreeProcess$")
		cmd.Env = append(os.Environ(),
			"BOXSET_ARTWORK_LOCK_RACE=1",
			"BOXSET_ARTWORK_LOCK_DIR="+dir,
			"BOXSET_ARTWORK_LOCK_GATE="+gate,
			"BOXSET_ARTWORK_LOCK_STOP="+stop,
			"BOXSET_ARTWORK_LOCK_ID="+hex.EncodeToString(id[:]),
			"BOXSET_ARTWORK_LOCK_RESULT="+result)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		cmds = append(cmds, cmd)
	}
	defer func() {
		for _, cmd := range cmds {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	admitted := 0
	for i := range ids {
		result := filepath.Join(dir, "result-"+hex.EncodeToString(ids[i][:]))
		var raw []byte
		for {
			data, err := os.ReadFile(result)
			if err == nil {
				raw = data
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("contender %d recorded no outcome: %v", i, err)
			}
			time.Sleep(5 * time.Millisecond)
		}
		switch string(raw) {
		case "admitted":
			admitted++
		case "refused":
		default:
			t.Fatalf("contender %d recorded %q", i, raw)
		}
	}
	if admitted != 1 {
		t.Fatalf("admitted = %d of %d, want exactly one", admitted, len(ids))
	}
	if err := os.WriteFile(stop, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for i, cmd := range cmds {
		if err := cmd.Wait(); err != nil {
			t.Fatalf("contender %d: %v", i, err)
		}
	}
	cmds = nil
}

// TestArtworkAdmissionLockErrorSurfaced requires a non-contention lock failure
// to surface its error instead of collapsing to the live-busy signal.
func TestArtworkAdmissionLockErrorSurfaced(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "admission.lock"), 0o700); err != nil {
		t.Fatal(err)
	}
	attempts, err := NewAttempts(dir)
	if err != nil {
		t.Fatal(err)
	}
	err = attempts.Begin(mustAttemptID(t))
	if err == nil || errors.Is(err, ErrBusy) {
		t.Fatalf("broken admission lock = %v, want a surfaced error", err)
	}
}

// TestArtworkOwnerIdentityDetectsReuse requires a PID whose identity no longer
// matches (a reused number, or PID 1 in a restarted container) to be dead,
// while a legacy PID-only record stays an indeterminate live owner.
func TestArtworkOwnerIdentityDetectsReuse(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("owner identity is read from /proc")
	}
	dir := t.TempDir()
	attempts, err := NewAttempts(dir)
	if err != nil {
		t.Fatal(err)
	}
	reused := mustAttemptID(t)
	record := attemptRecord{AttemptID: reused, State: StateRunning, PID: 1, Start: 1, Boot: "not-this-boot"}
	if err := attempts.writeRecord(record); err != nil {
		t.Fatal(err)
	}
	if err := attempts.Begin(mustAttemptID(t)); err != nil {
		t.Fatalf("reused PID 1 blocked reconciliation: %v", err)
	}

	legacyAttempts, err := NewAttempts(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	legacy := mustAttemptID(t)
	if err := legacyAttempts.Begin(legacy); err != nil {
		t.Fatal(err)
	}
	live, err := legacyAttempts.readRecord(legacy)
	if err != nil {
		t.Fatal(err)
	}
	live.PID, live.Start, live.Boot = os.Getpid(), 0, ""
	if err := legacyAttempts.writeRecord(live); err != nil {
		t.Fatal(err)
	}
	if err := legacyAttempts.Begin(mustAttemptID(t)); !errors.Is(err, ErrUncertain) {
		t.Fatalf("indeterminate owner = %v, want refusal", err)
	}
}

// TestArtworkBlankGuardianResultFailsClosed requires a result with no guardian
// knowledge (a struct literal outside the child package) to be refused, leaving
// the attempt running and the next admission refused.
func TestArtworkBlankGuardianResultFailsClosed(t *testing.T) {
	dir := t.TempDir()
	attempts, err := NewAttempts(dir)
	if err != nil {
		t.Fatal(err)
	}
	id := mustAttemptID(t)
	if err := attempts.Begin(id); err != nil {
		t.Fatal(err)
	}
	launch, err := attempts.MarkLaunched(id)
	if err != nil {
		t.Fatal(err)
	}
	forged := child.Result{Completion: child.Completion{AttemptID: id, State: child.TreeQuiescent}}
	if err := attempts.Complete(id, launch, forged); !errors.Is(err, ErrUncertain) {
		t.Fatalf("blank guardian result = %v, want uncertainty", err)
	}
	if state, err := attempts.State(id); err != nil || state != StateRunning {
		t.Fatalf("blank guardian result changed state = %q, %v", state, err)
	}
	if err := attempts.Begin(mustAttemptID(t)); !errors.Is(err, ErrUncertain) {
		t.Fatalf("blank guardian result admitted a replacement: %v", err)
	}
}

// TestArtworkUnknownStateRetainsAndRefuses requires a matching non-quiescent
// guardian result to leave the attempt unknown with its reservation and staging
// retained, so a survivor never becomes a redispatch.
func TestArtworkUnknownStateRetainsAndRefuses(t *testing.T) {
	dir := t.TempDir()
	attempts, err := NewAttempts(dir)
	if err != nil {
		t.Fatal(err)
	}
	id := mustAttemptID(t)
	if err := attempts.Begin(id); err != nil {
		t.Fatal(err)
	}
	if err := attempts.RecordReservation(id, 4242); err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(dir, "stage", "artwork-1")
	if err := os.MkdirAll(stage, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, "variant-0.jpg"), []byte("retained"), 0o600); err != nil {
		t.Fatal(err)
	}
	result := matchingGuardianResult(t, id)
	result.Completion.State = child.CompletionUnknown
	if state, err := attempts.Observe(result); err != nil || state != StateUnknown {
		t.Fatalf("matching non-quiescent observation = %q, %v, want unknown", state, err)
	}
	if reserved, err := attempts.Reserved(id); err != nil || reserved != 4242 {
		t.Fatalf("reservation after uncertainty = %d, %v", reserved, err)
	}
	if outstanding, err := attempts.OutstandingReservation(); err != nil || outstanding != 4242 {
		t.Fatalf("surviving reservation = %d, %v", outstanding, err)
	}
	if state, err := attempts.State(id); err != nil || state != StateUnknown {
		t.Fatalf("durable state = %q, %v, want unknown", state, err)
	}
	if err := attempts.Begin(mustAttemptID(t)); !errors.Is(err, ErrUncertain) {
		t.Fatalf("unknown survivor admitted a replacement: %v", err)
	}
	if _, err := os.Stat(filepath.Join(stage, "variant-0.jpg")); err != nil {
		t.Fatalf("staging was not retained: %v", err)
	}
}

// TestArtworkCompleteRequiresQuiescent requires a guardian result that carries
// the guardian's knowledge but not quiescence to be refused, leaving the record
// running and its reservation held.
func TestArtworkCompleteRequiresQuiescent(t *testing.T) {
	dir := t.TempDir()
	attempts, err := NewAttempts(dir)
	if err != nil {
		t.Fatal(err)
	}
	id := mustAttemptID(t)
	if err := attempts.Begin(id); err != nil {
		t.Fatal(err)
	}
	launch, err := attempts.MarkLaunched(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := attempts.RecordReservation(id, 2048); err != nil {
		t.Fatal(err)
	}
	result := matchingGuardianResult(t, id)
	result.Completion.State = child.CompletionUnknown
	if err := attempts.Complete(id, launch, result); !errors.Is(err, ErrUncertain) {
		t.Fatalf("non-quiescent completion = %v, want uncertainty", err)
	}
	if state, err := attempts.State(id); err != nil || state != StateRunning {
		t.Fatalf("non-quiescent completion changed state = %q, %v", state, err)
	}
	if reserved, err := attempts.Reserved(id); err != nil || reserved != 2048 {
		t.Fatalf("non-quiescent completion changed the reservation = %d, %v", reserved, err)
	}
	if err := attempts.Begin(mustAttemptID(t)); !errors.Is(err, ErrUncertain) {
		t.Fatalf("non-quiescent completion admitted a replacement: %v", err)
	}
}

// TestArtworkCompleteReadsLockBeforeCommit requires the active-lock read to
// precede the terminal write: after a lock-read failure Complete must error
// while the record is still running, never report a refusal for a record it has
// already marked complete.
func TestArtworkCompleteReadsLockBeforeCommit(t *testing.T) {
	attempts, err := NewAttempts(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := mustAttemptID(t)
	if err := attempts.Begin(id); err != nil {
		t.Fatal(err)
	}
	launch, err := attempts.MarkLaunched(id)
	if err != nil {
		t.Fatal(err)
	}
	result := matchingGuardianResult(t, id)
	previous := readActiveLock
	readActiveLock = func(string) ([]byte, error) { return nil, errors.New("lock read refused") }
	t.Cleanup(func() { readActiveLock = previous })
	if err := attempts.Complete(id, launch, result); err == nil {
		t.Fatal("Complete with a refused active-lock read succeeded")
	}
	if state, err := attempts.State(id); err != nil || state != StateRunning {
		t.Fatalf("failed lock read left state = %q, %v, want running", state, err)
	}
}

// TestArtworkReleasePreEffectUnknownRefused requires the pre-effect release to
// refuse an unknown attempt: releasing it would admit a replacement for work
// whose containment was never established.
func TestArtworkReleasePreEffectUnknownRefused(t *testing.T) {
	attempts, err := NewAttempts(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := mustAttemptID(t)
	if err := attempts.Begin(id); err != nil {
		t.Fatal(err)
	}
	if _, err := attempts.MarkLaunched(id); err != nil {
		t.Fatal(err)
	}
	result := matchingGuardianResult(t, id)
	result.Completion.State = child.CompletionUnknown
	if state, err := attempts.Observe(result); err != nil || state != StateUnknown {
		t.Fatalf("unknown observation = %q, %v", state, err)
	}
	if err := attempts.releasePreEffect(id); !errors.Is(err, ErrUncertain) {
		t.Fatalf("pre-effect release of an unknown attempt = %v, want uncertainty", err)
	}
	if state, err := attempts.State(id); err != nil || state != StateUnknown {
		t.Fatalf("pre-effect release changed state = %q, %v", state, err)
	}
}

// TestArtworkReleaseQuiescentRefusals requires the quiescent release to accept
// only a matching quiescent result: a non-quiescent or foreign result leaves the
// attempt running with its reservation held.
func TestArtworkReleaseQuiescentRefusals(t *testing.T) {
	launched := func(t *testing.T) (*Attempts, child.AttemptID) {
		t.Helper()
		attempts, err := NewAttempts(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		id := mustAttemptID(t)
		if err := attempts.Begin(id); err != nil {
			t.Fatal(err)
		}
		if _, err := attempts.MarkLaunched(id); err != nil {
			t.Fatal(err)
		}
		if err := attempts.RecordReservation(id, 2048); err != nil {
			t.Fatal(err)
		}
		return attempts, id
	}
	assertUnchanged := func(t *testing.T, attempts *Attempts, id child.AttemptID) {
		t.Helper()
		if state, err := attempts.State(id); err != nil || state != StateRunning {
			t.Fatalf("refused quiescent release changed state = %q, %v", state, err)
		}
		if reserved, err := attempts.Reserved(id); err != nil || reserved != 2048 {
			t.Fatalf("refused quiescent release changed the reservation = %d, %v", reserved, err)
		}
	}
	t.Run("non-quiescent", func(t *testing.T) {
		attempts, id := launched(t)
		result := matchingGuardianResult(t, id)
		result.Completion.State = child.CompletionUnknown
		if err := attempts.ReleaseQuiescent(id, result); !errors.Is(err, ErrUncertain) {
			t.Fatalf("non-quiescent release = %v, want uncertainty", err)
		}
		assertUnchanged(t, attempts, id)
	})
	t.Run("foreign", func(t *testing.T) {
		attempts, id := launched(t)
		result, err := child.Run(t.Context(), child.Spec{
			Path:      os.Args[0],
			Args:      []string{"-test.run=^TestArtworkNoopProcess$"},
			Dir:       t.TempDir(),
			Timeout:   20 * time.Second,
			AttemptID: mustAttemptID(t),
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := attempts.ReleaseQuiescent(id, result); !errors.Is(err, ErrUncertain) {
			t.Fatalf("foreign quiescent release = %v, want uncertainty", err)
		}
		assertUnchanged(t, attempts, id)
	})
}

// TestArtworkReleasePreLaunch requires Release to resolve an attempt whose
// launch intent was never written, clearing the lock for the next admission.
func TestArtworkReleasePreLaunch(t *testing.T) {
	attempts, err := NewAttempts(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := mustAttemptID(t)
	if err := attempts.Begin(id); err != nil {
		t.Fatal(err)
	}
	if err := attempts.Release(id); err != nil {
		t.Fatalf("pre-launch release = %v", err)
	}
	if state, err := attempts.State(id); err != nil || state != StateReleased {
		t.Fatalf("pre-launch release state = %q, %v", state, err)
	}
	if err := attempts.Begin(mustAttemptID(t)); err != nil {
		t.Fatalf("pre-launch release refused the next admission: %v", err)
	}
}

// TestArtworkReleaseLaunchedRefused requires Release to refuse a launched or
// unknown attempt without changing its record, and to keep redispatch refused.
func TestArtworkReleaseLaunchedRefused(t *testing.T) {
	t.Run("launched", func(t *testing.T) {
		attempts, err := NewAttempts(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		id := mustAttemptID(t)
		if err := attempts.Begin(id); err != nil {
			t.Fatal(err)
		}
		if _, err := attempts.MarkLaunched(id); err != nil {
			t.Fatal(err)
		}
		if err := attempts.Release(id); !errors.Is(err, ErrUncertain) {
			t.Fatalf("Release of a launched attempt = %v, want uncertainty", err)
		}
		if state, err := attempts.State(id); err != nil || state != StateRunning {
			t.Fatalf("launched release changed state = %q, %v", state, err)
		}
		if active, err := attempts.activeID(); err != nil || active != id {
			t.Fatalf("launched release changed the lock = %x, %v", active, err)
		}
		if err := attempts.Begin(mustAttemptID(t)); !errors.Is(err, ErrUncertain) {
			t.Fatalf("launched release admitted a replacement: %v", err)
		}
	})
	t.Run("unknown", func(t *testing.T) {
		attempts, err := NewAttempts(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		id := mustAttemptID(t)
		if err := attempts.Begin(id); err != nil {
			t.Fatal(err)
		}
		if _, err := attempts.MarkLaunched(id); err != nil {
			t.Fatal(err)
		}
		result := matchingGuardianResult(t, id)
		result.Completion.State = child.CompletionUnknown
		if state, err := attempts.Observe(result); err != nil || state != StateUnknown {
			t.Fatalf("unknown observation = %q, %v", state, err)
		}
		if err := attempts.Release(id); !errors.Is(err, ErrUncertain) {
			t.Fatalf("Release of an unknown attempt = %v, want uncertainty", err)
		}
		if state, err := attempts.State(id); err != nil || state != StateUnknown {
			t.Fatalf("unknown release changed state = %q, %v", state, err)
		}
		if err := attempts.Begin(mustAttemptID(t)); !errors.Is(err, ErrUncertain) {
			t.Fatalf("unknown release admitted a replacement: %v", err)
		}
	})
}

// TestArtworkCompleteIgnoresPostCommitCleanupFailure requires a directory-sync
// failure after the durable completion to be cleanup: Complete returns nil, the
// record stays complete, and the next admission proceeds.
func TestArtworkCompleteIgnoresPostCommitCleanupFailure(t *testing.T) {
	attempts, err := NewAttempts(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := mustAttemptID(t)
	if err := attempts.Begin(id); err != nil {
		t.Fatal(err)
	}
	launch, err := attempts.MarkLaunched(id)
	if err != nil {
		t.Fatal(err)
	}
	result := matchingGuardianResult(t, id)
	previous := syncDir
	syncDir = func(string) error { return errors.New("cleanup sync refused") }
	t.Cleanup(func() { syncDir = previous })
	if err := attempts.Complete(id, launch, result); err != nil {
		t.Fatalf("post-commit cleanup failure retracted the completion: %v", err)
	}
	if state, err := attempts.State(id); err != nil || state != StateComplete {
		t.Fatalf("completed state = %q, %v", state, err)
	}
	if err := attempts.Begin(mustAttemptID(t)); err != nil {
		t.Fatalf("completed attempt refused the next admission: %v", err)
	}
}

// matchingGuardianResult returns a real guardian result for id.
func matchingGuardianResult(t *testing.T, id child.AttemptID) child.Result {
	t.Helper()
	result, err := child.Run(t.Context(), child.Spec{
		Path:      os.Args[0],
		Args:      []string{"-test.run=^TestArtworkNoopProcess$"},
		Dir:       t.TempDir(),
		Timeout:   20 * time.Second,
		AttemptID: id,
	})
	if err != nil || result.Completion.AttemptID != id || result.Completion.State != child.TreeQuiescent {
		t.Fatalf("guardian result = %+v, %v", result.Completion, err)
	}
	return result
}

// TestArtworkForeignObserveKeepsLiveAttempt requires a foreign completion to
// leave a live active attempt, its lock and its reservation untouched, and a
// later match to still complete it.
func TestArtworkForeignObserveKeepsLiveAttempt(t *testing.T) {
	dir := t.TempDir()
	attempts, err := NewAttempts(dir)
	if err != nil {
		t.Fatal(err)
	}
	id := mustAttemptID(t)
	if err := attempts.Begin(id); err != nil {
		t.Fatal(err)
	}
	if err := attempts.RecordReservation(id, 4242); err != nil {
		t.Fatal(err)
	}
	foreign := mustAttemptID(t)
	result, err := child.Run(t.Context(), child.Spec{
		Path:      os.Args[0],
		Args:      []string{"-test.run=^TestArtworkNoopProcess$"},
		Dir:       t.TempDir(),
		Timeout:   20 * time.Second,
		AttemptID: foreign,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := attempts.Observe(result); err == nil {
		t.Fatal("foreign observation was accepted")
	}
	if state, err := attempts.State(id); err != nil || state != StateRunning {
		t.Fatalf("foreign observation changed the live attempt = %q, %v", state, err)
	}
	if active, err := attempts.activeID(); err != nil || active != id {
		t.Fatalf("foreign observation changed the lock = %x, %v", active, err)
	}
	if reserved, err := attempts.Reserved(id); err != nil || reserved != 4242 {
		t.Fatalf("foreign observation changed the reservation = %d, %v", reserved, err)
	}
	launch, err := attempts.MarkLaunched(id)
	if err != nil {
		t.Fatal(err)
	}
	own, err := child.Run(t.Context(), child.Spec{
		Path:      os.Args[0],
		Args:      []string{"-test.run=^TestArtworkNoopProcess$"},
		Dir:       t.TempDir(),
		Timeout:   20 * time.Second,
		AttemptID: id,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := attempts.Complete(id, launch, own); err != nil {
		t.Fatalf("matching completion after foreign observation = %v", err)
	}
}

// TestArtworkOrphanLockRecovery requires a lock written before its record (the
// crash-during-Begin window) to be removed rather than blocking forever.
func TestArtworkOrphanLockRecovery(t *testing.T) {
	dir := t.TempDir()
	attempts, err := NewAttempts(dir)
	if err != nil {
		t.Fatal(err)
	}
	orphan := mustAttemptID(t)
	if err := os.WriteFile(filepath.Join(dir, "active.lock"), []byte(hex.EncodeToString(orphan[:])+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := attempts.Begin(mustAttemptID(t)); err != nil {
		t.Fatalf("orphan lock blocked admission: %v", err)
	}
}

// TestArtworkResolvedLockRace requires a resolved lock left behind by a crash
// to be cleared once, so exactly one of two racing writers is admitted.
func TestArtworkResolvedLockRace(t *testing.T) {
	dir := t.TempDir()
	attempts, err := NewAttempts(dir)
	if err != nil {
		t.Fatal(err)
	}
	resolved := mustAttemptID(t)
	if err := os.WriteFile(filepath.Join(dir, "active.lock"), []byte(hex.EncodeToString(resolved[:])+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := attempts.writeRecord(attemptRecord{AttemptID: resolved, State: StateComplete}); err != nil {
		t.Fatal(err)
	}
	ids := []child.AttemptID{mustAttemptID(t), mustAttemptID(t)}
	results := make([]error, len(ids))
	var wg sync.WaitGroup
	for i := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = attempts.Begin(ids[i])
		}()
	}
	wg.Wait()
	admitted, refused := 0, 0
	for _, err := range results {
		switch {
		case err == nil:
			admitted++
		case errors.Is(err, ErrUncertain), errors.Is(err, ErrBusy):
			refused++
		default:
			t.Fatalf("Begin = %v", err)
		}
	}
	if admitted != 1 || refused != 1 {
		t.Fatalf("admitted=%d refused=%d, want one each", admitted, refused)
	}
}

// TestArtworkCompletionBinding requires a completion to carry the launch
// identity the record issued; a real guardian result for the right attempt but
// no (or another) identity must not release the attempt.
func TestArtworkCompletionBinding(t *testing.T) {
	dir := t.TempDir()
	attempts, err := NewAttempts(dir)
	if err != nil {
		t.Fatal(err)
	}
	id := mustAttemptID(t)
	if err := attempts.Begin(id); err != nil {
		t.Fatal(err)
	}
	launch, err := attempts.MarkLaunched(id)
	if err != nil {
		t.Fatal(err)
	}
	if launch == (child.AttemptID{}) {
		t.Fatal("MarkLaunched issued an empty identity")
	}
	result, err := child.Run(t.Context(), child.Spec{
		Path:      os.Args[0],
		Args:      []string{"-test.run=^TestArtworkNoopProcess$"},
		Dir:       t.TempDir(),
		Timeout:   20 * time.Second,
		AttemptID: id,
	})
	if err != nil || result.Completion.State != child.TreeQuiescent {
		t.Fatalf("guardian result = %+v, %v", result.Completion, err)
	}
	for _, forged := range []child.AttemptID{{}, mustAttemptID(t)} {
		if err := attempts.Complete(id, forged, result); !errors.Is(err, ErrUncertain) {
			t.Fatalf("forged completion = %v, want uncertainty", err)
		}
	}
	if state, err := attempts.State(id); err != nil || state != StateRunning {
		t.Fatalf("forged completion changed state = %q, %v", state, err)
	}
	if err := attempts.Begin(mustAttemptID(t)); !errors.Is(err, ErrUncertain) {
		t.Fatalf("forged completion admitted a replacement: %v", err)
	}
	foreign := mustAttemptID(t)
	foreignResult, err := child.Run(t.Context(), child.Spec{
		Path:      os.Args[0],
		Args:      []string{"-test.run=^TestArtworkNoopProcess$"},
		Dir:       t.TempDir(),
		Timeout:   20 * time.Second,
		AttemptID: foreign,
	})
	if err != nil || foreignResult.Completion.AttemptID != foreign || foreignResult.Completion.State != child.TreeQuiescent {
		t.Fatalf("foreign guardian result = %+v, %v", foreignResult.Completion, err)
	}
	if err := attempts.Complete(id, launch, foreignResult); !errors.Is(err, ErrUncertain) {
		t.Fatalf("foreign completion = %v, want uncertainty", err)
	}
	if state, err := attempts.State(id); err != nil || state != StateRunning {
		t.Fatalf("foreign completion changed state = %q, %v", state, err)
	}
	if err := attempts.Begin(mustAttemptID(t)); !errors.Is(err, ErrUncertain) {
		t.Fatalf("foreign completion admitted a replacement: %v", err)
	}
	if err := attempts.Complete(id, launch, result); err != nil {
		t.Fatalf("bound completion = %v", err)
	}
	if state, err := attempts.State(id); err != nil || state != StateComplete {
		t.Fatalf("bound completion state = %q, %v", state, err)
	}
	if err := attempts.Begin(mustAttemptID(t)); err != nil {
		t.Fatalf("bound completion did not release the lock: %v", err)
	}
}

// TestArtworkDeadReservationNotCharged requires a dead pre-launch record's
// reservation to be reconciled by Begin before any surviving charge, so a valid
// restart is not refused by memory its dead predecessor no longer holds.
func TestArtworkDeadReservationNotCharged(t *testing.T) {
	dir := t.TempDir()
	attempts, err := NewAttempts(filepath.Join(dir, "attempts"))
	if err != nil {
		t.Fatal(err)
	}
	dead := mustAttemptID(t)
	if err := attempts.Begin(dead); err != nil {
		t.Fatal(err)
	}
	record, err := attempts.readRecord(dead)
	if err != nil {
		t.Fatal(err)
	}
	// Larger than the restart budget, so only Begin's reconciliation can let
	// the restart through; charging before Begin would refuse it.
	record.PID, record.Start, record.Boot, record.Reserved = 1<<30, 0, "", 1<<40
	if err := attempts.writeRecord(record); err != nil {
		t.Fatal(err)
	}
	budget := NewBudget(PreparationCost() + 1<<20)
	runner := &Runner{
		WorkerPath:        os.Args[0],
		StageRoot:         filepath.Join(dir, "stage"),
		Attempts:          attempts,
		Budget:            budget,
		WorkerReservation: 1 << 20,
		Timeout:           3 * time.Minute,
		workerArgs:        []string{"-test.run=^TestArtworkWorkerProcess$"},
	}
	if _, err := runner.Encode(t.Context(), bytes.NewReader(jpegSource(t, 64, 64)), KindPoster, mustAttemptID(t)); err != nil {
		t.Fatalf("dead reservation was charged against the restart: %v", err)
	}
	if used := budget.Used(); used != 0 {
		t.Fatalf("budget still reserves %d bytes", used)
	}
	if state, err := attempts.State(dead); err != nil || state != StateReleased {
		t.Fatalf("dead record state = %q, %v, want released", state, err)
	}
}

// TestArtworkReservationRoundTrip requires the persisted reservation to survive
// a new Attempts handle over the same directory.
func TestArtworkReservationRoundTrip(t *testing.T) {
	dir := t.TempDir()
	attempts, err := NewAttempts(dir)
	if err != nil {
		t.Fatal(err)
	}
	id := mustAttemptID(t)
	if err := attempts.Begin(id); err != nil {
		t.Fatal(err)
	}
	if err := attempts.RecordReservation(id, 12345); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewAttempts(dir)
	if err != nil {
		t.Fatal(err)
	}
	if reserved, err := reopened.Reserved(id); err != nil || reserved != 12345 {
		t.Fatalf("persisted reservation = %d, %v", reserved, err)
	}
}
