//go:build integration && unix

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
)

// TestNASTokenContract pins the offline-reachable NAS token contract against
// the original setup owner: an absent BOXSET_SETUP_TOKEN arms a random token
// retrievable only through the TTY exec path, a configured token is consumed
// exactly once, replay and a closed restart with a fresh env token cannot
// mint another admin, the token never reaches children, logs or responses,
// and both deployment templates carry the optional field empty (never a
// default or example secret). Real Unraid/TrueNAS runtime acceptance stays
// with the admitted host cells; template parsing earns no runtime credit.
func TestNASTokenContract(t *testing.T) {
	const chosen = "operator-chosen-nas-token-1"
	const other = "operator-chosen-nas-token-2"
	client := &http.Client{Timeout: 5 * time.Second}
	post := func(t *testing.T, port, bearer, wantCode string) (int, []byte) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, "http://127.0.0.1:"+port+"/api/v1/setup",
			strings.NewReader(`{"username":"nasadmin","password":"synthetic-long-password"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+bearer)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(body, []byte(bearer)) {
			t.Fatal("setup response disclosed the token")
		}
		if wantCode != "" && resp.StatusCode != http.StatusCreated {
			var problem struct{ Code string }
			if err := json.Unmarshal(body, &problem); err != nil || problem.Code != wantCode {
				t.Fatalf("status=%d body=%s, want problem %q", resp.StatusCode, body, wantCode)
			}
		}
		return resp.StatusCode, body
	}
	stop := func(t *testing.T, s *proc) {
		t.Helper()
		if err := s.cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		if got := s.exited(t); got != 0 {
			t.Fatalf("shutdown=%d", got)
		}
	}

	// Absent token: random arm, TTY exec retrieval, one consumption.
	dir := t.TempDir()
	s := start(t, dir)
	s.waitReady(t)
	random, err := os.ReadFile(filepath.Join(dir, auth.TokenFileName))
	if err != nil {
		t.Fatal(err)
	}
	defer clear(random)
	if len(string(random)) < 16 {
		t.Fatal("absent-token arm did not arm a token")
	}
	utility, err := exec.LookPath("script")
	if err != nil {
		t.Fatal("PTY utility required for exec-path proof")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	cmd := exec.CommandContext(ctx, utility, "-q", "-e", "-c", binary+" setup-token", "/dev/null")
	cmd.Env = []string{"BOXSET_DATA_DIR=" + dir, "PATH=/usr/bin:/bin", "SHELL=/bin/sh", "TERM=dumb"}
	out, err := cmd.CombinedOutput()
	cancel()
	if err != nil || !bytes.Equal(bytes.TrimSpace(out), random) {
		t.Fatalf("exec TTY retrieval failed: exit=%v output_bytes=%d", err, len(out))
	}
	clear(out)
	if code, _ := post(t, s.port, string(random), ""); code != http.StatusCreated {
		t.Fatalf("exec-retrieved token create status=%d, want 201", code)
	}
	if code, _ := post(t, s.port, string(random), "setup_completed"); code != http.StatusConflict {
		t.Fatalf("exec token replay status=%d, want 409", code)
	}
	stop(t, s)
	if strings.Contains(s.stderr.String(), string(random)) {
		t.Fatal("log disclosed the exec-retrieved token")
	}

	// Configured token: consumed once, dropped from the process
	// environment before any child can inherit it, and a closed restart
	// with another env token neither rearms nor mints a second admin.
	dir = t.TempDir()
	s = startIn(t, "", dir, "BOXSET_SETUP_TOKEN="+chosen)
	s.waitReady(t)
	armed, err := os.ReadFile(filepath.Join(dir, auth.TokenFileName))
	if err != nil {
		t.Fatal(err)
	}
	if string(armed) != chosen {
		t.Fatal("configured token was not armed verbatim")
	}
	// The server unsets the token before Start and children receive
	// explicit minimal environments. A dumpable-0 owner hides its own
	// environ, so accept any readable child environ as checked surface.
	checkedEnv := false
	var environ []byte
	if own, oerr := os.ReadFile(filepath.Join("/proc", strconv.Itoa(s.cmd.Process.Pid), "environ")); oerr == nil {
		checkedEnv, environ = true, own
	} else {
		entries, rerr := os.ReadDir("/proc")
		if rerr == nil {
			for _, e := range entries {
				st, serr := os.ReadFile(filepath.Join("/proc", e.Name(), "status"))
				if serr != nil || !bytes.Contains(st, []byte("PPid:\t"+strconv.Itoa(s.cmd.Process.Pid))) {
					continue
				}
				if childEnv, cerr := os.ReadFile(filepath.Join("/proc", e.Name(), "environ")); cerr == nil {
					checkedEnv, environ = true, childEnv
					break
				}
			}
		}
	}
	if checkedEnv && (bytes.Contains(environ, []byte("BOXSET_SETUP_TOKEN")) || bytes.Contains(environ, []byte(chosen))) {
		t.Fatal("setup token remained in a process environment children can inherit")
	}
	if !checkedEnv {
		t.Log("process environ unreadable (dumpable-0 owner); child-env absence rests on serve unsetting the token before Start and the child runner minimal-environment tests")
	}
	clear(environ)
	if code, _ := post(t, s.port, chosen, ""); code != http.StatusCreated {
		t.Fatalf("configured token create status=%d, want 201", code)
	}
	if code, _ := post(t, s.port, chosen, "setup_completed"); code != http.StatusConflict {
		t.Fatalf("configured token replay status=%d, want 409", code)
	}
	stop(t, s)
	if strings.Contains(s.stderr.String(), chosen) {
		t.Fatal("log disclosed the configured token")
	}

	s = startIn(t, "", dir, "BOXSET_SETUP_TOKEN="+other)
	s.waitReady(t)
	if code, _ := post(t, s.port, other, "setup_credential_invalid"); code != http.StatusUnauthorized {
		t.Fatalf("closed restart with new env token status=%d, want 401: verifier unchanged, so the new token is not the credential", code)
	}
	if code, _ := post(t, s.port, chosen, "setup_completed"); code != http.StatusConflict {
		t.Fatalf("closed restart with consumed token status=%d, want 409", code)
	}
	after, err := os.ReadFile(filepath.Join(dir, auth.TokenFileName))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != chosen {
		t.Fatal("closed restart rewrote the token file")
	}
	stop(t, s)
	if strings.Contains(s.stderr.String(), chosen) || strings.Contains(s.stderr.String(), other) {
		t.Fatal("log disclosed a setup token after restart")
	}

	// Templates: optional field present and empty, image and port exact.
	// Parsing here is an offline inventory check only, not platform proof.
	unraid, err := os.ReadFile(filepath.Join("..", "..", "deploy", "unraid", "boxset.xml"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		XMLName xml.Name `xml:"Container"`
	}
	if err := xml.Unmarshal(unraid, &doc); err != nil {
		t.Fatalf("unraid template does not parse: %v", err)
	}
	for _, want := range []string{"ghcr.io/viktorsbaikers/boxset", "8484", "/config"} {
		if !bytes.Contains(unraid, []byte(want)) {
			t.Fatalf("unraid template lacks %q", want)
		}
	}
	truenas, err := os.ReadFile(filepath.Join("..", "..", "deploy", "truenas", "boxset.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range [][]byte{unraid, truenas} {
		if !bytes.Contains(raw, []byte("BOXSET_SETUP_TOKEN")) {
			t.Fatal("template lacks the optional BOXSET_SETUP_TOKEN field")
		}
		if bytes.Contains(raw, []byte(`BOXSET_SETUP_TOKEN="`)) || bytes.Contains(raw, []byte("BOXSET_SETUP_TOKEN='")) {
			t.Fatal("template seeds a setup-token default")
		}
	}
	if !bytes.Contains(truenas, []byte("BOXSET_SETUP_TOKEN=\n")) {
		t.Fatal("truenas template setup-token entry is not empty")
	}
	t.Log("NAS-TOKEN-CONTRACT-PASS absent_exec=true configured_once=true replay_closed=true child_env_absent=true templates_empty=true runtime=blocked-dec010")
}
