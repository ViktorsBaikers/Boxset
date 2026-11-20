//go:build !race

package main

// The header-echo rehearsal reuses the shared full fixture snapshot, so this
// file joins closure_fixture_test.go's !race build: bench work is excluded
// from the race gates and the full seed is a scale witness, not a race subject.

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/jobs"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/server"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

func TestClosureOracleAliasSearch(t *testing.T) {
	world := newClosureWorld(t)
	oracle, err := closureReadOracle(t.Context(), world.db)
	if err != nil {
		t.Fatalf("read oracle: %v", err)
	}
	case24 := oracle.forCase(closureCases[24])
	got, err := world.lib.Search(t.Context(), closureUniqueAlias(2), 50)
	if err != nil {
		t.Fatalf("Library.Search: %v", err)
	}
	if !slices.Equal(case24.ids, got) || len(got) != 1 {
		t.Fatalf("oracle alias ids = %v, Library.Search = %v", case24.ids, got)
	}
	case25 := oracle.forCase(closureCases[25])
	shared, err := world.lib.Search(t.Context(), closureSharedAlias, 50)
	if err != nil {
		t.Fatalf("Library.Search shared: %v", err)
	}
	if !slices.Equal(case25.ids, shared) || len(shared) != 3 {
		t.Fatalf("oracle shared ids = %v, Library.Search = %v", case25.ids, shared)
	}
	// The expected ids come from the base tables too: the unique term names one
	// alias owner and the shared term names every title, ascending.
	var owner int64
	if err := world.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT title_id FROM title_alias WHERE alias = ? LIMIT 1`,
			closureUniqueAlias(2)).Scan(&owner)
	}); err != nil {
		t.Fatalf("alias owner: %v", err)
	}
	if !slices.Equal(case24.ids, []library.TitleID{library.TitleID(owner)}) {
		t.Fatalf("oracle alias ids = %v, want the alias owner %d", case24.ids, owner)
	}
	var everyTitle []library.TitleID
	if err := world.db.Read(t.Context(), func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(t.Context(), `SELECT id FROM title ORDER BY id`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id library.TitleID
			if err := rows.Scan(&id); err != nil {
				return err
			}
			everyTitle = append(everyTitle, id)
		}
		return rows.Err()
	}); err != nil {
		t.Fatalf("title ids: %v", err)
	}
	if !slices.Equal(case25.ids, everyTitle) {
		t.Fatalf("oracle shared ids = %v, want every title %v", case25.ids, everyTitle)
	}
	// The term lives only in an alias, so a name-only derivation cannot produce it.
	var named int64
	if err := world.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM title WHERE instr(lower(name), lower(?)) > 0`,
			closureUniqueAlias(2)).Scan(&named)
	}); err != nil {
		t.Fatalf("name scan: %v", err)
	}
	if named != 0 {
		t.Fatalf("%d title names contain the alias term", named)
	}
	// The oracle answers the same without the index under test: the case the
	// replacement must keep green needs no index row to predict.
	replaced := newClosureWorld(t)
	before, err := closureReadOracle(t.Context(), replaced.db)
	if err != nil {
		t.Fatalf("read oracle before replacement: %v", err)
	}
	dropClosureFTS(t, replaced.db)
	after, err := closureReadOracle(t.Context(), replaced.db)
	if err != nil {
		t.Fatalf("read oracle without the index: %v", err)
	}
	if !reflect.DeepEqual(before.cases, after.cases) {
		t.Fatalf("oracle changed with the index: %v vs %v", before.cases, after.cases)
	}
	if _, err := replaced.lib.Search(t.Context(), closureUniqueAlias(2), 50); err == nil {
		t.Fatal("Library.Search still answered after every FTS table was dropped")
	}
}

// dropClosureFTS removes every FTS5 table the applied schema holds, whatever
// its name: the index is the object under test, not a fixed table name.
func dropClosureFTS(t *testing.T, db *store.DB) {
	t.Helper()
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(t.Context(),
			`SELECT name FROM sqlite_schema WHERE type = 'table' AND sql LIKE '%USING fts5%' ORDER BY name`)
		if err != nil {
			return err
		}
		var names []string
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				_ = rows.Close()
				return err
			}
			names = append(names, name)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, name := range names {
			if _, err := tx.ExecContext(t.Context(), `DROP TABLE "`+strings.ReplaceAll(name, `"`, `""`)+`"`); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("drop FTS tables: %v", err)
	}
	var remaining int
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(),
			`SELECT count(*) FROM sqlite_schema WHERE type = 'table' AND sql LIKE '%USING fts5%'`).Scan(&remaining)
	}); err != nil {
		t.Fatalf("count remaining FTS tables: %v", err)
	}
	if remaining != 0 {
		t.Fatalf("%d FTS tables remain after the drop", remaining)
	}
}

// TestClosureOracleNameSearch covers the oracle's name branch and the union
// it shares with the alias branch: a title reached by both paths is one id.
func TestClosureOracleNameSearch(t *testing.T) {
	world := newClosureWorld(t)
	const term = "Closure title 1"
	var id library.TitleID
	if err := world.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT id FROM title WHERE name = ?`, term).Scan(&id)
	}); err != nil {
		t.Fatalf("title id: %v", err)
	}
	var aliases int
	if err := world.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(),
			`SELECT count(*) FROM title_alias WHERE instr(lower(alias), lower(?)) > 0`, term).Scan(&aliases)
	}); err != nil {
		t.Fatalf("alias scan: %v", err)
	}
	if aliases != 0 {
		t.Fatalf("%d aliases contain the name term", aliases)
	}
	check := func(step string) {
		t.Helper()
		ids, err := closureSearchOracle(t.Context(), world.db, term, 50)
		if err != nil {
			t.Fatalf("%s oracle: %v", step, err)
		}
		if !slices.Equal(ids, []library.TitleID{id}) {
			t.Fatalf("%s oracle ids = %v, want [%d]", step, ids, id)
		}
		got, err := world.lib.Search(t.Context(), term, 50)
		if err != nil {
			t.Fatalf("%s Library.Search: %v", step, err)
		}
		if !slices.Equal(got, ids) {
			t.Fatalf("%s Library.Search = %v, oracle = %v", step, got, ids)
		}
	}
	check("name-only")
	// The same title now matches by name and by alias; the union returns it once.
	if err := world.lib.SetAliases(t.Context(), id, nil, []string{term}); err != nil {
		t.Fatalf("SetAliases: %v", err)
	}
	var matches int
	if err := world.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT
			(SELECT count(*) FROM title WHERE instr(lower(name), lower(?)) > 0) +
			(SELECT count(*) FROM title_alias WHERE instr(lower(alias), lower(?)) > 0)`, term, term).Scan(&matches)
	}); err != nil {
		t.Fatalf("base match count: %v", err)
	}
	if matches < 2 {
		t.Fatalf("base tables hold %d matches, want name and alias", matches)
	}
	check("name+alias union")
}

func TestClosureStoreLoadRequiresProbe(t *testing.T) {
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "store.db"), store.Options{})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ops, commits, err := closureStoreLoad(t.Context(), db, func(int64, int64) {})
	if reason := closureReason(err); reason != "load_witness" || ops != 0 || commits != 0 {
		t.Fatalf("load without a probe = (%d,%d,%v), want the fixed witness refusal", ops, commits, err)
	}
	if !strings.Contains(err.Error(), "store_write:") {
		t.Fatalf("load without a probe = %v, want the write error named", err)
	}
	if err := closureEnsureProbe(t.Context(), db); err != nil {
		t.Fatalf("create probe: %v", err)
	}
	if err := closureEnsureProbe(t.Context(), db); err != nil {
		t.Fatalf("existing probe: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	type result struct {
		ops, commits int64
		err          error
	}
	done := make(chan result, 1)
	base := db.Commits()
	go func() {
		ops, commits, err := closureStoreLoad(ctx, db, func(int64, int64) {})
		done <- result{ops: ops, commits: commits, err: err}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for db.Commits() <= base {
		if time.Now().After(deadline) {
			t.Fatal("store load committed nothing")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	if got := <-done; got.err != nil || got.ops < 1 || got.commits < 1 {
		t.Fatalf("positive load = (%d,%d,%v)", got.ops, got.commits, got.err)
	}
}

func TestClosureStartLoadWaitsForLiveWitness(t *testing.T) {
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "store.db"), store.Options{})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	serving := &server.Serving{Effects: &server.Effects{DB: db, Jobs: closureImmediateRuntime(t, db, nil)}}
	t.Run("a held first write delays the start", func(t *testing.T) {
		held, released := make(chan struct{}), make(chan struct{})
		hold := func(ctx context.Context, publish func(int64, int64)) (int64, int64, error) {
			close(held)
			<-released
			publish(1, 1)
			<-ctx.Done()
			return 1, 1, nil
		}
		live := func(ctx context.Context, publish func(int64, int64)) (int64, int64, error) {
			publish(1, 0)
			<-ctx.Done()
			return 1, 0, nil
		}
		type result struct {
			load *closureLoad
			stop func()
			err  error
		}
		started := make(chan result, 1)
		go func() {
			load, stop, err := closureStartLoadWith(t.Context(), serving, time.After(5*time.Second), [2]closureSlotLoad{hold, live})
			started <- result{load: load, stop: stop, err: err}
		}()
		<-held
		select {
		case got := <-started:
			t.Fatalf("start returned before the held first write: %v", got.err)
		case <-time.After(50 * time.Millisecond):
		}
		close(released)
		var got result
		select {
		case got = <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("start did not return after the first write landed")
		}
		if got.err != nil {
			t.Fatalf("start = %v", got.err)
		}
		if got.load.live.ops[0].Load() < 1 || got.load.live.ops[1].Load() < 1 {
			t.Fatalf("start opened on a load with ops=%d,%d", got.load.live.ops[0].Load(), got.load.live.ops[1].Load())
		}
		got.stop()
		if !slices.Equal(got.load.Operations, []int64{1, 1}) {
			t.Fatalf("drained operations = %v", got.load.Operations)
		}
	})
	t.Run("a slot that never writes returns load_start", func(t *testing.T) {
		held := make(chan struct{})
		silentDrained, liveDrained := make(chan struct{}), make(chan struct{})
		silent := func(ctx context.Context, _ func(int64, int64)) (int64, int64, error) {
			close(held)
			<-ctx.Done()
			close(silentDrained)
			return 0, 0, nil
		}
		live := func(ctx context.Context, publish func(int64, int64)) (int64, int64, error) {
			publish(1, 0)
			<-ctx.Done()
			close(liveDrained)
			return 1, 0, nil
		}
		timeout := make(chan time.Time)
		type result struct {
			load *closureLoad
			stop func()
			err  error
		}
		started := make(chan result, 1)
		go func() {
			load, stop, err := closureStartLoadWith(t.Context(), serving, timeout, [2]closureSlotLoad{silent, live})
			started <- result{load: load, stop: stop, err: err}
		}()
		<-held
		select {
		case got := <-started:
			t.Fatalf("start returned before the timeout event: %v", got.err)
		case <-time.After(50 * time.Millisecond):
		}
		close(timeout)
		var got result
		select {
		case got = <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("start did not return after the timeout event")
		}
		if got.load != nil || got.stop != nil {
			t.Fatalf("failed start returned load=%v stop=%v", got.load, got.stop != nil)
		}
		if got.err == nil || got.err.Error() != "load_start: slot 0" {
			t.Fatalf("start = %v, want load_start: slot 0", got.err)
		}
		select {
		case <-silentDrained:
		default:
			t.Fatal("the silent lease was not drained")
		}
		select {
		case <-liveDrained:
		default:
			t.Fatal("the live lease was not drained")
		}
	})
}

func TestClosureLoadWitness(t *testing.T) {
	positive := closureLoad{
		Slots: 2, AcquiredNS: []int64{0, 0}, ReleasedNS: []int64{1, 1},
		Operations: []int64{1, 1}, Commits: []int64{1, 0},
	}
	if err := validateClosureLoad(&positive); err != nil {
		t.Fatalf("positive witness: %v", err)
	}
	for _, tc := range []struct {
		name       string
		operations []int64
		commits    []int64
	}{
		{"zero operations", []int64{0, 1}, []int64{1, 0}},
		{"zero commits", []int64{1, 1}, []int64{0, 0}},
	} {
		load := closureLoad{
			Slots: 2, AcquiredNS: []int64{0, 0}, ReleasedNS: []int64{1, 1},
			Operations: tc.operations, Commits: tc.commits,
		}
		if reason := closureReason(validateClosureLoad(&load)); reason != "load_witness" {
			t.Fatalf("%s: reason = %q", tc.name, reason)
		}
	}
	set := testSet("aa", false)
	if err := closureLoadWitness(set); err != nil {
		t.Fatalf("record set witness: %v", err)
	}
	set.Executions[0].Workers[0].Load.Operations[0] = 0
	if reason := closureReason(closureLoadWitness(set)); reason != "load_witness" {
		t.Fatalf("record set zero witness: reason = %q", reason)
	}
	verdict := closureJudge(set)
	if verdict.Status != 2 || verdict.Marker != "CLOSURE-BENCH-INVALID" ||
		!slices.Equal(verdict.Reasons, []string{"load_witness"}) {
		t.Fatalf("judge verdict = %+v", verdict)
	}
	if _, err := encodeClosureRecordSet(set); closureReason(err) != "load_witness" {
		t.Fatalf("wire accepted a zero store-load witness: %v", err)
	}
}

func TestClosureLoadStopsBySlotIndex(t *testing.T) {
	fresh := func() *closureLoad {
		return &closureLoad{
			Slots: 2, AcquiredNS: make([]int64, 2), ReleasedNS: make([]int64, 2),
			Operations: make([]int64, 2), Commits: make([]int64, 2),
		}
	}
	t.Run("values and error follow the index", func(t *testing.T) {
		load := fresh()
		broken := errors.New("slot 0 writer refused")
		done := make(chan closureSlotState, 2)
		done <- closureSlotState{index: 1, acquired: 20, released: 40, operations: 7044}
		done <- closureSlotState{index: 0, acquired: 10, released: 30, err: broken}
		closureStopLoad(t.Context(), load, done)
		if !slices.Equal(load.AcquiredNS, []int64{10, 20}) ||
			!slices.Equal(load.ReleasedNS, []int64{30, 40}) ||
			!slices.Equal(load.Operations, []int64{0, 7044}) ||
			!slices.Equal(load.Commits, []int64{0, 0}) {
			t.Fatalf("slots by arrival order = acquired %v released %v operations %v commits %v",
				load.AcquiredNS, load.ReleasedNS, load.Operations, load.Commits)
		}
		if !errors.Is(load.failure, broken) {
			t.Fatalf("failure = %v, want the slot 0 error", load.failure)
		}
	})
	t.Run("the first failed slot is preserved", func(t *testing.T) {
		load := fresh()
		first := errors.New("slot 0 writer refused")
		second := errors.New("slot 1 writer refused")
		done := make(chan closureSlotState, 2)
		done <- closureSlotState{index: 1, err: second}
		done <- closureSlotState{index: 0, err: first}
		closureStopLoad(t.Context(), load, done)
		if !errors.Is(load.failure, first) {
			t.Fatalf("failure = %v, want the slot 0 error", load.failure)
		}
	})
	t.Run("a silent zero names its own facts", func(t *testing.T) {
		load := fresh()
		done := make(chan closureSlotState, 2)
		done <- closureSlotState{index: 1, acquired: 20, released: 40, operations: 7044}
		done <- closureSlotState{index: 0, acquired: 10, released: 30}
		closureStopLoad(t.Context(), load, done)
		if load.failure == nil {
			t.Fatal("zero slot recorded no failure")
		}
		message := load.failure.Error()
		if !strings.Contains(message, "slot 0: acquired=1 released=20 ctx=<nil>: ") ||
			!strings.HasSuffix(message, "load_witness") {
			t.Fatalf("zero slot failure = %q, want the slot, its lease and the load_witness token", message)
		}
		if reason := closureReason(load.failure); reason != "load_witness" {
			t.Fatalf("zero slot reason = %q, want load_witness", reason)
		}
	})
}

func TestClosureLoadDiagnosticSilentUnlessFailed(t *testing.T) {
	clean := closureLoad{
		Slots: 2, AcquiredNS: []int64{10, 20}, ReleasedNS: []int64{30, 40},
		Operations: []int64{7044, 9001}, Commits: []int64{7044, 0},
	}
	var out bytes.Buffer
	if err := closureLoadDiagnostic(&out, 7, &clean); err != nil || out.Len() != 0 {
		t.Fatalf("clean load diagnostic = (%q, %v), want no output and no error", out.String(), err)
	}
	broken := errors.New("slot 1 writer refused")
	clean.failure = broken
	if err := closureLoadDiagnostic(&out, 7, &clean); !errors.Is(err, broken) {
		t.Fatalf("failed load diagnostic = %v, want the load failure", err)
	}
	line := out.String()
	if !strings.HasPrefix(line, "bencheffects: worker load id=7 ops=7044,9001 commits=7044,0 ") ||
		!strings.HasSuffix(line, "failure=slot 1 writer refused\n") {
		t.Fatalf("failed load diagnostic = %q, want the worker's facts and its failure", line)
	}
}

func TestClosureEncodeNamesWorkerLoad(t *testing.T) {
	set := testSet("aa", false)
	worker := &set.Executions[0].Workers[0]
	worker.Load.Operations[0] = 0
	_, err := encodeClosureRecordSet(set)
	if err == nil {
		t.Fatal("wire accepted a zero store-load witness")
	}
	message := err.Error()
	if !strings.Contains(message, fmt.Sprintf("worker %d %s", worker.ID, worker.Kind)) ||
		!strings.HasSuffix(message, "load_witness") {
		t.Fatalf("encode error = %q, want the worker and the load_witness token", err)
	}
	if reason := closureReason(err); reason != "load_witness" {
		t.Fatalf("encode reason = %q, want load_witness", reason)
	}
}

func TestClosureJobRequiresRunningObservation(t *testing.T) {
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "store.db"), store.Options{})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	now := time.Now().Unix()
	var id int64
	err = db.Write(t.Context(), func(tx *sql.Tx) error {
		var err error
		id, _, err = store.EnqueueJob(t.Context(), tx, store.JobIntent{
			Kind: "closure-test", Class: store.JobRequired, Lane: store.JobBackground,
			DedupeKey: "closure-test", ConcurrencyKey: "closure-test",
			MaxAttempts: 1, DueAt: now - 1,
		})
		return err
	})
	if err != nil {
		t.Fatalf("EnqueueJob: %v", err)
	}
	if _, ok, err := db.ClaimJob(t.Context(), store.JobBackground, "test", now); err != nil || !ok {
		t.Fatalf("ClaimJob = %v, %v", ok, err)
	}
	if ok, err := db.FinishJob(t.Context(), id, store.JobSucceeded, "", nil, now); err != nil || !ok {
		t.Fatalf("FinishJob = %v, %v", ok, err)
	}
	running, succeeded, err := closureAwaitJob(t.Context(), id, newClosureJobFrames(time.Now()), 0, func(ctx context.Context) (store.Job, error) {
		return db.ReadJob(ctx, id)
	})
	if reason := closureReason(err); reason != "job_running" || running != 0 || succeeded != 0 {
		t.Fatalf("succeeded without running = (%d,%d,%v), want the fixed refusal", running, succeeded, err)
	}
}

// closureImmediateRuntime starts the real jobs runtime with a prune handler that
// returns at once, publishing every transition through publish when it is set.
func closureImmediateRuntime(t *testing.T, db *store.DB, publish func(jobs.Event)) *jobs.Runtime {
	t.Helper()
	rt, err := jobs.New(db, jobs.Config{Log: func(string, ...any) {}, Publish: publish}, []jobs.Handler{{
		Kind: jobs.KindJobsPrune, Class: jobs.ClassOptional, Lane: jobs.LaneBackground,
		RunNow: true, MaxAttempts: 1, Deadline: time.Second,
		Run: func(context.Context, *jobs.Attempt) jobs.Outcome {
			return jobs.Outcome{Result: jobs.Succeeded, Reason: "closure_test"}
		},
	}})
	if err != nil {
		t.Fatalf("jobs.New: %v", err)
	}
	if err := rt.Start(t.Context()); err != nil {
		t.Fatalf("jobs.Start: %v", err)
	}
	t.Cleanup(func() {
		stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = rt.Stop(stop)
	})
	return rt
}

func TestClosureJobStartsOnPublishedFrame(t *testing.T) {
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "store.db"), store.Options{})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	admin, err := auth.CreateUser(t.Context(), db, auth.NewHasher(), "closure-admin", closureSeedPassword, auth.RoleAdmin)
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	epoch := time.Now()
	frames := newClosureJobFrames(epoch)
	serving := &server.Serving{Effects: &server.Effects{DB: db, Jobs: closureImmediateRuntime(t, db, frames.publish)}}
	job, _, _, err := closureJourney(t.Context(), serving, closureWorkerConfig{}, admin.ID, epoch, frames, 1)
	if err != nil {
		t.Fatalf("journey: %v", err)
	}
	start, ok := frames.start(job.JobID)
	if !ok {
		t.Fatalf("job %d published no running frame", job.JobID)
	}
	if start < job.AcceptEndNS {
		start = job.AcceptEndNS
	}
	finish, ok := frames.finish(job.JobID)
	if !ok {
		t.Fatalf("job %d published no finish frame", job.JobID)
	}
	if finish < start {
		finish = start
	}
	if job.RunningNS != start || job.SucceededNS != finish {
		t.Fatalf("job sample = (%d,%d), published frames = (%d,%d)", job.RunningNS, job.SucceededNS, start, finish)
	}
	if job.StartNS != job.RunningNS-job.AcceptStartNS ||
		job.PostAcceptNS != job.RunningNS-job.AcceptEndNS ||
		job.WriterWaitNS != job.AcceptEndNS-job.AcceptStartNS ||
		job.StartNS < 0 || job.PostAcceptNS < 0 {
		t.Fatalf("job arithmetic = %+v", job)
	}
}

func TestClosureJobWithoutPublishStaysUnstarted(t *testing.T) {
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "store.db"), store.Options{})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	admin, err := auth.CreateUser(t.Context(), db, auth.NewHasher(), "closure-admin", closureSeedPassword, auth.RoleAdmin)
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	epoch := time.Now()
	frames := newClosureJobFrames(epoch)
	serving := &server.Serving{Effects: &server.Effects{DB: db, Jobs: closureImmediateRuntime(t, db, nil)}}
	if _, _, _, err := closureJourney(t.Context(), serving, closureWorkerConfig{}, admin.ID, epoch, frames, 1); closureReason(err) != "job_running" {
		t.Fatalf("journey without a published frame = %v, want job_running", err)
	}
}

// TestClosureJobStartClamp pins the pre-Accept rule: a claim can publish before
// Accept returns, so the start clamps to the accept end and a finish that
// precedes the start clamps to the same value.
func TestClosureJobStartClamp(t *testing.T) {
	const id int64 = 7
	read := func(context.Context) (store.Job, error) { return store.Job{State: store.JobSucceeded}, nil }
	for _, tc := range []struct {
		name                                                 string
		start, finish, acceptEnd, wantRunning, wantSucceeded int64
	}{
		{"normal", 100, 150, 50, 100, 150},
		{"past accept", 80, 90, 50, 80, 90},
		{"pre-accept start crosses accept end", 10, 80, 50, 50, 80},
		{"pre-accept finish precedes start", 10, 5, 50, 50, 50},
	} {
		t.Run(tc.name, func(t *testing.T) {
			frames := newClosureJobFrames(time.Now())
			frames.starts[id] = tc.start
			frames.finishes[id] = tc.finish
			running, succeeded, err := closureAwaitJob(t.Context(), id, frames, tc.acceptEnd, read)
			if err != nil {
				t.Fatalf("await: %v", err)
			}
			if running != tc.wantRunning || succeeded != tc.wantSucceeded {
				t.Fatalf("sample = (%d,%d), want (%d,%d)", running, succeeded, tc.wantRunning, tc.wantSucceeded)
			}
		})
	}
}

// TestClosureStartServingPublishesRunningFrame proves the caller's hook reaches
// the production composition: one accepted job publishes a running frame the
// same way the measured journey reads it.
func TestClosureStartServingPublishesRunningFrame(t *testing.T) {
	ctx := t.Context()
	port, err := freePort()
	if err != nil {
		t.Fatalf("freePort: %v", err)
	}
	epoch := time.Now()
	frames := newClosureJobFrames(epoch)
	serving, err := startServing(ctx, t.TempDir(), outbound.Config{}, port, frames.publish)
	if err != nil {
		t.Fatalf("startServing: %v", err)
	}
	t.Cleanup(func() {
		if err := stopServing(serving); err != nil {
			t.Errorf("stopServing: %v", err)
		}
	})
	if serving.State != server.Ready {
		t.Fatalf("State = %q, want ready", serving.State)
	}
	admin, err := auth.CreateUser(ctx, serving.Effects.DB, auth.NewHasher(), "closure-admin", closureSeedPassword, auth.RoleAdmin)
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	job, err := serving.Effects.Jobs.Accept(ctx, jobs.Caller{UserID: admin.ID}, jobs.KindJobsPrune)
	if err != nil {
		t.Fatalf("Accept: %v", err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		if at, ok := frames.start(job.ID); ok {
			if at <= 0 {
				t.Fatalf("job %d's running frame = %d", job.ID, at)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %d published no running frame", job.ID)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestClosureWorkerReportCanonicalArrays(t *testing.T) {
	report := closureWorkerReport{
		Worker: closureWorker{
			Kind:    "cold",
			Queries: []closureQuery{{Cache: "cold"}},
			Load:    closureLoad{IntervalOperations: [][]int64{nil}},
		},
	}
	uncanonical, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("marshal uncanonicalized report: %v", err)
	}
	var decoded closureWorkerReport
	if err := closureDecodeJSON(uncanonical, &decoded, reflect.TypeFor[closureWorkerReport](), 4<<20, "worker_report"); closureReason(err) != "worker_report_malformed" {
		t.Fatalf("uncanonicalized report = %v, want the strict null refusal", err)
	}
	canonicalizeWorkerReport(&report)
	canonical, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("marshal canonical report: %v", err)
	}
	if bytes.Contains(canonical, []byte("null")) {
		t.Fatalf("canonical report encodes null: %s", canonical)
	}
	if err := closureDecodeJSON(canonical, &decoded, reflect.TypeFor[closureWorkerReport](), 4<<20, "worker_report"); err != nil {
		t.Fatalf("decode canonical report: %v", err)
	}
	if decoded.Jobs == nil || decoded.Worker.Queries[0].Samples == nil ||
		decoded.Worker.Load.IntervalOperations[0] == nil || decoded.Worker.Store.Probes == nil {
		t.Fatalf("decoded report kept a nil array: %+v", decoded)
	}
}

// TestClosureExecutionRefusesPreExistingWork proves the exclusive-create
// boundary: another attempt's work directory is refused, never reset, and the
// refusal precedes the fixture copy.
func TestClosureExecutionRefusesPreExistingWork(t *testing.T) {
	base := t.TempDir()
	run := "bench-20261031T120000Z"
	out := filepath.Join(base, "public", run, "samples", "samples.jsonl")
	dir := filepath.Join(base, "public", run, "work", "pair-01-slot-1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(dir, "prior-attempt.bin")
	if err := os.WriteFile(sentinel, []byte("another attempt's bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := closureAcquisition{out: out, mode: "aa", run: run}
	_, err := closureExecutionOnce(t.Context(), a, closureArm{ID: "a1"}, nil, 1, 1, "", time.Now())
	if err == nil || err.Error() != "work_exists" {
		t.Fatalf("pre-existing work = %v, want work_exists", err)
	}
	got, err := os.ReadFile(sentinel)
	if err != nil || string(got) != "another attempt's bytes" {
		t.Fatalf("refused work reset the prior attempt: %q/%v", got, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "boxset.db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused work copied a fixture: %v", err)
	}
}

// closureRefusalWorld holds a work root whose fixture copy and arm binary
// verify, with stub workers that report their own id/kind and no queries, so
// an execution reaches the resource readers and the late windows without a
// real fixture or composition.
func closureRefusalWorld(t *testing.T) (closureAcquisition, closureArm, map[string]string) {
	t.Helper()
	base := t.TempDir()
	workRoot := filepath.Join(base, "work")
	fixtureDir := filepath.Join(workRoot, "fixture")
	if err := os.MkdirAll(fixtureDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fixtureDir, closureSnapshotDB), []byte("closure fixture bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	planPath := filepath.Join(base, "inputs.json")
	if err := os.WriteFile(planPath, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// One canonical empty report seeds every worker: the stub formats the
	// requested id/kind into it, so the fixed 131-worker execution needs no
	// per-id report files and no cat child.
	report := closureWorkerReport{Worker: closureWorker{Kind: "cold"}}
	canonicalizeWorkerReport(&report)
	data, err := json.Marshal(&report)
	if err != nil {
		t.Fatal(err)
	}
	format := strings.Replace(string(data), `"id":0`, `"id":%s`, 1)
	format = strings.Replace(format, `"kind":"cold"`, `"kind":"%s"`, 1)
	binary := filepath.Join(base, "arm.sh")
	script := "#!/bin/sh\n" +
		"id=; kind=\n" +
		"while [ $# -gt 0 ]; do\n" +
		"  case \"$1\" in\n" +
		"    -worker-id) id=$2; shift 2 ;;\n" +
		"    -worker-kind) kind=$2; shift 2 ;;\n" +
		"    *) shift ;;\n" +
		"  esac\n" +
		"done\n" +
		"printf '" + format + "\\n' \"$id\" \"$kind\"\n"
	if err := os.WriteFile(binary, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	a := closureAcquisition{inputsPath: planPath, mode: "aa", workRoot: workRoot, oracle: &closureOracle{}}
	return a, closureArm{ID: "a1", BinarySHA256: sha256Hex([]byte(script))}, map[string]string{"a1": binary}
}

// TestClosureExecutionRefusalReasonParameters proves the acquisition refusals
// carry the wire execution position and the inner cause: each forced failure
// keeps its token prefix for the grep controls, names 2*(pair-1)+slot, and
// wraps the reader's own error. The nil seams keep the real readers, so a
// healthy execution still records positive process and container windows.
func TestClosureExecutionRefusalReasonParameters(t *testing.T) {
	t.Run("fixture_copy", func(t *testing.T) {
		a, arm, binaries := closureRefusalWorld(t)
		if err := os.Remove(filepath.Join(a.workRoot, "fixture", closureSnapshotDB)); err != nil {
			t.Fatal(err)
		}
		_, err := closureExecutionOnce(t.Context(), a, arm, binaries, 1, 1, "", time.Now())
		if err == nil || !strings.HasPrefix(err.Error(), "fixture_copy: execution 1: ") {
			t.Fatalf("fixture_copy refusal = %v, want the token and execution 1 prefix", err)
		}
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("fixture_copy refusal = %v, want the inner not-exist cause", err)
		}
	})
	t.Run("parent_resources before the workers", func(t *testing.T) {
		a, arm, binaries := closureRefusalWorld(t)
		inner := errors.New("proc_io")
		a.testReadProcess = func(int64) (closureProcess, error) { return closureProcess{}, inner }
		_, err := closureExecutionOnce(t.Context(), a, arm, binaries, 1, 2, "", time.Now())
		if err == nil || err.Error() != "parent_resources: execution 2: proc_io" {
			t.Fatalf("parent_resources refusal = %v, want execution 2 naming proc_io", err)
		}
		if !errors.Is(err, inner) {
			t.Fatalf("parent_resources lost the inner cause: %v", err)
		}
	})
	t.Run("container_resources before the workers", func(t *testing.T) {
		a, arm, binaries := closureRefusalWorld(t)
		inner := errors.New("memory_current")
		// testReadProcess stays nil: the real process reader runs first and
		// succeeds, so the refusal below is the container's, not the process's.
		a.testReadContainer = func() (closureContainer, error) { return closureContainer{}, inner }
		_, err := closureExecutionOnce(t.Context(), a, arm, binaries, 4, 2, "", time.Now())
		if err == nil || err.Error() != "container_resources: execution 8: memory_current" {
			t.Fatalf("container_resources refusal = %v, want execution 8 naming memory_current", err)
		}
		if !errors.Is(err, inner) {
			t.Fatalf("container_resources lost the inner cause: %v", err)
		}
	})
	t.Run("parent_resources after the workers", func(t *testing.T) {
		a, arm, binaries := closureRefusalWorld(t)
		inner := errors.New("proc_io_shape")
		calls := 0
		a.testReadProcess = func(int64) (closureProcess, error) {
			calls++
			if calls == 1 {
				return closureProcess{RSSEndBytes: 1}, nil
			}
			return closureProcess{}, inner
		}
		a.testReadContainer = func() (closureContainer, error) { return closureContainer{CurrentEndBytes: 1}, nil }
		_, err := closureExecutionOnce(t.Context(), a, arm, binaries, 2, 1, "", time.Now())
		if err == nil || err.Error() != "parent_resources: execution 3: proc_io_shape" {
			t.Fatalf("late parent_resources refusal = %v, want execution 3 naming proc_io_shape", err)
		}
		if !errors.Is(err, inner) {
			t.Fatalf("late parent_resources lost the inner cause: %v", err)
		}
		if calls != 2 {
			t.Fatalf("process reader called %d times, want the early and late windows", calls)
		}
	})
	t.Run("container_resources after the workers", func(t *testing.T) {
		a, arm, binaries := closureRefusalWorld(t)
		inner := errors.New("memory_events")
		a.testReadProcess = func(int64) (closureProcess, error) { return closureProcess{RSSEndBytes: 1}, nil }
		calls := 0
		a.testReadContainer = func() (closureContainer, error) {
			calls++
			if calls == 1 {
				return closureContainer{CurrentEndBytes: 1}, nil
			}
			return closureContainer{}, inner
		}
		_, err := closureExecutionOnce(t.Context(), a, arm, binaries, 3, 2, "", time.Now())
		if err == nil || err.Error() != "container_resources: execution 6: memory_events" {
			t.Fatalf("late container_resources refusal = %v, want execution 6 naming memory_events", err)
		}
		if !errors.Is(err, inner) {
			t.Fatalf("late container_resources lost the inner cause: %v", err)
		}
		if calls != 2 {
			t.Fatalf("container reader called %d times, want the early and late windows", calls)
		}
	})
	t.Run("worker_exit cause through the cold wrap", func(t *testing.T) {
		a, arm, binaries := closureRefusalWorld(t)
		script := "#!/bin/sh\nexit 3\n"
		binary := filepath.Join(t.TempDir(), "exit-arm.sh")
		if err := os.WriteFile(binary, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		arm.BinarySHA256 = sha256Hex([]byte(script))
		binaries["a1"] = binary
		_, err := closureExecutionOnce(t.Context(), a, arm, binaries, 1, 1, "", time.Now())
		if err == nil || err.Error() != "cold=1 worker_exit: exit status 3" {
			t.Fatalf("cold worker_exit refusal = %v, want cold=1 worker_exit: exit status 3", err)
		}
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != 3 {
			t.Fatalf("cold wrap lost the exit status: %v", err)
		}
	})
	t.Run("nil seams read the real windows", func(t *testing.T) {
		a, arm, binaries := closureRefusalWorld(t)
		exec, err := closureExecutionOnce(t.Context(), a, arm, binaries, 1, 1, "", time.Now())
		if err != nil {
			t.Fatalf("nil-seam execution: %v", err)
		}
		if exec.Position != 1 || exec.Pair != 1 || exec.Slot != 1 {
			t.Fatalf("execution position = %d pair %d slot %d, want 1/1/1", exec.Position, exec.Pair, exec.Slot)
		}
		if exec.Parent.RSSEndBytes <= 0 || exec.Container.CurrentEndBytes <= 0 {
			t.Fatalf("nil seams skipped the real readers: parent=%+v container=%+v", exec.Parent, exec.Container)
		}
	})
}

// TestClosureIdentityDecoderRefusals proves the live file-based identity
// transport refuses before seed, DB open and execution: an absent, malformed,
// duplicate-key or bad-shape identity file each names its exact token, and a
// literal bound to another run/attempt refuses placement_context. The healthy
// identity binds the same held work root through the same seam.
func TestClosureIdentityDecoderRefusals(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	prepared := filepath.Join(base, "prepared")
	public := filepath.Join(base, "public")
	for _, dir := range []string{work, prepared} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	p, literal := closurePlacementFixture(t, work)
	closurePlacementStatfs = closureFakeExt4(p.Fsid0, p.Fsid1)
	t.Cleanup(func() { closurePlacementStatfs = syscall.Fstatfs })
	source, files := testSourceSHA(t)
	inputs := testClosureInputs(t, p.Run, source, files)
	data, err := json.Marshal(&inputs)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prepared, "inputs.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BOXSET_CLOSURE_PLACEMENT", string(literal))
	t.Setenv("BOXSET_DATA_DIR", work)
	healthy := closureWriteIdentity(t, base, p.Run, p.Attempt)
	id := closureIdentity{Run: p.Run, Attempt: p.Attempt, Image: "sha256:" + closureTestDigest,
		Inputs: closureTestDigest, Protocol: closureTestDigest, Fixture: closureTestDigest, Build: closureTestDigest}
	writeVariant := func(name string, mutate func(*closureIdentity)) string {
		v := id
		mutate(&v)
		raw, err := json.Marshal(&v)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(base, name)
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	badRun := writeVariant("bad-run.json", func(v *closureIdentity) { v.Run = "not-a-run" })
	badAttempt := writeVariant("bad-attempt.json", func(v *closureIdentity) { v.Attempt = "zz" })
	otherAttempt := writeVariant("other-attempt.json", func(v *closureIdentity) { v.Attempt = strings.Repeat("c", 32) })
	healthyBytes, err := os.ReadFile(healthy)
	if err != nil {
		t.Fatal(err)
	}
	malformed := filepath.Join(base, "malformed.json")
	if err := os.WriteFile(malformed, []byte(`{"run":`), 0o600); err != nil {
		t.Fatal(err)
	}
	duplicate := filepath.Join(base, "duplicate.json")
	if err := os.WriteFile(duplicate, []byte(strings.Replace(string(healthyBytes), `"run":"`, `"run":"x","run":"`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	absent := filepath.Join(base, "absent.json")
	for _, tc := range []struct{ name, path, want string }{
		{"absent", absent, "identity_unavailable"},
		{"unreadable", base, "identity_unavailable"},
		{"malformed", malformed, "identity_malformed"},
		{"duplicate key", duplicate, "identity_malformed"},
		{"bad run shape", badRun, "identity_shape"},
		{"bad attempt shape", badAttempt, "identity_shape"},
	} {
		if _, err := readClosureIdentity(tc.path); err == nil || err.Error() != tc.want {
			t.Fatalf("%s identity: err = %v, want %s", tc.name, err, tc.want)
		}
	}
	got, err := readClosureIdentity(healthy)
	if err != nil || got.Run != p.Run || got.Attempt != p.Attempt {
		t.Fatalf("healthy identity = %+v, %v", got, err)
	}
	executions := 0
	a := closureAcquisition{
		inputsPath: filepath.Join(prepared, "inputs.json"), planSHA256: sha256Hex(data),
		mode: "aa", run: p.Run, purpose: "acquisition",
		out:          filepath.Join(public, p.Run, "samples", "samples.jsonl"),
		identityPath: healthy,
		testMountinfo: func() ([]byte, error) { return closureMountinfoFor(work, p, 200), nil },
		testExecution: func(*closureAcquisition, closureArm, int64, int64, int64, int64) (*closureExecution, error) {
			executions++
			return nil, errors.New("execution seam reached")
		},
	}
	for _, tc := range []struct {
		name   string
		mutate func(*closureAcquisition)
		want   string
	}{
		{"absent", func(b *closureAcquisition) { b.identityPath = absent }, "identity_unavailable"},
		{"malformed", func(b *closureAcquisition) { b.identityPath = malformed }, "identity_malformed"},
		{"duplicate key", func(b *closureAcquisition) { b.identityPath = duplicate }, "identity_malformed"},
		{"bad shape", func(b *closureAcquisition) { b.identityPath = badRun }, "identity_shape"},
		{"another attempt", func(b *closureAcquisition) { b.identityPath = otherAttempt }, "placement_context"},
		{"another run", func(b *closureAcquisition) {
			b.run = "bench-20261031T120001Z"
			b.out = filepath.Join(public, b.run, "samples", "samples.jsonl")
		}, "placement_context"},
	} {
		b := a
		tc.mutate(&b)
		var stdout, stderr bytes.Buffer
		if code := acquireClosure(t.Context(), b, &stdout, &stderr); code != exitFail ||
			stderr.String() != "bencheffects: closure "+tc.want+"\n" {
			t.Fatalf("%s: code=%d stderr=%q, want the exact %s refusal", tc.name, code, stderr.String(), tc.want)
		}
		if executions != 0 {
			t.Fatalf("%s reached %d executions", tc.name, executions)
		}
		if _, err := os.Stat(filepath.Join(work, "fixture")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s seeded a fixture: %v", tc.name, err)
		}
		if _, err := os.Stat(b.out); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s published samples: %v", tc.name, err)
		}
	}
	// The healthy identity binds the same held work root through the same seam:
	// the refusals above are the decoder's, not a broken fixture's.
	bound := a
	if err := closureAcquirePlacement(&bound, got); err != nil {
		t.Fatalf("healthy identity placement: %v", err)
	}
	if bound.placement == nil || bound.workFD < 0 {
		t.Fatal("healthy identity bound no work root")
	}
	_ = syscall.Close(bound.workFD)
}

// TestClosureHeaderAttemptEcho proves the acquisition header echoes the
// runner-injected identity attempt: the published wire carries that attempt
// with the run/image/inputs identities unchanged, and a missing or bad-shape
// identity refuses before any seed or DB open even without a placement
// literal.
func TestClosureHeaderAttemptEcho(t *testing.T) {
	base := t.TempDir()
	prepared := filepath.Join(base, "prepared")
	public := filepath.Join(base, "public")
	if err := os.Mkdir(prepared, 0o700); err != nil {
		t.Fatal(err)
	}
	run := "bench-20261031T120000Z"
	source, files := testSourceSHA(t)
	inputs := testClosureInputs(t, run, source, files)
	data, err := json.Marshal(&inputs)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prepared, "inputs.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BOXSET_CLOSURE_PLACEMENT", "")
	attempt := strings.Repeat("d", 32)
	healthy := closureWriteIdentity(t, base, run, attempt)
	out := filepath.Join(public, run, "samples", "samples.jsonl")
	fixtureDir := filepath.Join(public, run, "fixture")
	// The wire identities are population-independent: reuse the package's one
	// verified snapshot through the copied-fixture idiom, never a second seed.
	f := sharedClosureFixture(t)
	if err := os.MkdirAll(fixtureDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := copyClosureFile(filepath.Join(f.Dir, closureSnapshotDB), filepath.Join(fixtureDir, closureSnapshotDB)); err != nil {
		t.Fatal(err)
	}
	manifestData, err := os.ReadFile(filepath.Join(f.Dir, closureManifest))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fixtureDir, closureManifest), manifestData, 0o600); err != nil {
		t.Fatal(err)
	}
	template := testSet("aa", false)
	var firstCall time.Time
	a := closureAcquisition{
		inputsPath: filepath.Join(prepared, "inputs.json"), planSHA256: sha256Hex(data),
		mode: "aa", run: run, purpose: "rehearsal", rehearse: true, arm: "a1",
		out: out, identityPath: healthy,
		testNow: func() time.Time {
			if firstCall.IsZero() {
				firstCall = time.Now().Add(time.Second)
				return firstCall
			}
			return firstCall.Add(time.Second)
		},
		testExecution: func(_ *closureAcquisition, arm closureArm, pair, slot, start, end int64) (*closureExecution, error) {
			manifest, err := readClosureFixtureManifest(fixtureDir)
			if err != nil {
				return nil, err
			}
			exec := testExecution(template, pair, slot, arm.ID, end)
			exec.FixtureLogicalSHA256 = manifest.Digest
			exec.StartNS, exec.EndNS, exec.ElapsedNS = start, end, end-start
			for i := range exec.Workers {
				w := &exec.Workers[i]
				w.BinarySHA256, w.BuildSHA256 = arm.BinarySHA256, closureBuildDigest(arm.Build)
				w.LaunchNS, w.ExitNS, w.LocalElapsedNS = start, end, end-start
			}
			exec.Parent.LocalStartNS, exec.Parent.LocalEndNS = start, end
			return &exec, nil
		},
	}
	var stdout, stderr bytes.Buffer
	if code := acquireClosure(t.Context(), a, &stdout, &stderr); code != exitPass || stderr.Len() != 0 {
		t.Fatalf("rehearsal code=%d stderr=%q, want a clean publication", code, stderr.String())
	}
	if !strings.HasPrefix(stdout.String(), "CLOSURE-ACQUISITION-COMPLETE run="+run+" mode=aa purpose=rehearsal executions=1 ") {
		t.Fatalf("rehearsal stdout = %q", stdout.String())
	}
	wire, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("published wire: %v", err)
	}
	got, err := decodeClosureRecordSet(wire)
	if err != nil {
		t.Fatalf("decode published wire: %v", err)
	}
	if got.Header.Attempt != attempt {
		t.Fatalf("header attempt = %q, want the injected identity attempt %q", got.Header.Attempt, attempt)
	}
	if got.Header.Run != run || got.Header.Image != inputs.CaptureImage ||
		got.Header.Inputs != inputs.CaptureInputsSHA256 || got.Header.SourceInputs != sha256Hex(data) {
		t.Fatalf("header identities drifted: %+v", got.Header)
	}
	if len(got.Executions) != 1 {
		t.Fatalf("rehearsal executions = %d, want 1", len(got.Executions))
	}
	// Without a placement literal the identity is still mandatory: a missing
	// or bad-shape file refuses before any fixture directory, DB open or
	// execution, each under its own run root.
	writeVariant := func(name, runName, attempt string) string {
		v := closureIdentity{Run: runName, Attempt: attempt, Image: "sha256:" + closureTestDigest,
			Inputs: closureTestDigest, Protocol: closureTestDigest, Fixture: closureTestDigest, Build: closureTestDigest}
		raw, err := json.Marshal(&v)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(base, name)
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	badAttempt := writeVariant("echo-bad-attempt.json", run, "zz")
	upperAttempt := writeVariant("echo-upper-attempt.json", run, strings.Repeat("D", 32))
	badRun := writeVariant("echo-bad-run.json", "not-a-run", attempt)
	executions := 0
	for _, tc := range []struct{ name, run, identityPath, want string }{
		{"absent", "bench-20261031T120001Z", filepath.Join(base, "absent.json"), "identity_unavailable"},
		{"bad attempt shape", "bench-20261031T120002Z", badAttempt, "identity_shape"},
		{"uppercase attempt", "bench-20261031T120003Z", upperAttempt, "identity_shape"},
		{"bad run shape", "bench-20261031T120004Z", badRun, "identity_shape"},
	} {
		b := closureAcquisition{
			inputsPath: filepath.Join(prepared, "inputs.json"), planSHA256: sha256Hex(data),
			mode: "aa", run: tc.run, purpose: "acquisition",
			out:          filepath.Join(public, tc.run, "samples", "samples.jsonl"),
			identityPath: tc.identityPath,
			testExecution: func(*closureAcquisition, closureArm, int64, int64, int64, int64) (*closureExecution, error) {
				executions++
				return nil, errors.New("execution seam reached")
			},
		}
		stdout.Reset()
		stderr.Reset()
		if code := acquireClosure(t.Context(), b, &stdout, &stderr); code != exitFail ||
			stderr.String() != "bencheffects: closure "+tc.want+"\n" {
			t.Fatalf("%s: code=%d stderr=%q, want the exact %s refusal", tc.name, code, stderr.String(), tc.want)
		}
		if executions != 0 {
			t.Fatalf("%s reached %d executions", tc.name, executions)
		}
		if _, err := os.Stat(filepath.Join(public, tc.run, "fixture")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s seeded a fixture: %v", tc.name, err)
		}
		if _, err := os.Stat(b.out); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s published samples: %v", tc.name, err)
		}
	}
}

// TestClosureWorkerFDOwnership proves the prepared-plan and held-work
// descriptors belong to their os.File wrappers alone: every return path
// closes each number exactly once, the freed numbers are reusable at once,
// and a forced GC cannot close a sentinel that reused them through a stale
// finalizer. The report decode and identity checks stay unchanged.
func TestClosureWorkerFDOwnership(t *testing.T) {
	base := t.TempDir()
	planPath := filepath.Join(base, "inputs.json")
	if err := os.WriteFile(planPath, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	workDir := filepath.Join(base, "work")
	if err := os.Mkdir(workDir, 0o700); err != nil {
		t.Fatal(err)
	}
	heldFD, err := syscall.Open(workDir, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Close(heldFD) })

	stub := func(name, body string) string {
		path := filepath.Join(base, name)
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	reportStub := func(name string, workerID int64) string {
		report := closureWorkerReport{Worker: closureWorker{ID: workerID, Kind: "cold"}}
		canonicalizeWorkerReport(&report)
		data, err := json.Marshal(&report)
		if err != nil {
			t.Fatal(err)
		}
		reportPath := filepath.Join(base, name+".json")
		if err := os.WriteFile(reportPath, append(data, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
		return stub(name, "cat '"+reportPath+"'\n")
	}
	acquisition := func() closureAcquisition {
		return closureAcquisition{inputsPath: planPath, mode: "aa", placement: &closurePlacement{}, workFD: heldFD}
	}
	// nextFreeFD is the number the next open receives: the worker's plan
	// open takes it, the held-work dup takes the one after it.
	nextFreeFD := func(t *testing.T) int {
		f, err := os.OpenFile(planPath, os.O_RDONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		n := int(f.Fd())
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// assertFreed proves both worker numbers were closed exactly once at
	// return: two sentinels land on them and survive a forced finalizer GC.
	assertFreed := func(t *testing.T, want int) {
		t.Helper()
		first, err := os.OpenFile(planPath, os.O_RDONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		second, err := os.OpenFile(planPath, os.O_RDONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = first.Close(); _ = second.Close() })
		if int(first.Fd()) != want || int(second.Fd()) != want+1 {
			t.Fatalf("worker fds not closed at return: got %d/%d, want %d/%d",
				first.Fd(), second.Fd(), want, want+1)
		}
		// The probe shares the finalizer queue with the os.File owners under
		// test, so its completion proves that queue drained.
		for range 3 {
			done := make(chan struct{})
			// 16 bytes stays out of the tiny allocator's shared block, so the
			// probe becomes garbage on its own.
			probe := new([16]byte)
			runtime.SetFinalizer(probe, func(*[16]byte) { close(done) })
			runtime.GC()
			<-done
		}
		buf := make([]byte, 2)
		if _, err := first.Read(buf); err != nil || string(buf) != "{}" {
			t.Fatalf("sentinel on reused plan fd broken after GC: %q/%v", buf, err)
		}
		if _, err := second.Read(buf); err != nil || string(buf) != "{}" {
			t.Fatalf("sentinel on reused work fd broken after GC: %q/%v", buf, err)
		}
	}

	t.Run("healthy", func(t *testing.T) {
		binary := reportStub("healthy", 7)
		want := nextFreeFD(t)
		worker, jobs, err := closureRunWorker(t.Context(), acquisition(), closureArm{ID: "a1"}, binary, workDir, 7, false, false, time.Now())
		if err != nil {
			t.Fatalf("healthy worker: %v", err)
		}
		if worker.ID != 7 || worker.Kind != "cold" || len(jobs) != 0 {
			t.Fatalf("worker report decode changed: id=%d kind=%s jobs=%d", worker.ID, worker.Kind, len(jobs))
		}
		if worker.ExitNS <= 0 || worker.ExitNS < worker.LaunchNS || worker.LocalElapsedNS != worker.ExitNS-worker.LaunchNS {
			t.Fatalf("worker timing changed: launch=%d exit=%d elapsed=%d", worker.LaunchNS, worker.ExitNS, worker.LocalElapsedNS)
		}
		assertFreed(t, want)
	})

	t.Run("worker_plan", func(t *testing.T) {
		a := acquisition()
		a.inputsPath = filepath.Join(base, "absent.json")
		binary := reportStub("plan-refusal", 7)
		want := nextFreeFD(t)
		_, _, err := closureRunWorker(t.Context(), a, closureArm{ID: "a1"}, binary, workDir, 7, false, false, time.Now())
		if err == nil || err.Error() != "worker_plan" {
			t.Fatalf("absent plan = %v, want worker_plan", err)
		}
		assertFreed(t, want)
	})

	t.Run("worker_root", func(t *testing.T) {
		a := acquisition()
		a.workFD = -1
		binary := reportStub("root-refusal", 7)
		want := nextFreeFD(t)
		_, _, err := closureRunWorker(t.Context(), a, closureArm{ID: "a1"}, binary, workDir, 7, false, false, time.Now())
		if err == nil || err.Error() != "worker_root" {
			t.Fatalf("bad held root = %v, want worker_root", err)
		}
		assertFreed(t, want)
	})

	t.Run("worker_exit", func(t *testing.T) {
		binary := stub("exit-refusal", "exit 1\n")
		want := nextFreeFD(t)
		_, _, err := closureRunWorker(t.Context(), acquisition(), closureArm{ID: "a1"}, binary, workDir, 7, false, false, time.Now())
		if err == nil || err.Error() != "worker_exit: exit status 1" {
			t.Fatalf("failed worker = %v, want worker_exit: exit status 1", err)
		}
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
			t.Fatalf("failed worker lost the exit status: %v", err)
		}
		assertFreed(t, want)
	})

	t.Run("worker_exit signal", func(t *testing.T) {
		binary := stub("kill-refusal", "kill -9 $$\n")
		want := nextFreeFD(t)
		_, _, err := closureRunWorker(t.Context(), acquisition(), closureArm{ID: "a1"}, binary, workDir, 7, false, false, time.Now())
		if err == nil || err.Error() != "worker_exit: signal: killed" {
			t.Fatalf("self-killed worker = %v, want worker_exit: signal: killed", err)
		}
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != -1 {
			t.Fatalf("self-killed worker lost the signal: %v", err)
		}
		assertFreed(t, want)
	})

	t.Run("worker_exit context cancel", func(t *testing.T) {
		witness := filepath.Join(base, "cancel-witness")
		binary := stub("cancel-refusal", ": > '"+witness+"'\nexec sleep 30\n")
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		want := nextFreeFD(t)
		errCh := make(chan error, 1)
		go func() {
			_, _, err := closureRunWorker(ctx, acquisition(), closureArm{ID: "a1"}, binary, workDir, 7, false, false, time.Now())
			errCh <- err
		}()
		// Cancel only after the stub proves it started: a cancel before
		// Start yields context.Canceled, not the kill's ExitError.
		deadline := time.Now().Add(10 * time.Second)
		for {
			if _, err := os.Stat(witness); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("cancel stub never started")
			}
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
		err := <-errCh
		if err == nil || err.Error() != "worker_exit: signal: killed" {
			t.Fatalf("cancelled worker = %v, want worker_exit: signal: killed", err)
		}
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != -1 {
			t.Fatalf("cancelled worker lost the kill signal: %v", err)
		}
		assertFreed(t, want)
	})

	t.Run("worker_identity", func(t *testing.T) {
		binary := reportStub("identity-refusal", 999)
		want := nextFreeFD(t)
		_, _, err := closureRunWorker(t.Context(), acquisition(), closureArm{ID: "a1"}, binary, workDir, 7, false, false, time.Now())
		if closureReason(err) != "worker_identity" {
			t.Fatalf("mismatched identity = %v, want worker_identity", err)
		}
		assertFreed(t, want)
	})
}
