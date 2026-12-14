package onboarding

import (
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
)

// ErrRouteNotFound is the exact-root refusal: the named root id is not in
// the configured registry. It is never an empty inventory.
var ErrRouteNotFound = errors.New("onboarding: route root not found")

// RouteFreshnessWindow bounds how long a cached root observation may be
// read as current. Older evidence stays visible as stale, never current.
const RouteFreshnessWindow = 15 * time.Minute

// RouteCapability is one actual folder route's current capability facts,
// projected from the producer's cached root observation. Every fact stays
// independent: a read-only route is partial, a changed root is stale and an
// unobserved root is unknown — none of them certifies as current, and no
// connection-style success is invented from another fact.
type RouteCapability struct {
	RootID           string     `json:"rootId"`
	Revision         int64      `json:"revision"`
	ObservedRevision int64      `json:"observedRevision"`
	ObservedAt       *time.Time `json:"observedAt,omitempty"`
	State            string     `json:"state"`
	Capability       Capability `json:"capability"`
	Writable         bool       `json:"writable"`
	Hardlink         string     `json:"hardlink"`
	BinRename        string     `json:"binRename"`
	Case             string     `json:"case"`
	Normalize        string     `json:"normalize"`
	InodeStable      bool       `json:"inodeStable"`
	Reasons          []Reason   `json:"reasons,omitempty"`
}

// ProjectRoute converts one cached producer observation into route
// capability facts. It never probes: a missing observation stays unknown,
// so reading route evidence mutates nothing. currentRevision is the
// registry revision read at the same instant as the observation.
func ProjectRoute(obs fileplace.RootObservation, observed bool, currentRevision int64, now time.Time) RouteCapability {
	out := RouteCapability{
		RootID: string(obs.ID), Revision: currentRevision,
		State: "unknown", Capability: CapabilityUnknown,
		Hardlink: "unknown", BinRename: "unknown", Case: "unknown", Normalize: "unknown",
	}
	if !observed {
		out.Reasons = []Reason{{Code: "route_unobserved"}}
		return out
	}
	out.RootID = string(obs.ID)
	out.ObservedRevision = obs.Revision
	if !obs.ObservedAt.IsZero() {
		at := obs.ObservedAt.UTC()
		out.ObservedAt = &at
	}
	out.State = obs.State
	out.Writable = obs.Writable
	out.Hardlink = obs.Hardlink
	out.BinRename = obs.BinRename
	out.Case = obs.Case
	out.Normalize = obs.Normalize
	out.InodeStable = obs.InodeStable
	if obs.Evidence != "" {
		out.Reasons = append(out.Reasons, Reason{Code: "route_residual", Params: []string{obs.Evidence}})
	}
	switch {
	case obs.Revision != currentRevision:
		out.Capability = CapabilityStale
		out.Reasons = append(out.Reasons, Reason{Code: "route_revision"})
	case obs.State == "unavailable" || obs.State == "":
		out.State = "unavailable"
		out.Capability = CapabilityFailed
		out.Reasons = append(out.Reasons, Reason{Code: "route_unavailable"})
	case obs.State == "read_only" || !obs.Writable:
		out.Capability = CapabilityPartial
		out.Reasons = append(out.Reasons, Reason{Code: "route_read_only"})
	case obs.ObservedAt.IsZero() || now.Sub(obs.ObservedAt) < 0 || now.Sub(obs.ObservedAt) > RouteFreshnessWindow:
		out.Capability = CapabilityStale
		out.Reasons = append(out.Reasons, Reason{Code: "route_stale"})
	default:
		out.Capability = CapabilityCurrent
	}
	return out
}

// RootRelation classifies two configured root paths.
type RootRelation string

const (
	RootRelationEqual           RootRelation = "equal"
	RootRelationNested          RootRelation = "nested"
	RootRelationPrefixCollision RootRelation = "prefix_collision"
	RootRelationUnrelated       RootRelation = "unrelated"
	RootRelationInvalid         RootRelation = "invalid"
)

// ClassifyRoots compares two absolute root paths by path segment, never by
// string prefix: "/media2" is not inside "/media", while "/media/movies"
// is nested under it. Either nesting direction reports nested.
func ClassifyRoots(a, b string) RootRelation {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if !filepath.IsAbs(ca) || !filepath.IsAbs(cb) {
		return RootRelationInvalid
	}
	if ca == cb {
		return RootRelationEqual
	}
	sa, sb := segments(ca), segments(cb)
	if isPrefixSegments(sa, sb) || isPrefixSegments(sb, sa) {
		return RootRelationNested
	}
	if strings.HasPrefix(ca, cb) || strings.HasPrefix(cb, ca) {
		return RootRelationPrefixCollision
	}
	return RootRelationUnrelated
}

func segments(p string) []string {
	return strings.FieldsFunc(strings.TrimPrefix(p, string(filepath.Separator)), func(r rune) bool {
		return r == filepath.Separator
	})
}

func isPrefixSegments(prefix, full []string) bool {
	if len(prefix) >= len(full) {
		return false
	}
	for i, s := range prefix {
		if full[i] != s {
			return false
		}
	}
	return true
}

// SameMountIdentity reports whether two path reports name the same
// directory identity (one mount spelled two ways). A zero device or inode
// is unknown evidence and never an alias.
func SameMountIdentity(devA, inoA, devB, inoB uint64) bool {
	return devA != 0 && inoA != 0 && devA == devB && inoA == inoB
}

// RouteDiagnostic seams owned by this slice (test-plan B-ONE). Later
// slices append their own seams to the same table; ids never alias.
var routeDiagnosticSeams = []string{
	"M14.route_policy.route_authority",
	"M14.route_policy.route_revision",
	"M14.route_policy.route_projection",
	"M14.route_policy.route_residual",
	"M14.route_policy.capacity_projection",
	"M14.route_policy.capacity_stale",
}

// RouteDiagnosticIDs returns the owned diagnostic seam ids in table order.
func RouteDiagnosticIDs() []string {
	return append([]string(nil), routeDiagnosticSeams...)
}

// RouteDiagnostic validates one seam id against the owned table.
func RouteDiagnostic(id string) (string, bool) {
	for _, s := range routeDiagnosticSeams {
		if id == s {
			return s, true
		}
	}
	return "", false
}
