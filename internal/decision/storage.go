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
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/metadata"
)

// MovieState is one authorized movie read: the canonical identity, its primary
// slot's policy and media state, and the stored rollup. A missing file and an
// unknown technical fact stay distinguishable; no reader invents either.
type MovieState struct {
	TitleID       int64
	SlotID        int64
	Name          string
	Year          *int
	Monitored     bool
	Profile       string
	MediaState    string
	MetadataState string
	SizeBytes     int64
	OnDisk        int64
	Missing       int64
	FileFacts     []FileFacts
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
