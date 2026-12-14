package accounts_test

import (
	"context"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/accounts"
)

func TestSimklNoInventedRefresh(t *testing.T) {
	h := newHarness(t)
	acct := h.connect(t, "simkl")
	if acct.ExpiresAt != nil {
		t.Fatalf("simkl expiry invented: %v", acct.ExpiresAt)
	}
	p, _ := accounts.ProviderByID("simkl")
	if p.Refresh {
		t.Fatal("simkl must not claim a refresh grant it does not offer")
	}
	tok, err := h.svc.AccessToken(context.Background(), "simkl")
	if err != nil || tok != "simkl-access-sentinel" {
		t.Fatalf("token = %q err %v", tok, err)
	}
	if strings.Contains(h.fake.lastBody, "refresh") {
		t.Fatalf("simkl sent a refresh grant: %q", h.fake.lastBody)
	}
}
