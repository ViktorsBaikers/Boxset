package server

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"encoding/json"
	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/install"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

func fileDigest(t *testing.T, path string) string {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// TestOpsHistoricalRestore rehearses an older published backup in
// isolation and proves the live installation is untouched: no journal,
// unchanged authority and epoch, unchanged backup bytes. The dated
// horizon then partitions the full newer-work matrix: only work the
// backup could have observed is checked, retired work is excluded, and
// newer or omitted work stays unknown and retained.
func TestOpsHistoricalRestore(t *testing.T) {
	in, cookie := backupsWorld(t)
	dir := filepath.Dir(in.path)
	layout := install.Layout{Dir: dir}

	w := request(in.h, http.MethodPost, "/api/v1/system/backups", "", "Cookie", cookie)
	if w.Code != http.StatusOK {
		t.Fatalf("POST backup = %d %s", w.Code, w.Body.String())
	}
	record := waitForBackups(t, in, cookie, 1).Items[0]
	backupPath := filepath.Join(layout.Backups(), record.ID+".db")
	backupBefore := fileDigest(t, backupPath)
	liveBefore, err := install.ReadAuthority(t.Context(), in.path)
	if err != nil {
		t.Fatal(err)
	}

	if err := runBackupRehearsal(t.Context(), in.db, dir, record.ID); err != nil {
		t.Fatalf("isolated rehearsal: %v", err)
	}
	if got := fileDigest(t, backupPath); got != backupBefore {
		t.Fatal("backup bytes changed during rehearsal")
	}
	liveAfter, err := install.ReadAuthority(t.Context(), in.path)
	if err != nil {
		t.Fatal(err)
	}
	if liveAfter.InstallID != liveBefore.InstallID || liveAfter.Epoch != liveBefore.Epoch ||
		len(liveAfter.Users) != len(liveBefore.Users) {
		t.Fatalf("live authority changed: before epoch=%d users=%d, after epoch=%d users=%d",
			liveBefore.Epoch, len(liveBefore.Users), liveAfter.Epoch, len(liveAfter.Users))
	}
	if _, err := os.Lstat(layout.Journal()); !os.IsNotExist(err) {
		t.Fatalf("live journal after rehearsal: %v", err)
	}

	// A garbage copy refuses the rehearsal and still changes nothing.
	garbage := "00000000000000000000000000000000"
	if err := os.WriteFile(filepath.Join(layout.Backups(), garbage+".db"), []byte("not a database"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runBackupRehearsal(t.Context(), in.db, dir, garbage); err == nil {
		t.Fatal("garbage backup rehearsed without refusal")
	}
	if _, err := os.Lstat(layout.Journal()); !os.IsNotExist(err) {
		t.Fatalf("live journal after refused rehearsal: %v", err)
	}

	// The full newer-work matrix against the backup instant.
	backupAt := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	before, after := backupAt.Add(-time.Hour), backupAt.Add(time.Hour)
	report, err := library.ClassifyHorizon(library.HorizonInput{
		BackupTakenAt: backupAt,
		CheckedAt:     backupAt.Add(24 * time.Hour),
		Items: []library.HorizonItem{
			{ID: "old-download", Kind: library.HorizonKindDownload, FirstSeenAt: before, ObservedAt: before},
			{ID: "new-download", Kind: library.HorizonKindDownload, FirstSeenAt: after, ObservedAt: after},
			{ID: "new-replacement", Kind: library.HorizonKindReplacement, FirstSeenAt: after, ObservedAt: after},
			{ID: "new-bin", Kind: library.HorizonKindBin, FirstSeenAt: after, ObservedAt: after},
			{ID: "new-root", Kind: library.HorizonKindRoot, FirstSeenAt: after, ObservedAt: after},
			{ID: "new-pending", Kind: library.HorizonKindPending, FirstSeenAt: after, ObservedAt: after},
			{ID: "new-client", Kind: library.HorizonKindUnknownClient, FirstSeenAt: after, ObservedAt: after},
			{ID: "retired-thing", Kind: library.HorizonKindPending, FirstSeenAt: before, ObservedAt: after, Retired: true},
			{ID: "omitted", Kind: library.HorizonKindOmittedEndpoint, FirstSeenAt: before, ObservedAt: before},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Checked) != 1 || len(report.Excluded) != 1 || len(report.Unknown) != 7 {
		t.Fatalf("matrix buckets checked=%d excluded=%d unknown=%d, want 1/1/7",
			len(report.Checked), len(report.Excluded), len(report.Unknown))
	}
	for _, item := range report.Unknown {
		if item.Bucket != library.HorizonUnknown {
			t.Fatalf("unknown bucket carries %q for %s", item.Bucket, item.ID)
		}
	}

	// The private horizon serves the same dated partition shape to an
	// administrator, stamped when checked, and writes nothing.
	hw := request(in.h, http.MethodGet, "/api/v1/system/recovery/horizon", "", "Cookie", cookie)
	if hw.Code != http.StatusOK {
		t.Fatalf("GET horizon = %d %s", hw.Code, hw.Body.String())
	}
	var horizon api.Horizon
	if err := json.Unmarshal(hw.Body.Bytes(), &horizon); err != nil {
		t.Fatal(err)
	}
	if horizon.CheckedAt <= 0 || horizon.RestoreEpoch < 1 {
		t.Fatalf("horizon = %+v, want dated epoch-fenced partition", horizon)
	}
	if horizon.Checked == nil || horizon.Excluded == nil || horizon.Unknown == nil {
		t.Fatalf("horizon buckets must be present arrays: %+v", horizon)
	}
}
