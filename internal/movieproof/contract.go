// Package movieproof is the sole codec and finite map for retained movie-loop
// evidence (parent movie-proof-contract). Producers (the host supervisor in
// deploy/dev/redact and the product tests in internal/proof) and the fixed
// read-only retained readers all encode and validate through this one schema.
package movieproof

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	Schema          = "boxset.movieproof.v1"
	MaxIdentity     = 8 << 10
	MaxTerminal     = 8 << 10
	MaxJourney      = 16 << 10
	MaxJournalRec   = 128
	MaxJournal      = 128 << 10
	MaxAggregate    = 192 << 10
	MaxTotalNS      = int64(3900) * int64(1e9)
	MaxBridgeNS     = int64(5) * int64(1e9)
	HostDomain      = "host_supervisor"
	ProofDomain     = "proof_child"
	ActiveSetup     = "active_setup"
	ImportPhase     = "import"
	OutcomeDone     = "completed"
	FixtureRunID    = "aaaaaaaa" + "aaaaaaaa" + "aaaaaaaa" + "aaaaaaaa"
	FixtureChal     = "bbbbbbbbbbbbbbbb" + "bbbbbbbbbbbbbbbb" + "bbbbbbbbbbbbbbbb" + "bbbbbbbbbbbbbbbb"
	PayloadName     = "movie.mp4"
	MaxPayloadBytes = int64(1 << 20)
)

type Mode string

const (
	ModeActual  Mode = "actual"
	ModeFixture Mode = "fixture"
)

var ComponentIDs = [9]string{"admin", "root", "client", "indexer", "key", "profile", "add", "explain", "import"}
var HostPhases = [5]string{"prerequisite_acquisition", "token_retrieval", "active_setup", "provider_download_wait", "verified_publication"}
var ChildStages = [5]string{"add", "search", "grab", "import", "rename"}

var RequiredReceiptByComponent = map[string]string{
	"admin": "receipt.admin", "root": "receipt.root", "client": "receipt.client",
	"indexer": "receipt.indexer", "key": "receipt.key", "profile": "receipt.profile",
	"add": "receipt.add", "explain": "receipt.explain", "import": "receipt.import",
}

// RequiredLoopReceipts are the actual loop receipt identities check-loop
// reconciles; presence of a name alone never substitutes for the typed fields.
var RequiredLoopReceipts = []string{
	"receipt.loop.login", "receipt.loop.download", "receipt.loop.payload",
	"receipt.loop.bridge", "receipt.loop.identify", "receipt.loop.place",
	"receipt.loop.link", "receipt.loop.queue", "receipt.loop.rename",
	"receipt.loop.restore", "receipt.loop.decrypt", "receipt.loop.absence",
}

var (
	ErrInvalid       = errors.New("movieproof: invalid")
	ErrFixtureOrigin = errors.New("movieproof: fixture_origin")
)

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

func ValidRunID(s string) bool  { return validHex(s, 32) }
func ValidDigest(s string) bool { return validHex(s, 64) }
func validHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func Digest(data []byte) string { sum := sha256.Sum256(data); return hex.EncodeToString(sum[:]) }

type ComponentTiming struct {
	ComponentID    string `json:"component_id"`
	ClockDomain    string `json:"clock_domain"`
	StartNS        int64  `json:"start_ns"`
	EndNS          int64  `json:"end_ns"`
	ElapsedNS      int64  `json:"elapsed_ns"`
	EnclosingPhase string `json:"enclosing_phase"`
	Outcome        string `json:"outcome"`
	Assistance     string `json:"assistance"`
	ReceiptID      string `json:"receipt_id"`
}

type PhaseTiming struct {
	Phase     string `json:"phase"`
	StartNS   int64  `json:"start_ns"`
	EndNS     int64  `json:"end_ns"`
	ElapsedNS int64  `json:"elapsed_ns"`
}

type GapTiming struct {
	GAPID     string `json:"gap_id"`
	StartNS   int64  `json:"start_ns"`
	EndNS     int64  `json:"end_ns"`
	ElapsedNS int64  `json:"elapsed_ns"`
}

type ChildStage struct {
	Stage       string `json:"stage"`
	ClockDomain string `json:"clock_domain"`
	StartNS     int64  `json:"start_ns"`
	EndNS       int64  `json:"end_ns"`
	ElapsedNS   int64  `json:"elapsed_ns"`
	Outcome     string `json:"outcome"`
	Assistance  string `json:"assistance"`
}

type BridgeReceipt struct {
	ClockDomain   string `json:"clock_domain"`
	TCompleteNS   int64  `json:"t_complete_ns"`
	TImportingNS  int64  `json:"t_importing_ns"`
	BridgeNS      int64  `json:"bridge_ns"`
	PayloadSHA256 string `json:"payload_sha256"`
	PayloadSize   int64  `json:"payload_size"`
	SampleCount   int64  `json:"sample_count"`
	Outcome       string `json:"outcome"`
}

type Journey struct {
	Schema       string            `json:"schema"`
	RunID        string            `json:"run_id"`
	Challenge    string            `json:"challenge"`
	Phases       []PhaseTiming     `json:"phases"`
	Components   []ComponentTiming `json:"components"`
	Gaps         []GapTiming       `json:"gaps"`
	TotalNS      int64             `json:"total_ns"`
	ChildStages  []ChildStage      `json:"child_stages"`
	Bridge       BridgeReceipt     `json:"bridge"`
	LoopReceipts []string          `json:"loop_receipts"`
}

type Origin struct {
	Mode          Mode   `json:"mode"`
	RunID         string `json:"run_id"`
	Challenge     string `json:"challenge"`
	SourceSHA256  string `json:"source_sha256"`
	HelperSHA256  string `json:"helper_sha256"`
	MapSHA256     string `json:"map_sha256"`
	FixtureSHA256 string `json:"fixture_sha256"`
	ToolSHA256    string `json:"tool_sha256"`
	ImageRef      string `json:"image_ref"`
	RunnerID      string `json:"runner_id"`
	CompanionID   string `json:"companion_id"`
}

type Identity struct {
	Schema    string `json:"schema"`
	RunID     string `json:"run_id"`
	Mode      Mode   `json:"mode"`
	Challenge string `json:"challenge"`
	Origin    Origin `json:"origin"`
}

type JournalRecord struct {
	Seq        int64  `json:"seq"`
	BoundaryID string `json:"boundary_id"`
	Reason     string `json:"reason"`
	Effect     string `json:"effect"`
	PrimarySeq int64  `json:"primary_seq"`
	CleanupOf  int64  `json:"cleanup_of"`
}

type Terminal struct {
	Schema          string `json:"schema"`
	RunID           string `json:"run_id"`
	Mode            Mode   `json:"mode"`
	State           string `json:"state"`
	Origin          Origin `json:"origin"`
	IdentitySHA256  string `json:"identity_sha256"`
	JournalSHA256   string `json:"journal_sha256"`
	JourneySHA256   string `json:"journey_sha256"`
	JournalRecords  int64  `json:"journal_records"`
	JourneyBytes    int64  `json:"journey_bytes"`
	IdentityBytes   int64  `json:"identity_bytes"`
	AssertExpected  int64  `json:"assert_expected"`
	AssertCollected int64  `json:"assert_collected"`
	AssertPassed    int64  `json:"assert_passed"`
	AssertFailed    int64  `json:"assert_failed"`
	AssertSkipped   int64  `json:"assert_skipped"`
	ProducerStatus  string `json:"producer_status"`
	SinkStatus      string `json:"sink_status"`
	CleanupStatus   string `json:"cleanup_status"`
	AckStatus       string `json:"ack_status"`
	PrimarySeq      int64  `json:"primary_seq"`
}

func assistanceOK(s string) bool { return s == "scripted" || s == "assisted" || s == "unassisted" }
func outcomeOK(s string) bool {
	return s == "completed" || s == "failed" || s == "blocked" || s == "unknown"
}

func checkedSub(end, start int64) (int64, error) {
	d := end - start
	if d < 0 || start < 0 || end < start {
		return 0, invalid("negative interval [%d,%d]", start, end)
	}
	return d, nil
}

// spanOK reports whether [start,end] is a valid checkedSub interval whose
// length equals elapsed.
func spanOK(start, end, elapsed int64) bool {
	d, err := checkedSub(end, start)
	return err == nil && d == elapsed
}

// ValidateJourney checks closed-9 host timing arithmetic, child stages and
// bridge. Acceptance additionally requires every outcome completed (below).
func ValidateJourney(j Journey) error {
	if j.Schema != Schema {
		return invalid("schema")
	}
	if !ValidRunID(j.RunID) || !ValidDigest(j.Challenge) {
		return invalid("run/challenge")
	}
	if len(j.Phases) != 5 || len(j.Components) != 9 || len(j.Gaps) != 9 {
		return invalid("counts phases=%d components=%d gaps=%d", len(j.Phases), len(j.Components), len(j.Gaps))
	}
	var prevEnd int64 = -1
	for i, p := range j.Phases {
		if p.Phase != HostPhases[i] {
			return invalid("phase order %d", i)
		}
		if !spanOK(p.StartNS, p.EndNS, p.ElapsedNS) || p.EndNS > MaxTotalNS {
			return invalid("phase arithmetic %s", p.Phase)
		}
		if prevEnd >= 0 && p.StartNS != prevEnd {
			return invalid("phase adjacency %s", p.Phase)
		}
		prevEnd = p.EndNS
	}
	if j.Phases[0].StartNS < 0 || j.TotalNS != j.Phases[4].EndNS-j.Phases[0].StartNS || j.TotalNS > MaxTotalNS {
		return invalid("total")
	}
	active := j.Phases[2]
	var compSum, gapSum int64
	cursor := active.StartNS
	for i := 0; i < 8; i++ {
		g := j.Gaps[i]
		if g.GAPID != fmt.Sprintf("gap_%d", i) || g.StartNS != cursor {
			return invalid("gap %d boundary", i)
		}
		if !spanOK(g.StartNS, g.EndNS, g.ElapsedNS) {
			return invalid("gap %d arithmetic", i)
		}
		gapSum += g.ElapsedNS
		cursor = g.EndNS
		c := j.Components[i]
		if err := validateComponent(c, i, ActiveSetup); err != nil {
			return err
		}
		if c.StartNS != cursor {
			return invalid("component %s start != gap end", c.ComponentID)
		}
		compSum += c.ElapsedNS
		cursor = c.EndNS
	}
	g := j.Gaps[8]
	if g.GAPID != "gap_8" || g.StartNS != cursor || g.EndNS != active.EndNS {
		return invalid("gap_8 boundary")
	}
	if !spanOK(g.StartNS, g.EndNS, g.ElapsedNS) {
		return invalid("gap_8 arithmetic")
	}
	gapSum += g.ElapsedNS
	if active.ElapsedNS != compSum+gapSum {
		return invalid("active_setup reconcile components=%d gaps=%d active=%d", compSum, gapSum, active.ElapsedNS)
	}
	imp := j.Components[8]
	if err := validateComponent(imp, 8, ImportPhase); err != nil {
		return err
	}
	if imp.StartNS != j.Phases[3].StartNS || imp.EndNS != j.Phases[4].EndNS ||
		imp.ElapsedNS != j.Phases[3].ElapsedNS+j.Phases[4].ElapsedNS {
		return invalid("import composite span")
	}
	if j.TotalNS != j.Phases[0].ElapsedNS+j.Phases[1].ElapsedNS+active.ElapsedNS+imp.ElapsedNS {
		return invalid("total reconcile")
	}
	if len(j.ChildStages) != 5 {
		return invalid("child stages %d", len(j.ChildStages))
	}
	prev := int64(-1)
	for i, s := range j.ChildStages {
		if s.Stage != ChildStages[i] || s.ClockDomain != ProofDomain || !assistanceOK(s.Assistance) || !outcomeOK(s.Outcome) {
			return invalid("child stage %d", i)
		}
		if !spanOK(s.StartNS, s.EndNS, s.ElapsedNS) || (prev >= 0 && s.StartNS < prev) {
			return invalid("child stage arithmetic %s", s.Stage)
		}
		prev = s.EndNS
	}
	b := j.Bridge
	if b.ClockDomain != ProofDomain || !ValidDigest(b.PayloadSHA256) || b.PayloadSize <= 0 || b.PayloadSize > 1<<20 || b.SampleCount != 1 {
		return invalid("bridge shape")
	}
	if !spanOK(b.TCompleteNS, b.TImportingNS, b.BridgeNS) {
		return invalid("bridge arithmetic")
	}
	if len(j.LoopReceipts) != len(RequiredLoopReceipts) {
		return invalid("loop receipts %d", len(j.LoopReceipts))
	}
	for i, r := range RequiredLoopReceipts {
		if j.LoopReceipts[i] != r {
			return invalid("loop receipt %d", i)
		}
	}
	return nil
}

func validateComponent(c ComponentTiming, i int, phase string) error {
	if c.ComponentID != ComponentIDs[i] || c.ClockDomain != HostDomain || c.EnclosingPhase != phase ||
		!assistanceOK(c.Assistance) || !outcomeOK(c.Outcome) || c.ReceiptID != RequiredReceiptByComponent[c.ComponentID] {
		return invalid("component %d shape", i)
	}
	if !spanOK(c.StartNS, c.EndNS, c.ElapsedNS) {
		return invalid("component %s arithmetic", c.ComponentID)
	}
	return nil
}

// Acceptance is the success predicate: valid arithmetic, every component
// completed, bridge within the healthy bound, all child stages completed.
func Acceptance(j Journey) error {
	if err := ValidateJourney(j); err != nil {
		return err
	}
	for _, c := range j.Components {
		if c.Outcome != OutcomeDone {
			return invalid("component %s outcome %s", c.ComponentID, c.Outcome)
		}
	}
	for _, s := range j.ChildStages {
		if s.Outcome != OutcomeDone {
			return invalid("child %s outcome %s", s.Stage, s.Outcome)
		}
	}
	if j.Bridge.Outcome != OutcomeDone || j.Bridge.BridgeNS > MaxBridgeNS {
		return invalid("bridge outcome/delay %d", j.Bridge.BridgeNS)
	}
	return nil
}

func (o Origin) valid() error {
	if o.Mode != ModeActual && o.Mode != ModeFixture {
		return invalid("origin mode")
	}
	if !ValidRunID(o.RunID) || !ValidDigest(o.Challenge) || !ValidDigest(o.RunnerID) || !ValidDigest(o.CompanionID) {
		return invalid("origin ids")
	}
	for _, d := range []string{o.SourceSHA256, o.HelperSHA256, o.MapSHA256, o.FixtureSHA256, o.ToolSHA256} {
		if !ValidDigest(d) {
			return invalid("origin digest")
		}
	}
	if o.ImageRef == "" || len(o.ImageRef) > 256 || strings.ContainsAny(o.ImageRef, " \t\n") {
		return invalid("origin image")
	}
	return nil
}

func (id Identity) Valid() error {
	if id.Schema != Schema || !ValidRunID(id.RunID) || !ValidDigest(id.Challenge) {
		return invalid("identity shape")
	}
	if err := id.Origin.valid(); err != nil {
		return err
	}
	if id.Mode != id.Origin.Mode || id.RunID != id.Origin.RunID || id.Challenge != id.Origin.Challenge {
		return invalid("identity/origin mismatch")
	}
	return nil
}

func (t Terminal) Valid() error {
	if t.Schema != Schema || !ValidRunID(t.RunID) {
		return invalid("terminal shape")
	}
	if err := t.Origin.valid(); err != nil {
		return err
	}
	if t.Mode != t.Origin.Mode || t.RunID != t.Origin.RunID {
		return invalid("terminal/origin mismatch")
	}
	for _, d := range []string{t.IdentitySHA256, t.JournalSHA256, t.JourneySHA256} {
		if !ValidDigest(d) {
			return invalid("terminal digest")
		}
	}
	return nil
}

// SuccessTerminal is the production acceptance predicate over a terminal.
func SuccessTerminal(t Terminal) error {
	if err := t.Valid(); err != nil {
		return err
	}
	if t.State != "completed" || t.AssertFailed != 0 || t.AssertSkipped != 0 ||
		t.AssertExpected <= 0 || t.AssertCollected != t.AssertExpected || t.AssertPassed != t.AssertExpected {
		return invalid("terminal assertions")
	}
	if t.ProducerStatus != "ok" || t.SinkStatus != "ok" || t.CleanupStatus != "ok" || t.AckStatus != "ok" {
		return invalid("terminal statuses")
	}
	return nil
}

// Encode is canonical JSON (struct field order), no trailing data.
func Encode(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// DecodeStrict rejects unknown fields, duplicate keys at any depth, trailing
// data (second decode must reach EOF past whitespace); null-presence is
// caught by shape validation (empty enum/digest).
func DecodeStrict(data []byte, v any) error {
	if len(data) == 0 || bytes.ContainsRune(data, 0) {
		return invalid("empty/nul")
	}
	if err := duplicateKeys(data); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return invalid("decode %v", err)
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return invalid("trailing")
	}
	return nil
}

// duplicateKeys walks one JSON value recursively, rejecting a repeated key
// in any object at any depth.
func duplicateKeys(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	return scanValue(dec)
}

func scanValue(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return invalid("shape %v", err)
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := map[string]bool{}
		for dec.More() {
			k, err := dec.Token()
			if err != nil {
				return invalid("key")
			}
			ks, _ := k.(string)
			if seen[ks] {
				return invalid("duplicate key %s", ks)
			}
			seen[ks] = true
			if err := scanValue(dec); err != nil {
				return err
			}
		}
		_, err := dec.Token()
		if err != nil {
			return invalid("object close")
		}
		return nil
	case '[':
		for dec.More() {
			if err := scanValue(dec); err != nil {
				return err
			}
		}
		_, err := dec.Token()
		if err != nil {
			return invalid("array close")
		}
		return nil
	}
	return nil
}

// IsFixtureOrigin reports whether o carries any fixture-constant value. The
// retained-reader barrier is content-based, never mode-string-only: a
// relabeled fixture set still trips on run/challenge/digests/container ids.
// The pinned companion image ref is shared by fixture and actual origins by
// design (the same pinned image), so it never trips the barrier alone.
func IsFixtureOrigin(o Origin) bool {
	f := FixtureOrigin()
	if o.Mode == ModeFixture || o.RunID == f.RunID || o.Challenge == f.Challenge ||
		o.SourceSHA256 == f.SourceSHA256 || o.HelperSHA256 == f.HelperSHA256 ||
		o.MapSHA256 == f.MapSHA256 || o.FixtureSHA256 == f.FixtureSHA256 ||
		o.ToolSHA256 == f.ToolSHA256 || o.RunnerID == f.RunnerID ||
		o.CompanionID == f.CompanionID {
		return true
	}
	return false
}

// IsFixtureIdentity is the barrier over identity+origin fields.
func IsFixtureIdentity(id Identity) bool {
	return id.Mode == ModeFixture || IsFixtureOrigin(id.Origin)
}

func DecodeJourney(data []byte) (Journey, error) {
	var j Journey
	if len(data) > MaxJourney {
		return j, invalid("journey cap")
	}
	if err := DecodeStrict(data, &j); err != nil {
		return j, err
	}
	return j, ValidateJourney(j)
}

func DecodeIdentity(data []byte) (Identity, error) {
	var id Identity
	if len(data) > MaxIdentity {
		return id, invalid("identity cap")
	}
	if err := DecodeStrict(data, &id); err != nil {
		return id, err
	}
	return id, id.Valid()
}

func DecodeTerminal(data []byte) (Terminal, error) {
	var t Terminal
	if len(data) > MaxTerminal {
		return t, invalid("terminal cap")
	}
	if err := DecodeStrict(data, &t); err != nil {
		return t, err
	}
	return t, t.Valid()
}

func DecodeJournal(data []byte) ([]JournalRecord, error) {
	if len(data) > MaxJournal {
		return nil, invalid("journal cap")
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) > MaxJournalRec {
		return nil, invalid("journal records")
	}
	out := make([]JournalRecord, 0, len(lines))
	var prev int64 = 0
	for i, line := range lines {
		if len(line) == 0 || len(line) > 1024 {
			return nil, invalid("journal line %d", i)
		}
		var r JournalRecord
		if err := DecodeStrict([]byte(line), &r); err != nil {
			return nil, err
		}
		if r.Seq != int64(i)+1 || r.Seq <= prev {
			return nil, invalid("journal seq %d", i)
		}
		if _, ok := lookupEmit(r.BoundaryID); !ok {
			return nil, invalid("journal boundary %s", r.BoundaryID)
		}
		prev = r.Seq
		out = append(out, r)
	}
	return out, nil
}

// --- Finite emit map (parent contract table) ---

type EmitLeaf struct {
	ID      string
	Seam    string
	Checks  string
	Offline string
}

const emitTSV = `bootstrap	argv,helper_build,helper_identity,redactor	repair exact bootstrap/input,zero supervised loop
runner.launch	start,status	inspect same invocation,no relaunch
runner.announcement	missing,shape,duplicate,bounds	repair capture/decoder before companion
runner.identity	inspect,full_id,name,label,image,command,challenge,policy	no foreign operation; exact receipt reconciliation
runner.readiness	exec,frame,deadline	last checkpoint unknown,no client action
client.create	command,receipt	reconcile exclusive receipt,never recreate
client.identity	inspect,full_id,name,label,image,challenge	preserve unknown ownership,no foreign cleanup
client.policy	namespace,user,caps,security,mounts,ports,logging,restart	refuse start,repair effective policy
client.config	source,copy,receipt	no auth fallback/log scraping
client.start	command,state	inspect same full ID,no second create
client.readiness	connect,auth,shape,deadline	repair private config/API,no grab
loop.add	effect,assertion	actual metadata/add/SSE correction
loop.search	effect,assertion	actual source/Engine/trace correction
grab.intent	commit,assertion	require zero Add,repair durable intent
grab.add	effect,ack	actual presence reconciliation before resend
grab.locate	effect,ambiguous	retain unknown,no blind retry
queue.poll	effect,transition,deadline	preserve cursor/state/reason,repair tracking
payload.manifest	identity,shape,size	no bridge/import,reconcile actual payload
payload.export	command,stream,status	preserve custody,no import
payload.validate	archive,type,name,links,bounds,digest,trailing	reject unsafe bytes,no extraction
payload.import	command,receipt,identity,digest	gate closed,reconcile exact receipt
loop.import	effect,assertion,timing	preserve intent/unknown,bridge-inclusive timing
loop.rename	effect,assertion	preserve bin/file/link,repair actual publication
loop.restore	effect,assertion	actual safe restore/link/decrypt,no dump
loop.auth	request,assertion	withhold auth proof,repair current boundary
child.protocol	decode,sequence,ack,deadline,output	last durable phase unknown,offline amplification
client.stop	request,grace,force	clean/forced/unknown distinct,primary retained
client.wait	command,state,deadline	no removal before actual terminal
client.remove	identity,state,command	retain bound residual,no broad cleanup
client.absent	query,present	absence unconfirmed,not cleanup success
runner.join	producer,sink,status,deadline	original exits/last checkpoint,no repeat
evidence.root	create,identity,lock	before-effect refusal or untouched exact root
evidence.identity	write,sync,publish	deny next effect,last durable binding only
evidence.journal	validate,write,sync	deny ack,preserve prefix/no dropped primary
evidence.journey	write,sync	no progress/cleanup on unretained timing
evidence.terminal	write,sync,publish,relation	no success/destructive cleanup acknowledgement
evidence.directory	sync	publication/ack unknown,suppress cleanup`

var emitLeaves []EmitLeaf
var emitIndex map[string]EmitLeaf

func init() {
	emitIndex = map[string]EmitLeaf{}
	for _, line := range strings.Split(emitTSV, "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 3 {
			panic("movieproof emit row")
		}
		for _, chk := range strings.Split(f[1], ",") {
			id := "movie." + f[0] + "." + chk
			if _, dup := emitIndex[id]; dup {
				panic("duplicate emit " + id)
			}
			leaf := EmitLeaf{ID: id, Seam: f[0], Checks: chk, Offline: f[2]}
			emitLeaves = append(emitLeaves, leaf)
			emitIndex[id] = leaf
		}
	}
}

func EmitLeaves() []EmitLeaf                { return append([]EmitLeaf(nil), emitLeaves...) }
func lookupEmit(id string) (EmitLeaf, bool) { l, ok := emitIndex[id]; return l, ok }
func LookupEmit(id string) (EmitLeaf, bool) { return lookupEmit(id) }

// --- Fixture set (codec-built, shared by helper tests and bootstrap export) ---

func fixtureDigest(label string) string { return Digest([]byte("boxset-movieproof-fixture/" + label)) }

func FixtureOrigin() Origin {
	return Origin{
		Mode: ModeFixture, RunID: FixtureRunID, Challenge: FixtureChal,
		SourceSHA256: fixtureDigest("source"), HelperSHA256: fixtureDigest("helper"),
		MapSHA256: fixtureDigest("map"), FixtureSHA256: fixtureDigest("fixture"),
		ToolSHA256: fixtureDigest("tool"),
		ImageRef:   "qbittorrentofficial/qbittorrent-nox:5.3.0-2@sha256:5c859d65d776fe9e0c8ecdf3d42afaeddc7e3cdcb560a630c14e4256c77b64e5",
		RunnerID:   fixtureDigest("runner"), CompanionID: fixtureDigest("companion"),
	}
}

func FixtureJourney() Journey {
	phases := []PhaseTiming{
		{HostPhases[0], 0, 100, 100},
		{HostPhases[1], 100, 200, 100},
		{HostPhases[2], 200, 325, 125},
		{HostPhases[3], 325, 425, 100},
		{HostPhases[4], 425, 525, 100},
	}
	var comps []ComponentTiming
	var gaps []GapTiming
	cursor := int64(200)
	for i := 0; i < 8; i++ {
		gaps = append(gaps, GapTiming{fmt.Sprintf("gap_%d", i), cursor, cursor + 5, 5})
		cursor += 5
		id := ComponentIDs[i]
		comps = append(comps, ComponentTiming{
			ComponentID: id, ClockDomain: HostDomain, StartNS: cursor, EndNS: cursor + 10,
			ElapsedNS: 10, EnclosingPhase: ActiveSetup, Outcome: OutcomeDone,
			Assistance: "scripted", ReceiptID: RequiredReceiptByComponent[id],
		})
		cursor += 10
	}
	gaps = append(gaps, GapTiming{"gap_8", cursor, cursor + 5, 5})
	comps = append(comps, ComponentTiming{
		ComponentID: "import", ClockDomain: HostDomain, StartNS: 325, EndNS: 525,
		ElapsedNS: 200, EnclosingPhase: ImportPhase, Outcome: OutcomeDone,
		Assistance: "scripted", ReceiptID: RequiredReceiptByComponent["import"],
	})
	var stages []ChildStage
	t := int64(0)
	for _, s := range ChildStages {
		stages = append(stages, ChildStage{s, ProofDomain, t, t + 100, 100, OutcomeDone, "scripted"})
		t += 100
	}
	return Journey{
		Schema: Schema, RunID: FixtureRunID, Challenge: FixtureChal,
		Phases: phases, Components: comps, Gaps: gaps, TotalNS: 525,
		ChildStages: stages,
		Bridge: BridgeReceipt{
			ClockDomain: ProofDomain, TCompleteNS: 1000, TImportingNS: 1500, BridgeNS: 500,
			PayloadSHA256: fixtureDigest("payload"), PayloadSize: 1024, SampleCount: 1, Outcome: OutcomeDone,
		},
		LoopReceipts: append([]string(nil), RequiredLoopReceipts...),
	}
}

// FixtureSet returns bounded retained-artifact bytes for one fixture run.
// Digests in the terminal bind the exact identity/journal/journey bytes.
func FixtureSet() (identity, journal, journey, terminal []byte, err error) {
	origin := FixtureOrigin()
	idObj := Identity{Schema: Schema, RunID: FixtureRunID, Mode: ModeFixture, Challenge: FixtureChal, Origin: origin}
	identity, err = Encode(idObj)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	journey, err = Encode(FixtureJourney())
	if err != nil {
		return nil, nil, nil, nil, err
	}
	recs := []JournalRecord{
		{Seq: 1, BoundaryID: "movie.loop.add.effect", Reason: "observed", Effect: "write", PrimarySeq: 1},
		{Seq: 2, BoundaryID: "movie.loop.import.timing", Reason: "observed", Effect: "write", PrimarySeq: 1},
	}
	var jb bytes.Buffer
	for _, r := range recs {
		b, e := Encode(r)
		if e != nil {
			return nil, nil, nil, nil, e
		}
		jb.Write(b)
	}
	journal = jb.Bytes()
	term := Terminal{
		Schema: Schema, RunID: FixtureRunID, Mode: ModeFixture, State: "completed", Origin: origin,
		IdentitySHA256: Digest(identity), JournalSHA256: Digest(journal), JourneySHA256: Digest(journey),
		JournalRecords: 2, JourneyBytes: int64(len(journey)), IdentityBytes: int64(len(identity)),
		AssertExpected: 12, AssertCollected: 12, AssertPassed: 12,
		ProducerStatus: "ok", SinkStatus: "ok", CleanupStatus: "ok", AckStatus: "ok",
		PrimarySeq: 1,
	}
	terminal, err = Encode(term)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	return identity, journal, journey, terminal, nil
}

// MapDigest binds the finite emit map bytes.
func MapDigest() string { return Digest([]byte(emitTSV)) }

// --- Control frames (sole owner) ------------------------------------------------
// Newline-JSON control vocabulary shared by the supervisor
// (deploy/dev/redact, alias supFrame) and the fixture child
// (internal/proof, alias ControlFrame). Request kinds:
// readiness/checkpoint/payload/final. Ack kinds:
// readiness-ack/checkpoint-ack/payload-receipt/final-ack. Payload frames
// carry the receipt triple (name/sha256/size). Sequence must be exactly
// consecutive (seq == lastSeq+1): a gap is as fatal as a replay.
type ControlFrame struct {
	Challenge string `json:"challenge"`
	Seq       int64  `json:"seq"`
	Kind      string `json:"kind"`
	Name      string `json:"name,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
	Size      int64  `json:"size,omitempty"`
	// Component names the finished host component on a "component" frame.
	Component string `json:"component,omitempty"`
	// Data carries bounded JSON: journey-start credentials (supervisor to
	// child) and the ChildReport (child to supervisor on "done").
	Data string `json:"data,omitempty"`
}

// ControlAckKind maps a request kind to its ack kind, "" if not a request.
func ControlAckKind(kind string) string {
	switch kind {
	case "readiness":
		return "readiness-ack"
	case "checkpoint":
		return "checkpoint-ack"
	case "payload":
		return "payload-receipt"
	case "journey-start":
		return "journey-start-ack"
	case "final":
		return "final-ack"
	}
	return ""
}

// Validate checks challenge, strictly consecutive sequence, and kind
// vocabulary (request or ack kinds pass; the ack mapping is separate).
func (f ControlFrame) Validate(challenge string, lastSeq int64) error {
	if f.Challenge != challenge || f.Seq != lastSeq+1 {
		return ErrInvalid
	}
	switch f.Kind {
	case "readiness", "checkpoint", "payload", "final", "journey-start",
		"component", "payload-ready", "done",
		"readiness-ack", "checkpoint-ack", "payload-receipt", "final-ack", "journey-start-ack":
		return nil
	default:
		return ErrInvalid
	}
}

// MaxChildReport bounds one "done" frame Data payload.
const MaxChildReport = 4096

// ChildReport is the proof_child receipt set carried on the child's "done"
// frame: five stage timings, the bridge receipt, and named absences the
// child could not observe through a real seam (never fabricated receipts).
type ChildReport struct {
	Stages []ChildStage  `json:"stages"`
	Bridge BridgeReceipt `json:"bridge"`
	Absent []string      `json:"absent,omitempty"`
}

// DecodeChildReport strict-decodes one bounded child report and checks its
// stage/bridge shapes (domains, arithmetic, sample count). Acceptance of
// outcomes is ValidateJourney's job once the report is embedded.
func DecodeChildReport(data []byte) (ChildReport, error) {
	var r ChildReport
	if len(data) == 0 || len(data) > MaxChildReport {
		return r, invalid("child report cap")
	}
	if err := DecodeStrict(data, &r); err != nil {
		return r, err
	}
	if len(r.Stages) != len(ChildStages) {
		return r, invalid("child report stages %d", len(r.Stages))
	}
	prev := int64(-1)
	for i, s := range r.Stages {
		if s.Stage != ChildStages[i] || s.ClockDomain != ProofDomain || !assistanceOK(s.Assistance) || !outcomeOK(s.Outcome) {
			return r, invalid("child report stage %d", i)
		}
		d, err := checkedSub(s.EndNS, s.StartNS)
		if err != nil || d != s.ElapsedNS || (prev >= 0 && s.StartNS < prev) {
			return r, invalid("child report stage arithmetic %s", s.Stage)
		}
		prev = s.EndNS
	}
	b := r.Bridge
	if b.ClockDomain != ProofDomain || !ValidDigest(b.PayloadSHA256) || b.PayloadSize <= 0 || b.PayloadSize > MaxPayloadBytes || b.SampleCount != 1 || !outcomeOK(b.Outcome) {
		return r, invalid("child report bridge shape")
	}
	bd, err := checkedSub(b.TImportingNS, b.TCompleteNS)
	if err != nil || bd != b.BridgeNS {
		return r, invalid("child report bridge arithmetic")
	}
	return r, nil
}
