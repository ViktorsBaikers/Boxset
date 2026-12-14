package server

import (
	"context"
	"strconv"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/client"
	"github.com/ViktorsBaikers/Boxset/internal/settings"
)

// settingsDomain returns the one settings service bound to the attached
// backend. The refused-decision ledger lives on it, so it is cached per
// backend identity rather than rebuilt per request.
func (s *Server) settingsDomain() (*settings.Service, error) {
	b := s.backend.Load()
	if b == nil || b.Clients == nil || b.Secrets == nil || b.DB == nil {
		return nil, api.NewProblem(503, "recovering")
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	if s.settingsSvc != nil && s.settingsBackend == b {
		return s.settingsSvc, nil
	}
	secrets := b.Secrets
	svc := settings.New(b.DB, b.Clients, func(ctx context.Context) (client.ConfigKey, error) {
		keyID, ok, err := secrets.CurrentKeyID(ctx)
		if err != nil {
			return client.ConfigKey{}, err
		}
		if !ok {
			return client.ConfigKey{}, client.ErrConfigKey
		}
		body, err := secrets.ReadKey(keyID)
		if err != nil {
			return client.ConfigKey{}, err
		}
		return client.ConfigKey{ID: keyID, Bytes: body}, nil
	})
	s.settingsSvc = svc
	s.settingsBackend = b
	return svc, nil
}

// settingsSubject mints the current delivery subject for one settings
// response from the guard-attached principal. Historical operations are
// reprojected under it after their own authorization.
func (s *Server) settingsSubject(ctx context.Context) (api.SettingsSubject, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok || p.Key() == "" {
		return api.SettingsSubject{}, api.NewProblem(401, "credential_invalid")
	}
	exact := p.ExactAuthority()
	installID, err := s.Installation(ctx)
	if err != nil {
		return api.SettingsSubject{}, err
	}
	subject := api.SettingsSubject{
		Kind:          exact.Subject.Kind,
		PermissionKey: exact.PermissionKey,
		InstallID:     installID,
		URLBase:       s.base,
		RestoreEpoch:  exact.RestoreEpoch,
	}
	if exact.Subject.Kind == "user" {
		subject.SubjectID = exact.Subject.UserID
		subject.UserRevision = exact.UserRevision
		if sess, ok := auth.SessionFrom(ctx); ok && sess.User.ID != 0 {
			subject.Role = sess.User.Role
		}
	}
	return subject, nil
}

func (s *Server) settingsActor(ctx context.Context) (auth.Actor, auth.CurrentAuthority, error) {
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return auth.Actor{}, nil, api.NewProblem(401, "credential_invalid")
	}
	return actor, s, nil
}

func decRevision(v int64) string { return strconv.FormatInt(v, 10) }

func settingsSchemaView(subject api.SettingsSubject, schema settings.Schema) api.SettingsSchema {
	fields := make([]api.SettingsField, 0, len(schema.Fields))
	for _, f := range schema.Fields {
		fields = append(fields, api.SettingsField{
			ID: f.ID, Kind: f.Kind, Required: f.Required, Nullable: f.Nullable,
			ReadOnly: f.ReadOnly, Masked: f.Secret, MaxBytes: f.MaxBytes,
			Unit: f.Unit, Minimum: f.Minimum, Maximum: f.Maximum, Options: f.Options,
		})
	}
	return api.SettingsSchema{
		Subject: subject, ID: schema.ID, Revision: decRevision(schema.Revision),
		ProviderKind: schema.ProviderKind, ResourceKind: schema.ResourceKind,
		Group: schema.Group, Digest: schema.Digest, Fields: fields,
	}
}

func settingsSnapshotView(subject api.SettingsSubject, snap settings.Snapshot) api.SettingsSnapshot {
	values := make([]api.SettingsSafeValue, 0, len(snap.Values))
	for _, v := range snap.Values {
		values = append(values, api.SettingsSafeValue{
			FieldID: v.FieldID, Kind: v.Kind, Value: v.Value, Bool: v.Bool, Null: v.Null,
		})
	}
	states := make([]api.SettingsSecretState, 0, len(snap.SecretStates))
	for _, st := range snap.SecretStates {
		states = append(states, api.SettingsSecretState{
			FieldID: st.FieldID, Configured: st.Configured, NeedsReentry: st.NeedsReentry,
		})
	}
	return api.SettingsSnapshot{
		Subject: subject, Kind: snap.Kind, ID: snap.ID, Revision: decRevision(snap.Revision),
		SchemaID: snap.SchemaID, SchemaRevision: decRevision(snap.SchemaRevision),
		Values: values, SecretStates: states,
	}
}

func settingsOperationView(subject api.SettingsSubject, op settings.Operation) api.SettingsOperation {
	decisions := make([]api.SettingsDecision, 0, len(op.Decisions))
	for _, d := range op.Decisions {
		decisions = append(decisions, api.SettingsDecision{
			Sequence: d.Sequence, Origin: d.Origin, Phase: d.Phase,
			ReasonCode: d.ReasonCode, Outcome: d.Outcome, ObservedAt: d.ObservedAt,
			JobID: d.JobID, BoundaryID: d.BoundaryID,
		})
	}
	out := api.SettingsOperation{
		Subject: subject, ID: op.ID, Revision: decRevision(op.Revision),
		ResourceKind: op.ResourceKind, ResourceID: op.ResourceID, RequestID: op.RequestID,
		State: op.State, Effect: op.Effect, JobID: op.JobID, Origin: op.Origin,
		Replayed: op.Replayed, Decisions: decisions,
		CreatedAt: op.CreatedAt, UpdatedAt: op.UpdatedAt,
	}
	if op.ConfigRevision > 0 {
		out.ConfigRevision = decRevision(op.ConfigRevision)
	}
	return out
}

func settingsResourceView(r settings.Resource) api.SettingsResourceSummary {
	return api.SettingsResourceSummary{
		Kind: r.Kind, ID: r.ID, SchemaID: r.SchemaID,
		Revision: decRevision(r.Revision), State: r.State,
	}
}

// SettingsCatalog implements api.SettingsService.
func (s *Server) SettingsCatalog(ctx context.Context) (api.SettingsCatalog, error) {
	svc, err := s.settingsDomain()
	if err != nil {
		return api.SettingsCatalog{}, err
	}
	actor, current, err := s.settingsActor(ctx)
	if err != nil {
		return api.SettingsCatalog{}, err
	}
	subject, err := s.settingsSubject(ctx)
	if err != nil {
		return api.SettingsCatalog{}, err
	}
	groups, rev, err := svc.Catalog(ctx, actor, current)
	if err != nil {
		return api.SettingsCatalog{}, err
	}
	out := api.SettingsCatalog{Subject: subject, Contract: "settings.1", Revision: decRevision(rev)}
	for _, g := range groups {
		desc := api.SettingsGroupDescriptor{ID: g.Group, Resources: []api.SettingsResourceSummary{}}
		for _, r := range g.Resources {
			desc.Resources = append(desc.Resources, settingsResourceView(r))
		}
		out.Groups = append(out.Groups, desc)
	}
	return out, nil
}

// SettingsResources implements api.SettingsService.
func (s *Server) SettingsResources(ctx context.Context, group, cursor string, limit int) (api.SettingsResourcePage, error) {
	svc, err := s.settingsDomain()
	if err != nil {
		return api.SettingsResourcePage{}, err
	}
	actor, current, err := s.settingsActor(ctx)
	if err != nil {
		return api.SettingsResourcePage{}, err
	}
	subject, err := s.settingsSubject(ctx)
	if err != nil {
		return api.SettingsResourcePage{}, err
	}
	page, err := svc.Resources(ctx, actor, current, group, cursor, limit)
	if err != nil {
		return api.SettingsResourcePage{}, err
	}
	out := api.SettingsResourcePage{
		Subject: subject, Total: page.Total,
		CollectionRevision: decRevision(page.CollectionRev),
		NextCursor:         page.NextCursor, Changed: page.Changed,
		Items: []api.SettingsResourceSummary{},
	}
	for _, r := range page.Items {
		out.Items = append(out.Items, settingsResourceView(r))
	}
	return out, nil
}

// SettingsSchema implements api.SettingsService.
func (s *Server) SettingsSchema(ctx context.Context, kind, id string) (api.SettingsSchema, error) {
	svc, err := s.settingsDomain()
	if err != nil {
		return api.SettingsSchema{}, err
	}
	actor, current, err := s.settingsActor(ctx)
	if err != nil {
		return api.SettingsSchema{}, err
	}
	subject, err := s.settingsSubject(ctx)
	if err != nil {
		return api.SettingsSchema{}, err
	}
	schema, err := svc.Schema(ctx, actor, current, kind, id)
	if err != nil {
		return api.SettingsSchema{}, err
	}
	return settingsSchemaView(subject, schema), nil
}

// SettingsRead implements api.SettingsService.
func (s *Server) SettingsRead(ctx context.Context, kind, id string) (api.SettingsSnapshot, error) {
	svc, err := s.settingsDomain()
	if err != nil {
		return api.SettingsSnapshot{}, err
	}
	actor, current, err := s.settingsActor(ctx)
	if err != nil {
		return api.SettingsSnapshot{}, err
	}
	subject, err := s.settingsSubject(ctx)
	if err != nil {
		return api.SettingsSnapshot{}, err
	}
	snap, err := svc.Read(ctx, actor, current, kind, id)
	if err != nil {
		return api.SettingsSnapshot{}, err
	}
	return settingsSnapshotView(subject, snap), nil
}

// SettingsSave implements api.SettingsService.
func (s *Server) SettingsSave(ctx context.Context, kind, id string, in api.SettingsSaveBody) (api.SettingsResult, error) {
	svc, err := s.settingsDomain()
	if err != nil {
		return api.SettingsResult{}, err
	}
	actor, current, err := s.settingsActor(ctx)
	if err != nil {
		return api.SettingsResult{}, err
	}
	subject, err := s.settingsSubject(ctx)
	if err != nil {
		return api.SettingsResult{}, err
	}
	expected, err := strconv.ParseInt(in.ExpectedRevision, 10, 64)
	if err != nil {
		return api.SettingsResult{}, api.NewProblem(422, "field_invalid")
	}
	schemaRev, err := strconv.ParseInt(in.SchemaRevision, 10, 64)
	if err != nil {
		return api.SettingsResult{}, api.NewProblem(422, "field_invalid")
	}
	req := settings.SaveRequest{
		RequestID: in.RequestID, ExpectedRevision: expected,
		SchemaRevision: schemaRev, SchemaDigest: in.SchemaDigest, Origin: in.Origin,
	}
	for _, v := range in.Values {
		req.Values = append(req.Values, settings.Value{
			FieldID: v.FieldID, Kind: v.Kind, Value: v.Value, Bool: v.Bool, Action: v.Action,
		})
	}
	result, err := svc.Save(ctx, actor, current, kind, id, req)
	if err != nil {
		return api.SettingsResult{}, err
	}
	return api.SettingsResult{
		Subject:   subject,
		Snapshot:  settingsSnapshotView(subject, result.Snapshot),
		Operation: settingsOperationView(subject, result.Operation),
	}, nil
}

// SettingsOperation implements api.SettingsService.
func (s *Server) SettingsOperation(ctx context.Context, kind, id, operationID string) (api.SettingsOperation, error) {
	svc, err := s.settingsDomain()
	if err != nil {
		return api.SettingsOperation{}, err
	}
	actor, current, err := s.settingsActor(ctx)
	if err != nil {
		return api.SettingsOperation{}, err
	}
	subject, err := s.settingsSubject(ctx)
	if err != nil {
		return api.SettingsOperation{}, err
	}
	op, err := svc.Operation(ctx, actor, current, kind, id, operationID)
	if err != nil {
		return api.SettingsOperation{}, err
	}
	return settingsOperationView(subject, op), nil
}

// SettingsOperations implements api.SettingsService.
func (s *Server) SettingsOperations(ctx context.Context, kind, id, cursor string, limit int) (api.SettingsOperationPage, error) {
	svc, err := s.settingsDomain()
	if err != nil {
		return api.SettingsOperationPage{}, err
	}
	actor, current, err := s.settingsActor(ctx)
	if err != nil {
		return api.SettingsOperationPage{}, err
	}
	subject, err := s.settingsSubject(ctx)
	if err != nil {
		return api.SettingsOperationPage{}, err
	}
	page, err := svc.Operations(ctx, actor, current, kind, id, cursor, limit)
	if err != nil {
		return api.SettingsOperationPage{}, err
	}
	out := api.SettingsOperationPage{
		Subject: subject, Total: page.Total, NextCursor: page.NextCursor,
		Items: []api.SettingsOperation{},
	}
	for _, op := range page.Items {
		out.Items = append(out.Items, settingsOperationView(subject, op))
	}
	return out, nil
}
