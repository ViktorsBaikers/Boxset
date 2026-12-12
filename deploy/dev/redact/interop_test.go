package main

import (
	"strings"
	"testing"
)

// The interop diagnostic vocabulary (m12.*) is a foreign protocol to this
// native retainer: its boundary ids must never resolve as native leaves,
// and a hostile secret-bearing reason must redact to the fixed code. This
// pins that the two protocols cannot be aliased into one another.
func TestInteropRetentionForeignBoundariesRefused(t *testing.T) {
	for _, id := range []string{
		"m12.retention.prepare",
		"m12.source.read",
		"m12.source.decode",
		"m12.retention.terminal",
		"m12.cleanup",
		"m12.remote.send",
		"m12.remote.observe",
		"m12.sync.audit",
		"m12.sync.write",
	} {
		if _, ok := retainNativeMap(id); ok {
			t.Fatalf("interop boundary %q resolved as a native retention leaf", id)
		}
		if _, ok := lookupRetention(id); ok {
			t.Fatalf("interop boundary %q found in the native retention index", id)
		}
	}
	// Collision mutant: aliasing the two remote seams onto one native leaf
	// is impossible through this map because neither resolves at all.
	if a, okA := retainNativeMap("m12.remote.send"); okA || a.id != "" {
		t.Fatalf("remote.send alias resolved unexpectedly: %v %v", a, okA)
	}
	const secret = "s3cr3t-sentinel-value"
	raw := "GET http://user:" + secret + "@127.0.0.1/api?api_key=" + secret
	got := safeRetainReason(raw, []string{secret})
	if strings.Contains(got, secret) || strings.Contains(got, "api_key") {
		t.Fatalf("safeRetainReason leaked input: %q", got)
	}
	if got != "redacted" && !validRetainReason(got) {
		t.Fatalf("safeRetainReason returned an unsafe token: %q", got)
	}
}
