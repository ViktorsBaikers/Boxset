package compat_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/compat"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// extractFake is the selected-extractor readiness seam in tests:
// a scripted producer reporting per-file states. No extraction
// happens here or in production code; the fake only reports
// readiness, exactly the seam HZN-007 leaves to a production
// adapter.
type extractFake struct {
	calls int
	seq   []map[string]string
	err   error
	drop  bool
}

func (f *extractFake) PollExtractReadiness(_ context.Context, _ string, files []compat.ImportFile) ([]compat.ExtractFileReport, error) {
	i := f.calls
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	if i >= len(f.seq) {
		i = len(f.seq) - 1
	}
	states := f.seq[i]
	out := make([]compat.ExtractFileReport, 0, len(files))
	for j, file := range files {
		if f.drop && j == 0 {
			continue
		}
		st, ok := states[file.Path]
		if !ok {
			st = "ready"
		}
		out = append(out, compat.ExtractFileReport{Path: file.Path, State: st})
	}
	return out, nil
}

func extractRequest(w *importWorld, op string, files ...compat.ImportFile) compat.ExtractRequest {
	return compat.ExtractRequest{
		ScopeKey: "owner:movie-1080p:hd", OperationKey: op, Extractor: "selected-extractor",
		Tracked: true, Files: files,
		DeadlineSeconds: 3600, MaxPolls: 10, PollInterval: time.Millisecond,
	}
}

func TestCompatAC013ExtractorHandoff(t *testing.T) {
	w := newImportWorld(t)
	main := w.trackedFile("Synthetic Movie A/main.mkv")
	second := w.trackedFile("Synthetic Movie A/second.mkv")
	sample := w.trackedFile("Synthetic Movie A/sample.mkv")
	proof := w.trackedFile("Synthetic Movie A/proof.mkv")
	encrypted := w.trackedFile("Synthetic Movie A/encrypted.mkv")
	unsupported := w.trackedFile("Synthetic Movie A/unsupported.mkv")
	files := []compat.ImportFile{main, second, sample, proof, encrypted, unsupported}
	terminal := map[string]string{
		sample.Path: "sample", proof.Path: "proof",
		encrypted.Path: "encrypted", unsupported.Path: "unsupported",
	}
	fake := &extractFake{seq: []map[string]string{
		{main.Path: "multi_volume", second.Path: "growing"},
		{main.Path: "temporary", second.Path: "interrupted"},
		{main.Path: "ready", second.Path: "ready"},
	}}
	for k, v := range terminal {
		fake.seq[0][k], fake.seq[1][k], fake.seq[2][k] = v, v, v
	}
	// Delayed/temporary neighbours ride along on the second poll.
	fake.seq[1][second.Path] = "delayed"

	req := extractRequest(w, "extract-1", files...)
	snap, err := compat.ExecuteExtractHandoff(t.Context(), w.run, fake, w.ad, req)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Readiness != "ready" || snap.Polls != 3 || fake.calls != 3 {
		t.Fatalf("snapshot = %+v (seam calls %d)", snap, fake.calls)
	}
	if got := w.count(t, "file"); got != 2 {
		t.Fatalf("canonical file rows = %d, want only the 2 ready files", got)
	}
	if w.ad.calls != 2 {
		t.Fatalf("canonical import calls = %d, want 2", w.ad.calls)
	}
	for i, fr := range snap.Files {
		wantImported := i < 2
		if fr.Imported != wantImported {
			t.Fatalf("file %d (%s) imported=%v want %v: %+v", i, fr.Path, fr.Imported, wantImported, fr)
		}
		if wantImported && fr.Receipt == "" {
			t.Fatalf("ready file %d carries no receipt: %+v", i, fr)
		}
		if !wantImported && fr.Receipt != "" {
			t.Fatalf("excluded file %d carries a receipt: %+v", i, fr)
		}
	}
	// Durable read-back of the terminal outcome.
	back, err := compat.ReadExtractHandoff(t.Context(), w.run, req.ScopeKey, req.OperationKey)
	if err != nil || back.Readiness != "ready" || back.OperationID != snap.OperationID || len(back.Files) != len(files) {
		t.Fatalf("readback = %+v, %v", back, err)
	}
	// Replay: stored terminal outcome, no re-poll, no re-import.
	again, err := compat.ExecuteExtractHandoff(t.Context(), w.run, fake, w.ad, req)
	if err != nil || again.Readiness != "ready" || fake.calls != 3 || w.ad.calls != 2 {
		t.Fatalf("replay = %+v, %v (seam %d, canonical %d)", again, err, fake.calls, w.ad.calls)
	}
	// Changed payload under the accepted identity refuses.
	changed := req
	changed.Extractor = "another-extractor"
	if _, err := compat.ExecuteExtractHandoff(t.Context(), w.run, fake, w.ad, changed); !errors.Is(err, compat.ErrOperationConflict) {
		t.Fatalf("changed payload = %v, want operation conflict", err)
	}
	if fake.calls != 3 {
		t.Fatalf("changed payload polled: seam calls = %d", fake.calls)
	}
}

func TestCompatExtractBlockedAndBounds(t *testing.T) {
	w := newImportWorld(t)
	proof := w.trackedFile("Synthetic Movie A/only-proof.mkv")
	sample := w.trackedFile("Synthetic Movie A/only-sample.mkv")
	fake := &extractFake{seq: []map[string]string{
		{proof.Path: "proof", sample.Path: "sample"},
	}}
	req := extractRequest(w, "extract-blocked", proof, sample)
	snap, err := compat.ExecuteExtractHandoff(t.Context(), w.run, fake, w.ad, req)
	if !errors.Is(err, compat.ErrExtractBlocked) {
		t.Fatalf("all-excluded = %v, want extract blocked", err)
	}
	if snap.Readiness != "blocked" || w.count(t, "file") != 0 || w.ad.calls != 0 {
		t.Fatalf("blocked snapshot = %+v files %d calls %d", snap, w.count(t, "file"), w.ad.calls)
	}
	// Replay of a terminal blocked outcome does not re-poll.
	if _, err := compat.ExecuteExtractHandoff(t.Context(), w.run, fake, w.ad, req); !errors.Is(err, compat.ErrExtractBlocked) {
		t.Fatalf("blocked replay = %v", err)
	}
	if fake.calls != 1 {
		t.Fatalf("blocked replay re-polled: calls %d", fake.calls)
	}

	// Unsupported-only reports the unsupported readiness.
	unsup := w.trackedFile("Synthetic Movie A/only-unsupported.mkv")
	fakeU := &extractFake{seq: []map[string]string{{unsup.Path: "unsupported"}}}
	snapU, err := compat.ExecuteExtractHandoff(t.Context(), w.run, fakeU, w.ad, extractRequest(w, "extract-unsupported", unsup))
	if !errors.Is(err, compat.ErrExtractBlocked) || snapU.Readiness != "unsupported" {
		t.Fatalf("unsupported = %+v, %v", snapU, err)
	}

	// Bounded deadline: a forever-growing file stops at MaxPolls.
	growing := w.trackedFile("Synthetic Movie A/growing.mkv")
	fakeG := &extractFake{seq: []map[string]string{{growing.Path: "growing"}}}
	reqG := extractRequest(w, "extract-growing", growing)
	reqG.MaxPolls = 3
	snapG, err := compat.ExecuteExtractHandoff(t.Context(), w.run, fakeG, w.ad, reqG)
	if !errors.Is(err, compat.ErrExtractDeadline) {
		t.Fatalf("growing = %v, want extract deadline", err)
	}
	if snapG.Polls != 3 || fakeG.calls != 3 || snapG.Files[0].Imported || w.count(t, "file") != 0 {
		t.Fatalf("deadline snapshot = %+v seam %d files %d", snapG, fakeG.calls, w.count(t, "file"))
	}
}

func TestCompatExtractInterruptedThenPastDeadline(t *testing.T) {
	w := newImportWorld(t)
	f := w.trackedFile("Synthetic Movie A/interrupted.mkv")
	fake := &extractFake{seq: []map[string]string{{f.Path: "interrupted"}}}
	req := extractRequest(w, "extract-interrupted", f)
	req.PollInterval = 30 * time.Second
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := compat.ExecuteExtractHandoff(ctx, w.run, fake, w.ad, req); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("interrupted poll = %v, want context deadline", err)
	}
	pending, err := compat.ReadExtractHandoff(t.Context(), w.run, req.ScopeKey, req.OperationKey)
	if err != nil || pending.Readiness != "pending" || pending.Polls != 1 {
		t.Fatalf("pending = %+v, %v", pending, err)
	}
	// Persisted deadline passes: replay spends no further poll.
	if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE compat_extract SET deadline_at = 1")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	fake.seq = []map[string]string{{f.Path: "ready"}}
	snap, err := compat.ExecuteExtractHandoff(t.Context(), w.run, fake, w.ad, req)
	if !errors.Is(err, compat.ErrExtractDeadline) || fake.calls != 1 {
		t.Fatalf("past-deadline replay = %+v, %v seam %d", snap, err, fake.calls)
	}
	if snap.Files[0].Imported || w.count(t, "file") != 0 {
		t.Fatalf("past-deadline snapshot imported: %+v", snap)
	}
}

func TestCompatExtractRefusalsCreateNothing(t *testing.T) {
	w := newImportWorld(t)
	f := w.trackedFile("Synthetic Movie A/refused.mkv")
	fake := &extractFake{seq: []map[string]string{{f.Path: "ready"}}}

	bad := extractRequest(w, "extract-bad-bound", f)
	bad.MaxPolls = 0
	if _, err := compat.ExecuteExtractHandoff(t.Context(), w.run, fake, w.ad, bad); !errors.Is(err, compat.ErrExtractInvalid) {
		t.Fatalf("unbounded polls = %v, want extract invalid", err)
	}
	if _, err := compat.ExecuteExtractHandoff(t.Context(), w.run, nil, w.ad, extractRequest(w, "extract-nil-seam", f)); !errors.Is(err, compat.ErrWireBlocked) {
		t.Fatalf("nil seam = %v, want wire blocked (HZN-007)", err)
	}
	if got := w.count(t, "compat_operation"); got != 0 {
		t.Fatalf("refusals created %d operation rows", got)
	}
	if got := w.count(t, "compat_extract"); got != 0 {
		t.Fatalf("refusals created %d extract rows", got)
	}

	// Unknown producer state and a missing report both fail
	// closed with no import.
	weird := &extractFake{seq: []map[string]string{{f.Path: "mystery"}}}
	weirdFile := w.trackedFile("Synthetic Movie A/weird.mkv")
	weird.seq[0][weirdFile.Path] = "mystery"
	snap, err := compat.ExecuteExtractHandoff(t.Context(), w.run, weird, w.ad, extractRequest(w, "extract-weird", weirdFile))
	if !errors.Is(err, compat.ErrExtractInvalid) || snap.Readiness != "failed" {
		t.Fatalf("unknown state = %+v, %v", snap, err)
	}
	dropping := &extractFake{seq: []map[string]string{{f.Path: "ready"}}, drop: true}
	if _, err := compat.ExecuteExtractHandoff(t.Context(), w.run, dropping, w.ad, extractRequest(w, "extract-drop", f)); !errors.Is(err, compat.ErrExtractInvalid) {
		t.Fatalf("missing report = %v, want extract invalid", err)
	}
	broken := &extractFake{err: errors.New("synthetic extractor refusal")}
	if _, err := compat.ExecuteExtractHandoff(t.Context(), w.run, broken, w.ad, extractRequest(w, "extract-broken", f)); !errors.Is(err, compat.ErrExtractFailed) {
		t.Fatalf("producer error = %v, want extract failed", err)
	}
	if w.count(t, "file") != 0 || w.ad.calls != 0 {
		t.Fatalf("refusals imported: files %d calls %d", w.count(t, "file"), w.ad.calls)
	}
	// Unknown read refuses and creates nothing.
	if _, err := compat.ReadExtractHandoff(t.Context(), w.run, "owner:movie-1080p:hd", "extract-ghost"); !errors.Is(err, compat.ErrExtractUnknown) {
		t.Fatalf("ghost read = %v, want extract unknown", err)
	}
}

func TestCompatExtractWireRefusalAfterAuth(t *testing.T) {
	w := newImportWorld(t)
	svc, err := compat.NewService()
	if err != nil {
		t.Fatal(err)
	}
	// Evidenced blocker: the finite manifest carries no
	// extractor record at all, and every advertised version is
	// unsettled (HZN-001); no extractor DTO can be settled
	// without guessing (HZN-007).
	for _, rec := range svc.Records() {
		if rec.AdvertisedVersion != "" {
			t.Fatalf("record %s/%s advertises %q while HZN-001 is open", rec.Method, rec.Path, rec.AdvertisedVersion)
		}
	}
	records := svc.Resolve("POST", "/api/v3/manualimport")
	refusalFor := func(raw string) error {
		a, verr := verify(t, w.db, raw)
		if verr != nil {
			return verr
		}
		var refusal error
		if err := w.run(t.Context(), func(q *storedb.Queries) error {
			refusal = svc.ExtractWireRefusal(t.Context(), q, a, records)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return refusal
	}
	_, raw := issue(t, w.db, "owner", "admin")
	if refusal := refusalFor(raw); !errors.Is(refusal, compat.ErrWireBlocked) {
		t.Fatalf("valid authority refusal = %v, want wire-blocked (HZN-001/HZN-007)", refusal)
	}
	_, rawRead := issue(t, w.db, "owner", "read")
	if refusal := refusalFor(rawRead); !errors.Is(refusal, compat.ErrCompatForbidden) {
		t.Fatalf("read-scope refusal = %v, want forbidden", refusal)
	}
}
