package queue

// The poll observation and producer-stage vocabulary. The queue owns both
// models; a producer reports only the primitives of a stage and the client
// reports one normalized item state, never a queue decision.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/ViktorsBaikers/Boxset/internal/client"
)

// Poll interval parity: one minute is both the default and the floor.
const (
	DefaultPollSeconds int64 = 60
	MinPollSeconds     int64 = 60
)

// ErrObservationInvalid refuses a malformed observation before it is stored.
var ErrObservationInvalid = errors.New("queue: invalid observation")

// PollInterval applies the configured interval to the parity clamp. A zero or
// negative value is the default; anything under the floor is raised to it.
func PollInterval(seconds int64) int64 {
	if seconds <= 0 {
		return DefaultPollSeconds
	}
	if seconds < MinPollSeconds {
		return MinPollSeconds
	}
	return seconds
}

// ReadPollInterval reads the single configured interval and applies the clamp
// again, so a stored value the schema somehow accepts still cannot poll fast.
func ReadPollInterval(ctx context.Context, tx *sql.Tx) (int64, error) {
	var seconds int64
	if err := tx.QueryRowContext(ctx, `SELECT interval_seconds FROM download_poll_config WHERE id = 1`).Scan(&seconds); err != nil {
		return 0, err
	}
	return PollInterval(seconds), nil
}

// Observation is one ordered client item snapshot. A session reset advances the
// generation and starts the sequence at zero.
type Observation struct {
	ClientID   string           `json:"clientId"`
	ItemID     string           `json:"itemId"`
	Generation int64            `json:"generation"`
	Sequence   int64            `json:"sequence"`
	State      client.ItemState `json:"state"`
	Reason     string           `json:"reason,omitempty"`
	ObservedAt int64            `json:"observedAt"`
}

// ValidateObservation enforces the one closed state vocabulary and bounds.
func ValidateObservation(o Observation) error {
	if o.ClientID == "" || o.ItemID == "" {
		return fmt.Errorf("%w: client and item are required", ErrObservationInvalid)
	}
	if len(o.ClientID) > 64 || len(o.ItemID) > 512 {
		return fmt.Errorf("%w: client or item exceeds its bound", ErrObservationInvalid)
	}
	switch o.State {
	case client.ItemDownloading, client.ItemCompleted, client.ItemFailed, client.ItemRemoved:
	default:
		return fmt.Errorf("%w: state %q", ErrObservationInvalid, o.State)
	}
	if o.Reason != "" && len(o.Reason) > 64 {
		return fmt.Errorf("%w: reason bound", ErrObservationInvalid)
	}
	if o.Generation < 0 || o.Sequence < 0 {
		return fmt.Errorf("%w: negative sequence", ErrObservationInvalid)
	}
	return nil
}

// RecordObservation appends one observation in the caller's transaction.
func RecordObservation(ctx context.Context, tx *sql.Tx, o Observation) (int64, error) {
	if err := ValidateObservation(o); err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO download_observation
		(client_id, item_id, generation, sequence, state, reason, observed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		o.ClientID, o.ItemID, o.Generation, o.Sequence, string(o.State), o.Reason, o.ObservedAt)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// NextSequence reads the next ordinal of one client poll generation.
func NextSequence(ctx context.Context, tx *sql.Tx, clientID string, generation int64) (int64, error) {
	var sequence int64
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(sequence), -1) + 1
		FROM download_observation WHERE client_id = ? AND generation = ?`, clientID, generation).Scan(&sequence)
	return sequence, err
}

// Stage is the closed producer vocabulary the queue records.
const (
	StageDownload = "download"
	StageIdentify = "identify"
	StagePlace    = "place"
	StagePublish  = "publish"

	StageStarted  = "started"
	StageFinished = "finished"
	StageFailed   = "failed"
)

// StageObservation is one producer primitive. The queue supplies the instant;
// the producer names only the stage, state and bounded reason.
type StageObservation struct {
	SelectedWorkID int64  `json:"selectedWorkId"`
	SlotID         int64  `json:"slotId"`
	Stage          string `json:"stage"`
	State          string `json:"state"`
	Reason         string `json:"reason,omitempty"`
	ObservedAt     int64  `json:"observedAt"`
}

// ValidateStage enforces the closed stage vocabulary.
func ValidateStage(s StageObservation) error {
	switch s.Stage {
	case StageDownload, StageIdentify, StagePlace, StagePublish:
	default:
		return fmt.Errorf("%w: stage %q", ErrObservationInvalid, s.Stage)
	}
	switch s.State {
	case StageStarted, StageFinished, StageFailed:
	default:
		return fmt.Errorf("%w: stage state %q", ErrObservationInvalid, s.State)
	}
	if s.SelectedWorkID < 1 || s.SlotID < 1 {
		return fmt.Errorf("%w: member identity", ErrObservationInvalid)
	}
	if len(s.Reason) > 64 {
		return fmt.Errorf("%w: reason bound", ErrObservationInvalid)
	}
	return nil
}

// RecordStage appends one stage observation for a selected member.
func RecordStage(ctx context.Context, tx *sql.Tx, s StageObservation) (int64, error) {
	if err := ValidateStage(s); err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO download_stage
		(selected_work_id, slot_id, stage, state, reason, observed_at)
		VALUES (?, ?, ?, ?, ?, ?)`, s.SelectedWorkID, s.SlotID, s.Stage, s.State, s.Reason, s.ObservedAt)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// Stages reads one member's stage observations in write order.
func Stages(ctx context.Context, tx *sql.Tx, workID, slotID int64) ([]StageObservation, error) {
	rows, err := tx.QueryContext(ctx, `SELECT selected_work_id, slot_id, stage, state, reason, observed_at
		FROM download_stage WHERE selected_work_id = ? AND slot_id = ? ORDER BY id`, workID, slotID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []StageObservation
	for rows.Next() {
		var s StageObservation
		if err := rows.Scan(&s.SelectedWorkID, &s.SlotID, &s.Stage, &s.State, &s.Reason, &s.ObservedAt); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
