package install

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// Recovery bundle refusals. A refused bundle publishes nothing and never
// touches the live database or its ciphertext: missing or mismatched key
// material leaves every record exactly as it stood.
var (
	ErrRecoveryKeyMissing   = errors.New("install: recovery_key_missing")
	ErrRecoveryKeyMismatch  = errors.New("install: recovery_key_mismatch")
	ErrRecoveryOutputUnsafe = errors.New("install: recovery_output_unsafe")
)

const (
	recoveryKeySize      = 32
	recoveryMaxKeys      = 128
	recoveryDatabase     = "database.db"
	recoveryManifestFile = "manifest.json"
	keyIDPatternLen      = 64
)

// RecoveryBundleKey is one validated key the caller resolved from the
// secret owner: ID is the fingerprint (hex SHA-256 of Bytes). The bytes
// travel only into the bundle's own owner-only key file, never a manifest.
type RecoveryBundleKey struct {
	ID    string
	Bytes []byte
}

// RecoveryBundleRecord is the published bundle's safe summary: digests and
// entry names only, never key bytes.
type RecoveryBundleRecord struct {
	Dir             string
	DatabaseSHA256  string
	SchemaVersion   int64
	SizeBytes       int64
	KeyIncluded     bool
	KeyFingerprints []string
	Entries         []string
}

type recoveryManifest struct {
	Version         int      `json:"version"`
	CreatedAt       string   `json:"createdAt"`
	Database        string   `json:"database"`
	DatabaseSHA256  string   `json:"databaseSha256"`
	SchemaVersion   int64    `json:"schemaVersion"`
	SizeBytes       int64    `json:"sizeBytes"`
	KeyIncluded     bool     `json:"keyIncluded"`
	KeyFingerprints []string `json:"keyFingerprints"`
	MediaIncluded   bool     `json:"mediaIncluded"`
}

// CreateRecoveryBundle publishes one fresh recovery bundle at outputDir:
// a validated database.db snapshot, a fixed manifest.json naming only
// metadata and digests, and — only when includeKey is explicitly set for
// this invocation — one owner-only key file per validated referenced key.
// The output directory (0700) and every entry (0600) are owner-only; the
// directory must not exist, must sit outside the data directory, and no
// existing path component may be a symlink. Publication happens through a
// same-parent staging directory and no-replacement links, so a failure
// leaves no usable bundle: the manifest is the completion marker and a
// partially linked directory is removed again. Media files are never
// included, and a database-only bundle never claims key recovery.
func CreateRecoveryBundle(ctx context.Context, db *store.DB, l Layout, outputDir string, includeKey bool, keys []RecoveryBundleKey) (record RecoveryBundleRecord, err error) {
	if err := namespaceBarrier(); err != nil {
		return RecoveryBundleRecord{}, err
	}
	validated, err := validateRecoveryKeys(includeKey, keys)
	if err != nil {
		return RecoveryBundleRecord{}, err
	}
	out, parent, err := recoveryOutput(outputDir, l)
	if err != nil {
		return RecoveryBundleRecord{}, err
	}
	current := fileSizeBytes(l.DB())
	if err := checkCapacity(parent, availableDiskBytes, 0, current, 0); err != nil {
		return RecoveryBundleRecord{}, fmt.Errorf("install: recovery_bundle: %w", err)
	}
	token, err := newBackupToken()
	if err != nil {
		return RecoveryBundleRecord{}, fmt.Errorf("install: recovery_bundle: %w", err)
	}
	staging := filepath.Join(parent, ".boxset-recovery-"+token)
	if err := os.Mkdir(staging, 0o700); err != nil {
		return RecoveryBundleRecord{}, fmt.Errorf("install: recovery_bundle: %w", err)
	}
	published := false
	defer func() {
		if err == nil {
			return
		}
		// Remove only what this call made: staging always, and the output
		// directory only while publication is still incomplete.
		err = errors.Join(err, removeTreeFiles(staging))
		if !published {
			err = errors.Join(err, removeTreeFiles(out))
		}
	}()

	stagedDB := filepath.Join(staging, recoveryDatabase)
	if err := db.SnapshotInto(ctx, stagedDB); err != nil {
		return RecoveryBundleRecord{}, fmt.Errorf("install: recovery_bundle: %w", err)
	}
	if err := verify(ctx, stagedDB); err != nil {
		return RecoveryBundleRecord{}, fmt.Errorf("install: recovery_bundle_verify: %w", err)
	}
	if err := os.Chmod(stagedDB, 0o600); err != nil {
		return RecoveryBundleRecord{}, fmt.Errorf("install: recovery_bundle: %w", err)
	}
	if err := syncFile(stagedDB); err != nil {
		return RecoveryBundleRecord{}, fmt.Errorf("install: recovery_bundle: %w", err)
	}
	digest, err := backupSHA256(stagedDB)
	if err != nil {
		return RecoveryBundleRecord{}, fmt.Errorf("install: recovery_bundle: %w", err)
	}
	info, err := os.Stat(stagedDB)
	if err != nil {
		return RecoveryBundleRecord{}, fmt.Errorf("install: recovery_bundle: %w", err)
	}

	var fingerprints []string
	entries := []string{recoveryDatabase}
	for _, k := range validated {
		name := k.ID + ".key"
		if err := WriteSecretFile(filepath.Join(staging, name), k.Bytes); err != nil {
			return RecoveryBundleRecord{}, fmt.Errorf("install: recovery_bundle: %w", err)
		}
		fingerprints = append(fingerprints, k.ID)
		entries = append(entries, name)
	}
	manifest := recoveryManifest{
		Version:         1,
		CreatedAt:       time.Now().UTC().Format(time.RFC3339),
		Database:        recoveryDatabase,
		DatabaseSHA256:  digest,
		SchemaVersion:   backupSchemaVersion(ctx, stagedDB),
		SizeBytes:       info.Size(),
		KeyIncluded:     includeKey,
		KeyFingerprints: fingerprints,
		MediaIncluded:   false,
	}
	manifestBytes, err := json.Marshal(manifest)
	if err != nil {
		return RecoveryBundleRecord{}, fmt.Errorf("install: recovery_bundle: %w", err)
	}
	if err := WriteSecretFile(filepath.Join(staging, recoveryManifestFile), manifestBytes); err != nil {
		return RecoveryBundleRecord{}, fmt.Errorf("install: recovery_bundle: %w", err)
	}
	entries = append(entries, recoveryManifestFile)
	if err := syncDir(staging); err != nil {
		return RecoveryBundleRecord{}, fmt.Errorf("install: recovery_bundle: %w", err)
	}

	// Publish: create the fresh directory exclusively, link each entry in
	// without replacement, then flush both directories. The manifest
	// links last among the fixed entries it can, so an interrupted link
	// sequence never reads as a complete bundle.
	if err := os.Mkdir(out, 0o700); err != nil {
		return RecoveryBundleRecord{}, fmt.Errorf("%w: %s", ErrRecoveryOutputUnsafe, out)
	}
	for _, name := range entries {
		if err := os.Link(filepath.Join(staging, name), filepath.Join(out, name)); err != nil {
			return RecoveryBundleRecord{}, fmt.Errorf("install: recovery_bundle_publish: %w", err)
		}
	}
	if err := syncDir(out); err != nil {
		return RecoveryBundleRecord{}, fmt.Errorf("install: recovery_bundle_publish: %w", err)
	}
	if err := syncDir(parent); err != nil {
		return RecoveryBundleRecord{}, fmt.Errorf("install: recovery_bundle_publish: %w", err)
	}
	published = true
	if err := removeTreeFiles(staging); err != nil {
		return RecoveryBundleRecord{}, fmt.Errorf("install: recovery_bundle_publish: %w", err)
	}
	if err := syncDir(parent); err != nil {
		return RecoveryBundleRecord{}, fmt.Errorf("install: recovery_bundle_publish: %w", err)
	}
	// Fixed entry order in the record: database, keys, manifest.
	ordered := []string{recoveryDatabase}
	ordered = append(ordered, entries[1:len(entries)-1]...)
	ordered = append(ordered, recoveryManifestFile)
	if fingerprints == nil {
		fingerprints = []string{}
	}
	return RecoveryBundleRecord{
		Dir:             out,
		DatabaseSHA256:  digest,
		SchemaVersion:   manifest.SchemaVersion,
		SizeBytes:       info.Size(),
		KeyIncluded:     includeKey,
		KeyFingerprints: fingerprints,
		Entries:         ordered,
	}, nil
}

// validateRecoveryKeys admits key material only for an explicit opt-in:
// no keys supplied is missing, and bytes whose fingerprint is not their
// claimed ID (or not exactly one key of bytes) are a mismatch. Without
// the opt-in the supplied keys are ignored entirely and never written.
func validateRecoveryKeys(includeKey bool, keys []RecoveryBundleKey) ([]RecoveryBundleKey, error) {
	if !includeKey {
		return nil, nil
	}
	if len(keys) == 0 {
		return nil, ErrRecoveryKeyMissing
	}
	if len(keys) > recoveryMaxKeys {
		return nil, fmt.Errorf("%w: too many keys", ErrRecoveryKeyMismatch)
	}
	seen := make(map[string]bool, len(keys))
	out := make([]RecoveryBundleKey, 0, len(keys))
	for _, k := range keys {
		sum := sha256.Sum256(k.Bytes)
		if len(k.Bytes) != recoveryKeySize || len(k.ID) != keyIDPatternLen ||
			hex.EncodeToString(sum[:]) != k.ID || seen[k.ID] {
			return nil, fmt.Errorf("%w: %s", ErrRecoveryKeyMismatch, k.ID)
		}
		seen[k.ID] = true
		out = append(out, k)
	}
	slices.SortFunc(out, func(a, b RecoveryBundleKey) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}

// recoveryOutput resolves the fresh output path and its existing parent,
// refusing a path inside the data directory, through any symlinked
// component, or onto an existing entry.
func recoveryOutput(outputDir string, l Layout) (out, parent string, err error) {
	if outputDir == "" || !filepath.IsAbs(outputDir) {
		return "", "", fmt.Errorf("%w: output must be an absolute path", ErrRecoveryOutputUnsafe)
	}
	out = filepath.Clean(outputDir)
	parent = filepath.Dir(out)
	// Every existing component must be a plain directory entry: a symlink
	// anywhere in the chain could redirect the bundle into a managed root.
	for p := out; ; {
		info, statErr := os.Lstat(p)
		switch {
		case statErr == nil:
			if info.Mode()&os.ModeSymlink != 0 {
				return "", "", fmt.Errorf("%w: %s is a symlink", ErrRecoveryOutputUnsafe, p)
			}
			if p == out {
				return "", "", fmt.Errorf("%w: %s already exists", ErrRecoveryOutputUnsafe, out)
			}
			if !info.IsDir() {
				return "", "", fmt.Errorf("%w: %s is not a directory", ErrRecoveryOutputUnsafe, p)
			}
		case errors.Is(statErr, os.ErrNotExist):
			if p == out {
				// The one component allowed to be absent.
			} else {
				return "", "", fmt.Errorf("%w: parent %s does not exist", ErrRecoveryOutputUnsafe, parent)
			}
		default:
			return "", "", fmt.Errorf("%w: %s: %v", ErrRecoveryOutputUnsafe, p, statErr)
		}
		if p == parent {
			break
		}
		if p == out {
			p = parent
		} else {
			p = filepath.Dir(p)
		}
	}
	resolvedParent, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return "", "", fmt.Errorf("%w: %s: %v", ErrRecoveryOutputUnsafe, parent, err)
	}
	dataDir, err := ResolveDir(l.Dir)
	if err != nil {
		return "", "", fmt.Errorf("%w: %v", ErrRecoveryOutputUnsafe, err)
	}
	resolvedOut := filepath.Join(resolvedParent, filepath.Base(out))
	if resolvedOut == dataDir || strings.HasPrefix(resolvedOut, dataDir+string(os.PathSeparator)) {
		return "", "", fmt.Errorf("%w: output inside the data directory", ErrRecoveryOutputUnsafe)
	}
	return out, resolvedParent, nil
}

// removeTreeFiles removes the regular files this package staged or linked
// in dir and then the directory itself. Foreign entries are left alone:
// os.Remove refuses a non-empty directory, and symlinks are never followed.
func removeTreeFiles(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var errs []error
	for _, e := range entries {
		if e.Type().IsRegular() {
			errs = append(errs, os.Remove(filepath.Join(dir, e.Name())))
		}
	}
	errs = append(errs, os.Remove(dir))
	return errors.Join(errs...)
}
