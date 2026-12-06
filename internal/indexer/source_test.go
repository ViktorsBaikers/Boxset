package indexer

import "testing"

func TestSourceProfileBinding(t *testing.T) {
	b := SourceProfileBinding{IndexerID: "abc", Profile: "movies", Revision: 1}
	if !b.Valid() {
		t.Fatal("a complete binding is invalid")
	}
	for _, broken := range []SourceProfileBinding{{Profile: "movies", Revision: 1}, {IndexerID: "abc", Revision: 1}, {IndexerID: "abc", Profile: "movies"}} {
		if broken.Valid() {
			t.Fatalf("incomplete binding %+v reported valid", broken)
		}
	}
}

func TestProviderTitleIdentities(t *testing.T) {
	name := "Indexer One"
	r := Release{Key: "r1", Title: "The Matrix", Protocol: "torrent", IndexerName: &name,
		ProviderIdentities: ProviderTitleIdentities{Movie: &Fact[int64]{State: FactKnown, Value: 603, Source: "newznab"}}}
	if r.RetainedIndexerName() != "Indexer One" {
		t.Fatalf("retained name = %q", r.RetainedIndexerName())
	}
	empty := ""
	r.IndexerName = &empty
	if r.RetainedIndexerName() != "" {
		t.Fatal("a retained empty name became something else")
	}
	space := " "
	r.IndexerName = &space
	if r.RetainedIndexerName() != " " {
		t.Fatal("a retained whitespace name was trimmed")
	}
	if r.ProviderIdentities.Movie.Value != 603 || r.ProviderIdentities.Movie.State != FactKnown {
		t.Fatalf("identity = %+v", r.ProviderIdentities.Movie)
	}
	if (Fact[int64]{State: FactUnknown}).State == FactKnown {
		t.Fatal("unknown identity rendered as known")
	}
}
