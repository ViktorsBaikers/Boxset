// Package compat is the compatibility wire adapter: a finite,
// source-bound manifest of versioned operations translated onto the
// canonical domain services. Nothing here guesses a DTO, status or
// advertised version that the manifest does not record; a record with
// no advertised version is classified but never dispatched (HZN-001).
package compat

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

//go:embed wire/manifest.json
var manifestJSON []byte

// ApplicationVersionHeader is the one version header every dispatched
// compatibility response carries. Its value is the record's advertised
// version; blocked records have none and are never dispatched.
const ApplicationVersionHeader = "X-Application-Version"

// Record is one finite manifest entry: one family operation at one
// exact method and path template.
type Record struct {
	Family            string `json:"family"`
	Method            string `json:"method"`
	Path              string `json:"path"`
	Statuses          []int  `json:"statuses"`
	ErrorClass        string `json:"errorClass"`
	AdvertisedVersion string `json:"advertisedVersion"`
	RequestSchema     string `json:"requestSchema"`
	ResponseSchema    string `json:"responseSchema"`
	RequiredRight     string `json:"requiredRight"`
	Effectful         bool   `json:"effectful"`
	Collection        bool   `json:"collection"`
	QuerySecret       bool   `json:"querySecret"`
	SourceFact        string `json:"sourceFact"`
}

// Dispatchable reports whether the record may be served: a record
// without a settled advertised version (HZN-001/F23 open) is
// classified for ingress only and refuses dispatch.
func (r Record) Dispatchable() bool { return r.AdvertisedVersion != "" }

// Pattern is the ServeMux registration for the record.
func (r Record) Pattern() string { return r.Method + " " + r.Path }

var (
	families = map[string]bool{"series-v3": true, "movie-v3": true}
	rights   = map[string]bool{"": true, "read": true, "write": true, "indexer-admin": true, "admin": true}
	methods  = map[string]bool{
		http.MethodGet: true, http.MethodHead: true, http.MethodPost: true,
		http.MethodPut: true, http.MethodPatch: true, http.MethodDelete: true,
	}
)

// Manifest parses the embedded finite manifest.
func Manifest() ([]Record, error) {
	var doc struct {
		Records []Record `json:"records"`
	}
	if err := json.Unmarshal(manifestJSON, &doc); err != nil {
		return nil, fmt.Errorf("compat manifest: %w", err)
	}
	if err := ValidateRecords(doc.Records); err != nil {
		return nil, err
	}
	return doc.Records, nil
}

// ValidateRecords enforces the finite-manifest invariants: known
// family/method/right, sane path and status set, a source fact per
// record, and exactly one record per family+method+path.
func ValidateRecords(records []Record) error {
	if len(records) == 0 {
		return fmt.Errorf("compat manifest: no records")
	}
	seen := map[string]bool{}
	for i, r := range records {
		where := fmt.Sprintf("compat manifest record %d (%s %s)", i, r.Method, r.Path)
		if !families[r.Family] {
			return fmt.Errorf("%s: unknown family %q", where, r.Family)
		}
		if !methods[r.Method] {
			return fmt.Errorf("%s: unknown method %q", where, r.Method)
		}
		if !rights[r.RequiredRight] {
			return fmt.Errorf("%s: unknown required right %q", where, r.RequiredRight)
		}
		if err := validatePath(r.Path); err != nil {
			return fmt.Errorf("%s: %w", where, err)
		}
		if len(r.Statuses) == 0 {
			return fmt.Errorf("%s: no statuses recorded", where)
		}
		for j, s := range r.Statuses {
			if s < 100 || s > 599 {
				return fmt.Errorf("%s: status %d out of range", where, s)
			}
			if j > 0 && s <= r.Statuses[j-1] {
				return fmt.Errorf("%s: statuses not strictly increasing", where)
			}
		}
		if r.AdvertisedVersion != "" {
			if err := validateVersion(r.AdvertisedVersion); err != nil {
				return fmt.Errorf("%s: %w", where, err)
			}
		}
		if r.SourceFact == "" {
			return fmt.Errorf("%s: no source fact recorded; statuses and shapes are never guessed", where)
		}
		key := r.Family + " " + r.Pattern()
		if seen[key] {
			return fmt.Errorf("%s: duplicate record for %q", where, key)
		}
		seen[key] = true
	}
	return nil
}

func validatePath(path string) error {
	if path != "/api" && !strings.HasPrefix(path, "/api/") && !strings.HasPrefix(path, "/signalr/") {
		return fmt.Errorf("path %q is outside the compatibility prefixes", path)
	}
	if strings.Contains(path, "//") || strings.HasSuffix(path, "/") && path != "/" {
		return fmt.Errorf("path %q has an empty segment", path)
	}
	for _, seg := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		if seg == "" {
			return fmt.Errorf("path %q has an empty segment", path)
		}
		if strings.HasPrefix(seg, "{") && !strings.HasSuffix(seg, "}") {
			return fmt.Errorf("path %q has an unbalanced parameter segment", path)
		}
	}
	return nil
}

func validateVersion(v string) error {
	for part := range strings.SplitSeq(v, ".") {
		if part == "" {
			return fmt.Errorf("advertised version %q is not numeric dotted", v)
		}
		if _, err := strconv.Atoi(part); err != nil {
			return fmt.Errorf("advertised version %q is not numeric dotted", v)
		}
	}
	return nil
}

// Match reports whether method+path exactly matches the record's
// template. Matching is case-sensitive; a {param} segment matches one
// non-empty segment. Persona/family resolution is authority's job.
func (r Record) Match(method, path string) (map[string]string, bool) {
	if method != r.Method {
		return nil, false
	}
	want := strings.Split(strings.TrimPrefix(r.Path, "/"), "/")
	got := strings.Split(strings.TrimPrefix(path, "/"), "/")
	if len(want) != len(got) {
		return nil, false
	}
	params := map[string]string{}
	for i, seg := range want {
		if strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") {
			if got[i] == "" {
				return nil, false
			}
			params[strings.TrimSuffix(strings.TrimPrefix(seg, "{"), "}")] = got[i]
			continue
		}
		if seg != got[i] {
			return nil, false
		}
	}
	return params, true
}

// Resolve returns every record whose exact method+path matches, in
// manifest order. Unknown compatibility paths resolve to nothing and
// never fall through to the SPA.
func Resolve(records []Record, method, path string) []Record {
	var out []Record
	for _, r := range records {
		if _, ok := r.Match(method, path); ok {
			out = append(out, r)
		}
	}
	return out
}

func sortedUnique(in []string) []string {
	out := slices.Clone(in)
	slices.Sort(out)
	return slices.Compact(out)
}
