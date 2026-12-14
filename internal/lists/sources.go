// Package lists fetches configured wave-one list sources into complete,
// validated snapshots and activates only those snapshots as generations.
// A partial, auth-failed, malformed or unavailable fetch never activates
// and never retires anything: absence is evidence only inside a complete
// snapshot. A complete empty snapshot is a success distinct from an
// outage, and it activates as an empty generation. Retirement happens
// only under a source's explicit opt-in, only for needs that source owns
// alone, and only when the item is absent from the complete configured
// set (the union of every configured source's active generation).
// Readers pin one generation and therefore never mix generations.
//
// Persistence is blocked on the next migration ordinal (00054): the
// service holds records in memory and Snapshot/Restore moves them
// unchanged, so durable custody lands behind the same seam. Tokens are
// sealed at rest and never appear in a view, outcome, error or log.
package lists

// Wave-one source kinds: every variant named for wave one. No kind is
// silently deferred; kinds share the one snapshot/activation authority.
const (
	KindTMDBList       = "tmdb_list"
	KindTMDBCollection = "tmdb_collection"
	KindTMDBPeople     = "tmdb_people"
	KindTMDBCompanies  = "tmdb_companies"
	KindTMDBKeywords   = "tmdb_keywords"
	KindTMDBPopular    = "tmdb_popular"
	KindTraktLists     = "trakt_lists"
	KindTraktWatchlist = "trakt_watchlist"
	KindTraktPopular   = "trakt_popular"
	KindPlexWatchlist  = "plex_watchlist"
	KindAniList        = "anilist_list"
	KindMAL            = "mal_list"
	KindMDBList        = "mdblist_list"
	KindCustomJSON     = "custom_json"
	KindRSS            = "rss_feed"
	KindRemoteInstance = "remote_instance"
)

// KindInfo is one source kind's wire shape. Path is relative to the
// configured base URL; "{ref}" is the configured list reference.
type KindInfo struct {
	Kind  string
	Label string
	Path  string
	// Paginated names the page/total_pages envelope (TMDB shape). Other
	// kinds are single-response unless they carry that envelope anyway.
	Paginated bool
}

// Kinds returns every wave-one source kind in spec order.
func Kinds() []KindInfo {
	return []KindInfo{
		{KindTMDBList, "TMDB list", "/3/list/{ref}", true},
		{KindTMDBCollection, "TMDB collection", "/3/collection/{ref}", true},
		{KindTMDBPeople, "TMDB people", "/3/person/popular", true},
		{KindTMDBCompanies, "TMDB companies", "/3/company/popular", true},
		{KindTMDBKeywords, "TMDB keywords", "/3/keyword/popular", true},
		{KindTMDBPopular, "TMDB popular", "/3/movie/popular", true},
		{KindTraktLists, "Trakt lists", "/users/me/lists", false},
		{KindTraktWatchlist, "Trakt watchlist", "/users/me/watchlist", false},
		{KindTraktPopular, "Trakt popular", "/movies/popular", false},
		{KindPlexWatchlist, "Plex watchlist", "/library/sections/watchlist", false},
		{KindAniList, "AniList list", "/users/{ref}/animelist", false},
		{KindMAL, "MAL list", "/users/{ref}/animelist", false},
		{KindMDBList, "MDBList list", "/lists/{ref}", false},
		{KindCustomJSON, "Custom JSON", "/{ref}", false},
		{KindRSS, "RSS feed", "/{ref}", false},
		{KindRemoteInstance, "Remote instance", "/api/v1/lists/{ref}", false},
	}
}

func kindByID(id string) (KindInfo, bool) {
	for _, k := range Kinds() {
		if k.Kind == id {
			return k, true
		}
	}
	return KindInfo{}, false
}
