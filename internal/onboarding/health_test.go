package onboarding

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// TestM14Health proves the reachable step-7 chain: the original
// correction ledger's latest-per-key observations page through the
// real reader with their operation/cause/remedy refs intact (never
// completion booleans), a late stale page cannot clear a newer
// fault or its sibling, and the supported remedy request copies
// the exact namespace/id/revisions from the observation while
// config-only, current and unsupported rows refuse to invent one.
func TestM14Health(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	charge := func(r library.EverydayCorrectionRequest, now int64) {
		t.Helper()
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			_, err := library.CorrectEveryday(ctx, tx, r, now)
			return err
		}); err != nil {
			t.Fatalf("charge %+v: %v", r, err)
		}
	}
	base := library.EverydayCorrectionRequest{
		RequestID: "0123456789abcdef0123456789abcdef", RemedyID: "recheck_root",
		OperationNamespace: "fileplace.file_operation", OperationID: 42,
		ExpectedEvidenceRevision: 7, ExpectedEnvironmentRevision: 10,
	}
	charge(base, 1000)
	sib := base
	sib.OperationID = 43
	charge(sib, 1001)
	newer := base
	newer.ExpectedEvidenceRevision = 8
	charge(newer, 1002)

	var page library.EverydayHealthObservationPage
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		var err2 error
		page, err2 = library.ReadEverydayHealthObservations(ctx, tx, library.EverydayHealthObservationQuery{Limit: 500})
		return err2
	}); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 3 {
		t.Fatalf("page = %+v, want 3 latest keys", page.Items)
	}
	byResource := map[string]library.EverydayHealthObservation{}
	for _, o := range page.Items {
		if o.Operation == nil || o.Cause == nil {
			t.Fatalf("observation lost its refs: %+v", o)
		}
		byResource[o.ResourceID] = o
	}
	fault := byResource["fileplace.file_operation:42"]
	if fault.EvidenceRevision != 8 || fault.State == "current" {
		t.Fatalf("newer fault = %+v, want evidence 8 still faulted", fault)
	}
	sibling := byResource["fileplace.file_operation:43"]
	if sibling.Cause == nil || sibling.Cause.AffectedCount != 2 {
		t.Fatalf("sibling = %+v, want shared evidence-7 cause", sibling)
	}

	// A late page carrying the older evidence-7 row as current must
	// not clear the newer fault, and must not drop the sibling.
	stale := fault
	stale.EvidenceRevision = 7
	stale.State = "current"
	merged := MergeHealth(page.Items, []library.EverydayHealthObservation{stale})
	if len(merged) != 3 {
		t.Fatalf("merged = %+v, want sibling preserved", merged)
	}
	for _, o := range merged {
		if o.ResourceID == fault.ResourceID && o.EvidenceRevision == 8 && o.State == "current" {
			t.Fatalf("stale page cleared newer fault: %+v", o)
		}
	}
	// An equal-revision current row does replace its own key only.
	resolved := fault
	resolved.State = "current"
	merged = MergeHealth(merged, []library.EverydayHealthObservation{resolved})
	for _, o := range merged {
		if o.ResourceID == fault.ResourceID && o.State != "current" {
			t.Fatalf("equal revision did not resolve own key: %+v", o)
		}
		if o.ResourceID == sibling.ResourceID && o.State == "current" {
			t.Fatalf("resolving one key cleared sibling: %+v", o)
		}
	}

	// Supported remedy copies the exact refs; no other row invents one.
	req, ok := CorrectionRequestFor(fault, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	if !ok || req.OperationNamespace != "fileplace.file_operation" || req.OperationID != 42 ||
		req.ExpectedEvidenceRevision != 8 || req.ExpectedEnvironmentRevision != fault.ResourceRevision ||
		req.RemedyID != "recheck_root" {
		t.Fatalf("correction request = %+v ok=%v", req, ok)
	}
	if _, ok := CorrectionRequestFor(resolved, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"); ok {
		t.Fatal("current row must not offer a remedy")
	}
	configOnly := library.EverydayHealthObservation{CheckID: "naming", Producer: "config", ResourceID: "config:naming"}
	if _, ok := CorrectionRequestFor(configOnly, "cccccccccccccccccccccccccccccccc"); ok {
		t.Fatal("config-only row must not invent operation0")
	}
	unsupported := fault
	unsupported.Remedies = []library.EverydayAttentionRemedy{{Kind: "review_identity", State: "unsupported"}}
	if _, ok := CorrectionRequestFor(unsupported, "dddddddddddddddddddddddddddddddd"); ok {
		t.Fatal("unsupported remedy must stay unsupported")
	}
}
