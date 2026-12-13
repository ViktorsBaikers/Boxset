package api_test

// The household request frame in the generated contract: EventRequest is a
// registered component of the events stream's one-of, carrying only the
// request id and revision a linked reader invalidates against — no status,
// identity or count a foreign reader could shape a page from.

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/api"
)

func TestHouseholdEventContract(t *testing.T) {
	doc, err := api.Document()
	if err != nil {
		t.Fatalf("document: %v", err)
	}
	var root struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]json.RawMessage `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
		Paths map[string]struct {
			Get struct {
				Responses map[string]struct {
					Content map[string]struct {
						Schema struct {
							OneOf []struct {
								Ref string `json:"$ref"`
							} `json:"oneOf"`
						} `json:"schema"`
					} `json:"content"`
				} `json:"responses"`
			} `json:"get"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(doc, &root); err != nil {
		t.Fatalf("document json: %v", err)
	}
	schema, ok := root.Components.Schemas["EventRequest"]
	if !ok {
		t.Fatal("EventRequest is not a registered component")
	}
	for _, field := range []string{"requestId", "revision"} {
		if _, ok := schema.Properties[field]; !ok {
			t.Fatalf("EventRequest.%s missing", field)
		}
	}
	for _, leaked := range []string{"status", "createdBy", "ownerId", "count", "scopeText"} {
		if _, ok := schema.Properties[leaked]; ok {
			t.Fatalf("EventRequest leaks private field %q", leaked)
		}
	}
	found := false
	for _, ref := range root.Paths["/api/v1/events"].Get.Responses["200"].Content["text/event-stream"].Schema.OneOf {
		if strings.HasSuffix(ref.Ref, "/EventRequest") {
			found = true
		}
	}
	if !found {
		t.Fatal("events stream one-of does not carry EventRequest")
	}
	// The payload value itself marshals to exactly the hint fields.
	payload, err := json.Marshal(api.EventRequest{RequestID: 9, Revision: 2})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if string(payload) != `{"requestId":9,"revision":2}` {
		t.Fatalf("payload = %s", payload)
	}
}
