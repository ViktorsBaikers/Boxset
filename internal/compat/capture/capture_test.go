package capture_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/compat"
	"github.com/ViktorsBaikers/Boxset/internal/compat/capture"
	"github.com/ViktorsBaikers/Boxset/internal/redact"
)

const shippedManifest = "../testdata/captures/manifest.json"
const shippedMatrix = "../testdata/wire-matrix/exchanges.json"
const shippedMatrixProvenance = "../testdata/wire-matrix/provenance.json"

// TestCaptureManifestShippedBlocked proves the shipped index is
// whole and honest: all seven required sets are present and blocked
// on HZN-005, none claims an actual version, and readiness fails
// naming every missing set.
func TestCaptureManifestShippedBlocked(t *testing.T) {
	m, err := capture.LoadManifestFile(shippedManifest)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Blocked()) != len(capture.RequiredSets) {
		t.Fatalf("blocked sets = %d, want %d", len(m.Blocked()), len(capture.RequiredSets))
	}
	for _, s := range m.Sets {
		if !strings.Contains(s.BlockedReason, "HZN-005") {
			t.Errorf("set %q blocked reason %q does not name HZN-005", s.ID, s.BlockedReason)
		}
		if s.Provenance.ActualVersion != "" {
			t.Errorf("set %q claims actual version %q while blocked", s.ID, s.Provenance.ActualVersion)
		}
	}
	err = m.Ready()
	if err == nil {
		t.Fatal("manifest with no captured sets reports ready")
	}
	for _, id := range capture.RequiredSets {
		if !strings.Contains(err.Error(), id) {
			t.Errorf("readiness error %q does not name blocked set %q", err, id)
		}
	}
}

// TestCaptureManifestRejectsSyntheticAndProvisional proves a set can
// become captured only with complete actual-traffic provenance: a
// synthetic source, a provisional version, missing consent, or a
// blocked set claiming a version all fail closed.
func TestCaptureManifestRejectsSyntheticAndProvisional(t *testing.T) {
	base, err := capture.LoadManifestFile(shippedManifest)
	if err != nil {
		t.Fatal(err)
	}
	captured := func(mutate func(*capture.Set)) capture.Manifest {
		m := base
		m.Sets = append([]capture.Set(nil), base.Sets...)
		s := &m.Sets[0]
		s.Status = capture.StatusCaptured
		s.BlockedReason = ""
		s.Provenance = capture.Provenance{
			Source:        capture.SourceCaptured,
			ActualVersion: "1.2.3",
			CapturedAt:    "2026-11-10T00:00:00Z",
			Consent:       "owner-consent-recorded",
			SHA256:        strings.Repeat("a", 64),
			ExchangeFiles: []string{"exchanges.json"},
		}
		mutate(s)
		return m
	}
	reject := map[string]capture.Manifest{
		"synthetic source": captured(func(s *capture.Set) { s.Provenance.Source = "synthetic" }),
		"provisional version": captured(func(s *capture.Set) {
			s.Provenance.ActualVersion = "2.6.x"
		}),
		"missing consent": captured(func(s *capture.Set) { s.Provenance.Consent = "" }),
		"missing sha256":  captured(func(s *capture.Set) { s.Provenance.SHA256 = "" }),
		"no exchange files": captured(func(s *capture.Set) {
			s.Provenance.ExchangeFiles = nil
		}),
		"blocked claiming a version": func() capture.Manifest {
			m := base
			m.Sets = append([]capture.Set(nil), base.Sets...)
			m.Sets[0].Provenance.ActualVersion = "1.2.3"
			return m
		}(),
		"missing one set": func() capture.Manifest {
			m := base
			m.Sets = append([]capture.Set(nil), base.Sets[:6]...)
			return m
		}(),
	}
	for name, m := range reject {
		if err := m.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// A complete captured set (with the other six still blocked)
	// validates as a document; readiness still fails on the rest.
	good := captured(func(s *capture.Set) {})
	if err := good.Validate(); err != nil {
		t.Errorf("complete captured provenance rejected: %v", err)
	}
	if err := good.Ready(); err == nil {
		t.Error("one captured set of seven reports ready")
	}
}

// TestCaptureScrub proves credentials leave an exchange in every
// spelling they travel in, the shared marker takes their place, and
// the re-read check refuses the unscrubbed bytes while passing the
// scrubbed ones.
func TestCaptureScrub(t *testing.T) {
	secret := "0123456789abcdef0123456789abcdef"
	ex := capture.Exchange{
		ID:        "scrub-proof",
		Operation: "GET /api/v3/system/status",
		Request: capture.Request{
			Method: "GET",
			Path:   "/api/v3/system/status",
			Query:  "apikey=" + secret + "&detail=full",
			Headers: map[string]string{
				"Authorization": "Bearer " + secret,
				"X-Api-Key":     secret,
				"X-Plain":       "visible",
			},
			Body: `{"apikey":"` + secret + `","title":"ok"}`,
		},
		Response: capture.Response{Status: 200},
	}
	raw, err := json.Marshal(ex)
	if err != nil {
		t.Fatal(err)
	}
	if err := capture.CheckScrubbed(raw, secret); err == nil {
		t.Fatal("unscrubbed exchange passes the scrub check")
	}
	clean := capture.ScrubExchange(ex)
	if strings.Contains(clean.Request.Query, secret) || strings.Contains(clean.Request.Body, secret) {
		t.Fatal("scrubbed exchange still holds the secret")
	}
	if clean.Request.Headers["Authorization"] != redact.Marker || clean.Request.Headers["X-Api-Key"] != redact.Marker {
		t.Fatalf("secret headers = %q, want the marker", clean.Request.Headers)
	}
	if clean.Request.Headers["X-Plain"] != "visible" || !strings.Contains(clean.Request.Body, `"title":"ok"`) {
		t.Fatal("scrubbing damaged non-secret content")
	}
	data, err := json.Marshal(clean)
	if err != nil {
		t.Fatal(err)
	}
	if err := capture.CheckScrubbed(data, secret); err != nil {
		t.Fatalf("scrubbed exchange fails the check: %v", err)
	}
	// The generic patterns catch a secret nobody named.
	leak := []byte(`{"note":"Bearer abc123secret"}`)
	if err := capture.CheckScrubbed(leak); err == nil {
		t.Fatal("unnamed Bearer credential passes the scrub check")
	}
}

// stubHandler answers every request the same recorded way.
func stubHandler(status int, version, body string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if version != "" {
			w.Header().Set(compat.ApplicationVersionHeader, version)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	})
}

// TestCaptureReplayAbsenceFailing proves the replay comparison fails
// on each dimension it asserts: status, advertised version, and body
// are all compared against the recording, and a recording without a
// version fails before any answer is trusted.
func TestCaptureReplayAbsenceFailing(t *testing.T) {
	recorded := capture.Exchange{
		ID:        "replay-proof",
		Operation: "GET /api/v3/system/status",
		Request:   capture.Request{Method: "GET", Path: "/api/v3/system/status"},
		Response: capture.Response{
			Status: 200,
			Headers: map[string]string{
				compat.ApplicationVersionHeader: "3.0.1",
			},
			Body: `{"id":1}`,
		},
	}
	good := stubHandler(200, "3.0.1", `{"id":1}`)
	if err := capture.ReplayExchange(good, recorded, ""); err != nil {
		t.Fatalf("faithful replay rejected: %v", err)
	}
	for name, h := range map[string]http.Handler{
		"wrong status":    stubHandler(201, "3.0.1", `{"id":1}`),
		"wrong version":   stubHandler(200, "9.9.9", `{"id":1}`),
		"missing version": stubHandler(200, "", `{"id":1}`),
		"wrong body":      stubHandler(200, "3.0.1", `{"id":2}`),
	} {
		if err := capture.ReplayExchange(h, recorded, ""); err == nil {
			t.Errorf("%s: replay accepted", name)
		}
	}
	unversioned := recorded
	unversioned.Response.Headers = map[string]string{}
	if err := capture.ReplayExchange(good, unversioned, ""); err == nil {
		t.Error("exchange with no recorded version accepted")
	}
	// The recorded credential never travels: the marker is replaced
	// with the live credential the replay supplies.
	authed := recorded
	authed.Request.Headers = map[string]string{"Authorization": redact.Marker}
	seen := ""
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Get("Authorization")
		w.Header().Set(compat.ApplicationVersionHeader, "3.0.1")
		_, _ = w.Write([]byte(`{"id":1}`))
	})
	if err := capture.ReplayExchange(h, authed, "live-key"); err != nil {
		t.Fatal(err)
	}
	if seen != "Bearer live-key" {
		t.Errorf("replayed Authorization = %q, want the supplied credential", seen)
	}
}

// TestWireMatrixDocument proves the shipped matrix is exactly the
// finite manifest (one exchange per record, no drift either way) and
// that its provenance claims no captured consumer sets.
func TestWireMatrixDocument(t *testing.T) {
	svc, err := compat.NewService()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(shippedMatrix)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := capture.LoadMatrix(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := capture.ValidateMatrix(svc.Records(), doc); err != nil {
		t.Fatalf("shipped matrix drifted from the manifest: %v", err)
	}
	raw, err := os.ReadFile(shippedMatrixProvenance)
	if err != nil {
		t.Fatal(err)
	}
	var prov capture.MatrixProvenance
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&prov); err != nil {
		t.Fatal(err)
	}
	if err := prov.Validate(); err != nil {
		t.Fatalf("shipped matrix provenance invalid: %v", err)
	}
	// Drift in one expectation, or a dropped exchange, fails.
	drifted := doc
	drifted.Exchanges = append([]capture.MatrixExchange(nil), doc.Exchanges...)
	drifted.Exchanges[2].ExpectedStatus = 200
	if err := capture.ValidateMatrix(svc.Records(), drifted); err == nil {
		t.Error("matrix with a guessed success status accepted")
	}
	short := doc
	short.Exchanges = doc.Exchanges[:len(doc.Exchanges)-1]
	if err := capture.ValidateMatrix(svc.Records(), short); err == nil {
		t.Error("matrix missing one manifest operation accepted")
	}
}

// TestWireMatrixAssertAbsence proves the matrix comparison fails on
// a version the blocked record must not advertise and on any error
// code other than the recorded refusal.
func TestWireMatrixAssertAbsence(t *testing.T) {
	ex := capture.MatrixExchange{
		Family: "series-v3", Method: "GET", Path: "/api/v3/system/status",
		ResponseSchema: "system-status", RequiredRight: "read",
		ExpectedStatus: 503, ExpectedVersion: "", ExpectedError: "compat_wire_blocked",
	}
	body := []byte(`{"status":503,"title":"x","code":"compat_wire_blocked"}`)
	h := http.Header{}
	if err := capture.AssertMatrix(ex, 503, h, body); err != nil {
		t.Fatalf("recorded refusal rejected: %v", err)
	}
	h.Set(compat.ApplicationVersionHeader, "3.0.1")
	if err := capture.AssertMatrix(ex, 503, h, body); err == nil {
		t.Error("advertised version on a blocked record accepted")
	}
	h.Del(compat.ApplicationVersionHeader)
	other := []byte(`{"status":503,"code":"something_else"}`)
	if err := capture.AssertMatrix(ex, 503, h, other); err == nil {
		t.Error("unrecorded error code accepted")
	}
}
