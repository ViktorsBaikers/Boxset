package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func retentionRun(t *testing.T, env []string, args ...string) (int, string) {
	t.Helper()
	if len(args) > 0 && args[0] == "-bench-retain" {
		args = args[1:]
	}
	var out, errb bytes.Buffer
	status := runRetain(args, env, nil, &out, &errb)
	return status, out.String()
}

func retentionIdentityArgs(dir, attempt string) []string {
	return []string{"init", "-dir", dir, "-run", "bench-20261031T120000Z", "-attempt", attempt,
		"-image", "sha256:" + strings.Repeat("a", 64), "-inputs", strings.Repeat("b", 64),
		"-protocol", strings.Repeat("c", 64), "-fixture", strings.Repeat("d", 64),
		"-build", strings.Repeat("e", 64)}
}

func readTerminalBytes(t *testing.T, dir string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "terminal.json"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestBenchRetentionProtocol(t *testing.T) {
	// The annex expands by explicit enumeration, not a wildcard grammar. These
	// counts are the annex's declared 617 host / 95 child / 712 total leaves.
	if got := countPrefix(retentionTable, "BD-"); got != retainHostLeaves {
		t.Fatalf("host leaves = %d, want %d", got, retainHostLeaves)
	}
	if got := countPrefix(retentionTable, "BC-"); got != retainChildLeaves {
		t.Fatalf("child leaves = %d, want %d", got, retainChildLeaves)
	}
	if len(retentionTable) != retainTotalLeaves || len(retentionByID) != retainTotalLeaves {
		t.Fatalf("total/index = %d/%d, want %d", len(retentionTable), len(retentionByID), retainTotalLeaves)
	}
	for _, l := range retentionTable {
		id := l.ID()
		if len(id) > retainMaxName || strings.Count(id, ":") != 5 || !retentionDecisions[l.Decision] {
			t.Fatalf("illegal leaf %q decision %q", id, l.Decision)
		}
		if _, ok := lookupRetention(id); !ok {
			t.Fatalf("leaf %q does not resolve", id)
		}
	}
	// Both df resources are individually legal, so legal membership alone cannot
	// distinguish the concrete collision; the IDs must differ in the resource.
	configDF := "BD-STORAGE:before:config:df:backing:read"
	workDF := "BD-STORAGE:before:work:df:backing:read"
	if _, ok := lookupRetention(configDF); !ok {
		t.Fatal("config df read is not legal")
	}
	if _, ok := lookupRetention(workDF); !ok {
		t.Fatal("work df read is not legal")
	}
	if configDF == workDF {
		t.Fatal("df collision IDs are equal")
	}
	if _, ok := lookupRetention("BD-STORAGE:before:volume:df:backing:read"); ok {
		t.Fatal("undeclared resource was accepted")
	}

	dir := filepath.Join(t.TempDir(), "diag")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	attempt := strings.Repeat("f", 32)
	if status, _ := retentionRun(t, nil, retentionIdentityArgs(dir, attempt)...); status != 0 {
		t.Fatalf("init status = %d", status)
	}
	fi, err := os.Stat(dir)
	if err != nil || fi.Mode().Perm() != 0700 {
		t.Fatalf("diagnostic directory mode = %v, %v", fi.Mode(), err)
	}
	for _, name := range []string{"identity.json", "events.jsonl", "terminal.json"} {
		fi, err := os.Lstat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		st := fi.Sys().(*syscall.Stat_t)
		if !fi.Mode().IsRegular() || fi.Mode().Perm() != 0600 || st.Nlink != 1 {
			t.Fatalf("%s = %v nlink %d", name, fi.Mode(), st.Nlink)
		}
	}
	events := []string{"event", "-dir", dir,
		"-boundary", workDF, "-family", "observation", "-outcome", "failed",
		"-original-exit", "1", "-reason", "df_read_failed"}
	if status, _ := retentionRun(t, nil, events...); status != 0 {
		t.Fatalf("event status = %d", status)
	}
	body, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	line := bytes.TrimSuffix(body, []byte("\n"))
	ev, err := decodeEvent(line)
	if err != nil {
		t.Fatalf("event does not decode: %v", err)
	}
	if ev.BoundaryID != workDF || ev.Seq != 1 || ev.Resource != "work" || ev.Reason != "df_read_failed" {
		t.Fatalf("event = %+v", ev)
	}

	// An unknown lexical reason is kept only when it cannot be secret material.
	secretEnv := []string{"BOXSET_TEST_SECRET=supersecret"}
	status, _ := retentionRun(t, secretEnv, "-bench-retain", "event", "-dir", dir,
		"-boundary", configDF, "-family", "observation", "-outcome", "failed",
		"-original-exit", "1", "-reason", "supersecret")
	if status != 0 {
		t.Fatalf("secret event status = %d", status)
	}
	status, _ = retentionRun(t, nil, "-bench-retain", "event", "-dir", dir,
		"-boundary", configDF, "-family", "observation", "-outcome", "failed",
		"-original-exit", "1", "-reason", "Bad Reason")
	if status != 0 {
		t.Fatalf("malformed event status = %d", status)
	}
	body, err = os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	parts := bytes.Split(bytes.TrimSuffix(body, []byte("\n")), []byte("\n"))
	if len(parts) != 3 {
		t.Fatalf("events = %d", len(parts))
	}
	second, _ := decodeEvent(parts[1])
	third, _ := decodeEvent(parts[2])
	if second.Reason != "redacted" || third.Reason != "malformed" {
		t.Fatalf("reasons = %q/%q, want redacted/malformed", second.Reason, third.Reason)
	}

	// The terminal keeps the original cause, cleanup is separate, and a later
	// failed replacement preserves the synced bytes.
	if status, _ := retentionRun(t, nil, "-bench-retain", "terminal", "-dir", dir,
		"-state", "failed", "-generation", "1", "-primary", workDF,
		"-cleanup", configDF, "-last-stage", "before", "-last-operation", "3",
		"-child-exit", "1", "-artifact-state", "durable", "-work-state", "private_retained",
		"-published=false", "-event-count", "3"); status != 0 {
		t.Fatalf("terminal status = %d", status)
	}
	before := readTerminalBytes(t, dir)
	term, err := decodeTerminal(before)
	if err != nil {
		t.Fatalf("terminal does not decode: %v", err)
	}
	if term.State != "failed" || term.WorkState != "private_retained" || len(term.Cleanup) != 1 ||
		term.ChildExit.Unavailable || term.ChildExit.Value != 1 {
		t.Fatalf("terminal = %+v", term)
	}
	if status, _ := retentionRun(t, nil, "-bench-retain", "terminal", "-dir", dir,
		"-state", "complete", "-generation", "2", "-primary", "none",
		"-last-stage", "before", "-child-exit", "0", "-artifact-state", "durable",
		"-work-state", "removed_after_success", "-published=false", "-event-count", "3"); status == 0 {
		t.Fatal("inconsistent complete terminal was accepted")
	}
	after := readTerminalBytes(t, dir)
	if !bytes.Equal(before, after) {
		t.Fatal("failed replacement changed the previous terminal")
	}
	// A failed artifact is terminal: it keeps its primary and cannot become
	// complete, and the synced bytes are unchanged.
	if status, _ := retentionRun(t, nil, "-bench-retain", "terminal", "-dir", dir,
		"-state", "complete", "-generation", "2", "-primary", "none",
		"-last-stage", "publish", "-child-exit", "0", "-artifact-state", "durable",
		"-work-state", "removed_after_success", "-published=true", "-event-count", "3"); status == 0 {
		t.Fatal("a failed artifact became complete")
	}
	after = readTerminalBytes(t, dir)
	if !bytes.Equal(before, after) {
		t.Fatal("failed replacement changed the previous terminal")
	}
	// A complete relation is accepted from in_flight and the generation advances.
	completeDir := filepath.Join(t.TempDir(), "diag")
	if err := os.Mkdir(completeDir, 0700); err != nil {
		t.Fatal(err)
	}
	if status, _ := retentionRun(t, nil, retentionIdentityArgs(completeDir, attempt)...); status != 0 {
		t.Fatalf("complete init = %d", status)
	}
	if status, _ := retentionRun(t, nil, "-bench-retain", "terminal", "-dir", completeDir,
		"-state", "complete", "-generation", "1", "-primary", "none",
		"-last-stage", "publish", "-child-exit", "0", "-artifact-state", "durable",
		"-work-state", "removed_after_success", "-published=true", "-event-count", "0"); status != 0 {
		t.Fatalf("complete terminal status = %d", status)
	}

	// Strict artifact decoding refuses an undeclared tuple, duplicate key, null,
	// trailing data and an unknown schema.
	goodIdentity, _ := os.ReadFile(filepath.Join(dir, "identity.json"))
	if _, err := decodeIdentity(goodIdentity); err != nil {
		t.Fatalf("identity does not decode: %v", err)
	}
	for name, mutate := range map[string]func([]byte) []byte{
		"duplicate": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"schema":1`), []byte(`"schema":1,"schema":1`), 1)
		},
		"null": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"run":"bench-20261031T120000Z"`), []byte(`"run":null`), 1)
		},
		"trailing": func(b []byte) []byte { return append(append([]byte{}, b...), []byte("{}")...) },
		"schema": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"schema":1`), []byte(`"schema":2`), 1)
		},
	} {
		if _, err := decodeIdentity(mutate(goodIdentity)); err == nil {
			t.Fatalf("%s identity decoded", name)
		}
	}
	badTuple := bytes.Replace(line, []byte(workDF), []byte("BD-STORAGE:before:volume:df:backing:read"), 1)
	if _, err := decodeEvent(badTuple); err == nil {
		t.Fatal("undeclared tuple decoded")
	}

	// The nonblocking lock is the sole writer: a held descriptor refuses a second
	// writer.
	held, err := openRetainStore(dir, realRetainOps())
	if err != nil {
		t.Fatal(err)
	}
	if status, _ := retentionRun(t, nil, "-bench-retain", "event", "-dir", dir,
		"-boundary", workDF, "-family", "observation", "-outcome", "failed",
		"-original-exit", "1", "-reason", "df_read_failed"); status == 0 {
		t.Fatal("a second writer acquired a busy lock")
	}
	held.close()

	// Bounded counts: the 257th event is refused and the committed prefix stays.
	capDir := filepath.Join(t.TempDir(), "diag")
	if err := os.Mkdir(capDir, 0700); err != nil {
		t.Fatal(err)
	}
	if status, _ := retentionRun(t, nil, retentionIdentityArgs(capDir, attempt)...); status != 0 {
		t.Fatalf("cap init = %d", status)
	}
	for i := range retainMaxEvents {
		if status, _ := retentionRun(t, nil, "-bench-retain", "event", "-dir", capDir,
			"-boundary", workDF, "-family", "observation", "-outcome", "failed",
			"-original-exit", "1", "-reason", "df_read_failed"); status != 0 {
			t.Fatalf("event %d = %d", i+1, status)
		}
	}
	if status, _ := retentionRun(t, nil, "-bench-retain", "event", "-dir", capDir,
		"-boundary", workDF, "-family", "observation", "-outcome", "failed",
		"-original-exit", "1", "-reason", "df_read_failed"); status == 0 {
		t.Fatal("the 257th event was accepted")
	}
	capBody, err := os.ReadFile(filepath.Join(capDir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if got := bytes.Count(capBody, []byte("\n")); got != retainMaxEvents {
		t.Fatalf("committed events = %d, want %d", got, retainMaxEvents)
	}

	// The CLI refuses an undeclared boundary and a missing action.
	if status, _ := retentionRun(t, nil, "-bench-retain", "check", "-boundary", "BD-STORAGE:before:volume:df:backing:read"); status != 2 {
		t.Fatalf("undeclared check status = %d", status)
	}
	if status, _ := retentionRun(t, nil, "-bench-retain"); status != 2 {
		t.Fatalf("missing action status = %d", status)
	}
	if status, out := retentionRun(t, nil, "-bench-retain", "leaves"); status != 0 {
		t.Fatal("leaves failed")
	} else if got := strings.Count(out, "\n"); got != retainTotalLeaves {
		t.Fatalf("leaves printed %d, want %d", got, retainTotalLeaves)
	}
}

// TestBenchRetentionTornPrefix: a torn final event line is not a committed
// event. The reader keeps the synced prefix, refuses to append after it, and
// the terminal records the prefix count as an incomplete artifact.
func TestBenchRetentionTornPrefix(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "diag")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	attempt := strings.Repeat("a", 32)
	if status, _ := retentionRun(t, nil, retentionIdentityArgs(dir, attempt)...); status != 0 {
		t.Fatalf("init = %d", status)
	}
	workDF := "BD-STORAGE:before:work:df:backing:read"
	if status, _ := retentionRun(t, nil, "-bench-retain", "event", "-dir", dir,
		"-boundary", workDF, "-family", "observation", "-outcome", "failed",
		"-original-exit", "1", "-reason", "df_read_failed"); status != 0 {
		t.Fatalf("event = %d", status)
	}
	f, err := os.OpenFile(filepath.Join(dir, "events.jsonl"), os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"schema":1,"attempt":"` + attempt + `"`); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	// A new event is never appended after the torn suffix.
	if status, _ := retentionRun(t, nil, "-bench-retain", "event", "-dir", dir,
		"-boundary", workDF, "-family", "observation", "-outcome", "failed",
		"-original-exit", "1", "-reason", "df_read_failed"); status == 0 {
		t.Fatal("an event was appended after a torn suffix")
	}
	if status, _ := retentionRun(t, nil, "-bench-retain", "terminal", "-dir", dir,
		"-state", "failed", "-generation", "1", "-primary", workDF,
		"-last-stage", "before", "-child-exit", "1", "-artifact-state", "durable",
		"-work-state", "private_retained", "-published=false", "-event-count", "1"); status != 0 {
		t.Fatalf("torn terminal status = %d", status)
	}
	term, err := decodeTerminal(readTerminalBytes(t, dir))
	if err != nil {
		t.Fatalf("torn terminal does not decode: %v", err)
	}
	if term.ArtifactState != "incomplete" || term.EventCount != 1 {
		t.Fatalf("torn artifact = %s events=%d, want incomplete/1", term.ArtifactState, term.EventCount)
	}
	// A torn artifact never becomes a complete green journal.
	if status, _ := retentionRun(t, nil, "-bench-retain", "terminal", "-dir", dir,
		"-state", "complete", "-generation", "2", "-primary", "none",
		"-last-stage", "publish", "-child-exit", "0", "-artifact-state", "durable",
		"-work-state", "removed_after_success", "-published=true", "-event-count", "1"); status == 0 {
		t.Fatal("a torn artifact became complete")
	}
}

// TestBenchRetentionSplicedTerminal refuses a primary or cleanup event that was
// written by another attempt, so one artifact cannot borrow another's cause.
func TestBenchRetentionSplicedTerminal(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "diag")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	attempt := strings.Repeat("a", 32)
	if status, _ := retentionRun(t, nil, retentionIdentityArgs(dir, attempt)...); status != 0 {
		t.Fatalf("init = %d", status)
	}
	workDF := "BD-STORAGE:before:work:df:backing:read"
	if status, _ := retentionRun(t, nil, "-bench-retain", "event", "-dir", dir,
		"-boundary", workDF, "-family", "observation", "-outcome", "failed",
		"-original-exit", "1", "-reason", "df_read_failed"); status != 0 {
		t.Fatalf("event = %d", status)
	}
	body, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	ev, err := decodeEvent(bytes.TrimSuffix(body, []byte("\n")))
	if err != nil {
		t.Fatal(err)
	}
	eventJSON, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	other := strings.Repeat("b", 32)
	foreign := bytes.Replace(eventJSON, []byte(attempt), []byte(other), 1)
	base := retainTerminal{Schema: retainSchema, Attempt: attempt, Generation: 1, State: "failed",
		LastStage: "before", ChildExit: exitValue{Value: 1}, ArtifactState: "durable",
		WorkState: "private_retained", EventCount: 1}
	for name, primary := range map[string]json.RawMessage{
		"primary": eventJSON,
		"cleanup": json.RawMessage(eventJSON),
	} {
		term := base
		if name == "primary" {
			term.Primary = json.RawMessage(foreign)
		} else {
			term.Primary = json.RawMessage(`"none"`)
			term.Cleanup = []json.RawMessage{json.RawMessage(foreign)}
		}
		data, err := json.Marshal(term)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := decodeTerminal(data); err == nil {
			t.Fatalf("%s accepted an event from another attempt", name)
		}
		_ = primary
	}
}

// TestBenchRetentionDiagnosticRun drives the diagnostic mode through run(), the
// entry point that receives the injected stdin.
func TestBenchRetentionDiagnosticRun(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "diag")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	attempt := strings.Repeat("a", 32)
	if status, _ := retentionRun(t, nil, retentionIdentityArgs(dir, attempt)...); status != 0 {
		t.Fatalf("init = %d", status)
	}
	d := retainDiagnostic{Schema: retainSchema, Attempt: attempt, Run: "bench-20261031T120000Z",
		Image: "sha256:" + strings.Repeat("a", 64), Inputs: strings.Repeat("b", 64),
		Protocol: strings.Repeat("c", 64), Fixture: strings.Repeat("d", 64),
		Build: strings.Repeat("e", 64), State: "failed", Stage: "before",
		Operation: 1, Completed: 1, ChildExit: exitValue{Value: 1},
		Failure: json.RawMessage(`{"boundary_id":"BC-START:execution:worker:launch:production_binary:status","reason":"observation_failed"}`)}
	data, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	status := run([]string{"-bench-retain", "diagnostic", "-dir", dir, "-child-exit", "1"}, nil,
		bytes.NewReader(data), &out)
	if status != 0 {
		t.Fatalf("diagnostic status = %d", status)
	}
	const want = "BC-START:execution:worker:launch:production_binary:status"
	if got := strings.TrimSpace(out.String()); got != want {
		t.Fatalf("diagnostic leaf = %q", got)
	}
	body, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	ev, err := decodeEvent(bytes.TrimSuffix(body, []byte("\n")))
	if err != nil {
		t.Fatal(err)
	}
	if ev.Family != "child" || ev.OriginalExit != 1 || ev.BoundaryID != want {
		t.Fatalf("diagnostic event = %+v", ev)
	}
	// A child-controlled envelope can never name a host seam.
	hostile := d
	hostile.Failure = json.RawMessage(`{"boundary_id":"BD-STORAGE:before:work:df:backing:read","reason":"df_read_failed"}`)
	hostileData, err := json.Marshal(hostile)
	if err != nil {
		t.Fatal(err)
	}
	if status := run([]string{"-bench-retain", "diagnostic", "-dir", dir, "-child-exit", "1"}, nil,
		bytes.NewReader(hostileData), &out); status == 0 {
		t.Fatal("a host-family child leaf was accepted")
	}
	// A malformed envelope is refused, not guessed.
	if status := run([]string{"-bench-retain", "diagnostic", "-dir", dir, "-child-exit", "1"}, nil,
		bytes.NewReader([]byte("{}")), &out); status == 0 {
		t.Fatal("a malformed diagnostic was accepted")
	}
}

// TestBenchRetentionIdentityAndExit covers the value forms the shell writes.
func TestBenchRetentionIdentityAndExit(t *testing.T) {
	for _, tc := range []struct {
		text string
		want exitValue
		ok   bool
	}{
		{"0", exitValue{Value: 0}, true},
		{"255", exitValue{Value: 255}, true},
		{"unavailable", exitValue{Unavailable: true}, true},
		{"256", exitValue{}, false},
		{"-1", exitValue{}, false},
		{"01", exitValue{}, false},
		{"", exitValue{}, false},
	} {
		got, err := parseExit(tc.text)
		if (err == nil) != tc.ok || got != tc.want {
			t.Fatalf("parseExit(%q) = %+v, %v", tc.text, got, err)
		}
	}
	if !validRetainRun("bench-20261031T120000Z") || validRetainRun("bench-20261331T120000Z") {
		t.Fatal("run-name validation drifted")
	}
	if !validRetainImage("sha256:"+strings.Repeat("a", 64)) || validRetainImage("sha256:"+strings.Repeat("A", 64)) {
		t.Fatal("image validation drifted")
	}
	if !validRetainReason("df_read_failed") || validRetainReason("DF") || validRetainReason("a-b") {
		t.Fatal("reason validation drifted")
	}
	if !json.Valid([]byte(`"none"`)) {
		t.Fatal("json")
	}
}

// TestBenchRetentionRootedWriter: the held root is the only place a write can
// land. A renamed directory with a decoy at the old name receives nothing, and
// a hardlinked event file is refused rather than appended through.
func TestBenchRetentionRootedWriter(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "diag")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	status, _ := retentionRun(t, nil, retentionIdentityArgs(dir, strings.Repeat("a", 32))...)
	if status != 0 {
		t.Fatalf("init = %d", status)
	}
	store, err := openRetainStore(dir, realRetainOps())
	if err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(base, "moved")
	decoy := filepath.Join(base, "decoy")
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(decoy, 0700); err != nil {
		t.Fatal(err)
	}
	if err := store.create("substitution", []byte("held"), retainLeaves{
		write: "BD-RETAIN-FINAL:retention:terminal:write:complete_snapshot:write"}); err != nil {
		t.Fatalf("write through the held root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(decoy, "substitution")); !os.IsNotExist(err) {
		t.Fatal("a write landed below the substituted name")
	}
	if _, err := os.Stat(filepath.Join(moved, "substitution")); err != nil {
		t.Fatal("the held root did not receive the write")
	}
	// A hardlinked event file is refused before any byte is appended.
	if err := os.Remove(filepath.Join(moved, "events.jsonl")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(moved, "identity.json"), filepath.Join(moved, "events.jsonl")); err != nil {
		t.Fatal(err)
	}
	if err := store.appendEvent(retainEvent{Schema: retainSchema, Attempt: strings.Repeat("a", 32),
		BoundaryID: "BD-STORAGE:before:config:df:backing:read", Stage: "before", Resource: "config",
		Emitter: "df", Predicate: "backing", Check: "read", Family: "observation", Outcome: "failed",
		Reason: "df_read_failed"}); err == nil {
		t.Fatal("a hardlinked event file was appended through")
	}
	store.close()
}

// TestBenchRetentionDurabilityLeaves reaches every helper-owned leaf through
// the writer. The six delegated Sync/Rename leaves use an injected operation;
// the remaining writer faults use the same test-supplied operation seam because
// no unprivileged environment produces them. Production wires the real
// operations; no fault flag or package state exists.
func TestBenchRetentionDurabilityLeaves(t *testing.T) {
	const (
		artifactOpen          = "BD-ARTIFACT:prepare:diagnostics:open:rooted_owner:identity"
		artifactIdentityWrite = "BD-ARTIFACT:prepare:diagnostics:initialize:identity:write"
		identitySync          = "BD-ARTIFACT:prepare:diagnostics:initialize:identity:sync"
		artifactTerminalWrite = "BD-ARTIFACT:prepare:diagnostics:initialize:terminal:write"
		terminalSync          = "BD-ARTIFACT:prepare:diagnostics:initialize:terminal:sync"
		lockLeaf              = "BD-RETAIN-WRITE:retention:diagnostics:lock:sole_writer:status"
		openRead              = "BD-RETAIN-WRITE:retention:diagnostics:open:same_root:read"
		openIdentity          = "BD-RETAIN-WRITE:retention:diagnostics:open:same_root:identity"
		eventShape            = "BD-RETAIN-WRITE:retention:events:validate:incoming:shape"
		eventBounds           = "BD-RETAIN-WRITE:retention:events:validate:incoming:bounds"
		appendWrite           = "BD-RETAIN-WRITE:retention:events:append:complete_record:write"
		appendStatus          = "BD-RETAIN-WRITE:retention:events:append:complete_record:status"
		eventsSync            = "BD-RETAIN-SYNC:retention:events:sync:committed_prefix:sync"
		partCreate            = "BD-RETAIN-FINAL:retention:terminal:create:private_part:write"
		partIdentity          = "BD-RETAIN-FINAL:retention:terminal:create:private_part:identity"
		terminalWrite         = "BD-RETAIN-FINAL:retention:terminal:write:complete_snapshot:write"
		terminalBounds        = "BD-RETAIN-FINAL:retention:terminal:write:complete_snapshot:bounds"
		stagedSync            = "BD-RETAIN-SYNC:retention:terminal:sync:staged_file:sync"
		renameLeaf            = "BD-RETAIN-FINAL:retention:terminal:rename:snapshot:status"
		dirSync               = "BD-RETAIN-SYNC:retention:diagnostics:sync:directory:sync"
		finalRelation         = "BD-RETAIN-FINAL:retention:terminal:validate:final_relation:identity"
	)
	want := []string{artifactOpen, artifactIdentityWrite, identitySync, artifactTerminalWrite,
		terminalSync, lockLeaf, openRead, openIdentity, eventShape, eventBounds, appendWrite,
		appendStatus, eventsSync, partCreate, partIdentity, terminalWrite, terminalBounds,
		stagedSync, renameLeaf, dirSync, finalRelation}
	if len(want) != 21 {
		t.Fatalf("helper leaf inventory = %d, want 21", len(want))
	}
	for _, leaf := range want {
		if _, ok := lookupRetention(leaf); !ok {
			t.Fatalf("helper leaf %q is not legal", leaf)
		}
	}
	attempt := strings.Repeat("a", 32)
	id := retainIdentity{Schema: retainSchema, Run: "bench-20261031T120000Z", Attempt: attempt,
		Image: "sha256:" + strings.Repeat("b", 64), Inputs: strings.Repeat("c", 64),
		Protocol: strings.Repeat("d", 64), Fixture: strings.Repeat("e", 64), Build: strings.Repeat("f", 64)}
	const workDF = "BD-STORAGE:before:work:df:backing:read"
	event := retainEvent{Schema: retainSchema, BoundaryID: workDF,
		Stage: "before", Resource: "work", Emitter: "df", Predicate: "backing", Check: "read",
		Family: "observation", Outcome: "unavailable", Reason: "df_read_failed"}
	terminal := retainTerminal{Schema: retainSchema, Generation: 1, State: "failed",
		Primary: json.RawMessage(`"none"`), Cleanup: []json.RawMessage{}, LastStage: "prepare",
		ChildExit: exitValue{Unavailable: true}, ArtifactState: "durable",
		WorkState: "private_retained", Published: false, EventCount: 0}
	realOps := realRetainOps()
	failingSync := func(name string) retainOps {
		return retainOps{
			write: realOps.write,
			sync: func(f *os.File) error {
				if f.Name() == name || filepath.Base(f.Name()) == name {
					return errors.New("injected sync")
				}
				return realOps.sync(f)
			},
			renameAt: realOps.renameAt,
		}
	}
	failingRename := retainOps{
		write:    realOps.write,
		sync:     realOps.sync,
		renameAt: func(int, string, int, string) error { return errors.New("injected rename") },
	}
	failingWrite := func(err error) retainOps {
		return retainOps{
			write: func(*os.File, []byte) (int, error) { return 0, err },
			sync:  realOps.sync, renameAt: realOps.renameAt,
		}
	}
	failingPartVerify := retainOps{
		write: realOps.write,
		sync:  realOps.sync, renameAt: realOps.renameAt,
		verify: func(name string, _ syscall.Stat_t, _ os.FileMode) error {
			if filepath.Base(name) == "terminal.json.part" {
				return errors.New("injected part identity")
			}
			return nil
		},
	}
	reached := make(map[string]bool, len(want))
	check := func(target string, err error) {
		if err == nil {
			t.Fatalf("%s: no failure", target)
		}
		if got := retainReachedLeaf(err); got != target {
			t.Fatalf("%s: reached %q (%v)", target, got, err)
		}
		reached[target] = true
	}
	newDir := func() string {
		dir := filepath.Join(t.TempDir(), "diag")
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	initReal := func(dir string) {
		if err := initRetention(dir, id, realOps); err != nil {
			t.Fatalf("init: %v", err)
		}
	}
	writeEvents := func(dir string, n int) {
		var b strings.Builder
		for i := 1; i <= n; i++ {
			e := event
			e.Attempt = attempt
			e.Seq = int64(i)
			b.Write(encodeJSON(e))
			b.WriteByte('\n')
		}
		if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), []byte(b.String()), 0600); err != nil {
			t.Fatal(err)
		}
	}

	// Artifact bootstrap: the held root and the initial files.
	openDir := newDir()
	if err := os.Chmod(openDir, 0755); err != nil {
		t.Fatal(err)
	}
	check(artifactOpen, initRetention(openDir, id, realOps))
	pre := newDir()
	if err := os.WriteFile(filepath.Join(pre, "identity.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	check(artifactIdentityWrite, initRetention(pre, id, realOps))
	check(identitySync, initRetention(newDir(), id, failingSync("identity.json")))
	writeDir := newDir()
	s, err := openRetainStore(writeDir, failingWrite(errors.New("injected write")))
	if err != nil {
		t.Fatal(err)
	}
	check(artifactTerminalWrite, s.replace("terminal.json", encodeJSON(terminal), retainLeaves{
		create: partCreate, write: artifactTerminalWrite, identity: partIdentity,
		sync: terminalSync, rename: artifactTerminalWrite}))
	s.close()
	check(terminalSync, initRetention(newDir(), id, failingSync("terminal.json.part")))

	// Retained writer: lock, held root and the event tuple/bounds.
	lockDir := newDir()
	initReal(lockDir)
	held, err := openRetainStore(lockDir, realOps)
	if err != nil {
		t.Fatal(err)
	}
	check(lockLeaf, appendRetention(lockDir, event, nil, realOps))
	held.close()
	check(openRead, appendRetention(filepath.Join(t.TempDir(), "missing"), event, nil, realOps))
	rootDir := newDir()
	if err := os.Chmod(rootDir, 0755); err != nil {
		t.Fatal(err)
	}
	check(openIdentity, appendRetention(rootDir, event, nil, realOps))
	// A substituted artifact file is a same-root identity failure, not an
	// unavailable read: a changed mode and a hardlinked journal both qualify.
	subDir := newDir()
	initReal(subDir)
	if err := os.Chmod(filepath.Join(subDir, "identity.json"), 0644); err != nil {
		t.Fatal(err)
	}
	check(openIdentity, appendRetention(subDir, event, nil, realOps))
	linkDir := newDir()
	initReal(linkDir)
	if err := os.Remove(filepath.Join(linkDir, "events.jsonl")); err != nil {
		t.Fatal(err)
	}
	journal := filepath.Join(t.TempDir(), "events.jsonl")
	if err := os.WriteFile(journal, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(journal, filepath.Join(linkDir, "events.jsonl")); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]uint64{"events.jsonl": 2, "identity.json": 1, "terminal.json": 1} {
		fi, err := os.Lstat(filepath.Join(linkDir, name))
		if err != nil {
			t.Fatal(err)
		}
		if st := fi.Sys().(*syscall.Stat_t); uint64(st.Nlink) != want {
			t.Fatalf("%s nlink = %d, want %d", name, st.Nlink, want)
		}
	}
	check(openIdentity, appendRetention(linkDir, event, nil, realOps))
	shapeDir := newDir()
	initReal(shapeDir)
	bad := event
	bad.BoundaryID = "BD-STORAGE:before:volume:df:backing:read"
	check(eventShape, appendRetention(shapeDir, bad, nil, realOps))
	boundsDir := newDir()
	initReal(boundsDir)
	writeEvents(boundsDir, retainMaxEvents)
	check(eventBounds, appendRetention(boundsDir, event, nil, realOps))
	// The cap is decided before the incoming event is validated: an invalid
	// event against a full journal is still the declared bounds leaf.
	check(eventBounds, appendRetention(boundsDir, bad, nil, realOps))
	// An oversized journal and an oversized record line are the same bounds
	// leaf, never the shape leaf of a record that cannot be decoded.
	hugeDir := newDir()
	initReal(hugeDir)
	if err := os.WriteFile(filepath.Join(hugeDir, "events.jsonl"),
		bytes.Repeat([]byte("x"), retainMaxEventsBytes+1), 0600); err != nil {
		t.Fatal(err)
	}
	check(eventBounds, appendRetention(hugeDir, event, nil, realOps))
	longDir := newDir()
	initReal(longDir)
	if err := os.WriteFile(filepath.Join(longDir, "events.jsonl"),
		append(bytes.Repeat([]byte("x"), retainMaxRecord), '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	check(eventBounds, appendRetention(longDir, event, nil, realOps))
	appendDir := newDir()
	initReal(appendDir)
	as, err := openRetainStore(appendDir, failingWrite(errors.New("injected write")))
	if err != nil {
		t.Fatal(err)
	}
	appendEventWithAttempt := event
	appendEventWithAttempt.Attempt = attempt
	check(appendWrite, as.appendEvent(appendEventWithAttempt))
	as.close()
	deadlineDir := newDir()
	initReal(deadlineDir)
	ds, err := openRetainStore(deadlineDir, failingWrite(errRetainDeadline))
	if err != nil {
		t.Fatal(err)
	}
	check(appendStatus, ds.appendEvent(appendEventWithAttempt))
	ds.close()
	dir := newDir()
	initReal(dir)
	check(eventsSync, appendRetention(dir, event, nil, failingSync("events.jsonl")))

	// Terminal replacement: part create, part identity, write, bounds and the
	// final relation.
	partDir := newDir()
	initReal(partDir)
	if err := os.Mkdir(filepath.Join(partDir, "terminal.json.part"), 0700); err != nil {
		t.Fatal(err)
	}
	check(partCreate, finalizeRetention(partDir, terminal, realOps))
	identDir := newDir()
	initReal(identDir)
	check(partIdentity, finalizeRetention(identDir, terminal, failingPartVerify))
	termDir := newDir()
	initReal(termDir)
	check(terminalWrite, finalizeRetention(termDir, terminal, failingWrite(errors.New("injected write"))))
	boundsTerm := terminal
	boundsTerm.EventCount = 1
	for range 64 {
		boundsTerm.Cleanup = append(boundsTerm.Cleanup, mapPrimary(workDF))
	}
	boundsTermDir := newDir()
	initReal(boundsTermDir)
	writeEvents(boundsTermDir, 1)
	check(terminalBounds, finalizeRetention(boundsTermDir, boundsTerm, realOps))
	relationDir := newDir()
	initReal(relationDir)
	badTerm := terminal
	badTerm.Generation = 2
	check(finalRelation, finalizeRetention(relationDir, badTerm, realOps))
	dir = newDir()
	initReal(dir)
	check(stagedSync, finalizeRetention(dir, terminal, failingSync("terminal.json.part")))
	dir = newDir()
	initReal(dir)
	check(dirSync, finalizeRetention(dir, terminal, failingSync(dir)))
	dir = newDir()
	initReal(dir)
	check(renameLeaf, finalizeRetention(dir, terminal, failingRename))

	missing, extra := 0, 0
	for _, leaf := range want {
		if !reached[leaf] {
			missing++
		}
	}
	for leaf := range reached {
		found := false
		for _, leafWant := range want {
			if leaf == leafWant {
				found = true
			}
		}
		if !found {
			extra++
		}
	}
	fmt.Printf("BENCH-RETENTION-DURABILITY-PASS reached=%d missing=%d extra=%d\n", len(reached), missing, extra)
	if missing != 0 || extra != 0 || len(reached) != len(want) {
		t.Fatalf("reached=%d missing=%d extra=%d want=%d", len(reached), missing, extra, len(want))
	}
}
