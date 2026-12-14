package main

import "testing"

// TestAnimeConvergence discriminates the oracle's three verdicts: settled
// duplicate passes (unchanged polls, refreshes and same-path renames probe
// nothing), revalidation for every real change shape (in-place edit,
// nested addition, missing inference), and incomplete passes that must
// never read as settled.
func TestAnimeConvergence(t *testing.T) {
	cases := []struct {
		name string
		pass animePass
		want string
	}{
		{"unchanged duplicate settles", animePass{Enumerated: 9, Statted: 9, Complete: true}, animeSettled},
		{"in-place edit revalidates", animePass{Enumerated: 9, Statted: 9, Probed: 1, Changed: 1, Complete: true}, animeRevalidate},
		{"nested addition revalidates", animePass{Enumerated: 10, Statted: 10, Probed: 1, Added: 1, Complete: true}, animeRevalidate},
		{"missing inference revalidates", animePass{Enumerated: 8, Statted: 8, Missing: 1, Complete: true}, animeRevalidate},
		{"probed work revalidates even with no delta", animePass{Enumerated: 9, Statted: 9, Probed: 2, Complete: true}, animeRevalidate},
		{"partial pass is incomplete", animePass{Enumerated: 9, Statted: 9}, animeIncomplete},
		{"empty pass is incomplete", animePass{Complete: true}, animeIncomplete},
		{"unfinished stat sweep is incomplete", animePass{Enumerated: 9, Statted: 4, Complete: true}, animeIncomplete},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := animeConvergenceVerdict(c.pass); got != c.want {
				t.Fatalf("verdict(%+v) = %q, want %q", c.pass, got, c.want)
			}
		})
	}
}
