package library

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func navWorld(t *testing.T) *listWorld {
	t.Helper()
	w := newListWorld(t, 0)
	w.add("tmdb:401", kindMovie, "Mango", "All")
	w.add("tmdb:402", kindMovie, "Mike", "All")
	w.add("tmdb:403", kindMovie, "Mildred", "All")
	w.add("tmdb:404", kindMovie, "Zebra", "All")
	w.add("tmdb:405", kindMovie, "Apple", "All")
	return w
}

func navOracle(t *testing.T, w *listWorld, library LibraryID, desc bool) []browseOracle {
	t.Helper()
	return browseOracleOrder(t, browseOracleRows(t, w, library), "en", desc)
}

func navRevision(t *testing.T, w *listWorld, q BrowseQuery) int64 {
	t.Helper()
	page, err := w.lib.Browse(t.Context(), q)
	if err != nil {
		t.Fatalf("Browse: %v", err)
	}
	return page.CollectionRevision
}

func TestLibraryNavigationLetterAndRank(t *testing.T) {
	w := navWorld(t)
	base := BrowseQuery{Language: "en", Limit: 3}
	rev := navRevision(t, w, base)
	want := navOracle(t, w, 0, false)

	// Letter M lands on the first M title in current order.
	win, err := w.lib.Window(t.Context(), WindowQuery{
		Query: base, ExpectedCollectionRevision: rev, Mode: WindowByLetter, Letter: "M",
	})
	if err != nil {
		t.Fatalf("Window letter: %v", err)
	}
	wantRank := -1
	for i, row := range want {
		if strings.HasPrefix(row.name, "M") {
			wantRank = i
			break
		}
	}
	if wantRank < 0 || win.TargetStatus != "found" || win.StartRank != int64(wantRank) {
		t.Fatalf("letter window = rank %d status %q, want rank %d found", win.StartRank, win.TargetStatus, wantRank)
	}
	if int64(win.TargetID) != int64(want[wantRank].id) || len(win.Page.Items) == 0 || int64(win.Page.Items[0].ID) != int64(want[wantRank].id) {
		t.Fatalf("letter window head = %v target %d, want %d", win.Page.Items, win.TargetID, want[wantRank].id)
	}
	if win.Page.Total != int64(len(want)) || win.Page.CollectionRevision != rev {
		t.Fatalf("letter window total/rev = %d/%d, want %d/%d", win.Page.Total, win.Page.CollectionRevision, len(want), rev)
	}

	// Rank 60% lands on the independent oracle row at floor(.6*(total-1)).
	rank60 := int64(0.6 * float64(len(want)-1))
	win, err = w.lib.Window(t.Context(), WindowQuery{
		Query: base, ExpectedCollectionRevision: rev, Mode: WindowByRank, Rank: rank60,
	})
	if err != nil {
		t.Fatalf("Window rank: %v", err)
	}
	if win.StartRank != rank60 || int64(win.Page.Items[0].ID) != int64(want[rank60].id) {
		t.Fatalf("rank window = rank %d head %d, want rank %d id %d", win.StartRank, win.Page.Items[0].ID, rank60, want[rank60].id)
	}

	// Descending letter order: first M encountered descending.
	descQ := base
	descQ.Desc = true
	revDesc := navRevision(t, w, descQ)
	wantDesc := navOracle(t, w, 0, true)
	win, err = w.lib.Window(t.Context(), WindowQuery{
		Query: descQ, ExpectedCollectionRevision: revDesc, Mode: WindowByLetter, Letter: "M",
	})
	if err != nil {
		t.Fatalf("Window desc letter: %v", err)
	}
	wantRankDesc := -1
	for i, row := range wantDesc {
		if strings.HasPrefix(row.name, "M") {
			wantRankDesc = i
			break
		}
	}
	if win.StartRank != int64(wantRankDesc) || int64(win.Page.Items[0].ID) != int64(wantDesc[wantRankDesc].id) {
		t.Fatalf("desc letter window = rank %d head %d, want rank %d id %d", win.StartRank, win.Page.Items[0].ID, wantRankDesc, wantDesc[wantRankDesc].id)
	}
}

func TestLibrarySeekStableIDAndFilter(t *testing.T) {
	w := navWorld(t)
	// Filtered to the Even library: Alpha and the M titles are absent there.
	q := BrowseQuery{Language: "en", Limit: 2, LibraryID: w.libs["Even"]}
	rev := navRevision(t, w, q)
	want := navOracle(t, w, w.libs["Even"], false)
	if len(want) != 2 {
		t.Fatalf("oracle Even rows = %d, want 2", len(want))
	}
	win, err := w.lib.Window(t.Context(), WindowQuery{
		Query: q, ExpectedCollectionRevision: rev, Mode: WindowByID, TitleID: want[1].id,
	})
	if err != nil {
		t.Fatalf("Window id: %v", err)
	}
	if win.TargetStatus != "found" || win.StartRank != 1 || int64(win.Page.Items[0].ID) != int64(want[1].id) {
		t.Fatalf("id window = rank %d status %q head %v, want rank 1 id %d", win.StartRank, win.TargetStatus, win.Page.Items, want[1].id)
	}
	if win.Page.Total != 2 {
		t.Fatalf("filtered total = %d, want 2", win.Page.Total)
	}

	// An id outside the filtered order is honestly absent on the first page.
	win, err = w.lib.Window(t.Context(), WindowQuery{
		Query: q, ExpectedCollectionRevision: rev, Mode: WindowByID, TitleID: w.titles["tmdb:401"],
	})
	if err != nil {
		t.Fatalf("Window absent id: %v", err)
	}
	if win.TargetStatus != "absent" || win.TargetID != 0 || win.StartRank != 0 {
		t.Fatalf("absent window = status %q target %d rank %d", win.TargetStatus, win.TargetID, win.StartRank)
	}
	if len(win.Page.Items) == 0 || int64(win.Page.Items[0].ID) != int64(want[0].id) {
		t.Fatalf("absent window head = %v, want first filtered %d", win.Page.Items, want[0].id)
	}

	// Rank past the end and a letter with no match are absent too.
	for name, wq := range map[string]WindowQuery{
		"rank past end": {Mode: WindowByRank, Rank: 99},
		"no letter":     {Mode: WindowByLetter, Letter: "Q"},
	} {
		wq.Query = q
		wq.ExpectedCollectionRevision = rev
		got, err := w.lib.Window(t.Context(), wq)
		if err != nil {
			t.Fatalf("Window %s: %v", name, err)
		}
		if got.TargetStatus != "absent" {
			t.Errorf("%s status = %q, want absent", name, got.TargetStatus)
		}
	}
}

func TestLibraryNavigationStaleAndInvalid(t *testing.T) {
	w := navWorld(t)
	base := BrowseQuery{Language: "en"}
	rev := navRevision(t, w, base)

	if _, err := w.lib.Window(t.Context(), WindowQuery{
		Query: base, ExpectedCollectionRevision: rev + 1, Mode: WindowByRank, Rank: 1,
	}); err == nil {
		t.Fatal("stale expected revision was accepted")
	} else {
		var stale ListCursorStale
		if !errors.As(err, &stale) {
			t.Fatalf("stale revision error = %v, want ListCursorStale", err)
		}
	}
	for name, wq := range map[string]WindowQuery{
		"bad mode":         {Mode: "page", Rank: 1},
		"bad id":           {Mode: WindowByID},
		"negative rank":    {Mode: WindowByRank, Rank: -1},
		"multi letter":     {Mode: WindowByLetter, Letter: "MN"},
		"lowercase letter": {Mode: WindowByLetter, Letter: "m"},
	} {
		wq.Query = base
		wq.ExpectedCollectionRevision = rev
		if _, err := w.lib.Window(t.Context(), wq); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s error = %v, want invalid input", name, err)
		}
	}
	// Letter jumps require title sort.
	yearQ := BrowseQuery{Language: "en", Sort: "year"}
	if _, err := w.lib.Window(t.Context(), WindowQuery{
		Query: yearQ, ExpectedCollectionRevision: rev, Mode: WindowByLetter, Letter: "M",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("letter on year sort error = %v, want invalid input", err)
	}
	// A window carrying a cursor is refused.
	cursorQ := base
	cursorQ.After = BrowseCursorFromToken("x")
	if _, err := w.lib.Window(t.Context(), WindowQuery{
		Query: cursorQ, ExpectedCollectionRevision: rev, Mode: WindowByRank, Rank: 0,
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("window with cursor error = %v, want invalid input", err)
	}
}

func TestLibraryAnchorBoundsAndSeek(t *testing.T) {
	w := newListWorld(t, 60)
	for i := range 30 {
		w.add(fmt.Sprintf("tmdb:7%03d", i), kindMovie, fmt.Sprintf("Title %02d", 29-i), "All")
	}
	q := BrowseQuery{Language: "en", Limit: 5}
	rev := navRevision(t, w, q)
	want := navOracle(t, w, 0, false)

	start := time.Now()
	page, err := w.lib.Anchors(t.Context(), q)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Anchors: %v", err)
	}
	if elapsed > 100*time.Millisecond {
		t.Fatalf("Anchors took %v, want under 100ms", elapsed)
	}
	if page.Total != int64(len(want)) || page.CollectionRevision != rev {
		t.Fatalf("anchors total/rev = %d/%d, want %d/%d", page.Total, page.CollectionRevision, len(want), rev)
	}
	if len(page.Anchors) == 0 || len(page.Anchors) > maxAnchors {
		t.Fatalf("anchors count = %d, want 1..500", len(page.Anchors))
	}
	encoded, err := json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	if len(encoded) >= maxAnchorBytes {
		t.Fatalf("anchor page encodes %d bytes, want < %d", len(encoded), maxAnchorBytes)
	}
	seen := map[TitleID]bool{}
	var lastRank int64 = -1
	for _, anchor := range page.Anchors {
		if len(anchor.Seek) > maxSeekToken {
			t.Fatalf("anchor seek %d chars exceeds %d", len(anchor.Seek), maxSeekToken)
		}
		if anchor.Rank <= lastRank {
			t.Fatalf("anchor ranks not increasing at %d", anchor.Rank)
		}
		lastRank = anchor.Rank
		if int64(anchor.TitleID) != int64(want[anchor.Rank].id) {
			t.Fatalf("anchor rank %d id %d, want oracle %d", anchor.Rank, anchor.TitleID, want[anchor.Rank].id)
		}
		if seen[anchor.TitleID] {
			t.Fatalf("anchor title %d duplicated", anchor.TitleID)
		}
		seen[anchor.TitleID] = true
		// The seek token is a real Browse continuation landing on the anchor.
		if anchor.Rank > 0 {
			continued, err := w.lib.Browse(t.Context(), BrowseQuery{
				Language: "en", Limit: 2, After: BrowseCursorFromToken(anchor.Seek),
			})
			if err != nil {
				t.Fatalf("Browse from anchor seek rank %d: %v", anchor.Rank, err)
			}
			if len(continued.Items) == 0 || int64(continued.Items[0].ID) != int64(anchor.TitleID) {
				t.Fatalf("anchor seek rank %d head = %v, want %d", anchor.Rank, continued.Items, anchor.TitleID)
			}
		}
	}

	// One jump costs one Window call landing exactly on the anchor row,
	// with no duplicate ids across the landed window.
	start = time.Now()
	win, err := w.lib.Window(t.Context(), WindowQuery{
		Query: q, ExpectedCollectionRevision: rev, Mode: WindowByID, TitleID: page.Anchors[len(page.Anchors)/2].TitleID,
	})
	elapsed = time.Since(start)
	if err != nil {
		t.Fatalf("Window anchor id: %v", err)
	}
	if elapsed > 100*time.Millisecond {
		t.Fatalf("Window took %v, want under 100ms", elapsed)
	}
	if win.TargetStatus != "found" {
		t.Fatalf("anchor window status = %q, want found", win.TargetStatus)
	}
	ids := map[TitleID]bool{}
	for _, item := range win.Page.Items {
		if ids[item.ID] {
			t.Fatalf("window duplicates title %d", item.ID)
		}
		ids[item.ID] = true
	}
}
