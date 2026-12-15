package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/api"
)

// TestOpsRestorePreview proves the mounted preview over a real published
// copy: valid for the copy itself, missing for an absent token, and the GET
// writes nothing — the copy's bytes are unchanged and no journal appears.
func TestOpsRestorePreview(t *testing.T) {
	in, cookie := backupsWorld(t)
	dir := filepath.Dir(in.path)

	w := request(in.h, http.MethodPost, "/api/v1/system/backups", "", "Cookie", cookie)
	if w.Code != http.StatusOK {
		t.Fatalf("POST backups = %d %s", w.Code, w.Body.String())
	}
	page := waitForBackups(t, in, cookie, 1)
	token := page.Items[0].ID
	backupPath := filepath.Join(dir, "backups", token+".db")
	before, err := os.ReadFile(backupPath)
	if err != nil {
		t.Fatal(err)
	}
	sumBefore := sha256.Sum256(before)

	preview := func(target, cookieHeader string) (api.RestorePreview, int) {
		w := request(in.h, http.MethodGet, target, "", "Cookie", cookieHeader)
		var out api.RestorePreview
		if w.Code == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
		}
		return out, w.Code
	}

	got, code := preview("/api/v1/system/restore-preview?backup="+token, cookie)
	if code != http.StatusOK || got.State != "valid" || got.ID != token {
		t.Fatalf("preview = %d %+v, want 200 valid %s", code, got, token)
	}
	if got.SHA256 != hex.EncodeToString(sumBefore[:]) {
		t.Fatalf("preview sha256 = %q, want the copy's own digest", got.SHA256)
	}
	after, err := os.ReadFile(backupPath)
	if err != nil {
		t.Fatal(err)
	}
	if sha256.Sum256(after) != sumBefore {
		t.Fatal("preview GET changed the candidate copy")
	}
	if _, err := os.Lstat(filepath.Join(dir, "restore.journal")); !os.IsNotExist(err) {
		t.Fatalf("preview GET left a journal: %v", err)
	}

	missing, code := preview("/api/v1/system/restore-preview?backup=00000000000000000000000000000000", cookie)
	if code != http.StatusOK || missing.State != "missing" || missing.ID != "" {
		t.Fatalf("missing preview = %d %+v, want 200 missing without identity", code, missing)
	}
	none, code := preview("/api/v1/system/restore-preview", cookie)
	if code != http.StatusOK || none.State != "missing" {
		t.Fatalf("unselected preview = %d %+v, want 200 missing", code, none)
	}
	if _, code := preview("/api/v1/system/restore-preview?backup="+token, ""); code != http.StatusUnauthorized {
		t.Fatalf("anonymous preview = %d, want 401", code)
	}
}
