package install

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Restore-test states a published copy carries. Only a receipt bound to the
// copy's own digest and schema may read passed or failed: a malformed
// receipt reads unavailable, and an absent or digest-invalidated receipt
// reads never — validation alone never counts as a restore test.
const (
	BackupTestNever       = "never"
	BackupTestPassed      = "passed"
	BackupTestFailed      = "failed"
	BackupTestUnavailable = "unavailable"
)

var (
	// ErrBackupTestPinConflict: a pin for this copy is held for a different
	// digest or principal, or the release digest does not match the held pin.
	ErrBackupTestPinConflict = errors.New("install: backup_test_pin_conflict")
	// ErrBackupTestPinNotHeld: no pin is held for this copy.
	ErrBackupTestPinNotHeld = errors.New("install: backup_test_pin_not_held")
	// ErrBackupTestReceiptInvalid: a receipt or pin does not validate.
	ErrBackupTestReceiptInvalid = errors.New("install: backup_test_receipt_invalid")
)

// The durable pin and receipt a restore test owns live beside the copies
// they name, under the same owner-only directory discipline as publication:
// a held pin protects its copy (scheduled retention's protected set reads
// PinnedBackupTokens), and the receipt is the only durable restore-test
// truth ListBackups ever projects.
const (
	backupTestPinSuffix     = ".test-pin.json"
	backupTestReceiptSuffix = ".test.json"
	backupTestFileBound     = 8192
)

var backupTestReasonPattern = regexp.MustCompile(`^[a-z_]{1,64}$`)

// BackupTestPin is one held restore-test pin: the copy and digest a test
// claimed, and the principal that claimed it. It carries no secret.
type BackupTestPin struct {
	Token        string    `json:"backup"`
	SHA256       string    `json:"sha256"`
	PrincipalRef string    `json:"principalRef"`
	AcquiredAt   time.Time `json:"acquiredAt"`
}

func (p BackupTestPin) valid() error {
	if !backupTokenPattern.MatchString(p.Token) {
		return fmt.Errorf("%w: pin backup", ErrBackupTestReceiptInvalid)
	}
	if !validSHA256Hex(p.SHA256) {
		return fmt.Errorf("%w: pin sha256", ErrBackupTestReceiptInvalid)
	}
	if len(p.PrincipalRef) < 1 || len(p.PrincipalRef) > 128 || strings.ContainsAny(p.PrincipalRef, "\n\r\x00") {
		return fmt.Errorf("%w: pin principal", ErrBackupTestReceiptInvalid)
	}
	return nil
}

func validSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := range s {
		c := s[i]
		digit := c >= '0' && c <= '9'
		lower := c >= 'a' && c <= 'f'
		if !digit && !lower {
			return false
		}
	}
	return true
}

// BackupTestPinPath is the held pin file of one copy.
func BackupTestPinPath(l Layout, token string) string {
	return filepath.Join(l.Backups(), token+backupTestPinSuffix)
}

// BackupTestReceiptPath is the restore-test receipt file of one copy.
func BackupTestReceiptPath(l Layout, token string) string {
	return filepath.Join(l.Backups(), token+backupTestReceiptSuffix)
}

// AcquireBackupTestPin holds pin with a no-replacement create, flushed file
// and directory first. It returns the pin file's digest: the job this pin
// admits carries it, and the handler releases only the pin whose bytes hash
// to it. Re-acquiring the same claim (same copy, digest and principal)
// returns the held pin's digest with created=false; a different claim is a
// conflict, never a second pin.
func AcquireBackupTestPin(l Layout, pin BackupTestPin) (digest string, created bool, err error) {
	if err := pin.valid(); err != nil {
		return "", false, err
	}
	if err := os.MkdirAll(l.Backups(), 0o700); err != nil {
		return "", false, err
	}
	body, err := json.Marshal(pin)
	if err != nil {
		return "", false, err
	}
	path := BackupTestPinPath(l, pin.Token)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			held, heldDigest, _, heldErr := ReadBackupTestPin(l, pin.Token)
			if heldErr != nil {
				return "", false, heldErr
			}
			if held.SHA256 != pin.SHA256 || held.PrincipalRef != pin.PrincipalRef {
				return "", false, fmt.Errorf("%w: %s", ErrBackupTestPinConflict, pin.Token)
			}
			return heldDigest, false, nil
		}
		return "", false, err
	}
	stored := false
	defer func() {
		if !stored {
			_ = f.Close()
			_ = os.Remove(path)
		}
	}()
	if _, err := f.Write(body); err != nil {
		return "", false, err
	}
	if err := f.Sync(); err != nil {
		return "", false, err
	}
	if err := f.Close(); err != nil {
		return "", false, err
	}
	if err := syncDir(l.Backups()); err != nil {
		return "", false, err
	}
	stored = true
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]), true, nil
}

// ReadBackupTestPin reads the held pin of token, returning the pin, the
// digest of its exact file bytes and whether one is held.
func ReadBackupTestPin(l Layout, token string) (BackupTestPin, string, bool, error) {
	if !backupTokenPattern.MatchString(token) {
		return BackupTestPin{}, "", false, fmt.Errorf("%w: pin backup", ErrBackupTestReceiptInvalid)
	}
	body, err := readBoundedLocal(BackupTestPinPath(l, token))
	if errors.Is(err, fs.ErrNotExist) {
		return BackupTestPin{}, "", false, nil
	}
	if err != nil {
		return BackupTestPin{}, "", false, err
	}
	var pin BackupTestPin
	if err := json.Unmarshal(body, &pin); err != nil {
		return BackupTestPin{}, "", false, fmt.Errorf("%w: pin: %v", ErrBackupTestReceiptInvalid, err)
	}
	if err := pin.valid(); err != nil || pin.Token != token {
		return BackupTestPin{}, "", false, fmt.Errorf("%w: pin identity", ErrBackupTestReceiptInvalid)
	}
	sum := sha256.Sum256(body)
	return pin, hex.EncodeToString(sum[:]), true, nil
}

// ReleaseBackupTestPin releases the pin of token only when its bytes still
// hash to digest — one release, by the holder that acquired it. A second
// release, or a digest that does not match the held pin, releases nothing.
func ReleaseBackupTestPin(l Layout, token, digest string) error {
	_, heldDigest, held, err := ReadBackupTestPin(l, token)
	if err != nil {
		return err
	}
	if !held {
		return fmt.Errorf("%w: %s", ErrBackupTestPinNotHeld, token)
	}
	if heldDigest != digest {
		return fmt.Errorf("%w: %s", ErrBackupTestPinConflict, token)
	}
	if err := os.Remove(BackupTestPinPath(l, token)); err != nil {
		return err
	}
	return syncDir(l.Backups())
}

// PinnedBackupTokens is the protected set a held restore-test pin names:
// every copy token with a pin file, for retention's live-holder check.
func PinnedBackupTokens(l Layout) (map[string]bool, error) {
	entries, err := os.ReadDir(l.Backups())
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]bool{}, nil
	}
	if err != nil {
		return nil, err
	}
	pinned := map[string]bool{}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, backupTestPinSuffix) || !e.Type().IsRegular() {
			continue
		}
		token := strings.TrimSuffix(name, backupTestPinSuffix)
		if backupTokenPattern.MatchString(token) {
			pinned[token] = true
		}
	}
	return pinned, nil
}

// BackupTestReceipt is the durable outcome of one actual isolated restore
// test, bound to the copy's digest and schema, the job that ran it and the
// instant it completed. Changed copy bytes invalidate it at read time.
type BackupTestReceipt struct {
	Token         string    `json:"backup"`
	SHA256        string    `json:"sha256"`
	SchemaVersion int64     `json:"schemaVersion"`
	Result        string    `json:"result"`
	ReasonCode    string    `json:"reasonCode"`
	JobID         int64     `json:"jobId"`
	TestedAt      time.Time `json:"testedAt"`
}

func (r BackupTestReceipt) valid() error {
	if !backupTokenPattern.MatchString(r.Token) {
		return fmt.Errorf("%w: receipt backup", ErrBackupTestReceiptInvalid)
	}
	if !validSHA256Hex(r.SHA256) {
		return fmt.Errorf("%w: receipt sha256", ErrBackupTestReceiptInvalid)
	}
	if r.SchemaVersion < 0 {
		return fmt.Errorf("%w: receipt schema", ErrBackupTestReceiptInvalid)
	}
	if r.Result != BackupTestPassed && r.Result != BackupTestFailed {
		return fmt.Errorf("%w: receipt result", ErrBackupTestReceiptInvalid)
	}
	if !backupTestReasonPattern.MatchString(r.ReasonCode) {
		return fmt.Errorf("%w: receipt reason", ErrBackupTestReceiptInvalid)
	}
	if r.JobID < 1 {
		return fmt.Errorf("%w: receipt job", ErrBackupTestReceiptInvalid)
	}
	if r.TestedAt.IsZero() {
		return fmt.Errorf("%w: receipt time", ErrBackupTestReceiptInvalid)
	}
	return nil
}

// WriteBackupTestReceipt publishes one receipt atomically: a flushed
// temporary file renamed over the copy's receipt name, then the directory
// flush. A later completed test replaces the earlier receipt whole.
func WriteBackupTestReceipt(l Layout, r BackupTestReceipt) error {
	if err := r.valid(); err != nil {
		return err
	}
	if err := os.MkdirAll(l.Backups(), 0o700); err != nil {
		return err
	}
	body, err := json.Marshal(r)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(l.Backups(), ".test-receipt-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	published := false
	defer func() {
		_ = tmp.Close()
		if !published {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(body); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, BackupTestReceiptPath(l, r.Token)); err != nil {
		return err
	}
	published = true
	return syncDir(l.Backups())
}

// BackupTestStatus is the restore-test truth of one copy as its files state
// it now: the receipt's state only when the receipt still binds this exact
// digest and schema.
type BackupTestStatus struct {
	State    string
	TestedAt time.Time
}

// ReadBackupTestStatus classifies token's receipt against the copy's own
// digest and schema. Absence and digest/schema invalidation read never; a
// present but malformed receipt reads unavailable, never passed.
func ReadBackupTestStatus(l Layout, token, sha256Hex string, schemaVersion int64) BackupTestStatus {
	if !backupTokenPattern.MatchString(token) {
		return BackupTestStatus{State: BackupTestUnavailable}
	}
	body, err := readBoundedLocal(BackupTestReceiptPath(l, token))
	if errors.Is(err, fs.ErrNotExist) {
		return BackupTestStatus{State: BackupTestNever}
	}
	if err != nil {
		return BackupTestStatus{State: BackupTestUnavailable}
	}
	var r BackupTestReceipt
	if err := json.Unmarshal(body, &r); err != nil || r.valid() != nil || r.Token != token {
		return BackupTestStatus{State: BackupTestUnavailable}
	}
	if r.SHA256 != sha256Hex || r.SchemaVersion != schemaVersion {
		return BackupTestStatus{State: BackupTestNever}
	}
	return BackupTestStatus{State: r.Result, TestedAt: r.TestedAt}
}

// readBoundedLocal reads one small owned status file whole, refusing an
// over-bound one without holding it whole.
func readBoundedLocal(path string) ([]byte, error) {
	link, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !link.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s", ErrBackupTestReceiptInvalid, filepath.Base(path))
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > backupTestFileBound {
		return nil, fmt.Errorf("%w: %s", ErrBackupTestReceiptInvalid, filepath.Base(path))
	}
	body, err := io.ReadAll(io.LimitReader(f, backupTestFileBound+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > backupTestFileBound {
		return nil, fmt.Errorf("%w: %s", ErrBackupTestReceiptInvalid, filepath.Base(path))
	}
	return body, nil
}
