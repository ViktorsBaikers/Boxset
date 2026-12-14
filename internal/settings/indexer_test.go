package settings

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/indexer"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
)

// TestSettingsIndexerImport proves the onboarding indexer step's consumer
// contract against the real indexer owner: a previewed manager change
// applies only its managed fields, a masked manager key never replaces the
// locally saved key, local-only limits survive, and replaying the same
// reviewed apply converges without writing again. The generic settings
// owner still admits only the client kind — indexer save stays with its
// own owner until a ProviderConfig producer lands.
func TestSettingsIndexerImport(t *testing.T) {
	fx := newFixture(t)
	client := outbound.New(outbound.Config{
		Slot:    func(context.Context) (func(), error) { return func() {}, nil },
		Version: "test",
	})
	source := indexer.New(fx.db, client, fx.keys, indexer.Config{Now: func() time.Time { return time.Unix(1000, 0) }})
	ctx := t.Context()

	saved, err := source.Save(ctx, indexer.SaveInput{
		Key: "news", Name: "News", Kind: "newznab", BaseURL: "http://old.test", APIPath: "/api",
		APIKey: "local-secret-1234", APILimit: 10, APIWindowSeconds: 60, GrabLimit: 7, GrabWindowSeconds: 120,
	})
	if err != nil {
		t.Fatal(err)
	}
	if saved.Masked != "••••1234" {
		t.Fatalf("saved mask = %q, want the local key mask", saved.Masked)
	}

	manager := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/indexer" || r.Header.Get("X-Api-Key") != "manager-key" {
			http.Error(w, "refused", http.StatusUnauthorized)
			return
		}
		body := []map[string]any{{
			"name": "News", "implementation": "newznab",
			"fields": []map[string]any{
				{"name": "baseUrl", "value": "http://new.test"},
				{"name": "apiPath", "value": "/api"},
				{"name": "apiKey", "value": "********"},
			},
		}}
		if encErr := json.NewEncoder(w).Encode(body); encErr != nil {
			t.Errorf("encode manager answer: %v", encErr)
		}
	}))
	defer manager.Close()

	preview, err := source.PullPreview(ctx, indexer.PullPreviewInput{BaseURL: manager.URL, APIKey: "manager-key"})
	if err != nil {
		t.Fatal(err)
	}
	sawBaseURL := false
	for _, change := range preview.Changes {
		if change.Field == "apiKey" && strings.Contains(change.Next+change.Current, "local-secret") {
			t.Fatalf("preview exposes local key material: %+v", change)
		}
		if change.Field == "baseUrl" && change.Action == "set" && change.Current == "http://old.test" && change.Next == "http://new.test" {
			sawBaseURL = true
		}
	}
	if !sawBaseURL || preview.Cursor != "" || preview.Actionable == 0 {
		t.Fatalf("preview = %+v, want one complete baseUrl change", preview)
	}

	apply := func() (indexer.PullApplyResult, error) {
		return source.PullApply(ctx, indexer.PullApplyInput{
			BaseURL: manager.URL, APIKey: "manager-key",
			PreviewID: preview.ID, Digest: preview.Digest,
			ManagerRevision: preview.ManagerRevision, LocalRevision: preview.LocalRevision,
			SchemaRevision: preview.SchemaRevision, TargetCount: preview.TargetCount, TargetRevision: preview.TargetRevision,
		})
	}
	result, err := apply()
	if err != nil {
		t.Fatal(err)
	}
	if result.Applied != 1 {
		t.Fatalf("apply = %+v, want 1 applied", result)
	}
	updated, err := source.Get(ctx, saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Only the managed baseUrl moved. The masked manager key is not a
	// replacement, so the local key (and its mask) and every local-only
	// limit survive byte for byte.
	if updated.BaseURL != "http://new.test" || updated.Masked != "••••1234" ||
		updated.APILimit != 10 || updated.APIWindowSeconds != 60 ||
		updated.GrabLimit != 7 || updated.GrabWindowSeconds != 120 {
		t.Fatalf("updated = %+v, want new baseUrl with local key/limits retained", updated)
	}

	// Replaying the exact reviewed request converges: no second write, no
	// revision bump, no duplicated import.
	replayed, err := apply()
	if err != nil {
		t.Fatal(err)
	}
	if replayed.Applied != 0 || replayed.Unchanged != 1 {
		t.Fatalf("replay = %+v, want converged unchanged", replayed)
	}
	again, err := source.Get(ctx, saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	if again.ConfigRevision != updated.ConfigRevision {
		t.Fatalf("replay rewrote source: revision %d -> %d", updated.ConfigRevision, again.ConfigRevision)
	}
}
