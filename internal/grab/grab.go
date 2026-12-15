// Package grab owns the search-to-client hand-off: the selected scope, the
// durable grab intent committed before any client add, the spooled artifact
// that intent was accepted against, the observed member and its admission,
// custody, removal and correction. It consumes the configured source and client
// drivers as lower owners and never builds its own transport or client store.
package grab

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/client"
	"github.com/ViktorsBaikers/Boxset/internal/decode"
	"github.com/ViktorsBaikers/Boxset/internal/indexer"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/store"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

const (
	// maxSlots bounds one selected scope.
	maxSlots = 64
	// maxObserved bounds the members one reconciliation reads.
	maxObserved = 500
	// maxMagnetLocator bounds the accepted magnet persisted for replay. It is
	// the same cap the retained artifact locator already uses.
	maxMagnetLocator = 1024
)

var (
	// ErrReleaseBlocked: an active blocklist row matches this release, so no
	// intent, artifact or client add is made.
	ErrReleaseBlocked = errors.New("grab: release_blocked")
	// ErrReleaseExpired: the cached selection is gone, its revision changed, or
	// its expiry passed. The caller offers a targeted re-search.
	ErrReleaseExpired = errors.New("grab: release_expired")
	// ErrInvalidRequest: a required field or bound is not one canonical value.
	ErrInvalidRequest = errors.New("grab: invalid_request")
	// ErrUnknownOutcome: the client may have applied the add. Reconcile with
	// Locate before any separately authorized retry; never resend this attempt.
	ErrUnknownOutcome = errors.New("grab: unknown_outcome")
	// ErrIntentConflict: the durable intent or selected work is not the one this
	// exact request names.
	ErrIntentConflict = errors.New("grab: intent_conflict")
	// ErrSpoolKind: the artifact kind has no bounded decoder.
	ErrSpoolKind = errors.New("grab: spool_kind")
	// ErrArtifactUnavailable: the retained release has no fetchable artifact.
	ErrArtifactUnavailable = errors.New("grab: artifact_unavailable")
	// ErrSpoolChanged: the sealed spool no longer has the admitted size.
	ErrSpoolChanged = errors.New("grab: spool_changed")
	// ErrMemberNotFound: the selected work has no such member.
	ErrMemberNotFound = errors.New("grab: member_not_found")
	// ErrRemovalConflict: a removal with the same operation identity disagrees
	// with the accepted bytes.
	ErrRemovalConflict = errors.New("grab: removal_conflict")
	// ErrCorrectionConflict: a correction reuses its key with different bytes.
	ErrCorrectionConflict = errors.New("grab: correction_conflict")
)

// ReleaseExpiredError is the refusal of a grab whose retained selection is no
// longer current. It carries the durable retained title, so a targeted
// re-search never echoes a request field.
type ReleaseExpiredError struct {
	Title string
}

func (e *ReleaseExpiredError) Error() string { return ErrReleaseExpired.Error() }

// Unwrap reports the shared sentinel, so callers keep matching ErrReleaseExpired.
func (e *ReleaseExpiredError) Unwrap() error { return ErrReleaseExpired }

// Execution is the accepted authority binding a grab runs under. The row itself
// is owned by the auth execution store; this value is the immutable subset the
// selected work and intent keep. A request supplies only ID: every other field
// is read from the durable row after the server-owned principal is rechecked.
type Execution struct {
	ID             int64
	InstallationID string
	SubjectKind    string
	SubjectKey     string
}

// executionScope is the operation a request asks a durable execution to
// authorize. The stored row must name the same operation, resource and payload;
// naming the execution alone is not authority.
type executionScope struct {
	kind       string
	resource   string
	resourceID int64
	payload    string
}

// grabPayloadDigest is the canonical digest of one grab request's operation
// payload. The request title is not part of it: the retained release owns the
// durable title.
func grabPayloadDigest(req Request) string {
	parts := []string{
		"boxset.grab.payload", "1", req.ClientID,
		fmt.Sprint(req.Release.ID), fmt.Sprint(req.Release.Revision), fmt.Sprint(req.Release.SearchID),
		fmt.Sprint(req.Release.QueryID), req.Release.Key, string(req.Release.Protocol),
	}
	for _, slot := range req.Slots {
		parts = append(parts, fmt.Sprint(slot))
	}
	return sha256String(strings.Join(parts, "\x00"))
}

func grabExecutionScope(req Request) executionScope {
	return executionScope{kind: "grab", resource: "release", resourceID: int64(req.Release.ID), payload: grabPayloadDigest(req)}
}

func removalPayloadDigest(req RemovalRequest) string {
	return sha256String(strings.Join([]string{
		"boxset.removal.payload", "1", fmt.Sprint(req.SelectedWorkID), fmt.Sprint(req.SlotID), req.Effect,
	}, "\x00"))
}

func removalExecutionScope(req RemovalRequest) executionScope {
	return executionScope{kind: "removal", resource: "selected_work", resourceID: req.SelectedWorkID, payload: removalPayloadDigest(req)}
}

// executionBindingDigest is the digest the stored row keeps over the exact
// operation, resource and payload it was accepted for.
func executionBindingDigest(execution Execution, scope executionScope) string {
	parts := []string{
		"boxset.execution.binding", "1", execution.InstallationID, execution.SubjectKind, execution.SubjectKey,
		scope.kind, scope.resource, fmt.Sprint(scope.resourceID), scope.payload,
	}
	return sha256String(strings.Join(parts, "\x00"))
}

func (e Execution) validate() error {
	if e.ID <= 0 {
		return ErrInvalidRequest
	}
	return nil
}

// Release names the retained release one grab selects. The exact search, query
// and revision are part of the immutable binding; a later configuration change
// cannot reinterpret them.
type Release struct {
	ID           indexer.ReleaseID
	Revision     int64
	SearchID     indexer.SearchID
	QueryID      indexer.QueryID
	ArtifactID   int64
	ArtifactKind string
	Key          string
	Title        string
	Protocol     client.Protocol
}

func (r Release) validate() error {
	switch {
	case r.ID <= 0 || r.Revision <= 0 || r.SearchID <= 0 || r.QueryID <= 0 || r.ArtifactID <= 0:
		return ErrInvalidRequest
	case r.ArtifactKind != "torrent" && r.ArtifactKind != "nzb" && r.ArtifactKind != "magnet":
		return ErrInvalidRequest
	case strings.TrimSpace(r.Key) == "" || len(r.Key) > 256:
		return ErrInvalidRequest
	case r.Protocol != client.ProtocolTorrent && r.Protocol != client.ProtocolUsenet:
		return ErrInvalidRequest
	}
	return nil
}

// Request is one interactive or automatic grab. Slots is the whole selected
// scope; every slot becomes a member whether or not it is ready.
type Request struct {
	Execution Execution
	ClientID  string
	Release   Release
	Slots     []int64
}

func (r Request) validate() error {
	if err := r.Execution.validate(); err != nil {
		return err
	}
	if r.ClientID == "" || len(r.ClientID) > 128 {
		return ErrInvalidRequest
	}
	if err := r.Release.validate(); err != nil {
		return err
	}
	if len(r.Slots) == 0 || len(r.Slots) > maxSlots {
		return ErrInvalidRequest
	}
	seen := make(map[int64]bool, len(r.Slots))
	for _, slot := range r.Slots {
		if slot <= 0 || seen[slot] {
			return ErrInvalidRequest
		}
		seen[slot] = true
	}
	return nil
}

// Receipt is the durable result of one grab request. A replayed request returns
// the accepted receipt without a second client add.
type Receipt struct {
	SelectedWorkID int64           `json:"selectedWorkId" minimum:"1"`
	IntentID       int64           `json:"intentId" minimum:"1"`
	SubmissionID   int64           `json:"submissionId" minimum:"1"`
	ClientID       string          `json:"clientId"`
	ReleaseKey     string          `json:"releaseKey"`
	Protocol       client.Protocol `json:"protocol"`
	Kind           string          `json:"kind"`
	State          string          `json:"state"`
	Reason         string          `json:"reason,omitempty"`
	ItemID         string          `json:"itemId,omitempty"`
	HandoffID      int64           `json:"handoffId,omitempty"`
	Magnet         string          `json:"magnet,omitempty"`
	Revision       int64           `json:"revision" minimum:"1"`
	Replayed       bool            `json:"replayed"`
}

// DriverSource builds the configured client participant for a client id. The
// production composition returns the SLICE-014 driver; a test supplies a
// protocol-capable fake.
type DriverSource interface {
	Driver(ctx context.Context, clientID string) (client.Driver, error)
}

// DriverFunc adapts a function to DriverSource.
type DriverFunc func(ctx context.Context, clientID string) (client.Driver, error)

// Driver implements DriverSource.
func (f DriverFunc) Driver(ctx context.Context, clientID string) (client.Driver, error) {
	return f(ctx, clientID)
}

// ArtifactFetcher streams one retained artifact into the caller's sink. A magnet
// redirect is returned without consuming the sink.
type ArtifactFetcher interface {
	FetchArtifact(ctx context.Context, ref indexer.ReleaseRef, sink *outbound.BodySink) (indexer.ArtifactFetch, error)
}

var _ ArtifactFetcher = SourceFetcher{}

// SourceFetcher adapts the configured indexer source to ArtifactFetcher. The
// reference's own release id and revision are the exact source binding.
type SourceFetcher struct {
	source *indexer.Source
}

// NewSourceFetcher wraps the configured source as the artifact fetcher.
func NewSourceFetcher(source *indexer.Source) SourceFetcher {
	return SourceFetcher{source: source}
}

// FetchArtifact streams the retained release through the source owner.
func (f SourceFetcher) FetchArtifact(ctx context.Context, ref indexer.ReleaseRef, sink *outbound.BodySink) (indexer.ArtifactFetch, error) {
	return f.source.FetchArtifact(ctx, ref.ID, ref.Revision, sink)
}

// MagnetAdder is the optional driver capability a magnet hand-off needs. A
// driver without it records the magnet and sends no add.
type MagnetAdder interface {
	AddMagnet(ctx context.Context, submission client.Submission, magnet string) (client.ItemRef, error)
}

// Service is one grab owner over the installation store.
type Service struct {
	db      *store.DB
	spool   *Spool
	drivers DriverSource
	fetcher ArtifactFetcher
	now     func() time.Time
	current auth.CurrentAuthority
}

// Config is the injected environment of one grab service.
type Config struct {
	Spool   *Spool
	Drivers DriverSource
	Fetcher ArtifactFetcher
	Now     func() time.Time
	// Current is the server's published configuration snapshot the actor's
	// use-time recheck reads. A nil snapshot refuses every execution.
	Current auth.CurrentAuthority
}

// New returns the grab service.
func New(db *store.DB, cfg Config) *Service {
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &Service{db: db, spool: cfg.Spool, drivers: cfg.Drivers, fetcher: cfg.Fetcher, now: now, current: cfg.Current}
}

// Grab accepts one selected release. It rechecks the caller's principal against
// the durable execution row, proves the cached selection still matches, spools
// and validates the artifact, commits the durable intent and a pending
// submission, and only then calls the driver. A replay returns the accepted
// receipt and never sends a second add.
func (s *Service) Grab(ctx context.Context, actor auth.Actor, req Request) (Receipt, error) {
	if err := req.validate(); err != nil {
		return Receipt{}, err
	}
	scope := grabExecutionScope(req)
	execution, err := s.authorizeExecution(ctx, actor, req.Execution.ID, &scope)
	if err != nil {
		return Receipt{}, err
	}
	req.Execution = execution
	if receipt, ok, err := s.existingReceipt(ctx, req); err != nil {
		return Receipt{}, err
	} else if ok {
		return receipt, nil
	}
	retained, err := s.retainedRelease(ctx, req.Release)
	if err != nil {
		return Receipt{}, err
	}
	if err := s.selectionLive(ctx, req, retained); err != nil {
		return Receipt{}, err
	}

	artifact, manifest, magnet, kind, cleanup, err := s.prepare(ctx, retained)
	if err != nil {
		return Receipt{}, err
	}
	if cleanup != nil {
		defer cleanup()
	}
	if magnet == "" && artifact.Open == nil {
		return Receipt{}, ErrArtifactUnavailable
	}
	if err := admitArtifact(ctx, kind, manifest, magnet, artifact); err != nil {
		return Receipt{}, err
	}
	if blocked, err := s.blocked(ctx, retained, manifest, magnet); err != nil {
		return Receipt{}, err
	} else if blocked {
		return Receipt{}, ErrReleaseBlocked
	}

	receipt, adopted, err := s.commitIntent(ctx, req, retained, kind, magnet, manifest)
	if err != nil {
		return Receipt{}, err
	}
	if adopted {
		return receipt, nil
	}

	driver, err := s.drivers.Driver(ctx, req.ClientID)
	if err != nil {
		if persistErr := s.failSubmission(ctx, receipt, "driver_unavailable"); persistErr != nil {
			return receipt, errors.Join(err, persistErr)
		}
		return receipt, err
	}
	submission := client.Submission{ReleaseKey: retained.Key, Title: retained.Title, Protocol: retained.Protocol, ClientID: req.ClientID}
	if hd, ok := driver.(client.HandoffDriver); ok {
		return s.dispatchHandoff(ctx, actor, req.Execution, receipt, retained, hd, magnet, artifact)
	}

	if magnet != "" {
		adder, ok := driver.(MagnetAdder)
		if !ok {
			receipt.State = "magnet"
			receipt.Reason = "magnet_unsupported"
			if persistErr := s.failSubmission(ctx, receipt, receipt.Reason); persistErr != nil {
				return receipt, persistErr
			}
			return receipt, nil
		}
		ref, err := adder.AddMagnet(ctx, submission, magnet)
		if err != nil {
			return s.outcome(ctx, receipt, client.ItemRef{}, err)
		}
		return s.accepted(ctx, receipt, ref, submission.Title)
	}

	ref, err := driver.Add(ctx, submission, artifact)
	if err != nil {
		return s.outcome(ctx, receipt, ref, err)
	}
	return s.accepted(ctx, receipt, ref, submission.Title)
}

// Reconcile resolves an unknown submission with the client's own presence. It
// rechecks the caller's principal against the intent's durable execution, so a
// recovery read is not an executionless mutation. It never calls Add again; a
// missing item stays unknown for a later explicit decision.
func (s *Service) Reconcile(ctx context.Context, actor auth.Actor, selectedWorkID int64) (Receipt, error) {
	var work storedb.SelectedWork
	var intent storedb.GrabIntent
	var submission storedb.GrabSubmission
	if err := s.db.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		var err error
		work, err = q.GetSelectedWork(ctx, selectedWorkID)
		if err != nil {
			return err
		}
		intent, err = q.GetGrabIntentByWork(ctx, selectedWorkID)
		if err != nil {
			return err
		}
		submission, err = q.GetGrabSubmission(ctx, intent.ID)
		return err
	}); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Receipt{}, ErrIntentConflict
		}
		return Receipt{}, err
	}
	if _, err := s.authorizeExecution(ctx, actor, intent.ExecutionID, nil); err != nil {
		return Receipt{}, err
	}
	receipt := receiptOf(work, intent, submission)
	if submission.State != "unknown" && submission.State != "pending" {
		return receipt, nil
	}
	driver, err := s.drivers.Driver(ctx, work.ClientID)
	if err != nil {
		return receipt, err
	}
	member, err := locate(ctx, driver, client.ItemRef{ClientID: work.ClientID, ItemID: submission.ItemID}, intent.Title)
	if err != nil {
		if errors.Is(err, client.ErrItemNotFound) {
			return receipt, nil
		}
		return receipt, err
	}
	return s.accepted(ctx, receipt, member.ItemRef, member.Name)
}

// MemberView is one selected member as a reader sees it.
type MemberView struct {
	SlotID       int64  `json:"slotId"`
	Ordinal      int64  `json:"ordinal"`
	State        string `json:"state"`
	Admission    string `json:"admission,omitempty"`
	Reason       string `json:"reason,omitempty"`
	ItemID       string `json:"itemId,omitempty"`
	Name         string `json:"name,omitempty"`
	SizeBytes    int64  `json:"sizeBytes,omitempty"`
	Custody      string `json:"custody,omitempty"`
	RootKey      string `json:"rootKey,omitempty"`
	RelativePath string `json:"relativePath,omitempty"`
}

// WorkView is one selected work and the whole member scope.
type WorkView struct {
	ID         int64        `json:"id"`
	ClientID   string       `json:"clientId"`
	ReleaseKey string       `json:"releaseKey"`
	State      string       `json:"state"`
	Revision   int64        `json:"revision"`
	Members    []MemberView `json:"members"`
}

// SelectedWork reads one selected work and its members. Readiness of a member is
// its own evidence; the work state is not derived from it.
func (s *Service) SelectedWork(ctx context.Context, id int64) (WorkView, error) {
	if id <= 0 {
		return WorkView{}, ErrInvalidRequest
	}
	var view WorkView
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		work, err := q.GetSelectedWork(ctx, id)
		if err != nil {
			return err
		}
		view = WorkView{ID: work.ID, ClientID: work.ClientID, ReleaseKey: work.ReleaseKey, State: work.State, Revision: work.Revision}
		members, err := q.ListSelectedMembers(ctx, id)
		if err != nil {
			return err
		}
		for _, member := range members {
			item := MemberView{SlotID: member.SlotID, Ordinal: member.Ordinal, State: member.State}
			admission, err := q.GetMemberAdmission(ctx, storedb.GetMemberAdmissionParams{SelectedWorkID: id, SlotID: member.SlotID})
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if err == nil {
				item.Admission, item.Reason = admission.Decision, admission.Reason
				observation, err := q.GetGrabObservationByID(ctx, admission.ObservationID)
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return err
				}
				if err == nil {
					item.ItemID, item.Name, item.SizeBytes = observation.ItemID, observation.Name, observation.SizeBytes
				}
			}
			custody, err := q.GetMemberCustody(ctx, storedb.GetMemberCustodyParams{SelectedWorkID: id, SlotID: member.SlotID})
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if err == nil {
				item.Custody, item.RootKey, item.RelativePath = custody.State, custody.RootKey, custody.RelativePath
			}
			view.Members = append(view.Members, item)
		}
		return nil
	})
	return view, err
}

// Admit records one corroborated member admission against one observation. The
// observation must belong to this work's submission; a foreign observation is
// refused.
func (s *Service) Admit(ctx context.Context, selectedWorkID, slotID, observationID int64, decision, reason string) error {
	if selectedWorkID <= 0 || slotID <= 0 || observationID <= 0 {
		return ErrInvalidRequest
	}
	if decision != "admitted" && decision != "review" && decision != "conflict" || len(reason) > 64 {
		return ErrInvalidRequest
	}
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		intent, err := q.GetGrabIntentByWork(ctx, selectedWorkID)
		if err != nil {
			return ErrIntentConflict
		}
		submission, err := q.GetGrabSubmission(ctx, intent.ID)
		if err != nil {
			return ErrIntentConflict
		}
		var owner int64
		if err := tx.QueryRowContext(ctx, `SELECT submission_id FROM grab_observation WHERE id = ?`, observationID).Scan(&owner); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrMemberNotFound
			}
			return err
		}
		if owner != submission.ID {
			return ErrIntentConflict
		}
		affected, err := q.SetSelectedMemberState(ctx, storedb.SetSelectedMemberStateParams{State: memberState(decision), SelectedWorkID: selectedWorkID, SlotID: slotID})
		if err != nil {
			return err
		}
		if affected == 0 {
			return ErrMemberNotFound
		}
		sum := sha256.Sum256([]byte(fmt.Sprintf("boxset.grab.admission\x001\x00%d\x00%d\x00%d\x00%s\x00%s", selectedWorkID, slotID, observationID, decision, reason)))
		return q.UpsertMemberAdmission(ctx, storedb.UpsertMemberAdmissionParams{
			SelectedWorkID: selectedWorkID, SlotID: slotID, ObservationID: observationID,
			Decision: decision, Reason: reason, EvidenceSha256: hex.EncodeToString(sum[:]), AdmittedAt: s.now().Unix(),
		})
	})
}

// requireMember refuses a slot that is not one of the work's selected members.
// The composite foreign key is the last resort, not the answer: a foreign slot
// is a caller mistake that must read as member_not_found, not as a store error.
func requireMember(ctx context.Context, q *storedb.Queries, workID, slotID int64) error {
	members, err := q.ListSelectedMembers(ctx, workID)
	if err != nil {
		return err
	}
	for _, member := range members {
		if member.SlotID == slotID {
			return nil
		}
	}
	return ErrMemberNotFound
}

// Custody records the placed custody state of one member.
func (s *Service) Custody(ctx context.Context, selectedWorkID, slotID int64, rootKey, relativePath, state string) error {
	if selectedWorkID <= 0 || slotID <= 0 || len(rootKey) > 128 || len(relativePath) > 1024 ||
		(state != "held" && state != "imported" && state != "removed" && state != "unknown") {
		return ErrInvalidRequest
	}
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		if err := requireMember(ctx, q, selectedWorkID, slotID); err != nil {
			return err
		}
		return q.UpsertMemberCustody(ctx, storedb.UpsertMemberCustodyParams{
			SelectedWorkID: selectedWorkID, SlotID: slotID, RootKey: rootKey, RelativePath: relativePath,
			State: state, Revision: 1, UpdatedAt: s.now().Unix(),
		})
	})
}

// RemovalRequest is one explicit removal of one selected member.
type RemovalRequest struct {
	SelectedWorkID int64
	SlotID         int64
	Execution      Execution
	Effect         string
}

// Remove records one removal intent before a client remove and then performs the
// client effect. A replay of the exact operation returns its accepted row. An
// unknown client outcome keeps the row and is reconciled, never resent.
func (s *Service) Remove(ctx context.Context, actor auth.Actor, req RemovalRequest) (Receipt, error) {
	if req.SelectedWorkID <= 0 || req.SlotID <= 0 || (req.Effect != "record_only" && req.Effect != "record_and_payload") {
		return Receipt{}, ErrInvalidRequest
	}
	if err := req.Execution.validate(); err != nil {
		return Receipt{}, err
	}
	scope := removalExecutionScope(req)
	execution, err := s.authorizeExecution(ctx, actor, req.Execution.ID, &scope)
	if err != nil {
		return Receipt{}, err
	}
	req.Execution = execution
	var now = s.now().Unix()
	var removalID, revision int64
	var work storedb.SelectedWork
	var existingState, existingReason string
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		var err error
		work, err = q.GetSelectedWork(ctx, req.SelectedWorkID)
		if err != nil {
			return ErrIntentConflict
		}
		if err := requireMember(ctx, q, req.SelectedWorkID, req.SlotID); err != nil {
			return err
		}
		existing, err := getRemoval(ctx, tx, req.SelectedWorkID, req.SlotID, req.Execution.ID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil {
			if existing.Effect != req.Effect {
				return ErrRemovalConflict
			}
			removalID, revision = existing.ID, existing.Revision
			existingState, existingReason = existing.State, existing.Reason
			return nil
		}
		removalID, err = q.InsertGrabRemoval(ctx, storedb.InsertGrabRemovalParams{
			SelectedWorkID: req.SelectedWorkID, SlotID: req.SlotID, ExecutionID: req.Execution.ID,
			Effect: req.Effect, State: "requested", Revision: 1, CreatedAt: now, UpdatedAt: now,
		})
		if errors.Is(err, sql.ErrNoRows) {
			// An equivalent concurrent removal won the unique key; adopt its row.
			existing, err = getRemoval(ctx, tx, req.SelectedWorkID, req.SlotID, req.Execution.ID)
			if err != nil {
				return err
			}
			if existing.Effect != req.Effect {
				return ErrRemovalConflict
			}
			removalID, revision = existing.ID, existing.Revision
			existingState, existingReason = existing.State, existing.Reason
			return nil
		}
		revision = 1
		return err
	})
	if err != nil {
		return Receipt{}, err
	}
	receipt := Receipt{SelectedWorkID: req.SelectedWorkID, ReleaseKey: work.ReleaseKey, ClientID: work.ClientID, State: "requested", Revision: revision}
	if existingState != "" {
		receipt.State, receipt.Reason, receipt.Replayed = existingState, existingReason, true
		return receipt, nil
	}
	if req.Effect == "record_only" {
		err := s.finishRemoval(ctx, removalID, revision, "removed", "")
		if err == nil {
			receipt.State = "removed"
		}
		return receipt, err
	}
	intent, err := s.intentOf(ctx, req.SelectedWorkID)
	if err != nil {
		return receipt, err
	}
	submission, err := s.submissionOf(ctx, intent.ID)
	if err != nil {
		return receipt, err
	}
	driver, err := s.drivers.Driver(ctx, work.ClientID)
	if err != nil {
		return s.removalOutcome(ctx, receipt, removalID, revision, "failed", "driver_unavailable")
	}
	if submission.ItemID == "" {
		return s.removalOutcome(ctx, receipt, removalID, revision, "failed", "item_unknown")
	}
	if err := driver.Remove(ctx, client.ItemRef{ClientID: work.ClientID, ItemID: submission.ItemID}); err != nil {
		state, reason := "failed", reasonWord(err)
		if unknownOutcome(err) {
			state = "unknown"
		}
		return s.removalOutcome(ctx, receipt, removalID, revision, state, reason)
	}
	return s.removalOutcome(ctx, receipt, removalID, revision, "removed", "")
}

func (s *Service) removalOutcome(ctx context.Context, receipt Receipt, removalID, revision int64, state, reason string) (Receipt, error) {
	if err := s.finishRemoval(ctx, removalID, revision, state, reason); err != nil {
		return receipt, err
	}
	receipt.State, receipt.Reason = state, reason
	return receipt, nil
}

// CorrectionBinding is the immutable accepted identity of one grab or removal
// correction. The member denominator is the whole selected scope, not the
// members this pass happened to observe.
type CorrectionBinding struct {
	Namespace         string
	OperationID       int64
	Execution         Execution
	MemberDenominator int64
	PayloadSHA256     string
}

// CorrectionMember is one member's observed correction outcome.
type CorrectionMember struct {
	SlotID   int64
	Outcome  string
	Evidence string
}

func (b CorrectionBinding) validate() error {
	if err := b.Execution.validate(); err != nil {
		return err
	}
	if (b.Namespace != "grab" && b.Namespace != "removal") || b.OperationID <= 0 || b.MemberDenominator <= 0 || !validDigest(b.PayloadSHA256) {
		return ErrInvalidRequest
	}
	return nil
}

// RecordCorrection writes one immutable accepted correction and its members. A
// replay of the same namespace, operation and payload with the same binding
// returns the accepted id; the same payload under a changed binding is a
// conflict; a changed payload is a new correction for the same operation.
func (s *Service) RecordCorrection(ctx context.Context, actor auth.Actor, binding CorrectionBinding, members []CorrectionMember) (int64, error) {
	if err := binding.validate(); err != nil {
		return 0, err
	}
	if int64(len(members)) != binding.MemberDenominator {
		return 0, ErrInvalidRequest
	}
	seen := map[int64]bool{}
	parts := make([]string, 0, len(members))
	for _, member := range members {
		if member.SlotID <= 0 || seen[member.SlotID] || len(member.Evidence) > 4096 {
			return 0, ErrInvalidRequest
		}
		switch member.Outcome {
		case "succeeded", "failed", "remaining_fault", "reconciling":
		default:
			return 0, ErrInvalidRequest
		}
		seen[member.SlotID] = true
		parts = append(parts, fmt.Sprintf("%d\x00%s\x00%s", member.SlotID, member.Outcome, member.Evidence))
	}
	scope, err := s.correctionScope(ctx, binding, members)
	if err != nil {
		return 0, err
	}
	execution, err := s.authorizeExecution(ctx, actor, binding.Execution.ID, &scope)
	if err != nil {
		return 0, err
	}
	binding.Execution = execution
	bindingDigest := correctionDigest(binding, parts)
	var id int64
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		existing, err := q.GetGrabCorrection(ctx, storedb.GetGrabCorrectionParams{Namespace: binding.Namespace, OperationID: binding.OperationID, PayloadSha256: binding.PayloadSHA256})
		switch {
		case err == nil:
			if existing.BindingSha256 != bindingDigest {
				return ErrCorrectionConflict
			}
			id = existing.ID
			return nil
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		id, err = q.InsertGrabCorrection(ctx, storedb.InsertGrabCorrectionParams{
			Namespace: binding.Namespace, OperationID: binding.OperationID, ExecutionID: binding.Execution.ID,
			SubjectKey: binding.Execution.SubjectKey, MemberDenominator: binding.MemberDenominator,
			PayloadSha256: binding.PayloadSHA256, BindingSha256: bindingDigest, State: "accepted", CreatedAt: s.now().Unix(),
		})
		if err != nil {
			return err
		}
		for i, member := range members {
			if err := q.InsertGrabCorrectionMember(ctx, storedb.InsertGrabCorrectionMemberParams{
				CorrectionID: id, Ordinal: int64(i + 1), SlotID: member.SlotID, Outcome: member.Outcome, CheckEvidence: member.Evidence,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	return id, err
}

// CorrectionView is one accepted correction and its members.
type CorrectionView struct {
	ID                int64              `json:"id"`
	Namespace         string             `json:"namespace"`
	OperationID       int64              `json:"operationId"`
	MemberDenominator int64              `json:"memberDenominator"`
	State             string             `json:"state"`
	Members           []CorrectionMember `json:"members"`
}

// correctionScope resolves the corrected operation's selected work and proves
// the supplied member set is exactly that work's selected scope.
func (s *Service) correctionScope(ctx context.Context, binding CorrectionBinding, members []CorrectionMember) (executionScope, error) {
	var workID int64
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		switch binding.Namespace {
		case "grab":
			intent, err := q.GetGrabIntent(ctx, binding.OperationID)
			if err != nil {
				return err
			}
			workID = intent.SelectedWorkID
		case "removal":
			removal, err := q.GetGrabRemoval(ctx, binding.OperationID)
			if err != nil {
				return err
			}
			workID = removal.SelectedWorkID
		}
		selected, err := q.ListSelectedMembers(ctx, workID)
		if err != nil {
			return err
		}
		if len(selected) != len(members) {
			return ErrInvalidRequest
		}
		slots := make(map[int64]bool, len(selected))
		for _, member := range selected {
			slots[member.SlotID] = true
		}
		for _, member := range members {
			if !slots[member.SlotID] {
				return ErrInvalidRequest
			}
		}
		return nil
	})
	if errors.Is(err, sql.ErrNoRows) {
		return executionScope{}, ErrIntentConflict
	}
	if err != nil {
		return executionScope{}, err
	}
	return correctionExecutionScope(binding, members, workID), nil
}

// Correction reads the latest accepted correction for an operation.
func (s *Service) Correction(ctx context.Context, namespace string, operationID int64) (CorrectionView, error) {
	if (namespace != "grab" && namespace != "removal") || operationID <= 0 {
		return CorrectionView{}, ErrInvalidRequest
	}
	var view CorrectionView
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		row, err := q.GetLatestGrabCorrection(ctx, storedb.GetLatestGrabCorrectionParams{Namespace: namespace, OperationID: operationID})
		if err != nil {
			return err
		}
		view = CorrectionView{ID: row.ID, Namespace: row.Namespace, OperationID: row.OperationID, MemberDenominator: row.MemberDenominator, State: row.State}
		members, err := q.ListGrabCorrectionMembers(ctx, row.ID)
		if err != nil {
			return err
		}
		for _, member := range members {
			view.Members = append(view.Members, CorrectionMember{SlotID: member.SlotID, Outcome: member.Outcome, Evidence: member.CheckEvidence})
		}
		return nil
	})
	return view, err
}

// authorizeExecution rechecks the caller's server-owned principal inside the
// read snapshot, then proves the durable execution row names that installation
// and subject and the exact operation, resource and payload. The request body
// never supplies identity: it only names the execution to check, and the
// returned binding is read from the row.
func (s *Service) authorizeExecution(ctx context.Context, actor auth.Actor, executionID int64, scope *executionScope) (Execution, error) {
	if executionID <= 0 {
		return Execution{}, ErrInvalidRequest
	}
	bound := Execution{ID: executionID}
	var operationKind, resourceKind, payload, rowBinding string
	var resourceID, expiresAt int64
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		principal, err := actor.Recheck(ctx, q, auth.RightLibraryManage, s.now().UTC(), s.current)
		if err != nil {
			return err
		}
		subject, err := auth.PersistentSubjectFor(principal)
		if err != nil {
			return err
		}
		err = tx.QueryRowContext(ctx, `SELECT installation_id, subject_kind, subject_key, operation_kind, resource_kind,
			resource_id, payload_sha256, binding_sha256, expires_at
			FROM auth_execution WHERE id = ?`, executionID).
			Scan(&bound.InstallationID, &bound.SubjectKind, &bound.SubjectKey, &operationKind, &resourceKind,
				&resourceID, &payload, &rowBinding, &expiresAt)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrInvalidRequest
		}
		if err != nil {
			return err
		}
		if err := auth.ValidatePersistentSubject(bound.InstallationID, subject); err != nil {
			return err
		}
		if bound.SubjectKind != string(subject.Kind) || bound.SubjectKey != string(subject.Key) {
			return ErrInvalidRequest
		}
		if expiresAt <= s.now().Unix() {
			return ErrInvalidRequest
		}
		if scope == nil {
			return nil
		}
		if operationKind != scope.kind || resourceKind != scope.resource || resourceID != scope.resourceID ||
			payload != scope.payload || rowBinding != executionBindingDigest(bound, *scope) {
			return ErrInvalidRequest
		}
		return nil
	})
	if err != nil {
		return Execution{}, err
	}
	return bound, nil
}

// selectionLive proves the cached interactive selection still names this exact
// release revision and has not expired.
func (s *Service) selectionLive(ctx context.Context, req Request, retained Release) error {
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		row, err := storedb.New(tx).GetGrabSelection(ctx, storedb.GetGrabSelectionParams{
			SearchID: int64(req.Release.SearchID), ReleaseID: int64(req.Release.ID),
		})
		if err != nil {
			return err
		}
		if row.ReleaseRevision != req.Release.Revision || row.ExpiresAt <= s.now().Unix() {
			return &ReleaseExpiredError{Title: retained.Title}
		}
		return nil
	})
	if errors.Is(err, sql.ErrNoRows) {
		return &ReleaseExpiredError{Title: retained.Title}
	}
	return err
}

func (s *Service) existingReceipt(ctx context.Context, req Request) (Receipt, bool, error) {
	var work storedb.SelectedWork
	var intent storedb.GrabIntent
	var submission storedb.GrabSubmission
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		var err error
		work, err = q.FindSelectedWork(ctx, storedb.FindSelectedWorkParams{ClientID: req.ClientID, ReleaseID: int64(req.Release.ID)})
		if err != nil {
			return err
		}
		intent, err = q.GetGrabIntentByWork(ctx, work.ID)
		if err != nil {
			return err
		}
		submission, err = q.GetGrabSubmission(ctx, intent.ID)
		if err != nil {
			return err
		}
		return sameMemberScope(ctx, q, work.ID, req.Slots)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return Receipt{}, false, nil
	}
	if err != nil {
		return Receipt{}, false, err
	}
	receipt := receiptOf(work, intent, submission)
	receipt.Replayed = true
	if intent.Kind == "magnet" {
		var locator string
		if err := s.db.Read(ctx, func(tx *sql.Tx) error {
			artifact, err := storedb.New(tx).GetReleaseArtifact(ctx, intent.ArtifactID)
			if err != nil {
				return err
			}
			locator = artifact.Locator
			return nil
		}); err != nil {
			return Receipt{}, false, err
		}
		receipt.Magnet = locator
	}
	if view, ok, err := s.handoffByIntent(ctx, intent.ID); err != nil {
		return Receipt{}, false, err
	} else if ok {
		receipt.HandoffID = view.ID
		receipt.State, receipt.Reason, receipt.ItemID = view.State, view.Reason, ""
	}
	return receipt, true, nil
}

// sameMemberScope refuses a replay or adopted work whose selected members are
// not exactly the request's slot set.
func sameMemberScope(ctx context.Context, q *storedb.Queries, workID int64, slots []int64) error {
	members, err := q.ListSelectedMembers(ctx, workID)
	if err != nil {
		return err
	}
	if len(members) != len(slots) {
		return ErrIntentConflict
	}
	requested := make(map[int64]bool, len(slots))
	for _, slot := range slots {
		requested[slot] = true
	}
	for _, member := range members {
		if !requested[member.SlotID] {
			return ErrIntentConflict
		}
	}
	return nil
}

// retainedRelease proves the request names the release, revision, search,
// query, artifact, key and protocol the retained rows still carry, and returns
// the identity the durable rows own. A caller's rewritten title is ignored: the
// retained release is the only durable title.
func (s *Service) retainedRelease(ctx context.Context, release Release) (Release, error) {
	var row storedb.ReleaseCache
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		row, err = storedb.New(tx).GetRelease(ctx, int64(release.ID))
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return Release{}, ErrReleaseExpired
	}
	if err != nil {
		return Release{}, err
	}
	if row.Revision != release.Revision || !row.SearchID.Valid || row.SearchID.Int64 != int64(release.SearchID) ||
		!row.QueryID.Valid || row.QueryID.Int64 != int64(release.QueryID) {
		return Release{}, &ReleaseExpiredError{Title: row.Name}
	}
	if row.Key != release.Key || client.Protocol(row.Protocol) != release.Protocol {
		return Release{}, &ReleaseExpiredError{Title: row.Name}
	}
	var kind string
	err = s.db.Read(ctx, func(tx *sql.Tx) error {
		artifact, err := storedb.New(tx).GetReleaseArtifact(ctx, release.ArtifactID)
		if err != nil {
			return err
		}
		kind = artifact.Kind
		return nil
	})
	if errors.Is(err, sql.ErrNoRows) {
		return Release{}, ErrArtifactUnavailable
	}
	if err != nil {
		return Release{}, err
	}
	if !row.ArtifactID.Valid || row.ArtifactID.Int64 != release.ArtifactID || kind != release.ArtifactKind {
		return Release{}, ErrArtifactUnavailable
	}
	return Release{
		ID: indexer.ReleaseID(row.ID), Revision: row.Revision,
		SearchID: indexer.SearchID(row.SearchID.Int64), QueryID: indexer.QueryID(row.QueryID.Int64),
		ArtifactID: release.ArtifactID, ArtifactKind: kind,
		Key: row.Key, Title: row.Name, Protocol: client.Protocol(row.Protocol),
	}, nil
}

// prepare streams one artifact into a bounded spool, or reports the magnet
// redirect. A refused decode leaves no artifact and no intent.
func (s *Service) prepare(ctx context.Context, release Release) (client.Artifact, decode.Manifest, string, string, func(), error) {
	if release.ArtifactKind == "magnet" {
		if s.fetcher == nil {
			return client.Artifact{}, decode.Manifest{}, "", "", nil, ErrArtifactUnavailable
		}
		result, err := s.fetcher.FetchArtifact(ctx, releaseRef(release), nil)
		if err != nil {
			return client.Artifact{}, decode.Manifest{}, "", "", nil, err
		}
		if result.Magnet == "" {
			return client.Artifact{}, decode.Manifest{}, "", "", nil, ErrArtifactUnavailable
		}
		if err := validateMagnet(result.Magnet); err != nil {
			return client.Artifact{}, decode.Manifest{}, "", "", nil, err
		}
		return client.Artifact{}, decode.Manifest{Kind: "magnet", SHA256: sha256String(result.Magnet)}, result.Magnet, "magnet", nil, nil
	}
	if s.fetcher == nil || s.spool == nil {
		return client.Artifact{}, decode.Manifest{}, "", "", nil, ErrArtifactUnavailable
	}
	writer, err := s.spool.Begin(release.ArtifactKind)
	if err != nil {
		return client.Artifact{}, decode.Manifest{}, "", "", nil, err
	}
	sink := &outbound.BodySink{MaxDecodedBytes: writer.Max(), Consume: writer.Consume}
	result, err := s.fetcher.FetchArtifact(ctx, releaseRef(release), sink)
	if err != nil {
		writer.Cleanup()
		return client.Artifact{}, decode.Manifest{}, "", "", nil, err
	}
	if result.Magnet != "" {
		writer.Cleanup()
		if err := validateMagnet(result.Magnet); err != nil {
			return client.Artifact{}, decode.Manifest{}, "", "", nil, err
		}
		return client.Artifact{}, decode.Manifest{Kind: "magnet", SHA256: sha256String(result.Magnet)}, result.Magnet, "magnet", nil, nil
	}
	artifact, manifest, err := writer.Finish()
	if err != nil {
		writer.Cleanup()
		return client.Artifact{}, decode.Manifest{}, "", "", nil, err
	}
	return artifact, manifest, "", release.ArtifactKind, writer.Cleanup, nil
}

func (s *Service) commitIntent(ctx context.Context, req Request, release Release, kind, magnet string, manifest decode.Manifest) (Receipt, bool, error) {
	now := s.now().Unix()
	manifestSum := manifest.SHA256
	if magnet != "" {
		manifestSum = sha256String(magnet)
	}
	intentSum := intentDigest(req, release, kind, manifestSum)
	var receipt Receipt
	var adopted bool
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		workID, err := q.InsertSelectedWork(ctx, storedb.InsertSelectedWorkParams{
			ClientID: req.ClientID, ReleaseID: int64(release.ID), ExecutionID: req.Execution.ID,
			InstallationID: req.Execution.InstallationID, SubjectKind: req.Execution.SubjectKind, SubjectKey: req.Execution.SubjectKey,
			Protocol: string(release.Protocol), ReleaseKey: release.Key, State: "accepted", Revision: 1,
			CreatedAt: now, UpdatedAt: now,
		})
		if errors.Is(err, sql.ErrNoRows) {
			// An equivalent concurrent grab won the client/release key. Its
			// committed intent is the accepted work; this request adopts it.
			work, err := q.FindSelectedWork(ctx, storedb.FindSelectedWorkParams{ClientID: req.ClientID, ReleaseID: int64(release.ID)})
			if err != nil {
				return err
			}
			intent, err := q.GetGrabIntentByWork(ctx, work.ID)
			if err != nil {
				return err
			}
			submission, err := q.GetGrabSubmission(ctx, intent.ID)
			if err != nil {
				return err
			}
			if err := sameMemberScope(ctx, q, work.ID, req.Slots); err != nil {
				return err
			}
			receipt = receiptOf(work, intent, submission)
			receipt.Replayed = true
			adopted = true
			if intent.Kind == "magnet" {
				artifact, err := q.GetReleaseArtifact(ctx, intent.ArtifactID)
				if err != nil {
					return err
				}
				receipt.Magnet = artifact.Locator
			}
			return nil
		}
		if err != nil {
			return err
		}
		for i, slot := range req.Slots {
			if err := q.InsertSelectedMember(ctx, storedb.InsertSelectedMemberParams{
				SelectedWorkID: workID, SlotID: slot, Ordinal: int64(i + 1), State: "pending",
			}); err != nil {
				return err
			}
		}
		intentID, err := q.InsertGrabIntent(ctx, storedb.InsertGrabIntentParams{
			SelectedWorkID: workID, ClientID: req.ClientID, ReleaseID: int64(release.ID), ReleaseRevision: release.Revision,
			SearchID: int64(release.SearchID), QueryID: int64(release.QueryID), ArtifactID: release.ArtifactID,
			ExecutionID: req.Execution.ID, Protocol: string(release.Protocol), Kind: kind,
			Title:          release.Title,
			ManifestSha256: manifestSum, IntentSha256: intentSum, State: "pending", Revision: 1,
			CreatedAt: now, UpdatedAt: now,
		})
		if err != nil {
			return err
		}
		if err := retainGrabOriginals(ctx, tx, req, release, now); err != nil {
			return err
		}
		submissionID, err := q.InsertGrabSubmission(ctx, storedb.InsertGrabSubmissionParams{
			IntentID: intentID, Attempt: 1, State: "pending", Revision: 1, CreatedAt: now, UpdatedAt: now,
		})
		if err != nil {
			return err
		}
		if magnet == "" {
			// The validated spool is durable before the add can read it.
			if _, err := q.SealReleaseArtifact(ctx, storedb.SealReleaseArtifactParams{
				Sha256:        sql.NullString{String: manifest.SHA256, Valid: true},
				InfohashV1:    sql.NullString{String: manifest.InfoHashV1, Valid: manifest.InfoHashV1 != ""},
				InfohashV2:    sql.NullString{String: manifest.InfoHashV2, Valid: manifest.InfoHashV2 != ""},
				SizeBytes:     sql.NullInt64{Int64: manifest.SizeBytes, Valid: true},
				DecodedLength: sql.NullInt64{Int64: manifest.SizeBytes, Valid: true},
				ID:            release.ArtifactID,
			}); err != nil {
				return err
			}
		} else {
			// The accepted magnet replaces the feed's HTTP locator in the same
			// transaction as the intent, so replay and adopt return the exact
			// link the client received. A 40-character btih is also retained as
			// the artifact's v1 infohash, the exact post-add identity a client
			// that returns no item id is later observed under.
			infohash := magnetInfohash(magnet)
			if len(infohash) != 40 {
				infohash = ""
			}
			if _, err := tx.ExecContext(ctx, `UPDATE release_artifact SET locator = ?,
				infohash_v1 = CASE WHEN ? = '' THEN infohash_v1 ELSE ? END WHERE id = ?`,
				magnet, infohash, infohash, release.ArtifactID); err != nil {
				return err
			}
		}
		receipt = Receipt{
			SelectedWorkID: workID, IntentID: intentID, SubmissionID: submissionID,
			ClientID: req.ClientID, ReleaseKey: release.Key, Protocol: release.Protocol,
			Kind: kind, State: "pending", Magnet: magnet, Revision: 1,
		}
		return nil
	})
	return receipt, adopted && err == nil, err
}

func (s *Service) outcome(ctx context.Context, receipt Receipt, ref client.ItemRef, err error) (Receipt, error) {
	reason := reasonWord(err)
	if unknownOutcome(err) {
		receipt.State, receipt.Reason, receipt.ItemID = "unknown", "unknown_outcome", ref.ItemID
		if persistErr := s.recordSubmission(ctx, receipt, "unknown", ref.ItemID, "unknown_outcome"); persistErr != nil {
			// The store does not carry the unknown outcome, so there is nothing to
			// reconcile yet: report the write failure rather than a receipt.
			return receipt, fmt.Errorf("grab: record unknown outcome: %w", persistErr)
		}
		return receipt, fmt.Errorf("%w: %v", ErrUnknownOutcome, err)
	}
	receipt.State, receipt.Reason = "failed", reason
	if persistErr := s.recordSubmission(ctx, receipt, "failed", ref.ItemID, reason); persistErr != nil {
		return receipt, errors.Join(err, persistErr)
	}
	return receipt, err
}

func (s *Service) accepted(ctx context.Context, receipt Receipt, ref client.ItemRef, name string) (Receipt, error) {
	receipt.State, receipt.ItemID = "submitted", ref.ItemID
	now := s.now().Unix()
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		submission, err := q.GetGrabSubmission(ctx, receipt.IntentID)
		if err != nil {
			return err
		}
		if _, err := q.UpdateGrabSubmission(ctx, storedb.UpdateGrabSubmissionParams{
			State: "submitted", ItemID: ref.ItemID, Reason: "", UpdatedAt: now, ID: submission.ID, Revision: submission.Revision,
		}); err != nil {
			return err
		}
		if ref.ItemID != "" {
			observations, err := q.ListGrabObservations(ctx, submission.ID)
			if err != nil {
				return err
			}
			if _, err := q.InsertGrabObservation(ctx, storedb.InsertGrabObservationParams{
				SubmissionID: submission.ID, Ordinal: int64(len(observations)), ItemID: ref.ItemID,
				Name: name, SizeBytes: 0, State: "observed", ObservedAt: now,
			}); err != nil {
				return err
			}
		}
		intent, err := q.GetGrabIntent(ctx, receipt.IntentID)
		if err != nil {
			return err
		}
		if _, err := q.UpdateGrabIntentState(ctx, storedb.UpdateGrabIntentStateParams{
			State: "submitted", UpdatedAt: now, ID: intent.ID, Revision: intent.Revision,
		}); err != nil {
			return err
		}
		work, err := q.GetSelectedWork(ctx, receipt.SelectedWorkID)
		if err != nil {
			return err
		}
		_, err = q.UpdateSelectedWorkState(ctx, storedb.UpdateSelectedWorkStateParams{
			State: "submitted", UpdatedAt: now, ID: work.ID, Revision: work.Revision,
		})
		return err
	})
	return receipt, err
}

func (s *Service) failSubmission(ctx context.Context, receipt Receipt, reason string) error {
	return s.recordSubmission(ctx, receipt, "failed", "", reason)
}

func (s *Service) recordSubmission(ctx context.Context, receipt Receipt, state, itemID, reason string) error {
	now := s.now().Unix()
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		submission, err := q.GetGrabSubmission(ctx, receipt.IntentID)
		if err != nil {
			return err
		}
		if _, err := q.UpdateGrabSubmission(ctx, storedb.UpdateGrabSubmissionParams{
			State: state, ItemID: itemID, Reason: reason, UpdatedAt: now, ID: submission.ID, Revision: submission.Revision,
		}); err != nil {
			return err
		}
		intent, err := q.GetGrabIntent(ctx, receipt.IntentID)
		if err != nil {
			return err
		}
		if _, err := q.UpdateGrabIntentState(ctx, storedb.UpdateGrabIntentStateParams{
			State: state, UpdatedAt: now, ID: intent.ID, Revision: intent.Revision,
		}); err != nil {
			return err
		}
		work, err := q.GetSelectedWork(ctx, receipt.SelectedWorkID)
		if err != nil {
			return err
		}
		_, err = q.UpdateSelectedWorkState(ctx, storedb.UpdateSelectedWorkStateParams{
			State: state, UpdatedAt: now, ID: work.ID, Revision: work.Revision,
		})
		return err
	})
}

func (s *Service) finishRemoval(ctx context.Context, removalID, revision int64, state, reason string) error {
	now := s.now().Unix()
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		if _, err := q.UpdateGrabRemovalState(ctx, storedb.UpdateGrabRemovalStateParams{
			State: state, Reason: reason, UpdatedAt: now, ID: removalID, Revision: revision,
		}); err != nil {
			return err
		}
		row, err := q.GetGrabRemoval(ctx, removalID)
		if err != nil {
			return err
		}
		if state == "removed" {
			_, err = q.SetSelectedMemberState(ctx, storedb.SetSelectedMemberStateParams{
				State: "removed", SelectedWorkID: row.SelectedWorkID, SlotID: row.SlotID,
			})
		}
		return err
	})
}

func (s *Service) intentOf(ctx context.Context, workID int64) (storedb.GrabIntent, error) {
	var intent storedb.GrabIntent
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		intent, err = storedb.New(tx).GetGrabIntentByWork(ctx, workID)
		return err
	})
	return intent, err
}

func (s *Service) submissionOf(ctx context.Context, intentID int64) (storedb.GrabSubmission, error) {
	var submission storedb.GrabSubmission
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		submission, err = storedb.New(tx).GetGrabSubmission(ctx, intentID)
		return err
	})
	return submission, err
}

func getRemoval(ctx context.Context, tx *sql.Tx, workID, slotID, executionID int64) (storedb.GrabRemoval, error) {
	var row storedb.GrabRemoval
	err := tx.QueryRowContext(ctx, `SELECT id, selected_work_id, slot_id, execution_id, effect, state, reason, revision, created_at, updated_at
		FROM grab_removal WHERE selected_work_id = ? AND slot_id = ? AND execution_id = ?`, workID, slotID, executionID).
		Scan(&row.ID, &row.SelectedWorkID, &row.SlotID, &row.ExecutionID, &row.Effect, &row.State, &row.Reason, &row.Revision, &row.CreatedAt, &row.UpdatedAt)
	return row, err
}

func receiptOf(work storedb.SelectedWork, intent storedb.GrabIntent, submission storedb.GrabSubmission) Receipt {
	return Receipt{
		SelectedWorkID: work.ID, IntentID: intent.ID, SubmissionID: submission.ID,
		ClientID: work.ClientID, ReleaseKey: work.ReleaseKey, Protocol: client.Protocol(work.Protocol),
		Kind: intent.Kind, State: submission.State, Reason: submission.Reason, ItemID: submission.ItemID,
		Revision: work.Revision,
	}
}

// locate asks the client for the exact stored item, else matches by the retained
// title among a bounded sync. A missing item is reported, never replaced.
func locate(ctx context.Context, driver client.Driver, ref client.ItemRef, title string) (client.SelectedMember, error) {
	if ref.ItemID != "" {
		return driver.Locate(ctx, ref)
	}
	members, err := driver.Sync(ctx)
	if err != nil {
		return client.SelectedMember{}, err
	}
	if len(members) > maxObserved {
		members = members[:maxObserved]
	}
	for _, member := range members {
		if member.Name == title {
			return member, nil
		}
	}
	return client.SelectedMember{}, client.ErrItemNotFound
}

func releaseRef(release Release) indexer.ReleaseRef {
	return indexer.ReleaseRef{
		ID: release.ID, SourceID: 0, SearchID: release.SearchID, QueryID: release.QueryID,
		Key: release.Key, Revision: release.Revision,
	}
}

func intentDigest(req Request, release Release, kind, manifestSum string) string {
	parts := []string{
		"boxset.grab.intent", "1", req.ClientID, req.Execution.InstallationID, req.Execution.SubjectKind, req.Execution.SubjectKey,
		fmt.Sprint(release.ID), fmt.Sprint(release.Revision), fmt.Sprint(release.SearchID), fmt.Sprint(release.QueryID),
		fmt.Sprint(release.ArtifactID), fmt.Sprint(req.Execution.ID), string(release.Protocol), kind,
		release.Key, release.Title, manifestSum,
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

func correctionPayloadDigest(binding CorrectionBinding, members []CorrectionMember) string {
	parts := []string{
		"boxset.correction.payload", "1", binding.Namespace, fmt.Sprint(binding.OperationID),
		fmt.Sprint(binding.MemberDenominator), binding.PayloadSHA256,
	}
	for _, member := range members {
		parts = append(parts, fmt.Sprint(member.SlotID), member.Outcome, member.Evidence)
	}
	return sha256String(strings.Join(parts, "\x00"))
}

// correctionExecutionScope names the operation a correction execution
// authorizes: the namespace, its operation payload and the corrected selected
// work with the whole member denominator.
func correctionExecutionScope(binding CorrectionBinding, members []CorrectionMember, workID int64) executionScope {
	return executionScope{kind: binding.Namespace, resource: "selected_work", resourceID: workID, payload: correctionPayloadDigest(binding, members)}
}

func correctionDigest(binding CorrectionBinding, members []string) string {
	parts := []string{
		"boxset.grab.correction", "1", binding.Namespace, fmt.Sprint(binding.OperationID), fmt.Sprint(binding.Execution.ID),
		binding.Execution.SubjectKey, fmt.Sprint(binding.MemberDenominator), binding.PayloadSHA256,
	}
	parts = append(parts, members...)
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

func memberState(decision string) string {
	if decision == "admitted" {
		return "admitted"
	}
	return "pending"
}

func unknownOutcome(err error) bool {
	var refusal *outbound.Error
	if errors.As(err, &refusal) {
		return refusal.Unknown
	}
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
}

func reasonWord(err error) string {
	var refusal *outbound.Error
	if errors.As(err, &refusal) && refusal.Reason != "" {
		return refusal.Reason
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, client.ErrConfigField):
		return "client_refused"
	}
	return "add_failed"
}

func sha256String(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func validDigest(value string) bool {
	if len(value) != 64 || strings.ToLower(value) != value {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

// Spool is one rooted directory of validated artifact files. The directory is
// owned by the installation; a file name is random and carries no user input.
type Spool struct {
	path string
	root *os.Root
}

// OpenSpool creates the directory when absent and opens it as a root. Every
// artifact path is resolved beneath that root.
func OpenSpool(dir string) (*Spool, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, ErrInvalidRequest
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return &Spool{path: dir, root: root}, nil
}

// Close releases the rooted directory handle. Sealed artifact files remain.
func (s *Spool) Close() error {
	if s == nil || s.root == nil {
		return nil
	}
	return s.root.Close()
}

// Begin opens one fresh spool file for kind. The bounded decoder decides whether
// the complete document is admitted; an unread or refused stream is removed.
func (s *Spool) Begin(kind string) (*SpoolWriter, error) {
	if s == nil || s.root == nil {
		return nil, ErrArtifactUnavailable
	}
	var max int64
	switch kind {
	case "torrent":
		max = decode.MaxTorrentBytes
	case "nzb":
		max = decode.MaxNZBBytes
	default:
		return nil, ErrSpoolKind
	}
	name, err := randomName()
	if err != nil {
		return nil, err
	}
	file, err := s.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	return &SpoolWriter{spool: s, name: name, kind: kind, max: max, file: file}, nil
}

// SpoolWriter is one artifact stream being validated into a rooted file.
type SpoolWriter struct {
	spool    *Spool
	name     string
	kind     string
	max      int64
	file     *os.File
	written  int64
	manifest decode.Manifest
	consumed bool
	finished bool
}

// Max is the inclusive decoded cap the consumer must charge.
func (w *SpoolWriter) Max() int64 { return w.max }

// Consume reads the complete document through its bounded decoder, writing the
// same bytes to the spool file. A decoder refusal is returned unchanged and the
// caller removes the file.
func (w *SpoolWriter) Consume(_ context.Context, r io.Reader) error {
	if w.consumed {
		return ErrSpoolKind
	}
	w.consumed = true
	tee := io.TeeReader(r, &spoolCountWriter{w: w})
	var (
		manifest decode.Manifest
		err      error
	)
	switch w.kind {
	case "torrent":
		manifest, err = decode.Torrent(tee, w.max)
	case "nzb":
		manifest, err = decode.NZB(tee, w.max)
	default:
		return ErrSpoolKind
	}
	if err != nil {
		return err
	}
	w.manifest = manifest
	return nil
}

// Finish makes the validated file durable and returns the client artifact. The
// artifact reopens the exact file at byte zero and refuses a changed size.
func (w *SpoolWriter) Finish() (client.Artifact, decode.Manifest, error) {
	if !w.consumed || w.finished {
		return client.Artifact{}, decode.Manifest{}, ErrSpoolKind
	}
	if err := w.file.Sync(); err != nil {
		return client.Artifact{}, decode.Manifest{}, err
	}
	info, err := w.file.Stat()
	if err != nil {
		return client.Artifact{}, decode.Manifest{}, err
	}
	if info.Size() != w.written {
		return client.Artifact{}, decode.Manifest{}, ErrSpoolChanged
	}
	if err := w.file.Close(); err != nil {
		return client.Artifact{}, decode.Manifest{}, err
	}
	w.file = nil
	if err := syncDir(w.spool.path); err != nil {
		return client.Artifact{}, decode.Manifest{}, err
	}
	w.finished = true
	size := w.written
	artifact := client.Artifact{
		Kind:      w.kind,
		SizeBytes: size,
		Open: func(context.Context) (io.ReadCloser, error) {
			file, err := w.spool.root.Open(w.name)
			if err != nil {
				return nil, err
			}
			stat, err := file.Stat()
			if err != nil {
				_ = file.Close()
				return nil, err
			}
			if stat.Size() != size {
				_ = file.Close()
				return nil, ErrSpoolChanged
			}
			return file, nil
		},
	}
	return artifact, w.manifest, nil
}

// Cleanup removes the spool file, whether it was sealed or refused.
func (w *SpoolWriter) Cleanup() {
	if w == nil {
		return
	}
	if w.file != nil {
		_ = w.file.Close()
		w.file = nil
	}
	if w.spool != nil && w.spool.root != nil {
		_ = w.spool.root.Remove(w.name)
		_ = syncDir(w.spool.path)
	}
}

type spoolCountWriter struct {
	w *SpoolWriter
}

func (c *spoolCountWriter) Write(p []byte) (int, error) {
	n, err := c.w.file.Write(p)
	c.w.written += int64(n)
	return n, err
}

func syncDir(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return dir.Sync()
}

func randomName() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

// blocked reports whether an active blocklist row matches this release by
// infohash, or by the recorded title+protocol+indexer fallback. The check runs
// after the artifact is validated and before any intent or client effect.
func (s *Service) blocked(ctx context.Context, release Release, manifest decode.Manifest, magnet string) (bool, error) {
	infohash := manifest.InfoHashV1
	if magnet != "" {
		infohash = magnetInfohash(magnet)
	}
	var blocked bool
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		row, err := storedb.New(tx).GetRelease(ctx, int64(release.ID))
		if err != nil {
			return err
		}
		var retained indexer.Release
		if row.Body != "" {
			if err := json.Unmarshal([]byte(row.Body), &retained); err != nil {
				// An undecodable retained body cannot prove the fallback identity;
				// refuse the grab instead of matching empty fields.
				return err
			}
		}
		var n int
		// The fallback compares the retained release's own title, protocol and
		// indexer name, never a request field a caller could rewrite.
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM blocklist
			WHERE state = 'active' AND ((? <> '' AND infohash = ?) OR (title = ? AND protocol = ? AND indexer = ?))`,
			infohash, infohash, retained.Title, retained.Protocol, retained.RetainedIndexerName()).Scan(&n); err != nil {
			return err
		}
		blocked = n > 0
		return nil
	})
	return blocked, err
}

// magnetInfohash reads the btih value of one magnet URI. A missing or malformed
// value is empty, which never matches an infohash block.
func magnetInfohash(magnet string) string {
	parsed, err := url.Parse(magnet)
	if err != nil {
		return ""
	}
	xt := parsed.Query().Get("xt")
	value, ok := strings.CutPrefix(strings.ToLower(xt), "urn:btih:")
	if !ok {
		return ""
	}
	if value == "" || len(value) > 64 {
		return ""
	}
	return value
}

// --- Durable torrent blackhole handoff -------------------------------------
// One accepted submission owns at most one handoff. AcceptHandoff runs in
// the caller's transaction, rechecks the retained execution (a live actor
// when one is supplied, the automation owner otherwise), and commits the
// rooted operation and its fixed stage/publish steps before any physical
// publish. The physical result and the immutable local receipt commit in
// one later transaction; a lost acknowledgement keeps the same operation
// in unknown and is never republished under a new identity.

// HandoffRequest names the accepted intent a handoff binds. Actor is
// optional only for an automation-origin execution, whose recheck runs
// through auth.RecheckAutomationExecution inside the same transaction.
type HandoffRequest struct {
	IntentID    int64
	ExecutionID int64
	ClientID    string
	Kind        string
	ObjectPath  string
	Actor       auth.Actor
	HasActor    bool
}

// HandoffObjectView is one published watch-directory object.
type HandoffObjectView struct {
	Ordinal      int64  `json:"ordinal"`
	RelativePath string `json:"relativePath"`
	SHA256       string `json:"sha256"`
	SizeBytes    int64  `json:"sizeBytes"`
}

// HandoffView is the durable handoff and its exact ancestry.
type HandoffView struct {
	ID              int64               `json:"id"`
	Revision        int64               `json:"revision"`
	IntentID        int64               `json:"intentId"`
	OperationID     int64               `json:"operationId"`
	ClientID        string              `json:"clientId"`
	Kind            string              `json:"kind"`
	State           string              `json:"state"`
	DownstreamState string              `json:"downstreamState"`
	Reason          string              `json:"reason,omitempty"`
	Objects         []HandoffObjectView `json:"objects,omitempty"`
	CreatedAt       int64               `json:"createdAt"`
}

func handoffPayloadDigest(intentSHA, kind, objectPath string) string {
	return sha256String(strings.Join([]string{"boxset.handoff.payload", "1", intentSHA, kind, objectPath}, "\x00"))
}

func validHandoffObjectPath(p string) bool {
	if p == "" || len(p) > 1024 || strings.HasPrefix(p, "/") || strings.ContainsRune(p, 0) {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return false
		}
	}
	return true
}

// AcceptHandoff commits the handoff, its rooted operation and fixed steps
// inside tx. An exact replay returns the existing handoff; the same intent
// with different bytes is a conflict.
func (s *Service) AcceptHandoff(ctx context.Context, tx *sql.Tx, req HandoffRequest) (HandoffView, error) {
	if req.IntentID <= 0 || req.ExecutionID <= 0 || req.ClientID == "" || len(req.ClientID) > 128 ||
		(req.Kind != "torrent" && req.Kind != "magnet") || !validHandoffObjectPath(req.ObjectPath) {
		return HandoffView{}, ErrInvalidRequest
	}
	q := storedb.New(tx)
	intent, err := q.GetGrabIntent(ctx, req.IntentID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return HandoffView{}, ErrIntentConflict
		}
		return HandoffView{}, err
	}
	if intent.ExecutionID != req.ExecutionID || intent.ClientID != req.ClientID {
		return HandoffView{}, ErrIntentConflict
	}
	var origin, instID, subjKind, subjKey, opKind, resKind, payload, binding string
	var resID, expiresAt int64
	err = tx.QueryRowContext(ctx, `SELECT origin, installation_id, subject_kind, subject_key,
		operation_kind, resource_kind, resource_id, payload_sha256, binding_sha256, expires_at
		FROM auth_execution WHERE id = ?`, req.ExecutionID).
		Scan(&origin, &instID, &subjKind, &subjKey, &opKind, &resKind, &resID, &payload, &binding, &expiresAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return HandoffView{}, ErrIntentConflict
		}
		return HandoffView{}, err
	}
	if expiresAt <= s.now().Unix() {
		return HandoffView{}, ErrIntentConflict
	}
	if req.HasActor {
		principal, err := req.Actor.Recheck(ctx, q, auth.RightLibraryManage, s.now().UTC(), s.current)
		if err != nil {
			return HandoffView{}, err
		}
		subject, err := auth.PersistentSubjectFor(principal)
		if err != nil {
			return HandoffView{}, err
		}
		if string(subject.Kind) != subjKind || string(subject.Key) != subjKey {
			return HandoffView{}, ErrIntentConflict
		}
	} else if origin == string(auth.ExecutionOriginClientPolicy) {
		bound := auth.ExecutionBinding{OperationKind: opKind, ResourceKind: resKind, ResourceID: resID, PayloadSHA256: payload, BindingSHA256: binding}
		if err := auth.RecheckAutomationExecution(ctx, tx, auth.ExecutionID(req.ExecutionID), bound, s.now().UTC(), s.current); err != nil {
			return HandoffView{}, err
		}
	} else {
		return HandoffView{}, ErrInvalidRequest
	}
	digest := handoffPayloadDigest(intent.IntentSha256, req.Kind, req.ObjectPath)
	var existing HandoffView
	err = scanHandoff(ctx, tx, `SELECT id, revision, submission_intent_id, operation_id, client_id, kind,
		state, downstream_state, reason, created_at FROM handoff WHERE submission_intent_id = ?`, req.IntentID, &existing)
	if err == nil {
		var existingDigest string
		if err := tx.QueryRowContext(ctx, `SELECT payload_digest FROM handoff WHERE id = ?`, existing.ID).Scan(&existingDigest); err != nil {
			return HandoffView{}, err
		}
		if existingDigest != digest {
			return HandoffView{}, ErrIntentConflict
		}
		existing.Objects, err = handoffObjects(ctx, tx, existing.ID)
		return existing, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return HandoffView{}, err
	}
	now := s.now().Unix()
	var operationID int64
	err = tx.QueryRowContext(ctx, `INSERT INTO fileplace_file_operation
		(revision, work_kind, state, authority_id, source_root, source_path, destination_root, destination_path, created_at, updated_at)
		VALUES (1, 'handoff', 'accepted', ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
		req.ExecutionID, req.ClientID, req.Kind, req.ClientID, req.ObjectPath, now, now).Scan(&operationID)
	if err != nil {
		return HandoffView{}, err
	}
	for _, step := range []struct {
		ord         int64
		kind, state string
	}{
		{1, "stage", "accepted"},
		{2, "publish", "prepared"},
	} {
		if _, err := tx.ExecContext(ctx, `INSERT INTO fileplace_effect_step
			(operation_id, ordinal, revision, kind, state, authority_id, source_root, source_path,
			 destination_root, destination_path, input_sha256, result_sha256, reason, accepted_at, observed_at)
			VALUES (?, ?, 1, ?, ?, ?, ?, ?, ?, ?, ?, NULL, '', ?, NULL)`,
			operationID, step.ord, step.kind, step.state, req.ExecutionID, req.ClientID, req.Kind,
			req.ClientID, req.ObjectPath, digest, now); err != nil {
			return HandoffView{}, err
		}
	}
	var handoffID int64
	err = tx.QueryRowContext(ctx, `INSERT INTO handoff
		(revision, submission_intent_id, operation_id, execution_id, client_id, kind, payload_digest,
		 state, downstream_state, object_count, reason, created_at, updated_at)
		VALUES (1, ?, ?, ?, ?, ?, ?, 'pending', 'unknown', 1, '', ?, ?) RETURNING id`,
		req.IntentID, operationID, req.ExecutionID, req.ClientID, req.Kind, digest, now, now).Scan(&handoffID)
	if err != nil {
		return HandoffView{}, err
	}
	return HandoffView{ID: handoffID, Revision: 1, IntentID: req.IntentID, OperationID: operationID,
		ClientID: req.ClientID, Kind: req.Kind, State: "pending", DownstreamState: "unknown", CreatedAt: now}, nil
}

func scanHandoff(ctx context.Context, tx *sql.Tx, query string, arg any, view *HandoffView) error {
	return tx.QueryRowContext(ctx, query, arg).Scan(&view.ID, &view.Revision, &view.IntentID,
		&view.OperationID, &view.ClientID, &view.Kind, &view.State, &view.DownstreamState, &view.Reason, &view.CreatedAt)
}

func handoffObjects(ctx context.Context, tx *sql.Tx, handoffID int64) ([]HandoffObjectView, error) {
	rows, err := tx.QueryContext(ctx, `SELECT ordinal, relative_path, sha256, size_bytes
		FROM handoff_object WHERE handoff_id = ? ORDER BY ordinal`, handoffID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []HandoffObjectView
	for rows.Next() {
		var o HandoffObjectView
		if err := rows.Scan(&o.Ordinal, &o.RelativePath, &o.SHA256, &o.SizeBytes); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// RecordHandoffStep advances one fixed step of the handoff operation. A
// step outside prepared/accepted is immutable evidence and refuses.
func (s *Service) RecordHandoffStep(ctx context.Context, tx *sql.Tx, handoffID, ordinal int64, state, resultSHA, reason string) error {
	if handoffID <= 0 || (ordinal != 1 && ordinal != 2) || len(resultSHA) > 64 || len(reason) > 4096 {
		return ErrInvalidRequest
	}
	switch state {
	case "applied", "unknown", "not_applied":
	default:
		return ErrInvalidRequest
	}
	var opID int64
	if err := tx.QueryRowContext(ctx, `SELECT operation_id FROM handoff WHERE id = ?`, handoffID).Scan(&opID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrIntentConflict
		}
		return err
	}
	result, err := tx.ExecContext(ctx, `UPDATE fileplace_effect_step SET state = ?, result_sha256 = COALESCE(NULLIF(?, ''), result_sha256),
		reason = ?, observed_at = ?, revision = revision + 1
		WHERE operation_id = ? AND ordinal = ? AND state IN ('prepared', 'accepted')`, state, resultSHA, reason, s.now().Unix(), opID, ordinal)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return ErrIntentConflict
	}
	return nil
}

// CommitHandoff records the physical result, the publication receipt entry
// and the immutable handoff receipt in the caller's transaction. A replay
// returns the committed view without a second receipt.
func (s *Service) CommitHandoff(ctx context.Context, tx *sql.Tx, handoffID int64, result client.HandoffResult) (HandoffView, error) {
	if handoffID <= 0 || !validHandoffObjectPath(result.RelativePath) || len(result.SHA256) != 64 || result.SizeBytes < 0 {
		return HandoffView{}, ErrInvalidRequest
	}
	var view HandoffView
	if err := scanHandoff(ctx, tx, `SELECT id, revision, submission_intent_id, operation_id, client_id, kind,
		state, downstream_state, reason, created_at FROM handoff WHERE id = ?`, handoffID, &view); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return HandoffView{}, ErrIntentConflict
		}
		return HandoffView{}, err
	}
	if view.State == "handed_off" {
		objs, err := handoffObjects(ctx, tx, view.ID)
		view.Objects = objs
		return view, err
	}
	if view.State != "pending" && view.State != "staged" && view.State != "unknown" && view.State != "reconciling" {
		return HandoffView{}, ErrIntentConflict
	}
	now := s.now().Unix()
	if _, err := tx.ExecContext(ctx, `INSERT INTO handoff_object (handoff_id, ordinal, relative_path, sha256, size_bytes)
		VALUES (?, 0, ?, ?, ?) ON CONFLICT (handoff_id, ordinal) DO NOTHING`, view.ID, result.RelativePath, result.SHA256, result.SizeBytes); err != nil {
		return HandoffView{}, err
	}
	var receiptID int64
	err := tx.QueryRowContext(ctx, `INSERT INTO fileplace_publication_receipt
		(operation_id, work_kind, file_id, source_root, source_path, destination_root, destination_path,
		 transfer_mode, bytes_read, bytes_written, source_sha256, destination_sha256, sha256, state, verified_at, committed_at)
		VALUES (?, 'handoff', NULL, ?, ?, ?, ?, 'rename', ?, ?, ?, ?, ?, 'verified', ?, ?) RETURNING id`,
		view.OperationID, view.ClientID, view.Kind, view.ClientID, result.RelativePath,
		result.SizeBytes, result.SizeBytes, result.SHA256, result.SHA256, result.SHA256, now, now).Scan(&receiptID)
	if err != nil {
		return HandoffView{}, err
	}
	_ = receiptID
	if _, err := tx.ExecContext(ctx, `INSERT INTO handoff_receipt (handoff_id, operation_id, sha256, state, committed_at)
		VALUES (?, ?, ?, 'verified', ?)`, view.ID, view.OperationID, result.SHA256, now); err != nil {
		return HandoffView{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE fileplace_effect_step SET state = 'applied', result_sha256 = ?,
		observed_at = ?, revision = revision + 1 WHERE operation_id = ? AND ordinal = 2 AND state IN ('prepared', 'accepted')`,
		result.SHA256, now, view.OperationID); err != nil {
		return HandoffView{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE handoff SET state = 'handed_off', reason = 'downstream_unknown',
		revision = revision + 1, updated_at = ? WHERE id = ?`, now, view.ID); err != nil {
		return HandoffView{}, err
	}
	view.State = "handed_off"
	view.Reason = "downstream_unknown"
	view.Objects = []HandoffObjectView{{Ordinal: 0, RelativePath: result.RelativePath, SHA256: result.SHA256, SizeBytes: result.SizeBytes}}
	return view, nil
}

// ReadHandoff reads one handoff and its objects by identity.
func (s *Service) ReadHandoff(ctx context.Context, handoffID int64) (HandoffView, error) {
	if handoffID <= 0 {
		return HandoffView{}, ErrInvalidRequest
	}
	var view HandoffView
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		if err := scanHandoff(ctx, tx, `SELECT id, revision, submission_intent_id, operation_id, client_id, kind,
			state, downstream_state, reason, created_at FROM handoff WHERE id = ?`, handoffID, &view); err != nil {
			return err
		}
		var err error
		view.Objects, err = handoffObjects(ctx, tx, view.ID)
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return HandoffView{}, ErrIntentConflict
	}
	return view, err
}

func (s *Service) markHandoff(ctx context.Context, handoffID int64, state, reason string) error {
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE handoff SET state = ?, reason = ?, revision = revision + 1, updated_at = ?
			WHERE id = ? AND state NOT IN ('handed_off')`, state, reason, s.now().Unix(), handoffID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrIntentConflict
		}
		return nil
	})
}

func (s *Service) handoffByIntent(ctx context.Context, intentID int64) (HandoffView, bool, error) {
	var view HandoffView
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		if err := scanHandoff(ctx, tx, `SELECT id, revision, submission_intent_id, operation_id, client_id, kind,
			state, downstream_state, reason, created_at FROM handoff WHERE submission_intent_id = ?`, intentID, &view); err != nil {
			return err
		}
		var err2 error
		view.Objects, err2 = handoffObjects(ctx, tx, view.ID)
		return err2
	})
	if errors.Is(err, sql.ErrNoRows) {
		return HandoffView{}, false, nil
	}
	return view, err == nil, err
}

// dispatchHandoff runs the blackhole capability for one committed intent.
// It never calls Add: a handed-off submission has no remote item, and an
// unknown outcome suppresses any second publish.
func (s *Service) dispatchHandoff(ctx context.Context, actor auth.Actor, execution Execution, receipt Receipt, retained Release, hd client.HandoffDriver, magnet string, artifact client.Artifact) (Receipt, error) {
	kind := "torrent"
	if magnet != "" {
		kind = "magnet"
	}
	objectPath := client.HandoffObjectName(retained.Key, kind)
	var view HandoffView
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		var err error
		view, err = s.AcceptHandoff(ctx, tx, HandoffRequest{
			IntentID: receipt.IntentID, ExecutionID: execution.ID, ClientID: receipt.ClientID,
			Kind: kind, ObjectPath: objectPath, Actor: actor, HasActor: true,
		})
		return err
	})
	if err != nil {
		return receipt, err
	}
	receipt.HandoffID = view.ID
	if view.State == "handed_off" {
		receipt.State, receipt.Reason, receipt.Replayed = "handed_off", "downstream_unknown", true
		return receipt, nil
	}
	if view.State == "unknown" || view.State == "reconciling" {
		receipt.State, receipt.Reason = "unknown", view.Reason
		return receipt, ErrUnknownOutcome
	}
	if view.State == "failed" {
		receipt.State, receipt.Reason = "failed", view.Reason
		return receipt, nil
	}
	submission := client.Submission{ReleaseKey: retained.Key, Title: retained.Title, Protocol: retained.Protocol, ClientID: receipt.ClientID}
	var result client.HandoffResult
	if magnet != "" {
		result, err = hd.HandoffMagnet(ctx, submission, magnet)
	} else {
		result, err = hd.Handoff(ctx, submission, artifact)
	}
	if err != nil {
		if errors.Is(err, client.ErrHandoffUnsupported) {
			_ = s.markHandoff(ctx, view.ID, "failed", "handoff_unsupported")
			receipt.State, receipt.Reason = "failed", "handoff_unsupported"
			if perr := s.failSubmission(ctx, receipt, receipt.Reason); perr != nil {
				return receipt, perr
			}
			return receipt, nil
		}
		_ = s.markHandoff(ctx, view.ID, "unknown", "handoff_unknown")
		receipt.State, receipt.Reason = "unknown", "handoff_unknown"
		return receipt, errors.Join(ErrUnknownOutcome, err)
	}
	if result.RelativePath != objectPath {
		// The driver published somewhere else than the accepted object:
		// retain unknown on the accepted identity, never a second name.
		_ = s.markHandoff(ctx, view.ID, "unknown", "handoff_unknown")
		receipt.State, receipt.Reason = "unknown", "handoff_unknown"
		return receipt, ErrUnknownOutcome
	}
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := s.CommitHandoff(ctx, tx, view.ID, result)
		return err
	})
	if err != nil {
		return receipt, err
	}
	receipt.State, receipt.Reason, receipt.Replayed = "handed_off", "downstream_unknown", result.Replayed
	return receipt, nil
}
