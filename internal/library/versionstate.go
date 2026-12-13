package library

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"slices"
	"strconv"
)

// VersionState is the public per-slot wanted/restriction projection of one
// slot: its explicit policy, the stored rollup counts of its own marks
// (full counts, never the 24-mark spine window), that slot's live queue
// marks and recorded files, and the indexer/owner restriction causes that
// currently pause acquisition for this slot alone.
//
// It is read-only and derived only from public facts: version_policy, the
// slot/title rows, title_rollup, slot_episode marks, file rows and the
// indexer allowlists. Private accepted-request needs, witnesses and
// campaigns never feed it, so their create/change/cancel cannot move a
// public row, count, revision or event. Standing intent (monitored plus
// wanted scope) comes from the policy alone; verified missing coverage
// changes Status and the rollup revision, never the policy.
type VersionState struct {
	Policy         VersionPolicy       `json:"policy"`
	Status         string              `json:"status"`
	Standing       bool                `json:"standing"`
	Satisfied      bool                `json:"satisfied"`
	Episodes       int64               `json:"episodes"`
	MonitoredMarks int64               `json:"monitoredMarks"`
	OnDisk         int64               `json:"onDisk"`
	Missing        int64               `json:"missing"`
	Live           int64               `json:"live"`
	Upgrade        int64               `json:"upgrade"`
	Files          int64               `json:"files"`
	SizeBytes      int64               `json:"sizeBytes"`
	NextAirUTC     *int64              `json:"nextAirUtc,omitempty"`
	Spine          string              `json:"spine"`
	SpineFull      int64               `json:"spineFull"`
	SpineOmitted   int64               `json:"spineOmitted"`
	RollupRevision int64               `json:"rollupRevision"`
	Restrictions   VersionRestrictions `json:"restrictions"`
}

// VersionRestrictionCause is one structured reason acquisition for this
// slot is currently paused. Source names the restricting list
// ("library:<id>" or "slot") or the hold scope; Indexers carries that
// list's allowlist for an empty-intersection cause.
type VersionRestrictionCause struct {
	Source   string   `json:"source"`
	Reason   string   `json:"reason"`
	Indexers []string `json:"indexers,omitempty"`
}

// VersionRestrictions is the current indexer-restriction projection of one
// slot. Restricted is true when at least one allowlist applies; Paused is
// true when acquisition must not proceed (empty intersection, unresolved
// or remote owner, or an identity hold), mirroring evaluateSlot's order
// without writing its hold. Allowed is the sorted intersection, empty but
// non-nil when restricted to nothing.
type VersionRestrictions struct {
	Restricted bool                      `json:"restricted"`
	Paused     bool                      `json:"paused"`
	Allowed    []string                  `json:"allowed"`
	Revision   int64                     `json:"revision"`
	Causes     []VersionRestrictionCause `json:"causes"`
}

// Slot status words of the projection.
const (
	VersionStatusSatisfied   = "satisfied"
	VersionStatusWanted      = "wanted"
	VersionStatusPartial     = "partial"
	VersionStatusUnmonitored = "unmonitored"
	VersionStatusRestricted  = "restricted"
	VersionStatusEmpty       = "empty"
	VersionStatusGrabbing    = "grabbing"
	VersionStatusUpgrade     = "upgrade"
	VersionStatusUnaired     = "unaired"
)

const (
	qVersionStateRollup = `SELECT episodes, monitored, on_disk, missing, size_bytes, next_air_utc, spine,
		spine_full, spine_omitted, revision FROM title_rollup WHERE title_id = ? AND slot_id = ?`
	qVersionStateFiles = `SELECT count(*) FROM file WHERE slot_id = ?`
	// The restriction lists of a slot, read with the same joins
	// indexerIntersection uses, but per list.
	qVersionStateRestrictions = `SELECT list, indexer_key FROM (
		SELECT 'library:' || li.library_id AS list, li.indexer_key FROM library_indexer li
		JOIN library_title lt ON lt.library_id = li.library_id AND lt.title_id = ?
		JOIN library_template tpl ON tpl.library_id = li.library_id AND tpl.slot_key = ?
		UNION ALL SELECT 'slot', indexer_key FROM slot_indexer WHERE slot_id = ?) ORDER BY list, indexer_key`
	qVersionStateHold = `SELECT scope_key FROM review_hold WHERE reason_code = ?
		AND (slot_id = ? OR (title_id = ? AND slot_id IS NULL)) ORDER BY id LIMIT 1`
	qVersionStateMarks = `SELECT monitored, state, count(*) FROM slot_episode WHERE slot_id = ? GROUP BY monitored, state`
	qVersionStateMovie = `SELECT media_state FROM slot WHERE id = ?`
)

// markCountsByState folds monitored-mark tallies for the status derivation.
type markTallies struct {
	total, present, missing, live, upgrade, unaired int64
}

func (t *markTallies) add(state string, n int64) {
	t.total += n
	switch state {
	case stateOnDisk:
		t.present += n
	case stateUpgrade:
		t.present += n
		t.upgrade += n
	case stateMissing:
		t.missing += n
	case stateLive:
		t.live += n
	case stateUnaired:
		t.unaired += n
	}
}

// ReadVersionState returns the public wanted/restriction projection of one
// slot. Unknown slot returns ErrNotFound. The read writes nothing.
func (l *Library) ReadVersionState(ctx context.Context, slotID SlotID) (VersionState, error) {
	var out VersionState
	err := l.db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = versionState(ctx, tx, slotID)
		return err
	})
	return out, err
}

// ListTitleVersionStates returns the projection of every slot of a title
// in slot order, each from its own facts alone.
func (l *Library) ListTitleVersionStates(ctx context.Context, titleID TitleID) ([]VersionState, error) {
	var out []VersionState
	err := l.db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id FROM slot WHERE title_id = ? ORDER BY id LIMIT 64`, int64(titleID))
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		var ids []SlotID
		for rows.Next() {
			var id SlotID
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, id := range ids {
			st, err := versionState(ctx, tx, id)
			if err != nil {
				return err
			}
			out = append(out, st)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = []VersionState{}
	}
	return out, nil
}

func versionState(ctx context.Context, tx *sql.Tx, slotID SlotID) (VersionState, error) {
	r, err := loadSlotPolicy(ctx, tx, slotID)
	if err != nil {
		return VersionState{}, err
	}
	st := VersionState{
		Policy:   r.policy,
		Standing: r.policy.Monitored && r.policy.Wanted.Existing,
	}
	st.Restrictions.Revision = r.policy.RestrictionRevision
	st.Restrictions.Allowed = []string{}
	st.Restrictions.Causes = []VersionRestrictionCause{}

	var nextAir sql.NullInt64
	err = tx.QueryRowContext(ctx, qVersionStateRollup, int64(r.policy.TitleID), int64(slotID)).
		Scan(&st.Episodes, &st.MonitoredMarks, &st.OnDisk, &st.Missing, &st.SizeBytes, &nextAir,
			&st.Spine, &st.SpineFull, &st.SpineOmitted, &st.RollupRevision)
	if err != nil {
		return VersionState{}, notFound(err, "slot "+strconv.FormatInt(int64(slotID), 10))
	}
	if nextAir.Valid {
		v := nextAir.Int64
		st.NextAirUTC = &v
	}
	if err := tx.QueryRowContext(ctx, qVersionStateFiles, int64(slotID)).Scan(&st.Files); err != nil {
		return VersionState{}, err
	}

	// Monitored-mark tallies: the slot's episode rows for a series, its one
	// movie mark (monitored with the slot) for a movie.
	var tallies markTallies
	if r.kind == kindSeries {
		rows, err := tx.QueryContext(ctx, qVersionStateMarks, int64(slotID))
		if err != nil {
			return VersionState{}, err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var monitored int64
			var state string
			var n int64
			if err := rows.Scan(&monitored, &state, &n); err != nil {
				return VersionState{}, err
			}
			if monitored == 1 {
				tallies.add(state, n)
			}
			switch state {
			case stateLive:
				st.Live += n
			case stateUpgrade:
				st.Upgrade += n
			}
		}
		if err := rows.Err(); err != nil {
			return VersionState{}, err
		}
	} else {
		var state string
		if err := tx.QueryRowContext(ctx, qVersionStateMovie, int64(slotID)).Scan(&state); err != nil {
			return VersionState{}, notFound(err, "slot "+strconv.FormatInt(int64(slotID), 10))
		}
		if r.policy.Monitored {
			tallies.add(state, 1)
		}
		if state == stateLive {
			st.Live = 1
		}
		if state == stateUpgrade {
			st.Upgrade = 1
		}
	}

	paused, err := versionStateRestrictions(ctx, tx, r)
	if err != nil {
		return VersionState{}, err
	}
	st.Restrictions = paused

	st.Satisfied = tallies.total > 0 && tallies.missing == 0 && tallies.live == 0 &&
		tallies.unaired == 0 && tallies.present == tallies.total
	switch {
	case paused.Paused:
		st.Status = VersionStatusRestricted
	case !r.policy.Monitored || tallies.total == 0 && st.Episodes > 0:
		st.Status = VersionStatusUnmonitored
	case st.Episodes == 0:
		// Empty coverage says nothing about standing intent.
		st.Status = VersionStatusEmpty
	case st.Satisfied && tallies.upgrade > 0 && r.policy.Stopping.UpgradesAllowed:
		st.Status = VersionStatusUpgrade
	case st.Satisfied:
		st.Status = VersionStatusSatisfied
	case tallies.live > 0 && tallies.missing == 0:
		st.Status = VersionStatusGrabbing
	case tallies.present > 0 && tallies.missing > 0:
		st.Status = VersionStatusPartial
	case tallies.missing > 0:
		st.Status = VersionStatusWanted
	default:
		st.Status = VersionStatusUnaired
	}
	return st, nil
}

// versionStateRestrictions mirrors evaluateSlot's precedence read-only:
// remote owner, unresolved owner, identity hold, empty intersection.
// Unlike evaluateSlot it writes no hold.
func versionStateRestrictions(ctx context.Context, tx *sql.Tx, r slotPolicyRow) (VersionRestrictions, error) {
	out := VersionRestrictions{
		Allowed:  []string{},
		Revision: r.policy.RestrictionRevision,
		Causes:   []VersionRestrictionCause{},
	}
	switch r.policy.Ownership.State {
	case "remote":
		out.Paused = true
		out.Causes = append(out.Causes, VersionRestrictionCause{Source: "slot", Reason: string(ReasonSlotRemoteOwned)})
		return out, nil
	case "unresolved":
		out.Paused = true
		out.Causes = append(out.Causes, VersionRestrictionCause{Source: "slot", Reason: string(ReasonOwnershipUnresolved)})
		return out, nil
	}
	var held string
	err := tx.QueryRowContext(ctx, qVersionStateHold, string(ReasonIdentityConflict),
		int64(r.policy.SlotID), int64(r.policy.TitleID)).Scan(&held)
	switch {
	case err == nil:
		out.Paused = true
		out.Causes = append(out.Causes, VersionRestrictionCause{Source: held, Reason: string(ReasonIdentityConflict)})
		return out, nil
	case !errors.Is(err, sql.ErrNoRows):
		return out, err
	}

	rows, err := tx.QueryContext(ctx, qVersionStateRestrictions,
		int64(r.policy.TitleID), r.policy.Key, int64(r.policy.SlotID))
	if err != nil {
		return out, err
	}
	defer func() { _ = rows.Close() }()
	lists := map[string][]string{}
	for rows.Next() {
		var list, indexer string
		if err := rows.Scan(&list, &indexer); err != nil {
			return out, err
		}
		lists[list] = append(lists[list], indexer)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	if len(lists) == 0 {
		return out, nil
	}
	out.Restricted = true
	names := slices.Sorted(maps.Keys(lists))
	for name := range lists {
		slices.Sort(lists[name])
		lists[name] = slices.Compact(lists[name])
	}
	perIndexer := map[string]int{}
	for _, keys := range lists {
		for _, k := range keys {
			perIndexer[k]++
		}
	}
	inter := []string{}
	for k, n := range perIndexer {
		if n == len(lists) {
			inter = append(inter, k)
		}
	}
	slices.Sort(inter)
	out.Allowed = inter
	if len(inter) > 0 {
		return out, nil
	}
	out.Paused = true
	for _, name := range names {
		out.Causes = append(out.Causes, VersionRestrictionCause{
			Source:   name,
			Reason:   string(ReasonRestrictionEmptyIntersection),
			Indexers: lists[name],
		})
	}
	return out, nil
}
