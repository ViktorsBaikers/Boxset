package onboarding

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Timed onboarding observation (OC-07): the fifteen-minute ceiling for
// one complete, unassisted first-publication journey, and the gate on
// admitted actual records. This file is deliberately only the ceiling
// and the admission gate: the original runner/input checkpoint and the
// sole movie-proof codec consumption are separate original-owner
// contributions, so no actual record can be admitted here yet. Every
// path below fails closed until that checkpoint lands; nothing here
// promotes a fixture, scripted or assisted record into actual evidence.
const ObservationCeilingNS uint64 = 900_000_000_000

// ObservationActualRoot is the sole accepted actual-input root inside
// the disposable test child. Any other root is refused outright.
const ObservationActualRoot = "/m14-observation-input"

// ObservationSelectionMaxBytes bounds the admitted selection file.
const ObservationSelectionMaxBytes int64 = 64 << 10

var (
	ErrObservationNotActual = errors.New("onboarding: observation is not actual unassisted evidence")
	ErrObservationCeiling   = errors.New("onboarding: observation total outside the fifteen-minute ceiling")
	ErrObservationBlocked   = errors.New("onboarding: actual observation input checkpoint not admitted")
)

// CheckObservation judges one completed journey total against the
// ceiling. Only an actual unassisted observation can pass, and only
// with 0 < total <= ceiling: zero, negative-by-construction and
// over-ceiling totals fail, however the record is labelled elsewhere.
func CheckObservation(totalNS uint64, origin string) error {
	if origin != "actual_unassisted" {
		return fmt.Errorf("%w: %q", ErrObservationNotActual, origin)
	}
	if totalNS == 0 || totalNS > ObservationCeilingNS {
		return fmt.Errorf("%w: %d", ErrObservationCeiling, totalNS)
	}
	return nil
}

// RequireActualInput admits actual records only under the exact
// p26/p27 mode and the sole accepted root, with a bounded selection
// file present. Until the original runner/input checkpoint and the
// movie-proof codec consumption are admitted, every call fails closed
// with ErrObservationBlocked — a missing, partial or merely synthetic
// input never falls back to fixture evidence and never passes.
func RequireActualInput(mode, root string) error {
	if mode != "p26" && mode != "p27" {
		return fmt.Errorf("%w: mode %q", ErrObservationBlocked, mode)
	}
	if root != ObservationActualRoot {
		return fmt.Errorf("%w: root %q", ErrObservationBlocked, root)
	}
	selection := filepath.Join(root, "actual-bindings.json")
	info, err := os.Stat(selection)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > ObservationSelectionMaxBytes {
		return fmt.Errorf("%w: bounded selection absent at %s", ErrObservationBlocked, ObservationActualRoot)
	}
	// Residual checkpoint: runner/input transport and sole-codec
	// consumption for the admitted bytes are original-owner delivery
	// that has not landed, so even a present selection is not yet
	// consumable evidence. Failing closed here keeps P26/P27 unproven
	// rather than faked.
	return fmt.Errorf("%w: runner/input and codec checkpoint pending", ErrObservationBlocked)
}
