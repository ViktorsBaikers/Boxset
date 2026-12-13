package server

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/events"
	"github.com/ViktorsBaikers/Boxset/internal/indexer"
	"github.com/ViktorsBaikers/Boxset/internal/interop"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/profile"
)

// indexersLocalWriter applies whole-indexer pulls through the
// canonical indexer source owner. A supplied secret reaches Save in
// memory only (apiKey, or username/passkey for pair kinds); it is
// never persisted in plaintext here, returned or logged.
type indexersLocalWriter struct{ src *indexer.Source }

func (w *indexersLocalWriter) ApplyLocalIndexer(ctx context.Context, iw interop.IndexerLocalWrite) error {
	if iw.Delete {
		return w.src.Delete(ctx, indexer.SourceID(iw.LocalID))
	}
	in := indexer.SaveInput{
		ID: indexer.SourceID(iw.LocalID), Key: iw.Row.Key, Name: iw.Row.Name,
		Kind: iw.Row.Kind, BaseURL: iw.Row.BaseURL, APIPath: iw.Row.APIPath,
		Enabled: iw.Row.Enabled, APILimit: iw.Row.APILimit,
		APIWindowSeconds: iw.Row.APIWindowSeconds, GrabLimit: iw.Row.GrabLimit,
		GrabWindowSeconds:    iw.Row.GrabWindowSeconds,
		SizeUnit:             iw.Row.SizeUnit,
		SourceContractDigest: iw.Row.SourceContractDigest,
		ExpectedRevision:     iw.ExpectedRevision,
	}
	if iw.SecretAction == "set" {
		switch iw.Row.Kind {
		case "filelist", "hdbit", "ptp", "torrentpotato":
			in.Username, in.Passkey = iw.Secret, iw.Secret2
		default:
			in.APIKey = iw.Secret
		}
	}
	_, err := w.src.Save(ctx, in)
	return err
}

// indexersCtx binds the canonical local indexer writer when an
// indexer source owner is attached. No remote indexer sender or
// canonical remote reader exists yet (SLICE-013 absent), so push
// stops truthfully (stopped/no_remote_sender), sends nothing and
// spends nothing, and preview refuses ErrUnsupported.
func (s *Server) indexersCtx(ctx context.Context) context.Context {
	var local interop.IndexerLocalWriter
	if b := s.backend.Load(); b != nil && b.Indexer != nil {
		local = &indexersLocalWriter{src: b.Indexer}
	}
	return interop.WithIndexerWriters(ctx, local, nil, nil)
}

// InteropPreviewIndexersSync seals an indexer preview; it writes no
// canonical row and sends nothing.
func (s *Server) InteropPreviewIndexersSync(ctx context.Context, actor auth.Actor, in interop.IndexerPreviewInput) (interop.IndexerPreview, error) {
	svc, err := s.interopOrRefuse()
	if err != nil {
		return interop.IndexerPreview{}, err
	}
	return svc.InteropPreviewIndexersSync(s.indexersCtx(ctx), actor, in)
}

// InteropExecuteIndexersSync executes a sealed indexer preview and
// publishes the committed revision hint after the durable outcomes.
func (s *Server) InteropExecuteIndexersSync(ctx context.Context, actor auth.Actor, in interop.IndexerExecuteInput) (interop.IndexerOperation, error) {
	svc, err := s.interopOrRefuse()
	if err != nil {
		return interop.IndexerOperation{}, err
	}
	op, err := svc.InteropExecuteIndexersSync(s.indexersCtx(ctx), actor, in)
	if err != nil {
		return interop.IndexerOperation{}, err
	}
	s.publishInterop(op.ID, "", op.Revision)
	return op, nil
}

// interopServiceOf is the attached source-inspection service, or nil until
// the composition supplies one.
func (s *Server) interopServiceOf() *interop.Service {
	b := s.backend.Load()
	if b == nil {
		return nil
	}
	return b.Interop
}

// defaultInterop builds the production service from the attached store and
// key store when the composition did not supply one (test Attach paths).
func defaultInterop(b Backend, authorize func(context.Context, *sql.Tx, string) error) *interop.Service {
	if b.Interop != nil || b.DB == nil || b.Secrets == nil {
		return b.Interop
	}
	slot := func(context.Context) (func(), error) { return func() {}, nil }
	if b.Jobs != nil {
		slot = b.Jobs.Slot
	}
	return &interop.Service{
		DB: b.DB, Secrets: b.Secrets,
		HTTP:      outbound.New(outbound.Config{Slot: slot, Version: b.Version}),
		Authorize: authorize,
	}
}

func (s *Server) interopOrRefuse() (*interop.Service, error) {
	svc := s.interopServiceOf()
	if svc == nil {
		return nil, api.NewProblem(503, "recovering")
	}
	return svc, nil
}

// InteropConnect probes and stores one source connection, then publishes
// the committed revision hint. A refused probe publishes nothing.
func (s *Server) InteropConnect(ctx context.Context, actor auth.Actor, in interop.InteropConnectionCreate) (interop.ConnectionMeta, error) {
	svc, err := s.interopOrRefuse()
	if err != nil {
		return interop.ConnectionMeta{}, err
	}
	meta, err := svc.InteropConnect(ctx, actor, in)
	if err != nil {
		return interop.ConnectionMeta{}, err
	}
	s.publishInterop(meta.ID, "conn-"+meta.ID, meta.Revision)
	return meta, nil
}

// InteropConnections pages stored connections under the caller's right.
func (s *Server) InteropConnections(ctx context.Context, actor auth.Actor, q interop.PageQuery) (interop.ConnectionPage, error) {
	svc, err := s.interopOrRefuse()
	if err != nil {
		return interop.ConnectionPage{}, err
	}
	return svc.InteropConnections(ctx, actor, q)
}

// InteropPreview seals one bounded preview and publishes its hint after the
// commit. The hint never completes the operation by itself.
func (s *Server) InteropPreview(ctx context.Context, actor auth.Actor, in interop.SelectionInput) (interop.ImportReport, error) {
	svc, err := s.interopOrRefuse()
	if err != nil {
		return interop.ImportReport{}, err
	}
	report, err := svc.InteropPreview(ctx, actor, in)
	if err != nil {
		return interop.ImportReport{}, err
	}
	s.publishInterop(report.ID, report.Source.ID, report.Revision)
	return report, nil
}

// managerCtx binds the attached corrective writer, if any, for one call.
func (s *Server) managerCtx(ctx context.Context) context.Context {
	b := s.backend.Load()
	if b == nil || b.ManagerSender == nil {
		return ctx
	}
	return interop.WithCorrectionSender(ctx, b.ManagerSender)
}

// InteropPreviewSync seals a manager preview; it spends nothing.
func (s *Server) InteropPreviewSync(ctx context.Context, actor auth.Actor, in interop.SyncInput) (interop.SyncPreview, error) {
	svc, err := s.interopOrRefuse()
	if err != nil {
		return interop.SyncPreview{}, err
	}
	return svc.InteropPreviewSync(s.managerCtx(ctx), actor, in)
}

// InteropReassignManager assigns/reassigns/unmanages and publishes the
// committed revision hint after the durable assignment.
func (s *Server) InteropReassignManager(ctx context.Context, actor auth.Actor, in interop.ManagerReassignment) (interop.ManagerScope, error) {
	svc, err := s.interopOrRefuse()
	if err != nil {
		return interop.ManagerScope{}, err
	}
	scope, err := svc.InteropReassignManager(s.managerCtx(ctx), actor, in)
	if err != nil {
		return interop.ManagerScope{}, err
	}
	s.publishInterop(scope.ID, scope.InstanceID, scope.Revision)
	return scope, nil
}

// InteropSyncConfig patches mode/managed fields of one scope.
func (s *Server) InteropSyncConfig(ctx context.Context, actor auth.Actor, id string, patch interop.SyncConfigPatch) (interop.ManagerScope, error) {
	svc, err := s.interopOrRefuse()
	if err != nil {
		return interop.ManagerScope{}, err
	}
	scope, err := svc.InteropSyncConfig(s.managerCtx(ctx), actor, id, patch)
	if err != nil {
		return interop.ManagerScope{}, err
	}
	s.publishInterop(scope.ID, scope.InstanceID, scope.Revision)
	return scope, nil
}

// membershipLocalWriter applies monitored pulls through the canonical
// Library version writer. Membership add/remove has no mapped-library
// producer yet, so it refuses truthfully instead of guessing a library.
type membershipLocalWriter struct{ lib *library.Library }

func (w *membershipLocalWriter) ApplyLocalMembership(ctx context.Context, mw interop.MembershipLocalWrite) error {
	if w == nil || w.lib == nil {
		return interop.ErrUnavailable
	}
	if mw.FieldID != interop.FieldMonitored {
		return interop.ErrUnavailable
	}
	mon := mw.Monitored
	_, err := w.lib.PatchVersions(ctx, []library.VersionPatchItem{{
		SlotID: library.SlotID(mw.SlotID),
		Patch: library.VersionPatch{
			RequestID: mw.CorrelationDigest[:32], ExpectedRevision: mw.ExpectedSlotRevision,
			Monitored: &mon,
		},
	}})
	return err
}

// membershipCtx binds the canonical local writer and, when attached, the
// remote membership sender for one call.
func (s *Server) membershipCtx(ctx context.Context) context.Context {
	b := s.backend.Load()
	if b == nil {
		return ctx
	}
	var local interop.MembershipLocalWriter
	if b.Library != nil {
		local = &membershipLocalWriter{lib: b.Library}
	}
	return interop.WithMembershipWriters(ctx, local, b.MembershipSender)
}

// InteropPreviewMembershipSync seals a membership preview; it writes no
// canonical row and sends nothing.
func (s *Server) InteropPreviewMembershipSync(ctx context.Context, actor auth.Actor, in interop.MembershipPreviewInput) (interop.MembershipPreview, error) {
	svc, err := s.interopOrRefuse()
	if err != nil {
		return interop.MembershipPreview{}, err
	}
	return svc.InteropPreviewMembershipSync(s.membershipCtx(ctx), actor, in)
}

// InteropExecuteMembershipSync executes a sealed membership preview and
// publishes the committed revision hint after the durable outcomes.
func (s *Server) InteropExecuteMembershipSync(ctx context.Context, actor auth.Actor, in interop.MembershipExecuteInput) (interop.MembershipOperation, error) {
	svc, err := s.interopOrRefuse()
	if err != nil {
		return interop.MembershipOperation{}, err
	}
	op, err := svc.InteropExecuteMembershipSync(s.membershipCtx(ctx), actor, in)
	if err != nil {
		return interop.MembershipOperation{}, err
	}
	s.publishInterop(op.ID, "", op.Revision)
	return op, nil
}

// tagsLocalWriter applies tag pulls through the canonical Library movie
// tag writer. Library has no series tag writer, so series titles refuse
// in TagMovie instead of being guessed; the canonical tag row is never
// deleted here, only the title attachment.
type tagsLocalWriter struct{ lib *library.Library }

func (w *tagsLocalWriter) ApplyLocalTag(ctx context.Context, tw interop.TagLocalWrite) error {
	if w == nil || w.lib == nil || tw.TagName == "" {
		return interop.ErrUnavailable
	}
	if tw.Present {
		_, err := w.lib.TagMovie(ctx, tw.TitleID, tw.TagName)
		return err
	}
	return w.lib.UntagMovie(ctx, tw.TitleID, tw.TagName)
}

// tagsCtx binds the canonical local tag writer for one call. No remote
// tag sender exists in the tree yet, so the remote seam stays unbound:
// push stops truthfully, sends nothing and spends nothing.
func (s *Server) tagsCtx(ctx context.Context) context.Context {
	b := s.backend.Load()
	if b == nil {
		return ctx
	}
	var local interop.TagLocalWriter
	if b.Library != nil {
		local = &tagsLocalWriter{lib: b.Library}
	}
	return interop.WithTagsWriters(ctx, local, nil)
}

// InteropPreviewTagsSync seals a tag preview; it writes no canonical row
// and sends nothing.
func (s *Server) InteropPreviewTagsSync(ctx context.Context, actor auth.Actor, in interop.TagsPreviewInput) (interop.TagsPreview, error) {
	svc, err := s.interopOrRefuse()
	if err != nil {
		return interop.TagsPreview{}, err
	}
	return svc.InteropPreviewTagsSync(s.tagsCtx(ctx), actor, in)
}

// InteropExecuteTagsSync executes a sealed tag preview and publishes the
// committed revision hint after the durable outcomes.
func (s *Server) InteropExecuteTagsSync(ctx context.Context, actor auth.Actor, in interop.TagsExecuteInput) (interop.TagsOperation, error) {
	svc, err := s.interopOrRefuse()
	if err != nil {
		return interop.TagsOperation{}, err
	}
	op, err := svc.InteropExecuteTagsSync(s.tagsCtx(ctx), actor, in)
	if err != nil {
		return interop.TagsOperation{}, err
	}
	s.publishInterop(op.ID, "", op.Revision)
	return op, nil
}

// profilesLocalWriter applies whole-profile pulls through the canonical
// M04 profile writer inside the caller's transaction, so a failed save
// rolls back with its reserve and audit rows.
type profilesLocalWriter struct{}

func (w *profilesLocalWriter) ApplyLocalProfile(ctx context.Context, tx *sql.Tx, pw interop.ProfileLocalWrite) error {
	items := make([]profile.Item, len(pw.Row.Items))
	for i, it := range pw.Row.Items {
		items[i] = profile.Item{Quality: it.Quality, Allowed: it.Allowed, CustomFormatScore: it.CustomFormatScore}
	}
	_, err := profile.Update(ctx, tx, pw.Name, profile.Patch{
		ExpectedRevision: pw.ExpectedRevision,
		Cutoff:           pw.Row.Cutoff,
		SizeMinMiB:       pw.Row.SizeMinMiB,
		SizeMaxMiB:       pw.Row.SizeMaxMiB,
		Items:            items,
	})
	return err
}

// profilesCtx binds the canonical local profile writer for one call.
// No remote profile sender exists in the tree yet, so the remote seam
// stays unbound: push stops truthfully, sends nothing and spends
// nothing.
func (s *Server) profilesCtx(ctx context.Context) context.Context {
	return interop.WithProfilesWriters(ctx, &profilesLocalWriter{}, nil)
}

// InteropPreviewProfilesSync seals a profile preview; it writes no
// canonical row and sends nothing.
func (s *Server) InteropPreviewProfilesSync(ctx context.Context, actor auth.Actor, in interop.ProfilesPreviewInput) (interop.ProfilesPreview, error) {
	svc, err := s.interopOrRefuse()
	if err != nil {
		return interop.ProfilesPreview{}, err
	}
	return svc.InteropPreviewProfilesSync(s.profilesCtx(ctx), actor, in)
}

// InteropExecuteProfilesSync executes a sealed profile preview and
// publishes the committed revision hint after the durable outcomes.
func (s *Server) InteropExecuteProfilesSync(ctx context.Context, actor auth.Actor, in interop.ProfilesExecuteInput) (interop.ProfilesOperation, error) {
	svc, err := s.interopOrRefuse()
	if err != nil {
		return interop.ProfilesOperation{}, err
	}
	op, err := svc.InteropExecuteProfilesSync(s.profilesCtx(ctx), actor, in)
	if err != nil {
		return interop.ProfilesOperation{}, err
	}
	s.publishInterop(op.ID, "", op.Revision)
	return op, nil
}

// delayCtx binds no local writer and no remote sender: no canonical
// delay/release store exists yet (configuration adoption), so pull
// stops truthfully (stopped/no_local_writer) and push stops
// truthfully (stopped/no_remote_sender), sends nothing and spends
// nothing.
func (s *Server) delayCtx(ctx context.Context) context.Context {
	return interop.WithDelayReleaseWriters(ctx, nil, nil)
}

// InteropPreviewDelayReleaseSync seals a delay/release preview; it
// writes no canonical row and sends nothing.
func (s *Server) InteropPreviewDelayReleaseSync(ctx context.Context, actor auth.Actor, in interop.DelayReleasePreviewInput) (interop.DelayReleasePreview, error) {
	svc, err := s.interopOrRefuse()
	if err != nil {
		return interop.DelayReleasePreview{}, err
	}
	return svc.InteropPreviewDelayReleaseSync(s.delayCtx(ctx), actor, in)
}

// InteropExecuteDelayReleaseSync executes a sealed delay/release
// preview and publishes the committed revision hint after the
// durable outcomes.
func (s *Server) InteropExecuteDelayReleaseSync(ctx context.Context, actor auth.Actor, in interop.DelayReleaseExecuteInput) (interop.DelayReleaseOperation, error) {
	svc, err := s.interopOrRefuse()
	if err != nil {
		return interop.DelayReleaseOperation{}, err
	}
	op, err := svc.InteropExecuteDelayReleaseSync(s.delayCtx(ctx), actor, in)
	if err != nil {
		return interop.DelayReleaseOperation{}, err
	}
	s.publishInterop(op.ID, "", op.Revision)
	return op, nil
}

// rootsCtx binds no local writer and no remote sender: no rooted
// configuration writer or canonical root-config store exists yet
// (B012 absent), so pull stops truthfully (blocked_unmapped /
// stopped/no_local_writer) and push stops truthfully
// (stopped/no_remote_sender), sends nothing, spends nothing and
// touches no filesystem.
func (s *Server) rootsCtx(ctx context.Context) context.Context {
	return interop.WithRootWriters(ctx, nil, nil)
}

// InteropPreviewRootSync seals a root-configuration preview; it
// writes no canonical row, sends nothing and performs no
// filesystem effect.
func (s *Server) InteropPreviewRootSync(ctx context.Context, actor auth.Actor, in interop.RootPreviewInput) (interop.RootPreview, error) {
	svc, err := s.interopOrRefuse()
	if err != nil {
		return interop.RootPreview{}, err
	}
	return svc.InteropPreviewRootSync(s.rootsCtx(ctx), actor, in)
}

// InteropExecuteRootSync executes a sealed root-configuration
// preview and publishes the committed revision hint after the
// durable outcomes.
func (s *Server) InteropExecuteRootSync(ctx context.Context, actor auth.Actor, in interop.RootExecuteInput) (interop.RootOperation, error) {
	svc, err := s.interopOrRefuse()
	if err != nil {
		return interop.RootOperation{}, err
	}
	op, err := svc.InteropExecuteRootSync(s.rootsCtx(ctx), actor, in)
	if err != nil {
		return interop.RootOperation{}, err
	}
	s.publishInterop(op.ID, "", op.Revision)
	return op, nil
}

// formatsCtx binds no local writer and no remote sender: no canonical
// format store or writer exists yet (configuration adoption), so pull
// stops truthfully (blocked_unmapped / blocked_unsupported /
// stopped/no_local_writer) and push stops truthfully
// (stopped/no_remote_sender), sends nothing and spends nothing.
func (s *Server) formatsCtx(ctx context.Context) context.Context {
	return interop.WithFormatsWriters(ctx, nil, nil)
}

// InteropPreviewFormatsSync seals a custom-format preview; it writes
// no canonical row and sends nothing.
func (s *Server) InteropPreviewFormatsSync(ctx context.Context, actor auth.Actor, in interop.FormatsPreviewInput) (interop.FormatsPreview, error) {
	svc, err := s.interopOrRefuse()
	if err != nil {
		return interop.FormatsPreview{}, err
	}
	return svc.InteropPreviewFormatsSync(s.formatsCtx(ctx), actor, in)
}

// InteropExecuteFormatsSync executes a sealed custom-format preview
// and publishes the committed revision hint after the durable outcomes.
func (s *Server) InteropExecuteFormatsSync(ctx context.Context, actor auth.Actor, in interop.FormatsExecuteInput) (interop.FormatsOperation, error) {
	svc, err := s.interopOrRefuse()
	if err != nil {
		return interop.FormatsOperation{}, err
	}
	op, err := svc.InteropExecuteFormatsSync(s.formatsCtx(ctx), actor, in)
	if err != nil {
		return interop.FormatsOperation{}, err
	}
	s.publishInterop(op.ID, "", op.Revision)
	return op, nil
}

// clientsCtx binds no local writer, no remote sender, no remote
// reader and no category checker: the canonical client store,
// writer, translation and checker are absent (SLICE-014 / B014), so
// preview refuses ErrUnsupported and pull/push stop truthfully
// (blocked category_unknown / stopped/no_local_writer /
// stopped/no_remote_sender), sends nothing, spends nothing and
// touches no client configuration. No fake writer is bound.
func (s *Server) clientsCtx(ctx context.Context) context.Context {
	return interop.WithClientWriters(ctx, nil, nil, nil, nil)
}

// InteropPreviewClientsSync seals a download-client preview; it
// writes no canonical row and sends nothing.
func (s *Server) InteropPreviewClientsSync(ctx context.Context, actor auth.Actor, in interop.ClientPreviewInput) (interop.ClientPreview, error) {
	svc, err := s.interopOrRefuse()
	if err != nil {
		return interop.ClientPreview{}, err
	}
	return svc.InteropPreviewClientsSync(s.clientsCtx(ctx), actor, in)
}

// InteropExecuteClientsSync executes a sealed download-client
// preview and publishes the committed revision hint after the
// durable outcomes.
func (s *Server) InteropExecuteClientsSync(ctx context.Context, actor auth.Actor, in interop.ClientExecuteInput) (interop.ClientOperation, error) {
	svc, err := s.interopOrRefuse()
	if err != nil {
		return interop.ClientOperation{}, err
	}
	op, err := svc.InteropExecuteClientsSync(s.clientsCtx(ctx), actor, in)
	if err != nil {
		return interop.ClientOperation{}, err
	}
	s.publishInterop(op.ID, "", op.Revision)
	return op, nil
}

// publishInterop announces one committed interop change on the installation
// hub. The payload carries revisions only.
func (s *Server) publishInterop(operationID, instanceID, revision string) {
	b := s.backend.Load()
	if b == nil || b.Hub == nil {
		return
	}
	op := operationID
	b.Hub.Publish(events.Event{
		Name: "interop",
		Payload: api.EventInterop{
			OperationID: &op, InstanceID: instanceID,
			ResourceRevision: revision, CollectionRevision: revision,
		},
	})
}

var _ = errors.New
var _ = time.Now
