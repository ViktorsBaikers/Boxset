package observability

import (
	"encoding/json"
	"os"
	"regexp"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/server"
)

// TestOpsObservability/grafana_queries joins the dashboard to the scrape
// registry it may read: every panel expression is one of the declared C09
// queries, every declared metric is consumed by a panel, and no query
// fills a missing series with zero — an absent producer stays no-data.
func TestOpsObservability(t *testing.T) {
	t.Run("grafana_queries", func(t *testing.T) {
		raw, err := os.ReadFile("grafana.json")
		if err != nil {
			t.Fatal(err)
		}
		var dashboard struct {
			Title  string `json:"title"`
			Panels []struct {
				Title   string `json:"title"`
				Targets []struct {
					Expr string `json:"expr"`
				} `json:"targets"`
			} `json:"panels"`
		}
		if err := json.Unmarshal(raw, &dashboard); err != nil {
			t.Fatal(err)
		}
		wantExprs := map[string]bool{
			`sum(rate(boxset_http_requests_total[5m]))`:                                                                                        true,
			`sum(rate(boxset_http_requests_total{status_class="5xx"}[5m]))`:                                                                    true,
			`sum(rate(boxset_http_request_duration_seconds_sum[5m])) / clamp_min(sum(rate(boxset_http_request_duration_seconds_count[5m])),1)`: true,
			`sum by(class)(boxset_http_inflight)`:                                                                                              true,
			`sum by(kind,state)(rate(boxset_job_transitions_total[5m]))`:                                                                       true,
			`sum by(class,state)(boxset_jobs)`:                                                                                                 true,
			`sum by(owner,state)(boxset_recovery_scopes)`:                                                                                      true,
			`sum by(class,result)(rate(boxset_backup_results_total[5m]))`:                                                                      true,
			`boxset_log_streams`: true,
			`sum by(reason)(rate(boxset_log_resync_total[5m]))`: true,
			`boxset_restore_journal_present`:                    true,
		}
		metricName := regexp.MustCompile(`boxset_[a-z_]+`)
		consumed := map[string]bool{}
		for _, panel := range dashboard.Panels {
			for _, target := range panel.Targets {
				if !wantExprs[target.Expr] {
					t.Fatalf("panel %q query %q is not a declared C09 query", panel.Title, target.Expr)
				}
				delete(wantExprs, target.Expr)
				for _, name := range metricName.FindAllString(target.Expr, -1) {
					// The summary's _sum/_count series belong to the
					// declared duration family.
					base := name
					switch base {
					case "boxset_http_request_duration_seconds_sum", "boxset_http_request_duration_seconds_count":
						base = "boxset_http_request_duration_seconds"
					}
					consumed[base] = true
				}
			}
		}
		if len(wantExprs) != 0 {
			t.Fatalf("dashboard is missing declared queries: %v", wantExprs)
		}
		declared := map[string]bool{}
		for _, name := range server.DeclaredMetricNames() {
			declared[name] = true
		}
		for name := range consumed {
			if !declared[name] {
				t.Fatalf("panel consumes undeclared metric %q", name)
			}
		}
		for name := range declared {
			if !consumed[name] {
				t.Fatalf("declared metric %q has no dashboard consumer", name)
			}
		}
		if regexp.MustCompile(`or vector\(0\)|or\s+vector`).Match(raw) {
			t.Fatal("dashboard fills a missing series with zero instead of no-data")
		}
	})
}
