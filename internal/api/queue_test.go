package api

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
	"github.com/ViktorsBaikers/Boxset/internal/queue"
)

type recoveryService struct {
	fakeService
	err  error
	page queue.RecoveryPage
}

func (s recoveryService) Recoveries(context.Context, int) (queue.RecoveryPage, error) {
	return s.page, s.err
}

func TestListRecoveries(t *testing.T) {
	svc := recoveryService{page: queue.RecoveryPage{Items: []queue.RecoveryAttempt{{
		RecoveryKey:  queue.RecoveryKey{OperationNamespace: "fileplace.file_operation", OperationID: 42, BlockerKind: queue.RecoveryRoot, EvidenceRevision: 7, EnvironmentRevision: 10},
		Ordinal:      1,
		State:        queue.RecoveryReserved,
		DueAt:        1001,
		BlockerClass: "local",
		NextAction:   "retry_affected",
	}}}}
	h := &handlers{svc: svc}

	// No principal: refused before the ledger is read.
	if _, err := h.listRecoveries(t.Context(), &RecoveryListInput{Limit: 50}); err == nil {
		t.Fatal("unauthenticated listRecoveries answered")
	}
	ctx := auth.WithPrincipal(t.Context(), auth.Principal{Rights: []string{auth.RightLibraryRead}})
	if _, err := h.listRecoveries(ctx, &RecoveryListInput{Limit: 50}); err == nil {
		t.Fatal("read-only principal listed recoveries")
	}
	ctx = auth.WithPrincipal(t.Context(), auth.Principal{Rights: []string{auth.RightLibraryManage}})
	out, err := h.listRecoveries(ctx, &RecoveryListInput{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if out.CacheControl != "no-store" || len(out.Body.Items) != 1 ||
		out.Body.Items[0].NextAction != "retry_affected" || out.Body.Items[0].BlockerClass != "local" {
		t.Fatalf("recoveries = %+v", out)
	}

	// A service without the ledger reports recovering, never an empty success.
	h = &handlers{svc: fakeService{}}
	_, err = h.listRecoveries(ctx, &RecoveryListInput{Limit: 50})
	var problem *Problem
	if !errors.As(err, &problem) || problem.Status != http.StatusServiceUnavailable || problem.Code != "recovering" {
		t.Fatalf("missing ledger err = %v, want 503 recovering", err)
	}
}

type mappingService struct {
	fakeService
	suggest   queue.MappingDecision
	verify    queue.MappingDecision
	gotSugg   queue.MappingRequest
	gotVerify queue.MappingRequest
}

func (s *mappingService) SuggestMapping(req queue.MappingRequest) queue.MappingDecision {
	s.gotSugg = req
	return s.suggest
}

func (s *mappingService) VerifyMapping(_ context.Context, req queue.MappingRequest) (queue.MappingDecision, error) {
	s.gotVerify = req
	return s.verify, nil
}

func mappingInput() *PathMappingPreviewInput {
	return &PathMappingPreviewInput{Body: PathMappingRequest{
		RemotePrefix: "/downloads", RemotePath: "/downloads/incoming/Dune.mkv",
		SourceRoot: "downloads", DestinationRoot: "library", DestinationPath: "Library/Dune.mkv",
	}}
}

func TestPathMappingPreviewVerify(t *testing.T) {
	svc := &mappingService{
		suggest: queue.SuggestMapping(queue.MappingRequest{
			RemotePrefix: "/downloads", RemotePath: "/downloads/incoming/Dune.mkv",
			SourceRoot: "downloads", DestinationRoot: "library", DestinationPath: "Library/Dune.mkv",
		}),
		verify: queue.MappingDecision{
			State: queue.MappingVerified, RemotePrefix: "/downloads",
			RemotePath: "/downloads/incoming/Dune.mkv", RelativePath: "incoming/Dune.mkv",
			Source:        fileplace.PathRef{RootID: "downloads", RelativePath: "incoming/Dune.mkv"},
			Destination:   fileplace.PathRef{RootID: "library", RelativePath: "Library/Dune.mkv"},
			Mode:          "copy",
			RequiredBytes: 9, FreeBytes: 100, DatabaseHeadroom: "unverified",
		},
	}
	h := &handlers{svc: svc}

	if _, err := h.previewPathMapping(t.Context(), mappingInput()); err == nil {
		t.Fatal("unauthenticated previewPathMapping answered")
	}
	ctx := auth.WithPrincipal(t.Context(), auth.Principal{Rights: []string{auth.RightLibraryRead}})
	if _, err := h.previewPathMapping(ctx, mappingInput()); err == nil {
		t.Fatal("read-only principal previewed a mapping")
	}
	if _, err := h.verifyPathMapping(ctx, mappingInput()); err == nil {
		t.Fatal("read-only principal verified a mapping")
	}

	ctx = auth.WithPrincipal(t.Context(), auth.Principal{Rights: []string{auth.RightLibraryManage}})
	out, err := h.previewPathMapping(ctx, mappingInput())
	if err != nil {
		t.Fatal(err)
	}
	if out.CacheControl != "no-store" || out.Body.State != queue.MappingSuggested ||
		out.Body.Verified || out.Body.Transferable ||
		out.Body.RelativePath != "incoming/Dune.mkv" ||
		out.Body.DatabaseHeadroom != "unverified" || svc.gotSugg.SourceRoot != "downloads" {
		t.Fatalf("preview = %+v (request %+v)", out.Body, svc.gotSugg)
	}

	// A verified cross-root mapping is truthful but not transferable: the
	// placer publishes inside one root, and the API must say so.
	vout, err := h.verifyPathMapping(ctx, mappingInput())
	if err != nil {
		t.Fatal(err)
	}
	if !vout.Body.Verified || vout.Body.Transferable || vout.Body.Mode != "copy" ||
		vout.Body.DatabaseHeadroom != "unverified" || vout.Body.RequiredBytes != 9 {
		t.Fatalf("verify = %+v", vout.Body)
	}

	// A remote custody claim surfaces as held, never as verified.
	svc.verify = queue.MappingDecision{
		State: queue.MappingUnavailable, ClientID: "cinema",
		DatabaseHeadroom: "unverified",
		Reasons:          []queue.MappingReason{{Code: "custody_unavailable", Field: "clientId"}},
	}
	cout, err := h.verifyPathMapping(ctx, mappingInput())
	if err != nil {
		t.Fatal(err)
	}
	if cout.Body.Verified || cout.Body.Transferable || len(cout.Body.Reasons) != 1 ||
		cout.Body.Reasons[0].Code != "custody_unavailable" {
		t.Fatalf("custody verify = %+v", cout.Body)
	}

	// A service without mapping reports recovering, never an empty success.
	h = &handlers{svc: fakeService{}}
	for _, call := range []func() error{
		func() error { _, err := h.previewPathMapping(ctx, mappingInput()); return err },
		func() error { _, err := h.verifyPathMapping(ctx, mappingInput()); return err },
	} {
		err := call()
		var problem *Problem
		if !errors.As(err, &problem) || problem.Status != http.StatusServiceUnavailable || problem.Code != "recovering" {
			t.Fatalf("missing mapping err = %v, want 503 recovering", err)
		}
	}
}

type handlingService struct {
	fakeService
	settings queue.AcquisitionHandlingSettings
}

func (s *handlingService) ReadAcquisitionHandling(context.Context) (queue.AcquisitionHandlingSettings, error) {
	return s.settings, nil
}

func (s *handlingService) SaveAcquisitionHandling(_ context.Context, expected int64, patch queue.AcquisitionHandlingPatch) (queue.AcquisitionHandlingSettings, error) {
	if s.settings.Revision != expected {
		return queue.AcquisitionHandlingSettings{}, queue.ErrHandlingConflict
	}
	next := s.settings
	if patch.CompletedHandling != nil {
		next.CompletedHandling = patch.CompletedHandling
	}
	if patch.AutoRedownloadFailed != nil {
		next.AutoRedownloadFailed = patch.AutoRedownloadFailed
	}
	if patch.AutoRedownloadInteractiveFailures != nil {
		next.AutoRedownloadInteractiveFailures = patch.AutoRedownloadInteractiveFailures
	}
	next.Revision++
	next.ProvenanceDigest = queue.AcquisitionHandlingDigest(next)
	s.settings = next
	return next, nil
}

func TestAcquisitionHandlingSettings(t *testing.T) {
	svc := &handlingService{settings: queue.AcquisitionHandlingSettings{
		Revision: 1, CompletedHandling: new(false),
	}}
	h := &handlers{svc: svc}

	if _, err := h.getAcquisitionHandling(t.Context(), &struct{}{}); err == nil {
		t.Fatal("unauthenticated getAcquisitionHandling answered")
	}
	ctx := auth.WithPrincipal(t.Context(), auth.Principal{Rights: []string{auth.RightLibraryRead}})
	if _, err := h.saveAcquisitionHandling(ctx, &AcquisitionHandlingPatchInput{Body: AcquisitionHandlingPatch{ExpectedRevision: 1}}); err == nil {
		t.Fatal("read-only principal saved handling settings")
	}
	ctx = auth.WithPrincipal(t.Context(), auth.Principal{Rights: []string{auth.RightLibraryManage}})

	out, err := h.getAcquisitionHandling(ctx, &struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	if out.CacheControl != "no-store" || out.Body.Revision != 1 || out.Body.CompletedHandling == nil || *out.Body.CompletedHandling {
		t.Fatalf("read = %+v", out)
	}

	// One field saves; the sibling choice is preserved.
	out, err = h.saveAcquisitionHandling(ctx, &AcquisitionHandlingPatchInput{Body: AcquisitionHandlingPatch{
		ExpectedRevision: 1, AutoRedownloadFailed: new(true),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if out.Body.Revision != 2 || out.Body.CompletedHandling == nil || *out.Body.CompletedHandling ||
		out.Body.AutoRedownloadFailed == nil || !*out.Body.AutoRedownloadFailed ||
		out.Body.AutoRedownloadInteractiveFailures != nil {
		t.Fatalf("sibling save = %+v", out.Body)
	}

	// A stale revision conflicts instead of overwriting the sibling save.
	_, err = h.saveAcquisitionHandling(ctx, &AcquisitionHandlingPatchInput{Body: AcquisitionHandlingPatch{
		ExpectedRevision: 1, AutoRedownloadInteractiveFailures: new(false),
	}})
	var problem *Problem
	if !errors.As(err, &problem) || problem.Status != http.StatusConflict || problem.Code != "revision_conflict" {
		t.Fatalf("stale save err = %v, want 409 revision_conflict", err)
	}

	// A service without handling reports recovering, never an empty success.
	h = &handlers{svc: fakeService{}}
	for _, call := range []func() error{
		func() error { _, err := h.getAcquisitionHandling(ctx, &struct{}{}); return err },
		func() error {
			_, err := h.saveAcquisitionHandling(ctx, &AcquisitionHandlingPatchInput{Body: AcquisitionHandlingPatch{ExpectedRevision: 2}})
			return err
		},
	} {
		err := call()
		if !errors.As(err, &problem) || problem.Status != http.StatusServiceUnavailable || problem.Code != "recovering" {
			t.Fatalf("missing handling err = %v, want 503 recovering", err)
		}
	}
}
