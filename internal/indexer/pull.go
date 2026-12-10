package indexer

// The Prowlarr pull surface: one bounded, version-qualified inventory read, a
// typed preview of the managed field changes it would make, and an apply that
// commits exactly that reviewed plan through the configured-source writer.
// The manager is read, never written: this owner does not discover, push or
// auto-correct an external manager.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// PullSchemaRevision is the preview/apply contract this build understands. A
// stored or submitted preview at another revision is refused, never guessed.
const PullSchemaRevision int64 = 1

const (
	// pullPreviewPage bounds one preview page of field changes. A larger plan
	// pages through a digest-bound cursor instead of returning an unbounded body.
	pullPreviewPage = 500
	// pullCursorDigest is the digest prefix a cursor binds to.
	pullCursorDigest = 16
	// pullInventoryPage is one Prowlarr answer's document cap.
	pullInventoryPage = 4 << 20
	// pullInventoryRows bounds one manager inventory before planning.
	pullInventoryRows = 1000
)

// ErrPullConflict is a pull whose reviewed manager, local or schema revision is
// no longer current. It is a bounded visible conflict; the caller must preview
// again instead of retrying a corrective write.
var ErrPullConflict = errors.New("indexer: pull_conflict")

// PullPreviewInput is one bounded inventory read at a stable cursor.
type PullPreviewInput struct {
	BaseURL string
	APIKey  string
	Cursor  string
}

// PullFieldChange is one reviewed field of one source. Current and Next are
// display text only; a secret Next is always masked.
type PullFieldChange struct {
	SourceKey  string   `json:"sourceKey"`
	SourceID   SourceID `json:"sourceId,omitempty"`
	SourceName string   `json:"sourceName"`
	Field      string   `json:"field"`
	Action     string   `json:"action"`
	Current    string   `json:"current,omitempty"`
	Next       string   `json:"next,omitempty"`
	Secret     bool     `json:"secret,omitempty"`
}

// PullSkip is one manager row the reviewed contract cannot apply, with the
// explicit reason. It is never silently dropped or corrected.
type PullSkip struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// PullPreview is the reviewed plan. ID and Digest are the same content digest
// for now; both are carried so a caller binds the reviewed identity explicitly.
type PullPreview struct {
	ID              string            `json:"id"`
	Digest          string            `json:"digest"`
	ManagerRevision string            `json:"managerRevision"`
	LocalRevision   string            `json:"localRevision"`
	SchemaRevision  int64             `json:"schemaRevision"`
	TargetCount     int               `json:"targetCount"`
	TargetRevision  string            `json:"targetRevision"`
	Cursor          string            `json:"cursor,omitempty"`
	Total           int               `json:"total"`
	Actionable      int               `json:"actionable"`
	Changes         []PullFieldChange `json:"changes"`
	Skipped         []PullSkip        `json:"skipped,omitempty"`
}

// PullApplyInput is the exact reviewed request. It never carries field values
// or a secret: the manager is read again and the plan is rebuilt.
type PullApplyInput struct {
	BaseURL         string
	APIKey          string
	PreviewID       string
	Digest          string
	ManagerRevision string
	LocalRevision   string
	SchemaRevision  int64
	TargetCount     int
	TargetRevision  string
}

// PullApplyResult names what the reviewed request committed and what it left
// untouched. Created IDs are internal bookkeeping for the event publication.
type PullApplyResult struct {
	Applied   int        `json:"applied"`
	Unchanged int        `json:"unchanged"`
	Stopped   int        `json:"stopped"`
	Sources   []Indexer  `json:"sources"`
	Created   []SourceID `json:"-"`
	Written   []SourceID `json:"-"`
}

// pullRow is one admitted Prowlarr inventory row. Fields keep their wire value
// so an unsupported option is visible to the planner instead of coerced.
type pullRow struct {
	Name           string      `json:"name"`
	Implementation string      `json:"implementation"`
	Fields         []pullField `json:"fields"`
}

type pullField struct {
	Name  string `json:"name"`
	Value any    `json:"value"`
}

// pullTarget is one source the reviewed plan would create or edit.
type pullTarget struct {
	Row     *storedb.IndexerConfig
	View    Indexer
	Save    SaveInput
	Changes []PullFieldChange
	Changed bool
	Stopped bool
}

// PullPreview reads one bounded manager inventory and returns the reviewed plan
// at cursor. A stale cursor is a conflict, not a silently different page.
func (s *Source) PullPreview(ctx context.Context, in PullPreviewInput) (PullPreview, error) {
	rows, err := s.fetchPullInventory(ctx, in.BaseURL, in.APIKey)
	if err != nil {
		return PullPreview{}, err
	}
	managerRevision := pullInventoryRevision(rows)
	var targets []pullTarget
	var skipped []PullSkip
	var localRevision string
	if err := s.db.Read(ctx, func(tx *sql.Tx) error {
		targets, skipped, localRevision, err = s.pullPlan(ctx, tx, rows)
		return err
	}); err != nil {
		return PullPreview{}, err
	}
	digest := pullPlanDigest(targets, skipped)
	changes := pullChanges(targets)
	offset, err := pullCursorOffset(in.Cursor, digest, len(changes))
	if err != nil {
		return PullPreview{}, err
	}
	end := offset + pullPreviewPage
	if end > len(changes) {
		end = len(changes)
	}
	next := ""
	if end < len(changes) {
		next = pullCursor(digest, end)
	}
	return PullPreview{
		ID: digest, Digest: digest, ManagerRevision: managerRevision,
		LocalRevision: localRevision, SchemaRevision: PullSchemaRevision,
		TargetCount: len(targets), TargetRevision: pullTargetIdentity(targets),
		Cursor: next, Total: len(changes), Actionable: pullActionable(targets),
		Changes: changes[offset:end], Skipped: skipped,
	}, nil
}

// PullApply commits the reviewed plan through the same configured-source writer
// in one transaction. The manager is read again and its revision must match the
// reviewed one. A local or schema change is a conflict unless the target state
// already converged, so a lost response can be retried once without a new write.
func (s *Source) PullApply(ctx context.Context, in PullApplyInput) (PullApplyResult, error) {
	if in.PreviewID == "" || in.PreviewID != in.Digest {
		return PullApplyResult{}, fmt.Errorf("%w: reviewed identity", ErrInvalidInput)
	}
	if in.SchemaRevision != PullSchemaRevision {
		return PullApplyResult{}, ErrPullConflict
	}
	rows, err := s.fetchPullInventory(ctx, in.BaseURL, in.APIKey)
	if err != nil {
		return PullApplyResult{}, err
	}
	if pullInventoryRevision(rows) != in.ManagerRevision {
		return PullApplyResult{}, ErrPullConflict
	}
	var out PullApplyResult
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		if err := s.checkAuthorize(ctx, tx); err != nil {
			return err
		}
		out = PullApplyResult{Sources: []Indexer{}}
		targets, skipped, localRevision, err := s.pullPlan(ctx, tx, rows)
		if err != nil {
			return err
		}
		if len(targets) != in.TargetCount || pullTargetIdentity(targets) != in.TargetRevision {
			// A reviewed source vanished or was replaced by a skip. Refuse rather
			// than converging on a smaller plan than the operator reviewed.
			return ErrPullConflict
		}
		if pullPlanDigest(targets, skipped) != in.Digest {
			// A plan computed from the same manager answer can differ only when the
			// local rows changed. If every target is already in its reviewed state,
			// the request converged (a retried or lost response) and commits nothing.
			if !pullConverged(targets) {
				return ErrPullConflict
			}
			out.Unchanged = len(targets)
			for _, target := range targets {
				out.Sources = append(out.Sources, target.View)
			}
			return nil
		}
		if !pullConverged(targets) && localRevision != in.LocalRevision {
			return ErrPullConflict
		}
		for _, target := range targets {
			if !target.Changed {
				if target.Row != nil {
					out.Unchanged++
					out.Sources = append(out.Sources, target.View)
				}
				continue
			}
			saved, err := s.saveTx(ctx, tx, target.Save)
			if err != nil {
				return err
			}
			out.Applied++
			out.Written = append(out.Written, saved.ID)
			if target.Stopped {
				out.Stopped++
			}
			if target.Row == nil {
				out.Created = append(out.Created, saved.ID)
			}
			out.Sources = append(out.Sources, saved)
		}
		return nil
	})
	if err != nil {
		return PullApplyResult{}, err
	}
	return out, nil
}

// pullConverged reports whether every reviewed target already holds its managed
// values. A new target is never converged.
func pullConverged(targets []pullTarget) bool {
	for _, target := range targets {
		if target.Changed {
			return false
		}
	}
	return true
}

// fetchPullInventory reads one bounded manager inventory. Only GET is used.
func (s *Source) fetchPullInventory(ctx context.Context, baseURL, apiKey string) ([]pullRow, error) {
	if baseURL == "" || apiKey == "" {
		return nil, ErrPullFailed
	}
	parsed, err := url.Parse(strings.TrimRight(baseURL, "/"))
	if err != nil || parsed.Host == "" {
		return nil, ErrPullFailed
	}
	origin, _, _, err := originOf(storedb.IndexerConfig{BaseUrl: baseURL})
	if err != nil {
		return nil, ErrPullFailed
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/") + "/api/v1/indexer"
	parsed.RawQuery = ""
	parsed.Fragment = ""
	key := []byte(apiKey)
	credentialIdentity := sha256.Sum256(key)
	op := outbound.Op{
		Name: "indexer.pull", Target: &outbound.Target{ID: "prowlarr", Origin: origin, Private: privateHost(origin.Host), Credential: &outbound.Credential{
			Header: "X-Api-Key", Value: func(context.Context) ([]byte, error) { return key, nil },
		}},
		Method: "GET", URL: parsed, Safe: true,
		CredentialIdentity: hex.EncodeToString(credentialIdentity[:8]),
	}
	response, err := s.client.Do(ctx, op, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrPullFailed, err)
	}
	if response.Status < 200 || response.Status > 299 {
		return nil, fmt.Errorf("%w: status %d", ErrPullFailed, response.Status)
	}
	if len(response.Body) > pullInventoryPage {
		return nil, fmt.Errorf("%w: body too large", ErrPullFailed)
	}
	var rows []pullRow
	if err := json.Unmarshal([]byte(response.Body), &rows); err != nil {
		return nil, fmt.Errorf("%w: indexers malformed", ErrPullFailed)
	}
	if len(rows) > pullInventoryRows {
		return nil, fmt.Errorf("%w: indexers over limit", ErrPullFailed)
	}
	return rows, nil
}

// pullInventoryRevision binds the preview to one exact manager answer, including
// fields this build does not manage, so a later manager change is visible.
func pullInventoryRevision(rows []pullRow) string {
	type wireField struct {
		Name  string `json:"name"`
		Value string `json:"value"`
		Kind  string `json:"kind"`
	}
	type wireRow struct {
		Name           string      `json:"name"`
		Implementation string      `json:"implementation"`
		Fields         []wireField `json:"fields"`
	}
	canon := make([]wireRow, 0, len(rows))
	for _, row := range rows {
		fields := make([]wireField, 0, len(row.Fields))
		for _, field := range row.Fields {
			value, kind := pullWireValue(field.Value)
			fields = append(fields, wireField{Name: strings.ToLower(field.Name), Value: value, Kind: kind})
		}
		sort.Slice(fields, func(i, j int) bool {
			if fields[i].Name != fields[j].Name {
				return fields[i].Name < fields[j].Name
			}
			return fields[i].Value < fields[j].Value
		})
		canon = append(canon, wireRow{Name: row.Name, Implementation: row.Implementation, Fields: fields})
	}
	sort.Slice(canon, func(i, j int) bool {
		if canon[i].Name != canon[j].Name {
			return canon[i].Name < canon[j].Name
		}
		return canon[i].Implementation < canon[j].Implementation
	})
	body, _ := json.Marshal(canon)
	return pullDigest(body)
}

// pullWireValue is one field's stable wire text and kind. A non-scalar managed
// value stays a distinct kind so the planner can refuse it explicitly.
func pullWireValue(value any) (string, string) {
	switch typed := value.(type) {
	case string:
		return typed, "string"
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64), "number"
	case bool:
		return strconv.FormatBool(typed), "boolean"
	case nil:
		return "", "null"
	default:
		body, _ := json.Marshal(typed)
		return string(body), "other"
	}
}

// pullPlan maps one manager inventory onto the local sources. Managed fields are
// name, kind, baseUrl, apiPath and the apiKey replacement; every other local
// field is retained from the stored row. Rows this build cannot apply are
// returned as explicit skips.
func (s *Source) pullPlan(ctx context.Context, tx *sql.Tx, rows []pullRow) ([]pullTarget, []PullSkip, string, error) {
	q := storedb.New(tx)
	local, err := q.ListIndexers(ctx)
	if err != nil {
		return nil, nil, "", err
	}
	localRevision := pullLocalRevision(local)
	byName := make(map[string]storedb.IndexerConfig, len(local))
	byKey := make(map[string]storedb.IndexerConfig, len(local))
	for _, row := range local {
		byName[row.Name] = row
		byKey[row.Key] = row
	}
	sorted := append([]pullRow(nil), rows...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	targets := make([]pullTarget, 0, len(sorted))
	skipped := make([]PullSkip, 0)
	seen := make(map[string]struct{}, len(sorted))
	plannedKeys := make(map[string]struct{}, len(sorted))
	for _, row := range sorted {
		name := strings.TrimSpace(row.Name)
		if name == "" {
			skipped = append(skipped, pullSkip(row.Name, "name_missing"))
			continue
		}
		if _, ok := seen[name]; ok {
			skipped = append(skipped, pullSkip(name, "duplicate_name"))
			continue
		}
		seen[name] = struct{}{}
		kind := strings.ToLower(strings.TrimSpace(row.Implementation))
		if kind != "newznab" && kind != "torznab" {
			skipped = append(skipped, pullSkip(name, "kind_unsupported"))
			continue
		}
		baseURL, baseOK := row.scalar("baseUrl")
		apiPath, pathOK := row.scalar("apiPath")
		apiKey, keyOK := row.scalar("apiKey")
		if !baseOK || !pathOK || !keyOK {
			skipped = append(skipped, pullSkip(name, "field_unsupported"))
			continue
		}
		baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
		if baseURL == "" {
			skipped = append(skipped, pullSkip(name, "base_url_missing"))
			continue
		}
		apiPath = normalizePath(strings.TrimSpace(apiPath))
		secret := strings.TrimSpace(apiKey)
		localRow, exists := byName[name]
		var target pullTarget
		if exists {
			view, err := s.view(ctx, tx, localRow)
			if err != nil {
				return nil, nil, "", err
			}
			target.Row = &localRow
			target.View = view
			target.Save = SaveInput{
				ID: SourceID(localRow.ID), Key: localRow.Key, Name: name, Kind: kind,
				BaseURL: baseURL, APIPath: apiPath, Enabled: localRow.Enabled == 1,
				APILimit: uint32(localRow.ApiLimit), APIWindowSeconds: uint32(localRow.ApiWindowS),
				GrabLimit: uint32(localRow.GrabLimit), GrabWindowSeconds: uint32(localRow.GrabWindowS),
				ExpectedRevision: localRow.ConfigRevision,
			}
			if pullSecretReplacement(secret) {
				target.Save.APIKey = secret
				// An unchanged manager key is not a replacement, so the preview
				// does not claim a write the writer would treat as no-op.
				if current, err := s.readKey(ctx, tx, localRow); err == nil && current == secret {
					target.Save.APIKey = ""
				}
			}
		} else {
			key := pullKey(name, baseURL)
			if other, ok := byKey[key]; ok && other.Name != name {
				skipped = append(skipped, pullSkip(name, "key_conflict"))
				continue
			}
			if _, ok := plannedKeys[key]; ok {
				skipped = append(skipped, pullSkip(name, "key_conflict"))
				continue
			}
			plannedKeys[key] = struct{}{}
			if !pullSecretReplacement(secret) {
				reason := "secret_missing"
				if pullMaskedSecret(secret) {
					reason = "secret_masked"
				}
				skipped = append(skipped, pullSkip(name, reason))
				continue
			}
			target.Save = SaveInput{
				Key: key, Name: name, Kind: kind, BaseURL: baseURL, APIPath: apiPath,
				APIKey: secret, Enabled: false, APILimit: 1, APIWindowSeconds: 60,
				GrabLimit: 1, GrabWindowSeconds: 60,
			}
		}
		if err := validateSave(target.Save); err != nil {
			skipped = append(skipped, pullSkip(name, "source_invalid"))
			continue
		}
		if exists {
			target.Changed = pullConfigChanged(localRow, target.Save)
			if target.Changed && localRow.Enabled == 1 {
				target.Save.Enabled = false
				target.Stopped = true
			}
		} else {
			target.Changed = true
		}
		target.Changes = pullTargetChanges(target)
		targets = append(targets, target)
	}
	return targets, skipped, localRevision, nil
}

// scalar returns one manager field's text and whether its value is admitted.
func (r pullRow) scalar(name string) (string, bool) {
	for _, field := range r.Fields {
		if !strings.EqualFold(field.Name, name) {
			continue
		}
		switch value := field.Value.(type) {
		case string:
			return value, true
		case float64:
			return strconv.FormatFloat(value, 'f', -1, 64), true
		case bool:
			return strconv.FormatBool(value), true
		case nil:
			return "", true
		default:
			return "", false
		}
	}
	return "", true
}

// pullSkip bounds a skip name to the public source-name limit.
func pullSkip(name, reason string) PullSkip {
	runes := []rune(name)
	if len(runes) > 256 {
		name = string(runes[:256])
	}
	return PullSkip{Name: name, Reason: reason}
}

// pullConfigChanged is the writer's own unchanged comparison before a target is
// marked as a write. An unchanged secret was already cleared from the target.
func pullConfigChanged(row storedb.IndexerConfig, save SaveInput) bool {
	if row.Name != save.Name || row.Kind != save.Kind ||
		strings.TrimRight(row.BaseUrl, "/") != strings.TrimRight(save.BaseURL, "/") ||
		row.ApiPath != normalizePath(save.APIPath) || save.APIKey != "" {
		return true
	}
	return uint32(row.ApiLimit) != save.APILimit ||
		uint32(row.ApiWindowS) != save.APIWindowSeconds ||
		uint32(row.GrabLimit) != save.GrabLimit ||
		uint32(row.GrabWindowS) != save.GrabWindowSeconds
}

// pullTargetChanges is the reviewed field list for one target. Unmanaged local
// fields are shown as retained; a configuration change is shown as the local
// stop it causes so the operator sees why the source becomes disabled.
func pullTargetChanges(target pullTarget) []PullFieldChange {
	changes := make([]PullFieldChange, 0, 11)
	sourceKey := target.Save.Key
	sourceID := sourceID(target.Row)
	name := target.Save.Name
	appendField := func(field, action, current, next string, secret bool) {
		changes = append(changes, PullFieldChange{
			SourceKey: sourceKey, SourceID: sourceID, SourceName: name,
			Field: field, Action: action, Current: current, Next: next, Secret: secret,
		})
	}
	addManaged := func(field, value string) {
		currentValue, action := "", "add"
		if target.Row != nil {
			currentValue, action = pullLocalField(*target.Row, target.View, field), "retain"
			if currentValue != value {
				action = "set"
			}
		}
		appendField(field, action, currentValue, value, false)
	}
	addManaged("name", target.Save.Name)
	addManaged("kind", target.Save.Kind)
	addManaged("baseUrl", target.Save.BaseURL)
	addManaged("apiPath", target.Save.APIPath)
	if target.Save.APIKey == "" {
		appendField("apiKey", "retain", target.View.Masked, target.View.Masked, true)
	} else if target.Row == nil {
		appendField("apiKey", "add", "", "••••", true)
	} else {
		appendField("apiKey", "set", target.View.Masked, "••••", true)
	}
	if target.Row == nil {
		return changes
	}
	row := *target.Row
	enabled := pullBool(row.Enabled == 1)
	appendField("enabled", "retain", enabled, enabled, false)
	if target.Stopped {
		changes[len(changes)-1] = PullFieldChange{
			SourceKey: sourceKey, SourceID: sourceID, SourceName: name,
			Field: "enabled", Action: "stop", Current: pullBool(true), Next: pullBool(false),
		}
	}
	for _, field := range []string{"priority", "apiLimit", "apiWindowSeconds", "grabLimit", "grabWindowSeconds"} {
		value := pullLocalField(row, target.View, field)
		appendField(field, "retain", value, value, false)
	}
	return changes
}

func sourceID(row *storedb.IndexerConfig) SourceID {
	if row == nil {
		return 0
	}
	return SourceID(row.ID)
}

func pullBool(value bool) string {
	if value {
		return "true"
	}
	return "false"
}

func pullLocalField(row storedb.IndexerConfig, view Indexer, field string) string {
	switch field {
	case "name":
		return row.Name
	case "kind":
		return row.Kind
	case "baseUrl":
		return row.BaseUrl
	case "apiPath":
		return row.ApiPath
	case "apiKey":
		return view.Masked
	case "enabled":
		return pullBool(row.Enabled == 1)
	case "priority":
		return strconv.FormatInt(row.Priority, 10)
	case "apiLimit":
		return strconv.FormatInt(row.ApiLimit, 10)
	case "apiWindowSeconds":
		return strconv.FormatInt(row.ApiWindowS, 10)
	case "grabLimit":
		return strconv.FormatInt(row.GrabLimit, 10)
	case "grabWindowSeconds":
		return strconv.FormatInt(row.GrabWindowS, 10)
	}
	return ""
}

func pullSecretReplacement(value string) bool {
	return value != "" && !pullMaskedSecret(value)
}

func pullMaskedSecret(value string) bool {
	return strings.ContainsAny(value, "*•")
}

// pullActionable counts the reviewed fields that would change the source,
// separate from retained local fields that are shown for review only.
func pullActionable(targets []pullTarget) int {
	count := 0
	for _, target := range targets {
		for _, change := range target.Changes {
			if change.Action != "retain" {
				count++
			}
		}
	}
	return count
}

// pullTargetIdentity binds the reviewed target set so a competing delete cannot
// silently converge on a smaller plan.
func pullTargetIdentity(targets []pullTarget) string {
	type wire struct {
		Key  string `json:"key"`
		Name string `json:"name"`
	}
	items := make([]wire, 0, len(targets))
	for _, target := range targets {
		items = append(items, wire{Key: target.Save.Key, Name: target.Save.Name})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Key != items[j].Key {
			return items[i].Key < items[j].Key
		}
		return items[i].Name < items[j].Name
	})
	body, _ := json.Marshal(items)
	return pullDigest(body)
}

// pullChanges flattens targets in their reviewed order.
func pullChanges(targets []pullTarget) []PullFieldChange {
	out := make([]PullFieldChange, 0, len(targets)*5)
	for _, target := range targets {
		out = append(out, target.Changes...)
	}
	return out
}

// pullLocalRevision binds the plan to the exact local rows it reviewed,
// including the sealed secret identity and every unmanaged field.
func pullLocalRevision(rows []storedb.IndexerConfig) string {
	body, _ := json.Marshal(rows)
	return pullDigest(body)
}

// pullPlanDigest binds the reviewed manager revision, schema and target field
// changes. It excludes the local revision so a lost-response retry can compare
// the already-converged target before deciding the request is stale.
func pullPlanDigest(targets []pullTarget, skipped []PullSkip) string {
	type wireChange struct {
		SourceKey string `json:"sourceKey"`
		SourceID  int64  `json:"sourceId,omitempty"`
		Field     string `json:"field"`
		Action    string `json:"action"`
		Current   string `json:"current,omitempty"`
		Next      string `json:"next,omitempty"`
		Secret    bool   `json:"secret,omitempty"`
	}
	type wireTarget struct {
		Key     string       `json:"key"`
		Name    string       `json:"name"`
		Kind    string       `json:"kind"`
		BaseURL string       `json:"baseUrl"`
		APIPath string       `json:"apiPath"`
		Changed bool         `json:"changed"`
		Fields  []wireChange `json:"fields"`
	}
	type wire struct {
		SchemaRevision int64        `json:"schemaRevision"`
		Targets        []wireTarget `json:"targets"`
		Skipped        []PullSkip   `json:"skipped"`
	}
	plan := wire{SchemaRevision: PullSchemaRevision, Skipped: skipped}
	for _, target := range targets {
		entry := wireTarget{
			Key: target.Save.Key, Name: target.Save.Name, Kind: target.Save.Kind,
			BaseURL: target.Save.BaseURL, APIPath: target.Save.APIPath, Changed: target.Changed,
		}
		for _, change := range target.Changes {
			entry.Fields = append(entry.Fields, wireChange{
				SourceKey: change.SourceKey, SourceID: int64(change.SourceID),
				Field: change.Field, Action: change.Action, Current: change.Current,
				Next: change.Next, Secret: change.Secret,
			})
		}
		plan.Targets = append(plan.Targets, entry)
	}
	body, _ := json.Marshal(plan)
	return pullDigest(body)
}

func pullDigest(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// pullCursor binds the next page to the digest it was reviewed at.
func pullCursor(digest string, offset int) string {
	return digest[:pullCursorDigest] + ":" + strconv.Itoa(offset)
}

// pullCursorOffset validates a cursor against the current reviewed digest.
func pullCursorOffset(cursor, digest string, total int) (int, error) {
	if cursor == "" {
		return 0, nil
	}
	parts := strings.Split(cursor, ":")
	if len(parts) != 2 || parts[0] != digest[:pullCursorDigest] {
		return 0, ErrPullConflict
	}
	offset, err := strconv.Atoi(parts[1])
	if err != nil || offset < 0 || offset > total {
		return 0, ErrPullConflict
	}
	return offset, nil
}
