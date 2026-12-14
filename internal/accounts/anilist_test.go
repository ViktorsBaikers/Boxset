package accounts_test

import (
	"context"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/accounts"
)

func TestAniListGraphQLProfile(t *testing.T) {
	h := newHarness(t)
	h.connect(t, "anilist")
	verified, err := h.svc.Verify(context.Background(), "anilist")
	if err != nil {
		t.Fatal(err)
	}
	if verified.Identity != "casey#11" {
		t.Fatalf("identity = %q, want casey#11", verified.Identity)
	}
	if !strings.Contains(h.fake.lastBody, "Viewer") {
		t.Fatalf("profile was not the GraphQL Viewer query: %q", h.fake.lastBody)
	}
	p, _ := accounts.ProviderByID("anilist")
	if p.Refresh {
		t.Fatal("anilist must not claim a refresh grant it does not offer")
	}
}
