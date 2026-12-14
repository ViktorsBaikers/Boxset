// Package notify turns committed outcomes into at most one message per
// group per deadline: fixed five-minute operation windows that never
// slide, immediate settlement and quiet-hour digests. It delivers
// nothing; delivery and its retries are the next slice's authority.
package notify

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

// Window is the fixed operation-batching window. The deadline is stored
// with the first event of a window and later events never move it.
const Window = 5 * time.Minute

// MaxPendingPerBatch bounds retained events in one window. An event past
// the bound is refused, never silently dropped.
const MaxPendingPerBatch = 1000

// Message kinds emitted by the engine.
const (
	MessagePartial    = "partial"
	MessageFollowUp   = "follow-up"
	MessageSettlement = "settlement"
	MessageEvent      = "event"
	MessageDigest     = "digest"
)

// Destination kinds that route committed outcomes. The registry admits
// only webhook today; the other eight are declared here so routing is
// proven per kind before their registry rows exist.
var Kinds = []string{
	"webhook", "discord", "telegram", "ntfy", "gotify",
	"pushover", "smtp", "apprise", "script",
}

// ErrInvalid names a refused event or snapshot with a reason token.
type ErrInvalid struct{ Reason string }

func (e *ErrInvalid) Error() string { return "notify_invalid: " + e.Reason }

var errInvalid = func(reason string) error { return &ErrInvalid{Reason: reason} }

// Scope is the compatibility scope of an outcome. Every field must match
// for events to merge; a different recipient, source, configuration or
// representation never merges.
type Scope struct {
	Recipient      string
	Source         string
	Config         string
	Representation string
}

// Destination is one configured target by id and kind.
type Destination struct {
	ID   int64
	Kind string
}

// Event is one committed outcome. Identity is the accepted identity,
// retained so a replay never double-counts. Counts are the event's own
// truthful selected/completed/skipped/remaining tallies.
type Event struct {
	Identity    string
	Destination Destination
	EventKind   string
	Scope       Scope

	// Operation marks an actual selected download/import operation: it
	// batches for Window. Non-operation events are ready at commit.
	Operation   bool
	OperationID string
	Settlement  bool

	// TitleKnown false on an operation means the identity is unknown:
	// it never merges as confirmed. Season and wanted version stay
	// absent (Present false) when genuinely not applicable, e.g. a
	// movie has no invented season.
	TitleKnown     bool
	TitleID        int64
	SeasonPresent  bool
	Season         int
	WantedPresent  bool
	WantedVersion  string
	Subject        string
	SubjectKnown   bool
	SubjectUnknown bool

	// SummaryCapable destinations may digest at quiet release.
	// PerEvent (required per-event wire) never digests.
	SummaryCapable bool
	PerEvent       bool

	Selected  int
	Completed int
	Skipped   int
	Remaining int
}

func (e Event) validate() error {
	switch {
	case e.Identity == "":
		return errInvalid("missing_identity")
	case e.EventKind == "":
		return errInvalid("missing_event_kind")
	case e.Destination.ID <= 0:
		return errInvalid("missing_destination")
	case !ValidKind(e.Destination.Kind):
		return errInvalid("unknown_destination_kind")
	case e.Selected < 0 || e.Completed < 0 || e.Skipped < 0 || e.Remaining < 0:
		return errInvalid("negative_counts")
	case e.TitleKnown && e.TitleID <= 0:
		return errInvalid("unknown_title_id")
	case e.SubjectKnown && e.SubjectUnknown:
		return errInvalid("subject_known_and_unknown")
	}
	return nil
}

// ValidKind reports whether kind is one of the nine routed kinds.
func ValidKind(kind string) bool {
	for _, k := range Kinds {
		if k == kind {
			return true
		}
	}
	return false
}

// BatchKey is the pending-window group of an event: destination, event
// kind, scope and the actual operation dimensions. An operation with an
// unknown title keys on its own identity so it never merges as confirmed.
func BatchKey(e Event) (string, error) {
	if err := e.validate(); err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d|%s|%s|%s|%s|%s|%s", e.Destination.ID, e.Destination.Kind,
		e.EventKind, e.Scope.Recipient, e.Scope.Source, e.Scope.Config, e.Scope.Representation)
	if e.PerEvent {
		fmt.Fprintf(&b, "|per-event|%s", e.Identity)
	}
	if e.Operation {
		fmt.Fprintf(&b, "|op|%s", e.OperationID)
		if e.TitleKnown {
			fmt.Fprintf(&b, "|title|%d", e.TitleID)
		} else {
			fmt.Fprintf(&b, "|unknown|%s", e.Identity)
		}
		if e.SeasonPresent {
			fmt.Fprintf(&b, "|season|%d", e.Season)
		}
		if e.WantedPresent {
			fmt.Fprintf(&b, "|wanted|%s", e.WantedVersion)
		}
	} else {
		switch {
		case e.SubjectUnknown:
			fmt.Fprintf(&b, "|subject-unknown|%s", e.Identity)
		case e.SubjectKnown:
			fmt.Fprintf(&b, "|subject|%s", e.Subject)
		default:
			b.WriteString("|subject-absent")
		}
	}
	return b.String(), nil
}

// DigestKey is the quiet-release group: compatible summary-capable
// destination/event/subject groups, without the operation id, so two
// ready batches of one group merge into one current digest.
func DigestKey(e Event) (string, error) {
	if err := e.validate(); err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d|%s|%s|%s|%s|%s|%s", e.Destination.ID, e.Destination.Kind,
		e.EventKind, e.Scope.Recipient, e.Scope.Source, e.Scope.Config, e.Scope.Representation)
	if e.Operation {
		if e.TitleKnown {
			fmt.Fprintf(&b, "|title|%d", e.TitleID)
		}
		if e.SeasonPresent {
			fmt.Fprintf(&b, "|season|%d", e.Season)
		}
		if e.WantedPresent {
			fmt.Fprintf(&b, "|wanted|%s", e.WantedVersion)
		}
	} else if e.SubjectKnown {
		fmt.Fprintf(&b, "|subject|%s", e.Subject)
	}
	return b.String(), nil
}

func digestEligible(e Event) bool {
	if !e.SummaryCapable || e.PerEvent {
		return false
	}
	if e.Operation {
		return e.TitleKnown // unknown identity never merges as confirmed
	}
	return !e.SubjectUnknown
}

// Message is one emitted unit: the aggregated events of one window,
// digest group or single ready event, with summed counts over distinct
// accepted identities.
type Message struct {
	Kind           string
	Destination    Destination
	EventKind      string
	Scope          Scope
	TitleKnown     bool
	TitleID        int64
	SeasonPresent  bool
	Season         int
	WantedPresent  bool
	WantedVersion  string
	Subject        string
	SubjectKnown   bool
	Identities     []string
	Selected       int
	Completed      int
	Skipped        int
	Remaining      int
	WindowDeadline time.Time // stored deadline of the window; zero when immediate
}

func messageOf(kind string, events []Event, deadline time.Time) Message {
	first := events[0]
	m := Message{
		Kind: kind, Destination: first.Destination, EventKind: first.EventKind,
		Scope: first.Scope, TitleKnown: first.TitleKnown, TitleID: first.TitleID,
		SeasonPresent: first.SeasonPresent, Season: first.Season,
		WantedPresent: first.WantedPresent, WantedVersion: first.WantedVersion,
		Subject: first.Subject, SubjectKnown: first.SubjectKnown,
		WindowDeadline: deadline,
	}
	for _, e := range events {
		m.Identities = append(m.Identities, e.Identity)
		m.Selected += e.Selected
		m.Completed += e.Completed
		m.Skipped += e.Skipped
		m.Remaining += e.Remaining
	}
	return m
}

type batch struct {
	Key        string
	DigestKey  string
	Deadline   time.Time // stored with the first event; never recomputed
	Ready      bool      // retained during quiet, awaiting release
	Settlement bool
	Events     []Event
}

// Engine holds pending windows and accepted identities. The zero value
// is not usable; build with New or Restore.
type Engine struct {
	mu       sync.Mutex
	quiet    bool
	batches  []*batch
	seen     map[string]bool
	seenList []string
	flushed  map[string]int // per batch key: partial then follow-ups
}

// New builds an empty engine outside quiet hours.
func New() *Engine {
	return &Engine{seen: map[string]bool{}, flushed: map[string]int{}}
}

func (en *Engine) accept(e Event) {
	en.seen[e.Identity] = true
	en.seenList = append(en.seenList, e.Identity)
}

func (en *Engine) findBatch(key string) *batch {
	for _, b := range en.batches {
		if b.Key == key && !b.Ready {
			return b
		}
	}
	return nil
}

func (en *Engine) removeBatch(b *batch) {
	for i, x := range en.batches {
		if x == b {
			en.batches = append(en.batches[:i], en.batches[i+1:]...)
			return
		}
	}
}
