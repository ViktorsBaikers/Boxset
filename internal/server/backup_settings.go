package server

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/jobs"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// GetBackupSchedule is the getBackupSchedule service: current private-read
// authority first, then the one persisted schedule row. No row is the honest
// unconfigured state at revision 0; a parked row is disabled with its rule
// preserved. The read writes nothing.
func (s *Server) GetBackupSchedule(ctx context.Context) (api.BackupScheduleSettings, error) {
	b, err := s.backupBackend()
	if err != nil {
		return api.BackupScheduleSettings{}, err
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return api.BackupScheduleSettings{}, api.ErrBackupForbidden
	}
	var out api.BackupScheduleSettings
	authErr := b.DB.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		p, err := actor.Recheck(ctx, q, auth.RightStatusRead, time.Now().UTC(), s)
		if err != nil {
			return err
		}
		if !privateReadEligible(actor, p) {
			return api.ErrBackupForbidden
		}
		row, err := q.GetScheduleByName(ctx, jobs.BackupScheduleName)
		if errors.Is(err, sql.ErrNoRows) {
			out = api.BackupScheduleSettings{State: "unconfigured", Rule: "unconfigured"}
			return nil
		}
		if err != nil {
			return err
		}
		out = backupScheduleOf(row)
		return nil
	})
	if authErr != nil {
		if errors.Is(authErr, auth.ErrForbidden) || errors.Is(authErr, api.ErrBackupForbidden) ||
			errors.Is(authErr, auth.ErrSessionInvalid) {
			return api.BackupScheduleSettings{}, api.ErrBackupForbidden
		}
		return api.BackupScheduleSettings{}, authErr
	}
	return out, nil
}

// SaveBackupSchedule is the saveBackupSchedule service: the complete
// interval/daily union validates first, then one Write rechecks the current
// system:recover authority after any competing writer committed, and CASes
// the one schedule row on the expected revision. Saving the same enabled
// rule keeps its stored instant; enabling, changing the rule or disabling
// recomputes or parks it in that same transaction. The runtime wake comes
// only after the commit.
func (s *Server) SaveBackupSchedule(ctx context.Context, save api.BackupScheduleSave) (api.BackupScheduleSettings, error) {
	b, err := s.backupBackend()
	if err != nil {
		return api.BackupScheduleSettings{}, err
	}
	rule, err := jobs.BackupScheduleRule(save.Rule, save.IntervalSeconds, save.LocalTime, save.Zone)
	if err != nil {
		if errors.Is(err, jobs.ErrBackupRuleInvalid) {
			return api.BackupScheduleSettings{}, api.ErrBackupScheduleInvalid
		}
		return api.BackupScheduleSettings{}, err
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return api.BackupScheduleSettings{}, api.ErrBackupForbidden
	}
	now := time.Now().UTC().Truncate(time.Second)
	var out api.BackupScheduleSettings
	authErr := b.DB.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		p, err := actor.Recheck(ctx, q, auth.RightSystemRecover, now, s)
		if err != nil {
			return err
		}
		if !p.Has(auth.RightAccountsManage) {
			return api.ErrBackupForbidden
		}
		row, err := q.GetScheduleByName(ctx, jobs.BackupScheduleName)
		exists := err == nil
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		currentRevision := int64(0)
		if exists {
			currentRevision = row.Revision
		}
		if save.ExpectedRevision != currentRevision {
			return api.ErrBackupScheduleConflict
		}
		nextDue := jobs.BackupScheduleParkedAt
		if save.Enabled {
			sameRule := exists && row.NextDueAt != jobs.BackupScheduleParkedAt && sameBackupRule(row, save)
			if sameRule {
				nextDue = row.NextDueAt
			} else {
				due, ok := jobs.BackupNextDue(now, rule)
				if !ok {
					return api.ErrBackupScheduleInvalid
				}
				nextDue = due.Unix()
			}
		}
		if !exists {
			inserted, err := q.InsertScheduleIfAbsent(ctx, backupScheduleInsert(save, nextDue))
			if err != nil {
				return err
			}
			if inserted != 1 {
				return api.ErrBackupScheduleConflict
			}
			out = backupScheduleOf(storedb.Schedule{
				Name: jobs.BackupScheduleName, Kind: jobs.BackupScheduleName, Rule: save.Rule,
				IntervalS: nullInterval(save), LocalTime: nullLocalTime(save), Zone: nullZone(save),
				NextDueAt: nextDue, Revision: 1,
			})
			return nil
		}
		updated, err := tx.ExecContext(ctx, `
UPDATE schedule
SET rule = ?, interval_s = ?, local_time = ?, zone = ?, next_due_at = ?, revision = revision + 1
WHERE name = ? AND revision = ?`,
			save.Rule, nullInterval(save), nullLocalTime(save), nullZone(save), nextDue,
			jobs.BackupScheduleName, save.ExpectedRevision)
		if err != nil {
			return err
		}
		if n, err := updated.RowsAffected(); err != nil || n != 1 {
			if err != nil {
				return err
			}
			return api.ErrBackupScheduleConflict
		}
		out = backupScheduleOf(storedb.Schedule{
			Name: jobs.BackupScheduleName, Kind: jobs.BackupScheduleName, Rule: save.Rule,
			IntervalS: nullInterval(save), LocalTime: nullLocalTime(save), Zone: nullZone(save),
			NextDueAt: nextDue, Revision: save.ExpectedRevision + 1,
		})
		return nil
	})
	if authErr != nil {
		switch {
		case errors.Is(authErr, api.ErrBackupScheduleConflict), errors.Is(authErr, api.ErrBackupScheduleInvalid):
			return api.BackupScheduleSettings{}, authErr
		case errors.Is(authErr, auth.ErrForbidden), errors.Is(authErr, api.ErrBackupForbidden),
			errors.Is(authErr, auth.ErrSessionInvalid):
			return api.BackupScheduleSettings{}, api.ErrBackupForbidden
		}
		return api.BackupScheduleSettings{}, authErr
	}
	if save.Enabled && b.Jobs != nil {
		b.Jobs.Wake()
	}
	return out, nil
}

// sameBackupRule reports whether the row already carries exactly this rule.
func sameBackupRule(row storedb.Schedule, save api.BackupScheduleSave) bool {
	if row.Rule != save.Rule {
		return false
	}
	switch save.Rule {
	case "interval":
		return save.IntervalSeconds != nil && row.IntervalS.Valid && row.IntervalS.Int64 == *save.IntervalSeconds
	case "daily":
		return save.LocalTime != nil && save.Zone != nil &&
			row.LocalTime.Valid && row.LocalTime.String == *save.LocalTime &&
			row.Zone.Valid && row.Zone.String == *save.Zone
	}
	return false
}

func nullInterval(save api.BackupScheduleSave) sql.NullInt64 {
	if save.Rule == "interval" && save.IntervalSeconds != nil {
		return sql.NullInt64{Int64: *save.IntervalSeconds, Valid: true}
	}
	return sql.NullInt64{}
}

func nullLocalTime(save api.BackupScheduleSave) sql.NullString {
	if save.Rule == "daily" && save.LocalTime != nil {
		return sql.NullString{String: *save.LocalTime, Valid: true}
	}
	return sql.NullString{}
}

func nullZone(save api.BackupScheduleSave) sql.NullString {
	if save.Rule == "daily" && save.Zone != nil {
		return sql.NullString{String: *save.Zone, Valid: true}
	}
	return sql.NullString{}
}

func backupScheduleInsert(save api.BackupScheduleSave, nextDue int64) storedb.InsertScheduleIfAbsentParams {
	return storedb.InsertScheduleIfAbsentParams{
		Name:      jobs.BackupScheduleName,
		Kind:      jobs.BackupScheduleName,
		Rule:      save.Rule,
		IntervalS: nullInterval(save),
		LocalTime: nullLocalTime(save),
		Zone:      nullZone(save),
		NextDueAt: nextDue,
	}
}

// backupScheduleOf projects one schedule row onto the wire. A parked
// next-due instant reads disabled with no next due; an enabled row carries
// its instant. The row's revision is the settings revision, so an
// occurrence the sweep advanced is a real conflict for a stale form.
func backupScheduleOf(row storedb.Schedule) api.BackupScheduleSettings {
	out := api.BackupScheduleSettings{
		Revision: row.Revision,
		Enabled:  row.NextDueAt != jobs.BackupScheduleParkedAt,
		State:    "disabled",
		Rule:     row.Rule,
	}
	if out.Enabled {
		out.State = "enabled"
		due := time.Unix(row.NextDueAt, 0).UTC()
		out.NextDueAt = &due
	}
	switch row.Rule {
	case "interval":
		if row.IntervalS.Valid {
			secs := row.IntervalS.Int64
			out.IntervalSeconds = &secs
		}
	case "daily":
		if row.LocalTime.Valid {
			local := row.LocalTime.String
			out.LocalTime = &local
		}
		if row.Zone.Valid {
			zone := row.Zone.String
			out.Zone = &zone
		}
	}
	return out
}
