// Package settings is the authorized backend-schema settings layer: it
// projects one admitted resource owner's field inventory into a typed form
// schema, saves through the owner's own transaction participant with CAS,
// and reconstructs the outcome (committed, refused, unknown, reconciled)
// without ever projecting a secret value.
package settings

import (
	"errors"
	"fmt"

	"github.com/ViktorsBaikers/Boxset/internal/client"
)

// KindClient is the first admitted settings resource kind: the original
// download-client configuration owner.
const KindClient = "client"

// GroupDownloaders is the settings group that owns client resources.
const GroupDownloaders = "downloaders"

// Entry origins a client save may arrive from. The hint is canonicalized
// against the resource; any other value is refused before acceptance.
const (
	OriginSettingsDownloaders = "settings.downloaders"
	OriginWizardDownloader    = "wizard.downloader"
)

// Groups are the eight settings groups in display order. Only downloaders
// carries a resource in this slice; the others stay visible and empty.
var Groups = []string{
	"libraries", "quality", "sources", GroupDownloaders,
	"lists", "connections", "users_access", "general",
}

var (
	// ErrUnsupported names a field or resource the typed grammar cannot
	// represent losslessly. It is never a silent drop or a text fallback.
	ErrUnsupported = errors.New("settings: schema_unsupported")
	// ErrFieldInvalid names a submitted value that does not match its
	// admitted field kind, range or action.
	ErrFieldInvalid = errors.New("settings: field_invalid")
	// ErrNotFound names an unknown settings resource or operation.
	ErrNotFound = errors.New("settings: resource_not_found")
)

// Field is one admitted settings field in the generic grammar.
type Field struct {
	ID       string
	Kind     string // boolean|string|integer|enum|secret
	Required bool
	Nullable bool
	ReadOnly bool
	Secret   bool
	MaxBytes int
	Unit     string // none|count|port
	Minimum  string
	Maximum  string
	Options  []string
}

// Schema is the complete admitted field inventory of one resource.
type Schema struct {
	ID           string
	Revision     int64
	Digest       string
	ProviderKind string
	ResourceKind string
	Group        string
	Fields       []Field
}

// Value is one submitted field value. Bool carries boolean values, Value
// carries string/integer/enum canonical text, Action carries secret writes.
type Value struct {
	FieldID string
	Kind    string // boolean|string|integer|enum|secret|null
	Value   string
	Bool    *bool
	Action  string // keep|replace|clear for secret fields
}

// SafeValue is one projected non-secret value. Null is explicit for a
// nullable field with no stored value; secret fields never appear here.
type SafeValue struct {
	FieldID string
	Kind    string
	Value   string
	Bool    *bool
	Null    bool
}

// SecretState reports only presence of a credential field.
type SecretState struct {
	FieldID      string
	Configured   bool
	NeedsReentry bool
}

// Snapshot is the current authorized projection of one resource.
type Snapshot struct {
	Kind           string
	ID             string
	Revision       int64
	SchemaID       string
	SchemaRevision int64
	Values         []SafeValue
	SecretStates   []SecretState
}

// Resource is one catalog entry.
type Resource struct {
	Kind     string
	ID       string
	SchemaID string
	Revision int64
	State    string // configured|empty|denied|unavailable|partial
}

// serverFields are the client owner's own top-level configuration fields.
// priority/originPort bind their owner ranges; tlsPinSPKI is projected as a
// secret write because its value is never read back.
var serverFields = []Field{
	{ID: "name", Kind: "string", Required: true, MaxBytes: 256},
	{ID: "enabled", Kind: "boolean"},
	{ID: "priority", Kind: "integer", Minimum: "1", Maximum: "1000", Unit: "count"},
	{ID: "originScheme", Kind: "enum", Required: true, Options: []string{"http", "https"}},
	{ID: "originHost", Kind: "string", Required: true, MaxBytes: 255},
	{ID: "originPort", Kind: "integer", Required: true, Minimum: "1", Maximum: "65535", Unit: "port"},
	{ID: "tlsPinSPKI", Kind: "secret", Secret: true, MaxBytes: 4096},
}

func fieldByID(fields []Field, id string) (Field, bool) {
	for _, f := range fields {
		if f.ID == id {
			return f, true
		}
	}
	return Field{}, false
}

// schemaFromOwner maps the client participant's admitted inventory onto the
// generic grammar. An owner type with no lossless generic kind refuses the
// whole schema instead of dropping the field.
func schemaFromOwner(owner client.ConfigSchema, resourceID string) (Schema, error) {
	fields := make([]Field, 0, len(serverFields)+len(owner.Fields))
	fields = append(fields, serverFields...)
	for _, f := range owner.Fields {
		g := Field{ID: f.Field, Required: f.Required, Nullable: f.Nullable, ReadOnly: f.ReadOnly, Secret: f.Secret, MaxBytes: f.MaxLength, Unit: "none"}
		switch {
		case f.Secret:
			g.Kind = "secret"
		case f.Type == "boolean":
			g.Kind = "boolean"
		case f.Type == "text":
			g.Kind = "string"
		default:
			return Schema{}, fmt.Errorf("%w: field %s type %s", ErrUnsupported, f.Field, f.Type)
		}
		fields = append(fields, g)
	}
	return Schema{
		ID:           owner.ID + ":" + resourceID,
		Revision:     owner.Revision,
		Digest:       owner.Digest,
		ProviderKind: owner.ID,
		ResourceKind: KindClient,
		Group:        GroupDownloaders,
		Fields:       fields,
	}, nil
}

func snapshotFrom(cfg client.ClientConfig, owner client.ConfigSchema, schema Schema) Snapshot {
	values := []SafeValue{
		{FieldID: "name", Kind: "string", Value: cfg.Name},
		{FieldID: "enabled", Kind: "boolean", Bool: new(cfg.Enabled)},
		{FieldID: "priority", Kind: "integer", Value: fmt.Sprint(cfg.Priority)},
		{FieldID: "originScheme", Kind: "enum", Value: cfg.OriginScheme},
		{FieldID: "originHost", Kind: "string", Value: cfg.OriginHost},
		{FieldID: "originPort", Kind: "integer", Value: fmt.Sprint(cfg.OriginPort)},
		{FieldID: "category", Kind: "string", Value: cfg.Category},
	}
	for _, f := range owner.Fields {
		if f.Secret || f.Field == "category" {
			continue
		}
		if f.Field == "removeCompletedDownloads" || f.Field == "removeFailedDownloads" {
			var p *bool
			if f.Field == "removeCompletedDownloads" {
				p = cfg.RemoveCompletedDownloads
			} else {
				p = cfg.RemoveFailedDownloads
			}
			if p == nil {
				values = append(values, SafeValue{FieldID: f.Field, Kind: "boolean", Null: true})
			} else {
				values = append(values, SafeValue{FieldID: f.Field, Kind: "boolean", Bool: new(*p)})
			}
			continue
		}
		if raw, ok := cfg.Settings[f.Field]; ok {
			if f.Type == "boolean" {
				values = append(values, SafeValue{FieldID: f.Field, Kind: "boolean", Bool: new(raw == "true")})
			} else {
				values = append(values, SafeValue{FieldID: f.Field, Kind: "string", Value: raw})
			}
		}
	}
	configured := map[string]bool{}
	for _, binding := range cfg.Credentials {
		configured[binding.Field] = true
	}
	states := []SecretState{{FieldID: "tlsPinSPKI", Configured: cfg.TLSPinSPKI != "", NeedsReentry: cfg.TLSPinSPKI == ""}}
	for _, f := range owner.Fields {
		if f.Secret {
			states = append(states, SecretState{FieldID: f.Field, Configured: configured[f.Field], NeedsReentry: !configured[f.Field]})
		}
	}
	return Snapshot{
		Kind: KindClient, ID: cfg.ID, Revision: cfg.Revision,
		SchemaID: schema.ID, SchemaRevision: schema.Revision,
		Values: values, SecretStates: states,
	}
}
