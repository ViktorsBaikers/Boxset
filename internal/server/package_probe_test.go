package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/child"
	"github.com/ViktorsBaikers/Boxset/internal/identify"
)

// The sole assets.json schema is original C11 (parent ops contract). This
// file validates the actual deploy/release/assets.json independently: it
// shares no decoder, normalizer or digest helper with the publisher
// script, and expectations come from literal C11 subject tuples, the
// carrier in testdata/ops-probe-targets.json, the embedded production pin
// and identify.PackagedProber — never from publisher output.

const (
	packageManifestPath = "../../deploy/release/assets.json"
	packageCarrierPath  = "testdata/ops-probe-targets.json"
	packagePinPath      = "../../internal/identify/ffprobe.pin"
)

// TestMain runs the whole server test binary in a prepared managed-owner
// process (the identify package pattern): the guardian re-executes this
// binary through child.Enter, and managed probe/tree runs verify only
// from a prepared, dumpable-protected owner.
func TestMain(m *testing.M) {
	if handled, code := child.Enter(os.Args[1:]); handled {
		os.Exit(code)
	}
	if os.Getenv(child.Name) == "1" {
		os.Exit(m.Run())
	}
	if os.Getenv("BOXSET_SERVER_PREPARED") == "1" {
		if err := child.PrepareManagedOwner(); err != nil {
			os.Exit(3)
		}
		os.Exit(m.Run())
	}
	self, err := os.Executable()
	if err != nil {
		os.Exit(3)
	}
	cmd := exec.Command(self, os.Args[1:]...)
	cmd.Env = append(os.Environ(), "BOXSET_SERVER_PREPARED=1")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	cmd.Stdin = os.Stdin
	if err := cmd.Run(); err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			os.Exit(exit.ExitCode())
		}
		os.Exit(3)
	}
	os.Exit(0)
}

type carrierFile struct {
	SchemaVersion int `json:"schemaVersion"`
	Vectors       []struct {
		Name        string `json:"name"`
		PreimageHex string `json:"preimageHex"`
		SHA256      string `json:"sha256"`
	} `json:"vectors"`
	Probe struct {
		Path        string `json:"path"`
		Version     string `json:"version"`
		SHA256      string `json:"sha256"`
		TargetOS    string `json:"targetOS"`
		TargetArch  string `json:"targetArch"`
		SourceURL   string `json:"sourceUrl"`
		Licence     string `json:"licence"`
		Source      string `json:"source"`
		Maintenance string `json:"maintenance"`
	} `json:"probe"`
}

type imageInputs struct {
	BoxsetSha256      *string `json:"boxsetSha256"`
	FfprobeSha256     *string `json:"ffprobeSha256"`
	BaseSha256        *string `json:"baseSha256"`
	BuildInputsSha256 *string `json:"buildInputsSha256"`
	ConfigSha256      *string `json:"configSha256"`
	LayerSetSha256    *string `json:"layerSetSha256"`
}

type manifestEntry struct {
	ArtifactKind           *string      `json:"artifactKind"`
	TargetOS               *string      `json:"targetOS"`
	TargetArch             *string      `json:"targetArch"`
	TargetVariant          *string      `json:"targetVariant"`
	Version                *string      `json:"version"`
	SourceURL              *string      `json:"sourceUrl"`
	SHA256                 *string      `json:"sha256"`
	Licence                *string      `json:"licence"`
	LicenceFiles           *[]string    `json:"licenceFiles"`
	SourceArchiveSha256    *string      `json:"sourceArchiveSha256"`
	ConfigureFlags         *[]string    `json:"configureFlags"`
	StaticEvidenceRef      *string      `json:"staticEvidenceRef"`
	ImageEvidenceRef       *string      `json:"imageEvidenceRef"`
	ImageInputs            *imageInputs `json:"imageInputs"`
	MaintenanceEvidenceRef *string      `json:"maintenanceEvidenceRef"`
	CapabilityEvidenceRef  *string      `json:"capabilityEvidenceRef"`
	AdmissionScope         *string      `json:"admissionScope"`
}

type manifest struct {
	SchemaVersion *int             `json:"schemaVersion"`
	Entries       *[]manifestEntry `json:"entries"`
}

func loadCarrier(t *testing.T) carrierFile {
	t.Helper()
	data, err := os.ReadFile(packageCarrierPath)
	if err != nil {
		t.Fatal(err)
	}
	var c carrierFile
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		t.Fatal(err)
	}
	if c.SchemaVersion != 1 || len(c.Vectors) != 7 {
		t.Fatalf("carrier schema=%d vectors=%d, want 1/7", c.SchemaVersion, len(c.Vectors))
	}
	return c
}

func validSHA(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

func validRef(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '.' && r != '_' && r != '-' {
			return false
		}
	}
	return true
}

func validLicenceFile(s string) bool {
	if s == "" || strings.HasPrefix(s, "/") || strings.ContainsAny(s, "\\\x00") {
		return false
	}
	for _, part := range strings.Split(s, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

// validateManifestBytes is the independent C11 check. It returns the
// first refusal reason; nil means the artifact satisfies C11 shape rules.
func validateManifestBytes(data []byte) (*manifest, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var m manifest
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	if dec.More() {
		return nil, errors.New("trailing data")
	}
	if m.SchemaVersion == nil || *m.SchemaVersion != 1 {
		return nil, errors.New("schemaVersion must be exactly 1")
	}
	if m.Entries == nil || len(*m.Entries) == 0 || len(*m.Entries) > 256 {
		return nil, errors.New("entries must be a non-null array of 1..256")
	}
	seen := map[string]int{}
	osOK := map[string]bool{"linux": true, "windows": true, "darwin": true, "freebsd": true}
	archOK := map[string]bool{"amd64": true, "arm64": true, "arm": true}
	kindOK := map[string]bool{"boxset": true, "ffprobe": true, "base": true, "tool": true, "image": true}
	for i, e := range *m.Entries {
		bad := func(reason string) error { return fmt.Errorf("entry %d: %s", i, reason) }
		if e.ArtifactKind == nil || !kindOK[*e.ArtifactKind] {
			return nil, bad("artifactKind enum/missing")
		}
		if e.TargetOS == nil || !osOK[*e.TargetOS] {
			return nil, bad("targetOS enum/missing")
		}
		if e.TargetArch == nil || !archOK[*e.TargetArch] {
			return nil, bad("targetArch enum/missing")
		}
		if *e.TargetOS == "linux" && *e.TargetArch == "arm" {
			if e.TargetVariant == nil || *e.TargetVariant != "v7" {
				return nil, bad("linux/arm requires targetVariant v7")
			}
		} else if e.TargetVariant != nil {
			return nil, bad("targetVariant only on linux/arm")
		}
		if e.Version == nil || *e.Version == "" || len(*e.Version) > 128 {
			return nil, bad("version nonempty <=128")
		}
		if e.SourceURL == nil || len(*e.SourceURL) > 2048 || !strings.HasPrefix(*e.SourceURL, "https://") ||
			strings.Contains(*e.SourceURL, "@") || strings.Contains((*e.SourceURL)[8:], "://") {
			return nil, bad("sourceUrl official public https")
		}
		if e.SHA256 == nil || !validSHA(*e.SHA256) {
			return nil, bad("sha256 64 lowercase hex")
		}
		if e.Licence == nil || *e.Licence == "" || len(*e.Licence) > 128 {
			return nil, bad("licence nonempty <=128")
		}
		if e.LicenceFiles == nil || len(*e.LicenceFiles) == 0 || len(*e.LicenceFiles) > 16 {
			return nil, bad("licenceFiles non-null 1..16")
		}
		for _, f := range *e.LicenceFiles {
			if !validLicenceFile(f) {
				return nil, bad("licenceFiles relative packaged name")
			}
		}
		if e.SourceArchiveSha256 != nil && !validSHA(*e.SourceArchiveSha256) {
			return nil, bad("sourceArchiveSha256 SHA")
		}
		if e.ConfigureFlags == nil || len(*e.ConfigureFlags) > 128 {
			return nil, bad("configureFlags non-null <=128")
		}
		for _, f := range *e.ConfigureFlags {
			if len(f) > 512 || strings.ContainsAny(f, "\x00\n\r") {
				return nil, bad("configureFlags entry <=512 bytes, no control")
			}
		}
		for name, ref := range map[string]*string{
			"maintenanceEvidenceRef": e.MaintenanceEvidenceRef,
			"capabilityEvidenceRef":  e.CapabilityEvidenceRef,
			"admissionScope":         e.AdmissionScope,
		} {
			if ref == nil || !validRef(*ref) {
				return nil, bad(name + " Ref")
			}
		}
		kind := *e.ArtifactKind
		if kind == "image" {
			if e.ImageEvidenceRef == nil || !validRef(*e.ImageEvidenceRef) {
				return nil, bad("imageEvidenceRef Ref")
			}
			if e.StaticEvidenceRef != nil {
				return nil, bad("image forbids staticEvidenceRef")
			}
			if e.ImageInputs == nil {
				return nil, bad("imageInputs required")
			}
			ins := e.ImageInputs
			for name, v := range map[string]*string{
				"boxsetSha256": ins.BoxsetSha256, "ffprobeSha256": ins.FfprobeSha256,
				"baseSha256": ins.BaseSha256, "buildInputsSha256": ins.BuildInputsSha256,
				"configSha256": ins.ConfigSha256, "layerSetSha256": ins.LayerSetSha256,
			} {
				if v == nil || !validSHA(*v) {
					return nil, bad("imageInputs." + name + " SHA")
				}
			}
			if *e.TargetOS != "linux" || (*e.TargetArch != "amd64" && *e.TargetArch != "arm64" && *e.TargetArch != "arm") {
				return nil, bad("image targets linux amd64|arm64|arm/v7 only")
			}
		} else {
			if e.StaticEvidenceRef == nil || !validRef(*e.StaticEvidenceRef) {
				return nil, bad("staticEvidenceRef Ref required for non-image")
			}
			if e.ImageEvidenceRef != nil {
				return nil, bad("non-image forbids imageEvidenceRef")
			}
			if e.ImageInputs != nil {
				return nil, bad("non-image forbids imageInputs")
			}
		}
		variant := ""
		if e.TargetVariant != nil {
			variant = *e.TargetVariant
		}
		key := kind + "|" + *e.TargetOS + "|" + *e.TargetArch + "|" + variant + "|" + *e.Version
		if _, dup := seen[key]; dup {
			return nil, bad("duplicate/conflicting subject " + key)
		}
		seen[key] = i
	}
	// Image-input resolution: boxset/base inputs must resolve exactly one
	// same-kind, same-target entry; the ffprobe input must resolve the sole
	// probe subject (only linux/amd64 exists); image version binds boxset.
	for i, e := range *m.Entries {
		if *e.ArtifactKind != "image" {
			continue
		}
		bad := func(reason string) error { return fmt.Errorf("entry %d: %s", i, reason) }
		variant := ""
		if e.TargetVariant != nil {
			variant = *e.TargetVariant
		}
		resolve := func(kind, sha string, sameTarget bool) *manifestEntry {
			var found *manifestEntry
			n := 0
			for j := range *m.Entries {
				c := &(*m.Entries)[j]
				if *c.ArtifactKind != kind || *c.SHA256 != sha {
					continue
				}
				if sameTarget {
					cv := ""
					if c.TargetVariant != nil {
						cv = *c.TargetVariant
					}
					if *c.TargetOS != *e.TargetOS || *c.TargetArch != *e.TargetArch || cv != variant {
						continue
					}
				}
				found, n = c, n+1
			}
			if n != 1 {
				return nil
			}
			return found
		}
		ins := e.ImageInputs
		box := resolve("boxset", *ins.BoxsetSha256, true)
		if box == nil {
			return nil, bad("imageInputs.boxsetSha256 unresolved/wrong-kind/wrong-target")
		}
		if resolve("base", *ins.BaseSha256, true) == nil {
			return nil, bad("imageInputs.baseSha256 unresolved/wrong-kind/wrong-target")
		}
		if resolve("ffprobe", *ins.FfprobeSha256, false) == nil {
			return nil, bad("imageInputs.ffprobeSha256 unresolved/ambiguous")
		}
		if *box.Version != *e.Version {
			return nil, bad("image version != resolved boxset version")
		}
	}
	return &m, nil
}

func loadManifest(t *testing.T) *manifest {
	t.Helper()
	data, err := os.ReadFile(packageManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	m, err := validateManifestBytes(data)
	if err != nil {
		t.Fatalf("actual assets.json refused by independent C11 validation: %v", err)
	}
	return m
}

var wantBoxsetSubjects = []struct{ os, arch, variant string }{
	{"linux", "amd64", ""},
	{"linux", "arm64", ""},
	{"linux", "arm", "v7"},
	{"windows", "amd64", ""},
	{"windows", "arm64", ""},
	{"darwin", "amd64", ""},
	{"freebsd", "amd64", ""},
	{"freebsd", "arm64", ""},
}

func findEntry(m *manifest, kind, osName, arch, variant string) *manifestEntry {
	for i := range *m.Entries {
		e := &(*m.Entries)[i]
		v := ""
		if e.TargetVariant != nil {
			v = *e.TargetVariant
		}
		if *e.ArtifactKind == kind && *e.TargetOS == osName && *e.TargetArch == arch && v == variant {
			return e
		}
	}
	return nil
}

// assertActualSubjects pins the eight static subjects, the one evidenced
// probe subject, and the three actual base+image subjects the publisher
// builds from the pinned distroless index. Tool subjects stay absent
// until an admitted tool producer exists.
func assertActualSubjects(t *testing.T, m *manifest) {
	t.Helper()
	c := loadCarrier(t)
	boxset := 0
	for _, w := range wantBoxsetSubjects {
		e := findEntry(m, "boxset", w.os, w.arch, w.variant)
		if e == nil {
			t.Fatalf("missing boxset subject %s/%s/%s", w.os, w.arch, w.variant)
		}
		boxset++
		found := false
		for _, f := range *e.ConfigureFlags {
			if f == "CGO_ENABLED=0" {
				found = true
			}
		}
		if !found {
			t.Fatalf("boxset %s/%s lacks CGO_ENABLED=0 evidence flag", w.os, w.arch)
		}
	}
	probe := findEntry(m, "ffprobe", c.Probe.TargetOS, c.Probe.TargetArch, "")
	if probe == nil {
		t.Fatalf("missing ffprobe subject %s/%s", c.Probe.TargetOS, c.Probe.TargetArch)
	}
	if *probe.SHA256 != c.Probe.SHA256 || *probe.Version != c.Probe.Version ||
		*probe.Licence != c.Probe.Licence || *probe.SourceURL != c.Probe.SourceURL {
		t.Fatalf("ffprobe entry does not match carrier pin: sha=%s version=%s licence=%s url=%s",
			*probe.SHA256, *probe.Version, *probe.Licence, *probe.SourceURL)
	}
	// Cross-check the carrier against the embedded production pin and
	// the live admission the shipped binary actually uses.
	pinData, err := os.ReadFile(packagePinPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"path=" + c.Probe.Path, "version=" + c.Probe.Version, "sha256=" + c.Probe.SHA256,
	} {
		if !bytes.Contains(pinData, []byte(want+"\n")) {
			t.Fatalf("carrier pin %q not in internal/identify/ffprobe.pin", want)
		}
	}
	adm := identify.PackagedProber().Admission
	if adm.Executable != c.Probe.Path || adm.Version != c.Probe.Version || adm.BuildSHA256 != c.Probe.SHA256 ||
		adm.Source != c.Probe.Source || adm.Licence != c.Probe.Licence || adm.Maintenance != c.Probe.Maintenance {
		t.Fatalf("carrier disagrees with packaged admission: %+v", adm)
	}
	// Three actual base+image subjects: stored image inputs must match the
	// stored same-target boxset/base subjects and the carrier probe pin.
	for _, w := range wantBoxsetSubjects[:3] {
		base := findEntry(m, "base", w.os, w.arch, w.variant)
		if base == nil {
			t.Fatalf("missing base subject %s/%s/%s", w.os, w.arch, w.variant)
		}
		img := findEntry(m, "image", w.os, w.arch, w.variant)
		if img == nil {
			t.Fatalf("missing image subject %s/%s/%s", w.os, w.arch, w.variant)
		}
		box := findEntry(m, "boxset", w.os, w.arch, w.variant)
		ins := img.ImageInputs
		if *ins.BoxsetSha256 != *box.SHA256 || *ins.BaseSha256 != *base.SHA256 ||
			*ins.FfprobeSha256 != c.Probe.SHA256 || *img.Version != *box.Version {
			t.Fatalf("image %s/%s inputs do not resolve to stored subjects", w.os, w.arch)
		}
		if *img.SHA256 == *box.SHA256 || *img.SHA256 == *base.SHA256 || *base.SHA256 == *box.SHA256 {
			t.Fatalf("image/base %s/%s sha256 aliases an input subject", w.os, w.arch)
		}
	}
	baseCount, imageCount := 0, 0
	for i := range *m.Entries {
		e := &(*m.Entries)[i]
		switch *e.ArtifactKind {
		case "boxset":
		case "ffprobe":
			if e != probe {
				t.Fatalf("unexpected extra ffprobe subject %s/%s", *e.TargetOS, *e.TargetArch)
			}
		case "base":
			baseCount++
		case "image":
			imageCount++
		default:
			t.Fatalf("unclaimed kind %q present before its admitted producer exists", *e.ArtifactKind)
		}
	}
	if baseCount != 3 || imageCount != 3 {
		t.Fatalf("base subjects=%d image subjects=%d, want 3/3", baseCount, imageCount)
	}
	if boxset != 8 {
		t.Fatalf("boxset subjects=%d want 8", boxset)
	}
}

// --- independent C11 digest encoders (vectors) ---

func frame(b []byte) []byte {
	out := make([]byte, 4, 4+len(b))
	binary.BigEndian.PutUint32(out, uint32(len(b)))
	return append(out, b...)
}

func u32(n uint32) []byte {
	out := make([]byte, 4)
	binary.BigEndian.PutUint32(out, n)
	return out
}

func u64(n uint64) []byte {
	out := make([]byte, 8)
	binary.BigEndian.PutUint64(out, n)
	return out
}

type biRecord struct {
	path, kind, mode string
	payload          []byte
}

func buildInputsPreimage(records []biRecord) []byte {
	sorted := append([]biRecord(nil), records...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].path < sorted[j].path })
	out := append([]byte("boxset.c11.build-inputs.v1"), 0)
	out = append(out, u32(uint32(len(sorted)))...)
	for _, r := range sorted {
		sum := sha256.Sum256(r.payload)
		out = append(out, frame([]byte(r.path))...)
		out = append(out, frame([]byte(r.kind))...)
		out = append(out, frame([]byte(r.mode))...)
		out = append(out, u64(uint64(len(r.payload)))...)
		out = append(out, sum[:]...)
	}
	return out
}

func layerSetPreimage(layers []struct {
	mediaType string
	blob      []byte
}) []byte {
	out := append([]byte("boxset.c11.layer-set.v1"), 0)
	out = append(out, u32(uint32(len(layers)))...)
	for _, l := range layers {
		sum := sha256.Sum256(l.blob)
		out = append(out, frame([]byte(l.mediaType))...)
		out = append(out, sum[:]...)
		out = append(out, u64(uint64(len(l.blob)))...)
	}
	return out
}

func vectorByName(t *testing.T, name string) (preimage []byte, wantSHA string) {
	t.Helper()
	for _, v := range loadCarrier(t).Vectors {
		if v.Name == name {
			b, err := hex.DecodeString(v.PreimageHex)
			if err != nil {
				t.Fatalf("vector %s hex: %v", name, err)
			}
			return b, v.SHA256
		}
	}
	t.Fatalf("vector %s missing from carrier", name)
	return nil, ""
}

func assertVector(t *testing.T, name string, encoded []byte) {
	t.Helper()
	wantPre, wantSHA := vectorByName(t, name)
	if !bytes.Equal(encoded, wantPre) {
		t.Fatalf("%s: independent encoding != carrier preimage", name)
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(encoded)); got != wantSHA {
		t.Fatalf("%s: sha256=%s want %s", name, got, wantSHA)
	}
}

func TestPackageProbeVectors(t *testing.T) {
	mt := "application/vnd.oci.image.layer.v1.tar"
	abc := []byte("abc")
	empty := []byte{}

	assertVector(t, "BI1", buildInputsPreimage([]biRecord{
		{"source/a", "file", "0644", abc},
	}))
	// Discovery permutation: reversed input order must preserve BI2.
	assertVector(t, "BI2", buildInputsPreimage([]biRecord{
		{"source/b", "file", "0644", empty},
		{"source/a", "file", "0644", abc},
	}))
	assertVector(t, "CONFIG1", []byte("{}"))
	assertVector(t, "CONFIG2", []byte("{ }"))
	assertVector(t, "LAYERS1", layerSetPreimage([]struct {
		mediaType string
		blob      []byte
	}{{mt, abc}}))
	assertVector(t, "LAYERS2", layerSetPreimage([]struct {
		mediaType string
		blob      []byte
	}{{mt, abc}, {mt, empty}}))
	assertVector(t, "LAYERS2-REVERSED", layerSetPreimage([]struct {
		mediaType string
		blob      []byte
	}{{mt, empty}, {mt, abc}}))

	// Whitespace/order distinctness is load-bearing: reserialization or
	// reordering must change the digest.
	_, cfg1 := vectorByName(t, "CONFIG1")
	_, cfg2 := vectorByName(t, "CONFIG2")
	_, lay2 := vectorByName(t, "LAYERS2")
	_, layRev := vectorByName(t, "LAYERS2-REVERSED")
	if cfg1 == cfg2 || lay2 == layRev {
		t.Fatal("distinct vectors collide")
	}
}

// --- refusal matrix over mutations of the actual artifact ---

func mutateManifest(t *testing.T, fn func(top map[string]any, entries []any)) []byte {
	t.Helper()
	data, err := os.ReadFile(packageManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]any
	if err := json.Unmarshal(data, &top); err != nil {
		t.Fatal(err)
	}
	entries, _ := top["entries"].([]any)
	fn(top, entries)
	out, err := json.Marshal(top)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func entryAt(entries []any, kind, osName, arch string) map[string]any {
	for _, raw := range entries {
		e, _ := raw.(map[string]any)
		if e["artifactKind"] == kind && e["targetOS"] == osName && e["targetArch"] == arch {
			return e
		}
	}
	return nil
}

func TestPackageProbeRefusals(t *testing.T) {
	cases := map[string]func(top map[string]any, entries []any){
		"wrong-kind": func(_ map[string]any, entries []any) {
			entryAt(entries, "ffprobe", "linux", "amd64")["artifactKind"] = "base"
		},
		"wrong-target": func(_ map[string]any, entries []any) {
			entryAt(entries, "boxset", "linux", "arm64")["targetArch"] = "arm"
		},
		"wrong-variant-on-amd64": func(_ map[string]any, entries []any) {
			e := entryAt(entries, "boxset", "linux", "amd64")
			e["targetVariant"] = "v7"
		},
		"missing-variant-on-arm": func(_ map[string]any, entries []any) {
			e := entryAt(entries, "boxset", "linux", "arm")
			delete(e, "targetVariant")
		},
		"digest-uppercase": func(_ map[string]any, entries []any) {
			e := entryAt(entries, "boxset", "linux", "amd64")
			e["sha256"] = strings.ToUpper(e["sha256"].(string))
		},
		"digest-short": func(_ map[string]any, entries []any) {
			entryAt(entries, "boxset", "linux", "amd64")["sha256"] = "abc123"
		},
		"probe-digest-not-carrier-pin": func(_ map[string]any, entries []any) {
			entryAt(entries, "ffprobe", "linux", "amd64")["sha256"] = strings.Repeat("0", 64)
		},
		"missing-subject": func(top map[string]any, entries []any) {
			kept := entries[:0]
			for _, raw := range entries {
				e, _ := raw.(map[string]any)
				if e["artifactKind"] == "boxset" && e["targetOS"] == "darwin" {
					continue
				}
				kept = append(kept, raw)
			}
			top["entries"] = kept
		},
		"missing-field": func(_ map[string]any, entries []any) {
			delete(entryAt(entries, "boxset", "linux", "amd64"), "licence")
		},
		"null-licence-files": func(_ map[string]any, entries []any) {
			entryAt(entries, "boxset", "linux", "amd64")["licenceFiles"] = nil
		},
		"duplicate-subject": func(top map[string]any, entries []any) {
			top["entries"] = append(append([]any{}, entries...), entries[0])
		},
		"conflicting-subject": func(top map[string]any, entries []any) {
			clone := map[string]any{}
			for k, v := range entryAt(entries, "boxset", "linux", "amd64") {
				clone[k] = v
			}
			clone["sha256"] = strings.Repeat("1", 64)
			top["entries"] = append(append([]any{}, entries...), clone)
		},
		"unknown-entry-field": func(_ map[string]any, entries []any) {
			entryAt(entries, "boxset", "linux", "amd64")["bogus"] = 1
		},
		"unknown-top-field": func(top map[string]any, _ []any) {
			top["bogus"] = 1
		},
		"forbidden-image-inputs": func(_ map[string]any, entries []any) {
			entryAt(entries, "boxset", "linux", "amd64")["imageInputs"] = map[string]any{}
		},
		"forbidden-image-evidence": func(_ map[string]any, entries []any) {
			entryAt(entries, "ffprobe", "linux", "amd64")["imageEvidenceRef"] = "x-y-z"
		},
		"image-input-wrong-kind": func(_ map[string]any, entries []any) {
			e := entryAt(entries, "image", "linux", "amd64")
			e["imageInputs"].(map[string]any)["boxsetSha256"] = entryAt(entries, "ffprobe", "linux", "amd64")["sha256"]
		},
		"image-input-wrong-target": func(_ map[string]any, entries []any) {
			e := entryAt(entries, "image", "linux", "amd64")
			e["imageInputs"].(map[string]any)["boxsetSha256"] = entryAt(entries, "boxset", "linux", "arm64")["sha256"]
		},
		"image-input-base-wrong-digest": func(_ map[string]any, entries []any) {
			e := entryAt(entries, "image", "linux", "amd64")
			e["imageInputs"].(map[string]any)["baseSha256"] = strings.Repeat("0", 64)
		},
		"image-version-mismatch": func(_ map[string]any, entries []any) {
			entryAt(entries, "image", "linux", "amd64")["version"] = "other"
		},
		"image-forbids-static-evidence": func(_ map[string]any, entries []any) {
			entryAt(entries, "image", "linux", "amd64")["staticEvidenceRef"] = "boxset-linux-amd64-static-v1"
		},
		"image-wrong-target-os": func(_ map[string]any, entries []any) {
			entryAt(entries, "image", "linux", "amd64")["targetOS"] = "windows"
		},
		"wrong-schema-version": func(top map[string]any, _ []any) {
			top["schemaVersion"] = 2
		},
		"evidence-ref-not-token": func(_ map[string]any, entries []any) {
			entryAt(entries, "boxset", "linux", "amd64")["staticEvidenceRef"] = "https://example.invalid/x"
		},
	}
	for name, fn := range cases {
		t.Run(name, func(t *testing.T) {
			data := mutateManifest(t, fn)
			m, err := validateManifestBytes(data)
			if err != nil {
				return
			}
			// Shape-valid mutations refuse at the subject layer:
			// the required tuple or carrier-pin binding is gone.
			switch name {
			case "wrong-kind", "probe-digest-not-carrier-pin":
				probe := findEntry(m, "ffprobe", "linux", "amd64", "")
				if probe == nil || *probe.SHA256 != loadCarrier(t).Probe.SHA256 {
					return
				}
			case "missing-subject":
				if findEntry(m, "boxset", "darwin", "amd64", "") == nil {
					return
				}
			}
			t.Fatalf("mutation %s accepted", name)
		})
	}
	// Sanity: the unmutated artifact passes the same validator.
	if _, err := validateManifestBytes(mustRead(t, packageManifestPath)); err != nil {
		t.Fatalf("actual artifact refused: %v", err)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestPackageProbeManifest(t *testing.T) {
	assertActualSubjects(t, loadManifest(t))
}

// --- K02: descriptor-only probe, denied secondary opens ---

func TestPackageProbeK02(t *testing.T) {
	prober := identify.PackagedProber()
	dir := t.TempDir()
	regular := filepath.Join(dir, "clip.mp4")
	if err := os.WriteFile(regular, []byte("not really media"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("network-reference-refused", func(t *testing.T) {
		r := prober.Inspect(context.Background(), "https://127.0.0.1/clip.mp4")
		if r.Admitted || r.Reason != "probe_input_not_rooted" {
			t.Fatalf("r=%+v", r)
		}
	})
	t.Run("playlist-disguise-refused", func(t *testing.T) {
		p := filepath.Join(dir, "list.m3u8")
		if err := os.WriteFile(p, []byte("#EXTM3U\nfile:///etc/hosts\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		r := prober.Inspect(context.Background(), p)
		if r.Admitted || r.Reason != "probe_input_playlist" {
			t.Fatalf("r=%+v", r)
		}
	})
	t.Run("concat-disguise-refused", func(t *testing.T) {
		p := filepath.Join(dir, "concat.txt")
		if err := os.WriteFile(p, []byte("ffconcat version 1.0\nfile '/etc/hosts'\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		r := prober.Inspect(context.Background(), p)
		if r.Admitted || r.Reason != "probe_input_playlist" {
			t.Fatalf("r=%+v", r)
		}
	})
	t.Run("non-regular-refused", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("fifo unavailable")
		}
		p := filepath.Join(dir, "pipe")
		if _, err := exec.LookPath("mkfifo"); err != nil {
			t.Skip("mkfifo unavailable")
		}
		if out, err := exec.Command("mkfifo", p).CombinedOutput(); err != nil {
			t.Skipf("mkfifo refused: %v %s", err, out)
		}
		r := prober.Inspect(context.Background(), p)
		if r.Admitted || r.Reason != "probe_input_not_regular" {
			t.Fatalf("r=%+v", r)
		}
	})
	t.Run("symlink-alias-refused", func(t *testing.T) {
		p := filepath.Join(dir, "alias.mp4")
		if err := os.Symlink(regular, p); err != nil {
			t.Skipf("symlink refused: %v", err)
		}
		r := prober.Inspect(context.Background(), p)
		if r.Admitted || r.Reason != "probe_input_not_regular" {
			t.Fatalf("r=%+v", r)
		}
	})
	t.Run("seekable-positive", func(t *testing.T) {
		if runtime.GOOS != "linux" {
			t.Skip("packaged admission targets linux")
		}
		if _, err := os.Stat(prober.Admission.Executable); err != nil {
			// Absence must refuse, never fall back to a host tool.
			r := prober.Inspect(context.Background(), regular)
			if r.Reason != "probe_tool_unreadable" {
				t.Fatalf("absent probe r=%+v", r)
			}
			t.Skip("packaged ffprobe absent on this host")
		}
		ffmpeg, err := exec.LookPath("ffmpeg")
		if err != nil {
			t.Skip("ffmpeg absent for fixture minting")
		}
		clip := filepath.Join(dir, "real.mp4")
		mint := exec.Command(ffmpeg, "-y", "-f", "lavfi", "-i", "color=c=black:s=16x16:d=0.1",
			"-frames:v", "1", "-c:v", "libx264", clip)
		if out, err := mint.CombinedOutput(); err != nil {
			t.Skipf("fixture mint refused: %v (%s)", err, out)
		}
		r := prober.Inspect(context.Background(), clip)
		if !r.Admitted || r.Reason != "" || r.Fields.Codec != "h264" {
			t.Fatalf("r=%+v", r)
		}
	})
}

// --- managed-tree completion through the existing child runner ---

// TestPackageProbeTreeHelper is the re-exec fixture. Modes arrive as
// args after "--": leader <marker>, descendant <marker>, sleep.
func TestPackageProbeTreeHelper(t *testing.T) {
	args := os.Args
	idx := -1
	for i, a := range args {
		if a == "--" {
			idx = i
		}
	}
	if idx < 0 || idx+1 >= len(args) {
		return
	}
	mode := args[idx+1]
	var marker string
	if idx+2 < len(args) {
		marker = args[idx+2]
	}
	switch mode {
	case "leader":
		// Descendant acks over the inherited pipe, then finishes
		// 400ms later. The leader is held until the descendant's
		// marker exists; completion must match this attempt's tree
		// only after the descendant itself ended. Detached,
		// double-fork and owner-death variants are proven by the
		// existing child-runner fixtures (TestManagedDescendantFixture,
		// TestChildOwnerDeath) and are not reinvented here.
		read, write, err := os.Pipe()
		if err != nil {
			os.Exit(3)
		}
		cmd := exec.Command(os.Args[0], "-test.run=^TestPackageProbeTreeHelper$", "--", "descendant", marker)
		cmd.Env = []string{child.Marker}
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		cmd.ExtraFiles = []*os.File{write}
		if err := cmd.Start(); err != nil {
			os.Exit(3)
		}
		_ = write.Close()
		buf := make([]byte, 1)
		if _, err := read.Read(buf); err != nil {
			os.Exit(4)
		}
		_ = read.Close()
		_ = cmd.Process.Release()
		for range 500 {
			if _, err := os.Stat(marker); err == nil {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		os.Exit(4)
	case "descendant":
		ack := os.NewFile(3, "ack")
		_, _ = ack.Write([]byte{1})
		_ = ack.Close()
		time.Sleep(400 * time.Millisecond)
		_ = os.WriteFile(marker, []byte("descendant-done"), 0o600)
	case "sleep":
		time.Sleep(10 * time.Second)
	}
}

func TestPackageProbeTree(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("managed-tree proof is linux-scoped here; other-platform refusal is the packaged admission's")
	}
	marker := filepath.Join(t.TempDir(), "descendant.marker")
	start := time.Now()
	proc, err := child.Start(context.Background(), child.Spec{
		Path:      os.Args[0],
		Args:      []string{"-test.run=^TestPackageProbeTreeHelper$", "--", "leader", marker},
		Timeout:   15 * time.Second,
		AttemptID: child.AttemptID{7},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	result, err := proc.Wait()
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("wait: %v result=%+v", err, result)
	}
	if result.Completion.AttemptID != (child.AttemptID{7}) || result.Completion.State != child.TreeQuiescent {
		t.Fatalf("completion=%+v, want attempt 7 tree_quiescent", result.Completion)
	}
	// Completion matches attempt 7 only after the descendant
	// itself ended (400ms) — never on ack or leader spawn.
	data, err := os.ReadFile(marker)
	if err != nil || string(data) != "descendant-done" {
		t.Fatalf("marker at quiescence: err=%v data=%q elapsed=%v", err, data, elapsed)
	}
	if result.TimedOut || elapsed < 300*time.Millisecond {
		t.Fatalf("completion after %v timedOut=%v, want descendant-finished tree", elapsed, result.TimedOut)
	}

	// Timeout bounds the whole tree.
	proc2, err := child.Start(context.Background(), child.Spec{
		Path:      os.Args[0],
		Args:      []string{"-test.run=^TestPackageProbeTreeHelper$", "--", "sleep"},
		Timeout:   400 * time.Millisecond,
		AttemptID: child.AttemptID{8},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r2, _ := proc2.Wait()
	if !r2.TimedOut {
		t.Fatalf("sleeping tree r=%+v, want TimedOut", r2)
	}
}

// --- per-target proof cells (U21) ---

func rebuildSubjectSHA(t *testing.T, goos, goarch, variant string) string {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Fatalf("go toolchain missing: %v", err)
	}
	bin := filepath.Join(t.TempDir(), "boxset")
	env := append([]string{}, os.Environ()...)
	env = append(env,
		"GOOS="+goos, "GOARCH="+goarch, "CGO_ENABLED=0", "GOTOOLCHAIN=local",
	)
	if goarch == "arm" {
		env = append(env, "GOARM=7")
	}
	cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-tags=nodynamic", "-o", bin, "../../cmd/boxset")
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("rebuild %s/%s: %v\n%s", goos, goarch, err, out)
	}
	data, err := os.ReadFile(bin)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func packageCell(t *testing.T, goos, goarch, variant string, probeTarget bool) {
	t.Helper()
	m := loadManifest(t)
	assertActualSubjects(t, m)
	e := findEntry(m, "boxset", goos, goarch, variant)
	if e == nil {
		t.Fatalf("missing boxset subject %s/%s/%s", goos, goarch, variant)
	}
	if got := rebuildSubjectSHA(t, goos, goarch, variant); got != *e.SHA256 {
		t.Fatalf("rebuilt %s/%s sha256=%s, manifest=%s", goos, goarch, got, *e.SHA256)
	}
	probe := findEntry(m, "ffprobe", goos, goarch, variant)
	if probeTarget {
		if probe == nil {
			t.Fatalf("missing admitted probe subject %s/%s", goos, goarch)
		}
		data, err := os.ReadFile(loadCarrier(t).Probe.Path)
		if err != nil {
			t.Fatalf("admitted probe bytes unreadable: %v", err)
		}
		if got := fmt.Sprintf("%x", sha256.Sum256(data)); got != *probe.SHA256 {
			t.Fatalf("probe bytes sha256=%s manifest=%s", got, *probe.SHA256)
		}
	} else if probe != nil {
		t.Fatalf("probe claimed for %s/%s without an admitted per-target build", goos, goarch)
	}
}

func TestPackageProbeAmd64(t *testing.T) {
	packageCell(t, "linux", "amd64", "", true)
	TestPackageProbeVectors(t)
	TestPackageProbeK02(t)
	TestPackageProbeTree(t)
}

func TestPackageProbeArm64(t *testing.T) {
	packageCell(t, "linux", "arm64", "", false)
}

func TestPackageProbeArmV7(t *testing.T) {
	packageCell(t, "linux", "arm", "v7", false)
}
