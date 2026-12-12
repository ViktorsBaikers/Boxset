package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/connections"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
)

// connFake is an in-memory ConnectionService over the fake base service:
// the contract these tests prove is the wire shape, rights and problem
// mapping, not the registry, which its own suite proves.
type connFake struct {
	fakeService
	rows     []connections.Connection
	attempts []connections.Attempt
	pinFail  bool
}

func (f *connFake) ListConnections(context.Context) ([]connections.Connection, error) {
	out := make([]connections.Connection, len(f.rows))
	copy(out, f.rows)
	return out, nil
}

func (f *connFake) CreateConnection(_ context.Context, in connections.Create) (connections.Connection, error) {
	target, err := connections.Validate(in.URL, in.Private, in.Pin, nil)
	if err != nil {
		return connections.Connection{}, err
	}
	hasSecret := in.Secret != ""
	row := connections.Connection{
		ID: int64(len(f.rows)) + 1, Kind: connections.KindWebhook, Name: in.Name,
		URL: in.URL, Private: in.Private, Enabled: in.Enabled, Revision: 1,
		HasSecret: hasSecret, Pin: in.Pin,
		Origin: target.Origin,
	}
	f.rows = append(f.rows, row)
	return row, nil
}

func (f *connFake) UpdateConnection(_ context.Context, id int64, patch connections.Patch) (connections.Connection, error) {
	for i := range f.rows {
		if f.rows[i].ID == id {
			if f.rows[i].Revision != patch.ExpectedRevision {
				return connections.Connection{}, connections.ErrRevisionConflict
			}
			if patch.Name != nil {
				f.rows[i].Name = *patch.Name
			}
			f.rows[i].Revision++
			return f.rows[i], nil
		}
	}
	return connections.Connection{}, connections.ErrNotFound
}

func (f *connFake) DeleteConnection(_ context.Context, id int64) error {
	for i := range f.rows {
		if f.rows[i].ID == id {
			f.rows = append(f.rows[:i], f.rows[i+1:]...)
			return nil
		}
	}
	return connections.ErrNotFound
}

func (f *connFake) TestConnection(_ context.Context, id int64) (connections.Attempt, error) {
	attempt := connections.Attempt{
		ID: int64(len(f.attempts)) + 1, Status: connections.AttemptDelivered,
		StatusCode: 204, At: time.Unix(1700000000, 0).UTC(),
	}
	if f.pinFail {
		attempt.Status = connections.AttemptPinChanged
		attempt.Reason = outbound.ReasonPinMismatch
		attempt.ActualPin = "presented-pin"
	}
	f.attempts = append(f.attempts, attempt)
	if f.pinFail {
		return attempt, &connections.PinChanged{Actual: "presented-pin"}
	}
	return attempt, nil
}

func connFixture(t *testing.T) (http.Handler, *connFake) {
	t.Helper()
	fake := &connFake{}
	mux := http.NewServeMux()
	New(mux, fake)
	return mux, fake
}

var (
	connReadRights  = []string{auth.RightConnectionsRead, auth.RightStatusRead}
	connWriteRights = []string{auth.RightConnectionsRead, auth.RightConnectionsWrite, auth.RightStatusRead}
)

// TestConnectionsContract proves the wire contract: create/list/patch/
// test/delete round-trips, the secret never returns, a stale revision is
// a conflict, reads alone cannot write, and a changed pin answers with
// the re-pin problem naming the presented pin.
func TestConnectionsContract(t *testing.T) {
	h, fake := connFixture(t)
	const sentinel = "sentinel-secret"

	w := settingsRequest(t, h, "POST", "/connections",
		`{"name":"front desk","url":"https://hooks.example.com/notify","private":false,"secret":"`+sentinel+`"}`,
		connWriteRights, "cookie")
	if w.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), sentinel) {
		t.Fatal("create response carries the secret")
	}
	var created Connection
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.ID != 1 || !created.HasSecret || created.PinConfigured || created.Origin.Host != "hooks.example.com" {
		t.Fatalf("created = %+v", created)
	}

	w = settingsRequest(t, h, "GET", "/connections", "", connReadRights, "cookie")
	if w.Code != http.StatusOK {
		t.Fatalf("list = %d %s", w.Code, w.Body.String())
	}
	var listed []Connection
	if err := json.Unmarshal(w.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].ID != 1 {
		t.Fatalf("listed = %+v", listed)
	}

	// A read-only principal cannot write, and the attempt is not recorded.
	w = settingsRequest(t, h, "POST", "/connections/1/test", "", connReadRights, "cookie")
	if w.Code != http.StatusForbidden {
		t.Fatalf("read-only test = %d %s, want forbidden", w.Code, w.Body.String())
	}
	if len(fake.attempts) != 0 {
		t.Fatal("read-only test recorded an attempt")
	}

	w = settingsRequest(t, h, "POST", "/connections/1/test", "", connWriteRights, "cookie")
	if w.Code != http.StatusOK {
		t.Fatalf("test = %d %s", w.Code, w.Body.String())
	}
	var delivered ConnectionTest
	if err := json.Unmarshal(w.Body.Bytes(), &delivered); err != nil {
		t.Fatal(err)
	}
	if delivered.Status != "delivered" || delivered.StatusCode != http.StatusNoContent || delivered.ConnectionID != 1 {
		t.Fatalf("delivered = %+v", delivered)
	}

	// A changed pin is its own problem, naming the presented pin.
	fake.pinFail = true
	w = settingsRequest(t, h, "POST", "/connections/1/test", "", connWriteRights, "cookie")
	if w.Code != http.StatusBadGateway || problemCode(t, w) != "certificate_pin_changed" {
		t.Fatalf("pin test = %d %s", w.Code, w.Body.String())
	}
	var problem Problem
	if err := json.Unmarshal(w.Body.Bytes(), &problem); err != nil {
		t.Fatal(err)
	}
	if problem.Params["actualPin"] != "presented-pin" {
		t.Fatalf("pin problem params = %v, want the presented pin", problem.Params)
	}
	fake.pinFail = false

	// A stale patch conflicts; a current one lands.
	w = settingsRequest(t, h, "PATCH", "/connections/1", `{"expectedRevision":9,"name":"x"}`, connWriteRights, "cookie")
	if w.Code != http.StatusConflict || problemCode(t, w) != "revision_conflict" {
		t.Fatalf("stale patch = %d %s", w.Code, w.Body.String())
	}
	w = settingsRequest(t, h, "PATCH", "/connections/1", `{"expectedRevision":1,"name":"renamed"}`, connWriteRights, "cookie")
	if w.Code != http.StatusOK {
		t.Fatalf("patch = %d %s", w.Code, w.Body.String())
	}

	// An unsafe target is a validation refusal naming only the reason.
	w = settingsRequest(t, h, "POST", "/connections",
		`{"name":"bad","url":"http://127.0.0.1:9000/hook","private":false}`, connWriteRights, "cookie")
	if w.Code != http.StatusUnprocessableEntity || problemCode(t, w) != "target_host_refused" {
		t.Fatalf("unsafe create = %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "127.0.0.1") {
		t.Fatal("refusal echoes the submitted target")
	}

	w = settingsRequest(t, h, "DELETE", "/connections/1", "", connWriteRights, "cookie")
	if w.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", w.Code, w.Body.String())
	}
	w = settingsRequest(t, h, "DELETE", "/connections/99", "", connWriteRights, "cookie")
	if w.Code != http.StatusNotFound || problemCode(t, w) != "connection_not_found" {
		t.Fatalf("delete missing = %d %s", w.Code, w.Body.String())
	}
}
