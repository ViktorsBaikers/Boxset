package interop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func proofRecord(boundary, outcome, reason, effect string) Record {
	return Record{
		SchemaVersion: 1, BoundaryID: boundary, Outcome: outcome,
		ReasonFamily: SanitizeReason(reason), EffectState: effect,
		Decision: boundaryDecisions[boundary], Sequence: 1,
		OperationDigest: strings.Repeat("a", 64), ScopeDigest: strings.Repeat("b", 64),
		ObservedAt: time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC).Format(time.RFC3339),
	}
}

func TestInteropRetentionPrepare(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "retain")
	w, err := prepareRetention(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()
	info, err := os.Stat(w.path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("retention file mode = %o, want 600", info.Mode().Perm())
	}
	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if dirInfo.Mode().Perm()&0o077 != 0 {
		t.Fatalf("retention dir mode = %o, want private", dirInfo.Mode().Perm())
	}
	if err := w.Emit(proofRecord(BoundaryRetentionPrepare, "success", "prepared", "not_started")); err != nil {
		t.Fatal(err)
	}
	// Hostile reason text never survives validation or storage.
	hostile := proofRecord(BoundaryRetentionPrepare, "failed", "https://user:secret@host/x?api_key=1", "not_started")
	hostile.ReasonFamily = "https://user:secret@host/x?api_key=1"
	if err := ValidateRecord(hostile); err == nil {
		t.Fatal("hostile reasonFamily accepted")
	}
	if got := SanitizeReason("https://user:secret@host/x?api_key=1"); got != "redacted" {
		t.Fatalf("SanitizeReason hostile = %q, want redacted", got)
	}
	// Collision: duplicate boundary in the emit map is refused.
	if err := ValidateEmitMap([]string{BoundarySourceRead, BoundarySourceRead}); err == nil {
		t.Fatal("duplicate boundary accepted")
	}
	if err := ValidateEmitMap([]string{"m12.remote.send"}); err == nil {
		t.Fatal("undeclared boundary accepted in this slice inventory")
	}
	// Wrong decision for a seam is refused.
	bad := proofRecord(BoundarySourceRead, "failed", "source_unavailable", "not_started")
	bad.Decision = "repair_storage"
	if err := ValidateRecord(bad); err == nil {
		t.Fatal("crossed decision accepted")
	}
}

func TestInteropRetentionSourceRead(t *testing.T) {
	w, err := prepareRetention(filepath.Join(t.TempDir(), "r"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()
	if err := w.Emit(proofRecord(BoundarySourceRead, "unknown", "source_unavailable", "unknown")); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(w.path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"boundaryId":"m12.source.read"`) || !strings.Contains(string(raw), `"effectState":"unknown"`) {
		t.Fatalf("stored record = %s", raw)
	}
}

func TestInteropRetentionSourceDecode(t *testing.T) {
	w, err := prepareRetention(filepath.Join(t.TempDir(), "r"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()
	if err := w.Emit(proofRecord(BoundarySourceDecode, "rejected", "source_invalid", "not_started")); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(w.path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"boundaryId":"m12.source.decode"`) {
		t.Fatalf("stored record = %s", raw)
	}
}

func TestInteropRetentionTerminal(t *testing.T) {
	w, err := prepareRetention(filepath.Join(t.TempDir(), "r"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()
	if err := w.Emit(proofRecord(BoundarySourceRead, "failed", "source_unavailable", "not_started")); err != nil {
		t.Fatal(err)
	}
	rec := proofRecord(BoundarySourceRead, "failed", "source_unavailable", "not_started")
	if err := finishRetention(w, rec); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(w.path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 2 || !strings.Contains(lines[1], `"boundaryId":"m12.retention.terminal"`) {
		t.Fatalf("terminal artifact = %q", raw)
	}
	// Original failure survives the terminal record.
	if !strings.Contains(lines[0], `"reasonFamily":"source_unavailable"`) {
		t.Fatalf("original failure lost: %q", lines[0])
	}
}

func TestInteropRetentionCleanup(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "retain")
	w, err := prepareRetention(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Emit(proofRecord(BoundarySourceDecode, "failed", "source_invalid", "not_started")); err != nil {
		t.Fatal(err)
	}
	if err := finishRetention(w, proofRecord(BoundarySourceDecode, "failed", "source_invalid", "not_started")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	scratch := filepath.Join(root, "scratch")
	if err := os.MkdirAll(scratch, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scratch, "spool"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Cleanup of the scratch tree leaves the retained original readable.
	if err := cleanupProof(filepath.Join(dir, "interop-proof.jsonl"), scratch); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "interop-proof.jsonl"))
	if err != nil || !strings.Contains(string(raw), "m12.source.decode") {
		t.Fatalf("retained original after cleanup = %q, %v", raw, err)
	}
	if _, err := os.Stat(scratch); !os.IsNotExist(err) {
		t.Fatalf("scratch survived cleanup: %v", err)
	}
	// Cleanup aimed at the retention tree itself refuses.
	if err := cleanupProof(filepath.Join(dir, "interop-proof.jsonl"), dir); err == nil {
		t.Fatal("cleanup of retention tree accepted")
	}
	if _, err := os.Stat(filepath.Join(dir, "interop-proof.jsonl")); err != nil {
		t.Fatalf("retention file gone after refused cleanup: %v", err)
	}
}
