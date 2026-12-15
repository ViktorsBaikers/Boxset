package server

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// truenas_package_test.go is the C07 consumer arm: it parses the actual
// deploy/truenas/boxset.yaml with a strict parser for the exact compose
// shape TrueNAS custom apps consume, and binds its digest-pinned image
// to the linux/amd64 image entry in the same deploy/release/assets.json
// the publisher wrote. The source-qualified schema is the TrueNAS
// catalogue application protocol verified against truenas/apps
// (trains/community/uptime-kuma 1.2.32, app.yaml lib_version 2.3.22 and
// min_scale_version 24.10.2.2): ix_values.yaml pins the image as
// repository plus tag carrying "@sha256:<digest>", questions.yaml
// defines the storage/network/environment question schema, and the
// base_v2_3_22 library renders a compose service with platform,
// a shell-free healthcheck test and stop_grace_period. This file is
// that rendered shape for Boxset; the test claims no catalogue
// acceptance and installs nothing on any appliance.
// scripts/ops-truenas-proof.sh exercises the same effective command
// shape with a locally built image on a development host.

const truenasAppPath = "../../deploy/truenas/boxset.yaml"

type truenasApp struct {
	Image         string
	Platform      string
	ContainerName string
	Restart       string
	PID           string
	StopGrace     string
	Ports         []string
	Volumes       []string
	Environment   []string
	HealthTest    string
	HealthFields  map[string]string
	ConfigVolume  bool
}

// parseTrueNASApp is the strict consumer parse for the shipped shape:
// only the services/boxset and volumes sections, only the compose keys
// the catalogue render emits for this service, no duplicate keys, no
// unknown keys at any level, no anchors/tags, no tabs, and list items
// only under ports/volumes/environment. Anything else refuses before
// any mapping is trusted, so a wrong schema version (an obsolete
// top-level version key, a document marker, an unknown field) cannot
// pass as a valid app.
func parseTrueNASApp(data []byte) (*truenasApp, error) {
	app := &truenasApp{HealthFields: map[string]string{}}
	section := ""
	seenSections := map[string]bool{}
	seenService := false
	seenKeys := map[string]bool{}
	listKey := ""
	scalar := func(v string) (string, error) {
		if v == "" {
			return "", fmt.Errorf("empty value")
		}
		if strings.HasPrefix(v, "&") || strings.HasPrefix(v, "*") || strings.HasPrefix(v, "!") {
			return "", fmt.Errorf("anchor/tag value %q not allowed", v)
		}
		return v, nil
	}
	for _, raw := range strings.Split(string(data), "\n") {
		if strings.Contains(raw, "\t") {
			return nil, fmt.Errorf("tab character not allowed")
		}
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(raw) - len(strings.TrimLeft(raw, " "))
		if indent%2 != 0 {
			return nil, fmt.Errorf("odd indent on %q", trimmed)
		}
		switch indent {
		case 0:
			if trimmed != "services:" && trimmed != "volumes:" {
				return nil, fmt.Errorf("top-level key %q not allowed", trimmed)
			}
			section = strings.TrimSuffix(trimmed, ":")
			if seenSections[section] {
				return nil, fmt.Errorf("duplicate section %q", section)
			}
			seenSections[section] = true
			listKey = ""
		case 2:
			switch section {
			case "services":
				if trimmed != "boxset:" || seenService {
					return nil, fmt.Errorf("service %q not allowed", trimmed)
				}
				seenService = true
				listKey = ""
			case "volumes":
				if trimmed != "boxset_config:" || app.ConfigVolume {
					return nil, fmt.Errorf("volume %q not allowed", trimmed)
				}
				app.ConfigVolume = true
			default:
				return nil, fmt.Errorf("key %q outside any section", trimmed)
			}
		case 4:
			if section != "services" || !seenService {
				return nil, fmt.Errorf("key %q outside the boxset service", trimmed)
			}
			key, value, err := splitYAMLKey(trimmed)
			if err != nil {
				return nil, err
			}
			if seenKeys[key] {
				return nil, fmt.Errorf("duplicate service key %q", key)
			}
			seenKeys[key] = true
			switch key {
			case "image", "platform", "container_name", "restart", "pid", "stop_grace_period":
				v, err := scalar(value)
				if err != nil {
					return nil, fmt.Errorf("%s: %w", key, err)
				}
				switch key {
				case "image":
					app.Image = v
				case "platform":
					app.Platform = v
				case "container_name":
					app.ContainerName = v
				case "restart":
					app.Restart = v
				case "pid":
					app.PID = v
				case "stop_grace_period":
					app.StopGrace = v
				}
				listKey = ""
			case "ports", "volumes", "environment", "healthcheck":
				if value != "" {
					return nil, fmt.Errorf("%s carries an inline value", key)
				}
				listKey = key
			default:
				return nil, fmt.Errorf("service key %q not allowed", key)
			}
		case 6:
			if section != "services" || !seenService {
				return nil, fmt.Errorf("entry %q outside the boxset service", trimmed)
			}
			switch listKey {
			case "ports", "volumes", "environment":
				if !strings.HasPrefix(trimmed, "- ") {
					return nil, fmt.Errorf("expected list item under %s, got %q", listKey, trimmed)
				}
				item := strings.TrimSpace(strings.TrimPrefix(trimmed, "- "))
				if len(item) >= 2 && item[0] == '"' && item[len(item)-1] == '"' {
					item = item[1 : len(item)-1]
				}
				v, err := scalar(item)
				if err != nil {
					return nil, fmt.Errorf("%s item: %w", listKey, err)
				}
				switch listKey {
				case "ports":
					app.Ports = append(app.Ports, v)
				case "volumes":
					app.Volumes = append(app.Volumes, v)
				case "environment":
					app.Environment = append(app.Environment, v)
				}
			case "healthcheck":
				key, value, err := splitYAMLKey(trimmed)
				if err != nil {
					return nil, err
				}
				switch key {
				case "test", "interval", "timeout", "retries", "start_period":
				default:
					return nil, fmt.Errorf("healthcheck key %q not allowed", key)
				}
				if _, dup := app.HealthFields[key]; dup {
					return nil, fmt.Errorf("duplicate healthcheck key %q", key)
				}
				v, err := scalar(value)
				if err != nil {
					return nil, fmt.Errorf("healthcheck %s: %w", key, err)
				}
				app.HealthFields[key] = v
				if key == "test" {
					app.HealthTest = v
				}
			default:
				return nil, fmt.Errorf("entry %q with no list or healthcheck above it", trimmed)
			}
		default:
			return nil, fmt.Errorf("indent %d on %q not allowed", indent, trimmed)
		}
	}
	if !seenSections["services"] || !seenSections["volumes"] || !seenService || !app.ConfigVolume {
		return nil, fmt.Errorf("services/boxset/volumes sections incomplete")
	}
	return app, nil
}

func splitYAMLKey(s string) (string, string, error) {
	key, value, ok := strings.Cut(s, ":")
	if !ok {
		return "", "", fmt.Errorf("line %q is not a key", s)
	}
	return strings.TrimSpace(key), strings.TrimSpace(value), nil
}

var wantTrueNASEnv = []string{
	"PUID=1000", "PGID=1000", "UMASK=022", "TZ=Etc/UTC", "BOXSET_SETUP_TOKEN=",
}

var wantTrueNASHealth = map[string]string{
	"test":         `["CMD", "/boxset", "healthcheck"]`,
	"interval":     "30s",
	"timeout":      "5s",
	"retries":      "5",
	"start_period": "15s",
}

// validateTrueNASApp parses data and refuses any app whose effective
// compose mapping differs from the exact image, storage, identity,
// timezone, token, health and grace contract. The healthcheck timings
// are the catalogue library render defaults (healthcheck.py in
// base_v2_3_22: interval 30s, timeout 5s, retries 5, start period 15s).
func validateTrueNASApp(data []byte, wantImageSHA string) (*truenasApp, error) {
	if strings.Contains(string(data), "docker.sock") {
		return nil, fmt.Errorf("app references the host docker socket")
	}
	app, err := parseTrueNASApp(data)
	if err != nil {
		return nil, err
	}
	wantImage := "ghcr.io/viktorsbaikers/boxset@sha256:" + wantImageSHA
	if app.Image != wantImage {
		return nil, fmt.Errorf("image %q, want digest-pinned %q", app.Image, wantImage)
	}
	if app.Platform != "linux/amd64" {
		return nil, fmt.Errorf("platform %q, want linux/amd64", app.Platform)
	}
	if app.ContainerName != "boxset" {
		return nil, fmt.Errorf("container_name %q, want boxset", app.ContainerName)
	}
	if app.Restart != "unless-stopped" {
		return nil, fmt.Errorf("restart %q, want unless-stopped", app.Restart)
	}
	if app.PID != "host" {
		return nil, fmt.Errorf("pid %q, want host", app.PID)
	}
	if !slices.Equal(app.Ports, []string{"8484:8484"}) {
		return nil, fmt.Errorf("ports %q, want exactly [8484:8484]", app.Ports)
	}
	if !app.ConfigVolume {
		return nil, fmt.Errorf("named volume boxset_config not declared")
	}
	if len(app.Volumes) != 2 {
		return nil, fmt.Errorf("volumes %q, want exactly the /config and /media claims", app.Volumes)
	}
	claims := map[string]string{}
	for _, v := range app.Volumes {
		src, dst, ok := strings.Cut(v, ":")
		if !ok || src == "" || dst == "" {
			return nil, fmt.Errorf("volume %q is not a source:target claim", v)
		}
		if _, dup := claims[dst]; dup {
			return nil, fmt.Errorf("duplicate volume target %q", dst)
		}
		claims[dst] = src
	}
	if claims["/config"] != "boxset_config" {
		return nil, fmt.Errorf("/config claim %q, want the boxset_config named volume", claims["/config"])
	}
	media := claims["/media"]
	if !strings.HasPrefix(media, "/mnt/") || len(media) <= len("/mnt/") || strings.Contains(media, "..") {
		return nil, fmt.Errorf("/media claim %q, want a dataset bind under /mnt/<pool>", media)
	}
	if !slices.Equal(app.Environment, wantTrueNASEnv) {
		return nil, fmt.Errorf("environment %q, want exactly %q (setup token ships empty)", app.Environment, wantTrueNASEnv)
	}
	if app.StopGrace != "40s" {
		return nil, fmt.Errorf("stop_grace_period %q, want 40s", app.StopGrace)
	}
	if len(app.HealthFields) != len(wantTrueNASHealth) {
		return nil, fmt.Errorf("healthcheck fields %v, want exactly %v", app.HealthFields, wantTrueNASHealth)
	}
	for k, want := range wantTrueNASHealth {
		if app.HealthFields[k] != want {
			return nil, fmt.Errorf("healthcheck %s=%q, want %q", k, app.HealthFields[k], want)
		}
	}
	return app, nil
}

func truenasDigest(t *testing.T) string {
	t.Helper()
	m := loadManifest(t)
	entry := findEntry(m, "image", "linux", "amd64", "")
	if entry == nil || entry.SHA256 == nil {
		t.Fatal("assets.json has no linux/amd64 image entry")
	}
	if !validSHA(*entry.SHA256) {
		t.Fatalf("linux/amd64 image sha256 %q is not a digest", *entry.SHA256)
	}
	return *entry.SHA256
}

func readTrueNASApp(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(truenasAppPath)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func mutateTrueNAS(t *testing.T, src, old, new string) []byte {
	t.Helper()
	if strings.Count(src, old) != 1 {
		t.Fatalf("mutation anchor %q occurs %d times, want 1", old, strings.Count(src, old))
	}
	return []byte(strings.Replace(src, old, new, 1))
}

func TestTrueNASchemaConsumer(t *testing.T) {
	data := readTrueNASApp(t)
	digest := truenasDigest(t)

	app, err := validateTrueNASApp(data, digest)
	if err != nil {
		t.Fatalf("actual app refused: %v", err)
	}
	if app.Platform != "linux/amd64" || len(app.Volumes) != 2 || len(app.Environment) != 5 {
		t.Fatalf("parsed platform=%q volumes=%d env=%d, want linux/amd64/2/5",
			app.Platform, len(app.Volumes), len(app.Environment))
	}

	// Wrong subject: a digest that is not the stored linux/amd64 image
	// entry, an app pinned to some other digest, a floating tag, and
	// the arm64 image all refuse.
	if _, err := validateTrueNASApp(data, strings.Repeat("0", 64)); err == nil {
		t.Fatal("zero image digest accepted")
	}
	wrongDigest := mutateTrueNAS(t, string(data), digest, strings.Repeat("0", 64))
	if _, err := validateTrueNASApp(wrongDigest, digest); err == nil {
		t.Fatal("app with wrong image digest accepted")
	}
	floating := mutateTrueNAS(t, string(data), "@sha256:"+digest, ":latest")
	if _, err := validateTrueNASApp(floating, digest); err == nil {
		t.Fatal("app with floating image tag accepted")
	}
	arm64 := findEntry(loadManifest(t), "image", "linux", "arm64", "")
	if arm64 == nil || arm64.SHA256 == nil {
		t.Fatal("assets.json has no linux/arm64 image entry")
	}
	if _, err := validateTrueNASApp(data, *arm64.SHA256); err == nil {
		t.Fatal("arm64 image digest accepted for the amd64 TrueNAS app")
	}

	// Wrong schema version and unknown shapes refuse in the strict
	// parse: an obsolete top-level version key, a document marker, an
	// unknown service key and a privileged service are not the
	// catalogue-rendered compose shape this consumer accepts.
	wrongVersion := mutateTrueNAS(t, string(data), "services:", "version: \"3\"\nservices:")
	if _, err := parseTrueNASApp(wrongVersion); err == nil {
		t.Fatal("wrong-version app accepted")
	}
	docMarker := mutateTrueNAS(t, string(data), "services:", "---\nservices:")
	if _, err := parseTrueNASApp(docMarker); err == nil {
		t.Fatal("document-marker app accepted")
	}
	unknown := mutateTrueNAS(t, string(data), "    pid: host", "    pid: host\n    privileged: true")
	if _, err := parseTrueNASApp(unknown); err == nil {
		t.Fatal("unknown service key accepted")
	}
	if _, err := parseTrueNASApp(data[:len(data)-16]); err == nil {
		t.Fatal("truncated app accepted")
	}
}

func TestTrueNASEffectiveConfig(t *testing.T) {
	data := readTrueNASApp(t)
	digest := truenasDigest(t)
	src := string(data)
	if _, err := validateTrueNASApp(data, digest); err != nil {
		t.Fatalf("actual app refused: %v", err)
	}

	refusals := map[string][]byte{
		"platform_arm64":       mutateTrueNAS(t, src, "platform: linux/amd64", "platform: linux/arm64"),
		"platform_absent":      mutateTrueNAS(t, src, "    platform: linux/amd64\n", ""),
		"restart_always":       mutateTrueNAS(t, src, "restart: unless-stopped", "restart: always"),
		"pid_not_host":         mutateTrueNAS(t, src, "    pid: host", "    pid: private"),
		"pid_absent":           mutateTrueNAS(t, src, "    pid: host\n", ""),
		"grace_too_small":      mutateTrueNAS(t, src, "stop_grace_period: 40s", "stop_grace_period: 10s"),
		"grace_absent":         mutateTrueNAS(t, src, "    stop_grace_period: 40s\n", ""),
		"port_wrong":           mutateTrueNAS(t, src, `"8484:8484"`, `"8485:8484"`),
		"media_wrong_mount":    mutateTrueNAS(t, src, "/mnt/media:/media", "/mnt/media:/host/media"),
		"media_broad_source":   mutateTrueNAS(t, src, "/mnt/media:/media", "/:/media"),
		"media_docker_socket":  mutateTrueNAS(t, src, "/mnt/media:/media", "/var/run/docker.sock:/media"),
		"config_named_volume":  mutateTrueNAS(t, src, "boxset_config:/config", "other_volume:/config"),
		"puid_wrong_default":   mutateTrueNAS(t, src, "PUID=1000", "PUID=0"),
		"umask_wrong_default":  mutateTrueNAS(t, src, "UMASK=022", "UMASK=077"),
		"token_seeded":         mutateTrueNAS(t, src, "BOXSET_SETUP_TOKEN=", "BOXSET_SETUP_TOKEN=0123456789abcdef-seeded"),
		"healthcheck_shell":    mutateTrueNAS(t, src, `test: ["CMD", "/boxset", "healthcheck"]`, `test: ["CMD-SHELL", "/boxset healthcheck"]`),
		"healthcheck_interval": mutateTrueNAS(t, src, "interval: 30s", "interval: 5s"),
		"healthcheck_absent":   mutateTrueNAS(t, src, "    healthcheck:\n      test: [\"CMD\", \"/boxset\", \"healthcheck\"]\n      interval: 30s\n      timeout: 5s\n      retries: 5\n      start_period: 15s\n", ""),
	}
	// TZ removal drops a required variable outright.
	var kept []string
	for _, line := range strings.Split(src, "\n") {
		if !strings.Contains(line, "TZ=Etc/UTC") {
			kept = append(kept, line)
		}
	}
	refusals["tz_absent"] = []byte(strings.Join(kept, "\n"))
	// Dropping the top-level volume declaration unbinds /config.
	var keptVol []string
	for _, line := range strings.Split(src, "\n") {
		if line != "  boxset_config:" {
			keptVol = append(keptVol, line)
		}
	}
	refusals["config_volume_undeclared"] = []byte(strings.Join(keptVol, "\n"))

	for name, mutated := range refusals {
		if _, err := validateTrueNASApp(mutated, digest); err == nil {
			t.Fatalf("mutation %s accepted, want refusal", name)
		}
	}
}

// dockerRunArgs mirrors the effective command the TrueNAS custom-app
// compose consumer builds from the parsed service: name, host pid
// namespace, stop timeout from stop_grace_period, then port, volume
// and environment flags in file order, then '--' and the image.
func dockerRunArgs(app *truenasApp) ([]string, error) {
	grace := strings.TrimSuffix(app.StopGrace, "s")
	if _, err := strconv.Atoi(grace); err != nil {
		return nil, fmt.Errorf("stop_grace_period %q: %w", app.StopGrace, err)
	}
	args := []string{"--name=" + app.ContainerName, "--pid=" + app.PID, "--stop-timeout=" + grace}
	for _, p := range app.Ports {
		args = append(args, "-p", p)
	}
	for _, v := range app.Volumes {
		args = append(args, "-v", v)
	}
	for _, e := range app.Environment {
		args = append(args, "-e", e)
	}
	return append(args, "--", app.Image), nil
}

func TestTrueNASRuntimeLifecycle(t *testing.T) {
	data := readTrueNASApp(t)
	digest := truenasDigest(t)
	app, err := validateTrueNASApp(data, digest)
	if err != nil {
		t.Fatalf("actual app refused: %v", err)
	}

	// The exact docker run arguments the shipped compose service
	// builds, from independent literals plus the assets digest.
	want := []string{
		"--name=boxset", "--pid=host", "--stop-timeout=40",
		"-p", "8484:8484",
		"-v", "boxset_config:/config",
		"-v", "/mnt/media:/media",
		"-e", "PUID=1000", "-e", "PGID=1000", "-e", "UMASK=022",
		"-e", "TZ=Etc/UTC", "-e", "BOXSET_SETUP_TOKEN=",
		"--", "ghcr.io/viktorsbaikers/boxset@sha256:" + digest,
	}
	got, err := dockerRunArgs(app)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("effective docker run args:\n got %q\nwant %q", got, want)
	}

	// Grace: stop_grace_period is exactly the forty-second contract
	// (the catalogue library renders it as "<seconds>s").
	secs, err := strconv.Atoi(strings.TrimSuffix(app.StopGrace, "s"))
	if err != nil {
		t.Fatalf("stop grace %q: %v", app.StopGrace, err)
	}
	if secs != 40 {
		t.Fatalf("effective stop grace=%ds, want 40", secs)
	}

	// The image behind the digest carries the entrypoint and the
	// shell-free healthcheck the compose healthcheck repeats; the app
	// adds no shell, no privileged mode and no docker socket.
	df, err := os.ReadFile(imageDockerfilePath)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(df), `HEALTHCHECK CMD ["/boxset", "healthcheck"]`); n != 3 {
		t.Fatalf("Dockerfile shell-free healthchecks=%d, want 3", n)
	}
	if n := strings.Count(string(df), `ENTRYPOINT ["/boxset", "serve"]`); n != 3 {
		t.Fatalf("Dockerfile serve entrypoints=%d, want 3", n)
	}
	for _, banned := range []string{"CMD-SHELL", "/bin/sh", "privileged", "docker.sock"} {
		if strings.Contains(string(data), banned) {
			t.Fatalf("app contains forbidden token %q", banned)
		}
	}
}
