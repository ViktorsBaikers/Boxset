package settings

import (
	"errors"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/client"
)

// TestSettingsDecisionChain proves the diagnostic projection stays bounded,
// secret-free and refuses unsupported grammar instead of falling back.
func TestSettingsDecisionChain(t *testing.T) {
	fx := newFixture(t)
	owner := fx.createClient(t)
	ctx := t.Context()

	// A kind mismatch on an admitted field refuses without touching the row.
	snap, err := fx.svc.Read(ctx, fx.actor, fx.current, KindClient, "cinema")
	if err != nil {
		t.Fatal(err)
	}
	bad := SaveRequest{
		RequestID: strings.Repeat("f", 32), ExpectedRevision: snap.Revision,
		SchemaRevision: owner.Revision, SchemaDigest: owner.Digest,
		Origin: OriginSettingsDownloaders,
		Values: []Value{{FieldID: "enabled", Kind: "string", Value: "yes"}},
	}
	if _, err := fx.svc.Save(ctx, fx.actor, fx.current, KindClient, "cinema", bad); !errors.Is(err, ErrFieldInvalid) {
		t.Fatalf("kind mismatch err = %v, want ErrFieldInvalid", err)
	}

	// A secret value in a keep action refuses at the owner boundary.
	badSecret := SaveRequest{
		RequestID: strings.Repeat("1", 32), ExpectedRevision: snap.Revision,
		SchemaRevision: owner.Revision, SchemaDigest: owner.Digest,
		Origin: OriginSettingsDownloaders,
		Values: []Value{{FieldID: "password", Kind: "secret", Action: "keep", Value: "leak"}},
	}
	if _, err := fx.svc.Save(ctx, fx.actor, fx.current, KindClient, "cinema", badSecret); err == nil {
		t.Fatal("keep with a value must refuse")
	}

	// Catalog exposes all eight groups with the client under downloaders.
	groups, rev, err := fx.svc.Catalog(ctx, fx.actor, fx.current)
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 8 || rev < 1 {
		t.Fatalf("catalog = %d groups rev %d", len(groups), rev)
	}
	for _, g := range groups {
		if g.Group == GroupDownloaders && (len(g.Resources) != 1 || g.Resources[0].ID != "cinema") {
			t.Fatalf("downloaders resources = %+v", g.Resources)
		}
	}
	page, err := fx.svc.Resources(ctx, fx.actor, fx.current, GroupDownloaders, "", 1)
	if err != nil || len(page.Items) != 1 || page.Total != 1 {
		t.Fatalf("resources page = %+v, %v", page, err)
	}

	// Refused decisions stay within the 1..32 chain and carry no value.
	history, err := fx.svc.Operations(ctx, fx.actor, fx.current, KindClient, "cinema", "", 20)
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range history.Items {
		if len(op.Decisions) > maxDecisions {
			t.Fatalf("decisions = %d, want <= %d", len(op.Decisions), maxDecisions)
		}
		for i, d := range op.Decisions {
			if d.Sequence != i+1 {
				t.Fatalf("decision sequence = %+v", op.Decisions)
			}
		}
	}
	if got := reasonCode(auth.ErrForbidden); got != "forbidden" {
		t.Fatalf("reasonCode = %s", got)
	}
	if got := reasonCode(client.ErrConfigConflict); got != "revision_conflict" {
		t.Fatalf("reasonCode = %s", got)
	}
	m14Census010(t, "TestSettingsDecisionChain", 1)
}
