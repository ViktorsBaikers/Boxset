package install

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func testPin(token, sha string) BackupTestPin {
	return BackupTestPin{
		Token:        token,
		SHA256:       sha,
		PrincipalRef: "user:7",
		AcquiredAt:   time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC),
	}
}

func TestBackupTestPinLifecycle(t *testing.T) {
	l := Layout{Dir: t.TempDir()}
	token := strings.Repeat("a", 32)
	sha := strings.Repeat("b", 64)

	digest, created, err := AcquireBackupTestPin(l, testPin(token, sha))
	if err != nil || !created || digest == "" {
		t.Fatalf("acquire = %q created=%v err=%v", digest, created, err)
	}
	// Replay of the same claim returns the held pin, never a second one.
	again, created, err := AcquireBackupTestPin(l, testPin(token, sha))
	if err != nil || created || again != digest {
		t.Fatalf("replay acquire = %q created=%v err=%v, want held %q", again, created, err, digest)
	}
	// A different digest or principal conflicts and holds nothing new.
	other := testPin(token, strings.Repeat("c", 64))
	if _, _, err := AcquireBackupTestPin(l, other); !errors.Is(err, ErrBackupTestPinConflict) {
		t.Fatalf("changed-digest acquire err = %v, want pin conflict", err)
	}
	pinned, err := PinnedBackupTokens(l)
	if err != nil || !pinned[token] {
		t.Fatalf("pinned = %v err=%v, want the held token protected", pinned, err)
	}
	// Release needs the acquiring digest, exactly once.
	if err := ReleaseBackupTestPin(l, token, strings.Repeat("0", 64)); !errors.Is(err, ErrBackupTestPinConflict) {
		t.Fatalf("wrong-digest release err = %v, want pin conflict", err)
	}
	if err := ReleaseBackupTestPin(l, token, digest); err != nil {
		t.Fatalf("release err = %v", err)
	}
	if err := ReleaseBackupTestPin(l, token, digest); !errors.Is(err, ErrBackupTestPinNotHeld) {
		t.Fatalf("second release err = %v, want pin not held (one release only)", err)
	}
	pinned, err = PinnedBackupTokens(l)
	if err != nil || pinned[token] {
		t.Fatalf("pinned after release = %v err=%v, want unprotected", pinned, err)
	}
}

func TestBackupTestReceiptStates(t *testing.T) {
	l := Layout{Dir: t.TempDir()}
	token := strings.Repeat("d", 32)
	sha := strings.Repeat("e", 64)

	if got := ReadBackupTestStatus(l, token, sha, 53); got.State != BackupTestNever {
		t.Fatalf("absent receipt = %q, want never (validation is not a test)", got.State)
	}
	at := time.Date(2026, 12, 15, 11, 0, 0, 0, time.UTC)
	receipt := BackupTestReceipt{
		Token: token, SHA256: sha, SchemaVersion: 53,
		Result: BackupTestPassed, ReasonCode: "backup_test_passed",
		JobID: 9, TestedAt: at,
	}
	if err := WriteBackupTestReceipt(l, receipt); err != nil {
		t.Fatal(err)
	}
	got := ReadBackupTestStatus(l, token, sha, 53)
	if got.State != BackupTestPassed || !got.TestedAt.Equal(at) {
		t.Fatalf("bound receipt = %+v, want passed at %v", got, at)
	}
	// Changed copy bytes invalidate the receipt: never, never passed again.
	if got := ReadBackupTestStatus(l, token, strings.Repeat("f", 64), 53); got.State != BackupTestNever {
		t.Fatalf("changed-digest receipt = %q, want never", got.State)
	}
	if got := ReadBackupTestStatus(l, token, sha, 54); got.State != BackupTestNever {
		t.Fatalf("changed-schema receipt = %q, want never", got.State)
	}
	// A malformed receipt is unavailable, never a verdict.
	if err := os.WriteFile(BackupTestReceiptPath(l, token), []byte("{nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ReadBackupTestStatus(l, token, sha, 53); got.State != BackupTestUnavailable {
		t.Fatalf("malformed receipt = %q, want unavailable", got.State)
	}
	// A result outside the receipt vocabulary never validates.
	bad := receipt
	bad.Result = "unknown"
	if err := WriteBackupTestReceipt(l, bad); !errors.Is(err, ErrBackupTestReceiptInvalid) {
		t.Fatalf("write bad receipt err = %v, want receipt invalid", err)
	}
}
