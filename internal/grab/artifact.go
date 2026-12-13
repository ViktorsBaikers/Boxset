package grab

// Hostile-artifact admission: the last cut between a validated spool and a
// client send. The bounded decoders already refuse oversize, malformed,
// deep and truncated documents while spooling; this file refuses the shapes
// a well-formed document can still carry — a dangerous file name, a magnet
// that is not a magnet, or a hash no canonical decision could read — before
// any durable intent exists. Grab runs it after prepare (which learns the
// hash) and before the blocklist decision and commitIntent, so a learned
// hash still re-enters that canonical decision and a refusal sends nothing.
//
// Dangerous-content rejection is not a setting: no handling flag reaches
// this file, and a failed-release policy can never widen it.

import (
	"context"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"

	"github.com/ViktorsBaikers/Boxset/internal/client"
	"github.com/ViktorsBaikers/Boxset/internal/decode"
	"github.com/ViktorsBaikers/Boxset/internal/indexer"
)

// ErrArtifactRejected: the artifact is well-formed enough to spool but its
// identity or payload names are refused. It wraps the indexer's invalid
// artifact sentinel so the API keeps answering artifact_invalid.
var ErrArtifactRejected = errors.New("grab: artifact_rejected")

func reject(reason string) error {
	return fmt.Errorf("%w: %s: %w", ErrArtifactRejected, reason, indexer.ErrArtifactInvalid)
}

// dangerousExtensions are executable, script and installer payloads a media
// release never needs. Matching is on the final extension of a payload name,
// case-insensitive; a media name that merely contains the word passes.
var dangerousExtensions = map[string]bool{
	"exe": true, "dll": true, "msi": true, "scr": true, "com": true,
	"bat": true, "cmd": true, "ps1": true, "psm1": true, "sh": true,
	"bash": true, "zsh": true, "vbs": true, "vbe": true, "js": true,
	"jse": true, "wsf": true, "wsh": true, "jar": true, "war": true,
	"app": true, "dmg": true, "pkg": true, "deb": true, "rpm": true,
	"lnk": true, "reg": true, "pif": true, "cpl": true, "hta": true,
	"elf": true, "macho": true, "so": true, "dylib": true, "sys": true,
	"drv": true,
}

// dangerousName reports whether one payload name ends in a dangerous
// extension. Trailing dots and spaces are stripped first, the way a
// downstream filesystem would read the name.
func dangerousName(name string) bool {
	name = strings.TrimRight(strings.TrimSpace(name), ". ")
	if i := strings.LastIndexAny(name, "/\\"); i >= 0 {
		name = name[i+1:]
	}
	i := strings.LastIndexByte(name, '.')
	if i <= 0 || i == len(name)-1 {
		return false
	}
	return dangerousExtensions[strings.ToLower(name[i+1:])]
}

// subjectNames splits one NZB file subject into candidate payload names.
// Subjects look like "Dune.mkv [1/2] - \"x\" par2" — every dotted token is a
// candidate, so a payload hiding behind prose still gets refused.
func subjectNames(subject string) []string {
	var names []string
	for _, field := range strings.FieldsFunc(subject, func(r rune) bool {
		switch r {
		case ' ', '\t', '[', ']', '(', ')', '<', '>', '"', '\'', ',', ';':
			return true
		}
		return false
	}) {
		if strings.Contains(field, ".") {
			names = append(names, field)
		}
	}
	return names
}

func validInfoHash(value string, hexLen int) bool {
	if len(value) != hexLen {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

// validateMagnet admits only a bounded btih/btmh magnet: a 40-hex or
// 32-base32 v1 hash, or a v2 multihash, under magnet:?xt=. Anything else —
// another scheme, a missing xt, a fragment, a display name with a dangerous
// extension — is refused before intent or send.
func validateMagnet(magnet string) error {
	if magnet == "" || len(magnet) > maxMagnetLocator {
		return reject("magnet_shape")
	}
	if strings.ContainsRune(magnet, '#') {
		return reject("magnet_fragment")
	}
	parsed, err := url.Parse(magnet)
	if err != nil || parsed.Scheme != "magnet" || parsed.Host != "" || parsed.User != nil {
		return reject("magnet_shape")
	}
	query := parsed.Query()
	xt := strings.ToLower(query.Get("xt"))
	var hash string
	switch {
	case strings.HasPrefix(xt, "urn:btih:"):
		hash = strings.TrimPrefix(xt, "urn:btih:")
		switch {
		case validInfoHash(hash, 40):
		case len(hash) == 32 && validBase32(hash):
		default:
			return reject("magnet_btih")
		}
	case strings.HasPrefix(xt, "urn:btmh:"):
		hash = strings.TrimPrefix(xt, "urn:btmh:")
		if hash == "" || len(hash) > 128 {
			return reject("magnet_btmh")
		}
	default:
		return reject("magnet_xt")
	}
	if dn := query.Get("dn"); dn != "" && dangerousName(dn) {
		return reject("magnet_dangerous_name")
	}
	return nil
}

func validBase32(value string) bool {
	for _, c := range strings.ToUpper(value) {
		if (c < 'A' || c > 'Z') && (c < '2' || c > '7') {
			return false
		}
	}
	return true
}

// admitArtifact applies the admission cut to one spooled artifact (or one
// magnet) after decoding. kind is the validated spool kind, manifest the
// decoder's facts, magnet non-empty only for the redirect path.
func admitArtifact(ctx context.Context, kind string, manifest decode.Manifest, magnet string, artifact client.Artifact) error {
	if magnet != "" {
		return validateMagnet(magnet)
	}
	var capBytes int64
	switch kind {
	case "torrent":
		capBytes = decode.MaxTorrentBytes
	case "nzb":
		capBytes = decode.MaxNZBBytes
	default:
		return reject("kind")
	}
	if manifest.SizeBytes <= 0 || manifest.SizeBytes > capBytes {
		return reject("size")
	}
	if !validDigest(manifest.SHA256) {
		return reject("sha256_shape")
	}
	if manifest.InfoHashV1 != "" && !validInfoHash(manifest.InfoHashV1, 40) {
		return reject("infohash_v1_shape")
	}
	if manifest.InfoHashV2 != "" && !validInfoHash(manifest.InfoHashV2, 64) {
		return reject("infohash_v2_shape")
	}
	if dangerousName(manifest.Name) {
		return reject("dangerous_name")
	}
	if kind == "nzb" && artifact.Open != nil {
		return admitNZBSubjects(ctx, artifact)
	}
	return nil
}

// admitNZBSubjects re-reads one sealed NZB as a stream and refuses any file
// whose subject or filename ends in a dangerous extension. The document was
// already validated while spooling; this pass is bounded the same way (the
// sealed size is the cap) and retains nothing.
func admitNZBSubjects(ctx context.Context, artifact client.Artifact) error {
	rc, err := artifact.Open(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = rc.Close() }()
	decoder := xml.NewDecoder(io.LimitReader(rc, decode.MaxNZBBytes))
	depth := 0
	for {
		token, err := decoder.Token()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return reject("nzb_rescan")
		}
		switch t := token.(type) {
		case xml.StartElement:
			depth++
			if depth > 128 {
				return reject("nzb_depth")
			}
			if t.Name.Local == "file" && depth == 2 {
				for _, attr := range t.Attr {
					if attr.Name.Local != "subject" && attr.Name.Local != "filename" {
						continue
					}
					for _, name := range subjectNames(attr.Value) {
						if dangerousName(name) {
							return reject("dangerous_name")
						}
					}
					if dangerousName(attr.Value) {
						return reject("dangerous_name")
					}
				}
			}
		case xml.EndElement:
			depth--
		}
	}
}
