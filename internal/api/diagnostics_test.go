package api

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/logs"
	"github.com/ViktorsBaikers/Boxset/internal/redact"
)

type fakeDiagService struct {
	raw []byte
	err error
}

func (f *fakeDiagService) ExportDiagnostics(_ context.Context) ([]byte, error) {
	return f.raw, f.err
}

type diagFakeService struct {
	fakeService
	diag *fakeDiagService
}

func (f diagFakeService) ExportDiagnostics(ctx context.Context) ([]byte, error) {
	return f.diag.ExportDiagnostics(ctx)
}

func realArchive(t *testing.T) []byte {
	t.Helper()
	ring := logs.NewRingHandler(slog.NewTextHandler(io.Discard, nil))
	slog.New(redact.NewHandler(ring)).Info("export me", "apikey", "synthetic-diagnostics-secret")
	raw, err := ring.Diagnostics(context.Background(), t.TempDir(), []byte(`{"state":"ready"}`))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestOpsLogsAndDiagnostics(t *testing.T) {
	t.Run("export_complete", func(t *testing.T) {
		mux := http.NewServeMux()
		New(mux, diagFakeService{diag: &fakeDiagService{raw: realArchive(t)}})
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/system/diagnostics", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		if ct := w.Header().Get("Content-Type"); ct != "application/gzip" {
			t.Fatalf("content-type=%q, want application/gzip attachment", ct)
		}
		if cd := w.Header().Get("Content-Disposition"); !strings.Contains(cd, "boxset-diagnostics.tar.gz") {
			t.Fatalf("content-disposition=%q", cd)
		}
		gz, err := gzip.NewReader(bytes.NewReader(w.Body.Bytes()))
		if err != nil {
			t.Fatalf("body is not a complete gzip archive: %v", err)
		}
		plain, err := io.ReadAll(gz)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(plain), "synthetic-diagnostics-secret") {
			t.Fatal("a secret reached the exported archive")
		}
		var names []string
		tr := tar.NewReader(bytes.NewReader(plain))
		for {
			hdr, err := tr.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			names = append(names, hdr.Name)
		}
		want := []string{"manifest.json", "status.json", "logs.json", "crash.log", "crash.log.1"}
		if strings.Join(names, ",") != strings.Join(want, ",") {
			t.Fatalf("entries = %v, want fixed %v", names, want)
		}
	})

	t.Run("export_refusals", func(t *testing.T) {
		cases := []struct {
			name string
			err  error
			code int
			body string
		}{
			{"too_large", ErrDiagnosticsTooLarge, http.StatusRequestEntityTooLarge, "diagnostics_too_large"},
			{"incomplete", ErrDiagnosticsIncomplete, http.StatusConflict, "diagnostics_incomplete"},
			{"forbidden", ErrDiagnosticsForbidden, http.StatusForbidden, "forbidden"},
			{"cancelled", context.Canceled, http.StatusServiceUnavailable, "recovering"},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				mux := http.NewServeMux()
				New(mux, diagFakeService{diag: &fakeDiagService{err: c.err}})
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/system/diagnostics", nil))
				if w.Code != c.code || !strings.Contains(w.Body.String(), c.body) {
					t.Fatalf("status=%d body=%s, want %d %s", w.Code, w.Body.String(), c.code, c.body)
				}
				if _, err := gzip.NewReader(bytes.NewReader(w.Body.Bytes())); err == nil {
					t.Fatal("a refusal presented a valid archive")
				}
			})
		}
		mux := http.NewServeMux()
		New(mux, fakeService{})
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/system/diagnostics", nil))
		if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), `"code":"recovering"`) {
			t.Fatalf("no-service status=%d body=%s, want 503 recovering, never an empty archive", w.Code, w.Body.String())
		}
	})
}
