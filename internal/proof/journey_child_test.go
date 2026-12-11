//go:build integration

package proof

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/client"
	"github.com/ViktorsBaikers/Boxset/internal/decision"
	"github.com/ViktorsBaikers/Boxset/internal/grab"
	"github.com/ViktorsBaikers/Boxset/internal/identify"
	"github.com/ViktorsBaikers/Boxset/internal/indexer"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/metadata"
	"github.com/ViktorsBaikers/Boxset/internal/movieproof"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/parse"
	"github.com/ViktorsBaikers/Boxset/internal/profile"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/server"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// This file is the wave-2b real child: under the supervisor's journey-start
// frame it drives the served product (setup/auth, roots, qBit companion,
// fixture Torznab indexer, API key + profile, add + automatic search,
// explain read, grab intent + driver add, completion poll), signals
// payload-ready, verifies the supervisor-bridged bytes under its rooted
// download directory, imports through identify/fileplace, previews rename
// and proves a loaded restore. Frame kinds (supervisor side in
// deploy/dev/redact): journey-start (sup, Data = qbit credentials JSON),
// component (child, Component = finished host component), payload-ready
// (child, Name/Size from the completed client observation), payload (sup,
// receipt triple for the bridged file), done (child, Data = ChildReport
// JSON), final (sup). One shared strictly-consecutive sequence across both
// directions. Seam notes: the movie grab runs at service level
// (effects.Grab) because no production constructor mints the durable
// user-execution row the HTTP grab names; the child inserts that row with
// the grab package's own digest format, replicated here. Import runs the
// effects composition's importer with Locate substituted by the bridged
// rooted path, because the companion's filesystem is not the runner's.
// No live providers: TMDB and Torznab are loopback fixtures.

const (
	journeyDataDir  = "/tmp/proof-data"
	journeyRootDir  = "/tmp/proof-root"
	journeyClientID = "proofqb"
	journeyPassword = "proof-owner-password-1"
	journeyFrameMax = 8192
)

var errJourneyFrame = errors.New("proof child journey: frame refused")

// journeyWorld is one step seam the frame handler drives. The real world
// builds the served product; tests substitute a scripted fake.
type journeyWorld interface {
	Admin(ctx context.Context) error
	Root(ctx context.Context) error
	Client(ctx context.Context) error
	Indexer(ctx context.Context) error
	KeyProfile(ctx context.Context) error
	Add(ctx context.Context) error
	Search(ctx context.Context) error
	Explain(ctx context.Context) error
	Grab(ctx context.Context) error
	PollComplete(ctx context.Context) (name string, size int64, err error)
	VerifyBridged(ctx context.Context, name, sha string, size int64) error
	Import(ctx context.Context) error
	Rename(ctx context.Context) error
	Restore(ctx context.Context) error
	Absent() []string
}

type journeyStartData struct {
	QBitUser string `json:"qbitUser"`
	QBitPass string `json:"qbitPass"`
}

// TestMovieProofChildJourney is the runner entry: skipped without a
// supervisor challenge, so ordinary runs stay inert.
func TestMovieProofChildJourney(t *testing.T) {
	chal := os.Getenv("BOXSET_PROOF_CHALLENGE")
	if chal == "" {
		t.Skip("no BOXSET_PROOF_CHALLENGE: journey child entry only")
	}
	world := &realJourneyWorld{}
	if err := runChildJourney(os.Stdin, os.Stdout, chal, world); err != nil {
		os.Exit(3)
	}
}

type journeyIO struct {
	rd      *bufio.Reader
	enc     *json.Encoder
	chal    string
	shared  int64
	started time.Time
}

func (j *journeyIO) recv() (ControlFrame, error) {
	line, err := j.rd.ReadBytes('\n')
	if err != nil || len(line) == 0 || len(line) > journeyFrameMax {
		return ControlFrame{}, errJourneyFrame
	}
	var f ControlFrame
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return ControlFrame{}, errJourneyFrame
	}
	if f.Validate(j.chal, j.shared) != nil {
		return ControlFrame{}, errJourneyFrame
	}
	j.shared = f.Seq
	return f, nil
}

func (j *journeyIO) send(f ControlFrame) error {
	j.shared++
	f.Challenge, f.Seq = j.chal, j.shared
	return j.enc.Encode(f)
}

func (j *journeyIO) ack(req ControlFrame) error {
	return j.send(ControlFrame{Kind: ControlAckKind(req.Kind), Name: req.Name, SHA256: req.SHA256, Size: req.Size})
}

func (j *journeyIO) elapsed() int64 { return time.Since(j.started).Nanoseconds() }

// runChildJourney is the frame loop, factored for in-process tests. The
// world factory receives the journey-start credentials.
func runChildJourney(rd io.Reader, wr io.Writer, challenge string, world journeyWorld) error {
	j := &journeyIO{rd: bufio.NewReader(rd), enc: json.NewEncoder(wr), chal: challenge}
	ctx := context.Background()
	// Pre-journey handshake mirrors the control child: readiness, checkpoint.
	for _, want := range []string{"readiness", "checkpoint"} {
		f, err := j.recv()
		if err != nil || f.Kind != want {
			return errJourneyFrame
		}
		if err := j.ack(f); err != nil {
			return errJourneyFrame
		}
	}
	f, err := j.recv()
	if err != nil || f.Kind != "journey-start" {
		return errJourneyFrame
	}
	var creds journeyStartData
	if err := json.Unmarshal([]byte(f.Data), &creds); err != nil || creds.QBitUser == "" || creds.QBitPass == "" {
		return errJourneyFrame
	}
	if rw, ok := world.(*realJourneyWorld); ok {
		rw.creds = creds
	}
	j.started = time.Now()
	if err := j.ack(f); err != nil {
		return errJourneyFrame
	}
	stages := make([]movieproof.ChildStage, 0, 5)
	stage := func(name string, fn func() error) error {
		begin := j.elapsed()
		err := fn()
		stages = append(stages, movieproof.ChildStage{
			Stage: name, ClockDomain: movieproof.ProofDomain,
			StartNS: begin, EndNS: j.elapsed(), Outcome: movieproof.OutcomeDone, Assistance: "scripted",
		})
		stages[len(stages)-1].ElapsedNS = stages[len(stages)-1].EndNS - begin
		if err != nil {
			stages[len(stages)-1].Outcome = "failed"
			fmt.Fprintf(os.Stderr, "proof journey step %s: %v\n", name, err)
		}
		return err
	}
	component := func(name string) error {
		return j.send(ControlFrame{Kind: "component", Component: name})
	}
	stepFail := func(name string, err error) error {
		fmt.Fprintf(os.Stderr, "proof journey step %s: %v\n", name, err)
		return errJourneyFrame
	}
	// step runs one component step: fn's error goes through stepFail, each
	// component send maps to errJourneyFrame, matching the inline pairs.
	step := func(name string, fn func() error, components ...string) error {
		if err := fn(); err != nil {
			return stepFail(name, err)
		}
		for _, c := range components {
			if err := component(c); err != nil {
				return errJourneyFrame
			}
		}
		return nil
	}
	if err := step("admin", func() error { return world.Admin(ctx) }, "admin"); err != nil {
		return errJourneyFrame
	}
	if err := step("root", func() error { return world.Root(ctx) }, "root"); err != nil {
		return errJourneyFrame
	}
	if err := step("client", func() error { return world.Client(ctx) }, "client"); err != nil {
		return errJourneyFrame
	}
	if err := step("indexer", func() error { return world.Indexer(ctx) }, "indexer"); err != nil {
		return errJourneyFrame
	}
	if err := step("keyprofile", func() error { return world.KeyProfile(ctx) }, "key", "profile"); err != nil {
		return errJourneyFrame
	}
	if err := stage("add", func() error { return world.Add(ctx) }); err != nil {
		return errJourneyFrame
	}
	if err := stage("search", func() error { return world.Search(ctx) }); err != nil {
		return errJourneyFrame
	}
	if err := component("add"); err != nil {
		return errJourneyFrame
	}
	if err := step("explain", func() error { return world.Explain(ctx) }, "explain"); err != nil {
		return errJourneyFrame
	}
	var obsName string
	var obsSize int64
	var tComplete int64
	grabErr := stage("grab", func() error {
		if err := world.Grab(ctx); err != nil {
			return err
		}
		var err error
		obsName, obsSize, err = world.PollComplete(ctx)
		tComplete = j.elapsed()
		return err
	})
	if grabErr != nil {
		return errJourneyFrame
	}
	if err := j.send(ControlFrame{Kind: "payload-ready", Name: obsName, Size: obsSize}); err != nil {
		return errJourneyFrame
	}
	pf, err := j.recv()
	if err != nil || pf.Kind != "payload" || pf.Name != obsName {
		return errJourneyFrame
	}
	if err := world.VerifyBridged(ctx, pf.Name, pf.SHA256, pf.Size); err != nil {
		return stepFail("verify-bridged", err)
	}
	tImporting := j.elapsed()
	if err := j.ack(pf); err != nil {
		return errJourneyFrame
	}
	if err := stage("import", func() error { return world.Import(ctx) }); err != nil {
		return errJourneyFrame
	}
	if err := stage("rename", func() error { return world.Rename(ctx) }); err != nil {
		return errJourneyFrame
	}
	if err := world.Restore(ctx); err != nil {
		return stepFail("restore", err)
	}
	report := movieproof.ChildReport{
		Stages: stages,
		Bridge: movieproof.BridgeReceipt{
			ClockDomain: movieproof.ProofDomain, TCompleteNS: tComplete, TImportingNS: tImporting,
			BridgeNS: tImporting - tComplete, PayloadSHA256: pf.SHA256, PayloadSize: pf.Size,
			SampleCount: 1, Outcome: movieproof.OutcomeDone,
		},
		Absent: world.Absent(),
	}
	raw, err := movieproof.Encode(report)
	if err != nil || len(raw) > movieproof.MaxChildReport {
		return errJourneyFrame
	}
	if err := j.send(ControlFrame{Kind: "done", Data: strings.TrimSpace(string(raw))}); err != nil {
		return errJourneyFrame
	}
	ff, err := j.recv()
	if err != nil || ff.Kind != "final" {
		return errJourneyFrame
	}
	if err := j.ack(ff); err != nil {
		return errJourneyFrame
	}
	return nil
}

// --- Real world ------------------------------------------------------------

type realJourneyWorld struct {
	creds    journeyStartData
	dataDir  string
	rootDir  string
	base     string
	cookie   string
	apiKey   string
	actor    auth.Actor
	session  auth.Session
	db       *store.DB
	srv      *server.Server
	effects  *server.Effects
	listener net.Listener
	indexer  *indexer.Source
	tmdbSrv  *httptest.Server
	torzSrv  *httptest.Server
	paySrv   *httptest.Server

	payload    []byte
	payloadSHA string
	torrent    []byte
	infohash   string
	torrentURL string
	indexerID  int64
	titleID    int64
	slotID     int64
	release    indexer.Release
	searchDL   int64 // retained search id from the checkpoint
	built      bool
}

func (w *realJourneyWorld) log() *slog.Logger { return slog.New(slog.DiscardHandler) }

func (w *realJourneyWorld) Admin(ctx context.Context) error {
	if w.built {
		return nil
	}
	w.built = true
	w.dataDir, w.rootDir = journeyDataDir, journeyRootDir
	for _, d := range []string{w.dataDir, filepath.Join(w.rootDir, "downloads")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	if err := os.Setenv("BOXSET_MEDIA_ROOT", w.rootDir); err != nil {
		return err
	}
	if err := os.Setenv("BOXSET_MEDIA_ROOT_ID", "media"); err != nil {
		return err
	}
	w.payload = make([]byte, 256<<10)
	for i := range w.payload {
		w.payload[i] = byte(i*31 + 7)
	}
	sum := sha256.Sum256(w.payload)
	w.payloadSHA = hex.EncodeToString(sum[:])
	if err := w.buildFixtures(); err != nil {
		return err
	}
	db, err := store.Open(ctx, filepath.Join(w.dataDir, "boxset.db"), store.Options{})
	if err != nil {
		return err
	}
	w.db = db
	setup := auth.NewSetup(db, auth.NewHasher(), w.dataDir)
	if _, err := setup.Arm(ctx, ""); err != nil {
		return err
	}
	tokenRaw, err := os.ReadFile(filepath.Join(w.dataDir, auth.TokenFileName))
	if err != nil {
		return err
	}
	srv, err := server.New("")
	if err != nil {
		return err
	}
	w.srv = srv
	effects, err := server.NewEffects(db, setup, server.ServeConfig{DataDir: w.dataDir, Version: "proof"}, w.log(), srv)
	if err != nil {
		return err
	}
	w.effects = effects
	if reason, err := effects.Secrets.Check(ctx); err != nil || reason != "" {
		return fmt.Errorf("installation key check %q: %w", reason, err)
	}
	noopSlot := func(context.Context) (func(), error) { return func() {}, nil }
	metaClient := metadata.NewClient(db, outbound.New(outbound.Config{Slot: noopSlot, Version: "proof"}), effects.Secrets, metadata.Config{EnvKey: "fixture-key", BaseURL: w.tmdbSrv.URL})
	srcClient := outbound.New(outbound.Config{Slot: noopSlot, Version: "proof"})
	w.indexer = indexer.New(db, srcClient, secret.New(db, w.dataDir), indexer.Config{Now: time.Now, Log: w.log()})
	srv.Attach(server.Backend{
		Setup: setup, DB: db, Log: w.log(), Version: "proof",
		Jobs: effects.Jobs, Hub: effects.Hub, Library: effects.Library, Metadata: metaClient,
		Indexer: w.indexer, Posters: effects.Posters, Artwork: effects.Artwork,
		Grab: effects.Grab, GrabDrivers: effects.Drivers, Clients: effects.Clients,
		Secrets: effects.Secrets, Queue: effects.Queue, Roots: effects.Roots,
		Placer: effects.Placer, Decision: effects.Decision,
	})
	srv.SetState(server.Ready)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	w.listener = l
	w.base = "http://" + l.Addr().String()
	go func() { _ = srv.Serve(l) }()
	// Setup + login over the served API.
	code, _, err := w.do("POST", "/api/v1/setup", `{"username":"owner","password":"`+journeyPassword+`"}`, map[string]string{
		"Authorization": "Bearer " + strings.TrimSpace(string(tokenRaw)),
	})
	if err != nil || code != http.StatusCreated {
		return fmt.Errorf("setup %d %w", code, err)
	}
	hdr, err := w.doH("POST", "/api/v1/session", `{"username":"owner","password":"`+journeyPassword+`"}`, nil)
	if err != nil || hdr.StatusCode != http.StatusCreated {
		return fmt.Errorf("login %d %w", hdr.StatusCode, err)
	}
	for _, c := range hdr.Cookies() {
		w.cookie = c.Name + "=" + c.Value
	}
	if w.cookie == "" {
		return errors.New("login issued no cookie")
	}
	sess, _, _, err := setup.Sessions().Login(ctx, "owner", journeyPassword)
	if err != nil {
		return err
	}
	w.session = sess
	w.actor = auth.ActorOf(sess)
	return nil
}

func (w *realJourneyWorld) buildFixtures() error {
	// Payload webseed server with Range support (probe-verified shape).
	payload := w.payload
	w.paySrv = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/movie.mp4" {
			http.NotFound(rw, r)
			return
		}
		rng := r.Header.Get("Range")
		if strings.HasPrefix(rng, "bytes=") {
			var a, b int64 = 0, int64(len(payload)) - 1
			parts := strings.SplitN(strings.TrimPrefix(rng, "bytes="), "-", 2)
			if v, err := strconv.ParseInt(parts[0], 10, 64); err == nil {
				a = v
			}
			if len(parts) == 2 && parts[1] != "" {
				if v, err := strconv.ParseInt(parts[1], 10, 64); err == nil {
					b = v
				}
			}
			if a < 0 || b < a || a >= int64(len(payload)) {
				http.Error(rw, "range", http.StatusRequestedRangeNotSatisfiable)
				return
			}
			if b >= int64(len(payload)) {
				b = int64(len(payload)) - 1
			}
			chunk := payload[a : b+1]
			rw.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", a, b, len(payload)))
			rw.Header().Set("Accept-Ranges", "bytes")
			rw.WriteHeader(http.StatusPartialContent)
			_, _ = rw.Write(chunk)
			return
		}
		rw.Header().Set("Accept-Ranges", "bytes")
		rw.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		_, _ = rw.Write(payload)
	}))
	w.torrentURL = w.paySrv.URL + "/movie.mp4"
	// Minimal single-file torrent (stdlib bencode, keys sorted).
	const pieceLen = 16384
	var pieces []byte
	for i := 0; i < len(payload); i += pieceLen {
		end := min(i+pieceLen, len(payload))
		h := sha1.Sum(payload[i:end])
		pieces = append(pieces, h[:]...)
	}
	info := benMap{
		"name":         benStr("movie.mp4"),
		"piece length": benInt(pieceLen),
		"pieces":       []byte(pieces),
		"length":       benInt(len(payload)),
	}
	infoRaw := benEncode(info)
	ih := sha1.Sum(infoRaw)
	w.infohash = hex.EncodeToString(ih[:])
	w.torrent = benEncode(benMap{
		"announce": benStr(""),
		"info":     info,
		"url-list": []any{benStr(w.torrentURL)},
	})
	// Fixture TMDB.
	w.tmdbSrv = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/movie/603" {
			_, _ = io.WriteString(rw, `{"id":603,"title":"Proof Movie","release_date":"2024-03-01","runtime":100}`)
			return
		}
		http.NotFound(rw, r)
	}))
	// Fixture Torznab: caps + one movie release whose link serves the torrent.
	torrent := w.torrent
	feed := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<rss xmlns:torznab="http://torznab.com/schemas/2015/feed"><channel><title>Proof</title><item>
<title>Proof.Movie.2024.1080p.WEB-DL.x264-PROOF</title>
<link>%s/torrent/movie.torrent</link><guid>proof-1</guid>
<pubDate>Mon, 01 Jan 2024 00:00:00 +0000</pubDate>
<enclosure url="%s/torrent/movie.torrent" length="%d" type="application/x-bittorrent"/>
<torznab:attr name="size" value="%d"/>
<torznab:attr name="infohash" value="%s"/>
<torznab:attr name="seeders" value="7"/><torznab:attr name="peers" value="7"/>
<torznab:attr name="category" value="2000"/><torznab:attr name="category" value="2040"/>
<torznab:attr name="tmdbid" value="603"/>
</item></channel></rss>`, "{SELF}", "{SELF}", len(torrent), len(payload), w.infohash)
	var self string
	w.torzSrv = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("apikey") != "secret-key" {
			http.Error(rw, "wrong key", http.StatusUnauthorized)
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/torrent/movie.torrent"):
			rw.Header().Set("Content-Type", "application/x-bittorrent")
			_, _ = rw.Write(torrent)
		case r.URL.Query().Get("t") == "caps":
			_, _ = io.WriteString(rw, torznabCapsProof)
		default:
			_, _ = io.WriteString(rw, strings.ReplaceAll(feed, "{SELF}", self))
		}
	}))
	self = w.torzSrv.URL
	return nil
}

const torznabCapsProof = `<?xml version="1.0" encoding="UTF-8"?>
<caps><server version="2.0" title="Proof Torznab"/><limits max="100" default="50"/>
<searching><search available="yes" supportedParams="q"/><tv-search available="yes" supportedParams="q,tvdbid,season,ep"/><movie-search available="yes" supportedParams="q,imdbid"/></searching>
<categories><category id="2000" name="Movies"><subcat id="2040" name="Movies/HD"/></category><category id="5000" name="TV"/></categories></caps>`

// --- minimal bencode ---
type benMap map[string]any

func benStr(s string) []byte { return []byte(s) }
func benInt(v int) int64     { return int64(v) }

func benEncode(v any) []byte {
	var b bytes.Buffer
	benWrite(&b, v)
	return b.Bytes()
}

func benWrite(b *bytes.Buffer, v any) {
	switch t := v.(type) {
	case benMap:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		for i := 1; i < len(keys); i++ {
			for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
				keys[j], keys[j-1] = keys[j-1], keys[j]
			}
		}
		b.WriteByte('d')
		for _, k := range keys {
			benWrite(b, []byte(k))
			benWrite(b, t[k])
		}
		b.WriteByte('e')
	case []any:
		b.WriteByte('l')
		for _, x := range t {
			benWrite(b, x)
		}
		b.WriteByte('e')
	case []byte:
		fmt.Fprintf(b, "%d:", len(t))
		b.Write(t)
	case int64:
		fmt.Fprintf(b, "i%de", t)
	case string:
		fmt.Fprintf(b, "%d:%s", len(t), t)
	}
}

func (w *realJourneyWorld) do(method, path, body string, hdr map[string]string) (int, []byte, error) {
	resp, err := w.doH(method, path, body, hdr)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	return resp.StatusCode, data, err
}

func (w *realJourneyWorld) doH(method, path, body string, hdr map[string]string) (*http.Response, error) {
	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, w.base+path, rdr)
	if err != nil {
		return nil, err
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if w.cookie != "" {
		req.Header.Set("Cookie", w.cookie)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	return http.DefaultClient.Do(req)
}

func (w *realJourneyWorld) Root(ctx context.Context) error {
	root, err := os.OpenRoot(w.rootDir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if _, err := root.Open("../escape"); err == nil {
		return errors.New("root traversal admitted")
	}
	f, err := root.Create("downloads/.probe")
	if err != nil {
		return err
	}
	_ = f.Close()
	return root.Remove("downloads/.probe")
}

func (w *realJourneyWorld) Client(ctx context.Context) error {
	_, raw, err := w.do("GET", "/api/v1/settings/clients/schema?kind=qbittorrent", "", nil)
	if err != nil {
		return err
	}
	var schema struct {
		Implementation string `json:"implementation"`
		Version        string `json:"version"`
		APIVersion     string `json:"apiVersion"`
		Revision       int64  `json:"revision"`
		Digest         string `json:"digest"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil || schema.Digest == "" {
		return fmt.Errorf("client schema: %w", err)
	}
	body, _ := json.Marshal(map[string]any{
		"clientId": journeyClientID, "requestId": "0123456789abcdef0123456789abcdef", "kind": "qbittorrent",
		"implementation": schema.Implementation, "version": schema.Version, "apiVersion": schema.APIVersion,
		"schemaRevision": schema.Revision, "schemaDigest": schema.Digest,
		"fields": []string{"name", "originScheme", "originHost", "originPort", "category"},
		"values": map[string]any{
			"name": "ProofQBit", "originScheme": "http", "originHost": "127.0.0.1",
			"originPort": 8080, "category": "movies",
		},
		"secrets": []map[string]any{
			{"field": "username", "action": "replace", "value": w.creds.QBitUser},
			{"field": "password", "action": "replace", "value": w.creds.QBitPass},
		},
	})
	code, raw, err := w.do("POST", "/api/v1/settings/clients", string(body), nil)
	if err != nil || code != http.StatusCreated {
		return fmt.Errorf("client save %d %s %w", code, raw, err)
	}
	code, raw, err = w.do("POST", "/api/v1/settings/clients/"+journeyClientID+"/test", "", nil)
	if err != nil || code != http.StatusOK || !strings.Contains(string(raw), `"state":"ok"`) {
		if driver, derr := w.effects.Drivers.Driver(ctx, journeyClientID); derr == nil {
			err = driver.Test(ctx)
		}
		return fmt.Errorf("client test %d %s: %w", code, raw, err)
	}
	return nil
}

func (w *realJourneyWorld) Indexer(ctx context.Context) error {
	// Service seam (automaticSearchFixture pattern): the HTTP create route
	// rolls the row back when its inline caps test fails, hiding the cause;
	// the source owner Save+Test surfaces it and admits the revision.
	savedRow, err := w.indexer.Save(ctx, indexer.SaveInput{
		Key: "proof", Name: "Proof", Kind: "torznab", BaseURL: w.torzSrv.URL, APIPath: "/api",
		APIKey: "secret-key", APILimit: 100, APIWindowSeconds: 60, GrabLimit: 100, GrabWindowSeconds: 60,
	})
	if err != nil {
		return fmt.Errorf("indexer save: %w", err)
	}
	if _, _, err := w.indexer.Test(ctx, savedRow.ID); err != nil {
		return fmt.Errorf("indexer test: %w", err)
	}
	w.indexerID = int64(savedRow.ID)
	// Admit the tested revision: enable through the source owner (the same
	// save the search composition requires after a caps exchange).
	row, err := w.indexer.Get(ctx, savedRow.ID)
	if err != nil {
		return err
	}
	if _, err := w.indexer.Save(ctx, indexer.SaveInput{
		ID: row.ID, Key: row.Key, Name: row.Name, Kind: row.Kind, BaseURL: row.BaseURL,
		APIPath: row.APIPath, Enabled: true, APILimit: row.APILimit, APIWindowSeconds: row.APIWindowSeconds,
		GrabLimit: row.GrabLimit, GrabWindowSeconds: row.GrabWindowSeconds,
		ExpectedRevision: row.ConfigRevision,
	}); err != nil {
		return err
	}
	return nil
}

func (w *realJourneyWorld) KeyProfile(ctx context.Context) error {
	_, key, err := w.effects.Keys.Create(ctx, "owner", "proof", "read")
	if err != nil {
		return err
	}
	w.apiKey = key
	if code, _, err := w.do("GET", "/api/v1/session", "", map[string]string{"X-Api-Key": "bxk_" + strings.Repeat("A", 43)}); err != nil || code != http.StatusUnauthorized {
		return fmt.Errorf("wrong key %d %w", code, err)
	}
	if code, _, err := w.do("GET", "/api/v1/session", "", map[string]string{"X-Api-Key": key}); err != nil || code != http.StatusOK {
		return fmt.Errorf("right key %d %w", code, err)
	}
	// Profile seam: seeded profile read + CAS patch so the tiny synthetic
	// release fits the size band, mirroring the profile schedule test.
	var prof profile.Profile
	if err := w.db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		prof, err = profile.Read(ctx, tx, "HD-1080p")
		return err
	}); err != nil {
		return err
	}
	max := int64(12000)
	if err := w.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := profile.Update(ctx, tx, "HD-1080p", profile.Patch{
			ExpectedRevision: prof.Revision, Cutoff: prof.Cutoff, SizeMinMiB: 0, SizeMaxMiB: &max, Items: prof.Items,
		})
		return err
	}); err != nil {
		return err
	}
	_, raw, err := w.do("GET", "/api/v1/settings/profiles", "", nil)
	if err != nil || !strings.Contains(string(raw), "HD-1080p") {
		return fmt.Errorf("profiles read %w", err)
	}
	return nil
}

func (w *realJourneyWorld) Add(ctx context.Context) error {
	if err := w.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO library (id, name, default_monitored, default_naming_language, default_search_language, default_profile)
			VALUES (1, 'Movies', 1, 'en', 'en', 'HD-1080p')`)
		return err
	}); err != nil {
		return err
	}
	code, raw, err := w.do("POST", "/api/v1/movies", `{"tmdbId":603,"libraryId":1,"profile":"HD-1080p","monitored":true}`, nil)
	if err != nil || code != http.StatusCreated {
		return fmt.Errorf("movie add %d %s %w", code, raw, err)
	}
	var detail struct {
		ID     int64 `json:"id"`
		SlotID int64 `json:"slotId"`
	}
	if err := json.Unmarshal(raw, &detail); err != nil || detail.ID <= 0 {
		return fmt.Errorf("movie detail: %w", err)
	}
	w.titleID, w.slotID = detail.ID, detail.SlotID
	if w.slotID <= 0 {
		detail2, err := w.effects.Library.MovieDetail(ctx, w.titleID)
		if err != nil {
			return err
		}
		w.slotID = int64(detail2.SlotID)
	}
	return nil
}

func (w *realJourneyWorld) Search(ctx context.Context) error {
	reqID := strings.Repeat("0123456789abcdef", 2)
	body := fmt.Sprintf(`{"slotId":%d,"mode":"automatic","requestId":"%s"}`, w.slotID, reqID)
	code, raw, err := w.do("POST", fmt.Sprintf("/api/v1/movies/%d/search", w.titleID), body, nil)
	if err != nil || code != http.StatusAccepted {
		return fmt.Errorf("automatic search %d %s %w", code, raw, err)
	}
	var cp struct {
		ID       int64  `json:"id"`
		State    string `json:"state"`
		Outcome  string `json:"outcome"`
		Complete uint32 `json:"completedQueries"`
		Total    uint32 `json:"totalQueries"`
	}
	if err := json.Unmarshal(raw, &cp); err != nil || cp.State != "complete" || cp.Total == 0 || cp.Complete != cp.Total {
		return fmt.Errorf("search checkpoint %+v %w", cp, err)
	}
	w.searchDL = cp.ID
	page := fmt.Sprintf("/api/v1/movies/%d/searches/%d", w.titleID, cp.ID)
	code, raw, err = w.do("GET", page, "", nil)
	if err != nil || code != http.StatusOK || !strings.Contains(string(raw), "Proof.Movie.2024") {
		return fmt.Errorf("search page %d %s %w", code, raw, err)
	}
	// Interactive search leaves the retained release grab-selectable.
	code, raw, err = w.do("POST", "/api/v1/releases/search", fmt.Sprintf(`{"indexerId":%d,"query":"Proof Movie"}`, w.indexerID), nil)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("interactive search %d %s %w", code, raw, err)
	}
	var found struct {
		Releases []indexer.Release `json:"releases"`
	}
	if err := json.Unmarshal(raw, &found); err != nil || len(found.Releases) == 0 || found.Releases[0].Artifact == nil {
		return fmt.Errorf("interactive releases: %w", err)
	}
	w.release = found.Releases[0]
	return nil
}

func (w *realJourneyWorld) Explain(ctx context.Context) error {
	code, _, err := w.do("GET", fmt.Sprintf("/api/v1/movies/%d/management", w.titleID), "", nil)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("management %d %w", code, err)
	}
	var passes int
	if err := w.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM decision_pass WHERE title_id = ?`, w.titleID).Scan(&passes)
	}); err != nil {
		return err
	}
	if passes < 1 {
		return fmt.Errorf("decision passes = %d", passes)
	}
	return nil
}

// grabDigests replicates the grab package's execution binding format
// (grabPayloadDigest/executionBindingDigest): NUL-joined parts, sha256 hex.
func grabDigest(parts ...string) string {
	h := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(h[:])
}

func (w *realJourneyWorld) Grab(ctx context.Context) error {
	principal, err := auth.SessionPrincipal(w.session)
	if err != nil {
		return err
	}
	subject, err := auth.PersistentSubjectFor(principal)
	if err != nil {
		return err
	}
	var installation string
	if err := w.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT install_id FROM installation WHERE id = 1`).Scan(&installation)
	}); err != nil {
		return err
	}
	rel := w.release
	req := grab.Request{
		Execution: grab.Execution{ID: 9001},
		ClientID:  journeyClientID,
		Release: grab.Release{
			ID: rel.Ref.ID, Revision: rel.Ref.Revision, SearchID: rel.Ref.SearchID, QueryID: rel.Ref.QueryID,
			ArtifactID: rel.Artifact.ID, ArtifactKind: "torrent", Key: rel.Key, Title: rel.Title,
			Protocol: client.ProtocolTorrent,
		},
		Slots: []int64{w.slotID},
	}
	payloadDigest := grabDigest("boxset.grab.payload", "1", req.ClientID,
		fmt.Sprint(req.Release.ID), fmt.Sprint(req.Release.Revision), fmt.Sprint(req.Release.SearchID),
		fmt.Sprint(req.Release.QueryID), req.Release.Key, string(req.Release.Protocol), fmt.Sprint(w.slotID))
	binding := grabDigest("boxset.execution.binding", "1", installation, string(subject.Kind), string(subject.Key),
		"grab", "release", fmt.Sprint(req.Release.ID), payloadDigest)
	now := time.Now().Unix()
	if err := w.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO auth_execution (id, installation_id, origin, operation_kind, operation_id, resource_kind, resource_id,
			subject_kind, subject_key, subject_user_id, credential_kind, credential_revision, permission_revision,
			identity_config_revision, restore_epoch, accepted_rights, payload_sha256, binding_sha256, expires_at, created_at)
			VALUES (9001, ?, 'user_execution', 'grab', 1, 'release', ?, ?, ?, 1, 'key', 1, 1, 1, 1, '["library:manage"]', ?, ?, ?, ?)`,
			installation, int64(req.Release.ID), string(subject.Kind), string(subject.Key), payloadDigest, binding, now+3600, now)
		return err
	}); err != nil {
		return err
	}
	receipt, err := w.effects.Grab.Grab(ctx, w.actor, req)
	if err != nil {
		return fmt.Errorf("grab: %w", err)
	}
	_ = receipt
	if err := w.admitMember(ctx); err != nil {
		return fmt.Errorf("grab admit: %w", err)
	}
	return nil
}

func (w *realJourneyWorld) PollComplete(ctx context.Context) (string, int64, error) {
	driver, err := w.effects.Drivers.Driver(ctx, journeyClientID)
	if err != nil {
		return "", 0, err
	}
	poller, ok := driver.(client.Poller)
	if !ok {
		return "", 0, errors.New("driver is not a poller")
	}
	deadline := time.Now().Add(180 * time.Second)
	for time.Now().Before(deadline) {
		// Completion is the queue poll's own transition (exactly one
		// completed observation); a separate driver Observe can race
		// ahead of it and leave the item still downloading at import.
		report, err := w.effects.Queue.Poll(ctx, journeyClientID, poller)
		if err != nil {
			return "", 0, err
		}
		if report.Completed > 0 {
			obs, err := poller.Observe(ctx)
			if err != nil {
				return "", 0, err
			}
			for _, o := range obs {
				if o.State == client.ItemCompleted && o.Name != "" {
					return filepath.Base(o.ContentPath), o.SizeBytes, nil
				}
			}
			return "", 0, errors.New("poll completed but driver shows no completed item")
		}
		select {
		case <-ctx.Done():
			return "", 0, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	return "", 0, errors.New("download never completed")
}

func (w *realJourneyWorld) VerifyBridged(ctx context.Context, name, sha string, size int64) error {
	root, err := os.OpenRoot(w.rootDir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	f, err := root.Open(filepath.Join("downloads", name))
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return err
	}
	if n != size || hex.EncodeToString(h.Sum(nil)) != sha {
		return fmt.Errorf("bridged payload mismatch size=%d", n)
	}
	return nil
}

func (w *realJourneyWorld) Import(ctx context.Context) error {
	parser, err := parse.NewParser(parse.Options{Now: time.Now, Location: time.UTC})
	if err != nil {
		return err
	}
	contentPath := filepath.Join(w.rootDir, "downloads", "movie.mp4")
	imp := &identify.Importer{
		DB: w.db, Identifier: identify.NewIdentifier(parser, decision.NewEngine(parser, time.Now)),
		Library: w.effects.Library, Roots: w.effects.Roots, Placer: w.effects.Placer,
		Locate: func(ctx context.Context, clientID, itemID string) (client.SelectedMember, error) {
			return client.SelectedMember{
				ItemRef:     client.ItemRef{ClientID: clientID, ItemID: itemID},
				Name:        "movie.mp4",
				SizeBytes:   int64(len(w.payload)),
				State:       client.ItemCompleted,
				ContentPath: contentPath,
			}, nil
		},
	}
	// Admission already happened in the Grab step, before completion was
	// polled, so the completing poll flips the item straight to pending.
	report, err := imp.StartClient(ctx, journeyClientID)
	if err != nil {
		return err
	}
	if report.Placed != 1 {
		var states string
		_ = w.db.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT group_concat(client_id||':'||state||':'||coalesce(reason,'')||':sw='||coalesce(CAST(selected_work_id AS TEXT),'null')) FROM download_item`).Scan(&states)
		})
		return fmt.Errorf("import report %+v items=[%s]", report, states)
	}
	return nil
}

func (w *realJourneyWorld) Rename(ctx context.Context) error {
	code, raw, err := w.do("POST", fmt.Sprintf("/api/v1/movies/%d/rename", w.titleID), `{"action":"preview"}`, nil)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("rename preview %d %s %w", code, raw, err)
	}
	return nil
}

// admitMember flips the selected member to admitted before completion is
// polled, so the completing poll flips straight to import_pending with
// exactly one completed observation. The grab-service Admit is not used:
// it also writes a member_admission row, which the importer's own
// recordAdmission then refuses as admission_final; the product fixtures
// admit by member state alone and let the importer record admission.
func (w *realJourneyWorld) admitMember(ctx context.Context) error {
	var workID int64
	if err := w.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT i.selected_work_id
			FROM grab_submission s JOIN grab_intent i ON i.id = s.intent_id
			WHERE i.client_id = ? ORDER BY s.id DESC LIMIT 1`, journeyClientID).Scan(&workID)
	}); err != nil {
		return err
	}
	return w.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE selected_member SET state = 'admitted'
			WHERE selected_work_id = ? AND slot_id = ?`, workID, w.slotID)
		return err
	})
}

func (w *realJourneyWorld) Restore(ctx context.Context) error {
	shutdownCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	_ = w.srv.Shutdown(shutdownCtx)
	cancel()
	if err := w.db.Close(); err != nil {
		return err
	}
	db, err := store.Open(ctx, filepath.Join(w.dataDir, "boxset.db"), store.Options{})
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	detail, err := library.New(db).MovieDetail(ctx, w.titleID)
	if err != nil {
		return err
	}
	if len(detail.Files) == 0 {
		return errors.New("restore: no linked files")
	}
	root, err := os.OpenRoot(w.rootDir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	f, err := root.Open(detail.Files[0].RelativePath)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != w.payloadSHA {
		return errors.New("restore: linked bytes mismatch")
	}
	return nil
}

func (w *realJourneyWorld) Absent() []string {
	// No SSE subscription seam is exercised by this child; the correction
	// receipt is recorded absent rather than observed.
	return []string{"sse_correction"}
}

// --- Handler tests with a scripted fake world ------------------------------

type fakeJourneyWorld struct {
	calls       []string
	verifyErr   error
	pollName    string
	pollSize    int64
	bridgedSHA  string
	bridgedSize int64
}

func (f *fakeJourneyWorld) record(name string) error {
	f.calls = append(f.calls, name)
	return nil
}
func (f *fakeJourneyWorld) Admin(ctx context.Context) error      { return f.record("admin") }
func (f *fakeJourneyWorld) Root(ctx context.Context) error       { return f.record("root") }
func (f *fakeJourneyWorld) Client(ctx context.Context) error     { return f.record("client") }
func (f *fakeJourneyWorld) Indexer(ctx context.Context) error    { return f.record("indexer") }
func (f *fakeJourneyWorld) KeyProfile(ctx context.Context) error { return f.record("keyprofile") }
func (f *fakeJourneyWorld) Add(ctx context.Context) error        { return f.record("add") }
func (f *fakeJourneyWorld) Search(ctx context.Context) error     { return f.record("search") }
func (f *fakeJourneyWorld) Explain(ctx context.Context) error    { return f.record("explain") }
func (f *fakeJourneyWorld) Grab(ctx context.Context) error       { return f.record("grab") }
func (f *fakeJourneyWorld) Import(ctx context.Context) error     { return f.record("import") }
func (f *fakeJourneyWorld) Rename(ctx context.Context) error     { return f.record("rename") }
func (f *fakeJourneyWorld) Restore(ctx context.Context) error    { return f.record("restore") }
func (f *fakeJourneyWorld) Absent() []string                     { return []string{"sse_correction"} }
func (f *fakeJourneyWorld) PollComplete(ctx context.Context) (string, int64, error) {
	f.calls = append(f.calls, "poll")
	if f.pollName == "" {
		return "movie.mp4", 3, nil
	}
	return f.pollName, f.pollSize, nil
}
func (f *fakeJourneyWorld) VerifyBridged(ctx context.Context, name, sha string, size int64) error {
	f.calls = append(f.calls, "verify")
	f.bridgedSHA, f.bridgedSize = sha, size
	return f.verifyErr
}

// journeyHarness drives the child handler over pipes as the supervisor.
type journeyHarness struct {
	wr  *io.PipeWriter
	rd  *bufio.Reader
	seq int64
}

func newJourneyHarness(chal string, world journeyWorld) (*journeyHarness, <-chan error) {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- runChildJourney(c2sR, s2cW, chal, world) }()
	return &journeyHarness{wr: c2sW, rd: bufio.NewReader(s2cR)}, done
}

func (h *journeyHarness) send(t *testing.T, f ControlFrame) {
	t.Helper()
	h.seq++
	f.Seq = h.seq
	if err := json.NewEncoder(h.wr).Encode(f); err != nil {
		t.Fatal(err)
	}
}

func (h *journeyHarness) recv(t *testing.T) ControlFrame {
	t.Helper()
	line, err := h.rd.ReadBytes('\n')
	if err != nil {
		t.Fatalf("recv: %v", err)
	}
	var f ControlFrame
	if err := json.Unmarshal(line, &f); err != nil {
		t.Fatal(err)
	}
	h.seq = f.Seq
	return f
}

const journeyFakeChal = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

func TestChildJourneyFramesHandler(t *testing.T) {
	world := &fakeJourneyWorld{}
	h, done := newJourneyHarness(journeyFakeChal, world)
	h.send(t, ControlFrame{Challenge: journeyFakeChal, Kind: "readiness"})
	if ack := h.recv(t); ack.Kind != "readiness-ack" {
		t.Fatalf("ack1 = %+v", ack)
	}
	h.send(t, ControlFrame{Challenge: journeyFakeChal, Kind: "checkpoint"})
	if ack := h.recv(t); ack.Kind != "checkpoint-ack" {
		t.Fatalf("ack2 = %+v", ack)
	}
	h.send(t, ControlFrame{Challenge: journeyFakeChal, Kind: "journey-start", Data: `{"qbitUser":"u","qbitPass":"p"}`})
	if ack := h.recv(t); ack.Kind != "journey-start-ack" {
		t.Fatalf("ack3 = %+v", ack)
	}
	wantComps := []string{"admin", "root", "client", "indexer", "key", "profile", "add", "explain"}
	for _, want := range wantComps {
		f := h.recv(t)
		if f.Kind != "component" || f.Component != want {
			t.Fatalf("component = %+v want %s", f, want)
		}
	}
	pr := h.recv(t)
	if pr.Kind != "payload-ready" || pr.Name != "movie.mp4" {
		t.Fatalf("payload-ready = %+v", pr)
	}
	sha := strings.Repeat("a", 64)
	h.send(t, ControlFrame{Challenge: journeyFakeChal, Kind: "payload", Name: "movie.mp4", SHA256: sha, Size: 3})
	doneFrame := h.recv(t)
	if doneFrame.Kind != "payload-receipt" {
		t.Fatalf("payload ack = %+v", doneFrame)
	}
	df := h.recv(t)
	if df.Kind != "done" {
		t.Fatalf("done = %+v", df)
	}
	report, err := movieproof.DecodeChildReport([]byte(df.Data))
	if err != nil {
		t.Fatalf("report: %v", err)
	}
	if report.Bridge.PayloadSHA256 != sha || report.Bridge.SampleCount != 1 {
		t.Fatalf("bridge = %+v", report.Bridge)
	}
	h.send(t, ControlFrame{Challenge: journeyFakeChal, Kind: "final"})
	if ack := h.recv(t); ack.Kind != "final-ack" {
		t.Fatalf("final ack = %+v", ack)
	}
	if err := <-done; err != nil {
		t.Fatalf("handler: %v", err)
	}
	for _, call := range []string{"admin", "root", "client", "indexer", "keyprofile", "add", "search", "explain", "grab", "poll", "verify", "import", "rename", "restore"} {
		found := false
		for _, c := range world.calls {
			if c == call {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing world call %s in %v", call, world.calls)
		}
	}
}

func TestChildJourneyBridgeMismatchRefuses(t *testing.T) {
	world := &fakeJourneyWorld{verifyErr: errors.New("mismatch")}
	h, done := newJourneyHarness(journeyFakeChal, world)
	h.send(t, ControlFrame{Challenge: journeyFakeChal, Kind: "readiness"})
	_ = h.recv(t)
	h.send(t, ControlFrame{Challenge: journeyFakeChal, Kind: "checkpoint"})
	_ = h.recv(t)
	h.send(t, ControlFrame{Challenge: journeyFakeChal, Kind: "journey-start", Data: `{"qbitUser":"u","qbitPass":"p"}`})
	_ = h.recv(t)
	for range 8 {
		_ = h.recv(t)
	}
	_ = h.recv(t) // payload-ready
	h.send(t, ControlFrame{Challenge: journeyFakeChal, Kind: "payload", Name: "movie.mp4", SHA256: strings.Repeat("b", 64), Size: 3})
	if err := <-done; err == nil {
		t.Fatal("bridge mismatch accepted")
	}
	for _, c := range world.calls {
		if c == "import" {
			t.Fatal("import ran after bridge mismatch")
		}
	}
}
