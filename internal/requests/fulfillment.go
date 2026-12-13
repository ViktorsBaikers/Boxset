package requests

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// Fulfillment reason words. A need is satisfied only by a verified
// publication whose durable facts are compatible with its exact
// scope; every other outcome names why, and unknown facts are never
// treated as a wildcard.
const (
	ReasonSatisfied               = "verified_available"
	ReasonNotApproved             = "need_not_approved"
	ReasonScopeUnstructured       = "scope_unstructured"
	ReasonIncompatibleEpisode     = "incompatible_episode"
	ReasonIncompatibleLanguage    = "incompatible_language"
	ReasonPublicationFactsUnknown = "publication_facts_unknown"
)

// ErrPublicationNotVerified: the named receipt is missing, not
// verified, or does not attest the named file. No witness is written.
var ErrPublicationNotVerified = errors.New("publication_not_verified")

// PublicationReference names one verified publication: the retained
// receipt and the file it published. Slot, title, episode targets
// and release languages are derived from durable rows in the
// caller's transaction, never from caller assertions.
type PublicationReference struct {
	ReceiptID int64
	FileID    int64
}

// FulfilledNeed is one private need a publication satisfied.
type FulfilledNeed struct {
	RequestID int64
	NeedID    int64
	UserID    int64
}

// RefusedNeed is one candidate need a publication did not satisfy,
// with the structured reason it refused.
type RefusedNeed struct {
	RequestID int64
	NeedID    int64
	UserID    int64
	Reason    string
}

// FulfillmentResult is the committed outcome of one ApplyCoverage:
// which distinct private needs the one publication satisfied and
// which it refused. Replay reports whether every satisfied need was
// already witnessed by this receipt before the call.
type FulfillmentResult struct {
	ReceiptID int64
	FileID    int64
	SlotID    int64
	TitleID   int64
	Satisfied []FulfilledNeed
	Refused   []RefusedNeed
	Replay    bool
}

// episodeCoord is one attested episode coordinate of a publication.
type episodeCoord struct {
	Season int64
	Number int64
}

// publicationFacts are the durable facts attested for one receipt.
// Known is false when no attested selection chain reaches a release
// row; unknown facts refuse language and episode axes below.
type publicationFacts struct {
	Known     bool
	Languages []string
	Episodes  []episodeCoord
}

func (f publicationFacts) hasLanguage(tag string) bool {
	for _, l := range f.Languages {
		if l == tag {
			return true
		}
	}
	return false
}

// needCompatible decides one need against attested publication
// facts. structured is false for legacy free-text scopes, which
// carry no exact demand and can never be silently satisfied.
func needCompatible(sc Scope, structured bool, editionState string, facts publicationFacts) (bool, string) {
	if !structured {
		return false, ReasonScopeUnstructured
	}
	if sc.Season != nil {
		if !facts.Known {
			return false, ReasonPublicationFactsUnknown
		}
		matched := false
		for _, ep := range facts.Episodes {
			if ep.Season != int64(*sc.Season) {
				continue
			}
			if sc.Episode == nil || ep.Number == int64(*sc.Episode) {
				matched = true
				break
			}
		}
		if !matched {
			return false, ReasonIncompatibleEpisode
		}
	}
	if sc.AudioLanguage != "" || sc.SubtitleLanguage != "" {
		if !facts.Known {
			return false, ReasonPublicationFactsUnknown
		}
		if sc.AudioLanguage != "" && !facts.hasLanguage(sc.AudioLanguage) {
			return false, ReasonIncompatibleLanguage
		}
		if sc.SubtitleLanguage != "" && !facts.hasLanguage(sc.SubtitleLanguage) {
			return false, ReasonIncompatibleLanguage
		}
	}
	if editionState == "exact" {
		// No durable per-file edition fact exists yet; an exact
		// edition demand cannot be proven compatible.
		return false, ReasonPublicationFactsUnknown
	}
	return true, ReasonSatisfied
}

type releaseLangs struct {
	Languages []string `json:"languages"`
}

// publicationFactsFor derives the attested facts of one receipt in
// tx: episode coordinates from series outcome attestations, and
// release languages from the attested release (via attestation or
// via the publication link's grab selection). Absence of a chain
// leaves Known false rather than inventing facts.
func publicationFactsFor(ctx context.Context, tx *sql.Tx, receiptID int64) (publicationFacts, error) {
	var facts publicationFacts
	rows, err := tx.QueryContext(ctx, `
		SELECT DISTINCT c.season, c.number
		FROM series_member_outcome_attestation a
		JOIN episode_coordinate c ON c.episode_id = a.episode_id AND c.active = 1
		WHERE a.publication_receipt_id = ?`, receiptID)
	if err != nil {
		return facts, err
	}
	for rows.Next() {
		var ep episodeCoord
		if err := rows.Scan(&ep.Season, &ep.Number); err != nil {
			_ = rows.Close()
			return facts, err
		}
		facts.Episodes = append(facts.Episodes, ep)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return facts, err
	}
	_ = rows.Close()

	var body sql.NullString
	err = tx.QueryRowContext(ctx, `
		SELECT r.body FROM series_member_outcome_attestation a
		JOIN selected_work w ON w.id = a.selected_work_id
		JOIN release_cache r ON r.id = w.release_id
		WHERE a.publication_receipt_id = ? LIMIT 1`, receiptID).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		err = tx.QueryRowContext(ctx, `
			SELECT r.body FROM library_publication_link l
			JOIN grab_selection g ON g.id = l.selection_id
			JOIN release_cache r ON r.id = g.release_id
			WHERE l.receipt_id = ? LIMIT 1`, receiptID).Scan(&body)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return facts, err
	}
	if !body.Valid {
		return facts, nil
	}
	var rel releaseLangs
	if err := json.Unmarshal([]byte(body.String), &rel); err != nil {
		return facts, nil
	}
	for _, raw := range rel.Languages {
		if tag, err := normalizeLanguage(raw); err == nil && tag != "" {
			facts.Languages = append(facts.Languages, tag)
		}
	}
	facts.Known = true
	return facts, nil
}

type coverageCandidate struct {
	requestID int64
	status    string
	scopeText string
	needID    int64
	needRev   int64
	edition   string
	userID    int64
	targetID  int64
	targetRev int64
}

// ApplyCoverage applies one verified publication to every active
// accepted-request need of its slot in a single transaction:
// compatible approved needs gain a satisfied coverage witness keyed
// by (need, file, target set), incompatible or ineligible needs are
// reported refused with their reason and gain nothing. Replaying the
// same publication returns the same outcome and writes no duplicate
// witness, so a spent finite occurrence stays spent across replay
// and restart. An unverified or unattested receipt refuses the whole
// call and writes nothing.
func (s *Service) ApplyCoverage(ctx context.Context, pub PublicationReference) (FulfillmentResult, error) {
	if pub.ReceiptID <= 0 || pub.FileID <= 0 {
		return FulfillmentResult{}, fmt.Errorf("%w: reference", ErrPublicationNotVerified)
	}
	var result FulfillmentResult
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		var receiptFile int64
		var receiptState string
		err := tx.QueryRowContext(ctx, `
			SELECT COALESCE(file_id, 0), state FROM fileplace_publication_receipt WHERE id = ?`,
			pub.ReceiptID).Scan(&receiptFile, &receiptState)
		if err != nil {
			return fmt.Errorf("%w: receipt", ErrPublicationNotVerified)
		}
		if receiptState != "verified" || (receiptFile != 0 && receiptFile != pub.FileID) {
			return fmt.Errorf("%w: receipt", ErrPublicationNotVerified)
		}
		var linkedFile int64
		err = tx.QueryRowContext(ctx, `
			SELECT file_id FROM library_publication_link WHERE receipt_id = ?`,
			pub.ReceiptID).Scan(&linkedFile)
		if err != nil || linkedFile != pub.FileID {
			return fmt.Errorf("%w: linkage", ErrPublicationNotVerified)
		}
		var slotID, titleID int64
		err = tx.QueryRowContext(ctx, `
			SELECT f.slot_id, s.title_id FROM file f JOIN slot s ON s.id = f.slot_id WHERE f.id = ?`,
			pub.FileID).Scan(&slotID, &titleID)
		if err != nil {
			return fmt.Errorf("%w: file", ErrPublicationNotVerified)
		}
		facts, err := publicationFactsFor(ctx, tx, pub.ReceiptID)
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `
			SELECT r.id, r.status, r.scope_text, n.id, n.revision, n.edition_state, l.user_id, n.target_set_id, n.target_set_revision
			FROM version_need n
			JOIN request_need_link l ON l.need_id = n.id
			JOIN household_request r ON r.id = l.request_id
			WHERE n.slot_id = ? AND n.state = 'active' AND n.source_kind = 'accepted_request'
			ORDER BY n.id`, slotID)
		if err != nil {
			return err
		}
		var candidates []coverageCandidate
		for rows.Next() {
			var c coverageCandidate
			if err := rows.Scan(&c.requestID, &c.status, &c.scopeText, &c.needID, &c.needRev, &c.edition, &c.userID, &c.targetID, &c.targetRev); err != nil {
				_ = rows.Close()
				return err
			}
			candidates = append(candidates, c)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		_ = rows.Close()

		result = FulfillmentResult{
			ReceiptID: pub.ReceiptID, FileID: pub.FileID,
			SlotID: slotID, TitleID: titleID, Replay: true,
		}
		for _, c := range candidates {
			if c.status != StatusApproved {
				result.Refused = append(result.Refused, RefusedNeed{
					RequestID: c.requestID, NeedID: c.needID, UserID: c.userID, Reason: ReasonNotApproved})
				continue
			}
			sc, structured := parseScope(c.scopeText)
			ok, reason := needCompatible(sc, structured, c.edition, facts)
			if !ok {
				result.Refused = append(result.Refused, RefusedNeed{
					RequestID: c.requestID, NeedID: c.needID, UserID: c.userID, Reason: reason})
				continue
			}
			var existing int64
			err := tx.QueryRowContext(ctx, `
				SELECT count(*) FROM version_coverage_witness
				WHERE need_id = ? AND file_id = ? AND covered_target_set_id = ?
				  AND publication_receipt_id = ? AND state = 'satisfied'`,
				c.needID, pub.FileID, c.targetID, pub.ReceiptID).Scan(&existing)
			if err != nil {
				return err
			}
			if existing == 0 {
				result.Replay = false
				if _, err := tx.ExecContext(ctx, `
					INSERT INTO version_coverage_witness
						(need_id, need_revision, file_id, publication_receipt_id, assignment_revision, facts_revision, covered_target_set_id, covered_target_set_revision, state)
					VALUES (?, ?, ?, ?, ?, 1, ?, ?, 'satisfied')
					ON CONFLICT(need_id, file_id, covered_target_set_id) DO NOTHING`,
					c.needID, c.needRev, pub.FileID, pub.ReceiptID, c.needRev, c.targetID, c.targetRev); err != nil {
					return err
				}
			}
			result.Satisfied = append(result.Satisfied, FulfilledNeed{
				RequestID: c.requestID, NeedID: c.needID, UserID: c.userID})
		}
		if len(result.Satisfied) == 0 {
			result.Replay = false
		}
		return nil
	})
	if err != nil {
		return FulfillmentResult{}, err
	}
	return result, nil
}

// FulfillmentView is one member's own truthful fulfillment state for
// one request: verified available only when a satisfied coverage
// witness exists for the member's own need.
type FulfillmentView struct {
	RequestID int64
	NeedID    int64
	State     string
	Reason    string
}

// FulfillmentFor returns the caller's own fulfillment view of one
// request. A foreign member receives ErrRequestNotFound exactly as
// Get does; an admin receives the view of the request's first link.
func (s *Service) FulfillmentFor(ctx context.Context, actor auth.Actor, id int64) (FulfillmentView, error) {
	var view FulfillmentView
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		userID, _, err := userIDOf(ctx, actor, q, auth.RightRequestsReadOwn, s.now().UTC(), s.current)
		if err != nil {
			return err
		}
		detail, err := loadOwnDetail(ctx, q, id, userID)
		if err != nil {
			if !errors.Is(err, ErrRequestNotFound) {
				return err
			}
			var role string
			if err := tx.QueryRowContext(ctx, `SELECT role FROM "user" WHERE id = ? AND disabled = 0`, userID).Scan(&role); err != nil {
				return err
			}
			if role != "admin" {
				return ErrRequestNotFound
			}
			var firstNeed int64
			if err := tx.QueryRowContext(ctx, `
				SELECT need_id FROM request_need_link WHERE request_id = ? ORDER BY need_id LIMIT 1`,
				id).Scan(&firstNeed); err != nil {
				return ErrRequestNotFound
			}
			// Admin fallback names the first linked need without
			// granting the admin a member projection of their own.
			r, err := q.GetHouseholdRequest(ctx, id)
			if err != nil {
				return ErrRequestNotFound
			}
			detail = withDecision(ctx, q, detailOf(r, firstNeed, ""))
			view = FulfillmentView{RequestID: id, NeedID: firstNeed, State: detail.Status, Reason: detail.Reason}
			return s.fillFulfillmentView(ctx, tx, &view, firstNeed, detail)
		}
		view = FulfillmentView{RequestID: id, NeedID: detail.NeedID, State: detail.Status, Reason: detail.Reason}
		return s.fillFulfillmentView(ctx, tx, &view, detail.NeedID, detail)
	})
	if err != nil {
		return FulfillmentView{}, err
	}
	return view, nil
}

func (s *Service) fillFulfillmentView(ctx context.Context, tx *sql.Tx, view *FulfillmentView, needID int64, detail Detail) error {
	var satisfied int64
	if err := tx.QueryRowContext(ctx, `
		SELECT count(*) FROM version_coverage_witness WHERE need_id = ? AND state = 'satisfied'`,
		needID).Scan(&satisfied); err != nil {
		return err
	}
	if satisfied > 0 && detail.Status == StatusApproved {
		view.State = "available"
		view.Reason = ReasonSatisfied
	}
	return nil
}
