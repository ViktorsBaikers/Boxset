package library

import "testing"

func TestEverydayLifecycleSections(t *testing.T) {
	cases := []struct {
		state      string
		statusRead bool
		attention  string
		health     string
		summary    string
	}{
		{"ready", true, "unavailable", "ready", "ready/none"},
		{"starting", true, "recovering", "recovering", "starting/initialization_unavailable"},
		{"recovering", true, "recovering", "recovering", "recovering/recovery_pending"},
		{"draining", true, "unavailable", "unavailable", "draining/draining"},
		{"ready", false, "unavailable", "unavailable", ""},
		{"bogus", true, "unavailable", "unavailable", ""},
		{"", true, "unavailable", "unavailable", ""},
	}
	for _, tc := range cases {
		attention, health := EverydayLifecycleSections(tc.state, tc.statusRead)
		if attention.State != tc.attention || health.State != tc.health {
			t.Fatalf("%s/statusRead=%v states = %s/%s, want %s/%s", tc.state, tc.statusRead, attention.State, health.State, tc.attention, tc.health)
		}
		if tc.summary == "" {
			if len(attention.Items) != 0 || len(health.Items) != 0 {
				t.Fatalf("%s: unavailable arms must carry no items, got %+v/%+v", tc.state, attention.Items, health.Items)
			}
			continue
		}
		items := health.Items
		if tc.state == "ready" {
			if len(attention.Items) != 0 {
				t.Fatalf("ready attention must be unavailable with no items: %+v", attention.Items)
			}
		} else {
			items = attention.Items
			if len(health.Items) != 1 || health.Items[0] != attention.Items[0] {
				t.Fatalf("%s arms must carry the same one summary: %+v/%+v", tc.state, attention.Items, health.Items)
			}
		}
		if len(items) != 1 || items[0].State+"/"+items[0].Condition != tc.summary {
			t.Fatalf("%s summary = %+v, want %s", tc.state, items, tc.summary)
		}
	}
}

func TestEverydayHomeUnavailableSectionsAreNotEmpty(t *testing.T) {
	active := EverydayUnavailableActive(100)
	if active.State != "unavailable" || active.Evidence.State != "unavailable" || len(active.Items) != 0 {
		t.Fatalf("active = %+v", active)
	}
	recent := EverydayUnavailableRecent(100)
	if recent.State != "unavailable" || recent.Evidence.State != "unavailable" || len(recent.Items) != 0 {
		t.Fatalf("recent = %+v", recent)
	}
}

func TestAssembleEverydayHomeOrder(t *testing.T) {
	attention, health := EverydayLifecycleSections("ready", true)
	page := AssembleEverydayHome(attention, EverydayUnavailableActive(1),
		EverydayNextSection{Kind: "next", State: "empty", Items: []EverydayEvent{}},
		EverydayUnavailableRecent(1), health)
	kinds := []string{"attention", "active", "next", "recent", "health"}
	if len(page.Sections) != 5 {
		t.Fatalf("sections = %d, want 5", len(page.Sections))
	}
	for i, kind := range kinds {
		if page.Sections[i].Kind != kind {
			t.Fatalf("section %d kind = %s, want %s", i, page.Sections[i].Kind, kind)
		}
	}
	if page.Sections[1].Active == nil || page.Sections[3].Recent == nil {
		t.Fatalf("arms missing: %+v", page.Sections)
	}
}

func TestValidateEverydayHomeQuery(t *testing.T) {
	if err := ValidateEverydayHomeQuery(EverydayHomeQuery{Language: "en", Zone: "UTC"}); err != nil {
		t.Fatalf("valid query refused: %v", err)
	}
	for _, q := range []EverydayHomeQuery{
		{Language: "", Zone: "UTC"},
		{Language: "en", Zone: ""},
		{Language: "en", Zone: "Not/AZone"},
	} {
		if err := ValidateEverydayHomeQuery(q); err == nil {
			t.Fatalf("query %+v accepted, want refusal", q)
		}
	}
}
