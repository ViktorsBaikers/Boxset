package library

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
)

// A reviewed mapping stays inspectable for this long. Expiry never restages
// work; it only refuses the stale preview.
const (
	mappingPreviewTTL    = 15 * time.Minute
	maxMappingEntries    = 500
	maxMappingRestages   = 3
	mappingPrepareAction = "series_mapping.prepare"
	mappingApplyAction   = "series_mapping.apply"
)

// Mapping errors keep the distinct refusal classes the reviewed mapping exposes.
var (
	// ErrMappingNotFound: no such preparation operation, or it belongs to another
	// title. The two are deliberately indistinguishable.
	ErrMappingNotFound = errors.New("library: mapping not found")
	// ErrMappingNotReady: the preparation is still pending, running or reconciling.
	ErrMappingNotReady = errors.New("library: mapping preview not ready")
	// ErrMappingConflict: the operation failed or needs review, a proposal needs a
	// decision, a recut is unresolved, or the fixed restage bound is reached.
	ErrMappingConflict = errors.New("library: mapping conflict")
	// ErrMappingStale: the preview expired or its source/authority/mapping revision
	// moved. Nothing was activated.
	ErrMappingStale = errors.New("library: mapping preview stale")
	// ErrMappingForbidden: the caller holds no current mapping management right.
	ErrMappingForbidden = errors.New("library: mapping forbidden")
)

// Mapping decisions of one reviewed entry.
const (
	MappingDecisionPending = "pending"
	MappingDecisionRetain  = "retain"
	MappingDecisionAccept  = "accept"
	MappingDecisionReject  = "reject"
)

// Mapping equivalence classes. Only a matched entry with unchanged coordinates
// is descriptive_only; a moved or ambiguous recut stays unknown.
const (
	MappingEquivalenceDescriptiveOnly = "descriptive_only"
	MappingEquivalenceKnownWhole      = "known_whole"
	MappingEquivalenceUnknown         = "unknown"
)

// MappingPrincipal is the already-resolved subject a mapping operation runs for.
// The composition confirms it; an anonymous or unprivileged principal is
// refused before any relation lookup.
type MappingPrincipal struct {
	Subject string
	Manage  bool
}

func (p MappingPrincipal) allowed() bool { return p.Subject != "" && p.Manage }

func (p MappingPrincipal) readable() bool { return p.Subject != "" }

// MappingReleaseIdentity is one namespaced provider fact of the retained
// release that names the source being mapped. It is the downward projection of
// the canonical Release.ProviderIdentities; Library never imports the indexer.
type MappingReleaseIdentity struct {
	Namespace string
	State     string
	Value     string
	Source    string
}

// MappingRelease is the retained release evidence that selects the title and
// provider namespace a reviewed mapping must agree with.
type MappingRelease struct {
	Ref        string
	Title      string
	Identities []MappingReleaseIdentity
}

// MappingEvidence is the retained evidence of one proposed correspondence.
type MappingEvidence struct {
	Provider    string         `json:"provider"`
	ProviderID  string         `json:"providerId"`
	Season      int            `json:"season"`
	Number      int            `json:"number"`
	EpisodeIDs  []int64        `json:"episodeIds,omitempty"`
	Equivalence string         `json:"equivalence"`
	Source      SourceEvidence `json:"source"`
}

// MappingEntry is one proposed correspondence with its persisted decision.
type MappingEntry struct {
	ID          int64
	Ordinal     int
	Disposition string
	Provider    string
	ProviderID  string
	Season      int
	Number      int
	EpisodeIDs  []int64
	Equivalence string
	Evidence    SourceEvidence
	Decision    string
}

// MappingPage selects one bounded keyset page of proposed entries.
type MappingPage struct {
	Limit        int
	AfterEntryID int64
}

// MappingPreview is one independently identified reviewed preview.
type MappingPreview struct {
	ID                    int64
	Revision              int64
	TitleID               int64
	BaseAuthorityRevision int64
	BaseMappingRevision   int64
	SourceDigest          string
	Active                bool
	ExpiresAt             int64
	Matched               int
	New                   int
	Ambiguous             int
	Removed               int
	Items                 []MappingEntry
	Next                  *MappingPage
}

// MappingOperation is the stored progress of one preparation or activation.
type MappingOperation struct {
	ID        int64
	Revision  int64
	Action    string
	State     string
	Applied   int64
	Total     int64
	Reason    string
	CreatedAt int64
}

// MappingPreparation is one committed preparation: its exact operation and the
// preview the same transaction made visible.
type MappingPreparation struct {
	Operation MappingOperation
	Preview   MappingPreview
}

// PrepareMappingRequest is one reviewed correspondence preparation. The
// observation is the decoded target source; the retained release must name the
// same canonical title through an already verified, currently eligible link.
type PrepareMappingRequest struct {
	TitleID          int64
	Release          MappingRelease
	Observation      CatalogueObservation
	ExpectedRevision int64
	RequestID        string
}

// MappingDecisionInput is one accepted entry decision.
type MappingDecisionInput struct {
	EntryID  int64
	Decision string
}

// PrepareMapping writes one complete preview atomically: the proposal entries,
// the succeeded preparation operation and their exact relation commit together.
func (l *Library) PrepareMapping(ctx context.Context, req PrepareMappingRequest) (MappingPreparation, error) {
	if req.TitleID < 1 {
		return MappingPreparation{}, invalid("title", "must be positive")
	}
	if req.RequestID == "" || len(req.RequestID) > 128 {
		return MappingPreparation{}, invalid("request_id", "must be 1-128 bytes")
	}
	if req.Release.Ref == "" {
		return MappingPreparation{}, fmt.Errorf("%w: release reference", ErrMappingConflict)
	}
	if err := validateMappingRelease(req.Release); err != nil {
		return MappingPreparation{}, err
	}
	var out MappingPreparation
	err := l.db.Write(ctx, func(tx *sql.Tx) error {
		if err := l.authorize(ctx, tx); err != nil {
			return err
		}
		if err := mappingTitle(ctx, tx, req.TitleID); err != nil {
			return err
		}
		authority, err := loadMappingAuthority(ctx, tx, req.TitleID)
		if err != nil {
			return err
		}
		if req.Observation.Series.Provider != authority.Provider ||
			req.Observation.RequestedOrder != authority.Order {
			return fmt.Errorf("%w: observation does not answer the established authority", ErrMappingConflict)
		}
		if req.ExpectedRevision > 0 && req.ExpectedRevision != authority.Revision {
			return fmt.Errorf("%w: authority revision %d, expected %d", ErrMappingStale, authority.Revision, req.ExpectedRevision)
		}
		var seriesLink int
		if err := tx.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM series_provider_link
			WHERE title_id = ? AND provider = ? AND provider_id = ?
			  AND eligibility = 'current' AND verified_at IS NOT NULL
			  AND origin IN ('source', 'independent')
			  AND admission_ref IS NOT NULL AND admission_revision IS NOT NULL
			  AND configuration_revision IS NOT NULL`,
			req.TitleID, authority.Provider, req.Observation.Series.ID).Scan(&seriesLink); err != nil {
			return err
		}
		if seriesLink == 0 {
			return fmt.Errorf("%w: observation series is not linked to this title", ErrMappingConflict)
		}
		if err := resolveMappingRelease(ctx, tx, req.TitleID, req.Release); err != nil {
			return err
		}
		snapshot, err := storedSeriesSnapshot(ctx, tx, req.TitleID)
		if err != nil {
			return err
		}
		proposal, err := PrepareSeriesCatalogue(ctx, req.Observation, snapshot)
		if err != nil {
			return err
		}
		if proposal.Admission == AdmissionUnsupported {
			return fmt.Errorf("%w: unsupported observation", ErrMappingConflict)
		}
		if len(proposal.Entries) > maxMappingEntries {
			return fmt.Errorf("%w: %d proposals over the page bound", ErrMappingConflict, len(proposal.Entries))
		}
		digest, err := mappingSourceDigest(req.Observation, req.Release)
		if err != nil {
			return err
		}
		if replay, found, err := replayMappingPreparation(ctx, tx, req.TitleID, req.RequestID, digest,
			len(proposal.Entries)); err != nil {
			return err
		} else if found {
			out = replay
			return nil
		}
		if restages, err := mappingRestageCount(ctx, tx, req.TitleID, digest); err != nil {
			return err
		} else if restages >= maxMappingRestages {
			return fmt.Errorf("%w: mapping restage bound reached", ErrMappingConflict)
		}
		now := time.Now().Unix()
		operationID, err := insertMappingOperation(ctx, tx, req.TitleID, mappingPrepareAction,
			int64(len(proposal.Entries)), int64(len(proposal.Entries)), req.RequestID, "", now)
		if err != nil {
			return err
		}
		var previewID int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) + 1 FROM mapping_generation`).Scan(&previewID); err != nil {
			return err
		}
		// The two namespaces are independent. Keep the first preview's id
		// distinct from the preparation operation so a caller cannot infer one
		// from the other.
		if previewID == operationID {
			previewID++
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO mapping_generation
				(id, revision, title_id, base_authority_revision, base_mapping_revision,
				 source_digest, active, prepare_operation_id)
			VALUES (?, 1, ?, ?, ?, ?, 0, ?)`,
			previewID, req.TitleID, snapshot.Revision, authority.MappingRevision, digest, operationID); err != nil {
			return err
		}
		evidence := observationEvidence(req.Observation)
		for i, entry := range proposal.Entries {
			ids := []int64(nil)
			if entry.EpisodeID > 0 {
				ids = []int64{entry.EpisodeID}
			}
			payload, err := json.Marshal(MappingEvidence{
				Provider: req.Observation.Series.Provider, ProviderID: entry.ProviderID,
				Season: entry.Season, Number: entry.Number, EpisodeIDs: ids,
				Equivalence: mappingEquivalence(entry), Source: evidence,
			})
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO mapping_entry (generation_id, generation_revision, id, ordinal, disposition, evidence)
				VALUES (?, 1, ?, ?, ?, ?)`,
				previewID, int64(i+1), i, entry.Disposition, string(payload)); err != nil {
				return err
			}
		}
		out.Operation = MappingOperation{
			ID: operationID, Revision: 1, Action: mappingPrepareAction,
			State: "succeeded", Applied: int64(len(proposal.Entries)), Total: int64(len(proposal.Entries)),
		}
		out.Preview, err = readMappingPreview(ctx, tx, previewID, 1, MappingPage{Limit: maxMappingEntries})
		return err
	})
	if err != nil {
		return MappingPreparation{}, err
	}
	return out, nil
}

// ReadMappingResult resolves one preparation operation to its exact preview. It
// never selects the latest preview, compares IDs or regenerates work.
func (l *Library) ReadMappingResult(ctx context.Context, principal MappingPrincipal, titleID, prepareOperationID int64, page MappingPage) (MappingPreview, error) {
	if !principal.readable() {
		return MappingPreview{}, ErrMappingForbidden
	}
	if titleID < 1 || prepareOperationID < 1 {
		return MappingPreview{}, ErrMappingNotFound
	}
	page, err := validateMappingPage(page)
	if err != nil {
		return MappingPreview{}, err
	}
	var preview MappingPreview
	err = l.db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		preview, err = readMappingResultTx(ctx, tx, titleID, prepareOperationID, page)
		return err
	})
	return preview, err
}

func readMappingResultTx(ctx context.Context, tx *sql.Tx, titleID, prepareOperationID int64, page MappingPage) (MappingPreview, error) {
	if err := mappingTitle(ctx, tx, titleID); err != nil {
		return MappingPreview{}, err
	}
	operation, err := loadMappingOperation(ctx, tx, titleID, prepareOperationID, mappingPrepareAction)
	if err != nil {
		return MappingPreview{}, err
	}
	if err := mappingOperationUsable(operation, time.Now().Unix()); err != nil {
		return MappingPreview{}, err
	}
	var relations int
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM mapping_generation
		WHERE title_id = ? AND prepare_operation_id = ?`,
		titleID, prepareOperationID).Scan(&relations); err != nil {
		return MappingPreview{}, err
	}
	if relations != 1 {
		return MappingPreview{}, fmt.Errorf("%w: preparation relation is not exact", ErrMappingConflict)
	}
	var previewID, revision int64
	err = tx.QueryRowContext(ctx, `
		SELECT id, revision FROM mapping_generation
		WHERE title_id = ? AND prepare_operation_id = ?`,
		titleID, prepareOperationID).Scan(&previewID, &revision)
	if errors.Is(err, sql.ErrNoRows) {
		return MappingPreview{}, fmt.Errorf("%w: preparation has no visible result", ErrMappingConflict)
	}
	if err != nil {
		return MappingPreview{}, err
	}
	return readMappingPreview(ctx, tx, previewID, revision, page)
}

// ReadMapping reads one exact preview by its own identity.
func (l *Library) ReadMapping(ctx context.Context, principal MappingPrincipal, titleID, previewID int64, page MappingPage) (MappingPreview, error) {
	if !principal.readable() {
		return MappingPreview{}, ErrMappingForbidden
	}
	if titleID < 1 || previewID < 1 {
		return MappingPreview{}, ErrMappingNotFound
	}
	page, err := validateMappingPage(page)
	if err != nil {
		return MappingPreview{}, err
	}
	var preview MappingPreview
	err = l.db.Read(ctx, func(tx *sql.Tx) error {
		if err := mappingTitle(ctx, tx, titleID); err != nil {
			return err
		}
		operation, err := loadMappingPrepForPreview(ctx, tx, titleID, previewID)
		if err != nil {
			return err
		}
		var revision int64
		if err := tx.QueryRowContext(ctx, `SELECT revision FROM mapping_generation WHERE id = ? AND title_id = ?`,
			previewID, titleID).Scan(&revision); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrMappingNotFound
			}
			return err
		}
		if err := mappingPreviewUsable(ctx, tx, titleID, previewID, revision, operation); err != nil {
			return err
		}
		preview, err = readMappingPreview(ctx, tx, previewID, revision, page)
		return err
	})
	return preview, err
}

// ReviewMapping stores the accepted decisions of one preview. Decisions are
// complete before activation; the preview itself is unchanged.
func (l *Library) ReviewMapping(ctx context.Context, principal MappingPrincipal, titleID, previewID, expectedRevision int64, decisions []MappingDecisionInput) (MappingPreview, error) {
	if !principal.allowed() {
		return MappingPreview{}, ErrMappingForbidden
	}
	if titleID < 1 || previewID < 1 {
		return MappingPreview{}, ErrMappingNotFound
	}
	if len(decisions) == 0 || len(decisions) > maxMappingEntries {
		return MappingPreview{}, invalid("decisions", "must carry 1-500 entries")
	}
	seen := make(map[int64]bool, len(decisions))
	for _, decision := range decisions {
		if decision.EntryID < 1 || seen[decision.EntryID] {
			return MappingPreview{}, invalid("decisions", "entry ids must be distinct and positive")
		}
		seen[decision.EntryID] = true
		switch decision.Decision {
		case MappingDecisionPending, MappingDecisionRetain, MappingDecisionAccept, MappingDecisionReject:
		default:
			return MappingPreview{}, invalid("decision", decision.Decision)
		}
	}
	var preview MappingPreview
	err := l.db.Write(ctx, func(tx *sql.Tx) error {
		if err := l.authorize(ctx, tx); err != nil {
			return err
		}
		if err := mappingTitle(ctx, tx, titleID); err != nil {
			return err
		}
		operation, err := loadMappingPrepForPreview(ctx, tx, titleID, previewID)
		if err != nil {
			return err
		}
		if err := mappingPreviewUsable(ctx, tx, titleID, previewID, expectedRevision, operation); err != nil {
			return err
		}
		var active int
		if err := tx.QueryRowContext(ctx, `SELECT active FROM mapping_generation WHERE id = ? AND revision = ? AND title_id = ?`,
			previewID, expectedRevision, titleID).Scan(&active); err != nil {
			return err
		}
		if active == 1 {
			return fmt.Errorf("%w: preview is already active", ErrMappingConflict)
		}
		now := time.Now().Unix()
		for _, decision := range decisions {
			res, err := tx.ExecContext(ctx, `
				INSERT INTO mapping_decision (generation_id, generation_revision, entry_id, decision, decided_at)
				VALUES (?, ?, ?, ?, ?)
				ON CONFLICT (generation_id, generation_revision, entry_id)
				DO UPDATE SET decision = excluded.decision, decided_at = excluded.decided_at`,
				previewID, expectedRevision, decision.EntryID, decision.Decision, now)
			if err != nil {
				return err
			}
			affected, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if affected == 0 {
				return fmt.Errorf("%w: entry %d", ErrMappingConflict, decision.EntryID)
			}
		}
		preview, err = readMappingPreview(ctx, tx, previewID, expectedRevision, MappingPage{Limit: maxMappingEntries})
		return err
	})
	if err != nil {
		return MappingPreview{}, err
	}
	return preview, nil
}

// ApplyMapping activates one reviewed generation with an atomic CAS over the
// established authority and mapping revisions. The prior generation stays active
// on every refusal; no canonical link is rewritten.
func (l *Library) ApplyMapping(ctx context.Context, principal MappingPrincipal, titleID, previewID, expectedRevision int64, requestID string) (MappingOperation, error) {
	if !principal.allowed() {
		return MappingOperation{}, ErrMappingForbidden
	}
	if titleID < 1 || previewID < 1 {
		return MappingOperation{}, ErrMappingNotFound
	}
	if requestID == "" || len(requestID) > 128 {
		return MappingOperation{}, invalid("request_id", "must be 1-128 bytes")
	}
	var out MappingOperation
	err := l.db.Write(ctx, func(tx *sql.Tx) error {
		if err := l.authorize(ctx, tx); err != nil {
			return err
		}
		if err := mappingTitle(ctx, tx, titleID); err != nil {
			return err
		}
		operation, err := loadMappingPrepForPreview(ctx, tx, titleID, previewID)
		if err != nil {
			return err
		}
		if err := mappingPreviewUsable(ctx, tx, titleID, previewID, expectedRevision, operation); err != nil {
			return err
		}
		entries, err := readAllMappingEntries(ctx, tx, previewID, expectedRevision)
		if err != nil {
			return err
		}
		if len(entries) == 0 {
			return fmt.Errorf("%w: empty proposal", ErrMappingConflict)
		}
		accepted := int64(0)
		for _, entry := range entries {
			if entry.Decision == MappingDecisionPending {
				return fmt.Errorf("%w: pending decision", ErrMappingConflict)
			}
			if entry.Disposition == DispositionAmbiguous && entry.Decision != MappingDecisionReject {
				return fmt.Errorf("%w: unresolved recut", ErrMappingConflict)
			}
			if entry.Decision != MappingDecisionReject {
				accepted++
			}
		}
		reason := fmt.Sprintf("mapping_apply:%d:%d", previewID, expectedRevision)
		if replay, found, err := replayMappingApply(ctx, tx, titleID, requestID, reason, int64(len(entries)), accepted); err != nil {
			return err
		} else if found {
			out = replay
			return nil
		}
		authority, err := loadMappingAuthority(ctx, tx, titleID)
		if err != nil {
			return err
		}
		var baseAuthority, baseMapping int64
		if err := tx.QueryRowContext(ctx, `
			SELECT base_authority_revision, base_mapping_revision FROM mapping_generation
			WHERE id = ? AND revision = ? AND title_id = ?`,
			previewID, expectedRevision, titleID).Scan(&baseAuthority, &baseMapping); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrMappingNotFound
			}
			return err
		}
		if baseAuthority != authority.Revision || baseMapping != authority.MappingRevision {
			return fmt.Errorf("%w: authority %d/%d, preview %d/%d", ErrMappingStale,
				authority.Revision, authority.MappingRevision, baseAuthority, baseMapping)
		}
		var activeID, activeRevision int64
		err = tx.QueryRowContext(ctx, `SELECT id, revision FROM mapping_generation WHERE title_id = ? AND active = 1`,
			titleID).Scan(&activeID, &activeRevision)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil && (activeID != previewID || activeRevision != expectedRevision) {
			if _, err := tx.ExecContext(ctx, `UPDATE mapping_generation SET active = 0 WHERE title_id = ? AND active = 1`,
				titleID); err != nil {
				return err
			}
		}
		res, err := tx.ExecContext(ctx, `
			UPDATE mapping_generation SET active = 1
			WHERE id = ? AND revision = ? AND title_id = ?
			  AND base_authority_revision = ? AND base_mapping_revision = ?`,
			previewID, expectedRevision, titleID, baseAuthority, baseMapping)
		if err != nil {
			return err
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if affected == 0 {
			return ErrMappingStale
		}
		res, err = tx.ExecContext(ctx, `
			UPDATE series_authority SET mapping_revision = mapping_revision + 1
			WHERE title_id = ? AND revision = ? AND mapping_revision = ?`,
			titleID, authority.Revision, authority.MappingRevision)
		if err != nil {
			return err
		}
		affected, err = res.RowsAffected()
		if err != nil {
			return err
		}
		if affected == 0 {
			return ErrMappingStale
		}
		now := time.Now().Unix()
		operationID, err := insertMappingOperation(ctx, tx, titleID, mappingApplyAction,
			accepted, int64(len(entries)), requestID, reason, now)
		if err != nil {
			return err
		}
		out = MappingOperation{
			ID: operationID, Revision: 1, Action: mappingApplyAction,
			State: "succeeded", Applied: accepted, Total: int64(len(entries)),
		}
		return nil
	})
	if err != nil {
		return MappingOperation{}, err
	}
	return out, nil
}

// mappingAuthority is the established authority basis a preview is prepared
// and activated against.
type mappingAuthority struct {
	Revision        int64
	Provider        string
	Order           string
	MappingRevision int64
}

func loadMappingAuthority(ctx context.Context, tx *sql.Tx, titleID int64) (mappingAuthority, error) {
	var out mappingAuthority
	var state string
	err := tx.QueryRowContext(ctx, `
		SELECT revision, state, COALESCE(selected_provider, ''), COALESCE(selected_order, ''), mapping_revision
		FROM series_authority WHERE title_id = ?`, titleID).
		Scan(&out.Revision, &state, &out.Provider, &out.Order, &out.MappingRevision)
	if errors.Is(err, sql.ErrNoRows) {
		return out, fmt.Errorf("%w: no established authority", ErrMappingConflict)
	}
	if err != nil {
		return out, err
	}
	if state != "active" || out.Provider == "" || out.Order == "" || out.Revision < 1 || out.MappingRevision < 1 {
		return out, fmt.Errorf("%w: authority is not active", ErrMappingConflict)
	}
	return out, nil
}

func mappingTitle(ctx context.Context, tx *sql.Tx, titleID int64) error {
	if err := requireSeriesTitle(ctx, tx, titleID); err != nil {
		if errors.Is(err, ErrNotFound) {
			return ErrMappingNotFound
		}
		return err
	}
	return nil
}

func requireSeriesTitle(ctx context.Context, tx *sql.Tx, titleID int64) error {
	var kind string
	err := tx.QueryRowContext(ctx, `SELECT kind FROM title WHERE id = ?`, titleID).Scan(&kind)
	if errors.Is(err, sql.ErrNoRows) {
		return notFound(err, "title "+strconv.FormatInt(titleID, 10))
	}
	if err != nil {
		return err
	}
	if kind != kindSeries {
		return fmt.Errorf("%w: title %d is not a series", ErrMappingConflict, titleID)
	}
	return nil
}

// validateMappingRelease checks the namespaced scalar shape only. It never
// upgrades a fact or fills a missing namespace.
func validateMappingRelease(release MappingRelease) error {
	seen := make(map[string]string)
	for _, identity := range release.Identities {
		namespace := strings.ToLower(strings.TrimSpace(identity.Namespace))
		switch namespace {
		case "tmdb", "tvdb", "imdb":
		default:
			return fmt.Errorf("%w: unknown identity namespace", ErrMappingConflict)
		}
		switch identity.State {
		case "unknown":
			// An unobserved namespace is absence, not a zero identity.
			continue
		case "conflict":
			return fmt.Errorf("%w: %s identity is conflicting", ErrMappingConflict, namespace)
		case "known":
		default:
			return fmt.Errorf("%w: %s identity state", ErrMappingConflict, namespace)
		}
		if identity.Source == "" {
			return fmt.Errorf("%w: %s identity has no provenance", ErrMappingConflict, namespace)
		}
		if namespace == "imdb" {
			if !isIMDBID(identity.Value) {
				return fmt.Errorf("%w: imdb identity is invalid", ErrMappingConflict)
			}
		} else if _, ok := canonicalPositive(identity.Value); !ok {
			return fmt.Errorf("%w: %s identity is invalid", ErrMappingConflict, namespace)
		}
		if previous, ok := seen[namespace]; ok && previous != identity.Value {
			return fmt.Errorf("%w: conflicting %s identities", ErrMappingConflict, namespace)
		}
		seen[namespace] = identity.Value
	}
	if len(seen) == 0 {
		return fmt.Errorf("%w: release names no provider identity", ErrMappingConflict)
	}
	return nil
}

func isIMDBID(value string) bool {
	if len(value) < 3 || value[0] != 't' || value[1] != 't' {
		return false
	}
	for i := 2; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return false
		}
	}
	return true
}

// resolveMappingRelease proves the retained release names exactly this title
// through its own namespace. A namespaced value never falls back to another
// namespace, a title string or an equal numeric id; current rights decide.
func resolveMappingRelease(ctx context.Context, tx *sql.Tx, titleID int64, release MappingRelease) error {
	resolved := false
	for _, identity := range release.Identities {
		namespace := strings.ToLower(strings.TrimSpace(identity.Namespace))
		if namespace != "tmdb" && namespace != "tvdb" {
			continue
		}
		rows, err := tx.QueryContext(ctx, `
			SELECT title_id, eligibility, verified_at, origin, admission_ref, admission_revision,
			       configuration_revision
			FROM series_provider_link
			WHERE provider = ? AND provider_id = ? ORDER BY id`, namespace, identity.Value)
		if err != nil {
			return err
		}
		found := false
		for rows.Next() {
			var linkedTitle int64
			var eligibility, origin string
			var verifiedAt, admissionRevision, configurationRevision sql.NullInt64
			var admissionRef sql.NullString
			if err := rows.Scan(&linkedTitle, &eligibility, &verifiedAt, &origin, &admissionRef,
				&admissionRevision, &configurationRevision); err != nil {
				_ = rows.Close()
				return err
			}
			if eligibility != "current" || !verifiedAt.Valid ||
				(origin != "source" && origin != "independent") ||
				!admissionRef.Valid || !admissionRevision.Valid || !configurationRevision.Valid {
				_ = rows.Close()
				return fmt.Errorf("%w: %s link is not currently admitted", ErrMappingConflict, namespace)
			}
			if linkedTitle != titleID {
				_ = rows.Close()
				return fmt.Errorf("%w: %s identity names another title", ErrMappingConflict, namespace)
			}
			found = true
			resolved = true
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if found {
			continue
		}
		// An unlinked namespace is absent evidence, not a guessed match. Another
		// corroborated namespace must still name this title.
	}
	if !resolved {
		return fmt.Errorf("%w: release names no verified tvdb or tmdb link", ErrMappingConflict)
	}
	return nil
}

func mappingSourceDigest(observation CatalogueObservation, release MappingRelease) (string, error) {
	payload, err := json.Marshal(struct {
		Observation CatalogueObservation `json:"observation"`
		Release     MappingRelease       `json:"release"`
	}{Observation: observation, Release: release})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(payload)
	return hex.EncodeToString(digest[:]), nil
}

func observationEvidence(observation CatalogueObservation) SourceEvidence {
	return observation.Evidence
}

func mappingEquivalence(entry ProposalEntry) string {
	switch entry.Disposition {
	case DispositionMatched:
		return MappingEquivalenceDescriptiveOnly
	case DispositionAmbiguous:
		return MappingEquivalenceUnknown
	default:
		return MappingEquivalenceKnownWhole
	}
}

func expired(operation MappingOperation, now int64) bool {
	return operation.CreatedAt <= 0 || now >= operation.CreatedAt+int64(mappingPreviewTTL/time.Second)
}

func insertMappingOperation(ctx context.Context, tx *sql.Tx, titleID int64, action string, applied, total int64, requestID, reason string, now int64) (int64, error) {
	var id int64
	var reasonValue any
	if reason != "" {
		reasonValue = reason
	}
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO series_operation (revision, title_id, action, state, applied, total, reason, request_id, created_at, updated_at)
		VALUES (1, ?, ?, 'succeeded', ?, ?, ?, ?, ?, ?)
		RETURNING id`,
		titleID, action, applied, total, reasonValue, requestID, now, now).Scan(&id); err != nil {
		return 0, err
	}
	return id, nil
}

func loadMappingOperation(ctx context.Context, tx *sql.Tx, titleID, operationID int64, action string) (MappingOperation, error) {
	var out MappingOperation
	var reason sql.NullString
	err := tx.QueryRowContext(ctx, `
		SELECT id, revision, action, state, applied, total, reason, created_at
		FROM series_operation WHERE id = ? AND title_id = ? AND action = ?`,
		operationID, titleID, action).
		Scan(&out.ID, &out.Revision, &out.Action, &out.State, &out.Applied, &out.Total, &reason, &out.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return out, ErrMappingNotFound
	}
	if err != nil {
		return out, err
	}
	out.Reason = reason.String
	return out, nil
}

func replayMappingPreparation(ctx context.Context, tx *sql.Tx, titleID int64, requestID, digest string, entries int) (MappingPreparation, bool, error) {
	var operationID int64
	err := tx.QueryRowContext(ctx, `
		SELECT id FROM series_operation WHERE title_id = ? AND request_id = ? AND action = ?`,
		titleID, requestID, mappingPrepareAction).Scan(&operationID)
	if errors.Is(err, sql.ErrNoRows) {
		return MappingPreparation{}, false, nil
	}
	if err != nil {
		return MappingPreparation{}, false, err
	}
	var previewID, revision int64
	var storedDigest string
	err = tx.QueryRowContext(ctx, `
		SELECT id, revision, source_digest
		FROM mapping_generation WHERE title_id = ? AND prepare_operation_id = ?`,
		titleID, operationID).Scan(&previewID, &revision, &storedDigest)
	if errors.Is(err, sql.ErrNoRows) {
		return MappingPreparation{}, false, fmt.Errorf("%w: preparation has no visible result", ErrMappingConflict)
	}
	if err != nil {
		return MappingPreparation{}, false, err
	}
	if storedDigest != digest {
		return MappingPreparation{}, false, fmt.Errorf("%w: request payload changed", ErrMappingConflict)
	}
	operation, err := loadMappingOperation(ctx, tx, titleID, operationID, mappingPrepareAction)
	if err != nil {
		return MappingPreparation{}, false, err
	}
	if operation.Total != int64(entries) {
		return MappingPreparation{}, false, fmt.Errorf("%w: request payload changed", ErrMappingConflict)
	}
	preview, err := readMappingPreview(ctx, tx, previewID, revision, MappingPage{Limit: maxMappingEntries})
	if err != nil {
		return MappingPreparation{}, false, err
	}
	return MappingPreparation{Operation: operation, Preview: preview}, true, nil
}

func replayMappingApply(ctx context.Context, tx *sql.Tx, titleID int64, requestID, reason string, total, applied int64) (MappingOperation, bool, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `
		SELECT id FROM series_operation WHERE title_id = ? AND request_id = ? AND action = ?`,
		titleID, requestID, mappingApplyAction).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return MappingOperation{}, false, nil
	}
	if err != nil {
		return MappingOperation{}, false, err
	}
	operation, err := loadMappingOperation(ctx, tx, titleID, id, mappingApplyAction)
	if err != nil {
		return MappingOperation{}, false, err
	}
	if operation.Total != total || operation.Applied != applied || operation.Reason != reason {
		return MappingOperation{}, false, fmt.Errorf("%w: request payload changed", ErrMappingConflict)
	}
	return operation, true, nil
}

func mappingRestageCount(ctx context.Context, tx *sql.Tx, titleID int64, digest string) (int, error) {
	var count int
	err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM mapping_generation g
		JOIN series_operation o ON o.id = g.prepare_operation_id AND o.title_id = g.title_id
		WHERE g.title_id = ? AND g.source_digest = ? AND o.action = ?`,
		titleID, digest, mappingPrepareAction).Scan(&count)
	return count, err
}

func loadMappingPrepForPreview(ctx context.Context, tx *sql.Tx, titleID, previewID int64) (MappingOperation, error) {
	var operationID sql.NullInt64
	var revision int64
	err := tx.QueryRowContext(ctx, `
		SELECT prepare_operation_id, revision FROM mapping_generation
		WHERE id = ? AND title_id = ?`, previewID, titleID).Scan(&operationID, &revision)
	if errors.Is(err, sql.ErrNoRows) {
		return MappingOperation{}, ErrMappingNotFound
	}
	if err != nil {
		return MappingOperation{}, err
	}
	if !operationID.Valid || operationID.Int64 < 1 {
		return MappingOperation{}, fmt.Errorf("%w: preview has no preparation relation", ErrMappingConflict)
	}
	operation, err := loadMappingOperation(ctx, tx, titleID, operationID.Int64, mappingPrepareAction)
	if err != nil {
		return MappingOperation{}, err
	}
	return operation, nil
}

func mappingOperationUsable(operation MappingOperation, now int64) error {
	switch operation.State {
	case "succeeded":
	case "pending", "running", "reconciling":
		return fmt.Errorf("%w: %s", ErrMappingNotReady, operation.State)
	default:
		return fmt.Errorf("%w: %s", ErrMappingConflict, operation.State)
	}
	if expired(operation, now) {
		return ErrMappingStale
	}
	return nil
}

func mappingPreviewUsable(ctx context.Context, tx *sql.Tx, titleID, previewID, expectedRevision int64, operation MappingOperation) error {
	var revision int64
	if err := tx.QueryRowContext(ctx, `SELECT revision FROM mapping_generation WHERE id = ? AND title_id = ?`,
		previewID, titleID).Scan(&revision); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrMappingNotFound
		}
		return err
	}
	if revision != expectedRevision {
		return ErrMappingStale
	}
	return mappingOperationUsable(operation, time.Now().Unix())
}

// readAllMappingEntries pages the complete proposal so activation guards and
// progress totals never depend on the first page bound.
func readAllMappingEntries(ctx context.Context, tx *sql.Tx, previewID, revision int64) ([]MappingEntry, error) {
	var out []MappingEntry
	after := int64(0)
	for {
		items, next, err := readMappingEntries(ctx, tx, previewID, revision,
			MappingPage{Limit: maxMappingEntries, AfterEntryID: after})
		if err != nil {
			return nil, err
		}
		out = append(out, items...)
		if next == nil {
			return out, nil
		}
		after = next.AfterEntryID
	}
}

func readMappingPreview(ctx context.Context, tx *sql.Tx, previewID, revision int64, page MappingPage) (MappingPreview, error) {
	var out MappingPreview
	var authority, mapping int64
	var active int
	err := tx.QueryRowContext(ctx, `
		SELECT id, revision, title_id, base_authority_revision, base_mapping_revision,
		       source_digest, active
		FROM mapping_generation WHERE id = ? AND revision = ?`,
		previewID, revision).
		Scan(&out.ID, &out.Revision, &out.TitleID, &authority, &mapping, &out.SourceDigest, &active)
	if errors.Is(err, sql.ErrNoRows) {
		return out, ErrMappingNotFound
	}
	if err != nil {
		return out, err
	}
	out.BaseAuthorityRevision = authority
	out.BaseMappingRevision = mapping
	out.Active = active == 1
	if operation, err := loadMappingPreparationForGeneration(ctx, tx, previewID, revision); err == nil {
		out.ExpiresAt = operation.CreatedAt + int64(mappingPreviewTTL/time.Second)
	}
	items, next, err := readMappingEntries(ctx, tx, previewID, revision, page)
	if err != nil {
		return out, err
	}
	out.Items = items
	out.Next = next
	if err := mappingCounts(ctx, tx, previewID, revision, &out); err != nil {
		return out, err
	}
	return out, nil
}

func loadMappingPreparationForGeneration(ctx context.Context, tx *sql.Tx, previewID, revision int64) (MappingOperation, error) {
	var out MappingOperation
	var reason sql.NullString
	err := tx.QueryRowContext(ctx, `
		SELECT o.id, o.revision, o.action, o.state, o.applied, o.total, o.reason, o.created_at
		FROM mapping_generation g
		JOIN series_operation o ON o.id = g.prepare_operation_id AND o.title_id = g.title_id
		WHERE g.id = ? AND g.revision = ?`, previewID, revision).
		Scan(&out.ID, &out.Revision, &out.Action, &out.State, &out.Applied, &out.Total, &reason, &out.CreatedAt)
	out.Reason = reason.String
	return out, err
}

func mappingCounts(ctx context.Context, tx *sql.Tx, previewID, revision int64, out *MappingPreview) error {
	rows, err := tx.QueryContext(ctx, `
		SELECT disposition, COUNT(*) FROM mapping_entry
		WHERE generation_id = ? AND generation_revision = ?
		GROUP BY disposition`, previewID, revision)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var disposition string
		var count int
		if err := rows.Scan(&disposition, &count); err != nil {
			return err
		}
		switch disposition {
		case DispositionMatched:
			out.Matched = count
		case DispositionNew:
			out.New = count
		case DispositionAmbiguous:
			out.Ambiguous = count
		case DispositionRemoved:
			out.Removed = count
		}
	}
	return rows.Err()
}

func readMappingEntries(ctx context.Context, tx *sql.Tx, previewID, revision int64, page MappingPage) ([]MappingEntry, *MappingPage, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT e.id, e.ordinal, e.disposition, e.evidence, COALESCE(d.decision, 'pending')
		FROM mapping_entry e
		LEFT JOIN mapping_decision d
		  ON d.generation_id = e.generation_id AND d.generation_revision = e.generation_revision AND d.entry_id = e.id
		WHERE e.generation_id = ? AND e.generation_revision = ? AND e.id > ?
		ORDER BY e.ordinal, e.id LIMIT ?`,
		previewID, revision, page.AfterEntryID, page.Limit+1)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []MappingEntry
	for rows.Next() {
		var entry MappingEntry
		var evidence string
		if err := rows.Scan(&entry.ID, &entry.Ordinal, &entry.Disposition, &evidence, &entry.Decision); err != nil {
			return nil, nil, err
		}
		var decoded MappingEvidence
		if err := json.Unmarshal([]byte(evidence), &decoded); err != nil {
			return nil, nil, err
		}
		entry.Provider = decoded.Provider
		entry.ProviderID = decoded.ProviderID
		entry.Season = decoded.Season
		entry.Number = decoded.Number
		entry.EpisodeIDs = decoded.EpisodeIDs
		entry.Equivalence = decoded.Equivalence
		entry.Evidence = decoded.Source
		out = append(out, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Ordinal != out[j].Ordinal {
			return out[i].Ordinal < out[j].Ordinal
		}
		return out[i].ID < out[j].ID
	})
	var next *MappingPage
	if len(out) > page.Limit {
		out = out[:page.Limit]
		next = &MappingPage{Limit: page.Limit, AfterEntryID: out[len(out)-1].ID}
	}
	return out, next, nil
}

func validateMappingPage(page MappingPage) (MappingPage, error) {
	if page.Limit == 0 {
		page.Limit = 50
	}
	if page.Limit < 1 || page.Limit > maxMappingEntries || page.AfterEntryID < 0 {
		return page, invalid("mapping page", "must be 1-500 entries")
	}
	return page, nil
}
