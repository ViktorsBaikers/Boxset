package compat

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
)

//go:embed proof/reasons.json
var reasonsJSON []byte

// Reason is one finite one-shot decision code and the boundary that
// emits it. Later slices append; a code is never reused for another
// boundary.
type Reason struct {
	Code     string `json:"code"`
	Boundary string `json:"boundary"`
}

var reasonCode = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// Reasons parses the embedded reason registry skeleton.
func Reasons() ([]Reason, error) {
	var doc struct {
		Reasons []Reason `json:"reasons"`
	}
	if err := json.Unmarshal(reasonsJSON, &doc); err != nil {
		return nil, fmt.Errorf("compat reasons: %w", err)
	}
	if err := ValidateReasons(doc.Reasons); err != nil {
		return nil, err
	}
	return doc.Reasons, nil
}

// ValidateReasons enforces unique, well-formed reason codes, each
// naming the boundary that emits it.
func ValidateReasons(reasons []Reason) error {
	if len(reasons) == 0 {
		return fmt.Errorf("compat reasons: no reasons recorded")
	}
	seen := map[string]bool{}
	for _, r := range reasons {
		if !reasonCode.MatchString(r.Code) {
			return fmt.Errorf("compat reasons: malformed code %q", r.Code)
		}
		if r.Boundary == "" {
			return fmt.Errorf("compat reasons: %q names no boundary", r.Code)
		}
		if seen[r.Code] {
			return fmt.Errorf("compat reasons: duplicate code %q", r.Code)
		}
		seen[r.Code] = true
	}
	return nil
}
