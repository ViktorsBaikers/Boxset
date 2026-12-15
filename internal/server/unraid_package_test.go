package server

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// unraid_package_test.go is the C06 consumer arm: it parses the actual
// deploy/unraid/boxset.xml with a strict encoding/xml decoder, binds its
// digest-pinned Repository to the linux/amd64 image entry in the same
// deploy/release/assets.json the publisher wrote, and checks the exact
// effective mapping DockerMan builds from a template (Helpers.php
// xmlToCommand: Config Type=Path becomes -v host:target:mode, Type=Port
// on bridge becomes -p host:target/mode, Type=Variable becomes
// -e NAME=value, Privileged=false adds no flag, and ExtraParams is
// inserted verbatim into docker create before '--' and the Repository).
// DockerMan has no template element for a healthcheck or a shell; the
// image carries the shell-free HEALTHCHECK, which the runtime cell pins
// against deploy/release/Dockerfile. No appliance or Docker run happens
// here; scripts/ops-unraid-proof.sh exercises the same command shape.

const unraidTemplatePath = "../../deploy/unraid/boxset.xml"

type unraidConfig struct {
	Name        string
	Target      string
	Default     string
	Mode        string
	Description string
	Type        string
	Display     string
	Required    string
	Mask        string
}

type unraidTemplate struct {
	Version     string
	Name        string
	Repository  string
	Registry    string
	Network     string
	Privileged  string
	Support     string
	Project     string
	Overview    string
	Category    string
	WebUI       string
	ExtraParams string
	Configs     []unraidConfig
}

var unraidScalars = map[string]bool{
	"Name": true, "Repository": true, "Registry": true, "Network": true,
	"Privileged": true, "Support": true, "Project": true, "Overview": true,
	"Category": true, "WebUI": true, "ExtraParams": true,
}

var unraidConfigAttrs = map[string]bool{
	"Name": true, "Target": true, "Default": true, "Mode": true,
	"Description": true, "Type": true, "Display": true, "Required": true, "Mask": true,
}

// parseUnraidTemplate is the strict consumer parse: encoding/xml in
// strict mode, exactly one Container root, only the DockerMan template
// elements and Config attributes the shipped template may carry, no
// duplicate scalar elements, and no child elements inside a scalar.
func parseUnraidTemplate(data []byte) (*unraidTemplate, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	tmpl := &unraidTemplate{}
	seen := map[string]bool{}
	var stack []string
	var scalar string
	var scalarText strings.Builder
	rootClosed := false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("xml: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name := t.Name.Local
			if t.Name.Space != "" {
				return nil, fmt.Errorf("namespaced element %q", name)
			}
			if rootClosed {
				return nil, fmt.Errorf("element %q after root close", name)
			}
			switch {
			case len(stack) == 0:
				if name != "Container" {
					return nil, fmt.Errorf("root element %q, want Container", name)
				}
				for _, a := range t.Attr {
					if a.Name.Local != "version" {
						return nil, fmt.Errorf("Container attribute %q not allowed", a.Name.Local)
					}
					tmpl.Version = a.Value
				}
				if tmpl.Version == "" {
					return nil, fmt.Errorf("Container version missing")
				}
			case len(stack) == 1 && name == "Config":
				cfg := unraidConfig{}
				for _, a := range t.Attr {
					if !unraidConfigAttrs[a.Name.Local] {
						return nil, fmt.Errorf("Config attribute %q not allowed", a.Name.Local)
					}
					switch a.Name.Local {
					case "Name":
						cfg.Name = a.Value
					case "Target":
						cfg.Target = a.Value
					case "Default":
						cfg.Default = a.Value
					case "Mode":
						cfg.Mode = a.Value
					case "Description":
						cfg.Description = a.Value
					case "Type":
						cfg.Type = a.Value
					case "Display":
						cfg.Display = a.Value
					case "Required":
						cfg.Required = a.Value
					case "Mask":
						cfg.Mask = a.Value
					}
				}
				tmpl.Configs = append(tmpl.Configs, cfg)
			case len(stack) == 1 && unraidScalars[name]:
				if seen[name] {
					return nil, fmt.Errorf("duplicate element %q", name)
				}
				seen[name] = true
				if len(t.Attr) != 0 {
					return nil, fmt.Errorf("element %q carries attributes", name)
				}
				scalar = name
				scalarText.Reset()
			default:
				return nil, fmt.Errorf("element %q not allowed here", name)
			}
			stack = append(stack, name)
		case xml.EndElement:
			if len(stack) == 0 || stack[len(stack)-1] != t.Name.Local {
				return nil, fmt.Errorf("mismatched end element %q", t.Name.Local)
			}
			stack = stack[:len(stack)-1]
			if len(stack) == 0 {
				rootClosed = true
			}
			if scalar != "" && len(stack) == 1 {
				text := strings.TrimSpace(scalarText.String())
				switch scalar {
				case "Name":
					tmpl.Name = text
				case "Repository":
					tmpl.Repository = text
				case "Registry":
					tmpl.Registry = text
				case "Network":
					tmpl.Network = text
				case "Privileged":
					tmpl.Privileged = text
				case "Support":
					tmpl.Support = text
				case "Project":
					tmpl.Project = text
				case "Overview":
					tmpl.Overview = text
				case "Category":
					tmpl.Category = text
				case "WebUI":
					tmpl.WebUI = text
				case "ExtraParams":
					tmpl.ExtraParams = text
				}
				scalar = ""
			}
		case xml.CharData:
			if scalar != "" && len(stack) == 2 {
				scalarText.Write([]byte(t))
			} else if strings.TrimSpace(string(t)) != "" && len(stack) <= 1 {
				return nil, fmt.Errorf("text outside scalar element")
			}
		}
	}
	if !rootClosed || len(stack) != 0 {
		return nil, fmt.Errorf("unterminated Container root")
	}
	return tmpl, nil
}

type unraidWantConfig struct {
	def, mode, req, mask string
}

// wantUnraidConfigs is the exact effective mapping: one Port, two Path
// mounts rooted under the Unraid /mnt/user share tree, and the five
// identity/timezone/token variables with their shipped defaults.
var wantUnraidConfigs = map[string]unraidWantConfig{
	"Port\x008484":                   {"8484", "tcp", "true", "false"},
	"Path\x00/config":                {"/mnt/user/appdata/boxset", "rw", "true", "false"},
	"Path\x00/media":                 {"/mnt/user/media", "rw", "true", "false"},
	"Variable\x00PUID":               {"1000", "", "true", "false"},
	"Variable\x00PGID":               {"1000", "", "true", "false"},
	"Variable\x00UMASK":              {"022", "", "true", "false"},
	"Variable\x00TZ":                 {"Etc/UTC", "", "true", "false"},
	"Variable\x00BOXSET_SETUP_TOKEN": {"", "", "false", "true"},
}

var wantUnraidExtraParams = []string{"--pid=host", "--stop-timeout=40"}

// validateUnraidTemplate parses data and refuses any template whose
// effective docker create command differs from the exact image, mount,
// environment, identity and grace contract.
func validateUnraidTemplate(data []byte, wantImageSHA string) (*unraidTemplate, error) {
	if strings.Contains(string(data), "docker.sock") {
		return nil, fmt.Errorf("template references the host docker socket")
	}
	tmpl, err := parseUnraidTemplate(data)
	if err != nil {
		return nil, err
	}
	if tmpl.Version != "2" {
		return nil, fmt.Errorf("Container version %q, want 2", tmpl.Version)
	}
	if tmpl.Name != "boxset" {
		return nil, fmt.Errorf("Name %q, want boxset", tmpl.Name)
	}
	wantRepo := "ghcr.io/viktorsbaikers/boxset@sha256:" + wantImageSHA
	if tmpl.Repository != wantRepo {
		return nil, fmt.Errorf("Repository %q, want digest-pinned %q", tmpl.Repository, wantRepo)
	}
	if tmpl.Registry != "https://ghcr.io/viktorsbaikers/boxset" {
		return nil, fmt.Errorf("Registry %q, want the ghcr.io package page", tmpl.Registry)
	}
	if tmpl.Network != "bridge" {
		return nil, fmt.Errorf("Network %q, want bridge", tmpl.Network)
	}
	if tmpl.Privileged != "false" {
		return nil, fmt.Errorf("Privileged %q, want false", tmpl.Privileged)
	}
	if tmpl.Support == "" || tmpl.Project == "" || tmpl.Overview == "" || tmpl.Category == "" {
		return nil, fmt.Errorf("Support/Project/Overview/Category must be present")
	}
	if !strings.Contains(tmpl.WebUI, "[PORT:8484]") {
		return nil, fmt.Errorf("WebUI %q does not map port 8484", tmpl.WebUI)
	}
	if got := strings.Fields(tmpl.ExtraParams); !slices.Equal(got, wantUnraidExtraParams) {
		return nil, fmt.Errorf("ExtraParams %q, want exactly %q", tmpl.ExtraParams, strings.Join(wantUnraidExtraParams, " "))
	}
	if len(tmpl.Configs) != len(wantUnraidConfigs) {
		return nil, fmt.Errorf("Config count %d, want %d", len(tmpl.Configs), len(wantUnraidConfigs))
	}
	for _, cfg := range tmpl.Configs {
		key := cfg.Type + "\x00" + cfg.Target
		want, ok := wantUnraidConfigs[key]
		if !ok {
			return nil, fmt.Errorf("unexpected Config Type=%q Target=%q", cfg.Type, cfg.Target)
		}
		if cfg.Default != want.def || cfg.Mode != want.mode || cfg.Required != want.req || cfg.Mask != want.mask {
			return nil, fmt.Errorf("Config %s: Default=%q Mode=%q Required=%q Mask=%q, want %q/%q/%q/%q",
				cfg.Target, cfg.Default, cfg.Mode, cfg.Required, cfg.Mask, want.def, want.mode, want.req, want.mask)
		}
		if cfg.Display != "always" || cfg.Name == "" || cfg.Description == "" {
			return nil, fmt.Errorf("Config %s: Display/Name/Description incomplete", cfg.Target)
		}
		if cfg.Type == "Path" && !strings.HasPrefix(cfg.Default, "/mnt/user/") {
			return nil, fmt.Errorf("Config %s: host path %q outside the /mnt/user share tree", cfg.Target, cfg.Default)
		}
	}
	return tmpl, nil
}

func unraidDigest(t *testing.T) string {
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

func readUnraidTemplate(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(unraidTemplatePath)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func mutateUnraid(t *testing.T, src, old, new string) []byte {
	t.Helper()
	if strings.Count(src, old) != 1 {
		t.Fatalf("mutation anchor %q occurs %d times, want 1", old, strings.Count(src, old))
	}
	return []byte(strings.Replace(src, old, new, 1))
}

func TestUnraidSchemaConsumer(t *testing.T) {
	data := readUnraidTemplate(t)
	digest := unraidDigest(t)

	tmpl, err := validateUnraidTemplate(data, digest)
	if err != nil {
		t.Fatalf("actual template refused: %v", err)
	}
	if tmpl.Version != "2" || len(tmpl.Configs) != 8 {
		t.Fatalf("parsed version=%q configs=%d, want 2/8", tmpl.Version, len(tmpl.Configs))
	}

	// Wrong subject: a digest that is not the stored linux/amd64 image
	// entry, and a template pinned to some other digest, both refuse.
	if _, err := validateUnraidTemplate(data, strings.Repeat("0", 64)); err == nil {
		t.Fatal("zero image digest accepted")
	}
	wrongDigest := mutateUnraid(t, string(data), digest, strings.Repeat("0", 64))
	if _, err := validateUnraidTemplate(wrongDigest, digest); err == nil {
		t.Fatal("template with wrong image digest accepted")
	}
	arm64 := findEntry(loadManifest(t), "image", "linux", "arm64", "")
	if arm64 == nil || arm64.SHA256 == nil {
		t.Fatal("assets.json has no linux/arm64 image entry")
	}
	if _, err := validateUnraidTemplate(data, *arm64.SHA256); err == nil {
		t.Fatal("arm64 image digest accepted for the amd64 Unraid template")
	}

	// Unknown elements/attributes and malformed XML refuse in the
	// strict parse, before any mapping is trusted.
	unknown := mutateUnraid(t, string(data), "</Container>", "<Bogus>x</Bogus>\n</Container>")
	if _, err := parseUnraidTemplate(unknown); err == nil {
		t.Fatal("unknown template element accepted")
	}
	if _, err := parseUnraidTemplate(data[:len(data)-16]); err == nil {
		t.Fatal("truncated template accepted")
	}
}

func TestUnraidEffectiveConfig(t *testing.T) {
	data := readUnraidTemplate(t)
	digest := unraidDigest(t)
	src := string(data)
	if _, err := validateUnraidTemplate(data, digest); err != nil {
		t.Fatalf("actual template refused: %v", err)
	}

	refusals := map[string][]byte{
		"privileged":          mutateUnraid(t, src, "<Privileged>false</Privileged>", "<Privileged>true</Privileged>"),
		"host_network":        mutateUnraid(t, src, "<Network>bridge</Network>", "<Network>host</Network>"),
		"grace_too_small":     mutateUnraid(t, src, "--stop-timeout=40", "--stop-timeout=10"),
		"grace_absent":        mutateUnraid(t, src, " --stop-timeout=40", ""),
		"pid_not_host":        mutateUnraid(t, src, "--pid=host", "--pid=private"),
		"media_wrong_mount":   mutateUnraid(t, src, `Target="/media"`, `Target="/host/media"`),
		"config_broad_host":   mutateUnraid(t, src, `Default="/mnt/user/appdata/boxset"`, `Default="/"`),
		"puid_wrong_default":  mutateUnraid(t, src, `Name="User ID" Target="PUID" Default="1000"`, `Name="User ID" Target="PUID" Default="0"`),
		"umask_wrong_default": mutateUnraid(t, src, `Target="UMASK" Default="022"`, `Target="UMASK" Default="077"`),
		"token_seeded":        mutateUnraid(t, src, `Target="BOXSET_SETUP_TOKEN" Default=""`, `Target="BOXSET_SETUP_TOKEN" Default="0123456789abcdef-seeded"`),
		"token_unmasked":      mutateUnraid(t, src, `Mask="true"/>`, `Mask="false"/>`),
		"docker_socket":       mutateUnraid(t, src, `Target="/media"`, `Target="/var/run/docker.sock"`),
	}
	// TZ removal drops a required variable outright.
	var kept []string
	for _, line := range strings.Split(src, "\n") {
		if !strings.Contains(line, `Target="TZ"`) {
			kept = append(kept, line)
		}
	}
	refusals["tz_absent"] = []byte(strings.Join(kept, "\n"))

	for name, mutated := range refusals {
		if _, err := validateUnraidTemplate(mutated, digest); err == nil {
			t.Fatalf("mutation %s accepted, want refusal", name)
		}
	}
}

// dockerCreateArgs mirrors the DockerMan xmlToCommand derivation:
// name, network, port/volume/variable flags in template order, then
// ExtraParams verbatim, then '--' and the Repository. Privileged=false
// contributes no flag.
func dockerCreateArgs(tmpl *unraidTemplate) []string {
	args := []string{"--name=" + tmpl.Name}
	if strings.EqualFold(tmpl.Privileged, "true") {
		args = append(args, "--privileged=true")
	}
	args = append(args, "--net="+tmpl.Network)
	for _, cfg := range tmpl.Configs {
		switch cfg.Type {
		case "Port":
			args = append(args, "-p", cfg.Default+":"+cfg.Target+"/"+cfg.Mode)
		case "Path":
			args = append(args, "-v", cfg.Default+":"+cfg.Target+":"+cfg.Mode)
		case "Variable":
			args = append(args, "-e", cfg.Target+"="+cfg.Default)
		}
	}
	args = append(args, strings.Fields(tmpl.ExtraParams)...)
	return append(args, "--", tmpl.Repository)
}

func TestUnraidRuntimeLifecycle(t *testing.T) {
	data := readUnraidTemplate(t)
	digest := unraidDigest(t)
	tmpl, err := validateUnraidTemplate(data, digest)
	if err != nil {
		t.Fatalf("actual template refused: %v", err)
	}

	// The exact command DockerMan would run for the shipped template,
	// built here from independent literals plus the assets digest.
	want := []string{
		"--name=boxset", "--net=bridge",
		"-p", "8484:8484/tcp",
		"-v", "/mnt/user/appdata/boxset:/config:rw",
		"-v", "/mnt/user/media:/media:rw",
		"-e", "PUID=1000", "-e", "PGID=1000", "-e", "UMASK=022",
		"-e", "TZ=Etc/UTC", "-e", "BOXSET_SETUP_TOKEN=",
		"--pid=host", "--stop-timeout=40",
		"--", "ghcr.io/viktorsbaikers/boxset@sha256:" + digest,
	}
	if got := dockerCreateArgs(tmpl); !slices.Equal(got, want) {
		t.Fatalf("effective docker create args:\n got %q\nwant %q", got, want)
	}

	// Grace: the derived stop timeout is exactly the forty-second
	// contract (at least forty against the thirty-second drain).
	graceSecs := 0
	for _, a := range dockerCreateArgs(tmpl) {
		if strings.HasPrefix(a, "--stop-timeout=") {
			n, err := strconv.Atoi(strings.TrimPrefix(a, "--stop-timeout="))
			if err != nil {
				t.Fatalf("stop timeout %q: %v", a, err)
			}
			graceSecs = n
		}
	}
	if graceSecs != 40 {
		t.Fatalf("effective stop timeout=%ds, want 40", graceSecs)
	}

	// The image behind the digest carries the entrypoint and the
	// shell-free healthcheck; the template adds neither a shell (there
	// is no PostArgs element at all) nor any post-repository argument.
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
	for _, banned := range []string{"CMD-SHELL", "/bin/sh", "--privileged", "docker.sock", "PostArgs"} {
		if strings.Contains(string(data), banned) {
			t.Fatalf("template contains forbidden token %q", banned)
		}
	}
}
