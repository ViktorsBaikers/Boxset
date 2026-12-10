package indexer

// The TorrentPotato arm: a movie-only JSON GET whose user/passkey pair
// travels only as a credential scoped to the configured origin (one sealed
// pair like FileList/HDBits/PTP, never in the URL, a log or a retained row).
// The configured Source owns transport, credentials, persistence and retry
// policy; this file owns only the protocol shape: the search parameters, the
// results envelope and the checked size conversion. The wire size is in
// producer units, never bytes: decimal megabytes (1000000) and binary
// mebibytes (1048576) differ, and the endpoint name never chooses between
// them. The configured sourceContractDigest binds the unit: only the two
// admitted producer/consumer digests below name a unit, and any other digest
// refuses typed as unproved instead of guessing a scale. Conversion is
// integer arithmetic only, with overflow refused, never a fabricated zero.
import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// TorrentPotato refusals wrap the owner-level failure they belong to, like
// the FileList, HDBits and PTP refusals.
var (
	// ErrTorrentPotatoAuth is a wire refusal of the credential. No retry
	// follows an auth refusal.
	ErrTorrentPotatoAuth = fmt.Errorf("%w: torrentpotato refused the credential", ErrProviderAuth)
	// ErrTorrentPotatoQuota is a wire 429 refusal. No numeric quota is
	// inferred from it beyond the configured budget.
	ErrTorrentPotatoQuota = fmt.Errorf("%w: torrentpotato call limit exceeded", ErrTestFailed)
	// ErrTorrentPotatoProfileUnknown is a size unit the admitted producer
	// contract does not prove: no digest, an unadmitted digest, or a digest
	// bound to the other unit. The send refuses before any credential or
	// endpoint is built.
	ErrTorrentPotatoProfileUnknown = fmt.Errorf("%w: torrentpotato producer unit unproved", ErrCapabilityUnsupported)
	// ErrTorrentPotatoSize is a wire size the checked conversion refuses:
	// negative, or overflow past signed 64 bits at the bound scale.
	ErrTorrentPotatoSize = fmt.Errorf("%w: torrentpotato size conversion refused", ErrProviderBody)
)

const (
	torrentpotatoKind            = "torrentpotato"
	torrentpotatoRepresentation  = "torrentpotato"
	torrentpotatoProtocol        = "torrent"
	torrentpotatoSource          = "torrentpotato"
	maxTorrentPotatoBodyBytes    = 1 << 20
	torrentPotatoDecimalScale    = 1000000
	torrentPotatoBinaryScale     = 1048576
	torrentPotatoUnitDecimalMB   = "decimal_megabytes"
	torrentPotatoUnitBinaryMiB   = "binary_mebibytes"
	torrentPotatoDigestDecimalMB = "069a49902b10eb28ce3e94e8a55eab976cef3b49"
	torrentPotatoDigestBinaryMiB = "4c02087e22a490117ef9862b1a8342e87b7c9978"
)

// TorrentPotatoProfile is the configured producer contract: the size unit
// the producer emits and the contract digest that proves it. The digest
// binds the unit; the two never vary independently.
type TorrentPotatoProfile struct {
	SizeUnit             string `json:"sizeUnit,omitempty"`
	SourceContractDigest string `json:"sourceContractDigest,omitempty"`
}

// torrentPotatoDigestUnits is the admitted digest-to-unit binding. The
// binary digest is the Jackett producer controller blob (admitted refs
// define-01 TorrentPotato claim and the plan evidence row for SLICE-030: it
// emits size=(long)sourceSize/(1024*1024), truncated MiB). The decimal
// digest is the movie consumer parser blob in the same refs (it multiplies
// the wire size by 1000*1000). No other digest is admitted, so no other
// producer gets a guessed unit.
var torrentPotatoDigestUnits = map[string]string{
	torrentPotatoDigestDecimalMB: torrentPotatoUnitDecimalMB,
	torrentPotatoDigestBinaryMiB: torrentPotatoUnitBinaryMiB,
}

// ValidateTorrentPotatoProfile admits one configured profile only when the
// digest is an admitted producer contract and the unit is the one that
// digest binds. An unknown unit, an unknown or malformed digest, or a
// unit/digest mismatch refuses as invalid input here; at send time the same
// cells refuse as ErrTorrentPotatoProfileUnknown.
func ValidateTorrentPotatoProfile(unit, digest string) (TorrentPotatoProfile, error) {
	unit = strings.TrimSpace(unit)
	digest = strings.TrimSpace(digest)
	bound, admitted := torrentPotatoDigestUnits[digest]
	switch {
	case !admitted:
		return TorrentPotatoProfile{}, fmt.Errorf("%w: torrentpotato sourceContractDigest unproved", ErrInvalidInput)
	case unit != torrentPotatoUnitDecimalMB && unit != torrentPotatoUnitBinaryMiB:
		return TorrentPotatoProfile{}, fmt.Errorf("%w: torrentpotato sizeUnit unsupported", ErrInvalidInput)
	case bound != unit:
		return TorrentPotatoProfile{}, fmt.Errorf("%w: torrentpotato sizeUnit does not match sourceContractDigest", ErrInvalidInput)
	}
	return TorrentPotatoProfile{SizeUnit: unit, SourceContractDigest: digest}, nil
}

// TorrentPotatoSizeUnits returns the admitted size-unit tokens in sorted
// order, for the schema-driven form. It is a copy; callers cannot widen the
// inventory.
func TorrentPotatoSizeUnits() []string {
	return []string{torrentPotatoUnitBinaryMiB, torrentPotatoUnitDecimalMB}
}

// torrentPotatoScale is the digest-bound byte scale of one profile: the
// digest chooses, the configured unit must agree, and an unproved pairing
// refuses typed before any conversion.
func torrentPotatoScale(profile TorrentPotatoProfile) (int64, error) {
	unit, err := ValidateTorrentPotatoProfile(profile.SizeUnit, profile.SourceContractDigest)
	if err != nil {
		return 0, ErrTorrentPotatoProfileUnknown
	}
	if unit.SizeUnit == torrentPotatoUnitDecimalMB {
		return torrentPotatoDecimalScale, nil
	}
	return torrentPotatoBinaryScale, nil
}

// torrentPotatoBytes converts one wire size to exact bytes with checked
// integer multiplication only. A negative wire size or a product past
// signed 64 bits refuses typed; no float intermediary ever stands between
// the wire value and the retained byte count.
func torrentPotatoBytes(wire int64, profile TorrentPotatoProfile) (int64, error) {
	scale, err := torrentPotatoScale(profile)
	if err != nil {
		return 0, err
	}
	if wire < 0 || wire > math.MaxInt64/scale {
		return 0, ErrTorrentPotatoSize
	}
	return wire * scale, nil
}

// TorrentPotatoFilter is one admitted TorrentPotato search. Text is the
// title form; IMDb is the preferred movie form when present. Any other mode
// (series, special) refuses typed instead of widening or returning a
// fabricated empty answer. Production callers pass Text only (Source.Search,
// Server.SearchIndexer, the queue search arm); IMDb and Year are a validated
// direct-query surface with no production consumer, kept un-wired rather
// than fabricated, like the FileList, HDBits and PTP filters.
type TorrentPotatoFilter struct {
	Text    string
	IMDb    string
	Year    int
	Series  bool
	Special bool
}

// potatoRow is one admitted result row. Pointers keep a missing or null
// scalar distinct from a known zero: a missing size skips the row, a missing
// count stays unknown, and a known zero stays known.
type potatoRow struct {
	ReleaseName string  `json:"release_name"`
	DownloadURL *string `json:"download_url"`
	DetailsURL  *string `json:"details_url"`
	Size        *int64  `json:"size"`
	PublishDate *string `json:"publish_date"`
	Seeders     *int64  `json:"seeders"`
	Leechers    *int64  `json:"leechers"`
}

// potatoBody is one provider answer: the results array.
//
// UNVERIFIED wire keys: define-01 (references/define-01.indexer-capabilities
// .yaml TorrentPotato claim) verifies a results array with release_name,
// download_url, details_url, size, publish_date, seeders and leechers, the
// signed64 size/counts shape and unknown seeders as -1, but the literal
// envelope key spelling "results" is kept as that verified word pending an
// owner capture.
type potatoBody struct {
	Results *[]potatoRow `json:"results"`
}

// potatoQuery renders the filter into the documented request parameters.
// IMDb is preferred over title plus year, per the admitted claim.
func potatoQuery(q TorrentPotatoFilter) (url.Values, error) {
	if q.Series {
		return nil, fmt.Errorf("%w: torrentpotato series unsupported", ErrCapabilityUnsupported)
	}
	if q.Special {
		return nil, fmt.Errorf("%w: torrentpotato special unsupported", ErrCapabilityUnsupported)
	}
	text := strings.TrimSpace(q.Text)
	imdb := strings.TrimSpace(q.IMDb)
	if q.Year < 0 {
		return nil, fmt.Errorf("%w: torrentpotato filter id negative", ErrInvalidInput)
	}
	if len(text) > 512 || len(imdb) > 32 {
		return nil, fmt.Errorf("%w: torrentpotato filter over bound", ErrInvalidInput)
	}
	if text == "" && imdb == "" {
		return nil, fmt.Errorf("%w: torrentpotato filter empty", ErrInvalidInput)
	}
	values := url.Values{}
	switch {
	case imdb != "":
		values.Set("imdbid", imdb)
	case q.Year > 0:
		values.Set("search", text+" "+strconv.Itoa(q.Year))
	default:
		values.Set("search", text)
	}
	return values, nil
}

// potatoRecentQuery is the verified recent form shared by the RSS pass and
// Test: search=-.
func potatoRecentQuery() url.Values {
	values := url.Values{}
	values.Set("search", "-")
	return values
}

// potatoEndpoint is the endpoint of one configured TorrentPotato source: the
// configured base URL itself, with any configured non-default path before
// it. The shared "/api" default of the feed kinds is not a TorrentPotato
// path, and no paging parameter is ever sent.
func potatoEndpoint(base *url.URL, apiPath string, query url.Values) *url.URL {
	out := *base
	out.Path = strings.TrimRight(base.Path, "/") + potatoPathPrefix(apiPath)
	out.RawQuery = query.Encode()
	out.Fragment = ""
	return &out
}

// potatoPathPrefix is the configured non-default path before the endpoint,
// shared by the search endpoint. The shared "/api" default is not a
// TorrentPotato path.
func potatoPathPrefix(apiPath string) string {
	prefix := ""
	if p := strings.TrimSpace(apiPath); p != "" && p != "/" && p != "/api" {
		prefix = normalizePath(p)
	}
	return prefix
}

// parsePotatoBody admits one provider answer. A missing results array is a
// typed body refusal, never an empty success; a known-empty array is a
// complete empty answer. An empty body, HTML, an array body and truncated
// JSON are typed refusals before any row is read. A non-integral wire size
// fails the signed64 decode here as the same typed body refusal.
func parsePotatoBody(body string) ([]potatoRow, error) {
	if len(body) > maxTorrentPotatoBodyBytes {
		return nil, ErrProviderBody
	}
	trimmed := strings.TrimSpace(body)
	if trimmed == "" || strings.HasPrefix(trimmed, "<") || !strings.HasPrefix(trimmed, "{") {
		return nil, ErrProviderBody
	}
	var env potatoBody
	if err := json.Unmarshal([]byte(trimmed), &env); err != nil {
		return nil, ErrProviderBody
	}
	if env.Results == nil {
		return nil, ErrProviderBody
	}
	return *env.Results, nil
}

// potatoGUID derives the retained identity the admitted consumer derives:
// the magnet hash for a magnet download with a btih hash, otherwise the
// hash of the whole locator (a magnet without btih takes this branch too,
// so a verbatim locator carrying credential-shaped parameters never
// becomes a retained key).
func potatoGUID(locator string) string {
	if strings.HasPrefix(strings.ToLower(locator), "magnet:") {
		if hash := magnetHash(locator); hash != "" {
			return torrentpotatoSource + ":" + hash
		}
	}
	return torrentpotatoSource + ":" + sha256Hex([]byte(locator))
}

// magnetHash reads the btih hash of one magnet locator, or "" when the
// locator carries no xt=urn:btih: parameter.
func magnetHash(locator string) string {
	parsed, err := url.Parse(locator)
	if err != nil {
		return ""
	}
	for _, xt := range parsed.Query()["xt"] {
		if strings.HasPrefix(strings.ToLower(xt), "urn:btih:") {
			return strings.TrimSpace(xt[len("urn:btih:"):])
		}
	}
	return ""
}

// admitPotatoItems turns one admitted page into feed items in wire order. A
// row without a name or a download URL, or with a missing, null, negative or
// overflowing size, is skipped with its reason; the converted byte count is
// never a fabricated zero. A -1 count is the admitted unknown marker, and
// peers are summed only when both counts are known.
func admitPotatoItems(rows []potatoRow, profile TorrentPotatoProfile, channel string) ([]feedItem, []string) {
	var items []feedItem
	var skipped []string
	for _, row := range rows {
		title := strings.TrimSpace(row.ReleaseName)
		locator := ""
		if row.DownloadURL != nil {
			locator = strings.TrimSpace(*row.DownloadURL)
		}
		var size int64
		var sizeErr error
		if row.Size != nil {
			size, sizeErr = torrentPotatoBytes(*row.Size, profile)
		}
		switch {
		case title == "" || locator == "":
			skipped = append(skipped, "item_incomplete")
			continue
		case len(title) > maxItemTitleBytes:
			skipped = append(skipped, "item_title_too_long")
			continue
		case row.Size == nil || sizeErr != nil:
			skipped = append(skipped, "item_malformed")
			continue
		}
		item := feedItem{
			Title:    title,
			Link:     locator,
			GUID:     potatoGUID(locator),
			Size:     size,
			Protocol: "torrent",
			Channel:  channel,
		}
		if row.PublishDate != nil {
			if at := filelistPublished(*row.PublishDate); at > 0 {
				item.PubDate = time.Unix(at, 0).UTC().Format(time.RFC1123Z)
			}
		}
		seedersKnown := row.Seeders != nil && *row.Seeders >= 0
		leechersKnown := row.Leechers != nil && *row.Leechers >= 0
		if seedersKnown {
			item.Seeders, item.SeedersKnown = *row.Seeders, true
		}
		if seedersKnown && leechersKnown && *row.Seeders <= math.MaxInt64-*row.Leechers {
			item.Peers, item.PeersKnown = *row.Seeders+*row.Leechers, true
		}
		items = append(items, item)
	}
	return items, skipped
}

// torrentPotatoCapabilities is the admitted TorrentPotato knowledge a
// successful Test records, bound to the configured profile. There is no caps
// exchange, so nothing here is read from a provider caps document and no
// paging is inherited. The production surface is the movie search; the
// series and special modes stay explicitly unsupported.
func torrentPotatoCapabilities(profile TorrentPotatoProfile) Capabilities {
	return Capabilities{
		Protocol: torrentpotatoProtocol, Representation: torrentpotatoRepresentation,
		SizeUnit: profile.SizeUnit, SourceContractDigest: profile.SourceContractDigest,
		SearchModes: []Mode{
			{Mode: "movie", State: "supported", Params: []string{"search", "imdbid"}},
			{Mode: "series", State: "unsupported"},
			{Mode: "special", State: "unsupported"},
		},
	}
}

// potatoLoad reads one configured source row.
func (s *Source) potatoLoad(ctx context.Context, id SourceID) (storedb.IndexerConfig, error) {
	var row storedb.IndexerConfig
	if err := s.db.Read(ctx, func(tx *sql.Tx) error {
		loaded, err := storedb.New(tx).GetIndexer(ctx, int64(id))
		row = loaded
		return err
	}); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return storedb.IndexerConfig{}, ErrSourceNotFound
		}
		return storedb.IndexerConfig{}, err
	}
	return row, nil
}

// potatoUsable applies the same enabled-and-tested gate the feed reads apply.
func (s *Source) potatoUsable(ctx context.Context, row storedb.IndexerConfig) error {
	if row.Kind != torrentpotatoKind {
		return ErrCapabilityUnsupported
	}
	if row.Enabled == 0 {
		return ErrSourceDisabled
	}
	var status storedb.IndexerStatus
	if err := s.db.Read(ctx, func(tx *sql.Tx) error {
		loaded, err := storedb.New(tx).GetIndexerStatus(ctx, row.ID)
		status = loaded
		return err
	}); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrSourceDisabled
		}
		return err
	}
	if !usable(row, status) {
		if status.State == "failed" {
			return ErrSourceUnhealthy
		}
		return ErrSourceDisabled
	}
	return nil
}

// potatoCredential reads the sealed pair through the shared pair reader and
// names a corrupt stored secret as the TorrentPotato auth refusal, never the
// FileList one the shared reader returns.
// UNVERIFIED placement: define-01 verifies the configured URL query carries
// passkey/user, but credentials never travel in a URL here: the pair travels
// only as a Basic Authorization value to the exact approved origin (the
// FileList/HDBits/PTP security ruling analog) and never in the URL, a log or
// a retained row. The URL-query placement is deferred to an owner capture;
// Basic stands until then.
func (s *Source) potatoCredential(ctx context.Context, row storedb.IndexerConfig) (*outbound.Credential, error) {
	credential, err := s.filelistCredential(ctx, row)
	if errors.Is(err, ErrFileListAuth) {
		return nil, ErrTorrentPotatoAuth
	}
	return credential, err
}

// potatoExchangeError classifies one outbound failure of a TorrentPotato
// send. A 401 or a 429 from the wire names auth or quota; anything else
// stays the plain test failure the feed arm reports.
func potatoExchangeError(err error) error {
	var refusal *outbound.Error
	if errors.As(err, &refusal) {
		switch refusal.Params["status"] {
		case "401":
			return ErrTorrentPotatoAuth
		case "429":
			return ErrTorrentPotatoQuota
		}
		if refusal.Reason == outbound.ReasonBudgetExhausted && refusal.Params["retry_after"] != "" {
			return ErrTorrentPotatoQuota
		}
	}
	return fmt.Errorf("%w: %v", ErrTestFailed, err)
}

// potatoProfileOfTx reads the profile a Save recorded in the capability
// payload and refuses when it is absent, stale against the row's current
// configuration revision, or no longer a digest-bound admitted pairing. The
// payload is the one per-source JSON the schema already carries (no column
// exists for the profile); a stale payload after any config edit is a
// digest/config race and refuses the send.
func potatoProfileOfTx(ctx context.Context, tx *sql.Tx, row storedb.IndexerConfig) (TorrentPotatoProfile, error) {
	capability, err := storedb.New(tx).GetIndexerCapability(ctx, row.ID)
	if err != nil {
		return TorrentPotatoProfile{}, ErrTorrentPotatoProfileUnknown
	}
	if capability.Representation != torrentpotatoRepresentation || capability.ConfigRevision != row.ConfigRevision {
		return TorrentPotatoProfile{}, ErrTorrentPotatoProfileUnknown
	}
	var caps Capabilities
	if err := json.Unmarshal([]byte(capability.Payload), &caps); err != nil {
		return TorrentPotatoProfile{}, ErrTorrentPotatoProfileUnknown
	}
	profile, err := ValidateTorrentPotatoProfile(caps.SizeUnit, caps.SourceContractDigest)
	if err != nil || caps.Representation != torrentpotatoRepresentation {
		return TorrentPotatoProfile{}, ErrTorrentPotatoProfileUnknown
	}
	return profile, nil
}

// potatoProfileOf is potatoProfileOfTx over a read transaction.
func (s *Source) potatoProfileOf(ctx context.Context, row storedb.IndexerConfig) (TorrentPotatoProfile, error) {
	var profile TorrentPotatoProfile
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		profile, err = potatoProfileOfTx(ctx, tx, row)
		return err
	})
	if err != nil {
		if errors.Is(err, ErrTorrentPotatoProfileUnknown) {
			return TorrentPotatoProfile{}, err
		}
		return TorrentPotatoProfile{}, ErrTorrentPotatoProfileUnknown
	}
	return profile, nil
}

// potatoGuard is the before-send recheck of the digest-bound profile: the
// payload still on the row must name the planned digest at the planned
// configuration revision, or the stale send refuses and nothing is sent.
func (s *Source) potatoGuard(ctx context.Context, row storedb.IndexerConfig, profile TorrentPotatoProfile) error {
	current, err := s.potatoProfileOf(ctx, row)
	if err != nil {
		return &outbound.Error{Reason: outbound.ReasonPolicyConflict, Params: map[string]string{"policy": "source", "detail": "profile_changed"}}
	}
	if current != profile {
		return &outbound.Error{Reason: outbound.ReasonPolicyConflict, Params: map[string]string{"policy": "source", "detail": "profile_changed"}}
	}
	return nil
}

// potatoStoreProfileTx records one validated profile in the capability
// payload inside the caller's save transaction, stamped with the row's
// current configuration revision. It returns the new capability revision.
func (s *Source) potatoStoreProfileTx(ctx context.Context, tx *sql.Tx, row storedb.IndexerConfig, profile TorrentPotatoProfile) (int64, error) {
	caps := torrentPotatoCapabilities(profile)
	payload, err := marshalCapabilityPayload(&caps)
	if err != nil {
		return 0, err
	}
	revision := row.CapabilityRevision + 1
	if err := storedb.New(tx).UpsertIndexerCapability(ctx, storedb.UpsertIndexerCapabilityParams{
		SourceID: row.ID, Revision: revision, ConfigRevision: row.ConfigRevision,
		Protocol: caps.Protocol, Representation: caps.Representation,
		PageLimit: sql.NullInt64{}, Payload: payload, TestedAt: 0,
	}); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE indexer_config SET capability_revision = ? WHERE id = ? AND config_revision = ?`,
		revision, row.ID, row.ConfigRevision); err != nil {
		return 0, err
	}
	return revision, nil
}

// TorrentPotatoTest runs one minimal finite exchange (the verified recent
// form) and records exactly the admitted TorrentPotato knowledge. It is the
// TorrentPotato arm of Test: the feed kinds keep their caps exchange, and no
// caps document is fabricated.
func (s *Source) TorrentPotatoTest(ctx context.Context, id SourceID) (Capabilities, Status, error) {
	row, err := s.potatoLoad(ctx, id)
	if err != nil {
		return Capabilities{}, Status{}, err
	}
	if row.Kind != torrentpotatoKind {
		return Capabilities{}, Status{}, ErrCapabilityUnsupported
	}
	caps, err := s.potatoTest(ctx, row)
	if err != nil {
		status, _ := s.recordTest(ctx, row, nil, err)
		return Capabilities{}, status, err
	}
	status, err := s.recordTest(ctx, row, &caps, nil)
	if err != nil {
		return Capabilities{}, status, err
	}
	return caps, status, nil
}

func (s *Source) potatoTest(ctx context.Context, row storedb.IndexerConfig) (Capabilities, error) {
	profile, err := s.potatoProfileOf(ctx, row)
	if err != nil {
		return Capabilities{}, err
	}
	credential, err := s.potatoCredential(ctx, row)
	if err != nil {
		if errors.Is(err, ErrTorrentPotatoAuth) {
			return Capabilities{}, err
		}
		return Capabilities{}, fmt.Errorf("%w: %v", ErrTestFailed, err)
	}
	origin, _, base, err := originOf(row)
	if err != nil {
		return Capabilities{}, fmt.Errorf("%w: %v", ErrTestFailed, err)
	}
	secretID, secretVersion := s.secretVersion(ctx, row.Key)
	op := outbound.Op{
		Name: "indexer.torrentpotato.test", Target: &outbound.Target{ID: row.Key, Origin: origin, Private: privateHost(origin.Host), Credential: credential},
		Method: "GET", URL: potatoEndpoint(base, row.ApiPath, potatoRecentQuery()), Safe: true,
		Representation: torrentpotatoRepresentation, ConfigRevision: row.ConfigRevision,
		Budget: outbound.Budget{Indexer: row.Key, Policy: policyOf(row)},
		BeforeSend: func(ctx context.Context) error {
			if err := s.potatoGuard(ctx, row, profile); err != nil {
				return err
			}
			return s.recheckTest(ctx, row, secretID, secretVersion)
		},
	}
	response, err := s.client.Do(ctx, op, nil)
	if err != nil {
		return Capabilities{}, potatoExchangeError(err)
	}
	if _, err := parsePotatoBody(response.Body); err != nil {
		return Capabilities{}, err
	}
	return torrentPotatoCapabilities(profile), nil
}

// TorrentPotatoQuery runs one finite TorrentPotato search under the same
// durable ledger as the feed reads. One response is the whole query: there
// is no paging to follow and no second page to fetch.
func (s *Source) TorrentPotatoQuery(ctx context.Context, id SourceID, q TorrentPotatoFilter) (RSSResult, error) {
	row, err := s.potatoLoad(ctx, id)
	if err != nil {
		return RSSResult{}, err
	}
	if err := s.potatoUsable(ctx, row); err != nil {
		return RSSResult{}, err
	}
	profile, err := s.potatoProfileOf(ctx, row)
	if err != nil {
		return RSSResult{}, err
	}
	query, err := potatoQuery(q)
	if err != nil {
		return RSSResult{}, err
	}
	return s.potatoRun(ctx, row, profile, query, "interactive", potatoQueryLabel(q), nil, true)
}

// TorrentPotatoRSS runs one bounded recent pass: the verified search=- form.
func (s *Source) TorrentPotatoRSS(ctx context.Context, id SourceID, storedMinutes int, park func(context.Context, func(context.Context) error) error) (RSSResult, error) {
	if _, enabled := RSSMinutes(storedMinutes); !enabled {
		return RSSResult{}, ErrSourceDisabled
	}
	row, err := s.potatoLoad(ctx, id)
	if err != nil {
		return RSSResult{}, err
	}
	if err := s.potatoUsable(ctx, row); err != nil {
		return RSSResult{}, err
	}
	profile, err := s.potatoProfileOf(ctx, row)
	if err != nil {
		return RSSResult{}, err
	}
	return s.potatoRun(ctx, row, profile, potatoRecentQuery(), "rss", "rss", park, false)
}

func potatoQueryLabel(q TorrentPotatoFilter) string {
	switch {
	case strings.TrimSpace(q.Text) != "":
		return q.Text
	case strings.TrimSpace(q.IMDb) != "":
		return "torrentpotato:imdb"
	default:
		return "torrentpotato:filter"
	}
}

func (s *Source) potatoRun(ctx context.Context, row storedb.IndexerConfig, profile TorrentPotatoProfile, query url.Values, mode, label string, park func(context.Context, func(context.Context) error) error, interactive bool) (RSSResult, error) {
	credential, err := s.potatoCredential(ctx, row)
	if err != nil {
		return RSSResult{}, err
	}
	origin, _, base, err := originOf(row)
	if err != nil {
		return RSSResult{}, err
	}
	endpoint := potatoEndpoint(base, row.ApiPath, query)
	searchID, queryID, err := s.openSearch(ctx, row, mode, label)
	if err != nil {
		return RSSResult{}, err
	}
	secretID, secretVersion := s.secretVersion(ctx, row.Key)
	ledger := &ledger{source: s, searchID: searchID, queryID: queryID, sourceID: SourceID(row.ID),
		key: row.Key, configRevision: row.ConfigRevision, secretID: secretID, secretVersion: secretVersion,
		guard: func(ctx context.Context) error { return s.potatoGuard(ctx, row, profile) }}
	opName := "indexer.torrentpotato.query"
	if mode == "rss" {
		opName = "indexer.torrentpotato.rss"
	}
	op := outbound.Op{
		Name: opName, Target: &outbound.Target{ID: row.Key, Origin: origin, Private: privateHost(origin.Host), Credential: credential},
		Method: "GET", URL: endpoint, Safe: true,
		Representation: torrentpotatoRepresentation, ConfigRevision: row.ConfigRevision,
		Budget:     outbound.Budget{Indexer: row.Key, Policy: policyOf(row)},
		BeforeSend: ledger.beforeSend,
	}
	response, err := s.client.Do(ctx, op, park)
	if finishErr := ledger.finish(ctx, response, err); finishErr != nil && err == nil {
		err = finishErr
	}
	if err != nil {
		refusal := potatoExchangeError(err)
		if errors.Is(refusal, ErrTorrentPotatoAuth) || errors.Is(refusal, ErrTorrentPotatoQuota) {
			s.RecordFailure(ctx, SourceID(row.ID), reasonWord(refusal))
		}
		_ = s.closeRSSSearch(ctx, searchID, queryID, "unavailable", reasonWord(refusal), 0)
		return RSSResult{SearchID: searchID, State: "unavailable"}, refusal
	}
	rows, err := parsePotatoBody(response.Body)
	if err != nil {
		s.RecordFailure(ctx, SourceID(row.ID), reasonWord(err))
		_ = s.closeRSSSearch(ctx, searchID, queryID, "unavailable", reasonWord(err), 0)
		return RSSResult{SearchID: searchID, State: "unavailable"}, err
	}
	items, skipped := admitPotatoItems(rows, profile, row.Name)
	releases, err := s.persistReleases(ctx, row, searchID, queryID, items, interactive)
	if err != nil {
		s.RecordFailure(ctx, SourceID(row.ID), "release_persist_failed")
		_ = s.closeRSSSearch(ctx, searchID, queryID, "unavailable", "release_persist_failed", 0)
		return RSSResult{SearchID: searchID, State: "unavailable"}, err
	}
	if err := s.closeRSSSearch(ctx, searchID, queryID, "complete", skipReason(skipped), len(releases)); err != nil {
		return RSSResult{SearchID: searchID, State: "complete", Releases: releases}, err
	}
	return RSSResult{SearchID: searchID, State: "complete", Releases: releases}, nil
}
