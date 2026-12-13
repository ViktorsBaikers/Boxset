package indexer

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// FeedConsumer is one durable delivery owner of a captured feed run. Two
// consumers may share kind and namespace identity fields except id/revision;
// the delivery PK keeps both (unique(run,release,kind) would lose one).
type FeedConsumer struct {
	Kind              string
	Namespace         string
	ID                int64
	Revision          int64
	TargetSetID       int64
	TargetSetRevision int64
	TargetDigest      string
}

// FeedCapture is the durable outcome of one shared physical fetch.
type FeedCapture struct {
	CheckpointID int64
	RunID        int64
	Deliveries   int
	State        string
}

// FeedDelivery is one retained per-consumer reference to a captured release.
type FeedDelivery struct {
	RunID             int64
	ReleaseID         int64
	ConsumerKind      string
	ConsumerNamespace string
	ConsumerID        int64
	ConsumerRevision  int64
	TargetSetID       int64
	TargetSetRevision int64
	TargetDigest      string
	Revision          int64
	State             string
}

var (
	ErrFeedNoConsumers = errors.New("indexer: feed capture needs at least one consumer")
	ErrFeedStale       = errors.New("indexer: feed checkpoint revision stale")
	ErrFeedBadConsumer = errors.New("indexer: feed consumer identity invalid")
	ErrFeedTooMany     = errors.New("indexer: feed capture over release cap")
	ErrFeedNotComplete = errors.New("indexer: feed result not complete")
	ErrFeedAckStale    = errors.New("indexer: feed delivery acknowledgement stale")
)

const maxFeedConsumers = 500

func feedDigest(parts ...string) string {
	h := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(h[:])
}

// RSSDeliver performs exactly one physical RSS fetch through the real
// Source, then durably captures its releases for every consumer before any
// checkpoint promotion. Equivalent consumers share the fetch; none loses
// its delivery row.
func (s *Source) RSSDeliver(ctx context.Context, id SourceID, storedMinutes int, park func(context.Context, func(context.Context) error) error, consumers []FeedConsumer) (FeedCapture, RSSResult, error) {
	result, err := s.RSS(ctx, id, storedMinutes, park)
	if err != nil {
		return FeedCapture{}, result, err
	}
	capture, err := s.CaptureFeed(ctx, id, result, consumers)
	return capture, result, err
}

// CaptureFeed commits the run, every per-consumer delivery reference and
// the checkpoint CAS in one writer transaction. Crash before commit loses
// nothing durable; crash after commit keeps every pending delivery for
// resume without a new fetch allowance.
// Queries mirror internal/store/queries/indexers.sql feed statements;
// sqlc generation is broken at base on trigger migrations, so generated
// bindings land when generation recovers (shortcut).
func (s *Source) CaptureFeed(ctx context.Context, id SourceID, result RSSResult, consumers []FeedConsumer) (FeedCapture, error) {
	if result.State != "complete" {
		return FeedCapture{}, ErrFeedNotComplete
	}
	if len(consumers) == 0 {
		return FeedCapture{}, ErrFeedNoConsumers
	}
	if len(consumers) > maxFeedConsumers || len(result.Releases) > 1000000 {
		return FeedCapture{}, ErrFeedTooMany
	}
	seen := map[string]bool{}
	for _, c := range consumers {
		key := fmt.Sprintf("%s/%s/%d/%d", c.Kind, c.Namespace, c.ID, c.Revision)
		if c.Kind == "" || c.Namespace == "" || c.ID <= 0 || c.Revision <= 0 || c.TargetSetID <= 0 || c.TargetSetRevision <= 0 || len(c.TargetDigest) != 64 || seen[key] {
			return FeedCapture{}, ErrFeedBadConsumer
		}
		seen[key] = true
	}
	marker := ""
	oldest := ""
	if len(result.Releases) > 0 {
		marker = feedDigest(result.Releases[0].Key)
		oldest = result.Releases[len(result.Releases)-1].Key
	}
	markerJSON, _ := json.Marshal(map[string]string{"keyDigest": marker})

	var out FeedCapture
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		var providerKey, kind, apiPath string
		var secretID, configRevision, capabilityRevision int64
		if err := tx.QueryRowContext(ctx, `SELECT key, kind, api_path, secret_id, config_revision, capability_revision FROM indexer_config WHERE id = ?`, int64(id)).
			Scan(&providerKey, &kind, &apiPath, &secretID, &configRevision, &capabilityRevision); err != nil {
			return err
		}
		credDigest := feedDigest(fmt.Sprint(int64(id)), fmt.Sprint(secretID), kind)
		reprDigest := feedDigest(kind, apiPath)
		var cpID, expected int64
		initial := false
		priorState := ""
		var priorMarker sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT id, revision, state, marker_key_digest FROM feed_checkpoint WHERE provider_key = ? AND credential_binding_digest = ? AND representation_digest = ?`,
			providerKey, credDigest, reprDigest).Scan(&cpID, &expected, &priorState, &priorMarker)
		if errors.Is(err, sql.ErrNoRows) {
			res, err := tx.ExecContext(ctx, `INSERT INTO feed_checkpoint (revision, provider_key, config_revision, capability_revision, credential_binding_digest, representation_digest, marker_published, state) VALUES (1, ?, ?, ?, ?, ?, '', 'uninitialized')`,
				providerKey, configRevision, capabilityRevision, credDigest, reprDigest)
			if err != nil {
				return err
			}
			cpID, err = res.LastInsertId()
			if err != nil {
				return err
			}
			expected, initial = 1, true
		} else if err != nil {
			return err
		}

		// Coverage is proven only by continuity with the previous marker:
		// an initial page, or a page that never reaches it, proves no history coverage.
		cpState, stop, runState := "gap", "bound", "partial"
		switch {
		case initial:
			cpState, stop, runState = "uninitialized", "initial_page", "covered"
		case len(result.Releases) == 0:
			cpState, runState = priorState, "partial"
			if priorState == "covered" {
				stop, runState = "marker", "covered"
			}
		default:
			for _, rel := range result.Releases {
				if priorMarker.Valid && feedDigest(rel.Key) == priorMarker.String {
					cpState, stop, runState = "covered", "marker", "covered"
					break
				}
			}
		}
		captureState := cpState
		if initial {
			captureState = "initial"
		}
		var queryID int64
		if len(result.Releases) > 0 {
			queryID = int64(result.Releases[0].Ref.QueryID)
		}
		var markerDigest any
		if marker != "" {
			markerDigest = marker
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO feed_run (revision, checkpoint_id, expected_checkpoint_revision, representation_digest, query_id, state, page_count, release_count, encoded_bytes, newest_key_digest, oldest_published, stop, reason) VALUES (1, ?, ?, ?, ?, 'staged', 1, ?, ?, ?, ?, ?, '')`,
			cpID, expected, reprDigest, queryID, int64(len(result.Releases)), int64(len(markerJSON)), markerDigest, oldest, stop)
		if err != nil {
			return err
		}
		runID, err := res.LastInsertId()
		if err != nil {
			return err
		}
		// Every consumer reference commits before the checkpoint CAS below.
		for _, rel := range result.Releases {
			for _, c := range consumers {
				if _, err := tx.ExecContext(ctx, `INSERT INTO feed_delivery (run_id, release_id, consumer_kind, consumer_namespace, consumer_id, consumer_revision, target_set_id, target_set_revision, target_digest, revision, state) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 1, 'pending')`,
					runID, int64(rel.Ref.ID), c.Kind, c.Namespace, c.ID, c.Revision, c.TargetSetID, c.TargetSetRevision, c.TargetDigest); err != nil {
					return err
				}
			}
		}
		res, err = tx.ExecContext(ctx, `UPDATE feed_checkpoint SET revision = revision + 1, state = ?, marker_key_digest = ?, marker_published = ?, last_run_id = ? WHERE id = ? AND revision = ?`,
			cpState, markerDigest, string(markerJSON), runID, cpID, expected)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return ErrFeedStale
		}
		if _, err := tx.ExecContext(ctx, `UPDATE feed_run SET revision = revision + 1, state = ? WHERE id = ? AND revision = 1 AND checkpoint_id = ?`, runState, runID, cpID); err != nil {
			return err
		}
		out = FeedCapture{CheckpointID: cpID, RunID: runID, Deliveries: len(result.Releases) * len(consumers), State: captureState}
		return nil
	})
	return out, err
}

// AcknowledgeFeedDelivery records one consumer's durable handling. Call it
// only after that consumer's own result is durable; a stale revision or an
// already-handled row refuses instead of overwriting.
func (s *Source) AcknowledgeFeedDelivery(ctx context.Context, c FeedConsumer, runID, releaseID, expectedRevision, handlingID, handlingRevision int64, handlingNamespace string) error {
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE feed_delivery SET revision = revision + 1, state = 'handled', handling_namespace = ?, handling_id = ?, handling_revision = ?, handled_at = ?, reason = '' WHERE run_id = ? AND release_id = ? AND consumer_kind = ? AND consumer_namespace = ? AND consumer_id = ? AND consumer_revision = ? AND revision = ? AND state = 'pending'`,
			handlingNamespace, handlingID, handlingRevision, s.now().Unix(), runID, releaseID, c.Kind, c.Namespace, c.ID, c.Revision, expectedRevision)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return ErrFeedAckStale
		}
		return nil
	})
}

// PendingFeedDeliveries lists one consumer namespace's retained deliveries
// for resume after restart, without any new fetch.
func (s *Source) PendingFeedDeliveries(ctx context.Context, namespace string, limit int) ([]FeedDelivery, error) {
	if limit < 1 || limit > 500 {
		limit = 500
	}
	var out []FeedDelivery
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT run_id, release_id, consumer_kind, consumer_namespace, consumer_id, consumer_revision, target_set_id, target_set_revision, target_digest, revision, state FROM feed_delivery WHERE consumer_namespace = ? AND state = 'pending' ORDER BY run_id, release_id LIMIT ?`, namespace, limit)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var d FeedDelivery
			if err := rows.Scan(&d.RunID, &d.ReleaseID, &d.ConsumerKind, &d.ConsumerNamespace, &d.ConsumerID, &d.ConsumerRevision, &d.TargetSetID, &d.TargetSetRevision, &d.TargetDigest, &d.Revision, &d.State); err != nil {
				return err
			}
			out = append(out, d)
		}
		return rows.Err()
	})
	return out, err
}
