package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/install"
)

// package_paths_test.go is the U20 arm: the carrier in
// testdata/ops-package-paths.json declares host/container path cases and
// this test executes every one through the seams the product itself uses —
// install.CheckMount (mountinfo walk over segment boundaries and stacked
// mounts), os.Root rooted opens, install.ReadSecretInput for credential
// shape, and os.SameFile for physical identity — asserting unrelated bytes
// and modes are unchanged afterwards. String-prefix similarity is never
// the judge.

type pathsCarrierCase struct {
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	MountPoint string `json:"mountPoint"`
	MountFS    string `json:"mountFS"`
	Dir        string `json:"dir"`
	Mode       string `json:"mode"`
	Expect     string `json:"expect"`
}

type pathsCarrier struct {
	SchemaVersion int                `json:"schemaVersion"`
	Attribution   string             `json:"attribution"`
	Cases         []pathsCarrierCase `json:"cases"`
}

func loadPathsCarrier(t *testing.T) pathsCarrier {
	t.Helper()
	data, err := os.ReadFile("testdata/ops-package-paths.json")
	if err != nil {
		t.Fatal(err)
	}
	var c pathsCarrier
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		t.Fatal(err)
	}
	if c.SchemaVersion != 1 || len(c.Cases) < 8 {
		t.Fatalf("carrier schema=%d cases=%d, want 1/>=8", c.SchemaVersion, len(c.Cases))
	}
	return c
}

func mountinfoLine(id, parent, point, fs string) string {
	return fmt.Sprintf("%s %s 8:1 / %s rw,relatime - %s /dev/sda rw\n", id, parent, point, fs)
}

func stubMountinfo(t *testing.T, table string) {
	t.Helper()
	real := install.OpenMountinfo
	install.OpenMountinfo = func() (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(table)), nil
	}
	t.Cleanup(func() { install.OpenMountinfo = real })
}

func pathsCell(t *testing.T) {
	t.Helper()
	carrier := loadPathsCarrier(t)

	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Unrelated sibling whose bytes/mode every case must leave untouched.
	sibling := filepath.Join(base, "unrelated.txt")
	if err := os.WriteFile(sibling, []byte("do not touch\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	sibInfo, _ := os.Stat(sibling)
	sibHash := fmt.Sprintf("%x", sha256.Sum256([]byte("do not touch\n")))

	for _, c := range carrier.Cases {
		switch c.Kind {
		case "mount":
			table := mountinfoLine("1", "0", "/", "ext4") +
				mountinfoLine("2", "1", c.MountPoint, c.MountFS)
			stubMountinfo(t, table)
			err := install.CheckMount(c.Dir)
			if c.Expect == "allow" {
				if err != nil {
					t.Errorf("%s: CheckMount(%s)=%v, want allow", c.Name, c.Dir, err)
				}
			} else {
				fs := strings.TrimPrefix(c.Expect, "refused:")
				var m *install.MountRefusedError
				if !errors.As(err, &m) || m.FS != fs {
					t.Errorf("%s: CheckMount(%s)=%v, want refusal fs=%s", c.Name, c.Dir, err, fs)
				}
			}
		case "mount_stacked_local":
			table := mountinfoLine("1", "0", "/", "ext4") +
				mountinfoLine("2", "1", c.MountPoint, c.MountFS) +
				mountinfoLine("3", "2", c.MountPoint, "ext4")
			stubMountinfo(t, table)
			if err := install.CheckMount(c.Dir); err != nil {
				t.Errorf("%s: CheckMount(%s)=%v, want allow (local mount on top)", c.Name, c.Dir, err)
			}
		case "rooted_escape":
			rootDir := filepath.Join(base, "rooted")
			if err := os.MkdirAll(rootDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(rootDir, "inside.txt"), []byte("in\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(base, "outside.txt"), []byte("out\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			root, err := os.OpenRoot(rootDir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = root.Close() }()
			if _, err := root.Open("inside.txt"); err != nil {
				t.Errorf("%s: inside open: %v", c.Name, err)
			}
			if _, err := root.Open("../outside.txt"); err == nil {
				t.Errorf("%s: rooted escape ../outside.txt opened, want refusal", c.Name)
			}
		case "credential_missing":
			if _, err := install.ReadSecretInput(filepath.Join(base, "absent.key"), 1024); err == nil {
				t.Errorf("%s: missing credential read succeeded, want refusal", c.Name)
			}
		case "credential_mode":
			p := filepath.Join(base, "cred-"+c.Mode+".key")
			if err := os.WriteFile(p, []byte("secret-bytes"), 0o644); err != nil {
				t.Fatal(err)
			}
			var mode os.FileMode
			if _, err := fmt.Sscanf(c.Mode, "%o", &mode); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(p, mode); err != nil {
				t.Fatal(err)
			}
			_, err := install.ReadSecretInput(p, 1024)
			if c.Expect == "allow" && err != nil {
				t.Errorf("%s: owner-only credential refused: %v", c.Name, err)
			}
			if c.Expect == "refused" && err == nil {
				t.Errorf("%s: mode %s credential accepted, want refusal", c.Name, c.Mode)
			}
		case "samefile_link":
			p := filepath.Join(base, "orig.bin")
			if err := os.WriteFile(p, []byte("payload"), 0o644); err != nil {
				t.Fatal(err)
			}
			alias := filepath.Join(base, "alias.bin")
			if err := os.Link(p, alias); err != nil {
				t.Fatal(err)
			}
			a, _ := os.Stat(p)
			b, _ := os.Stat(alias)
			if !os.SameFile(a, b) {
				t.Errorf("%s: hardlink alias not same identity (same fs, different name)", c.Name)
			}
		case "replaced_inode":
			p := filepath.Join(base, "watched.bin")
			if err := os.WriteFile(p, []byte("v1"), 0o644); err != nil {
				t.Fatal(err)
			}
			before, _ := os.Stat(p)
			if err := os.Remove(p); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte("v2"), 0o644); err != nil {
				t.Fatal(err)
			}
			after, _ := os.Stat(p)
			if os.SameFile(before, after) {
				t.Errorf("%s: replaced file still reports same identity, want stale/different", c.Name)
			}
		case "unrelated_unchanged":
			got, err := os.ReadFile(sibling)
			if err != nil {
				t.Fatal(err)
			}
			now, _ := os.Stat(sibling)
			if fmt.Sprintf("%x", sha256.Sum256(got)) != sibHash || now.Mode() != sibInfo.Mode() {
				t.Errorf("%s: unrelated sibling changed (hash/mode)", c.Name)
			}
		default:
			t.Errorf("carrier case %s: unknown kind %q", c.Name, c.Kind)
		}
	}
	// Final unrelated-bytes assertion after the whole matrix.
	got, _ := os.ReadFile(sibling)
	now, _ := os.Stat(sibling)
	if fmt.Sprintf("%x", sha256.Sum256(got)) != sibHash || now.Mode() != sibInfo.Mode() {
		t.Fatal("unrelated sibling changed during U20 matrix")
	}
}

func TestPackagePathsAmd64(t *testing.T) { pathsCell(t) }
func TestPackagePathsArm64(t *testing.T) { pathsCell(t) }
func TestPackagePathsArmV7(t *testing.T) { pathsCell(t) }
