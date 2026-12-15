package server

import (
	"os"
	"strings"
	"testing"
	"time"
)

// image_test.go is the C04 arm: it reads the same deploy/release/assets.json
// as package_probe_test.go with that same independent validator, re-asserts
// all seven literal C11 vectors from the carrier, pins the three-target
// distroless Dockerfile shape, and proves the stored six-digest image
// closure resolves to the stored same-target boxset/base subjects and the
// sole probe subject. The mutation matrix proves wrong-kind/target/
// variant/evidence/version/digest image entries refuse.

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

	// Manifest arm: the stored image row's six inputs resolve to the
	// stored same-target boxset/base subjects and the sole probe subject;
	// its sha256 is the built OCI manifest digest, never an input digest
	// or the pinned base index digest.
	m := loadManifest(t)
	boxsetEntry := findEntry(m, "boxset", "linux", arch, variant)
	if boxsetEntry == nil {
		t.Fatalf("missing boxset subject linux/%s/%s", arch, variant)
	}
	baseEntry := findEntry(m, "base", "linux", arch, variant)
	if baseEntry == nil {
		t.Fatalf("missing base subject linux/%s/%s", arch, variant)
	}
	carrier := loadCarrier(t)
	probeEntry := findEntry(m, "ffprobe", carrier.Probe.TargetOS, carrier.Probe.TargetArch, "")
	if probeEntry == nil {
		t.Fatal("missing ffprobe subject for image closure")
	}
	stored := findEntry(m, "image", "linux", arch, variant)
	if stored == nil {
		t.Fatalf("missing stored image subject linux/%s/%s", arch, variant)
	}
	if stored.ImageInputs == nil {
		t.Fatal("stored image subject has no imageInputs")
	}
	ins := stored.ImageInputs
	if *ins.BoxsetSha256 != *boxsetEntry.SHA256 || *ins.BaseSha256 != *baseEntry.SHA256 ||
		*ins.FfprobeSha256 != *probeEntry.SHA256 {
		t.Fatalf("stored image %s inputs do not resolve to stored subjects", platform)
	}
	if *stored.Version != *boxsetEntry.Version {
		t.Fatalf("stored image %s version %q != boxset version %q", platform, *stored.Version, *boxsetEntry.Version)
	}
	if *stored.SHA256 == *boxsetEntry.SHA256 || *stored.SHA256 == *baseEntry.SHA256 {
		t.Fatalf("stored image %s sha256 aliases an input subject", platform)
	}
	if at := strings.Index(text, "@sha256:"); at >= 0 && len(text) >= at+72 {
		if pin := text[at+8 : at+72]; *baseEntry.SHA256 == pin {
			t.Fatalf("base %s sha256 is the pinned multiarch index digest, not the target manifest", platform)
		}
	}
	for name, v := range map[string]*string{
		"buildInputsSha256": ins.BuildInputsSha256, "configSha256": ins.ConfigSha256, "layerSetSha256": ins.LayerSetSha256,
	} {
		if !validSHA(*v) {
			t.Fatalf("stored image %s imageInputs.%s not a SHA", platform, name)
		}
	}

	storedAt := func(entries []any) map[string]any { return entryAt(entries, "image", "linux", arch) }
	inputsOf := func(e map[string]any) map[string]any { return e["imageInputs"].(map[string]any) }
	otherArch := "arm64"
	if arch == "arm64" {
		otherArch = "amd64"
	}
	refusals := map[string]func(top map[string]any, entries []any){
		"image_forbids_static_evidence": func(_ map[string]any, entries []any) {
			storedAt(entries)["staticEvidenceRef"] = "boxset-linux-" + arch + "-static-v1"
		},
		"image_missing_ffprobe_input": func(_ map[string]any, entries []any) {
			delete(inputsOf(storedAt(entries)), "ffprobeSha256")
		},
		"image_wrong_digest_shape": func(_ map[string]any, entries []any) {
			inputsOf(storedAt(entries))["configSha256"] = "not-a-digest"
		},
		"image_wrong_target_os": func(_ map[string]any, entries []any) {
			storedAt(entries)["targetOS"] = "windows"
		},
		"image_wrong_variant": func(_ map[string]any, entries []any) {
			e := storedAt(entries)
			if arch == "arm" {
				e["targetVariant"] = "v6"
			} else {
				e["targetVariant"] = "v7"
			}
		},
		"image_duplicate": func(top map[string]any, entries []any) {
			top["entries"] = append(append([]any{}, entries...), storedAt(entries))
		},
		"image_input_wrong_kind": func(_ map[string]any, entries []any) {
			inputsOf(storedAt(entries))["boxsetSha256"] = entryAt(entries, "ffprobe", "linux", "amd64")["sha256"]
		},
		"image_input_wrong_target": func(_ map[string]any, entries []any) {
			inputsOf(storedAt(entries))["boxsetSha256"] = entryAt(entries, "boxset", "linux", otherArch)["sha256"]
		},
		"image_input_base_wrong_digest": func(_ map[string]any, entries []any) {
			inputsOf(storedAt(entries))["baseSha256"] = strings.Repeat("0", 64)
		},
		"image_version_mismatch": func(_ map[string]any, entries []any) {
			storedAt(entries)["version"] = "other"
		},
		"nonimage_forbids_image_evidence": func(_ map[string]any, entries []any) {
			entryAt(entries, "boxset", "linux", arch)["imageEvidenceRef"] = "image-linux-v1"
		},
		"nonimage_forbids_image_inputs": func(_ map[string]any, entries []any) {
			entryAt(entries, "boxset", "linux", arch)["imageInputs"] = storedAt(entries)["imageInputs"]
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
