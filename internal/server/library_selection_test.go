package server

import (
	"path/filepath"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// TestLibrarySelectionServer proves the mounted Server delegates the resolved
// selection surface: refusing before Attach, then preview, execute and the
// stored receipt continuation through the same owner.
func TestLibrarySelectionServer(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	lib := library.New(db)
	libID, err := lib.AddLibrary(ctx, library.LibrarySpec{
		Name:     "Movies",
		Defaults: library.LibraryDefaults{Monitored: false, NamingLanguage: "en", SearchLanguage: "en", Profile: "any"},
		Template: []library.TemplateSlot{{Key: "hd", Primary: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := lib.AddMembership(ctx, library.MembershipRequest{LibraryID: libID, MetadataID: "tmdb:sel-1", Kind: "movie", Name: "Film"})
	if err != nil {
		t.Fatal(err)
	}

	srv, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	ref := library.SelectionMemberRef{TitleID: library.TitleID(res.TitleID), SlotID: res.SlotIDs[0]}
	tru := true
	if _, err := srv.PreviewSelection(ctx, library.SelectionRequest{
		RequestID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Operation: library.SelectionMonitor, Monitored: &tru,
		Explicit: []library.SelectionMemberRef{ref},
	}); err == nil {
		t.Fatal("unattached PreviewSelection succeeded, want recovering refusal")
	}
	srv.Attach(Backend{DB: db, Library: lib, SchemaVersion: 4, Version: "test"})

	preview, err := srv.PreviewSelection(ctx, library.SelectionRequest{
		RequestID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Operation: library.SelectionMonitor, Monitored: &tru,
		Explicit: []library.SelectionMemberRef{ref},
	})
	if err != nil {
		t.Fatalf("PreviewSelection: %v", err)
	}
	if preview.ResolvedCount != 1 || len(preview.Items) != 1 || preview.Items[0].SlotID != ref.SlotID {
		t.Fatalf("preview = %+v", preview)
	}
	receipt, err := srv.ExecuteSelection(ctx, library.SelectionExecute{
		SelectionID: preview.SelectionID, ExpectedRevision: preview.Revision,
		RequestID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", PayloadDigest: preview.PayloadDigest,
		Operation: library.SelectionMonitor, Monitored: &tru,
	})
	if err != nil {
		t.Fatalf("ExecuteSelection: %v", err)
	}
	if receipt.State != "complete" || receipt.AppliedCount != 1 || receipt.ReviewedCount != 1 {
		t.Fatalf("receipt = %+v", receipt)
	}
	page, err := srv.SelectionReceiptPage(ctx, library.SelectionReceiptPageRequest{SelectionID: preview.SelectionID})
	if err != nil {
		t.Fatalf("SelectionReceiptPage: %v", err)
	}
	if len(page.Items) != 1 || page.Items[0].Outcome != "success" {
		t.Fatalf("receipt page = %+v", page.Items)
	}
	sum, err := srv.ReadVersion(ctx, ref.SlotID)
	if err != nil || !sum.Policy.Monitored {
		t.Fatalf("stored item after execute = %+v %v", sum.Policy, err)
	}
}
