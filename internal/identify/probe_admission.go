package identify

import (
	_ "embed"
	"path/filepath"
	"strings"
)

// ffprobePin is the exact packaged build DEC-016 admits. The same pin
// file is the proof tooling's admission input (deploy/dev/redact reads
// this path); production embeds it so the admitted build bytes are
// named by the binary, never by host lookup.

//go:embed ffprobe.pin
var ffprobePinData []byte

// PackagedProber returns the production prober for the packaged ffprobe
// build. The admission is complete only on linux (the packaged target);
// Ready refuses on every other GOOS, so no host or dynamic fallback can
// ever run.
func PackagedProber() Prober {
	admission, _ := packagedAdmission(ffprobePinData)
	return Prober{Admission: admission}
}

// packagedAdmission parses the strict three-line pin (path/version/
// sha256, no duplicates, no whitespace) and completes the remaining
// DEC-016 admission fields for the packaged Debian build. A malformed
// pin yields an incomplete admission that Ready refuses.
func packagedAdmission(data []byte) (Admission, bool) {
	path, version, sum, ok := parseFFprobePin(data)
	if !ok {
		return Admission{}, false
	}
	return Admission{
		Executable:  path,
		Version:     version,
		BuildSHA256: sum,
		Source:      "Debian package ffmpeg " + version + " (FFmpeg project, official Debian publisher)",
		Licence:     "GPL-3.0 (Debian ffmpeg binaries built --enable-gpl)",
		Maintenance: "annual review (DEC-016): admitted 2026-11, review due 2027-11",
		Target:      "linux",
		Contained:   true,
	}, true
}

// parseFFprobePin mirrors the proof tooling's strict pin grammar.
func parseFFprobePin(data []byte) (path, version, sum string, ok bool) {
	s := strings.TrimSuffix(string(data), "\n")
	if s == "" || strings.ContainsRune(s, '\r') {
		return "", "", "", false
	}
	lines := strings.Split(s, "\n")
	if len(lines) != 3 {
		return "", "", "", false
	}
	seen := map[string]bool{}
	for _, ln := range lines {
		k, v, cut := strings.Cut(ln, "=")
		if !cut || v == "" || strings.ContainsAny(v, " \t=") || seen[k] {
			return "", "", "", false
		}
		seen[k] = true
		switch k {
		case "path":
			if !filepath.IsAbs(v) {
				return "", "", "", false
			}
			path = v
		case "version":
			version = v
		case "sha256":
			if !isSHA256(v) {
				return "", "", "", false
			}
			sum = v
		default:
			return "", "", "", false
		}
	}
	return path, version, sum, path != "" && version != "" && sum != ""
}
