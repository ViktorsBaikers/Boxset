package library

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

func TestEverydayAttentionGroupsExactCause(t *testing.T) {
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "store.db"), store.Options{})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer func() { _ = db.Close() }()
	ctx := t.Context()

	correct := func(r EverydayCorrectionRequest, now int64) EverydayCorrectionResult {
		var out EverydayCorrectionResult
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			var err2 error
			out, err2 = CorrectEveryday(ctx, tx, r, now)
			return err2
		}); err != nil {
			t.Fatalf("correct %+v: %v", r, err)
		}
		return out
	}
	base := EverydayCorrectionRequest{
		RequestID: "0123456789abcdef0123456789abcdef", RemedyID: "recheck_root",
		OperationNamespace: "fileplace.file_operation", OperationID: 42,
		ExpectedEvidenceRevision: 7, ExpectedEnvironmentRevision: 10,
	}
	correct(base, 1000)
	sib := base
	sib.OperationID = 43
	correct(sib, 1001)
	other := base
	other.ExpectedEvidenceRevision = 8
	correct(other, 1002)

	chargeMatching := func() {
		err := db.Write(ctx, func(tx *sql.Tx) error {
			req := EverydayCorrectionRequest{
				RequestID: "fedcba9876543210fedcba9876543210", RemedyID: "retry_matching",
				OperationNamespace: "grab.grabbing", OperationID: 9,
				ExpectedEvidenceRevision: 7, ExpectedEnvironmentRevision: 10,
			}
			_, err := CorrectEverydayMatching(ctx, tx, req, 1003)
			return err
		})
		if err != nil {
			t.Fatalf("matching charge: %v", err)
		}
	}
	chargeMatching()

	var page EverydayHealthObservationPage
	read := func(q EverydayHealthObservationQuery) EverydayHealthObservationPage {
		var out EverydayHealthObservationPage
		if err := db.Read(ctx, func(tx *sql.Tx) error {
			var err2 error
			out, err2 = ReadEverydayHealthObservations(ctx, tx, q)
			return err2
		}); err != nil {
			t.Fatalf("observations %+v: %v", q, err)
		}
		return out
	}
	page = read(EverydayHealthObservationQuery{Limit: 500})
	if len(page.Items) != 4 {
		t.Fatalf("observations = %+v, want 4 latest keys", page.Items)
	}
	var rootCause *EverydayCause
	for _, item := range page.Items {
		if item.Cause == nil || item.Operation == nil {
			t.Fatalf("ledger observation missing cause/operation: %+v", item)
		}
		if item.SettingsTarget != nil || item.SettingsRevision != nil || item.ValidUntil != nil {
			t.Fatalf("invented settings/freshness fields: %+v", item)
		}
		if item.Producer != item.Operation.OperationNamespace || item.CheckID != item.ReasonCode {
			t.Fatalf("unattributable observation: %+v", item)
		}
		if item.Operation.OperationID == 42 && item.EvidenceRevision == 7 {
			rootCause = item.Cause
			if item.State != "pending" || item.Severity == nil || *item.Severity != "warning" {
				t.Fatalf("reserved observation = %+v", item)
			}
			if len(item.Remedies) != 1 || item.Remedies[0].Kind != "recheck_root" || item.Remedies[0].State != "supported" {
				t.Fatalf("root remedy = %+v", item.Remedies)
			}
		}
		if item.CheckID == "identity" && (len(item.Remedies) != 1 || item.Remedies[0].Kind != "retry_matching") {
			t.Fatalf("matching remedy distinct = %+v", item)
		}
	}
	if rootCause == nil || rootCause.AffectedCount != 2 || rootCause.Verification != "verified" ||
		rootCause.Producer != "root" || rootCause.ResourceID != "fileplace.file_operation" {
		t.Fatalf("shared root cause = %+v, want affected 2", rootCause)
	}

	// Same-resource manager filters precede paging; exact keys page.
	filtered := read(EverydayHealthObservationQuery{Limit: 500, CheckID: "identity"})
	if len(filtered.Items) != 1 || filtered.Items[0].Operation.OperationNamespace != "grab.grabbing" {
		t.Fatalf("check filter = %+v", filtered.Items)
	}
	first := read(EverydayHealthObservationQuery{Limit: 2})
	if len(first.Items) != 2 || first.NextCursor == "" {
		t.Fatalf("first page = %+v", first)
	}
	second := read(EverydayHealthObservationQuery{Limit: 2, Cursor: first.NextCursor})
	if len(second.Items) != 2 || second.NextCursor != "" {
		t.Fatalf("second page = %+v", second)
	}
	seen := map[string]bool{}
	for _, item := range append(first.Items, second.Items...) {
		key := item.ResourceID + "/" + item.CheckID + "/" + string(rune('0'+item.EvidenceRevision))
		if seen[key] {
			t.Fatalf("duplicate across pages: %s", key)
		}
		seen[key] = true
	}

	// Causes group by exact evidence: revision 7 root cause has both
	// operations; revision 8 is a separate cause, never cleared by 7.
	var causes EverydayCausePage
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		var err2 error
		causes, err2 = ReadEverydayCauses(ctx, tx, EverydayCauseQuery{Limit: 500})
		return err2
	}); err != nil {
		t.Fatalf("causes: %v", err)
	}
	if len(causes.Items) != 3 {
		t.Fatalf("causes = %+v, want 3 exact groups", causes.Items)
	}
	var work EverydayCauseWorkPage
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		var err2 error
		work, err2 = ReadEverydayCauseWork(ctx, tx, EverydayCauseWorkQuery{CauseID: rootCause.ID, Limit: 500})
		return err2
	}); err != nil {
		t.Fatalf("cause work: %v", err)
	}
	if work.Cause.AffectedCount != 2 || len(work.Items) != 2 {
		t.Fatalf("cause work = %+v", work)
	}
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		_, err2 := ReadEverydayCauseWork(ctx, tx, EverydayCauseWorkQuery{CauseID: "root:fileplace.file_operation:99", Limit: 10})
		return err2
	}); !errors.Is(err, ErrEverydayCorrectionNotFound) {
		t.Fatalf("unknown cause err = %v, want not found", err)
	}

	// A supported correction for one operation under its exact
	// revisions leaves the sibling observation byte-identical.
	before := read(EverydayHealthObservationQuery{Limit: 500, ResourceID: "fileplace.file_operation:43"})
	again := base
	again.RequestID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	correct(again, 2000) // deduped charged row: no new effect
	after := read(EverydayHealthObservationQuery{Limit: 500, ResourceID: "fileplace.file_operation:43"})
	if len(before.Items) != 1 || len(after.Items) != 1 ||
		before.Items[0].State != after.Items[0].State ||
		before.Items[0].Attempts != after.Items[0].Attempts {
		t.Fatalf("sibling changed by affected correction: %+v -> %+v", before.Items, after.Items)
	}

	if err := db.Read(ctx, func(tx *sql.Tx) error {
		_, err2 := ReadEverydayHealthObservations(ctx, tx, EverydayHealthObservationQuery{Limit: 0})
		return err2
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("unbounded err = %v, want ErrInvalidInput", err)
	}
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		_, err2 := ReadEverydayHealthObservations(ctx, tx, EverydayHealthObservationQuery{Limit: 10, Cursor: "bogus"})
		return err2
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad cursor err = %v, want ErrInvalidInput", err)
	}
}
