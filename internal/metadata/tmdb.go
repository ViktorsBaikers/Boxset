// Package metadata owns provider movie facts and the encrypted TMDB credential
// that licenses them. A provider fact never replaces a canonical title, a
// membership, monitoring, media or history; a refresh writes those scalar facts
// beside them. The credential lives in the secret table as one AES-GCM record
// under the installation key, and no API response or log line ever carries it.
package metadata

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/store"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// PurposeTMDB is the secret purpose of the stored TMDB v3 key.
const PurposeTMDB = "metadata.tmdb"

// DefaultBaseURL is the TMDB v3 API root. Tests replace it with a recorded
// fixture or a loopback service; production always uses this origin.
const DefaultBaseURL = "https://api.themoviedb.org/3"

// DefaultImageBaseURL is the TMDB image root. Only the two admitted pre-sized
// tiers are ever appended to it; the original size is not a valid request.
const DefaultImageBaseURL = "https://image.tmdb.org/t/p/"

// Transport is the one shared outbound path a provider call takes: the Boxset
// user agent, host rate budget, redirect validation and Retry-After handling.
// *outbound.Client is the production implementation.
type Transport interface {
	Do(ctx context.Context, op outbound.Op, park func(context.Context, func(context.Context) error) error) (outbound.Response, error)
}

var (
	// ErrKeyMissing: no stored key and no environment key, so the add flow is
	// closed until the owner supplies one.
	ErrKeyMissing = errors.New("metadata: key_missing")
	// ErrKeyInvalid: the provider refused this key; nothing was stored.
	ErrKeyInvalid = errors.New("metadata: key_invalid")
	// ErrKeyUnreadable: a stored key exists but cannot open under its recorded
	// key and context. The environment key is never used instead.
	ErrKeyUnreadable = errors.New("metadata: key_unreadable")
	// ErrProvider: the provider did not answer with a usable result.
	ErrProvider = errors.New("metadata: provider_error")
	// ErrNotFound: the provider has no such movie.
	ErrNotFound = errors.New("metadata: movie_not_found")
)

var keyFormat = regexp.MustCompile(`^[0-9A-Za-z]{8,64}$`)

// Config is one client's construction inputs. EnvKey is the development key
// read once from BOXSET_TMDB_API_KEY; BaseURL and Transport are replaced in
// tests. Authorize runs the composition's use-time authority check inside the
// credential write transaction.
type Config struct {
	EnvKey       string
	BaseURL      string
	ImageBaseURL string
	Transport    Transport
	Now          func() time.Time
	Authorize    func(ctx context.Context, tx *sql.Tx) error
	// TVDBProjectKey is the release channel's linked project key, set only by
	// the command's seriesProjectConfig loader. TVDBChannel names which input
	// selected it. Neither is ever serialized or logged.
	TVDBProjectKey string
	TVDBChannel    string
}

// Client reads provider movie facts and stores the provider credential. It is
// constructed once per installation; it starts no goroutine and performs no I/O
// until a method that needs the provider runs.
type Client struct {
	db          *store.DB
	transport   Transport
	secrets     *secret.Store
	target      *outbound.Target
	baseURL     string
	imageBase   string
	imageTarget *outbound.Target
	envKey      string
	now         func() time.Time
	authorize   func(ctx context.Context, tx *sql.Tx) error
	tvdbKey     string
	tvdbChannel string
}

// NewClient returns the installation's one metadata client. A nil transport
// refuses every provider call instead of opening a second, unbudgeted path.
func NewClient(db *store.DB, transport Transport, secrets *secret.Store, cfg Config) *Client {
	base := strings.TrimSuffix(cfg.BaseURL, "/")
	if base == "" {
		base = DefaultBaseURL
	}
	imageBase := strings.TrimSuffix(cfg.ImageBaseURL, "/") + "/"
	if cfg.ImageBaseURL == "" {
		imageBase = DefaultImageBaseURL
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &Client{
		db: db, transport: transport, secrets: secrets, target: providerTarget(base),
		baseURL: base, imageBase: imageBase, imageTarget: providerTarget(imageBase),
		envKey: cfg.EnvKey, now: now, authorize: cfg.Authorize,
		tvdbKey: cfg.TVDBProjectKey, tvdbChannel: cfg.TVDBChannel,
	}
}

// providerTarget is the one origin provider calls may reach. A loopback or
// private test base is admitted only for that exact origin.
func providerTarget(base string) *outbound.Target {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" {
		return &outbound.Target{ID: "metadata.tmdb", Origin: outbound.Origin{Scheme: "https", Host: "api.themoviedb.org", Port: 443}}
	}
	scheme := strings.ToLower(u.Scheme)
	port := 443
	if scheme != "https" {
		port = 80
	}
	if written, err := strconv.Atoi(u.Port()); err == nil {
		port = written
	}
	host := strings.ToLower(u.Hostname())
	ip := net.ParseIP(host)
	return &outbound.Target{
		ID:      "metadata.tmdb",
		Origin:  outbound.Origin{Scheme: scheme, Host: host, Port: port},
		Private: host == "localhost" || (ip != nil && (ip.IsLoopback() || ip.IsPrivate())),
	}
}

// KeyStatus is what Settings › Metadata reports: whether a usable key is
// configured, where it came from and its masked form. The key itself is never
// part of this value. Unreadable marks a stored record that cannot be opened;
// the add flow is closed and the owner must re-enter it.
type KeyStatus struct {
	Configured bool   `json:"configured"`
	Masked     string `json:"masked,omitempty"`
	Source     string `json:"source,omitempty"`
	Unreadable bool   `json:"unreadable,omitempty"`
}

// Status reports the configured key without opening it if that is impossible.
// An unreadable stored record is reported as configured and unreadable, never
// as missing and never satisfied by the environment key.
func (c *Client) Status(ctx context.Context) (KeyStatus, error) {
	row, ok, err := c.current(ctx)
	if err != nil {
		return KeyStatus{}, err
	}
	if ok {
		key, err := c.openRow(row)
		if err != nil {
			return KeyStatus{Configured: true, Source: "stored", Unreadable: true}, nil
		}
		return KeyStatus{Configured: true, Masked: Mask(key), Source: "stored"}, nil
	}
	if c.envKey != "" {
		return KeyStatus{Configured: true, Masked: Mask(c.envKey), Source: "env"}, nil
	}
	return KeyStatus{}, nil
}

// Mask is the only representation of a key any response carries: a recognizable
// last four characters and no prefix.
func Mask(key string) string {
	if len(key) <= 4 {
		return "••••"
	}
	return "••••" + key[len(key)-4:]
}

// SaveKey validates the key against the provider, then stores it encrypted in
// one writer transaction. A provider refusal or an unreadable provider answer
// stores nothing.
func (c *Client) SaveKey(ctx context.Context, key string) (KeyStatus, error) {
	if !keyFormat.MatchString(key) {
		return KeyStatus{}, ErrKeyInvalid
	}
	if err := c.validate(ctx, key); err != nil {
		return KeyStatus{}, err
	}
	var status KeyStatus
	err := c.db.Write(ctx, func(tx *sql.Tx) error {
		if c.authorize != nil {
			if err := c.authorize(ctx, tx); err != nil {
				return err
			}
		}
		q := storedb.New(tx)
		var id, version int64
		var haveID, haveVersion int64
		err := tx.QueryRowContext(ctx, `SELECT id, version FROM secret
			WHERE purpose = ? AND is_current = 1`, PurposeTMDB).Scan(&haveID, &haveVersion)
		switch {
		case err == nil:
			id, version = haveID, haveVersion+1
			if err := q.RetireSecretVersion(ctx, storedb.RetireSecretVersionParams{ID: haveID, Version: haveVersion}); err != nil {
				return err
			}
		case errors.Is(err, sql.ErrNoRows):
			version = 1
			id, err = secret.NextID(ctx, tx)
			if err != nil {
				return err
			}
		default:
			return err
		}
		keyID, haveCurrent, err := currentKeyID(ctx, tx)
		if err != nil {
			return err
		}
		if !haveCurrent {
			minted, _, err := c.secrets.MintKey()
			if err != nil {
				return err
			}
			keyID = minted
			if err := q.SetInstallationKey(ctx, keyID); err != nil {
				return err
			}
		}
		keyBytes, err := c.secrets.ReadKey(keyID)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrKeyUnreadable, err)
		}
		nonce, ciphertext, err := secret.Seal(keyBytes, id, version, PurposeTMDB, []byte(key))
		if err != nil {
			return err
		}
		if err := q.InsertSecretVersion(ctx, storedb.InsertSecretVersionParams{
			ID: id, Version: version, Purpose: PurposeTMDB, KeyID: keyID,
			Nonce: nonce, Ciphertext: ciphertext, IsCurrent: 1, UpdatedAt: c.now().Unix(),
		}); err != nil {
			return err
		}
		status = KeyStatus{Configured: true, Masked: Mask(key), Source: "stored"}
		return nil
	})
	return status, err
}

// ReadKey returns the usable key: the stored one wins; the environment key is
// the fallback only when no stored record exists. A configured record that does
// not open is refused, never replaced by the environment.
func (c *Client) ReadKey(ctx context.Context) (string, error) {
	row, ok, err := c.current(ctx)
	if err != nil {
		return "", err
	}
	if ok {
		key, err := c.openRow(row)
		if err != nil {
			return "", err
		}
		return key, nil
	}
	if c.envKey != "" {
		return c.envKey, nil
	}
	return "", ErrKeyMissing
}

type secretRow struct {
	id, version int64
	keyID       string
	nonce, ct   []byte
}

func (c *Client) current(ctx context.Context) (secretRow, bool, error) {
	var row secretRow
	err := c.db.Read(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT id, version, key_id, nonce, ciphertext
			FROM secret WHERE purpose = ? AND is_current = 1`, PurposeTMDB).
			Scan(&row.id, &row.version, &row.keyID, &row.nonce, &row.ct)
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return secretRow{}, false, nil
	}
	return row, err == nil, err
}

func (c *Client) openRow(row secretRow) (string, error) {
	keyBytes, err := c.secrets.ReadKey(row.keyID)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrKeyUnreadable, err)
	}
	plain, err := secret.Open(keyBytes, row.id, row.version, PurposeTMDB, row.nonce, row.ct)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrKeyUnreadable, err)
	}
	return string(plain), nil
}

func currentKeyID(ctx context.Context, tx *sql.Tx) (string, bool, error) {
	var id string
	err := tx.QueryRowContext(ctx, `SELECT key_id FROM installation_key WHERE id = 1`).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return id, err == nil, err
}

// get decodes one bounded provider response through the shared outbound client.
// The key travels as that client's scoped query credential; a refusal is mapped
// to this package's error vocabulary and the key never reaches an error string.
func (c *Client) get(ctx context.Context, key, path string, query url.Values, out any) error {
	if c.transport == nil {
		return fmt.Errorf("%w: no outbound transport", ErrProvider)
	}
	u, err := url.Parse(c.baseURL + path)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrProvider, err)
	}
	q := u.Query()
	for k, vs := range query {
		for _, v := range vs {
			q.Add(k, v)
		}
	}
	u.RawQuery = q.Encode()
	target := *c.target
	target.Credential = &outbound.Credential{
		Query: "api_key",
		Value: func(context.Context) ([]byte, error) { return []byte(key), nil },
	}
	resp, err := c.transport.Do(ctx, outbound.Op{
		Name: "metadata.tmdb", Target: &target, Method: http.MethodGet, URL: u, Safe: true,
	}, nil)
	if err != nil {
		return providerError(err)
	}
	switch {
	case resp.Status == http.StatusUnauthorized, resp.Status == http.StatusForbidden:
		return ErrKeyInvalid
	case resp.Status == http.StatusNotFound:
		return ErrNotFound
	case resp.Status < 200 || resp.Status > 299:
		return fmt.Errorf("%w: status %d", ErrProvider, resp.Status)
	}
	if err := json.Unmarshal([]byte(resp.Body), out); err != nil {
		return fmt.Errorf("%w: %v", ErrProvider, err)
	}
	return nil
}

// providerError maps one outbound refusal to this package's vocabulary. It
// never renders the transport's message: only the stable reason token travels.
func providerError(err error) error {
	var refusal *outbound.Error
	if !errors.As(err, &refusal) {
		return fmt.Errorf("%w: exchange failed", ErrProvider)
	}
	switch refusal.Reason {
	case outbound.ReasonAuthFailed:
		return ErrKeyInvalid
	case outbound.ReasonRejected:
		if refusal.Params["status"] == "404" {
			return ErrNotFound
		}
	}
	return fmt.Errorf("%w: %s", ErrProvider, refusal.Reason)
}

func (c *Client) validate(ctx context.Context, key string) error {
	var out struct {
		Images struct {
			BaseURL string `json:"base_url"`
		} `json:"images"`
	}
	if err := c.get(ctx, key, "/configuration", nil, &out); err != nil {
		return err
	}
	return nil
}

// SearchResult is one provider search hit.
type SearchResult struct {
	TMDBID     int64  `json:"tmdbId"`
	Title      string `json:"title"`
	Year       *int   `json:"year,omitempty"`
	Overview   string `json:"overview,omitempty"`
	PosterPath string `json:"posterPath,omitempty"`
}

// Search returns bounded provider search hits for query, newest first.
func (c *Client) Search(ctx context.Context, query string) ([]SearchResult, error) {
	key, err := c.ReadKey(ctx)
	if err != nil {
		return nil, err
	}
	var out struct {
		Results []struct {
			ID          int64  `json:"id"`
			Title       string `json:"title"`
			Overview    string `json:"overview"`
			PosterPath  string `json:"poster_path"`
			ReleaseDate string `json:"release_date"`
		} `json:"results"`
	}
	if err := c.get(ctx, key, "/search/movie", url.Values{"query": {query}}, &out); err != nil {
		return nil, err
	}
	results := make([]SearchResult, 0, len(out.Results))
	for _, r := range out.Results {
		if r.ID <= 0 || r.Title == "" {
			continue
		}
		results = append(results, SearchResult{
			TMDBID: r.ID, Title: r.Title, Year: releaseYear(r.ReleaseDate),
			Overview: r.Overview, PosterPath: r.PosterPath,
		})
	}
	return results, nil
}

// PersonRef is one provider person hit. ID is the provider person id, never a
// canonical title identity; equal numeric ids in the two spaces stay distinct.
type PersonRef struct {
	ID       int64    `json:"id"`
	Name     string   `json:"name"`
	KnownFor []string `json:"knownFor,omitempty"`
}

// PersonPage is one bounded provider person page.
type PersonPage struct {
	People       []PersonRef `json:"people"`
	Page         int         `json:"page"`
	TotalResults int64       `json:"totalResults"`
	TotalPages   int         `json:"totalPages"`
}

const maxPersonSearchBytes = 1 << 20

// DecodePersonSearch strictly decodes one bounded TMDB person-search payload.
// A null, missing, non-positive or overflowing id, or a missing name, refuses
// the whole payload: a partial roster is never presented as the page.
func DecodePersonSearch(body []byte) (PersonPage, error) {
	if len(body) == 0 || len(body) > maxPersonSearchBytes {
		return PersonPage{}, fmt.Errorf("%w: person page size", ErrProvider)
	}
	var out struct {
		Page         int   `json:"page"`
		TotalResults int64 `json:"total_results"`
		TotalPages   int   `json:"total_pages"`
		Results      []struct {
			ID       *int64 `json:"id"`
			Name     string `json:"name"`
			KnownFor []struct {
				Title string `json:"title"`
				Name  string `json:"name"`
			} `json:"known_for"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return PersonPage{}, fmt.Errorf("%w: %v", ErrProvider, err)
	}
	if out.Page < 1 || out.TotalResults < 0 || out.TotalPages < 0 {
		return PersonPage{}, fmt.Errorf("%w: person page bounds", ErrProvider)
	}
	page := PersonPage{People: []PersonRef{}, Page: out.Page, TotalResults: out.TotalResults, TotalPages: out.TotalPages}
	for _, r := range out.Results {
		if r.ID == nil || *r.ID <= 0 || strings.TrimSpace(r.Name) == "" {
			return PersonPage{}, fmt.Errorf("%w: person entry", ErrProvider)
		}
		ref := PersonRef{ID: *r.ID, Name: r.Name}
		for _, k := range r.KnownFor {
			title := k.Title
			if title == "" {
				title = k.Name
			}
			if title == "" || len(title) > 200 || len(ref.KnownFor) >= 5 {
				continue
			}
			ref.KnownFor = append(ref.KnownFor, title)
		}
		page.People = append(page.People, ref)
	}
	return page, nil
}

// PersonSearch returns one bounded page of provider people for query through
// the existing configured TMDB client: GET /search/person with
// include_adult=false, the caller's language and the provider page number.
// The key travels only as the shared client's scoped credential.
func (c *Client) PersonSearch(ctx context.Context, query, language string, page int) (PersonPage, error) {
	query = strings.TrimSpace(query)
	if query == "" || len(query) > 128 || page < 1 || page > 500 {
		return PersonPage{}, fmt.Errorf("%w: person search input", ErrProvider)
	}
	if language == "" {
		language = "en-US"
	}
	key, err := c.ReadKey(ctx)
	if err != nil {
		return PersonPage{}, err
	}
	var raw json.RawMessage
	if err := c.get(ctx, key, "/search/person", url.Values{
		"query": {query}, "include_adult": {"false"}, "language": {language}, "page": {strconv.Itoa(page)},
	}, &raw); err != nil {
		return PersonPage{}, err
	}
	decoded, err := DecodePersonSearch(raw)
	if err != nil {
		return PersonPage{}, err
	}
	if decoded.Page != page {
		return PersonPage{}, fmt.Errorf("%w: person page mismatch", ErrProvider)
	}
	return decoded, nil
}

// GetMovie reads one movie's facts.
func (c *Client) GetMovie(ctx context.Context, id int64) (MovieFacts, error) {
	key, err := c.ReadKey(ctx)
	if err != nil {
		return MovieFacts{}, err
	}
	var out struct {
		ID           int64  `json:"id"`
		Title        string `json:"title"`
		Overview     string `json:"overview"`
		PosterPath   string `json:"poster_path"`
		BackdropPath string `json:"backdrop_path"`
		ReleaseDate  string `json:"release_date"`
		Runtime      int    `json:"runtime"`
	}
	if err := c.get(ctx, key, "/movie/"+strconv.FormatInt(id, 10), nil, &out); err != nil {
		return MovieFacts{}, err
	}
	if out.ID <= 0 || out.Title == "" {
		return MovieFacts{}, fmt.Errorf("%w: empty movie", ErrProvider)
	}
	return MovieFacts{
		TMDBID: out.ID, Title: out.Title, Year: releaseYear(out.ReleaseDate),
		Overview: out.Overview, PosterPath: out.PosterPath, BackdropPath: out.BackdropPath, RuntimeMinutes: out.Runtime,
	}, nil
}

func releaseYear(date string) *int {
	if len(date) < 4 {
		return nil
	}
	y, err := strconv.Atoi(date[:4])
	if err != nil || y < 1800 {
		return nil
	}
	return &y
}

// ErrArtworkSize: the requested tier is not one of the two admitted pre-sized
// widths. The original size is never a request this owner can make.
var ErrArtworkSize = errors.New("metadata: artwork_size_invalid")

// Artwork reads one provider pre-sized JPEG. The provider path must be a
// relative image path; the tier segment is built here, so a caller cannot
// substitute "original" or another width.
func (c *Client) Artwork(ctx context.Context, posterPath string, size int) ([]byte, error) {
	if size != 342 && size != 500 {
		return nil, ErrArtworkSize
	}
	return c.fetchArtwork(ctx, posterPath, size)
}

// ArtworkBackdrop reads the one admitted backdrop tier (w1280). Poster tiers
// stay with Artwork; the original size is never requested.
func (c *Client) ArtworkBackdrop(ctx context.Context, backdropPath string) ([]byte, error) {
	return c.fetchArtwork(ctx, backdropPath, 1280)
}

func (c *Client) fetchArtwork(ctx context.Context, artworkPath string, size int) ([]byte, error) {
	if !validPosterPath(artworkPath) {
		return nil, fmt.Errorf("%w: poster path", ErrProvider)
	}
	if c.transport == nil {
		return nil, fmt.Errorf("%w: no outbound transport", ErrProvider)
	}
	u, err := url.Parse(c.imageBase + "w" + strconv.Itoa(size) + artworkPath)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProvider, err)
	}
	target := *c.imageTarget
	resp, err := c.transport.Do(ctx, outbound.Op{
		Name: "metadata.image", Target: &target, Method: http.MethodGet, URL: u, Safe: true,
	}, nil)
	if err != nil {
		return nil, providerError(err)
	}
	switch {
	case resp.Status == http.StatusNotFound:
		return nil, ErrNotFound
	case resp.Status < 200 || resp.Status > 299:
		return nil, fmt.Errorf("%w: image status %d", ErrProvider, resp.Status)
	}
	return []byte(resp.Body), nil
}

// validPosterPath admits only one clean provider filename segment. A scheme,
// authority, query, fragment, traversal, percent-encoded escape or an
// already-sized path is refused; the tier is built by Artwork, never supplied
// by the stored path.
func validPosterPath(posterPath string) bool {
	if posterPath == "" || posterPath[0] != '/' || strings.ContainsAny(posterPath, "?#\\%") {
		return false
	}
	segment := posterPath[1:]
	if segment == "" || strings.ContainsAny(segment, "/\x00") || strings.Contains(segment, "..") {
		return false
	}
	lower := strings.ToLower(segment)
	if lower == "original" {
		return false
	}
	return strings.HasSuffix(lower, ".jpg") || strings.HasSuffix(lower, ".jpeg")
}
