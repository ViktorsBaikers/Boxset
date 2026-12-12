package interop

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/connections"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/store"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

var (
	ErrInvalid    = errors.New("interop_invalid")
	ErrNotFound   = errors.New("interop_not_found")
	ErrConflict   = errors.New("interop_conflict")
	ErrUnavailable = errors.New("interop_unavailable")
	ErrUnsupported = errors.New("interop_unsupported")
)

// Reason is a fixed safe code with no input echo.
type Reason struct {
	Code string `json:"code"`
}

// SourceKey names one source entity. Identity only; never a title or path.
type SourceKey struct {
	InstanceID string `json:"instanceId,omitempty"`
	Entity     string `json:"entity"`
	SourceID   string `json:"sourceId"`
}

type InstanceRef struct {
	ID                string  `json:"id"`
	Revision          string  `json:"revision"`
	Family            string  `json:"family"`
	IncarnationState  string  `json:"incarnationState"`
	SourceIncarnation *string `json:"sourceIncarnation,omitempty"`
}

type InteropConnectionCreate struct {
	RequestID        string `json:"requestId"`
	Label            string `json:"label"`
	URL              string `json:"url"`
	APIKey           string `json:"apiKey"`
	ExpectedRevision *int64 `json:"expectedRevision,omitempty"`
}

type ConnectionMeta struct {
	ID                    string      `json:"id"`
	Revision              string      `json:"revision"`
	Label                 string      `json:"label"`
	RedactedOrigin        string      `json:"redactedOrigin"`
	CredentialConfigured  bool        `json:"credentialConfigured"`
	Profile               *ProfileRef `json:"profile,omitempty"`
	State                 string      `json:"state"` // untested|supported|unsupported|auth_required|unavailable
	Reason                *string     `json:"reason,omitempty"`
}

type PageQuery struct {
	Limit  int     `json:"limit,omitempty"`
	Cursor *string `json:"cursor,omitempty"`
}

type ConnectionPage struct {
	Items      []ConnectionMeta `json:"items"`
	NextCursor *string          `json:"nextCursor,omitempty"`
	Revision   string           `json:"revision"`
}

type SecretChoice struct {
	Key    string `json:"key"`
	Choice string `json:"choice"` // import|skip
}

// SourceInput is the closed api|copy union. Copy selection is owned by the
// copied-input slice; this slice refuses the copy branch explicitly.
type SourceInput struct {
	ConnectionID          *string `json:"connectionId,omitempty"`
	ExpectedConfigRevision *int64  `json:"expectedConfigRevision,omitempty"`
	InputID               *string `json:"inputId,omitempty"`
	ExpectedDigest        *string `json:"expectedDigest,omitempty"`
	ProfileID             *string `json:"profileId,omitempty"`
}

type TrialInput struct {
	TitleSourceID     string   `json:"titleSourceId"`
	EpisodeSourceIDs  []string `json:"episodeSourceIds,omitempty"`
	FileSourceIDs     []string `json:"fileSourceIds,omitempty"`
	SlotID            *string  `json:"slotId,omitempty"`
}

type SelectionInput struct {
	Source         SourceInput    `json:"source"`
	Entities       []string       `json:"entities"`
	IncludeHistory bool           `json:"includeHistory,omitempty"`
	HistoryMonths  *int           `json:"historyMonths,omitempty"`
	Trial          *TrialInput    `json:"trial,omitempty"`
	SecretChoices  []SecretChoice `json:"secretChoices,omitempty"`
}

type ScopeCount struct {
	Entity string `json:"entity"`
	Count  string `json:"count"`
}

type ImportCounts struct {
	Selected         string `json:"selected"`
	Preserve         string `json:"preserve"`
	Skip             string `json:"skip"`
	Conflict         string `json:"conflict"`
	UnmappedProfiles string `json:"unmappedProfiles"`
	MissingPaths     string `json:"missingPaths"`
	Unsupported      string `json:"unsupported"`
}

type ImportIssue struct {
	SourceKey SourceKey `json:"sourceKey"`
	Kind      string    `json:"kind"`
	FieldID   *string   `json:"fieldId,omitempty"`
	Reason    Reason    `json:"reason"`
}

type Attestation struct {
	ID              string `json:"id"`
	Revision        string `json:"revision"`
	At              string `json:"at"`
	ScopeDigest     string `json:"scopeDigest"`
	Statement       string `json:"statement"`
}

type ImportReport struct {
	ID             string       `json:"id"`
	Revision       string       `json:"revision"`
	Source         InstanceRef  `json:"source"`
	Profile        ProfileRef   `json:"profile"`
	ObservedAt     string       `json:"observedAt"`
	Checked        []ScopeCount `json:"checked"`
	Excluded       []ScopeCount `json:"excluded"`
	Unknown        []ScopeCount `json:"unknown"`
	Counts         ImportCounts `json:"counts"`
	Issues         []ImportIssue `json:"issues"`
	Completeness   string       `json:"completeness"` // complete|partial|unknown
	SourceDigest   string       `json:"sourceDigest"`
	TargetRevision string       `json:"targetRevision"`
	ExpiresAt      string       `json:"expiresAt"`
	Phase          string       `json:"phase"`
	Attestation    *Attestation `json:"attestation,omitempty"`
	Trial          *TrialInput  `json:"trial,omitempty"`
	HistoryMonths  int          `json:"historyMonths"`
}

// Service is the source-inspection composition over the installation store,
// the shared outbound client and the sealed-secret owner. It writes no
// source and no media; its only durable effects are its own snapshots,
// entity observations and sealed preview rows.
type Service struct {
	DB        *store.DB
	Secrets   *secret.Store
	HTTP      *outbound.Client
	Forbidden []string
	// Authorize rechecks the caller's right inside a write transaction.
	// Nil skips the recheck (unit compositions without a principal).
	Authorize func(ctx context.Context, tx *sql.Tx, right string) error
	// Now reads the service clock; nil means the process clock.
	Now func() time.Time
	// NewFetcher builds the GET-only transport for one probed or stored
	// connection. Nil builds the production outbound fetcher.
	NewFetcher func(base string, target *outbound.Target, apiKey func(context.Context) ([]byte, error)) Fetcher
	// Record, when set, receives bounded diagnostics at implemented seams.
	Record func(Record)
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) authorize(ctx context.Context, tx *sql.Tx, right string) error {
	if s.Authorize != nil {
		return s.Authorize(ctx, tx, right)
	}
	return nil
}

func (s *Service) emit(boundary, outcome, reason, effect string, seq uint64) {
	if s.Record == nil {
		return
	}
	_ = ValidateEmitMap(ImplementedBoundaries)
	s.Record(Record{
		SchemaVersion: 1, BoundaryID: boundary, Outcome: outcome,
		ReasonFamily: SanitizeReason(reason), EffectState: effect,
		Decision: boundaryDecisions[boundary], Sequence: seq,
		ObservedAt: s.now().UTC().Format(time.RFC3339),
	})
}

func (s *Service) fetcher(base string, target *outbound.Target, apiKey func(context.Context) ([]byte, error)) Fetcher {
	if s.NewFetcher != nil {
		return s.NewFetcher(base, target, apiKey)
	}
	if s.HTTP == nil {
		return nil
	}
	t := *target
	if apiKey != nil {
		t.Credential = &outbound.Credential{
			Header: "X-Api-Key",
			Value: func(ctx context.Context) ([]byte, error) {
				return apiKey(ctx)
			},
		}
	}
	return &HTTPFetcher{Client: s.HTTP, Target: &t, Base: base, Name: "interop"}
}

type connRecord struct {
	SnapshotID int64       `json:"snapshotId"`
	InstanceID string      `json:"instanceId"`
	Label      string      `json:"label"`
	URL        string      `json:"url"` // canonical server-only; never returned raw
	Scheme     string      `json:"scheme"`
	Host       string      `json:"host"`
	Port       int         `json:"port"`
	SecretID   int64       `json:"secretId,omitempty"`
	State      string      `json:"state"`
	Profile    *ProfileRef `json:"profile,omitempty"`
	RequestID  string      `json:"requestId"`
	PayloadDigest string   `json:"payloadDigest"`
	CreatedAt  int64       `json:"createdAt"`
}

func (r connRecord) meta() ConnectionMeta {
	origin := r.Scheme + "://" + r.Host
	if (r.Scheme == "https" && r.Port != 443) || (r.Scheme == "http" && r.Port != 80) {
		origin += ":" + strconv.Itoa(r.Port)
	}
	m := ConnectionMeta{
		ID: strconv.FormatInt(r.SnapshotID, 10), Revision: "1",
		Label: r.Label, RedactedOrigin: origin,
		CredentialConfigured: r.SecretID > 0,
		Profile: r.Profile, State: r.State,
	}
	return m
}

func payloadDigest(in InteropConnectionCreate, canonicalURL string) string {
	h := sha256.Sum256([]byte(in.RequestID + "\x00" + in.Label + "\x00" + canonicalURL + "\x00" + in.APIKey))
	return hex.EncodeToString(h[:])
}

func validRequestID(s string) bool {
	if len(s) != 32 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// InteropConnect validates an origin, probes it GET-only, seals the
// credential and persists the connection observation. A replay of the same
// request returns the stored observation; a changed payload conflicts.
func (s *Service) InteropConnect(ctx context.Context, _ auth.Actor, in InteropConnectionCreate) (ConnectionMeta, error) {
	if s.DB == nil || s.Secrets == nil {
		return ConnectionMeta{}, ErrUnavailable
	}
	if !validRequestID(in.RequestID) || in.Label == "" || len(in.Label) > 80 || len(in.APIKey) > 512 {
		return ConnectionMeta{}, ErrInvalid
	}
	target, err := connections.Validate(in.URL, true, "", s.Forbidden)
	if err != nil {
		return ConnectionMeta{}, ErrInvalid
	}
	// Replay probe before any network: same request, same canonical payload.
	digest := payloadDigest(in, target.URL)
	instanceID := "conn-" + digest[:16]
	if existing, err := s.findConnection(ctx, instanceID); err == nil && existing != nil {
		s.emit(BoundarySourceRead, "success", "replay", "not_started", 1)
		if existing.PayloadDigest != digest {
			return ConnectionMeta{}, ErrConflict
		}
		return existing.meta(), nil
	}
	// Probe outside any transaction, GET-only by construction.
	ot := &outbound.Target{ID: instanceID, Origin: target.Origin, Private: true}
	f := s.fetcher(target.URL, ot, func(context.Context) ([]byte, error) {
		return []byte(in.APIKey), nil
	})
	profile, state, reason := ProfileRef{}, "unavailable", "source_unavailable"
	if f != nil {
		p, _, perr := DetectProfile(ctx, f)
		switch perr {
		case nil:
			profile, state, reason = p, "supported", ""
		default:
			var sf *SourceFailure
			if errors.As(perr, &sf) {
				switch sf.Reason {
				case "source_unsupported":
					state, reason = "unsupported", sf.Reason
				case "source_auth_required":
					state, reason = "auth_required", sf.Reason
				default:
					reason = sf.Reason
				}
				s.emit(sf.Boundary, "rejected", sf.Reason, "not_started", 1)
			}
		}
	}
	var meta ConnectionMeta
	err = s.DB.Write(ctx, func(tx *sql.Tx) error {
		if err := s.authorize(ctx, tx, auth.RightProvidersManage); err != nil {
			return err
		}
		q := storedb.New(tx)
		now := s.now().UTC().Unix()
		snap, err := q.InsertInteropSnapshot(ctx, storedb.InsertInteropSnapshotParams{
			Revision: 1, InstanceID: instanceID, GroupCode: "library",
			ProfileID: sql.NullString{}, ProfileRevision: sql.NullInt64{},
			ScopeDigest: digest, ContentDigest: digest, ObservedAt: now,
			Completeness: "partial", State: "staging", RowCount: 1, EncodedBytes: 0,
			OriginOperationID: sql.NullInt64{}, OriginBaselineDigest: sql.NullString{},
			OriginSide: "remote",
		})
		if err != nil {
			return err
		}
		var secretID int64
		if in.APIKey != "" {
			secretID, err = s.sealCredential(ctx, tx, snap.ID, in.APIKey)
			if err != nil {
				return err
			}
		}
		rec := connRecord{
			SnapshotID: snap.ID, InstanceID: instanceID, Label: in.Label,
			URL: target.URL, Scheme: target.Origin.Scheme, Host: target.Origin.Host,
			Port: target.Origin.Port, SecretID: secretID, State: state,
			RequestID: in.RequestID, PayloadDigest: digest, CreatedAt: now,
		}
		if state == "supported" {
			p := profile
			rec.Profile = &p
		}
		raw, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		if err := q.InsertInteropSnapshotItem(ctx, storedb.InsertInteropSnapshotItemParams{
			SnapshotID: snap.ID, Ordinal: 0, EntityKind: "library", SourceID: "connection",
			IdentityDigest: digest, TypedObservation: string(raw), ObservationDigest: digestOf(raw),
		}); err != nil {
			return err
		}
		meta = rec.meta()
		if reason != "" {
			r := reason
			meta.Reason = &r
		}
		return nil
	})
	if err != nil {
		return ConnectionMeta{}, err
	}
	return meta, nil
}

func (s *Service) sealCredential(ctx context.Context, tx *sql.Tx, connID int64, plaintext string) (int64, error) {
	q := storedb.New(tx)
	purpose := fmt.Sprintf("interop-connection/%d", connID)
	secretID, err := secret.NextID(ctx, tx)
	if err != nil {
		return 0, err
	}
	keyID, err := q.GetInstallationKey(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		minted, _, merr := s.Secrets.MintKey()
		if merr != nil {
			return 0, merr
		}
		keyID = minted
		if err := q.SetInstallationKey(ctx, keyID); err != nil {
			return 0, err
		}
	} else if err != nil {
		return 0, err
	}
	keyBytes, err := s.Secrets.ReadKey(keyID)
	if err != nil {
		return 0, err
	}
	nonce, ciphertext, err := secret.Seal(keyBytes, secretID, 1, purpose, []byte(plaintext))
	if err != nil {
		return 0, err
	}
	if err := q.InsertSecretVersion(ctx, storedb.InsertSecretVersionParams{
		ID: secretID, Version: 1, Purpose: purpose, KeyID: keyID,
		Nonce: nonce, Ciphertext: ciphertext, IsCurrent: 1, UpdatedAt: s.now().UTC().Unix(),
	}); err != nil {
		return 0, err
	}
	return secretID, nil
}

func (s *Service) openCredential(secretID int64, purpose string) ([]byte, error) {
	var row storedb.GetCurrentSecretRow
	err := s.DB.Read(context.Background(), func(tx *sql.Tx) error {
		var err error
		row, err = storedb.New(tx).GetCurrentSecret(context.Background(), secretID)
		return err
	})
	if err != nil {
		return nil, err
	}
	if row.Purpose != purpose {
		return nil, ErrConflict
	}
	keyBytes, err := s.Secrets.ReadKey(row.KeyID)
	if err != nil {
		return nil, err
	}
	return secret.Open(keyBytes, row.ID, row.Version, row.Purpose, row.Nonce, row.Ciphertext)
}

func (s *Service) findConnection(ctx context.Context, instanceID string) (*connRecord, error) {
	var rec *connRecord
	err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		rows, err := tx.QueryContext(ctx, `SELECT s.id, i.typed_observation FROM interop_snapshot s
			JOIN interop_snapshot_item i ON i.snapshot_id = s.id
			WHERE s.instance_id = ? AND s.group_code = 'library' AND i.source_id = 'connection'`, instanceID)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		if !rows.Next() {
			return sql.ErrNoRows
		}
		var id int64
		var raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return err
		}
		var r connRecord
		if err := json.Unmarshal([]byte(raw), &r); err != nil {
			return err
		}
		_ = q
		rec = &r
		return nil
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return rec, err
}

func (s *Service) loadConnection(ctx context.Context, id string) (*connRecord, error) {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil || n < 1 {
		return nil, ErrInvalid
	}
	var rec *connRecord
	err = s.DB.Read(ctx, func(tx *sql.Tx) error {
		row := tx.QueryRowContext(ctx, `SELECT i.typed_observation FROM interop_snapshot s
			JOIN interop_snapshot_item i ON i.snapshot_id = s.id
			WHERE s.id = ? AND s.group_code = 'library' AND i.source_id = 'connection'`, n)
		var raw string
		if err := row.Scan(&raw); err != nil {
			return err
		}
		var r connRecord
		if err := json.Unmarshal([]byte(raw), &r); err != nil {
			return err
		}
		rec = &r
		return nil
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return rec, err
}

// InteropConnections pages connection observations under the caller's right.
func (s *Service) InteropConnections(ctx context.Context, _ auth.Actor, q PageQuery) (ConnectionPage, error) {
	if s.DB == nil {
		return ConnectionPage{}, ErrUnavailable
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		return ConnectionPage{}, ErrInvalid
	}
	var after int64
	if q.Cursor != nil && *q.Cursor != "" {
		n, err := strconv.ParseInt(*q.Cursor, 10, 64)
		if err != nil || n < 0 {
			return ConnectionPage{}, ErrInvalid
		}
		after = n
	}
	var items []ConnectionMeta
	var next *string
	err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		if err := s.authorize(ctx, tx, auth.RightProvidersManage); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT i.typed_observation FROM interop_snapshot s
			JOIN interop_snapshot_item i ON i.snapshot_id = s.id
			WHERE s.group_code = 'library' AND i.source_id = 'connection' AND s.id > ?
			ORDER BY s.id LIMIT ?`, after, limit+1)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var raw string
			if err := rows.Scan(&raw); err != nil {
				return err
			}
			var r connRecord
			if err := json.Unmarshal([]byte(raw), &r); err != nil {
				return err
			}
			items = append(items, r.meta())
		}
		return rows.Err()
	})
	if err != nil {
		return ConnectionPage{}, err
	}
	if len(items) > limit {
		last := items[limit-1].ID
		next = &last
		items = items[:limit]
	}
	if items == nil {
		items = []ConnectionMeta{}
	}
	return ConnectionPage{Items: items, NextCursor: next, Revision: strconv.FormatInt(after, 10)}, nil
}

func validateSelection(in SelectionInput) (historyMonths int, trialTitles map[string]bool, err error) {
	historyMonths = 12
	if in.HistoryMonths != nil {
		if *in.HistoryMonths < 1 || *in.HistoryMonths > 120 {
			return 0, nil, ErrInvalid
		}
		historyMonths = *in.HistoryMonths
	}
	if len(in.Entities) == 0 || len(in.Entities) > 16 {
		return 0, nil, ErrInvalid
	}
	seen := map[string]bool{}
	for _, e := range in.Entities {
		if !entityAllowed(e) || seen[e] {
			return 0, nil, ErrInvalid
		}
		seen[e] = true
	}
	if in.Trial != nil {
		if in.Trial.TitleSourceID == "" || len(in.Trial.EpisodeSourceIDs) > 500 || len(in.Trial.FileSourceIDs) > 500 {
			return 0, nil, ErrInvalid
		}
		trialTitles = map[string]bool{in.Trial.TitleSourceID: true}
	}
	// Closed union: exactly the api branch in this slice.
	if in.Source.ConnectionID == nil || *in.Source.ConnectionID == "" {
		return 0, nil, ErrInvalid
	}
	if in.Source.InputID != nil || in.Source.ExpectedDigest != nil || in.Source.ProfileID != nil {
		return 0, nil, ErrUnsupported
	}
	for _, sc := range in.SecretChoices {
		if sc.Choice != "import" && sc.Choice != "skip" || len(sc.Key) > 128 {
			return 0, nil, ErrInvalid
		}
	}
	return historyMonths, trialTitles, nil
}

// InteropPreview fetches the selected source GET-only, builds the bounded
// report and seals it with its private snapshot. It imports nothing.
func (s *Service) InteropPreview(ctx context.Context, actor auth.Actor, in SelectionInput) (ImportReport, error) {
	if s.DB == nil || s.Secrets == nil {
		return ImportReport{}, ErrUnavailable
	}
	historyMonths, trialTitles, err := validateSelection(in)
	if err != nil {
		return ImportReport{}, err
	}
	rec, err := s.loadConnection(ctx, *in.Source.ConnectionID)
	if err != nil {
		return ImportReport{}, err
	}
	if rec.State != "supported" || rec.Profile == nil {
		return ImportReport{}, ErrUnsupported
	}
	profile := *rec.Profile
	var apiKeyFn func(context.Context) ([]byte, error)
	if rec.SecretID > 0 {
		id, purpose := rec.SecretID, fmt.Sprintf("interop-connection/%d", rec.SnapshotID)
		apiKeyFn = func(context.Context) ([]byte, error) { return s.openCredential(id, purpose) }
	}
	ot := &outbound.Target{ID: rec.InstanceID, Origin: outbound.Origin{Scheme: rec.Scheme, Host: rec.Host, Port: rec.Port}, Private: true}
	f := s.fetcher(rec.URL, ot, apiKeyFn)
	if f == nil {
		return ImportReport{}, ErrUnavailable
	}
	now := s.now().UTC()
	evidenceDigest := digestOf([]byte(rec.InstanceID + "|" + profile.ID + "|" + profile.AppBuild))
	// Fetch outside any transaction.
	listPath := "/api/v3/movie"
	if profile.Family == "series" {
		listPath = "/api/v3/series"
	}
	body, err := readSource(ctx, f, listPath)
	if err != nil {
		return ImportReport{}, err
	}
	titles, dupIssues, srcDigest, err := decodeTitles(body, profile.Family, evidenceDigest)
	if err != nil {
		s.emit(BoundarySourceDecode, "rejected", "source_invalid", "not_started", 1)
		return ImportReport{}, err
	}
	// Series file paths come from the episode-file list; a title without a
	// file is a missing path, never an invented one.
	fileTitles := map[string]bool{}
	if profile.Family == "series" {
		fb, ferr := readSource(ctx, f, "/api/v3/episodefile")
		if ferr == nil {
			var files []struct {
				SeriesID *int64 `json:"seriesId"`
			}
			if jerr := decodeSource(fb, &files); jerr == nil {
				for _, fl := range files {
					if fl.SeriesID != nil {
						fileTitles[strconv.FormatInt(*fl.SeriesID, 10)] = true
					}
				}
			}
		}
	}
	profiles := map[string]bool{}
	if pb, perr := readSource(ctx, f, "/api/v3/qualityprofile"); perr == nil {
		if m, merr := decodeNamedIDs(pb); merr == nil {
			profiles = m
		}
	}
	tags := map[string]bool{}
	if tb, terr := readSource(ctx, f, "/api/v3/tag"); terr == nil {
		if m, merr := decodeNamedIDs(tb); merr == nil {
			tags = m
		}
	}
	inst := InstanceRef{
		ID: rec.InstanceID, Revision: "1", Family: profile.Family,
		IncarnationState: "observed", SourceIncarnation: &evidenceDigest,
	}
	issues := append([]ImportIssue{}, dupIssues...)
	counts := ImportCounts{}
	var kept []TitleObservation
	for _, t := range titles {
		if trialTitles != nil && !trialTitles[t.SourceID] {
			continue
		}
		kept = append(kept, t)
		hasPath := t.HasFilePath || fileTitles[t.SourceID]
		key := SourceKey{InstanceID: rec.InstanceID, Entity: "library", SourceID: t.SourceID}
		if t.ProfileID != "" && len(profiles) > 0 && !profiles[t.ProfileID] {
			issues = append(issues, ImportIssue{SourceKey: key, Kind: "unmapped_profile", Reason: Reason{Code: "unmapped_profile"}})
			counts.UnmappedProfiles = inc(counts.UnmappedProfiles)
		}
		if !hasPath {
			issues = append(issues, ImportIssue{SourceKey: key, Kind: "missing_path", Reason: Reason{Code: "missing_path"}})
			counts.MissingPaths = inc(counts.MissingPaths)
		}
		for _, tag := range t.TagIDs {
			if len(tags) > 0 && !tags[tag] {
				issues = append(issues, ImportIssue{SourceKey: key, Kind: "unmapped_profile", FieldID: new("tagIds"), Reason: Reason{Code: "unmapped_tag"}})
			}
		}
	}
	counts.Selected = strconv.Itoa(len(kept))
	counts.Preserve = counts.Selected
	counts.Conflict = strconv.Itoa(len(dupIssues))
	if counts.UnmappedProfiles == "" { counts.UnmappedProfiles = "0" }
	if counts.MissingPaths == "" { counts.MissingPaths = "0" }
	if counts.Skip == "" { counts.Skip = "0" }
	if counts.Unsupported == "" { counts.Unsupported = "0" }
	checked := []ScopeCount{}
	excluded := []ScopeCount{}
	unknown := []ScopeCount{{Entity: "history", Count: "0"}}
	selected := map[string]bool{}
	for _, e := range in.Entities { selected[e] = true }
	for _, e := range EntityKinds {
		switch {
		case selected[e] && e == "library":
			checked = append(checked, ScopeCount{Entity: e, Count: strconv.Itoa(len(kept))})
		case selected[e] && e == "quality_profiles":
			checked = append(checked, ScopeCount{Entity: e, Count: strconv.Itoa(len(profiles))})
		case selected[e] && e == "tags":
			checked = append(checked, ScopeCount{Entity: e, Count: strconv.Itoa(len(tags))})
		case selected[e] && e == "history":
			// History rows are observed by the history slice, not claimed.
		case selected[e]:
			unknown = append(unknown, ScopeCount{Entity: e, Count: "0"})
		default:
			excluded = append(excluded, ScopeCount{Entity: e, Count: "0"})
		}
	}
	for _, g := range ExcludedGroups {
		excluded = append(excluded, ScopeCount{Entity: g, Count: "0"})
	}
	sort.Slice(issues, func(i, j int) bool {
		if issues[i].SourceKey.SourceID != issues[j].SourceKey.SourceID {
			return issues[i].SourceKey.SourceID < issues[j].SourceKey.SourceID
		}
		return issues[i].Kind < issues[j].Kind
	})
	if len(issues) > 500 {
		issues = issues[:500]
	}
	if issues == nil {
		issues = []ImportIssue{}
	}
	completeness := "complete"
	if len(profiles) == 0 || len(tags) == 0 {
		completeness = "partial"
	}
	report := ImportReport{
		Source: inst, Profile: profile,
		ObservedAt: now.Format(time.RFC3339),
		Checked: checked, Excluded: excluded, Unknown: unknown,
		Counts: counts, Issues: issues, Completeness: completeness,
		SourceDigest: srcDigest, TargetRevision: "0",
		ExpiresAt: now.Add(15 * time.Minute).Format(time.RFC3339),
		Phase: "preview", Trial: in.Trial, HistoryMonths: historyMonths,
	}
	// Persist snapshot items + entity observations + sealed preview in one
	// writer transaction. No network or filesystem wait holds it.
	subjectDigest := digestOf([]byte(fmt.Sprintf("%#v", actor)))
	err = s.DB.Write(ctx, func(tx *sql.Tx) error {
		if err := s.authorize(ctx, tx, auth.RightLibraryManage); err != nil {
			return err
		}
		q := storedb.New(tx)
		var snapRevision int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(revision), 0) + 1 FROM interop_snapshot WHERE instance_id = ? AND group_code = 'library'`, rec.InstanceID).Scan(&snapRevision); err != nil {
			return err
		}
		snap, err := q.InsertInteropSnapshot(ctx, storedb.InsertInteropSnapshotParams{
			Revision: snapRevision, InstanceID: rec.InstanceID, GroupCode: "library",
			ProfileID: sql.NullString{String: profile.ID, Valid: true},
			ProfileRevision: sql.NullInt64{Int64: 1, Valid: true},
			ScopeDigest: srcDigest, ContentDigest: srcDigest, ObservedAt: now.Unix(),
			Completeness: completeness, State: "staging", RowCount: int64(len(kept)),
			EncodedBytes: int64(len(body)),
			OriginOperationID: sql.NullInt64{}, OriginBaselineDigest: sql.NullString{},
			OriginSide: "remote",
		})
		if err != nil {
			return err
		}
		for i, t := range kept {
			raw, err := json.Marshal(t)
			if err != nil {
				return err
			}
			if err := q.InsertInteropSnapshotItem(ctx, storedb.InsertInteropSnapshotItemParams{
				SnapshotID: snap.ID, Ordinal: int64(i), EntityKind: "library",
				SourceID: t.SourceID, IdentityDigest: digestOf([]byte(rec.InstanceID + "|library|" + t.SourceID)),
				TypedObservation: string(raw), ObservationDigest: digestOf(raw),
			}); err != nil {
				return err
			}
			// Observation binding only: no canonical mapping is asserted.
			if _, err := q.InsertInteropEntity(ctx, storedb.InsertInteropEntityParams{
				Revision: 1, InstanceID: rec.InstanceID, EntityKind: "library",
				SourceID: t.SourceID,
				IdentityDigest: digestOf([]byte(rec.InstanceID + "|library|" + t.SourceID)),
				CanonicalNamespace: sql.NullString{}, CanonicalID: sql.NullString{},
				SourceIncarnationDigest: sql.NullString{String: evidenceDigest, Valid: true},
				Disposition: "review",
				ProfileID: sql.NullString{String: profile.ID, Valid: true},
				ProfileRevision: sql.NullInt64{Int64: 1, Valid: true},
				EvidenceDigest: evidenceDigest,
			}); err != nil {
				// Re-preview of the same source converges on the stored row.
				if _, ferr := q.FindInteropEntityBySource(ctx, storedb.FindInteropEntityBySourceParams{
					InstanceID: rec.InstanceID, EntityKind: "library", SourceID: t.SourceID,
				}); ferr != nil {
					return err
				}
			}
			_ = strings.TrimSpace
		}
		reportRaw, err := json.Marshal(report)
		if err != nil {
			return err
		}
		reportDigest := digestOf(reportRaw)
		preview, err := q.InsertInteropPreview(ctx, storedb.InsertInteropPreviewParams{
			Revision: 1, SubjectDigest: subjectDigest, Kind: "import",
			InstanceID: rec.InstanceID,
			SnapshotID: sql.NullInt64{Int64: snap.ID, Valid: true},
			SelectionID: sql.NullInt64{}, SelectionRevision: sql.NullInt64{},
			SelectionDigest: sql.NullString{},
			SourceDigest: srcDigest,
			TargetFenceID: "installation", TargetFenceRevision: 0,
			TargetFenceDigest: digestOf([]byte("installation")),
			ConfigRevision: 0, ReportDigest: reportDigest,
			ExpiresAt: now.Add(15 * time.Minute).Unix(), State: "draft",
		})
		if err != nil {
			return err
		}
		if _, err := q.SealInteropSnapshot(ctx, storedb.SealInteropSnapshotParams{
			ContentDigest: srcDigest, RowCount: int64(len(kept)),
			EncodedBytes: int64(len(body)), ID: snap.ID, Revision: snapRevision,
		}); err != nil {
			return err
		}
		if _, err := q.SealInteropPreview(ctx, storedb.SealInteropPreviewParams{ID: preview.ID, Revision: 1}); err != nil {
			return err
		}
		report.ID = strconv.FormatInt(preview.ID, 10)
		report.Revision = "2"
		return nil
	})
	if err != nil {
		return ImportReport{}, err
	}
	return report, nil
}

func inc(s string) string {
	if s == "" {
		return "1"
	}
	n, _ := strconv.Atoi(s)
	return strconv.Itoa(n + 1)
}

