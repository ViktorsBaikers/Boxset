//go:build !race

package parse

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/parse/corpus"
)

// TestSharedParserIsConcurrencySafe drives every shared entry point from eight
// goroutines at once. Its corpus entries carry a wall-clock match deadline, so it
// runs in the ordinary lane only: under the race detector the deadline measures
// scheduler load rather than shared-state safety. The cost is recorded here: this
// concurrent shared-entry-point scenario gets no race-detector run at all, and
// only the package's other tests carry the detector; the ordinary lane still
// executes every selected case.
func TestSharedParserIsConcurrencySafe(t *testing.T) {
	p := newTestParser(t, time.Now)
	byID := dispositionsByID(readDispositions(t))
	tc := corpus.TimeContext{Now: time.Now(), Location: time.Local}
	type subset struct {
		app  string
		kind Kind
		c    *corpus.Corpus
	}
	var subsets []subset
	for _, app := range []struct {
		name string
		kind Kind
	}{{"series", KindSeries}, {"movie", KindMovie}} {
		full, _ := readCorpusFile(t, app.name)
		picked := &corpus.Corpus{Header: full.Header}
		for i, cs := range full.Cases {
			if _, disposed := byID[cs.ID]; i%concurrentStride != 0 || cs.Scope != corpus.ScopeQuality || disposed {
				continue
			}
			if _, err := cs.Inputs(tc); err != nil {
				t.Fatalf("%s: %v", cs.ID, err)
			}
			picked.Cases = append(picked.Cases, cs)
		}
		if len(picked.Cases) == 0 {
			t.Fatalf("%s: the bounded subset is empty", app.name)
		}
		subsets = append(subsets, subset{app.name, app.kind, picked})
	}
	titles := titleSubset(t, byID)
	seriesTitles := seriesTitleSubset(t, byID)
	runNow, runLoc := seriesRunClock(t)
	seriesParser := newSeriesTestParser(t, runNow, runLoc)
	seriesClock := corpus.TimeContext{Now: runNow, Location: runLoc}

	var wg sync.WaitGroup
	errs := make(chan string, 64)
	for range 8 {
		for _, s := range subsets {
			wg.Add(1)
			go func() {
				defer wg.Done()
				r := runQualityCorpus(p, s.kind, s.app, s.c, nil)
				if len(r.problems) != 0 || r.failed != 0 || r.passed != len(s.c.Cases) {
					errs <- fmt.Sprintf("%s: passed %d of %d, failed %d: %v", s.app, r.passed, len(s.c.Cases), r.failed, r.problems)
				}
			}()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := runTitleCorpus(p, titles, nil)
			if len(r.problems) != 0 || r.failed != 0 || r.passed != len(titles.Cases) {
				errs <- fmt.Sprintf("movie titles: passed %d of %d, failed %d: %v", r.passed, len(titles.Cases), r.failed, r.problems)
			}
		}()
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := runSeriesCorpus(seriesParser, seriesTitles, nil, seriesClock)
			if len(r.problems) != 0 || r.failed != 0 || r.passed != len(seriesTitles.Cases) {
				errs <- fmt.Sprintf("series titles: passed %d of %d, failed %d: %v", r.passed, len(seriesTitles.Cases), r.failed, r.problems)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Errorf("concurrent parse diverged: %s", msg)
	}
}
