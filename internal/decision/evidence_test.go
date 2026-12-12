package decision

import (
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/ViktorsBaikers/Boxset/internal/parse"
	"os"
	"strings"
	"testing"
	"time"
)

func testOriginalFacts(t *testing.T, titleID, slotID int64) OriginalFacts {
	t.Helper()
	facts, err := NewOriginalFacts(OriginalInput{
		TitleID: titleID, SlotID: slotID, ReleaseRef: "ref-1080", Protocol: "usenet",
		OriginalTitle: "The.Matrix.1999.1080p.BluRay.x264-GRP", SizeBytes: 8 << 30,
		PolicyRevision: 3, AcceptedAt: 1700000000,
		Parsed: &parse.MovieInfo{
			Languages: []string{"en"}, Edition: "Theatrical", ReleaseGroup: "GRP",
			Year:    1999,
			Quality: parse.Quality{Code: "bluray-1080p", Source: "bluray", Resolution: 1080},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return facts
}

// The retained original survives a restart-shaped reload unchanged, a repeat
// retain of the identical record reuses it, and a conflicting claim for the
// same acquisition identity is refused without touching the stored bytes.
func TestRetainOriginalSurvivesReloadAndRejectsConflict(t *testing.T) {
	db := decisionStore(t)
	titleID, slotID := seedDecisionMovie(t, db)
	facts := testOriginalFacts(t, titleID, slotID)

	var retained OriginalFacts
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		var created bool
		var err error
		retained, created, err = RetainOriginal(t.Context(), tx, facts)
		if err != nil {
			return err
		}
		if !created {
			t.Fatal("first retain reported created=false")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if retained.EvidenceDigest != facts.EvidenceDigest || !retained.SameRelease(facts) {
		t.Fatalf("retained = %+v, want sealed %+v", retained, facts)
	}

	// Reload in a fresh transaction (the restart arm) and re-retain the same
	// record: it must come back identical, not as a new acquisition.
	var reloaded OriginalFacts
	found := false
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		var err error
		reloaded, found, err = ReadOriginal(t.Context(), tx, facts.AcquisitionID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if !found || reloaded.EvidenceDigest != facts.EvidenceDigest || reloaded.OriginalTitle != facts.OriginalTitle {
		t.Fatalf("reloaded found=%v facts=%+v", found, reloaded)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		again, created, err := RetainOriginal(t.Context(), tx, facts)
		if err != nil {
			return err
		}
		if created || again.EvidenceDigest != facts.EvidenceDigest {
			t.Fatalf("re-retain created=%v digest=%s", created, again.EvidenceDigest)
		}
		conflicting := facts
		conflicting.SizeBytes = 4 << 30
		conflicting.EvidenceDigest = ""
		conflicting.EvidenceDigest = conflicting.digest()
		if _, _, err := RetainOriginal(t.Context(), tx, conflicting); !errors.Is(err, ErrOriginalConflict) {
			t.Fatalf("conflicting retain err = %v, want ErrOriginalConflict", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// A tampered stored body must fail closed, never read as absence.
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE download_history SET detail = ? WHERE imported_identity = ?`,
			strings.ReplaceAll(string(mustMarshal(t, facts)), "The.Matrix", "Renamed.Movie"), originalIdentity(facts.AcquisitionID))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		_, _, err := ReadOriginal(t.Context(), tx, facts.AcquisitionID)
		if !errors.Is(err, ErrOriginalInvalid) {
			t.Fatalf("tampered read err = %v, want ErrOriginalInvalid", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// The recorded fixture pins identity semantics: the renamed second line keeps
// the first line's acquisition identity (same slot, same release reference)
// with a different evidence digest, and the distinct third line is a
// different acquisition.
func TestOriginalFixtureIdentities(t *testing.T) {
	data, err := os.ReadFile("../../testdata/quality/original.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	var facts []OriginalFacts
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var one OriginalFacts
		if err := json.Unmarshal([]byte(line), &one); err != nil {
			t.Fatal(err)
		}
		one.AcquisitionID = AcquisitionIDFor(one.SlotID, one.ReleaseRef)
		one.TitleID = 1
		one.EvidenceDigest = one.digest()
		if err := one.Validate(); err != nil {
			t.Fatal(err)
		}
		facts = append(facts, one)
	}
	if len(facts) != 3 {
		t.Fatalf("fixture records = %d, want 3", len(facts))
	}
	if !facts[0].SameRelease(facts[1]) || facts[0].EvidenceDigest == facts[1].EvidenceDigest {
		t.Fatalf("renamed line must share identity but differ in digest: %+v vs %+v", facts[0], facts[1])
	}
	if facts[0].SameRelease(facts[2]) {
		t.Fatalf("distinct line must not share identity: %+v", facts[2])
	}
}

func mustMarshal(t *testing.T, facts OriginalFacts) []byte {
	t.Helper()
	body, err := MarshalOriginal(facts)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

// The same retained release recurring under a changed name is rejected as an
// upgrade loop, a distinct release stays eligible, and an explicit authorized
// redownload of the same release is accepted again.
func TestDecideSameReleaseGuard(t *testing.T) {
	db := decisionStore(t)
	titleID, slotID := seedDecisionMovie(t, db)
	parser, err := parse.NewParser(parse.Options{Now: func() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) }})
	if err != nil {
		t.Fatal(err)
	}
	engine := NewEngine(parser, func() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) })
	base := testReleases()[0]

	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, _, err := RetainOriginal(t.Context(), tx, testOriginalFacts(t, titleID, slotID))
		return err
	}); err != nil {
		t.Fatal(err)
	}

	decide := func(release Release) Result {
		t.Helper()
		var result Result
		if err := db.Write(t.Context(), func(tx *sql.Tx) error {
			var err error
			result, err = engine.Decide(t.Context(), tx, DecideRequest{TitleID: titleID, Releases: []Release{release}})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if len(result.Candidates) != 1 {
			t.Fatalf("candidates = %+v", result.Candidates)
		}
		return result
	}

	// Same release identity, renamed title: the loop guard rejects it and it
	// receives no rank, so no new automatic acquisition can follow.
	renamed := base
	renamed.Title = "The.Matrix.1999.1080p.BluRay.x264.SOMETHINGELSE-GRP"
	result := decide(renamed)
	candidate := result.Candidates[0]
	if candidate.Outcome != OutcomeRejected || candidate.DecisionCode != "same_release_already_acquired" || candidate.Rank != nil {
		t.Fatalf("renamed same-release candidate = %+v", candidate)
	}

	// A distinct eligible release still decides normally.
	distinct := testReleases()[0]
	distinct.Ref = "ref-distinct"
	if got := decide(distinct).Candidates[0]; got.Outcome != OutcomeAccepted || got.Rank == nil {
		t.Fatalf("distinct candidate = %+v", got)
	}

	// Explicit authorized redownload of the same release is allowed again.
	authorized := renamed
	authorized.AuthorizedRedownload = true
	if got := decide(authorized).Candidates[0]; got.Outcome != OutcomeAccepted || got.Rank == nil {
		t.Fatalf("authorized redownload candidate = %+v", got)
	}
}
