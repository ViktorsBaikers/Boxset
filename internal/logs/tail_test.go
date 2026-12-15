package logs

import (
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/bounded"
	"github.com/ViktorsBaikers/Boxset/internal/redact"
)

// TestOpsLogsAndDiagnostics/tail_bounds drives the serve chain (redactor over
// ring over sink) and requires the retained-record read to stay inside every
// recorded bound: secrets and URLs never reach a page, one oversized record
// is capped to a frame the stream can carry, filters are server-side, the
// page is the latest bounded window, and aged-out records disappear.
func TestOpsLogsAndDiagnostics(t *testing.T) {
	t.Run("tail_bounds", func(t *testing.T) {
		const secret = "synthetic-tail-secret"
		now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
		retainer := newRingHandler(slog.NewTextHandler(io.Discard, nil), func() time.Time { return now })
		log := slog.New(redact.NewHandler(retainer))

		log.Info("job finished", "reason", "job_done", "apikey", secret)
		log.Warn("fetch failed", "url", "https://example.invalid/x?apikey="+secret)
		log.Error("boom", "n", 7)

		page := retainer.Read(Filter{Limit: 100})
		if page.Boot != retainer.Boot() || page.Boot == "" {
			t.Fatalf("boot = %q, want the handler boot %q", page.Boot, retainer.Boot())
		}
		if page.Watermark != 3 {
			t.Fatalf("watermark = %d, want 3", page.Watermark)
		}
		if page.Gap {
			t.Fatal("a clean retained page reported a gap")
		}
		if len(page.Entries) != 3 || page.Entries[0].Seq != 1 || page.Entries[2].Seq != 3 {
			t.Fatalf("entries = %+v, want seq 1..3", page.Entries)
		}
		raw, err := json.Marshal(page)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), secret) {
			t.Fatal("a secret reached the log page")
		}
		if _, ok := page.Entries[0].Attrs["apikey"]; ok {
			t.Fatal("a credential-named attribute reached the log page")
		}

		// Server-side filter: level floor and search text.
		warns := retainer.Read(Filter{MinLevel: "warn", Limit: 100})
		if len(warns.Entries) != 2 || warns.Entries[0].Message != "fetch failed" {
			t.Fatalf("warn page = %+v", warns.Entries)
		}
		found := retainer.Read(Filter{Query: "FETCH", Limit: 100})
		if len(found.Entries) != 1 || found.Entries[0].Message != "fetch failed" {
			t.Fatalf("search page = %+v", found.Entries)
		}

		// Latest bounded window.
		window := retainer.Read(Filter{Limit: 2})
		if len(window.Entries) != 2 || window.Entries[0].Seq != 2 {
			t.Fatalf("window = %+v, want seq 2..3", window.Entries)
		}

		// One oversized record is capped so its frame stays inside the
		// stream payload bound, and the page stays valid JSON.
		log.Info(strings.Repeat("x", 64<<10), "blob", strings.Repeat("y", 64<<10))
		big := retainer.Read(Filter{Limit: 1})
		if len(big.Entries) != 1 {
			t.Fatalf("big page = %+v", big.Entries)
		}
		entryRaw, err := json.Marshal(big.Entries[0])
		if err != nil {
			t.Fatal(err)
		}
		if len(entryRaw) > 8192 {
			t.Fatalf("oversized entry marshals to %d bytes, want at most the 8192 frame payload bound", len(entryRaw))
		}
		var roundTrip map[string]any
		if err := json.Unmarshal(entryRaw, &roundTrip); err != nil {
			t.Fatalf("oversized entry is not valid JSON: %v", err)
		}

		// Age cap: records older than the recorded ring age are gone.
		now = now.Add(bounded.LogRingAge)
		log.Info("fresh")
		aged := retainer.Read(Filter{Limit: 100})
		if len(aged.Entries) != 1 || aged.Entries[0].Message != "fresh" {
			t.Fatalf("aged page = %+v, want only the fresh record", aged.Entries)
		}

		// A retained record that no longer parses is a truthful gap, never
		// a silent skip presented as complete.
		retainer.Ring().Append([]byte("not json"))
		gapped := retainer.Read(Filter{Limit: 100})
		if !gapped.Gap {
			t.Fatal("an unparseable retained record did not report a gap")
		}
	})
}
