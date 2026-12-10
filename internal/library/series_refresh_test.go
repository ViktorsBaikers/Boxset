package library_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/metadata"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

const (
	refreshT0        = int64(1700000000)
	refreshSourceRef = "tmdb_season_fixture"
	refreshWindow    = 180 * 24 * time.Hour
)

type refreshWorld struct {
	t       *testing.T
	db      *store.DB
	lib     *library.Library
	path    string
	titleID int64
	libID   int64
}

func newRefreshWorld(t *testing.T) *refreshWorld {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "boxset.db")
	db, err := store.Open(t.Context(), path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	lib := library.New(db)
	libID, err := lib.AddLibrary(t.Context(), library.LibrarySpec{
		Name: "Series", Defaults: library.LibraryDefaults{
			Monitored: true, NamingLanguage: "en", SearchLanguage: "en", Profile: "1080p",
		},
		Template: []library.TemplateSlot{{Key: "1080p", Primary: true}},
	})
	if err != nil {
		t.Fatalf("add library: %v", err)
	}
	membership, err := lib.AddMembership(t.Context(), library.MembershipRequest{
		LibraryID: libID, MetadataID: "tmdb:101", Kind: "series", Name: "Refresh Series",
	})
	if err != nil {
		t.Fatalf("add membership: %v", err)
	}
	world := &refreshWorld{t: t, db: db, lib: lib, path: path, titleID: int64(membership.TitleID), libID: int64(libID)}
	observation := refreshObservation(string(metadata.CacheNetwork), refreshT0, 0)
	_, err = lib.InitializeSeries(t.Context(), library.InitializeSeriesRequest{
		TitleID: membership.TitleID, LibraryID: libID,
		Candidate: library.ProviderRef{Provider: "tmdb", ID: "101"},
		Order:     "tmdb_default", RequestID: "init-1", Observation: observation,
	})
	if err != nil {
		t.Fatalf("initialize: %v", err)
	}
	return world
}

func refreshObservation(cache string, fetchedAt, revalidatedAt int64) library.CatalogueObservation {
	return refreshObservationAt(cache, fetchedAt, revalidatedAt, "2026-11-07")
}

func refreshObservationAt(cache string, fetchedAt, revalidatedAt int64, airDate string) library.CatalogueObservation {
	digest := sha256.Sum256([]byte(seriesPageBody))
	evidence := library.SourceEvidence{
		Provider: "tmdb", APIVersion: "3", SourceRef: refreshSourceRef,
		InputSHA256: hex.EncodeToString(digest[:]), FetchedAt: fetchedAt,
		ConfigurationRevision: 7, Language: "en", Representation: "season_details",
		CacheState: cache, RevalidatedAt: revalidatedAt,
	}
	return library.CatalogueObservation{
		Series: library.ProviderRef{Provider: "tmdb", ID: "101"}, RequestedOrder: "tmdb_default",
		Enumeration: library.EnumerationComplete, Evidence: evidence,
		Episodes: []library.EpisodeObservation{
			{ProviderID: "201", Season: 2, Number: 3, Air: library.Air{
				Precision: library.AirDate, SourceDate: airDate, Evidence: evidence,
			}},
			{ProviderID: "202", Season: 2, Number: 4, Air: library.Air{
				Precision: library.AirUnknown, Evidence: evidence,
			}},
		},
	}
}

func (w *refreshWorld) admit(now int64, reacquire bool) (library.SeriesRefreshAdmission, error) {
	return w.lib.AdmitSeriesRefresh(context.Background(), library.SeriesAdmissionRequest{
		TitleID: w.titleID, Provider: "tmdb", ProviderID: "101", Order: "tmdb_default",
		SourceRef: refreshSourceRef, ConfigurationRevision: 7, Representation: "season_details",
		Reacquire: reacquire, Now: time.Unix(now, 0),
	})
}

func (w *refreshWorld) apply(admission library.SeriesRefreshAdmission, observation library.CatalogueObservation, now int64) (library.SeriesRefreshResult, error) {
	return w.lib.ApplySeriesRefresh(context.Background(), library.SeriesRefreshApply{
		Admission: admission, Observation: observation, RightsWindow: refreshWindow,
		Tier: metadata.SeriesTierContinuing, LocalCheckpoint: "local:due-1", Now: time.Unix(now, 0),
	})
}

func (w *refreshWorld) applyTier(admission library.SeriesRefreshAdmission, observation library.CatalogueObservation, tier metadata.SeriesRefreshTier, now int64) (library.SeriesRefreshResult, error) {
	return w.lib.ApplySeriesRefresh(context.Background(), library.SeriesRefreshApply{
		Admission: admission, Observation: observation, RightsWindow: refreshWindow,
		Tier: tier, LocalCheckpoint: "local:due-1", Now: time.Unix(now, 0),
	})
}

func (w *refreshWorld) exec(query string, args ...any) {
	w.t.Helper()
	if err := w.db.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(context.Background(), query, args...)
		return err
	}); err != nil {
		w.t.Fatalf("exec %q: %v", query, err)
	}
}

func (w *refreshWorld) installID() string {
	w.t.Helper()
	var id string
	if err := w.db.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(context.Background(), `SELECT install_id FROM installation WHERE id = 1`).Scan(&id)
	}); err != nil {
		w.t.Fatal(err)
	}
	return id
}

func (w *refreshWorld) seed() library.SeriesRefreshResult {
	w.t.Helper()
	admission, err := w.admit(refreshT0, true)
	if err != nil {
		w.t.Fatalf("admit: %v", err)
	}
	result, err := w.apply(admission, refreshObservation(string(metadata.CacheNetwork), refreshT0, 0), refreshT0)
	if err != nil {
		w.t.Fatalf("seed apply: %v", err)
	}
	return result
}

func wantDenial(t *testing.T, err error, code string) {
	t.Helper()
	var denial *library.SourceFieldDenial
	if !errors.Is(err, library.ErrSourceFieldDenied) || !errors.As(err, &denial) || denial.Code != code {
		t.Fatalf("denial = %v, want code %q", err, code)
	}
}

func TestSeriesRefresh(t *testing.T) {
	t.Run("accepts network observation and survives restart", func(t *testing.T) {
		w := newRefreshWorld(t)
		admission, err := w.admit(refreshT0, true)
		if err != nil {
			t.Fatalf("admit: %v", err)
		}
		result, err := w.apply(admission, refreshObservation(string(metadata.CacheNetwork), refreshT0, 0), refreshT0)
		if err != nil {
			t.Fatalf("apply: %v", err)
		}
		if result.Health.State != library.SourceCurrent || result.Health.LastAcceptedAt != refreshT0 {
			t.Fatalf("health = %+v", result.Health)
		}
		if result.Health.ExpiresAt <= refreshT0 || result.NextDueAt <= refreshT0 {
			t.Fatalf("window/due = %+v", result.Health)
		}
		stored, err := w.lib.ReadSeriesMetadata(context.Background(), w.titleID, time.Unix(refreshT0+60, 0))
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		if len(stored.Observation.Episodes) != 2 || stored.Health.State != library.SourceCurrent {
			t.Fatalf("stored = %+v", stored)
		}
		if err := w.db.Close(); err != nil {
			t.Fatal(err)
		}
		db, err := store.Open(context.Background(), w.path, store.Options{})
		if err != nil {
			t.Fatalf("reopen: %v", err)
		}
		t.Cleanup(func() { _ = db.Close() })
		w.db, w.lib = db, library.New(db)
		reopened, err := w.lib.ReadSeriesMetadata(context.Background(), w.titleID, time.Unix(refreshT0+120, 0))
		if err != nil {
			t.Fatalf("read after restart: %v", err)
		}
		if reopened.Observation.Evidence.SourceRef != refreshSourceRef {
			t.Fatalf("restarted observation = %+v", reopened.Observation)
		}
		due, err := w.lib.DueSeriesRefresh(context.Background(), result.NextDueAt-1, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(due) != 0 {
			t.Fatalf("title due before its checkpoint: %v", due)
		}
		due, err = w.lib.DueSeriesRefresh(context.Background(), result.NextDueAt, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(due) != 1 || due[0] != w.titleID {
			t.Fatalf("due at checkpoint = %v, want title %d", due, w.titleID)
		}
	})

	t.Run("expired 304 and hit cannot renew rights", func(t *testing.T) {
		w := newRefreshWorld(t)
		admission, err := w.admit(refreshT0, true)
		if err != nil {
			t.Fatal(err)
		}
		applied, err := w.lib.ApplySeriesRefresh(context.Background(), library.SeriesRefreshApply{
			Admission: admission, Observation: refreshObservation(string(metadata.CacheNetwork), refreshT0, 0),
			RightsWindow: 10 * time.Second, Tier: metadata.SeriesTierContinuing, Now: time.Unix(refreshT0, 0),
		})
		if err != nil {
			t.Fatal(err)
		}
		expiry := applied.Health.ExpiresAt
		late := expiry + 1
		if _, err := w.admit(late, false); !errors.Is(err, library.ErrSourceFieldDenied) {
			t.Fatalf("expired admission = %v, want source denial", err)
		}
		expiredAdmission, err := w.admit(refreshT0, true)
		if err != nil {
			t.Fatal(err)
		}
		revalidated := refreshObservation(string(metadata.CacheRevalidated), refreshT0, late)
		if _, err := w.apply(expiredAdmission, revalidated, late); !errors.Is(err, library.ErrSourceFieldDenied) {
			t.Fatalf("revalidated after expiry = %v, want source denial", err)
		}
		network := refreshObservation(string(metadata.CacheNetwork), late, 0)
		reacquired, err := w.admit(late, true)
		if err != nil {
			t.Fatal(err)
		}
		result, err := w.apply(reacquired, network, late)
		if err != nil {
			t.Fatalf("network reacquisition: %v", err)
		}
		if result.Health.ExpiresAt <= late {
			t.Fatalf("reacquired window = %+v", result.Health)
		}
	})

	t.Run("terminated unclassified and unknown headers withhold admit and read", func(t *testing.T) {
		cases := []struct {
			name   string
			sql    string
			reason string
		}{
			{"terminated", `UPDATE series_provider_link SET eligibility = 'terminated', eligibility_revision = eligibility_revision + 1 WHERE title_id = ?`, library.ReasonTerminated},
			{"unclassified", `UPDATE series_provider_link SET origin = 'unclassified', eligibility = 'unknown', eligibility_revision = eligibility_revision + 1 WHERE title_id = ?`, library.ReasonRightsUnknown},
			{"unknown eligibility", `UPDATE series_provider_link SET eligibility = 'unknown', eligibility_revision = eligibility_revision + 1 WHERE title_id = ?`, library.ReasonRightsUnknown},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				w := newRefreshWorld(t)
				w.seed()
				w.exec(c.sql, w.titleID)
				_, err := w.admit(refreshT0+1, true)
				wantDenial(t, err, c.reason)
				_, err = w.lib.ReadSeriesMetadata(context.Background(), w.titleID, time.Unix(refreshT0+1, 0))
				wantDenial(t, err, c.reason)
				var rows int
				if err := w.db.Read(context.Background(), func(tx *sql.Tx) error {
					return tx.QueryRowContext(context.Background(),
						`SELECT count(*) FROM series_metadata_observation WHERE title_id = ?`, w.titleID).Scan(&rows)
				}); err != nil {
					t.Fatal(err)
				}
				if rows == 0 {
					t.Fatal("withheld content was deleted")
				}
			})
		}
	})

	t.Run("HeaderOnlyAdmissionDenied", func(t *testing.T) {
		w := newRefreshWorld(t)
		w.seed()
		w.exec(`UPDATE series_provider_link SET eligibility = 'terminated',
			eligibility_revision = eligibility_revision + 1 WHERE title_id = ?`, w.titleID)
		w.exec(`UPDATE series_metadata_observation SET payload = '[]' WHERE title_id = ?`, w.titleID)
		if _, err := w.admit(refreshT0+1, true); err == nil {
			t.Fatal("admission passed a terminated header")
		}
		_, err := w.lib.ReadSeriesMetadata(context.Background(), w.titleID, time.Unix(refreshT0+1, 0))
		wantDenial(t, err, library.ReasonTerminated)
		if errors.Is(err, library.ErrSeriesPayload) {
			t.Fatal("payload error won over the header denial")
		}
		if err := w.db.Write(context.Background(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(context.Background(), `DELETE FROM series_metadata_observation WHERE title_id = ?`, w.titleID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		_, err = w.lib.ReadSeriesMetadata(context.Background(), w.titleID, time.Unix(refreshT0+1, 0))
		wantDenial(t, err, library.ReasonTerminated)
		if errors.Is(err, library.ErrSeriesPayload) || errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("deleted payload leaked past the header denial: %v", err)
		}

		held := newRefreshWorld(t)
		held.seed()
		admission, err := held.admit(refreshT0+1, true)
		if err != nil {
			t.Fatal(err)
		}
		held.exec(`UPDATE series_provider_link SET eligibility = 'terminated',
			eligibility_revision = eligibility_revision + 1 WHERE title_id = ?`, held.titleID)
		_, err = held.apply(admission, refreshObservation(string(metadata.CacheNetwork), refreshT0+1, 0), refreshT0+1)
		wantDenial(t, err, library.ReasonTerminated)
	})

	t.Run("clock rollback denies renewal", func(t *testing.T) {
		w := newRefreshWorld(t)
		w.seed()
		w.exec(`UPDATE metadata_source_clock SET high_water_utc = ? WHERE id = 1`, refreshT0+1000)
		if _, err := w.admit(refreshT0, true); !errors.Is(err, library.ErrSourceClockRollback) {
			t.Fatalf("clock rollback admission = %v, want ErrSourceClockRollback", err)
		}
	})

	t.Run("cas fields and held admission revocation", func(t *testing.T) {
		cases := []struct {
			name string
			sql  string
		}{
			{"admission reference", `UPDATE series_provider_link SET admission_ref = 'other' WHERE title_id = ?`},
			{"admission revision", `UPDATE series_provider_link SET admission_revision = admission_revision + 1 WHERE title_id = ?`},
			{"access digest", `UPDATE series_provider_link SET access_partition_digest = 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa' WHERE title_id = ?`},
			{"eligibility revision", `UPDATE series_provider_link SET eligibility_revision = eligibility_revision + 1 WHERE title_id = ?`},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				w := newRefreshWorld(t)
				w.seed()
				admission, err := w.admit(refreshT0+1, true)
				if err != nil {
					t.Fatal(err)
				}
				w.exec(c.sql, w.titleID)
				if _, err := w.apply(admission, refreshObservation(string(metadata.CacheNetwork), refreshT0+1, 0), refreshT0+1); !errors.Is(err, library.ErrSeriesRefreshStale) {
					t.Fatalf("mutated %s = %v, want stale", c.name, err)
				}
			})
		}

		t.Run("representation", func(t *testing.T) {
			w := newRefreshWorld(t)
			w.seed()
			admission, err := w.admit(refreshT0+1, true)
			if err != nil {
				t.Fatal(err)
			}
			observation := refreshObservation(string(metadata.CacheNetwork), refreshT0+1, 0)
			observation.Evidence.Representation = "other"
			if _, err := w.apply(admission, observation, refreshT0+1); !errors.Is(err, library.ErrSeriesEvidence) {
				t.Fatalf("representation mutation = %v, want ErrSeriesEvidence", err)
			}
		})

		w := newRefreshWorld(t)
		w.seed()
		admission, err := w.admit(refreshT0+1, true)
		if err != nil {
			t.Fatal(err)
		}
		w.exec(`UPDATE series_provider_link SET eligibility = 'terminated',
			eligibility_revision = eligibility_revision + 1 WHERE title_id = ?`, w.titleID)
		_, err = w.apply(admission, refreshObservation(string(metadata.CacheNetwork), refreshT0+1, 0), refreshT0+1)
		wantDenial(t, err, library.ReasonTerminated)
	})

	t.Run("stored read checks observation header before payload", func(t *testing.T) {
		w := newRefreshWorld(t)
		w.seed()
		w.exec(`UPDATE series_metadata_observation SET eligibility = 'expired',
			eligibility_revision = eligibility_revision + 1 WHERE title_id = ?`, w.titleID)
		_, err := w.lib.ReadSeriesMetadata(context.Background(), w.titleID, time.Unix(refreshT0+1, 0))
		wantDenial(t, err, library.ReasonExpired)
	})

	t.Run("restored database cannot renew an expired window", func(t *testing.T) {
		w := newRefreshWorld(t)
		admission, err := w.admit(refreshT0, true)
		if err != nil {
			t.Fatal(err)
		}
		applied, err := w.lib.ApplySeriesRefresh(context.Background(), library.SeriesRefreshApply{
			Admission: admission, Observation: refreshObservation(string(metadata.CacheNetwork), refreshT0, 0),
			RightsWindow: 10 * time.Second, Tier: metadata.SeriesTierContinuing, Now: time.Unix(refreshT0, 0),
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := w.db.Close(); err != nil {
			t.Fatal(err)
		}
		db, err := store.Open(context.Background(), w.path, store.Options{})
		if err != nil {
			t.Fatalf("reopen: %v", err)
		}
		t.Cleanup(func() { _ = db.Close() })
		w.db, w.lib = db, library.New(db)
		_, err = w.lib.ReadSeriesMetadata(context.Background(), w.titleID, time.Unix(applied.Health.ExpiresAt+1, 0))
		wantDenial(t, err, library.ReasonExpired)
	})

	t.Run("atomic rollback keeps accepted observation active and air", func(t *testing.T) {
		w := newRefreshWorld(t)
		w.seed()
		before, err := w.lib.ReadSeriesMetadata(context.Background(), w.titleID, time.Unix(refreshT0+1, 0))
		if err != nil {
			t.Fatal(err)
		}
		var beforeAir string
		if err := w.db.Read(context.Background(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(context.Background(),
				`SELECT air_source_date FROM episode WHERE title_id = ? AND season = 2 AND number = 3`, w.titleID).Scan(&beforeAir)
		}); err != nil {
			t.Fatal(err)
		}
		w.exec(fmt.Sprintf(`CREATE TRIGGER refresh_abort BEFORE INSERT ON episode_metadata_observation
			WHEN NEW.title_id = %d BEGIN SELECT RAISE(ABORT, 'refresh abort'); END`, w.titleID))
		admission, err := w.admit(refreshT0+1, true)
		if err != nil {
			t.Fatal(err)
		}
		changed := refreshObservationAt(string(metadata.CacheNetwork), refreshT0+1, 0, "2026-11-08")
		if _, err := w.apply(admission, changed, refreshT0+1); err == nil {
			t.Fatal("the injected failure did not abort the apply")
		}
		after, err := w.lib.ReadSeriesMetadata(context.Background(), w.titleID, time.Unix(refreshT0+1, 0))
		if err != nil {
			t.Fatalf("read after rollback: %v", err)
		}
		if before.ObservationID != after.ObservationID || before.ObservationRevision != after.ObservationRevision ||
			!reflect.DeepEqual(before.Health, after.Health) || !reflect.DeepEqual(before.Observation, after.Observation) {
			t.Fatalf("rollback changed accepted state:\nbefore %+v\nafter %+v", before, after)
		}
		var afterAir string
		if err := w.db.Read(context.Background(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(context.Background(),
				`SELECT air_source_date FROM episode WHERE title_id = ? AND season = 2 AND number = 3`, w.titleID).Scan(&afterAir)
		}); err != nil {
			t.Fatal(err)
		}
		if beforeAir != afterAir {
			t.Fatalf("episode air changed on rollback: %q -> %q", beforeAir, afterAir)
		}
	})

	t.Run("tier change updates health and due without moving authority or content", func(t *testing.T) {
		w := newRefreshWorld(t)
		first, err := w.applyTier(mustAdmit(t, w, refreshT0), refreshObservation(string(metadata.CacheNetwork), refreshT0, 0), metadata.SeriesTierContinuing, refreshT0)
		if err != nil {
			t.Fatal(err)
		}
		var selectedProvider, selectedOrder string
		if err := w.db.Read(context.Background(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(context.Background(),
				`SELECT selected_provider, selected_order FROM series_authority WHERE title_id = ?`, w.titleID).
				Scan(&selectedProvider, &selectedOrder)
		}); err != nil {
			t.Fatal(err)
		}
		second, err := w.applyTier(mustAdmit(t, w, refreshT0+1), refreshObservation(string(metadata.CacheNetwork), refreshT0+1, 0), metadata.SeriesTierNearAiring, refreshT0+1)
		if err != nil {
			t.Fatal(err)
		}
		if second.Tier != metadata.SeriesTierNearAiring || second.Health.Tier != string(metadata.SeriesTierNearAiring) {
			t.Fatalf("tier change = %+v", second)
		}
		if second.NextDueAt == first.NextDueAt {
			t.Fatalf("tier change left the due instant at %d", first.NextDueAt)
		}
		stored, err := w.lib.ReadSeriesMetadata(context.Background(), w.titleID, time.Unix(refreshT0+2, 0))
		if err != nil {
			t.Fatal(err)
		}
		if len(stored.Observation.Episodes) != 2 {
			t.Fatalf("content changed with the tier: %+v", stored.Observation)
		}
		var afterProvider, afterOrder string
		if err := w.db.Read(context.Background(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(context.Background(),
				`SELECT selected_provider, selected_order FROM series_authority WHERE title_id = ?`, w.titleID).
				Scan(&afterProvider, &afterOrder)
		}); err != nil {
			t.Fatal(err)
		}
		if selectedProvider != afterProvider || selectedOrder != afterOrder {
			t.Fatalf("authority moved: %s/%s -> %s/%s", selectedProvider, selectedOrder, afterProvider, afterOrder)
		}
	})

	t.Run("installation identity drives the integrated due", func(t *testing.T) {
		w := newRefreshWorld(t)
		installID := w.installID()
		result := w.seed()
		offset := metadata.SeriesInstallOffset(installID, w.titleID)
		want := metadata.NextSeriesRefreshDue(time.Unix(refreshT0, 0), time.Time{},
			metadata.SeriesTierContinuing, time.UTC, offset)
		if result.NextDueAt != want.Unix() {
			t.Fatalf("integrated due = %d, want %d from install seed %q", result.NextDueAt, want.Unix(), installID)
		}
		for _, tier := range []metadata.SeriesRefreshTier{
			metadata.SeriesTierNearAiring, metadata.SeriesTierContinuing, metadata.SeriesTierEnded,
		} {
			due := metadata.NextSeriesRefreshDue(time.Unix(refreshT0, 0), time.Time{}, tier, time.UTC, offset)
			if due.Unix() <= refreshT0 {
				t.Fatalf("%s due = %v", tier, due)
			}
		}
	})

	t.Run("stale evidence records failure without accepting content", func(t *testing.T) {
		w := newRefreshWorld(t)
		w.seed()
		before, err := w.lib.ReadSeriesMetadata(context.Background(), w.titleID, time.Unix(refreshT0+1, 0))
		if err != nil {
			t.Fatal(err)
		}
		admission := mustAdmit(t, w, refreshT0+1)
		_, err = w.apply(admission, refreshObservation(string(metadata.CacheStale), refreshT0, 0), refreshT0+1)
		if !errors.Is(err, library.ErrSeriesStaleSource) {
			t.Fatalf("stale apply = %v, want ErrSeriesStaleSource", err)
		}
		after, err := w.lib.ReadSeriesMetadata(context.Background(), w.titleID, time.Unix(refreshT0+2, 0))
		if err != nil {
			t.Fatalf("retained read: %v", err)
		}
		if before.ObservationID != after.ObservationID || !reflect.DeepEqual(before.Observation, after.Observation) {
			t.Fatal("stale evidence replaced accepted content")
		}
		if after.Health.State != library.SourceStale || after.Health.LastAcceptedAt != refreshT0 {
			t.Fatalf("stale health = %+v", after.Health)
		}
		var selectedProvider, selectedOrder string
		if err := w.db.Read(context.Background(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(context.Background(),
				`SELECT selected_provider, selected_order FROM series_authority WHERE title_id = ?`, w.titleID).
				Scan(&selectedProvider, &selectedOrder)
		}); err != nil {
			t.Fatal(err)
		}
		if selectedProvider != "tmdb" || selectedOrder != "tmdb_default" {
			t.Fatalf("stale evidence moved authority to %s/%s", selectedProvider, selectedOrder)
		}
	})

	t.Run("network body fetched before admission is refused", func(t *testing.T) {
		w := newRefreshWorld(t)
		w.seed()
		admission := mustAdmit(t, w, refreshT0+10)
		_, err := w.apply(admission, refreshObservation(string(metadata.CacheNetwork), refreshT0, 0), refreshT0+10)
		if !errors.Is(err, library.ErrSeriesEvidence) {
			t.Fatalf("pre-admission body = %v, want ErrSeriesEvidence", err)
		}
	})

	t.Run("observation binds admission and post-update eligibility revisions", func(t *testing.T) {
		w := newRefreshWorld(t)
		w.seed()
		var admissionRevision, eligibilityRevision int64
		if err := w.db.Read(context.Background(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(context.Background(), `
				SELECT admission_revision, eligibility_revision FROM series_metadata_observation
				WHERE title_id = ? ORDER BY id DESC LIMIT 1`, w.titleID).
				Scan(&admissionRevision, &eligibilityRevision)
		}); err != nil {
			t.Fatal(err)
		}
		if admissionRevision != refreshT0 {
			t.Fatalf("observation admission revision = %d, want %d", admissionRevision, refreshT0)
		}
		if eligibilityRevision != 2 {
			t.Fatalf("observation eligibility revision = %d, want the post-renewal revision 2", eligibilityRevision)
		}
	})

	t.Run("stored read binds the observation's exact provider link", func(t *testing.T) {
		w := newRefreshWorld(t)
		w.seed()
		w.exec(`UPDATE series_provider_link SET id = 1000 WHERE title_id = ? AND provider_id = '101'`, w.titleID)
		w.exec(`INSERT INTO series_provider_link
			(id, revision, title_id, provider, provider_id, verified_at, payload, origin,
			 admission_ref, admission_revision, access_partition_digest, configuration_revision,
			 eligibility, eligibility_revision, acquired_at, expires_at)
			VALUES (1, 1, ?, 'tmdb', '999', ?, '{}', 'source', 'old-ref', ?, NULL, 7,
			 'terminated', 1, ?, ?)`,
			w.titleID, refreshT0, refreshT0, refreshT0, refreshT0+int64(refreshWindow/time.Second))
		if _, err := w.lib.ReadSeriesMetadata(context.Background(), w.titleID, time.Unix(refreshT0+1, 0)); err != nil {
			t.Fatalf("exact admission link was not selected: %v", err)
		}
		w.exec(`UPDATE series_provider_link SET eligibility = 'terminated',
			eligibility_revision = eligibility_revision + 1 WHERE id = 1000 AND title_id = ?`, w.titleID)
		w.exec(`UPDATE series_provider_link SET eligibility = 'current',
			eligibility_revision = eligibility_revision + 1 WHERE id = 1 AND title_id = ?`, w.titleID)
		_, err := w.lib.ReadSeriesMetadata(context.Background(), w.titleID, time.Unix(refreshT0+1, 0))
		wantDenial(t, err, library.ReasonTerminated)
	})

	t.Run("default tier uses any episode in the window", func(t *testing.T) {
		near := newRefreshWorld(t)
		nearAir := time.Unix(refreshT0, 0).UTC().Format("2006-01-02")
		nearAdmission := mustAdmit(t, near, refreshT0)
		nearResult, err := near.lib.ApplySeriesRefresh(context.Background(), library.SeriesRefreshApply{
			Admission: nearAdmission, Observation: refreshObservationAt(string(metadata.CacheNetwork), refreshT0, 0, nearAir),
			RightsWindow: refreshWindow, LocalCheckpoint: "local:due-1", Now: time.Unix(refreshT0, 0),
		})
		if err != nil {
			t.Fatal(err)
		}
		if nearResult.Tier != metadata.SeriesTierNearAiring {
			t.Fatalf("default near tier = %q", nearResult.Tier)
		}
		far := newRefreshWorld(t)
		farAdmission := mustAdmit(t, far, refreshT0)
		farResult, err := far.lib.ApplySeriesRefresh(context.Background(), library.SeriesRefreshApply{
			Admission: farAdmission, Observation: refreshObservationAt(string(metadata.CacheNetwork), refreshT0, 0, "2020-01-01"),
			RightsWindow: refreshWindow, LocalCheckpoint: "local:due-1", Now: time.Unix(refreshT0, 0),
		})
		if err != nil {
			t.Fatal(err)
		}
		if farResult.Tier != metadata.SeriesTierContinuing {
			t.Fatalf("default far tier = %q", farResult.Tier)
		}
	})

	t.Run("consecutive applies keep exact cadence", func(t *testing.T) {
		daily := newRefreshWorld(t)
		first := mustApplyTier(t, daily, metadata.SeriesTierNearAiring, refreshT0)
		second := mustApplyTier(t, daily, metadata.SeriesTierNearAiring, refreshT0+86400)
		if second.NextDueAt-first.NextDueAt != 86400 {
			t.Fatalf("daily cadence = %d seconds, want 86400", second.NextDueAt-first.NextDueAt)
		}
		weekly := newRefreshWorld(t)
		first = mustApplyTier(t, weekly, metadata.SeriesTierContinuing, refreshT0)
		second = mustApplyTier(t, weekly, metadata.SeriesTierContinuing, refreshT0+7*86400)
		if second.NextDueAt-first.NextDueAt != 7*86400 {
			t.Fatalf("weekly cadence = %d seconds, want %d", second.NextDueAt-first.NextDueAt, 7*86400)
		}
	})

	t.Run("authority and configuration revisions fail CAS", func(t *testing.T) {
		authority := newRefreshWorld(t)
		authority.seed()
		admission := mustAdmit(t, authority, refreshT0+1)
		authority.exec(`UPDATE series_authority SET revision = revision + 1 WHERE title_id = ?`, authority.titleID)
		if _, err := authority.apply(admission, refreshObservation(string(metadata.CacheNetwork), refreshT0+1, 0), refreshT0+1); !errors.Is(err, library.ErrSeriesRefreshStale) {
			t.Fatalf("authority revision mutation = %v, want stale", err)
		}
		config := newRefreshWorld(t)
		config.seed()
		admission = mustAdmit(t, config, refreshT0+1)
		config.exec(`UPDATE series_provider_link SET configuration_revision = 8 WHERE title_id = ?`, config.titleID)
		if _, err := config.apply(admission, refreshObservation(string(metadata.CacheNetwork), refreshT0+1, 0), refreshT0+1); !errors.Is(err, library.ErrSeriesRefreshStale) {
			t.Fatalf("configuration mutation = %v, want stale", err)
		}
	})

	t.Run("failure checkpoint CAS and future retry", func(t *testing.T) {
		w := newRefreshWorld(t)
		result := w.seed()
		if _, err := w.lib.RecordSeriesRefreshFailure(context.Background(), w.titleID, result.AuthorityRevision+5,
			library.SourceStale, "provider_timeout", refreshT0+60, refreshT0+1); !errors.Is(err, library.ErrSeriesRefreshStale) {
			t.Fatalf("stale failure checkpoint = %v, want stale", err)
		}
		if _, err := w.lib.RecordSeriesRefreshFailure(context.Background(), w.titleID, result.AuthorityRevision,
			library.SourceStale, "provider_timeout", refreshT0+1, refreshT0+1); !errors.Is(err, library.ErrInvalidInput) {
			t.Fatalf("retry at now = %v, want invalid input", err)
		}
	})

	t.Run("partial observation keeps its reason", func(t *testing.T) {
		w := newRefreshWorld(t)
		w.seed()
		observation := refreshObservation(string(metadata.CacheNetwork), refreshT0+1, 0)
		observation.Enumeration = library.EnumerationPartial
		result, err := w.apply(mustAdmit(t, w, refreshT0+1), observation, refreshT0+1)
		if err != nil {
			t.Fatal(err)
		}
		if !result.Partial || result.Health.State != library.SourcePartial || result.Health.Reason != "partial_observation" {
			t.Fatalf("partial result = %+v", result)
		}
	})

	t.Run("apply rejects a feed checkpoint", func(t *testing.T) {
		w := newRefreshWorld(t)
		w.seed()
		admission := mustAdmit(t, w, refreshT0+1)
		_, err := w.lib.ApplySeriesRefresh(context.Background(), library.SeriesRefreshApply{
			Admission: admission, Observation: refreshObservation(string(metadata.CacheNetwork), refreshT0+1, 0),
			RightsWindow: refreshWindow, LocalCheckpoint: "local:due-1",
			FeedCheckpoint: &metadata.SeriesFeedCheckpoint{Kind: "tmdb.changed", Token: "t1"},
			Now:            time.Unix(refreshT0+1, 0),
		})
		if !errors.Is(err, metadata.ErrSeriesFeedUnsupported) {
			t.Fatalf("apply feed checkpoint = %v, want unsupported", err)
		}
	})

	t.Run("unsupported feed refusal writes nothing", func(t *testing.T) {
		w := newRefreshWorld(t)
		w.seed()
		before, err := w.lib.ReadSeriesMetadata(context.Background(), w.titleID, time.Unix(refreshT0+1, 0))
		if err != nil {
			t.Fatal(err)
		}
		err = w.lib.AdvanceSeriesFeedCheckpoint(context.Background(), w.titleID, 1,
			metadata.SeriesFeedCheckpoint{Kind: "tmdb.changed", Token: "t1"})
		if !errors.Is(err, metadata.ErrSeriesFeedUnsupported) {
			t.Fatalf("feed checkpoint = %v, want unsupported", err)
		}
		after, err := w.lib.ReadSeriesMetadata(context.Background(), w.titleID, time.Unix(refreshT0+1, 0))
		if err != nil {
			t.Fatal(err)
		}
		if before.ObservationID != after.ObservationID || !reflect.DeepEqual(before.Health, after.Health) {
			t.Fatalf("feed refusal wrote state: before %+v after %+v", before, after)
		}
	})
}

func mustAdmit(t *testing.T, w *refreshWorld, now int64) library.SeriesRefreshAdmission {
	t.Helper()
	admission, err := w.admit(now, true)
	if err != nil {
		t.Fatal(err)
	}
	return admission
}

func mustApplyTier(t *testing.T, w *refreshWorld, tier metadata.SeriesRefreshTier, now int64) library.SeriesRefreshResult {
	t.Helper()
	result, err := w.applyTier(mustAdmit(t, w, now), refreshObservation(string(metadata.CacheNetwork), now, 0), tier, now)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestSeriesRefreshOutageAndReturn(t *testing.T) {
	w := newRefreshWorld(t)
	w.seed()
	before, err := w.lib.ReadSeriesMetadata(context.Background(), w.titleID, time.Unix(refreshT0+1, 0))
	if err != nil {
		t.Fatal(err)
	}
	health, err := w.lib.RecordSeriesRefreshFailure(context.Background(), w.titleID, before.Health.AuthorityRevision,
		library.SourceStale, "provider_timeout", refreshT0+60, refreshT0+1)
	if err != nil {
		t.Fatal(err)
	}
	if health.LastAcceptedAt != refreshT0 || health.State != library.SourceStale {
		t.Fatalf("failure health = %+v", health)
	}
	retained, err := w.lib.ReadSeriesMetadata(context.Background(), w.titleID, time.Unix(refreshT0+2, 0))
	if err != nil {
		t.Fatalf("retained read: %v", err)
	}
	if !reflect.DeepEqual(retained.Observation, before.Observation) {
		t.Fatal("outage changed accepted content")
	}
	if retained.Health.State != library.SourceStale {
		t.Fatalf("retained health = %+v", retained.Health)
	}
	returned, err := w.apply(mustAdmit(t, w, refreshT0+60), refreshObservation(string(metadata.CacheNetwork), refreshT0+60, 0), refreshT0+60)
	if err != nil {
		t.Fatalf("return: %v", err)
	}
	if returned.Health.State != library.SourceCurrent || returned.Health.LastAcceptedAt != refreshT0+60 {
		t.Fatalf("return health = %+v", returned.Health)
	}
}

func TestSeriesRefreshTiersAndCheckpoint(t *testing.T) {
	w := newRefreshWorld(t)
	result, err := w.applyTier(mustAdmit(t, w, refreshT0), refreshObservation(string(metadata.CacheNetwork), refreshT0, 0), metadata.SeriesTierEnded, refreshT0)
	if err != nil {
		t.Fatal(err)
	}
	if result.Tier != metadata.SeriesTierEnded || result.Health.Tier != string(metadata.SeriesTierEnded) {
		t.Fatalf("ended tier = %+v", result)
	}
	if result.NextDueAt <= refreshT0 || result.NextDueAt-refreshT0 > int64(32*24*time.Hour/time.Second) {
		t.Fatalf("ended due = %d", result.NextDueAt)
	}
	failure, err := w.lib.RecordSeriesRefreshFailure(context.Background(), w.titleID, result.AuthorityRevision,
		library.SourceStale, "provider_timeout", refreshT0+3600, refreshT0+60)
	if err != nil {
		t.Fatal(err)
	}
	if failure.State != library.SourceStale || failure.LastAcceptedAt != refreshT0 || failure.RetryAt != refreshT0+3600 {
		t.Fatalf("failure health = %+v", failure)
	}
	due, err := w.lib.DueSeriesRefresh(context.Background(), refreshT0+3600, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 1 || due[0] != w.titleID {
		t.Fatalf("due after failure = %v", due)
	}
}
