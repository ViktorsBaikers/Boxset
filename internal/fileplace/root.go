// Package fileplace declares the lower rooted-file values a publication uses:
// the root identity, the observed file identity and the destination. The owner
// of physical placement builds on these; this package never opens a root.
package fileplace

import "strings"

// RootID names one configured media root.
type RootID string

// FileIdentity is the observed identity of one file inside a root. Device and
// inode are recorded only where the root probe marks inode identity stable.
type FileIdentity struct {
	Root        RootID `json:"root"`
	Relative    string `json:"relative"`
	SizeBytes   int64  `json:"sizeBytes"`
	Device      uint64 `json:"device,omitempty"`
	Inode       uint64 `json:"inode,omitempty"`
	InodeStable bool   `json:"inodeStable"`
}

// Destination is one validated placement target inside the same root.
type Destination struct {
	Root     RootID `json:"root"`
	Relative string `json:"relative"`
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
