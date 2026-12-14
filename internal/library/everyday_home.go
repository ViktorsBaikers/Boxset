package library

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// Five-section useful Home over the original owners. The shared DTO
// carries only public facts: attention/health are the closed lifecycle
// summary (never a Cause, count, cursor or revision), active/next/recent
// keep only their authorized public producer's metadata. A section whose
// producer has not landed answers unavailable, never an invented empty
// inventory: empty requires the producer's complete current scope.

// EverydayHomeQuery is the one bounded Home read.
type EverydayHomeQuery struct {
	Language string
	Zone     string
}

// EverydayEvidence is one public producer's freshness account. Zero
// digest/observedAt are only ever paired with the unavailable state.
type EverydayEvidence struct {
	Producer    string  `json:"producer"`
	ResourceID  string  `json:"resourceId"`
	Revision    *string `json:"revision"`
	InputDigest string  `json:"inputDigest"`
	ObservedAt  int64   `json:"observedAt"`
	State       string  `json:"state"`
}

// EverydayTargetRef is the public target relation one item names.
type EverydayTargetRef struct {
	TitleID   int64  `json:"titleId"`
	SlotID    int64  `json:"slotId"`
	EpisodeID *int64 `json:"episodeId"`
}

// PublicAttentionSummary is the whole public lifecycle fact: one of the
// four exact state/condition pairs and nothing else. Ready concerns the
// installation lifecycle only; it never means checks passed or demand
// was fulfilled.
type PublicAttentionSummary struct {
	State     string `json:"state"`
	Condition string `json:"condition"`
}

// EverydayAttentionSection is the shared attention arm (health mirrors it).
type EverydayAttentionSection struct {
	Kind  string                   `json:"kind"`
	State string                   `json:"state"`
	Items []PublicAttentionSummary `json:"items"`
}

// EverydayHealthSection is the shared health arm.
type EverydayHealthSection struct {
	Kind  string                   `json:"kind"`
	State string                   `json:"state"`
	Items []PublicAttentionSummary `json:"items"`
}

// EverydayPublicWorkSummary is one separately built safe active item.
type EverydayPublicWorkSummary struct {
	Target   EverydayTargetRef `json:"target"`
	State    string            `json:"state"`
	Evidence EverydayEvidence  `json:"evidence"`
}

// EverydayActiveSection is the bounded active-work arm.
type EverydayActiveSection struct {
	Kind     string                      `json:"kind"`
	State    string                      `json:"state"`
	Count    int64                       `json:"count"`
	Items    []EverydayPublicWorkSummary `json:"items"`
	Cursor   *string                     `json:"cursor"`
	Evidence EverydayEvidence            `json:"evidence"`
}

// EverydayNextSection is the bounded next-up arm over the calendar owner.
type EverydayNextSection struct {
	Kind     string           `json:"kind"`
	State    string           `json:"state"`
	Count    int64            `json:"count"`
	Items    []EverydayEvent  `json:"items"`
	Cursor   *string          `json:"cursor"`
	Evidence EverydayEvidence `json:"evidence"`
}

// EverydayRecentPublication is one publication receipt's public face. A
// row whose title expired keeps null title/reason/language rather than
// borrowing a name-only expiry as identity.
type EverydayRecentPublication struct {
	Target                 EverydayTargetRef `json:"target"`
	PublicationID          int64             `json:"publicationId"`
	AddedAt                int64             `json:"addedAt"`
	Title                  *string           `json:"title"`
	TitleUnavailableReason *string           `json:"titleUnavailableReason"`
	TitleLanguage          *string           `json:"titleLanguage"`
}

// EverydayRecentSection is the bounded recent-publications arm.
type EverydayRecentSection struct {
	Kind     string                      `json:"kind"`
	State    string                      `json:"state"`
	Count    int64                       `json:"count"`
	Items    []EverydayRecentPublication `json:"items"`
	Cursor   *string                     `json:"cursor"`
	Evidence EverydayEvidence            `json:"evidence"`
}

// EverydayHomeSection is the closed section union: exactly one arm set.
type EverydayHomeSection struct {
	Kind      string                    `json:"kind"`
	Attention *EverydayAttentionSection `json:"attention,omitempty"`
	Active    *EverydayActiveSection    `json:"active,omitempty"`
	Next      *EverydayNextSection      `json:"next,omitempty"`
	Recent    *EverydayRecentSection    `json:"recent,omitempty"`
	Health    *EverydayHealthSection    `json:"health,omitempty"`
}

// EverydayHomePage is exactly five sections, at most 50 items in total.
type EverydayHomePage struct {
	Sections []EverydayHomeSection `json:"sections"`
}

// ValidateEverydayHomeQuery refuses an unbounded or undated Home read.
func ValidateEverydayHomeQuery(q EverydayHomeQuery) error {
	if len(q.Language) < 1 || len(q.Language) > 64 || strings.ContainsAny(q.Language, "\x00\r\n") {
		return fmt.Errorf("%w: home language", ErrInvalidInput)
	}
	if q.Zone == "" {
		return fmt.Errorf("%w: home zone", ErrInvalidInput)
	}
	if _, err := time.LoadLocation(q.Zone); err != nil {
		return fmt.Errorf("%w: home zone", ErrInvalidInput)
	}
	return nil
}

func unavailableEvidence(producer string, now int64) EverydayEvidence {
	return EverydayEvidence{Producer: producer, ResourceID: producer, State: "unavailable", ObservedAt: now}
}

// EverydayLifecycleSections maps the concrete server's one atomic
// lifecycle state to the closed public pairs. Without safe status:read
// authority both arms are unavailable with no items: library:read is
// never promoted. A known ready lifecycle makes shared attention
// unavailable (lifecycle alone is no operational-attention result)
// while health may show its one ready/none lifecycle summary.
func EverydayLifecycleSections(state string, statusRead bool) (EverydayAttentionSection, EverydayHealthSection) {
	attention := EverydayAttentionSection{Kind: "attention", State: "unavailable", Items: []PublicAttentionSummary{}}
	health := EverydayHealthSection{Kind: "health", State: "unavailable", Items: []PublicAttentionSummary{}}
	if !statusRead {
		return attention, health
	}
	var summary PublicAttentionSummary
	switch state {
	case "starting":
		summary = PublicAttentionSummary{State: "starting", Condition: "initialization_unavailable"}
		attention.State, health.State = "recovering", "recovering"
	case "recovering":
		summary = PublicAttentionSummary{State: "recovering", Condition: "recovery_pending"}
		attention.State, health.State = "recovering", "recovering"
	case "ready":
		health.State = "ready"
		health.Items = []PublicAttentionSummary{{State: "ready", Condition: "none"}}
		return attention, health
	case "draining":
		summary = PublicAttentionSummary{State: "draining", Condition: "draining"}
	default:
		return attention, health
	}
	attention.Items = []PublicAttentionSummary{summary}
	health.Items = []PublicAttentionSummary{summary}
	return attention, health
}

// EverydayUnavailableActive is the truthful active arm until a public
// work producer lands; it never borrows administrative queue rows.
func EverydayUnavailableActive(now int64) EverydayActiveSection {
	return EverydayActiveSection{Kind: "active", State: "unavailable", Items: []EverydayPublicWorkSummary{}, Evidence: unavailableEvidence("work", now)}
}

// EverydayUnavailableRecent is the truthful recent arm until a public
// publication-list producer lands.
func EverydayUnavailableRecent(now int64) EverydayRecentSection {
	return EverydayRecentSection{Kind: "recent", State: "unavailable", Items: []EverydayRecentPublication{}, Evidence: unavailableEvidence("publication", now)}
}

// EverydayHomeNextSection reads the next-up window through the calendar
// owner in the caller's transaction and bounds it to the Home page size.
func EverydayHomeNextSection(ctx context.Context, tx *sql.Tx, l *Library, q EverydayCalendarQuery, now int64) (EverydayNextSection, error) {
	if q.Limit < 1 || q.Limit > 10 {
		q.Limit = 10
	}
	page, err := l.EverydayCalendar(ctx, tx, q)
	if err != nil {
		return EverydayNextSection{Kind: "next", State: "unavailable", Items: []EverydayEvent{}, Evidence: unavailableEvidence("calendar", now)}, nil
	}
	section := EverydayNextSection{
		Kind:  "next",
		State: "empty",
		Count: page.Total,
		Items: page.Events,
		Evidence: EverydayEvidence{
			Producer: "calendar", ResourceID: "calendar",
			InputDigest: calendarFingerprint(q), ObservedAt: now, State: "current",
		},
	}
	if section.Items == nil {
		section.Items = []EverydayEvent{}
	}
	if len(section.Items) > 10 {
		section.Items = section.Items[:10]
	}
	if len(section.Items) > 0 {
		section.State = "ready"
	}
	if page.NextCursor != "" {
		cursor := page.NextCursor
		section.Cursor = &cursor
	}
	return section, nil
}

// AssembleEverydayHome fixes the five-section order: attention, active,
// next, recent, health. It is the only HomeSection constructor order.
func AssembleEverydayHome(attention EverydayAttentionSection, active EverydayActiveSection, next EverydayNextSection, recent EverydayRecentSection, health EverydayHealthSection) EverydayHomePage {
	return EverydayHomePage{Sections: []EverydayHomeSection{
		{Kind: "attention", Attention: &attention},
		{Kind: "active", Active: &active},
		{Kind: "next", Next: &next},
		{Kind: "recent", Recent: &recent},
		{Kind: "health", Health: &health},
	}}
}
