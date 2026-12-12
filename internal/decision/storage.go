// Package decision owns the canonical read model the movie decision and file
// evaluation run over. This owner supplies the persisted state and material
// facts; a later engine consumes these readers and never re-reads a private
// shape of its own.
package decision

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/metadata"
	"github.com/ViktorsBaikers/Boxset/internal/parse"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// MovieState is one authorized movie read: the canonical identity, its primary
// slot's policy and media state, and the stored rollup. A missing file and an
// unknown technical fact stay distinguishable; no reader invents either.
type MovieState struct {
	TitleID               int64
	SlotID                int64
	Name                  string
	NameUnavailableReason string
	Year                  *int
	Revision              int64
	Monitored             bool
	Profile               string
	MediaState            string
	MetadataState         string
	SizeBytes             int64
	OnDisk                int64
	Missing               int64
	FileFacts             []FileFacts
}

// FileFacts are one stored file's material facts. An empty quality means the
// file is present but its technical facts are unknown; a caller must not treat
// that as a satisfied quality requirement.
type FileFacts struct {
	FileID       int64
	SlotID       int64
	SizeBytes    int64
	Quality      string
	Edition      string
	ReleaseGroup string
}

// ReadMovieStates reads 1..500 distinct movie titles in one snapshot. The
// caller has already authorized the request; this reader changes nothing.
func ReadMovieStates(ctx context.Context, tx *sql.Tx, targets []int64) ([]MovieState, error) {
	if len(targets) == 0 || len(targets) > 500 {
		return nil, errors.New("decision: 1-500 movie targets")
	}
	seen := make(map[int64]bool, len(targets))
	out := make([]MovieState, 0, len(targets))
	for _, id := range targets {
		if seen[id] {
			continue
		}
		seen[id] = true
		var s MovieState
		var year sql.NullInt64
		var name sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT t.id, t.name, t.year, t.metadata_state,
			s.id, s.monitored, s.profile, COALESCE(s.media_state, 'missing'), COALESCE(s.size_bytes, 0),
			r.on_disk, r.missing
			FROM title t JOIN slot s ON s.title_id = t.id AND s.is_primary = 1
			JOIN title_rollup r ON r.title_id = t.id AND r.slot_id = s.id
			WHERE t.id = ? AND t.kind = 'movie'`, id).
			Scan(&s.TitleID, &name, &year, &s.MetadataState, &s.SlotID, &s.Monitored, &s.Profile,
				&s.MediaState, &s.SizeBytes, &s.OnDisk, &s.Missing)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, fmt.Errorf("decision: movie %d not found", id)
			}
			return nil, err
		}
		s.Name = name.String
		if year.Valid {
			y := int(year.Int64)
			s.Year = &y
		}
		facts, err := ReadFileFacts(ctx, tx, s.SlotID)
		if err != nil {
			return nil, err
		}
		s.FileFacts = facts
		out = append(out, s)
	}
	return out, nil
}

// MovieWantedKind selects one canonical wanted fact. The enum is closed: an
// unknown kind is refused, never treated as missing or cutoff.
type MovieWantedKind string

const (
	MovieWantedMissing     MovieWantedKind = "missing"
	MovieWantedCutoffUnmet MovieWantedKind = "cutoff_unmet"
)

// MovieWantedTarget is one lower (title, slot) key: the last emitted tuple of a
// page, or the bound continuation of the next page.
type MovieWantedTarget struct {
	TitleID int64
	SlotID  int64
}

// MovieWantedQuery selects one keyset page of one Wanted kind. LibraryID is the
// addressed library; Limit is 1..500; After is nil on the first page.
type MovieWantedQuery struct {
	LibraryID int64
	Kind      MovieWantedKind
	Limit     uint16
	After     *MovieWantedTarget
}

// MovieWantedPage is one Wanted page: the rows, the full filtered total before
// pagination, the collection revision and the next tuple when more rows match.
type MovieWantedPage struct {
	Items              []MovieState
	Total              int64
	CollectionRevision int64
	Next               *MovieWantedTarget
}

// ReadWantedMovieStates reads one keyset page of movies with any monitored
// slot of the addressed membership whose stored media state is exactly the
// requested known fact. Unknown states, unmonitored rows and other libraries
// never become wanted rows; the count and the page share one predicate in the
// query source.
func ReadWantedMovieStates(ctx context.Context, tx *sql.Tx, q MovieWantedQuery) (MovieWantedPage, error) {
	if q.LibraryID <= 0 {
		return MovieWantedPage{}, errors.New("decision: positive library id")
	}
	if q.Kind != MovieWantedMissing && q.Kind != MovieWantedCutoffUnmet {
		return MovieWantedPage{}, errors.New("decision: unknown wanted kind")
	}
	if q.Limit == 0 || q.Limit > 500 {
		return MovieWantedPage{}, errors.New("decision: 1-500 wanted rows")
	}
	var after MovieWantedTarget
	if q.After != nil {
		if q.After.TitleID <= 0 || q.After.SlotID <= 0 {
			return MovieWantedPage{}, errors.New("decision: positive after tuple")
		}
		after = *q.After
	}
	queries := storedb.New(tx)
	count, err := queries.CountWantedMovieStates(ctx, q.LibraryID, string(q.Kind))
	if err != nil {
		return MovieWantedPage{}, err
	}
	rows, err := queries.ListWantedMovieStates(ctx, storedb.ListWantedMovieStatesParams{
		LibraryID: q.LibraryID, Kind: string(q.Kind), Kind_2: string(q.Kind),
		AfterTitleID: after.TitleID, AfterTitleID_2: after.TitleID, AfterSlotID: after.SlotID,
		Limit: int64(q.Limit) + 1,
	})
	if err != nil {
		return MovieWantedPage{}, err
	}
	page := MovieWantedPage{
		Items: make([]MovieState, 0, min(len(rows), int(q.Limit))),
		Total: count.Total, CollectionRevision: count.CollectionRevision,
	}
	if page.CollectionRevision < 1 {
		page.CollectionRevision = 1
	}
	for _, row := range rows {
		if len(page.Items) == int(q.Limit) {
			last := page.Items[len(page.Items)-1]
			page.Next = &MovieWantedTarget{TitleID: last.TitleID, SlotID: last.SlotID}
			break
		}
		state := MovieState{
			TitleID: row.TitleID, SlotID: row.SlotID, Name: row.Name.String,
			NameUnavailableReason: row.NameUnavailableReason, MetadataState: row.MetadataState,
			Revision: row.Revision, Monitored: row.Monitored == 1, Profile: row.Profile,
			MediaState: row.MediaState, SizeBytes: row.SizeBytes, OnDisk: row.OnDisk,
			Missing: row.Missing,
		}
		if row.Year.Valid {
			year := int(row.Year.Int64)
			state.Year = &year
		}
		page.Items = append(page.Items, state)
	}
	return page, nil
}

// ReadFileFacts reads the persisted material facts of one slot's files. It
// manufactures no quality, inspection, provenance or publication fact.
func ReadFileFacts(ctx context.Context, tx *sql.Tx, slotID int64) ([]FileFacts, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, slot_id, size_bytes, quality, edition, release_group
		FROM file WHERE slot_id = ? ORDER BY id`, slotID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []FileFacts
	for rows.Next() {
		var f FileFacts
		if err := rows.Scan(&f.FileID, &f.SlotID, &f.SizeBytes, &f.Quality, &f.Edition, &f.ReleaseGroup); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// ReleaseEvent is one applied movie release observation. Moment is known only
// when the stored precision is a date or instant; an unknown or conflicting
// fact never becomes a fabricated date.
type ReleaseEvent struct {
	ReleaseType string
	Precision   string
	Date        string
	UTC         *int64
	Conflict    bool
}

// Time returns the observed release time: a date at UTC midnight or the stored
// instant. Unknown or conflicting moments return false.
func (e ReleaseEvent) Time() (time.Time, bool) {
	if e.Conflict {
		return time.Time{}, false
	}
	switch e.Precision {
	case "instant":
		if e.UTC == nil {
			return time.Time{}, false
		}
		return time.Unix(*e.UTC, 0).UTC(), true
	case "date":
		if e.Date == "" {
			return time.Time{}, false
		}
		t, err := time.Parse("2006-01-02", e.Date)
		if err != nil {
			return time.Time{}, false
		}
		return t, true
	}
	return time.Time{}, false
}

// ReadMovieReleaseEvents reads the movie's applied release observations through
// the metadata owner's canonical reader. An empty result stays distinguishable
// from an unknown moment.
func ReadMovieReleaseEvents(ctx context.Context, tx *sql.Tx, titleID int64) ([]ReleaseEvent, error) {
	rows, err := metadata.ReadMovieReleaseEvents(ctx, tx, []int64{titleID})
	if err != nil {
		return nil, err
	}
	out := make([]ReleaseEvent, 0, len(rows))
	for _, row := range rows {
		event := ReleaseEvent{
			ReleaseType: string(row.Type),
			Precision:   row.Precision,
			Date:        row.Date,
			UTC:         row.UTC,
			Conflict: factConflicts(row.Presence) || factConflicts(row.Status) ||
				factConflicts(row.Premiere) || factConflicts(row.Finale),
		}
		out = append(out, event)
	}
	return out, nil
}

// factUnobserved is the state the metadata owner stores for a fact the provider
// did not state; it is absence, not conflict.
const factUnobserved = "unobserved"

// factConflicts reports a stored fact that is not a well-formed known, unknown
// or unobserved observation. A missing, malformed or unrecognized state is a
// conflict, so unknown evidence becomes review instead of silently passing as
// non-conflicting.
func factConflicts(fact string) bool {
	var stored struct {
		State *string `json:"state"`
	}
	if err := json.Unmarshal([]byte(fact), &stored); err != nil || stored.State == nil {
		return true
	}
	switch *stored.State {
	case metadata.FactKnown, metadata.FactUnknown, factUnobserved:
		return false
	}
	return true
}

func readActiveBlocklist(ctx context.Context, tx *sql.Tx, titleID int64) (map[string]bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT release_key FROM blocklist
		WHERE state = 'active' AND (title_id = ? OR title_id IS NULL)`, titleID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	blocked := make(map[string]bool)
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		blocked[key] = true
	}
	return blocked, rows.Err()
}

func insertPass(ctx context.Context, tx *sql.Tx, state MovieState, kind string, profileRevision int64, digest string, candidateCount int, committedAt int64) (int64, error) {
	res, err := tx.ExecContext(ctx, `INSERT INTO decision_pass
		(kind, title_id, slot_id, profile_revision, input_digest, candidate_count, committed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		kind, state.TitleID, state.SlotID, profileRevision, digest, candidateCount, committedAt)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

type candidateWire struct {
	Ref       string  `json:"ref"`
	Rank      *int64  `json:"rank"`
	Outcome   Outcome `json:"outcome"`
	Type      string  `json:"type"`
	Code      string  `json:"code"`
	RankInput string  `json:"rankInput"`
}

func insertCandidates(ctx context.Context, tx *sql.Tx, passID int64, candidates []Candidate) error {
	wire := make([]candidateWire, 0, len(candidates))
	for _, c := range candidates {
		wire = append(wire, candidateWire{
			Ref: c.Release.Ref, Rank: c.Rank, Outcome: c.Outcome,
			Type: c.DecisionType, Code: c.DecisionCode, RankInput: MarshalRankInput(c.Release),
		})
	}
	data, err := json.Marshal(wire)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO decision_candidate
		(pass_id, rank, outcome, decision_type, decision_code, release_ref, rank_input)
		SELECT ?, json_extract(value, '$.rank'), json_extract(value, '$.outcome'),
		       json_extract(value, '$.type'), json_extract(value, '$.code'),
		       json_extract(value, '$.ref'), json_extract(value, '$.rankInput')
		FROM json_each(?)`, passID, string(data))
	return err
}

type traceWire struct {
	Ref      string  `json:"ref"`
	Ordinal  int64   `json:"ordinal"`
	SpecType string  `json:"specType"`
	Outcome  Outcome `json:"outcome"`
	Code     string  `json:"code"`
	Detail   string  `json:"detail"`
}

func traceWires(traces []Trace) ([]byte, error) {
	wire := make([]traceWire, 0, len(traces))
	for _, t := range traces {
		wire = append(wire, traceWire{Ref: t.Subject, Ordinal: t.Ordinal, SpecType: t.SpecType, Outcome: t.Outcome, Code: t.Code, Detail: t.Detail})
	}
	return json.Marshal(wire)
}

func insertReleaseTraces(ctx context.Context, tx *sql.Tx, passID int64, traces []Trace, createdAt int64) error {
	data, err := traceWires(traces)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO decision_trace
		(pass_id, candidate_id, evaluation_id, ordinal, spec_type, outcome, code, detail, created_at)
		SELECT ?, (SELECT id FROM decision_candidate WHERE pass_id = ? AND release_ref = json_extract(value, '$.ref')),
		       NULL, json_extract(value, '$.ordinal'), json_extract(value, '$.specType'),
		       json_extract(value, '$.outcome'), json_extract(value, '$.code'),
		       json_extract(value, '$.detail'), ?
		FROM json_each(?)`, passID, passID, createdAt, string(data))
	return err
}

func insertFileEvaluation(ctx context.Context, tx *sql.Tx, passID int64, state MovieState, file FileFacts, outcome Outcome, code string, evaluatedAt int64) (int64, error) {
	res, err := tx.ExecContext(ctx, `INSERT INTO decision_file_evaluation
		(pass_id, file_id, slot_id, outcome, code, evaluated_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		passID, file.FileID, state.SlotID, outcome, code, evaluatedAt)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func insertFileTraces(ctx context.Context, tx *sql.Tx, passID, evaluationID int64, traces []Trace, createdAt int64) error {
	data, err := traceWires(traces)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO decision_trace
		(pass_id, candidate_id, evaluation_id, ordinal, spec_type, outcome, code, detail, created_at)
		SELECT ?, NULL, ?, json_extract(value, '$.ordinal'), json_extract(value, '$.specType'),
		       json_extract(value, '$.outcome'), json_extract(value, '$.code'),
		       json_extract(value, '$.detail'), ?
		FROM json_each(?)`, passID, evaluationID, createdAt, string(data))
	return err
}

// ReadLatestMovieDecision reads the movie's newest release pass that observed
// candidates, with its candidates and ordered traces. A file evaluation never
// hides a release pass, an empty release pass never replaces the prior why, and
// a title with no such pass returns ErrNoDecision.
func ReadLatestMovieDecision(ctx context.Context, tx *sql.Tx, titleID int64) (MovieDecision, error) {
	var out MovieDecision
	err := tx.QueryRowContext(ctx, `SELECT id, kind, title_id, slot_id, committed_at
		FROM decision_pass WHERE title_id = ? AND kind = 'release' AND candidate_count > 0
		ORDER BY id DESC LIMIT 1`, titleID).
		Scan(&out.PassID, &out.Kind, &out.TitleID, &out.SlotID, &out.CommittedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return MovieDecision{}, ErrNoDecision
	}
	if err != nil {
		return MovieDecision{}, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT release_ref, rank, outcome, decision_type, decision_code
		FROM decision_candidate WHERE pass_id = ? ORDER BY COALESCE(rank, 2147483647), release_ref`, out.PassID)
	if err != nil {
		return MovieDecision{}, err
	}
	for rows.Next() {
		var c WhyCandidate
		var rank sql.NullInt64
		if err := rows.Scan(&c.ReleaseRef, &rank, &c.Outcome, &c.DecisionType, &c.DecisionCode); err != nil {
			_ = rows.Close()
			return MovieDecision{}, err
		}
		if rank.Valid {
			v := rank.Int64
			c.Rank = &v
		}
		out.Candidates = append(out.Candidates, c)
	}
	if err := rows.Close(); err != nil {
		return MovieDecision{}, err
	}
	trows, err := tx.QueryContext(ctx, `SELECT t.ordinal, COALESCE(c.release_ref, ''), t.spec_type, t.outcome, t.code, t.detail
		FROM decision_trace t LEFT JOIN decision_candidate c ON c.pass_id = t.pass_id AND c.id = t.candidate_id
		WHERE t.pass_id = ? ORDER BY t.ordinal`, out.PassID)
	if err != nil {
		return MovieDecision{}, err
	}
	defer func() { _ = trows.Close() }()
	for trows.Next() {
		var t WhyTrace
		if err := trows.Scan(&t.Ordinal, &t.Subject, &t.SpecType, &t.Outcome, &t.Code, &t.Detail); err != nil {
			return MovieDecision{}, err
		}
		out.Traces = append(out.Traces, t)
	}
	return out, trows.Err()
}

// IdentityFact is one retained provider fact of a release body. Value is the
// exact string the source printed: numeric IDs are parsed by the consumer, so a
// leading zero or an overflow never becomes a title.
type IdentityFact struct {
	State  string `json:"state"`
	Value  string `json:"-"`
	Source string `json:"source"`
}

// RetainedRelease is the namespaced identity evidence of one persisted release.
// The decision owner consumes this shape from the canonical Release JSON; it
// never invents a namespace or a missing value.
type RetainedRelease struct {
	Ref   string
	Title string
	Movie *IdentityFact
	IMDB  *IdentityFact
	TVDB  *IdentityFact
}

// ReleaseTarget is the canonical title a retained release resolves to, or the
// review reason when its evidence does not name exactly one title.
type ReleaseTarget struct {
	TitleID int64
	Reason  string
}

// ProviderIdentity is one namespaced fact of a retained release. It is the
// neutral projection a consumer reads when it must not depend on the source
// owner's value type; an absent fact stays absent.
type ProviderIdentity struct {
	Namespace string
	State     string
	Value     string
	Source    string
}

// ProviderIdentities projects the retained facts in stable namespace order:
// tmdb, imdb, tvdb. A missing fact is omitted, never synthesized.
func (r RetainedRelease) ProviderIdentities() []ProviderIdentity {
	out := make([]ProviderIdentity, 0, 3)
	for _, candidate := range []struct {
		namespace string
		fact      *IdentityFact
	}{
		{namespace: "tmdb", fact: r.Movie},
		{namespace: "imdb", fact: r.IMDB},
		{namespace: "tvdb", fact: r.TVDB},
	} {
		if candidate.fact == nil {
			continue
		}
		out = append(out, ProviderIdentity{
			Namespace: candidate.namespace,
			State:     candidate.fact.State,
			Value:     candidate.fact.Value,
			Source:    candidate.fact.Source,
		})
	}
	return out
}

// releaseBody is the subset of the canonical Release JSON the decision owner
// reads. The body is written by the source owner, so its field names are the
// contract; a missing or malformed fact stays absent.
type releaseBody struct {
	Ref struct {
		Key string `json:"key"`
	} `json:"ref"`
	Title              string `json:"title"`
	ProviderIdentities struct {
		Movie *releaseFact `json:"movie"`
		IMDB  *releaseFact `json:"imdb"`
		TVDB  *releaseFact `json:"tvdb"`
	} `json:"providerIdentities"`
}

type releaseFact struct {
	State  string          `json:"state"`
	Value  json.RawMessage `json:"value"`
	Source string          `json:"source"`
}

func (f *releaseFact) identityFact() *IdentityFact {
	if f == nil {
		return nil
	}
	value := strings.TrimSpace(string(f.Value))
	value = strings.Trim(value, `"`)
	return &IdentityFact{State: f.State, Value: value, Source: f.Source}
}

// DecodeRetainedRelease reads the identity evidence of one persisted Release
// body. A body that is not valid JSON is refused: it cannot become a title.
func DecodeRetainedRelease(body string) (RetainedRelease, error) {
	var stored releaseBody
	if err := json.Unmarshal([]byte(body), &stored); err != nil {
		return RetainedRelease{}, err
	}
	return RetainedRelease{
		Ref:   stored.Ref.Key,
		Title: stored.Title,
		Movie: stored.ProviderIdentities.Movie.identityFact(),
		IMDB:  stored.ProviderIdentities.IMDB.identityFact(),
		TVDB:  stored.ProviderIdentities.TVDB.identityFact(),
	}, nil
}

// ResolveReleaseTarget maps one retained release's namespaced facts to one
// canonical movie title. A known TMDB, IMDb or TVDB fact resolves only in its
// own namespace and only to a movie title; facts that disagree, an invalid or
// malformed value, or a parsed release title that names another title all
// return a review reason and no title, never a title-only fallback.
func ResolveReleaseTarget(ctx context.Context, tx *sql.Tx, parser *parse.Parser, release RetainedRelease) (ReleaseTarget, error) {
	type resolved struct {
		titleID int64
		name    string
	}
	var found []resolved
	for _, candidate := range release.ProviderIdentities() {
		var validate func(string) (string, bool)
		switch candidate.Namespace {
		case "tmdb", "tvdb":
			validate = positiveInt
		case "imdb":
			validate = imdbID
		default:
			continue
		}
		switch candidate.State {
		case "known":
			value, ok := validate(candidate.Value)
			if !ok {
				return ReleaseTarget{Reason: "identity_invalid"}, nil
			}
			var titleID int64
			var name string
			err := tx.QueryRowContext(ctx, `SELECT id, name FROM title WHERE metadata_id = ? AND kind = 'movie'`,
				candidate.Namespace+":"+value).Scan(&titleID, &name)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return ReleaseTarget{}, err
			}
			found = append(found, resolved{titleID: titleID, name: name})
		case "unknown":
			// An unobserved namespace is absence, not a conflict.
		case "conflict":
			return ReleaseTarget{Reason: "identity_conflict"}, nil
		default:
			return ReleaseTarget{Reason: "identity_invalid"}, nil
		}
	}
	switch len(found) {
	case 0:
		return ReleaseTarget{Reason: "identity_missing"}, nil
	default:
		for _, other := range found[1:] {
			if other.titleID != found[0].titleID {
				return ReleaseTarget{Reason: "identity_conflict"}, nil
			}
		}
	}
	parsed, err := parser.ParseTitle(ctx, release.Title, parse.KindMovie)
	if err != nil || parsed.Movie == nil {
		return ReleaseTarget{Reason: "title_unparsed"}, nil
	}
	names := append([]string{parsed.Movie.OriginalTitle}, parsed.Movie.MovieTitles...)
	for _, name := range names {
		if strings.EqualFold(strings.TrimSpace(name), strings.TrimSpace(found[0].name)) {
			return ReleaseTarget{TitleID: found[0].titleID}, nil
		}
	}
	return ReleaseTarget{Reason: "title_conflict"}, nil
}

// positiveInt admits a positive decimal ID with no leading zero, so a value the
// source printed ambiguously never matches a title.
func positiveInt(value string) (string, bool) {
	if value == "" || value[0] == '0' {
		return "", false
	}
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil || parsed <= 0 {
		return "", false
	}
	return strconv.FormatInt(parsed, 10), true
}

// imdbID admits the recorded IMDb grammar: "tt" and 7 to 10 digits.
func imdbID(value string) (string, bool) {
	digits, ok := strings.CutPrefix(value, "tt")
	if !ok || len(digits) < 7 || len(digits) > 10 {
		return "", false
	}
	for _, digit := range digits {
		if digit < '0' || digit > '9' {
			return "", false
		}
	}
	return value, true
}

// originalIdentity is the canonical imported identity of one acquisition
// inside download_history. The history table is the append-only store this
// record reuses: its unique imported identity and unique event key make the
// first accepted original survive restarts and renames, while the queue
// history surface excludes these internal rows (see queue.IsOriginalRow).
func originalIdentity(acquisitionID string) string {
	return OriginalIdentityPrefix + acquisitionID
}

// RetainOriginal persists one acquisition's original evidence in tx. The
// same identity with the same digest returns the retained record unchanged
// (created=false); the same identity with a different digest is
// ErrOriginalConflict and writes nothing. A later filename or probe is never
// consulted here, so it cannot overwrite the accepted original.
func RetainOriginal(ctx context.Context, tx *sql.Tx, facts OriginalFacts) (OriginalFacts, bool, error) {
	if err := facts.Validate(); err != nil {
		return OriginalFacts{}, false, err
	}
	body, err := MarshalOriginal(facts)
	if err != nil {
		return OriginalFacts{}, false, err
	}
	identity := originalIdentity(facts.AcquisitionID)
	var detail string
	err = tx.QueryRowContext(ctx, `SELECT detail FROM download_history WHERE imported_identity = ?`, identity).Scan(&detail)
	switch {
	case err == nil:
		existing, err := UnmarshalOriginal([]byte(detail))
		if err != nil {
			return OriginalFacts{}, false, err
		}
		if existing.EvidenceDigest != facts.digest() {
			return OriginalFacts{}, false, fmt.Errorf("%w: acquisition %s", ErrOriginalConflict, facts.AcquisitionID)
		}
		return existing, false, nil
	case !errors.Is(err, sql.ErrNoRows):
		return OriginalFacts{}, false, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO download_history
		(kind, title_id, slot_id, imported_identity, event_key, event_time, observed_at, detail, created_at)
		VALUES ('imported_source', ?, ?, ?, ?, ?, ?, ?, ?)`,
		facts.TitleID, facts.SlotID, identity, identity, facts.AcceptedAt, facts.AcceptedAt, string(body), facts.AcceptedAt)
	if err != nil {
		return OriginalFacts{}, false, err
	}
	retained, err := UnmarshalOriginal(body)
	return retained, err == nil, err
}

// ReadOriginal reads one retained acquisition by identity. A missing record
// reports found=false; a malformed retained body is an error, never a
// silently absent original.
func ReadOriginal(ctx context.Context, tx *sql.Tx, acquisitionID string) (OriginalFacts, bool, error) {
	var detail string
	err := tx.QueryRowContext(ctx, `SELECT detail FROM download_history WHERE imported_identity = ?`, originalIdentity(acquisitionID)).Scan(&detail)
	if errors.Is(err, sql.ErrNoRows) {
		return OriginalFacts{}, false, nil
	}
	if err != nil {
		return OriginalFacts{}, false, err
	}
	facts, err := UnmarshalOriginal([]byte(detail))
	return facts, err == nil, err
}

// ReadSlotOriginals reads every retained acquisition of one slot in
// acceptance order. One malformed row fails the read closed.
func ReadSlotOriginals(ctx context.Context, tx *sql.Tx, slotID int64) ([]OriginalFacts, error) {
	rows, err := tx.QueryContext(ctx, `SELECT detail FROM download_history
		WHERE slot_id = ? AND imported_identity LIKE ? ORDER BY event_time, id`, slotID, OriginalIdentityPrefix+"%")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []OriginalFacts{}
	for rows.Next() {
		var detail string
		if err := rows.Scan(&detail); err != nil {
			return nil, err
		}
		facts, err := UnmarshalOriginal([]byte(detail))
		if err != nil {
			return nil, err
		}
		out = append(out, facts)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
