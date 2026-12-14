package main

import (
	"reflect"
	"testing"
	"time"
)

// TestConnectionsMeasuredBudget proves the labelled measurement rule:
// a real consumer call whose local part meets the inherited 100 ms
// gate passes with provider time reported separately (however large),
// while generic-job-only proof, unlabelled parts, no real provider
// call, and an over-budget local part each refuse with their reason.
func TestConnectionsMeasuredBudget(t *testing.T) {
	base := connectionsMeasurement{
		ProviderLabel: "webhook-delivery", LocalLabel: "local-health-read",
		WorkClass:     "foreground",
		ProviderNS:    int64(30 * time.Second), // provider time is reported, not budgeted locally
		LocalNS:       int64(40 * time.Millisecond),
		ProviderCalls: 1, LocalCalls: 2, BytesIn: 128, BytesOut: 64,
	}
	if met, reasons := connectionsBudgetVerdict(base); !met || len(reasons) != 0 {
		t.Fatalf("labelled measurement denied: met=%v reasons=%v", met, reasons)
	}

	cases := []struct {
		name   string
		mutate func(*connectionsMeasurement)
		want   []string
	}{
		{"generic job only is not consumer proof", func(m *connectionsMeasurement) { m.GenericJobOnly = true }, []string{"generic_job_not_consumer_proof"}},
		{"unlabelled provider", func(m *connectionsMeasurement) { m.ProviderLabel = "" }, []string{"unlabelled_measurement"}},
		{"parts share one label", func(m *connectionsMeasurement) { m.LocalLabel = m.ProviderLabel }, []string{"unlabelled_measurement"}},
		{"unknown work class", func(m *connectionsMeasurement) { m.WorkClass = "idle" }, []string{"unknown_work_class"}},
		{"no real provider call", func(m *connectionsMeasurement) { m.ProviderCalls = 0 }, []string{"no_real_provider_call"}},
		{"negative local time", func(m *connectionsMeasurement) { m.LocalNS = -1 }, []string{"negative_measurement"}},
		{"local part over inherited budget", func(m *connectionsMeasurement) { m.LocalNS = budgetNS + 1 }, []string{"local_over_budget"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := base
			c.mutate(&m)
			if met, reasons := connectionsBudgetVerdict(m); met || !reflect.DeepEqual(reasons, c.want) {
				t.Fatalf("verdict = (%v, %v), want (false, %v)", met, reasons, c.want)
			}
		})
	}

	// Background work carries the same unchanged local gate.
	m := base
	m.WorkClass = "background"
	m.LocalNS = budgetNS
	if met, _ := connectionsBudgetVerdict(m); !met {
		t.Fatal("background measurement at exactly budgetNS denied")
	}
}
