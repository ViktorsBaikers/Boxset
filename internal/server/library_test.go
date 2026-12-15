package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/metadata"
	"github.com/ViktorsBaikers/Boxset/internal/queue"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// libraryServer boots the production server over one seeded store. The
// direct-peer grant is the current identity; no fixture replaces the guard.
func libraryServer(t *testing.T, seed func(*store.DB, *library.Library)) *httptest.Server {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(t.Context(), dir+"/store.db", store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	setup := auth.NewSetup(db, auth.NewHasher(), dir)
	if _, err := setup.Arm(t.Context(), "synthetic-library-contract-token"); err != nil {
		t.Fatal(err)
	}
	if _, err := setup.Create(t.Context(), auth.Verifier("synthetic-library-contract-token"), "owner", "correct horse battery staple"); err != nil {
		t.Fatal(err)
	}
	owner := library.New(db)
	seed(db, owner)
	s, err := newServer(fakeDist(t), "")
	if err != nil {
		t.Fatal(err)
	}
	s.Attach(Backend{
		Setup: setup, DB: db, Library: owner,
		Metadata:      metadata.NewClient(db, nil, nil, metadata.Config{}),
		Queue:         queue.NewMachine(db),
		SchemaVersion: store.SchemaVersion, RestoreEpoch: 1, Version: "test",
		LocalBypass: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")},
	})
	s.SetState(Ready)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = s.Serve(ln) }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.Shutdown(ctx)
	})
	return httptest.NewServer(s.http.Handler)
}

func TestLibraryContract(t *testing.T) {
	t.Run("first call", func(t *testing.T) {
		ts := libraryServer(t, func(db *store.DB, l *library.Library) {
			id, err := l.AddLibrary(t.Context(), library.LibrarySpec{
				Name:     "Movies",
				Defaults: library.LibraryDefaults{NamingLanguage: "en", SearchLanguage: "en", Profile: "HD-1080p"},
				Template: []library.TemplateSlot{{Key: "movie", Primary: true}},
			})
			if err != nil {
				t.Fatal(err)
			}
			for _, title := range []struct{ metadataID, name string }{
				{"tmdb:301", "アメリア"}, {"tmdb:302", "America"}, {"tmdb:303", "Ялта"},
			} {
				if _, err := l.AddMembership(t.Context(), library.MembershipRequest{
					LibraryID: id, MetadataID: title.metadataID, Kind: "movie", Name: title.name,
				}); err != nil {
					t.Fatal(err)
				}
			}
			if err := db.Write(t.Context(), func(tx *sql.Tx) error {
				_, err := tx.ExecContext(t.Context(),
					`UPDATE title SET name = NULL, name_unavailable_reason = 'rights_unavailable' WHERE metadata_id = 'tmdb:303'`)
				return err
			}); err != nil {
				t.Fatal(err)
			}
		})
		defer ts.Close()
		resp, err := http.Get(ts.URL + "/api/v1/library/titles?language=en")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d", resp.StatusCode)
		}
		var page struct {
			Items []struct {
				ID              int64  `json:"id"`
				Name            string `json:"name"`
				NameUnavailable bool   `json:"nameUnavailable"`
				Reason          string `json:"nameUnavailableReason"`
			} `json:"items"`
			Total    int64  `json:"total"`
			Next     string `json:"nextCursor"`
			Language string `json:"resolvedLanguage"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&page); err != nil {
			t.Fatal(err)
		}
		if page.Total != 3 || len(page.Items) != 3 || page.Next != "" || page.Language != "en" {
			t.Fatalf("first page = %+v", page)
		}
		if page.Items[0].Name != "America" || page.Items[0].NameUnavailable {
			t.Fatalf("first row = %+v", page.Items[0])
		}
		if !page.Items[2].NameUnavailable || page.Items[2].Name != "" || page.Items[2].Reason != "rights_unavailable" {
			t.Fatalf("withheld row = %+v", page.Items[2])
		}
	})

	t.Run("payload target on the wire", func(t *testing.T) {
		ts := libraryServer(t, func(db *store.DB, l *library.Library) {
			id, err := l.AddLibrary(t.Context(), library.LibrarySpec{
				Name:     "Movies",
				Defaults: library.LibraryDefaults{NamingLanguage: "en", SearchLanguage: "en", Profile: "HD-1080p"},
				Template: []library.TemplateSlot{{Key: "movie", Primary: true}},
			})
			if err != nil {
				t.Fatal(err)
			}
			for i := range 300 {
				if _, err := l.AddMembership(t.Context(), library.MembershipRequest{
					LibraryID: id, MetadataID: fmt.Sprintf("tmdb:%d", 1000+i), Kind: "movie",
					Name: fmt.Sprintf("%0256d", i),
				}); err != nil {
					t.Fatal(err)
				}
			}
		})
		defer ts.Close()
		resp, err := http.Get(ts.URL + "/api/v1/library/titles?language=en&limit=500")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusOK || len(body) > 128<<10 {
			t.Fatalf("status = %d bytes = %d, want a page within 128 KiB", resp.StatusCode, len(body))
		}
		var page struct {
			Items      []json.RawMessage `json:"items"`
			NextCursor string            `json:"nextCursor"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			t.Fatal(err)
		}
		if len(page.Items) == 0 || len(page.Items) >= 300 || page.NextCursor == "" {
			t.Fatalf("payload page rows=%d next=%q", len(page.Items), page.NextCursor)
		}
		if !strings.Contains(page.Items[0].String(), `"name"`) {
			t.Fatalf("first row is not the generated page shape: %s", page.Items[0])
		}
	})
}

func TestLibraryAuthorization(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(t.Context(), dir+"/store.db", store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	setup := auth.NewSetup(db, auth.NewHasher(), dir)
	if _, err := setup.Arm(t.Context(), "synthetic-library-authorization-token"); err != nil {
		t.Fatal(err)
	}
	if _, err := setup.Create(t.Context(), auth.Verifier("synthetic-library-authorization-token"), "owner", "correct horse battery staple"); err != nil {
		t.Fatal(err)
	}
	owner := library.New(db)
	s, err := newServer(fakeDist(t), "")
	if err != nil {
		t.Fatal(err)
	}
	s.Attach(Backend{Setup: setup, DB: db, Library: owner,
		Metadata: metadata.NewClient(db, nil, nil, metadata.Config{}), SchemaVersion: store.SchemaVersion, RestoreEpoch: 1, Version: "test"})
	s.SetState(Ready)
	ts := httptest.NewServer(s.http.Handler)
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/api/v1/library/titles?language=en")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden {
		t.Fatalf("unauthenticated status = %d", resp.StatusCode)
	}
}
