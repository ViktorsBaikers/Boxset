// Package fileplace declares the lower rooted-file values a publication uses:
// the root identity, the observed file identity, destinations, the root
// registry, rooted naming composition and the physical placement protocol.
// Every path is opened through os.Root; a string is never trusted as authority.
package fileplace

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/text/unicode/norm"
)

// RootID names one configured media root.
type RootID string

// FileIdentity is the observed identity of one file inside a root. Device and
// inode are recorded only where the root probe marks inode identity stable.
type FileIdentity struct {
	Root        RootID `json:"root"`
	Relative    string `json:"relative"`
	SizeBytes   int64  `json:"sizeBytes"`
	MTimeNS     int64  `json:"mtimeNs"`
	Device      uint64 `json:"device,omitempty"`
	Inode       uint64 `json:"inode,omitempty"`
	InodeStable bool   `json:"inodeStable"`
	SHA256      string `json:"sha256,omitempty"`
}

// Destination is one validated placement target inside the same root.
type Destination struct {
	RootID         RootID `json:"rootId"`
	RelativePath   string `json:"relativePath"`
	PathKey        []byte `json:"-"`
	RootRevision   int64  `json:"rootRevision"`
	NamingRevision int64  `json:"namingRevision"`
}

// PathRef is one rooted path reference with its captured revision.
type PathRef struct {
	RootID       RootID `json:"rootId"`
	RootRevision int64  `json:"rootRevision"`
	RelativePath string `json:"relativePath"`
	PathKey      []byte `json:"-"`
}

// RootObservation is the current probed capability of one configured root.
type RootObservation struct {
	ID          RootID    `json:"id"`
	Revision    int64     `json:"revision"`
	ObservedAt  time.Time `json:"observedAt"`
	State       string    `json:"state"`
	Case        string    `json:"case"`
	Normalize   string    `json:"normalize"`
	Hardlink    string    `json:"hardlink"`
	BinRename   string    `json:"binRename"`
	InodeStable bool      `json:"inodeStable"`
	FreeBytes   int64     `json:"freeBytes"`
	Writable    bool      `json:"writable"`
	Evidence    string    `json:"evidence,omitempty"`
}

// Inside reports whether dest stays inside folder on the raw byte spelling the
// caller already probed. It refuses an absolute destination, an empty one and
// any "." or ".." segment under either separator. It is a lexical guard only;
// physical work still opens the root and never trusts a string.
func Inside(folder, dest string) bool {
	folder = strings.TrimRight(folder, "/")
	if folder == "" {
		return relativeInside(dest)
	}
	if dest == folder {
		return true
	}
	rest, ok := strings.CutPrefix(dest, folder+"/")
	if !ok {
		rest, ok = strings.CutPrefix(dest, folder+`\`)
	}
	if !ok {
		return false
	}
	return relativeInside(rest)
}

// relativeInside reports whether rel is a non-empty path below a root: no
// absolute prefix and no "." or ".." segment in either separator spelling.
func relativeInside(rel string) bool {
	if rel == "" || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, `\`) {
		return false
	}
	for _, segment := range strings.FieldsFunc(rel, func(r rune) bool { return r == '/' || r == '\\' }) {
		if segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

// Registry is the process's root table. It is configured once by the server
// composition; every rooted owner reads it and no caller invents a path.
type Registry struct {
	mu           sync.RWMutex
	paths        map[RootID]string
	revisions    map[RootID]int64
	observations map[RootID]RootObservation
}

// NewRegistry returns an empty root table.
func NewRegistry() *Registry {
	return &Registry{paths: map[RootID]string{}, revisions: map[RootID]int64{}, observations: map[RootID]RootObservation{}}
}

// Register admits one configured root. Re-registering the same id replaces the
// path and advances its revision, invalidating observations taken before it.
func (r *Registry) Register(id RootID, absolute string) error {
	if id == "" || len(id) > 128 || absolute == "" || !filepath.IsAbs(absolute) {
		return errInvalid("root", "needs a bounded id and an absolute path")
	}
	clean := filepath.Clean(absolute)
	if clean == "." || clean == string(filepath.Separator) {
		return errInvalid("root", "path is not a usable directory")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.paths[id]; ok {
		r.revisions[id]++
	} else {
		r.revisions[id] = 1
	}
	delete(r.observations, id)
	r.paths[id] = clean
	return nil
}

// Lookup returns the current absolute path and revision of one root.
func (r *Registry) Lookup(id RootID) (string, int64, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	path, ok := r.paths[id]
	return path, r.revisions[id], ok
}

// ObserveRoot probes the current root: case and normalization semantics,
// hardlink and bin-rename capability, inode stability and free space.
func (r *Registry) ObserveRoot(_ context.Context, id RootID) (RootObservation, error) {
	path, revision, ok := r.Lookup(id)
	if !ok {
		return RootObservation{}, errInvalid("root", "unknown root")
	}
	obs, err := probeRoot(path)
	if err != nil {
		return RootObservation{ID: id, Revision: revision, ObservedAt: time.Now().UTC(), State: "unavailable"}, err
	}
	obs.ID, obs.Revision, obs.ObservedAt = id, revision, time.Now().UTC()
	r.mu.Lock()
	r.observations[id] = obs
	r.mu.Unlock()
	return obs, nil
}

// Observation returns the cached probe of one root without touching the
// filesystem. Setup and root-add populate it; a read-only caller never probes.
func (r *Registry) Observation(id RootID) (RootObservation, bool) {
	return r.observation(id)
}

// Default returns the configured root a caller that named none uses: the
// lexicographically first registered id.
func (r *Registry) Default() (RootID, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	ids := make([]string, 0, len(r.paths))
	for id := range r.paths {
		ids = append(ids, string(id))
	}
	if len(ids) == 0 {
		return "", false
	}
	sort.Strings(ids)
	return RootID(ids[0]), true
}

// PathKey reports the current observation's comparison key for one relative
// path, so a caller can decide equal placement by the root's own semantics.
func (r *Registry) PathKey(id RootID, relative string) ([]byte, bool) {
	obs, ok := r.observation(id)
	if !ok {
		return nil, false
	}
	return pathKey(relative, obs.Case, obs.Normalize), true
}

// SameFile reports whether two rooted paths name the same file. The root's
// revision must still be current; the observation is read through the same
// rooted handle as the comparison.
func (r *Registry) SameFile(id RootID, expectedRevision int64, a, b string) (bool, error) {
	path, revision, ok := r.Lookup(id)
	if !ok {
		return false, errInvalid("root", "unknown root")
	}
	if revision != expectedRevision {
		return false, errStale("root changed")
	}
	if !relativeInside(a) || !relativeInside(b) {
		return false, errInvalid("path", "must stay relative")
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return false, errUnavailable("root unavailable")
	}
	defer func() { _ = root.Close() }()
	left, err := root.Stat(filepath.ToSlash(a))
	if err != nil {
		return false, errUnavailable("file unavailable")
	}
	right, err := root.Stat(filepath.ToSlash(b))
	if err != nil {
		return false, errUnavailable("file unavailable")
	}
	return os.SameFile(left, right), nil
}

// observation returns the last probe of one root, if its revision has been
// observed since the path was configured.
func (r *Registry) observation(id RootID) (RootObservation, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	obs, ok := r.observations[id]
	return obs, ok
}

func probeRoot(path string) (RootObservation, error) {
	out := RootObservation{State: "available", Case: "unknown", Normalize: "unknown", Hardlink: "unknown", BinRename: "unknown"}
	root, err := os.OpenRoot(path)
	if err != nil {
		return out, err
	}
	defer func() { _ = root.Close() }()
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return out, errInvalid("root", "not a directory")
	}
	probe := fmt.Sprintf(".boxset-probe-%d", os.Getpid())
	if err := root.WriteFile(probe, []byte("probe"), 0o600); err != nil {
		out.State = "read_only"
		out.Writable = false
		return out, nil
	}
	defer func() { _ = root.Remove(probe) }()
	out.Writable = true
	upper := strings.ToUpper(probe)
	if upper == probe {
		upper = probe + "x"
	}
	caseOnly, _ := root.Stat(upper)
	out.Case = "sensitive"
	if caseOnly != nil {
		out.Case = "insensitive"
	}
	composed := probe + "é"
	decomposed := probe + "e\u0301"
	if err := root.WriteFile(composed, []byte("n"), 0o600); err == nil {
		decomposedInfo, _ := root.Stat(decomposed)
		out.Normalize = "none"
		if decomposedInfo != nil {
			out.Normalize = "nfd"
		}
		_ = root.Remove(composed)
	}
	link := probe + ".link"
	if err := root.Link(probe, link); err == nil {
		out.Hardlink = "supported"
		srcInfo, _ := root.Stat(probe)
		linkInfo, _ := root.Lstat(link)
		if srcInfo != nil && linkInfo != nil && srcInfo.Sys() != nil && linkInfo.Sys() != nil {
			a, b := srcInfo.Sys().(*syscall.Stat_t), linkInfo.Sys().(*syscall.Stat_t)
			if a != nil && b != nil {
				out.InodeStable = a.Dev == b.Dev && a.Ino == b.Ino
			}
		}
		_ = root.Remove(link)
	} else {
		out.Hardlink = "unsupported"
	}
	bin := ".boxset-recycle"
	if err := root.Mkdir(bin, 0o700); err == nil {
		out.BinRename = "same_filesystem"
	} else if errors.Is(err, fs.ErrExist) {
		out.BinRename = "same_filesystem"
	} else if errors.Is(err, syscall.EXDEV) {
		out.BinRename = "cross_filesystem"
	} else {
		out.BinRename = "unsupported"
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err == nil {
		out.FreeBytes = int64(st.Bavail) * int64(st.Bsize)
	}
	return out, nil
}

// ResolveMovieDestination validates an actual rooted destination beneath the
// title folder. It performs no creation or write.
func (r *Registry) ResolveMovieDestination(_ context.Context, rootID RootID, expectedRevision int64, titleFolder, fileName string, namingRevision int64) (Destination, error) {
	if expectedRevision <= 0 || namingRevision <= 0 {
		return Destination{}, errInvalid("revision", "must be positive")
	}
	path, revision, ok := r.Lookup(rootID)
	if !ok {
		return Destination{}, errInvalid("root", "unknown root")
	}
	if revision != expectedRevision {
		return Destination{}, errStale("root changed")
	}
	obs, ok := r.observation(rootID)
	if !ok {
		return Destination{}, errUnavailable("root is not observed")
	}
	if !relativeInside(titleFolder) || !relativeInside(fileName) {
		return Destination{}, errInvalid("path", "must stay relative")
	}
	if err := validateMovieFileName(fileName); err != nil {
		return Destination{}, err
	}
	relative := filepath.ToSlash(filepath.Join(titleFolder, fileName))
	if len(relative) > 1024 {
		return Destination{}, errInvalid("path", "too long")
	}
	if !Inside(filepath.ToSlash(titleFolder), relative) {
		return Destination{}, errInvalid("path", "escapes the title folder")
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return Destination{}, errUnavailable("root unavailable")
	}
	defer func() { _ = root.Close() }()
	folder := filepath.ToSlash(titleFolder)
	parent := filepath.ToSlash(filepath.Dir(relative))
	if info, err := root.Stat(folder); err == nil && !info.IsDir() {
		return Destination{}, errInvalid("path", "folder is not a directory")
	}
	if info, err := root.Stat(parent); err == nil && !info.IsDir() {
		return Destination{}, errInvalid("path", "parent is not a directory")
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Destination{}, errUnavailable("root unavailable")
	}
	return Destination{RootID: rootID, RelativePath: relative, PathKey: pathKey(relative, obs.Case, obs.Normalize), RootRevision: revision, NamingRevision: namingRevision}, nil
}

// DestinationExists reports whether a validated destination path currently
// exists, for a preview that must name a collision without writing.
func (r *Registry) DestinationExists(rootID RootID, expectedRevision int64, relative string) (bool, error) {
	path, revision, ok := r.Lookup(rootID)
	if !ok {
		return false, errInvalid("root", "unknown root")
	}
	if revision != expectedRevision {
		return false, errStale("root changed")
	}
	if !relativeInside(relative) {
		return false, errInvalid("path", "must stay relative")
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return false, errUnavailable("root unavailable")
	}
	defer func() { _ = root.Close() }()
	_, err = root.Lstat(filepath.ToSlash(relative))
	if err == nil {
		return true, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return false, errUnavailable("destination unavailable")
}

// movieExtensions is the set of media container extensions a movie file name
// may end with. A template component without one is not a movie file.
var movieExtensions = map[string]bool{
	".mkv": true, ".mp4": true, ".m4v": true, ".avi": true, ".mov": true,
	".webm": true, ".ts": true, ".m2ts": true, ".wmv": true, ".mpg": true, ".mpeg": true,
}

func validateMovieFileName(name string) error {
	if len(name) == 0 || len(name) > 255 {
		return errInvalid("fileName", "must be 1-255 bytes")
	}
	if name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return errInvalid("fileName", "must be a single basename")
	}
	ext := strings.ToLower(filepath.Ext(name))
	if !movieExtensions[ext] {
		return errInvalid("fileName", "extension is not a supported media extension")
	}
	return nil
}

// ResolveMovieFolderPreview validates the actual current folder association
// without requiring or inventing a child filename.
func (r *Registry) ResolveMovieFolderPreview(_ context.Context, rootID RootID, expectedRevision int64, titleFolder string, namingRevision int64) (string, error) {
	if expectedRevision <= 0 || namingRevision <= 0 {
		return "", errInvalid("revision", "must be positive")
	}
	path, revision, ok := r.Lookup(rootID)
	if !ok {
		return "", errInvalid("root", "unknown root")
	}
	if revision != expectedRevision {
		return "", errStale("root changed")
	}
	if !relativeInside(titleFolder) || len(titleFolder) > 1024 {
		return "", errInvalid("path", "must stay relative")
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return "", errUnavailable("root unavailable")
	}
	defer func() { _ = root.Close() }()
	if info, err := root.Stat(filepath.ToSlash(titleFolder)); err == nil && !info.IsDir() {
		return "", errInvalid("path", "folder is not a directory")
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", errUnavailable("root unavailable")
	}
	return filepath.ToSlash(titleFolder), nil
}

func pathKey(relative, caseSem, normSem string) []byte {
	key := relative
	if normSem == "nfd" {
		key = norm.NFC.String(key)
	}
	if caseSem == "insensitive" {
		key = strings.ToLower(key)
	}
	return []byte(key)
}

// Refreshed reports whether a fresh observation of one rooted file means new
// bytes. An inode-unstable root ignores device and inode: path, size and mtime
// alone decide, so an equal path+size+mtime reading is not re-probed.
func Refreshed(previous, next FileIdentity, inodeStable bool) bool {
	// A partial baseline carries no path or time to compare, so the bytes are
	// always re-read rather than trusted as unchanged.
	if previous.Relative == "" || previous.MTimeNS == 0 {
		return true
	}
	if previous.Relative != next.Relative {
		return true
	}
	if previous.SizeBytes != next.SizeBytes {
		return true
	}
	if previous.MTimeNS != next.MTimeNS {
		return true
	}
	if inodeStable && previous.InodeStable && previous.Inode != 0 && next.Inode != 0 &&
		(previous.Device != next.Device || previous.Inode != next.Inode) {
		return true
	}
	return false
}

// Scan observes every regular file below one title folder by walking the tree
// itself. A nested addition is seen even when the parent's mtime was restored,
// and an unavailable root is an error, never an empty scan.
func (r *Registry) Scan(ctx context.Context, rootID RootID, expectedRevision int64, folder string) ([]FileIdentity, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if expectedRevision <= 0 {
		return nil, errInvalid("revision", "must be positive")
	}
	path, revision, ok := r.Lookup(rootID)
	if !ok {
		return nil, errInvalid("root", "unknown root")
	}
	if revision != expectedRevision {
		return nil, errStale("root changed")
	}
	if !relativeInside(folder) || len(folder) > 1024 {
		return nil, errInvalid("path", "must stay relative")
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, errUnavailable("root unavailable")
	}
	defer func() { _ = root.Close() }()
	files := []FileIdentity{}
	start := filepath.ToSlash(folder)
	err = fs.WalkDir(root.FS(), start, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && name == start {
				return errEmptyScan
			}
			return err
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		files = append(files, identityOf(info, rootID, name))
		return nil
	})
	if errors.Is(err, errEmptyScan) {
		return files, nil
	}
	if err != nil {
		return nil, errUnavailable("folder unavailable")
	}
	return files, nil
}

// errEmptyScan ends a walk whose title folder does not exist; the root itself
// is available, so the folder has no files.
var errEmptyScan = errors.New("fileplace: empty scan")

func identityOf(info fs.FileInfo, rootID RootID, relative string) FileIdentity {
	out := FileIdentity{Root: rootID, Relative: relative, SizeBytes: info.Size(), MTimeNS: info.ModTime().UnixNano()}
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		if info.Mode().IsRegular() && st.Nlink > 0 {
			out.Device, out.Inode, out.InodeStable = uint64(st.Dev), uint64(st.Ino), true
		}
	}
	return out
}
