package library

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// TestLibraryAction proves the browse/bulk path shares the one explicit
// policy writer: a batch containing an ordinary unmonitor or a stale
// revision refuses as a whole before any slot changes, while a valid batch
// advances each addressed slot exactly once.
func TestLibraryAction(t *testing.T) {
	ctx := t.Context()
	w := newS2World(t)
	movies, _, err := w.lib.CreateLibrary(ctx, LibraryCreate{RequestID: versionReq(50), Settings: m05Settings("SelMovies")})
	if err != nil {
		t.Fatal(err)
	}
	m1, err := w.lib.AddMembership(ctx, MembershipRequest{LibraryID: movies.ID, MetadataID: "tmdb:603", Kind: "movie", Name: "The Matrix"})
	if err != nil {
		t.Fatal(err)
	}
	s1, s2 := m1.SlotIDs[0], m1.SlotIDs[1]
	orig1, err := w.lib.ReadVersion(ctx, s1)
	if err != nil {
		t.Fatal(err)
	}
	orig2, err := w.lib.ReadVersion(ctx, s2)
	if err != nil {
		t.Fatal(err)
	}

	// A batch with one unmonitor refuses whole: slot1 must not change.
	_, err = w.lib.PatchVersions(ctx, []VersionPatchItem{
		{SlotID: s1, Patch: VersionPatch{RequestID: versionReq(51), ExpectedRevision: 1, Label: new("bulk one")}},
		{SlotID: s2, Patch: VersionPatch{RequestID: versionReq(52), ExpectedRevision: 1, Monitored: new(false)}},
	})
	if !errors.Is(err, ErrRetirementRequired) {
		t.Fatalf("bulk unmonitor err = %v, want ErrRetirementRequired", err)
	}
	got1, _ := w.lib.ReadVersion(ctx, s1)
	got2, _ := w.lib.ReadVersion(ctx, s2)
	if got1.Policy.Revision != 1 || got1.Policy.Label != orig1.Policy.Label || got2.Policy.Revision != 1 {
		t.Fatalf("refused batch mutated: s1 %+v s2 %+v", got1.Policy, got2.Policy)
	}

	// A batch with one stale revision refuses whole.
	_, err = w.lib.PatchVersions(ctx, []VersionPatchItem{
		{SlotID: s1, Patch: VersionPatch{RequestID: versionReq(53), ExpectedRevision: 1, Label: new("bulk one")}},
		{SlotID: s2, Patch: VersionPatch{RequestID: versionReq(54), ExpectedRevision: 9, Label: new("bulk two")}},
	})
	if !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("bulk stale err = %v, want ErrRevisionConflict", err)
	}
	got1, _ = w.lib.ReadVersion(ctx, s1)
	if got1.Policy.Revision != 1 {
		t.Fatalf("stale batch mutated slot1: %+v", got1.Policy)
	}

	// A valid batch applies each item once at its next revision.
	out, err := w.lib.PatchVersions(ctx, []VersionPatchItem{
		{SlotID: s1, Patch: VersionPatch{RequestID: versionReq(55), ExpectedRevision: 1, Label: new("bulk one")}},
		{SlotID: s2, Patch: VersionPatch{RequestID: versionReq(56), ExpectedRevision: 1, Label: new("bulk two")}},
	})
	if err != nil {
		t.Fatalf("valid batch: %v", err)
	}
	if len(out) != 2 || out[0].Policy.Revision != 2 || out[1].Policy.Revision != 2 ||
		out[0].Policy.Label != "bulk one" || out[1].Policy.Label != "bulk two" {
		t.Fatalf("batch out = %+v", out)
	}
	// Keys and identity are untouched by bulk edits.
	if out[0].Policy.Key != orig1.Policy.Key || out[1].Policy.Key != orig2.Policy.Key ||
		out[0].Policy.TitleID != orig1.Policy.TitleID {
		t.Fatalf("batch identity drift: %+v / %+v", out[0].Policy, out[1].Policy)
	}
}

func selectionWorld(t *testing.T, n int) (*s2World, []SelectionMemberRef) {
	t.Helper()
	ctx := t.Context()
	w := newS2World(t)
	settings := m05Settings("BrowseSelMovies")
	settings.Defaults.Monitored = false
	movies, _, err := w.lib.CreateLibrary(ctx, LibraryCreate{RequestID: versionReq(70), Settings: settings})
	if err != nil {
		t.Fatal(err)
	}
	var refs []SelectionMemberRef
	for i := range n {
		m, err := w.lib.AddMembership(ctx, MembershipRequest{LibraryID: movies.ID, MetadataID: fmt.Sprintf("tmdb:%d", 9000+i), Kind: "movie", Name: fmt.Sprintf("Sel %03d", i)})
		if err != nil {
			t.Fatal(err)
		}
		for _, slotID := range m.SlotIDs {
			refs = append(refs, SelectionMemberRef{TitleID: TitleID(m.TitleID), SlotID: slotID})
		}
	}
	return w, refs
}

func TestLibrarySelection(t *testing.T) {
	ctx := t.Context()
	w, refs := selectionWorld(t, 3)
	one := SelectionMemberRef{TitleID: refs[0].TitleID, SlotID: refs[0].SlotID}
	two := SelectionMemberRef{TitleID: refs[2].TitleID, SlotID: refs[2].SlotID}
	tru := true
	preview, err := w.lib.PreviewSelection(ctx, SelectionRequest{
		RequestID: versionReq(80), Operation: SelectionMonitor, Monitored: &tru,
		Explicit: []SelectionMemberRef{one, two, one},
	})
	if err != nil {
		t.Fatalf("preview explicit: %v", err)
	}
	if preview.ResolvedCount != 2 || len(preview.Items) != 2 || preview.Items[0].SlotID != one.SlotID || preview.Items[1].SlotID != two.SlotID {
		t.Fatalf("preview = %+v", preview)
	}
	if preview.NextPreviewCursor != nil || preview.PayloadDigest == "" || preview.ExpiresAt == "" {
		t.Fatalf("preview terminal/digest/expiry = %+v", preview)
	}
	// Wrong digest refuses before any effect.
	exec := SelectionExecute{
		SelectionID: preview.SelectionID, ExpectedRevision: preview.Revision,
		RequestID: versionReq(81), PayloadDigest: strings.Repeat("0", 64),
		Operation: SelectionMonitor, Monitored: &tru,
	}
	if _, err := w.lib.ExecuteSelection(ctx, exec); !errors.Is(err, ErrRequestConflict) {
		t.Fatalf("wrong digest err = %v, want ErrRequestConflict", err)
	}
	exec.PayloadDigest = preview.PayloadDigest
	receipt, err := w.lib.ExecuteSelection(ctx, exec)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if receipt.State != "complete" || receipt.ReviewedCount != 2 || receipt.AppliedCount != 2 || len(receipt.Items) != 2 || receipt.Items[0].Outcome != "success" {
		t.Fatalf("receipt = %+v", receipt)
	}
	// Replay of the same execute applies nothing twice.
	again, err := w.lib.ExecuteSelection(ctx, exec)
	if err != nil || again.State != "complete" {
		t.Fatalf("replay execute = %+v %v", again, err)
	}
	sum, _ := w.lib.ReadVersion(ctx, one.SlotID)
	if sum.Policy.Revision != 2 {
		t.Fatalf("slot after replay revision = %d, want 2", sum.Policy.Revision)
	}
	// Unknown selection is the declared not-found.
	exec.SelectionID = 987654
	if _, err := w.lib.ExecuteSelection(ctx, exec); !errors.Is(err, ErrSelectionNotFound) {
		t.Fatalf("unknown selection err = %v, want ErrSelectionNotFound", err)
	}
}

func TestLibrarySelectionContinuation(t *testing.T) {
	ctx := t.Context()
	w, _ := selectionWorld(t, 51)
	preview, err := w.lib.PreviewSelection(ctx, SelectionRequest{
		RequestID: versionReq(82), Operation: SelectionRefresh,
		Query: &BrowseQuery{Language: "en", Kind: "movie", Limit: 500},
	})
	if err != nil {
		t.Fatalf("preview filter 51: %v", err)
	}
	if preview.ResolvedCount != 51 || len(preview.Items) != 50 || preview.NextPreviewCursor == nil {
		t.Fatalf("page1 = count %d items %d", preview.ResolvedCount, len(preview.Items))
	}
	page2, err := w.lib.SelectionPreviewPage(ctx, SelectionPreviewPageRequest{
		SelectionID: preview.SelectionID, ExpectedRevision: preview.Revision, Cursor: *preview.NextPreviewCursor,
	})
	if err != nil {
		t.Fatalf("preview page2: %v", err)
	}
	if len(page2.Items) != 1 || page2.Items[0].Ordinal != 50 || page2.NextPreviewCursor != nil {
		t.Fatalf("page2 = %+v", page2.Items)
	}
	// Cross-selection cursor and tampered cursor are invalid.
	other, err := w.lib.PreviewSelection(ctx, SelectionRequest{
		RequestID: versionReq(83), Operation: SelectionRefresh,
		Query: &BrowseQuery{Language: "en", Kind: "movie", Limit: 500},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.lib.SelectionPreviewPage(ctx, SelectionPreviewPageRequest{
		SelectionID: other.SelectionID, ExpectedRevision: other.Revision, Cursor: *preview.NextPreviewCursor,
	}); !errors.Is(err, ErrCursorInvalid) {
		t.Fatalf("cross-selection err = %v, want ErrCursorInvalid", err)
	}
	if _, err := w.lib.SelectionPreviewPage(ctx, SelectionPreviewPageRequest{
		SelectionID: preview.SelectionID, ExpectedRevision: preview.Revision, Cursor: "tampered",
	}); !errors.Is(err, ErrCursorInvalid) {
		t.Fatalf("tampered err = %v, want ErrCursorInvalid", err)
	}
	// Refresh has no wired adapter here: execute refuses without effect.
	tru := true
	_ = tru
	if _, err := w.lib.ExecuteSelection(ctx, SelectionExecute{
		SelectionID: preview.SelectionID, ExpectedRevision: preview.Revision,
		RequestID: versionReq(84), PayloadDigest: preview.PayloadDigest, Operation: SelectionRefresh,
	}); !errors.Is(err, ErrActionUnavailable) {
		t.Fatalf("refresh execute err = %v, want ErrActionUnavailable", err)
	}
}

func TestLibrarySelectionFrozenMembership(t *testing.T) {
	ctx := t.Context()
	w, refs := selectionWorld(t, 3)
	query := &BrowseQuery{Language: "en", Kind: "movie", Limit: 500, Filter: `{"predicates":[{"property":"monitored","operator":"is","value":false}]}`}
	tru := true
	preview, err := w.lib.PreviewSelection(ctx, SelectionRequest{
		RequestID: versionReq(85), Operation: SelectionMonitor, Monitored: &tru, Query: query,
	})
	if err != nil {
		t.Fatalf("preview filter: %v", err)
	}
	if preview.ResolvedCount == 0 {
		t.Fatal("filter preview resolved nothing")
	}
	// Own-filter drift: monitor every previewed slot through the direct
	// writer; the stored membership must not re-evaluate the filter.
	for _, item := range preview.Items {
		sum, _ := w.lib.ReadVersion(ctx, item.SlotID)
		if _, _, err := w.lib.PatchVersion(ctx, item.SlotID, VersionPatch{
			RequestID: versionReq(90 + int(item.Ordinal)), ExpectedRevision: sum.Policy.Revision, Monitored: new(true),
		}); err != nil {
			t.Fatal(err)
		}
	}
	again, err := w.lib.SelectionPreviewPage(ctx, SelectionPreviewPageRequest{
		SelectionID: preview.SelectionID, ExpectedRevision: preview.Revision, Cursor: encodeSelectionCursor(selectionCursor{
			V: 1, SelectionID: preview.SelectionID, Revision: preview.Revision, Phase: "preview", Ordinal: -1,
			Operation: preview.Operation, Digest: preview.PayloadDigest, ExpiresAt: preview.ExpiresAt,
		}),
	})
	if err != nil {
		t.Fatalf("frozen preview page: %v", err)
	}
	if again.ResolvedCount != preview.ResolvedCount || len(again.Items) != len(preview.Items) {
		t.Fatalf("membership drifted: %d/%d want %d/%d", again.ResolvedCount, len(again.Items), preview.ResolvedCount, len(preview.Items))
	}
	_ = refs
}

func TestLibrarySelectionRange(t *testing.T) {
	ctx := t.Context()
	w, _ := selectionWorld(t, 5)
	first, err := w.lib.Browse(ctx, BrowseQuery{Language: "en", Kind: "movie", Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if first.Next == nil || len(first.Items) != 2 {
		t.Fatalf("first page = %d items next=%v", len(first.Items), first.Next != nil)
	}
	last := first.Next.Token()
	tru := true
	preview, err := w.lib.PreviewSelection(ctx, SelectionRequest{
		RequestID: versionReq(95), Operation: SelectionMonitor, Monitored: &tru,
		Range: &SelectionRange{
			Query: &BrowseQuery{Language: "en", Kind: "movie"}, LastCursor: last,
			ExpectedRevision: first.CollectionRevision,
		},
	})
	if err != nil {
		t.Fatalf("preview range: %v", err)
	}
	if preview.ResolvedCount != 2 {
		t.Fatalf("range resolved = %d, want first page only (2)", preview.ResolvedCount)
	}
	_, err = w.lib.PreviewSelection(ctx, SelectionRequest{
		RequestID: versionReq(96), Operation: SelectionMonitor, Monitored: &tru,
		Range: &SelectionRange{
			Query: &BrowseQuery{Language: "en", Kind: "movie"}, LastCursor: last,
			ExpectedRevision: first.CollectionRevision + 99,
		},
	})
	if !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("stale range err = %v, want ErrRevisionConflict", err)
	}
}
