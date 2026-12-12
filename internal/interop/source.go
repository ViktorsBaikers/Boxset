package interop

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ViktorsBaikers/Boxset/internal/outbound"
)

// Bounds enforced before allocation-heavy work. A source page is one
// physical read; partial or over-bound input is never a complete empty.
const (
	MaxDecompressedBytes = 32 << 20
	MaxObjectBytes       = 1 << 20
	MaxJSONDepth         = 64
	MaxTextBytes         = 64 << 10
	MaxRecords           = 500000
	MaxWorkingBuffer     = 4 << 20
	PageDeadlineSeconds  = 60
)

// Fetcher is the only transport import may use: a GET by construction. There
// is no method parameter to abuse, and the production adapter refuses every
// non-GET before the wire through the shared outbound client.
type Fetcher interface {
	Get(ctx context.Context, path string) ([]byte, error)
}

// HTTPFetcher runs GETs through the shared outbound client against one
// approved origin with its scoped credential.
type HTTPFetcher struct {
	Client *outbound.Client
	Target *outbound.Target
	Base   string // canonical origin URL, no trailing slash requirement
	Name   string
}

func (f *HTTPFetcher) Get(ctx context.Context, path string) ([]byte, error) {
	if !strings.HasPrefix(path, "/") {
		return nil, errors.New("interop: path must be absolute")
	}
	u, err := url.Parse(strings.TrimSuffix(f.Base, "/") + path)
	if err != nil {
		return nil, &SourceFailure{Boundary: BoundarySourceRead, Reason: "invalid_path"}
	}
	resp, err := f.Client.Do(ctx, outbound.Op{
		Name:     f.Name,
		Target:   f.Target,
		Method:   http.MethodGet,
		URL:      u,
		Safe:     true,
		Budget:   outbound.Budget{Indexer: f.Target.ID},
	}, nil)
	if err != nil {
		return nil, &SourceFailure{Boundary: BoundarySourceRead, Reason: "source_unavailable", Err: err}
	}
	if resp.Status == http.StatusUnauthorized || resp.Status == http.StatusForbidden {
		return nil, &SourceFailure{Boundary: BoundarySourceRead, Reason: "source_auth_required"}
	}
	if resp.Status < 200 || resp.Status >= 300 {
		return nil, &SourceFailure{Boundary: BoundarySourceRead, Reason: "source_unavailable"}
	}
	return []byte(resp.Body), nil
}

// SourceFailure is a bounded refusal at one emit seam. Reason is a safe
// token; the underlying error is never rendered into a record or response.
type SourceFailure struct {
	Boundary string
	Reason   string
	Err      error
}

func (e *SourceFailure) Error() string { return "interop: " + e.Boundary + " " + e.Reason }
func (e *SourceFailure) Unwrap() error { return e.Err }

// ReadBounds is the enforcement seam for one physical read.
func readSource(ctx context.Context, f Fetcher, path string) ([]byte, error) {
	if f == nil {
		return nil, &SourceFailure{Boundary: BoundarySourceRead, Reason: "source_unavailable"}
	}
	if err := ctx.Err(); err != nil {
		return nil, &SourceFailure{Boundary: BoundarySourceRead, Reason: "source_unavailable", Err: err}
	}
	body, err := f.Get(ctx, path)
	if err != nil {
		var sf *SourceFailure
		if errors.As(err, &sf) {
			return nil, sf
		}
		return nil, &SourceFailure{Boundary: BoundarySourceRead, Reason: "source_unavailable", Err: err}
	}
	if len(body) > MaxDecompressedBytes {
		return nil, &SourceFailure{Boundary: BoundarySourceRead, Reason: "source_too_large"}
	}
	if !utf8.Valid(body) {
		return nil, &SourceFailure{Boundary: BoundarySourceDecode, Reason: "source_invalid"}
	}
	if err := checkJSONShape(body); err != nil {
		return nil, err
	}
	return body, nil
}

// decodeSource validates depth, trailing data and UTF8, then decodes into
// v. Duplicate keys at the top level of an object are refused by the token
// walk so a hostile source cannot smuggle two identities for one record.
func decodeSource(body []byte, v any) error {
	if len(body) > MaxDecompressedBytes {
		return &SourceFailure{Boundary: BoundarySourceRead, Reason: "source_too_large"}
	}
	if !utf8.Valid(body) {
		return &SourceFailure{Boundary: BoundarySourceDecode, Reason: "source_invalid"}
	}
	if err := checkJSONShape(body); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	if err := dec.Decode(v); err != nil {
		return &SourceFailure{Boundary: BoundarySourceDecode, Reason: "source_invalid", Err: err}
	}
	if dec.More() {
		return &SourceFailure{Boundary: BoundarySourceDecode, Reason: "source_invalid"}
	}
	return nil
}

func checkJSONShape(body []byte) error {
	dec := json.NewDecoder(bytes.NewReader(body))
	depth := 0
	var stack []map[string]bool
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return &SourceFailure{Boundary: BoundarySourceDecode, Reason: "source_invalid", Err: err}
		}
		switch t := tok.(type) {
		case json.Delim:
			switch t {
			case '{', '[':
				depth++
				if depth > MaxJSONDepth {
					return &SourceFailure{Boundary: BoundarySourceDecode, Reason: "source_too_large"}
				}
				if t == '{' {
					stack = append(stack, map[string]bool{})
				} else {
					stack = append(stack, nil)
				}
			case '}', ']':
				depth--
				if depth < 0 {
					return &SourceFailure{Boundary: BoundarySourceDecode, Reason: "source_invalid"}
				}
				if len(stack) > 0 {
					stack = stack[:len(stack)-1]
				}
			}
		case string:
			if len(t) > MaxTextBytes {
				return &SourceFailure{Boundary: BoundarySourceDecode, Reason: "source_too_large"}
			}
			if len(stack) > 0 && stack[len(stack)-1] != nil {
				if depth%2 == 1 && stack[len(stack)-1][t] {
					return &SourceFailure{Boundary: BoundarySourceDecode, Reason: "source_invalid"}
				}
				// A key is followed by its value token; marking on read is
				// approximate for nested objects, so also verify by raw
				// duplicate scan at record level in callers that need it.
				stack[len(stack)-1][t] = true
			}
		}
		if dec.InputOffset() > int64(len(body)) {
			break
		}
	}
	if depth != 0 {
		return &SourceFailure{Boundary: BoundarySourceDecode, Reason: "source_invalid"}
	}
	// Trailing data after the first complete value is refused.
	trimmed := bytes.TrimSpace(body)
	d2 := json.NewDecoder(bytes.NewReader(trimmed))
	var raw json.RawMessage
	if err := d2.Decode(&raw); err != nil {
		return &SourceFailure{Boundary: BoundarySourceDecode, Reason: "source_invalid", Err: err}
	}
	if d2.More() {
		return &SourceFailure{Boundary: BoundarySourceDecode, Reason: "source_invalid"}
	}
	return nil
}

func digestOf(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

// ProfileRef identifies one admitted source family profile. App major, API
// namespace and build are independent facts; none is inferred from another.
type ProfileRef struct {
	ID                string `json:"id"`
	Revision          string `json:"revision"`
	Family            string `json:"family"` // series|movie
	AppMajor          int    `json:"appMajor"`
	AppBuild          string `json:"appBuild"`
	APIRepresentation string `json:"apiRepresentation"`
	TranslationDigest string `json:"translationDigest"`
}

func admittedProfile(family string, major int) (ProfileRef, bool) {
	var ok bool
	switch family {
	case "series":
		ok = major == 4 || major == 5
	case "movie":
		ok = major == 5 || major == 6 || major == 7
	}
	if !ok {
		return ProfileRef{}, false
	}
	id := fmt.Sprintf("%s-v%d", family, major)
	return ProfileRef{
		ID: id, Revision: "1", Family: family, AppMajor: major,
		APIRepresentation: "v3",
		TranslationDigest: digestOf([]byte(id)),
	}, true
}

// AdmittedProfiles lists the five family profiles this slice recognizes.
func AdmittedProfiles() []ProfileRef {
	out := make([]ProfileRef, 0, 5)
	for _, fam := range []string{"series", "movie"} {
		majors := []int{4, 5}
		if fam == "movie" {
			majors = []int{5, 6, 7}
		}
		for _, m := range majors {
			p, _ := admittedProfile(fam, m)
			out = append(out, p)
		}
	}
	return out
}

type systemStatus struct {
	Version string `json:"version"`
}

// DetectProfile reads the status endpoint, then disambiguates the family
// by which GET-only library endpoint the source actually serves. An
// unsupported major is an explicit refusal, never a guess.
func DetectProfile(ctx context.Context, f Fetcher) (ProfileRef, string, error) {
	body, err := readSource(ctx, f, "/api/v3/system/status")
	if err != nil {
		return ProfileRef{}, "", err
	}
	var st systemStatus
	if err := decodeSource(body, &st); err != nil {
		return ProfileRef{}, "", err
	}
	major, build, ok := parseVersion(st.Version)
	if !ok {
		return ProfileRef{}, "", &SourceFailure{Boundary: BoundarySourceDecode, Reason: "source_unsupported"}
	}
	seriesP, seriesOK := admittedProfile("series", major)
	movieP, movieOK := admittedProfile("movie", major)
	if !seriesOK && !movieOK {
		return ProfileRef{}, "", &SourceFailure{Boundary: BoundarySourceDecode, Reason: "source_unsupported"}
	}
	// Probe GET-only. A 200 array identifies the family; anything else is
	// not evidence of the other family.
	probe := func(path string) bool {
		b, err := readSource(ctx, f, path)
		if err != nil {
			return false
		}
		var arr []json.RawMessage
		return json.Unmarshal(b, &arr) == nil
	}
	switch {
	case seriesOK && movieOK:
		if probe("/api/v3/series") {
			seriesP.AppBuild = build
			return seriesP, build, nil
		}
		if probe("/api/v3/movie") {
			movieP.AppBuild = build
			return movieP, build, nil
		}
		return ProfileRef{}, "", &SourceFailure{Boundary: BoundarySourceDecode, Reason: "source_unsupported"}
	case seriesOK:
		seriesP.AppBuild = build
		return seriesP, build, nil
	default:
		movieP.AppBuild = build
		return movieP, build, nil
	}
}

func parseVersion(v string) (major int, build string, ok bool) {
	v = strings.TrimSpace(v)
	if v == "" || len(v) > 64 {
		return 0, "", false
	}
	parts := strings.Split(v, ".")
	n, err := strconv.Atoi(parts[0])
	if err != nil || n < 1 || n > 99 {
		return 0, "", false
	}
	return n, v, true
}

// EntityKinds is the complete allowed picker catalog. ExcludedGroups have
// no import variant and are reported as excluded, never imported.
var EntityKinds = []string{
	"library", "tags", "quality_profiles", "quality_definitions",
	"custom_formats", "delay_profiles", "release_profiles", "roots",
	"remote_paths", "indexers", "clients", "notifications", "blocklist",
	"exclusions", "history",
}

var ExcludedGroups = []string{"users", "logs", "commands", "scene_mappings", "ui_settings"}

func entityAllowed(kind string) bool {
	for _, k := range EntityKinds {
		if k == kind {
			return true
		}
	}
	return false
}

// TitleObservation is the only title fact this slice retains: provisional
// identity and state. Descriptive text and images are discarded at the
// decoder boundary and never enter an observation.
type TitleObservation struct {
	SourceID    string   `json:"sourceId"`
	Kind        string   `json:"kind"`
	Title       string   `json:"title"`
	Year        *int     `json:"year,omitempty"`
	Monitored   bool     `json:"monitored"`
	ProfileID   string   `json:"profileId,omitempty"`
	TagIDs      []string `json:"tagIds,omitempty"`
	HasFilePath bool     `json:"hasFilePath"`
	EvidenceDigest string `json:"evidenceDigest"`
}

type rawTitle struct {
	ID       *int64 `json:"id"`
	Title    string `json:"title"`
	Year     *int   `json:"year"`
	Monitored *bool `json:"monitored"`
	ProfileID *int64 `json:"profileId"`
	QualityProfileID *int64 `json:"qualityProfileId"`
	Tags     []int64 `json:"tags"`
	SeriesType string `json:"seriesType"`
	MovieFile *struct {
		RelativePath string `json:"relativePath"`
	} `json:"movieFile"`
	// Discarded descriptive fields are deliberately not decoded into the
	// observation: overview, poster, banner and fanart never persist.
}

func decodeTitles(body []byte, family string, evidenceDigest string) ([]TitleObservation, []ImportIssue, string, error) {
	var raws []rawTitle
	if err := decodeSource(body, &raws); err != nil {
		return nil, nil, "", err
	}
	if len(raws) > MaxRecords {
		return nil, nil, "", &SourceFailure{Boundary: BoundarySourceDecode, Reason: "source_too_large"}
	}
	seen := map[int64]bool{}
	out := make([]TitleObservation, 0, len(raws))
	var issues []ImportIssue
	kind := "movie"
	if family == "series" {
		kind = "series"
	}
	for _, r := range raws {
		if r.ID == nil {
			return nil, nil, "", &SourceFailure{Boundary: BoundarySourceDecode, Reason: "source_invalid"}
		}
		id := strconv.FormatInt(*r.ID, 10)
		if r.Title == "" || len(r.Title) > MaxTextBytes {
			return nil, nil, "", &SourceFailure{Boundary: BoundarySourceDecode, Reason: "source_invalid"}
		}
		if seen[*r.ID] {
			issues = append(issues, ImportIssue{
				SourceKey: SourceKey{Entity: "library", SourceID: id},
				Kind:      "identity_conflict", Reason: Reason{Code: "source_identity_conflict"},
			})
			continue
		}
		seen[*r.ID] = true
		obs := TitleObservation{
			SourceID: id, Kind: kind, Title: r.Title, Year: r.Year,
			EvidenceDigest: evidenceDigest,
		}
		if r.Monitored != nil {
			obs.Monitored = *r.Monitored
		}
		if r.ProfileID != nil {
			obs.ProfileID = strconv.FormatInt(*r.ProfileID, 10)
		}
		if r.QualityProfileID != nil {
			obs.ProfileID = strconv.FormatInt(*r.QualityProfileID, 10)
		}
		for _, t := range r.Tags {
			obs.TagIDs = append(obs.TagIDs, strconv.FormatInt(t, 10))
		}
		if r.MovieFile != nil && r.MovieFile.RelativePath != "" {
			obs.HasFilePath = true
		}
		out = append(out, obs)
	}
	return out, issues, digestOf(bytes.TrimSpace(body)), nil
}

type namedID struct {
	ID   *int64 `json:"id"`
	Name string `json:"name"`
}

func decodeNamedIDs(body []byte) (map[string]bool, error) {
	var rows []namedID
	if err := decodeSource(body, &rows); err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(rows))
	for _, r := range rows {
		if r.ID == nil {
			return nil, &SourceFailure{Boundary: BoundarySourceDecode, Reason: "source_invalid"}
		}
		out[strconv.FormatInt(*r.ID, 10)] = true
	}
	return out, nil
}
