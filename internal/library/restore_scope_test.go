package library

import (
	"errors"
	"testing"
	"time"
)

func restoreScopeReport(checkedAt time.Time) HorizonReport {
	return HorizonReport{
		CheckedAt: checkedAt,
		Checked: []ClassifiedHorizonItem{
			{ID: "req-1", Kind: HorizonKindRequest, Bucket: HorizonChecked},
		},
		Excluded: []ClassifiedHorizonItem{
			{ID: "req-2", Kind: HorizonKindRetired, Bucket: HorizonExcluded},
		},
		Unknown: []ClassifiedHorizonItem{
			{ID: "dl-1", Kind: HorizonKindDownload, Bucket: HorizonUnknown},
		},
	}
}

func TestCheckHistoricalAcquisitionScope(t *testing.T) {
	checkedAt := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	report := restoreScopeReport(checkedAt)
	now := checkedAt.Add(time.Minute)

	if err := CheckHistoricalAcquisitionScope(report, []string{"req-1"}, checkedAt, now); err != nil {
		t.Fatalf("exact checked choice = %v, want nil", err)
	}
	cases := map[string]struct {
		ids       []string
		checkedAt time.Time
		now       time.Time
		want      error
	}{
		"unknown_id_is_unchecked":    {[]string{"req-1", "dl-1"}, checkedAt, now, ErrRestoreScopeUnchecked},
		"excluded_id_is_unchecked":   {[]string{"req-2"}, checkedAt, now, ErrRestoreScopeUnchecked},
		"missing_checked_id_changed": {nil, checkedAt, now, ErrRestoreScopeChanged},
		"foreign_id_changed":         {[]string{"req-1", "ghost"}, checkedAt, now, ErrRestoreScopeChanged},
		"duplicate_id_invalid":       {[]string{"req-1", "req-1"}, checkedAt, now, ErrRestoreScopeInvalid},
		"stale_horizon":              {[]string{"req-1"}, checkedAt, checkedAt.Add(MaxRestoreScopeAge + time.Second), ErrRestoreScopeStale},
		"choice_from_other_horizon":  {[]string{"req-1"}, checkedAt.Add(time.Second), now, ErrRestoreScopeChanged},
		"future_choice_invalid":      {[]string{"req-1"}, checkedAt.Add(time.Hour), checkedAt, ErrRestoreScopeInvalid},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			err := CheckHistoricalAcquisitionScope(report, tc.ids, tc.checkedAt, tc.now)
			if !errors.Is(err, tc.want) {
				t.Fatalf("check = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestRestoreScopeRef(t *testing.T) {
	a := RestoreScopeRef(2, []string{"req-1", "req-0"}, []string{"req-2"}, []string{"dl-1"})
	b := RestoreScopeRef(2, []string{"req-0", "req-1"}, []string{"req-2"}, []string{"dl-1"})
	if a != b {
		t.Fatalf("order must not change the ref: %s vs %s", a, b)
	}
	if c := RestoreScopeRef(3, []string{"req-1", "req-0"}, []string{"req-2"}, []string{"dl-1"}); c == a {
		t.Fatalf("epoch change must change the ref: %s", a)
	}
	if c := RestoreScopeRef(2, []string{"req-1"}, []string{"req-2"}, []string{"dl-1"}); c == a {
		t.Fatalf("membership change must change the ref: %s", a)
	}
}
