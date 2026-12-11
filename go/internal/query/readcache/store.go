// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readcache

import (
	"container/list"
	"context"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// cachedEntry is an immutable response stored in the bounded LRU cache.
// Callers must never mutate body or headers after construction.
type cachedEntry struct {
	key       CacheKey
	family    Family
	body      []byte
	headers   http.Header
	etag      string
	storedAt  time.Time
	expiresAt time.Time
	sizeBytes int64
}

// Cache holds the bounded LRU store, refcounted singleflight table, per-family
// purge epochs (guarded atomically with store writes), and telemetry handle
// shared across requests.
type Cache struct {
	cfg         Config
	instruments *telemetry.Instruments
	now         func() time.Time
	store       *lruStore
	flights     *flightTable
}

// New constructs a Cache with the wall clock.
func New(cfg Config, instruments *telemetry.Instruments) *Cache {
	return NewWithClock(cfg, instruments, time.Now)
}

// NewWithClock constructs a Cache with an injectable clock for deterministic
// expiry and Age tests.
func NewWithClock(cfg Config, instruments *telemetry.Instruments, now func() time.Time) *Cache {
	if now == nil {
		now = time.Now
	}
	epochs := make(map[Family]uint64, len(allFamilies))
	for _, f := range allFamilies {
		epochs[f] = 0
	}
	return &Cache{
		cfg:         cfg,
		instruments: instruments,
		now:         now,
		store: &lruStore{
			cfg:         cfg,
			instruments: instruments,
			now:         now,
			lru:         list.New(),
			entries:     make(map[CacheKey]*list.Element),
			epochs:      epochs,
		},
		flights: newFlightTable(),
	}
}

// PurgeFamily atomically advances family's purge epoch (so in-flight fetches
// that started before the purge cannot write stale entries or be joined by new
// callers) and evicts every cached entry belonging to family, returning the
// count removed.
func (c *Cache) PurgeFamily(ctx context.Context, family Family) int {
	if c == nil {
		return 0
	}
	return c.store.purgeFamily(ctx, family)
}

// familyEpoch reads the current purge epoch for family.
func (c *Cache) familyEpoch(family Family) uint64 {
	if c == nil {
		return 0
	}
	return c.store.familyEpoch(family)
}

// Stats returns the current entry count and payload byte footprint stored in
// the cache.
func (c *Cache) Stats() (entries int, totalBytes int64) {
	if c == nil {
		return 0, 0
	}
	return c.store.stats()
}

type lruStore struct {
	cfg         Config
	instruments *telemetry.Instruments
	now         func() time.Time

	mu         sync.Mutex
	lru        *list.List
	entries    map[CacheKey]*list.Element
	epochs     map[Family]uint64
	totalBytes int64
}

func (s *lruStore) familyEpoch(family Family) uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.epochs[family]
}

func (s *lruStore) stats() (int, int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lru.Len(), s.totalBytes
}

func (s *lruStore) get(ctx context.Context, key CacheKey) (*cachedEntry, bool) {
	now := s.now()

	s.mu.Lock()
	elem, ok := s.entries[key]
	if !ok {
		s.mu.Unlock()
		return nil, false
	}
	entry := elem.Value.(*cachedEntry)
	if !now.Before(entry.expiresAt) {
		s.removeElementLocked(elem, entry)
		entriesCount := int64(s.lru.Len())
		totalBytes := s.totalBytes
		s.mu.Unlock()

		s.instruments.RecordQueryReadCacheEviction(ctx, string(entry.family), telemetry.QueryReadCacheEvictionExpired, 1)
		s.instruments.RecordQueryReadCacheSize(ctx, entriesCount, totalBytes)
		return nil, false
	}
	s.lru.MoveToFront(elem)
	s.mu.Unlock()
	return entry, true
}

func (s *lruStore) set(ctx context.Context, entry *cachedEntry) {
	s.setWithEpochCheck(ctx, entry, false, 0)
}

func (s *lruStore) setIfEpoch(ctx context.Context, entry *cachedEntry, expectedEpoch uint64) {
	s.setWithEpochCheck(ctx, entry, true, expectedEpoch)
}

func (s *lruStore) setWithEpochCheck(ctx context.Context, entry *cachedEntry, checkEpoch bool, expectedEpoch uint64) {
	if s.cfg.TTL <= 0 || s.cfg.MaxEntries <= 0 || s.cfg.MaxBytes <= 0 {
		return
	}
	if entry == nil || len(entry.body) > s.cfg.MaxEntryBytes || entry.sizeBytes > s.cfg.MaxBytes {
		return
	}

	stored := &cachedEntry{
		key:       entry.key,
		family:    entry.family,
		body:      slices.Clone(entry.body),
		headers:   cloneHeader(entry.headers),
		etag:      entry.etag,
		storedAt:  entry.storedAt,
		expiresAt: entry.expiresAt,
		sizeBytes: int64(len(entry.body)),
	}

	now := s.now()
	var expiredCounts map[Family]int64
	var capacityCounts map[Family]int64

	s.mu.Lock()
	if checkEpoch && s.epochs[stored.family] != expectedEpoch {
		s.mu.Unlock()
		return
	}
	if existing, ok := s.entries[stored.key]; ok {
		s.removeElementLocked(existing, existing.Value.(*cachedEntry))
	}

	// Tail sweep expired entries before inserting.
	for back := s.lru.Back(); back != nil; {
		prev := back.Prev()
		backEntry := back.Value.(*cachedEntry)
		if !now.Before(backEntry.expiresAt) {
			s.removeElementLocked(back, backEntry)
			if expiredCounts == nil {
				expiredCounts = make(map[Family]int64)
			}
			expiredCounts[backEntry.family]++
			back = prev
			continue
		}
		break
	}

	elem := s.lru.PushFront(stored)
	s.entries[stored.key] = elem
	s.totalBytes += stored.sizeBytes

	// Enforce both MaxEntries and MaxBytes by LRU tail eviction.
	for s.lru.Len() > s.cfg.MaxEntries || s.totalBytes > s.cfg.MaxBytes {
		back := s.lru.Back()
		if back == nil || back == elem {
			break
		}
		backEntry := back.Value.(*cachedEntry)
		s.removeElementLocked(back, backEntry)
		if capacityCounts == nil {
			capacityCounts = make(map[Family]int64)
		}
		capacityCounts[backEntry.family]++
	}

	entriesCount := int64(s.lru.Len())
	totalBytes := s.totalBytes
	s.mu.Unlock()

	for fam, count := range expiredCounts {
		s.instruments.RecordQueryReadCacheEviction(ctx, string(fam), telemetry.QueryReadCacheEvictionExpired, count)
	}
	for fam, count := range capacityCounts {
		s.instruments.RecordQueryReadCacheEviction(ctx, string(fam), telemetry.QueryReadCacheEvictionCapacity, count)
	}
	s.instruments.RecordQueryReadCacheSize(ctx, entriesCount, totalBytes)
}

func (s *lruStore) purgeFamily(ctx context.Context, family Family) int {
	var purged int

	s.mu.Lock()
	s.epochs[family]++
	for elem := s.lru.Front(); elem != nil; {
		next := elem.Next()
		entry := elem.Value.(*cachedEntry)
		if entry.family == family {
			s.removeElementLocked(elem, entry)
			purged++
		}
		elem = next
	}
	entriesCount := int64(s.lru.Len())
	totalBytes := s.totalBytes
	s.mu.Unlock()

	if purged > 0 {
		s.instruments.RecordQueryReadCacheEviction(ctx, string(family), telemetry.QueryReadCacheEvictionPurge, int64(purged))
		s.instruments.RecordQueryReadCacheSize(ctx, entriesCount, totalBytes)
	}
	return purged
}

func (s *lruStore) removeElementLocked(elem *list.Element, entry *cachedEntry) {
	s.lru.Remove(elem)
	delete(s.entries, entry.key)
	s.totalBytes -= entry.sizeBytes
	if s.totalBytes < 0 {
		s.totalBytes = 0
	}
}

func cloneHeader(h http.Header) http.Header {
	if len(h) == 0 {
		return nil
	}
	out := make(http.Header, len(h))
	for k, vals := range h {
		out[k] = slices.Clone(vals)
	}
	return out
}
