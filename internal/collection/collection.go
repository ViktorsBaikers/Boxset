// Package collection monitors one TMDB collection under explicit owner
// opt-in. A rule exists only with a chosen target and scope; existing
// slot policy is read and preserved, never written. Collection
// ownership is not slot ownership: members removed from the collection
// are retained, never retired here, and no media is disposed of.
package collection

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/lists"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
)

const (
	StatusComplete      = "complete"
	StatusCompleteEmpty = "complete_empty"
	StatusUnavailable   = "unavailable"
	StatusAuthFailed    = "auth_failed"
	StatusMalformed     = "malformed"
	StatusDisabled      = "disabled"
)

const (
	ReasonComplete        = "collection_complete"
	ReasonCompleteEmpty   = "collection_complete_empty"
	ReasonEchoSuppressed  = "echo_suppressed"
	ReasonAuthFailed      = "auth_failed"
	ReasonUnavailable     = "unavailable"
	ReasonMalformed       = "malformed"
	ReasonInvalidItem     = "invalid_item"
	ReasonBoundExceeded   = "bound_exceeded"
	ReasonDisabled        = "collection_disabled"
	ReasonExcluded        = "excluded"
	ReasonRetiredSkipped  = "retired_scope_skipped"
	ReasonReviewWithheld  = "review_withheld"
	ReasonSharedOwnership = "shared_ownership"
	ReasonExistingSlot    = "existing_slot_preserved"
	ReasonCollectionOwned = "collection_owned"
	ReasonRemovedRetained = "removed_member_retained"
)

var (
	ErrInvalid     = errors.New("collection_invalid")
	ErrNotFound    = errors.New("collection_not_found")
	ErrUnavailable = errors.New("collection_unavailable")
)

const maxItems = 10000

// Doer is the shared bounded outbound client (the lists shape).
type Doer interface {
	Do(ctx context.Context, op outbound.Op, park func(context.Context, func(context.Context) error) error) (outbound.Response, error)
}

// SlotView is one existing slot's policy as read at apply time. The
// collection service never writes it back.
type SlotView struct {
	CanonicalKey string
	SlotKey      string
	Monitored    bool
	Profile      string
	Revision     int64
}

// SlotSource reports existing slot policy by canonical key.
type SlotSource interface {
	SlotPolicy(canonicalKey string) (SlotView, bool, error)
}

// ListsSource is the lists ownership seam this slice consumes.
type ListsSource interface {
	Needs() ([]lists.Need, error)
	Retirements() ([]lists.Retirement, error)
	Reviews() ([]lists.ReviewItem, error)
}

// ConfigureInput is one owner-configured collection rule. OptIn, Target
// and Scope are all mandatory: without explicit opt-in plus a chosen
// target and scope there is no rule and no monitoring.
type ConfigureInput struct {
	CollectionRef string
	BaseURL       string
	Target        string
	Scope         string
	OptIn         bool
	Exclusions    []string
}

// Rule is one configured collection rule as reported.
type Rule struct {
	ID            int64
	CollectionRef string
	BaseURL       string
	Target        string
	Scope         string
	OptIn         bool
	Enabled       bool
	Exclusions    []string
}

type rule struct {
	id         int64
	ref        string
	baseURL    string
	target     string
	scope      string
	enabled    bool
	exclusions map[string]bool
	generation int64
	applied    []string // sorted canonical keys of the active generation
	outcome    Outcome
	hasOutcome bool
}

// Need is one tracked collection outcome. Owner is the single canonical
// owner: an existing lists owner, an earlier collection rule, or this
// rule. Shared needs keep the other owner's file links intact.
type Need struct {
	CanonicalKey  string
	RuleID        int64
	CollectionRef string
	Target        string
	Scope         string
	Owner         string
	Provenance    []string
	Shared        bool
	ExistingSlot  bool
	Slot          SlotView
	Monitored     bool // existing slot's value when a slot exists, else the opted-in intent (true)
	FileLinks     []string
	Reason        string
}

// Outcome is the recorded result of one refresh. Generation is set
// only when a new complete membership applied; an unchanged echo
// reports the current generation and creates no work.
type Outcome struct {
	RuleID          int64
	Status          string
	Reason          string
	Generation      int64
	Members         int
	Created         int
	Shared          int
	Excluded        int
	RetiredSkipped  int
	ReviewSkipped   int
	RemovedRetained int
	Echo            bool
	At              string
}

type member struct {
	canonical string
	external  string
}

// Service is the collection monitoring authority.
type Service struct {
	HTTP  Doer
	Lists ListsSource
	Slots SlotSource
	Now   func() time.Time

	mu    sync.Mutex
	seq   int64
	rules map[int64]*rule
	needs map[string]*Need
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) ready() error {
	if s.HTTP == nil {
		return ErrUnavailable
	}
	return nil
}

func (s *Service) initLocked() {
	if s.rules == nil {
		s.rules = map[int64]*rule{}
		s.needs = map[string]*Need{}
	}
}

func validToken(v string) bool {
	if v == "" || len(v) > 512 {
		return false
	}
	for _, r := range v {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func originOf(rawurl string) (outbound.Origin, *url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(rawurl))
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil {
		return outbound.Origin{}, nil, ErrInvalid
	}
	port := 80
	switch {
	case u.Port() != "":
		n, err := strconv.Atoi(u.Port())
		if err != nil || n < 1 || n > 65535 {
			return outbound.Origin{}, nil, ErrInvalid
		}
		port = n
	case u.Scheme == "https":
		port = 443
	}
	return outbound.Origin{Scheme: u.Scheme, Host: u.Hostname(), Port: port}, u, nil
}

func exclusionSet(keys []string) map[string]bool {
	out := map[string]bool{}
	for _, k := range keys {
		if k = strings.TrimSpace(k); k != "" {
			out[k] = true
		}
	}
	return out
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// Configure saves one rule. It refuses absent opt-in, target or scope.
func (s *Service) Configure(in ConfigureInput) (Rule, error) {
	if !in.OptIn || !validToken(strings.TrimSpace(in.Target)) || !validToken(strings.TrimSpace(in.Scope)) ||
		!validToken(strings.TrimSpace(in.CollectionRef)) {
		return Rule{}, ErrInvalid
	}
	raw := strings.TrimSpace(in.BaseURL)
	if _, _, err := originOf(raw); err != nil {
		return Rule{}, err
	}
	if err := s.ready(); err != nil {
		return Rule{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()
	s.seq++
	r := &rule{id: s.seq, ref: strings.TrimSpace(in.CollectionRef),
		baseURL: strings.TrimRight(raw, "/"), target: strings.TrimSpace(in.Target),
		scope: strings.TrimSpace(in.Scope), enabled: true, exclusions: exclusionSet(in.Exclusions)}
	s.rules[r.id] = r
	return s.view(r), nil
}

func (s *Service) view(r *rule) Rule {
	return Rule{ID: r.id, CollectionRef: r.ref, BaseURL: r.baseURL, Target: r.target,
		Scope: r.scope, OptIn: true, Enabled: r.enabled, Exclusions: sortedKeys(r.exclusions)}
}

// Rules returns every configured rule in id order.
func (s *Service) Rules() ([]Rule, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()
	out := make([]Rule, 0, len(s.rules))
	for id := int64(1); id <= s.seq; id++ {
		if r, ok := s.rules[id]; ok {
			out = append(out, s.view(r))
		}
	}
	return out, nil
}

// SetEnabled fences fetching for one rule. Disabling fetches nothing
// and keeps its needs; no need or slot is undone by disabling.
func (s *Service) SetEnabled(id int64, enabled bool) (Rule, error) {
	if err := s.ready(); err != nil {
		return Rule{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()
	r, ok := s.rules[id]
	if !ok {
		return Rule{}, ErrNotFound
	}
	r.enabled = enabled
	return s.view(r), nil
}

func listsOwner(n lists.Need) string {
	if len(n.OwnerSourceIDs) == 0 {
		return "lists:external"
	}
	parts := make([]string, 0, len(n.OwnerSourceIDs))
	for _, id := range n.OwnerSourceIDs {
		if id == lists.OwnerExternal {
			parts = append(parts, "external")
		} else {
			parts = append(parts, strconv.FormatInt(id, 10))
		}
	}
	return "lists:" + strings.Join(parts, ",")
}

// Refresh fetches one complete collection membership and applies it
// under its rule. Partial, auth-failed and malformed fetches change
// nothing. An unchanged membership is an echo: no new work. Removed
// members keep their needs; nothing is retired or disposed of here.
func (s *Service) Refresh(ctx context.Context, ruleID int64) (Outcome, error) {
	if err := s.ready(); err != nil {
		return Outcome{}, err
	}
	s.mu.Lock()
	s.initLocked()
	r, ok := s.rules[ruleID]
	if !ok {
		s.mu.Unlock()
		return Outcome{}, ErrNotFound
	}
	ruleCopy := *r
	ruleCopy.exclusions = exclusionSet(sortedKeys(r.exclusions))
	s.mu.Unlock()

	at := s.now()
	out := Outcome{RuleID: ruleID, At: at.Format(time.RFC3339)}
	if !ruleCopy.enabled {
		out.Status, out.Reason = StatusDisabled, ReasonDisabled
		return s.record(ruleID, out), nil
	}
	members, status, reason := s.fetch(ctx, &ruleCopy)
	if status != "" {
		out.Status, out.Reason = status, reason
		return s.record(ruleID, out), nil
	}
	// Read ownership and slot policy before taking the lock.
	var existing []lists.Need
	var retired []lists.Retirement
	var reviews []lists.ReviewItem
	if s.Lists != nil {
		var err error
		if existing, err = s.Lists.Needs(); err != nil {
			out.Status, out.Reason = StatusUnavailable, ReasonUnavailable
			return s.record(ruleID, out), nil
		}
		if retired, err = s.Lists.Retirements(); err != nil {
			out.Status, out.Reason = StatusUnavailable, ReasonUnavailable
			return s.record(ruleID, out), nil
		}
		if reviews, err = s.Lists.Reviews(); err != nil {
			// Reviews are a withholding seam we can still honour partially:
			// a failed read must not activate through a withheld identity.
			out.Status, out.Reason = StatusUnavailable, ReasonUnavailable
			return s.record(ruleID, out), nil
		}
	}
	existingByKey := map[string]lists.Need{}
	for _, n := range existing {
		existingByKey[n.CanonicalKey] = n
	}
	retiredSet := map[string]bool{}
	for _, rt := range retired {
		retiredSet[rt.CanonicalKey] = true
	}
	reviewSet := map[string]bool{}
	for _, rv := range reviews {
		if rv.SeenCanonical != "" {
			reviewSet[rv.SeenCanonical] = true
		}
	}
	slots := map[string]SlotView{}
	slotExists := map[string]bool{}
	for _, m := range members {
		if s.Slots == nil {
			break
		}
		if ruleCopy.exclusions[m.canonical] || ruleCopy.exclusions[m.external] || retiredSet[m.canonical] || reviewSet[m.canonical] {
			continue
		}
		v, exists, err := s.Slots.SlotPolicy(m.canonical)
		if err != nil {
			out.Status, out.Reason = StatusUnavailable, ReasonUnavailable
			return s.record(ruleID, out), nil
		}
		if exists {
			slots[m.canonical] = v
			slotExists[m.canonical] = true
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	r = s.rules[ruleID]
	var applied []string
	for _, m := range members {
		switch {
		case r.exclusions[m.canonical] || r.exclusions[m.external]:
			out.Excluded++
		case retiredSet[m.canonical]:
			out.RetiredSkipped++
		case reviewSet[m.canonical]:
			out.ReviewSkipped++
		default:
			applied = append(applied, m.canonical)
		}
	}
	slices.Sort(applied)
	applied = slices.Compact(applied)
	out.Members = len(applied)
	if r.generation > 0 && slices.Equal(applied, r.applied) {
		out.Status, out.Reason, out.Echo = StatusComplete, ReasonEchoSuppressed, true
		if len(applied) == 0 {
			out.Status = StatusCompleteEmpty
		}
		out.Generation = r.generation
		r.outcome, r.hasOutcome = out, true
		return out, nil
	}
	prev := map[string]bool{}
	for _, k := range r.applied {
		prev[k] = true
	}
	nowSet := map[string]bool{}
	for _, k := range applied {
		nowSet[k] = true
	}
	for k := range prev {
		if !nowSet[k] {
			out.RemovedRetained++
		}
	}
	r.generation++
	r.applied = applied
	prov := fmt.Sprintf("collection:%d:%s", r.id, r.ref)
	for _, key := range applied {
		if n, ok := s.needs[key]; ok {
			if !slices.Contains(n.Provenance, prov) {
				n.Provenance = append(n.Provenance, prov)
				slices.Sort(n.Provenance)
			}
			continue
		}
		n := &Need{CanonicalKey: key, RuleID: r.id, CollectionRef: r.ref,
			Target: r.target, Scope: r.scope, Provenance: []string{prov}, Monitored: true}
		if sv, exists := slots[key]; exists {
			n.ExistingSlot = true
			n.Slot = sv
			n.Monitored = sv.Monitored // existing policy wins over collection intent
			n.Reason = ReasonExistingSlot
		}
		if en, ok := existingByKey[key]; ok {
			n.Owner, n.Shared = listsOwner(en), true
			n.FileLinks = append([]string(nil), en.FileLinks...)
			n.Reason = ReasonSharedOwnership
			if n.ExistingSlot {
				n.Reason = ReasonExistingSlot
			}
			out.Shared++
		} else {
			n.Owner = "collection:" + strconv.FormatInt(r.id, 10)
			if n.Reason == "" {
				n.Reason = ReasonCollectionOwned
			}
			out.Created++
		}
		s.needs[key] = n
	}
	out.Generation = r.generation
	out.Status, out.Reason = StatusComplete, ReasonComplete
	if len(members) == 0 {
		out.Status, out.Reason = StatusCompleteEmpty, ReasonCompleteEmpty
	}
	r.outcome, r.hasOutcome = out, true
	return out, nil
}

func (s *Service) record(ruleID int64, out Outcome) Outcome {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()
	if r, ok := s.rules[ruleID]; ok {
		out.Generation = r.generation
		r.outcome, r.hasOutcome = out, true
	}
	return out
}

func (s *Service) fetch(ctx context.Context, r *rule) ([]member, string, string) {
	origin, base, err := originOf(r.baseURL)
	if err != nil {
		return nil, StatusUnavailable, ReasonUnavailable
	}
	u := *base
	u.Path = strings.TrimRight(base.Path, "/") + "/collection/" + url.PathEscape(r.ref)
	u.RawPath = ""
	target := &outbound.Target{ID: "collection." + strconv.FormatInt(r.id, 10), Origin: origin, Private: true}
	op := outbound.Op{Name: "collection.fetch", Target: target, Method: http.MethodGet, URL: &u, Safe: true,
		Representation: "collection:" + r.ref}
	resp, err := s.HTTP.Do(ctx, op, nil)
	if err != nil {
		var oe *outbound.Error
		if errors.As(err, &oe) && oe.Reason == outbound.ReasonAuthFailed {
			return nil, StatusAuthFailed, ReasonAuthFailed
		}
		return nil, StatusUnavailable, ReasonUnavailable
	}
	switch {
	case resp.Status == http.StatusUnauthorized || resp.Status == http.StatusForbidden:
		return nil, StatusAuthFailed, ReasonAuthFailed
	case resp.Status < 200 || resp.Status > 299:
		return nil, StatusUnavailable, ReasonUnavailable
	}
	members, ok := parseCollection(resp.Body)
	if !ok {
		return nil, StatusMalformed, ReasonMalformed
	}
	if len(members) > maxItems {
		return nil, StatusMalformed, ReasonBoundExceeded
	}
	seen := map[string]bool{}
	var out []member
	for _, m := range members {
		if !validToken(m.canonical) {
			return nil, StatusMalformed, ReasonInvalidItem
		}
		if seen[m.canonical] {
			continue
		}
		seen[m.canonical] = true
		out = append(out, m)
	}
	return out, "", ""
}

func parseCollection(body string) ([]member, bool) {
	trimmed := strings.TrimSpace(body)
	if trimmed == "" {
		return nil, false
	}
	var items []map[string]any
	if strings.HasPrefix(trimmed, "[") {
		if err := json.Unmarshal([]byte(trimmed), &items); err != nil {
			return nil, false
		}
	} else {
		var env map[string]json.RawMessage
		if err := json.Unmarshal([]byte(trimmed), &env); err != nil {
			return nil, false
		}
		raw, ok := env["parts"]
		if !ok {
			raw, ok = env["results"]
		}
		if !ok || string(raw) == "null" {
			return nil, false
		}
		if err := json.Unmarshal(raw, &items); err != nil {
			return nil, false
		}
	}
	out := make([]member, 0, len(items))
	for _, it := range items {
		m, ok := memberOf(it)
		if !ok {
			return nil, false
		}
		out = append(out, m)
	}
	return out, true
}

func memberOf(it map[string]any) (member, bool) {
	ext := ""
	for _, k := range []string{"id", "tmdb_id", "external_id"} {
		v, present := it[k]
		if !present {
			continue
		}
		switch t := v.(type) {
		case string:
			ext = strings.TrimSpace(t)
		case float64:
			ext = strconv.FormatInt(int64(t), 10)
		}
		if ext != "" {
			break
		}
	}
	canon := ""
	for _, k := range []string{"canonical_key", "metadata_id", "canonicalKey"} {
		if v, ok := it[k].(string); ok && strings.TrimSpace(v) != "" {
			canon = strings.TrimSpace(v)
			break
		}
	}
	if canon == "" && ext != "" {
		canon = "tmdb:" + ext
	}
	if canon == "" {
		return member{}, false
	}
	return member{canonical: canon, external: ext}, true
}

// Needs returns every tracked need in canonical-key order, one per
// canonical title across all rules and shared owners.
func (s *Service) Needs() ([]Need, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()
	out := make([]Need, 0, len(s.needs))
	for _, n := range s.needs {
		out = append(out, cloneNeed(n))
	}
	slices.SortFunc(out, func(a, b Need) int { return strings.Compare(a.CanonicalKey, b.CanonicalKey) })
	return out, nil
}

// Need returns one tracked need by canonical key.
func (s *Service) Need(canonicalKey string) (Need, bool, error) {
	if err := s.ready(); err != nil {
		return Need{}, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()
	n, ok := s.needs[canonicalKey]
	if !ok {
		return Need{}, false, nil
	}
	return cloneNeed(n), true, nil
}

func cloneNeed(n *Need) Need {
	cp := *n
	cp.Provenance = append([]string(nil), n.Provenance...)
	cp.FileLinks = append([]string(nil), n.FileLinks...)
	return cp
}

// LastOutcome returns the recorded outcome for one rule.
func (s *Service) LastOutcome(ruleID int64) (Outcome, bool, error) {
	if err := s.ready(); err != nil {
		return Outcome{}, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()
	r, ok := s.rules[ruleID]
	if !ok || !r.hasOutcome {
		return Outcome{}, false, nil
	}
	return r.outcome, true, nil
}

// Record is one rule as persistence will store it at ordinal 00054.
type Record struct {
	Rule        Rule
	Needs       []Need
	Applied     []string
	Generation  int64
	LastOutcome Outcome
	HasOutcome  bool
}

// Snapshot returns every rule record in id order.
func (s *Service) Snapshot() ([]Record, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()
	out := make([]Record, 0, len(s.rules))
	for id := int64(1); id <= s.seq; id++ {
		r, ok := s.rules[id]
		if !ok {
			continue
		}
		rec := Record{Rule: s.view(r), Applied: append([]string(nil), r.applied...), Generation: r.generation}
		for _, n := range s.needs {
			if n.RuleID == id {
				rec.Needs = append(rec.Needs, cloneNeed(n))
			}
		}
		slices.SortFunc(rec.Needs, func(a, b Need) int { return strings.Compare(a.CanonicalKey, b.CanonicalKey) })
		if r.hasOutcome {
			rec.LastOutcome, rec.HasOutcome = r.outcome, true
		}
		out = append(out, rec)
	}
	return out, nil
}

// Restore rebuilds a service from records (persistence seam).
func Restore(http Doer, listsSrc ListsSource, slots SlotSource, now func() time.Time, records []Record) (*Service, error) {
	s := &Service{HTTP: http, Lists: listsSrc, Slots: slots, Now: now}
	if err := s.ready(); err != nil {
		return nil, err
	}
	s.initLocked()
	for _, rec := range records {
		rr := rec.Rule
		if rr.ID <= 0 || !rr.OptIn || !validToken(rr.Target) || !validToken(rr.Scope) || !validToken(rr.CollectionRef) {
			return nil, ErrInvalid
		}
		if _, _, err := originOf(rr.BaseURL); err != nil {
			return nil, err
		}
		r := &rule{id: rr.ID, ref: rr.CollectionRef, baseURL: strings.TrimRight(rr.BaseURL, "/"),
			target: rr.Target, scope: rr.Scope, enabled: rr.Enabled,
			exclusions: exclusionSet(rr.Exclusions), generation: rec.Generation,
			applied: append([]string(nil), rec.Applied...)}
		if rec.HasOutcome {
			r.outcome, r.hasOutcome = rec.LastOutcome, true
		}
		s.rules[r.id] = r
		for i := range rec.Needs {
			cp := cloneNeed(&rec.Needs[i])
			s.needs[cp.CanonicalKey] = &cp
		}
		if r.id > s.seq {
			s.seq = r.id
		}
	}
	return s, nil
}
