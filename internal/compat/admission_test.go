package compat_test

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/compat"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

func admissibleRequest() compat.AdmissionRequest {
	return compat.AdmissionRequest{
		ScopeKey:                   "import:scope-1",
		Effectful:                  true,
		PreviewRevision:            7,
		CurrentRevision:            7,
		PreviewRestoreEpoch:        3,
		CurrentRestoreEpoch:        3,
		PreviewRightsHash:          "rights-a",
		CurrentRightsHash:          "rights-a",
		PreviewOwnershipHash:       "own-a",
		CurrentOwnershipHash:       "own-a",
		Allocates:                  true,
		Spaces:                     []compat.SpaceObservation{{Scope: "root", FreeBytes: new(int64(100)), RequiredBytes: 10}},
		ExternalProgressContinuing: true,
	}
}

func TestCompatAC020PausedStaleAdmission(t *testing.T) {
	v, err := compat.EvaluateAdmission(admissibleRequest())
	if err != nil || !v.Admitted || !v.PreserveExternalProgress {
		t.Fatalf("current effect = %+v %v, want admitted with external progress preserved", v, err)
	}

	stale := []struct {
		name   string
		mutate func(*compat.AdmissionRequest)
	}{
		{"revision", func(r *compat.AdmissionRequest) { r.CurrentRevision++ }},
		{"epoch", func(r *compat.AdmissionRequest) { r.CurrentRestoreEpoch++ }},
		{"rights", func(r *compat.AdmissionRequest) { r.CurrentRightsHash = "rights-b" }},
		{"ownership", func(r *compat.AdmissionRequest) { r.CurrentOwnershipHash = "own-b" }},
	}
	for _, tc := range stale {
		req := admissibleRequest()
		tc.mutate(&req)
		v, err := compat.EvaluateAdmission(req)
		if !errors.Is(err, compat.ErrAdmissionStale) || v.Admitted || !v.Conflict {
			t.Fatalf("%s stale = %+v %v, want conflict fence", tc.name, v, err)
		}
		if !v.PreserveExternalProgress {
			t.Fatalf("%s stale stopped external progress: %+v", tc.name, v)
		}
	}

	req := admissibleRequest()
	req.Paused = true
	v, err = compat.EvaluateAdmission(req)
	if !errors.Is(err, compat.ErrAdmissionPaused) || v.Admitted || !v.Wait {
		t.Fatalf("paused = %+v %v, want wait fence", v, err)
	}

	for _, scope := range []string{"root", "staging", "bin", "database"} {
		req := admissibleRequest()
		req.Spaces = []compat.SpaceObservation{{Scope: scope, FreeBytes: new(int64(1)), RequiredBytes: 10}}
		v, err = compat.EvaluateAdmission(req)
		if !errors.Is(err, compat.ErrAdmissionSpace) || v.Admitted || !v.Wait {
			t.Fatalf("%s near-full = %+v %v, want wait fence", scope, v, err)
		}
	}
	req = admissibleRequest()
	req.Spaces = []compat.SpaceObservation{{Scope: "root", RequiredBytes: 10}} // unknown capacity
	if v, err = compat.EvaluateAdmission(req); !errors.Is(err, compat.ErrAdmissionSpace) || v.Admitted {
		t.Fatalf("unknown capacity = %+v %v, want fence (unknown is never sufficient)", v, err)
	}
	// A read-only inspection is not a new effect: pause/space do not fence it.
	req = admissibleRequest()
	req.Effectful, req.Paused = false, true
	req.Spaces = []compat.SpaceObservation{{Scope: "root", FreeBytes: new(int64(0)), RequiredBytes: 10}}
	if v, err = compat.EvaluateAdmission(req); err != nil || !v.Admitted {
		t.Fatalf("non-effectful = %+v %v, want admitted", v, err)
	}
	// Malformed observations refuse as invalid, never as admitted.
	for name, mutate := range map[string]func(*compat.AdmissionRequest){
		"empty scope":     func(r *compat.AdmissionRequest) { r.ScopeKey = "" },
		"negative rev":    func(r *compat.AdmissionRequest) { r.CurrentRevision = -1 },
		"unknown space":   func(r *compat.AdmissionRequest) { r.Spaces[0].Scope = "cache" },
		"duplicate space": func(r *compat.AdmissionRequest) { r.Spaces = append(r.Spaces, r.Spaces[0]) },
		"empty rights":    func(r *compat.AdmissionRequest) { r.CurrentRightsHash = "" },
	} {
		req := admissibleRequest()
		mutate(&req)
		if v, err := compat.EvaluateAdmission(req); !errors.Is(err, compat.ErrAdmissionInvalid) || v.Admitted {
			t.Fatalf("%s invalid = %+v %v, want invalid fence", name, v, err)
		}
	}
}

func TestCompatAC021RestoreReplay(t *testing.T) {
	intent := compat.RestoredIntent{
		ScopeKey: "import:scope-1", OperationKey: "op-1", PayloadHash: "hash-a",
		State: "accepted",
	}
	good := compat.RestoredObservation{
		ScopeKey: "import:scope-1", OperationKey: "op-1", PayloadHash: "hash-a",
		Outcome: "completed", Provenance: true, RootAvailable: true,
		ClientPresent: true, PayloadAccessible: true,
	}
	out := compat.ReconcileRestoredWorld([]compat.RestoredIntent{intent}, []compat.RestoredObservation{good})
	if len(out) != 1 || out[0].Disposition != "reconciled" || out[0].Replay || out[0].Dispose ||
		!out[0].PreserveEvidence || !out[0].PreserveIntent {
		t.Fatalf("exact provenance = %+v, want reconciled, preserved, no replay/dispose", out)
	}

	cases := []struct {
		name string
		obs  compat.RestoredObservation
		want string
	}{
		{"missing provenance", compat.RestoredObservation{ScopeKey: intent.ScopeKey, OperationKey: intent.OperationKey, PayloadHash: "hash-a", Outcome: "completed", RootAvailable: true, ClientPresent: true, PayloadAccessible: true}, "unknown"},
		{"client missing + payload inaccessible", compat.RestoredObservation{ScopeKey: intent.ScopeKey, OperationKey: intent.OperationKey, PayloadHash: "hash-a", Outcome: "missing", Provenance: true, RootAvailable: true}, "unknown"},
		{"root loss", compat.RestoredObservation{ScopeKey: intent.ScopeKey, OperationKey: intent.OperationKey, PayloadHash: "hash-a", Outcome: "present", Provenance: true, PayloadAccessible: true, ClientPresent: true}, "unknown"},
		{"collision", compat.RestoredObservation{ScopeKey: intent.ScopeKey, OperationKey: intent.OperationKey, PayloadHash: "hash-a", Outcome: "present", Provenance: true, RootAvailable: true, ClientPresent: true, PayloadAccessible: true, Collision: true}, "review"},
		{"changed payload", compat.RestoredObservation{ScopeKey: intent.ScopeKey, OperationKey: intent.OperationKey, PayloadHash: "hash-b", Outcome: "completed", Provenance: true, RootAvailable: true, ClientPresent: true, PayloadAccessible: true}, "review"},
	}
	for _, tc := range cases {
		out := compat.ReconcileRestoredWorld([]compat.RestoredIntent{intent}, []compat.RestoredObservation{tc.obs})
		if len(out) != 1 || out[0].Disposition != tc.want || out[0].Replay || out[0].Dispose ||
			!out[0].PreserveEvidence || !out[0].PreserveIntent || out[0].ReasonCode == "" {
			t.Fatalf("%s = %+v, want %s preserved with reason, no blind replay/disposal", tc.name, out, tc.want)
		}
	}

	// Intent with no observation stays explicitly unknown; an orphan
	// observation is preserved evidence, never disposed of.
	out = compat.ReconcileRestoredWorld([]compat.RestoredIntent{intent}, nil)
	if len(out) != 1 || out[0].Disposition != "unknown" || out[0].Replay || out[0].Dispose || !out[0].PreserveIntent {
		t.Fatalf("unobserved intent = %+v, want unknown preserved", out)
	}
	orphan := good
	orphan.OperationKey = "op-other"
	out = compat.ReconcileRestoredWorld(nil, []compat.RestoredObservation{orphan})
	if len(out) != 1 || out[0].Disposition != "evidence-only" || out[0].Dispose || !out[0].PreserveEvidence {
		t.Fatalf("orphan observation = %+v, want evidence-only preserved", out)
	}
}

func TestCompatAC022AvailableIngressTruth(t *testing.T) {
	snap, err := compat.ProjectCause(compat.IngressObservation{
		ScopeKey: "work:scope-1", UserID: 9, CorrelationID: "corr-1",
		AvailableScope: true, CauseCode: "compat_import_failed",
		Replacement: true, CompletedSubset: true, SeedingOrCleanup: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if snap.ScopeKey != "work:scope-1" || snap.UserID != 9 || snap.CorrelationID != "corr-1" || !snap.AvailableScope {
		t.Fatalf("available ingress not preserved: %+v", snap)
	}
	if snap.SymptomResolved || snap.ImportWait || snap.UnbuiltCertified {
		t.Fatalf("cause truth inverted: %+v, want replacement!=resolution, acts!=wait, M12/M13 uncertified", snap)
	}
	if !snap.ReplacementRecorded || !snap.CompletedSubsetInspected || snap.CauseCode != "compat_import_failed" {
		t.Fatalf("cause/subset not recorded: %+v", snap)
	}

	if _, err := compat.ProjectCause(compat.IngressObservation{
		ScopeKey: "work:scope-1", UserID: 9, CorrelationID: "corr-1", CauseCode: "x",
	}); !errors.Is(err, compat.ErrIngressUnavailable) {
		t.Fatalf("unavailable scope err = %v, want ErrIngressUnavailable", err)
	}
	if _, err := compat.ProjectCause(compat.IngressObservation{
		ScopeKey: "work:scope-1", UserID: 9, AvailableScope: true, CauseCode: "x",
	}); !errors.Is(err, compat.ErrIngressInvalid) {
		t.Fatalf("missing correlation err = %v, want ErrIngressInvalid", err)
	}
}

func TestCompatAdmissionWireRefusalAfterAuthAndFence(t *testing.T) {
	w := newIndexerWorld(t)
	svc, err := compat.NewService()
	if err != nil {
		t.Fatal(err)
	}
	_, raw := issue(t, w.db, "owner", "admin")
	a, err := verify(t, w.db, raw)
	if err != nil {
		t.Fatal(err)
	}
	records := svc.Resolve("GET", "/api/v3/system/status")
	call := func(req compat.AdmissionRequest) error {
		var refusal error
		if err := w.run(t.Context(), func(q *storedb.Queries) error {
			refusal = svc.AdmissionWireRefusal(t.Context(), q, a, records, req)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return refusal
	}
	if err := call(admissibleRequest()); !errors.Is(err, compat.ErrWireBlocked) {
		t.Fatalf("admitted fence refusal = %v, want wire-blocked (HZN-001)", err)
	}
	stale := admissibleRequest()
	stale.CurrentRevision++
	if err := call(stale); !errors.Is(err, compat.ErrAdmissionStale) {
		t.Fatalf("stale fence refusal = %v, want stale fence before wire", err)
	}
	if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE compat_key SET revoked_at = 1 WHERE key_sha256 = (SELECT key_sha256 FROM compat_key ORDER BY id DESC LIMIT 1)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := call(admissibleRequest()); !errors.Is(err, compat.ErrCompatKeyInvalid) {
		t.Fatalf("revoked refusal = %v, want invalid key before fence/wire", err)
	}
}
