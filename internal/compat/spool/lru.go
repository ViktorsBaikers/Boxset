package spool

import "container/list"

// DefaultCapBytes is the initial spool LRU cap: 256 MiB of spooled
// gzip bodies on disk (REQ-011). Memory stays bounded regardless:
// serving streams through one fixed buffer.
const DefaultCapBytes int64 = 256 << 20

// entry is one spooled body under LRU accounting.
type entry struct {
	hash string
	meta Meta
	elem *list.Element
}

// lru tracks entries by recency; total is summed gzip bytes.
type lru struct {
	capBytes int64
	total    int64
	order    *list.List // front = most recent
	byHash   map[string]*entry
}

func newLRU(capBytes int64) *lru {
	return &lru{capBytes: capBytes, order: list.New(), byHash: map[string]*entry{}}
}

func (l *lru) get(hash string) (Meta, bool) {
	e, ok := l.byHash[hash]
	if !ok {
		return Meta{}, false
	}
	l.order.MoveToFront(e.elem)
	return e.meta, true
}

// put inserts or replaces one entry and evicts least-recently-used
// entries (never the just-put one, whose size the caller already
// bounded by the cap) until the total fits. Evicted hashes return
// for the caller to unlink outside the lock's accounting section.
func (l *lru) put(meta Meta) []string {
	if old, ok := l.byHash[meta.Hash]; ok {
		l.total -= old.meta.GZBytes
		l.order.Remove(old.elem)
		delete(l.byHash, meta.Hash)
	}
	e := &entry{hash: meta.Hash, meta: meta}
	e.elem = l.order.PushFront(e.hash)
	l.byHash[meta.Hash] = e
	l.total += meta.GZBytes
	var evicted []string
	for l.total > l.capBytes {
		back := l.order.Back()
		if back == nil {
			break
		}
		victimHash := back.Value.(string)
		victim := l.byHash[victimHash]
		l.order.Remove(back)
		delete(l.byHash, victimHash)
		l.total -= victim.meta.GZBytes
		evicted = append(evicted, victimHash)
	}
	return evicted
}

func (l *lru) remove(hash string) {
	e, ok := l.byHash[hash]
	if !ok {
		return
	}
	l.order.Remove(e.elem)
	delete(l.byHash, hash)
	l.total -= e.meta.GZBytes
}

func (l *lru) clear() []string {
	hashes := make([]string, 0, len(l.byHash))
	for h := range l.byHash {
		hashes = append(hashes, h)
	}
	l.byHash = map[string]*entry{}
	l.order.Init()
	l.total = 0
	return hashes
}

func (l *lru) len() int { return len(l.byHash) }
