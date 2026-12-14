package files

// Resolved bin scope: the one actual directory whose retained media must
// stay outside catalogues, imports and orphan disposal. Resolution is by
// configured route — the zero-config default inside the root, an explicit
// central bin, or an explicit nested bin — and exclusion is by physical
// identity (device+inode ancestry), never by dotfolder spelling: a
// same-named directory elsewhere is not the bin, and a renamed bin still
// is. An unverifiable scope excludes nothing and says so (known=false),
// so affected work blocks instead of guessing.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// Bin scope modes.
const (
	BinDefault = "default"
	BinCentral = "central"
	BinNested  = "nested"
	BinUnknown = "unknown"
)

// BinScopeInput names the configured retention route for one root.
type BinScopeInput struct {
	RootPath       string
	CentralBinPath string // absolute, optional
	NestedBinRel   string // rooted relative path, optional
}

// ReaderWitness is one version-bound external-reader exclusion fact. It is
// documented/source-inspected evidence, never runtime proof: no live
// Plex/Jellyfin/Emby instance was run for this slice (M10 owns that).
type ReaderWitness struct {
	Reader        string `json:"reader"`
	Version       string `json:"version"`
	Mechanism     string `json:"mechanism"`
	Evidence      string `json:"evidence"` // documented | source-inspected
	RuntimeProved bool   `json:"runtimeProved"`
}

// BinScope is the resolved actual bin scope for one root.
type BinScope struct {
	Mode                   string          `json:"mode"`
	State                  string          `json:"state"` // resolved | unavailable | unknown
	Reason                 string          `json:"reason,omitempty"`
	RootPath               string          `json:"rootPath"`
	BinPath                string          `json:"binPath,omitempty"`
	BinRelativePath        string          `json:"binRelativePath,omitempty"`
	BinExists              bool            `json:"binExists"`
	RootDevice             uint64          `json:"rootDevice,omitempty"`
	BinDevice              uint64          `json:"binDevice,omitempty"`
	BinInode               uint64          `json:"binInode,omitempty"`
	SameFilesystem         bool            `json:"sameFilesystem"`
	CrossFilesystemWarning bool            `json:"crossFilesystemWarning"`
	RootDigest             string          `json:"rootDigest,omitempty"`
	ObservedAt             int64           `json:"observedAt"`
	Readers                []ReaderWitness `json:"readers"`
}

func readerWitnesses() []ReaderWitness {
	return []ReaderWitness{
		{Reader: "plex", Version: "documentation 2026-02-18 (server version unspecified)", Mechanism: ".plexignore file in the library content location", Evidence: "documented", RuntimeProved: false},
		{Reader: "jellyfin", Version: "v10.11.7", Mechanism: "hidden dot-directory IgnorePatterns (**/.*) plus .ignore files (content interpreted in 10.11.x)", Evidence: "source-inspected", RuntimeProved: false},
		{Reader: "jellyfin", Version: "v10.11.6", Mechanism: "hidden dot-directory IgnorePatterns (**/.* and **/.*/**)", Evidence: "source-inspected", RuntimeProved: false},
		{Reader: "jellyfin", Version: "v10.10.7", Mechanism: ".ignore entry presence rejects directory resolution", Evidence: "source-inspected", RuntimeProved: false},
		{Reader: "emby", Version: "4.8 documentation", Mechanism: ".ignore inside the excluded folder (subfolders also ignored)", Evidence: "documented", RuntimeProved: false},
		{Reader: "emby", Version: "4.9+ documentation", Mechanism: ".embyignore filename/path/pattern entries in library root or subfolders", Evidence: "documented", RuntimeProved: false},
	}
}

// ResolveBinScope resolves the actual bin scope for one root from its
// configured route. Central and nested routes are explicit configuration;
// the default needs none. A central bin that cannot be verified is
// unknown scope — no guessed exclusion success.
func (s *Service) ResolveBinScope(_ context.Context, in BinScopeInput) (BinScope, error) {
	scope := BinScope{
		Mode: BinUnknown, State: "unknown", RootPath: in.RootPath,
		ObservedAt: s.now().Unix(), Readers: readerWitnesses(),
	}
	rootInfo, err := os.Stat(in.RootPath)
	if err != nil || !rootInfo.IsDir() {
		scope.Reason = "root_unavailable"
		scope.State = "unavailable"
		return scope, nil
	}
	if st, ok := rootInfo.Sys().(*syscall.Stat_t); ok {
		scope.RootDevice = uint64(st.Dev)
		scope.RootDigest = rootDigest(in.RootPath, scope.RootDevice, uint64(st.Ino), birthTime(in.RootPath))
	}

	var binPath string
	switch {
	case in.CentralBinPath != "":
		if !filepath.IsAbs(in.CentralBinPath) {
			scope.Reason = "central_not_absolute"
			return scope, nil
		}
		scope.Mode = BinCentral
		binPath = filepath.Clean(in.CentralBinPath)
	case in.NestedBinRel != "":
		invalid := filepath.IsAbs(in.NestedBinRel)
		for _, seg := range strings.Split(filepath.ToSlash(in.NestedBinRel), "/") {
			if seg == ".." || seg == "" {
				invalid = true
			}
		}
		rel := filepath.ToSlash(filepath.Clean("/" + in.NestedBinRel))[1:]
		if invalid || rel == "" || rel == "." || strings.HasPrefix(rel, "..") {
			scope.Reason = "nested_invalid"
			return scope, nil
		}
		scope.Mode = BinNested
		scope.BinRelativePath = rel
		binPath = filepath.Join(in.RootPath, filepath.FromSlash(rel))
	default:
		scope.Mode = BinDefault
		scope.BinRelativePath = ".boxset-recycle"
		binPath = filepath.Join(in.RootPath, ".boxset-recycle")
	}
	scope.BinPath = binPath

	binInfo, err := os.Stat(binPath)
	if err != nil {
		if scope.Mode == BinCentral {
			// A configured central bin that is not there cannot be
			// verified: scope stays unknown and excludes nothing.
			scope.Reason = "central_unavailable"
			return scope, nil
		}
		// Default/nested bin not created yet: the location is still the
		// resolved scope (zero-config), it simply holds nothing yet.
		scope.State = "resolved"
		scope.SameFilesystem = true
		return scope, nil
	}
	if !binInfo.IsDir() {
		scope.Reason = "bin_not_directory"
		if scope.Mode == BinCentral {
			return scope, nil
		}
		scope.State = "unknown"
		return scope, nil
	}
	if scope.Mode == BinNested && !withinRoot(in.RootPath, binPath) {
		// A nested bin is rooted inside the media root by definition: a
		// symlink component that physically escapes the root is not a
		// nested route, and its scope is not guessed.
		scope.Reason = "nested_outside_root"
		return scope, nil
	}
	scope.BinExists = true
	scope.State = "resolved"
	if st, ok := binInfo.Sys().(*syscall.Stat_t); ok {
		scope.BinDevice = uint64(st.Dev)
		scope.BinInode = uint64(st.Ino)
	}
	scope.SameFilesystem = scope.BinDevice == scope.RootDevice && scope.RootDevice != 0
	scope.CrossFilesystemWarning = scope.BinDevice != 0 && scope.RootDevice != 0 && !scope.SameFilesystem
	return scope, nil
}

// Excludes reports whether candidate (absolute, or rooted-relative when it
// does not start with "/") is inside the resolved bin scope, by physical
// identity: any ancestor of the candidate that is the bin directory
// itself (device+inode), following symlinks. known=false means the scope
// itself is unverifiable, so no exclusion claim is made either way.
func (s *Service) Excludes(scope BinScope, candidate string) (excluded bool, known bool) {
	if scope.State != "resolved" {
		return false, false
	}
	abs := candidate
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(scope.RootPath, filepath.FromSlash(abs))
	}
	abs = filepath.Clean(abs)

	// Captured identity decides whenever resolution saw the bin itself:
	// a renamed bin still matches (its own inode appears among the
	// candidate's ancestors), and a stranger recreated at the old path
	// does not inherit the scope. The bin path is never re-stat'd here.
	if scope.BinInode != 0 && scope.BinDevice != 0 {
		for p := abs; ; {
			if info, err := os.Stat(p); err == nil {
				if st, ok := info.Sys().(*syscall.Stat_t); ok && st != nil &&
					uint64(st.Dev) == scope.BinDevice && uint64(st.Ino) == scope.BinInode {
					return true, true
				}
			}
			parent := filepath.Dir(p)
			if parent == p {
				break
			}
			p = parent
		}
		return false, true
	}

	// Lexical ancestry inside the root is identity-exact for in-root bins
	// (default/nested): the bin's relative path is the scope.
	if scope.BinRelativePath != "" {
		binAbs := filepath.Join(scope.RootPath, filepath.FromSlash(scope.BinRelativePath))
		if abs == binAbs || strings.HasPrefix(abs, binAbs+string(filepath.Separator)) {
			return true, true
		}
	}
	if !scope.BinExists {
		return false, true
	}
	binInfo, err := os.Stat(scope.BinPath)
	if err != nil {
		return false, false
	}
	// Walk ancestors of the candidate (following symlinks via Stat on
	// each existing prefix) looking for the bin's own identity.
	for p := abs; ; {
		if info, err := os.Stat(p); err == nil && os.SameFile(info, binInfo) {
			return true, true
		}
		parent := filepath.Dir(p)
		if parent == p {
			break
		}
		p = parent
	}
	return false, true
}

// withinRoot reports whether path physically resolves inside root,
// following every symlink component on both sides.
func withinRoot(root, path string) bool {
	rootResolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return false
	}
	pathResolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(rootResolved, pathResolved)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
