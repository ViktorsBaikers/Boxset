package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

type librarySelectionFake struct {
	movieFake
	previewReq     library.SelectionRequest
	executeReq     library.SelectionExecute
	previewPageReq library.SelectionPreviewPageRequest
	receiptPageReq library.SelectionReceiptPageRequest
	previewErr     error
	receiptErr     error
}

func (f *librarySelectionFake) PreviewSelection(_ context.Context, req library.SelectionRequest) (library.SelectionPreview, error) {
	f.previewReq = req
	if f.previewErr != nil {
		return library.SelectionPreview{}, f.previewErr
	}
	cursor := "preview-cursor"
	return library.SelectionPreview{
		SelectionID: 41, Revision: 1, Operation: req.Operation, PayloadDigest: strings.Repeat("b", 64),
		ResolvedCount: 51, ExpiresAt: "2026-01-01T00:15:00Z",
		Items:             []library.SelectionItem{{Ordinal: 0, TitleID: 7, SlotID: 9}},
		NextPreviewCursor: &cursor,
	}, nil
}

func (f *librarySelectionFake) ExecuteSelection(_ context.Context, exec library.SelectionExecute) (library.SelectionReceipt, error) {
	f.executeReq = exec
	if f.receiptErr != nil {
		return library.SelectionReceipt{}, f.receiptErr
	}
	return library.SelectionReceipt{
		OperationID: 41, SelectionID: 41, Revision: 1, State: "complete",
		ReviewedCount: 2, AppliedCount: 2,
		Items: []library.SelectionReceiptItem{{Ordinal: 0, TitleID: 7, SlotID: 9, Outcome: "success"}},
	}, nil
}

func (f *librarySelectionFake) SelectionPreviewPage(_ context.Context, req library.SelectionPreviewPageRequest) (library.SelectionPreview, error) {
	f.previewPageReq = req
	if f.previewErr != nil {
		return library.SelectionPreview{}, f.previewErr
	}
	return library.SelectionPreview{
		SelectionID: req.SelectionID, Revision: req.ExpectedRevision, Operation: library.SelectionRefresh,
		PayloadDigest: strings.Repeat("b", 64), ResolvedCount: 51, ExpiresAt: "2026-01-01T00:15:00Z",
		Items: []library.SelectionItem{{Ordinal: 50, TitleID: 8, SlotID: 10}},
	}, nil
}

func (f *librarySelectionFake) SelectionReceiptPage(_ context.Context, req library.SelectionReceiptPageRequest) (library.SelectionReceipt, error) {
	f.receiptPageReq = req
	if f.receiptErr != nil {
		return library.SelectionReceipt{}, f.receiptErr
	}
	return library.SelectionReceipt{
		OperationID: 41, SelectionID: 41, Revision: 1, State: "complete",
		ReviewedCount: 501, AppliedCount: 501,
		Items: []library.SelectionReceiptItem{{Ordinal: 500, TitleID: 8, SlotID: 10, Outcome: "success"}},
	}, nil
}

func selectionServer(t *testing.T, svc *librarySelectionFake) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	New(mux, svc)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mux.ServeHTTP(w, r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: []string{auth.RightLibraryRead, auth.RightLibraryManage}})))
	}))
	t.Cleanup(ts.Close)
	return ts
}

func TestLibraryActionPreviewContinuation(t *testing.T) {
	f := &librarySelectionFake{}
	ts := selectionServer(t, f)
	tru := true
	var preview library.SelectionPreview
	body := map[string]any{
		"requestId": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "operation": "monitor", "monitored": tru,
		"explicit": []map[string]any{{"titleId": 7, "slotId": 9}},
	}
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/library/selections", body, &preview); code != http.StatusOK {
		t.Fatalf("preview status = %d", code)
	}
	if f.previewReq.Operation != library.SelectionMonitor || len(f.previewReq.Explicit) != 1 || f.previewReq.Explicit[0].SlotID != 9 {
		t.Fatalf("preview request = %+v", f.previewReq)
	}
	if preview.SelectionID != 41 || preview.NextPreviewCursor == nil {
		t.Fatalf("preview = %+v", preview)
	}
	var page2 library.SelectionPreview
	url := ts.URL + "/api/v1/library/selections/41/preview?expectedRevision=1&cursor=" + *preview.NextPreviewCursor
	if code := getJSON(t, url, &page2); code != http.StatusOK {
		t.Fatalf("preview page2 status = %d", code)
	}
	if len(page2.Items) != 1 || page2.Items[0].Ordinal != 50 || page2.NextPreviewCursor != nil {
		t.Fatalf("page2 = %+v", page2)
	}
	// Series query arm is refused at the wire, never resolved.
	f.previewErr = nil
	var refused library.SelectionPreview
	seriesBody := map[string]any{
		"requestId": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "operation": "refresh",
		"query": map[string]any{"kind": "series", "language": "en"},
	}
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/library/selections", seriesBody, &refused); code != http.StatusBadRequest {
		t.Fatalf("series preview status = %d, want 400", code)
	}
	// A domain cursor refusal maps to the declared 400.
	f.previewErr = library.ErrCursorInvalid
	var bad library.SelectionPreview
	if code := getJSON(t, url, &bad); code != http.StatusBadRequest {
		t.Fatalf("bad cursor status = %d, want 400", code)
	}
}

func TestLibraryActionReceiptContinuation(t *testing.T) {
	f := &librarySelectionFake{}
	ts := selectionServer(t, f)
	var receipt library.SelectionReceipt
	execBody := map[string]any{
		"expectedRevision": 1, "requestId": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		"payloadDigest": strings.Repeat("c", 64), "operation": "monitor", "monitored": true,
	}
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/library/selections/41/execute", execBody, &receipt); code != http.StatusOK {
		t.Fatalf("execute status = %d", code)
	}
	if f.executeReq.SelectionID != 41 || f.executeReq.PayloadDigest != strings.Repeat("c", 64) {
		t.Fatalf("execute request = %+v", f.executeReq)
	}
	var first library.SelectionReceipt
	if code := getJSON(t, ts.URL+"/api/v1/library/selections/41/receipt", &first); code != http.StatusOK {
		t.Fatalf("receipt first status = %d", code)
	}
	if f.receiptPageReq.Cursor != nil || f.receiptPageReq.ExpectedRevision != nil {
		t.Fatalf("first receipt request = %+v", f.receiptPageReq)
	}
	var cont library.SelectionReceipt
	contURL := ts.URL + "/api/v1/library/selections/41/receipt?expectedRevision=1&cursor=receipt-cursor"
	if code := getJSON(t, contURL, &cont); code != http.StatusOK {
		t.Fatalf("receipt continuation status = %d", code)
	}
	if f.receiptPageReq.Cursor == nil || *f.receiptPageReq.Cursor != "receipt-cursor" {
		t.Fatalf("continuation request = %+v", f.receiptPageReq)
	}
	// Exactly one of revision/cursor is malformed on this route.
	var lone library.SelectionReceipt
	loneURL := ts.URL + "/api/v1/library/selections/41/receipt?cursor=receipt-cursor"
	if code := getJSON(t, loneURL, &lone); code != http.StatusBadRequest {
		t.Fatalf("lone cursor status = %d, want 400", code)
	}
	// Unknown selection maps to the declared 404 code path.
	f.receiptErr = library.ErrSelectionNotFound
	var missing library.SelectionReceipt
	if code := getJSON(t, ts.URL+"/api/v1/library/selections/41/receipt", &missing); code != http.StatusNotFound {
		t.Fatalf("missing receipt status = %d, want 404", code)
	}
}
