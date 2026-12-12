package queue

import (
	"database/sql"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/decision"
)

// Original acquisition rows live in download_history for durability but are
// decision evidence, never activity rows: the list and its total exclude
// them while ordinary imported history stays visible.
func TestHistoryExcludesOriginalRows(t *testing.T) {
	if originalIdentityPrefix != decision.OriginalIdentityPrefix {
		t.Fatalf("queue prefix %q != decision prefix %q", originalIdentityPrefix, decision.OriginalIdentityPrefix)
	}
	if !IsOriginalRow(decision.OriginalIdentityPrefix+"abc") || IsOriginalRow("source-event-1") || IsOriginalRow("") {
		t.Fatal("IsOriginalRow misclassified an identity")
	}
	db, titleID := historyFixture(t)
	ctx := t.Context()
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := ImportHistory(ctx, tx, importedHistory(titleID, "source-event-1", "material-1", 100)); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO download_history
			(kind, title_id, imported_identity, event_key, event_time, observed_at, detail, created_at)
			VALUES ('imported_source', ?, ?, ?, 100, 100, '{"acquisitionId":"x"}', 100)`,
			titleID, decision.OriginalIdentityPrefix+"abc", decision.OriginalIdentityPrefix+"abc")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		page, err := ListHistory(ctx, tx, HistoryQuery{Limit: 10})
		if err != nil {
			return err
		}
		if page.Total != 1 || len(page.Items) != 1 || page.Items[0].ImportedIdentity != "source-event-1" {
			t.Fatalf("history page = %+v, want only the imported row", page)
		}
		titled, err := ListHistory(ctx, tx, HistoryQuery{TitleID: titleID, Limit: 10})
		if err != nil {
			return err
		}
		if titled.Total != 1 || len(titled.Items) != 1 {
			t.Fatalf("titled history page = %+v", titled)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
