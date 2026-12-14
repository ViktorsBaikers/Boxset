package notify_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/child"
	"github.com/ViktorsBaikers/Boxset/internal/notify"
)

// TestMain runs the package in a prepared owner process, matching the
// other managed-child consumers: a guardian re-executes this binary
// through child.Enter, and the owner must be dumpable-protected
// before any managed run verifies. Non-script tests simply run in
// the prepared process too.
func TestMain(m *testing.M) {
	if handled, code := child.Enter(os.Args[1:]); handled {
		os.Exit(code)
	}
	if os.Getenv(child.Name) == "1" {
		os.Exit(m.Run())
	}
	if os.Getenv("BOXSET_NOTIFY_PREPARED") == "1" {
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
	cmd.Env = append(os.Environ(), "BOXSET_NOTIFY_PREPARED=1")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			os.Exit(exit.ExitCode())
		}
		os.Exit(3)
	}
	os.Exit(0)
}

type scriptFixture struct {
	Env struct {
		Kind            string            `json:"Kind"`
		EventKind       string            `json:"EventKind"`
		DestinationID   int64             `json:"DestinationID"`
		DestinationKind string            `json:"DestinationKind"`
		TitleID         int64             `json:"TitleID"`
		Title           string            `json:"Title"`
		Identities      []string          `json:"Identities"`
		Selected        int               `json:"Selected"`
		Completed       int               `json:"Completed"`
		Skipped         int               `json:"Skipped"`
		Remaining       int               `json:"Remaining"`
		Path            string            `json:"Path"`
		TZ              string            `json:"TZ"`
		Lang            string            `json:"Lang"`
		Want            map[string]string `json:"Want"`
	} `json:"Env"`
	Refused []struct {
		Case   string `json:"Case"`
		Reason string `json:"Reason"`
	} `json:"Refused"`
}

func loadScriptFixture(t *testing.T) scriptFixture {
	t.Helper()
	raw, err := os.ReadFile("testdata/script.json")
	if err != nil {
		t.Fatal(err)
	}
	var fx scriptFixture
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	return fx
}

func scriptIntentOf(fx scriptFixture) notify.Intent {
	return notify.Intent{
		Identity: "script-intent-1",
		Message: notify.Message{
			Kind:         fx.Env.Kind,
			Destination:  notify.Destination{ID: fx.Env.DestinationID, Kind: fx.Env.DestinationKind},
			EventKind:    fx.Env.EventKind,
			TitleKnown:   true,
			TitleID:      fx.Env.TitleID,
			SubjectKnown: true,
			Subject:      fx.Env.Title,
			Identities:   fx.Env.Identities,
			Selected:     fx.Env.Selected,
			Completed:    fx.Env.Completed,
			Skipped:      fx.Env.Skipped,
			Remaining:    fx.Env.Remaining,
		},
	}
}

func scriptConfigOf(fx scriptFixture, path string) notify.ScriptConfig {
	return notify.ScriptConfig{
		Path:    path,
		Timeout: 5 * time.Second,
		PATH:    fx.Env.Path,
		TZ:      fx.Env.TZ,
		Lang:    fx.Env.Lang,
	}
}

func writeScriptFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "hook.sh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func reasonOfScript(t *testing.T, err error) string {
	t.Helper()
	var invalid *notify.ErrInvalid
	if !errors.As(err, &invalid) {
		t.Fatalf("error = %v, want notify_invalid", err)
	}
	return invalid.Reason
}

// TestScriptWireAllowlist proves a script receives exactly the
// allowlisted wire plus minimal PATH/TZ/locale, nothing inherited
// from the parent, and refused configs/wires spawn nothing. It also
// proves flooded output is retained redacted within the 64 KiB cap.
func TestScriptWireAllowlist(t *testing.T) {
	fx := loadScriptFixture(t)
	intent := scriptIntentOf(fx)

	env, err := notify.WireEnv(scriptConfigOf(fx, "/bin/true"), intent)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, entry := range env {
		name, value, found := strings.Cut(entry, "=")
		if !found {
			t.Fatalf("env entry %q has no '='", entry)
		}
		got[name] = value
	}
	if len(got) != len(fx.Env.Want) {
		t.Fatalf("wire = %v, want exactly %v", got, fx.Env.Want)
	}
	for name, want := range fx.Env.Want {
		if got[name] != want {
			t.Errorf("wire %s = %q, want %q", name, got[name], want)
		}
	}
	allowed := map[string]bool{}
	for _, name := range notify.ScriptWireNames {
		allowed[name] = true
	}
	for name := range got {
		if !allowed[name] {
			t.Errorf("unallowlisted wire name %s reached env", name)
		}
	}

	for _, refused := range fx.Refused {
		cfg := scriptConfigOf(fx, "/bin/true")
		bad := intent
		switch refused.Case {
		case "tz_newline":
			cfg.TZ = "UTC\nBOXSET_PWNED=1"
		case "identity_comma":
			bad.Message.Identities = []string{"a,b"}
		case "identity_newline":
			bad.Message.Identities = []string{"a\nb"}
		case "title_newline":
			bad.Message.Subject = "Film\nBOXSET_PWNED=1"
		case "relative_path":
			cfg.Path = "relative/hook.sh"
		case "nul_arg":
			cfg.Args = []string{"a\x00b"}
		case "wrong_kind":
			bad.Message.Destination.Kind = "webhook"
		default:
			t.Fatalf("unknown refused case %q", refused.Case)
		}
		if refused.Case == "tz_newline" || refused.Case == "relative_path" || refused.Case == "nul_arg" {
			_, err := notify.WireEnv(cfg, bad)
			if reasonOfScript(t, err) != refused.Reason {
				t.Errorf("%s: WireEnv reason = %v, want %s", refused.Case, err, refused.Reason)
			}
			res := notify.RunScript(context.Background(), cfg, bad, 1)
			if res.Outcome != notify.OutcomeFailed || res.Reason != refused.Reason {
				t.Errorf("%s: RunScript = %+v, want failed/%s with nothing spawned", refused.Case, res, refused.Reason)
			}
			continue
		}
		_, err := notify.WireEnv(cfg, bad)
		if reasonOfScript(t, err) != refused.Reason {
			t.Errorf("%s: WireEnv reason = %v, want %s", refused.Case, err, refused.Reason)
		}
		res := notify.RunScript(context.Background(), cfg, bad, 1)
		if res.Outcome != notify.OutcomeFailed || res.Reason != refused.Reason {
			t.Errorf("%s: RunScript = %+v, want failed/%s with nothing spawned", refused.Case, res, refused.Reason)
		}
	}

	t.Setenv("BOXSET_TEST_SECRET", "parent-secret-value")
	t.Setenv("HOME", "/parent-home")
	probe := writeScriptFile(t, `
printf '%s\n' "KIND=$BOXSET_EVENT_KIND" "TITLE=$BOXSET_TITLE" "IDS=$BOXSET_IDENTITIES" "PATH=$PATH" "TZ=$TZ" "LANG=$LANG" "S=${BOXSET_TEST_SECRET:-ABSENT}" "H=${HOME:-ABSENT}" "C=${BOXSET_CHILD:-ABSENT}"
`)
	res := notify.RunScript(context.Background(), scriptConfigOf(fx, probe), intent, 1)
	if res.Outcome != notify.OutcomeDelivered || res.Completion != "tree_quiescent" {
		t.Fatalf("probe run = %+v, want delivered with quiescent evidence", res)
	}
	for _, want := range []string{
		"KIND=event", "TITLE=Film", "IDS=id-1,id-2",
		"PATH=" + fx.Env.Path, "TZ=UTC", "LANG=C.UTF-8",
		"S=ABSENT", "H=ABSENT", "C=ABSENT",
	} {
		if !strings.Contains(res.Output, want) {
			t.Errorf("output missing %q:\n%s", want, res.Output)
		}
	}
	if strings.Contains(res.Output, "parent-secret-value") {
		t.Errorf("parent secret leaked into script output:\n%s", res.Output)
	}

	flood := writeScriptFile(t, `head -c 200000 /dev/zero | tr '\0' 'A'`)
	res = notify.RunScript(context.Background(), scriptConfigOf(fx, flood), intent, 2)
	if res.Outcome != notify.OutcomeDelivered {
		t.Fatalf("flood run = %+v, want delivered", res)
	}
	if len(res.Output) > notify.MaxScriptOutputBytes {
		t.Errorf("output = %d bytes, cap is %d", len(res.Output), notify.MaxScriptOutputBytes)
	}
}

// TestScriptContainmentDescendant proves a leader that exits 0 while
// a redirected background descendant survives never resolves by that
// exit alone: the run is delivered only with tree-quiescent evidence
// (descendant actually contained), otherwise unknown.
func TestScriptContainmentDescendant(t *testing.T) {
	fx := loadScriptFixture(t)
	intent := scriptIntentOf(fx)
	marker := filepath.Join(t.TempDir(), "descendant-ran")
	script := writeScriptFile(t, `( sleep 1; touch "`+marker+`" ) >/dev/null 2>&1 &
echo leader-done`)
	cfg := scriptConfigOf(fx, script)
	res := notify.RunScript(context.Background(), cfg, intent, 1)
	if res.Outcome == notify.OutcomeDelivered && res.Completion != "tree_quiescent" {
		t.Fatalf("delivered without containment evidence: %+v", res)
	}
	if res.Outcome == notify.OutcomeDelivered {
		// Quiescence claims the descendant was contained; prove the
		// descendant's effect never landed after its sleep.
		time.Sleep(1200 * time.Millisecond)
		if _, err := os.Stat(marker); err == nil {
			t.Fatal("delivered run left a live descendant that wrote its marker")
		}
		return
	}
	if res.Outcome != notify.OutcomeUnknown || res.Completion == "tree_quiescent" {
		t.Fatalf("surviving descendant resolved as %+v, want unknown without quiescence", res)
	}
	// Unknown fences the intent: a replay through the sender must not
	// overlap or claim the first run's evidence.
	again := notify.RunScript(context.Background(), cfg, intent, 2)
	if again.Outcome == notify.OutcomeDelivered && again.Completion != "tree_quiescent" {
		t.Fatalf("replay delivered without evidence: %+v", again)
	}
}

// TestScriptTimeoutKill proves the process-group timeout ends a
// hanging script (and its tree) promptly and never as delivered.
func TestScriptTimeoutKill(t *testing.T) {
	fx := loadScriptFixture(t)
	intent := scriptIntentOf(fx)
	script := writeScriptFile(t, `echo starting; sleep 30`)
	cfg := scriptConfigOf(fx, script)
	cfg.Timeout = 250 * time.Millisecond
	start := time.Now()
	res := notify.RunScript(context.Background(), cfg, intent, 1)
	elapsed := time.Since(start)
	if elapsed > 10*time.Second {
		t.Fatalf("timeout run took %v; group kill never landed", elapsed)
	}
	if !res.TimedOut {
		t.Fatalf("timeout run = %+v, want TimedOut", res)
	}
	if res.Outcome == notify.OutcomeDelivered {
		t.Fatalf("timed-out run delivered: %+v", res)
	}
	if res.Outcome == notify.OutcomeFailed && res.Reason != "script_timeout" {
		t.Fatalf("timed-out run reason = %q, want script_timeout", res.Reason)
	}
	if res.Outcome == notify.OutcomeUnknown && res.Reason != "script_containment_unknown" {
		t.Fatalf("timed-out run reason = %q, want script_containment_unknown", res.Reason)
	}
	if !strings.Contains(res.Output, "starting") {
		t.Errorf("output lost pre-timeout line:\n%s", res.Output)
	}
}

// TestScriptDetachAttempt proves a descendant that tries to detach
// with setsid never yields success by acknowledgement: the run
// resolves to containment evidence or unknown.
func TestScriptDetachAttempt(t *testing.T) {
	fx := loadScriptFixture(t)
	intent := scriptIntentOf(fx)
	marker := filepath.Join(t.TempDir(), "detached-ran")
	script := writeScriptFile(t, `setsid sh -c 'sleep 1; touch "`+marker+`"' >/dev/null 2>&1 &
echo leader-done`)
	res := notify.RunScript(context.Background(), scriptConfigOf(fx, script), intent, 1)
	if res.Outcome == notify.OutcomeDelivered {
		if res.Completion != "tree_quiescent" {
			t.Fatalf("detachment delivered without evidence: %+v", res)
		}
		time.Sleep(1200 * time.Millisecond)
		if _, err := os.Stat(marker); err == nil {
			t.Fatal("delivered run left a detached descendant that wrote its marker")
		}
		return
	}
	if res.Outcome != notify.OutcomeUnknown {
		t.Fatalf("detach attempt resolved as %+v, want unknown (never success by ack)", res)
	}
}
