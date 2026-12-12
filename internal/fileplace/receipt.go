package fileplace

// Restored-bin adoption: a loaded backup can leave bin entries whose files the
// restored database does not know. Adoption is durable and idempotent, and the
// entry is never purged inside the 7-day retention window or the 24-hour floor.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// BinRetention is the default retention of an adopted restored bin entry.
const BinRetention = 7 * 24 * time.Hour

// BinFloor is the shortest retention an adopted restored entry may have.
const BinFloor = 24 * time.Hour

// BinDirectory is the same-filesystem recycle directory every media root keeps.
const BinDirectory = ".boxset-recycle"

// maxBinAdoptions bounds one restored-bin inventory.
const maxBinAdoptions = 10000

var binDigestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// RestoredBinEntry is one bin file read from a restored root. RootPath is the
// absolute media root the bin belongs to; the relative path is used exactly.
type RestoredBinEntry struct {
	RootPath     string
	RootID       string
	RelativePath string
	OriginalPath string
	SizeBytes    int64
	SHA256       string
}

// BinAdoption is the durable adoption of one restored bin entry.
type BinAdoption struct {
	ID           int64
	RootID       string
	RelativePath string
	AdoptedAt    int64
	RetainUntil  int64
	Created      bool
}

// HandoffReceiptRef is the immutable local publication receipt of one
// handoff. It proves the historical publish only; the object may since
// have been consumed by the watcher.
type HandoffReceiptRef struct {
	ID          int64  `json:"id"`
	HandoffID   int64  `json:"handoffId"`
	OperationID int64  `json:"operationId"`
	SHA256      string `json:"sha256"`
	State       string `json:"state"`
	CommittedAt int64  `json:"committedAt"`
}

var ErrHandoffReceiptNotFound = errors.New("fileplace: handoff receipt not found")

// ReadHandoffReceipt reads the exact committed receipt by handoff identity.
// A missing or foreign reference is an error, never an empty success.
func (p *Placer) ReadHandoffReceipt(ctx context.Context, handoffID int64) (HandoffReceiptRef, error) {
	if p == nil || p.DB == nil || handoffID <= 0 {
		return HandoffReceiptRef{}, ErrHandoffReceiptNotFound
	}
	var ref HandoffReceiptRef
	err := p.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT id, handoff_id, operation_id, sha256, state, committed_at
			FROM handoff_receipt WHERE handoff_id = ?`, handoffID).
			Scan(&ref.ID, &ref.HandoffID, &ref.OperationID, &ref.SHA256, &ref.State, &ref.CommittedAt)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return HandoffReceiptRef{}, ErrHandoffReceiptNotFound
	}
	return ref, err
}

// BinRetainUntil is the purge instant for one adoption: seven days from the
// adoption itself, never sooner than the 24-hour floor from that same instant.
// A later observation never extends it.
func BinRetainUntil(adoptedAt, _ time.Time) time.Time {
	until := adoptedAt.UTC().Add(BinRetention)
	if floor := adoptedAt.UTC().Add(BinFloor); floor.After(until) {
		until = floor
	}
	return until
}

// containedBinPath proves relative names one regular file under the root's bin.
// os.Root resolves the path inside the root, so an absolute name, a ".." escape
// or a symlink leaving the root is refused by the filesystem itself.
func containedBinPath(root *os.Root, relative string, size int64) error {
	if relative == "" || len(relative) > 1024 || strings.ContainsRune(relative, 0) {
		return fmt.Errorf("fileplace: restored bin path bound")
	}
	clean := path.Clean(filepathToSlash(relative))
	if !fs.ValidPath(clean) || clean == BinDirectory || !strings.HasPrefix(clean, BinDirectory+"/") {
		return fmt.Errorf("fileplace: restored bin path is not inside the bin")
	}
	info, err := root.Lstat(clean)
	if err != nil {
		return fmt.Errorf("fileplace: restored bin file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("fileplace: restored bin entry is not a regular file")
	}
	if info.Size() != size {
		return fmt.Errorf("fileplace: restored bin entry size changed")
	}
	return nil
}

func filepathToSlash(p string) string { return strings.ReplaceAll(p, `\`, "/") }

// AdoptRestoredBin adopts every recovered bin entry in one short writer. The
// pair (root, relative path) makes a repeated restore converge on the row it
// already owns; a changed size or digest on that pair refuses instead of
// overwriting the recovered evidence, and a preserved row is never re-adopted.
func AdoptRestoredBin(ctx context.Context, db *store.DB, entries []RestoredBinEntry, now time.Time) ([]BinAdoption, error) {
	if db == nil {
		return nil, fmt.Errorf("fileplace: restored bin adoption needs its store")
	}
	if len(entries) > maxBinAdoptions {
		return nil, fmt.Errorf("fileplace: restored bin inventory overbound")
	}
	now = now.UTC()
	var out []BinAdoption
	err := db.Write(ctx, func(tx *sql.Tx) error {
		for _, entry := range entries {
			if entry.RootPath == "" || entry.RootID == "" || entry.RelativePath == "" || entry.OriginalPath == "" {
				return fmt.Errorf("fileplace: restored bin entry path")
			}
			if len(entry.RelativePath) > 1024 || len(entry.OriginalPath) > 1024 {
				return fmt.Errorf("fileplace: restored bin path bound")
			}
			if !binDigestPattern.MatchString(entry.SHA256) {
				return fmt.Errorf("fileplace: restored bin digest")
			}
			root, rootErr := os.OpenRoot(entry.RootPath)
			if rootErr != nil {
				return fmt.Errorf("fileplace: restored root: %w", rootErr)
			}
			containmentErr := containedBinPath(root, entry.RelativePath, entry.SizeBytes)
			closeErr := root.Close()
			if containmentErr != nil {
				return containmentErr
			}
			if closeErr != nil {
				return fmt.Errorf("fileplace: restored root: %w", closeErr)
			}

			adoption := BinAdoption{RootID: entry.RootID, RelativePath: entry.RelativePath}
			var (
				adopted        sql.NullInt64
				sizeBytes      int64
				digest, origin string
				state          string
			)
			err := tx.QueryRowContext(ctx, `SELECT id, adopted_at, size_bytes, sha256, origin, state
				FROM fileplace_bin_entry
				WHERE root_id = ? AND relative_path = ? ORDER BY id LIMIT 1`,
				entry.RootID, entry.RelativePath).
				Scan(&adoption.ID, &adopted, &sizeBytes, &digest, &origin, &state)
			switch {
			case err == nil:
				if sizeBytes != entry.SizeBytes || digest != entry.SHA256 {
					return fmt.Errorf("fileplace: restored bin entry changed")
				}
				// A preserved or purged row that already owns exactly these bytes
				// is known evidence: the restore keeps it and never adopts over it.
				// Only changed bytes refuse.
				if origin == "adopted" && state == "adopted" {
					if adopted.Valid {
						adoption.AdoptedAt = adopted.Int64
					} else {
						adoption.AdoptedAt = now.Unix()
					}
					adoption.RetainUntil = BinRetainUntil(time.Unix(adoption.AdoptedAt, 0), now).Unix()
				}
				out = append(out, adoption)
				continue
			case !errors.Is(err, sql.ErrNoRows):
				return err
			}
			res, err := tx.ExecContext(ctx, `INSERT INTO fileplace_bin_entry
				(root_id, relative_path, original_path, file_id, slot_id, size_bytes, sha256,
				 origin, preserved_at, adopted_at, state, revision)
				VALUES (?, ?, ?, NULL, NULL, ?, ?, 'adopted', ?, ?, 'adopted', 1)`,
				entry.RootID, entry.RelativePath, entry.OriginalPath, entry.SizeBytes, entry.SHA256,
				now.Unix(), now.Unix())
			if err != nil {
				return err
			}
			adoption.ID, err = res.LastInsertId()
			if err != nil {
				return err
			}
			adoption.AdoptedAt = now.Unix()
			adoption.RetainUntil = BinRetainUntil(now, now).Unix()
			adoption.Created = true
			out = append(out, adoption)
		}
		return nil
	})
	return out, err
}

// AdoptRestoredBins scans every restored media root's bin and adopts the files
// the restored database does not already know. A known pair keeps its bytes; a
// known pair whose file changed refuses the restore instead of overwriting it.
func AdoptRestoredBins(ctx context.Context, db *store.DB, now time.Time) ([]BinAdoption, error) {
	if db == nil {
		return nil, fmt.Errorf("fileplace: restored bin adoption needs its store")
	}
	type binRoot struct{ id, path, state string }
	var roots []binRoot
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, path, state FROM fileplace_root ORDER BY id`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var root binRoot
			if err := rows.Scan(&root.id, &root.path, &root.state); err != nil {
				return err
			}
			roots = append(roots, root)
		}
		return rows.Err()
	}); err != nil {
		return nil, err
	}
	var entries []RestoredBinEntry
	for _, root := range roots {
		// A root the probe did not report available is deferred, not scanned:
		// an unavailable or changed root is not an empty bin.
		if root.state != "available" {
			continue
		}
		files, err := scanBin(root.path)
		if err != nil {
			return nil, err
		}
		for _, file := range files {
			entries = append(entries, RestoredBinEntry{
				RootPath: root.path, RootID: root.id, RelativePath: file.relative,
				OriginalPath: path.Base(file.relative), SizeBytes: file.size, SHA256: file.digest,
			})
			if len(entries) > maxBinAdoptions {
				return nil, fmt.Errorf("fileplace: restored bin inventory overbound")
			}
		}
	}
	if len(entries) == 0 {
		return nil, nil
	}
	var known map[string]struct {
		size   int64
		digest string
	}
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		known = make(map[string]struct {
			size   int64
			digest string
		}, len(entries))
		rows, err := tx.QueryContext(ctx, `SELECT root_id, relative_path, size_bytes, sha256
			FROM fileplace_bin_entry WHERE origin = 'adopted' AND state = 'adopted'`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var rootID, relative, digest string
			var size int64
			if err := rows.Scan(&rootID, &relative, &size, &digest); err != nil {
				return err
			}
			known[rootID+"\x00"+relative] = struct {
				size   int64
				digest string
			}{size: size, digest: digest}
		}
		return rows.Err()
	}); err != nil {
		return nil, err
	}
	unknown := entries[:0]
	for _, entry := range entries {
		if existing, ok := known[entry.RootID+"\x00"+entry.RelativePath]; ok {
			if existing.size != entry.SizeBytes || existing.digest != entry.SHA256 {
				return nil, fmt.Errorf("fileplace: restored bin entry changed")
			}
			continue
		}
		unknown = append(unknown, entry)
	}
	if len(unknown) == 0 {
		return nil, nil
	}
	return AdoptRestoredBin(ctx, db, unknown, now)
}

type binFile struct {
	relative string
	size     int64
	digest   string
}

// scanBin reads one root's same-filesystem bin through an os.Root, so no entry
// can name a path outside it. An absent bin is an empty inventory.
func scanBin(rootPath string) ([]binFile, error) {
	// A configured root whose path is not mounted is not a bin with no files:
	// refusal pauses adoption instead of reporting an empty inventory.
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return nil, fmt.Errorf("fileplace: restored root unavailable: %w", err)
	}
	defer func() { _ = root.Close() }()
	dir, err := root.Open(BinDirectory)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("fileplace: restored bin: %w", err)
	}
	entries, err := dir.ReadDir(maxBinAdoptions + 1)
	closeErr := dir.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("fileplace: restored bin: %w", err)
	}
	if len(entries) > maxBinAdoptions {
		return nil, fmt.Errorf("fileplace: restored bin inventory overbound")
	}
	if closeErr != nil {
		return nil, fmt.Errorf("fileplace: restored bin: %w", closeErr)
	}
	var files []binFile
	for _, entry := range entries {
		if len(files) >= maxBinAdoptions {
			return nil, fmt.Errorf("fileplace: restored bin inventory overbound")
		}
		if entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return nil, fmt.Errorf("fileplace: restored bin entry: %w", err)
		}
		if !info.Mode().IsRegular() {
			continue
		}
		relative := BinDirectory + "/" + entry.Name()
		file, err := root.Open(relative)
		if err != nil {
			return nil, fmt.Errorf("fileplace: restored bin file: %w", err)
		}
		h := sha256.New()
		n, err := io.Copy(h, file)
		closeErr := file.Close()
		if err != nil || closeErr != nil {
			return nil, fmt.Errorf("fileplace: restored bin file: %v", errors.Join(err, closeErr))
		}
		if n != info.Size() {
			return nil, fmt.Errorf("fileplace: restored bin entry size changed")
		}
		files = append(files, binFile{relative: relative, size: n, digest: hex.EncodeToString(h.Sum(nil))})
	}
	return files, nil
}

// BinPurgeEligible reports whether one adopted entry may leave the bin at now.
func BinPurgeEligible(adoptedAt, now time.Time) bool {
	return !now.UTC().Before(BinRetainUntil(adoptedAt, now))
}
