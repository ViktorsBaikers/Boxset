package grab

import (
	"database/sql"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/client"
	"github.com/ViktorsBaikers/Boxset/internal/decision"
)

// An accepted grab seals one original acquisition record per selected slot
// inside the intent transaction, under the retained release key. A replay
// sends no second add and writes no second original.
func TestGrabRetainsOriginals(t *testing.T) {
	fx := newGrabFixture(t)
	driver := &fakeDriver{ref: client.ItemRef{ClientID: "cinema", ItemID: "nzo-1"}}
	svc := fx.service(t, &fakeFetcher{body: []byte(validNZB)}, driverOf(driver))
	if _, err := svc.Grab(t.Context(), fx.actor, fx.request()); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Grab(t.Context(), fx.actor, fx.request()); err != nil {
		t.Fatal(err)
	}
	if driver.addCount() != 1 {
		t.Fatalf("replay sent a second add: %d", driver.addCount())
	}
	for _, slotID := range fx.slots {
		var facts []decision.OriginalFacts
		if err := fx.db.Read(t.Context(), func(tx *sql.Tx) error {
			var err error
			facts, err = decision.ReadSlotOriginals(t.Context(), tx, slotID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if len(facts) != 1 {
			t.Fatalf("slot %d originals = %+v, want exactly one", slotID, facts)
		}
		one := facts[0]
		if one.ReleaseRef != fx.release.Key || one.OriginalTitle != fx.release.Title ||
			one.AcquisitionID != decision.AcquisitionIDFor(slotID, fx.release.Key) || one.EvidenceDigest == "" {
			t.Fatalf("slot %d original = %+v", slotID, one)
		}
	}
}
