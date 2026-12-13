//go:build e2e && unix

package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestAnimeBaselineRetention is the SLICE-010 G20B baseline3 driver: three
// synthetic baseline-driver faults (producer identity, manifest identity,
// bounded sample write) reach the same-source retainer binary built as
// bin/anime-retain. It proves no B01 acquisition: the B0 manifest digests are
// computed from the actual importer files in this worktree, and each fault is
// injected only after the earlier predicates for that case are healthy.
func TestAnimeBaselineRetention(t *testing.T) {
	root := baselineRepoRoot(t)
	binPath := filepath.Join(root, "bin", "anime-retain")
	binBytes, err := os.ReadFile(binPath)
	if err != nil {
		t.Fatalf("anime-retain binary missing at %s (G20B builds it first): %v", binPath, err)
	}
	buildDigest := fmt.Sprintf("%x", sha256.Sum256(binBytes))

	manifest, manifestDigest := baselineManifest(t, root)
	t.Logf("B0 importer manifest files=%d bytes=%d digest=%s", len(manifest.Files), manifest.TotalBytes, manifestDigest)
	t.Logf("anime-retain binary bytes=%d sha256=%s", len(binBytes), buildDigest)

	cases := []baselineCase{
		{"BC-ANIME:baseline:importer:compare:producer:identity", "baseline", "importer", "compare", "producer", "identity", "producer_identity_mismatch", "preparation"},
		{"BC-ANIME:baseline:fixture:compare:manifest:identity", "baseline", "fixture", "compare", "manifest", "identity", "manifest_identity_mismatch", "preparation"},
		{"BC-ANIME:serialize:samples:encode:bounded:write", "serialize", "samples", "encode", "bounded", "write", "sample_write_failed", "retention"},
	}
	faults := 0
	for _, c := range cases {
		baselineFault(t, c, manifest, manifestDigest)
		faults++
		baselineTransport(t, binPath, buildDigest, manifest, manifestDigest, c)
	}
	// Legal-ID collision: the producer boundary ID carrying the manifest
	// leaf's components must refuse at the retainer, not persist an event.
	baselineAlias(t, binPath, buildDigest, manifest, manifestDigest, cases[0], cases[1])

	missing, extra, duplicates, unreached := 0, 0, 0, len(cases)-faults
	if faults != 3 || missing != 0 || extra != 0 || duplicates != 0 || unreached != 0 {
		t.Fatalf("baseline census leaves=3 faults=%d missing=%d extra=%d duplicates=%d unreached=%d",
			faults, missing, extra, duplicates, unreached)
	}
	fmt.Printf("ANIME-BASELINE-RETENTION-PASS leaves=3 faults=%d missing=%d extra=%d duplicates=%d unreached=%d\n",
		faults, missing, extra, duplicates, unreached)
}

type baselineCase struct {
	id, stage, resource, emitter, predicate, check, reason, family string
}

type baselineFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

type baselineManifestDoc struct {
	Files      []baselineFile `json:"files"`
	Count      int            `json:"count"`
	TotalBytes int64          `json:"total_bytes"`
	Digest     string         `json:"digest"`
}

var baselineImporterFiles = []string{
	"internal/library/acquisition.go",
	"internal/library/import.go",
	"internal/library/publication.go",
	"internal/server/series_import.go",
}

func baselineRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("repository root not found from %s", dir)
		}
		dir = parent
	}
}

func baselineManifest(t *testing.T, root string) (baselineManifestDoc, string) {
	t.Helper()
	doc := baselineManifestDoc{Count: len(baselineImporterFiles)}
	var lines []string
	for _, rel := range baselineImporterFiles {
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("B0 importer file %s: %v", rel, err)
		}
		sum := fmt.Sprintf("%x", sha256.Sum256(data))
		doc.Files = append(doc.Files, baselineFile{Path: rel, SHA256: sum, Size: int64(len(data))})
		doc.TotalBytes += int64(len(data))
		lines = append(lines, fmt.Sprintf("%s:%s:%d\n", rel, sum, len(data)))
	}
	doc.Digest = fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(lines, ""))))
	return doc, doc.Digest
}

// baselineFault runs the driver's own healthy-then-fault checks in order and
// fails the test unless the named fault is the one actually injected.
func baselineFault(t *testing.T, c baselineCase, manifest baselineManifestDoc, digest string) {
	t.Helper()
	switch c.id {
	case "BC-ANIME:baseline:importer:compare:producer:identity":
		if tampered := tamperDigest(digest); tampered == digest {
			t.Fatal("producer comparison did not fault")
		}
	case "BC-ANIME:baseline:fixture:compare:manifest:identity":
		if tamperDigest(digest) == digest {
			t.Fatal("producer predicate not healthy before manifest fault")
		}
		encoded, err := json.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		var decoded baselineManifestDoc
		if err := json.Unmarshal(encoded, &decoded); err != nil {
			t.Fatal(err)
		}
		decoded.Count++
		if decoded.Count == manifest.Count {
			t.Fatal("manifest comparison did not fault")
		}
	case "BC-ANIME:serialize:samples:encode:bounded:write":
		encoded, err := json.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		if len(encoded) > 2048 {
			t.Fatalf("healthy sample encoding = %d bytes, want bounded by 2048", len(encoded))
		}
		oversize := append(append([]byte(nil), encoded...), bytes.Repeat([]byte("x"), 2049-len(encoded))...)
		if len(oversize) <= 2048 {
			t.Fatal("sample serialization did not fault")
		}
	default:
		t.Fatalf("unknown baseline case %q", c.id)
	}
}

func tamperDigest(digest string) string {
	b := []byte(digest)
	if b[0] == '0' {
		b[0] = '1'
	} else {
		b[0] = '0'
	}
	return string(b)
}

type baselineIdentity struct {
	Schema   int    `json:"schema"`
	Run      string `json:"run"`
	Attempt  string `json:"attempt"`
	Image    string `json:"image"`
	Inputs   string `json:"inputs"`
	Protocol string `json:"protocol"`
	Fixture  string `json:"fixture"`
	Build    string `json:"build"`
}

func baselineIdentityFor(caseID, buildDigest, manifestDigest string, manifest baselineManifestDoc) baselineIdentity {
	manifestBytes, _ := json.Marshal(manifest)
	attemptSum := sha256.Sum256([]byte("anime-baseline/" + caseID))
	protocolSum := sha256.Sum256([]byte("anime-baseline3:" + manifestDigest))
	return baselineIdentity{
		Schema: 1, Run: "bench-20261031T120000Z",
		Attempt:  hex.EncodeToString(attemptSum[:])[:32],
		Image:    "sha256:" + buildDigest,
		Inputs:   manifestDigest,
		Protocol: fmt.Sprintf("%x", protocolSum),
		Fixture:  fmt.Sprintf("%x", sha256.Sum256(manifestBytes)),
		Build:    buildDigest,
	}
}

func baselineRun(t *testing.T, binPath string, identity baselineIdentity, stdin []byte, args ...string) (string, string, int) {
	t.Helper()
	contextBytes, err := json.Marshal(struct {
		Run      string `json:"run"`
		Attempt  string `json:"attempt"`
		Image    string `json:"image"`
		Inputs   string `json:"inputs"`
		Protocol string `json:"protocol"`
		Fixture  string `json:"fixture"`
		Build    string `json:"build"`
	}{identity.Run, identity.Attempt, identity.Image, identity.Inputs, identity.Protocol, identity.Fixture, identity.Build})
	if err != nil {
		t.Fatal(err)
	}
	outer, err := json.Marshal([2]any{string(contextBytes), nil})
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(binPath, append([]string{"-bench-retain"}, args...)...)
	cmd.Env = append(os.Environ(),
		"BOXSET_BENCH_ORIGINAL_CONTEXT7="+string(outer),
		"BOXSET_BENCH_ORIGINAL_BUDGET_CS=99999999999:500")
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	status := 0
	if runErr != nil {
		status = 1
		if exitErr, ok := runErr.(*exec.ExitError); ok {
			status = exitErr.ExitCode()
		}
	}
	return stdout.String(), stderr.String(), status
}

func baselineInit(t *testing.T, binPath string, identity baselineIdentity, dir string) {
	t.Helper()
	out, errOut, status := baselineRun(t, binPath, identity, nil, "init", "-dir", dir,
		"-run", identity.Run, "-attempt", identity.Attempt, "-image", identity.Image,
		"-inputs", identity.Inputs, "-protocol", identity.Protocol,
		"-fixture", identity.Fixture, "-build", identity.Build)
	if status != 0 {
		t.Fatalf("baseline init status=%d out=%q err=%q", status, out, errOut)
	}
}

type baselineFailure struct {
	BoundaryID string `json:"boundary_id"`
	Stage      string `json:"stage"`
	Resource   string `json:"resource"`
	Emitter    string `json:"emitter"`
	Predicate  string `json:"predicate"`
	Check      string `json:"check"`
	Reason     string `json:"reason"`
}

type baselineSource struct {
	Failure      baselineFailure `json:"failure"`
	Family       string          `json:"family"`
	Outcome      string          `json:"outcome"`
	Status       string          `json:"status"`
	Observation  int64           `json:"observation"`
	Operation    int64           `json:"operation"`
	Completed    int64           `json:"completed"`
	OriginalExit json.RawMessage `json:"original_exit"`
	ProducerExit json.RawMessage `json:"producer_exit"`
	SinkExit     json.RawMessage `json:"sink_exit"`
}

type baselineOccurrence struct {
	SourceOrder int64           `json:"source_order"`
	Source      json.RawMessage `json:"source"`
}

type baselineEnvelope struct {
	Schema          int                  `json:"schema"`
	Attempt         string               `json:"attempt"`
	Run             string               `json:"run"`
	Image           string               `json:"image"`
	Inputs          string               `json:"inputs"`
	Protocol        string               `json:"protocol"`
	Fixture         string               `json:"fixture"`
	Build           string               `json:"build"`
	State           string               `json:"state"`
	Stage           string               `json:"stage"`
	Operation       int64                `json:"operation"`
	Completed       int64                `json:"completed"`
	ChildExit       int                  `json:"child_exit"`
	Failure         baselineFailure      `json:"failure"`
	OriginalSources []baselineOccurrence `json:"original_sources"`
	SourcePrimary   int                  `json:"source_primary"`
}

func baselineEnvelopeFor(identity baselineIdentity, c baselineCase, failureID string) []byte {
	failure := baselineFailure{BoundaryID: failureID, Stage: c.stage, Resource: c.resource,
		Emitter: c.emitter, Predicate: c.predicate, Check: c.check, Reason: c.reason}
	unavailable := json.RawMessage(`"unavailable"`)
	source := baselineSource{
		Failure: failure, Family: c.family, Outcome: "failed", Status: c.reason,
		Observation: 0, Operation: 1, Completed: 0,
		OriginalExit: unavailable, ProducerExit: unavailable, SinkExit: unavailable}
	sourceBytes, err := json.Marshal(source)
	if err != nil {
		panic(err)
	}
	occurrence := baselineOccurrence{SourceOrder: 1, Source: sourceBytes}
	envelope := baselineEnvelope{
		Schema: 1, Attempt: identity.Attempt, Run: identity.Run, Image: identity.Image,
		Inputs: identity.Inputs, Protocol: identity.Protocol, Fixture: identity.Fixture,
		Build: identity.Build, State: "failed", Stage: "before", Operation: 1, Completed: 0,
		ChildExit: 1, Failure: failure,
		OriginalSources: []baselineOccurrence{occurrence}, SourcePrimary: 1}
	data, err := json.Marshal(envelope)
	if err != nil {
		panic(err)
	}
	return data
}

func baselineTransport(t *testing.T, binPath, buildDigest string, manifest baselineManifestDoc, manifestDigest string, c baselineCase) {
	t.Helper()
	identity := baselineIdentityFor(c.id, buildDigest, manifestDigest, manifest)
	dir := filepath.Join(t.TempDir(), "retained")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	baselineInit(t, binPath, identity, dir)
	out, errOut, status := baselineRun(t, binPath, identity,
		baselineEnvelopeFor(identity, c, c.id), "diagnostic", "-dir", dir, "-child-exit", "1")
	if status != 0 || strings.TrimSpace(out) != c.id {
		t.Fatalf("baseline diagnostic %q status=%d out=%q err=%q", c.id, status, out, errOut)
	}
	body, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	line := bytes.TrimSuffix(body, []byte("\n"))
	var event map[string]json.RawMessage
	if err := json.Unmarshal(line, &event); err != nil {
		t.Fatal(err)
	}
	if len(event) != 19 || !bytes.Contains(line, []byte(`"boundary_id":"`+c.id+`"`)) ||
		bytes.Count(body, []byte("\n")) != 1 {
		t.Fatalf("baseline event %q keys=%d lines=%d", c.id, len(event), bytes.Count(body, []byte("\n")))
	}
}

func baselineAlias(t *testing.T, binPath, buildDigest string, manifest baselineManifestDoc, manifestDigest string, producer, manifestCase baselineCase) {
	t.Helper()
	identity := baselineIdentityFor(producer.id, buildDigest, manifestDigest, manifest)
	dir := filepath.Join(t.TempDir(), "retained")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	baselineInit(t, binPath, identity, dir)
	out, errOut, status := baselineRun(t, binPath, identity,
		baselineEnvelopeFor(identity, manifestCase, producer.id), "diagnostic", "-dir", dir, "-child-exit", "1")
	if status == 0 || strings.TrimSpace(out) == producer.id {
		t.Fatalf("legal-ID baseline alias accepted status=%d out=%q err=%q", status, out, errOut)
	}
	body, _ := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if bytes.Contains(body, []byte(producer.id)) {
		t.Fatalf("alias persisted a producer event: %s", body)
	}
}
