// Command opsbench measures sustained completed production-shaped work
// under the frozen U38 protocol: the real jobs runtime over a real store,
// one recorded completion per finished run, foreground reads running
// throughout. It prints one outcome line; the full-scale closure run that
// qualifies the reference profile remains the root-owned measurement.
package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/jobs"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

const soakKind = "ops.soak"

const spoolRecordBytes = 64

// soakRecorder collects finished handler runs.
type soakRecorder struct {
	mu          sync.Mutex
	completions []Completion
}

func (r *soakRecorder) record(c Completion) {
	r.mu.Lock()
	r.completions = append(r.completions, c)
	r.mu.Unlock()
}

func (r *soakRecorder) snapshot() []Completion {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Completion, len(r.completions))
	copy(out, r.completions)
	return out
}

func (r *soakRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.completions)
}

// soakHandler is one unit of work with the REQ-011 phases timed apart:
// observe the store, match the observation, probe the spool file, transfer
// a record to it, commit one row, and read the row back as integration.
func soakHandler(db *store.DB, spoolPath string, rec *soakRecorder) jobs.Handler {
	run := func(ctx context.Context, attempt *jobs.Attempt) jobs.Outcome {
		phases := map[string]int64{}
		start := time.Now()
		mark := func(name string, from time.Time) { phases[name] = time.Since(from).Nanoseconds() }

		var observed int64
		step := time.Now()
		if err := db.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, "SELECT count(*) FROM job").Scan(&observed)
		}); err != nil {
			return jobs.Outcome{Result: jobs.Failed, Reason: "soak_phase_failed"}
		}
		mark("observation", step)

		step = time.Now()
		if observed < 0 {
			return jobs.Outcome{Result: jobs.Failed, Reason: "soak_phase_failed"}
		}
		mark("matching", step)

		step = time.Now()
		if _, err := os.Stat(spoolPath); err != nil {
			return jobs.Outcome{Result: jobs.Failed, Reason: "soak_phase_failed"}
		}
		mark("probe", step)

		step = time.Now()
		f, err := os.OpenFile(spoolPath, os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return jobs.Outcome{Result: jobs.Failed, Reason: "soak_phase_failed"}
		}
		record := make([]byte, spoolRecordBytes)
		for i := range record {
			record[i] = byte(i)
		}
		_, writeErr := f.Write(record)
		syncErr := f.Sync()
		closeErr := f.Close()
		if writeErr != nil || syncErr != nil || closeErr != nil {
			return jobs.Outcome{Result: jobs.Failed, Reason: "soak_phase_failed"}
		}
		mark("transfer", step)

		step = time.Now()
		var seq int64
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			res, err := tx.ExecContext(ctx, "INSERT INTO ops_soak(value) VALUES(1)")
			if err != nil {
				return err
			}
			seq, err = res.LastInsertId()
			return err
		}); err != nil || seq < 1 {
			return jobs.Outcome{Result: jobs.Failed, Reason: "soak_phase_failed"}
		}
		mark("fsync_commit", step)

		step = time.Now()
		var back int64
		if err := db.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, "SELECT value FROM ops_soak WHERE id=?", seq).Scan(&back)
		}); err != nil || back != 1 {
			return jobs.Outcome{Result: jobs.Failed, Reason: "soak_phase_failed"}
		}
		mark("integration", step)

		rec.record(Completion{
			StartedUnixNano:  start.UnixNano(),
			FinishedUnixNano: time.Now().UnixNano(),
			PhasesNS:         phases,
			DownstreamBytes:  spoolRecordBytes,
		})
		return jobs.Outcome{Result: jobs.Succeeded, Reason: "ops_soak_complete"}
	}
	return jobs.Handler{
		Kind: soakKind, Class: jobs.ClassRequired, Lane: jobs.LaneBackground,
		RunNow: true, MaxAttempts: 1, Deadline: 30 * time.Second, Run: run,
	}
}

func waitSucceeded(ctx context.Context, rt *jobs.Runtime, id int64) error {
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		page, err := rt.List(ctx, jobs.Query{Limit: 20})
		if err != nil {
			return err
		}
		for _, j := range page.Items {
			if j.ID == id {
				switch j.State {
				case "succeeded":
					return nil
				case "failed", "expired":
					return fmt.Errorf("soak job %d ended %s", id, j.State)
				}
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Millisecond):
		}
	}
	return errors.New("soak job timed out")
}

// runMeasurement drives the runtime until the wanted completions exist.
// In burst mode it admits them as fast as the runtime completes them and
// stops; otherwise it paces admissions across the observation windows.
// Foreground reads run throughout; their failures are returned, never
// hidden inside a completion count.
func runMeasurement(ctx context.Context, db *store.DB, dir string, proto Protocol, burst bool) ([]Completion, int64, error) {
	spoolPath := filepath.Join(dir, "spool.bin")
	if _, err := os.OpenFile(spoolPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err != nil {
		return nil, 0, err
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS ops_soak (id INTEGER PRIMARY KEY, value INTEGER NOT NULL)")
		return err
	}); err != nil {
		return nil, 0, err
	}
	if _, err := auth.CreateUser(ctx, db, auth.NewHasher(), "ops-soak", "ops-soak-caller-password", auth.RoleAdmin); err != nil {
		return nil, 0, err
	}
	rec := &soakRecorder{}
	rt, err := jobs.New(db, jobs.Config{
		Boot: "ops-soak", BackgroundSlots: 1,
		Log: func(string, ...any) {},
	}, []jobs.Handler{soakHandler(db, spoolPath, rec)})
	if err != nil {
		return nil, 0, err
	}
	if err := rt.Start(ctx); err != nil {
		return nil, 0, err
	}
	defer func() { _ = rt.Stop(ctx) }()

	stopForeground := make(chan struct{})
	var foregroundErrs atomic.Int64
	var foregroundWG sync.WaitGroup
	foregroundWG.Add(1)
	go func() {
		defer foregroundWG.Done()
		for {
			select {
			case <-stopForeground:
				return
			default:
			}
			var n int64
			if err := db.Read(ctx, func(tx *sql.Tx) error {
				return tx.QueryRowContext(ctx, "SELECT count(*) FROM job").Scan(&n)
			}); err != nil {
				foregroundErrs.Add(1)
			}
		}
	}()
	defer func() {
		close(stopForeground)
		foregroundWG.Wait()
	}()

	wanted := int(proto.Windows * proto.MinCompletionsPerWindow)
	interval := time.Duration(proto.ObservationIntervalMS) * time.Millisecond
	deadline := time.Now().Add((interval*time.Duration(proto.Windows) + 30*time.Second))
	for rec.count() < wanted {
		if time.Now().After(deadline) {
			return rec.snapshot(), foregroundErrs.Load(), errors.New("soak measurement timed out")
		}
		if !burst {
			if done := rec.snapshot(); len(done) > 0 {
				// Windows anchor at the first completion's start, as the
				// judge counts them; aim just inside the target window.
				windowIndex := len(done) / int(proto.MinCompletionsPerWindow)
				target := time.Unix(0, done[0].StartedUnixNano).
					Add(time.Duration(windowIndex)*interval + 2*time.Millisecond)
				if wait := time.Until(target); wait > 0 {
					time.Sleep(wait)
				}
			}
		}
		job, err := rt.Accept(ctx, jobs.Caller{UserID: 1}, soakKind)
		if err != nil {
			return rec.snapshot(), foregroundErrs.Load(), err
		}
		if err := waitSucceeded(ctx, rt, job.ID); err != nil {
			return rec.snapshot(), foregroundErrs.Load(), err
		}
	}
	return rec.snapshot(), foregroundErrs.Load(), nil
}

func openSoakStore(ctx context.Context, dir string) (*store.DB, error) {
	return store.Open(ctx, filepath.Join(dir, "soak.db"), store.Options{})
}

func main() {
	protocolPath := flag.String("protocol", "bench/ops/testdata/protocol.json", "frozen U38 protocol file")
	burstMode := flag.Bool("burst", false, "admit all work at once and expect the burst rejection")
	flag.Parse()

	proto, err := LoadProtocol(*protocolPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	dir, err := os.MkdirTemp("", "ops-soak-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	ctx := context.Background()
	db, err := openSoakStore(ctx, dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	defer func() { _ = db.Close() }()

	completions, foregroundErrs, err := runMeasurement(ctx, db, dir, proto, *burstMode)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	verdict := Judge(proto, completions)
	if foregroundErrs > 0 {
		fmt.Fprintf(os.Stderr, "foreground_errors=%d\n", foregroundErrs)
		os.Exit(1)
	}
	if *burstMode {
		if verdict == nil {
			fmt.Fprintln(os.Stderr, "burst_control_unexpectedly_sustained")
			os.Exit(1)
		}
		fmt.Printf("OPS-SOAK burst_rejected completions=%d reason=%v\n", len(completions), verdict)
		return
	}
	if verdict != nil {
		fmt.Fprintln(os.Stderr, verdict)
		os.Exit(1)
	}
	fmt.Printf("OPS-SOAK sustained completions=%d\n", len(completions))
}
