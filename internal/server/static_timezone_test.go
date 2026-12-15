package server

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/jobs"
)

// TestOpsStaticTimezone proves scheduler timezone math in-process only. It
// deliberately does not embed the zone database itself: whether the
// shipped binary carries it is proven by the image-runtime arm, not here.
// The literals come from the IANA rules (the same instants as the jobs
// occurrence oracle), never from Next itself.
func TestOpsStaticTimezone(t *testing.T) {
	if os.Getenv("BOXSET_INJECT_SKIP") == "1" {
		t.Run("injected-skip", func(t *testing.T) {
			t.Skip("injected skipped case")
		})
		fmt.Println("OPS-STATIC-TIMEZONE-SKIP-REFUSED")
		t.Fatal("injected skipped case refused")
	}

	cases := []struct {
		name string
		run  func(t *testing.T)
	}{
		{
			name: "tz-env-loads-berlin",
			run: func(t *testing.T) {
				t.Setenv("TZ", "Europe/Berlin")
				loc := installZone(nil)
				if loc.String() != "Europe/Berlin" {
					t.Fatalf("installZone = %q, want Europe/Berlin", loc.String())
				}
				// June in Berlin is CEST (UTC+2).
				_, offset := time.Date(2027, 6, 15, 12, 0, 0, 0, loc).Zone()
				if offset != 2*60*60 {
					t.Fatalf("Berlin June offset = %d, want %d", offset, 2*60*60)
				}
			},
		},
		{
			name: "tz-env-invalid-falls-back-utc",
			run: func(t *testing.T) {
				t.Setenv("TZ", "Not/AZone")
				if loc := installZone(nil); loc != time.UTC {
					t.Fatalf("invalid TZ resolved to %q, want UTC", loc.String())
				}
				t.Setenv("TZ", "")
				if loc := installZone(nil); loc != time.UTC {
					t.Fatalf("empty TZ resolved to %q, want UTC", loc.String())
				}
			},
		},
		{
			name: "new-york-spring-gap-daily",
			run: func(t *testing.T) {
				dailyNext(t, "America/New_York", "02:30",
					"2027-03-13T07:30:00Z",
					[]string{"2027-03-14T07:00:00Z", "2027-03-15T06:30:00Z"},
					[]string{"03:00", "02:30"})
			},
		},
		{
			name: "new-york-autumn-repeat-daily",
			run: func(t *testing.T) {
				loc := dailyNext(t, "America/New_York", "01:30",
					"2027-11-06T05:30:00Z",
					[]string{"2027-11-07T05:30:00Z", "2027-11-08T06:30:00Z"},
					[]string{"01:30", "01:30"})
				// The repeated wall clock runs at the earlier instant (EDT,
				// UTC-4); the next day is EST (UTC-5).
				_, first := time.Date(2027, 11, 7, 5, 30, 0, 0, time.UTC).In(loc).Zone()
				_, second := time.Date(2027, 11, 8, 6, 30, 0, 0, time.UTC).In(loc).Zone()
				if first != -4*60*60 || second != -5*60*60 {
					t.Fatalf("repeat offsets = %d, %d; want -14400, -18000", first, second)
				}
			},
		},
		{
			name: "berlin-spring-gap-daily",
			run: func(t *testing.T) {
				dailyNext(t, "Europe/Berlin", "02:30",
					"2027-03-27T01:30:00Z",
					[]string{"2027-03-28T01:00:00Z", "2027-03-29T00:30:00Z"},
					[]string{"03:00", "02:30"})
			},
		},
		{
			name: "cairo-midnight-gap-daily",
			run: func(t *testing.T) {
				dailyNext(t, "Africa/Cairo", "00:00",
					"2027-04-29T12:00:00Z",
					[]string{"2027-04-29T22:00:00Z", "2027-04-30T21:00:00Z"},
					[]string{"01:00", "00:00"})
			},
		},
	}
	if len(cases) != 6 {
		t.Fatalf("declared %d timezone cases, want 6", len(cases))
	}
	for _, c := range cases {
		t.Run(c.name, c.run)
	}
}

// dailyNext chains jobs.Next from after, checking each occurrence instant
// and its local wall reading against the literal oracle values.
func dailyNext(t *testing.T, zoneName, localTime, after string, occurrences, readings []string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(zoneName)
	if err != nil {
		t.Fatalf("load %s: %v", zoneName, err)
	}
	rule := jobs.Rule{Kind: jobs.KindJobsPrune, LocalTime: localTime, Zone: loc}
	at, err := time.Parse(time.RFC3339, after)
	if err != nil {
		t.Fatalf("parse after %q: %v", after, err)
	}
	for i, want := range occurrences {
		next := jobs.Next(at, rule)
		if got := next.UTC().Format(time.RFC3339); got != want {
			t.Fatalf("occurrence %d after %s = %s, want %s", i+1, after, got, want)
		}
		local := next.In(loc)
		if got := fmt.Sprintf("%02d:%02d", local.Hour(), local.Minute()); got != readings[i] {
			t.Fatalf("occurrence %d reads %s in %s, want %s", i+1, got, zoneName, readings[i])
		}
		if !next.After(at) {
			t.Fatalf("occurrence %d at %s does not advance past %s", i+1, want, at.Format(time.RFC3339))
		}
		at = next
	}
	return loc
}
