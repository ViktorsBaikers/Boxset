package server

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
	"github.com/ViktorsBaikers/Boxset/internal/identify"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/parse"
)

// Synthetic correspondence fixtures only: they prove the mechanics of
// verified publication, not an SP01-admitted source label.
func animeImportFixture(t *testing.T) (*Backend, string, []identify.SeriesPackTarget, identify.SeriesPackPolicy) {
	t.Helper()
	ctx := t.Context()
	root := t.TempDir()
	reg := fileplace.NewRegistry()
	if err := reg.Register("media", root); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.ObserveRoot(ctx, "media"); err != nil {
		t.Fatal(err)
	}
	b := &Backend{Roots: reg, Placer: fileplace.NewPlacer(reg, nil)}
	accepted := []identify.SeriesPackTarget{
		{SeriesEpisodeKey: identify.SeriesEpisodeKey{SlotID: 11, EpisodeID: 101, Season: 2, Number: 13}},
		{SeriesEpisodeKey: identify.SeriesEpisodeKey{SlotID: 11, EpisodeID: 102, Season: 2, Number: 14}},
	}
	policy := identify.SeriesPackPolicy{TitleID: 7, WorkID: 3, Revision: 2, SeriesFolder: "Yozakura-san Chi no Daisakusen"}
	return b, root, accepted, policy
}

func animeWriteMember(t *testing.T, root string, ord int64, name, body string) identify.SeriesPackMember {
	t.Helper()
	rel := "incoming/" + name
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(body))
	return identify.SeriesPackMember{
		Ordinal: ord, SlotID: 11, Filename: name, RelativePath: rel,
		SizeBytes: int64(len(body)), SourceSHA256: hex.EncodeToString(sum[:]), Quality: "1080p",
	}
}

func animeRefFor(order, cour, token string, ep library.EpisodeID) (library.EpisodeReference, library.Correspondence) {
	src := library.SourceRef{
		Family: "fribb_anime_lists", Release: "2026-01", Schema: "v1",
		PayloadSHA256: strings.Repeat("a", 64), LicenceID: "attribution-required",
		AttributionID: "fribb", ObservedAt: 1700000000,
	}
	kv := func(state, v string) library.ScopeValue { return library.ScopeValue{State: state, Value: v} }
	ref := library.EpisodeReference{
		Scope: library.ScopeRef{
			TitleID: 7, Source: src, Order: order,
			Release: kv("known", "season2"), Season: kv("known", "2"),
			Cour: kv("known", cour), ReleaseGroup: kv("unknown", ""),
		},
		Token: token, TokenKind: "integer", EvidenceSHA256: strings.Repeat("b", 64),
	}
	corr := library.Correspondence{
		Reference: ref, Disposition: "verified",
		Targets: []library.AnimeTarget{{EpisodeID: ep}}, EvidenceSHA256: strings.Repeat("c", 64),
	}
	return ref, corr
}

func TestAnimeContextualImport(t *testing.T) {
	// IM-006 shape: verbatim filename, cour correspondence token "1" in
	// part 2 of season 2. The filename alone never supplies the target;
	// only the verified correspondence does.
	t.Run("IM006", func(t *testing.T) {
		ctx := t.Context()
		b, root, accepted, policy := animeImportFixture(t)
		parser, err := parse.NewParser(parse.Options{})
		if err != nil {
			t.Fatal(err)
		}
		_ = parser
		name := "Yozakura-san_Chi_no_Daisakusen_2nd_Season_Part_2_[01].mkv"
		good := animeWriteMember(t, root, 1, name, "cour-episode-bytes")
		ref, corr := animeRefFor("anidb_cour", "part2", "1", 101)
		results, err := ImportAnimeMembers(ctx, b, policy, accepted, []AnimeImportMember{
			{Member: good, Reference: ref},
		}, []library.Correspondence{corr}, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(results) != 1 || results[0].Disposition != "published" || results[0].ReceiptSHA256 == "" {
			t.Fatalf("verified member = %+v, want published with receipt", results)
		}
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(results[0].Destination)))
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != "cour-episode-bytes" {
			t.Fatalf("destination bytes = %q, want member body", data)
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != results[0].ReceiptSHA256 {
			t.Fatalf("receipt %s != destination bytes hash", results[0].ReceiptSHA256)
		}
	})

	// Mixed orders in one pass: a verified cour member publishes while an
	// absolute-order member without correspondence stays held.
	t.Run("MixedCompleteMapping", func(t *testing.T) {
		ctx := t.Context()
		b, root, accepted, policy := animeImportFixture(t)
		name := "Yozakura-san_Chi_no_Daisakusen_2nd_Season_Part_2_[01].mkv"
		good := animeWriteMember(t, root, 1, name, "cour-episode-bytes")
		ref, corr := animeRefFor("anidb_cour", "part2", "1", 101)
		absMember := animeWriteMember(t, root, 2, "absolute-episode.mkv", "absolute-bytes")
		absRef, _ := animeRefFor("absolute", "part2", "14", 102)
		results, err := ImportAnimeMembers(ctx, b, policy, accepted, []AnimeImportMember{
			{Member: good, Reference: ref},
			{Member: absMember, Reference: absRef},
		}, []library.Correspondence{corr}, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(results) != 2 {
			t.Fatalf("results = %+v, want 2", results)
		}
		if results[0].Disposition != "published" || results[0].ReceiptSHA256 == "" {
			t.Fatalf("verified member = %+v, want published with receipt", results[0])
		}
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(results[0].Destination)))
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != results[0].ReceiptSHA256 {
			t.Fatalf("receipt %s != destination bytes hash", results[0].ReceiptSHA256)
		}
		if results[1].Disposition != "held" || results[1].Reason != library.AnimeCauseMissing {
			t.Fatalf("unmapped member = %+v, want held missing", results[1])
		}
		// Held member's source bytes untouched, nothing published for it.
		if _, err := os.Stat(filepath.Join(root, "incoming", "absolute-episode.mkv")); err != nil {
			t.Fatalf("held source moved: %v", err)
		}
	})
}

func TestAnimeMappingNegatives(t *testing.T) {
	ctx := t.Context()
	b, root, accepted, policy := animeImportFixture(t)
	ref, corr := animeRefFor("anidb_cour", "part2", "1", 101)

	cases := []struct {
		name   string
		mutate func(*library.Correspondence)
		cause  string
	}{
		{"conflicting", func(c *library.Correspondence) { c.Disposition = "conflicting" }, library.AnimeCauseConflict},
		{"recut", func(c *library.Correspondence) { c.Disposition = "recut" }, library.AnimeCauseRecut},
		{"missing disposition", func(c *library.Correspondence) { c.Disposition = "missing"; c.Targets = nil }, library.AnimeCauseMissing},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			member := animeWriteMember(t, root, 9, "Yozakura-san_Chi_no_Daisakusen_2nd_Season_Part_2_[01].mkv", tc.name+"-bytes")
			c := corr
			tc.mutate(&c)
			results, err := ImportAnimeMembers(ctx, b, policy, accepted,
				[]AnimeImportMember{{Member: member, Reference: ref}},
				[]library.Correspondence{c}, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(results) != 1 || results[0].Disposition != "held" || results[0].Reason != tc.cause {
				t.Fatalf("result = %+v, want held %q", results, tc.cause)
			}
			if results[0].Destination != "" || results[0].ReceiptSHA256 != "" {
				t.Fatalf("held member published: %+v", results[0])
			}
			if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(member.RelativePath))); err != nil {
				t.Fatalf("held source moved: %v", err)
			}
		})
	}
	// No correspondences at all: missing, zero effect.
	member := animeWriteMember(t, root, 10, "orphan.mkv", "orphan-bytes")
	results, err := ImportAnimeMembers(ctx, b, policy, accepted,
		[]AnimeImportMember{{Member: member, Reference: ref}}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if results[0].Disposition != "held" || results[0].Reason != library.AnimeCauseMissing {
		t.Fatalf("no-evidence result = %+v, want held missing", results[0])
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != "incoming" && e.Name() != ".boxset-recycle" {
			t.Fatalf("unexpected published entry %q in root after negatives", e.Name())
		}
		if e.Name() == ".boxset-recycle" {
			sub, err := os.ReadDir(filepath.Join(root, e.Name()))
			if err != nil {
				t.Fatal(err)
			}
			if len(sub) != 0 {
				t.Fatalf("held members left recycled media: %v", sub)
			}
		}
	}
}
