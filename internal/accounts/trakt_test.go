package accounts_test

import (
	"context"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/accounts"
)

func TestTraktDeviceFlow(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	h.configure(t, "trakt")
	start, err := h.svc.Start(ctx, "trakt", accounts.ModeDevice, "")
	if err != nil {
		t.Fatal(err)
	}
	if start.UserCode != "ABCD1234" || !strings.Contains(start.VerificationURL, "trakt.tv") {
		t.Fatalf("device start = %+v", start)
	}
	if !strings.Contains(h.fake.lastURL, "api.trakt.tv/oauth/device/code") {
		t.Fatalf("device URL = %q", h.fake.lastURL)
	}
	acct, err := h.svc.CompleteDevice(ctx, "trakt")
	if err != nil || acct.Status != accounts.StatusConnected {
		t.Fatalf("complete = %+v err %v", acct, err)
	}
	if acct.Guide.RegistrationURL != "https://trakt.tv/oauth/applications" || len(acct.Guide.Steps) == 0 {
		t.Fatalf("guide = %+v", acct.Guide)
	}
}
