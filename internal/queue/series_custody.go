// SPDX-License-Identifier: GPL-3.0

package queue

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Protected payload custody: the series fence the existing cleanup owner
// reads before any disposal. GetSeriesCustody derives, from durable rows
// only, the exact known dependency set of one completed series work (the
// cleanup intents its completion handed off, joined to their tracked
// client items), the protection each dependency still carries, and what
// is actually known about its disposal. It writes nothing, sends no
// removal and admits nothing: AcceptRemoval and the cleanup handler stay
// the only disposal path, and terminal import completion is never
// reopened here. Nothing is inferred from absence: a missing or disabled
// client, an inaccessible root (an unresolved member under the recovery
// producer), a lost acknowledgement and record absence all stay distinct
// from payload disposal. A different hash never proves a distinct
// payload — identity is the client namespace (client id + item id) and
// the tracked item record; the same item id under another client is an
// isolated namespace and shares nothing.
var ErrSeriesCustodyInvalid = errors.New("queue: series custody invalid")

// Disposal knowledge for one dependency. Only CustodyDisposed means the
// payload itself was disposed; record absence never reads as disposal.
const (
	CustodyNotDisposed  = "not_disposed"
	CustodyAcknowledged = "acknowledged"
	CustodyRecordAbsent = "record_absent"
	CustodyDisposed     = "disposed"
	CustodyUnknown      = "unknown"
)

// Protection reason codes holding one dependency from disposal.
const (
	CustodyUnresolvedMember   = "unresolved_member"
	CustodyPending            = "pending"
	CustodyCompoundPayload    = "compound_payload"
	CustodySharedPayload      = "shared_payload"
	CustodyExternalDependency = "external_dependency"
	CustodyKeptByPolicy       = "kept_by_policy"
	CustodySeeding            = "seeding"
	CustodyActiveOperation    = "active_operation"
	CustodyUnknownOperation   = "unknown_operation"
	CustodyClientUnavailable  = "client_unavailable"
)

// SeriesCustodyDependency is one known cleanup dependency of the work:
// the exact tracked item record in its client namespace, any frozen
// external dependency tuple, the protections still holding it, and the
// disposal truth recorded for it.
type SeriesCustodyDependency struct {
	IntentID            int64    `json:"cleanupIntentId"`
	ItemRecordID        int64    `json:"itemRecordId"`
	ClientID            string   `json:"clientId"`
	ClientItemID        string   `json:"clientItemId"`
	Namespace           string   `json:"namespace"`
	DependencyNamespace string   `json:"dependencyNamespace,omitempty"`
	DependencyID        int64    `json:"dependencyId,omitempty"`
	DependencyRevision  int64    `json:"dependencyRevision,omitempty"`
	DependencyDigest    string   `json:"dependencyDigest,omitempty"`
	Protections         []string `json:"protections"`
	Disposal            string   `json:"disposal"`
}

// SeriesCustodyReport is the payload-custody view of one series selected
// work: unresolved retained members hold the whole work, every handed-off
// cleanup intent is listed exactly once, and Held is true while any
// member is unresolved or any dependency still carries a protection.
type SeriesCustodyReport struct {
	WorkID       int64                     `json:"selectedWorkId"`
	TitleID      int64                     `json:"titleId"`
	WorkState    string                    `json:"workState"`
	Held         bool                      `json:"held"`
	Unresolved   []int64                   `json:"unresolved"`
	Dependencies []SeriesCustodyDependency `json:"dependencies"`
}

type seriesCustodyIntent struct {
	dep         SeriesCustodyDependency
	state       string
	effect      sql.NullString
	removalOp   sql.NullInt64
	policyState string
	seedingRev  sql.NullInt64
	enabled     bool
	disposal    string
}

// GetSeriesCustody derives the protected-custody view of one series
// selected work without writing anything. Observations are the recovery
// producer's current per-member observations (root lost/changed,
// unreadable, ...): an observation naming a resolved, unretained or
// duplicated slot refuses the whole report, exactly as in recovery.
func GetSeriesCustody(ctx context.Context, tx *sql.Tx, workID int64, observations []SeriesBlockerObservation) (SeriesCustodyReport, error) {
	if workID <= 0 {
		return SeriesCustodyReport{}, fmt.Errorf("%w: work", ErrSeriesCustodyInvalid)
	}
	recovery, err := GetSeriesRecoveryReport(ctx, tx, workID, observations)
	if err != nil {
		return SeriesCustodyReport{}, err
	}
	report := SeriesCustodyReport{
		WorkID: workID, TitleID: recovery.TitleID, WorkState: recovery.WorkState,
		Unresolved:   []int64{},
		Dependencies: []SeriesCustodyDependency{},
	}
	for _, u := range recovery.Unresolved {
		report.Unresolved = append(report.Unresolved, u.SlotID)
	}

	rows, err := tx.QueryContext(ctx, `
		SELECT i.id, i.item_record_id, i.state, i.reason, i.effect, i.removal_operation_id,
			i.policy_state, i.seeding_revision,
			i.dependency_namespace, i.dependency_id, i.dependency_revision, i.dependency_digest,
			d.client_id, d.item_id, COALESCE(c.enabled, 0)
		FROM client_cleanup_intent i
		JOIN download_item d ON d.id = i.item_record_id
		LEFT JOIN client_config c ON c.id = d.client_id
		WHERE i.branch = 'completed' AND i.completion_id = ?
		ORDER BY i.id`, workID)
	if err != nil {
		return SeriesCustodyReport{}, err
	}
	defer func() { _ = rows.Close() }()
	var intents []seriesCustodyIntent
	for rows.Next() {
		var in seriesCustodyIntent
		var reason string
		var depNamespace, depDigest sql.NullString
		var depID, depRevision sql.NullInt64
		var enabled int64
		if err := rows.Scan(&in.dep.IntentID, &in.dep.ItemRecordID, &in.state, &reason, &in.effect,
			&in.removalOp, &in.policyState, &in.seedingRev,
			&depNamespace, &depID, &depRevision, &depDigest,
			&in.dep.ClientID, &in.dep.ClientItemID, &enabled); err != nil {
			return SeriesCustodyReport{}, err
		}
		in.enabled = enabled != 0
		in.dep.Namespace = in.dep.ClientID + "/" + in.dep.ClientItemID
		in.dep.DependencyNamespace = depNamespace.String
		in.dep.DependencyID = depID.Int64
		in.dep.DependencyRevision = depRevision.Int64
		in.dep.DependencyDigest = depDigest.String
		in.dep.Protections = []string{}
		in.disposal = seriesCustodyDisposal(in.state, reason, in.removalOp)
		intents = append(intents, in)
	}
	if err := rows.Err(); err != nil {
		return SeriesCustodyReport{}, err
	}
	_ = rows.Close()

	// Compound holds while more than one intent belongs to the work and
	// any sibling is not yet disposed.
	compound := len(intents) > 1
	if compound {
		allDisposed := true
		for _, in := range intents {
			if in.disposal != CustodyDisposed {
				allDisposed = false
				break
			}
		}
		compound = !allDisposed
	}

	for _, in := range intents {
		protections := []string{}
		if len(report.Unresolved) > 0 {
			protections = append(protections, CustodyUnresolvedMember)
		}
		switch in.state {
		case RemovalStateWaiting:
			protections = append(protections, CustodyPending)
		case "waiting_seed":
			protections = append(protections, CustodySeeding)
		case RemovalStatePending, "running":
			if in.removalOp.Valid {
				protections = append(protections, CustodyActiveOperation)
			} else {
				protections = append(protections, CustodyPending)
			}
		case RemovalStateUnknown, RemovalStateReconciling:
			protections = append(protections, CustodyUnknownOperation)
		}
		if in.seedingRev.Valid && in.state != "waiting_seed" {
			protections = append(protections, CustodySeeding)
		}
		if in.policyState != "configured" || (in.effect.Valid && in.effect.String == RemovalRecordOnly) {
			protections = append(protections, CustodyKeptByPolicy)
		}
		if !in.enabled {
			protections = append(protections, CustodyClientUnavailable)
		}
		if in.dep.DependencyNamespace != "" {
			protections = append(protections, CustodyExternalDependency)
		}
		var shared int64
		if err := tx.QueryRowContext(ctx, `
			SELECT EXISTS (SELECT 1 FROM client_cleanup_intent o
				WHERE o.id <> ? AND o.item_record_id = ?)`,
			in.dep.IntentID, in.dep.ItemRecordID).Scan(&shared); err != nil {
			return SeriesCustodyReport{}, err
		}
		if shared != 0 {
			protections = append(protections, CustodySharedPayload)
		}
		if compound {
			protections = append(protections, CustodyCompoundPayload)
		}
		dep := in.dep
		dep.Protections = protections
		dep.Disposal = in.disposal
		report.Dependencies = append(report.Dependencies, dep)
		if len(protections) > 0 {
			report.Held = true
		}
	}
	if len(report.Unresolved) > 0 {
		report.Held = true
	}
	return report, nil
}

func seriesCustodyDisposal(state, reason string, removalOp sql.NullInt64) string {
	switch state {
	case RemovalStateUnknown, RemovalStateReconciling:
		return CustodyUnknown
	case RemovalStateComplete:
		switch reason {
		case "payload_disposed":
			return CustodyDisposed
		case "record_absent":
			return CustodyRecordAbsent
		default:
			// An unrecognised completion reason never proves disposal.
			return CustodyUnknown
		}
	case RemovalStatePending, "running":
		if removalOp.Valid {
			return CustodyAcknowledged
		}
		return CustodyNotDisposed
	default:
		return CustodyNotDisposed
	}
}
