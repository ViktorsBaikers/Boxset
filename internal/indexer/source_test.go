package indexer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/store"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

func TestSourceProfileBinding(t *testing.T) {
	b := SourceProfileBinding{IndexerID: "abc", Profile: "movies", Revision: 1}
	if !b.Valid() {
		t.Fatal("a complete binding is invalid")
	}
	for _, broken := range []SourceProfileBinding{{Profile: "movies", Revision: 1}, {IndexerID: "abc", Revision: 1}, {IndexerID: "abc", Profile: "movies"}} {
		if broken.Valid() {
			t.Fatalf("incomplete binding %+v reported valid", broken)
		}
	}
}

func TestProviderTitleIdentities(t *testing.T) {
	name := "Indexer One"
	r := Release{Key: "r1", Title: "The Matrix", Protocol: "torrent", IndexerName: &name,
		ProviderIdentities: ProviderTitleIdentities{Movie: &Fact[int64]{State: FactKnown, Value: 603, Source: "newznab"}}}
	if r.RetainedIndexerName() != "Indexer One" {
		t.Fatalf("retained name = %q", r.RetainedIndexerName())
	}
	empty := ""
	r.IndexerName = &empty
	if r.RetainedIndexerName() != "" {
		t.Fatal("a retained empty name became something else")
	}
	space := " "
	r.IndexerName = &space
	if r.RetainedIndexerName() != " " {
		t.Fatal("a retained whitespace name was trimmed")
	}
	if r.ProviderIdentities.Movie.Value != 603 || r.ProviderIdentities.Movie.State != FactKnown {
		t.Fatalf("identity = %+v", r.ProviderIdentities.Movie)
	}
	if (Fact[int64]{State: FactUnknown}).State == FactKnown {
		t.Fatal("unknown identity rendered as known")
	}
}

// TestReleasePersistence proves the full canonical Release body survives a
// close/reopen and a later configuration rename, with its provider identities,
// source binding and retained indexer name intact.
func TestReleasePersistence(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/store.db"
	db, err := store.Open(t.Context(), path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	client := outbound.New(outbound.Config{
		Slot:    func(context.Context) (func(), error) { return func() {}, nil },
		Version: "test",
	})
	source := New(db, client, secret.New(db, dir), Config{Now: func() time.Time { return time.Unix(1000, 0) }})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, feedXML)
	}))
	defer srv.Close()
	saved := saveSource(t, source, srv.URL, true)
	result, err := source.RSS(t.Context(), saved.ID, 30, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Releases) != 2 {
		t.Fatalf("releases = %d", len(result.Releases))
	}
	before := result.Releases[0]
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := store.Open(t.Context(), path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	reopenedSource := New(reopened, client, secret.New(reopened, dir), Config{})
	var stored storedb.ReleaseCache
	if err := reopened.Read(t.Context(), func(tx *sql.Tx) error {
		row, err := storedb.New(tx).GetReleaseBySourceKey(t.Context(), storedb.GetReleaseBySourceKeyParams{SourceID: int64(saved.ID), Key: before.Key})
		stored = row
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var after Release
	if err := json.Unmarshal([]byte(stored.Body), &after); err != nil {
		t.Fatal(err)
	}
	if after.Title != before.Title || after.Protocol != before.Protocol || after.SizeBytes != before.SizeBytes {
		t.Fatalf("reopened release = %+v, want %+v", after, before)
	}
	if after.ProviderIdentities.Movie == nil || after.ProviderIdentities.Movie.Value != 603 || after.ProviderIdentities.Source != "newznab" {
		t.Fatalf("identities = %+v", after.ProviderIdentities)
	}
	if !after.Binding.Valid() || after.Binding.IndexerID != "news" || after.Binding.Revision != 1 {
		t.Fatalf("binding = %+v", after.Binding)
	}
	if after.RetainedIndexerName() != "News Indexer" {
		t.Fatalf("retained name = %q", after.RetainedIndexerName())
	}

	// A later configuration rename does not rewrite the retained observation.
	if _, err := reopenedSource.Save(t.Context(), SaveInput{
		ID: saved.ID, Key: saved.Key, Name: "Renamed", Kind: saved.Kind, BaseURL: saved.BaseURL,
		APIPath: saved.APIPath, APILimit: saved.APILimit, APIWindowSeconds: saved.APIWindowSeconds,
		GrabLimit: saved.GrabLimit, GrabWindowSeconds: saved.GrabWindowSeconds, ExpectedRevision: saved.ConfigRevision,
	}); err != nil {
		t.Fatal(err)
	}
	if err := reopened.Read(t.Context(), func(tx *sql.Tx) error {
		row, err := storedb.New(tx).GetReleaseBySourceKey(t.Context(), storedb.GetReleaseBySourceKeyParams{SourceID: int64(saved.ID), Key: before.Key})
		stored = row
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(stored.Body), &after); err != nil {
		t.Fatal(err)
	}
	if after.RetainedIndexerName() != "News Indexer" || after.Binding.Revision != 1 {
		t.Fatalf("rename rewrote the retained release: %+v", after)
	}
	if !reflect.DeepEqual(after, before) {
		t.Fatalf("retained body = %+v, want the complete canonical %+v", after, before)
	}
}

// TestReleaseProviderIdentities distinguishes an absent identity from a retained
// empty name and keeps the source namespace on every fact.
func TestReleaseProviderIdentities(t *testing.T) {
	items, _, err := parseFeed(feedXML)
	if err != nil || len(items) != 2 {
		t.Fatalf("items = %+v, %v", items, err)
	}
	source := &Source{}
	row := storedb.IndexerConfig{ID: 1, Key: "news", Kind: "newznab", Name: "News", ConfigRevision: 1}
	release, err := source.buildRelease(t.Context(), nil, row, items[0], "g-1", 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if release.ProviderIdentities.Movie == nil || release.ProviderIdentities.Movie.State != FactKnown {
		t.Fatalf("movie identity = %+v", release.ProviderIdentities.Movie)
	}
	if release.RetainedIndexerName() != "News Indexer" {
		t.Fatalf("name = %q", release.RetainedIndexerName())
	}
	empty := feedItem{Title: "No Name", Link: "l", Channel: ""}
	unnamed, err := source.buildRelease(t.Context(), nil, row, empty, "k", 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if unnamed.IndexerName != nil {
		t.Fatalf("an absent channel name became %q", unnamed.RetainedIndexerName())
	}
}

// TestSaveValidationRefusesUnaddressableCreates proves a missing key, a missing
// api key and an enabled create are documented refusals, never a 500.
func TestSaveValidationRefusesUnaddressableCreates(t *testing.T) {
	source, _ := testSource(t)
	base := SaveInput{Key: "news", Name: "News", Kind: "newznab", BaseURL: "http://indexer.test",
		APIKey: "secret-key", APILimit: 1, APIWindowSeconds: 60, GrabLimit: 1, GrabWindowSeconds: 60}
	for name, mutate := range map[string]func(*SaveInput){
		"missing key":     func(in *SaveInput) { in.Key = "" },
		"missing api key": func(in *SaveInput) { in.APIKey = "" },
		"enabled create":  func(in *SaveInput) { in.Enabled = true },
	} {
		in := base
		mutate(&in)
		if _, err := source.Save(t.Context(), in); err == nil {
			t.Fatalf("%s was admitted", name)
		} else if name == "enabled create" && !errors.Is(err, ErrTestFailed) {
			t.Fatalf("%s = %v, want ErrTestFailed", name, err)
		} else if name != "enabled create" && !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("%s = %v, want ErrInvalidInput", name, err)
		}
	}
}

// TestSaveRevisionConflict proves a stale CAS edit is its own conflict, not a
// missing source.
func TestSaveRevisionConflict(t *testing.T) {
	source, _ := testSource(t)
	saved := saveSource(t, source, "http://indexer.test", false)
	_, err := source.Save(t.Context(), SaveInput{
		ID: saved.ID, Key: saved.Key, Name: saved.Name, Kind: saved.Kind, BaseURL: saved.BaseURL,
		APIPath: saved.APIPath, APILimit: saved.APILimit, APIWindowSeconds: saved.APIWindowSeconds,
		GrabLimit: saved.GrabLimit, GrabWindowSeconds: saved.GrabWindowSeconds, ExpectedRevision: saved.ConfigRevision + 1,
	})
	if !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("stale revision = %v, want ErrRevisionConflict", err)
	}
}

// TestDeleteUsedSource proves a source with retained searches is refused with a
// documented in-use error instead of an FK 500.
func TestDeleteUsedSource(t *testing.T) {
	source, _ := testSource(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, feedXML)
	}))
	defer srv.Close()
	saved := saveSource(t, source, srv.URL, true)
	if _, err := source.RSS(t.Context(), saved.ID, 30, nil); err != nil {
		t.Fatal(err)
	}
	if err := source.Delete(t.Context(), saved.ID); !errors.Is(err, ErrSourceInUse) {
		t.Fatalf("delete used source = %v, want ErrSourceInUse", err)
	}
	unused := saveSourceKey(t, source, "spare", "Spare", srv.URL)
	if err := source.Delete(t.Context(), unused.ID); err != nil {
		t.Fatalf("delete unused source: %v", err)
	}
}

// TestReadUnreadableKey proves a corrupt key does not hide the configured source.
func TestReadUnreadableKey(t *testing.T) {
	source, db := testSource(t)
	saved := saveSource(t, source, "http://indexer.test", false)
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE secret SET nonce = X'000000000000000000000000' WHERE is_current = 1`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	list, err := source.List(t.Context())
	if err != nil {
		t.Fatalf("list with a corrupt key: %v", err)
	}
	if len(list) != 1 || list[0].ID != saved.ID || !list[0].Unreadable || list[0].Masked != "" {
		t.Fatalf("list = %+v, want the source marked unreadable", list)
	}
}

// TestCapsRefusals proves an error document, an incomplete caps answer and an
// unauthenticated answer are failed Tests with a recorded status.
func TestCapsRefusals(t *testing.T) {
	cases := []struct {
		name   string
		body   string
		code   int
		reason string
	}{
		{name: "error document", body: `<error code="100" description="bad key"/>`, code: 200, reason: "provider_auth"},
		{name: "missing limits", body: `<caps><server version="1.0"/></caps>`, code: 200, reason: "provider_partial"},
		{name: "malformed", body: `<caps`, code: 200, reason: "provider_body"},
		{name: "unauthorized", body: `no`, code: 401, reason: "test_failed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source, _ := testSource(t)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.code != 200 {
					http.Error(w, tc.body, tc.code)
					return
				}
				_, _ = fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()
			saved := saveSourceKey(t, source, "news", "News", srv.URL)
			if _, _, err := source.Test(t.Context(), saved.ID); err == nil {
				t.Fatal("the refusal tested ok")
			}
			status, err := source.Status(t.Context(), saved.ID)
			if err != nil || status.State != "failed" {
				t.Fatalf("status = %+v, %v, want failed", status, err)
			}
			if status.Reason != tc.reason {
				t.Fatalf("failed reason = %q, want %q", status.Reason, tc.reason)
			}
		})
	}
}

// TestTestRechecksCredentialBeforeSend proves a Test planned under one row,
// status and credential refuses the retried caps exchange after any of them
// changed during the wait, while an unchanged retry is admitted.
func TestTestRechecksCredentialBeforeSend(t *testing.T) {
	for _, tc := range []struct {
		name      string
		mutate    func(t *testing.T, db *store.DB, id int64)
		wantCalls int64
		wantOK    bool
	}{
		{"rotated credential refuses the retry", func(t *testing.T, db *store.DB, _ int64) {
			if err := db.Write(t.Context(), func(tx *sql.Tx) error {
				_, err := tx.ExecContext(t.Context(), `UPDATE secret SET version = version + 1 WHERE is_current = 1`)
				return err
			}); err != nil {
				t.Fatal(err)
			}
		}, 1, false},
		{"changed source revision refuses the retry", func(t *testing.T, db *store.DB, id int64) {
			if err := db.Write(t.Context(), func(tx *sql.Tx) error {
				_, err := tx.ExecContext(t.Context(), `UPDATE indexer_config SET config_revision = config_revision + 1 WHERE id = ?`, id)
				return err
			}); err != nil {
				t.Fatal(err)
			}
		}, 1, false},
		{"unreadable status refuses the retry", func(t *testing.T, db *store.DB, _ int64) {
			if err := db.Write(t.Context(), func(tx *sql.Tx) error {
				_, err := tx.ExecContext(t.Context(), `ALTER TABLE indexer_status RENAME TO indexer_status_offline`)
				return err
			}); err != nil {
				t.Fatal(err)
			}
		}, 1, false},
		{"unchanged credential admits the retry", nil, 2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			db, err := store.Open(t.Context(), dir+"/store.db", store.Options{})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })
			var calls atomic.Int64
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if calls.Add(1) == 1 {
					w.Header().Set("Retry-After", "1")
					http.Error(w, "retry", http.StatusTooManyRequests)
					return
				}
				_, _ = fmt.Fprint(w, capsXML)
			}))
			defer srv.Close()
			var source *Source
			var saved Indexer
			in := SaveInput{Key: "news", Name: "News", Kind: "newznab", BaseURL: srv.URL, APIPath: "/api",
				APIKey: "secret-key", APILimit: 10, APIWindowSeconds: 60, GrabLimit: 5, GrabWindowSeconds: 60}
			now := time.Unix(1000, 0)
			waited := false
			client := outbound.New(outbound.Config{
				Slot:    func(context.Context) (func(), error) { return func() {}, nil },
				Version: "test",
				Now:     func() time.Time { return now },
				After: func(d time.Duration) <-chan time.Time {
					now = now.Add(d)
					if !waited {
						waited = true
						if tc.mutate != nil {
							tc.mutate(t, db, int64(saved.ID))
						}
					}
					ready := make(chan time.Time, 1)
					ready <- now
					return ready
				},
			})
			source = New(db, client, secret.New(db, dir), Config{Now: func() time.Time { return now }})
			saved, err = source.Save(t.Context(), in)
			if err != nil {
				t.Fatal(err)
			}
			_, status, err := source.Test(t.Context(), saved.ID)
			if tc.wantOK {
				if err != nil {
					t.Fatalf("unchanged retry = %v, want the caps answer", err)
				}
				if status.State != "ok" {
					t.Fatalf("status = %+v, want ok", status)
				}
			} else if err == nil {
				t.Fatal("a Test whose plan changed during the wait was admitted")
			}
			if calls.Load() != tc.wantCalls {
				t.Fatalf("caps calls = %d, want %d", calls.Load(), tc.wantCalls)
			}
		})
	}
}

// TestEnableAfterTest proves enabling alone keeps the tested configuration
// revision, while enabling with a changed configuration refuses.
func TestEnableAfterTest(t *testing.T) {
	source, db := testSource(t)
	saved := saveSource(t, source, "http://indexer.test", false)
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		return storedb.New(tx).UpsertIndexerStatus(t.Context(), storedb.UpsertIndexerStatusParams{
			SourceID: int64(saved.ID), State: "ok", ConfigRevision: saved.ConfigRevision,
		})
	}); err != nil {
		t.Fatal(err)
	}
	in := SaveInput{ID: saved.ID, Key: saved.Key, Name: saved.Name, Kind: saved.Kind, BaseURL: saved.BaseURL,
		APIPath: saved.APIPath, Enabled: true, APILimit: saved.APILimit, APIWindowSeconds: saved.APIWindowSeconds,
		GrabLimit: saved.GrabLimit, GrabWindowSeconds: saved.GrabWindowSeconds, ExpectedRevision: saved.ConfigRevision}
	enabled, err := source.Save(t.Context(), in)
	if err != nil {
		t.Fatalf("enable after ok: %v", err)
	}
	if !enabled.Enabled || enabled.ConfigRevision != saved.ConfigRevision {
		t.Fatalf("enabled = %+v, want enabled at the tested revision", enabled)
	}
	in.Name, in.ExpectedRevision = "Renamed", enabled.ConfigRevision
	if _, err := source.Save(t.Context(), in); !errors.Is(err, ErrTestFailed) {
		t.Fatalf("enabling with a configuration change = %v, want ErrTestFailed", err)
	}
}

// TestCapabilityRevisionAdvances proves a second Test advances the stored
// capability revision on the configuration row and the status agrees with it.
func TestCapabilityRevisionAdvances(t *testing.T) {
	source, _ := testSource(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, capsXML)
	}))
	defer srv.Close()
	saved := saveSource(t, source, srv.URL, false)
	if _, status, err := source.Test(t.Context(), saved.ID); err != nil || status.CapabilityRevision != 1 {
		t.Fatalf("first test = %+v, %v, want capability revision 1", status, err)
	}
	first, err := source.Get(t.Context(), saved.ID)
	if err != nil || first.CapabilityRevision != 1 {
		t.Fatalf("first source = %+v, %v, want capability revision 1", first, err)
	}
	_, status, err := source.Test(t.Context(), saved.ID)
	if err != nil || status.CapabilityRevision != 2 {
		t.Fatalf("second test = %+v, %v, want capability revision 2", status, err)
	}
	second, err := source.Get(t.Context(), saved.ID)
	if err != nil || second.CapabilityRevision != 2 {
		t.Fatalf("second source = %+v, %v, want capability revision 2", second, err)
	}
}

// TestKeylessEditReachesRevision proves an edit needs no key and a stale edit is
// its own conflict rather than a missing source.
func TestKeylessEditReachesRevision(t *testing.T) {
	source, _ := testSource(t)
	saved := saveSource(t, source, "http://indexer.test", false)
	edited, err := source.Save(t.Context(), SaveInput{
		ID: saved.ID, Name: saved.Name, Kind: saved.Kind, BaseURL: saved.BaseURL,
		APIPath: saved.APIPath, APILimit: saved.APILimit, APIWindowSeconds: saved.APIWindowSeconds,
		GrabLimit: saved.GrabLimit, GrabWindowSeconds: saved.GrabWindowSeconds, ExpectedRevision: saved.ConfigRevision,
	})
	if err != nil {
		t.Fatalf("keyless edit: %v", err)
	}
	if edited.ConfigRevision != saved.ConfigRevision+1 {
		t.Fatalf("edited revision = %d, want the next one", edited.ConfigRevision)
	}
	if _, err := source.Save(t.Context(), SaveInput{
		ID: saved.ID, Name: saved.Name, Kind: saved.Kind, BaseURL: saved.BaseURL,
		APIPath: saved.APIPath, APILimit: saved.APILimit, APIWindowSeconds: saved.APIWindowSeconds,
		GrabLimit: saved.GrabLimit, GrabWindowSeconds: saved.GrabWindowSeconds, ExpectedRevision: saved.ConfigRevision,
	}); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("stale keyless edit = %v, want ErrRevisionConflict", err)
	}
}

// TestFailedTestPreservesLastTestAt proves a failed Test records its reason and
// keeps the last successful test instant.
func TestFailedTestPreservesLastTestAt(t *testing.T) {
	source, _ := testSource(t)
	fail := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail {
			http.Error(w, "gone", http.StatusInternalServerError)
			return
		}
		_, _ = fmt.Fprint(w, capsXML)
	}))
	defer srv.Close()
	saved := saveSource(t, source, srv.URL, false)
	_, status, err := source.Test(t.Context(), saved.ID)
	if err != nil || status.LastTestAt == nil {
		t.Fatalf("successful test = %+v, %v, want a recorded instant", status, err)
	}
	instant := *status.LastTestAt
	fail = true
	_, status, err = source.Test(t.Context(), saved.ID)
	if err == nil || status.State != "failed" || status.Reason != "test_failed" {
		t.Fatalf("failed test = %+v, %v, want failed test_failed", status, err)
	}
	if status.LastTestAt == nil || *status.LastTestAt != instant {
		t.Fatalf("failed test last_test_at = %v, want the retained %d", status.LastTestAt, instant)
	}
}

// TestIndexerEnableAfterTest proves a source created disabled, tested
// successfully and then enabled keeps the tested configuration revision.
func TestIndexerEnableAfterTest(t *testing.T) {
	source, _ := testSource(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, capsXML)
	}))
	defer srv.Close()
	saved := saveSource(t, source, srv.URL, false)
	if _, _, err := source.Test(t.Context(), saved.ID); err != nil {
		t.Fatal(err)
	}
	in := SaveInput{
		ID: saved.ID, Key: saved.Key, Name: saved.Name, Kind: saved.Kind, BaseURL: saved.BaseURL,
		APIPath: saved.APIPath, Enabled: true, APILimit: saved.APILimit,
		APIWindowSeconds: saved.APIWindowSeconds, GrabLimit: saved.GrabLimit,
		GrabWindowSeconds: saved.GrabWindowSeconds, ExpectedRevision: saved.ConfigRevision,
	}
	enabled, err := source.Save(t.Context(), in)
	if err != nil {
		t.Fatalf("enable after Test: %v", err)
	}
	if !enabled.Enabled || enabled.ConfigRevision != saved.ConfigRevision {
		t.Fatalf("enabled = %+v, want the tested revision %d", enabled, saved.ConfigRevision)
	}
}

// TestDuplicateSourceCreateIsInputConflict proves a repeated key or name is the
// caller's input, not an internal failure.
func TestDuplicateSourceCreateIsInputConflict(t *testing.T) {
	source, _ := testSource(t)
	first, err := source.Save(t.Context(), SaveInput{
		Key: "news", Name: "News", Kind: "newznab", BaseURL: "http://indexer.test", APIPath: "/api",
		APIKey: "secret-key", APILimit: 10, APIWindowSeconds: 60, GrabLimit: 5, GrabWindowSeconds: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = source.Save(t.Context(), SaveInput{
		Key: first.Key, Name: "Other", Kind: "newznab", BaseURL: "http://indexer.test", APIPath: "/api",
		APIKey: "secret-key", APILimit: 10, APIWindowSeconds: 60, GrabLimit: 5, GrabWindowSeconds: 60,
	})
	if !errors.Is(err, ErrSourceExists) {
		t.Fatalf("duplicate key = %v, want ErrSourceExists", err)
	}
	_, err = source.Save(t.Context(), SaveInput{
		Key: "other", Name: first.Name, Kind: "newznab", BaseURL: "http://indexer.test", APIPath: "/api",
		APIKey: "secret-key", APILimit: 10, APIWindowSeconds: 60, GrabLimit: 5, GrabWindowSeconds: 60,
	})
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("duplicate name = %v, want ErrInvalidInput", err)
	}
}

// TestIndexerPatchDuplicateNameIsInputConflict proves an edit that renames onto
// another source's name is the caller's input, not an internal failure.
func TestIndexerPatchDuplicateNameIsInputConflict(t *testing.T) {
	source, _ := testSource(t)
	first := saveSourceKey(t, source, "news", "News", "http://indexer.test")
	second := saveSourceKey(t, source, "other", "Other", "http://indexer.test")
	_, err := source.Save(t.Context(), SaveInput{
		ID: second.ID, Name: first.Name, Kind: second.Kind, BaseURL: second.BaseURL,
		APIPath: second.APIPath, APILimit: second.APILimit, APIWindowSeconds: second.APIWindowSeconds,
		GrabLimit: second.GrabLimit, GrabWindowSeconds: second.GrabWindowSeconds, ExpectedRevision: second.ConfigRevision,
	})
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("duplicate name edit = %v, want ErrInvalidInput", err)
	}
}

// TestIndexerPatchKeyRejected proves an edit cannot change the create-time key.
func TestIndexerPatchKeyRejected(t *testing.T) {
	source, _ := testSource(t)
	saved, err := source.Save(t.Context(), SaveInput{
		Key: "news", Name: "News", Kind: "newznab", BaseURL: "http://indexer.test", APIPath: "/api",
		APIKey: "secret-key", APILimit: 10, APIWindowSeconds: 60, GrabLimit: 5, GrabWindowSeconds: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = source.Save(t.Context(), SaveInput{
		ID: saved.ID, Key: "renamed", Name: saved.Name, Kind: saved.Kind, BaseURL: saved.BaseURL,
		APIPath: saved.APIPath, APILimit: saved.APILimit, APIWindowSeconds: saved.APIWindowSeconds,
		GrabLimit: saved.GrabLimit, GrabWindowSeconds: saved.GrabWindowSeconds, ExpectedRevision: saved.ConfigRevision,
	})
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("key change = %v, want ErrInvalidInput", err)
	}
}

// TestSaveSettingsMissingRowInsert proves a missing settings row is inserted at
// revision 1 instead of failing the save.
func TestSaveSettingsMissingRowInsert(t *testing.T) {
	source, db := testSource(t)
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `DELETE FROM indexer_settings`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	saved, err := source.SaveSettings(t.Context(), 7, 1)
	if err != nil {
		t.Fatalf("save over a missing row: %v", err)
	}
	if saved.Minutes != 7 || saved.Revision != 1 {
		t.Fatalf("saved settings = %+v, want 7 minutes revision 1", saved)
	}
	reloaded, err := source.Settings(t.Context())
	if err != nil || reloaded.Minutes != 7 || reloaded.Revision != 1 {
		t.Fatalf("settings = %+v, %v", reloaded, err)
	}
}

// TestIndexerRSSIntervalDrivesSchedule proves the saved interval, not the feed
// page size, rewrites the indexer.rss schedule: 5 minutes is 600 seconds, the
// default 30 is 1800, and zero parks the row out of the due sweep.
func TestIndexerRSSIntervalDrivesSchedule(t *testing.T) {
	source, db := testSource(t)
	read := func() storedb.Schedule {
		t.Helper()
		var row storedb.Schedule
		if err := db.Read(t.Context(), func(tx *sql.Tx) error {
			var err error
			row, err = storedb.New(tx).GetScheduleByName(t.Context(), rssScheduleName)
			return err
		}); err != nil {
			t.Fatalf("read schedule: %v", err)
		}
		return row
	}
	for _, tc := range []struct {
		minutes  int
		expected int64
		interval int64
	}{
		{5, 1, 600},
		{30, 2, 1800},
	} {
		saved, err := source.SaveSettings(t.Context(), tc.minutes, tc.expected)
		if err != nil {
			t.Fatalf("save %d minutes: %v", tc.minutes, err)
		}
		if saved.Minutes != tc.minutes {
			t.Fatalf("saved = %+v, want %d minutes", saved, tc.minutes)
		}
		row := read()
		if !row.IntervalS.Valid || row.IntervalS.Int64 != tc.interval {
			t.Fatalf("save %d minutes interval = %+v, want %d", tc.minutes, row.IntervalS, tc.interval)
		}
		if row.NextDueAt != 1000+tc.interval {
			t.Fatalf("save %d minutes next due = %d, want %d", tc.minutes, row.NextDueAt, 1000+tc.interval)
		}
	}
	if _, err := source.SaveSettings(t.Context(), 0, 3); err != nil {
		t.Fatalf("disable: %v", err)
	}
	if row := read(); row.NextDueAt != rssPausedAt {
		t.Fatalf("disabled schedule = %+v, want the paused instant", row)
	}
	settings, err := source.Settings(t.Context())
	if err != nil || settings.Minutes != 0 {
		t.Fatalf("settings = %+v, %v, want the stored disabled interval", settings, err)
	}
}

// TestSaveSettingsMissingRowRequiresRevision proves a missing settings row only
// accepts the expected fresh revision; any other expectation is a conflict.
func TestSaveSettingsMissingRowRequiresRevision(t *testing.T) {
	source, db := testSource(t)
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `DELETE FROM indexer_settings`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := source.SaveSettings(t.Context(), 7, 2); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("save over a missing row with expected 2 = %v, want ErrRevisionConflict", err)
	}
	reloaded, err := source.Settings(t.Context())
	if err != nil || reloaded.Minutes != rssDefaultMinutes || reloaded.Revision != 1 {
		t.Fatalf("settings after the conflict = %+v, %v, want the untouched default", reloaded, err)
	}
}
