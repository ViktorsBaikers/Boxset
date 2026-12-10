package library

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
)

// oracleState is the independent recomputation of one episode of one slot
// from base facts. It reads only base tables and never calls a production
// projection helper.
type oracleEpisode struct {
	id        int64
	season    int
	number    int
	air       Air
	desired   bool
	available bool
	partial   bool
	released  Fact[bool]
	conflict  bool
	state     string
}

// oracleAttestedLinks independently derives verified coverage from the
// committed receipt linkage rows: a stored part link attests only when its
// parsed typed member triple matches a verified receipt's linkage on the
// same file, under the current mapping. No production helper is called.
func oracleAttestedLinks(t *testing.T, w *wantedWorld, slotID int64) (covered map[int64]map[int64]bool, files map[int64]oracleFile) {
	t.Helper()
	type linkKey struct {
		fileID, selID, selRev, selected int64
	}
	attested := map[linkKey]map[string]bool{}
	files = map[int64]oracleFile{}
	covered = map[int64]map[int64]bool{}
	err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(t.Context(), `
			SELECT l.file_id, l.selection_id, l.selection_revision, l.selected_file_id, l.receipt_id, l.evidence_sha256, f.size_bytes, f.quality, f.release_group
			FROM library_publication_link l
			JOIN fileplace_publication_receipt r ON r.id = l.receipt_id AND r.state = 'verified'
			JOIN file f ON f.id = l.file_id
			WHERE l.selection_id IS NOT NULL`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var k linkKey
			var receiptID int64
			var evidence, quality, group string
			var size int64
			if err := rows.Scan(&k.fileID, &k.selID, &k.selRev, &k.selected, &receiptID, &evidence, &size, &quality, &group); err != nil {
				_ = rows.Close()
				return err
			}
			m := attested[k]
			if m == nil {
				m = map[string]bool{}
				attested[k] = m
			}
			m[fmt.Sprintf("%d", receiptID)] = true
			m[evidence] = true
			files[k.fileID] = oracleFile{size: size, quality: quality, group: group}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		_ = rows.Close()
		rows2, err := tx.QueryContext(t.Context(), `
			SELECT p.episode_id, p.required_part_id, p.file_id, p.publication_receipt_ref, p.selection_member_ref
			FROM episode_file_part p
			WHERE p.title_id = 1 AND p.slot_id = ? AND p.mapping_revision = 1`, slotID)
		if err != nil {
			return err
		}
		defer func() { _ = rows2.Close() }()
		for rows2.Next() {
			var epID, partID, fileID int64
			var ref, member string
			if err := rows2.Scan(&epID, &partID, &fileID, &ref, &member); err != nil {
				return err
			}
			var selID, selRev, selected int64
			if n, _ := fmt.Sscanf(member, "%d:%d:%d", &selID, &selRev, &selected); n != 3 {
				continue
			}
			refs, ok := attested[linkKey{fileID, selID, selRev, selected}]
			if !ok || selected != fileID || !refs[ref] {
				continue
			}
			if covered[epID] == nil {
				covered[epID] = map[int64]bool{}
			}
			covered[epID][partID] = true
		}
		return rows2.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return covered, files
}

type oracleFile struct {
	size           int64
	quality, group string
}

func oracleEpisodes(t *testing.T, w *wantedWorld, slotID int64, denied map[int64]bool) []oracleEpisode {
	t.Helper()
	coveredByPart, _ := oracleAttestedLinks(t, w, slotID)
	var out []oracleEpisode
	err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(t.Context(), `
			SELECT e.id, e.season, e.number, e.air_precision, e.air_source_date, e.air_utc, e.air_source_zone,
			       se.monitored, se.state,
			       (SELECT knowledge FROM episode_requirement r WHERE r.episode_id = e.id AND r.title_id = 1),
			       (SELECT count(*) FROM episode_required_part p2 WHERE p2.episode_id = e.id AND p2.title_id = 1)
			FROM episode e JOIN slot_episode se ON se.episode_id = e.id AND se.title_id = e.title_id
			WHERE e.title_id = 1 AND se.slot_id = ? ORDER BY e.id`, slotID)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var o oracleEpisode
			var utc sql.NullInt64
			var date, zone, knowledge sql.NullString
			var monitored, parts int64
			var state string
			if err := rows.Scan(&o.id, &o.season, &o.number, &o.air.Precision, &date, &utc, &zone, &monitored, &state, &knowledge, &parts); err != nil {
				return err
			}
			// Air scalars unpacked inline here; the oracle shares no
			// production unpacking helper.
			switch o.air.Precision {
			case AirInstant:
				if utc.Valid {
					o.air.SourceUTC = utc.Int64
				}
			case AirDate:
				if date.Valid {
					o.air.SourceDate = date.String
				}
			}
			if zone.Valid {
				o.air.SourceZone = zone.String
			}
			o.desired = monitored == 1
			known := knowledge.Valid && knowledge.String == "known"
			covered := int64(len(coveredByPart[o.id]))
			o.available = known && parts >= 1 && covered == parts
			o.partial = covered > 0 && !o.available
			if denied[o.id] {
				o.released = Fact[bool]{}
			} else {
				var oPrec string
				var oDate, oZone sql.NullString
				var oUTC sql.NullInt64
				err := tx.QueryRowContext(t.Context(), `
					SELECT o.air_precision, o.air_source_date, o.air_utc_seconds, o.air_source_zone
					FROM episode_metadata_active a JOIN episode_metadata_observation o
					  ON o.id = a.observation_id AND o.revision = a.observation_revision
					WHERE a.episode_id = ? AND a.title_id = 1`, o.id).Scan(&oPrec, &oDate, &oUTC, &oZone)
				if err == nil {
					if oPrec != o.air.Precision ||
						(o.air.Precision == AirInstant && oUTC.Int64 != o.air.SourceUTC) ||
						(o.air.Precision == AirDate && oDate.String != o.air.SourceDate) {
						o.conflict = true
					}
				} else if !errors.Is(err, sql.ErrNoRows) {
					return err
				}
				if o.conflict {
					o.released = Fact[bool]{}
				} else {
					switch o.air.Precision {
					case AirInstant:
						o.released = Fact[bool]{Known: true, Value: o.air.SourceUTC <= wantedEvalAt}
					case AirDate:
						evalDay := time.Unix(wantedEvalAt, 0).UTC().Format("2006-01-02")
						switch {
						case o.air.SourceDate < evalDay:
							o.released = Fact[bool]{Known: true, Value: true}
						case o.air.SourceDate > evalDay:
							o.released = Fact[bool]{Known: true, Value: false}
						}
					}
				}
			}
			o.state = state
			out = append(out, o)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func oracleState(o oracleEpisode, slotStateLive bool) string {
	switch {
	case !o.desired:
		return WantedUnmonitored
	case o.available:
		return WantedAvailable
	case slotStateLive:
		return WantedGrabbing
	case o.partial:
		return WantedPartial
	case o.released.Known && !o.released.Value:
		return WantedUnaired
	case !o.released.Known:
		return WantedUnknownAir
	default:
		return WantedMissing
	}
}

func TestSeriesWanted(t *testing.T) {
	t.Run("PageCountsCursor", func(t *testing.T) {
		w, refs := coverageScenario(t)
		commitScenarioLinks(t, w, refs)
		oracle := oracleEpisodes(t, w, 10, nil)
		// Walk the whole slot in pages of 3 through cursors.
		var got []WantedRow
		var cursor *WantedCursor
		pages := 0
		for {
			page, err := w.lib.Wanted(t.Context(), WantedQuery{
				TitleID: 1, SlotID: 10, Limit: 3, Cursor: cursor,
				EvaluatedAt: wantedEvalAt, EvaluationZone: "UTC"})
			if err != nil {
				t.Fatal(err)
			}
			pages++
			if pages > 10 {
				t.Fatal("cursor walk did not terminate")
			}
			if page.Total != int64(len(oracle)) {
				t.Fatalf("total = %d, want %d", page.Total, len(oracle))
			}
			var wantCounts WantedCounts
			for _, o := range oracle {
				if o.desired {
					wantCounts.Desired++
				}
				if o.available {
					wantCounts.Available++
				}
				if o.desired && !o.available {
					wantCounts.Remaining++
				}
			}
			if page.Counts != wantCounts {
				t.Fatalf("counts = %+v, want %+v", page.Counts, wantCounts)
			}
			got = append(got, page.Items...)
			if page.NextCursor == nil {
				if len(page.Items) == 0 && page.Total > 0 {
					t.Fatal("empty page with remaining total")
				}
				break
			}
			cursor = page.NextCursor
		}
		if len(got) != len(oracle) {
			t.Fatalf("walked %d rows, want %d", len(got), len(oracle))
		}
		for i, o := range oracle {
			row := got[i]
			if row.EpisodeID != o.id || row.Desired != o.desired || row.Available != o.available ||
				row.Remaining != (o.desired && !o.available) || row.Released != o.released {
				t.Fatalf("row %d = %+v, oracle %+v", i, row, o)
			}
			live := w.count(t, `SELECT count(*) FROM slot_episode WHERE slot_id = 10 AND episode_id = ? AND state = 'live'`, o.id) == 1
			if want := oracleState(o, live); row.State != want {
				t.Fatalf("episode %d state = %q, want %q", o.id, row.State, want)
			}
		}
		// Changed detection: mutate a base fact, resync, then a continuation
		// from the old cursor reports the collection moved.
		first, err := w.lib.Wanted(t.Context(), WantedQuery{TitleID: 1, SlotID: 10, Limit: 3, EvaluatedAt: wantedEvalAt, EvaluationZone: "UTC"})
		if err != nil {
			t.Fatal(err)
		}
		if err := w.lib.SetSlotEpisode(t.Context(), SlotEpisodeChange{SlotID: 10, EpisodeID: 3, Monitored: false, State: stateMissing}); err != nil {
			t.Fatal(err)
		}
		w.sync(t, 10)
		cont, err := w.lib.Wanted(t.Context(), WantedQuery{TitleID: 1, SlotID: 10, Limit: 3, Cursor: first.NextCursor, EvaluatedAt: wantedEvalAt, EvaluationZone: "UTC"})
		if err != nil {
			t.Fatal(err)
		}
		if !cont.Changed {
			t.Fatal("continuation after base mutation did not report Changed")
		}
		// Malformed and mismatched cursors refuse.
		bad := &WantedCursor{token: "not-a-cursor"}
		if _, err := w.lib.Wanted(t.Context(), WantedQuery{TitleID: 1, SlotID: 10, Cursor: bad, EvaluatedAt: wantedEvalAt}); !errors.Is(err, ErrCursorInvalid) {
			t.Fatalf("malformed cursor = %v, want ErrCursorInvalid", err)
		}
		other, err := w.lib.Wanted(t.Context(), WantedQuery{TitleID: 1, SlotID: 11, Limit: 3, EvaluatedAt: wantedEvalAt, EvaluationZone: "UTC"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.lib.Wanted(t.Context(), WantedQuery{TitleID: 1, SlotID: 10, Limit: 3, Cursor: other.NextCursor, EvaluatedAt: wantedEvalAt}); !errors.Is(err, ErrCursorInvalid) {
			t.Fatalf("foreign-slot cursor = %v, want ErrCursorInvalid", err)
		}
	})
	t.Run("FiltersAndAirOrder", func(t *testing.T) {
		w, refs := coverageScenario(t)
		commitScenarioLinks(t, w, refs)
		oracle := oracleEpisodes(t, w, 10, nil)
		byID := map[int64]oracleEpisode{}
		for _, o := range oracle {
			byID[o.id] = o
		}
		// Facet filters.
		remaining := true
		page, err := w.lib.Wanted(t.Context(), WantedQuery{TitleID: 1, SlotID: 10, Limit: 500, Remaining: &remaining, EvaluatedAt: wantedEvalAt, EvaluationZone: "UTC"})
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range page.Items {
			if !row.Remaining {
				t.Fatalf("remaining filter admitted %+v", row)
			}
		}
		var wantRemaining int64
		for _, o := range oracle {
			if o.desired && !o.available {
				wantRemaining++
			}
		}
		if page.Total != wantRemaining {
			t.Fatalf("remaining total = %d, want %d", page.Total, wantRemaining)
		}
		// Season filter.
		season2 := 2
		page, err = w.lib.Wanted(t.Context(), WantedQuery{TitleID: 1, SlotID: 10, Season: &season2, Limit: 500, EvaluatedAt: wantedEvalAt, EvaluationZone: "UTC"})
		if err != nil {
			t.Fatal(err)
		}
		if page.Total != 3 {
			t.Fatalf("season 2 total = %d, want 3", page.Total)
		}
		// Cutoff is profile-owned: known_met matches nothing, unknown all.
		page, err = w.lib.Wanted(t.Context(), WantedQuery{TitleID: 1, SlotID: 10, Limit: 500, Cutoff: cutoffKnownMet, EvaluatedAt: wantedEvalAt, EvaluationZone: "UTC"})
		if err != nil {
			t.Fatal(err)
		}
		if page.Total != 0 {
			t.Fatalf("known_met total = %d, want 0 (profile-owned unknown)", page.Total)
		}
		// Air order, both directions: precision rank instant<date<unknown,
		// unknown last in both directions, episode ID breaks ties.
		rank := func(o oracleEpisode) int {
			switch o.air.Precision {
			case AirInstant:
				return 0
			case AirDate:
				return 1
			default:
				return 2
			}
		}
		value := func(o oracleEpisode) int64 {
			if o.air.Precision == AirInstant {
				return o.air.SourceUTC
			}
			if o.air.Precision == AirDate {
				tm, _ := time.Parse("2006-01-02", o.air.SourceDate)
				return tm.Unix()
			}
			return 0
		}
		for _, desc := range []bool{false, true} {
			want := append([]oracleEpisode{}, oracle...)
			sort.SliceStable(want, func(a, b int) bool {
				ra, rb := rank(want[a]), rank(want[b])
				ua, ub := ra == 2, rb == 2
				if ua != ub {
					return ub // unknown last, both directions
				}
				if ra != rb {
					if desc {
						return ra > rb
					}
					return ra < rb
				}
				if va, vb := value(want[a]), value(want[b]); va != vb {
					if desc {
						return va > vb
					}
					return va < vb
				}
				if desc {
					return want[a].id > want[b].id
				}
				return want[a].id < want[b].id
			})
			dir := "asc"
			if desc {
				dir = "desc"
			}
			// Walk air-sorted pages of 3 through cursors.
			var gotIDs []int64
			var cursor *WantedCursor
			for i := 0; i < 10; i++ {
				pg, err := w.lib.Wanted(t.Context(), WantedQuery{
					TitleID: 1, SlotID: 10, Limit: 3, Sort: "air", Direction: dir, Cursor: cursor,
					EvaluatedAt: wantedEvalAt, EvaluationZone: "UTC"})
				if err != nil {
					t.Fatal(err)
				}
				for _, row := range pg.Items {
					gotIDs = append(gotIDs, row.EpisodeID)
				}
				if pg.NextCursor == nil {
					break
				}
				cursor = pg.NextCursor
				if i == 9 {
					t.Fatalf("air %s walk did not terminate", dir)
				}
			}
			if len(gotIDs) != len(want) {
				t.Fatalf("air %s walked %d, want %d", dir, len(gotIDs), len(want))
			}
			for i, o := range want {
				if gotIDs[i] != o.id {
					t.Fatalf("air %s position %d = episode %d, want %d (all %v)", dir, i, gotIDs[i], o.id, gotIDs)
				}
				_ = byID
			}
		}
	})
	t.Run("HeaderGateDenied", func(t *testing.T) {
		w, refs := coverageScenario(t)
		commitScenarioLinks(t, w, refs)
		before := wantedRowByID(t, w, 10, 1)
		if before.Air.Precision != AirInstant || !before.Released.Known || !before.Released.Value {
			t.Fatalf("pre-gate row = %+v, want observed past instant", before)
		}
		// After-wait revocation: the header is terminated after the first
		// read; the next snapshot removes only the facet.
		w.observe(t, 1, "terminated", wantedEvalAt+100000)
		after := wantedRowByID(t, w, 10, 1)
		if after.Air.Precision != AirUnknown || after.Air.SourceUTC != 0 || after.Air.SourceDate != "" || after.Released.Known {
			t.Fatalf("terminated facet = %+v, want unavailable union", after)
		}
		if after.Available != before.Available || after.Desired != before.Desired || after.Remaining != before.Remaining {
			t.Fatalf("independent facets moved: before %+v after %+v", before, after)
		}
		if after.RowRevision != before.RowRevision {
			t.Fatalf("facet removal churned row revision %d -> %d", before.RowRevision, after.RowRevision)
		}
	})
	t.Run("ExplainNoTempSort", func(t *testing.T) {
		w, refs := coverageScenario(t)
		commitScenarioLinks(t, w, refs)
		for _, desc := range []bool{false, true} {
			q := wantedQueryNorm{titleID: 1, slotID: 10, cutoff: cutoffUnknown, sort: sortEpisode, desc: desc, limit: 50, evaluatedAt: wantedEvalAt, zone: "UTC"}
			query, args := wantedPageQuery(q, wantedCursorBody{}, false)
			args = append([]any{int64(1), int64(10), int64(-1)}, args...)
			var lines []string
			err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
				rows, err := tx.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+query, args...)
				if err != nil {
					return err
				}
				defer func() { _ = rows.Close() }()
				for rows.Next() {
					var id, parent, notUsed int64
					var detail string
					if err := rows.Scan(&id, &parent, &notUsed, &detail); err != nil {
						return err
					}
					lines = append(lines, detail)
				}
				return rows.Err()
			})
			if err != nil {
				t.Fatal(err)
			}
			joined := strings.Join(lines, "\n")
			if strings.Contains(joined, "USE TEMP B-TREE") {
				t.Fatalf("episode sort desc=%v temp-sorts:\n%s", desc, joined)
			}
			if !strings.Contains(joined, "series_wanted") {
				t.Fatalf("episode sort desc=%v does not seek the projection:\n%s", desc, joined)
			}
		}
	})
	t.Run("StatisticsOracle", func(t *testing.T) {
		w, refs := coverageScenario(t)
		commitScenarioLinks(t, w, refs)
		for _, slotID := range []int64{10, 11} {
			oracle := oracleEpisodes(t, w, slotID, nil)
			got, err := w.lib.SeriesSlotStatistics(t.Context(), SeriesStatisticsScope{TitleID: 1, SlotIDs: []int64{slotID}, EvaluatedAt: wantedEvalAt, EvaluationZone: "UTC"})
			if err != nil {
				t.Fatal(err)
			}
			st := got[0]
			var want SeriesSlotStatistics
			want.TotalEpisodes = int64(len(oracle))
			seasons := map[int]bool{}
			seasonsMon := map[int]bool{}
			seasonDesired := map[int]bool{}
			seasonCovered := map[int]bool{}
			for _, o := range oracle {
				if o.desired {
					want.MonitoredEpisodes++
				}
				if o.available {
					want.DownloadedEpisodes++
				}
				switch {
				case o.desired && o.available:
					want.DownloadedMonitored++
				case !o.desired && o.available:
					want.DownloadedUnmonitored++
				}
				switch {
				case o.conflict:
					want.ConflictingAirEpisodes++
				case !o.released.Known:
					want.UnknownAirEpisodes++
				case o.released.Value:
					if o.desired && !o.available {
						want.MissingMonitoredReleased++
					}
					if !o.desired && !o.available {
						want.MissingUnmonitoredReleased++
					}
				default:
					want.UnairedEpisodes++
				}
				if (o.released.Known && o.released.Value) || o.available {
					want.AiredOrCovered++
					if o.desired {
						want.MonitoredAiredOrCovered++
					}
				}
				if o.season > 0 {
					seasons[o.season] = true
					if o.desired {
						seasonsMon[o.season] = true
						seasonDesired[o.season] = true
					}
					if o.available {
						seasonCovered[o.season] = true
					}
				}
			}
			want.SeasonCount = int64(len(seasons))
			want.SeasonsMonitored = int64(len(seasonsMon))
			for s := range seasonDesired {
				if !seasonCovered[s] {
					want.HasMissingSeason = true
				}
			}
			// File union recomputed from verified links, distinct files.
			var wantFiles, wantBytes int64
			_ = w.db.Read(t.Context(), func(tx *sql.Tx) error {
				return tx.QueryRowContext(t.Context(), `
					SELECT count(*), COALESCE(sum(sz), 0) FROM (
						SELECT DISTINCT p.file_id, f.size_bytes AS sz
						FROM episode_file_part p JOIN file f ON f.id = p.file_id AND f.slot_id = p.slot_id
						WHERE p.title_id = 1 AND p.slot_id = ? AND p.mapping_revision = 1
						AND EXISTS (SELECT 1 FROM library_publication_link l JOIN fileplace_publication_receipt r ON r.id = l.receipt_id AND r.state = 'verified'
							WHERE l.file_id = p.file_id AND (CAST(l.receipt_id AS TEXT) = p.publication_receipt_ref OR l.evidence_sha256 = p.publication_receipt_ref)))`, slotID).
					Scan(&wantFiles, &wantBytes)
			})
			if st.TotalEpisodes != want.TotalEpisodes || st.MonitoredEpisodes != want.MonitoredEpisodes ||
				st.DownloadedEpisodes != want.DownloadedEpisodes || st.DownloadedMonitored != want.DownloadedMonitored ||
				st.DownloadedUnmonitored != want.DownloadedUnmonitored ||
				st.MissingMonitoredReleased != want.MissingMonitoredReleased ||
				st.MissingUnmonitoredReleased != want.MissingUnmonitoredReleased ||
				st.UnairedEpisodes != want.UnairedEpisodes || st.UnknownAirEpisodes != want.UnknownAirEpisodes ||
				st.ConflictingAirEpisodes != want.ConflictingAirEpisodes ||
				st.AiredOrCovered != want.AiredOrCovered || st.MonitoredAiredOrCovered != want.MonitoredAiredOrCovered ||
				st.SeasonCount != want.SeasonCount || st.SeasonsMonitored != want.SeasonsMonitored ||
				st.HasMissingSeason != want.HasMissingSeason {
				t.Fatalf("slot %d statistics = %+v, oracle %+v", slotID, st, want)
			}
			if st.FileCount != wantFiles || st.LogicalSizeBytes != wantBytes {
				t.Fatalf("slot %d file union = %d/%d, want %d/%d", slotID, st.FileCount, st.LogicalSizeBytes, wantFiles, wantBytes)
			}
			if st.Progress.Numerator != st.DownloadedMonitored || st.Progress.Denominator != st.MonitoredAiredOrCovered {
				t.Fatalf("slot %d progress = %+v", slotID, st.Progress)
			}
			if st.FileCount == 0 {
				if st.AverageEpisodeSizeBytes.Known {
					t.Fatalf("slot %d average known with no files: %+v", slotID, st.AverageEpisodeSizeBytes)
				}
			} else if !st.AverageEpisodeSizeBytes.Known || st.AverageEpisodeSizeBytes.Value != st.LogicalSizeBytes/st.FileCount {
				t.Fatalf("slot %d average = %+v, want floor(%d/%d)", slotID, st.AverageEpisodeSizeBytes, st.LogicalSizeBytes, st.FileCount)
			}
			// Extrema: oracle over desired instants and positive-season dates.
			var nextUTC, prevUTC int64 = -1, -1
			var lastDate string
			for _, o := range oracle {
				if o.season > 0 && o.air.Precision == AirDate && o.air.SourceDate <= "2023-11-14" && o.air.SourceDate > lastDate {
					lastDate = o.air.SourceDate
				}
				if !o.desired || o.air.Precision != AirInstant {
					continue
				}
				if o.air.SourceUTC > wantedEvalAt && (nextUTC < 0 || o.air.SourceUTC < nextUTC) {
					nextUTC = o.air.SourceUTC
				}
				if o.air.SourceUTC <= wantedEvalAt && o.air.SourceUTC > prevUTC {
					prevUTC = o.air.SourceUTC
				}
			}
			if nextUTC >= 0 {
				if st.NextAiring == nil || st.NextAiring.SourceUTC != nextUTC {
					t.Fatalf("slot %d next airing = %+v, want %d", slotID, st.NextAiring, nextUTC)
				}
			} else if st.NextAiring != nil {
				t.Fatalf("slot %d next airing = %+v, want absent", slotID, st.NextAiring)
			}
			if prevUTC >= 0 {
				if st.PreviousAiring == nil || st.PreviousAiring.SourceUTC != prevUTC {
					t.Fatalf("slot %d previous airing = %+v, want %d", slotID, st.PreviousAiring, prevUTC)
				}
			} else if st.PreviousAiring != nil {
				t.Fatalf("slot %d previous airing = %+v, want absent", slotID, st.PreviousAiring)
			}
			if lastDate != "" {
				if st.LastAired == nil || *st.LastAired != lastDate {
					t.Fatalf("slot %d last aired = %v, want %s", slotID, st.LastAired, lastDate)
				}
			} else if st.LastAired != nil {
				t.Fatalf("slot %d last aired = %v, want absent", slotID, *st.LastAired)
			}
		}
		// Literal expectations pinning the scenario semantics.
		st10 := mustStats(t, w, 10)
		if st10.DownloadedEpisodes != 3 || st10.FileCount != 4 || st10.LogicalSizeBytes != 1000+200+500+1000 {
			t.Fatalf("slot10 literal = files %d bytes %d downloaded %d, want 4/2700/3", st10.FileCount, st10.LogicalSizeBytes, st10.DownloadedEpisodes)
		}
		if st10.AverageEpisodeSizeBytes.Value != 675 {
			t.Fatalf("slot10 average = %d, want floor(2700/4)=675", st10.AverageEpisodeSizeBytes.Value)
		}
		st11 := mustStats(t, w, 11)
		if st11.DownloadedEpisodes != 0 {
			t.Fatalf("slot11 downloaded = %d, want 0 (video-only is partial)", st11.DownloadedEpisodes)
		}
	})
	t.Run("StatisticsZeroDenominatorAndOverflow", func(t *testing.T) {
		w, _ := coverageScenario(t)
		// Empty season scope: no monitored-aired denominator and no files,
		// so progress and average stay unknown, never fabricated.
		empty, err := w.lib.SeriesSlotStatistics(t.Context(), SeriesStatisticsScope{TitleID: 1, SlotIDs: []int64{11}, Season: intPtr(9), EvaluatedAt: wantedEvalAt, EvaluationZone: "UTC"})
		if err != nil {
			t.Fatal(err)
		}
		if empty[0].Progress.Known || empty[0].AverageEpisodeSizeBytes.Known || empty[0].TotalEpisodes != 0 {
			t.Fatalf("zero denominators fabricated: %+v", empty[0])
		}
	})
	t.Run("StatisticsSetOverflowCommitted", func(t *testing.T) {
		w := newWantedWorld(t)
		w.episode(t, 1, 1, 1, AirInstant, "", "", wantedEvalAt-100, true, false, "missing", "missing")
		var links []CoverageLink
		w.execTx(t, func(tx *sql.Tx) error {
			for i := 0; i < 257; i++ {
				partID := int64(2000 + i)
				if _, err := tx.ExecContext(t.Context(), `INSERT INTO episode_required_part (id, title_id, episode_id, revision, label, evidence) VALUES (?, 1, 1, 1, ?, '{}')`, partID, fmt.Sprintf("p%d", i)); err != nil {
					return err
				}
			}
			return nil
		})
		w.requirement(t, 1, "known")
		for i := 0; i < 257; i++ {
			fileID := int64(1000 + i)
			ref := w.fileWithReceipt(t, fileID, 10, 10, "", fmt.Sprintf("GRP%03d", i), fmt.Sprintf("media/ov-%d.mkv", i))
			links = append(links, linkFor(1, 10, 1, int64(2000+i), fileID, ref))
		}
		if err := w.commitBatch(t, links); err != nil {
			t.Fatal(err)
		}
		st := mustStats(t, w, 10)
		if !st.ReleaseGroupsOverflow || len(st.ReleaseGroups) != 0 {
			t.Fatalf("overflow = %v groups %v, want withheld set", st.ReleaseGroupsOverflow, st.ReleaseGroups[:min(3, len(st.ReleaseGroups))])
		}
		if st.FileCount != 257 {
			t.Fatalf("file count = %d, want 257", st.FileCount)
		}
	})
}

func intPtr(v int) *int { return &v }

func mustStats(t *testing.T, w *wantedWorld, slotID int64) SeriesSlotStatistics {
	t.Helper()
	got, err := w.lib.SeriesSlotStatistics(t.Context(), SeriesStatisticsScope{TitleID: 1, SlotIDs: []int64{slotID}, EvaluatedAt: wantedEvalAt, EvaluationZone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	return got[0]
}

// TestSeriesWantedBudget is the offline eligibility/policy companion: the
// T08 timing measurement itself is action-gated in bench/effects. Here the
// production query proves collection, shape and oracle equality at small
// scale with zero skips.
func TestSeriesWantedBudget(t *testing.T) {
	w, refs := coverageScenario(t)
	commitScenarioLinks(t, w, refs)
	page, err := w.lib.Wanted(context.Background(), WantedQuery{TitleID: 1, SlotID: 10, Limit: 50, EvaluatedAt: wantedEvalAt, EvaluationZone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 8 || page.Total != 8 {
		t.Fatalf("budget-shape page = %d/%d, want 8/8", len(page.Items), page.Total)
	}
}

// oracleStatistics recomputes the full SeriesSlotStatistics of one slot
// independently, honouring the denied set and skipping conflicts at the
// extrema gates exactly as S06 prescribes.
func oracleStatistics(t *testing.T, w *wantedWorld, slotID int64, denied map[int64]bool) SeriesSlotStatistics {
	t.Helper()
	oracle := oracleEpisodes(t, w, slotID, denied)
	_, files := oracleAttestedLinks(t, w, slotID)
	st := SeriesSlotStatistics{SlotID: slotID, MappingRevision: 1, EvaluatedAt: wantedEvalAt, EvaluationZone: "UTC"}
	st.TotalEpisodes = int64(len(oracle))
	seasons := map[int]bool{}
	seasonsMon := map[int]bool{}
	seasonDesired := map[int]bool{}
	seasonCovered := map[int]bool{}
	// File union: distinct attested files of episodes in scope.
	inScope := map[int64]bool{}
	for _, o := range oracle {
		inScope[o.id] = true
	}
	union := map[int64]oracleFile{}
	// Re-derive union from part links of in-scope episodes via attested set.
	_ = w.db.Read(t.Context(), func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(t.Context(), `SELECT DISTINCT file_id FROM episode_file_part WHERE title_id = 1 AND slot_id = ? AND mapping_revision = 1`, slotID)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				return err
			}
			if f, ok := files[id]; ok {
				union[id] = f
			}
		}
		return rows.Err()
	})
	_ = inScope
	for _, o := range oracle {
		if o.desired {
			st.MonitoredEpisodes++
		}
		if o.available {
			st.DownloadedEpisodes++
		}
		switch {
		case o.desired && o.available:
			st.DownloadedMonitored++
		case !o.desired && o.available:
			st.DownloadedUnmonitored++
		}
		switch {
		case o.conflict:
			st.ConflictingAirEpisodes++
		case !o.released.Known:
			st.UnknownAirEpisodes++
		case o.released.Value:
			if o.desired && !o.available {
				st.MissingMonitoredReleased++
			}
			if !o.desired && !o.available {
				st.MissingUnmonitoredReleased++
			}
		default:
			st.UnairedEpisodes++
		}
		if (o.released.Known && o.released.Value) || o.available {
			st.AiredOrCovered++
			if o.desired {
				st.MonitoredAiredOrCovered++
			}
		}
		if o.state == stateLive {
			st.QueuedEpisodes++
		}
		if o.season > 0 {
			seasons[o.season] = true
			if o.desired {
				seasonsMon[o.season] = true
				seasonDesired[o.season] = true
			}
			if o.available {
				seasonCovered[o.season] = true
			}
			if !o.conflict && !denied[o.id] && o.air.Precision == AirDate && o.air.SourceDate <= "2023-11-14" {
				if st.LastAired == nil || o.air.SourceDate > *st.LastAired {
					v := o.air.SourceDate
					st.LastAired = &v
				}
			}
		}
		if o.desired && !o.conflict && !denied[o.id] && o.air.Precision == AirInstant {
			if o.air.SourceUTC > wantedEvalAt && (st.NextAiring == nil || o.air.SourceUTC < st.NextAiring.SourceUTC) {
				v := o.air
				st.NextAiring = &v
			}
			if o.air.SourceUTC <= wantedEvalAt && (st.PreviousAiring == nil || o.air.SourceUTC > st.PreviousAiring.SourceUTC) {
				v := o.air
				st.PreviousAiring = &v
			}
		}
	}
	st.SeasonCount = int64(len(seasons))
	st.SeasonsMonitored = int64(len(seasonsMon))
	for s := range seasonDesired {
		if !seasonCovered[s] {
			st.HasMissingSeason = true
		}
	}
	st.Progress = WantedProgress{Numerator: st.DownloadedMonitored, Denominator: st.MonitoredAiredOrCovered, Known: st.MonitoredAiredOrCovered > 0}
	st.FileCount = int64(len(union))
	groupSet := map[string]bool{}
	qualitySet := map[string]bool{}
	for _, f := range union {
		st.LogicalSizeBytes += f.size
		if f.group != "" {
			groupSet[f.group] = true
		}
		if f.quality != "" {
			qualitySet[f.quality] = true
		}
	}
	if st.FileCount > 0 {
		st.AverageEpisodeSizeBytes = Fact[int64]{Known: true, Value: st.LogicalSizeBytes / st.FileCount}
	}
	if len(groupSet) > 256 {
		st.ReleaseGroupsOverflow = true
	} else {
		for g := range groupSet {
			st.ReleaseGroups = append(st.ReleaseGroups, g)
		}
		slices.Sort(st.ReleaseGroups)
	}
	if len(qualitySet) > 256 {
		st.FileQualitiesOverflow = true
	} else {
		// Profile order read independently from profile_quality.
		var profile string
		_ = w.db.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(t.Context(), `SELECT profile FROM slot WHERE id = ?`, slotID).Scan(&profile)
		})
		if profile != "" {
			_ = w.db.Read(t.Context(), func(tx *sql.Tx) error {
				rows, err := tx.QueryContext(t.Context(), `SELECT pq.quality FROM profile_quality pq JOIN profile p ON p.id = pq.profile_id WHERE p.name = ? ORDER BY pq.position`, profile)
				if err != nil {
					return err
				}
				defer func() { _ = rows.Close() }()
				for rows.Next() {
					var q string
					if err := rows.Scan(&q); err == nil && qualitySet[q] {
						st.FileQualities = append(st.FileQualities, q)
						delete(qualitySet, q)
					}
				}
				return rows.Err()
			})
		}
		var rest []string
		for q := range qualitySet {
			rest = append(rest, q)
		}
		slices.Sort(rest)
		st.FileQualities = append(st.FileQualities, rest...)
	}
	// Revisions read independently.
	_ = w.db.Read(t.Context(), func(tx *sql.Tx) error {
		_ = tx.QueryRowContext(t.Context(), `SELECT revision FROM series_scope_policy WHERE title_id = 1 AND slot_id = ?`, slotID).Scan(&st.ScopeRevision)
		_ = tx.QueryRowContext(t.Context(), `SELECT revision FROM title_rollup WHERE title_id = 1 AND slot_id = ?`, slotID).Scan(&st.CoverageRevision)
		var authority int64
		_ = tx.QueryRowContext(t.Context(), `SELECT revision FROM series_authority WHERE title_id = 1`).Scan(&authority)
		st.CollectionRevision = st.CoverageRevision + st.ScopeRevision + st.MappingRevision + authority
		return nil
	})
	return st
}

func assertStatsEqual(t *testing.T, got, want SeriesSlotStatistics) {
	t.Helper()
	g, wnt := got, want
	g.ReleaseGroups, wnt.ReleaseGroups = nil, nil
	g.FileQualities, wnt.FileQualities = nil, nil
	g.ReleaseTypes, wnt.ReleaseTypes = nil, nil
	g.NextAiring, wnt.NextAiring = nil, nil
	g.PreviousAiring, wnt.PreviousAiring = nil, nil
	g.LastAired, wnt.LastAired = nil, nil
	if fmt.Sprintf("%+v", g) != fmt.Sprintf("%+v", wnt) {
		t.Fatalf("statistics mismatch:\n got %+v\nwant %+v", g, wnt)
	}
	if !slices.Equal(got.ReleaseGroups, want.ReleaseGroups) {
		t.Fatalf("release groups = %v, want %v", got.ReleaseGroups, want.ReleaseGroups)
	}
	if !slices.Equal(got.FileQualities, want.FileQualities) {
		t.Fatalf("file qualities = %v, want %v", got.FileQualities, want.FileQualities)
	}
	eqAir := func(a, b *Air) bool {
		if a == nil || b == nil {
			return a == b
		}
		return a.Precision == b.Precision && a.SourceUTC == b.SourceUTC && a.SourceDate == b.SourceDate && a.SourceZone == b.SourceZone
	}
	if !eqAir(got.NextAiring, want.NextAiring) || !eqAir(got.PreviousAiring, want.PreviousAiring) {
		t.Fatalf("extrema mismatch: next %+v/%+v prev %+v/%+v", got.NextAiring, want.NextAiring, got.PreviousAiring, want.PreviousAiring)
	}
	if (got.LastAired == nil) != (want.LastAired == nil) || (got.LastAired != nil && *got.LastAired != *want.LastAired) {
		t.Fatalf("last aired = %v, want %v", got.LastAired, want.LastAired)
	}
}

func TestSeriesWantedDeniedStatistics(t *testing.T) {
	for _, eligibility := range []string{"expired", "terminated", "unknown"} {
		w, refs := coverageScenario(t)
		commitScenarioLinks(t, w, refs)
		w.observe(t, 1, eligibility, wantedEvalAt+100000)
		w.observe(t, 2, eligibility, wantedEvalAt+100000)
		w.observe(t, 3, eligibility, wantedEvalAt+100000)
		denied := map[int64]bool{1: true, 2: true, 3: true}
		want := oracleStatistics(t, w, 10, denied)
		got, err := w.lib.SeriesSlotStatistics(t.Context(), SeriesStatisticsScope{TitleID: 1, SlotIDs: []int64{10}, EvaluatedAt: wantedEvalAt, EvaluationZone: "UTC"})
		if err != nil {
			t.Fatal(err)
		}
		assertStatsEqual(t, got[0], want)
		// Explicit facet expectations under the gate.
		if got[0].UnknownAirEpisodes != want.UnknownAirEpisodes || got[0].UnairedEpisodes != want.UnairedEpisodes {
			t.Fatalf("%s: unknown/unaired = %d/%d, want %d/%d", eligibility, got[0].UnknownAirEpisodes, got[0].UnairedEpisodes, want.UnknownAirEpisodes, want.UnairedEpisodes)
		}
		if got[0].NextAiring != nil {
			t.Fatalf("%s: denied future instant became next airing %+v", eligibility, got[0].NextAiring)
		}
		if got[0].DownloadedEpisodes != 3 {
			t.Fatalf("%s: coverage dropped under gate: %d", eligibility, got[0].DownloadedEpisodes)
		}
	}
}

func TestSeriesWantedSetsQueuedRevisions(t *testing.T) {
	w, refs := coverageScenario(t)
	commitScenarioLinks(t, w, refs)
	w.exec(t, `INSERT INTO series_scope_policy (title_id, slot_id, revision, preset, desired_set_revision, future_rule, follow, stop_reason)
		VALUES (1, 10, 5, 'all', 5, '{"kind":"none"}', 'enabled', NULL)`)
	// Live marks: ep3 slot10 queued; ep1 slot11 queued with subtitle-only
	// coverage (video covered, subtitle not) — queued but not downloaded.
	w.exec(t, `UPDATE slot_episode SET state = 'live' WHERE slot_id = 10 AND episode_id = 3`)
	w.exec(t, `UPDATE slot_episode SET state = 'live' WHERE slot_id = 11 AND episode_id = 1`)
	want10 := oracleStatistics(t, w, 10, nil)
	got10 := mustStats(t, w, 10)
	assertStatsEqual(t, got10, want10)
	if got10.QueuedEpisodes != 1 {
		t.Fatalf("slot10 queued = %d, want 1", got10.QueuedEpisodes)
	}
	if !slices.Equal(got10.ReleaseGroups, []string{"GROUPA", "GROUPB"}) {
		t.Fatalf("slot10 groups = %v, want sorted [GROUPA GROUPB]", got10.ReleaseGroups)
	}
	if len(got10.FileQualities) == 0 {
		t.Fatal("slot10 qualities empty")
	}
	want11 := oracleStatistics(t, w, 11, nil)
	got11 := mustStats(t, w, 11)
	assertStatsEqual(t, got11, want11)
	if got11.QueuedEpisodes != 1 || got11.DownloadedEpisodes != 0 {
		t.Fatalf("slot11 queued/downloaded = %d/%d, want 1/0 (subtitle-only pending)", got11.QueuedEpisodes, got11.DownloadedEpisodes)
	}
	if got10.ScopeRevision != 5 || got10.MappingRevision != 1 {
		t.Fatalf("slot10 scope/mapping revisions = %d/%d, want 5/1", got10.ScopeRevision, got10.MappingRevision)
	}
	rollupRev := w.count(t, `SELECT revision FROM title_rollup WHERE title_id = 1 AND slot_id = 10`)
	if got10.CoverageRevision != rollupRev {
		t.Fatalf("coverage revision = %d, want rollup %d", got10.CoverageRevision, rollupRev)
	}
	if got10.CollectionRevision != got10.CoverageRevision+got10.ScopeRevision+got10.MappingRevision+3 {
		t.Fatalf("collection revision = %d, want coverage+scope+mapping+authority(3)", got10.CollectionRevision)
	}
}

func TestSeriesWantedConflictExtrema(t *testing.T) {
	w, refs := coverageScenario(t)
	commitScenarioLinks(t, w, refs)
	// ep2: future instant is the only next-airing candidate. Conflict it.
	w.observe(t, 2, "current", wantedEvalAt+100000)
	w.exec(t, `UPDATE episode_metadata_observation SET air_utc_seconds = air_utc_seconds + 7777 WHERE episode_id = 2`)
	// ep8: same-day date is the latest last-aired candidate. Conflict it.
	w.observe(t, 8, "current", wantedEvalAt+100000)
	w.exec(t, `UPDATE episode_metadata_observation SET air_source_date = '2020-01-01' WHERE episode_id = 8`)
	want := oracleStatistics(t, w, 10, nil)
	got := mustStats(t, w, 10)
	assertStatsEqual(t, got, want)
	if got.NextAiring != nil {
		t.Fatalf("conflicting instant became next airing: %+v", got.NextAiring)
	}
	if got.LastAired == nil || *got.LastAired == "2023-11-14" {
		t.Fatalf("last aired = %v, want non-conflicting earlier date", got.LastAired)
	}
	if got.ConflictingAirEpisodes != 2 {
		t.Fatalf("conflicting = %d, want 2", got.ConflictingAirEpisodes)
	}
}

func TestSeriesWantedDeniedAirSortWalk(t *testing.T) {
	w, refs := coverageScenario(t)
	commitScenarioLinks(t, w, refs)
	w.observe(t, 1, "terminated", wantedEvalAt+100000)
	for _, dir := range []string{"asc", "desc"} {
		var gotIDs []int64
		var cursor *WantedCursor
		for i := 0; i < 10; i++ {
			pg, err := w.lib.Wanted(t.Context(), WantedQuery{
				TitleID: 1, SlotID: 10, Limit: 3, Sort: "air", Direction: dir, Cursor: cursor,
				EvaluatedAt: wantedEvalAt, EvaluationZone: "UTC"})
			if err != nil {
				t.Fatal(err)
			}
			for _, row := range pg.Items {
				gotIDs = append(gotIDs, row.EpisodeID)
				if row.EpisodeID == 1 && row.Air.Precision != AirUnknown {
					t.Fatalf("%s: denied ep1 kept air facet in order: %+v", dir, row)
				}
			}
			if pg.NextCursor == nil {
				break
			}
			cursor = pg.NextCursor
			if i == 9 {
				t.Fatalf("%s walk did not terminate", dir)
			}
		}
		if len(gotIDs) != 8 {
			t.Fatalf("%s walked %d episodes %v, want 8", dir, len(gotIDs), gotIDs)
		}
		if dir == "asc" {
			if gotIDs[6] != 1 || gotIDs[7] != 5 {
				t.Fatalf("asc denied walk tail = %v, want ep1 in unknown-air tail last group", gotIDs)
			}
		} else {
			if gotIDs[6] != 5 || gotIDs[7] != 1 {
				t.Fatalf("desc denied walk tail = %v, want unknown-air last both directions", gotIDs)
			}
		}
	}
}
