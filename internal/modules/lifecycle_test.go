package modules

import (
	"errors"
	"testing"
)

// TestLifecycleAdmissionStates proves the participant's state word
// order: enabled admits, stopping and disabled refuse admission,
// disable from enabled passes through stopping's revision, and
// enable returns to admitting without touching saved state (the
// participant owns no saved state).
func TestLifecycleAdmissionStates(t *testing.T) {
	l := NewLifecycle()
	if err := l.CheckAdmission(t.Context(), nil); err != nil {
		t.Fatalf("enabled admission = %v, want nil", err)
	}
	if state, rev := l.Stop(); state != StateStopping || rev != 2 {
		t.Fatalf("stop = %s rev %d, want stopping rev 2", state, rev)
	}
	if err := l.CheckAdmission(t.Context(), nil); !errors.Is(err, ErrDisabled) {
		t.Fatalf("stopping admission = %v, want ErrDisabled", err)
	}
	if state, rev := l.Disable(); state != StateDisabled || rev != 3 {
		t.Fatalf("disable = %s rev %d, want disabled rev 3", state, rev)
	}
	if err := l.CheckAdmission(t.Context(), nil); !errors.Is(err, ErrDisabled) {
		t.Fatalf("disabled admission = %v, want ErrDisabled", err)
	}
	if state, rev := l.Enable(); state != StateEnabled || rev != 4 {
		t.Fatalf("enable = %s rev %d, want enabled rev 4", state, rev)
	}
	if err := l.CheckAdmission(t.Context(), nil); err != nil {
		t.Fatalf("re-enabled admission = %v, want nil", err)
	}
	// Idempotent repeats do not bump the revision.
	if state, rev := l.Enable(); state != StateEnabled || rev != 4 {
		t.Fatalf("repeat enable = %s rev %d, want enabled rev 4", state, rev)
	}
}
