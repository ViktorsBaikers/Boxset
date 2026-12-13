package library

import (
	"database/sql"
	"slices"
	"testing"
)

// Batch consistency: a multi-episode or multi-slot write lands as one
// projection update per affected (title, slot) in its transaction, touches
// no other title's rollup, and leaves the independent oracle in agreement.
// A replay of the same batch is a no-op: no WAL frame, no revision move.
// The first (real) batch is the positive control for the zero-churn probe.

// untouched reports what changed in other titles' rollups between snapshots.
func untouched(t *testing.T, before, after map[int64]rollupLine, touched TitleID, step string) {
	t.Helper()
	for slot, b := range before {
		if b.title == int64(touched) {
			continue
		}
		a, ok := after[slot]
		if !ok || a != b {
			t.Errorf("%s: rollup of untouched title %d slot %d changed: %v -> %v", step, b.title, slot, b, a)
		}
	}
	for slot, a := range after {
		if _, ok := before[slot]; !ok && a.title != int64(touched) {
			t.Errorf("%s: rollup appeared for untouched title %d slot %d", step, a.title, slot)
		}
	}
}

func TestLibraryBatchAddEpisodesOneRevisionPerSlot(t *testing.T) {
	w := applyS2(t)
	pinWAL(t, w.db)
	ctx := t.Context()
	title := w.titles["tvdb:9001"]
	slots, err := w.lib.TitleSlots(ctx, title)
	if err != nil {
		t.Fatal(err)
	}
	if len(slots) != 2 {
		t.Fatalf("tvdb:9001 slots = %d, want 2", len(slots))
	}

	// One batch of 120 new episodes in high seasons no fixture step used.
	eps := make([]EpisodeSpec, 120)
	for i := range eps {
		season, number := 90+(i)/50, i%50+1
		eps[i] = testUnknownEpisode(season, number, 900100+i)
	}
	before := rollupSnapshot(t, w.db)
	beforeR := map[SlotID]Rollup{}
	for _, s := range slots {
		beforeR[s.ID] = rollupOf(t, w.lib, title, s.ID)
	}
	frames := framesOf(t, w.db, func() {
		if _, err := w.lib.AddEpisodes(ctx, title, eps); err != nil {
			t.Fatalf("AddEpisodes batch: %v", err)
		}
	})
	t.Logf("batch of 120 episodes into 2 slots: %d WAL frames", frames)
	if frames == 0 {
		t.Fatal("a real batch wrote no WAL frame: the frame probe is blind")
	}
	for _, s := range slots {
		r := rollupOf(t, w.lib, title, s.ID)
		if d := r.Revision - beforeR[s.ID].Revision; d != 1 {
			t.Errorf("slot %d revision moved %d, want exactly 1 for one batch transaction", s.ID, d)
		}
		if d := r.Episodes - beforeR[s.ID].Episodes; d != 120 {
			t.Errorf("slot %d episodes moved %d, want 120", s.ID, d)
		}
		if d := r.Missing - beforeR[s.ID].Missing; d != 120 {
			t.Errorf("slot %d missing moved %d, want 120", s.ID, d)
		}
	}
	untouched(t, before, rollupSnapshot(t, w.db), title, "AddEpisodes batch")
	requireOracle(t, w.db)

	// Digest of the batch result, replayable from the seed data above: every
	// slot's stored line after the batch.
	for _, s := range slots {
		t.Logf("slot %d after batch: %+v", s.ID, rollupOf(t, w.lib, title, s.ID))
	}

	// Replaying the identical batch writes nothing and moves no revision.
	mid := rollupSnapshot(t, w.db)
	if got := framesOf(t, w.db, func() {
		if _, err := w.lib.AddEpisodes(ctx, title, eps); err != nil {
			t.Fatalf("AddEpisodes replay: %v", err)
		}
	}); got != 0 {
		t.Errorf("replayed batch wrote %d WAL frames, want 0", got)
	}
	if after := rollupSnapshot(t, w.db); !slices.Equal(sortedLines(after), sortedLines(mid)) {
		t.Errorf("replayed batch moved a rollup:\nbefore %v\nafter  %v", sortedLines(mid), sortedLines(after))
	}
	requireOracle(t, w.db)
}

func TestLibraryBatchSetEpisodeAirOneRevisionPerSlot(t *testing.T) {
	w := newS2World(t)
	pinWAL(t, w.db)
	specs := make([]EpisodeSpec, 30)
	for i := range specs {
		specs[i] = testUnknownEpisode(0, 0, i+1) // season/number/provider rewritten by twoSlotSeries
	}
	title, s1, s2 := twoSlotSeries(t, w, "tvdb:400", specs...)
	_, _ = mustSeries(t, w, "Series", "tvdb:401", 3)

	// Make S1E1 unaired on both slots so an air instant moves next-air.
	for _, s := range []SlotID{s1, s2} {
		mustSet(t, w.lib, s, 1, true, "unaired", 0)
	}
	requireOracle(t, w.db)

	air := Air{Precision: AirInstant, SourceUTC: 2_100_000_100, Evidence: testEvidence()}
	before := rollupSnapshot(t, w.db)
	r1, r2 := rollupOf(t, w.lib, title, s1), rollupOf(t, w.lib, title, s2)
	frames := framesOf(t, w.db, func() {
		if err := setAirAt(t, w.lib, title, 1, 1, air); err != nil {
			t.Fatalf("SetEpisodeAir: %v", err)
		}
	})
	t.Logf("SetEpisodeAir fan-out to 2 slots: %d WAL frames", frames)
	if frames == 0 {
		t.Fatal("a real air change wrote no WAL frame: the frame probe is blind")
	}
	for slot, prev := range map[SlotID]Rollup{s1: r1, s2: r2} {
		r := rollupOf(t, w.lib, title, slot)
		if d := r.Revision - prev.Revision; d != 1 {
			t.Errorf("slot %d revision moved %d, want exactly 1", slot, d)
		}
		if r.NextAirUTC == nil || *r.NextAirUTC != air.SourceUTC {
			t.Errorf("slot %d next air = %s, want %d", slot, fmtAir(r.NextAirUTC), air.SourceUTC)
		}
	}
	untouched(t, before, rollupSnapshot(t, w.db), title, "SetEpisodeAir")
	requireOracle(t, w.db)

	// The same air again is a no-op on every slot.
	mid := rollupSnapshot(t, w.db)
	if got := framesOf(t, w.db, func() {
		if err := setAirAt(t, w.lib, title, 1, 1, air); err != nil {
			t.Fatalf("SetEpisodeAir replay: %v", err)
		}
	}); got != 0 {
		t.Errorf("replayed air wrote %d WAL frames, want 0", got)
	}
	if after := rollupSnapshot(t, w.db); !slices.Equal(sortedLines(after), sortedLines(mid)) {
		t.Errorf("replayed air moved a rollup")
	}
	requireOracle(t, w.db)
}

// TestLibraryBatchOneTransactionMultiSlot drives the transaction-level writers for
// several slots of two titles inside one Write closure: the oracle agrees
// inside the open transaction and after commit, and the untouched title's
// rollups are byte-identical.
func TestLibraryBatchOneTransactionMultiSlot(t *testing.T) {
	w := applyS2(t)
	ctx := t.Context()
	hd9001, uhd9001 := w.slotID("tvdb:9001", "hd"), w.slotID("tvdb:9001", "uhd")
	movie := w.slotID("tmdb:603", "hd")
	touched := w.titles["tvdb:9001"]
	movieTitle := w.titles["tmdb:603"]
	before := rollupSnapshot(t, w.db)
	hdB := rollupOf(t, w.lib, touched, hd9001)
	uhdB := rollupOf(t, w.lib, touched, uhd9001)
	movieB := rollupOf(t, w.lib, movieTitle, movie)

	err := w.db.Write(ctx, func(tx *sql.Tx) error {
		first, err := slotEpisodeIDTx(ctx, tx, hd9001, 1, 1)
		if err != nil {
			return err
		}
		second, err := slotEpisodeIDTx(ctx, tx, uhd9001, 1, 2)
		if err != nil {
			return err
		}
		if err := setSlotEpisode(ctx, tx, SlotEpisodeChange{SlotID: hd9001, EpisodeID: first, Monitored: true, State: "on_disk", SizeBytes: 100}); err != nil {
			return err
		}
		if err := setSlotEpisode(ctx, tx, SlotEpisodeChange{SlotID: uhd9001, EpisodeID: second, Monitored: false, State: "live", SizeBytes: 0}); err != nil {
			return err
		}
		if err := setMovieSlot(ctx, tx, MovieSlotChange{SlotID: movie, State: "upgrade", SizeBytes: 7}); err != nil {
			return err
		}
		return oracleCheck(ctx, tx)
	})
	if err != nil {
		t.Fatal(err)
	}
	requireOracle(t, w.db)

	// Both titles were touched by the batch; every other title is byte-identical.
	after := rollupSnapshot(t, w.db)
	for slot, b := range before {
		if a := after[slot]; a != b && b.title != int64(touched) && b.title != int64(movieTitle) {
			t.Errorf("slot %d of untouched title %d changed in batch: %v -> %v", slot, b.title, b, a)
		}
	}
	if got := rollupOf(t, w.lib, touched, hd9001); got.Revision != hdB.Revision+1 || got.SizeBytes != 100 || got.OnDisk != hdB.OnDisk || got.Episodes != hdB.Episodes {
		t.Errorf("hd9001 after batch = %+v, want revision %d, 100 bytes (the one on-disk mark resized 1000->100), on-disk/episodes unchanged", got, hdB.Revision+1)
	}
	if got := rollupOf(t, w.lib, touched, uhd9001); got.Revision != uhdB.Revision+1 || got.Missing != uhdB.Missing-1 || got.Episodes != uhdB.Episodes || got.Monitored != uhdB.Monitored {
		t.Errorf("uhd9001 after batch = %+v, want revision %d, missing %d, episodes/monitored unchanged", got, uhdB.Revision+1, uhdB.Missing-1)
	}
	if got := rollupOf(t, w.lib, movieTitle, movie); got.Revision != movieB.Revision+1 || got.Spine != "U" || got.Missing != 0 || got.SizeBytes != 7 || got.Episodes != 1 {
		t.Errorf("movie after batch = %+v, want revision %d, spine U, 0 missing, 7 bytes, 1 episode", got, movieB.Revision+1)
	}
}

// TestLibraryBatchSetSlotEpisodesCoalescesPerSlot: one setSlotEpisodes call
// carrying three marks for one slot and one for its sibling applies exactly
// one rollup revision move per affected slot (not one per mark), leaves every
// other title untouched, and replaying the identical call writes nothing.
func TestLibraryBatchSetSlotEpisodesCoalescesPerSlot(t *testing.T) {
	w := applyS2(t)
	pinWAL(t, w.db)
	ctx := t.Context()
	title := w.titles["tvdb:9001"]
	hd, uhd := w.slotID("tvdb:9001", "hd"), w.slotID("tvdb:9001", "uhd")
	hdB, uhdB := rollupOf(t, w.lib, title, hd), rollupOf(t, w.lib, title, uhd)
	before := rollupSnapshot(t, w.db)

	batch := func() {
		err := w.db.Write(ctx, func(tx *sql.Tx) error {
			changes := []SlotEpisodeChange{
				{SlotID: hd, Monitored: true, State: "on_disk", SizeBytes: 100},
				{SlotID: hd, Monitored: true, State: "on_disk", SizeBytes: 101},
				{SlotID: hd, Monitored: true, State: "on_disk", SizeBytes: 102},
				{SlotID: uhd, Monitored: false, State: "live"},
			}
			coords := [][2]int{{1, 1}, {1, 2}, {1, 3}, {1, 2}}
			for i := range changes {
				id, err := slotEpisodeIDTx(ctx, tx, changes[i].SlotID, coords[i][0], coords[i][1])
				if err != nil {
					return err
				}
				changes[i].EpisodeID = EpisodeID(id)
			}
			if err := setSlotEpisodes(ctx, tx, changes); err != nil {
				return err
			}
			return oracleCheck(ctx, tx)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	frames := framesOf(t, w.db, batch)
	t.Logf("setSlotEpisodes batch of 3+1 marks on 2 slots: %d WAL frames", frames)
	if frames == 0 {
		t.Fatal("a real batch wrote no WAL frame: the frame probe is blind")
	}
	if got := rollupOf(t, w.lib, title, hd); got.Revision != hdB.Revision+1 {
		t.Errorf("hd revision moved %d, want exactly 1 for three marks in one transaction", got.Revision-hdB.Revision)
	}
	if got := rollupOf(t, w.lib, title, uhd); got.Revision != uhdB.Revision+1 {
		t.Errorf("uhd revision moved %d, want exactly 1", got.Revision-uhdB.Revision)
	}
	untouched(t, before, rollupSnapshot(t, w.db), title, "setSlotEpisodes batch")
	requireOracle(t, w.db)

	mid := rollupSnapshot(t, w.db)
	if got := framesOf(t, w.db, batch); got != 0 {
		t.Errorf("replayed batch wrote %d WAL frames, want 0", got)
	}
	if after := rollupSnapshot(t, w.db); !slices.Equal(sortedLines(after), sortedLines(mid)) {
		t.Errorf("replayed batch moved a rollup")
	}
	requireOracle(t, w.db)
}
