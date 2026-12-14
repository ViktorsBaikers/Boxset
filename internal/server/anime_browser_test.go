//go:build e2e && unix

package server

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// TestAnimeBrowser runs the real anime spec against the production server
// and built SPA. The fixture seeds through the canonical library owner:
// an anime-default library, one series title enrolled through it, a
// recorded multilingual alias (also recorded for a second title, so the
// collision word is honest), and one corroborated namespaced cross-ID.
func TestAnimeBrowser(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(t.Context(), dir+"/store.db", store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	setup := auth.NewSetup(db, auth.NewHasher(), dir)
	if _, err := setup.Arm(t.Context(), "synthetic-anime-browser-token"); err != nil {
		t.Fatal(err)
	}
	if _, err := setup.Create(t.Context(), auth.Verifier("synthetic-anime-browser-token"), "owner", "correct horse battery staple"); err != nil {
		t.Fatal(err)
	}
	owner := library.New(db)
	libraryID, err := owner.AddLibrary(t.Context(), library.LibrarySpec{
		Name:     "Anime",
		Defaults: library.LibraryDefaults{Monitored: true, NamingLanguage: "en", SearchLanguage: "en", Profile: "HD-1080p"},
		Template: []library.TemplateSlot{{Key: "main", Primary: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := owner.SetAnimeDefaults(t.Context(), libraryID, library.AnimeDefaults{
		Enabled: true, PreferredOrder: "seasonal",
		MetadataSources: []string{"fribb_anime_lists"},
	}, 0); err != nil {
		t.Fatal(err)
	}
	title, err := owner.AddMembership(t.Context(), library.MembershipRequest{
		LibraryID: libraryID, MetadataID: "tmdb:16420", Kind: "series", Name: "Attack on Titan",
	})
	if err != nil {
		t.Fatal(err)
	}
	other, err := owner.AddMembership(t.Context(), library.MembershipRequest{
		LibraryID: libraryID, MetadataID: "tmdb:99999", Kind: "series", Name: "Other Title",
	})
	if err != nil {
		t.Fatal(err)
	}
	src := library.SourceRef{
		Family: "fribb_anime_lists", Release: "fixture", Schema: "v1",
		PayloadSHA256: strings.Repeat("a", 64), LicenceID: "attribution-required",
		AttributionID: "fribb-anime-lists", ObservedAt: 1700000000,
	}
	alias := library.AnimeAliasRecord{
		Text: "進撃の巨人", Role: "original", Language: "ja", Script: "Jpan",
		Direction: "ltr", Source: src, EvidenceSHA256: strings.Repeat("b", 64),
	}
	alias.TitleID = title.TitleID
	if err := owner.RecordAnimeAlias(t.Context(), alias); err != nil {
		t.Fatal(err)
	}
	alias.TitleID = other.TitleID
	if err := owner.RecordAnimeAlias(t.Context(), alias); err != nil {
		t.Fatal(err)
	}
	if err := owner.RecordCrossID(t.Context(), library.CrossIDObservation{
		Left:    library.ExternalTitleRef{Namespace: "anidb", ID: "9409"},
		Right:   library.ExternalTitleRef{Namespace: "anilist", ID: "117929"},
		TitleID: title.TitleID, Disposition: "corroborated",
		Source: src, EvidenceSHA256: strings.Repeat("c", 64),
	}); err != nil {
		t.Fatal(err)
	}

	s, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	s.Attach(Backend{
		Setup: setup, DB: db, Library: owner,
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
	report := filepath.Join(t.TempDir(), "anime.json")
	cmd := browserCommand(ctx, "bun", filepath.Join("node_modules", "@playwright", "test", "cli.js"),
		"test", "e2e/anime.spec.ts", "--reporter=json")
	cmd.Dir = filepath.Join("..", "..", "web")
	cmd.Env = append(browserEnv(), "S5_DEV_URL=http://"+ln.Addr().String()+"/",
		"ANIME_TITLE_REF="+strconv.FormatInt(int64(title.TitleID), 10),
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
	t.Logf("ANIME-BROWSER passed=%d csp=production", got.Stats.Expected)
}
