// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readcache

import (
	"context"
	"net/http"
	"testing"
	"time"
)

func TestLRUStoreCapacityByteCapExpiryAndPurge(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	cfg := DefaultConfig()
	cfg.TTL = 10 * time.Second
	cfg.MaxEntries = 2
	cfg.MaxBytes = 20
	cfg.MaxEntryBytes = 15

	cache := NewWithClock(cfg, nil, clock)
	ctx := context.Background()

	mkKey := func(b byte) CacheKey {
		var k CacheKey
		k[0] = b
		return k
	}
	mkEntry := func(b byte, fam Family, payload string) *cachedEntry {
		return &cachedEntry{
			key:       mkKey(b),
			family:    fam,
			body:      []byte(payload),
			headers:   http.Header{"Content-Type": {"application/json"}},
			etag:      `W/"` + payload + `"`,
			storedAt:  now,
			expiresAt: now.Add(cfg.TTL),
			sizeBytes: int64(len(payload)),
		}
	}

	// Oversized entry (> MaxEntryBytes) is rejected without storing.
	cache.store.setIfEpoch(ctx, mkEntry(99, FamilySecurity, "1234567890123456"), cache.familyEpoch(FamilySecurity))
	if n, bytes := testCacheStats(cache); n != 0 || bytes != 0 {
		t.Fatalf("oversized entry stored: stats = (%d, %d), want (0, 0)", n, bytes)
	}

	// Insert two entries (total 10 bytes <= MaxBytes=20, count=2 <= MaxEntries=2).
	cache.store.setIfEpoch(ctx, mkEntry(1, FamilySecurity, "aaaaa"), cache.familyEpoch(FamilySecurity))
	cache.store.setIfEpoch(ctx, mkEntry(2, FamilySupplyChain, "bbbbb"), cache.familyEpoch(FamilySupplyChain))
	if n, bytes := testCacheStats(cache); n != 2 || bytes != 10 {
		t.Fatalf("stats = (%d, %d), want (2, 10)", n, bytes)
	}

	// Touch key 1 so key 2 becomes LRU.
	if _, ok := cache.store.get(ctx, mkKey(1)); !ok {
		t.Fatal("expected hit on key 1")
	}

	// Insert key 3 -> must evict LRU key 2 due to MaxEntries=2.
	cache.store.setIfEpoch(ctx, mkEntry(3, FamilyStatus, "ccccc"), cache.familyEpoch(FamilyStatus))
	if _, ok := cache.store.get(ctx, mkKey(2)); ok {
		t.Fatal("expected key 2 to be evicted by MaxEntries")
	}
	if _, ok := cache.store.get(ctx, mkKey(1)); !ok {
		t.Fatal("expected key 1 to remain")
	}
	if _, ok := cache.store.get(ctx, mkKey(3)); !ok {
		t.Fatal("expected key 3 to remain")
	}

	// Insert 15-byte entry -> total would be 25 > MaxBytes=20, so LRU key 1
	// (and key 3 if needed) must be evicted to fit within 20 bytes.
	cache.store.setIfEpoch(ctx, mkEntry(4, FamilySupplyChain, "123456789012345"), cache.familyEpoch(FamilySupplyChain))
	if n, bytes := testCacheStats(cache); n != 2 || bytes != 20 {
		t.Fatalf("after MaxBytes eviction stats = (%d, %d), want (2, 20)", n, bytes)
	}
	if _, ok := cache.store.get(ctx, mkKey(1)); ok {
		t.Fatal("expected key 1 to be evicted by MaxBytes")
	}

	// PurgeFamily removes only FamilySupplyChain (key 4), keeping FamilyStatus (key 3).
	if purged := cache.PurgeFamily(ctx, FamilySupplyChain); purged != 1 {
		t.Fatalf("PurgeFamily(supply_chain) = %d, want 1", purged)
	}
	if _, ok := cache.store.get(ctx, mkKey(4)); ok {
		t.Fatal("expected key 4 to be purged")
	}
	if _, ok := cache.store.get(ctx, mkKey(3)); !ok {
		t.Fatal("expected key 3 (status) to survive supply_chain purge")
	}

	// Advance clock past TTL -> lazy expiry removes key 3 on Get.
	now = now.Add(11 * time.Second)
	if _, ok := cache.store.get(ctx, mkKey(3)); ok {
		t.Fatal("expected key 3 to expire on Get")
	}
	if n, bytes := testCacheStats(cache); n != 0 || bytes != 0 {
		t.Fatalf("after expiry stats = (%d, %d), want (0, 0)", n, bytes)
	}
}

func testCacheStats(c *Cache) (int, int64) {
	c.store.mu.Lock()
	defer c.store.mu.Unlock()
	return c.store.lru.Len(), c.store.totalBytes
}

func TestLRUStoreTailSweepExpiredOnSet(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	cfg := DefaultConfig()
	cfg.TTL = 5 * time.Second
	cfg.MaxEntries = 10
	cfg.MaxBytes = 1024

	cache := NewWithClock(cfg, nil, clock)
	ctx := context.Background()

	var k1, k2 CacheKey
	k1[0], k2[0] = 1, 2
	cache.store.setIfEpoch(ctx, &cachedEntry{
		key: k1, family: FamilySecurity, body: []byte("old"),
		storedAt: now, expiresAt: now.Add(5 * time.Second), sizeBytes: 3,
	}, cache.familyEpoch(FamilySecurity))

	now = now.Add(6 * time.Second)
	cache.store.setIfEpoch(ctx, &cachedEntry{
		key: k2, family: FamilySecurity, body: []byte("new"),
		storedAt: now, expiresAt: now.Add(5 * time.Second), sizeBytes: 3,
	}, cache.familyEpoch(FamilySecurity))

	if n, bytes := testCacheStats(cache); n != 1 || bytes != 3 {
		t.Fatalf("after tail sweep stats = (%d, %d), want (1, 3)", n, bytes)
	}
}
