package server

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/child"
	"github.com/ViktorsBaikers/Boxset/internal/install"
	"github.com/ViktorsBaikers/Boxset/internal/jobs"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// container_lifecycle_test.go is the C05 arm: it independently reads the
// same assets.json image subjects the publisher wrote, re-encodes all
// seven C11 vectors, recomputes raw-config/build-inputs/ordered-layer
// bindings from frozen image bytes when the proof script supplies them,
// and exercises the unchanged Serving.Stop order (claims, streams, hub,
// outbound, clients, jobs, spool, store, lock last) on a live start.
// It writes no manifest and calls no publisher helper.

func containerVectors(t *testing.T) {
	t.Helper()
	carrier := loadCarrier(t)
	if len(carrier.Vectors) != 7 {
		t.Fatalf("carrier vectors = %d, want exactly 7", len(carrier.Vectors))
	}
	names := map[string]bool{}
	for _, v := range carrier.Vectors {
		pre, err := hex.DecodeString(v.PreimageHex)
		if err != nil {
			t.Fatalf("vector %s hex: %v", v.Name, err)
		}
		if got := fmt.Sprintf("%x", sha256.Sum256(pre)); got != v.SHA256 {
			t.Fatalf("vector %s: sha256(preimage)=%s, carrier=%s", v.Name, got, v.SHA256)
		}
		names[v.Name] = true
	}
	for _, want := range []string{"BI1", "BI2", "CONFIG1", "CONFIG2", "LAYERS1", "LAYERS2", "LAYERS2-REVERSED"} {
		if !names[want] {
			t.Fatalf("carrier missing C11 vector %s", want)
		}
	}
	mt := "application/vnd.oci.image.layer.v1.tar"
	abc, empty := []byte("abc"), []byte{}
	assertVector(t, "BI1", buildInputsPreimage([]biRecord{{"source/a", "file", "0644", abc}}))
	assertVector(t, "BI2", buildInputsPreimage([]biRecord{
		{"source/b", "file", "0644", empty}, {"source/a", "file", "0644", abc}}))
	assertVector(t, "CONFIG1", []byte("{}"))
	assertVector(t, "CONFIG2", []byte("{ }"))
	assertVector(t, "LAYERS1", layerSetPreimage([]struct {
		mediaType string
		blob      []byte
	}{{mt, abc}}))
	assertVector(t, "LAYERS2", layerSetPreimage([]struct {
		mediaType string
		blob      []byte
	}{{mt, abc}, {mt, empty}}))
	assertVector(t, "LAYERS2-REVERSED", layerSetPreimage([]struct {
		mediaType string
		blob      []byte
	}{{mt, empty}, {mt, abc}}))
	// Negative controls: reserialization and layer reorder must move the digest.
	_, cfg1 := vectorByName(t, "CONFIG1")
	_, lay2 := vectorByName(t, "LAYERS2")
	if got := fmt.Sprintf("%x", sha256.Sum256([]byte("{ }"))); got == cfg1 {
		t.Fatal("reserialized config collides with CONFIG1")
	}
	rev := layerSetPreimage([]struct {
		mediaType string
		blob      []byte
	}{{mt, empty}, {mt, abc}})
	if got := fmt.Sprintf("%x", sha256.Sum256(rev)); got == lay2 {
		t.Fatal("reversed layer order collides with LAYERS2")
	}
}

func containerSubject(t *testing.T, arch, variant string) *manifestEntry {
	t.Helper()
	m := loadManifest(t)
	images := 0
	for _, e := range *m.Entries {
		if *e.ArtifactKind == "image" {
			images++
		}
	}
	if images != 3 {
		t.Fatalf("image subjects = %d, want exactly 3", images)
	}
	stored := findEntry(m, "image", "linux", arch, variant)
	if stored == nil || stored.ImageInputs == nil {
		t.Fatalf("missing image subject linux/%s/%s", arch, variant)
	}
	box := findEntry(m, "boxset", "linux", arch, variant)
	base := findEntry(m, "base", "linux", arch, variant)
	probe := findEntry(m, "ffprobe", loadCarrier(t).Probe.TargetOS, loadCarrier(t).Probe.TargetArch, "")
	if box == nil || base == nil || probe == nil {
		t.Fatal("image input subjects unresolved")
	}
	ins := stored.ImageInputs
	if *ins.BoxsetSha256 != *box.SHA256 || *ins.BaseSha256 != *base.SHA256 || *ins.FfprobeSha256 != *probe.SHA256 {
		t.Fatal("image inputs do not bind the stored boxset/base/ffprobe subjects")
	}
	if *stored.Version != *box.Version {
		t.Fatalf("image version %q != boxset version %q", *stored.Version, *box.Version)
	}
	if *stored.SHA256 == *ins.BoxsetSha256 || *stored.SHA256 == *ins.BaseSha256 || *stored.SHA256 == *ins.FfprobeSha256 {
		t.Fatal("image sha256 aliases an input subject")
	}
	if stored.ImageEvidenceRef == nil || *stored.ImageEvidenceRef == "" {
		t.Fatal("image subject missing imageEvidenceRef")
	}
	other := "amd64"
	if arch == "amd64" {
		other = "arm64"
	}
	storedAt := func(entries []any) map[string]any { return entryAt(entries, "image", "linux", arch) }
	inputsOf := func(e map[string]any) map[string]any { return e["imageInputs"].(map[string]any) }
	refusals := map[string]func(top map[string]any, entries []any){
		"duplicate_ambiguous": func(top map[string]any, entries []any) {
			top["entries"] = append(append([]any{}, entries...), storedAt(entries))
		},
		"wrong_kind_input": func(_ map[string]any, entries []any) {
			inputsOf(storedAt(entries))["boxsetSha256"] = entryAt(entries, "ffprobe", "linux", "amd64")["sha256"]
		},
		"wrong_target_input": func(_ map[string]any, entries []any) {
			inputsOf(storedAt(entries))["boxsetSha256"] = entryAt(entries, "boxset", "linux", other)["sha256"]
		},
		"missing_ffprobe_input": func(_ map[string]any, entries []any) {
			delete(inputsOf(storedAt(entries)), "ffprobeSha256")
		},
		"stale_version": func(_ map[string]any, entries []any) {
			storedAt(entries)["version"] = "stale-0"
		},
		"wrong_digest_shape": func(_ map[string]any, entries []any) {
			storedAt(entries)["sha256"] = "not-a-digest"
		},
		"wrong_variant": func(_ map[string]any, entries []any) {
			e := storedAt(entries)
			if arch == "arm" {
				e["targetVariant"] = "v6"
			} else {
				e["targetVariant"] = "v7"
			}
		},
	}
	for name, fn := range refusals {
		if _, err := validateManifestBytes(mutateManifest(t, fn)); err == nil {
			t.Fatalf("mutation %s accepted, want refusal", name)
		}
	}
	return stored
}

// containerFrozen recomputes manifest/config/layer-set/build-inputs
// digests from the frozen OCI tar bytes in BOXSET_CONTAINER_IMAGE_DIR.
func containerFrozen(t *testing.T, arch, variant string, stored *manifestEntry) {
	t.Helper()
	dir := os.Getenv("BOXSET_CONTAINER_IMAGE_DIR")
	if dir == "" {
		t.Skip("frozen image bytes not supplied (BOXSET_CONTAINER_IMAGE_DIR unset); runtime claim refused by the proof script")
	}
	label := arch
	if variant != "" {
		label = arch + "-" + variant
	}
	path := filepath.Join(dir, label+".tar")
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("frozen image bytes missing: %v", err)
	}
	defer func() { _ = f.Close() }()
	files := map[string][]byte{}
	tr := tar.NewReader(f)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("oci tar read: %v", err)
		}
		if h.Typeflag == tar.TypeReg {
			b, err := io.ReadAll(tr)
			if err != nil {
				t.Fatalf("oci tar body: %v", err)
			}
			files[strings.TrimPrefix(h.Name, "./")] = b
		}
	}
	blob := func(digest string) []byte {
		h := strings.TrimPrefix(digest, "sha256:")
		b, ok := files["blobs/sha256/"+h]
		if !ok {
			t.Fatalf("blob missing %s", digest)
		}
		if got := fmt.Sprintf("%x", sha256.Sum256(b)); got != h {
			t.Fatalf("blob %s hashes to %s (framing/membership mismatch)", digest, got)
		}
		return b
	}
	type desc struct {
		MediaType string `json:"mediaType"`
		Digest    string `json:"digest"`
		Size      int64  `json:"size"`
	}
	var idx struct {
		Manifests []desc `json:"manifests"`
	}
	if err := json.Unmarshal(files["index.json"], &idx); err != nil || len(idx.Manifests) == 0 {
		t.Fatalf("oci index: %v", err)
	}
	manDigest := ""
	for _, mm := range idx.Manifests {
		if mm.MediaType == "application/vnd.oci.image.manifest.v1+json" {
			manDigest = mm.Digest
			break
		}
	}
	if manDigest == "" {
		t.Fatal("oci manifest missing")
	}
	if strings.TrimPrefix(manDigest, "sha256:") != *stored.SHA256 {
		t.Fatalf("frozen manifest %s != stored image sha256 %s", manDigest, *stored.SHA256)
	}
	var man struct {
		Config desc   `json:"config"`
		Layers []desc `json:"layers"`
	}
	if err := json.Unmarshal(blob(manDigest), &man); err != nil {
		t.Fatalf("manifest parse: %v", err)
	}
	cfgBytes := blob(man.Config.Digest)
	if int64(len(cfgBytes)) != man.Config.Size {
		t.Fatal("config size mismatch")
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(cfgBytes)); got != *stored.ImageInputs.ConfigSha256 {
		t.Fatalf("raw config sha256=%s, stored=%s", got, *stored.ImageInputs.ConfigSha256)
	}
	layers := make([]struct {
		mediaType string
		blob      []byte
	}, 0, len(man.Layers))
	for _, l := range man.Layers {
		lb := blob(l.Digest)
		if int64(len(lb)) != l.Size {
			t.Fatalf("layer %s size mismatch", l.Digest)
		}
		layers = append(layers, struct {
			mediaType string
			blob      []byte
		}{l.MediaType, lb})
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(layerSetPreimage(layers))); got != *stored.ImageInputs.LayerSetSha256 {
		t.Fatalf("ordered layer-set sha256=%s, stored=%s", got, *stored.ImageInputs.LayerSetSha256)
	}
	rev := append([]struct {
		mediaType string
		blob      []byte
	}(nil), layers...)
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(layerSetPreimage(rev))); got == *stored.ImageInputs.LayerSetSha256 {
		t.Fatal("reversed stored layers collide with stored layer-set (DiffID order not bound)")
	}
	// Extract /boxset from the layer carrying it; its digest must bind
	// the stored boxset input (path/membership control).
	var bin []byte
	for _, l := range layers {
		r := bytes.NewReader(l.blob)
		var zr io.Reader = r
		if len(l.blob) > 2 && l.blob[0] == 0x1f && l.blob[1] == 0x8b {
			gz, err := gzip.NewReader(r)
			if err != nil {
				t.Fatalf("layer gzip: %v", err)
			}
			zr = gz
		}
		ltr := tar.NewReader(zr)
		for {
			h, err := ltr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				break
			}
			name := strings.TrimPrefix(strings.TrimPrefix(h.Name, "./"), "/")
			if name == "boxset" && h.Typeflag == tar.TypeReg {
				b, err := io.ReadAll(ltr)
				if err != nil {
					t.Fatalf("boxset layer body: %v", err)
				}
				bin = b
			}
		}
	}
	if bin == nil {
		t.Fatal("no /boxset file in frozen layers")
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(bin)); got != *stored.ImageInputs.BoxsetSha256 {
		t.Fatalf("frozen /boxset sha256=%s, stored input=%s", got, *stored.ImageInputs.BoxsetSha256)
	}
	probePath := os.Getenv("BOXSET_CONTAINER_FFPROBE")
	if probePath == "" {
		probePath = loadCarrier(t).Probe.Path
	}
	probeBytes, err := os.ReadFile(probePath)
	if err != nil {
		t.Fatalf("frozen ffprobe bytes missing: %v", err)
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(probeBytes)); got != *stored.ImageInputs.FfprobeSha256 {
		t.Fatalf("ffprobe sha256=%s, stored input=%s", got, *stored.ImageInputs.FfprobeSha256)
	}
	dfBytes, err := os.ReadFile(imageDockerfilePath)
	if err != nil {
		t.Fatalf("dockerfile: %v", err)
	}
	binName := "boxset-linux-" + arch
	platform := "linux/" + arch
	stage := "linux-" + label
	if variant != "" {
		binName += "-" + variant
		platform += "/" + variant
	}
	var argvBuf bytes.Buffer
	argvArgs := []string{"docker", "buildx", "build", "--platform", platform, "--target", stage, "--provenance=false", "--sbom=false", "--output", "type=oci", "."}
	argvBuf.Write(u32(uint32(len(argvArgs))))
	for _, a := range argvArgs {
		argvBuf.Write(frame([]byte(a)))
	}
	var tgtBuf bytes.Buffer
	tgtBuf.Write(frame([]byte("linux")))
	tgtBuf.Write(frame([]byte(arch)))
	tgtBuf.Write(frame([]byte(variant)))
	records := []biRecord{
		{"context/" + binName, "file", "0755", bin},
		{"recipe/Dockerfile", "file", "0644", dfBytes},
		{"recipe/argv", "value", "0000", argvBuf.Bytes()},
		{"recipe/context-ignore", "value", "0000", []byte{0}},
		{"recipe/target", "value", "0000", tgtBuf.Bytes()},
		{"recipe/version", "value", "0000", []byte(*stored.Version)},
		{"subject/boxset", "file", "0755", bin},
		{"subject/ffprobe", "file", "0755", probeBytes},
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(buildInputsPreimage(records))); got != *stored.ImageInputs.BuildInputsSha256 {
		t.Fatalf("build-inputs sha256=%s, stored=%s", got, *stored.ImageInputs.BuildInputsSha256)
	}
}

func containerOrderedStop(t *testing.T) {
	t.Helper()
	if DrainTimeout != 30*time.Second {
		t.Fatalf("DrainTimeout = %v, want exactly 30s app drain", DrainTimeout)
	}
	dir := t.TempDir()
	serving, err := Start(t.Context(), ServeConfig{
		DataDir: dir, Port: compositionPort(t), Version: "test",
		SetupHint: "boxset setup-token", Log: testLog,
		CrashMonitor: func(string) (func(), error) { return func() {}, nil }, Boot: "this-boot",
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	var stages []string
	serving.drainStage = func(s string) { stages = append(stages, s) }
	var lockHeldAtClose, clientClosed, runtimeStopped, spoolClosed bool
	serving.cfg.CloseStore = func(db *store.DB) error {
		if held, herr := install.Acquire(dir); !errors.Is(herr, install.ErrLockHeld) {
			if held != nil {
				_ = held.Release()
			}
		} else {
			lockHeldAtClose = true
		}
		_, oerr := serving.Effects.Outbound.Do(context.Background(), outbound.Op{}, nil)
		var oe *outbound.Error
		clientClosed = errors.As(oerr, &oe) && oe.Reason == outbound.ReasonClientClosed
		_, serr := serving.Effects.Jobs.Slot(context.Background())
		runtimeStopped = errors.Is(serr, jobs.ErrStopped)
		_, perr := serving.Effects.Spool.Begin("nzb")
		spoolClosed = errors.Is(perr, os.ErrClosed)
		return db.Close()
	}
	stopCtx, cancel := context.WithTimeout(context.Background(), DrainTimeout)
	defer cancel()
	if err := serving.Stop(stopCtx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	want := []string{"outbound", "clients", "jobs", "spool", "store"}
	if fmt.Sprint(stages) != fmt.Sprint(want) {
		t.Fatalf("drain stages = %v, want %v", stages, want)
	}
	if !clientClosed || !runtimeStopped || !spoolClosed {
		t.Fatalf("store close ordering probes client=%v runtime=%v spool=%v, want all true (store last among them)", clientClosed, runtimeStopped, spoolClosed)
	}
	if !lockHeldAtClose {
		t.Fatal("lifetime lock released before store close returned")
	}
	again, err := install.Acquire(dir)
	if err != nil {
		t.Fatalf("lock still held after Stop: %v", err)
	}
	_ = again.Release()
	if state, err := ReadRunState(dir); err != nil || state != Draining {
		t.Fatalf("run state = %q (%v), want draining", state, err)
	}
}

// containerHeldWorker proves a stop that cannot join the mutable
// (metadata) worker refuses and retains fence+lock, and (linux) the
// same for an unknown child tree.
func containerHeldWorker(t *testing.T) {
	t.Helper()
	held := func(t *testing.T, worker chan struct{}) {
		t.Helper()
		dir := t.TempDir()
		lock, err := install.Acquire(dir)
		if err != nil {
			t.Fatalf("acquire: %v", err)
		}
		s := &Serving{cfg: ServeConfig{DataDir: dir}, lock: lock, done: make(chan struct{}), worker: worker}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err = s.Stop(ctx)
		var se *StopError
		if !errors.As(err, &se) || se.Reason != ReasonMetadataDrain {
			t.Fatalf("Stop with unjoined worker = %v, want metadata_drain refusal", err)
		}
		if acquired, aerr := install.Acquire(dir); !errors.Is(aerr, install.ErrLockHeld) {
			if acquired != nil {
				_ = acquired.Release()
			}
			t.Fatalf("lock released while worker unjoined: %v", aerr)
		}
	}
	held(t, make(chan struct{})) // never joined: fence+lock retained
	if runtime.GOOS != "linux" {
		return
	}
	proc, err := child.Start(context.Background(), child.Spec{
		Path: os.Args[0], Args: []string{"-test.run=^TestPackageProbeTreeHelper$", "--", "sleep"},
		Timeout: 1500 * time.Millisecond, AttemptID: child.AttemptID{11},
	}, nil)
	if err != nil {
		t.Fatalf("tree start: %v", err)
	}
	worker := make(chan struct{})
	go func() { _, _ = proc.Wait(); close(worker) }()
	held(t, worker)
	// During the tree's unknown window (before Wait returned above) the
	// stop refused and retained the lock; the bounded timeout kills the
	// whole tree, so quiescence is proven only after Wait returns.
	result, _ := proc.Wait()
	if !result.TimedOut || result.Completion.State != child.TreeQuiescent {
		t.Fatalf("tree completion = %+v, want timed-out tree proven quiescent only after bounded wait", result)
	}
}

func containerIntentSurvives(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	dir := t.TempDir()
	layout := install.Layout{Dir: dir}
	db, err := store.Open(ctx, layout.DB(), store.Options{})
	if err != nil {
		t.Fatalf("seed store: %v", err)
	}
	var id int64
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		var werr error
		id, _, werr = store.EnqueueJob(ctx, tx, store.JobIntent{
			Kind: "alias.purge", Class: store.JobRequired, Lane: store.JobBackground,
			DedupeKey: "alias-generation:1", ConcurrencyKey: "alias-generation:1",
			Params: map[string]string{"generation": "1"}, MaxAttempts: 5, DueAt: time.Now().Unix(),
		})
		return werr
	}); err != nil {
		t.Fatalf("seed intent: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("seed close: %v", err)
	}
	if err := os.WriteFile(layout.Journal(), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	serving, err := Start(ctx, ServeConfig{
		DataDir: dir, Port: compositionPort(t), Version: "test",
		SetupHint: "boxset setup-token", Log: testLog,
		CrashMonitor: func(string) (func(), error) { return func() {}, nil },
		ResumeRestore: func(context.Context, install.Layout, install.RestoreOptions) (install.Recovery, error) {
			return install.Recovery{}, errors.New("synthetic interrupted restore")
		},
		Boot: "this-boot",
	})
	if err != nil {
		t.Fatalf("Start (recovering): %v", err)
	}
	if serving.State != Recovering {
		t.Fatalf("State = %q, want recovering (nothing dispatched before ready)", serving.State)
	}
	stopCtx, cancel := context.WithTimeout(context.Background(), DrainTimeout)
	defer cancel()
	if err := serving.Stop(stopCtx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	reopened, err := store.Open(ctx, layout.DB(), store.Options{})
	if err != nil {
		t.Fatalf("reopen after stop: %v", err)
	}
	defer func() { _ = reopened.Close() }()
	row, err := reopened.ReadJob(ctx, id)
	if err != nil {
		t.Fatalf("accepted intent after restart-stop: %v", err)
	}
	if row.State != store.JobQueued || row.Attempts != 0 {
		t.Fatalf("accepted intent = %+v, want queued unclaimed after restart", row)
	}
}

func containerLifecycleCell(t *testing.T, arch, variant string) {
	containerVectors(t)
	stored := containerSubject(t, arch, variant)
	t.Run("frozen", func(t *testing.T) { containerFrozen(t, arch, variant, stored) })
	containerOrderedStop(t)
	containerHeldWorker(t)
	containerIntentSurvives(t)
	if arch == "amd64" {
		TestPackageProbeTree(t)
	}
}

func TestContainerLifecycleAmd64(t *testing.T) { containerLifecycleCell(t, "amd64", "") }
func TestContainerLifecycleArm64(t *testing.T) { containerLifecycleCell(t, "arm64", "") }
func TestContainerLifecycleArmV7(t *testing.T) { containerLifecycleCell(t, "arm", "v7") }
