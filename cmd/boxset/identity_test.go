package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/child"
	"github.com/ViktorsBaikers/Boxset/internal/media"
)

// TestIdentityContract is the 22-case census (8 identity + 14 command-scope)
// for the packaged-image identity drop. Non-parallel: it swaps the identity
// seams and process env. The drop runs only inside serve(), before
// child.PrepareManagedOwner; every other command is unchanged under valid
// and invalid PUID/PGID/UMASK.
func TestIdentityContract(t *testing.T) {
	if os.Getenv("BOXSET_INJECT_SKIP") == "1" {
		t.Run("injected-skip", func(t *testing.T) {
			t.Skip("injected skipped case")
		})
		println("OPS-IDENTITY-SKIP-REFUSED")
		t.Fatal("injected skipped case refused")
	}
	cases := []struct {
		name string
		run  func(t *testing.T)
	}{
		{"defaults_when_unset", idDefaults},
		{"explicit_valid", idExplicitValid},
		{"puid_nondigit_refused", idPUIDNondigit},
		{"puid_negative_refused", idPUIDNegative},
		{"pgid_range_refused", idPGIDRange},
		{"umask_nonoctal_refused", idUMaskNonoctal},
		{"umask_shape_refused", idUMaskShape},
		{"nonroot_mismatch_refused_no_apply", idNonrootMismatch},
		{"serve_invalid_refuses_before_store", cmdServeInvalid},
		{"child_enter_unchanged", cmdChildEnter},
		{"version_unchanged", cmdVersion},
		{"artwork_worker_unchanged", cmdArtworkWorker},
		{"setup_token_unchanged", cmdSetupToken},
		{"healthcheck_unchanged", cmdHealthcheck},
		{"api_key_unchanged", cmdAPIKey},
		{"restore_unchanged", cmdRestore},
		{"key_import_unchanged", cmdKeyImport},
		{"secret_reenter_unchanged", cmdSecretReenter},
		{"openapi_unchanged", cmdOpenAPI},
		{"calendar_token_unchanged", cmdCalendarToken},
		{"backup_create_unchanged", cmdBackupCreate},
		{"rehearse_unchanged", cmdRehearse},
	}
	if len(cases) != 22 {
		t.Fatalf("declared %d identity cases, want 22", len(cases))
	}
	for _, c := range cases {
		t.Run(c.name, c.run)
	}
}

// stubIdentity swaps the euid/egid/apply seams and records applied configs.
func stubIdentity(t *testing.T, euid, egid int) *[]identityConfig {
	t.Helper()
	var applied []identityConfig
	oldE, oldG, oldApply := identityEUID, identityEGID, applyIdentity
	identityEUID = func() int { return euid }
	identityEGID = func() int { return egid }
	applyIdentity = func(cfg identityConfig) error {
		applied = append(applied, cfg)
		return nil
	}
	t.Cleanup(func() { identityEUID, identityEGID, applyIdentity = oldE, oldG, oldApply })
	return &applied
}

func setIdentityEnv(t *testing.T, puid, pgid, umask string) {
	t.Helper()
	t.Setenv("PUID", puid)
	t.Setenv("PGID", pgid)
	t.Setenv("UMASK", umask)
}

func idDefaults(t *testing.T) {
	applied := stubIdentity(t, 0, 0)
	setIdentityEnv(t, "", "", "")
	if err := dropIdentity(); err != nil {
		t.Fatal(err)
	}
	if len(*applied) != 1 || (*applied)[0].PUID != 1000 || (*applied)[0].PGID != 1000 || (*applied)[0].UMask != 0o022 {
		t.Fatalf("applied=%+v, want one 1000/1000/022", *applied)
	}
}

func idExplicitValid(t *testing.T) {
	applied := stubIdentity(t, 0, 0)
	setIdentityEnv(t, "1001", "1002", "027")
	if err := dropIdentity(); err != nil {
		t.Fatal(err)
	}
	if len(*applied) != 1 || (*applied)[0].PUID != 1001 || (*applied)[0].PGID != 1002 || (*applied)[0].UMask != 0o027 {
		t.Fatalf("applied=%+v, want one 1001/1002/027", *applied)
	}
}

func refuseNoApply(t *testing.T, puid, pgid, umask string) {
	t.Helper()
	applied := stubIdentity(t, 0, 0)
	setIdentityEnv(t, puid, pgid, umask)
	if err := dropIdentity(); err == nil {
		t.Fatalf("PUID=%q PGID=%q UMASK=%q accepted, want refusal", puid, pgid, umask)
	}
	if len(*applied) != 0 {
		t.Fatalf("applied=%+v on refusal, want no side effect", *applied)
	}
}

func idPUIDNondigit(t *testing.T)  { refuseNoApply(t, "10x0", "", "") }
func idPUIDNegative(t *testing.T)  { refuseNoApply(t, "-1", "", "") }
func idPGIDRange(t *testing.T)     { refuseNoApply(t, "", "65535", "") }
func idUMaskNonoctal(t *testing.T) { refuseNoApply(t, "", "", "088") }
func idUMaskShape(t *testing.T)    { refuseNoApply(t, "", "", "0022") }

func idNonrootMismatch(t *testing.T) {
	applied := stubIdentity(t, 1000, 1000)
	setIdentityEnv(t, "1001", "1000", "")
	if err := dropIdentity(); err == nil {
		t.Fatal("nonroot mismatch accepted, want refusal")
	}
	if len(*applied) != 0 {
		t.Fatalf("applied=%+v on mismatch, want no side effect", *applied)
	}
}

// cmdServeInvalid drives the real serve() preflight: invalid identity env in
// a temp data dir refuses with identity_invalid before managed-owner prep
// (no child_owner_unavailable) and before any data directory is created.
func cmdServeInvalid(t *testing.T) {
	setIdentityEnv(t, "notanumber", "", "")
	t.Setenv(child.Name, "")
	dir := filepath.Join(t.TempDir(), "data")
	t.Setenv("BOXSET_DATA_DIR", dir)
	var errBuf bytes.Buffer
	if code := serve(&errBuf); code != exitUsage {
		t.Fatalf("serve code=%d stderr=%q, want %d", code, errBuf.String(), exitUsage)
	}
	if !strings.Contains(errBuf.String(), "identity_invalid") {
		t.Fatalf("stderr=%q, want identity_invalid", errBuf.String())
	}
	if strings.Contains(errBuf.String(), "child_owner_unavailable") {
		t.Fatalf("stderr=%q: managed owner ran before identity refusal", errBuf.String())
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("serve created data dir %s on identity refusal (stat err=%v)", dir, err)
	}
}

// unchanged drives run() under invalid identity env and asserts the command
// behaves exactly as it would without the identity machinery: its own
// usage/refusal (or success for version/openapi), never identity_invalid.
func unchanged(t *testing.T, args []string, wantCode int) {
	t.Helper()
	setIdentityEnv(t, "notanumber", "alsobad", "999")
	t.Setenv(child.Name, "")
	var out, errBuf bytes.Buffer
	if code := run(args, &out, &errBuf); code != wantCode {
		t.Fatalf("run %v code=%d want %d stderr=%q", args, code, wantCode, errBuf.String())
	}
	if strings.Contains(errBuf.String(), "identity_invalid") {
		t.Fatalf("run %v stderr mentions identity_invalid: %q", args, errBuf.String())
	}
}

func cmdChildEnter(t *testing.T) {
	setIdentityEnv(t, "notanumber", "", "")
	t.Setenv(child.Name, "")
	if handled, _ := child.Enter([]string{"version"}); handled {
		t.Fatal("non-child args handled by child.Enter")
	}
}

func cmdVersion(t *testing.T)         { unchanged(t, []string{"version"}, 0) }
func cmdArtworkWorker(t *testing.T)  { unchanged(t, []string{media.WorkerEntry}, exitRefused) }
func cmdSetupToken(t *testing.T)     { unchanged(t, []string{"setup-token"}, exitUsage) }
func cmdAPIKey(t *testing.T)         { unchanged(t, []string{"api-key"}, exitUsage) }
func cmdRestore(t *testing.T)        { unchanged(t, []string{"restore"}, exitUsage) }
func cmdKeyImport(t *testing.T)      { unchanged(t, []string{"key", "import"}, exitUsage) }
func cmdSecretReenter(t *testing.T)  { unchanged(t, []string{"secret", "reenter"}, exitUsage) }
func cmdOpenAPI(t *testing.T)        { unchanged(t, []string{"openapi"}, 0) }
func cmdCalendarToken(t *testing.T)  { unchanged(t, []string{"calendar-token"}, exitUsage) }
func cmdBackupCreate(t *testing.T)   { unchanged(t, []string{"backup", "create"}, exitUsage) }
func cmdRehearse(t *testing.T)       { unchanged(t, []string{"rehearse"}, exitUsage) }

func cmdHealthcheck(t *testing.T) {
	setIdentityEnv(t, "notanumber", "", "")
	t.Setenv(child.Name, "")
	t.Setenv("BOXSET_DATA_DIR", t.TempDir())
	var out, errBuf bytes.Buffer
	if code := run([]string{"healthcheck"}, &out, &errBuf); code != exitRefused {
		t.Fatalf("healthcheck on no record code=%d want %d stderr=%q", code, exitRefused, errBuf.String())
	}
	if strings.Contains(errBuf.String(), "identity_invalid") {
		t.Fatalf("healthcheck stderr mentions identity_invalid: %q", errBuf.String())
	}
}
