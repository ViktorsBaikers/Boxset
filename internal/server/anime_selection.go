package server

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/queue"
)

// Selected anime completion (SLICE-006). This adapter reads the actual
// IM-011 per-member outcomes and admitted membership for one selected
// work, classifies them against the cour's full wanted scope, and only
// then commits through the common selected-completion owner. Three
// terminal selected members therefore clear the active import/problem
// queue while the unselected remainder stays Wanted; any pending,
// unverified or unknown member commits nothing and stays actionable.
// No new queue is invented here.

type AnimeSelectionCompletion struct {
	Selection  library.AnimeSelectionResult
	Completion queue.CompletionResult
	Committed  bool
}

func animeSelectionOutcomes(outcomes []queue.FileOutcome) []library.AnimeSelectedOutcome {
	mapped := make([]library.AnimeSelectedOutcome, len(outcomes))
	for i, o := range outcomes {
		mapped[i] = library.AnimeSelectedOutcome{
			SlotID:       o.SlotID,
			State:        o.State,
			Reason:       o.Reason,
			Verified:     o.CheckState == "verified",
			HasPlacement: o.OperationID != nil || o.PublicationReceiptID != nil,
		}
	}
	return mapped
}

// ClassifyAnimeSelection resolves retained receipts for one work without
// committing: admitted membership is the selection denominator, so an
// admitted member with no outcome yet is pending, never silently dropped.
func ClassifyAnimeSelection(ctx context.Context, tx *sql.Tx, workID int64, wanted []int64) (AnimeSelectionCompletion, error) {
	if workID < 1 {
		return AnimeSelectionCompletion{}, fmt.Errorf("server: anime selection work id")
	}
	rows, err := tx.QueryContext(ctx, `SELECT slot_id FROM selected_member
		WHERE selected_work_id = ? AND state = 'admitted' ORDER BY ordinal`, workID)
	if err != nil {
		return AnimeSelectionCompletion{}, fmt.Errorf("server: anime selection members: %w", err)
	}
	var selected []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return AnimeSelectionCompletion{}, fmt.Errorf("server: anime selection members: %w", err)
		}
		selected = append(selected, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return AnimeSelectionCompletion{}, fmt.Errorf("server: anime selection members: %w", err)
	}
	_ = rows.Close()

	outcomes, err := queue.ListOutcomes(ctx, tx, workID)
	if err != nil {
		return AnimeSelectionCompletion{}, fmt.Errorf("server: anime selection outcomes: %w", err)
	}
	// A retained outcome for a no-longer-admitted member still belongs to
	// the denominator the common owner checks; surface it as selected so
	// the classifier never drops retained work.
	seen := make(map[int64]bool, len(selected))
	for _, id := range selected {
		seen[id] = true
	}
	for _, o := range outcomes {
		if !seen[o.SlotID] {
			selected = append(selected, o.SlotID)
			seen[o.SlotID] = true
		}
	}
	res, err := library.ResolveAnimeSelection(wanted, selected, animeSelectionOutcomes(outcomes))
	if err != nil {
		return AnimeSelectionCompletion{}, fmt.Errorf("server: anime selection resolve: %w", err)
	}
	return AnimeSelectionCompletion{Selection: res}, nil
}

// CompleteAnimeSelection commits one selected work through the common
// IM-011 owner only when the classifier reports every selected member
// terminal. A non-terminal classification commits nothing.
func CompleteAnimeSelection(ctx context.Context, tx *sql.Tx, req queue.CompletionRequest, wanted []int64) (AnimeSelectionCompletion, error) {
	classified, err := ClassifyAnimeSelection(ctx, tx, req.WorkID, wanted)
	if err != nil {
		return AnimeSelectionCompletion{}, err
	}
	if !classified.Selection.Complete {
		return classified, nil
	}
	completion, err := queue.CommitSelectedCompletion(ctx, tx, req)
	if err != nil {
		return AnimeSelectionCompletion{}, fmt.Errorf("server: anime selection commit: %w", err)
	}
	classified.Completion = completion
	classified.Committed = true
	return classified, nil
}
