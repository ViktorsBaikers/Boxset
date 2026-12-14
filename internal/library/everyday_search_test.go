package library

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"testing"
)

type everydaySearchFixture struct {
	People []struct {
		ID       int64    `json:"id"`
		Name     string   `json:"name"`
		KnownFor []string `json:"knownFor"`
	} `json:"people"`
	KindOrder []string `json:"kindOrder"`
}

func loadEverydaySearchFixture(t *testing.T) everydaySearchFixture {
	t.Helper()
	b, err := os.ReadFile("testdata/everyday_search.json")
	if err != nil {
		t.Fatal(err)
	}
	var fx everydaySearchFixture
	if err := json.Unmarshal(b, &fx); err != nil {
		t.Fatal(err)
	}
	return fx
}

func fixturePeople(fx everydaySearchFixture) EverydayPersonPage {
	out := EverydayPersonPage{Total: new(int64(len(fx.People)))}
	for _, p := range fx.People {
		out.People = append(out.People, EverydayPersonRef{ID: p.ID, Name: p.Name, KnownFor: p.KnownFor})
	}
	return out
}

func runEverydaySearch(t *testing.T, w *searchWorld, q EverydaySearchQuery, people EverydayPersonPage, peopleUnavailable bool, canManage bool) EverydaySearchPage {
	t.Helper()
	var page EverydaySearchPage
	err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
		var err error
		page, err = EverydaySearch(t.Context(), tx, q, people, peopleUnavailable, canManage)
		return err
	})
	if err != nil {
		t.Fatalf("EverydaySearch %+v: %v", q, err)
	}
	return page
}

func TestEverydaySearchWalkLimitOne(t *testing.T) {
	w := newSearchWorld(t)
	w.addTitle("Ocean")
	w.addTitle("Office")
	fx := loadEverydaySearchFixture(t)

	seen := map[string]bool{}
	var ids []string
	var kindsInOrder []string
	cursor := ""
	for i := range 50 {
		page := runEverydaySearch(t, w, EverydaySearchQuery{Q: "o", Limit: 1, Cursor: cursor}, fixturePeople(fx), false, true)
		if len(page.Kinds) != 4 {
			t.Fatalf("kinds = %+v, want 4", page.Kinds)
		}
		for _, it := range page.Items {
			if seen[it.ID] {
				t.Fatalf("duplicate result %s in walk", it.ID)
			}
			seen[it.ID] = true
			ids = append(ids, it.ID)
			if len(kindsInOrder) == 0 || kindsInOrder[len(kindsInOrder)-1] != it.Kind {
				kindsInOrder = append(kindsInOrder, it.Kind)
			}
		}
		if page.NextCursor == nil {
			if page.Total == nil {
				t.Fatal("complete walk must state a total")
			}
			if int(*page.Total) != len(ids) {
				t.Fatalf("walked %d ids, total says %d", len(ids), *page.Total)
			}
			break
		}
		cursor = *page.NextCursor
		if i == 49 {
			t.Fatal("walk did not terminate")
		}
	}
	for _, want := range fx.KindOrder {
		found := false
		for _, k := range kindsInOrder {
			if k == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("kind %s missing from walk kinds %v (ids %v)", want, kindsInOrder, ids)
		}
	}
	// Person id 1 and a title id may share the number; ids stay kind-scoped.
	if !seen["person:1"] {
		t.Fatalf("person:1 missing from %v", ids)
	}
}

func TestEverydaySearchShortNormalizedSemantics(t *testing.T) {
	w := newSearchWorld(t)
	id := w.addTitle("Up")
	people := EverydayPersonPage{Total: new(int64(0))}
	for _, q := range []string{"u", "UP", "  up  "} {
		page := runEverydaySearch(t, w, EverydaySearchQuery{Q: q, Limit: 50}, people, false, true)
		if page.Query != "u" && page.Query != "up" {
			t.Fatalf("q %q normalized to %q", q, page.Query)
		}
		found := false
		for _, it := range page.Items {
			if it.Kind == "title" && it.TitleID != nil && *it.TitleID == int64(id) {
				found = true
				if it.Href != "/movies/"+itoa(id) {
					t.Fatalf("href = %q", it.Href)
				}
			}
		}
		if !found {
			t.Fatalf("short query %q did not find title %d: %+v", q, id, page.Items)
		}
	}
	// A longer literal term does not prefix-match the short title.
	page := runEverydaySearch(t, w, EverydaySearchQuery{Q: "upp", Limit: 50}, people, false, true)
	for _, it := range page.Items {
		if it.Kind == "title" {
			t.Fatalf("literal %q matched short title: %+v", "upp", it)
		}
	}
}

func itoa(id TitleID) string {
	return strconv.FormatInt(int64(id), 10)
}

func TestEverydaySearchPeopleOutageRetainsFrontier(t *testing.T) {
	w := newSearchWorld(t)
	w.addTitle("Up")
	page := runEverydaySearch(t, w, EverydaySearchQuery{Q: "up", Limit: 50}, EverydayPersonPage{}, true, true)
	if page.Kinds[1].Kind != "person" || page.Kinds[1].State != "unavailable" {
		t.Fatalf("person kind = %+v, want unavailable", page.Kinds[1])
	}
	if len(page.Items) == 0 || page.Items[0].Kind != "title" {
		t.Fatalf("local kinds must survive a people outage: %+v", page.Items)
	}
	if page.NextCursor == nil {
		t.Fatal("people outage must retain a retry frontier cursor")
	}
	if page.Total != nil {
		t.Fatalf("total fabricated while people unavailable: %d", *page.Total)
	}
}

func TestEverydaySearchManageGate(t *testing.T) {
	w := newSearchWorld(t)
	people := EverydayPersonPage{Total: new(int64(0))}
	shared := runEverydaySearch(t, w, EverydaySearchQuery{Q: "health", Limit: 50}, people, false, false)
	for _, it := range shared.Items {
		if it.ID == "action:health" || it.Kind == "setting" {
			t.Fatalf("shared reader saw gated result %+v", it)
		}
	}
	manager := runEverydaySearch(t, w, EverydaySearchQuery{Q: "health", Limit: 50}, people, false, true)
	found := false
	for _, it := range manager.Items {
		if it.ID == "action:health" && it.Href == "/health" {
			found = true
		}
	}
	if !found {
		t.Fatalf("manager health action missing: %+v", manager.Items)
	}
}

func TestEverydaySearchCursorTamperAndValidation(t *testing.T) {
	w := newSearchWorld(t)
	people := EverydayPersonPage{}
	for _, q := range []EverydaySearchQuery{
		{Q: "up", Cursor: "not-a-cursor"},
		{Q: "up", Cursor: "eyJ2IjoyfQ"}, // {"v":2} wrong version/query
		{Q: ""},
		{Q: "up", Limit: 51},
		{Q: "up", Language: "not a language!!"},
	} {
		err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
			_, err := EverydaySearch(t.Context(), tx, q, people, false, true)
			return err
		})
		if !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("query %+v err = %v, want ErrInvalidInput", q, err)
		}
	}
}
