package api

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// c08Binding is one row of the C08 housekeeping census. Needle, when set, is
// a migration fragment that must exist for the row's physical relation to
// count as bound; an empty needle is an explicit unbound gap (HZN-001-C08),
// never silent credit.
type c08Binding struct {
	row    string
	owner  string
	needle string
}

var c08Census = []c08Binding{
	{"B@5800", "file/metadata rooted identity", ""},
	{"B@5801", "naming singleton/config revision", ""},
	{"B@5802", "account identity (multiple Members, last Admin)", ""},
	{"B@5803/B@5788", "job prune + ops_request tombstone + active pin", "CREATE TABLE job"},
	{"B@5804", "acquisition pending intent", ""},
	{"B@5805", "metadata-file item/type identity", ""},
	{"B@5806", "descriptive translation item/language/source", ""},
	{"B@5807", "extras scan completeness", ""},
	{"B@5808", "metadata/alias parent-child", ""},
	{"B@5809", "blocklist decision history", "CREATE TABLE blocklist"},
	{"B@5810", "collection/list membership and standing intent", ""},
	{"B@5811", "credits to metadata", ""},
	{"B@5812", "client/indexer/notification config status", ""},
	{"B@5813", "list config status", ""},
	{"B@5814", "list fetched membership", ""},
	{"B@5815", "episode to series and file coverage to episode", "CREATE TABLE slot_episode"},
	{"B@5816", "movie/file/metadata relations", "CREATE TABLE title"},
	{"B@5817", "extras/metadata/subtitle item-file", ""},
	{"B@5818", "history/accepted-operation correlation", ""},
	{"B@5819", "pending acquisition cancellation keys", ""},
	{"B@5820", "profile/format references", ""},
	{"B@5821", "owned disposable updater residue (none from check-only)", ""},
	{"B@5822", "tag references and auto-tag dependencies", ""},
	{"B@5823", "artwork cache identity/generation", ""},
	{"B@5824", "outbound/provider observation", ""},
	{"B@5825", "persisted schedule occurrence", ""},
	{"B@5826", "historical commented-out repair (evidence only)", ""},
	{"B@5827", "retained log ring/files/crash owners", ""},
	{"B@5828", "canonical search-doc source", "CREATE TABLE title_search_doc"},
}

// TestOpsTasks carries the P015-required c08_bindings census: every C08
// housekeeping row must be present exactly once with a named owner, and
// every row claiming a physical binding must find its relation in the
// applied migrations. Unbound rows are named gaps, not passes.
func TestOpsTasks(t *testing.T) {
	t.Run("c08_bindings", func(t *testing.T) {
		dir := filepath.Join("..", "store", "migrations")
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		var migrations strings.Builder
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
				continue
			}
			data, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				t.Fatal(err)
			}
			migrations.Write(data)
		}
		schema := migrations.String()
		seen := map[string]bool{}
		bound, unbound := 0, 0
		for _, row := range c08Census {
			if row.owner == "" {
				t.Fatalf("%s has no owner", row.row)
			}
			if seen[row.row] {
				t.Fatalf("%s listed twice", row.row)
			}
			seen[row.row] = true
			if row.needle == "" {
				unbound++
				t.Logf("UNBOUND %s (%s): physical binding owed by original owner (HZN-001-C08)", row.row, row.owner)
				continue
			}
			if !strings.Contains(schema, row.needle) {
				t.Fatalf("%s: claimed binding %q absent from migrations", row.row, row.needle)
			}
			bound++
		}
		if len(c08Census) != 29 {
			t.Fatalf("census rows = %d, want 29", len(c08Census))
		}
		if bound == 0 {
			t.Fatal("no bound C08 relation found")
		}
		t.Logf("c08-bindings bound=%d unbound=%d census=29", bound, unbound)
	})
}
