// Command benchfrontend judges a recorded frontend run against the sole
// protocol and, for the screenshot suite, accepts an eligible raw result with
// or without a controller-admitted exact owner approval.
//
//	benchfrontend -judge RUN -suite spike|screenshot|shell
//	benchfrontend -accept RUN -suite screenshot -owner-approval-sha256 DIGEST
//
// Exit codes follow bench/parser: 0 PASS, 1 FAIL, 2 usage, 3 INVALID. Only the
// judge reads runner-imported evidence through the immutable image; a sample
// envelope can never self-assert eligibility. -accept never re-acquires or
// reruns a failed acquisition: it judges the same original bytes.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ViktorsBaikers/Boxset/bench/internal/benchprofile"
)

const (
	exitPass    = 0
	exitFail    = 1
	exitUsage   = 2
	exitInvalid = 3

	inputsManifest = "/usr/local/share/boxset/inputs.sha256"
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("benchfrontend", flag.ContinueOnError)
	fs.SetOutput(stderr)
	judge := fs.String("judge", "", "judge: run directory docs/spikes/data/bench-<UTC>")
	accept := fs.String("accept", "", "accept: screenshot run directory (mutually exclusive with -judge)")
	suite := fs.String("suite", "", "suite: spike, screenshot or shell")
	pin := fs.String("owner-approval-sha256", "", "accept: controller-held SHA-256 of the admitted receipt, empty for normal use")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() != 0 || (*judge == "") == (*accept == "") || *suite == "" {
		say(stderr, "usage: benchfrontend -judge RUN -suite spike|screenshot|shell | -accept RUN -suite screenshot [-owner-approval-sha256 DIGEST]\n")
		return exitUsage
	}
	if *accept != "" && *suite != "screenshot" {
		say(stderr, "usage: -accept is screenshot only\n")
		return exitUsage
	}
	if *pin != "" && !benchprofile.IsLowerHex(*pin, 64) {
		say(stderr, "usage: -owner-approval-sha256 must be empty or lowercase 64 hex\n")
		return exitUsage
	}
	runDir := *judge
	if runDir == "" {
		runDir = *accept
	}
	img, err := frontendImageFor()
	if err != nil {
		return printInvalid(stdout, err)
	}
	protocolBytes, err := readImageFile(img, "bench/frontend/protocol.json", maxLineBytes*64, "protocol")
	if err != nil {
		return printInvalid(stdout, err)
	}
	p, err := loadProtocol(protocolBytes)
	if err != nil {
		return printInvalid(stdout, err)
	}
	if *accept != "" {
		return acceptRun(img, p, runDir, *pin, stdout)
	}
	return judgeRun(img, p, runDir, *suite, stdout)
}

// frontendImageFor resolves the immutable image: tests and the development
// image name their own root and manifest through the environment; production
// defaults to the image's /src and its manifest. Owner equality is against the
// image's uid 0, not the uid-1000 judge process; an explicit staging root keeps
// the caller's uid.
func frontendImageFor() (*benchprofile.Image, error) {
	imageRoot := os.Getenv("BOXSET_FRONTEND_IMAGE_ROOT")
	staged := imageRoot != ""
	if imageRoot == "" {
		imageRoot = "/src"
	}
	manifestPath := os.Getenv("BOXSET_FRONTEND_MANIFEST")
	if manifestPath == "" {
		local := filepath.Join(imageRoot, "inputs.sha256")
		if _, err := os.Stat(local); err == nil {
			manifestPath = local
		} else {
			manifestPath = inputsManifest
		}
	}
	manifest, _, err := benchprofile.ReadRegular(manifestPath, maxInputsBytes, "image_manifest")
	if err != nil {
		return nil, benchprofile.Invalid("image_manifest")
	}
	uid := uint32(0)
	if staged {
		uid = uint32(os.Getuid())
	}
	if raw := os.Getenv("BOXSET_FRONTEND_IMAGE_UID"); raw != "" {
		n, err := strconv.ParseUint(raw, 10, 32)
		if err != nil {
			return nil, benchprofile.Invalid("image_uid")
		}
		uid = uint32(n)
	}
	return benchprofile.NewImage(imageRoot, uid, manifest), nil
}

// rawResult is the unchanged raw judgment both -judge and -accept print.
type rawResult struct {
	verdict    string
	reason     string
	report     []string
	subject    string
	subjectSHA string
	results    []viewportResult
}

func judgeRaw(img *benchprofile.Image, p *protocol, runDir, suite string) (*rawResult, error) {
	run, err := img.Locate(runDir)
	if err != nil {
		return nil, err
	}
	if err := img.CheckParents(run); err != nil {
		return nil, err
	}
	data, err := img.ReadImported(filepath.Join(img.RunPath(run), "samples", "samples.jsonl"), maxSamplesBytes, "samples")
	if err != nil {
		return nil, err
	}
	w, err := parseWire(data)
	if err != nil {
		return nil, err
	}
	headerSuite, _ := fieldString(w.header, "suite")
	if headerSuite != suite {
		return nil, benchprofile.Invalid("header_malformed")
	}
	ev, err := loadEvidence(img, p, w, run)
	if err != nil {
		return nil, err
	}
	if err := checkIdentities(img, p, w, ev, run); err != nil {
		return nil, err
	}
	res := &rawResult{}
	switch suite {
	case "spike":
		res.verdict, res.reason, res.report = judgeSpike(w, p)
	case "shell":
		res.verdict, res.reason, res.report = judgeShell(w, p)
	case "screenshot":
		verdict, reason, report, results, err := judgeScreenshot(w, p)
		if err != nil {
			return nil, err
		}
		res.verdict, res.reason, res.report, res.results = verdict, reason, report, results
		res.subject, res.subjectSHA = canonicalSubject(p, w, ev, run, verdict, reason, results)
	default:
		return nil, benchprofile.Invalid("header_malformed")
	}
	if res.verdict == "INVALID" {
		return nil, benchprofile.Invalid(res.reason)
	}
	return res, nil
}

func judgeRun(img *benchprofile.Image, p *protocol, runDir, suite string, stdout io.Writer) int {
	res, err := judgeRaw(img, p, runDir, suite)
	if err != nil {
		return printInvalid(stdout, err)
	}
	if suite == "screenshot" {
		say(stdout, "FRONTEND-SCREENSHOT verdict=%s reason=%s subject_sha256=%s\n", res.verdict, res.reason, res.subjectSHA)
	}
	for _, line := range res.report {
		say(stdout, "%s\n", line)
	}
	if res.verdict == "FAIL" {
		if suite != "screenshot" {
			say(stdout, "FRONTEND-%s verdict=FAIL reason=%s\n", strings.ToUpper(suite), res.reason)
		}
		return exitFail
	}
	if suite == "screenshot" {
		say(stdout, "%s\n", p.Screenshot.PassGate)
	}
	return exitPass
}

// acceptRun is J7A: the same raw decoder/eligibility/judge produces the raw
// result first; acceptance never converts a structural failure or an INVALID
// run into success, and the raw report stays byte-identical with or without a
// receipt.
func acceptRun(img *benchprofile.Image, p *protocol, runDir, pin string, stdout io.Writer) int {
	res, err := judgeRaw(img, p, runDir, "screenshot")
	if err != nil {
		return printInvalid(stdout, err)
	}
	say(stdout, "FRONTEND-SCREENSHOT verdict=%s reason=%s subject_sha256=%s\n", res.verdict, res.reason, res.subjectSHA)
	for _, line := range res.report {
		say(stdout, "%s\n", line)
	}
	obs := acceptanceObservation{
		Kind:          p.Acceptance.ObservationKind,
		Schema:        1,
		SubjectSHA256: res.subjectSHA,
		RawVerdict:    res.verdict,
	}
	switch {
	case res.verdict == "PASS":
		obs.AcceptanceVerdict, obs.Reason, obs.ApprovalSHA256 = "PASS", "native-pass", ""
	case res.reason != "screenshot_diff":
		// shell_region_missing and structural failures cannot be approved away.
		obs.AcceptanceVerdict, obs.Reason, obs.ApprovalSHA256 = "FAIL", "approval_required", ""
	case pin == "":
		obs.AcceptanceVerdict, obs.Reason, obs.ApprovalSHA256 = "FAIL", "approval_required", ""
	default:
		run, err := img.Locate(runDir)
		if err != nil {
			return printInvalid(stdout, err)
		}
		data, err := img.ReadImported(filepath.Join(img.RunPath(run), p.Acceptance.Receipt.Leaf), p.Acceptance.Receipt.MaxBytes, "approval")
		if err != nil {
			detail := "approval_invalid"
			if r, ok := benchprofile.InvalidReason(err); ok {
				detail = r
			}
			say(stdout, "FRONTEND-INVALID reason=approval_invalid detail=%s\n", detail)
			return exitInvalid
		}
		if err := validateReceipt(data, p, run, res.subjectSHA, pin); err != nil {
			say(stdout, "FRONTEND-INVALID reason=approval_invalid\n")
			return exitInvalid
		}
		obs.AcceptanceVerdict, obs.Reason, obs.ApprovalSHA256 = "PASS", "exact-owner-approval", pin
	}
	printObservation(stdout, p, obs)
	if obs.AcceptanceVerdict == "PASS" {
		say(stdout, "%s\n", p.Acceptance.AcceptGate)
		return exitPass
	}
	return exitFail
}

func printObservation(stdout io.Writer, p *protocol, obs acceptanceObservation) {
	values := map[string]any{
		"kind":               obs.Kind,
		"schema":             obs.Schema,
		"subject_sha256":     obs.SubjectSHA256,
		"raw_verdict":        obs.RawVerdict,
		"acceptance_verdict": obs.AcceptanceVerdict,
		"reason":             obs.Reason,
		"approval_sha256":    obs.ApprovalSHA256,
	}
	data, err := orderedMap(p.Acceptance.ObservationKeys, values).MarshalJSON()
	if err != nil {
		return
	}
	say(stdout, "%s\n", data)
}

func printInvalid(w io.Writer, err error) int {
	reason := "unknown"
	if r, ok := benchprofile.InvalidReason(err); ok {
		reason = r
	}
	say(w, "FRONTEND-INVALID reason=%s\n", reason)
	return exitInvalid
}

func say(w io.Writer, format string, args ...any) { _, _ = fmt.Fprintf(w, format, args...) }
