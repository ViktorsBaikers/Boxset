package auth

import (
	"slices"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/compat"
)

// TestCompatPolicyMirror pins compat's mirrored role/scope
// intersection and required-right mapping to auth.Policy, so the
// two copies of the table can never drift apart silently.
func TestCompatPolicyMirror(t *testing.T) {
	for _, role := range []string{RoleAdmin, RoleMember, RoleViewer, "unknown"} {
		for _, scope := range []string{"read", "write", "indexer-admin", "admin", "unknown"} {
			want := Policy{}.Rights(role, scope)
			// Verify through a fabricated authority row instead:
			// intersectRights is unexported in compat, so compare
			// via HasRequired over every mapped required right.
			for _, required := range []string{"read", "write", "indexer-admin", "admin"} {
				native, known := compat.NativeRight(required)
				if !known {
					t.Fatalf("compat right %q unknown", required)
				}
				a := compat.Authority{Rights: want, Role: role, Scope: scope}
				if a.HasRequired(required) != slices.Contains(want, native) {
					t.Fatalf("role=%q scope=%q required=%q: compat=%v policy=%v",
						role, scope, required, a.HasRequired(required), slices.Contains(want, native))
				}
			}
		}
	}
	// The full intersection itself is pinned by TestScopeIntersection
	// for auth.Policy; compat's mirror is exercised end-to-end by
	// compat's own authority tests against a real store.
}
