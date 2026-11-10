package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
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
	// The annex expands by explicit enumeration, not a wildcard grammar. The
	// original 617 host / 95 child / 712 map stays literal; the pending
	// predecessor retirement adds exactly one host leaf.
	original, err := parseRetentionRows(retentionMapTSV)
	if err != nil {
		t.Fatal(err)
	}
	originalLeaves, err := expandRetention(original)
	if err != nil {
		t.Fatal(err)
	}
	if len(originalLeaves) != 712 || countPrefix(originalLeaves, "BD-") != 617 || countPrefix(originalLeaves, "BC-") != 95 {
		t.Fatalf("original map = %d/%d/%d, want 712/617/95", len(originalLeaves),
			countPrefix(originalLeaves, "BD-"), countPrefix(originalLeaves, "BC-"))
	}
	for _, leaf := range originalLeaves {
		if got, ok := lookupRetention(leaf.ID()); !ok || got != leaf {
			t.Fatalf("original leaf lost or changed: %+v", leaf)
		}
	}
	if got := countPrefix(retentionTable, "BD-"); got != retainHostLeaves {
		t.Fatalf("host leaves = %d, want %d", got, retainHostLeaves)
	}
	if got := countPrefix(retentionTable, "BC-"); got != retainChildLeaves {
		t.Fatalf("child leaves = %d, want %d", got, retainChildLeaves)
	}
	if len(retentionTable) != retainTotalLeaves || len(retentionByID) != retainTotalLeaves {
		t.Fatalf("total/index = %d/%d, want %d", len(retentionTable), len(retentionByID), retainTotalLeaves)
	}
	if leaf, ok := lookupRetention("BD-RETAIN-FINAL:retention:terminal:unlink:pending_predecessor:status"); !ok || leaf.Decision != "retain" {
		t.Fatalf("pending predecessor unlink = %+v, %v", leaf, ok)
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
	completeBefore := readTerminalBytes(t, completeDir)
	if status, _ := retentionRun(t, nil, "-bench-retain", "terminal", "-dir", completeDir,
		"-state", "complete", "-generation", "1", "-primary", "none",
		"-last-stage", "publish", "-child-exit", "0", "-artifact-state", "durable",
		"-work-state", "removed_after_success", "-published=true", "-event-count", "0"); status != 0 {
		t.Fatalf("complete terminal status = %d", status)
	}
	// The final successor keeps its predecessor in part byte-identical to the
	// terminal it replaced, and a second finalize refuses without touching
	// either surviving body.
	const completeRelation = "BD-RETAIN-FINAL:retention:terminal:validate:final_relation:identity"
	finalPart, err := os.ReadFile(filepath.Join(completeDir, "terminal.json.part"))
	if err != nil {
		t.Fatalf("final predecessor part: %v", err)
	}
	if !bytes.Equal(finalPart, completeBefore) {
		t.Fatal("final successor part is not the exact predecessor")
	}
	finalPredecessor, err := decodeTerminal(finalPart)
	if err != nil || finalPredecessor.Generation != 0 || finalPredecessor.State != "in_flight" ||
		finalPredecessor.Attempt != attempt || string(finalPredecessor.Primary) != `"none"` ||
		len(finalPredecessor.Cleanup) != 0 || !finalPredecessor.ChildExit.Unavailable {
		t.Fatalf("final predecessor = %+v, %v", finalPredecessor, err)
	}
	completeAfter := readTerminalBytes(t, completeDir)
	refuseErr := finalizeRetention(completeDir, retainTerminal{Schema: retainSchema, Attempt: attempt,
		Generation: 2, State: "failed", Primary: json.RawMessage(`"none"`), Cleanup: []json.RawMessage{},
		LastStage: "publish", ChildExit: exitValue{Unavailable: true}, ArtifactState: "durable",
		WorkState: "private_retained", EventCount: 0}, realRetainOps())
	if refuseErr == nil || retainReachedLeaf(refuseErr) != completeRelation {
		t.Fatalf("second finalize reached %q (%v), want %q", retainReachedLeaf(refuseErr), refuseErr, completeRelation)
	}
	if !bytes.Equal(completeAfter, readTerminalBytes(t, completeDir)) {
		t.Fatal("second finalize mutated the final terminal")
	}
	if again, err := os.ReadFile(filepath.Join(completeDir, "terminal.json.part")); err != nil || !bytes.Equal(again, finalPart) {
		t.Fatal("second finalize mutated the final predecessor")
	}
	// The failed and interrupted final states keep the same exact predecessor
	// part and refuse a second finalize without touching either surviving body.
	for _, state := range []string{"failed", "interrupted"} {
		siblingDir := filepath.Join(t.TempDir(), "diag")
		if err := os.Mkdir(siblingDir, 0700); err != nil {
			t.Fatal(err)
		}
		if status, _ := retentionRun(t, nil, retentionIdentityArgs(siblingDir, attempt)...); status != 0 {
			t.Fatalf("%s init = %d", state, status)
		}
		siblingBefore := readTerminalBytes(t, siblingDir)
		if status, _ := retentionRun(t, nil, "-bench-retain", "terminal", "-dir", siblingDir,
			"-state", state, "-generation", "1", "-primary", "none",
			"-last-stage", "publish", "-artifact-state", "durable",
			"-work-state", "private_retained", "-published=false", "-event-count", "0"); status != 0 {
			t.Fatalf("%s terminal status = %d", state, status)
		}
		siblingPart, err := os.ReadFile(filepath.Join(siblingDir, "terminal.json.part"))
		if err != nil {
			t.Fatalf("%s predecessor part: %v", state, err)
		}
		if !bytes.Equal(siblingPart, siblingBefore) {
			t.Fatalf("%s successor part is not the exact predecessor", state)
		}
		siblingPredecessor, err := decodeTerminal(siblingPart)
		if err != nil || siblingPredecessor.Generation != 0 || siblingPredecessor.State != "in_flight" ||
			siblingPredecessor.Attempt != attempt || string(siblingPredecessor.Primary) != `"none"` ||
			len(siblingPredecessor.Cleanup) != 0 || !siblingPredecessor.ChildExit.Unavailable {
			t.Fatalf("%s predecessor = %+v, %v", state, siblingPredecessor, err)
		}
		siblingAfter := readTerminalBytes(t, siblingDir)
		siblingErr := finalizeRetention(siblingDir, retainTerminal{Schema: retainSchema, Attempt: attempt,
			Generation: 2, State: "failed", Primary: json.RawMessage(`"none"`), Cleanup: []json.RawMessage{},
			LastStage: "publish", ChildExit: exitValue{Unavailable: true}, ArtifactState: "durable",
			WorkState: "private_retained", EventCount: 0}, realRetainOps())
		if siblingErr == nil || retainReachedLeaf(siblingErr) != completeRelation {
			t.Fatalf("%s second finalize reached %q (%v), want %q", state, retainReachedLeaf(siblingErr), siblingErr, completeRelation)
		}
		if !bytes.Equal(siblingAfter, readTerminalBytes(t, siblingDir)) {
			t.Fatalf("%s second finalize mutated the final terminal", state)
		}
		if again, err := os.ReadFile(filepath.Join(siblingDir, "terminal.json.part")); err != nil || !bytes.Equal(again, siblingPart) {
			t.Fatalf("%s second finalize mutated the final predecessor", state)
		}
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
		Failure: json.RawMessage(`{"boundary_id":"BC-START:execution:worker:launch:production_binary:status","stage":"execution","resource":"worker","emitter":"launch","predicate":"production_binary","check":"status","reason":"observation_failed"}`)}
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
	if ev.Family != "child" || ev.OriginalExit != 1 || ev.BoundaryID != want ||
		ev.Stage != "execution" || ev.Resource != "worker" || ev.Emitter != "launch" ||
		ev.Predicate != "production_binary" || ev.Check != "status" || ev.Reason != "observation_failed" ||
		ev.Operation != 1 || ev.Completed != 1 || !ev.ProducerExit.Unavailable || !ev.SinkExit.Unavailable {
		t.Fatalf("diagnostic event = %+v", ev)
	}
	// A child-controlled envelope can never name a host seam.
	hostile := d
	hostile.Failure = json.RawMessage(`{"boundary_id":"BD-STORAGE:before:work:df:backing:read","stage":"before","resource":"work","emitter":"df","predicate":"backing","check":"read","reason":"df_read_failed"}`)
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
	// A legal child token equal to a selected secret never reaches the journal.
	secret := "supersecret"
	secretInput := d
	secretInput.Failure = json.RawMessage(strings.Replace(string(d.Failure),
		`"reason":"observation_failed"`, `"reason":"`+secret+`"`, 1))
	secretData, err := json.Marshal(secretInput)
	if err != nil {
		t.Fatal(err)
	}
	var secOut, secErr bytes.Buffer
	if status := runRetain([]string{"diagnostic", "-dir", dir, "-child-exit", "1"},
		[]string{"BOXSET_TEST_SECRET=" + secret}, bytes.NewReader(secretData), &secOut, &secErr); status != 0 ||
		secOut.String() != want+"\n" || secErr.Len() != 0 {
		t.Fatalf("selected-secret envelope = %d %q %q", status, secOut.String(), secErr.String())
	}
	secretJournal, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	secretLines := bytes.Split(bytes.TrimSuffix(secretJournal, []byte("\n")), []byte("\n"))
	secretEvent, err := decodeEvent(secretLines[len(secretLines)-1])
	if err != nil || secretEvent.Reason != "redacted" || secretEvent.BoundaryID != want {
		t.Fatalf("selected-secret event = %+v, %v", secretEvent, err)
	}
	if bytes.Contains(secretJournal, []byte(secret)) {
		t.Fatal("a selected secret was retained")
	}
}

// TestBenchRetentionDiagnosticStrict proves the canonical decoder accepts only
// a complete seven-key child failure and refuses every malformed or
// component-disagreeing envelope without mutating the retained artifact.
func TestBenchRetentionDiagnosticStrict(t *testing.T) {
	const failure = `{"boundary_id":"BC-RESOURCES:execution:parent_proc:io_start:io_file:read","stage":"execution","resource":"parent_proc","emitter":"io_start","predicate":"io_file","check":"read","reason":"read_failed"}`
	d := retainDiagnostic{Schema: retainSchema, Attempt: strings.Repeat("a", 32), Run: "bench-20261031T120000Z",
		Image: "sha256:" + strings.Repeat("a", 64), Inputs: strings.Repeat("b", 64),
		Protocol: strings.Repeat("c", 64), Fixture: strings.Repeat("d", 64), Build: strings.Repeat("e", 64),
		State: "failed", Stage: "execution", Operation: 7, Completed: 3,
		ChildExit: exitValue{Value: 7}, Failure: json.RawMessage(failure)}
	cases := []struct{ name, failure, suffix, want string }{
		{"full", failure, "", ""},
		{"compact", `{"boundary_id":"BC-RESOURCES:execution:parent_proc:io_start:io_file:read","reason":"read_failed"}`, "", "shape"},
		{"extra", strings.Replace(failure, `"reason":`, `"extra":"x","reason":`, 1), "", "shape"},
		{"unknown_id", strings.ReplaceAll(failure, "io_file", "unknown"), "", "shape"},
		{"duplicate", strings.Replace(failure, `"reason":`, `"reason":"x","reason":`, 1), "", "shape"},
		{"trailing", failure, " {}", "shape"},
		{"cap", failure, strings.Repeat(" ", 8193), "shape"},
		{"foreign", failure, "", "identity"},
	}
	for _, field := range []string{"boundary_id", "stage", "resource", "emitter", "predicate", "check", "reason"} {
		for _, variant := range []string{"missing", "null", "number", "disagreement"} {
			var changed map[string]json.RawMessage
			if err := json.Unmarshal([]byte(failure), &changed); err != nil {
				t.Fatal(err)
			}
			switch variant {
			case "missing":
				delete(changed, field)
			case "null":
				changed[field] = json.RawMessage("null")
			case "number":
				changed[field] = json.RawMessage("1")
			case "disagreement":
				changed[field] = json.RawMessage(`"wrong"`)
				if field == "reason" {
					changed[field] = json.RawMessage(`"Bad Reason"`)
				}
			}
			raw, err := json.Marshal(changed)
			if err != nil {
				t.Fatal(err)
			}
			want := "shape"
			if variant == "disagreement" && field != "boundary_id" && field != "reason" {
				want = "identity"
			}
			cases = append(cases, struct{ name, failure, suffix, want string }{field + "/" + variant, string(raw), "", want})
		}
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "diag")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			if status, _ := retentionRun(t, nil, retentionIdentityArgs(dir, d.Attempt)...); status != 0 {
				t.Fatalf("init = %d", status)
			}
			input := d
			input.Failure = json.RawMessage(tc.failure)
			if tc.name == "foreign" {
				input.Attempt = strings.Repeat("b", 32)
			}
			data, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			before := readTerminalBytes(t, dir)
			var out, errb bytes.Buffer
			status := runRetain([]string{"diagnostic", "-dir", dir, "-child-exit", "7"}, nil,
				strings.NewReader(string(data)+tc.suffix), &out, &errb)
			if tc.want == "" {
				if status != 0 || out.String() != "BC-RESOURCES:execution:parent_proc:io_start:io_file:read\n" {
					t.Fatalf("full envelope = %d %q %q", status, out.String(), errb.String())
				}
				journal, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
				if err != nil {
					t.Fatal(err)
				}
				ev, err := decodeEvent(bytes.TrimSpace(journal))
				if err != nil || ev.Stage != "execution" || ev.Resource != "parent_proc" || ev.Emitter != "io_start" ||
					ev.Predicate != "io_file" || ev.Check != "read" || ev.Reason != "read_failed" || ev.OriginalExit != 7 ||
					ev.Operation != 7 || ev.Completed != 3 || !ev.ProducerExit.Unavailable || !ev.SinkExit.Unavailable {
					t.Fatalf("event = %+v, %v", ev, err)
				}
			} else {
				if status != 1 || out.Len() != 0 || errb.String() != "retention: BD-CHILD-DIAG:diagnostic:child_envelope:validate:canonical:"+tc.want+"\n" {
					t.Fatalf("refusal = %d %q %q", status, out.String(), errb.String())
				}
				journal, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
				if err != nil || len(journal) != 0 || !bytes.Equal(before, readTerminalBytes(t, dir)) {
					t.Fatalf("refused envelope mutated artifact: %q %v", journal, err)
				}
			}
		})
	}
	outer := []struct {
		name   string
		mutate func(*retainDiagnostic)
		want   string
	}{
		{"outer/schema", func(x *retainDiagnostic) { x.Schema = retainSchema + 1 }, "shape"},
		{"outer/attempt", func(x *retainDiagnostic) { x.Attempt = strings.Repeat("b", 32) }, "identity"},
		{"outer/run", func(x *retainDiagnostic) { x.Run = "bench-20261031T120001Z" }, "identity"},
		{"outer/image", func(x *retainDiagnostic) { x.Image = "sha256:" + strings.Repeat("b", 64) }, "identity"},
		{"outer/inputs", func(x *retainDiagnostic) { x.Inputs = strings.Repeat("c", 64) }, "identity"},
		{"outer/protocol", func(x *retainDiagnostic) { x.Protocol = strings.Repeat("d", 64) }, "identity"},
		{"outer/fixture", func(x *retainDiagnostic) { x.Fixture = strings.Repeat("e", 64) }, "identity"},
		{"outer/build", func(x *retainDiagnostic) { x.Build = strings.Repeat("f", 64) }, "identity"},
		{"outer/stage", func(x *retainDiagnostic) { x.Stage = "unknown" }, "shape"},
		{"outer/operation", func(x *retainDiagnostic) { x.Operation = retainMaxOperation + 1 }, "shape"},
		{"outer/completed", func(x *retainDiagnostic) { x.Completed = -1 }, "shape"},
		{"outer/state", func(x *retainDiagnostic) { x.State = "done" }, "shape"},
	}
	for _, tc := range outer {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "diag")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			if status, _ := retentionRun(t, nil, retentionIdentityArgs(dir, d.Attempt)...); status != 0 {
				t.Fatalf("init = %d", status)
			}
			input := d
			tc.mutate(&input)
			data, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			before := readTerminalBytes(t, dir)
			var out, errb bytes.Buffer
			status := runRetain([]string{"diagnostic", "-dir", dir, "-child-exit", "7"}, nil,
				bytes.NewReader(data), &out, &errb)
			if status != 1 || out.Len() != 0 || errb.String() != "retention: BD-CHILD-DIAG:diagnostic:child_envelope:validate:canonical:"+tc.want+"\n" {
				t.Fatalf("outer refusal = %d %q %q", status, out.String(), errb.String())
			}
			journal, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
			if err != nil || len(journal) != 0 || !bytes.Equal(before, readTerminalBytes(t, dir)) {
				t.Fatalf("outer refusal mutated artifact: %q %v", journal, err)
			}
		})
	}
	// The complete envelope at exactly the legal 8192-byte member is accepted;
	// only the byte beyond it is the cap refusal above.
	t.Run("cap_exact", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "diag")
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if status, _ := retentionRun(t, nil, retentionIdentityArgs(dir, d.Attempt)...); status != 0 {
			t.Fatalf("init = %d", status)
		}
		data, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		padded := append(bytes.Repeat([]byte(" "), 8192-len(data)), data...)
		if len(padded) != 8192 {
			t.Fatalf("member = %d, want 8192", len(padded))
		}
		var out, errb bytes.Buffer
		status := runRetain([]string{"diagnostic", "-dir", dir, "-child-exit", "7"}, nil,
			bytes.NewReader(padded), &out, &errb)
		if status != 0 || out.String() != "BC-RESOURCES:execution:parent_proc:io_start:io_file:read\n" {
			t.Fatalf("8192-byte member = %d %q %q", status, out.String(), errb.String())
		}
		journal, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		ev, err := decodeEvent(bytes.TrimSpace(journal))
		if err != nil || ev.BoundaryID != "BC-RESOURCES:execution:parent_proc:io_start:io_file:read" ||
			ev.Reason != "read_failed" || ev.OriginalExit != 7 {
			t.Fatalf("8192-byte event = %+v, %v", ev, err)
		}
	})
	// One byte over the legal member is the shape refusal, at the exact size.
	t.Run("cap_member", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "diag")
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if status, _ := retentionRun(t, nil, retentionIdentityArgs(dir, d.Attempt)...); status != 0 {
			t.Fatalf("init = %d", status)
		}
		data, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		padded := append(bytes.Repeat([]byte(" "), 8193-len(data)), data...)
		if len(padded) != 8193 {
			t.Fatalf("member = %d, want 8193", len(padded))
		}
		before := readTerminalBytes(t, dir)
		var out, errb bytes.Buffer
		status := runRetain([]string{"diagnostic", "-dir", dir, "-child-exit", "7"}, nil,
			bytes.NewReader(padded), &out, &errb)
		if status != 1 || out.Len() != 0 ||
			errb.String() != "retention: BD-CHILD-DIAG:diagnostic:child_envelope:validate:canonical:shape\n" {
			t.Fatalf("8193-byte member = %d %q %q", status, out.String(), errb.String())
		}
		journal, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
		if err != nil || len(journal) != 0 || !bytes.Equal(before, readTerminalBytes(t, dir)) {
			t.Fatalf("8193-byte refusal mutated artifact: %q %v", journal, err)
		}
	})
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
		unlinkLeaf            = "BD-RETAIN-FINAL:retention:terminal:unlink:pending_predecessor:status"
		dirSync               = "BD-RETAIN-SYNC:retention:diagnostics:sync:directory:sync"
		finalRelation         = "BD-RETAIN-FINAL:retention:terminal:validate:final_relation:identity"
	)
	want := []string{artifactOpen, artifactIdentityWrite, identitySync, artifactTerminalWrite,
		terminalSync, lockLeaf, openRead, openIdentity, eventShape, eventBounds, appendWrite,
		appendStatus, eventsSync, partCreate, partIdentity, terminalWrite, terminalBounds,
		stagedSync, renameLeaf, unlinkLeaf, dirSync, finalRelation}
	if len(want) != 22 {
		t.Fatalf("helper leaf inventory = %d, want 22", len(want))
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
			renameAt: realOps.renameAt, exchange: realOps.exchange, unlinkAt: realOps.unlinkAt,
		}
	}
	failingRename := retainOps{
		write:    realOps.write,
		sync:     realOps.sync,
		renameAt: func(int, string, int, string) error { return errors.New("injected rename") },
		exchange: func(int, string, int, string) error { return errors.New("injected exchange") },
		unlinkAt: realOps.unlinkAt,
	}
	// replace() still renames the staged part with renameAt; this seam fails only
	// that call, so the initialize terminal mapping stays reachable.
	failingRenameAt := retainOps{
		write: realOps.write, sync: realOps.sync,
		renameAt: func(int, string, int, string) error { return errors.New("injected rename") },
		exchange: realOps.exchange, unlinkAt: realOps.unlinkAt,
	}
	failingWrite := func(err error) retainOps {
		return retainOps{
			write: func(*os.File, []byte) (int, error) { return 0, err },
			sync:  realOps.sync, renameAt: realOps.renameAt,
			exchange: realOps.exchange, unlinkAt: realOps.unlinkAt,
		}
	}
	failingPartVerify := retainOps{
		write: realOps.write,
		sync:  realOps.sync, renameAt: realOps.renameAt,
		exchange: realOps.exchange, unlinkAt: realOps.unlinkAt,
		verify: func(name string, _ syscall.Stat_t, _ os.FileMode) error {
			if filepath.Base(name) == "terminal.json.part" {
				return errors.New("injected part identity")
			}
			return nil
		},
	}
	failingUnlink := retainOps{
		write: realOps.write, sync: realOps.sync, renameAt: realOps.renameAt,
		exchange: realOps.exchange,
		unlinkAt: func(int, string) error { return errors.New("injected unlink") },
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
	// A caller-validated attempt is pinned: an identity swapped under the held
	// root is a same-root identity failure, never a silent re-adoption.
	swapDir := newDir()
	initReal(swapDir)
	swapStore, err := openRetainStore(swapDir, realOps)
	if err != nil {
		t.Fatal(err)
	}
	check(openIdentity, appendRetained(swapStore, event, nil, strings.Repeat("b", 32)))
	swapStore.close()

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
	renameInitDir := newDir()
	check(artifactTerminalWrite, initRetention(renameInitDir, id, failingRenameAt))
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
	// Only a pending successor retires its predecessor; this is the exact unlink
	// leaf. TestBenchRetentionPendingPredecessor proves both surviving bodies.
	pendingDir := newDir()
	initReal(pendingDir)
	pendingTerm := terminal
	pendingTerm.State = "in_flight"
	check(unlinkLeaf, finalizeRetention(pendingDir, pendingTerm, failingUnlink))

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

// TestBenchRetentionChildTransport drives every child-owned leaf through the
// built -bench-retain validator and its durable journal, so the child census is
// live acceptance by the shipped protocol, not only an annex count.
func TestBenchRetentionChildTransport(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "redact")
	build := exec.Command("go", "build", "-trimpath", "-o", bin, ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build redact: %v\n%s", err, out)
	}
	run := func(stdin []byte, args ...string) (int, string, string) {
		cmd := exec.Command(bin, append([]string{"-bench-retain"}, args...)...)
		if stdin != nil {
			cmd.Stdin = bytes.NewReader(stdin)
		}
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		code := 0
		if err != nil {
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				t.Fatalf("run %v: %v", args, err)
			}
			code = exit.ExitCode()
		}
		return code, stdout.String(), stderr.String()
	}
	var child []string
	for _, leaf := range retentionTable {
		if strings.HasPrefix(leaf.Family, "BC-") {
			child = append(child, leaf.ID())
		}
	}
	if len(child) == 0 {
		t.Fatal("no child leaves")
	}
	dir := filepath.Join(t.TempDir(), "diag")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	attempt := strings.Repeat("a", 32)
	runID := "bench-20261029T120000Z"
	image := "sha256:" + strings.Repeat("c", 64)
	digest := strings.Repeat("d", 64)
	if code, _, stderr := run(nil, "init", "-dir", dir, "-run", runID, "-attempt", attempt,
		"-image", image, "-inputs", digest, "-protocol", digest, "-fixture", digest, "-build", digest); code != 0 {
		t.Fatalf("init: %d %s", code, stderr)
	}
	envelope := func(id string) []byte {
		parts := strings.Split(id, ":")
		if len(parts) != 6 {
			t.Fatalf("malformed leaf %q", id)
		}
		data, err := json.Marshal(map[string]any{
			"schema": 1, "attempt": attempt, "run": runID, "image": image,
			"inputs": digest, "protocol": digest, "fixture": digest, "build": digest,
			"state": "failed", "stage": parts[1], "operation": 1, "completed": 1,
			"child_exit": 1,
			"failure": map[string]any{"boundary_id": id, "stage": parts[1], "resource": parts[2],
				"emitter": parts[3], "predicate": parts[4], "check": parts[5], "reason": "synthetic_fault"},
		})
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	for _, id := range child {
		code, got, stderr := run(envelope(id), "diagnostic", "-dir", dir, "-child-exit", "1")
		if code != 0 || strings.TrimSpace(got) != id {
			t.Fatalf("leaf %s: %d %q %s", id, code, got, stderr)
		}
	}
	journal, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.Split(bytes.TrimSuffix(journal, []byte("\n")), []byte("\n"))
	if len(lines) != len(child) {
		t.Fatalf("durable child events = %d, want %d", len(lines), len(child))
	}
	seen := make(map[string]bool, len(child))
	for i, line := range lines {
		ev, err := decodeEvent(line)
		if err != nil || ev.Seq != int64(i+1) || ev.Family != "child" || ev.Attempt != attempt ||
			ev.Operation != 1 || ev.Completed != 1 || !ev.ProducerExit.Unavailable || !ev.SinkExit.Unavailable {
			t.Fatalf("event %d = %+v, %v", i+1, ev, err)
		}
		seen[ev.BoundaryID] = true
	}
	if len(seen) != len(child) {
		t.Fatalf("durable child leaves = %d, want %d", len(seen), len(child))
	}
	for _, id := range child {
		if !seen[id] {
			t.Fatalf("durable child leaf %s missing", id)
		}
	}
}

// TestBenchRetentionPendingPredecessor drives the pending exchange through its
// windows: a healthy retirement leaves no predecessor part, a fault after the
// successor's directory Sync keeps the exact predecessor beside the durable
// successor under the one unlink tuple, both pending directory-Sync failures
// preserve the surviving bodies, and the immutable primary/cleanup relation
// refuses without touching the predecessor.
func TestBenchRetentionPendingPredecessor(t *testing.T) {
	const unlinkLeaf = "BD-RETAIN-FINAL:retention:terminal:unlink:pending_predecessor:status"
	const dirSyncLeaf = "BD-RETAIN-SYNC:retention:diagnostics:sync:directory:sync"
	const renameLeaf = "BD-RETAIN-FINAL:retention:terminal:rename:snapshot:status"
	const finalRelation = "BD-RETAIN-FINAL:retention:terminal:validate:final_relation:identity"
	const workDF = "BD-STORAGE:before:work:df:backing:read"
	const configDF = "BD-STORAGE:before:config:df:backing:read"
	attempt := strings.Repeat("a", 32)
	id := retainIdentity{Schema: retainSchema, Run: "bench-20261031T120000Z", Attempt: attempt,
		Image: "sha256:" + strings.Repeat("b", 64), Inputs: strings.Repeat("c", 64),
		Protocol: strings.Repeat("d", 64), Fixture: strings.Repeat("e", 64), Build: strings.Repeat("f", 64)}
	event := func(boundary, resource string) retainEvent {
		return retainEvent{Schema: retainSchema, BoundaryID: boundary, Stage: "before", Resource: resource,
			Emitter: "df", Predicate: "backing", Check: "read", Family: "observation",
			Outcome: "unavailable", Reason: "df_read_failed"}
	}
	prepare := func(t *testing.T) (string, retainTerminal) {
		t.Helper()
		dir := filepath.Join(t.TempDir(), "diag")
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := initRetention(dir, id, realRetainOps()); err != nil {
			t.Fatalf("init: %v", err)
		}
		for _, e := range []retainEvent{event(workDF, "work"), event(configDF, "config")} {
			if err := appendRetention(dir, e, nil, realRetainOps()); err != nil {
				t.Fatalf("event: %v", err)
			}
		}
		return dir, retainTerminal{Schema: retainSchema, Generation: 1, State: "in_flight",
			Primary: mapPrimary(workDF), Cleanup: []json.RawMessage{mapPrimary(configDF)},
			LastStage: "before", ChildExit: exitValue{Unavailable: true}, ArtifactState: "durable",
			WorkState: "private_retained", EventCount: 2}
	}
	assertSuccessor := func(t *testing.T, dir string) {
		t.Helper()
		term, err := decodeTerminal(readTerminalBytes(t, dir))
		if err != nil || term.Generation != 1 || term.State != "in_flight" ||
			term.EventCount != 2 || string(term.Primary) == `"none"` || len(term.Cleanup) != 1 {
			t.Fatalf("successor = %+v, %v", term, err)
		}
		primary, err := decodeEvent(term.Primary)
		if err != nil || primary.BoundaryID != workDF {
			t.Fatalf("successor primary = %+v, %v", primary, err)
		}
		cleanup, err := decodeEvent(term.Cleanup[0])
		if err != nil || cleanup.BoundaryID != configDF {
			t.Fatalf("successor cleanup = %+v, %v", cleanup, err)
		}
	}

	healthyDir, pending := prepare(t)
	if err := finalizeRetention(healthyDir, pending, realRetainOps()); err != nil {
		t.Fatalf("healthy pending: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(healthyDir, "terminal.json.part")); !os.IsNotExist(err) {
		t.Fatalf("healthy retirement left a predecessor part: %v", err)
	}
	assertSuccessor(t, healthyDir)

	// A non-none predecessor primary and a non-empty cleanup are immutable: the
	// superset is accepted, while a dropped cleanup and a differing primary are
	// the exact final_relation refusal with the predecessor untouched.
	supersetDir, pending := prepare(t)
	if err := finalizeRetention(supersetDir, pending, realRetainOps()); err != nil {
		t.Fatalf("pending predecessor: %v", err)
	}
	superset := pending
	superset.Generation = 2
	superset.Cleanup = []json.RawMessage{mapPrimary(configDF), mapPrimary(workDF)}
	if err := finalizeRetention(supersetDir, superset, realRetainOps()); err != nil {
		t.Fatalf("cleanup superset refused: %v", err)
	}
	supersetTerm, err := decodeTerminal(readTerminalBytes(t, supersetDir))
	if err != nil || supersetTerm.Generation != 2 || len(supersetTerm.Cleanup) != 2 {
		t.Fatalf("superset successor = %+v, %v", supersetTerm, err)
	}
	dropDir, pending := prepare(t)
	if err := finalizeRetention(dropDir, pending, realRetainOps()); err != nil {
		t.Fatalf("dropped-cleanup predecessor: %v", err)
	}
	dropped := pending
	dropped.Generation = 2
	dropped.Cleanup = []json.RawMessage{mapPrimary(workDF)}
	dropBefore := readTerminalBytes(t, dropDir)
	dropErr := finalizeRetention(dropDir, dropped, realRetainOps())
	if dropErr == nil || retainReachedLeaf(dropErr) != finalRelation {
		t.Fatalf("dropped cleanup reached %q (%v), want %q", retainReachedLeaf(dropErr), dropErr, finalRelation)
	}
	if !bytes.Equal(dropBefore, readTerminalBytes(t, dropDir)) {
		t.Fatal("dropped-cleanup refusal changed the predecessor")
	}
	if _, err := os.Lstat(filepath.Join(dropDir, "terminal.json.part")); !os.IsNotExist(err) {
		t.Fatalf("dropped-cleanup refusal staged a part: %v", err)
	}
	primaryDir, pending := prepare(t)
	if err := finalizeRetention(primaryDir, pending, realRetainOps()); err != nil {
		t.Fatalf("primary predecessor: %v", err)
	}
	differing := pending
	differing.Generation = 2
	differing.Primary = mapPrimary(configDF)
	primaryBefore := readTerminalBytes(t, primaryDir)
	primaryErr := finalizeRetention(primaryDir, differing, realRetainOps())
	if primaryErr == nil || retainReachedLeaf(primaryErr) != finalRelation {
		t.Fatalf("differing primary reached %q (%v), want %q", retainReachedLeaf(primaryErr), primaryErr, finalRelation)
	}
	if !bytes.Equal(primaryBefore, readTerminalBytes(t, primaryDir)) {
		t.Fatal("primary-immutable refusal changed the predecessor")
	}
	clearedDir, pending := prepare(t)
	if err := finalizeRetention(clearedDir, pending, realRetainOps()); err != nil {
		t.Fatalf("primary-clear predecessor: %v", err)
	}
	cleared := pending
	cleared.Generation = 2
	cleared.Primary = json.RawMessage(`"none"`)
	clearedBefore := readTerminalBytes(t, clearedDir)
	clearedErr := finalizeRetention(clearedDir, cleared, realRetainOps())
	if clearedErr == nil || retainReachedLeaf(clearedErr) != finalRelation {
		t.Fatalf("cleared primary reached %q (%v), want %q", retainReachedLeaf(clearedErr), clearedErr, finalRelation)
	}
	if !bytes.Equal(clearedBefore, readTerminalBytes(t, clearedDir)) {
		t.Fatal("primary-clear refusal changed the predecessor")
	}
	clearedPredecessor, err := decodeTerminal(clearedBefore)
	if err != nil || string(clearedPredecessor.Primary) == `"none"` {
		t.Fatalf("surviving predecessor = %+v, %v", clearedPredecessor, err)
	}
	if _, err := os.Lstat(filepath.Join(clearedDir, "terminal.json.part")); !os.IsNotExist(err) {
		t.Fatalf("primary-clear refusal staged a part: %v", err)
	}

	// The first pending directory-Sync fails after the exchange: the successor
	// terminal and the exact predecessor both survive.
	realOps := realRetainOps()
	syncDir, pending := prepare(t)
	syncOps := realRetainOps()
	syncOps.sync = func(f *os.File) error {
		if f.Name() == syncDir {
			return errors.New("injected directory sync")
		}
		return realOps.sync(f)
	}
	if err := finalizeRetention(syncDir, pending, syncOps); retainReachedLeaf(err) != dirSyncLeaf {
		t.Fatalf("pending successor sync reached %q (%v), want %q", retainReachedLeaf(err), err, dirSyncLeaf)
	}
	assertSuccessor(t, syncDir)
	syncPart, err := os.ReadFile(filepath.Join(syncDir, "terminal.json.part"))
	if err != nil {
		t.Fatalf("surviving predecessor part: %v", err)
	}
	syncPred, err := decodeTerminal(syncPart)
	if err != nil || syncPred.Generation != 0 || syncPred.State != "in_flight" || string(syncPred.Primary) != `"none"` {
		t.Fatalf("surviving predecessor = %+v, %v", syncPred, err)
	}

	// The retirement Sync after a successful unlink fails: the durable successor
	// survives and the retired predecessor name is gone.
	retireDir, pending := prepare(t)
	dirCalls := 0
	retireOps := realRetainOps()
	retireOps.sync = func(f *os.File) error {
		if f.Name() == retireDir {
			dirCalls++
			if dirCalls == 2 {
				return errors.New("injected retirement sync")
			}
		}
		return realOps.sync(f)
	}
	retireErr := finalizeRetention(retireDir, pending, retireOps)
	if retireErr == nil || retainReachedLeaf(retireErr) != dirSyncLeaf || dirCalls != 2 {
		t.Fatalf("pending retirement reached %q after %d dir syncs (%v), want %q",
			retainReachedLeaf(retireErr), dirCalls, retireErr, dirSyncLeaf)
	}
	assertSuccessor(t, retireDir)
	if _, err := os.Lstat(filepath.Join(retireDir, "terminal.json.part")); !os.IsNotExist(err) {
		t.Fatalf("retired predecessor still present: %v", err)
	}

	faultDir, pending := prepare(t)
	realOps = realRetainOps()
	unlinkCalls := 0
	err = finalizeRetention(faultDir, pending, retainOps{
		write: realOps.write, sync: realOps.sync, renameAt: realOps.renameAt,
		exchange: realOps.exchange,
		unlinkAt: func(dirfd int, name string) error {
			unlinkCalls++
			return errors.New("injected unlink")
		},
	})
	if got := retainReachedLeaf(err); got != unlinkLeaf {
		t.Fatalf("unlink fault reached %q, want %q (%v)", got, unlinkLeaf, err)
	}
	if unlinkCalls != 1 {
		t.Fatalf("injected unlink was attempted %d times, want 1", unlinkCalls)
	}
	leaf, ok := lookupRetention(unlinkLeaf)
	if !ok || leaf.Decision != "retain" {
		t.Fatalf("unlink leaf = %+v, %v, want retain", leaf, ok)
	}
	part := filepath.Join(faultDir, "terminal.json.part")
	fi, err := os.Lstat(part)
	if err != nil {
		t.Fatalf("predecessor part: %v", err)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); !ok || !fi.Mode().IsRegular() ||
		fi.Mode().Perm() != 0600 || st.Nlink != 1 {
		t.Fatalf("predecessor part = %v nlink %d", fi.Mode(), st.Nlink)
	}
	predecessor, err := os.ReadFile(part)
	if err != nil {
		t.Fatal(err)
	}
	pred, err := decodeTerminal(predecessor)
	if err != nil || pred.Generation != 0 || pred.State != "in_flight" || string(pred.Primary) != `"none"` {
		t.Fatalf("surviving predecessor = %+v, %v", pred, err)
	}
	assertSuccessor(t, faultDir)

	// A predecessor substituted after the exchange with another legal terminal
	// carrying the same generation and attempt is refused before any unlink.
	mismatchDir, pending := prepare(t)
	unlinkCalls = 0
	mismatchOps := realRetainOps()
	mismatchOps.exchange = func(od int, op string, nd int, np string) error {
		if err := realOps.exchange(od, op, nd, np); err != nil {
			return err
		}
		other := retainTerminal{Schema: retainSchema, Attempt: attempt, Generation: 0, State: "in_flight",
			Primary: json.RawMessage(`"none"`), Cleanup: []json.RawMessage{}, LastStage: "before",
			ChildExit: exitValue{Unavailable: true}, ArtifactState: "durable",
			WorkState: "private_retained", EventCount: 0}
		return os.WriteFile(filepath.Join(mismatchDir, "terminal.json.part"), encodeJSON(other), 0600)
	}
	mismatchOps.unlinkAt = func(dirfd int, name string) error {
		unlinkCalls++
		return realOps.unlinkAt(dirfd, name)
	}
	mismatchErr := finalizeRetention(mismatchDir, pending, mismatchOps)
	if mismatchErr == nil || retainReachedLeaf(mismatchErr) != unlinkLeaf {
		t.Fatalf("substituted predecessor reached %q (%v), want %q", retainReachedLeaf(mismatchErr), mismatchErr, unlinkLeaf)
	}
	if unlinkCalls != 0 {
		t.Fatalf("substituted predecessor was unlinked %d times", unlinkCalls)
	}
	if _, err := os.Lstat(filepath.Join(mismatchDir, "terminal.json.part")); err != nil {
		t.Fatalf("substituted predecessor was removed: %v", err)
	}
	assertSuccessor(t, mismatchDir)

	// A successor substituted after its directory Sync is refused as a failed
	// replacement, and the proven predecessor is not retired.
	successorDir, pending := prepare(t)
	unlinkCalls = 0
	substituted := retainTerminal{Schema: retainSchema, Attempt: attempt, Generation: 1, State: "in_flight",
		Primary: json.RawMessage(`"none"`), Cleanup: []json.RawMessage{}, LastStage: "before",
		ChildExit: exitValue{Unavailable: true}, ArtifactState: "durable",
		WorkState: "private_retained", EventCount: 2}
	successorOps := realRetainOps()
	successorOps.sync = func(f *os.File) error {
		if f.Name() != successorDir {
			return realOps.sync(f)
		}
		if err := realOps.sync(f); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(successorDir, "terminal.json"), encodeJSON(substituted), 0600)
	}
	successorOps.unlinkAt = func(dirfd int, name string) error {
		unlinkCalls++
		return realOps.unlinkAt(dirfd, name)
	}
	successorErr := finalizeRetention(successorDir, pending, successorOps)
	if successorErr == nil || retainReachedLeaf(successorErr) != renameLeaf {
		t.Fatalf("substituted successor reached %q (%v), want %q", retainReachedLeaf(successorErr), successorErr, renameLeaf)
	}
	if unlinkCalls != 0 {
		t.Fatalf("substituted successor retired its predecessor %d times", unlinkCalls)
	}
	if _, err := os.Lstat(filepath.Join(successorDir, "terminal.json.part")); err != nil {
		t.Fatalf("successor substitution removed the predecessor: %v", err)
	}
}
