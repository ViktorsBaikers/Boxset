package library

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"testing"

	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// testEvidence is one accepted provider acquisition used by local fixtures.
func testEvidence() SourceEvidence {
	digest := sha256.Sum256([]byte("series-fixture"))
	return SourceEvidence{
		Provider: "tmdb", APIVersion: "3", SourceRef: "tmdb_season_fixture",
		InputSHA256: hex.EncodeToString(digest[:]), FetchedAt: 1700000000,
		ConfigurationRevision: 1, Language: "en-US", Representation: "json",
		CacheState: "network",
	}
}

// testProviderID is the deterministic provider id a fixture coordinate uses.
func testProviderID(season, number int) int { return season*1000 + number }

// airFrom builds one Air from a fixture precision and optional instant.
func airFrom(precision string, utc *int64) Air {
	air := Air{Precision: precision, Evidence: testEvidence()}
	if utc != nil {
		air.SourceUTC = *utc
	}
	if precision == AirDate {
		air.SourceDate = "2026-11-07"
	}
	return air
}

// testUnknownEpisode is one canonical episode append with unknown Air.
func testUnknownEpisode(season, number, providerID int) EpisodeSpec {
	return EpisodeSpec{
		Season: season, Number: number, Air: Air{Precision: AirUnknown, Evidence: testEvidence()},
		Provider: ProviderRef{Provider: "tmdb", ID: strconv.Itoa(providerID)}, Evidence: testEvidence(),
	}
}

// testDateEpisode is one canonical episode append with date Air.
func testDateEpisode(season, number, providerID int, date string) EpisodeSpec {
	return EpisodeSpec{
		Season: season, Number: number,
		Air:      Air{Precision: AirDate, SourceDate: date, Evidence: testEvidence()},
		Provider: ProviderRef{Provider: "tmdb", ID: strconv.Itoa(providerID)}, Evidence: testEvidence(),
	}
}

// slotEpisodeIDTx resolves one canonical episode id inside a transaction.
func slotEpisodeIDTx(ctx context.Context, tx *sql.Tx, slot SlotID, season, number int) (EpisodeID, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT e.id FROM episode e JOIN slot s ON s.title_id = e.title_id
		WHERE s.id = ? AND e.season = ? AND e.number = ?`, int64(slot), season, number).Scan(&id)
	return EpisodeID(id), err
}

// testEpisodeID resolves the stable id of the one episode at the coordinate.
func testEpisodeID(t *testing.T, ctx context.Context, l *Library, titleID TitleID, season, number int) EpisodeID {
	t.Helper()
	var id int64
	if err := l.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT id FROM episode WHERE title_id = ? AND season = ? AND number = ?`,
			int64(titleID), season, number).Scan(&id)
	}); err != nil {
		t.Fatalf("episode S%dE%d: %v", season, number, err)
	}
	return EpisodeID(id)
}

// TestSeriesMigration proves the canonical 00023 authority path over the real
// migrated store: one complete initialization persists selected authority,
// verified provider identities, stable episodes and accepted Air; partial input
// activates nothing; header-only readers expose no payload.
func TestSeriesMigration(t *testing.T) {
	w := applyS2(t)
	ctx := t.Context()
	r, err := w.lib.AddMembership(ctx, MembershipRequest{LibraryID: w.libs["Series"], MetadataID: "tvdb:7301", Kind: "series", Name: "Migration Series"})
	if err != nil {
		t.Fatal(err)
	}
	evidence := testEvidence()
	observation := CatalogueObservation{
		Series:         ProviderRef{Provider: "tmdb", ID: "101"},
		RequestedOrder: tmdbDefaultOrder,
		Enumeration:    EnumerationComplete,
		Evidence:       evidence,
		Episodes: []EpisodeObservation{
			{ProviderID: "9001", Season: 1, Number: 1, Air: Air{Precision: AirUnknown, Evidence: evidence}},
			{ProviderID: "9223372036854775807", Season: 1, Number: 2, Air: Air{Precision: AirDate, SourceDate: "2026-11-07", Evidence: evidence}},
		},
	}
	init, err := w.lib.InitializeSeries(ctx, InitializeSeriesRequest{
		TitleID: r.TitleID, LibraryID: w.libs["Series"], Candidate: observation.Series,
		Order: tmdbDefaultOrder, RequestID: "request-1", Observation: observation,
	})
	if err != nil {
		t.Fatal(err)
	}
	if init.Revision != 1 || init.OperationID < 1 || init.Proposal.Admission != AdmissionStage {
		t.Fatalf("initialization = %+v", init)
	}
	if got := queryInt(t, w.db, `SELECT count(*) FROM episode WHERE title_id = ?`, int64(r.TitleID)); got != 2 {
		t.Fatalf("canonical episodes = %d, want 2", got)
	}
	if got := queryInt(t, w.db, `SELECT count(*) FROM episode_provider_link WHERE title_id = ? AND eligibility = 'current'`, int64(r.TitleID)); got != 2 {
		t.Fatalf("verified provider links = %d, want 2", got)
	}
	if got := queryInt(t, w.db, `SELECT count(*) FROM episode_metadata_observation WHERE title_id = ? AND eligibility = 'current'`, int64(r.TitleID)); got != 2 {
		t.Fatalf("accepted observations = %d, want 2", got)
	}
	if got := queryInt(t, w.db, `SELECT count(*) FROM series_authority WHERE title_id = ? AND state = 'active' AND selected_provider = 'tmdb' AND selected_order = 'tmdb_default'`, int64(r.TitleID)); got != 1 {
		t.Fatalf("active authority = %d, want 1", got)
	}
	if got := queryInt(t, w.db, `SELECT count(*) FROM episode_provider_link WHERE provider_id = '9223372036854775807'`); got != 1 {
		t.Fatalf("large provider identity = %d, want 1", got)
	}
	if got := queryInt(t, w.db, `SELECT count(*) FROM episode WHERE title_id = ? AND air_precision = 'date' AND air_source_date = '2026-11-07'`, int64(r.TitleID)); got != 1 {
		t.Fatalf("date Air scalar = %d, want 1", got)
	}
	if err := w.db.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		authority, err := q.GetSeriesAuthority(ctx, int64(r.TitleID))
		if err != nil {
			return err
		}
		if authority.State != "active" || authority.SelectedProvider.String != "tmdb" {
			t.Fatalf("authority header = %+v", authority)
		}
		links, err := q.ListSeriesProviderLinkHeaders(ctx, storedb.ListSeriesProviderLinkHeadersParams{
			TitleID: int64(r.TitleID), Eligibility: "current", Limit: 10,
		})
		if err != nil {
			return err
		}
		if len(links) != 1 || links[0].ProviderID != "101" {
			t.Fatalf("series provider headers = %+v", links)
		}
		episode, err := q.GetEpisodeAirHeader(ctx, storedb.GetEpisodeAirHeaderParams{TitleID: int64(r.TitleID), ID: int64(init.Proposal.Entries[0].EpisodeID)})
		if err != nil {
			return err
		}
		if episode.AirPrecision != AirUnknown || !episode.AirObservationID.Valid {
			t.Fatalf("episode air header = %+v", episode)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// A partial observation changes no authority, episode or accepted fact.
	before := queryInt(t, w.db, `SELECT revision FROM series_authority WHERE title_id = ?`, int64(r.TitleID))
	partial := observation
	partial.Enumeration = EnumerationPartial
	again, err := w.lib.InitializeSeries(ctx, InitializeSeriesRequest{
		TitleID: r.TitleID, LibraryID: w.libs["Series"], Candidate: partial.Series,
		Order: tmdbDefaultOrder, RequestID: "request-2", Observation: partial,
	})
	if err != nil {
		t.Fatal(err)
	}
	if again.Revision != 0 || again.OperationID != 0 || again.Proposal.Admission != AdmissionStage {
		t.Fatalf("partial initialization = %+v", again)
	}
	if got := queryInt(t, w.db, `SELECT revision FROM series_authority WHERE title_id = ?`, int64(r.TitleID)); got != before {
		t.Fatalf("partial observation moved authority revision %d -> %d", before, got)
	}

	// A verified coordinate cannot be merged into by an equal number alone.
	if _, err := w.lib.AddEpisodes(ctx, r.TitleID, []EpisodeSpec{
		testUnknownEpisode(1, 1, 123456),
	}); !errors.Is(err, ErrIdentityConflict) {
		t.Fatalf("coordinate-only merge = %v, want ErrIdentityConflict", err)
	}

	// The header constraints refuse an unclassified current record.
	if err := w.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO series_provider_link
			(revision, title_id, provider, provider_id, verified_at, payload, origin, admission_ref,
			 admission_revision, access_partition_digest, configuration_revision, eligibility,
			 eligibility_revision, acquired_at)
			VALUES (1, ?, 'tmdb', '77', 1, '{}', 'unclassified', 'ref', 1, NULL, 1, 'current', 1, 1)`, int64(r.TitleID))
		return err
	}); err == nil {
		t.Fatal("an unclassified current provider link was accepted")
	}

	// Header-only reads bind the exact local title and are absent for another.
	if err := w.db.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		if _, err := q.GetSeriesProviderLinkHeader(ctx, storedb.GetSeriesProviderLinkHeaderParams{
			TitleID: int64(r.TitleID) + 999, ID: 1,
		}); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("foreign-title header = %v, want no row", err)
		}
		if _, err := q.GetEpisodeAirHeader(ctx, storedb.GetEpisodeAirHeaderParams{
			TitleID: int64(r.TitleID) + 999, ID: int64(init.Proposal.Entries[0].EpisodeID),
		}); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("foreign-title air header = %v, want no row", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// The accepted scalar and the active observation agree for every episode.
	if got := queryInt(t, w.db, `SELECT count(*) FROM episode e JOIN episode_metadata_active a
		ON a.episode_id = e.id AND a.title_id = e.title_id
		WHERE e.title_id = ? AND (e.air_observation_id IS NULL OR e.air_observation_id <> a.observation_id
		OR e.air_observation_revision <> a.observation_revision)`, int64(r.TitleID)); got != 0 {
		t.Fatalf("episode/active observation disagreement = %d", got)
	}
	// A foreign or wrong-title observation cannot be bound to the episode.
	if err := w.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE episode SET air_observation_id = 999999, air_observation_revision = 1
			WHERE title_id = ? AND id = ?`, int64(r.TitleID), int64(init.Proposal.Entries[0].EpisodeID))
		return err
	}); err == nil {
		t.Fatal("a foreign air observation was bound to the episode")
	}

	// The same complete observation is idempotent: stable episode ids and one
	// new authority revision, never a second episode.
	replay, err := w.lib.InitializeSeries(ctx, InitializeSeriesRequest{
		TitleID: r.TitleID, LibraryID: w.libs["Series"], Candidate: observation.Series,
		Order: tmdbDefaultOrder, RequestID: "request-3", Observation: observation,
	})
	if err != nil {
		t.Fatal(err)
	}
	if replay.Revision != 2 || len(replay.Proposal.Entries) != 2 ||
		replay.Proposal.Entries[0].EpisodeID != init.Proposal.Entries[0].EpisodeID ||
		replay.Proposal.Entries[1].EpisodeID != init.Proposal.Entries[1].EpisodeID {
		t.Fatalf("idempotent replay = %+v", replay)
	}
	if got := queryInt(t, w.db, `SELECT count(*) FROM episode WHERE title_id = ?`, int64(r.TitleID)); got != 2 {
		t.Fatalf("replay episodes = %d, want 2", got)
	}

	// A legacy episode with no verified link at the observed coordinate is not
	// associated by number alone.
	legacy, err := w.lib.AddMembership(ctx, MembershipRequest{LibraryID: w.libs["Series"], MetadataID: "tvdb:7302", Kind: "series", Name: "Legacy Series"})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO episode (title_id, ord, season, number, air_precision)
			VALUES (?, 1, 1, 1, 'unknown')`, int64(legacy.TitleID))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	legacyObservation := observation
	legacyObservation.Series = ProviderRef{Provider: "tmdb", ID: "202"}
	legacyObservation.Episodes = []EpisodeObservation{
		{ProviderID: "9901", Season: 1, Number: 1, Air: Air{Precision: AirUnknown, Evidence: evidence}},
	}
	if _, err := w.lib.InitializeSeries(ctx, InitializeSeriesRequest{
		TitleID: legacy.TitleID, LibraryID: w.libs["Series"], Candidate: legacyObservation.Series,
		Order: tmdbDefaultOrder, RequestID: "request-4", Observation: legacyObservation,
	}); !errors.Is(err, ErrIdentityConflict) {
		t.Fatalf("legacy coordinate association = %v, want ErrIdentityConflict", err)
	}
	if got := queryInt(t, w.db, `SELECT count(*) FROM series_authority WHERE title_id = ?`, int64(legacy.TitleID)); got != 0 {
		t.Fatalf("failed initialization left an authority row (%d)", got)
	}

	// A failure after the initial writes rolls the whole unit back.
	rollbackTitle, err := w.lib.AddMembership(ctx, MembershipRequest{LibraryID: w.libs["Series"], MetadataID: "tvdb:7303", Kind: "series", Name: "Rollback Series"})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `CREATE TRIGGER series_operation_rollback BEFORE INSERT ON series_operation
			BEGIN SELECT RAISE(ABORT, 'rollback probe'); END`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	rollbackObservation := observation
	rollbackObservation.Series = ProviderRef{Provider: "tmdb", ID: "303"}
	rollbackObservation.Episodes = []EpisodeObservation{
		{ProviderID: "9902", Season: 1, Number: 1, Air: Air{Precision: AirUnknown, Evidence: evidence}},
	}
	if _, err := w.lib.InitializeSeries(ctx, InitializeSeriesRequest{
		TitleID: rollbackTitle.TitleID, LibraryID: w.libs["Series"], Candidate: rollbackObservation.Series,
		Order: tmdbDefaultOrder, RequestID: "request-5", Observation: rollbackObservation,
	}); err == nil || !strings.Contains(err.Error(), "rollback probe") {
		t.Fatalf("rollback probe = %v", err)
	}
	if got := queryInt(t, w.db, `SELECT count(*) FROM episode WHERE title_id = ?`, int64(rollbackTitle.TitleID)); got != 0 {
		t.Fatalf("failed initialization left %d episodes", got)
	}
	if got := queryInt(t, w.db, `SELECT count(*) FROM series_authority WHERE title_id = ?`, int64(rollbackTitle.TitleID)); got != 0 {
		t.Fatalf("failed initialization left an authority row")
	}

	t.Run("ScopePreview", func(t *testing.T) {
		var slotID int64
		if err := w.db.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT id FROM slot WHERE title_id = ? ORDER BY id LIMIT 1`, int64(r.TitleID)).Scan(&slotID)
		}); err != nil {
			t.Fatal(err)
		}
		episodeA, episodeB := init.Proposal.Entries[0].EpisodeID, init.Proposal.Entries[1].EpisodeID
		if err := w.db.Write(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `INSERT INTO scope_operation
				(id, revision, title_id, slot_id, payload, selected_count, selected_digest, sealed)
				VALUES (501, 1, ?, ?, '{}', 2, ?, 0)`, int64(r.TitleID), slotID, strings.Repeat("a", 64)); err != nil {
				return err
			}
			for ordinal, episode := range []int64{episodeA, episodeB} {
				if _, err := tx.ExecContext(ctx, `INSERT INTO scope_operation_item
					(operation_id, operation_revision, title_id, slot_id, ordinal, episode_id)
					VALUES (501, 1, ?, ?, ?, ?)`, int64(r.TitleID), slotID, ordinal, episode); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := w.db.Read(ctx, func(tx *sql.Tx) error {
			q := storedb.New(tx)
			preview, err := q.GetSeriesScopePreview(ctx, storedb.GetSeriesScopePreviewParams{
				TitleID: int64(r.TitleID), SlotID: slotID, ID: 501, Revision: 1,
			})
			if err != nil || preview.SelectedCount != 2 || preview.Sealed != 0 {
				t.Fatalf("scope preview = %+v, %v", preview, err)
			}
			items, err := q.ListSeriesScopePreviewItems(ctx, storedb.ListSeriesScopePreviewItemsParams{
				TitleID: int64(r.TitleID), SlotID: slotID, ID: 501, Revision: 1, After: -1, Limit: 10,
			})
			if err != nil || len(items) != 2 || items[1].EpisodeID != episodeB {
				t.Fatalf("scope items = %+v, %v", items, err)
			}
			if _, err := q.GetSeriesScopePreview(ctx, storedb.GetSeriesScopePreviewParams{
				TitleID: int64(r.TitleID) + 1, SlotID: slotID, ID: 501, Revision: 1,
			}); !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("wrong-title preview = %v", err)
			}
			if _, err := q.GetSeriesScopePreview(ctx, storedb.GetSeriesScopePreviewParams{
				TitleID: int64(r.TitleID), SlotID: slotID, ID: 501, Revision: 2,
			}); !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("wrong-revision preview = %v", err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := w.db.Write(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `UPDATE scope_operation SET sealed = 1 WHERE id = 501 AND revision = 1`); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, `INSERT INTO scope_operation_item
				(operation_id, operation_revision, title_id, slot_id, ordinal, episode_id)
				VALUES (501, 1, ?, ?, 2, ?)`, int64(r.TitleID), slotID, episodeA)
			return err
		}); err == nil {
			t.Fatal("a sealed preview accepted a new membership row")
		}
		// An orphan item is refused by the same-title episode key.
		if err := w.db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO scope_operation_item
				(operation_id, operation_revision, title_id, slot_id, ordinal, episode_id)
				VALUES (501, 1, ?, ?, 3, 999999)`, int64(r.TitleID), slotID)
			return err
		}); err == nil {
			t.Fatal("an orphan preview membership was accepted")
		}
	})

	t.Run("HeaderOnlyAdmission", func(t *testing.T) {
		if err := w.db.Read(ctx, func(tx *sql.Tx) error {
			q := storedb.New(tx)
			if _, err := q.GetSeriesProviderLinkHeader(ctx, storedb.GetSeriesProviderLinkHeaderParams{
				TitleID: int64(r.TitleID) + 1, ID: 1,
			}); !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("foreign series link header = %v", err)
			}
			if _, err := q.GetEpisodeProviderLinkHeader(ctx, storedb.GetEpisodeProviderLinkHeaderParams{
				TitleID: int64(r.TitleID), EpisodeID: 1, ID: 0,
			}); !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("foreign episode link header = %v", err)
			}
			if _, err := q.GetEpisodeAirHeader(ctx, storedb.GetEpisodeAirHeaderParams{
				TitleID: int64(r.TitleID) + 1, ID: int64(init.Proposal.Entries[0].EpisodeID),
			}); !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("foreign air header = %v", err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})
}
