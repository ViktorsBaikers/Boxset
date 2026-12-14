package library

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

func animeTestLibrary(t *testing.T) (*Library, context.Context) {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "store.db"), store.Options{})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return New(db), t.Context()
}

func animeDigest(c string) string { return strings.Repeat(c, 64) }

func animeSourceRef() SourceRef {
	return SourceRef{
		Family: "fribb_anime_lists", Release: "2026-01", Schema: "v1",
		PayloadSHA256: animeDigest("a"), LicenceID: "attribution-required",
		AttributionID: "fribb", ObservedAt: 1700000000,
	}
}

func addAnimeLibrary(t *testing.T, lib *Library, ctx context.Context, name string) LibraryID {
	t.Helper()
	id, err := lib.AddLibrary(ctx, LibrarySpec{
		Name:     name,
		Defaults: LibraryDefaults{Monitored: true, NamingLanguage: "en", SearchLanguage: "en", Profile: "hd"},
		Template: []TemplateSlot{{Key: "main", Primary: true}},
	})
	if err != nil {
		t.Fatalf("AddLibrary %s: %v", name, err)
	}
	return id
}

func animeSlotIndexers(t *testing.T, lib *Library, ctx context.Context, slot SlotID) []string {
	t.Helper()
	var out []string
	err := lib.db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT indexer_key FROM slot_indexer WHERE slot_id = ? ORDER BY indexer_key`, int64(slot))
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var k string
			if err := rows.Scan(&k); err != nil {
				return err
			}
			out = append(out, k)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatalf("slot indexers: %v", err)
	}
	return out
}

func TestAnimeDefaults(t *testing.T) {
	lib, ctx := animeTestLibrary(t)
	plain := addAnimeLibrary(t, lib, ctx, "Plain")
	anime := addAnimeLibrary(t, lib, ctx, "Anime")

	def := AnimeDefaults{Enabled: true, PreferredOrder: "seasonal",
		MetadataSources: []string{"fribb_anime_lists"}, IndexerIDs: []string{"nix"}}
	got, err := lib.SetAnimeDefaults(ctx, anime, def, 0)
	if err != nil || got.Revision != 1 {
		t.Fatalf("set defaults = %+v err=%v, want revision 1", got, err)
	}
	if _, err := lib.SetAnimeDefaults(ctx, anime, def, 0); !errors.Is(err, ErrIdentityConflict) {
		t.Fatalf("replayed create err = %v, want conflict", err)
	}

	// Title first enrolled in the plain library, then in the anime library:
	// its existing slot keeps its policy; only the property is seeded.
	first, err := lib.AddMembership(ctx, MembershipRequest{LibraryID: plain, MetadataID: "tmdb:1", Kind: "series", Name: "First"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := lib.AddMembership(ctx, MembershipRequest{LibraryID: anime, MetadataID: "tmdb:1", Kind: "series", Name: "First"})
	if err != nil {
		t.Fatal(err)
	}
	if second.SlotIDs[0] != first.SlotIDs[0] {
		t.Fatalf("slot changed across libraries: %v != %v", second.SlotIDs, first.SlotIDs)
	}
	prop, ok, err := lib.AnimePropertyOf(ctx, first.TitleID)
	if err != nil || !ok || prop.PreferredOrder != "seasonal" || prop.LibraryID != anime {
		t.Fatalf("property = %+v ok=%v err=%v, want seasonal from anime library", prop, ok, err)
	}
	if ix := animeSlotIndexers(t, lib, ctx, first.SlotIDs[0]); len(ix) != 0 {
		t.Fatalf("reused slot indexers = %v, want none (defaults never mutate)", ix)
	}

	// A title created through the anime library seeds its new slot with the
	// default indexer restriction.
	fresh, err := lib.AddMembership(ctx, MembershipRequest{LibraryID: anime, MetadataID: "tmdb:2", Kind: "series", Name: "Fresh"})
	if err != nil {
		t.Fatal(err)
	}
	if ix := animeSlotIndexers(t, lib, ctx, fresh.SlotIDs[0]); len(ix) != 1 || ix[0] != "nix" {
		t.Fatalf("fresh slot indexers = %v, want [nix]", ix)
	}

	// Editing defaults afterwards changes neither the seeded property nor
	// the restriction on slots that already exist.
	def2 := def
	def2.PreferredOrder, def2.IndexerIDs = "absolute", []string{"other"}
	if _, err := lib.SetAnimeDefaults(ctx, anime, def2, 1); err != nil {
		t.Fatalf("edit defaults: %v", err)
	}
	prop, _, _ = lib.AnimePropertyOf(ctx, fresh.TitleID)
	if prop.PreferredOrder != "seasonal" {
		t.Fatalf("property after default edit = %q, want seasonal (unchanged)", prop.PreferredOrder)
	}
	if ix := animeSlotIndexers(t, lib, ctx, fresh.SlotIDs[0]); len(ix) != 1 || ix[0] != "nix" {
		t.Fatalf("fresh slot indexers after edit = %v, want [nix] unchanged", ix)
	}
	third, err := lib.AddMembership(ctx, MembershipRequest{LibraryID: anime, MetadataID: "tmdb:3", Kind: "series", Name: "Third"})
	if err != nil {
		t.Fatal(err)
	}
	prop, _, _ = lib.AnimePropertyOf(ctx, third.TitleID)
	if prop.PreferredOrder != "absolute" {
		t.Fatalf("third property = %q, want absolute from edited defaults", prop.PreferredOrder)
	}
	if ix := animeSlotIndexers(t, lib, ctx, third.SlotIDs[0]); len(ix) != 1 || ix[0] != "other" {
		t.Fatalf("third slot indexers = %v, want [other] from edited defaults", ix)
	}
	if _, ok, err := lib.AnimeDefaultsOf(ctx, plain); err != nil || ok {
		t.Fatalf("plain defaults ok=%v err=%v, want none", ok, err)
	}
}

func TestAnimeIdentity(t *testing.T) {
	lib, ctx := animeTestLibrary(t)
	plain := addAnimeLibrary(t, lib, ctx, "Plain")
	a, err := lib.AddMembership(ctx, MembershipRequest{LibraryID: plain, MetadataID: "tmdb:1", Kind: "series", Name: "A"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := lib.AddMembership(ctx, MembershipRequest{LibraryID: plain, MetadataID: "tmdb:2", Kind: "series", Name: "B"})
	if err != nil {
		t.Fatal(err)
	}
	src := animeSourceRef()
	link := CrossIDObservation{
		Left:    ExternalTitleRef{Namespace: "anidb", ID: "123"},
		Right:   ExternalTitleRef{Namespace: "anilist", ID: "456"},
		TitleID: a.TitleID, Disposition: "corroborated", Source: src, EvidenceSHA256: animeDigest("b"),
	}
	if err := lib.RecordCrossID(ctx, link); err != nil {
		t.Fatalf("corroborated link: %v", err)
	}
	if err := lib.RecordCrossID(ctx, link); err != nil {
		t.Fatalf("replayed link: %v", err)
	}
	// Same digits under a different namespace are a different provider ID:
	// anilist:123 may link title B without touching anidb:123.
	other := CrossIDObservation{
		Left:    ExternalTitleRef{Namespace: "anilist", ID: "123"},
		Right:   ExternalTitleRef{Namespace: "mal", ID: "123"},
		TitleID: b.TitleID, Disposition: "corroborated", Source: src, EvidenceSHA256: animeDigest("c"),
	}
	if err := lib.RecordCrossID(ctx, other); err != nil {
		t.Fatalf("namespaced link: %v", err)
	}
	// Relinking anidb:123 to another counterpart for another title conflicts
	// and writes nothing: no numeric merge, no silent retarget.
	clash := link
	clash.TitleID = b.TitleID
	clash.Right = ExternalTitleRef{Namespace: "mal", ID: "999"}
	if err := lib.RecordCrossID(ctx, clash); !errors.Is(err, ErrIdentityConflict) {
		t.Fatalf("clashing link err = %v, want ErrIdentityConflict", err)
	}
	factsA, err := lib.AnimeFactsOf(ctx, a.TitleID, a.SlotIDs[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(factsA.CrossIDs) != 1 || factsA.CrossIDs[0].Right.ID != "456" {
		t.Fatalf("title A cross IDs = %+v, want the one anilist:456 link", factsA.CrossIDs)
	}
	// An unverified observation is recorded but links nothing.
	hold := CrossIDObservation{
		Left:        ExternalTitleRef{Namespace: "tvdb", ID: "77"},
		Right:       ExternalTitleRef{Namespace: "tmdb", ID: "77"},
		Disposition: "unverified", Source: src, EvidenceSHA256: animeDigest("d"),
	}
	if err := lib.RecordCrossID(ctx, hold); err != nil {
		t.Fatalf("unverified observation: %v", err)
	}
	factsB, err := lib.AnimeFactsOf(ctx, b.TitleID, b.SlotIDs[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(factsB.CrossIDs) != 1 || factsB.CrossIDs[0].Left.Namespace != "anilist" {
		t.Fatalf("title B cross IDs = %+v, want only its anilist:123 link", factsB.CrossIDs)
	}
	if _, err := lib.AnimeFactsOf(ctx, a.TitleID, b.SlotIDs[0]); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign slot err = %v, want ErrNotFound", err)
	}
}

func TestAnimeAliases(t *testing.T) {
	lib, ctx := animeTestLibrary(t)
	plain := addAnimeLibrary(t, lib, ctx, "Plain")
	a, err := lib.AddMembership(ctx, MembershipRequest{LibraryID: plain, MetadataID: "tmdb:1", Kind: "series", Name: "A"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := lib.AddMembership(ctx, MembershipRequest{LibraryID: plain, MetadataID: "tmdb:2", Kind: "series", Name: "B"})
	if err != nil {
		t.Fatal(err)
	}
	src := animeSourceRef()
	rec := AnimeAliasRecord{
		TitleID: a.TitleID, Text: "進撃の巨人", Role: "original", Language: "ja", Script: "Jpan",
		Direction: "ltr", Source: src, EvidenceSHA256: animeDigest("e"),
	}
	if err := lib.RecordAnimeAlias(ctx, rec); err != nil {
		t.Fatalf("record alias: %v", err)
	}
	if err := lib.RecordAnimeAlias(ctx, rec); err != nil {
		t.Fatalf("replayed alias: %v", err)
	}
	// The recorded alias resolves through the common search.
	hits, err := lib.Search(ctx, "進撃の巨人", 10)
	if err != nil || len(hits) != 1 || hits[0] != a.TitleID {
		t.Fatalf("search hits = %v err=%v, want [%d]", hits, err, a.TitleID)
	}
	// The same text recorded for another title is a collision, not a merge.
	sameB := rec
	sameB.TitleID = b.TitleID
	if err := lib.RecordAnimeAlias(ctx, sameB); err != nil {
		t.Fatalf("record colliding alias: %v", err)
	}
	factsB, err := lib.AnimeFactsOf(ctx, b.TitleID, b.SlotIDs[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(factsB.Aliases) != 1 || factsB.Aliases[0].Ambiguity != "collision" {
		t.Fatalf("title B aliases = %+v, want one collision", factsB.Aliases)
	}
	factsA, err := lib.AnimeFactsOf(ctx, a.TitleID, a.SlotIDs[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(factsA.Aliases) != 1 || factsA.Aliases[0].Ambiguity != "collision" ||
		factsA.Aliases[0].Language != "ja" || factsA.Aliases[0].Script != "Jpan" {
		t.Fatalf("title A aliases = %+v, want one ja/Jpan collision", factsA.Aliases)
	}
	// Same source revision, different provenance for the same text: conflict.
	diff := rec
	diff.Role = "romanized"
	if err := lib.RecordAnimeAlias(ctx, diff); !errors.Is(err, ErrIdentityConflict) {
		t.Fatalf("differing provenance err = %v, want ErrIdentityConflict", err)
	}
	// Unknown alias guesses nothing.
	hits, err = lib.Search(ctx, "存在しない題名です", 10)
	if err != nil || len(hits) != 0 {
		t.Fatalf("unknown search hits = %v err=%v, want none", hits, err)
	}
}

func TestAnimeSourceEvidence(t *testing.T) {
	lib, ctx := animeTestLibrary(t)
	plain := addAnimeLibrary(t, lib, ctx, "Plain")
	a, err := lib.AddMembership(ctx, MembershipRequest{LibraryID: plain, MetadataID: "tmdb:1", Kind: "series", Name: "A"})
	if err != nil {
		t.Fatal(err)
	}
	src := animeSourceRef()
	if err := lib.RecordAnimeAlias(ctx, AnimeAliasRecord{
		TitleID: a.TitleID, Text: "Shingeki no Kyojin", Role: "romanized", Language: "ja-Latn",
		Direction: "ltr", Source: src, EvidenceSHA256: animeDigest("f"),
	}); err != nil {
		t.Fatal(err)
	}
	page, err := lib.AnimeSourcesPage(ctx, nil, 50)
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 || len(page.Sources) != 1 || page.Sources[0].Family != "fribb_anime_lists" ||
		page.Sources[0].PayloadSHA256 != animeDigest("a") || page.NextAfter != nil {
		t.Fatalf("sources page = %+v, want the one fribb source, no next", page)
	}
	rev := page.Revision
	if err := lib.RecordCrossID(ctx, CrossIDObservation{
		Left: ExternalTitleRef{Namespace: "anidb", ID: "1"}, Right: ExternalTitleRef{Namespace: "mal", ID: "1"},
		Disposition: "unverified",
		Source: SourceRef{Family: "anime_lists", Release: "2026-02", Schema: "v2",
			PayloadSHA256: animeDigest("1"), LicenceID: "attribution-required", AttributionID: "al", ObservedAt: 1700000001},
		EvidenceSHA256: animeDigest("2"),
	}); err != nil {
		t.Fatal(err)
	}
	page, err = lib.AnimeSourcesPage(ctx, nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 2 || len(page.Sources) != 1 || page.NextAfter == nil || page.Revision <= rev {
		t.Fatalf("first page = %+v, want 1 of 2 with next and moved revision", page)
	}
	rest, err := lib.AnimeSourcesPage(ctx, page.NextAfter, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(rest.Sources) != 1 || rest.Sources[0].Family != "fribb_anime_lists" {
		t.Fatalf("rest = %+v, want the fribb source after the anime_lists key", rest.Sources)
	}
}

func TestAnimeMigration(t *testing.T) {
	lib, ctx := animeTestLibrary(t)
	plain := addAnimeLibrary(t, lib, ctx, "Plain")
	var n int
	err := lib.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_schema WHERE type = 'table' AND name IN
			('anime_library_default', 'anime_title_property', 'anime_cross_id', 'anime_alias_provenance')`).Scan(&n)
	})
	if err != nil || n != 4 {
		t.Fatalf("anime tables = %d err=%v, want 4", n, err)
	}
	_ = plain
}
