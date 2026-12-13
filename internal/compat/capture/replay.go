package capture

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"

	"github.com/ViktorsBaikers/Boxset/internal/compat"
	"github.com/ViktorsBaikers/Boxset/internal/redact"
)

// Request is one recorded request: exact method and path, the query
// as recorded, and the scrubbed body and headers.
type Request struct {
	Method  string            `json:"method"`
	Path    string            `json:"path"`
	Query   string            `json:"query,omitempty"`
	Body    string            `json:"body,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

// Response is one recorded answer: exact status, the recorded
// headers, and the scrubbed body.
type Response struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    string            `json:"body,omitempty"`
}

// Exchange is one recorded wire exchange. Operation restates the
// request line so a reader can see the asserted operation without
// opening the request object.
type Exchange struct {
	ID        string   `json:"id"`
	Operation string   `json:"operation"`
	Request   Request  `json:"request"`
	Response  Response `json:"response"`
}

var exchangeMethods = map[string]bool{
	http.MethodGet: true, http.MethodHead: true, http.MethodPost: true,
	http.MethodPut: true, http.MethodPatch: true, http.MethodDelete: true,
}

// Validate reports whether the exchange is whole: a named operation
// matching its request line, a sane method and path, and a recorded
// status.
func (e Exchange) Validate() error {
	if e.ID == "" {
		return fmt.Errorf("capture exchange: no id")
	}
	if !exchangeMethods[e.Request.Method] {
		return fmt.Errorf("capture exchange %q: method %q", e.ID, e.Request.Method)
	}
	if !strings.HasPrefix(e.Request.Path, "/") || strings.Contains(e.Request.Path, "?") {
		return fmt.Errorf("capture exchange %q: path %q", e.ID, e.Request.Path)
	}
	if want := e.Request.Method + " " + e.Request.Path; e.Operation != want {
		return fmt.Errorf("capture exchange %q: operation %q, want %q", e.ID, e.Operation, want)
	}
	if e.Response.Status < 100 || e.Response.Status > 599 {
		return fmt.Errorf("capture exchange %q: status %d", e.ID, e.Response.Status)
	}
	return nil
}

// BuildRequest rebuilds the recorded request for replay against a
// handler. The scrub marker in the query or a secret header is
// replaced with credential, the live key the replay supplies; no
// recorded secret is ever needed or read.
func BuildRequest(e Exchange, credential string) *http.Request {
	target := e.Path()
	if e.Request.Query != "" {
		q := strings.ReplaceAll(e.Request.Query, redact.Marker, credential)
		q = strings.ReplaceAll(q, url.QueryEscape(redact.Marker), url.QueryEscape(credential))
		target += "?" + q
	}
	var body io.Reader
	if e.Request.Body != "" {
		body = strings.NewReader(e.Request.Body)
	}
	req := httptest.NewRequest(e.Request.Method, target, body)
	for name, value := range e.Request.Headers {
		v := value
		if redact.SecretKey(name) {
			switch {
			case v == redact.Marker && strings.EqualFold(name, "Authorization") && credential != "":
				v = "Bearer " + credential
			default:
				v = strings.ReplaceAll(v, redact.Marker, credential)
			}
		}
		req.Header.Set(name, v)
	}
	return req
}

// Path returns the recorded request path.
func (e Exchange) Path() string { return e.Request.Path }

// AssertExchange is the absence-failing comparison of a live answer
// against one recorded exchange: exact status, every recorded header
// present with its recorded value (X-Application-Version is required
// to be recorded at all), and the recorded body equal, semantically
// when both sides are JSON.
func AssertExchange(e Exchange, status int, header http.Header, body []byte) error {
	if err := e.Validate(); err != nil {
		return err
	}
	if status != e.Response.Status {
		return fmt.Errorf("capture exchange %q: status %d, recorded %d", e.ID, status, e.Response.Status)
	}
	version := compat.ApplicationVersionHeader
	recorded, ok := e.Response.Headers[version]
	if !ok || recorded == "" {
		return fmt.Errorf("capture exchange %q: no %s recorded", e.ID, version)
	}
	if got := header.Get(version); got != recorded {
		return fmt.Errorf("capture exchange %q: %s %q, recorded %q", e.ID, version, got, recorded)
	}
	for name, want := range e.Response.Headers {
		if strings.EqualFold(name, version) {
			continue
		}
		if got := header.Get(name); got != want {
			return fmt.Errorf("capture exchange %q: header %s %q, recorded %q", e.ID, name, got, want)
		}
	}
	if e.Response.Body != "" && !bodyEqual(e.Response.Body, body) {
		return fmt.Errorf("capture exchange %q: body differs from the recording", e.ID)
	}
	return nil
}

func bodyEqual(recorded string, got []byte) bool {
	var want, have any
	if json.Unmarshal([]byte(recorded), &want) == nil && json.Unmarshal(got, &have) == nil {
		return reflect.DeepEqual(want, have)
	}
	return strings.TrimSpace(recorded) == strings.TrimSpace(string(got))
}

// ReplayExchange replays one recorded exchange against h and asserts
// the answer. There is no network path: the handler is the server.
func ReplayExchange(h http.Handler, e Exchange, credential string) error {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, BuildRequest(e, credential))
	return AssertExchange(e, rec.Code, rec.Header(), rec.Body.Bytes())
}

// MatrixExchange is one finite wire-matrix expectation: the exact
// operation from the manifest and the exact answer the current
// dispatch must give it.
type MatrixExchange struct {
	Family          string `json:"family"`
	Method          string `json:"method"`
	Path            string `json:"path"`
	RequestBody     string `json:"requestBody,omitempty"`
	ResponseSchema  string `json:"responseSchema"`
	RequiredRight   string `json:"requiredRight"`
	ExpectedStatus  int    `json:"expectedStatus"`
	ExpectedVersion string `json:"expectedVersion"`
	ExpectedError   string `json:"expectedError"`
}

// MatrixDocument is the shipped wire-matrix file.
type MatrixDocument struct {
	Schema    int              `json:"schema"`
	Exchanges []MatrixExchange `json:"exchanges"`
}

// LoadMatrix strictly reads one wire-matrix document.
func LoadMatrix(data []byte) (MatrixDocument, error) {
	var doc MatrixDocument
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return MatrixDocument{}, fmt.Errorf("wire matrix: %w", err)
	}
	if dec.More() {
		return MatrixDocument{}, fmt.Errorf("wire matrix: trailing data")
	}
	if doc.Schema != Schema {
		return MatrixDocument{}, fmt.Errorf("wire matrix: schema %d, want %d", doc.Schema, Schema)
	}
	return doc, nil
}

// ValidateMatrix proves the matrix is exactly the finite manifest:
// one exchange per record with matching schema, right, and version,
// and expectations that follow the record's dispatchability. A
// blocked record (no settled advertised version) must expect the
// fail-closed refusal; a dispatchable record must expect one of its
// recorded statuses. Drift in either direction fails.
func ValidateMatrix(records []compat.Record, doc MatrixDocument) error {
	if doc.Schema != Schema {
		return fmt.Errorf("wire matrix: schema %d, want %d", doc.Schema, Schema)
	}
	if len(doc.Exchanges) != len(records) {
		return fmt.Errorf("wire matrix: %d exchanges for %d manifest records", len(doc.Exchanges), len(records))
	}
	byKey := map[string]compat.Record{}
	for _, rec := range records {
		byKey[matrixKey(rec.Family, rec.Method, rec.Path)] = rec
	}
	seen := map[string]bool{}
	for _, ex := range doc.Exchanges {
		key := matrixKey(ex.Family, ex.Method, ex.Path)
		rec, ok := byKey[key]
		if !ok {
			return fmt.Errorf("wire matrix: %s %s %s is in no manifest record", ex.Family, ex.Method, ex.Path)
		}
		if seen[key] {
			return fmt.Errorf("wire matrix: %s %s %s repeats", ex.Family, ex.Method, ex.Path)
		}
		seen[key] = true
		op := ex.Method + " " + ex.Path
		if ex.ResponseSchema != rec.ResponseSchema {
			return fmt.Errorf("wire matrix %s: schema %q, manifest %q", op, ex.ResponseSchema, rec.ResponseSchema)
		}
		if ex.RequiredRight != rec.RequiredRight {
			return fmt.Errorf("wire matrix %s: right %q, manifest %q", op, ex.RequiredRight, rec.RequiredRight)
		}
		if ex.ExpectedVersion != rec.AdvertisedVersion {
			return fmt.Errorf("wire matrix %s: version %q, manifest %q", op, ex.ExpectedVersion, rec.AdvertisedVersion)
		}
		if ex.Method != http.MethodGet && ex.Method != http.MethodHead && ex.RequestBody == "" {
			return fmt.Errorf("wire matrix %s: no recorded request body", op)
		}
		if rec.Dispatchable() {
			if !containsStatus(rec.Statuses, ex.ExpectedStatus) {
				return fmt.Errorf("wire matrix %s: status %d in none of the manifest statuses", op, ex.ExpectedStatus)
			}
		} else if ex.ExpectedStatus != http.StatusServiceUnavailable || ex.ExpectedError != "compat_wire_blocked" {
			return fmt.Errorf("wire matrix %s: blocked record expects %d %q, want the fail-closed refusal", op, ex.ExpectedStatus, ex.ExpectedError)
		}
	}
	for key := range byKey {
		if !seen[key] {
			return fmt.Errorf("wire matrix: manifest record %s has no exchange", key)
		}
	}
	return nil
}

func matrixKey(family, method, path string) string {
	return family + " " + method + " " + path
}

func containsStatus(statuses []int, want int) bool {
	for _, s := range statuses {
		if s == want {
			return true
		}
	}
	return false
}

// AssertMatrix is the absence-failing comparison for one matrix
// exchange: exact status, exact advertised version (absent while the
// record is blocked), and the exact recorded error code when one is
// expected.
func AssertMatrix(ex MatrixExchange, status int, header http.Header, body []byte) error {
	op := ex.Family + " " + ex.Method + " " + ex.Path
	if status != ex.ExpectedStatus {
		return fmt.Errorf("wire matrix %s: status %d, want %d", op, status, ex.ExpectedStatus)
	}
	if got := header.Get(compat.ApplicationVersionHeader); got != ex.ExpectedVersion {
		return fmt.Errorf("wire matrix %s: %s %q, want %q", op, compat.ApplicationVersionHeader, got, ex.ExpectedVersion)
	}
	if ex.ExpectedError != "" {
		var p struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(body, &p); err != nil {
			return fmt.Errorf("wire matrix %s: error body %q: %w", op, body, err)
		}
		if p.Code != ex.ExpectedError {
			return fmt.Errorf("wire matrix %s: error code %q, want %q", op, p.Code, ex.ExpectedError)
		}
	}
	return nil
}

// ReplayMatrix replays every matrix exchange against h. requestFor
// builds each request (the caller supplies current authority); the
// first mismatch fails the replay.
func ReplayMatrix(h http.Handler, doc MatrixDocument, requestFor func(MatrixExchange) *http.Request) error {
	for _, ex := range doc.Exchanges {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, requestFor(ex))
		if err := AssertMatrix(ex, rec.Code, rec.Header(), rec.Body.Bytes()); err != nil {
			return err
		}
	}
	return nil
}
