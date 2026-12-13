//go:build e2e && unix

package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/indexer"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/media"
	"github.com/ViktorsBaikers/Boxset/internal/metadata"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// TestLibraryBrowser runs the real Library Poster spec against the production
// server and built SPA. The driver seeds through the canonical owner, then
// asserts only implemented pages cases; later slices extend the same spec.
func TestLibraryBrowser(t *testing.T) {
	t.Run("pages", func(t *testing.T) {
		dir := t.TempDir()
		db, err := store.Open(t.Context(), dir+"/store.db", store.Options{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		setup := auth.NewSetup(db, auth.NewHasher(), dir)
		if _, err := setup.Arm(t.Context(), "synthetic-library-browser-token"); err != nil {
			t.Fatal(err)
		}
		if _, err := setup.Create(t.Context(), auth.Verifier("synthetic-library-browser-token"), "owner", "correct horse battery staple"); err != nil {
			t.Fatal(err)
		}
		owner := library.New(db)
		libraryID, err := owner.AddLibrary(t.Context(), library.LibrarySpec{
			Name:     "Movies",
			Defaults: library.LibraryDefaults{NamingLanguage: "en", SearchLanguage: "en", Profile: "HD-1080p"},
			Template: []library.TemplateSlot{{Key: "movie", Primary: true}},
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, title := range []struct{ metadataID, name string }{
			{"tmdb:401", "アメリア"}, {"tmdb:402", "America"}, {"tmdb:403", "Ялта"},
		} {
			if _, err := owner.AddMembership(t.Context(), library.MembershipRequest{
				LibraryID: libraryID, MetadataID: title.metadataID, Kind: "movie", Name: title.name,
			}); err != nil {
				t.Fatal(err)
			}
		}
		if err := db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(),
				`UPDATE title SET name = NULL, name_unavailable_reason = 'rights_unavailable' WHERE metadata_id = 'tmdb:403'`)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		s, err := New("")
		if err != nil {
			t.Fatal(err)
		}
		rights := &posterRightsFixture{}
		rights.eligible.Store(true)
		publisher, err := media.NewPublisher(db, filepath.Join(dir, "cache", "artwork"), "",
			rights, &artworkSourceFake{data: testServerJPEG(t)}, &artworkEncoderFake{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = publisher.Close() })
		source := indexer.New(db, outbound.New(outbound.Config{
			Slot:    func(context.Context) (func(), error) { return func() {}, nil },
			Version: "test",
		}), secret.New(db, dir), indexer.Config{})
		s.Attach(Backend{
			Setup: setup, DB: db, Library: owner, Artwork: publisher, Indexer: source,
			Metadata:      metadata.NewClient(db, nil, secret.New(db, dir), metadata.Config{}),
			SchemaVersion: store.SchemaVersion, RestoreEpoch: 1,
			Version: "test", LocalBypass: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")},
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

		ctx, cancel := context.WithTimeout(t.Context(), 6*time.Minute)
		defer cancel()
		report := filepath.Join(t.TempDir(), "library-pages.json")
		cmd := browserCommand(ctx, "bun", filepath.Join("node_modules", "@playwright", "test", "cli.js"),
			"test", "e2e/library-pages.spec.ts", "--reporter=json")
		cmd.Dir = filepath.Join("..", "..", "web")
		cmd.Env = append(browserEnv(), "S5_DEV_URL=http://"+ln.Addr().String()+"/",
			"PLAYWRIGHT_JSON_OUTPUT_FILE="+report)
		output := &browserOutput{}
		cmd.Stdout, cmd.Stderr = output, output
		runErr := cmd.Run()
		reportFile, openErr := os.Open(report)
		var raw []byte
		readErr := openErr
		if openErr == nil {
			raw, readErr = io.ReadAll(io.LimitReader(reportFile, 8<<20))
			_ = reportFile.Close()
		}
		if readErr != nil {
			t.Fatalf("playwright report: %v\n%s", readErr, output.String())
		}
		var got struct {
			Stats struct{ Expected, Unexpected, Skipped, Flaky int }
		}
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatalf("playwright report: %v", err)
		}
		if runErr != nil {
			t.Fatalf("playwright: %v\n%s", runErr, output.String())
		}
		if got.Stats.Expected != 2 || got.Stats.Unexpected != 0 || got.Stats.Skipped != 0 || got.Stats.Flaky != 0 {
			t.Fatalf("playwright stats %+v", got.Stats)
		}
		t.Logf("LIBRARY-BROWSER-PAGES passed=%d csp=production", got.Stats.Expected)
	})
	t.Run("search", func(t *testing.T) {
		dir := t.TempDir()
		db, err := store.Open(t.Context(), dir+"/store.db", store.Options{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		setup := auth.NewSetup(db, auth.NewHasher(), dir)
		if _, err := setup.Arm(t.Context(), "synthetic-library-search-token"); err != nil {
			t.Fatal(err)
		}
		if _, err := setup.Create(t.Context(), auth.Verifier("synthetic-library-search-token"), "owner", "correct horse battery staple"); err != nil {
			t.Fatal(err)
		}
		owner := library.New(db)
		libraryID, err := owner.AddLibrary(t.Context(), library.LibrarySpec{
			Name:     "Movies",
			Defaults: library.LibraryDefaults{NamingLanguage: "en", SearchLanguage: "en", Profile: "HD-1080p"},
			Template: []library.TemplateSlot{{Key: "movie", Primary: true}},
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, title := range []struct{ metadataID, name string }{
			{"tmdb:411", "Up"}, {"tmdb:412", "Upper Room"}, {"tmdb:413", "東京物語"},
		} {
			if _, err := owner.AddMembership(t.Context(), library.MembershipRequest{
				LibraryID: libraryID, MetadataID: title.metadataID, Kind: "movie", Name: title.name,
			}); err != nil {
				t.Fatal(err)
			}
		}
		var upper library.TitleID
		if err := db.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(t.Context(), `SELECT id FROM title WHERE metadata_id = 'tmdb:412'`).Scan(&upper)
		}); err != nil {
			t.Fatal(err)
		}
		if err := owner.SetAliases(t.Context(), upper, nil, []string{"It"}); err != nil {
			t.Fatal(err)
		}
		s, err := New("")
		if err != nil {
			t.Fatal(err)
		}
		rights := &posterRightsFixture{}
		rights.eligible.Store(true)
		publisher, err := media.NewPublisher(db, filepath.Join(dir, "cache", "artwork"), "",
			rights, &artworkSourceFake{data: testServerJPEG(t)}, &artworkEncoderFake{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = publisher.Close() })
		source := indexer.New(db, outbound.New(outbound.Config{
			Slot:    func(context.Context) (func(), error) { return func() {}, nil },
			Version: "test",
		}), secret.New(db, dir), indexer.Config{})
		s.Attach(Backend{
			Setup: setup, DB: db, Library: owner, Artwork: publisher, Indexer: source,
			Metadata:      metadata.NewClient(db, nil, secret.New(db, dir), metadata.Config{}),
			SchemaVersion: store.SchemaVersion, RestoreEpoch: 1,
			Version: "test", LocalBypass: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")},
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

		ctx, cancel := context.WithTimeout(t.Context(), 6*time.Minute)
		defer cancel()
		report := filepath.Join(t.TempDir(), "library-search.json")
		cmd := browserCommand(ctx, "bun", filepath.Join("node_modules", "@playwright", "test", "cli.js"),
			"test", "e2e/library-search.spec.ts", "--reporter=json")
		cmd.Dir = filepath.Join("..", "..", "web")
		cmd.Env = append(browserEnv(), "S5_DEV_URL=http://"+ln.Addr().String()+"/",
			"PLAYWRIGHT_JSON_OUTPUT_FILE="+report)
		output := &browserOutput{}
		cmd.Stdout, cmd.Stderr = output, output
		runErr := cmd.Run()
		reportFile, openErr := os.Open(report)
		var raw []byte
		readErr := openErr
		if openErr == nil {
			raw, readErr = io.ReadAll(io.LimitReader(reportFile, 8<<20))
			_ = reportFile.Close()
		}
		if readErr != nil {
			t.Fatalf("playwright report: %v\n%s", readErr, output.String())
		}
		var got struct {
			Stats struct{ Expected, Unexpected, Skipped, Flaky int }
		}
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatalf("playwright report: %v", err)
		}
		if runErr != nil {
			t.Fatalf("playwright: %v\n%s", runErr, output.String())
		}
		if got.Stats.Expected != 2 || got.Stats.Unexpected != 0 || got.Stats.Skipped != 0 || got.Stats.Flaky != 0 {
			t.Fatalf("playwright stats %+v", got.Stats)
		}
		t.Logf("LIBRARY-BROWSER-SEARCH passed=%d csp=production", got.Stats.Expected)
	})
	t.Run("controls", func(t *testing.T) {
		dir := t.TempDir()
		db, err := store.Open(t.Context(), dir+"/store.db", store.Options{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		setup := auth.NewSetup(db, auth.NewHasher(), dir)
		if _, err := setup.Arm(t.Context(), "synthetic-library-controls-token"); err != nil {
			t.Fatal(err)
		}
		if _, err := setup.Create(t.Context(), auth.Verifier("synthetic-library-controls-token"), "owner", "correct horse battery staple"); err != nil {
			t.Fatal(err)
		}
		owner := library.New(db)
		libraryID, err := owner.AddLibrary(t.Context(), library.LibrarySpec{
			Name:     "Movies",
			Defaults: library.LibraryDefaults{NamingLanguage: "en", SearchLanguage: "en", Profile: "HD-1080p"},
			Template: []library.TemplateSlot{{Key: "movie", Primary: true}},
		})
		if err != nil {
			t.Fatal(err)
		}
		y1999, y2001 := 1999, 2001
		for _, movie := range []struct {
			tmdb      int64
			title     string
			year      *int
			monitored bool
		}{
			{501, "America", &y2001, true},
			{502, "Beta", &y1999, false},
			{503, "Gamma", nil, true},
		} {
			if _, err := owner.AddMovie(t.Context(), library.AddMovieRequest{
				LibraryID: libraryID, Profile: "HD-1080p", Monitored: movie.monitored,
				Facts: metadata.MovieFacts{TMDBID: movie.tmdb, Title: movie.title, Year: movie.year},
			}); err != nil {
				t.Fatal(err)
			}
		}
		s, err := New("")
		if err != nil {
			t.Fatal(err)
		}
		rights := &posterRightsFixture{}
		rights.eligible.Store(true)
		publisher, err := media.NewPublisher(db, filepath.Join(dir, "cache", "artwork"), "",
			rights, &artworkSourceFake{data: testServerJPEG(t)}, &artworkEncoderFake{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = publisher.Close() })
		source := indexer.New(db, outbound.New(outbound.Config{
			Slot:    func(context.Context) (func(), error) { return func() {}, nil },
			Version: "test",
		}), secret.New(db, dir), indexer.Config{})
		s.Attach(Backend{
			Setup: setup, DB: db, Library: owner, Artwork: publisher, Indexer: source,
			Metadata:      metadata.NewClient(db, nil, secret.New(db, dir), metadata.Config{}),
			SchemaVersion: store.SchemaVersion, RestoreEpoch: 1,
			Version: "test", LocalBypass: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")},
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

		ctx, cancel := context.WithTimeout(t.Context(), 6*time.Minute)
		defer cancel()
		report := filepath.Join(t.TempDir(), "library-controls.json")
		cmd := browserCommand(ctx, "bun", filepath.Join("node_modules", "@playwright", "test", "cli.js"),
			"test", "e2e/library-controls.spec.ts", "--reporter=json")
		cmd.Dir = filepath.Join("..", "..", "web")
		cmd.Env = append(browserEnv(), "S5_DEV_URL=http://"+ln.Addr().String()+"/",
			"PLAYWRIGHT_JSON_OUTPUT_FILE="+report)
		output := &browserOutput{}
		cmd.Stdout, cmd.Stderr = output, output
		runErr := cmd.Run()
		reportFile, openErr := os.Open(report)
		var raw []byte
		readErr := openErr
		if openErr == nil {
			raw, readErr = io.ReadAll(io.LimitReader(reportFile, 8<<20))
			_ = reportFile.Close()
		}
		if readErr != nil {
			t.Fatalf("playwright report: %v\n%s", readErr, output.String())
		}
		var got struct {
			Stats struct{ Expected, Unexpected, Skipped, Flaky int }
		}
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatalf("playwright report: %v", err)
		}
		if runErr != nil {
			t.Fatalf("playwright: %v\n%s", runErr, output.String())
		}
		if got.Stats.Expected != 2 || got.Stats.Unexpected != 0 || got.Stats.Skipped != 0 || got.Stats.Flaky != 0 {
			t.Fatalf("playwright stats %+v", got.Stats)
		}
		t.Logf("LIBRARY-BROWSER-CONTROLS passed=%d csp=production", got.Stats.Expected)
	})
	t.Run("views", func(t *testing.T) {
		dir := t.TempDir()
		db, err := store.Open(t.Context(), dir+"/store.db", store.Options{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		setup := auth.NewSetup(db, auth.NewHasher(), dir)
		if _, err := setup.Arm(t.Context(), "synthetic-library-views-token"); err != nil {
			t.Fatal(err)
		}
		if _, err := setup.Create(t.Context(), auth.Verifier("synthetic-library-views-token"), "owner", "correct horse battery staple"); err != nil {
			t.Fatal(err)
		}
		owner := library.New(db)
		libraryID, err := owner.AddLibrary(t.Context(), library.LibrarySpec{
			Name:     "Movies",
			Defaults: library.LibraryDefaults{NamingLanguage: "en", SearchLanguage: "en", Profile: "HD-1080p"},
			Template: []library.TemplateSlot{{Key: "movie", Primary: true}},
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, title := range []struct{ metadataID, name string }{
			{"tmdb:601", "アメリア"}, {"tmdb:602", "America"}, {"tmdb:603", "Ялта"},
		} {
			if _, err := owner.AddMembership(t.Context(), library.MembershipRequest{
				LibraryID: libraryID, MetadataID: title.metadataID, Kind: "movie", Name: title.name,
			}); err != nil {
				t.Fatal(err)
			}
		}
		if err := db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(),
				`UPDATE title SET name = NULL, name_unavailable_reason = 'rights_unavailable' WHERE metadata_id = 'tmdb:603'`)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		s, err := New("")
		if err != nil {
			t.Fatal(err)
		}
		rights := &posterRightsFixture{}
		rights.eligible.Store(true)
		publisher, err := media.NewPublisher(db, filepath.Join(dir, "cache", "artwork"), "",
			rights, &artworkSourceFake{data: testServerJPEG(t)}, &artworkEncoderFake{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = publisher.Close() })
		source := indexer.New(db, outbound.New(outbound.Config{
			Slot:    func(context.Context) (func(), error) { return func() {}, nil },
			Version: "test",
		}), secret.New(db, dir), indexer.Config{})
		s.Attach(Backend{
			Setup: setup, DB: db, Library: owner, Artwork: publisher, Indexer: source,
			Metadata:      metadata.NewClient(db, nil, secret.New(db, dir), metadata.Config{}),
			SchemaVersion: store.SchemaVersion, RestoreEpoch: 1,
			Version: "test", LocalBypass: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")},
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

		ctx, cancel := context.WithTimeout(t.Context(), 6*time.Minute)
		defer cancel()
		report := filepath.Join(t.TempDir(), "library-views.json")
		cmd := browserCommand(ctx, "bun", filepath.Join("node_modules", "@playwright", "test", "cli.js"),
			"test", "e2e/library-views.spec.ts", "--reporter=json")
		cmd.Dir = filepath.Join("..", "..", "web")
		cmd.Env = append(browserEnv(), "S5_DEV_URL=http://"+ln.Addr().String()+"/",
			"PLAYWRIGHT_JSON_OUTPUT_FILE="+report)
		output := &browserOutput{}
		cmd.Stdout, cmd.Stderr = output, output
		runErr := cmd.Run()
		reportFile, openErr := os.Open(report)
		var raw []byte
		readErr := openErr
		if openErr == nil {
			raw, readErr = io.ReadAll(io.LimitReader(reportFile, 8<<20))
			_ = reportFile.Close()
		}
		if readErr != nil {
			t.Fatalf("playwright report: %v\n%s", readErr, output.String())
		}
		var got struct {
			Stats struct{ Expected, Unexpected, Skipped, Flaky int }
		}
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatalf("playwright report: %v", err)
		}
		if runErr != nil {
			t.Fatalf("playwright: %v\n%s", runErr, output.String())
		}
		if got.Stats.Expected != 2 || got.Stats.Unexpected != 0 || got.Stats.Skipped != 0 || got.Stats.Flaky != 0 {
			t.Fatalf("playwright stats %+v", got.Stats)
		}
		t.Logf("LIBRARY-BROWSER-VIEWS passed=%d csp=production", got.Stats.Expected)
	})
}
