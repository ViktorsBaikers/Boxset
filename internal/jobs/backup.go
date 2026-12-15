package jobs

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// BackupScheduleName is the persisted backup schedule's name, and its kind:
// the schedule row is named after the backup.create work it fires, exactly as
// the built-in prune schedule is named after its kind. Saving the schedule
// upserts this one row; the sweep fires it under the existing occurrence CAS.
const BackupScheduleName = "backup.create"

// BackupScheduleParkedAt is the next-due instant of a disabled schedule: far
// enough out that no sweep reaches it, while the row keeps the saved rule and
// revision a later enable or conflict read needs.
const BackupScheduleParkedAt int64 = 253402300799 // 9999-12-31T23:59:59Z

// ErrBackupRuleInvalid: the interval/daily union was incomplete or mixed.
var ErrBackupRuleInvalid = errors.New("jobs: backup schedule rule invalid")

// BackupScheduleRule validates one complete interval/daily choice. An
// interval rule carries only its seconds (the runtime's 60..2160000 bounds);
// a daily rule carries only a wall clock and a loadable zone. The other arm's
// fields must be absent, never silently ignored.
func BackupScheduleRule(kind string, intervalSeconds *int64, localTime, zone *string) (Rule, error) {
	switch kind {
	case "interval":
		if intervalSeconds == nil || localTime != nil || zone != nil {
			return Rule{}, fmt.Errorf("%w: interval needs seconds alone", ErrBackupRuleInvalid)
		}
		secs := *intervalSeconds
		if secs < intervalMin || secs > 2160000 {
			return Rule{}, fmt.Errorf("%w: interval %d outside 60..2160000", ErrBackupRuleInvalid, secs)
		}
		return Rule{Kind: BackupScheduleName, Interval: time.Duration(secs) * time.Second}, nil
	case "daily":
		if intervalSeconds != nil || localTime == nil || zone == nil {
			return Rule{}, fmt.Errorf("%w: daily needs a wall clock and zone alone", ErrBackupRuleInvalid)
		}
		if _, _, ok := parseLocalTime(*localTime); !ok {
			return Rule{}, fmt.Errorf("%w: local time %q", ErrBackupRuleInvalid, *localTime)
		}
		if len(*zone) < 1 || len(*zone) > 64 || strings.TrimSpace(*zone) != *zone {
			return Rule{}, fmt.Errorf("%w: zone %q", ErrBackupRuleInvalid, *zone)
		}
		loc, err := time.LoadLocation(*zone)
		if err != nil {
			return Rule{}, fmt.Errorf("%w: zone %q: %v", ErrBackupRuleInvalid, *zone, err)
		}
		return Rule{Kind: BackupScheduleName, LocalTime: *localTime, Zone: loc}, nil
	}
	return Rule{}, fmt.Errorf("%w: rule %q", ErrBackupRuleInvalid, kind)
}

// BackupNextDue is the first occurrence after now for a schedule saved at
// now: an interval anchors at the save instant, a daily rule keeps its wall
// clock in its zone across DST.
func BackupNextDue(now time.Time, r Rule) (time.Time, bool) {
	return nextDue(now.UTC(), time.Time{}, r)
}
