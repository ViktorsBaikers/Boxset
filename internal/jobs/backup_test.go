package jobs

import (
	"context"
	"database/sql"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/store"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

func TestBackupScheduleRule(t *testing.T) {
	t.Run("interval union bounds", func(t *testing.T) {
		for _, secs := range []int64{59, 2160001} {
			if _, err := BackupScheduleRule("interval", new(int64(secs)), nil, nil); err == nil {
				t.Fatalf("interval %ds accepted, want refusal", secs)
			}
		}
		rule, err := BackupScheduleRule("interval", new(int64(3600)), nil, nil)
		if err != nil {
			t.Fatalf("interval 3600: %v", err)
		}
		if rule.Kind != BackupScheduleName || rule.Interval != time.Hour {
			t.Fatalf("rule = %+v, want backup interval 1h", rule)
		}
		if _, err := BackupScheduleRule("interval", new(int64(3600)), new("04:00"), nil); err == nil {
			t.Fatal("interval with a local time accepted, want refusal")
		}
		if _, err := BackupScheduleRule("interval", nil, nil, nil); err == nil {
			t.Fatal("interval without seconds accepted, want refusal")
		}
	})

	t.Run("daily union needs a loadable zone and wall clock", func(t *testing.T) {
		if _, err := BackupScheduleRule("daily", nil, new("24:00"), new("UTC")); err == nil {
			t.Fatal("daily 24:00 accepted, want refusal")
		}
		if _, err := BackupScheduleRule("daily", nil, new("04:00"), new("Mars/Olympus")); err == nil {
			t.Fatal("daily with an unloadable zone accepted, want refusal")
		}
		if _, err := BackupScheduleRule("daily", new(int64(3600)), new("04:00"), new("UTC")); err == nil {
			t.Fatal("daily with interval seconds accepted, want refusal")
		}
		rule, err := BackupScheduleRule("daily", nil, new("04:00"), new("Europe/London"))
		if err != nil {
			t.Fatalf("daily: %v", err)
		}
		if rule.Kind != BackupScheduleName || rule.LocalTime != "04:00" || rule.ZoneName() != "Europe/London" {
			t.Fatalf("rule = %+v, want backup daily 04:00 Europe/London", rule)
		}
	})

	t.Run("unknown rule is refused", func(t *testing.T) {
		if _, err := BackupScheduleRule("weekly", new(int64(3600)), nil, nil); err == nil {
			t.Fatal("weekly accepted, want refusal")
		}
	})

	t.Run("next due is the first occurrence after now across DST", func(t *testing.T) {
		// 2026-03-29 springs forward in Europe/London: 01:30 does not exist.
		zone, err := time.LoadLocation("Europe/London")
		if err != nil {
			t.Fatal(err)
		}
		rule := Rule{Kind: BackupScheduleName, LocalTime: "01:30", Zone: zone}
		now := time.Date(2026, 3, 28, 12, 0, 0, 0, time.UTC)
		next, ok := BackupNextDue(now, rule)
		if !ok {
			t.Fatal("no next due for the DST-gap daily rule")
		}
		if got := next.In(zone).Format("2006-01-02 15:04"); got != "2026-03-29 02:00" {
			t.Fatalf("next due reads %s in zone, want the first instant after the gap (02:00)", got)
		}
		if !next.After(now) {
			t.Fatal("next due is not after now")
		}
	})
}

// seedBackupSchedule writes the one backup schedule row through the store.
func seedBackupSchedule(t *testing.T, db *store.DB, nextDue int64) {
	t.Helper()
	err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := storedb.New(tx).InsertScheduleIfAbsent(t.Context(), storedb.InsertScheduleIfAbsentParams{
			Name:      BackupScheduleName,
			Kind:      BackupScheduleName,
			Rule:      "interval",
			IntervalS: sql.NullInt64{Int64: 3600, Valid: true},
			NextDueAt: nextDue,
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed backup schedule: %v", err)
	}
}

func backupRuntime(t *testing.T, db *store.DB, clock *fakeClock, boot string, runs *atomic.Int64) *Runtime {
	t.Helper()
	return newRuntime(t, db, clock, boot, handler(BackupScheduleName, func(context.Context, *Attempt) Outcome {
		if runs != nil {
			runs.Add(1)
		}
		return Outcome{Result: Succeeded, Reason: "ran"}
	}))
}

func TestBackupScheduleSweep(t *testing.T) {
	t.Run("one occurrence fires once and a restarted runtime does not refire it", func(t *testing.T) {
		db := openTestStore(t)
		clock := newFakeClock()
		now := clock.Now().Truncate(time.Second)
		seedBackupSchedule(t, db, now.Add(-time.Minute).Unix())

		rt := backupRuntime(t, db, clock, "boot-1", nil)
		if err := rt.fireSchedules(t.Context(), now); err != nil {
			t.Fatalf("fireSchedules: %v", err)
		}
		row := readSchedule(t, db, BackupScheduleName)
		if want := now.Add(-time.Minute).Add(time.Hour).Unix(); row.NextDueAt != want {
			t.Fatalf("next_due_at = %d, want %d (the anchored chain's next occurrence)", row.NextDueAt, want)
		}

		// A restarted process over the same store sweeps again at the same
		// instant: the advance already committed, so nothing refires.
		rt2 := backupRuntime(t, db, clock, "boot-2", nil)
		if err := rt2.fireSchedules(t.Context(), now); err != nil {
			t.Fatalf("restarted fireSchedules: %v", err)
		}
		if got := occurrenceRows(t, db, BackupScheduleName); got != 1 {
			t.Fatalf("%d occurrence rows after restart sweep, want still one", got)
		}
	})

	t.Run("outage misses coalesce into one run", func(t *testing.T) {
		db := openTestStore(t)
		clock := newFakeClock()
		now := clock.Now().Truncate(time.Second)
		seedBackupSchedule(t, db, now.Add(-10*time.Hour).Unix())

		rt := backupRuntime(t, db, clock, "boot", nil)
		if err := rt.fireSchedules(t.Context(), now); err != nil {
			t.Fatalf("fireSchedules: %v", err)
		}
		if got := occurrenceRows(t, db, BackupScheduleName); got != 1 {
			t.Fatalf("%d occurrence rows after ten missed intervals, want one coalesced", got)
		}
		row := readSchedule(t, db, BackupScheduleName)
		if row.NextDueAt <= now.Unix() {
			t.Fatalf("next_due_at = %d, want the first occurrence after the outage", row.NextDueAt)
		}
	})

	t.Run("a disabled parked schedule never fires", func(t *testing.T) {
		db := openTestStore(t)
		clock := newFakeClock()
		now := clock.Now().Truncate(time.Second)
		seedBackupSchedule(t, db, BackupScheduleParkedAt)

		rt := backupRuntime(t, db, clock, "boot", nil)
		if err := rt.fireSchedules(t.Context(), now); err != nil {
			t.Fatalf("fireSchedules: %v", err)
		}
		if got := occurrenceRows(t, db, BackupScheduleName); got != 0 {
			t.Fatalf("%d occurrence rows from a disabled schedule, want none", got)
		}
		if row := readSchedule(t, db, BackupScheduleName); row.NextDueAt != BackupScheduleParkedAt || row.Revision != 1 {
			t.Fatalf("disabled schedule = due %d revision %d, want untouched parked row", row.NextDueAt, row.Revision)
		}
	})
}
