package main

// Labelled consumer measurement for the connections degradation proof.
// Provider time is reported beside local time, never inside it: the
// inherited local budget is the same 100 ms job-start gate the effects
// series judges (budgetNS, protocol.go), unchanged. A measurement that
// is only a generic job success, or that does not label its provider
// and local parts separately, is not consumer proof at any speed.

type connectionsMeasurement struct {
	ProviderLabel string
	LocalLabel    string
	WorkClass     string // foreground | background
	ProviderNS    int64
	LocalNS       int64
	ProviderCalls int64
	LocalCalls    int64
	BytesIn       int64
	BytesOut      int64
	// GenericJobOnly marks a generic jobs/test success offered as
	// proof. It never counts as a consumer measurement.
	GenericJobOnly bool
}

// connectionsBudgetVerdict judges one labelled measurement. met is
// true only when the measurement is a real labelled consumer call
// (provider and local parts named separately, at least one real
// provider call) whose local part meets the inherited budgetNS gate.
// Provider time carries no local budget: it is reported, not hidden.
func connectionsBudgetVerdict(m connectionsMeasurement) (bool, []string) {
	var reasons []string
	if m.GenericJobOnly {
		reasons = append(reasons, "generic_job_not_consumer_proof")
	}
	if m.ProviderLabel == "" || m.LocalLabel == "" || m.ProviderLabel == m.LocalLabel {
		reasons = append(reasons, "unlabelled_measurement")
	}
	if m.WorkClass != "foreground" && m.WorkClass != "background" {
		reasons = append(reasons, "unknown_work_class")
	}
	if m.ProviderNS < 0 || m.LocalNS < 0 || m.ProviderCalls < 0 || m.LocalCalls < 0 || m.BytesIn < 0 || m.BytesOut < 0 {
		reasons = append(reasons, "negative_measurement")
	}
	if m.ProviderCalls == 0 {
		reasons = append(reasons, "no_real_provider_call")
	}
	if m.LocalNS > budgetNS {
		reasons = append(reasons, "local_over_budget")
	}
	return len(reasons) == 0, reasons
}
