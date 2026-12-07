package outbound

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"math"
	"strconv"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// The recorded budget bounds (architecture § Outbound contract). A budget is the
// one allowance a physical wire request spends, whatever the call around it does:
// the limiter that decides when it may go, the ceiling its host cannot exceed, and
// the cache those limiters live in.
const (
	// budgetKeys bounds the limiter cache. A new identity at this count with no
	// idle entry is refused rather than growing the map.
	budgetKeys = 4096
	// budgetIdle is how long an entry may go unused before it may be evicted.
	budgetIdle = 15 * time.Minute

	// One indexer's own allowance, and the host allowance a call without an
	// indexer spends instead.
	indexerPerSecond = 1
	indexerBurst     = 2
	hostPerSecond    = 20
	hostBurst        = 20
	// ceilingPerSecond bounds everything one host sends, whatever the own keys
	// above allow.
	ceilingPerSecond = 50
	ceilingBurst     = 50
)

// The budget key kinds: the tag a key is hashed from, so two identities that
// spell the same bytes under different kinds stay distinct.
const (
	keyIndexer = "indexer"
	keyHost    = "host"
	keyCeiling = "ceiling"
)

// BudgetKind is the configured policy class a source operation spends. The two
// classes are separate keys, so an api read never borrows the grab allowance.
type BudgetKind string

const (
	BudgetAPI  BudgetKind = "api"
	BudgetGrab BudgetKind = "grab"
)

// Policy is one configured source allowance: Limit tokens per WindowSeconds,
// reusable as a burst of Limit, at a positive configuration revision. Nil on a
// Budget preserves the fixed unconfigured allowance.
type Policy struct {
	Kind          BudgetKind
	Limit         uint32
	WindowSeconds uint32
	Revision      int64
}

// Scope is which budget key a Retry-After hits. The peer's guidance is the op's
// own unless the caller says it is the host's: that holds every op to the host,
// which is what a host-wide throttle means.
type Scope uint8

const (
	// ScopeOwn holds only the key the op itself charged, so a sibling indexer on
	// the same host keeps its own allowance.
	ScopeOwn Scope = iota
	// ScopeHost holds the host's shared ceiling, so both indexers wait.
	ScopeHost
)

// Budget is an op's own allowance: a non-empty Indexer is one indexer's
// independent budget, and an empty one spends the host's.
type Budget struct {
	Indexer string
	// Policy is the configured allowance, or nil for the fixed one.
	Policy *Policy
}

// BudgetRecord is one durable budget entry. Key is the digest of the charged
// identity and kind; the raw identity is never retained. LastUsed and HoldUntil
// are unix milliseconds, so a restart cannot refill a fractional second.
type BudgetRecord struct {
	Key        string
	PolicyKind string
	Configured bool
	Limit      float64
	Burst      int
	Tokens     float64
	LastUsed   int64
	HoldUntil  int64
	Window     uint32
	Revision   int64
}

// BudgetStore persists the limiter cache across a restart. A store failure must
// not silently refill a spent allowance, so callers surface it.
type BudgetStore interface {
	LoadBudget(context.Context) ([]BudgetRecord, error)
	SaveBudget(context.Context, BudgetRecord) error
	DeleteBudget(context.Context, string) error
}

// budget is the client's limiter cache. One entry per key kind and identity, and
// the map holds only the limiter and when it was last used, never the identity the
// key was made from.
type budget struct {
	mu      sync.Mutex
	entries map[[sha256.Size]byte]*limiter
	store   BudgetStore
}

// limiter is one cache entry: the limiter that charges the key, the instant a
// hold the peer asked for ends, and the accounting eviction needs.
type limiter struct {
	mu    sync.Mutex
	held  *rate.Limiter
	hold  time.Time
	last  time.Time
	waits int

	// The accepted configured policy, when this entry was created from one. A
	// policy edit updates these in place, so the limiter keeps its token debt and
	// an unchanged revision can never be reinterpreted with fresh values.
	configured bool
	kind       BudgetKind
	limit      uint32
	window     uint32
	revision   int64
}

// newBudget builds an empty cache. Every charge hands it the client's own instant,
// so the cache keeps no clock of its own.
func newBudget(store BudgetStore) *budget {
	return &budget{entries: make(map[[sha256.Size]byte]*limiter), store: store}
}

// restore rebuilds the cache from its durable entries before the first send. A
// token debt and a live hold survive the restart; the limiter is recreated at the
// recorded instant and the spent tokens are reserved again, so a restart never
// grants a fresh burst.
func (b *budget) restore(ctx context.Context) error {
	if b.store == nil {
		return nil
	}
	records, err := b.store.LoadBudget(ctx)
	if err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, record := range records {
		raw, err := hex.DecodeString(record.Key)
		if err != nil || len(raw) != sha256.Size {
			continue
		}
		var key [sha256.Size]byte
		copy(key[:], raw)
		limit := rate.Limit(record.Limit)
		if record.Configured {
			limit, record.Burst = policyLimit(Policy{Kind: BudgetKind(record.PolicyKind), Limit: uint32(record.Limit), WindowSeconds: record.Window, Revision: record.Revision})
		}
		held := rate.NewLimiter(limit, record.Burst)
		last := time.UnixMilli(record.LastUsed)
		held.SetLimitAt(last, limit)
		// Floor is the conservative reading of a fractional balance: it never
		// reconstructs more tokens than were recorded, so a restart waits the full
		// owed debt instead of refilling part of it.
		remaining := record.Burst - int(math.Floor(record.Tokens))
		if remaining > 0 {
			// Reserve in burst-sized chunks so a debt deeper than one burst is
			// reconstructed exactly.
			for remaining > 0 {
				n := min(remaining, record.Burst)
				held.ReserveN(last, n)
				remaining -= n
			}
		}
		b.entries[key] = &limiter{
			held: held, hold: time.UnixMilli(record.HoldUntil), last: last,
			configured: record.Configured, kind: BudgetKind(record.PolicyKind),
			limit: uint32(record.Limit), window: record.Window, revision: record.Revision,
		}
	}
	return nil
}

// recordLocked snapshots one entry for persistence. The caller holds b.mu.
func (b *budget) recordLocked(key [sha256.Size]byte, entry *limiter) BudgetRecord {
	entry.mu.Lock()
	defer entry.mu.Unlock()
	kind := entry.kind
	limit := float64(entry.held.Limit())
	if entry.configured {
		limit = float64(entry.limit)
	} else {
		kind = ""
	}
	return BudgetRecord{
		Key: hex.EncodeToString(key[:]), PolicyKind: string(kind), Configured: entry.configured,
		Limit: limit, Burst: entry.held.Burst(), Tokens: entry.held.TokensAt(entry.last),
		LastUsed: entry.last.UnixMilli(), HoldUntil: entry.hold.UnixMilli(), Window: entry.window, Revision: entry.revision,
	}
}

// persistLocked saves one entry after a charge or hold. The caller holds b.mu.
// A store failure fails the send closed: an unpersisted debt would refill on the
// next restart.
func (b *budget) persistLocked(key [sha256.Size]byte, entry *limiter) error {
	if b.store == nil {
		return nil
	}
	return b.store.SaveBudget(context.Background(), b.recordLocked(key, entry))
}

// budgetKey is the fixed 32-byte identity of one key: the kind, then the length of
// its value and the value, so no two kind/identity pairs spell the same bytes and
// no raw identity is retained.
func budgetKey(kind, id string) [sha256.Size]byte {
	digest := sha256.New()
	digest.Write([]byte(kind))
	digest.Write([]byte{0})
	var length [8]byte
	binary.BigEndian.PutUint64(length[:], uint64(len(id)))
	digest.Write(length[:])
	digest.Write([]byte(id))
	var key [sha256.Size]byte
	copy(key[:], digest.Sum(nil))
	return key
}

// policyKey is the own-key tag of one configured policy class. The indexer
// identity is part of the value, so an api and a grab key never share a limiter.
func policyKey(kind BudgetKind) string { return keyIndexer + ":" + string(kind) }

// policyLimit is the configured rate: Limit tokens per WindowSeconds, with a
// burst of Limit.
func policyLimit(p Policy) (rate.Limit, int) {
	return rate.Limit(float64(p.Limit) / float64(p.WindowSeconds)), int(p.Limit)
}

// valid reports whether the configured allowance is one this client can charge.
func (p Policy) valid() bool {
	if p.Kind != BudgetAPI && p.Kind != BudgetGrab {
		return false
	}
	if p.Limit < 1 || p.Limit > 1_000_000 {
		return false
	}
	if p.WindowSeconds < 1 || p.WindowSeconds > 604800 {
		return false
	}
	return p.Revision >= 1
}

// policyRefusal is the pre-send refusal of an allowance this client cannot honor.
func policyRefusal(field, detail string, attempts int) *Error {
	return &Error{
		Reason:   ReasonPolicyConflict,
		Params:   map[string]string{"policy": field, "detail": detail},
		Attempts: attempts,
	}
}

// budgetExhausted is the refusal of a call whose next key would overrun the cache.
func budgetExhausted(params map[string]string, attempts int) *Error {
	return &Error{Reason: ReasonBudgetExhausted, Params: params, Attempts: attempts}
}

// keysFull is the recorded refusal of a new identity at the cache bound.
func keysFull(attempts int) *Error {
	return budgetExhausted(map[string]string{"limit": "budget_keys", "max": strconv.Itoa(budgetKeys)}, attempts)
}

// entryLocked returns the limiter of kind/id, creating it while the cache has room
// and some entry is idle enough to go. The caller holds b.mu, so a lookup, a
// policy adoption and an eviction cannot interleave with another caller's charge
// or hold on the same key.
func (b *budget) entryLocked(kind, id string, at time.Time, limit rate.Limit, burst int, policy *Policy) (*limiter, *Error) {
	key := budgetKey(kind, id)
	if entry, ok := b.entries[key]; ok {
		if refusal := entry.adopt(at, limit, burst, policy); refusal != nil {
			return nil, refusal
		}
		return entry, nil
	}
	if len(b.entries) >= budgetKeys {
		if !b.evictIdle(at) {
			return nil, keysFull(0)
		}
	}
	entry := &limiter{held: rate.NewLimiter(limit, burst), last: at}
	if policy != nil {
		entry.configured = true
		entry.kind, entry.limit, entry.window, entry.revision = policy.Kind, policy.Limit, policy.WindowSeconds, policy.Revision
	}
	b.entries[key] = entry
	return entry, nil
}

// adopt reconciles the cached limiter with the policy this call carries. An
// unconfigured entry never becomes configured, and a configured entry never
// becomes unconfigured. A higher revision edits the limiter in place, so the
// debt and any live hold survive; a stale revision or a changed value under the
// same revision refuses before the call can charge.
func (l *limiter) adopt(at time.Time, limit rate.Limit, burst int, policy *Policy) *Error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if policy == nil {
		if l.configured {
			return policyRefusal("kind", "configured", 0)
		}
		return nil
	}
	if !l.configured {
		return policyRefusal("kind", "unconfigured", 0)
	}
	if at.Before(l.last) {
		// A clock that moved backwards cannot prove the retained debt safe, so the
		// policy is refused rather than reinterpreted.
		return policyRefusal("revision", "clock", 0)
	}
	switch {
	case policy.Revision < l.revision:
		return policyRefusal("revision", "stale", 0)
	case policy.Revision == l.revision:
		if policy.Limit != l.limit || policy.WindowSeconds != l.window {
			return policyRefusal("revision", "conflict", 0)
		}
		return nil
	default:
		// A monotone edit keeps the token debt: SetLimitAt/SetBurstAt advance the
		// existing limiter under its old values before applying the new ones.
		l.held.SetLimitAt(at, limit)
		l.held.SetBurstAt(at, burst)
		l.kind, l.limit, l.window, l.revision = policy.Kind, policy.Limit, policy.WindowSeconds, policy.Revision
		return nil
	}
}

// evictIdle removes lazy entries nothing is waiting on, nothing holds, and whose
// allowance a fresh limiter could not improve. It reports whether it removed one.
// The caller holds b.mu.
func (b *budget) evictIdle(at time.Time) bool {
	removed := false
	for key, entry := range b.entries {
		entry.mu.Lock()
		safe := entry.waits == 0 && !at.Before(entry.hold) && !at.Before(entry.last) && at.Sub(entry.last) >= budgetIdle
		if safe {
			// Reclaiming an entry that has not refilled its burst would grant a
			// fresh burst and replenish debt, so it is retained.
			safe = entry.held.TokensAt(at) >= float64(entry.held.Burst())
		}
		entry.mu.Unlock()
		if !safe {
			continue
		}
		delete(b.entries, key)
		if b.store != nil {
			_ = b.store.DeleteBudget(context.Background(), hex.EncodeToString(key[:]))
		}
		removed = true
	}
	return removed
}

// reserve spends one token of kind/id at at and returns the wait it asked for with
// the release of that wait's accounting. The wait is the larger of the limiter's
// own delay and a hold the peer asked for, so a Retry-After is waited once, here,
// and not again by the caller. The token stays spent whatever the caller does next;
// the release is called once the wait is over, so an entry nothing waits on any
// more can be evicted and a completed request never pins its key.
func (b *budget) reserve(kind, id string, at time.Time, limit rate.Limit, burst int, policy *Policy) (time.Duration, func(), *Error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	entry, refusal := b.entryLocked(kind, id, at, limit, burst, policy)
	if refusal != nil {
		return 0, nil, refusal
	}
	entry.mu.Lock()
	reservation := entry.held.ReserveN(at, 1)
	if !reservation.OK() {
		entry.mu.Unlock()
		return 0, nil, budgetExhausted(map[string]string{"limit": kind, "burst": strconv.Itoa(burst)}, 0)
	}
	delay := reservation.DelayFrom(at)
	if held := entry.hold.Sub(at); held > delay {
		delay = held
	}
	entry.waits++
	entry.last = at
	entry.mu.Unlock()
	if err := b.persistLocked(budgetKey(kind, id), entry); err != nil {
		entry.mu.Lock()
		entry.waits--
		entry.mu.Unlock()
		return 0, nil, budgetExhausted(map[string]string{"limit": "budget_store"}, 0)
	}
	return delay, func() {
		entry.mu.Lock()
		entry.waits--
		entry.mu.Unlock()
	}, nil
}

// hold keeps kind/id from charging anything before until. A peer that named a
// Retry-After has said when it will answer again, and a key nothing has charged
// yet needs no hold. The lookup and installation hold b.mu, so an eviction cannot
// remove the entry between them.
func (b *budget) hold(kind, id string, until time.Time) {
	_ = b.holdChecked(kind, id, until)
}

// holdChecked installs a hold and reports whether it reached the durable store.
func (b *budget) holdChecked(kind, id string, until time.Time) error {
	key := budgetKey(kind, id)
	b.mu.Lock()
	defer b.mu.Unlock()
	entry, ok := b.entries[key]
	if !ok {
		return nil
	}
	entry.mu.Lock()
	if until.After(entry.hold) {
		entry.hold = until
	}
	entry.mu.Unlock()
	return b.persistLocked(key, entry)
}

// size is how many keys the cache holds, for a proof that the bound is the
// recorded one.
func (b *budget) size() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.entries)
}
