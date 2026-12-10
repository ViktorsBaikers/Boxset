package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// The HTTP reader and the library Rollups reader agree after real slot
// writes, and a no-op replay changes neither. Expectations are literal:
// enrolled movie = missing, then on_disk at 4242 bytes, then upgrade.
// The test's own letter map reads each rollup spine; it does not
// recompute a projection from base rows.
var spineLetterState = map[string]string{
	"F": "on_disk", "U": "upgrade", "M": "missing", "L": "live", "S": "unaired", "O": "unmonitored",
}

type projectionPage struct {
	Items []struct {
		ID         int64  `json:"id"`
		MediaState string `json:"mediaState"`
		SizeBytes  int64  `json:"sizeBytes"`
		Spine      struct {
			Marks []struct {
				ID    string `json:"id"`
				State string `json:"state"`
			} `json:"marks"`
			FullCount    int64 `json:"fullCount"`
			OmittedCount int64 `json:"omittedCount"`
		} `json:"spine"`
	} `json:"items"`
	Total int64 `json:"total"`
}

func TestLibraryProjectionReaderAgrees(t *testing.T) {
	ctx := t.Context()
	var lib *library.Library
	var titleID library.TitleID
	var slotID library.SlotID
	ts := libraryServer(t, func(db *store.DB, l *library.Library) {
		lib = l
		id, err := l.AddLibrary(ctx, library.LibrarySpec{
			Name:     "Movies",
			Defaults: library.LibraryDefaults{Monitored: true, NamingLanguage: "en", SearchLanguage: "en", Profile: "HD-1080p"},
			Template: []library.TemplateSlot{{Key: "movie", Primary: true}},
		})
		if err != nil {
			t.Fatal(err)
		}
		r, err := l.AddMembership(ctx, library.MembershipRequest{LibraryID: id, MetadataID: "tmdb:900", Kind: "movie", Name: "Projection Film"})
		if err != nil {
			t.Fatal(err)
		}
		titleID, slotID = r.TitleID, r.SlotIDs[0]
	})
	defer ts.Close()

	get := func(step string) projectionPage {
		t.Helper()
		resp, err := http.Get(ts.URL + "/api/v1/library/titles?language=en")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: status = %d", step, resp.StatusCode)
		}
		var page projectionPage
		if err := json.NewDecoder(resp.Body).Decode(&page); err != nil {
			t.Fatal(err)
		}
		if page.Total != 1 || len(page.Items) != 1 {
			t.Fatalf("%s: page = %+v, want one title", step, page)
		}
		return page
	}
	agree := func(step string) projectionPage {
		t.Helper()
		page := get(step)
		rs, err := lib.Rollups(ctx, titleID)
		if err != nil {
			t.Fatal(err)
		}
		if len(rs) != 1 {
			t.Fatalf("%s: Rollups = %v, want one slot", step, rs)
		}
		r := rs[0]
		it := page.Items[0]
		if it.MediaState != spineLetterState[r.Spine] {
			t.Errorf("%s: HTTP mediaState %q, rollup spine %q", step, it.MediaState, r.Spine)
		}
		if len(it.Spine.Marks) != 1 || it.Spine.Marks[0].State != spineLetterState[r.Spine] {
			t.Errorf("%s: HTTP marks %+v, rollup spine %q", step, it.Spine.Marks, r.Spine)
		}
		if it.Spine.FullCount != r.SpineFull || it.Spine.OmittedCount != r.SpineOmitted {
			t.Errorf("%s: HTTP full/omitted %d/%d, rollup %d/%d", step, it.Spine.FullCount, it.Spine.OmittedCount, r.SpineFull, r.SpineOmitted)
		}
		if it.SizeBytes != r.SizeBytes {
			t.Errorf("%s: HTTP sizeBytes %d, rollup %d", step, it.SizeBytes, r.SizeBytes)
		}
		return page
	}

	// Enrolled movie starts missing; readers agree.
	if page := agree("enrolled"); page.Items[0].MediaState != "missing" {
		t.Fatalf("enrolled mediaState = %q, want missing", page.Items[0].MediaState)
	}

	// A real write lands in both readers; replaying it changes neither.
	if err := lib.SetMovieSlot(ctx, library.MovieSlotChange{SlotID: slotID, State: "on_disk", SizeBytes: 4242}); err != nil {
		t.Fatal(err)
	}
	if page := agree("on_disk"); page.Items[0].MediaState != "on_disk" || page.Items[0].SizeBytes != 4242 {
		t.Fatalf("after write: %+v", page.Items[0])
	}
	before, err := lib.Rollups(ctx, titleID)
	if err != nil {
		t.Fatal(err)
	}
	if err := lib.SetMovieSlot(ctx, library.MovieSlotChange{SlotID: slotID, State: "on_disk", SizeBytes: 4242}); err != nil {
		t.Fatal(err)
	}
	after, err := lib.Rollups(ctx, titleID)
	if err != nil {
		t.Fatal(err)
	}
	if len(before) != 1 || len(after) != 1 || before[0] != after[0] {
		t.Fatalf("no-op replay moved the rollup: %v -> %v", before, after)
	}
	agree("after no-op replay")

	// A second real change moves both readers again (positive control).
	if err := lib.SetMovieSlot(ctx, library.MovieSlotChange{SlotID: slotID, State: "upgrade", SizeBytes: 4242}); err != nil {
		t.Fatal(err)
	}
	if page := agree("upgrade"); page.Items[0].MediaState != "upgrade" {
		t.Fatalf("after second write mediaState = %q, want upgrade", page.Items[0].MediaState)
	}
}
