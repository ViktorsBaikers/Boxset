package library

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// The closed movie filter/sort matrix. Every property names its canonical
// producer expression; a property whose producer has no admitted source yet
// (the external ratings/votes and the metadata facts no writer stores) uses a
// typed NULL expression, so its predicates evaluate SQL UNKNOWN — including
// negations — and its sorts place it last in both directions. Unknown is
// never rewritten as zero, false or empty.

var validCompareOps = map[string]bool{"eq": true, "neq": true, "gt": true, "gte": true, "lt": true, "lte": true}

var validStringOps = map[string]bool{"contains": true, "not-contains": true, "equal": true, "not-equal": true, "starts-with": true, "not-starts-with": true, "ends-with": true, "not-ends-with": true}

// Property kinds decide the operator whitelist and value validation.
const (
	propBool    = "bool"
	propString  = "string"
	propExact   = "exact"
	propInt     = "int"
	propRating  = "rating" // display units on the wire, milli fixed point in SQL
	propDate    = "date"
	propArrText = "array-text"
	propArrTag  = "array-tag" // value is a canonical tag id; the sort uses names
)

// filterProperty is one whitelisted property: its producer expression, or,
// for array properties, the known-guard and membership expressions.
type filterProperty struct {
	kind    string
	expr    string // scalar producer expression ("" for arrays)
	known   string // array known-guard expression (arrays only)
	member  string // array membership EXISTS body with one %s placeholder (arrays only)
	allowed []string
	max     float64 // rating display maximum (rating only)
}

var nullInt = "CAST(NULL AS INTEGER)"
var nullText = "CAST(NULL AS TEXT)"

func dateExpr(releaseType string) string {
	return fmt.Sprintf("(SELECT mr.release_date FROM movie_release mr WHERE mr.title_id = t.id AND mr.release_type = %q AND mr.moment = 'known')", releaseType)
}

// fileArray builds a file-backed named array property: known when the slot
// has any file (a named-array fact with no rows is unknown, not known-empty,
// because no producer wrote the array), member when a file carries the name.
func fileArray(column string) (known, member string) {
	known = fmt.Sprintf("EXISTS (SELECT 1 FROM file f WHERE f.slot_id = s.id AND f.%s <> '')", column)
	member = fmt.Sprintf("EXISTS (SELECT 1 FROM file f WHERE f.slot_id = s.id AND f.%s = %%s)", column)
	return known, member
}

func fileVector(column string) string {
	return fmt.Sprintf("(SELECT group_concat(nm, char(31)) FROM (SELECT f.%s AS nm FROM file f WHERE f.slot_id = s.id AND f.%s <> '' ORDER BY f.%s))", column, column, column)
}

// filterProperties is the exact 33-property movie matrix.
var filterProperties = map[string]filterProperty{
	"monitored":              {kind: propBool, expr: "s.monitored"},
	"title":                  {kind: propString, expr: "CASE WHEN t.name_unavailable_reason = '' THEN t.name END"},
	"quality-profile":        {kind: propString, expr: "s.profile"},
	"added":                  {kind: propInt, expr: "(SELECT min(mm.added_at) FROM movie_membership mm WHERE mm.title_id = t.id)"},
	"year":                   {kind: propInt, expr: "t.year"},
	"path":                   {kind: propString, expr: "(SELECT f.relative_path FROM file f WHERE f.slot_id = s.id ORDER BY f.id LIMIT 1)"},
	"size":                   {kind: propInt, expr: "s.size_bytes"},
	"genres":                 {kind: propArrText, known: nullInt, member: nullInt},
	"original-language":      {kind: propString, expr: nullText},
	"release-groups":         {kind: propArrText, known: fileArrayKnown("release_group"), member: fileArrayMember("release_group")},
	"certification":          {kind: propString, expr: nullText},
	"tags":                   {kind: propArrTag, known: "1", member: "EXISTS (SELECT 1 FROM library_tag lt WHERE lt.title_id = t.id AND lt.tag_id = %s)"},
	"release-status":         {kind: propExact, expr: nullText, allowed: []string{"tba", "announced", "in_cinemas", "released", "deleted", "unknown"}},
	"considered-available":   {kind: propBool, expr: nullInt},
	"minimum-availability":   {kind: propExact, expr: "(SELECT mp.minimum_availability FROM movie_policy mp WHERE mp.title_id = t.id)", allowed: []string{"announced", "in_cinemas", "released"}},
	"original-title":         {kind: propString, expr: nullText},
	"studio":                 {kind: propString, expr: nullText},
	"collection":             {kind: propString, expr: nullText},
	"cinemas":                {kind: propDate, expr: dateExpr("cinema")},
	"physical":               {kind: propDate, expr: dateExpr("physical")},
	"digital":                {kind: propDate, expr: dateExpr("digital")},
	"release-date":           {kind: propDate, expr: "(SELECT min(mr.release_date) FROM movie_release mr WHERE mr.title_id = t.id AND mr.moment = 'known')"},
	"runtime":                {kind: propInt, expr: nullInt},
	"file-qualities":         {kind: propArrText, known: fileArrayKnown("quality"), member: fileArrayMember("quality")},
	"keywords":               {kind: propArrText, known: nullInt, member: nullInt},
	"tmdb-rating":            {kind: propRating, expr: nullInt, max: 10},
	"imdb-rating":            {kind: propRating, expr: nullInt, max: 10},
	"rotten-tomatoes-rating": {kind: propRating, expr: nullInt, max: 100},
	"trakt-rating":           {kind: propRating, expr: nullInt, max: 10},
	"tmdb-votes":             {kind: propInt, expr: nullInt},
	"imdb-votes":             {kind: propInt, expr: nullInt},
	"trakt-votes":            {kind: propInt, expr: nullInt},
	"popularity":             {kind: propRating, expr: nullInt, max: math.MaxInt32},
}

// MovieFilterProperties lists the 33 property names in matrix order.
var MovieFilterProperties = []string{
	"monitored", "title", "quality-profile", "added", "year", "path", "size",
	"genres", "original-language", "release-groups", "certification", "tags",
	"release-status", "considered-available", "minimum-availability",
	"original-title", "studio", "collection", "cinemas", "physical", "digital",
	"release-date", "runtime", "file-qualities", "keywords", "tmdb-rating",
	"imdb-rating", "rotten-tomatoes-rating", "trakt-rating", "tmdb-votes",
	"imdb-votes", "trakt-votes", "popularity",
}

func fileArrayKnown(column string) string {
	known, _ := fileArray(column)
	return known
}

func fileArrayMember(column string) string {
	_, member := fileArray(column)
	return member
}

// --- Sorts -----------------------------------------------------------------

// sortSpec is one of the exact 26 movie sorts. expr is the sort key
// expression; expr2 is the status-bar secondary (verified on-disk count).
// kind is the cursor key type: "int", "text" or "status".
type sortSpec struct {
	expr  string
	expr2 string
	kind  string
}

var statusRankExpr = "CASE substr(r.spine, 1, 1) WHEN 'M' THEN 0 WHEN 'S' THEN 1 WHEN 'L' THEN 2 WHEN 'U' THEN 3 WHEN 'F' THEN 4 END"

var browseSorts = map[string]sortSpec{
	"monitored":              {expr: "s.monitored", kind: "int"},
	"title":                  {expr: "c.sort_key", kind: "title"},
	"studio":                 {expr: nullText, kind: "text"},
	"quality-profile":        {expr: "s.profile", kind: "text"},
	"added":                  {expr: filterProperties["added"].expr, kind: "int"},
	"year":                   {expr: "t.year", kind: "int"},
	"cinemas":                {expr: filterProperties["cinemas"].expr, kind: "text"},
	"digital":                {expr: filterProperties["digital"].expr, kind: "text"},
	"physical":               {expr: filterProperties["physical"].expr, kind: "text"},
	"release-date":           {expr: filterProperties["release-date"].expr, kind: "text"},
	"tmdb-rating":            {expr: nullInt, kind: "int"},
	"imdb-rating":            {expr: nullInt, kind: "int"},
	"rotten-tomatoes-rating": {expr: nullInt, kind: "int"},
	"trakt-rating":           {expr: nullInt, kind: "int"},
	"popularity":             {expr: nullInt, kind: "int"},
	"path":                   {expr: filterProperties["path"].expr, kind: "text"},
	"size":                   {expr: "s.size_bytes", kind: "int"},
	"certification":          {expr: nullText, kind: "text"},
	"original-title":         {expr: nullText, kind: "text"},
	"original-language":      {expr: nullText, kind: "text"},
	"tags":                   {expr: "COALESCE((SELECT group_concat(nm, char(31)) FROM (SELECT tg.name AS nm FROM library_tag lt JOIN tag tg ON tg.id = lt.tag_id WHERE lt.title_id = t.id ORDER BY tg.name)), '')", kind: "text"},
	"collection":             {expr: nullText, kind: "text"},
	"runtime":                {expr: nullInt, kind: "int"},
	"minimum-availability":   {expr: "CASE (SELECT mp.minimum_availability FROM movie_policy mp WHERE mp.title_id = t.id) WHEN 'announced' THEN 0 WHEN 'in_cinemas' THEN 1 WHEN 'released' THEN 2 END", kind: "int"},
	"status-bar":             {expr: statusRankExpr, expr2: "r.on_disk", kind: "status"},
	"release-groups":         {expr: "CASE WHEN " + fileArrayKnown("release_group") + " THEN COALESCE(" + fileVector("release_group") + ", '') END", kind: "text"},
}

// MovieSorts lists the exact 26 sorts: the 21 menu sorts, then the five
// header-only sorts.
var MovieSorts = []string{
	"monitored", "title", "studio", "quality-profile", "added", "year",
	"cinemas", "digital", "physical", "release-date", "tmdb-rating",
	"imdb-rating", "rotten-tomatoes-rating", "trakt-rating", "popularity",
	"path", "size", "certification", "original-title", "original-language", "tags",
	"collection", "runtime", "minimum-availability", "status-bar", "release-groups",
}

// --- Filter parsing ----------------------------------------------------------

const (
	maxFilterBytes      = 16 << 10
	maxFilterPredicates = 64
)

type filterPredicate struct {
	Property string          `json:"property"`
	Operator string          `json:"operator"`
	Value    json.RawMessage `json:"value"`
}

type filterDocument struct {
	Predicates []filterPredicate `json:"predicates"`
}

// parsedFilter is a validated filter: the canonical JSON the cursor binds
// plus the SQL fragment and its bound values.
type parsedFilter struct {
	canonical string
	where     string // "" or " AND (...)"
	args      []any
}

// parseFilter validates the bounded filter document and compiles it to one
// SQL fragment. bind returns the numbered placeholder for the next bound
// value; next starts at the first free placeholder index.
func parseFilter(raw string, next int) (parsedFilter, error) {
	if raw == "" {
		return parsedFilter{}, nil
	}
	if len(raw) > maxFilterBytes {
		return parsedFilter{}, invalid("filter", "must be at most 16384 bytes")
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(raw)))
	dec.DisallowUnknownFields()
	var doc filterDocument
	if err := dec.Decode(&doc); err != nil {
		return parsedFilter{}, invalid("filter", "must be a predicates document")
	}
	if len(doc.Predicates) < 1 || len(doc.Predicates) > maxFilterPredicates {
		return parsedFilter{}, invalid("filter", "must carry 1-64 predicates")
	}
	var frags []string
	var args []any
	bind := func(v any) string {
		args = append(args, v)
		return "?" + strconv.Itoa(next+len(args)-1)
	}
	for _, p := range doc.Predicates {
		sqlFrag, err := compilePredicate(p, bind)
		if err != nil {
			return parsedFilter{}, err
		}
		frags = append(frags, sqlFrag)
	}
	canonical, err := json.Marshal(docPredicates(doc))
	if err != nil {
		return parsedFilter{}, invalid("filter", "must be a predicates document")
	}
	return parsedFilter{
		canonical: string(canonical),
		where:     " AND (" + strings.Join(frags, " AND ") + ")",
		args:      args,
	}, nil
}

// docPredicates normalizes values so equivalent documents share a fingerprint.
func docPredicates(doc filterDocument) []filterPredicate {
	out := make([]filterPredicate, len(doc.Predicates))
	for i, p := range doc.Predicates {
		v := bytes.TrimSpace(p.Value)
		// Numbers canonicalize through float64 only for rating display
		// values; integers stay byte-exact after whitespace trim.
		out[i] = filterPredicate{Property: p.Property, Operator: p.Operator, Value: v}
	}
	return out
}

func compilePredicate(p filterPredicate, bind func(any) string) (string, error) {
	prop, ok := filterProperties[p.Property]
	if !ok {
		return "", invalid("filter", "unknown property")
	}
	switch prop.kind {
	case propBool:
		if p.Operator != "is" {
			return "", invalid("filter", "bool property takes only is")
		}
		var v bool
		if err := json.Unmarshal(p.Value, &v); err != nil {
			return "", invalid("filter", "bool value required")
		}
		bit := int64(0)
		if v {
			bit = 1
		}
		return prop.expr + " = " + bind(bit), nil
	case propInt:
		n, err := decodeInt(p.Value)
		if err != nil {
			return "", invalid("filter", "integer value required")
		}
		return compareOpValue(prop.expr, p.Operator, bind(n))
	case propRating:
		f, err := decodeFloat(p.Value)
		if err != nil || f < 0 || f > prop.max {
			return "", invalid("filter", "rating value out of display range")
		}
		milli := int64(math.Round(f * 1000))
		return compareOpValue(prop.expr, p.Operator, bind(milli))
	case propString:
		s, err := decodeString(p.Value)
		if err != nil || s == "" {
			return "", invalid("filter", "nonempty string value required")
		}
		return stringOpValue(prop.expr, p.Operator, bind(s))
	case propExact:
		s, err := decodeString(p.Value)
		if err != nil || !strings.Contains("\x00"+strings.Join(prop.allowed, "\x00")+"\x00", "\x00"+s+"\x00") {
			return "", invalid("filter", "value outside the exact set")
		}
		switch p.Operator {
		case "is":
			return prop.expr + " = " + bind(s), nil
		case "is-not":
			return "NOT (" + prop.expr + " = " + bind(s) + ")", nil
		}
		return "", invalid("filter", "exact property takes is/is-not")
	case propDate:
		return dateOp(prop.expr, p, bind)
	case propArrText, propArrTag:
		return arrayOp(p, prop, bind)
	}
	return "", invalid("filter", "unknown property kind")
}

func compareOpValue(expr, op, placeholder string) (string, error) {
	if !validCompareOps[op] {
		return "", invalid("filter", "numeric operator required")
	}
	return compareOp(expr, op, placeholder), nil
}

func stringOpValue(expr, op, placeholder string) (string, error) {
	if !validStringOps[op] {
		return "", invalid("filter", "string operator required")
	}
	return stringOp(expr, op, placeholder), nil
}

func compareOp(expr, op string, placeholder string) string {
	switch op {
	case "eq":
		return expr + " = " + placeholder
	case "neq":
		return "NOT (" + expr + " = " + placeholder + ")"
	case "gt":
		return expr + " > " + placeholder
	case "gte":
		return expr + " >= " + placeholder
	case "lt":
		return expr + " < " + placeholder
	case "lte":
		return expr + " <= " + placeholder
	}
	return ""
}

func stringOp(expr, op string, placeholder string) string {
	switch op {
	case "contains":
		return "instr(" + expr + ", " + placeholder + ") > 0"
	case "not-contains":
		return "NOT (instr(" + expr + ", " + placeholder + ") > 0)"
	case "equal":
		return expr + " = " + placeholder
	case "not-equal":
		return "NOT (" + expr + " = " + placeholder + ")"
	case "starts-with":
		return "substr(" + expr + ", 1, length(" + placeholder + ")) = " + placeholder
	case "not-starts-with":
		return "NOT (substr(" + expr + ", 1, length(" + placeholder + ")) = " + placeholder + ")"
	case "ends-with":
		return "substr(" + expr + ", -length(" + placeholder + ")) = " + placeholder
	case "not-ends-with":
		return "NOT (substr(" + expr + ", -length(" + placeholder + ")) = " + placeholder + ")"
	}
	return ""
}

func dateOp(expr string, p filterPredicate, bind func(any) string) (string, error) {
	switch p.Operator {
	case "before", "after":
		s, err := decodeString(p.Value)
		if err != nil {
			return "", invalid("filter", "date value required")
		}
		if _, err := time.Parse("2006-01-02", s); err != nil {
			return "", invalid("filter", "date must be YYYY-MM-DD")
		}
		cmp := "<"
		if p.Operator == "after" {
			cmp = ">"
		}
		return expr + " " + cmp + " " + bind(s), nil
	case "in-last", "not-in-last", "in-next", "not-in-next":
		n, err := decodeInt(p.Value)
		if err != nil || n < 0 || n > 36500 {
			return "", invalid("filter", "day count required")
		}
		ph := bind(n)
		var frag string
		if strings.HasSuffix(p.Operator, "last") {
			frag = expr + " >= date('now', '-' || " + ph + " || ' days') AND " + expr + " <= date('now')"
		} else {
			frag = expr + " >= date('now') AND " + expr + " <= date('now', '+' || " + ph + " || ' days')"
		}
		if strings.HasPrefix(p.Operator, "not-") {
			return "NOT (" + frag + ")", nil
		}
		return frag, nil
	}
	return "", invalid("filter", "date operator required")
}

func arrayOp(p filterPredicate, prop filterProperty, bind func(any) string) (string, error) {
	if prop.member == "" {
		return "", invalid("filter", "array property has no source")
	}
	if p.Operator != "contains" && p.Operator != "does-not-contain" {
		return "", invalid("filter", "array property takes contains/does-not-contain")
	}
	var ph string
	if prop.kind == propArrTag {
		n, err := decodeInt(p.Value)
		if err != nil || n < 1 {
			return "", invalid("filter", "tag id value required")
		}
		ph = bind(n)
	} else {
		s, err := decodeString(p.Value)
		if err != nil || s == "" {
			return "", invalid("filter", "nonempty string value required")
		}
		ph = bind(s)
	}
	member := prop.member
	if strings.Contains(member, "%s") {
		member = fmt.Sprintf(member, ph)
	}
	if p.Operator == "contains" {
		return "(" + prop.known + ") AND " + member, nil
	}
	return "(" + prop.known + ") AND NOT " + member, nil
}

func decodeInt(raw json.RawMessage) (int64, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return 0, err
	}
	num, ok := v.(json.Number)
	if !ok {
		return 0, fmt.Errorf("not a number")
	}
	return num.Int64()
}

func decodeFloat(raw json.RawMessage) (float64, error) {
	var f float64
	if err := json.Unmarshal(raw, &f); err != nil {
		return 0, err
	}
	return f, nil
}

func decodeString(raw json.RawMessage) (string, error) {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", err
	}
	return s, nil
}

// sortValueString renders one scanned sort key for the cursor.
func sortValueString(v any) (string, bool) {
	switch t := v.(type) {
	case nil:
		return "", true
	case int64:
		return strconv.FormatInt(t, 10), false
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64), false
	case string:
		return t, false
	case []byte:
		return string(t), false
	}
	return fmt.Sprint(v), false
}

// decodeSortKey parses a cursor key back to the typed value its sort binds.
func decodeSortKey(spec sortSpec, key string) (any, error) {
	switch spec.kind {
	case "int":
		n, err := strconv.ParseInt(key, 10, 64)
		if err != nil {
			return nil, errCursorInvalid
		}
		return n, nil
	case "status":
		rank, rest, ok := strings.Cut(key, ":")
		if !ok {
			return nil, errCursorInvalid
		}
		r, err1 := strconv.ParseInt(rank, 10, 64)
		o, err2 := strconv.ParseInt(rest, 10, 64)
		if err1 != nil || err2 != nil {
			return nil, errCursorInvalid
		}
		return []any{r, o}, nil
	default:
		return key, nil
	}
}
