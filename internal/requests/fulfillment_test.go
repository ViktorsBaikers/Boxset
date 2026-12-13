package requests

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

type coverageCase struct {
	Name  string `json:"name"`
	Scope struct {
		Season   *int   `json:"season"`
		Episode  *int   `json:"episode"`
		Edition  string `json:"edition"`
		Audio    string `json:"audio"`
		Subtitle string `json:"subtitle"`
	} `json:"scope"`
	Structured   bool   `json:"structured"`
	EditionState string `json:"editionState"`
	Facts        struct {
		Known     bool     `json:"known"`
		Languages []string `json:"languages"`
		Episodes  []struct {
			Season int64 `json:"season"`
			Number int64 `json:"number"`
		} `json:"episodes"`
	} `json:"facts"`
	Want   bool   `json:"want"`
	Reason string `json:"reason"`
}

// TestNeedCoverageCompatibility drives the golden compatibility
// table: exact language/episode axes match only attested facts,
// unknown facts and unstructured scopes always refuse.
func TestNeedCoverageCompatibility(t *testing.T) {
	raw, err := os.ReadFile("testdata/need-coverage.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []coverageCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 10 {
		t.Fatalf("cases = %d, want >= 10", len(cases))
	}
	for _, tc := range cases {
		sc := Scope{
			Season: tc.Scope.Season, Episode: tc.Scope.Episode, Edition: tc.Scope.Edition,
			AudioLanguage: tc.Scope.Audio, SubtitleLanguage: tc.Scope.Subtitle,
		}
		facts := publicationFacts{Known: tc.Facts.Known, Languages: tc.Facts.Languages}
		for _, ep := range tc.Facts.Episodes {
			facts.Episodes = append(facts.Episodes, episodeCoord{Season: ep.Season, Number: ep.Number})
		}
		ok, reason := needCompatible(sc, tc.Structured, tc.EditionState, facts)
		if ok != tc.Want || reason != tc.Reason {
			t.Errorf("%s: got (%v, %q), want (%v, %q)", tc.Name, ok, reason, tc.Want, tc.Reason)
		}
	}
}

func approveRequest(t *testing.T, ctx context.Context, f fixture, d Detail, key string) Detail {
	t.Helper()
	setPolicy(t, ctx, f, 0, 0)
	out, err := f.svc.DecideRequest(ctx, f.admin, DecideInput{
		ID: d.ID, ExpectedRevision: d.Revision, Decision: DecisionApproved, ClientRequestID: key,
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// seedPublication writes the minimal real chain a verified
// publication needs: indexer/release rows, a grab selection naming
// the release, the published file, its verified receipt and the
// committed publication link. Languages ride the retained release
// body exactly as a retained search release would carry them.
func seedPublication(t *testing.T, ctx context.Context, f fixture, slotID int64, languages []string, state string) PublicationReference {
	t.Helper()
	quoted := make([]string, len(languages))
	for i, l := range languages {
		quoted[i] = `"` + l + `"`
	}
	body := `{"title":"Seeded Release","protocol":"torrent","languages":[` + strings.Join(quoted, ",") + `]}`
	var ref PublicationReference
	err := f.db.Write(ctx, func(tx *sql.Tx) error {
		stmts := []struct {
			sql  string
			args []any
		}{
			{`INSERT INTO indexer_config (key, name, kind, base_url, api_path, secret_id, enabled, priority,
				config_revision, capability_revision, api_limit, api_window_s, grab_limit, grab_window_s, created_at, updated_at)
			 VALUES ('news', 'News', 'newznab', 'https://indexer.test', '/api', 1, 1, 5, 1, 1, 10, 60, 5, 60, 1, 1)`, nil},
			{`INSERT INTO indexer_search (id, source_id, mode, state, accepted_at, completed_queries, total_queries,
				physical_reserved, physical_finished, revision)
			 VALUES (2, 1, 'interactive', 'complete', 1, 1, 1, 1, 1, 1)`, nil},
			{`INSERT INTO indexer_query (id, search_id, mode, query, state, physical_used, result_count, reason, revision)
			 VALUES (3, 2, 'movie', 'Seeded', 'complete', 1, 1, '', 1)`, nil},
			{`INSERT INTO release_artifact (id, kind, sha256, infohash_v1, infohash_v2, size_bytes, expires_at, staging, locator, decoded_length, created_at)
			 VALUES (4, 'torrent', NULL, NULL, NULL, NULL, NULL, 'unknown', '', NULL, 1)`, nil},
			{`INSERT INTO release_cache (id, source_id, search_id, query_id, key, revision, protocol, name, artifact_id, body, created_at)
			 VALUES (1, 1, 2, 3, 'rel-seed', 5, 'torrent', 'Seeded Release', 4, ?, 1)`, []any{body}},
			{`INSERT INTO fileplace_file_operation (id, revision, work_kind, state, authority_id, source_root, source_path, destination_root, destination_path, created_at, updated_at)
			 VALUES (1, 1, 'import', 'committed', 0, 'dl', 'Seeded.mkv', 'lib', 'Seeded.mkv', 1, 1)`, nil},
		}
		for _, st := range stmts {
			if _, err := tx.ExecContext(ctx, st.sql, st.args...); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO grab_selection (id, search_id, release_id, release_revision, config_revision, expires_at, revision, created_at)
			VALUES (1, 2, 1, 5, 1, 999999, 1, 1)`); err != nil {
			return err
		}
		fileRes, err := tx.ExecContext(ctx, `INSERT INTO file (slot_id, root_key, relative_path, size_bytes) VALUES (?, 'lib', 'Seeded.mkv', 100)`, slotID)
		if err != nil {
			return err
		}
		fileID, err := fileRes.LastInsertId()
		if err != nil {
			return err
		}
		recRes, err := tx.ExecContext(ctx, `INSERT INTO fileplace_publication_receipt
			(id, operation_id, work_kind, file_id, source_root, source_path, destination_root, destination_path, transfer_mode, bytes_read, bytes_written, sha256, state, verified_at, committed_at)
			VALUES (1, 1, 'import', ?, 'dl', 'Seeded.mkv', 'lib', 'Seeded.mkv', 'copy', 100, 100, ?, ?, 1, 1)`,
			fileID, strings.Repeat("a", 64), state)
		if err != nil {
			return err
		}
		receiptID, err := recRes.LastInsertId()
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO library_publication_link
			(receipt_id, operation_id, file_id, selection_id, selection_revision, selected_file_id, evidence_sha256, committed_at)
			VALUES (?, 1, ?, 1, 1, 1, ?, 1)`, receiptID, fileID, strings.Repeat("a", 64)); err != nil {
			return err
		}
		ref = PublicationReference{ReceiptID: receiptID, FileID: fileID}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return ref
}

func witnessCount(t *testing.T, ctx context.Context, f fixture) int {
	t.Helper()
	var n int
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM version_coverage_witness WHERE state = 'satisfied'`).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestHouseholdPublishedStatus proves availability follows only a
// verified compatible publication: an unknown-state receipt writes
// nothing, the verified one satisfies own need and flips only the
// owner's truthful view.
func TestHouseholdPublishedStatus(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	created, err := f.svc.Create(ctx, f.alice, CreateInput{
		RequestID: "alice-pub-1", Selection: selection(),
		Scope: Scope{AudioLanguage: "en"},
	})
	if err != nil {
		t.Fatal(err)
	}
	approveRequest(t, ctx, f, created, "pub-decide-1")

	bad := seedPublication(t, ctx, f, created.SlotID, []string{"en"}, "unknown")
	if _, err := f.svc.ApplyCoverage(ctx, bad); !errors.Is(err, ErrPublicationNotVerified) {
		t.Fatalf("unknown receipt err = %v, want ErrPublicationNotVerified", err)
	}
	if n := witnessCount(t, ctx, f); n != 0 {
		t.Fatalf("witnesses after unknown receipt = %d, want 0", n)
	}
	before, err := f.svc.FulfillmentFor(ctx, f.alice, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if before.State == "available" {
		t.Fatalf("before publication state = %q, want not available", before.State)
	}

	// Fresh chain rows conflict on fixed ids, so flip the seeded
	// receipt to verified: the same rows now attest a publication.
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE fileplace_publication_receipt SET state = 'verified' WHERE id = ?`, bad.ReceiptID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	res, err := f.svc.ApplyCoverage(ctx, bad)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Satisfied) != 1 || len(res.Refused) != 0 {
		t.Fatalf("result = %+v, want 1 satisfied 0 refused", res)
	}
	after, err := f.svc.FulfillmentFor(ctx, f.alice, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.State != "available" || after.Reason != ReasonSatisfied {
		t.Fatalf("after = %+v, want available/%s", after, ReasonSatisfied)
	}
	if _, err := f.svc.FulfillmentFor(ctx, f.viewer, created.ID); err == nil {
		t.Fatal("foreign fulfillment view granted")
	}
}

// TestHouseholdTwoRequesters proves one verified publication
// satisfies two distinct private needs, attaches both to one shared
// acquisition row, and replays without a second witness.
func TestHouseholdTwoRequesters(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	created, err := f.svc.Create(ctx, f.alice, CreateInput{
		RequestID: "alice-two-1", Selection: selection(),
		Scope: Scope{AudioLanguage: "en"},
	})
	if err != nil {
		t.Fatal(err)
	}
	joined, err := f.svc.Join(ctx, f.bob, CreateInput{
		RequestID: "bob-two-1", Selection: selection(),
		Scope: Scope{AudioLanguage: "en"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if joined.ID != created.ID || joined.NeedID == created.NeedID {
		t.Fatalf("join = %+v over %+v, want same request distinct need", joined, created)
	}
	approveRequest(t, ctx, f, joined, "two-decide-1")

	pub := seedPublication(t, ctx, f, created.SlotID, []string{"en"}, "verified")
	res, err := f.svc.ApplyCoverage(ctx, pub)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Satisfied) != 2 || len(res.Refused) != 0 {
		t.Fatalf("result = %+v, want 2 satisfied", res)
	}
	users := map[int64]bool{}
	for _, s := range res.Satisfied {
		users[s.UserID] = true
		if s.RequestID != created.ID {
			t.Fatalf("satisfied request = %d, want %d", s.RequestID, created.ID)
		}
	}
	if len(users) != 2 {
		t.Fatalf("satisfied users = %v, want two distinct", users)
	}
	for name, actor := range map[string]auth.Actor{"alice": f.alice, "bob": f.bob} {
		view, err := f.svc.FulfillmentFor(ctx, actor, created.ID)
		if err != nil {
			t.Fatal(err)
		}
		if view.State != "available" {
			t.Fatalf("%s view = %+v, want available", name, view)
		}
	}

	// One shared acquisition: both attach attempts converge on one row.
	lib := library.New(f.db)
	var acqID int64
	err = f.db.Write(ctx, func(tx *sql.Tx) error {
		first, err := lib.AttachRequestAcquisition(ctx, tx, library.AcquisitionRequest{
			ClientID: "cinema", ReleaseKey: "rel-seed", Slots: []library.SlotID{library.SlotID(created.SlotID)},
		})
		if err != nil {
			return err
		}
		if !first.Attached || first.AcquisitionID == 0 {
			t.Fatalf("first attach = %+v, want attached", first)
		}
		acqID = first.AcquisitionID
		second, err := lib.AttachRequestAcquisition(ctx, tx, library.AcquisitionRequest{
			ClientID: "cinema", ReleaseKey: "rel-seed", Slots: []library.SlotID{library.SlotID(created.SlotID)},
		})
		if err != nil {
			return err
		}
		if second.AcquisitionID != acqID || second.Attached {
			t.Fatalf("second attach = %+v, want replay of %d", second, acqID)
		}
		var acqCount, slotCount int64
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM acquisition WHERE client_id = 'cinema' AND release_key = 'rel-seed'`).Scan(&acqCount); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM download_slot WHERE acquisition_id = ?`, acqID).Scan(&slotCount); err != nil {
			return err
		}
		if acqCount != 1 || slotCount != 1 {
			t.Fatalf("acquisitions/slots = %d/%d, want 1/1", acqCount, slotCount)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Replay: same outcome, no duplicate witness.
	again, err := f.svc.ApplyCoverage(ctx, pub)
	if err != nil {
		t.Fatal(err)
	}
	if !again.Replay || len(again.Satisfied) != 2 {
		t.Fatalf("replay = %+v, want replay with 2 satisfied", again)
	}
	if n := witnessCount(t, ctx, f); n != 2 {
		t.Fatalf("witnesses = %d, want 2", n)
	}
}

// TestHouseholdDifferentNeeds proves incompatible needs stay
// distinct: a French-audio need and an exact-edition need refuse
// with their reasons while the English-audio need is satisfied, and
// an unapproved need refuses as not approved.
func TestHouseholdDifferentNeeds(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	mk := func(name string, actor auth.Actor, sc Scope, approve bool, key string) Detail {
		t.Helper()
		d, err := f.svc.Create(ctx, actor, CreateInput{
			RequestID: name, Selection: selection(), Scope: sc,
		})
		if err != nil {
			t.Fatal(err)
		}
		if approve {
			d = approveRequest(t, ctx, f, d, key)
		}
		return d
	}
	fr := mk("alice-fr", f.alice, Scope{AudioLanguage: "fr"}, true, "fr-decide")
	en := mk("bob-en", f.bob, Scope{AudioLanguage: "en"}, true, "en-decide")
	ed := mk("alice-ed", f.alice, Scope{Edition: "Director"}, true, "ed-decide")
	pending := mk("bob-pending", f.bob, Scope{AudioLanguage: "en"}, false, "")

	pub := seedPublication(t, ctx, f, en.SlotID, []string{"en"}, "verified")
	res, err := f.svc.ApplyCoverage(ctx, pub)
	if err != nil {
		t.Fatal(err)
	}
	satisfied := map[int64]bool{}
	for _, s := range res.Satisfied {
		satisfied[s.RequestID] = true
	}
	if !satisfied[en.ID] || satisfied[fr.ID] || satisfied[ed.ID] || satisfied[pending.ID] {
		t.Fatalf("satisfied = %+v, want only en request %d", res.Satisfied, en.ID)
	}
	reasons := map[int64]string{}
	for _, r := range res.Refused {
		reasons[r.RequestID] = r.Reason
	}
	if reasons[fr.ID] != ReasonIncompatibleLanguage {
		t.Fatalf("fr reason = %q, want %q", reasons[fr.ID], ReasonIncompatibleLanguage)
	}
	if reasons[ed.ID] != ReasonPublicationFactsUnknown {
		t.Fatalf("edition reason = %q, want %q", reasons[ed.ID], ReasonPublicationFactsUnknown)
	}
	if reasons[pending.ID] != ReasonNotApproved {
		t.Fatalf("pending reason = %q, want %q", reasons[pending.ID], ReasonNotApproved)
	}
	if n := witnessCount(t, ctx, f); n != 1 {
		t.Fatalf("witnesses = %d, want 1", n)
	}
}

// TestFiniteOccurrenceReuse proves replay and restart never
// unspend a finite occurrence: the standing expansion ledger keeps
// its spent count and coverage witnesses stay single after reopen.
func TestFiniteOccurrenceReuse(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	series := library.RequestSelection{MetadataID: "tmdb:1396", Kind: "series", Name: "Seeded Series", SlotKey: "default"}
	season := 1
	created, err := f.svc.Create(ctx, f.alice, CreateInput{
		RequestID: "alice-finite-1", Selection: series,
		Scope: Scope{Season: &season},
	})
	if err != nil {
		t.Fatal(err)
	}
	approveRequest(t, ctx, f, created, "finite-decide")
	// Spend two finite expansion calls on the retained cursor.
	var spent int64
	err = f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE request_expansion_cursor SET spent_calls = 2 WHERE request_id = ?`, created.ID)
		if err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT spent_calls FROM request_expansion_cursor WHERE request_id = ?`, created.ID).Scan(&spent)
	})
	if err != nil {
		t.Fatal(err)
	}
	if spent != 2 {
		t.Fatalf("spent = %d, want 2", spent)
	}

	pub := seedPublication(t, ctx, f, created.SlotID, []string{"en"}, "verified")
	// Season scope needs attested episode facts; without them the
	// need refuses unknown rather than being falsely satisfied.
	res, err := f.svc.ApplyCoverage(ctx, pub)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Satisfied) != 0 {
		t.Fatalf("satisfied = %+v, want none without attested episodes", res.Satisfied)
	}
	// Reopen the same store file: spent ledger and zero witnesses persist.
	path := ""
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&path)
	}); err != nil || path == "" {
		t.Fatalf("database path = %q err=%v", path, err)
	}
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(ctx, path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	f.db = reopened
	f.svc = New(reopened, authority{})
	t.Cleanup(func() { _ = reopened.Close() })
	res2, err := f.svc.ApplyCoverage(ctx, pub)
	if err != nil {
		t.Fatal(err)
	}
	if len(res2.Satisfied) != 0 {
		t.Fatalf("after reopen satisfied = %+v, want none", res2.Satisfied)
	}
	err = reopened.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT spent_calls FROM request_expansion_cursor WHERE request_id = ?`, created.ID).Scan(&spent); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM version_coverage_witness`).Scan(&n); err != nil {
			return err
		}
		if n != 0 {
			t.Fatalf("witnesses after reopen = %d, want 0", n)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if spent != 2 {
		t.Fatalf("spent after reopen = %d, want 2 (never refilled)", spent)
	}
}
