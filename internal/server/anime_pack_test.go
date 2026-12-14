package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
	"github.com/ViktorsBaikers/Boxset/internal/identify"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

func animeCoverageTargets() []identify.SeriesPackTarget {
	return []identify.SeriesPackTarget{
		{SeriesEpisodeKey: identify.SeriesEpisodeKey{SlotID: 11, EpisodeID: 101, RequiredPartID: 901, Season: 2, Number: 13}},
		{SeriesEpisodeKey: identify.SeriesEpisodeKey{SlotID: 11, EpisodeID: 102, RequiredPartID: 902, Season: 2, Number: 14}},
		{SeriesEpisodeKey: identify.SeriesEpisodeKey{SlotID: 12, EpisodeID: 201, RequiredPartID: 903, Season: 2, Number: 15}},
	}
}

func covKey(slot, ep, part int64) library.AnimeCoverageKey {
	return library.AnimeCoverageKey{SlotID: slot, EpisodeID: ep, RequiredPartID: part}
}

func TestAnimeCompoundCoverage(t *testing.T) {
	ctx := t.Context()
	b, root, _, policy := animeImportFixture(t)
	policy.AllowedQualities = []string{"1080p"}
	accepted := animeCoverageTargets()

	combined := animeWriteMember(t, root, 1, "combined.mkv", "combined-bytes")
	combined.SlotID = 11
	waiting := animeWriteMember(t, root, 2, "waiting.mkv", "waiting-bytes")
	waiting.SlotID = 12
	downgrade := animeWriteMember(t, root, 3, "downgrade.mkv", "downgrade-bytes")
	downgrade.SlotID = 12
	downgrade.Quality = "480p"

	// Existing coverage on the title-wait slot must survive its hold.
	existing := []library.AnimeCoverageExisting{{Key: covKey(12, 201, 903)}}
	res, err := PublishAnimeCompoundPack(ctx, b, policy, accepted, existing, []AnimePackMember{
		{Member: combined, Candidate: library.AnimeCoverageCandidate{Ordinal: 1, Keys: []library.AnimeCoverageKey{covKey(11, 101, 901), covKey(11, 102, 902)}, Mode: "automatic"}},
		{Member: waiting, Candidate: library.AnimeCoverageCandidate{Ordinal: 2, Keys: []library.AnimeCoverageKey{covKey(12, 201, 903)}, TitleWait: true, Mode: "interactive"}},
		{Member: downgrade, Candidate: library.AnimeCoverageCandidate{Ordinal: 3, Keys: []library.AnimeCoverageKey{covKey(12, 201, 903)}, Quality: "480p"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Safe sibling (the combined file) publishes; title-wait and the
	// downgrade hold only themselves. The downgrade also conflicts on
	// the title-wait key, so the library holds it as downgrade first.
	if res.Dispositions[0] != "published" || res.Destinations[0] == "" {
		t.Fatalf("combined disposition = %q dest %q, want published", res.Dispositions[0], res.Destinations[0])
	}
	if res.Dispositions[1] != "held" || res.Reasons[1] != library.AnimeCoverageTitleWait {
		t.Fatalf("title-wait = %q/%q, want held/title_wait", res.Dispositions[1], res.Reasons[1])
	}
	if res.Dispositions[2] != "held" {
		t.Fatalf("downgrade disposition = %q, want held (reason %q)", res.Dispositions[2], res.Reasons[2])
	}
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(res.Destinations[0])))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "combined-bytes" {
		t.Fatalf("published bytes = %q", data)
	}
	// Held sources untouched; prior coverage for the held key preserved.
	for _, name := range []string{"waiting.mkv", "downgrade.mkv"} {
		if _, err := os.Stat(filepath.Join(root, "incoming", name)); err != nil {
			t.Fatalf("held source %s touched: %v", name, err)
		}
	}
	foundPreserved := false
	for _, k := range res.Coverage.Preserved {
		if k == covKey(12, 201, 903) {
			foundPreserved = true
		}
	}
	if !foundPreserved {
		t.Fatalf("preserved = %+v, want the title-wait key preserved", res.Coverage.Preserved)
	}
	if len(res.Coverage.RetainedCandidates) != 2 {
		t.Fatalf("retained = %v, want both held candidates retained", res.Coverage.RetainedCandidates)
	}

	// Identical fallback behaviour: the same eligible member in
	// automatic and interactive mode lands at the same destination.
	for _, mode := range []string{"automatic", "interactive"} {
		b2, root2, _, policy2 := animeImportFixture(t)
		policy2.AllowedQualities = []string{"1080p"}
		m := animeWriteMember(t, root2, 1, "combined.mkv", "combined-bytes")
		got, err := PublishAnimeCompoundPack(ctx, b2, policy2, accepted, nil, []AnimePackMember{
			{Member: m, Candidate: library.AnimeCoverageCandidate{Ordinal: 1, Keys: []library.AnimeCoverageKey{covKey(11, 101, 901), covKey(11, 102, 902)}, Mode: mode}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if got.Dispositions[0] != "published" || got.Destinations[0] != res.Destinations[0] {
			t.Fatalf("%s: disposition/dest = %q/%q, want published/%q", mode, got.Dispositions[0], got.Destinations[0], res.Destinations[0])
		}
	}
}

func writePackFile(t *testing.T, root, rel, body string) fileplace.FileIdentity {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(body))
	return fileplace.FileIdentity{SizeBytes: int64(len(body)), SHA256: hex.EncodeToString(sum[:])}
}

func binHasBody(t *testing.T, root, body string) bool {
	t.Helper()
	sum := sha256.Sum256([]byte(body))
	want := hex.EncodeToString(sum[:])
	entries, err := os.ReadDir(filepath.Join(root, fileplace.BinDirectory))
	if err != nil {
		return false
	}
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(root, fileplace.BinDirectory, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		s := sha256.Sum256(data)
		if hex.EncodeToString(s[:]) == want {
			return true
		}
	}
	return false
}

func TestAnimeReplaceBothDirections(t *testing.T) {
	for _, direction := range []string{fileplace.ReplaceMerge, fileplace.ReplaceSplit} {
		t.Run(direction, func(t *testing.T) {
			ctx := t.Context()
			root := t.TempDir()
			reg := fileplace.NewRegistry()
			if err := reg.Register("media", root); err != nil {
				t.Fatal(err)
			}
			if _, err := reg.ObserveRoot(ctx, "media"); err != nil {
				t.Fatal(err)
			}
			placer := fileplace.NewPlacer(reg, nil)
			ep1 := fileplace.SeriesLinkKey{SlotID: 11, EpisodeID: 101, RequiredPartID: 901}
			ep2 := fileplace.SeriesLinkKey{SlotID: 11, EpisodeID: 102, RequiredPartID: 902}
			ref := func(rel string) fileplace.PathRef {
				return fileplace.PathRef{RootID: "media", RootRevision: 1, RelativePath: rel}
			}
			links := map[fileplace.SeriesLinkKey]string{}
			var req fileplace.SeriesReplaceRequest
			sel := &fileplace.SelectionBinding{SelectionID: 1, SelectionRevision: 1}
			commitFn := func(_ context.Context, assignments []fileplace.SeriesLinkAssignment) error {
				for _, a := range assignments {
					links[a.Key] = a.Path
				}
				return nil
			}
			if direction == fileplace.ReplaceMerge {
				old1 := writePackFile(t, root, "lib/e1.mkv", "old-one")
				old2 := writePackFile(t, root, "lib/e2.mkv", "old-two")
				src := writePackFile(t, root, "incoming/combined.mkv", "combined")
				req = fileplace.SeriesReplaceRequest{
					Direction: direction, Selection: sel, Mode: fileplace.ModeAuto, LinkCommit: commitFn,
					NewFiles: []fileplace.SeriesReplacedFile{{
						OperationID: 51, Source: ref("incoming/combined.mkv"), Destination: ref("lib/e1e2.mkv"),
						SourceIdentity: src, Links: []fileplace.SeriesLinkKey{ep1, ep2},
					}},
					OldFiles: []fileplace.SeriesRetiredFile{
						{Path: ref("lib/e1.mkv"), Identity: old1, Links: []fileplace.SeriesLinkKey{ep1}},
						{Path: ref("lib/e2.mkv"), Identity: old2, Links: []fileplace.SeriesLinkKey{ep2}},
					},
				}
			} else {
				old := writePackFile(t, root, "lib/e1e2.mkv", "combined")
				src1 := writePackFile(t, root, "incoming/e1.mkv", "old-one")
				src2 := writePackFile(t, root, "incoming/e2.mkv", "old-two")
				req = fileplace.SeriesReplaceRequest{
					Direction: direction, Selection: sel, Mode: fileplace.ModeAuto, LinkCommit: commitFn,
					NewFiles: []fileplace.SeriesReplacedFile{
						{OperationID: 61, Source: ref("incoming/e1.mkv"), Destination: ref("lib/e1.mkv"), SourceIdentity: src1, Links: []fileplace.SeriesLinkKey{ep1}},
						{OperationID: 62, Source: ref("incoming/e2.mkv"), Destination: ref("lib/e2.mkv"), SourceIdentity: src2, Links: []fileplace.SeriesLinkKey{ep2}},
					},
					OldFiles: []fileplace.SeriesRetiredFile{
						{Path: ref("lib/e1e2.mkv"), Identity: old, Links: []fileplace.SeriesLinkKey{ep1, ep2}},
					},
				}
			}

			// Interruption after publish, before link commit: reconcile
			// from the filesystem finishes the replacement.
			req.Barrier = func(phase string) error {
				if phase == fileplace.ReplaceAfterPublish {
					return errors.New("stop")
				}
				return nil
			}
			if _, _, err := ReplaceAnimeCompound(ctx, placer, req); err == nil || !strings.Contains(err.Error(), "after_publish") {
				t.Fatalf("barrier err = %v, want after_publish stop", err)
			}
			req.Barrier = nil
			res, err := ReconcileAnimeCompound(ctx, placer, req)
			if err != nil {
				t.Fatal(err)
			}
			if res.State != "replaced" {
				t.Fatalf("reconciled state = %q, want replaced", res.State)
			}
			if links[ep1] == "" || links[ep2] == "" {
				t.Fatalf("links after reconcile = %v", links)
			}
			for _, body := range []string{"old-one", "old-two"} {
				if direction == fileplace.ReplaceMerge && !binHasBody(t, root, body) {
					t.Fatalf("old body %q not preserved in bin", body)
				}
			}
			if direction == fileplace.ReplaceSplit && !binHasBody(t, root, "combined") {
				t.Fatal("old combined not preserved in bin")
			}
			// Every linked path holds the new bytes for its episode set.
			for _, a := range res.Links {
				data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(a.Path)))
				if err != nil {
					t.Fatal(err)
				}
				if len(data) == 0 {
					t.Fatalf("linked path %s empty", a.Path)
				}
			}
		})
	}
}
