package main

// The anime convergence oracle for the loaded-local proof: an independent
// verdict over one complete verification pass's raw counters. The G15
// consumptive cohorts consume this oracle over real passes; offline, it
// discriminates settled duplicate work from change that must revalidate,
// and from a pass too incomplete to judge at all.

type animePass struct {
	Enumerated int64
	Statted    int64
	Probed     int64
	Added      int64
	Changed    int64
	Missing    int64
	Complete   bool
}

const (
	animeSettled    = "settled"
	animeRevalidate = "revalidate"
	animeIncomplete = "incomplete"
)

func animeConvergenceVerdict(p animePass) string {
	if !p.Complete || p.Enumerated == 0 || p.Statted != p.Enumerated {
		return animeIncomplete
	}
	if p.Probed == 0 && p.Added == 0 && p.Changed == 0 && p.Missing == 0 {
		return animeSettled
	}
	return animeRevalidate
}
