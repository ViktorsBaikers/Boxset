package compat

// Route is one exact method+path registration. Series-v3 and movie-v3
// records share a path (the persona is resolved from authority, not
// from the URL), so families join onto one route.
type Route struct {
	Method   string
	Path     string
	Families []string
	Records  []Record
}

// Pattern is the ServeMux registration for the route.
func (r Route) Pattern() string { return r.Method + " " + r.Path }

// Routes joins manifest records onto exact routes: every record
// resolves to exactly one route, and every route carries every record
// that resolved to it.
func Routes(records []Record) []Route {
	var out []Route
	index := map[string]int{}
	for _, rec := range records {
		key := rec.Pattern()
		i, ok := index[key]
		if !ok {
			index[key] = len(out)
			out = append(out, Route{Method: rec.Method, Path: rec.Path})
			i = len(out) - 1
		}
		out[i].Records = append(out[i].Records, rec)
		out[i].Families = append(out[i].Families, rec.Family)
	}
	for i := range out {
		out[i].Families = sortedUnique(out[i].Families)
	}
	return out
}
