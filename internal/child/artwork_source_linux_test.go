//go:build linux

package child

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/ingest"
	"golang.org/x/sys/unix"
)

func init() {
	// Standard decoders cannot produce this header/decoded dimension disagreement.
	image.RegisterFormat("artwork-origin-invariant-test", "ARTORIGIN", func(io.Reader) (image.Image, error) {
		return image.NewRGBA(image.Rect(0, 0, 8193, 1)), nil
	}, func(io.Reader) (image.Config, error) {
		return image.Config{ColorModel: color.RGBAModel, Width: 1, Height: 1}, nil
	})
}

func assertArtworkResult(t *testing.T, result Result, err error, exit int, exitKnown, timedOut, timeoutKnown bool, boundary string) {
	t.Helper()
	gotExit, gotExitKnown, gotTimedOut, gotTimeoutKnown := result.DiagnosticResult()
	if gotExit != exit || gotExitKnown != exitKnown || gotTimedOut != timedOut || gotTimeoutKnown != timeoutKnown || result.DiagnosticBoundary() != boundary || result.Exit != exit || result.TimedOut != timedOut {
		t.Fatalf("original observation=(%d,%v,%v,%v,%s), want (%d,%v,%v,%v,%s)", gotExit, gotExitKnown, gotTimedOut, gotTimeoutKnown, result.DiagnosticBoundary(), exit, exitKnown, timedOut, timeoutKnown, boundary)
	}
	if err != nil {
		var source interface {
			DiagnosticBoundary() string
			DiagnosticResult() (int, bool, bool, bool)
		}
		if !errors.As(fmt.Errorf("caller: %w", err), &source) {
			t.Fatalf("missing private error observations: %v", err)
		}
		a, b, c, d := source.DiagnosticResult()
		if a != exit || b != exitKnown || c != timedOut || d != timeoutKnown || source.DiagnosticBoundary() != boundary {
			t.Fatalf("error/value snapshot disagreement: %v", err)
		}
	}
}

func artworkResultCases(t *testing.T) {
	for _, result := range []Result{{}, {Exit: -1}, {Exit: 23, TimedOut: true, Completion: Completion{AttemptID: AttemptID{91}, State: TreeQuiescent}}} {
		assertArtworkResult(t, result, nil, result.Exit, false, result.TimedOut, false, "none")
	}
	t.Run("unstarted", func(t *testing.T) {
		r, err := Run(t.Context(), Spec{})
		if !errors.Is(err, ErrJobUnavailable) {
			t.Fatalf("invalid spec: %v", err)
		}
		assertArtworkResult(t, r, err, 0, false, false, false, "BC-ART-SRC:execution:child:spec:shape:shape")
	})
	for n, tc := range []struct {
		mode string
		exit int
	}{{"env", 0}, {"exit7", 7}, {"signal", -1}} {
		t.Run(tc.mode, func(t *testing.T) {
			spec := self(tc.mode)
			spec.AttemptID = AttemptID{byte(40 + n)}
			p, err := Start(t.Context(), spec, nil)
			if err != nil {
				t.Fatal(err)
			}
			r, err := p.Wait()
			if err != nil || r.Completion.State != TreeQuiescent || r.Completion.AttemptID != spec.AttemptID {
				t.Fatalf("completion=%+v %v", r, err)
			}
			assertArtworkResult(t, r, nil, tc.exit, true, false, true, "none")
			copy := r
			other := self("exit7")
			other.AttemptID = AttemptID{byte(50 + n)}
			if _, err := Run(t.Context(), other); err != nil {
				t.Fatal(err)
			}
			again, err := p.Wait()
			if err != nil || again != copy {
				t.Fatalf("latest/foreign invocation replaced cached value: %+v %v", again, err)
			}
			assertArtworkResult(t, copy, nil, tc.exit, true, false, true, "none")
		})
	}
	t.Run("target_start_unknown", func(t *testing.T) {
		// Join the guardian and cancel at terminal so a load-spent deadline cannot flip the timeout flags.
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		childExited := make(chan struct{})
		fixture := launchFixture{
			wait: func(cmd *exec.Cmd) error { err := cmd.Wait(); close(childExited); return err },
			observe: func(phase string, _ int, _ context.Context) {
				if phase == "terminal" {
					<-childExited
					cancel()
				}
			},
		}
		r, err := Run(context.WithValue(ctx, launchFixtureKey{}, fixture), Spec{Path: filepath.Join(t.TempDir(), "absent"), Timeout: 30 * time.Second, AttemptID: AttemptID{61}})
		if !errors.Is(err, ErrCompletionUnknown) || r.Completion.State != CompletionUnknown {
			t.Fatalf("start failure=%+v %v", r, err)
		}
		assertArtworkResult(t, r, err, -1, false, false, false, "BC-ART-SRC:execution:child:tree:target_start:status")
	})
	t.Run("nil_error_timeout", func(t *testing.T) {
		spec := self("tree", filepath.Join(t.TempDir(), "beacon"))
		spec.AttemptID, spec.Timeout = AttemptID{62}, 300*time.Millisecond
		r, err := Run(t.Context(), spec)
		if err != nil || r.Completion.State != TreeQuiescent {
			t.Fatalf("timeout changed nil control error: %+v %v", r, err)
		}
		assertArtworkResult(t, r, nil, -1, true, true, true, "BC-ART-SRC:execution:child:poll:context:status")
	})
	t.Run("nil_error_retained_origin", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "beacon")
		spec := self("tree", path)
		spec.AttemptID = AttemptID{63}
		p, err := Start(t.Context(), spec, nil)
		if err != nil {
			t.Fatal(err)
		}
		_ = fixtureFile(t, path)
		p.Stop()
		r, err := p.Wait()
		if err != nil || r.Completion.State != TreeQuiescent {
			t.Fatalf("clean cancellation changed nil control error: %+v %v", r, err)
		}
		assertArtworkResult(t, r, nil, -1, true, false, true, "BC-ART-SRC:execution:child:poll:context:status")
	})
}

func TestArtworkSourceKnowledge(t *testing.T) {
	artworkResultCases(t)
	t.Run("stored_and_discarded", artworkSupervisionCases)
	t.Run("observer_precedence", artworkObserverCases)
	t.Run("original_frame_refusals", TestChildObservationFailure)
}

func TestArtworkSourceOrigin(t *testing.T) {
	t.Run("image_phase", artworkImageOriginCases)
	for _, tc := range []struct{ fault, boundary, reason, decision string }{
		{"ptracer", "BC-ART-SRC:execution:child:restrictions:ptracer_clear:status", "ptracer_clear", "child"},
		{"privileges", "BC-ART-SRC:execution:child:restrictions:no_new_privileges:status", "no_new_privileges", "child"},
		{"readback", "BC-ART-SRC:execution:child:restrictions:privileges_readback:identity", "no_new_privileges_readback", "child"},
		{"dumpable", "BC-ART-SRC:execution:child:owner:dumpable_read:identity", "", "child"},
		{"capread", "BC-ART-SRC:execution:child:owner:capability_read:read", "", "access"},
		{"capability", "BC-ART-SRC:execution:child:owner:ptrace_capability:identity", "", "child"},
		{"policyread", "BC-ART-SRC:execution:child:policy:read:read", "", "access"},
		{"policyvalue", "BC-ART-SRC:execution:child:policy:value:shape", "", "child"},
	} {
		t.Run(tc.fault, func(t *testing.T) {
			checks := nativeOwnerChecks()
			checks.prctl = func(option int, _, _, _, _ uintptr) error {
				if tc.fault == "ptracer" && option == unix.PR_SET_PTRACER || tc.fault == "privileges" && option == unix.PR_SET_NO_NEW_PRIVS {
					return unix.EPERM
				}
				return nil
			}
			checks.readInt = func(option int, _, _, _, _ uintptr) (int, error) {
				if option == unix.PR_GET_DUMPABLE {
					if tc.fault == "dumpable" {
						return 1, nil
					}
					return 0, nil
				}
				if tc.fault == "readback" {
					return 0, nil
				}
				return 1, nil
			}
			checks.capget = func(_ *unix.CapUserHeader, data *unix.CapUserData) error {
				if tc.fault == "capread" {
					return unix.EIO
				}
				if tc.fault == "capability" {
					data.Effective = 1 << unix.CAP_SYS_PTRACE
				}
				return nil
			}
			checks.policy = func() ([]byte, error) {
				if tc.fault == "policyread" {
					return nil, os.ErrPermission
				}
				if tc.fault == "policyvalue" {
					return []byte("0"), nil
				}
				return []byte("1"), nil
			}
			err := launchRestrictionsWith(true, checks)
			if !errors.Is(err, ErrJobUnavailable) || sourceBoundary(err) != tc.boundary || tc.reason != "" && !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("source refusal=%v boundary=%s want %s", err, sourceBoundary(err), tc.boundary)
			}
			t.Logf("selected=1 reached=1 asserted=1 source=%s decision=%s", tc.boundary, tc.decision)
		})
	}
	t.Run("canonical_returned_values", artworkResultCases)
	t.Run("strict_original_terminal", artworkTerminalCases)
	t.Run("stored_and_discarded", artworkSupervisionCases)
	t.Run("observer_precedence", artworkObserverCases)
	t.Run("original_source_guards", artworkGuardCases)
	t.Run("original_launch_guards", artworkLaunchCases)
	t.Run("original_proc_guards", artworkChildrenCases)
	t.Run("original_bootstrap", TestChildBootstrapProtocol)
	t.Run("original_frame_refusals", TestChildObservationFailure)
}

func artworkTerminalCases(t *testing.T) {
	frame := childFrame{Version: 1, Role: "managed", Phase: "terminal", AttemptID: AttemptID{77}, Exit: -1, Completion: CompletionUnknown, exitKnown: true, timeoutKnown: true, boundary: "BC-ART-SRC:execution:child:tree:group_signal:status"}
	raw, err := json.Marshal(frame)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		change func([]byte) []byte
	}{
		{"missing_exit", func(b []byte) []byte { return bytes.Replace(b, []byte(`,"exit_known":true`), nil, 1) }},
		{"missing_timeout", func(b []byte) []byte { return bytes.Replace(b, []byte(`,"timeout_known":true`), nil, 1) }},
		{"missing_origin", func(b []byte) []byte {
			return bytes.Replace(b, []byte(`,"diagnostic_boundary":"BC-ART-SRC:execution:child:tree:group_signal:status"`), nil, 1)
		}},
		{"null_exit", func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"exit_known":true`), []byte(`"exit_known":null`), 1)
		}},
		{"null_timeout", func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"timeout_known":true`), []byte(`"timeout_known":null`), 1)
		}},
		{"null_origin", func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"diagnostic_boundary":"BC-ART-SRC:execution:child:tree:group_signal:status"`), []byte(`"diagnostic_boundary":null`), 1)
		}},
		{"string_exit", func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"exit_known":true`), []byte(`"exit_known":"true"`), 1)
		}},
		{"numeric_timeout", func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"timeout_known":true`), []byte(`"timeout_known":1`), 1)
		}},
		{"numeric_origin", func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"diagnostic_boundary":"BC-ART-SRC:execution:child:tree:group_signal:status"`), []byte(`"diagnostic_boundary":1`), 1)
		}},
		{"case_exit", func(b []byte) []byte { return bytes.Replace(b, []byte(`"exit_known"`), []byte(`"Exit_Known"`), 1) }},
		{"case_timeout", func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"timeout_known"`), []byte(`"Timeout_Known"`), 1)
		}},
		{"case_origin", func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"diagnostic_boundary"`), []byte(`"Diagnostic_Boundary"`), 1)
		}},
		{"duplicate_exit", func(b []byte) []byte { return append(b[:len(b)-1], []byte(`,"exit_known":true}`)...) }},
		{"duplicate_timeout", func(b []byte) []byte { return append(b[:len(b)-1], []byte(`,"timeout_known":true}`)...) }},
		{"duplicate_origin", func(b []byte) []byte { return append(b[:len(b)-1], []byte(`,"diagnostic_boundary":"none"}`)...) }},
		{"unknown_origin", func(b []byte) []byte {
			return bytes.Replace(b, []byte("group_signal:status"), []byte("invented:status"), 1)
		}},
		{"foreign_origin", func(b []byte) []byte {
			return bytes.Replace(b, []byte("BC-ART-SRC:execution:child:tree:group_signal:status"), []byte("BC-ART-SRC:execution:ingest:header:side_bounds:bounds"), 1)
		}},
		{"wrong_phase", func(b []byte) []byte { return bytes.Replace(b, []byte(`"terminal"`), []byte(`"configured-ready"`), 1) }},
		{"wrong_role", func(b []byte) []byte { return bytes.Replace(b, []byte(`"managed"`), []byte(`"diagnostic"`), 1) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			control := append(append([]byte(nil), raw...), '\n')
			if _, err := readFrame(bufio.NewReader(bytes.NewReader(control)), "managed", "terminal", AttemptID{77}); err != nil {
				t.Fatalf("healthy terminal: %v", err)
			}
			bad := append(tc.change(append([]byte(nil), raw...)), '\n')
			_, err := readFrame(bufio.NewReader(bytes.NewReader(bad)), "managed", "terminal", AttemptID{77})
			if !errors.Is(err, ErrCompletionUnknown) || sourceBoundary(err) != "BC-ART-SRC:execution:child:frame:decode:shape" {
				t.Fatalf("malformed metadata accepted: %s %v", bad, err)
			}
		})
	}
	for _, key := range []string{"Version", "Role", "Phase", "AttemptID", "Exit", "TimedOut", "Completion", "StartupDeadlineUnixNano", "CleanupDeadlineUnixNano"} {
		for _, invalid := range []string{"missing", "null"} {
			t.Run(invalid+"_value_"+key, func(t *testing.T) {
				var fields map[string]json.RawMessage
				if err := json.Unmarshal(raw, &fields); err != nil {
					t.Fatal(err)
				}
				if invalid == "missing" {
					delete(fields, key)
				} else {
					fields[key] = json.RawMessage("null")
				}
				bad, err := json.Marshal(fields)
				if err != nil {
					t.Fatal(err)
				}
				got, err := readFrame(bufio.NewReader(bytes.NewReader(append(bad, '\n'))), "managed", "terminal", AttemptID{77})
				if !errors.Is(err, ErrCompletionUnknown) || sourceBoundary(err) != "BC-ART-SRC:execution:child:frame:decode:shape" || got != (childFrame{}) {
					t.Fatalf("default scalar manufactured observations: %+v %v", got, err)
				}
			})
		}
	}
	for _, invalid := range []string{"[77]", "[77,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,99]"} {
		t.Run("attempt_shape_"+invalid, func(t *testing.T) {
			bad := bytes.Replace(raw, []byte(`"AttemptID":[77,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0]`), []byte(`"AttemptID":`+invalid), 1)
			got, err := readFrame(bufio.NewReader(bytes.NewReader(append(bad, '\n'))), "managed", "terminal", AttemptID{77})
			if !errors.Is(err, ErrCompletionUnknown) || sourceBoundary(err) != "BC-ART-SRC:execution:child:frame:decode:shape" || got != (childFrame{}) {
				t.Fatalf("partial/truncated identity manufactured observations: %+v %v", got, err)
			}
		})
	}
	for _, phase := range []string{"bootstrap-ready", "handoff", "configured-ready"} {
		b := bytes.Replace(raw, []byte(`"terminal"`), []byte(fmt.Sprintf("%q", phase)), 1)
		var got childFrame
		if err := decodeStrict(b, &got); err == nil {
			t.Fatalf("terminal metadata accepted on %s", phase)
		}
	}
	for _, attempt := range []AttemptID{{}, {78}} {
		if _, err := readFrame(bufio.NewReader(bytes.NewReader(append(raw, '\n'))), "managed", "terminal", attempt); sourceBoundary(err) != "BC-ART-SRC:execution:child:frame:identity:identity" {
			t.Fatalf("foreign/reused invocation accepted: %v", err)
		}
	}
	t.Run("longest_legal_frame", func(t *testing.T) {
		frame.AttemptID = AttemptID{255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255}
		frame.Exit, frame.TimedOut, frame.Completion = 255, false, TreeQuiescent
		frame.exitKnown, frame.timeoutKnown = false, false
		frame.CleanupDeadlineUnixNano = 9223372036854775807
		frame.boundary = "BC-ART-SRC:execution:child:restrictions:privileges_readback:identity"
		read, write, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = read.Close() }() // test cleanup; subsequent assertions catch real failures
		if err := pipeFrame(write, frame); err != nil {
			t.Fatal(err)
		}
		_ = write.Close()
		encoded, err := io.ReadAll(read)
		if err != nil || len(encoded) > 1024 || len(encoded) == 0 || encoded[len(encoded)-1] != '\n' {
			t.Fatalf("legal LF-inclusive frame=%d %v", len(encoded), err)
		}
		got, err := readFrame(bufio.NewReader(bytes.NewReader(encoded)), "managed", "terminal", frame.AttemptID)
		if err != nil || got != frame {
			t.Fatalf("legal terminal roundtrip=%+v %v", got, err)
		}
		t.Logf("legal_terminal_bytes=%d frame_cap=1024 config_cap=65536", len(encoded))
	})
}

type artworkDeadlineContext struct {
	context.Context
	done chan struct{}
}

func (c artworkDeadlineContext) Done() <-chan struct{} { return c.done }
func (c artworkDeadlineContext) Err() error {
	select {
	case <-c.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func artworkObserverCases(t *testing.T) {
	for n, name := range []string{"none", "known_false_timeout", "known_true_timeout", "unknown_timeout", "trailing", "retained_origin_trailing", "guardian_status", "guardian_wait", "output_join", "guardian_status_output_join", "true_timeout_trailing", "true_timeout_guardian_status", "true_timeout_guardian_wait", "true_timeout_output_join", "true_timeout_guardian_status_output_join", "exit_negative2", "exit_255", "exit_256", "invalid_deadline", "invalid_completion", "owner_deadline", "nonquiescent_none"} {
		t.Run(name, func(t *testing.T) {
			// Non-binding: production arms the cleanup bound at finish, after launch
			// costs, so the trailing-frame check cannot race a setup-spent deadline.
			frame := childFrame{Version: 1, Role: "managed", Phase: "terminal", AttemptID: AttemptID{byte(100 + n)}, Exit: -1, Completion: TreeQuiescent, CleanupDeadlineUnixNano: time.Now().Add(3 * waitDelay).UnixNano(), exitKnown: true, timeoutKnown: true}
			boundary := "none"
			exitKnown, timedOut, timeoutKnown := true, false, true
			exit := -1
			var suffix []byte
			status := 0
			fixture := launchFixture{}
			ctx := t.Context()
			release := make(chan struct{})
			defer func() {
				select {
				case <-release:
				default:
					close(release)
				}
			}()
			childExited := make(chan struct{})
			fixture.wait = func(cmd *exec.Cmd) error {
				err := cmd.Wait()
				close(childExited)
				return err
			}
			fault := strings.TrimPrefix(name, "true_timeout_")
			if fault != name {
				frame.TimedOut, timedOut = true, true
			}
			switch fault {
			case "known_true_timeout":
				frame.TimedOut, timedOut = true, true
			case "unknown_timeout":
				frame.exitKnown, frame.timeoutKnown, exitKnown, timeoutKnown = false, false, false, false
			case "trailing":
				suffix = []byte("x")
				boundary = "BC-ART-SRC:execution:child:finish:trailing_frame:shape"
			case "retained_origin_trailing":
				suffix = []byte("x")
				frame.boundary = "BC-ART-SRC:execution:child:tree:group_signal:status"
				boundary = "BC-ART-SRC:execution:child:tree:group_signal:status"
			case "guardian_status":
				status = 7
				boundary = "BC-ART-SRC:execution:child:finish:guardian_status:status"
			case "guardian_wait":
				fixture.wait = func(cmd *exec.Cmd) error { err := cmd.Wait(); close(childExited); <-release; return err }
				boundary = "BC-ART-SRC:execution:child:finish:guardian_wait:status"
			case "output_join", "guardian_status_output_join":
				fixture.drain = func() { <-release }
				fixture.observe = func(phase string, _ int, _ context.Context) {
					if phase == "output-join" {
						close(release)
					}
				}
				boundary = "BC-ART-SRC:execution:child:finish:output_join:status"
				if fault == "guardian_status_output_join" {
					status = 7
					boundary = "BC-ART-SRC:execution:child:finish:guardian_status:status"
				}
			case "exit_negative2", "exit_256":
				exit = -2
				if fault == "exit_256" {
					exit = 256
				}
				frame.Exit = exit
				exitKnown, timeoutKnown = false, false
				boundary = "BC-ART-SRC:execution:child:finish:terminal_deadline:identity"
			case "exit_255":
				frame.Exit, exit = 255, 255
			case "invalid_deadline":
				frame.StartupDeadlineUnixNano = 1
				exitKnown, timeoutKnown = false, false
				boundary = "BC-ART-SRC:execution:child:finish:terminal_deadline:identity"
			case "invalid_completion":
				frame.Completion = "foreign"
				exitKnown, timeoutKnown = false, false
				boundary = "BC-ART-SRC:execution:child:finish:terminal_deadline:identity"
			case "nonquiescent_none":
				frame.Completion = CompletionUnknown
				boundary = "BC-ART-SRC:execution:child:finish:nonquiescent:identity"
			case "owner_deadline":
				parent := artworkDeadlineContext{Context: t.Context(), done: make(chan struct{})}
				ctx = parent
				frame.exitKnown, frame.timeoutKnown, exitKnown = false, false, false
				timedOut, timeoutKnown = true, true
				fixture.observe = func(phase string, _ int, owner context.Context) {
					if phase == "terminal" {
						close(parent.done)
						<-owner.Done()
					}
				}
			}
			observe := fixture.observe
			fixture.observe = func(phase string, pid int, owner context.Context) {
				if phase == "terminal" {
					// Pending EOF, not the cleanup deadline, must decide the trailing-frame check.
					<-childExited
				}
				if name != "owner_deadline" && owner.Err() != nil {
					t.Errorf("observer phase=%s has expired enclosing context: %v", phase, owner.Err())
				}
				if observe != nil {
					observe(phase, pid, owner)
				}
			}
			r, err := fixtureTerminalResult(t, ctx, frame, suffix, status, fixture)
			wantError := fault == "trailing" || fault == "retained_origin_trailing" || fault == "guardian_status" || fault == "guardian_wait" || fault == "output_join" || fault == "guardian_status_output_join" || fault == "exit_negative2" || fault == "exit_256" || fault == "invalid_deadline" || fault == "invalid_completion" || fault == "nonquiescent_none"
			if wantError && (!errors.Is(err, ErrCompletionUnknown) || r.Completion.State != CompletionUnknown) || !wantError && (err != nil || r.Completion.State != TreeQuiescent) {
				t.Fatalf("observer control=%+v %v", r, err)
			}
			assertArtworkResult(t, r, err, exit, exitKnown, timedOut, timeoutKnown, boundary)
			if name != "owner_deadline" && ctx.Err() != nil {
				t.Fatalf("observer failure expired enclosing context: %v", ctx.Err())
			}
			t.Logf("selected=1 reached=1 asserted=1 source=%s", boundary)
		})
	}
}

func artworkPair(t *testing.T) *[2]int {
	t.Helper()
	pair, err := privatePair()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Close(pair[0]); _ = unix.Close(pair[1]) })
	return &pair
}

func artworkGuardCases(t *testing.T) {
	cases := []struct {
		name, boundary, decision string
		want                     error
		run                      func(*testing.T) error
	}{
		{"spec_shape", "BC-ART-SRC:execution:child:spec:shape:shape", "protocol", ErrJobUnavailable, func(t *testing.T) error { return validateSpec(Spec{}) }},
		{"spec_argument", "BC-ART-SRC:execution:child:spec:argument:shape", "protocol", ErrJobUnavailable, func(t *testing.T) error {
			spec := self("env")
			spec.Args = []string{"x\x00y"}
			return validateSpec(spec)
		}},
		{"input_file", "BC-ART-SRC:execution:child:start:input_file:identity", "identity", ErrJobUnavailable, func(t *testing.T) error {
			_, err := Start(t.Context(), self("env"), strings.NewReader("input"))
			return err
		}},
		{"start_context", "BC-ART-SRC:execution:child:start:context:status", "child", context.Canceled, func(t *testing.T) error {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			_, err := Start(ctx, self("env"), nil)
			return err
		}},
		{"dumpable_set", "BC-ART-SRC:execution:child:owner:dumpable_set:status", "child", ErrJobUnavailable, func(t *testing.T) error {
			checks := nativeOwnerChecks()
			checks.prctl = func(int, uintptr, uintptr, uintptr, uintptr) error { return unix.EPERM }
			return prepareManagedOwnerWith(checks)
		}},
		{"socket_create", "BC-ART-SRC:execution:child:socket:create:status", "child", unix.EMFILE, func(t *testing.T) error {
			_, err := privatePairWith(func(int, int, int) ([2]int, error) { return [2]int{-1, -1}, unix.EMFILE }, unix.SetsockoptInt)
			return err
		}},
		{"socket_passcred", "BC-ART-SRC:execution:child:socket:passcred:status", "child", unix.EPERM, func(t *testing.T) error {
			pair, err := privatePairWith(unix.Socketpair, func(int, int, int, int) error { return unix.EPERM })
			for _, fd := range pair {
				var stat unix.Stat_t
				if unix.Fstat(fd, &stat) != unix.EBADF {
					t.Fatal("failed passcred leaked socket")
				}
			}
			return err
		}},
		{"poll_context", "BC-ART-SRC:execution:child:poll:context:status", "child", context.Canceled, func(t *testing.T) error {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			return socketWait(ctx, -1, unix.POLLIN)
		}},
		{"poll_syscall", "BC-ART-SRC:execution:child:poll:syscall:status", "child", unix.EIO, func(t *testing.T) error {
			return socketWaitWith(t.Context(), 0, unix.POLLIN, func([]unix.PollFd, int) (int, error) { return 0, unix.EIO })
		}},
		{"poll_invalid_fd", "BC-ART-SRC:execution:child:poll:invalid_fd:identity", "child", ErrJobUnavailable, func(t *testing.T) error {
			read, write, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			fd, err := fileDescriptor(read)
			if err != nil {
				t.Fatal(err)
			}
			_ = read.Close()
			defer func() { _ = write.Close() }() // test cleanup; subsequent assertions catch real failures
			return socketWait(t.Context(), fd, unix.POLLIN)
		}},
		{"send_unnamed", "BC-ART-SRC:execution:child:send:unnamed_before:identity", "child", ErrJobUnavailable, func(t *testing.T) error { return sendBootstrap(t.Context(), -1, childFrame{}, nil) }},
		{"send_size", "BC-ART-SRC:execution:child:send:frame_size:bounds", "protocol", ErrJobUnavailable, func(t *testing.T) error {
			pair := artworkPair(t)
			return sendBootstrap(t.Context(), pair[1], childFrame{Role: strings.Repeat("x", 1025)}, nil)
		}},
		{"send_context", "BC-ART-SRC:execution:child:send:context:status", "child", context.Canceled, func(t *testing.T) error {
			pair := artworkPair(t)
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			return sendBootstrap(ctx, pair[1], childFrame{}, nil)
		}},
		{"send_message", "BC-ART-SRC:execution:child:send:complete_message:status", "child", ErrJobUnavailable, func(t *testing.T) error {
			pair := artworkPair(t)
			_ = unix.Close(pair[0])
			pair[0] = -1
			return sendBootstrap(t.Context(), pair[1], childFrame{}, nil)
		}},
		{"extra_message", "BC-ART-SRC:execution:child:exhausted:extra_message:shape", "protocol", ErrJobUnavailable, func(t *testing.T) error {
			pair := artworkPair(t)
			if _, err := unix.SendmsgN(pair[1], []byte("x"), nil, nil, unix.MSG_NOSIGNAL); err != nil {
				t.Fatal(err)
			}
			return bootstrapExhausted(pair[0], false)
		}},
		{"receive_context", "BC-ART-SRC:execution:child:receive:context:status", "child", context.Canceled, func(t *testing.T) error {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			_, _, err := receiveBootstrap(ctx, -1, os.Getpid(), "managed", "bootstrap-ready", 0)
			return err
		}},
		{"receive_read", "BC-ART-SRC:execution:child:receive:message_read:read", "child", unix.EBADF, func(t *testing.T) error {
			_, _, err := receiveBootstrap(t.Context(), -1, os.Getpid(), "managed", "bootstrap-ready", 0)
			return err
		}},
		{"frame_encode", "BC-ART-SRC:execution:child:frame:encode:bounds", "protocol", ErrCompletionUnknown, func(t *testing.T) error { return pipeFrame(nil, childFrame{Role: strings.Repeat("x", 1025)}) }},
		{"frame_write", "BC-ART-SRC:execution:child:frame:write:write", "child", ErrCompletionUnknown, func(t *testing.T) error {
			read, write, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = read.Close() }() // test cleanup; subsequent assertions catch real failures
			_ = write.Close()
			return pipeFrame(write, childFrame{})
		}},
		{"frame_decode", "BC-ART-SRC:execution:child:frame:decode:shape", "protocol", ErrCompletionUnknown, func(t *testing.T) error {
			_, err := readFrame(bufio.NewReader(strings.NewReader("bad\n")), "managed", "terminal", AttemptID{1})
			return err
		}},
		{"tree_initial", "BC-ART-SRC:execution:child:tree:initial_context:status", "child", ErrJobUnavailable, func(t *testing.T) error {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			r, err := superviseTree(ctx, self("env"), nil, nil)
			assertArtworkResult(t, r, err, -1, false, false, false, "BC-ART-SRC:execution:child:tree:initial_context:status")
			return err
		}},
		{"reap_context", "BC-ART-SRC:execution:child:reap:context:status", "child", ErrCompletionUnknown, func(t *testing.T) error {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			return reapTree(ctx)
		}},
		{"reap_wait", "BC-ART-SRC:execution:child:reap:wait_any:status", "child", ErrCompletionUnknown, func(t *testing.T) error {
			observation := nativeTreeObservation()
			observation.wait = func(int, *unix.WaitStatus, int, *unix.Rusage) (int, error) { return 0, unix.EIO }
			return reapObservedTree(t.Context(), observation)
		}},
		{"reap_empty", "BC-ART-SRC:execution:child:reap:empty_observation:identity", "child", ErrCompletionUnknown, func(t *testing.T) error {
			observation := nativeTreeObservation()
			observation.wait = func(int, *unix.WaitStatus, int, *unix.Rusage) (int, error) { return 0, nil }
			observation.children = func() ([]int, error) { return nil, nil }
			return reapObservedTree(t.Context(), observation)
		}},
		{"reap_pin", "BC-ART-SRC:execution:child:reap:pin:status", "child", ErrCompletionUnknown, func(t *testing.T) error {
			observation := nativeTreeObservation()
			observation.wait = func(int, *unix.WaitStatus, int, *unix.Rusage) (int, error) { return 0, nil }
			observation.children = func() ([]int, error) { return []int{os.Getpid()}, nil }
			observation.pin = func(int, int) (int, error) { return -1, unix.EMFILE }
			return reapObservedTree(t.Context(), observation)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.run(t)
			if !errors.Is(err, tc.want) || sourceBoundary(fmt.Errorf("caller: %w", err)) != tc.boundary {
				t.Fatalf("guard=%v source=%s want %s", err, sourceBoundary(err), tc.boundary)
			}
			t.Logf("selected=1 reached=1 asserted=1 source=%s decision=%s", tc.boundary, tc.decision)
		})
	}
	for _, tc := range []struct{ name, boundary, decision string }{
		{"authenticated", "BC-ART-SRC:execution:child:receive:authenticated_message:identity", "identity"},
		{"rights", "BC-ART-SRC:execution:child:receive:rights_count:identity", "identity"},
		{"decode", "BC-ART-SRC:execution:child:receive:frame_decode:shape", "protocol"},
		{"identity", "BC-ART-SRC:execution:child:receive:frame_identity:identity", "identity"},
		{"deadline", "BC-ART-SRC:execution:child:receive:handoff_deadline:bounds", "child"},
		{"unexpected_deadline", "BC-ART-SRC:execution:child:receive:unexpected_deadline:shape", "protocol"},
	} {
		t.Run("receive_"+tc.name, func(t *testing.T) {
			pair := artworkPair(t)
			frame := childFrame{Version: 1, Role: "managed", Phase: "bootstrap-ready"}
			pid := os.Getpid()
			var rights []int
			if tc.name == "identity" {
				frame.Version = 2
			}
			if tc.name == "authenticated" {
				pid++
			}
			if tc.name == "deadline" {
				frame.Phase = "handoff"
				frame.StartupDeadlineUnixNano = 1
			}
			if tc.name == "unexpected_deadline" {
				frame.StartupDeadlineUnixNano = 1
			}
			if tc.name == "rights" {
				read, write, err := os.Pipe()
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = read.Close() }() // test cleanup; subsequent assertions catch real failures
				defer func() { _ = write.Close() }() // test cleanup; subsequent assertions catch real failures
				fd, err := fileDescriptor(read)
				if err != nil {
					t.Fatal(err)
				}
				rights = []int{fd}
			}
			raw, err := json.Marshal(frame)
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "decode" {
				raw = []byte(`{\"Version\":1,\"unknown\":true}`)
			}
			oob := unix.UnixCredentials(&unix.Ucred{Pid: int32(os.Getpid()), Uid: uint32(os.Geteuid()), Gid: uint32(os.Getegid())})
			if len(rights) > 0 {
				oob = append(oob, unix.UnixRights(rights...)...)
			}
			if _, err := unix.SendmsgN(pair[1], raw, oob, nil, unix.MSG_NOSIGNAL); err != nil {
				t.Fatal(err)
			}
			_, received, err := receiveBootstrap(t.Context(), pair[0], pid, "managed", frame.Phase, 0)
			if !errors.Is(err, ErrJobUnavailable) || sourceBoundary(err) != tc.boundary || len(received) != 0 {
				t.Fatalf("receive=%v source=%s rights=%v", err, sourceBoundary(err), received)
			}
			t.Logf("selected=1 reached=1 asserted=1 source=%s decision=%s", tc.boundary, tc.decision)
		})
	}
	artworkRightsCases(t)
	artworkReapCases(t)
}

func artworkRightsCases(t *testing.T) {
	for _, tc := range []struct{ name, boundary, decision string }{
		{"count", "BC-ART-SRC:execution:child:rights:count:shape", "identity"},
		{"stat", "BC-ART-SRC:execution:child:rights:stat:read", "access"},
		{"alias", "BC-ART-SRC:execution:child:rights:alias:identity", "identity"},
		{"flags", "BC-ART-SRC:execution:child:rights:flags:identity", "identity"},
		{"fifo", "BC-ART-SRC:execution:child:rights:fifo_mode:identity", "identity"},
		{"input", "BC-ART-SRC:execution:child:rights:input_mode:identity", "identity"},
	} {
		t.Run("rights_"+tc.name, func(t *testing.T) {
			var files []*os.File
			defer func() {
				for _, file := range files {
					_ = file.Close()
				}
			}()
			var fds []int
			for n := range 3 {
				read, write, err := os.Pipe()
				if err != nil {
					t.Fatal(err)
				}
				files = append(files, read, write)
				file := read
				if n == 2 {
					file = write
				}
				fd, err := fileDescriptor(file)
				if err != nil {
					t.Fatal(err)
				}
				fds = append(fds, fd)
			}
			if err := validateRights(fds, true); err != nil {
				t.Fatalf("healthy rights: %v", err)
			}
			switch tc.name {
			case "count":
				fds = fds[:2]
			case "stat":
				fds[0] = -1
			case "alias":
				fds[1] = fds[0]
			case "flags":
				fd, err := unix.Open(os.DevNull, unix.O_PATH|unix.O_CLOEXEC, 0)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = unix.Close(fd) }() // test cleanup; subsequent assertions catch real failures
				fds[0] = fd
			case "fifo":
				file, err := os.Open(os.DevNull)
				if err != nil {
					t.Fatal(err)
				}
				files = append(files, file)
				fd, err := fileDescriptor(file)
				if err != nil {
					t.Fatal(err)
				}
				fds[0] = fd
			case "input":
				read, write, err := os.Pipe()
				if err != nil {
					t.Fatal(err)
				}
				files = append(files, read, write)
				fd, err := fileDescriptor(write)
				if err != nil {
					t.Fatal(err)
				}
				fds = append(fds, fd)
			}
			err := validateRights(fds, true)
			if !errors.Is(err, ErrJobUnavailable) || sourceBoundary(err) != tc.boundary {
				t.Fatalf("rights=%v source=%s want %s", err, sourceBoundary(err), tc.boundary)
			}
			t.Logf("selected=1 reached=1 asserted=1 source=%s decision=%s", tc.boundary, tc.decision)
		})
	}
}

func artworkChildrenCases(t *testing.T) {
	// Synthetic proc fixtures exercise invariants, not possible kernel task names.
	for _, tc := range []struct{ name, boundary, decision string }{
		{"open", "BC-ART-SRC:execution:child:children:task_open:read", "access"},
		{"inventory_read", "BC-ART-SRC:execution:child:children:task_inventory:bounds", "child"},
		{"inventory_cap", "BC-ART-SRC:execution:child:children:task_inventory:bounds", "child"},
		{"name_invariant", "BC-ART-SRC:execution:child:children:task_name:shape", "protocol"},
		{"children_open", "BC-ART-SRC:execution:child:children:children_open:read", "access"},
		{"children_read", "BC-ART-SRC:execution:child:children:children_read:bounds", "child"},
		{"children_cap", "BC-ART-SRC:execution:child:children:children_read:bounds", "child"},
		{"pid_invariant", "BC-ART-SRC:execution:child:children:pid_shape:shape", "protocol"},
		{"child_inventory", "BC-ART-SRC:execution:child:children:child_inventory:bounds", "child"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			control := filepath.Join(root, "control")
			if err := os.MkdirAll(filepath.Join(control, "1"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(control, "1", "children"), []byte("13 13 14"), 0o600); err != nil {
				t.Fatal(err)
			}
			children, err := ownedChildrenAt(control)
			if err != nil || len(children) != 2 || children[0] != 13 || children[1] != 14 {
				t.Fatalf("healthy proc fixture=%v %v", children, err)
			}
			root = filepath.Join(root, "fault")
			if tc.name != "open" {
				if tc.name == "inventory_read" {
					if err := os.WriteFile(root, []byte("x"), 0o600); err != nil {
						t.Fatal(err)
					}
				} else if err := os.Mkdir(root, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			switch tc.name {
			case "inventory_cap":
				for n := 1; n <= 257; n++ {
					if err := os.Mkdir(filepath.Join(root, fmt.Sprint(n)), 0o700); err != nil {
						t.Fatal(err)
					}
				}
			case "name_invariant":
				if err := os.Mkdir(filepath.Join(root, "not-a-task"), 0o700); err != nil {
					t.Fatal(err)
				}
			case "children_open", "children_read", "children_cap", "pid_invariant", "child_inventory":
				if err := os.Mkdir(filepath.Join(root, "1"), 0o700); err != nil {
					t.Fatal(err)
				}
				path := filepath.Join(root, "1", "children")
				switch tc.name {
				case "children_open":
					if err := os.Symlink("children", path); err != nil {
						t.Fatal(err)
					}
				case "children_read":
					if err := os.Mkdir(path, 0o700); err != nil {
						t.Fatal(err)
					}
				default:
					text := "0"
					if tc.name == "children_cap" {
						text = strings.Repeat(" ", 65537)
					}
					if tc.name == "child_inventory" {
						var b strings.Builder
						for n := 1; n <= 4097; n++ {
							fmt.Fprintf(&b, "%d ", n)
						}
						text = b.String()
					}
					if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
						t.Fatal(err)
					}
				}
			}
			children, err = ownedChildrenAt(root)
			if children != nil || !errors.Is(err, ErrCompletionUnknown) || sourceBoundary(err) != tc.boundary {
				t.Fatalf("proc=%v %v source=%s want %s", children, err, sourceBoundary(err), tc.boundary)
			}
			t.Logf("selected=1 reached=1 asserted=1 source=%s decision=%s invariant_fixture=true", tc.boundary, tc.decision)
		})
	}
}

func artworkFixtureExecutable(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fixture-child.test")
	source, err := os.Open(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = source.Close() }() // test cleanup; subsequent assertions catch real failures
	copy, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o700)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(copy, source); err != nil {
		t.Fatal(err)
	}
	if err := copy.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func artworkLaunchCases(t *testing.T) {
	for n, tc := range []struct {
		name, boundary, decision string
		effects                  bool
	}{
		{"config_size", "BC-ART-SRC:execution:child:launch:config_size:bounds", "protocol", false},
		{"input_descriptor", "BC-ART-SRC:execution:child:launch:input_descriptor:status", "child", false},
		{"input_flags", "BC-ART-SRC:execution:child:launch:input_flags:identity", "identity", false},
		{"input_duplicate", "BC-ART-SRC:execution:child:launch:input_duplicate:status", "child", false},
		{"executable", "BC-ART-SRC:execution:child:launch:executable:read", "child", false},
		{"output_pipe", "BC-ART-SRC:execution:child:launch:output_pipe:status", "child", false},
		{"guardian_start", "BC-ART-SRC:execution:child:launch:guardian_start:status", "child", false},
		{"ready_observation", "BC-ART-SRC:execution:child:launch:ready_observation:status", "child", false},
		{"passcred_disable", "BC-ART-SRC:execution:child:launch:passcred_disable:status", "child", false},
		{"config_pipe", "BC-ART-SRC:execution:child:launch:config_pipe:status", "child", false},
		{"result_pipe", "BC-ART-SRC:execution:child:launch:result_pipe:status", "child", false},
		{"liveness_pipe", "BC-ART-SRC:execution:child:launch:liveness_pipe:status", "child", false},
		{"handoff_descriptor", "BC-ART-SRC:execution:child:launch:handoff_descriptor:status", "child", false},
		{"config_write_deadline", "BC-ART-SRC:execution:child:launch:config_write_deadline:status", "child", false},
		{"config_write", "BC-ART-SRC:execution:child:launch:config_write:write", "child", true},
		{"result_read_deadline", "BC-ART-SRC:execution:child:launch:result_read_deadline:status", "child", true},
		{"configured_ready", "BC-ART-SRC:execution:child:launch:configured_ready:identity", "child", true},
		{"startup_cancellation", "BC-ART-SRC:execution:child:launch:startup_cancellation:status", "child", true},
		{"pre_effect_wait", "BC-ART-SRC:execution:child:launch:passcred_disable:status", "child", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			control := self("env")
			control.AttemptID = AttemptID{byte(130 + n)}
			if _, err := Run(t.Context(), control); err != nil {
				t.Fatalf("healthy managed control: %v", err)
			}
			spec := self("env")
			spec.AttemptID = AttemptID{byte(160 + n)}
			fixture := launchFixture{}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			release := make(chan struct{})
			defer close(release)
			var input *os.File
			if strings.HasPrefix(tc.name, "input_") {
				var err error
				if tc.name == "input_flags" {
					input, err = os.OpenFile(os.DevNull, os.O_WRONLY, 0)
				} else {
					input, err = os.Open(os.DevNull)
				}
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = input.Close() }() // test cleanup; subsequent assertions catch real failures
				if tc.name == "input_descriptor" {
					_ = input.Close()
				}
				if tc.name == "input_duplicate" {
					fixture.fcntl = func(fd uintptr, command, arg int) (int, error) {
						if command == unix.F_DUPFD_CLOEXEC {
							return -1, unix.EMFILE
						}
						return unix.FcntlInt(fd, command, arg)
					}
				}
			}
			var configWrite, resultRead *os.File
			calls := 0
			fixture.pipe = func() (*os.File, *os.File, error) {
				calls++
				if tc.name == "output_pipe" && calls == 1 || tc.name == "config_pipe" && calls == 2 || tc.name == "result_pipe" && calls == 3 || tc.name == "liveness_pipe" && calls == 4 {
					return nil, nil, unix.EMFILE
				}
				read, write, err := os.Pipe()
				if err != nil {
					return read, write, err
				}
				if calls == 2 {
					configWrite = write
				}
				if calls == 3 {
					resultRead = read
					if tc.name == "handoff_descriptor" {
						_ = write.Close()
					}
					if tc.name == "result_read_deadline" {
						_ = read.Close()
					}
				}
				return read, write, nil
			}
			switch tc.name {
			case "config_size":
				spec.Args = make([]string, 32)
				for n := range spec.Args {
					spec.Args[n] = strings.Repeat("x", 4096)
				}
			case "executable":
				fixture.self = func() (string, error) { return "", os.ErrPermission }
			case "guardian_start":
				fixture.executable = filepath.Join(t.TempDir(), "absent")
			case "ready_observation":
				fixture.executable = artworkFixtureExecutable(t)
				if err := writeFixtureFile(fixture.executable+".startup_hold", []byte("1"), 0o600); err != nil {
					t.Fatal(err)
				}
				spec.Timeout = 300 * time.Millisecond
			case "passcred_disable":
				fixture.passcred = func(int, int, int, int) error { return unix.EPERM }
			case "pre_effect_wait":
				fixture.passcred = func(int, int, int, int) error { return unix.EPERM }
				fixture.wait = func(cmd *exec.Cmd) error { err := cmd.Wait(); <-release; return err }
			case "config_write_deadline":
				fixture.observe = func(phase string, _ int, _ context.Context) {
					if phase == "handoff" {
						_ = configWrite.Close()
					}
				}
			case "config_write":
				fixture.observe = func(phase string, pid int, owner context.Context) {
					if phase != "handoff" {
						return
					}
					fd, err := unix.PidfdOpen(pid, 0)
					if err != nil {
						t.Fatal(err)
					}
					defer func() { _ = unix.Close(fd) }() // test cleanup; subsequent assertions catch real failures
					if err := unix.PidfdSendSignal(fd, unix.SIGKILL, nil, 0); err != nil {
						t.Fatal(err)
					}
					if err := socketWait(owner, fd, unix.POLLIN); err != nil {
						t.Fatal(err)
					}
				}
			case "configured_ready":
				fixture.acceptReady = func() { _ = resultRead.Close() }
			case "startup_cancellation":
				fixture.observe = func(phase string, _ int, _ context.Context) {
					if phase == "configured" {
						cancel()
					}
				}
			}
			ctx = context.WithValue(ctx, launchFixtureKey{}, fixture)
			var in io.Reader
			if input != nil {
				in = input
			}
			var p *Proc
			var err error
			var startupResult Result
			if tc.name == "pre_effect_wait" {
				startupResult, err = Run(ctx, spec)
			} else {
				p, err = Start(ctx, spec, in)
			}
			if tc.effects {
				if err != nil || p == nil {
					t.Fatalf("post-effect refusal lost Proc: %v", err)
				}
				r, err := p.Wait()
				if !errors.Is(err, ErrCompletionUnknown) || r.Completion.State != CompletionUnknown {
					t.Fatalf("post-effect completion=%+v %v", r, err)
				}
				assertArtworkResult(t, r, err, -1, false, false, false, tc.boundary)
			} else {
				want := ErrJobUnavailable
				if tc.name == "pre_effect_wait" {
					want = ErrCompletionUnknown
				}
				if p != nil {
					p.Stop()
					t.Fatal("pre-effect refusal returned Proc")
				}
				if !errors.Is(err, want) || sourceBoundary(err) != tc.boundary {
					t.Fatalf("launch=%v source=%s want %s", err, sourceBoundary(err), tc.boundary)
				}
				if tc.name == "pre_effect_wait" {
					if errors.Is(err, ErrJobUnavailable) || startupResult.Completion != (Completion{}) {
						t.Fatalf("startup cleanup changed control outcome: %+v %v", startupResult, err)
					}
					assertArtworkResult(t, startupResult, err, 0, false, false, false, tc.boundary)
				}
			}
			t.Logf("selected=1 reached=1 asserted=1 source=%s decision=%s", tc.boundary, tc.decision)
		})
	}
}

func artworkReapCases(t *testing.T) {
	for _, tc := range []struct{ name, boundary string }{
		{"signal", "BC-ART-SRC:execution:child:reap:signal:status"},
		{"pinned_wait", "BC-ART-SRC:execution:child:reap:pinned_wait:status"},
	} {
		t.Run("reap_"+tc.name, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$", "--", "env")
			cmd.Env = []string{Marker}
			cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
			observation := nativeTreeObservation()
			observation.children = func() ([]int, error) { return []int{cmd.Process.Pid}, nil }
			observation.wait = func(pid int, _ *unix.WaitStatus, _ int, _ *unix.Rusage) (int, error) {
				if pid == -1 {
					return 0, nil
				}
				return 0, unix.EIO
			}
			if tc.name == "signal" {
				observation.signal = func(int, unix.Signal, *unix.Siginfo, int) error { return unix.EPERM }
			}
			err := reapObservedTree(t.Context(), observation)
			if !errors.Is(err, ErrCompletionUnknown) || sourceBoundary(err) != tc.boundary {
				t.Fatalf("reap=%v source=%s want %s", err, sourceBoundary(err), tc.boundary)
			}
			t.Logf("selected=1 reached=1 asserted=1 source=%s decision=child", tc.boundary)
		})
	}
}

func artworkImageOriginCases(t *testing.T) {
	var header bytes.Buffer
	if err := png.Encode(&header, image.NewGray(image.Rect(0, 0, 8193, 1))); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		data     []byte
		boundary string
	}{
		{"header", header.Bytes(), "BC-ART-SRC:execution:ingest:header:side_bounds:bounds"},
		{"decoded_invariant", []byte("ARTORIGIN"), "BC-ART-SRC:execution:ingest:decoded:side_bounds:bounds"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			decoded, format, err := ingest.Image(bytes.NewReader(tc.data))
			wrapped := fmt.Errorf("caller: %w", err)
			var refused *ingest.Error
			var source interface{ DiagnosticBoundary() string }
			if decoded != nil || format != "" || !errors.As(wrapped, &refused) || refused.Reason != "image_dimensions_invalid" || len(refused.Params) != 3 || refused.Params["width"] != "8193" || refused.Params["height"] != "1" || refused.Params["limit_side"] != "8192" {
				t.Fatalf("original image refusal=%v format=%s error=%v", decoded, format, err)
			}
			if !errors.As(wrapped, &source) || source.DiagnosticBoundary() != tc.boundary {
				t.Fatalf("origin=%v want %s", source, tc.boundary)
			}
			if err.Error() != refused.Error() {
				t.Fatalf("image origin changed original reason: %v", err)
			}
			t.Logf("selected=1 reached=1 asserted=1 source=%s decision=protocol", tc.boundary)
		})
	}
}
