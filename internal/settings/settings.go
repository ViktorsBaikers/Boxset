package settings

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/client"
	"github.com/ViktorsBaikers/Boxset/internal/store"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// Participant is the original client configuration owner. Settings never
// writes configuration itself: the owner transaction claims the request,
// CASes the revision, seals field-bound secrets and commits the required
// intent atomically.
type Participant interface {
	ReadSchema(ctx context.Context, actor auth.Actor, query client.ConfigSchemaQuery, current auth.CurrentAuthority) (client.ConfigSchema, error)
	Save(ctx context.Context, actor auth.Actor, save client.ConfigSave, key client.ConfigKey, current auth.CurrentAuthority) (client.ConfigSaveResult, error)
	LoadConfig(ctx context.Context, clientID string) (client.ClientConfig, client.ConfigSchema, error)
	FindReceipt(ctx context.Context, actor auth.Actor, request client.ConfigRequest, current auth.CurrentAuthority) (client.ConfigReceipt, error)
}

// KeyFunc returns the installation's current sealing key. It is consulted
// only at save time, never stored on a result or operation.
type KeyFunc func(ctx context.Context) (client.ConfigKey, error)

// SaveRequest is one typed patch proposal. Values are the only fields that
// change; an omitted field keeps its stored value.
type SaveRequest struct {
	RequestID        string
	ExpectedRevision int64
	SchemaRevision   int64
	SchemaDigest     string
	Values           []Value
	Origin           string
}

// Result is a committed or replayed save with its reconstructed operation.
type Result struct {
	Snapshot  Snapshot
	Operation Operation
}

// Page is one keyset page of resources or operations.
type Page[T any] struct {
	Items         []T
	Total         int
	NextCursor    string
	Changed       bool
	CollectionRev int64
}

const maxRefused = 128

// Service is the settings capability over the client participant.
type Service struct {
	db      *store.DB
	clients Participant
	key     KeyFunc
	now     func() time.Time

	mu        sync.Mutex
	refused   []Operation
	refusedID int64
}

// New binds the participant, store and sealing-key source.
func New(db *store.DB, clients Participant, key KeyFunc) *Service {
	return &Service{db: db, clients: clients, key: key, now: func() time.Time { return time.Now().UTC() }}
}

func (s *Service) authorize(ctx context.Context, actor auth.Actor, current auth.CurrentAuthority) error {
	return s.db.Read(ctx, func(tx *sql.Tx) error {
		_, err := actor.Recheck(ctx, storedb.New(tx), "providers:manage", s.now(), current)
		return err
	})
}

func (s *Service) ownerSchema(ctx context.Context, actor auth.Actor, current auth.CurrentAuthority, id string) (client.ConfigSchema, Schema, error) {
	owner, err := s.clients.ReadSchema(ctx, actor, client.ConfigSchemaQuery{ClientID: id}, current)
	if err != nil {
		return client.ConfigSchema{}, Schema{}, err
	}
	schema, err := schemaFromOwner(owner, id)
	return owner, schema, err
}

// Schema returns the admitted field inventory of one client resource.
func (s *Service) Schema(ctx context.Context, actor auth.Actor, current auth.CurrentAuthority, kind, id string) (Schema, error) {
	if kind != KindClient {
		return Schema{}, ErrUnsupported
	}
	_, schema, err := s.ownerSchema(ctx, actor, current, id)
	return schema, err
}

// Read returns the current safe projection of one client resource. The
// schema read rechecks current authority before any value is projected.
func (s *Service) Read(ctx context.Context, actor auth.Actor, current auth.CurrentAuthority, kind, id string) (Snapshot, error) {
	if kind != KindClient {
		return Snapshot{}, ErrUnsupported
	}
	owner, schema, err := s.ownerSchema(ctx, actor, current, id)
	if err != nil {
		return Snapshot{}, err
	}
	cfg, _, err := s.clients.LoadConfig(ctx, id)
	if err != nil {
		return Snapshot{}, err
	}
	return snapshotFrom(cfg, owner, schema), nil
}

// CatalogGroups is one group's catalog projection.
type CatalogGroups struct {
	Group     string
	Resources []Resource
}

// Catalog returns the eight groups; only downloaders carries resources.
func (s *Service) Catalog(ctx context.Context, actor auth.Actor, current auth.CurrentAuthority) ([]CatalogGroups, int64, error) {
	if err := s.authorize(ctx, actor, current); err != nil {
		return nil, 0, err
	}
	var rows []storedb.ListSettingsClientConfigsRow
	var total int64
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		var err error
		rows, err = q.ListSettingsClientConfigs(ctx, storedb.ListSettingsClientConfigsParams{ID: "", Limit: 500})
		if err != nil {
			return err
		}
		total, err = q.CountSettingsClientConfigs(ctx)
		return err
	})
	if err != nil {
		return nil, 0, err
	}
	resources := make([]Resource, 0, len(rows))
	for _, row := range rows {
		resources = append(resources, Resource{
			Kind: KindClient, ID: row.ID,
			SchemaID: row.Kind + "." + row.Implementation + ":" + row.ID,
			Revision: row.Revision, State: "configured",
		})
	}
	groups := make([]CatalogGroups, 0, len(Groups))
	for _, g := range Groups {
		cg := CatalogGroups{Group: g, Resources: []Resource{}}
		if g == GroupDownloaders {
			cg.Resources = resources
		}
		groups = append(groups, cg)
	}
	rev := total
	if rev < 1 {
		rev = 1
	}
	return groups, rev, nil
}

// Resources returns one keyset page of client resources for a group.
func (s *Service) Resources(ctx context.Context, actor auth.Actor, current auth.CurrentAuthority, group, cursor string, limit int) (Page[Resource], error) {
	if err := s.authorize(ctx, actor, current); err != nil {
		return Page[Resource]{}, err
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	if group != "" && group != GroupDownloaders {
		return Page[Resource]{Items: []Resource{}}, nil
	}
	var rows []storedb.ListSettingsClientConfigsRow
	var total int64
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		var err error
		rows, err = q.ListSettingsClientConfigs(ctx, storedb.ListSettingsClientConfigsParams{ID: cursor, Limit: int64(limit + 1)})
		if err != nil {
			return err
		}
		total, err = q.CountSettingsClientConfigs(ctx)
		return err
	})
	if err != nil {
		return Page[Resource]{}, err
	}
	page := Page[Resource]{Items: []Resource{}, Total: int(total), Changed: true, CollectionRev: total}
	if page.CollectionRev < 1 {
		page.CollectionRev = 1
	}
	for _, row := range rows {
		if len(page.Items) >= limit {
			break
		}
		page.Items = append(page.Items, Resource{
			Kind: KindClient, ID: row.ID,
			SchemaID: row.Kind + "." + row.Implementation + ":" + row.ID,
			Revision: row.Revision, State: "configured",
		})
	}
	// The cursor is the last id returned; fetching limit+1 rows proves a
	// further page exists only when the extra row came back.
	if len(rows) > limit && len(page.Items) > 0 {
		page.NextCursor = page.Items[len(page.Items)-1].ID
	}
	return page, nil
}

func validRequestID(id string) bool {
	if len(id) != 32 || strings.ToLower(id) != id {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func boolPtr(v Value) (*bool, error) {
	if v.Bool == nil {
		return nil, fmt.Errorf("%w: %s", ErrFieldInvalid, v.FieldID)
	}
	return v.Bool, nil
}

func intValue(v Value) (int, error) {
	if v.Kind != "integer" {
		return 0, fmt.Errorf("%w: %s", ErrFieldInvalid, v.FieldID)
	}
	n, err := strconv.ParseInt(v.Value, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: %s", ErrFieldInvalid, v.FieldID)
	}
	return int(n), nil
}

func strValue(v Value, field Field) (string, error) {
	if v.Kind != field.Kind && (field.Kind != "string" || v.Kind != "string") {
		return "", fmt.Errorf("%w: %s", ErrFieldInvalid, v.FieldID)
	}
	if field.MaxBytes > 0 && len(v.Value) > field.MaxBytes {
		return "", fmt.Errorf("%w: %s", ErrFieldInvalid, v.FieldID)
	}
	return v.Value, nil
}

// buildSave maps typed settings values onto the owner's patch proposal.
// Unknown, read-only or kind-mismatched fields refuse; nothing is dropped.
func buildSave(id string, req SaveRequest, owner client.ConfigSchema, schema Schema) (client.ConfigSave, error) {
	if !validRequestID(req.RequestID) || req.ExpectedRevision <= 0 || len(req.Values) == 0 || len(req.Values) > 128 {
		return client.ConfigSave{}, ErrFieldInvalid
	}
	if req.Origin != OriginSettingsDownloaders && req.Origin != OriginWizardDownloader {
		return client.ConfigSave{}, ErrFieldInvalid
	}
	ownerFields := map[string]client.FieldSchema{}
	for _, f := range owner.Fields {
		ownerFields[f.Field] = f
	}
	save := client.ConfigSave{
		Request:          client.ConfigRequest{Mode: client.ModePatch, ClientID: id, RequestID: req.RequestID},
		ExpectedRevision: &req.ExpectedRevision,
		SchemaRevision:   req.SchemaRevision,
		SchemaDigest:     req.SchemaDigest,
	}
	seen := map[string]bool{}
	for _, v := range req.Values {
		if seen[v.FieldID] {
			return client.ConfigSave{}, ErrFieldInvalid
		}
		seen[v.FieldID] = true
		generic, isServer := fieldByID(serverFields, v.FieldID)
		var schemaField Field
		var ok bool
		if isServer {
			schemaField = generic
			ok = true
		} else {
			schemaField, ok = fieldByID(schema.Fields, v.FieldID)
		}
		if !ok || schemaField.ReadOnly {
			return client.ConfigSave{}, fmt.Errorf("%w: %s", ErrFieldInvalid, v.FieldID)
		}
		mask := func(name string) { save.Fields = append(save.Fields, name) }
		switch v.FieldID {
		case "name":
			s, err := strValue(v, schemaField)
			if err != nil {
				return client.ConfigSave{}, err
			}
			save.Values.Name = &s
			mask("name")
		case "enabled":
			b, err := boolPtr(v)
			if err != nil {
				return client.ConfigSave{}, err
			}
			save.Values.Enabled = b
			mask("enabled")
		case "priority":
			n, err := intValue(v)
			if err != nil {
				return client.ConfigSave{}, err
			}
			save.Values.Priority = &n
			mask("priority")
		case "originScheme":
			s, err := strValue(v, schemaField)
			if err != nil {
				return client.ConfigSave{}, err
			}
			save.Values.OriginScheme = &s
			mask("originScheme")
		case "originHost":
			s, err := strValue(v, schemaField)
			if err != nil {
				return client.ConfigSave{}, err
			}
			save.Values.OriginHost = &s
			mask("originHost")
		case "originPort":
			n, err := intValue(v)
			if err != nil {
				return client.ConfigSave{}, err
			}
			save.Values.OriginPort = &n
			mask("originPort")
		case "tlsPinSPKI":
			if v.Kind != "secret" {
				return client.ConfigSave{}, ErrFieldInvalid
			}
			switch v.Action {
			case client.SecretReplace:
				if v.Value == "" {
					return client.ConfigSave{}, ErrFieldInvalid
				}
				pin := v.Value
				save.Values.TLSPinSPKI = &pin
				mask("tlsPin")
			case client.SecretClear:
				empty := ""
				save.Values.TLSPinSPKI = &empty
				mask("tlsPin")
			case client.SecretKeep:
			default:
				return client.ConfigSave{}, ErrFieldInvalid
			}
		case "category":
			s, err := strValue(v, schemaField)
			if err != nil {
				return client.ConfigSave{}, err
			}
			save.Values.Category = &s
			mask("category")
		case "removeCompletedDownloads", "removeFailedDownloads":
			if v.Kind == "null" {
				// The owner stores these as optional pointers with no
				// clear operation; refusing beats silently keeping.
				return client.ConfigSave{}, ErrFieldInvalid
			}
			b, err := boolPtr(v)
			if err != nil {
				return client.ConfigSave{}, err
			}
			if v.FieldID == "removeCompletedDownloads" {
				save.Values.RemoveCompletedDownloads = b
			} else {
				save.Values.RemoveFailedDownloads = b
			}
			mask(v.FieldID)
		default:
			ownerField, admitted := ownerFields[v.FieldID]
			if !admitted {
				return client.ConfigSave{}, fmt.Errorf("%w: %s", ErrFieldInvalid, v.FieldID)
			}
			if ownerField.Secret {
				if v.Kind != "secret" {
					return client.ConfigSave{}, ErrFieldInvalid
				}
				save.Secrets = append(save.Secrets, client.ConfigSecretWrite{
					Field: v.FieldID, Action: v.Action, Value: []byte(v.Value),
				})
				continue
			}
			if save.Values.Settings == nil {
				save.Values.Settings = map[string]string{}
			}
			switch ownerField.Type {
			case "boolean":
				b, err := boolPtr(v)
				if err != nil {
					return client.ConfigSave{}, err
				}
				save.Values.Settings[v.FieldID] = strconv.FormatBool(*b)
			case "text":
				s, err := strValue(v, schemaField)
				if err != nil {
					return client.ConfigSave{}, err
				}
				save.Values.Settings[v.FieldID] = s
			default:
				return client.ConfigSave{}, ErrUnsupported
			}
			mask(v.FieldID)
		}
	}
	return save, nil
}

func (s *Service) recordRefused(op Operation) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refusedID++
	op.ID = "refused-" + strconv.FormatInt(s.refusedID, 10)
	s.refused = append(s.refused, op)
	if len(s.refused) > maxRefused {
		s.refused = s.refused[len(s.refused)-maxRefused:]
	}
}

// Save applies one CAS patch through the owner participant. A refusal is
// recorded in the bounded diagnostic ledger; a lost acknowledgement is
// reconciled by reading the operation back, never by resending.
func (s *Service) Save(ctx context.Context, actor auth.Actor, current auth.CurrentAuthority, kind, id string, req SaveRequest) (Result, error) {
	if kind != KindClient {
		return Result{}, ErrUnsupported
	}
	owner, schema, err := s.ownerSchema(ctx, actor, current, id)
	if err != nil {
		return Result{}, err
	}
	save, err := buildSave(id, req, owner, schema)
	if err != nil {
		return Result{}, s.refuse(req, id, err)
	}
	if s.key == nil {
		return Result{}, s.refuse(req, id, client.ErrConfigKey)
	}
	key, err := s.key(ctx)
	if err != nil {
		return Result{}, s.refuse(req, id, err)
	}
	result, err := s.clients.Save(ctx, actor, save, key, current)
	if err != nil {
		return Result{}, s.refuse(req, id, err)
	}
	op := committedOperation(result.Receipt, req.Origin, result.Replayed)
	return Result{Snapshot: snapshotFrom(result.Config, owner, schema), Operation: op}, nil
}

func (s *Service) refuse(req SaveRequest, id string, err error) error {
	s.recordRefused(refusedOperation(req, "", id, reasonCode(err), s.now().Unix()))
	return err
}

// Receipt reconciles one request identity against the owner receipt index
// after a lost acknowledgement. It performs no new effect.
func (s *Service) Receipt(ctx context.Context, actor auth.Actor, current auth.CurrentAuthority, kind, id, requestID string) (Operation, error) {
	if kind != KindClient || !validRequestID(requestID) {
		return Operation{}, ErrFieldInvalid
	}
	receipt, err := s.clients.FindReceipt(ctx, actor, client.ConfigRequest{
		Mode: client.ModePatch, ClientID: id, RequestID: requestID,
	}, current)
	if err != nil {
		if errors.Is(err, client.ErrConfigNotFound) {
			// A create-mode receipt (settings save is patch-only) and an
			// unknown request share this refusal; try create scope.
			receipt, err = s.clients.FindReceipt(ctx, actor, client.ConfigRequest{
				Mode: client.ModeCreate, ClientID: id, RequestID: requestID,
			}, current)
		}
		if err != nil {
			return Operation{}, err
		}
	}
	return committedOperation(receipt, OriginSettingsDownloaders, true), nil
}

// Operation returns one diagnostic operation after rechecking the resource
// predicate. Committed rows come from the durable receipt index; refused
// rows come from the bounded in-process ledger.
func (s *Service) Operation(ctx context.Context, actor auth.Actor, current auth.CurrentAuthority, kind, id, operationID string) (Operation, error) {
	if kind != KindClient {
		return Operation{}, ErrUnsupported
	}
	if _, _, err := s.ownerSchema(ctx, actor, current, id); err != nil {
		return Operation{}, err
	}
	s.mu.Lock()
	for _, op := range s.refused {
		if op.ID == operationID && op.ResourceID == id {
			s.mu.Unlock()
			return op, nil
		}
	}
	s.mu.Unlock()
	numeric, err := strconv.ParseInt(operationID, 10, 64)
	if err != nil || numeric <= 0 {
		return Operation{}, ErrNotFound
	}
	var row storedb.GetSettingsClientOperationRow
	err = s.db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		row, err = storedb.New(tx).GetSettingsClientOperation(ctx, numeric)
		return err
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Operation{}, ErrNotFound
		}
		return Operation{}, err
	}
	op, err := operationFromJob(storedb.ListSettingsClientOperationsRow(row))
	if err != nil || op.ResourceID != id {
		return Operation{}, ErrNotFound
	}
	return op, nil
}

// Operations returns one descending page of a resource's diagnostic history.
func (s *Service) Operations(ctx context.Context, actor auth.Actor, current auth.CurrentAuthority, kind, id, cursor string, limit int) (Page[Operation], error) {
	if kind != KindClient {
		return Page[Operation]{}, ErrUnsupported
	}
	if _, _, err := s.ownerSchema(ctx, actor, current, id); err != nil {
		return Page[Operation]{}, err
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	before := int64(1) << 62
	if cursor != "" {
		n, err := strconv.ParseInt(cursor, 10, 64)
		if err != nil {
			return Page[Operation]{}, ErrFieldInvalid
		}
		before = n
	}
	var rows []storedb.ListSettingsClientOperationsRow
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		rows, err = storedb.New(tx).ListSettingsClientOperations(ctx, storedb.ListSettingsClientOperationsParams{
			ClientID: id, ID: before, Limit: int64(limit + 1),
		})
		return err
	})
	if err != nil {
		return Page[Operation]{}, err
	}
	items := []Operation{}
	for _, row := range rows {
		op, err := operationFromJob(row)
		if err != nil {
			return Page[Operation]{}, err
		}
		items = append(items, op)
	}
	page := Page[Operation]{Items: items, Changed: true}
	if len(items) > limit {
		page.Items = items[:limit]
		page.NextCursor = items[limit-1].ID
	}
	// Refused attempts have no durable row; surface this process's ledger
	// at the head of the first page so a refusal is reconstructable.
	if before == int64(1)<<62 {
		s.mu.Lock()
		var head []Operation
		for i := len(s.refused) - 1; i >= 0 && len(head) < limit; i-- {
			if s.refused[i].ResourceID == id {
				head = append(head, s.refused[i])
			}
		}
		s.mu.Unlock()
		if len(head) > 0 {
			merged := append(head, page.Items...)
			page.Items = merged[:min(len(merged), limit)]
			page.Total = len(head) + len(items)
		}
	}
	return page, nil
}
