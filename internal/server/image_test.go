package server

import (
	"crypto/sha256"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// image_test.go is the C04 arm: it reads the same deploy/release/assets.json
// as package_probe_test.go with that same independent validator, re-asserts
// all seven literal C11 vectors from the carrier, pins the three-target
// distroless Dockerfile shape, and proves the six-digest image-closure
// encoding against a synthetic image entry built from the actual
// boxset/ffprobe subject digests. The assets.json publisher emits only
// boxset/ffprobe entries today, so no image row is claimed here; the
// mutation matrix proves wrong-kind/target/evidence/digest and
// forbidden-field image entries refuse.

const imageDockerfilePath = "../../deploy/release/Dockerfile"

func imageCell(t *testing.T, arch, variant string) {
	t.Helper()

	// Seven C11 literal vectors, encoded independently of any publisher.
	mt := "application/vnd.oci.image.layer.v1.tar"
	abc := []byte("abc")
	empty := []byte{}
	assertVector(t, "BI1", buildInputsPreimage([]biRecord{{"source/a", "file", "0644", abc}}))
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
	_, cfg1 := vectorByName(t, "CONFIG1")
	_, cfg2 := vectorByName(t, "CONFIG2")
	_, lay2 := vectorByName(t, "LAYERS2")
	_, layRev := vectorByName(t, "LAYERS2-REVERSED")
	if cfg1 == cfg2 || lay2 == layRev {
		t.Fatal("distinct C11 vectors collide (reserialization/reorder must differ)")
	}

	// Dockerfile: exactly three distroless stages, one per target.
	df, err := os.ReadFile(imageDockerfilePath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(df)
	platform := "linux/" + arch
	if variant != "" {
		platform += "/" + variant
	}
	binName := "boxset-linux-" + arch
	if variant != "" {
		binName += "-" + variant
	}
	for _, want := range []string{
		"--platform=" + platform + " gcr.io/distroless/static-debian12@sha256:",
		"COPY " + binName + " /boxset",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("Dockerfile missing %q for %s", want, platform)
		}
	}
	if strings.Count(text, "FROM --platform=") != 3 {
		t.Fatalf("Dockerfile FROM count=%d, want exactly 3 target stages", strings.Count(text, "FROM --platform="))
	}
	if strings.Count(text, `ENTRYPOINT ["/boxset", "serve"]`) != 3 {
		t.Fatal("Dockerfile must have exactly three serve entrypoints")
	}
	if strings.Count(text, `HEALTHCHECK CMD ["/boxset", "healthcheck"]`) != 3 {
		t.Fatal("Dockerfile must have exactly three shell-free healthchecks")
	}
	for _, banned := range []string{"CMD-SHELL", "/bin/sh", "/bin/bash", "apk add", "apt-get"} {
		if strings.Contains(text, banned) {
			t.Fatalf("Dockerfile contains forbidden shell/package token %q", banned)
		}
	}

	// Manifest arm: actual manifest validates; a synthetic exact-target
	// image entry whose six digests are computed with the independent C11
	// encoders (boxset/ffprobe digests taken from the actual subjects)
	// also validates, proving the closure encoding resolves same-target.
	m := loadManifest(t)
	boxsetEntry := findEntry(m, "boxset", "linux", arch, variant)
	if boxsetEntry == nil {
		t.Fatalf("missing boxset subject linux/%s/%s", arch, variant)
	}
	carrier := loadCarrier(t)
	probeEntry := findEntry(m, "ffprobe", carrier.Probe.TargetOS, carrier.Probe.TargetArch, "")
	if probeEntry == nil {
		t.Fatal("missing ffprobe subject for image closure")
	}
	hexOf := func(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }
	inputs := map[string]any{
		"boxsetSha256":      *boxsetEntry.SHA256,
		"ffprobeSha256":     *probeEntry.SHA256,
		"baseSha256":        hexOf([]byte("distroless-static-debian12-" + platform)),
		"buildInputsSha256": hexOf(buildInputsPreimage([]biRecord{{"deploy/release/Dockerfile", "file", "0644", df}})),
		"configSha256":      hexOf([]byte("{}")),
		"layerSetSha256": hexOf(layerSetPreimage([]struct {
			mediaType string
			blob      []byte
		}{{mt, []byte(binName)}})),
	}
	imageEntry := func() map[string]any {
		e := map[string]any{
			"artifactKind":           "image",
			"targetOS":               "linux",
			"targetArch":             arch,
			"version":                "devel",
			"sourceUrl":              "https://github.com/ViktorsBaikers/Boxset/releases",
			"sha256":                 hexOf([]byte("oci-manifest-" + platform)),
			"licence":                "GPL-3.0-or-later",
			"licenceFiles":           []any{"COPYING"},
			"configureFlags":         []any{"CGO_ENABLED=0"},
			"imageEvidenceRef":       "image-linux-" + arch + "-v1",
			"maintenanceEvidenceRef": "build-targets-sh-v1",
			"capabilityEvidenceRef":  "docs-user-container-image",
			"admissionScope":         "release-image-v1",
			"imageInputs":            inputs,
		}
		if variant != "" {
			e["targetVariant"] = variant
		}
		return e
	}
	positive := mutateManifest(t, func(top map[string]any, entries []any) {
		top["entries"] = append(entries, imageEntry())
	})
	if _, err := validateManifestBytes(positive); err != nil {
		t.Fatalf("synthetic exact-target image entry refused: %v", err)
	}

	refusals := map[string]func(top map[string]any, entries []any){
		"image_forbids_static_evidence": func(top map[string]any, entries []any) {
			e := imageEntry()
			e["staticEvidenceRef"] = "boxset-linux-" + arch + "-static-v1"
			top["entries"] = append(entries, e)
		},
		"image_missing_ffprobe_input": func(top map[string]any, entries []any) {
			e := imageEntry()
			ins := map[string]any{}
			for k, v := range inputs {
				if k != "ffprobeSha256" {
					ins[k] = v
				}
			}
			e["imageInputs"] = ins
			top["entries"] = append(entries, e)
		},
		"image_wrong_digest_shape": func(top map[string]any, entries []any) {
			e := imageEntry()
			ins := map[string]any{}
			for k, v := range inputs {
				ins[k] = v
			}
			ins["configSha256"] = "not-a-digest"
			e["imageInputs"] = ins
			top["entries"] = append(entries, e)
		},
		"image_wrong_target_os": func(top map[string]any, entries []any) {
			e := imageEntry()
			e["targetOS"] = "windows"
			top["entries"] = append(entries, e)
		},
		"image_duplicate": func(top map[string]any, entries []any) {
			top["entries"] = append(append(entries, imageEntry()), imageEntry())
		},
		"nonimage_forbids_image_evidence": func(_ map[string]any, entries []any) {
			entryAt(entries, "boxset", "linux", arch)["imageEvidenceRef"] = "image-linux-v1"
		},
		"nonimage_forbids_image_inputs": func(_ map[string]any, entries []any) {
			entryAt(entries, "boxset", "linux", arch)["imageInputs"] = inputs
		},
	}
	for name, fn := range refusals {
		if _, err := validateManifestBytes(mutateManifest(t, fn)); err == nil {
			t.Fatalf("mutation %s accepted, want refusal", name)
		}
	}

	// In-binary named-zone lookup with DST: the shipped binary links
	// time/tzdata (cmd/boxset), so this resolves with no zoneinfo files.
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("named zone lookup: %v", err)
	}
	jan := time.Date(2026, 1, 15, 12, 0, 0, 0, loc).UTC().Hour()
	jul := time.Date(2026, 7, 15, 12, 0, 0, 0, loc).UTC().Hour()
	if jan != 17 || jul != 16 {
		t.Fatalf("DST offsets janUTC=%d julUTC=%d, want 17/16", jan, jul)
	}
}

func TestImageAmd64(t *testing.T) { imageCell(t, "amd64", "") }
func TestImageArm64(t *testing.T) { imageCell(t, "arm64", "") }
func TestImageArmV7(t *testing.T) { imageCell(t, "arm", "v7") }
