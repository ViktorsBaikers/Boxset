package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/requests"
)

type symptomDouble struct {
	libraryBrowseFake
	symptom   requests.Symptom
	err       error
	gotReport requests.ReportSymptomInput
	gotID     int64
}

func (d *symptomDouble) ReportSymptom(_ context.Context, _ auth.Actor, in requests.ReportSymptomInput) (requests.Symptom, error) {
	d.gotReport = in
	return d.symptom, d.err
}
func (d *symptomDouble) GetSymptom(_ context.Context, _ auth.Actor, id int64) (requests.Symptom, error) {
	d.gotID = id
	return d.symptom, d.err
}
func (d *symptomDouble) ListSymptoms(context.Context, auth.Actor, int64) ([]requests.Symptom, error) {
	return []requests.Symptom{d.symptom}, d.err
}
func (d *symptomDouble) SymptomHistory(context.Context, auth.Actor, int64) ([]requests.SymptomHistoryEntry, error) {
	return []requests.SymptomHistoryEntry{{ID: 1, SymptomID: d.symptom.ID, Action: requests.SymptomReported, ToStatus: requests.SymptomUnresolved}}, d.err
}
func (d *symptomDouble) IdentifySymptom(_ context.Context, _ auth.Actor, in requests.SymptomTransitionInput) (requests.Symptom, error) {
	d.gotID = in.ID
	return d.symptom, d.err
}
func (d *symptomDouble) ResolveSymptom(_ context.Context, _ auth.Actor, in requests.SymptomTransitionInput) (requests.Symptom, error) {
	d.gotID = in.ID
	return d.symptom, d.err
}
func (d *symptomDouble) ReopenSymptom(_ context.Context, _ auth.Actor, in requests.SymptomTransitionInput) (requests.Symptom, error) {
	d.gotID = in.ID
	return d.symptom, d.err
}

func symptomServer(t *testing.T, d *symptomDouble, rights []string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	New(mux, d)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := auth.WithPrincipal(r.Context(), auth.Principal{Rights: rights})
		ctx = auth.WithActor(ctx, auth.Actor{})
		mux.ServeHTTP(w, r.WithContext(ctx))
	}))
	t.Cleanup(ts.Close)
	return ts
}

func TestSymptomRoutes(t *testing.T) {
	d := &symptomDouble{symptom: requests.Symptom{
		ID: 9, Revision: 1, TitleID: 5, ReporterID: 3,
		Status: requests.SymptomUnresolved, Note: "wrong cut",
	}}
	ts := symptomServer(t, d, []string{auth.RightRequestsWriteOwn, auth.RightRequestsReadOwn})
	resp, err := http.Post(ts.URL+"/api/v1/request-symptoms", "application/json",
		strings.NewReader(`{"clientRequestId":"k1","titleId":5,"note":"wrong cut"}`))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("report status = %d, want 201 (%s)", resp.StatusCode, body)
	}
	var got Symptom
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.ID != 9 || !got.UnknownVersion || got.Status != requests.SymptomUnresolved {
		t.Fatalf("report body = %+v, want unknown-version unresolved 9", got)
	}
	if d.gotReport.ClientRequestID != "k1" || d.gotReport.TitleID != 5 {
		t.Fatalf("service saw %+v", d.gotReport)
	}

	// Foreign: the service's not-found maps to 404 with no leak.
	d.err = requests.ErrSymptomNotFound
	resp2, err := http.Get(ts.URL + "/api/v1/request-symptoms/9")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign get status = %d, want 404", resp2.StatusCode)
	}
	d.err = nil

	// Identify needs library:manage before the service runs.
	resp3, err := http.Post(ts.URL+"/api/v1/request-symptoms/9/identify", "application/json",
		strings.NewReader(`{"expectedRevision":1,"clientRequestId":"k2","fileId":77}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp3.Body.Close()
	if resp3.StatusCode != http.StatusForbidden {
		t.Fatalf("member identify status = %d, want 403", resp3.StatusCode)
	}

	// Without write-own the report route refuses before the service.
	ts2 := symptomServer(t, &symptomDouble{}, []string{auth.RightRequestsReadOwn})
	resp4, err := http.Post(ts2.URL+"/api/v1/request-symptoms", "application/json",
		strings.NewReader(`{"clientRequestId":"k1","titleId":5,"note":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp4.Body.Close()
	if resp4.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer report status = %d, want 403", resp4.StatusCode)
	}
}
