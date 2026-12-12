// SPDX-License-Identifier: GPL-3.0

package fileplace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func replaceHash(body string) (string, int64) {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:]), int64(len(body))
}

type replaceWorld struct {
	reg   *Registry
	root  string
	links map[SeriesLinkKey]string
}

func (w *replaceWorld) commit(_ context.Context, assignments []SeriesLinkAssignment) error {
	for _, a := range assignments {
		w.links[a.Key] = a.Path
	}
	return nil
}

// binBodies hashes every bin entry: the independent old-byte oracle.
func (w *replaceWorld) binBodies(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	entries, err := os.ReadDir(filepath.Join(w.root, BinDirectory))
	if errors.Is(err, os.ErrNotExist) {
		return out
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		body, err := os.ReadFile(filepath.Join(w.root, BinDirectory, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(body)
		out[hex.EncodeToString(sum[:])] = string(body)
	}
	return out
}

func writeReplaceFile(t *testing.T, root, rel, body string) FileIdentity {
	t.Helper()
	writeFile(t, root, rel, body)
	sha, size := replaceHash(body)
	return FileIdentity{SizeBytes: size, SHA256: sha}
}

// buildReplace seeds both directions' old files and new sources.
func buildReplace(t *testing.T, world *replaceWorld, direction string) SeriesReplaceRequest {
	t.Helper()
	ep1 := SeriesLinkKey{SlotID: 11, EpisodeID: 101, RequiredPartID: 901}
	ep2 := SeriesLinkKey{SlotID: 11, EpisodeID: 102, RequiredPartID: 902}
	sel := &SelectionBinding{SelectionID: 1, SelectionRevision: 1}
	ref := func(rel string) PathRef { return PathRef{RootID: "media", RootRevision: 1, RelativePath: rel} }
	if direction == ReplaceMerge {
		old1 := writeReplaceFile(t, world.root, "lib/S01E01.mkv", "old-episode-one")
		old2 := writeReplaceFile(t, world.root, "lib/S01E02.mkv", "old-episode-two")
		src := writeReplaceFile(t, world.root, "incoming/combined.mkv", "combined-episode-one-two")
		world.links = map[SeriesLinkKey]string{ep1: "lib/S01E01.mkv", ep2: "lib/S01E02.mkv"}
		return SeriesReplaceRequest{
			Direction: direction, Selection: sel, Mode: ModeAuto, LinkCommit: world.commit,
			NewFiles: []SeriesReplacedFile{{
				OperationID: 51, Source: ref("incoming/combined.mkv"), Destination: ref("lib/S01E01-E02.mkv"),
				SourceIdentity: src, Links: []SeriesLinkKey{ep1, ep2},
			}},
			OldFiles: []SeriesRetiredFile{
				{Path: ref("lib/S01E01.mkv"), Identity: old1, Links: []SeriesLinkKey{ep1}},
				{Path: ref("lib/S01E02.mkv"), Identity: old2, Links: []SeriesLinkKey{ep2}},
			},
		}
	}
	old := writeReplaceFile(t, world.root, "lib/S01E01-E02.mkv", "combined-episode-one-two")
	src1 := writeReplaceFile(t, world.root, "incoming/ep1.mkv", "old-episode-one")
	src2 := writeReplaceFile(t, world.root, "incoming/ep2.mkv", "old-episode-two")
	world.links = map[SeriesLinkKey]string{ep1: "lib/S01E01-E02.mkv", ep2: "lib/S01E01-E02.mkv"}
	return SeriesReplaceRequest{
		Direction: direction, Selection: sel, Mode: ModeAuto, LinkCommit: world.commit,
		NewFiles: []SeriesReplacedFile{
			{OperationID: 61, Source: ref("incoming/ep1.mkv"), Destination: ref("lib/S01E01.mkv"), SourceIdentity: src1, Links: []SeriesLinkKey{ep1}},
			{OperationID: 62, Source: ref("incoming/ep2.mkv"), Destination: ref("lib/S01E02.mkv"), SourceIdentity: src2, Links: []SeriesLinkKey{ep2}},
		},
		OldFiles: []SeriesRetiredFile{
			{Path: ref("lib/S01E01-E02.mkv"), Identity: old, Links: []SeriesLinkKey{ep1, ep2}},
		},
	}
}

func assertOldIntact(t *testing.T, w *replaceWorld, direction string) {
	t.Helper()
	if direction == ReplaceMerge {
		if got := readFile(t, w.root, "lib/S01E01.mkv"); got != "old-episode-one" {
			t.Fatalf("old ep1 = %q", got)
		}
		if got := readFile(t, w.root, "lib/S01E02.mkv"); got != "old-episode-two" {
			t.Fatalf("old ep2 = %q", got)
		}
	} else if got := readFile(t, w.root, "lib/S01E01-E02.mkv"); got != "combined-episode-one-two" {
		t.Fatalf("old combined = %q", got)
	}
}

func assertReplaced(t *testing.T, w *replaceWorld, direction string) {
	t.Helper()
	ep1 := SeriesLinkKey{SlotID: 11, EpisodeID: 101, RequiredPartID: 901}
	ep2 := SeriesLinkKey{SlotID: 11, EpisodeID: 102, RequiredPartID: 902}
	bin := w.binBodies(t)
	if direction == ReplaceMerge {
		if got := readFile(t, w.root, "lib/S01E01-E02.mkv"); got != "combined-episode-one-two" {
			t.Fatalf("combined = %q", got)
		}
		for _, body := range []string{"old-episode-one", "old-episode-two"} {
			sha, _ := replaceHash(body)
			if bin[sha] != body {
				t.Fatalf("old body %q not preserved in bin %v", body, bin)
			}
		}
		if w.links[ep1] != "lib/S01E01-E02.mkv" || w.links[ep2] != "lib/S01E01-E02.mkv" {
			t.Fatalf("merge links = %v", w.links)
		}
		for _, p := range []string{"lib/S01E01.mkv", "lib/S01E02.mkv"} {
			if _, err := os.Stat(filepath.Join(w.root, p)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("old path %s still present", p)
			}
		}
		for _, k := range []SeriesLinkKey{ep1, ep2} {
			if got := readFile(t, w.root, w.links[k]); got != "combined-episode-one-two" {
				t.Fatalf("linked bytes for %+v = %q", k, got)
			}
		}
		return
	}
	if got := readFile(t, w.root, "lib/S01E01.mkv"); got != "old-episode-one" {
		t.Fatalf("ep1 = %q", got)
	}
	if got := readFile(t, w.root, "lib/S01E02.mkv"); got != "old-episode-two" {
		t.Fatalf("ep2 = %q", got)
	}
	sha, _ := replaceHash("combined-episode-one-two")
	if bin[sha] != "combined-episode-one-two" {
		t.Fatalf("old combined not in bin %v", bin)
	}
	if w.links[ep1] != "lib/S01E01.mkv" || w.links[ep2] != "lib/S01E02.mkv" {
		t.Fatalf("split links = %v", w.links)
	}
	if _, err := os.Stat(filepath.Join(w.root, "lib/S01E01-E02.mkv")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("old combined path still present")
	}
}

func TestSeriesReplacementBothDirections(t *testing.T) {
	for _, direction := range []string{ReplaceMerge, ReplaceSplit} {
		t.Run(direction, func(t *testing.T) {
			reg, root := testRegistry(t)
			w := &replaceWorld{reg: reg, root: root}
			req := buildReplace(t, w, direction)
			res, err := NewPlacer(reg, nil).ReplaceSeriesFiles(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			if res.State != "replaced" || len(res.Links) != 2 {
				t.Fatalf("result = %+v", res)
			}
			assertReplaced(t, w, direction)
		})
	}
}

// TestSeriesReplacementBarriers stops at every phase, proves the old or new
// complete set survives, then reconciles forward from a fresh placer.
func TestSeriesReplacementBarriers(t *testing.T) {
	phases := []string{ReplaceBeforePublish, ReplaceAfterPublish, ReplaceAfterVerify, ReplaceAfterLink, ReplaceAfterPreserve, ReplaceAfterAck}
	for _, direction := range []string{ReplaceMerge, ReplaceSplit} {
		for _, phase := range phases {
			t.Run(direction+"/"+phase, func(t *testing.T) {
				reg, root := testRegistry(t)
				w := &replaceWorld{reg: reg, root: root}
				req := buildReplace(t, w, direction)
				req.Barrier = func(p string) error {
					if p == phase {
						return errors.New("simulated interruption")
					}
					return nil
				}
				if _, err := NewPlacer(reg, nil).ReplaceSeriesFiles(t.Context(), req); err == nil {
					t.Fatalf("barrier %s did not stop replacement", phase)
				}
				ep1 := SeriesLinkKey{SlotID: 11, EpisodeID: 101, RequiredPartID: 901}
				switch phase {
				case ReplaceBeforePublish, ReplaceAfterPublish, ReplaceAfterVerify:
					assertOldIntact(t, w, direction)
					if phase != ReplaceBeforePublish {
						// New files may be published beside the old set, but
						// links must still name the intact old files.
						for _, k := range []SeriesLinkKey{ep1, {SlotID: 11, EpisodeID: 102, RequiredPartID: 902}} {
							if got := readFile(t, w.root, w.links[k]); got == "" {
								t.Fatal("linked old file unreadable")
							}
						}
					}
				default:
					// Links committed: new bytes linked, old bytes either
					// still in place or already preserved in the bin.
					if w.links[ep1] == "" {
						t.Fatal("links lost")
					}
					if got := readFile(t, w.root, w.links[ep1]); got == "" {
						t.Fatal("linked new file unreadable")
					}
				}
				req.Barrier = nil
				res, err := NewPlacer(reg, nil).ReconcileSeriesReplacement(t.Context(), req)
				if err != nil {
					t.Fatal(err)
				}
				if phase == ReplaceBeforePublish {
					if res.State != "old_intact" {
						t.Fatalf("reconcile before publish = %+v, want old_intact", res)
					}
					assertOldIntact(t, w, direction)
					// A fresh attempt after reconciliation completes it.
					if _, err := NewPlacer(reg, nil).ReplaceSeriesFiles(t.Context(), req); err != nil {
						t.Fatal(err)
					}
				}
				assertReplaced(t, w, direction)
			})
		}
	}
}

// TestSeriesReplacementFixtureCorpus pins the recorded corpus to the exact
// directions and barriers the behavioural matrix above exercises.
func TestSeriesReplacementFixtureCorpus(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "import", "series-replace.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	wantPhases := []string{ReplaceBeforePublish, ReplaceAfterPublish, ReplaceAfterVerify, ReplaceAfterLink, ReplaceAfterPreserve, ReplaceAfterAck}
	seen := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var row struct {
			Direction string   `json:"direction"`
			OldFiles  int      `json:"oldFiles"`
			NewFiles  int      `json:"newFiles"`
			OldLinks  []string `json:"oldLinks"`
			NewLinks  []string `json:"newLinks"`
			Barriers  []string `json:"barriers"`
		}
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatal(err)
		}
		seen[row.Direction] = true
		if row.Direction == ReplaceMerge && (row.OldFiles != 2 || row.NewFiles != 1) {
			t.Fatalf("merge shape = %d->%d", row.OldFiles, row.NewFiles)
		}
		if row.Direction == ReplaceSplit && (row.OldFiles != 1 || row.NewFiles != 2) {
			t.Fatalf("split shape = %d->%d", row.OldFiles, row.NewFiles)
		}
		if len(row.OldLinks) != 2 || len(row.NewLinks) != 2 || row.OldLinks[0] != row.NewLinks[0] || row.OldLinks[1] != row.NewLinks[1] {
			t.Fatalf("coverage differs in corpus row %+v", row)
		}
		if len(row.Barriers) != len(wantPhases) {
			t.Fatalf("barriers = %v, want %v", row.Barriers, wantPhases)
		}
		for i, p := range wantPhases {
			if row.Barriers[i] != p {
				t.Fatalf("barrier %d = %q, want %q", i, row.Barriers[i], p)
			}
		}
	}
	if !seen[ReplaceMerge] || !seen[ReplaceSplit] {
		t.Fatalf("corpus directions = %v, want both", seen)
	}
}

func TestSeriesReplacementRefusesBadFenceBeforeEffects(t *testing.T) {
	reg, root := testRegistry(t)
	w := &replaceWorld{reg: reg, root: root}
	req := buildReplace(t, w, ReplaceMerge)
	// Drop one episode from the new coverage: must refuse before any effect.
	req.NewFiles[0].Links = req.NewFiles[0].Links[:1]
	if _, err := NewPlacer(reg, nil).ReplaceSeriesFiles(t.Context(), req); err == nil {
		t.Fatal("coverage mismatch accepted")
	}
	assertOldIntact(t, w, ReplaceMerge)
	if _, err := os.Stat(filepath.Join(root, "lib/S01E01-E02.mkv")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("new file published despite bad fence")
	}
	if len(w.binBodies(t)) != 0 {
		t.Fatal("bin touched despite bad fence")
	}

	// Tampered old bytes refuse before publish as well (fresh world).
	reg2, root2 := testRegistry(t)
	w2 := &replaceWorld{reg: reg2, root: root2}
	req2 := buildReplace(t, w2, ReplaceSplit)
	writeFile(t, root2, "lib/S01E01-E02.mkv", "tampered")
	if _, err := NewPlacer(reg2, nil).ReplaceSeriesFiles(t.Context(), req2); err == nil {
		t.Fatal("tampered old media accepted")
	}
	if _, err := os.Stat(filepath.Join(root2, "lib/S01E01.mkv")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("split published despite tampered old media")
	}
}
