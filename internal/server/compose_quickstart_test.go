package server

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// compose_quickstart_test.go is the C08 consumer arm: it parses the
// actual root compose.yaml with a strict parser for the exact quick
// start shape docker compose consumes, and binds its digest-pinned
// image to the linux/amd64 image entry in the same
// deploy/release/assets.json the publisher wrote. The shipped file
// carries no healthcheck block: the image's shell-free HEALTHCHECK is
// the operative healthcheck and compose surfaces it as container
// health, which is distinct from the /ping X-Boxset-State readiness
// header. compose.dev.yaml is the development loop, not this file.
// scripts/ops-compose-proof.sh exercises the same effective shape
// with a real docker compose run on clean disposable roots.

const composeQuickstartPath = "../../compose.yaml"

type composeQuickstart struct {
	Name          string
	Image         string
	Platform      string
	ContainerName string
	Restart       string
	PID           string
	StopGrace     string
	Ports         []string
	Volumes       []string
	Environment   []string
	ConfigVolume  bool
}

// parseComposeQuickstart is the strict consumer parse for the shipped
// shape: only the name scalar, the services/boxset section and the
// volumes section, only the compose keys this service may carry, no
// duplicate keys, no unknown keys at any level, no anchors/tags, no
// tabs, and list items only under ports/volumes/environment. Anything
// else refuses before any mapping is trusted, so a development-loop
// build block, a healthcheck override, an obsolete version key or a
// privileged service cannot pass as the release quick start.
func parseComposeQuickstart(data []byte) (*composeQuickstart, error) {
	app := &composeQuickstart{}
	section := ""
	seenSections := map[string]bool{}
	seenName := false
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
			if strings.HasPrefix(trimmed, "name:") {
				if seenName {
					return nil, fmt.Errorf("duplicate name key")
				}
				key, value, err := splitYAMLKey(trimmed)
				if err != nil || key != "name" {
					return nil, fmt.Errorf("top-level key %q not allowed", trimmed)
				}
				v, err := scalar(value)
				if err != nil {
					return nil, fmt.Errorf("name: %w", err)
				}
				app.Name = v
				seenName = true
				listKey = ""
				continue
			}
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
			case "ports", "volumes", "environment":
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
			default:
				return nil, fmt.Errorf("entry %q with no list above it", trimmed)
			}
		default:
			return nil, fmt.Errorf("indent %d on %q not allowed", indent, trimmed)
		}
	}
	if !seenName || !seenSections["services"] || !seenSections["volumes"] || !seenService || !app.ConfigVolume {
		return nil, fmt.Errorf("name/services/boxset/volumes sections incomplete")
	}
	return app, nil
}

var wantComposeEnv = []string{
	"PUID=1000", "PGID=1000", "UMASK=022", "TZ=Etc/UTC", "BOXSET_SETUP_TOKEN=",
}

// validateComposeQuickstart parses data and refuses any file whose
// effective compose mapping differs from the exact image, storage,
// identity, timezone, token and grace contract. No healthcheck block
// is allowed: the image carries the healthcheck (see the Dockerfile
// assertions in TestComposeQuickstartRuntimeLifecycle).
func validateComposeQuickstart(data []byte, wantImageSHA string) (*composeQuickstart, error) {
	if strings.Contains(string(data), "docker.sock") {
		return nil, fmt.Errorf("compose file references the host docker socket")
	}
	app, err := parseComposeQuickstart(data)
	if err != nil {
		return nil, err
	}
	wantImage := "ghcr.io/viktorsbaikers/boxset@sha256:" + wantImageSHA
	if app.Name != "boxset" {
		return nil, fmt.Errorf("name %q, want boxset", app.Name)
	}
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
	if claims["/media"] != "./media" {
		return nil, fmt.Errorf("/media claim %q, want the ./media quick-start bind", claims["/media"])
	}
	if !slices.Equal(app.Environment, wantComposeEnv) {
		return nil, fmt.Errorf("environment %q, want exactly %q (setup token ships empty)", app.Environment, wantComposeEnv)
	}
	if app.StopGrace != "40s" {
		return nil, fmt.Errorf("stop_grace_period %q, want 40s", app.StopGrace)
	}
	return app, nil
}

func composeDigest(t *testing.T) string {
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

func readComposeQuickstart(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(composeQuickstartPath)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func mutateCompose(t *testing.T, src, old, new string) []byte {
	t.Helper()
	if strings.Count(src, old) != 1 {
		t.Fatalf("mutation anchor %q occurs %d times, want 1", old, strings.Count(src, old))
	}
	return []byte(strings.Replace(src, old, new, 1))
}

func TestComposeQuickstartSchemaConsumer(t *testing.T) {
	data := readComposeQuickstart(t)
	digest := composeDigest(t)

	app, err := validateComposeQuickstart(data, digest)
	if err != nil {
		t.Fatalf("actual compose file refused: %v", err)
	}
	if app.Name != "boxset" || app.Platform != "linux/amd64" || len(app.Volumes) != 2 || len(app.Environment) != 5 {
		t.Fatalf("parsed name=%q platform=%q volumes=%d env=%d, want boxset/linux/amd64/2/5",
			app.Name, app.Platform, len(app.Volumes), len(app.Environment))
	}

	// Wrong subject: a digest that is not the stored linux/amd64 image
	// entry, a file pinned to some other digest, a floating tag, and
	// the arm64 image all refuse.
	if _, err := validateComposeQuickstart(data, strings.Repeat("0", 64)); err == nil {
		t.Fatal("zero image digest accepted")
	}
	wrongDigest := mutateCompose(t, string(data), digest, strings.Repeat("0", 64))
	if _, err := validateComposeQuickstart(wrongDigest, digest); err == nil {
		t.Fatal("compose file with wrong image digest accepted")
	}
	floating := mutateCompose(t, string(data), "@sha256:"+digest, ":latest")
	if _, err := validateComposeQuickstart(floating, digest); err == nil {
		t.Fatal("compose file with floating image tag accepted")
	}
	arm64 := findEntry(loadManifest(t), "image", "linux", "arm64", "")
	if arm64 == nil || arm64.SHA256 == nil {
		t.Fatal("assets.json has no linux/arm64 image entry")
	}
	if _, err := validateComposeQuickstart(data, *arm64.SHA256); err == nil {
		t.Fatal("arm64 image digest accepted for the amd64 quick start")
	}

	// Wrong schema and wrong-service shapes refuse in the strict
	// parse: an obsolete top-level version key, a document marker, an
	// unknown service key, a development build block and a healthcheck
	// override (the image carries the healthcheck) are not the
	// release quick start shape this consumer accepts.
	wrongVersion := mutateCompose(t, string(data), "\nname: boxset\n", "\nversion: \"3\"\nname: boxset\n")
	if _, err := parseComposeQuickstart(wrongVersion); err == nil {
		t.Fatal("wrong-version compose file accepted")
	}
	docMarker := mutateCompose(t, string(data), "\nname: boxset\n", "\n---\nname: boxset\n")
	if _, err := parseComposeQuickstart(docMarker); err == nil {
		t.Fatal("document-marker compose file accepted")
	}
	unknown := mutateCompose(t, string(data), "    pid: host", "    pid: host\n    privileged: true")
	if _, err := parseComposeQuickstart(unknown); err == nil {
		t.Fatal("unknown service key accepted")
	}
	devBuild := mutateCompose(t, string(data), "    image:", "    build:\n      context: .\n    image:")
	if _, err := parseComposeQuickstart(devBuild); err == nil {
		t.Fatal("development build block accepted in release quick start")
	}
	healthOverride := mutateCompose(t, string(data), "    stop_grace_period: 40s", "    stop_grace_period: 40s\n    healthcheck:\n      test: [\"CMD\", \"/boxset\", \"healthcheck\"]")
	if _, err := parseComposeQuickstart(healthOverride); err == nil {
		t.Fatal("healthcheck block accepted; the image carries the healthcheck")
	}
	if _, err := parseComposeQuickstart(data[:len(data)-16]); err == nil {
		t.Fatal("truncated compose file accepted")
	}
}

func TestComposeQuickstartEffectiveConfig(t *testing.T) {
	data := readComposeQuickstart(t)
	digest := composeDigest(t)
	src := string(data)
	if _, err := validateComposeQuickstart(data, digest); err != nil {
		t.Fatalf("actual compose file refused: %v", err)
	}

	refusals := map[string][]byte{
		"platform_arm64":       mutateCompose(t, src, "platform: linux/amd64", "platform: linux/arm64"),
		"platform_absent":      mutateCompose(t, src, "    platform: linux/amd64\n", ""),
		"restart_always":       mutateCompose(t, src, "restart: unless-stopped", "restart: always"),
		"pid_not_host":         mutateCompose(t, src, "    pid: host", "    pid: private"),
		"pid_absent":           mutateCompose(t, src, "    pid: host\n", ""),
		"grace_too_small":      mutateCompose(t, src, "stop_grace_period: 40s", "stop_grace_period: 10s"),
		"grace_absent":         mutateCompose(t, src, "    stop_grace_period: 40s\n", ""),
		"port_wrong":           mutateCompose(t, src, `"8484:8484"`, `"8485:8484"`),
		"media_wrong_mount":    mutateCompose(t, src, "./media:/media", "./media:/host/media"),
		"media_broad_source":   mutateCompose(t, src, "./media:/media", "/:/media"),
		"media_docker_socket":  mutateCompose(t, src, "./media:/media", "/var/run/docker.sock:/media"),
		"media_absolute_other": mutateCompose(t, src, "./media:/media", "/srv/media:/media"),
		"config_named_volume":  mutateCompose(t, src, "boxset_config:/config", "other_volume:/config"),
		"puid_wrong_default":   mutateCompose(t, src, "PUID=1000", "PUID=0"),
		"umask_wrong_default":  mutateCompose(t, src, "UMASK=022", "UMASK=077"),
		"token_seeded":         mutateCompose(t, src, "BOXSET_SETUP_TOKEN=", "BOXSET_SETUP_TOKEN=0123456789abcdef-seeded"),
		"project_name_wrong":   mutateCompose(t, src, "\nname: boxset\n", "\nname: other\n"),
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
		if _, err := validateComposeQuickstart(mutated, digest); err == nil {
			t.Fatalf("mutation %s accepted, want refusal", name)
		}
	}
}

// dockerComposeRunArgs mirrors the effective command this compose
// service builds: name, host pid namespace, stop timeout from
// stop_grace_period, then port, volume and environment flags in file
// order, then '--' and the image.
func dockerComposeRunArgs(app *composeQuickstart) ([]string, error) {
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

func TestComposeQuickstartRuntimeLifecycle(t *testing.T) {
	data := readComposeQuickstart(t)
	digest := composeDigest(t)
	app, err := validateComposeQuickstart(data, digest)
	if err != nil {
		t.Fatalf("actual compose file refused: %v", err)
	}

	// The exact effective run arguments the shipped compose service
	// builds, from independent literals plus the assets digest.
	want := []string{
		"--name=boxset", "--pid=host", "--stop-timeout=40",
		"-p", "8484:8484",
		"-v", "boxset_config:/config",
		"-v", "./media:/media",
		"-e", "PUID=1000", "-e", "PGID=1000", "-e", "UMASK=022",
		"-e", "TZ=Etc/UTC", "-e", "BOXSET_SETUP_TOKEN=",
		"--", "ghcr.io/viktorsbaikers/boxset@sha256:" + digest,
	}
	got, err := dockerComposeRunArgs(app)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("effective compose run args:\n got %q\nwant %q", got, want)
	}

	// Grace: stop_grace_period is exactly the forty-second contract.
	secs, err := strconv.Atoi(strings.TrimSuffix(app.StopGrace, "s"))
	if err != nil {
		t.Fatalf("stop grace %q: %v", app.StopGrace, err)
	}
	if secs != 40 {
		t.Fatalf("effective stop grace=%ds, want 40", secs)
	}

	// The image behind the digest carries the entrypoint and the
	// shell-free healthcheck compose surfaces; the file itself adds
	// no healthcheck block, no shell, no privileged mode, no build
	// and no docker socket.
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
	for _, banned := range []string{"healthcheck:", "CMD-SHELL", "/bin/sh", "privileged", "build:", "docker.sock"} {
		if strings.Contains(string(data), banned) {
			t.Fatalf("compose file contains forbidden token %q", banned)
		}
	}
}
