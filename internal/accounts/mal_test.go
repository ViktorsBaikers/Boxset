package accounts_test

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/accounts"
)

func TestMALPKCEFlow(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	h.configure(t, "mal")
	start, err := h.svc.Start(ctx, "mal", accounts.ModeCode, testRedirect)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(start.AuthorizeURL)
	if err != nil {
		t.Fatal(err)
	}
	if u.Query().Get("code_challenge") == "" || u.Query().Get("code_challenge_method") != "S256" {
		t.Fatalf("authorize URL = %q, want PKCE S256", start.AuthorizeURL)
	}
	acct, err := h.svc.CompleteCode(ctx, "mal", "auth-code-mal", testRedirect)
	if err != nil || acct.Status != accounts.StatusConnected {
		t.Fatalf("complete = %+v err %v", acct, err)
	}
	if !strings.Contains(h.fake.lastBody, "code_verifier=") {
		t.Fatalf("token body missing PKCE verifier: %q", h.fake.lastBody)
	}
}
