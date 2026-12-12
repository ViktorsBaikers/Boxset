package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fakeUpdateService struct {
	status UpdateStatus
	err    error
}

func (f fakeUpdateService) ReadUpdate(context.Context, string) (UpdateStatus, error) {
	return f.status, f.err
}
func (f fakeUpdateService) CheckUpdate(context.Context, UpdateCheck) (UpdateStatus, error) {
	return f.status, f.err
}

type updateFakeService struct {
	fakeService
	updates UpdateService
}

func (f updateFakeService) ReadUpdate(ctx context.Context, channel string) (UpdateStatus, error) {
	return f.updates.ReadUpdate(ctx, channel)
}
func (f updateFakeService) CheckUpdate(ctx context.Context, check UpdateCheck) (UpdateStatus, error) {
	return f.updates.CheckUpdate(ctx, check)
}

func TestOpsWireContract(t *testing.T) {
	t.Run("int64_bounds", func(t *testing.T) {
		for _, rev := range []string{"1", "9007199254740993", "9223372036854775807"} {
			st := UpdateStatus{
				InstallationID: "inst", RestoreEpoch: "1", PermissionRevision: rev,
				Revision: rev, CurrentVersion: "1.2.3", Channel: "stable",
				State: "current", Source: "github_releases",
			}
			raw, err := json.Marshal(st)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(raw), `"revision":"`+rev+`"`) {
				t.Fatalf("revision %s rounded in %s", rev, raw)
			}
			var decoded map[string]any
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Fatal(err)
			}
			if _, isStr := decoded["revision"].(string); !isStr {
				t.Fatalf("revision decoded as %T, want string", decoded["revision"])
			}
		}
	})

	t.Run("reject_bad_numbers", func(t *testing.T) {
		svc := updateFakeService{updates: fakeUpdateService{status: UpdateStatus{
			InstallationID: "inst", RestoreEpoch: "1", PermissionRevision: "1", Revision: "1",
			CurrentVersion: "1.2.3", Channel: "stable", State: "current", Source: "github_releases",
		}}}
		mux := http.NewServeMux()
		New(mux, svc)
		// The exact signed-64 upper bound is the server's canonical parse
		// (TestUpdateDecimalRevision); the wire pattern alone cannot express it.
		for _, bad := range []string{"0", "-1", "01", "1.5", "1e3"} {
			body := `{"channel":"stable","requestId":"` + strings.Repeat("a", 32) +
				`","restoreEpoch":"1","expectedRevision":"` + bad + `"}`
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodPost, "/api/v1/system/updates/check", strings.NewReader(body))
			r.Header.Set("Content-Type", "application/json")
			mux.ServeHTTP(w, r)
			if w.Code != http.StatusUnprocessableEntity && w.Code != http.StatusBadRequest {
				t.Fatalf("expectedRevision %q status=%d body=%s", bad, w.Code, w.Body.String())
			}
		}
	})

	t.Run("legacy_snapshot", func(t *testing.T) {
		st := Status{State: "ready", Version: "1.2.3", SchemaVersion: 4, RestoreEpoch: 1}
		raw, err := json.Marshal(st)
		if err != nil {
			t.Fatal(err)
		}
		var decoded map[string]any
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatal(err)
		}
		if _, ok := decoded["schemaVersion"].(float64); !ok {
			t.Fatalf("legacy schemaVersion changed type: %s", raw)
		}
		p := NewProblem(http.StatusNotFound, "resource_not_found")
		raw, _ = json.Marshal(p)
		if strings.Contains(string(raw), "currentResourceRevision") {
			t.Fatalf("legacy problem gained the new field: %s", raw)
		}
	})

	t.Run("current_revision", func(t *testing.T) {
		err := updateProblem(&UpdateConflictError{CurrentRevision: "9007199254740993"})
		raw, merr := json.Marshal(err)
		if merr != nil {
			t.Fatal(merr)
		}
		if !strings.Contains(string(raw), `"currentResourceRevision":"9007199254740993"`) {
			t.Fatalf("conflict = %s", raw)
		}
		if strings.Contains(string(raw), `"currentRevision"`) {
			t.Fatalf("new conflict rounded into legacy numeric field: %s", raw)
		}
	})
}
