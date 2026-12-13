package requests

import (
	"database/sql"
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/jobs"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

func TestClassifyWork(t *testing.T) {
	cases := []struct {
		kind   string
		params map[string]string
		marked bool
		reqID  int64
	}{
		{"indexer.rss", nil, false, 0},
		{"jobs.prune", map[string]string{"pruned": "3"}, false, 0},
		{"http.work", nil, false, 0},
		{"request.expand", map[string]string{"requestId": "7"}, true, 7},
		{"request.expand", nil, true, 0},
		{"request.expand", map[string]string{"requestId": "bogus"}, true, 0},
		{"queue.research", map[string]string{"requestId": "9"}, true, 9},
		{"requestx.expand", nil, false, 0},
	}
	for _, c := range cases {
		got := ClassifyWork(c.kind, c.params)
		if got.Marked != c.marked || got.RequestID != c.reqID {
			t.Fatalf("ClassifyWork(%q, %v) = %+v, want marked=%v req=%d", c.kind, c.params, got, c.marked, c.reqID)
		}
	}
}

// TestHouseholdWorkPrivacy proves the generic jobs read model applies the
// household predicate in SQL before filter, count, page and cursor: foreign
// private rows never shape a member's page, linked and admin readers see
// their allowed rows with private reason parameters stripped, and a private
// row whose provenance cannot be resolved to a link stays hidden from
// members (fail closed) while generic system work remains visible to all.
func TestHouseholdWorkPrivacy(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	created, err := f.svc.Create(ctx, f.alice, CreateInput{
		RequestID: "alice-work-1", Selection: selection(), ScopeText: "movie"})
	if err != nil {
		t.Fatal(err)
	}
	reqParam := strconv.FormatInt(created.ID, 10)

	seed := func(kind, key string, params map[string]string) int64 {
		var id int64
		err := f.db.Write(ctx, func(tx *sql.Tx) error {
			var err error
			id, _, err = store.EnqueueJob(ctx, tx, store.JobIntent{
				Kind: kind, Class: store.JobOptional, Lane: store.JobBackground,
				DedupeKey: key, ConcurrencyKey: key, MaxAttempts: 1,
				Params: params, DueAt: 4102444800,
			})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	markDone := func(id int64, reasonParams string) {
		err := f.db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx,
				`UPDATE job SET state='succeeded', reason_code='done_word', reason_params=? WHERE id=?`,
				reasonParams, id)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	genOld := seed("indexer.rss", "gen-old", map[string]string{"sourceId": "1"})
	genParamSecret := `{"note":"generic-ok"}`
	markDone(genOld, genParamSecret)
	privLinked := seed("request.expand", "priv-linked", map[string]string{
		"requestId": reqParam, "indexer": "SECRETINDEXER"})
	markDone(privLinked, `{"note":"SECRETPARAMS","path":"/secret/path"}`)
	genMid := seed("jobs.prune", "gen-mid", nil)
	privUnknown := seed("request.expand", "priv-unknown", nil)
	markDone(privUnknown, `{"note":"SECRETUNKNOWN"}`)
	genNew := seed("client.poll", "gen-new", nil)

	ids := func(p jobs.Page) []int64 {
		out := make([]int64, 0, len(p.Items))
		for _, j := range p.Items {
			out = append(out, j.ID)
		}
		return out
	}
	eq := func(got []int64, want ...int64) bool {
		if len(got) != len(want) {
			return false
		}
		for i := range want {
			if got[i] != want[i] {
				return false
			}
		}
		return true
	}
	noSecrets := func(what string, p jobs.Page) {
		b, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range []string{"SECRETINDEXER", "SECRETPARAMS", "SECRETUNKNOWN", "/secret/path"} {
			if strings.Contains(string(b), s) {
				t.Fatalf("%s page leaks %q: %s", what, s, b)
			}
		}
	}

	// Foreign member: private rows are excluded before the page is filled,
	// so a bound of 2 still returns the two newest generic rows and the
	// cursor continues over generic rows only.
	page1, err := f.svc.ListVisibleJobs(ctx, f.bob, jobs.Query{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if !eq(ids(page1), genNew, genMid) || !page1.More {
		t.Fatalf("bob page1 = %v more=%v, want [%d %d] more", ids(page1), page1.More, genNew, genMid)
	}
	noSecrets("bob", page1)
	page2, err := f.svc.ListVisibleJobs(ctx, f.bob, jobs.Query{Limit: 2, AfterID: genMid})
	if err != nil {
		t.Fatal(err)
	}
	if !eq(ids(page2), genOld) || page2.More {
		t.Fatalf("bob page2 = %v more=%v, want [%d] no-more", ids(page2), page2.More, genOld)
	}

	// Viewer: generic work only, never private rows or their shaping.
	vp, err := f.svc.ListVisibleJobs(ctx, f.viewer, jobs.Query{Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	if !eq(ids(vp), genNew, genMid, genOld) {
		t.Fatalf("viewer = %v, want generic only [%d %d %d]", ids(vp), genNew, genMid, genOld)
	}
	noSecrets("viewer", vp)

	// Linked requester: own private work appears at its true position,
	// redacted; the unresolvable private row stays hidden (fail closed).
	ap, err := f.svc.ListVisibleJobs(ctx, f.alice, jobs.Query{Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	if !eq(ids(ap), genNew, genMid, privLinked, genOld) {
		t.Fatalf("alice = %v, want [%d %d %d %d]", ids(ap), genNew, genMid, privLinked, genOld)
	}
	noSecrets("alice", ap)
	var own *jobs.Job
	for i := range ap.Items {
		if ap.Items[i].ID == privLinked {
			own = &ap.Items[i]
		}
		if ap.Items[i].ID == genOld && ap.Items[i].ReasonParams["note"] != "generic-ok" {
			t.Fatalf("generic reason params stripped: %+v", ap.Items[i])
		}
	}
	if own == nil || own.ReasonCode != "done_word" || len(own.ReasonParams) != 0 {
		t.Fatalf("alice own private row = %+v, want done_word, no params", own)
	}

	// State filter runs under the same predicate.
	sp, err := f.svc.ListVisibleJobs(ctx, f.alice, jobs.Query{Limit: 500, State: "succeeded"})
	if err != nil {
		t.Fatal(err)
	}
	if !eq(ids(sp), privLinked, genOld) {
		t.Fatalf("alice succeeded = %v, want [%d %d]", ids(sp), privLinked, genOld)
	}

	// Admin: every row, private reason parameters still redacted.
	adp, err := f.svc.ListVisibleJobs(ctx, f.admin, jobs.Query{Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	if !eq(ids(adp), genNew, privUnknown, genMid, privLinked, genOld) {
		t.Fatalf("admin = %v, want all rows newest first", ids(adp))
	}
	noSecrets("admin", adp)
	for _, j := range adp.Items {
		if (j.ID == privLinked || j.ID == privUnknown) && len(j.ReasonParams) != 0 {
			t.Fatalf("admin private row %d params leaked: %+v", j.ID, j)
		}
	}
}
