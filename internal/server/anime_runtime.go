package server

import (
	"context"
	"fmt"

	"github.com/ViktorsBaikers/Boxset/internal/files"
)

// Loaded local convergence (SLICE-009), server half: the stage counters a
// real anime publication retains, and the settle rule over a complete
// verification pass. A pass converges only when it enumerated and statted
// the whole root, probed nothing new or changed, and reports no added,
// changed or missing paths since the active generation; anything else is
// revalidation work, never a quiet no-op. Duplicate polls of unchanged
// work therefore settle, while an in-place edit, a nested addition or a
// replaced file still surfaces in the next pass's delta.

type AnimeStageCounts struct {
	Members   int
	Published int
	Held      int
	Receipts  int
}

func AnimeStageCountsOf(results []AnimeImportResult) AnimeStageCounts {
	counts := AnimeStageCounts{Members: len(results)}
	for _, r := range results {
		switch r.Disposition {
		case "published":
			counts.Published++
			if r.ReceiptSHA256 != "" {
				counts.Receipts++
			}
		case "held":
			counts.Held++
		default:
			counts.Held++
		}
	}
	return counts
}

func AnimeConverged(d files.ScanDelta) bool {
	return d.CoverageComplete && d.Enumerated > 0 && d.Statted == d.Enumerated &&
		d.Probed == 0 && len(d.Added) == 0 && len(d.Changed) == 0 && len(d.Missing) == 0
}

func VerifyAnimeRoot(ctx context.Context, b *Backend, rootPath string) (files.ScanDelta, error) {
	if b == nil || b.Files == nil {
		return files.ScanDelta{}, fmt.Errorf("server: anime convergence needs the composed files service")
	}
	return b.Files.Verify(ctx, rootPath)
}
