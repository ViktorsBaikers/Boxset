// Package preferences is the current cookie user's five-field display
// preference: theme, density, reduced motion, language and advanced.
// Exactly those five fields exist. A read never creates a row: absence is
// the default snapshot at revision 0, and the first save CASes from 0.
package preferences

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
)

var (
	// ErrValidation: a field value outside its admitted set, or an empty patch.
	ErrValidation = errors.New("preferences: validation_failed")
	// ErrConflict: stale expected revision, or a replay id reused differently.
	ErrConflict = errors.New("preferences: revision_conflict")
	// ErrReplayConflict: a request id replayed with a different payload.
	ErrReplayConflict = errors.New("preferences: idempotency_conflict")
	// ErrForbidden: only a current cookie session owns preferences; an API
	// key never does.
	ErrForbidden = errors.New("preferences: forbidden")
	// ErrBypassConflict: the local bypass grant holds no user preference.
	ErrBypassConflict = errors.New("preferences: bypass_no_preference")
	// ErrUnavailable: the durable store is not attached yet.
	ErrUnavailable = errors.New("preferences: unavailable")
)

// Snapshot is one user's resolved five-field preference. Absence reports
// the defaults at revision 0; Configured distinguishes "saved" from default.
type Snapshot struct {
	Theme         string `json:"theme"`
	Density       string `json:"density"`
	ReducedMotion bool   `json:"reducedMotion"`
	Language      string `json:"language"`
	Advanced      bool   `json:"advanced"`
	Revision      int64  `json:"revision"`
	Configured    bool   `json:"configured"`
}

// Default is the absent-row snapshot: dark theme regardless of OS signal,
// comfortable density, motion following the OS, English, advanced off.
func Default() Snapshot {
	return Snapshot{Theme: "dark", Density: "comfortable", Language: "en"}
}

// Patch carries any subset of the five fields; omission keeps the value.
type Patch struct {
	Theme         *string
	Density       *string
	ReducedMotion *bool
	Language      *string
	Advanced      *bool
}

func (p Patch) empty() bool {
	return p.Theme == nil && p.Density == nil && p.ReducedMotion == nil && p.Language == nil && p.Advanced == nil
}

// Subject is the resolved current user a preference belongs to. Key is the
// durable subject key; Credential is the actor's kind ("cookie" owns it).
type Subject struct {
	Key        string
	UserID     int64
	Credential string
}

func (s Subject) gate() error {
	switch s.Credential {
	case "cookie":
		if s.Key == "" || s.UserID <= 0 {
			return ErrForbidden
		}
		return nil
	case "local_bypass":
		return ErrBypassConflict
	default:
		return ErrForbidden
	}
}

// Locale is one compiled locale in the admitted manifest.
type Locale struct {
	Tag      string `json:"tag"`
	Fallback string `json:"fallback"`
}

// Locales is the actual compiled locale manifest, never inferred approval.
func Locales() []Locale {
	return []Locale{{Tag: "en", Fallback: "en"}}
}

func localeAdmitted(tag string) bool {
	for _, l := range Locales() {
		if l.Tag == tag {
			return true
		}
	}
	return false
}

// StoredRequest is one accepted patch retained for exact replay.
type StoredRequest struct {
	Digest   string
	Snapshot Snapshot
}

// Store is the durable seam. The SQL implementation lands with the
// preference tables; until then the server attaches an unavailable store.
type Store interface {
	GetUserPreference(ctx context.Context, subjectKey string) (Snapshot, bool, error)
	InsertUserPreference(ctx context.Context, subjectKey string, userID int64, snap Snapshot) error
	CASUserPreference(ctx context.Context, subjectKey string, expected int64, snap Snapshot) (bool, error)
	FindPreferenceRequest(ctx context.Context, subjectKey, requestID string) (StoredRequest, bool, error)
	InsertPreferenceRequest(ctx context.Context, subjectKey, requestID, digest string, snap Snapshot) error
}

// Service applies the read/CAS/replay rules over a Store.
type Service struct {
	store Store
}

// New binds the durable store.
func New(store Store) *Service { return &Service{store: store} }

func (s *Service) validate(p Patch) error {
	if p.empty() {
		return ErrValidation
	}
	if p.Theme != nil {
		switch *p.Theme {
		case "dark", "light", "system":
		default:
			return fmt.Errorf("%w: theme", ErrValidation)
		}
	}
	if p.Density != nil {
		switch *p.Density {
		case "comfortable", "compact":
		default:
			return fmt.Errorf("%w: density", ErrValidation)
		}
	}
	if p.Language != nil && !localeAdmitted(*p.Language) {
		return fmt.Errorf("%w: language", ErrValidation)
	}
	return nil
}

func digest(p Patch, expected int64) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%d|", expected)
	if p.Theme != nil {
		_, _ = fmt.Fprintf(h, "t=%s|", *p.Theme)
	}
	if p.Density != nil {
		_, _ = fmt.Fprintf(h, "d=%s|", *p.Density)
	}
	if p.ReducedMotion != nil {
		_, _ = fmt.Fprintf(h, "r=%v|", *p.ReducedMotion)
	}
	if p.Language != nil {
		_, _ = fmt.Fprintf(h, "l=%s|", *p.Language)
	}
	if p.Advanced != nil {
		_, _ = fmt.Fprintf(h, "a=%v|", *p.Advanced)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func apply(base Snapshot, p Patch) Snapshot {
	out := base
	if p.Theme != nil {
		out.Theme = *p.Theme
	}
	if p.Density != nil {
		out.Density = *p.Density
	}
	if p.ReducedMotion != nil {
		out.ReducedMotion = *p.ReducedMotion
	}
	if p.Language != nil {
		out.Language = *p.Language
	}
	if p.Advanced != nil {
		out.Advanced = *p.Advanced
	}
	return out
}

// Read returns the subject's snapshot. Absence is the default at revision
// 0; a read never creates a row.
func (s *Service) Read(ctx context.Context, subject Subject) (Snapshot, error) {
	if err := subject.gate(); err != nil {
		return Snapshot{}, err
	}
	if s.store == nil {
		return Snapshot{}, ErrUnavailable
	}
	snap, ok, err := s.store.GetUserPreference(ctx, subject.Key)
	if err != nil {
		return Snapshot{}, err
	}
	if !ok {
		return Default(), nil
	}
	return snap, nil
}

// Patch applies one CAS patch with exact replay. expected 0 asserts the
// row is absent (first save); a positive expected asserts that revision.
// Replay is checked before any CAS rule: the same request id and payload
// returns the originally accepted snapshot even after a later edit.
func (s *Service) Patch(ctx context.Context, subject Subject, patch Patch, expected int64, requestID string) (Snapshot, bool, error) {
	if err := subject.gate(); err != nil {
		return Snapshot{}, false, err
	}
	if s.store == nil {
		return Snapshot{}, false, ErrUnavailable
	}
	if err := s.validate(patch); err != nil {
		return Snapshot{}, false, err
	}
	if requestID == "" || expected < 0 {
		return Snapshot{}, false, ErrValidation
	}
	d := digest(patch, expected)
	if prev, ok, err := s.store.FindPreferenceRequest(ctx, subject.Key, requestID); err != nil {
		return Snapshot{}, false, err
	} else if ok {
		if prev.Digest != d {
			return Snapshot{}, false, ErrReplayConflict
		}
		return prev.Snapshot, true, nil
	}
	current, exists, err := s.store.GetUserPreference(ctx, subject.Key)
	if err != nil {
		return Snapshot{}, false, err
	}
	if !exists {
		if expected != 0 {
			return Snapshot{}, false, ErrConflict
		}
		next := apply(Default(), patch)
		next.Revision = 1
		next.Configured = true
		if err := s.store.InsertUserPreference(ctx, subject.Key, subject.UserID, next); err != nil {
			return Snapshot{}, false, err
		}
		if err := s.store.InsertPreferenceRequest(ctx, subject.Key, requestID, d, next); err != nil {
			return Snapshot{}, false, err
		}
		return next, false, nil
	}
	if current.Revision != expected {
		return Snapshot{}, false, ErrConflict
	}
	next := apply(current, patch)
	next.Revision = current.Revision + 1
	next.Configured = true
	won, err := s.store.CASUserPreference(ctx, subject.Key, expected, next)
	if err != nil {
		return Snapshot{}, false, err
	}
	if !won {
		return Snapshot{}, false, ErrConflict
	}
	if err := s.store.InsertPreferenceRequest(ctx, subject.Key, requestID, d, next); err != nil {
		return Snapshot{}, false, err
	}
	return next, false, nil
}
