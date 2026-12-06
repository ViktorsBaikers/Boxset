// Package indexer owns the canonical source declarations an indexer produces:
// the complete release value, the retained source profile binding and the
// namespace-qualified provider title identities. This owner declares the shape
// only; a later configured source fills it and a later engine consumes it.
package indexer

// FactState is the state of one provider fact. A known value is observed from
// the named source; an unknown value is absent; a conflict is two contradictory
// observations and never becomes an automatic identity.
type FactState string

const (
	FactKnown    FactState = "known"
	FactUnknown  FactState = "unknown"
	FactConflict FactState = "conflict"
)

// Fact is one attributed provider fact.
type Fact[T any] struct {
	State  FactState `json:"state"`
	Value  T         `json:"value,omitempty"`
	Source string    `json:"source,omitempty"`
}

// KnownFact returns a known fact observed from source.
func KnownFact[T any](value T, source string) Fact[T] {
	return Fact[T]{State: FactKnown, Value: value, Source: source}
}

// UnknownFact is a fact the source did not state.
func UnknownFact[T any]() Fact[T] { return Fact[T]{State: FactUnknown} }

// IdentityNamespace is the vocabulary a title ID lives in.
type IdentityNamespace string

const (
	NamespaceTMDB   IdentityNamespace = "tmdb"
	NamespaceIMDB   IdentityNamespace = "imdb"
	NamespaceTVDB   IdentityNamespace = "tvdb"
	NamespaceTVMaze IdentityNamespace = "tvmaze"
)

// Valid reports whether the namespace is one this build understands.
func (n IdentityNamespace) Valid() bool {
	switch n {
	case NamespaceTMDB, NamespaceIMDB, NamespaceTVDB, NamespaceTVMaze:
		return true
	}
	return false
}

// ProviderTitleIdentities is the complete namespaced identity evidence of one
// release. A missing namespace is unknown, never zero; a title-versus-ID
// disagreement stays a conflict and is never resolved by a title-only fallback.
type ProviderTitleIdentities struct {
	Movie  *Fact[int64]  `json:"movie,omitempty"`
	IMDB   *Fact[string] `json:"imdb,omitempty"`
	TVDB   *Fact[int64]  `json:"tvdb,omitempty"`
	Source string        `json:"source,omitempty"`
}

// SourceProfileBinding names the configured source profile a release was read
// under, so a later change cannot silently reinterpret the released facts.
type SourceProfileBinding struct {
	IndexerID string `json:"indexerId"`
	Profile   string `json:"profile"`
	Revision  int64  `json:"revision"`
}

// Valid reports whether the binding names its source and profile.
func (b SourceProfileBinding) Valid() bool {
	return b.IndexerID != "" && b.Profile != "" && b.Revision >= 1
}

// Release is the complete retained release value. IndexerName is the name the
// source reported at acquisition, independent of any later configuration rename.
type Release struct {
	Key                string                  `json:"key"`
	Title              string                  `json:"title"`
	Protocol           string                  `json:"protocol"`
	IndexerName        *string                 `json:"indexerName,omitempty"`
	Binding            SourceProfileBinding    `json:"binding"`
	ProviderIdentities ProviderTitleIdentities `json:"providerIdentities"`
	IndexerFlags       []string                `json:"indexerFlags,omitempty"`
	Languages          []string                `json:"languages,omitempty"`
}

// RetainedIndexerName returns the exact name the source reported, or the empty
// string. An absent name stays distinct from a retained empty one.
func (r Release) RetainedIndexerName() string {
	if r.IndexerName == nil {
		return ""
	}
	return *r.IndexerName
}
