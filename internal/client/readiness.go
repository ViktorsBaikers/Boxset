package client

import (
	"path"
	"strings"
)

// Readiness is the one native-final-output verdict the importer consumes. A
// terminal client state alone never grants it: only a correlated completed
// observation plus a complete, safe rooted manifest is ready.
type Readiness string

const (
	ReadinessReady    Readiness = "ready"
	ReadinessNotReady Readiness = "not_ready"
	ReadinessRejected Readiness = "rejected"
	ReadinessUnknown  Readiness = "unknown"
)

// ManifestEntry is one rooted entry under the client's final content path.
// Path is slash-relative to that content path, never absolute.
type ManifestEntry struct {
	Path      string
	SizeBytes int64
	Dir       bool
	Symlink   bool
}

// ReadinessInput is the correlated evidence one completed observation and one
// rooted enumeration carry. ExpectedRootRevision zero means no fence was
// captured; a nonzero mismatch is a changed root, never a ready output.
type ReadinessInput struct {
	ItemRef
	State                ItemState
	Reason               string
	ContentPath          string
	RootRevision         int64
	ExpectedRootRevision int64
	ManifestComplete     bool
	Entries              []ManifestEntry
}

// ReadinessResult is the verdict plus its stable reason code and, only when
// ready, the exact media members the manifest proved.
type ReadinessResult struct {
	Readiness Readiness
	Code      string
	Members   []string
}

var readinessMediaExtensions = map[string]bool{
	".mp4": true, ".mkv": true, ".avi": true, ".mov": true, ".m4v": true,
	".webm": true, ".ts": true, ".m2ts": true, ".mpg": true, ".mpeg": true,
	".wmv": true, ".flv": true,
}

// incompleteSuffixes name growing output a finished job must not leave
// behind. Any of these beside the media means extraction or transfer is
// not proven finished, whatever the client state says.
var incompleteSuffixes = []string{".part", ".partial", ".tmp", ".download", ".crdownload", ".!qb"}

// AssessReadiness admits nothing on unproved evidence: unknown state,
// missing storage or an incomplete manifest stay unknown, still-running
// or incomplete output stays not-ready, and unsafe or media-free output
// is rejected. Quietness, a transport file list or a success marker are
// never terminal proof here.
func AssessReadiness(in ReadinessInput) ReadinessResult {
	if in.ExpectedRootRevision > 0 && in.RootRevision > 0 && in.RootRevision != in.ExpectedRootRevision {
		return ReadinessResult{Readiness: ReadinessUnknown, Code: "root_changed"}
	}
	switch in.State {
	case ItemFailed:
		code := in.Reason
		if code == "" {
			code = "client_failed"
		}
		return ReadinessResult{Readiness: ReadinessRejected, Code: code}
	case ItemRemoved:
		return ReadinessResult{Readiness: ReadinessRejected, Code: "client_removed"}
	case ItemDownloading:
		code := in.Reason
		if code == "" {
			code = "downloading"
		}
		return ReadinessResult{Readiness: ReadinessNotReady, Code: code}
	case ItemCompleted:
	default:
		return ReadinessResult{Readiness: ReadinessUnknown, Code: "state_unknown"}
	}
	if in.ContentPath == "" {
		return ReadinessResult{Readiness: ReadinessUnknown, Code: "missing_storage"}
	}
	if !in.ManifestComplete || len(in.Entries) == 0 {
		return ReadinessResult{Readiness: ReadinessUnknown, Code: "manifest_incomplete"}
	}
	var members []string
	for _, entry := range in.Entries {
		if !safeManifestPath(entry.Path) || entry.SizeBytes < 0 {
			return ReadinessResult{Readiness: ReadinessRejected, Code: "unsafe_manifest"}
		}
		if entry.Symlink {
			return ReadinessResult{Readiness: ReadinessRejected, Code: "unsafe_symlink"}
		}
		if entry.Dir {
			continue
		}
		if incompleteEntry(entry.Path) {
			return ReadinessResult{Readiness: ReadinessNotReady, Code: "incomplete_output"}
		}
		if readinessMediaExtensions[strings.ToLower(path.Ext(entry.Path))] {
			members = append(members, entry.Path)
		}
	}
	if len(members) == 0 {
		return ReadinessResult{Readiness: ReadinessRejected, Code: "not_media"}
	}
	return ReadinessResult{Readiness: ReadinessReady, Members: members}
}

func safeManifestPath(p string) bool {
	if p == "" || strings.HasPrefix(p, "/") || strings.HasPrefix(p, "\\") || strings.Contains(p, ":") {
		return false
	}
	for _, segment := range strings.Split(strings.ReplaceAll(p, "\\", "/"), "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

func incompleteEntry(p string) bool {
	lower := strings.ToLower(p)
	for _, suffix := range incompleteSuffixes {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	ext := strings.ToLower(path.Ext(lower))
	switch ext {
	case ".par2", ".rar", ".proof":
		return true
	}
	if len(ext) == 4 && ext[0] == '.' && isDigit(ext[1]) && isDigit(ext[2]) && isDigit(ext[3]) {
		return true
	}
	stem := strings.TrimSuffix(lower, ext)
	if len(ext) == 3 && (ext[1] == 'r' || ext[1] == 'z') && isDigit(ext[2]) {
		// Short volume stems such as part1.r00 ride beside an archive.
		if strings.Contains(stem, "part") || strings.Contains(stem, "vol") {
			return true
		}
	}
	return strings.Contains(lower, ".proof.")
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }
