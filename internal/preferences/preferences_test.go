package preferences

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
)

type fakeStore struct {
	rows     map[string]Snapshot
	requests map[string]StoredRequest
	inserts  int
}

func newFake() *fakeStore {
	return &fakeStore{rows: map[string]Snapshot{}, requests: map[string]StoredRequest{}}
}

func (f *fakeStore) GetUserPreference(_ context.Context, key string) (Snapshot, bool, error) {
	s, ok := f.rows[key]
	return s, ok, nil
}

func (f *fakeStore) InsertUserPreference(_ context.Context, key string, _ int64, snap Snapshot) error {
	f.inserts++
	f.rows[key] = snap
	return nil
}

func (f *fakeStore) CASUserPreference(_ context.Context, key string, expected int64, snap Snapshot) (bool, error) {
	cur, ok := f.rows[key]
	if !ok || cur.Revision != expected {
		return false, nil
	}
	f.rows[key] = snap
	return true, nil
}

func (f *fakeStore) FindPreferenceRequest(_ context.Context, key, id string) (StoredRequest, bool, error) {
	r, ok := f.requests[key+"\x00"+id]
	return r, ok, nil
}

func (f *fakeStore) InsertPreferenceRequest(_ context.Context, key, id, d string, snap Snapshot) error {
	f.requests[key+"\x00"+id] = StoredRequest{Digest: d, Snapshot: snap}
	return nil
}

var cookieUser = Subject{Key: "u1", UserID: 9007199254740993, Credential: "cookie"}

type prefCase struct {
	Name  string `json:"name"`
	Patch *struct {
		Theme         *string `json:"theme"`
		Density       *string `json:"density"`
		ReducedMotion *bool   `json:"reducedMotion"`
		Language      *string `json:"language"`
		Advanced      *bool   `json:"advanced"`
	} `json:"patch"`
	Expected   *int64 `json:"expected"`
	Theme      string `json:"theme"`
	Density    string `json:"density"`
	Language   string `json:"language"`
	Revision   int64  `json:"revision"`
	Configured bool   `json:"configured"`
	Error      string `json:"error"`
}

func TestPreferenceCases(t *testing.T) {
	body, err := os.ReadFile("testdata/preference-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []prefCase
	if err := json.Unmarshal(body, &cases); err != nil {
		t.Fatal(err)
	}
	store := newFake()
	svc := New(store)
	ctx := context.Background()
	// Absent read: defaults at revision 0, and the read creates nothing.
	snap, err := svc.Read(ctx, cookieUser)
	if err != nil {
		t.Fatal(err)
	}
	if snap != Default() || store.inserts != 0 {
		t.Fatalf("absent read = %+v inserts=%d, want default rev0 with no insert", snap, store.inserts)
	}
	for _, tc := range cases {
		if tc.Patch == nil {
			continue
		}
		if tc.Error != "" {
			_, _, err := svc.Patch(ctx, cookieUser, Patch{Theme: tc.Patch.Theme, Density: tc.Patch.Density, Language: tc.Patch.Language}, 0, "req-"+tc.Name)
			if err == nil {
				t.Fatalf("%s: want error %s", tc.Name, tc.Error)
			}
			continue
		}
		got, _, err := svc.Patch(ctx, cookieUser, Patch{
			Theme: tc.Patch.Theme, Density: tc.Patch.Density,
			ReducedMotion: tc.Patch.ReducedMotion, Language: tc.Patch.Language, Advanced: tc.Patch.Advanced,
		}, *tc.Expected, "req-"+tc.Name)
		if err != nil {
			t.Fatalf("%s: %v", tc.Name, err)
		}
		if got.Theme != tc.Theme || got.Density != tc.Density || got.Language != tc.Language ||
			got.Revision != tc.Revision || got.Configured != tc.Configured {
			t.Fatalf("%s: got %+v", tc.Name, got)
		}
	}
	if store.inserts != 1 {
		t.Fatalf("inserts=%d, want exactly the first CAS", store.inserts)
	}
}

func TestPreferenceReplayAndConflicts(t *testing.T) {
	svc := New(newFake())
	ctx := context.Background()
	patch := Patch{Theme: new("system")}
	first, replayed, err := svc.Patch(ctx, cookieUser, patch, 0, "req-1")
	if err != nil || replayed || first.Revision != 1 {
		t.Fatalf("first=%+v replayed=%v err=%v", first, replayed, err)
	}
	// Later edit moves revision; replay of req-1 still returns revision 1.
	if _, _, err := svc.Patch(ctx, cookieUser, Patch{Advanced: new(true)}, 1, "req-2"); err != nil {
		t.Fatal(err)
	}
	again, replayed, err := svc.Patch(ctx, cookieUser, patch, 0, "req-1")
	if err != nil || !replayed || again.Revision != 1 {
		t.Fatalf("replay=%+v replayed=%v err=%v", again, replayed, err)
	}
	// Same id, different payload conflicts.
	if _, _, err := svc.Patch(ctx, cookieUser, Patch{Theme: new("light")}, 0, "req-1"); !errors.Is(err, ErrReplayConflict) {
		t.Fatalf("changed payload err=%v", err)
	}
	// Stale expected revision conflicts; asserting absence after a row exists conflicts.
	if _, _, err := svc.Patch(ctx, cookieUser, Patch{Density: new("compact")}, 1, "req-3"); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale err=%v", err)
	}
	if _, _, err := svc.Patch(ctx, cookieUser, Patch{Density: new("compact")}, 0, "req-4"); !errors.Is(err, ErrConflict) {
		t.Fatalf("absent-assert err=%v", err)
	}
}

func TestPreferenceCredentialGate(t *testing.T) {
	svc := New(newFake())
	ctx := context.Background()
	key := Subject{Key: "u1", UserID: 7, Credential: "key"}
	bypass := Subject{Credential: "local_bypass"}
	if _, err := svc.Read(ctx, key); !errors.Is(err, ErrForbidden) {
		t.Fatalf("key read err=%v, want forbidden", err)
	}
	if _, _, err := svc.Patch(ctx, key, Patch{Theme: new("light")}, 0, "r"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("key patch err=%v, want forbidden", err)
	}
	if _, err := svc.Read(ctx, bypass); !errors.Is(err, ErrBypassConflict) {
		t.Fatalf("bypass read err=%v, want bypass conflict", err)
	}
	if _, _, err := svc.Patch(ctx, bypass, Patch{Theme: new("light")}, 0, "r"); !errors.Is(err, ErrBypassConflict) {
		t.Fatalf("bypass patch err=%v, want bypass conflict", err)
	}
	// Another user never sees this user's row.
	other := Subject{Key: "u2", UserID: 8, Credential: "cookie"}
	if _, _, err := svc.Patch(ctx, cookieUser, Patch{Theme: new("light")}, 0, "r1"); err != nil {
		t.Fatal(err)
	}
	snap, err := svc.Read(ctx, other)
	if err != nil || snap.Configured || snap.Theme != "dark" {
		t.Fatalf("other user snap=%+v err=%v, want absent default", snap, err)
	}
	if locales := Locales(); len(locales) != 1 || locales[0].Tag != "en" {
		t.Fatalf("locales=%+v, want the compiled en manifest", locales)
	}
}

// TestM14Preferences runs the preference-case inventory under the gate name.
func TestM14Preferences(t *testing.T) {
	TestPreferenceCases(t)
	m14Census012(t, "TestM14Preferences", 1)
}

// TestPreferenceSubject runs the credential/subject gate under the gate name.
func TestPreferenceSubject(t *testing.T) {
	TestPreferenceCredentialGate(t)
	m14Census012(t, "TestPreferenceSubject", 1)
}

// TestPreferenceCAS runs the replay/conflict inventory under the gate name.
func TestPreferenceCAS(t *testing.T) {
	TestPreferenceReplayAndConflicts(t)
	m14Census012(t, "TestPreferenceCAS", 1)
}
