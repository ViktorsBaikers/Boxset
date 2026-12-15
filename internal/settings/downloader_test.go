package settings

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestSettingsDownloader proves the wizard-origin save path the onboarding
// downloader step uses: the same current-authorized CAS owner transaction
// as the settings page, with a bad origin and a stale revision refused
// before any revision advances and no secret ever projected.
func TestSettingsDownloader(t *testing.T) {
	fx := newFixture(t)
	owner := fx.createClient(t)
	ctx := t.Context()

	snap, err := fx.svc.Read(ctx, fx.actor, fx.current, KindClient, "cinema")
	if err != nil {
		t.Fatal(err)
	}

	req := SaveRequest{
		RequestID: strings.Repeat("f", 32), ExpectedRevision: snap.Revision,
		SchemaRevision: owner.Revision, SchemaDigest: owner.Digest,
		Origin: OriginWizardDownloader,
		Values: []Value{
			{FieldID: "priority", Kind: "integer", Value: "7"},
			{FieldID: "category", Kind: "string", Value: "series"},
		},
	}
	result, err := fx.svc.Save(ctx, fx.actor, fx.current, KindClient, "cinema", req)
	if err != nil {
		t.Fatal(err)
	}
	if result.Operation.State != "committed" || result.Snapshot.Revision != snap.Revision+1 {
		t.Fatalf("wizard save = %+v revision %d, want committed/%d", result.Operation, result.Snapshot.Revision, snap.Revision+1)
	}
	if marshaled, _ := json.Marshal(result); strings.Contains(string(marshaled), "correct horse battery") {
		t.Fatalf("wizard save leaks secret: %s", marshaled)
	}
	var category string
	for _, v := range result.Snapshot.Values {
		if v.FieldID == "category" {
			category = v.Value
		}
	}
	if category != "series" {
		t.Fatalf("saved category = %q, want series (%+v)", category, result.Snapshot.Values)
	}

	// A refused origin never reaches the owner transaction.
	badOrigin := req
	badOrigin.RequestID = strings.Repeat("1", 32)
	badOrigin.ExpectedRevision = result.Snapshot.Revision
	badOrigin.Origin = "settings.unknown"
	if _, err := fx.svc.Save(ctx, fx.actor, fx.current, KindClient, "cinema", badOrigin); err == nil {
		t.Fatal("unknown origin must refuse")
	}

	// Stale expected revision refuses without advancing the revision.
	stale := req
	stale.RequestID = strings.Repeat("2", 32)
	if _, err := fx.svc.Save(ctx, fx.actor, fx.current, KindClient, "cinema", stale); err == nil {
		t.Fatal("stale wizard save must refuse")
	}
	after, err := fx.svc.Read(ctx, fx.actor, fx.current, KindClient, "cinema")
	if err != nil {
		t.Fatal(err)
	}
	if after.Revision != result.Snapshot.Revision {
		t.Fatalf("revision after refusals = %d, want %d", after.Revision, result.Snapshot.Revision)
	}

	// Lost-ack reconciliation: the accepted wizard request is found by id.
	reconciled, err := fx.svc.Receipt(ctx, fx.actor, fx.current, KindClient, "cinema", req.RequestID)
	if err != nil || reconciled.State != "committed" {
		t.Fatalf("wizard receipt = %+v, %v", reconciled, err)
	}
	m14Marker(t, "M14-R3-PASS")
}
