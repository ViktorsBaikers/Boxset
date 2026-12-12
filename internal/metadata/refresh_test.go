package metadata

import (
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// TestRefreshRefusesMissingIdentity proves refresh reads a NULL metadata_id as
// an absent TMDB identity and refuses without a scan error or a provider call.
func TestRefreshRefusesMissingIdentity(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(t.Context(), filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var titleID int64
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(t.Context(), `INSERT INTO title (metadata_id, kind, name) VALUES (NULL, 'movie', 'The Matrix')`)
		if err != nil {
			return err
		}
		titleID, err = res.LastInsertId()
		return err
	}); err != nil {
		t.Fatal(err)
	}
	c := NewClient(db, nil, secret.New(db, dir), Config{})
	if err := c.Refresh(t.Context(), titleID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("refresh of a NULL identity = %v, want ErrNotFound", err)
	}
}

// refreshClock is the mutable proof clock every metadata refresh test shares.
type refreshClock struct{ at time.Time }

func (c *refreshClock) Now() time.Time { return c.at }

// refreshFixture is one real store, a loopback provider and a mutable clock.
type refreshFixture struct {
	db    *store.DB
	path  string
	clock *refreshClock
	calls atomic.Int64
	// during runs while the provider response is served, so a test can move the
	// accepted row between the refresh's read and its writer.
	during func()
}

func newRefreshFixture(t *testing.T) *refreshFixture {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "boxset.db")
	db, err := store.Open(t.Context(), path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return &refreshFixture{db: db, path: path, clock: &refreshClock{at: time.Unix(1_800_000_000, 0)}}
}

func (f *refreshFixture) client(t *testing.T, status int, payload string) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		if f.during != nil {
			f.during()
		}
		w.WriteHeader(status)
		if status == http.StatusOK {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(payload))
		}
	}))
	t.Cleanup(srv.Close)
	return NewClient(f.db, testTransport(t, nil), secret.New(f.db, filepath.Dir(f.path)), Config{
		EnvKey: testKey, BaseURL: srv.URL, Now: f.clock.Now,
	})
}

func (f *refreshFixture) movie(t *testing.T) int64 {
	t.Helper()
	var id int64
	if err := f.db.Write(t.Context(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(t.Context(), `INSERT INTO title (metadata_id, kind, name, metadata_state, poster_path)
			VALUES ('tmdb:603', 'movie', 'The Matrix', 'known', '/old.jpg')`)
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

const moviePayload = `{"id":603,"title":"The Matrix","overview":"A hacker.","poster_path":"/p.jpg","release_date":"1999-03-30"}`

func TestRefresh(t *testing.T) {
	t.Run("stale_flag_boundary_and_outage", func(t *testing.T) {
		f := newRefreshFixture(t)
		id := f.movie(t)
		client := f.client(t, http.StatusOK, moviePayload)
		result, err := client.RefreshMovie(t.Context(), MovieRefreshRequest{TitleID: id})
		if err != nil {
			t.Fatal(err)
		}
		if result.State != "known" || result.Eligibility != "current" || result.ExpiresAt <= result.RefreshedAt {
			t.Fatalf("accepted refresh = %+v", result)
		}

		before := f.calls.Load()
		client = f.client(t, http.StatusInternalServerError, "")
		if _, err := client.RefreshMovie(t.Context(), MovieRefreshRequest{TitleID: id}); !errors.Is(err, ErrProvider) {
			t.Fatalf("outage refresh = %v, want provider_error", err)
		}
		if f.calls.Load() <= before {
			t.Fatal("outage refresh did not attempt the provider")
		}
		var state, name, poster string
		if err := f.db.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(t.Context(), `SELECT metadata_state, name, poster_path FROM title WHERE id = ?`, id).
				Scan(&state, &name, &poster)
		}); err != nil {
			t.Fatal(err)
		}
		if state != "stale" || name != "The Matrix" || poster != "/p.jpg" {
			t.Fatalf("after outage state=%q name=%q poster=%q", state, name, poster)
		}
		if obs, err := client.ObserveMovie(t.Context(), id); err != nil || !obs.Eligible || obs.Reason != "" {
			t.Fatalf("stale in-window content eligible=%v reason=%q err=%v", obs.Eligible, obs.Reason, err)
		}
		t.Logf("REFRESH-PASS stale preserved name=%q poster=%q window=%ds", name, poster, result.ExpiresAt-result.RefreshedAt)
	})

	t.Run("current_success_clears_stale", func(t *testing.T) {
		f := newRefreshFixture(t)
		id := f.movie(t)
		broken := f.client(t, http.StatusInternalServerError, "")
		if _, err := broken.RefreshMovie(t.Context(), MovieRefreshRequest{TitleID: id}); !errors.Is(err, ErrProvider) {
			t.Fatalf("outage = %v", err)
		}
		good := f.client(t, http.StatusOK, moviePayload)
		result, err := good.RefreshMovie(t.Context(), MovieRefreshRequest{TitleID: id})
		if err != nil {
			t.Fatal(err)
		}
		if result.State != "known" {
			t.Fatalf("recovered state = %q", result.State)
		}
	})

	t.Run("stale_flag_survives_restart_restore", func(t *testing.T) {
		f := newRefreshFixture(t)
		id := f.movie(t)
		broken := f.client(t, http.StatusInternalServerError, "")
		if _, err := broken.RefreshMovie(t.Context(), MovieRefreshRequest{TitleID: id}); !errors.Is(err, ErrProvider) {
			t.Fatalf("outage = %v", err)
		}
		restarted, err := store.Open(t.Context(), f.path, store.Options{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = restarted.Close() })
		reader := NewClient(restarted, nil, secret.New(restarted, filepath.Dir(f.path)), Config{EnvKey: testKey, Now: f.clock.Now})
		var state string
		if err := restarted.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(t.Context(), `SELECT metadata_state FROM title WHERE id = ?`, id).Scan(&state)
		}); err != nil {
			t.Fatal(err)
		}
		if state != "stale" {
			t.Fatalf("restart state = %q, want stale", state)
		}
		if obs, err := reader.ObserveMovie(t.Context(), id); err != nil || !obs.Eligible {
			t.Fatalf("in-window restart eligible=%v err=%v", obs.Eligible, err)
		}
	})

	t.Run("rights_expiry_boundary_withholds_fields_and_cache", func(t *testing.T) {
		f := newRefreshFixture(t)
		id := f.movie(t)
		client := f.client(t, http.StatusOK, moviePayload)
		result, err := client.RefreshMovie(t.Context(), MovieRefreshRequest{TitleID: id})
		if err != nil {
			t.Fatal(err)
		}
		if err := f.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `UPDATE title SET backdrop_path = '/b.jpg' WHERE id = ?`, id)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		f.clock.at = time.Unix(result.ExpiresAt-1, 0)
		if obs, err := client.ObserveMovie(t.Context(), id); err != nil || !obs.Eligible {
			t.Fatalf("one tick before expiry eligible=%v err=%v", obs.Eligible, err)
		}
		f.clock.at = time.Unix(result.ExpiresAt, 0)
		if obs, err := client.ObserveMovie(t.Context(), id); err != nil || obs.Eligible || obs.Reason != "rights_unavailable" {
			t.Fatalf("at expiry eligible=%v reason=%q err=%v", obs.Eligible, obs.Reason, err)
		}
		before := f.calls.Load()
		if _, err := client.RefreshMovie(t.Context(), MovieRefreshRequest{TitleID: id}); !errors.Is(err, ErrRightsUnavailable) {
			t.Fatalf("expired refresh = %v, want rights_unavailable", err)
		}
		if f.calls.Load() != before {
			t.Fatal("expired refresh reached the provider")
		}
		var state, poster, backdrop, overview string
		var year sql.NullInt64
		if err := f.db.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(t.Context(), `SELECT metadata_state, poster_path, backdrop_path, overview, year FROM title WHERE id = ?`, id).
				Scan(&state, &poster, &backdrop, &overview, &year)
		}); err != nil {
			t.Fatal(err)
		}
		if state != "unavailable" || poster != "" || backdrop != "" || overview != "" || year.Valid {
			t.Fatalf("expired projection state=%q poster=%q backdrop=%q overview=%q year=%v", state, poster, backdrop, overview, year)
		}
		restarted := NewClient(f.db, nil, secret.New(f.db, filepath.Dir(f.path)), Config{EnvKey: testKey, Now: f.clock.Now})
		if obs, err := restarted.ObserveMovie(t.Context(), id); err != nil || obs.Eligible {
			t.Fatalf("restart revived expired rights: eligible=%v err=%v", obs.Eligible, err)
		}
	})

	t.Run("cas_race_refuses_stale_response", func(t *testing.T) {
		f := newRefreshFixture(t)
		id := f.movie(t)
		client := f.client(t, http.StatusOK, moviePayload)
		first, err := client.RefreshMovie(t.Context(), MovieRefreshRequest{TitleID: id})
		if err != nil {
			t.Fatal(err)
		}
		f.during = func() {
			f.during = nil
			if err := f.db.Write(t.Context(), func(tx *sql.Tx) error {
				return SetMetadataState(t.Context(), tx, id, "stale")
			}); err != nil {
				t.Error(err)
			}
		}
		if _, err := client.RefreshMovie(t.Context(), MovieRefreshRequest{TitleID: id, ExpectedRevision: first.Revision}); !errors.Is(err, ErrStaleRefresh) {
			t.Fatalf("raced refresh = %v, want stale_refresh", err)
		}
		var state string
		if err := f.db.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(t.Context(), `SELECT metadata_state FROM title WHERE id = ?`, id).Scan(&state)
		}); err != nil {
			t.Fatal(err)
		}
		if state != "stale" {
			t.Fatalf("stale response overwrote state %q", state)
		}
	})

	t.Run("window_is_exactly_six_months_on_accept_and_renew", func(t *testing.T) {
		f := newRefreshFixture(t)
		id := f.movie(t)
		client := f.client(t, http.StatusOK, moviePayload)
		first, err := client.RefreshMovie(t.Context(), MovieRefreshRequest{TitleID: id})
		if err != nil {
			t.Fatal(err)
		}
		// The admitted source window is the six-month contract bound, not the
		// production constant compared to itself.
		const wantWindow = int64(180 * 24 * 60 * 60)
		if first.ExpiresAt-first.RefreshedAt != wantWindow {
			t.Fatalf("accepted window = %d, want %d", first.ExpiresAt-first.RefreshedAt, wantWindow)
		}
		f.clock.at = f.clock.at.Add(24 * time.Hour)
		renewed, err := client.RefreshMovie(t.Context(), MovieRefreshRequest{TitleID: id, ExpectedRevision: first.Revision})
		if err != nil {
			t.Fatal(err)
		}
		if renewed.ExpiresAt-renewed.RefreshedAt != wantWindow {
			t.Fatalf("renewed window = %d, want %d", renewed.ExpiresAt-renewed.RefreshedAt, wantWindow)
		}
		if renewed.RefreshedAt <= first.RefreshedAt {
			t.Fatalf("renewal did not advance acquired_at: %d -> %d", first.RefreshedAt, renewed.RefreshedAt)
		}
		var highWater int64
		if err := f.db.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(t.Context(), `SELECT high_water_utc FROM metadata_source_clock WHERE id = 1`).Scan(&highWater)
		}); err != nil {
			t.Fatal(err)
		}
		if highWater != renewed.RefreshedAt {
			t.Fatalf("high water = %d, want the accepted refreshedAt %d", highWater, renewed.RefreshedAt)
		}
		f.clock.at = f.clock.at.Add(-time.Hour)
		if _, err := client.RefreshMovie(t.Context(), MovieRefreshRequest{TitleID: id}); !errors.Is(err, ErrRightsUnavailable) {
			t.Fatalf("refresh behind the floor = %v, want rights_unavailable", err)
		}
		if err := f.db.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(t.Context(), `SELECT high_water_utc FROM metadata_source_clock WHERE id = 1`).Scan(&highWater)
		}); err != nil {
			t.Fatal(err)
		}
		if highWater != renewed.RefreshedAt {
			t.Fatalf("a later write lowered the floor to %d, want %d", highWater, renewed.RefreshedAt)
		}
	})

	t.Run("outage_and_expiry_refuse_a_moved_revision", func(t *testing.T) {
		t.Run("outage", func(t *testing.T) {
			f := newRefreshFixture(t)
			id := f.movie(t)
			client := f.client(t, http.StatusOK, moviePayload)
			first, err := client.RefreshMovie(t.Context(), MovieRefreshRequest{TitleID: id})
			if err != nil {
				t.Fatal(err)
			}
			f.during = func() {
				f.during = nil
				if err := f.db.Write(t.Context(), func(tx *sql.Tx) error {
					_, err := tx.ExecContext(t.Context(), `UPDATE title SET metadata_state = 'unavailable', revision = revision + 1 WHERE id = ?`, id)
					return err
				}); err != nil {
					t.Error(err)
				}
			}
			broken := f.client(t, http.StatusInternalServerError, "")
			_, err = broken.RefreshMovie(t.Context(), MovieRefreshRequest{TitleID: id, ExpectedRevision: first.Revision})
			if !errors.Is(err, ErrStaleRefresh) {
				t.Fatalf("raced outage = %v, want stale_refresh", err)
			}
			var state string
			if err := f.db.Read(t.Context(), func(tx *sql.Tx) error {
				return tx.QueryRowContext(t.Context(), `SELECT metadata_state FROM title WHERE id = ?`, id).Scan(&state)
			}); err != nil {
				t.Fatal(err)
			}
			if state != "unavailable" {
				t.Fatalf("raced outage overwrote the newer state %q", state)
			}
		})
		t.Run("expiry", func(t *testing.T) {
			f := newRefreshFixture(t)
			id := f.movie(t)
			client := f.client(t, http.StatusOK, moviePayload)
			first, err := client.RefreshMovie(t.Context(), MovieRefreshRequest{TitleID: id})
			if err != nil {
				t.Fatal(err)
			}
			var observationID int64
			if err := f.db.Read(t.Context(), func(tx *sql.Tx) error {
				return tx.QueryRowContext(t.Context(), `SELECT id FROM metadata_title_observation
					WHERE title_id = ? AND field = 'metadata_id' ORDER BY id DESC LIMIT 1`, id).Scan(&observationID)
			}); err != nil {
				t.Fatal(err)
			}
			if err := f.db.Write(t.Context(), func(tx *sql.Tx) error {
				return SetMetadataState(t.Context(), tx, id, "known")
			}); err != nil {
				t.Fatal(err)
			}
			if err := client.expire(t.Context(), id, observationID, first.Revision); !errors.Is(err, ErrStaleRefresh) {
				t.Fatalf("raced expiry = %v, want stale_refresh", err)
			}
			var name, poster, eligibility string
			if err := f.db.Read(t.Context(), func(tx *sql.Tx) error {
				if err := tx.QueryRowContext(t.Context(), `SELECT name, poster_path FROM title WHERE id = ?`, id).Scan(&name, &poster); err != nil {
					return err
				}
				return tx.QueryRowContext(t.Context(), `SELECT eligibility FROM metadata_title_observation WHERE id = ?`, observationID).Scan(&eligibility)
			}); err != nil {
				t.Fatal(err)
			}
			if name != "The Matrix" || poster != "/p.jpg" || eligibility != "current" {
				t.Fatalf("raced expiry revoked newer rows name=%q poster=%q eligibility=%q", name, poster, eligibility)
			}
		})
	})

	t.Run("clock_floor_and_missing_window_refuse_to_serve", func(t *testing.T) {
		f := newRefreshFixture(t)
		id := f.movie(t)
		client := f.client(t, http.StatusOK, moviePayload)
		if _, err := client.RefreshMovie(t.Context(), MovieRefreshRequest{TitleID: id}); err != nil {
			t.Fatal(err)
		}
		if err := f.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `INSERT INTO metadata_source_clock (id, revision, high_water_utc)
				VALUES (1, 1, ?) ON CONFLICT (id) DO UPDATE SET high_water_utc = excluded.high_water_utc`,
				f.clock.at.Add(time.Hour).Unix())
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if obs, err := client.ObserveMovie(t.Context(), id); err != nil || obs.Eligible || obs.Reason != "rights_unavailable" {
			t.Fatalf("clock behind floor eligible=%v reason=%q err=%v", obs.Eligible, obs.Reason, err)
		}
		if err := f.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `UPDATE metadata_source_clock SET high_water_utc = 0 WHERE id = 1`)
			if err != nil {
				return err
			}
			_, err = tx.ExecContext(t.Context(), `UPDATE metadata_title_observation SET expires_at = NULL WHERE title_id = ?`, id)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if obs, err := client.ObserveMovie(t.Context(), id); err != nil || obs.Eligible || obs.Reason != "rights_unavailable" {
			t.Fatalf("windowless observation eligible=%v reason=%q err=%v", obs.Eligible, obs.Reason, err)
		}
	})

	t.Run("expire_refuses_an_independent_observation", func(t *testing.T) {
		f := newRefreshFixture(t)
		var id, observationID, revision int64
		if err := f.db.Write(t.Context(), func(tx *sql.Tx) error {
			res, err := tx.ExecContext(t.Context(), `INSERT INTO title (metadata_id, kind, name, metadata_state, poster_path)
				VALUES ('tmdb:603', 'movie', 'The Matrix', 'known', '/poster.jpg')`)
			if err != nil {
				return err
			}
			if id, err = res.LastInsertId(); err != nil {
				return err
			}
			if err := tx.QueryRowContext(t.Context(), `SELECT revision FROM title WHERE id = ?`, id).Scan(&revision); err != nil {
				return err
			}
			res, err = tx.ExecContext(t.Context(), `INSERT INTO metadata_title_observation
				(revision, title_id, field, fact, source_context, eligibility, eligibility_revision,
				 acquired_at, expires_at, origin, admission_ref, configuration_revision)
				VALUES (1, ?, 'metadata_id', '{"state":"known","value":"tmdb:603","source":"tmdb"}',
				 '{"provider":"tmdb","endpoint":"movie","representation":"tmdb.movie.v1","configurationRevision":1}',
				 'expired', 1, 1, 2, 'independent', 'tmdb.movie', 1)`, id)
			if err != nil {
				return err
			}
			observationID, err = res.LastInsertId()
			return err
		}); err != nil {
			t.Fatal(err)
		}
		client := NewClient(f.db, nil, nil, Config{Now: f.clock.Now})
		if err := client.expire(t.Context(), id, observationID, revision); !errors.Is(err, ErrRightsUnavailable) {
			t.Fatalf("independent expiry = %v, want rights_unavailable", err)
		}
		var eligibility, name string
		if err := f.db.Read(t.Context(), func(tx *sql.Tx) error {
			if err := tx.QueryRowContext(t.Context(), `SELECT eligibility FROM metadata_title_observation WHERE id = ?`, observationID).Scan(&eligibility); err != nil {
				return err
			}
			return tx.QueryRowContext(t.Context(), `SELECT name FROM title WHERE id = ?`, id).Scan(&name)
		}); err != nil {
			t.Fatal(err)
		}
		if eligibility != "expired" || name != "The Matrix" {
			t.Fatalf("independent expiry changed rows eligibility=%q name=%q", eligibility, name)
		}
	})

	t.Run("configuration_and_representation_bind_the_writer", func(t *testing.T) {
		f := newRefreshFixture(t)
		id := f.movie(t)
		client := f.client(t, http.StatusOK, moviePayload)
		if _, err := client.RefreshMovie(t.Context(), MovieRefreshRequest{TitleID: id}); err != nil {
			t.Fatal(err)
		}
		if _, err := client.RefreshMovie(t.Context(), MovieRefreshRequest{
			TitleID: id, ExpectedConfiguration: DefaultConfigurationRevision, ExpectedRepresentation: MovieRepresentation,
		}); err != nil {
			t.Fatalf("matching binding refresh = %v", err)
		}
		if _, err := client.RefreshMovie(t.Context(), MovieRefreshRequest{
			TitleID: id, ExpectedConfiguration: DefaultConfigurationRevision + 1, ExpectedRepresentation: MovieRepresentation,
		}); !errors.Is(err, ErrStaleRefresh) {
			t.Fatalf("foreign configuration = %v, want stale_refresh", err)
		}
		if _, err := client.RefreshMovie(t.Context(), MovieRefreshRequest{
			TitleID: id, ExpectedConfiguration: DefaultConfigurationRevision, ExpectedRepresentation: "tmdb.other",
		}); !errors.Is(err, ErrStaleRefresh) {
			t.Fatalf("foreign representation = %v, want stale_refresh", err)
		}
	})

	t.Run("page_eligibility_follows_expiry_and_restore", func(t *testing.T) {
		f := newRefreshFixture(t)
		id := f.movie(t)
		client := f.client(t, http.StatusOK, moviePayload)
		before, err := client.MovieEligibility(t.Context(), []int64{id})
		if err != nil || before[id] != "" {
			t.Fatalf("eligibility without a selected observation = %v err=%v", before, err)
		}
		accepted, err := client.RefreshMovie(t.Context(), MovieRefreshRequest{TitleID: id})
		if err != nil {
			t.Fatal(err)
		}
		f.clock.at = time.Unix(accepted.ExpiresAt, 0)
		eligible, err := client.MovieEligibility(t.Context(), []int64{id})
		if err != nil {
			t.Fatal(err)
		}
		if eligible[id] != "rights_unavailable" {
			t.Fatalf("eligibility after expiry = %v", eligible)
		}
		f.clock.at = time.Unix(accepted.ExpiresAt-1, 0)
		eligible, err = client.MovieEligibility(t.Context(), []int64{id})
		if err != nil || eligible[id] != "" {
			t.Fatalf("eligibility before expiry = %v err=%v", eligible, err)
		}
	})

	t.Run("expired_observation_requires_valid_access_to_reacquire", func(t *testing.T) {
		f := newRefreshFixture(t)
		id := f.movie(t)
		good := f.client(t, http.StatusOK, moviePayload)
		accepted, err := good.RefreshMovie(t.Context(), MovieRefreshRequest{TitleID: id})
		if err != nil {
			t.Fatal(err)
		}
		f.clock.at = time.Unix(accepted.ExpiresAt, 0)
		if _, err := good.RefreshMovie(t.Context(), MovieRefreshRequest{TitleID: id}); !errors.Is(err, ErrRightsUnavailable) {
			t.Fatalf("at-boundary refresh = %v, want rights_unavailable", err)
		}

		before := f.calls.Load()
		offline := NewClient(f.db, nil, secret.New(f.db, filepath.Dir(f.path)), Config{Now: f.clock.Now})
		if _, err := offline.RefreshMovie(t.Context(), MovieRefreshRequest{TitleID: id}); !errors.Is(err, ErrKeyMissing) {
			t.Fatalf("expired reacquisition without a key = %v, want ErrKeyMissing", err)
		}
		if f.calls.Load() != before {
			t.Fatal("expired reacquisition without valid access reached the provider")
		}
		var state, poster string
		if err := f.db.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(t.Context(), `SELECT metadata_state, poster_path FROM title WHERE id = ?`, id).
				Scan(&state, &poster)
		}); err != nil {
			t.Fatal(err)
		}
		if state != "unavailable" || poster != "" {
			t.Fatalf("expired projection without access state=%q poster=%q", state, poster)
		}

		outage := f.client(t, http.StatusInternalServerError, "")
		if _, err := outage.RefreshMovie(t.Context(), MovieRefreshRequest{TitleID: id}); !errors.Is(err, ErrProvider) {
			t.Fatalf("offline reacquisition past the boundary = %v, want provider_error", err)
		}
		if err := f.db.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(t.Context(), `SELECT metadata_state FROM title WHERE id = ?`, id).Scan(&state)
		}); err != nil {
			t.Fatal(err)
		}
		if state != "unavailable" {
			t.Fatalf("offline reacquisition exposed state %q", state)
		}

		reacquired, err := f.client(t, http.StatusOK, moviePayload).RefreshMovie(t.Context(), MovieRefreshRequest{TitleID: id})
		if err != nil {
			t.Fatalf("valid-access reacquisition = %v", err)
		}
		if reacquired.State != "known" || reacquired.Eligibility != "current" || reacquired.PosterPath != "/p.jpg" {
			t.Fatalf("reacquisition = %+v", reacquired)
		}
		t.Logf("REFRESH-REACQUIRE-PASS boundary=refused keyless=refused offline=refused valid=current")
	})

	t.Run("outage_and_expiry_preserve_independent_state", func(t *testing.T) {
		f := newRefreshFixture(t)
		id := f.movie(t)
		if err := f.db.Write(t.Context(), func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(t.Context(), `INSERT INTO library (id, name, default_monitored, default_naming_language, default_search_language, default_profile)
				VALUES (1, 'Movies', 1, 'en', 'en', 'HD-1080p')`); err != nil {
				return err
			}
			if _, err := tx.ExecContext(t.Context(), `INSERT INTO movie_membership (library_id, title_id, added_at) VALUES (1, ?, 1)`, id); err != nil {
				return err
			}
			res, err := tx.ExecContext(t.Context(), `INSERT INTO slot (title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state)
				VALUES (?, 'hd', 'HD', 'HD-1080p', 1, 'local', 1, 'en', 'en', 'on_disk')`, id)
			if err != nil {
				return err
			}
			slotID, err := res.LastInsertId()
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(t.Context(), `INSERT INTO file (slot_id, root_key, relative_path, size_bytes)
				VALUES (?, 'movies', 'The Matrix (1999)/The Matrix.mkv', 1000)`, slotID); err != nil {
				return err
			}
			_, err = tx.ExecContext(t.Context(), `INSERT INTO movie_history (title_id, slot_id, kind, detail, created_at)
				VALUES (?, ?, 'added', 'publisher=603', 1)`, id, slotID)
			return err
		}); err != nil {
			t.Fatal(err)
		}

		broken := f.client(t, http.StatusInternalServerError, "")
		if _, err := broken.RefreshMovie(t.Context(), MovieRefreshRequest{TitleID: id}); !errors.Is(err, ErrProvider) {
			t.Fatalf("outage = %v", err)
		}
		good := f.client(t, http.StatusOK, moviePayload)
		accepted, err := good.RefreshMovie(t.Context(), MovieRefreshRequest{TitleID: id})
		if err != nil {
			t.Fatal(err)
		}
		f.clock.at = time.Unix(accepted.ExpiresAt, 0)
		if _, err := good.RefreshMovie(t.Context(), MovieRefreshRequest{TitleID: id}); !errors.Is(err, ErrRightsUnavailable) {
			t.Fatalf("expiry = %v", err)
		}

		var membership, files, history int
		var name, metadataID, mediaState, path string
		if err := f.db.Read(t.Context(), func(tx *sql.Tx) error {
			if err := tx.QueryRowContext(t.Context(), `SELECT count(*) FROM movie_membership WHERE title_id = ?`, id).Scan(&membership); err != nil {
				return err
			}
			if err := tx.QueryRowContext(t.Context(), `SELECT count(*) FROM file f JOIN slot s ON s.id = f.slot_id WHERE s.title_id = ?`, id).Scan(&files); err != nil {
				return err
			}
			if err := tx.QueryRowContext(t.Context(), `SELECT count(*) FROM movie_history WHERE title_id = ?`, id).Scan(&history); err != nil {
				return err
			}
			return tx.QueryRowContext(t.Context(), `SELECT t.name, t.metadata_id, COALESCE(s.media_state, ''), f.relative_path
				FROM title t JOIN slot s ON s.title_id = t.id JOIN file f ON f.slot_id = s.id WHERE t.id = ?`, id).
				Scan(&name, &metadataID, &mediaState, &path)
		}); err != nil {
			t.Fatal(err)
		}
		if membership != 1 || files != 1 || history != 1 || name != "The Matrix" || metadataID != "tmdb:603" ||
			mediaState != "on_disk" || path != "The Matrix (1999)/The Matrix.mkv" {
			t.Fatalf("independent state after outage/expiry membership=%d files=%d history=%d name=%q id=%q media=%q path=%q",
				membership, files, history, name, metadataID, mediaState, path)
		}
		t.Logf("REFRESH-PRESERVE-PASS membership=%d files=%d history=%d media=%s", membership, files, history, mediaState)
	})

	t.Run("artwork_never_requests_original", func(t *testing.T) {
		var paths []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			paths = append(paths, r.URL.Path)
			_, _ = w.Write([]byte("jpeg"))
		}))
		t.Cleanup(srv.Close)
		client := NewClient(nil, testTransport(t, nil), nil, Config{EnvKey: testKey, ImageBaseURL: srv.URL})
		for _, size := range []int{342, 500} {
			if _, err := client.Artwork(t.Context(), "/poster.jpg", size); err != nil {
				t.Fatal(err)
			}
		}
		if len(paths) != 2 || paths[0] != "/w342/poster.jpg" || paths[1] != "/w500/poster.jpg" {
			t.Fatalf("artwork paths = %v", paths)
		}
		for _, size := range []int{0, 200, 780, 1280} {
			if _, err := client.Artwork(t.Context(), "/poster.jpg", size); !errors.Is(err, ErrArtworkSize) {
				t.Fatalf("artwork size %d = %v, want ErrArtworkSize", size, err)
			}
		}
		for _, path := range []string{
			"original/poster.jpg", "https://image.tmdb.org/t/p/original/poster.jpg", "/../poster.jpg", "/poster.jpg?x=1",
			"/%2e%2e/poster.jpg", "/%2fposter.jpg", "/poster%2fjpg", "/%5cposter.jpg",
			"/w342/poster.jpg", "/w500/poster.jpg", "/original/poster.jpg",
		} {
			if _, err := client.Artwork(t.Context(), path, 342); err == nil {
				t.Fatalf("artwork path %q was admitted", path)
			}
		}
		t.Logf("ARTWORK-PASS tiers=342,500 original=refused paths=%v", paths)
	})
}
