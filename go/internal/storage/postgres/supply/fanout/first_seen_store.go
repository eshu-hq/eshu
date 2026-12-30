// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"strings"
	"time"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
)

const (
	// SupplyChainImpactFirstSeenInlineKeyMaxBytes caps raw stable_fact_key
	// storage in supply_chain_impact_finding_first_seen. PostgreSQL B-tree v4
	// rejects index tuples larger than 2,704 bytes (SQLSTATE 54000); keys at
	// or below 1,024 bytes stay verbatim so existing stamp rows need no
	// backfill, while longer keys (or keys sharing the digest prefix) map
	// deterministically to "sha256:<hex>" (71 bytes).
	SupplyChainImpactFirstSeenInlineKeyMaxBytes = 1024
	supplyChainImpactFirstSeenHashedKeyPrefix   = "sha256:"
)

// SupplyChainImpactFirstSeenStorageKey returns the inline or hashed storage key for a stable first-seen key.
func SupplyChainImpactFirstSeenStorageKey(stableKey string) (storageKey string, hashed bool) {
	if len(stableKey) <= SupplyChainImpactFirstSeenInlineKeyMaxBytes &&
		!strings.HasPrefix(stableKey, supplyChainImpactFirstSeenHashedKeyPrefix) {
		return stableKey, false
	}
	sum := sha256.Sum256([]byte(stableKey))
	return fmt.Sprintf("%s%x", supplyChainImpactFirstSeenHashedKeyPrefix, sum), true
}

// This file implements the durable side of the #11031 finding first-seen
// stamp (contractsupply.SupplyChainImpactFirstSeenStore) on the production
// write transaction: one row per bounded storage key (raw stable_fact_key up
// to 1,024 bytes, or sha256:<hex> for longer or prefix-colliding keys) in
// supply_chain_impact_finding_first_seen (migration 357), claimed with
// INSERT ... ON CONFLICT DO NOTHING and resolved with a SELECT, both inside
// the write transaction after fencing admission. A rejected stale pass never
// reaches the claim; concurrent first claims of one key collapse on the
// primary key so exactly one row survives and every claimant resolves to it.
// The claim runs before the fact-row upsert in the same transaction, so the
// payload provenance the upsert persists carries the resolved stamp.
//
// The claim offers a pre-stamped payload's own instant (cassette replay)
// resolved against the write time in Go, never trusting a future offer: a
// replay keeps its original first-seen while clock skew clamps to now.

// ClaimSupplyChainImpactFirstSeenQuery inserts one stamp row per claimed key
// and keeps the existing row on conflict: the first writer wins, which is
// what makes concurrent first claims idempotent without serializing passes.
// The effective instant is resolved in Go (offer clamped to now), so the
// statement carries plain values and no per-row CASE.
const ClaimSupplyChainImpactFirstSeenQuery = `
INSERT INTO supply_chain_impact_finding_first_seen (stable_fact_key, first_seen_at, publish_source)
SELECT unnest($1::text[]), unnest($2::timestamptz[]), unnest($3::text[])
ON CONFLICT (stable_fact_key) DO NOTHING`

// ResolveSupplyChainImpactFirstSeenQuery reads back the surviving stamps for
// the claimed keys: existing rows for re-claims, the just-inserted rows for
// first writes.
const ResolveSupplyChainImpactFirstSeenQuery = `
SELECT stable_fact_key, first_seen_at, publish_source
FROM supply_chain_impact_finding_first_seen
WHERE stable_fact_key = ANY($1::text[])`

// firstSeenClaimEntry is one deduped primary claim: the first claim seen
// for its storage key, which alone supplies the inserted pair.
type firstSeenClaimEntry struct {
	storageKey string
	claim      contractsupply.SupplyChainImpactFirstSeenClaim
}

// ClaimSupplyChainImpactFirstSeen claims one durable stamp per stable key
// and resolves every claim to its surviving stamp. An empty claim set issues
// no statement. A claim failure fails the pass: a finding written without
// its stamp would silently drop out of the publish-to-finding cohort.
//
// #13212 alias inheritance: when no claim carries FallbackKeys this issues
// exactly the pre-#13212 statements. Otherwise one batched primary-key
// SELECT over every fallback storage key runs before the write-once INSERT,
// and each first canonical claim inherits its earliest alias stamp
// (instant and publish source together) when that stamp beats its offered
// instant and now. The INSERT stays ON CONFLICT DO NOTHING, so an existing
// canonical row is never overwritten and the least-privilege SELECT, INSERT
// grant is preserved.
func (t supplyChainImpactTx) ClaimSupplyChainImpactFirstSeen(
	ctx context.Context,
	claims []contractsupply.SupplyChainImpactFirstSeenClaim,
	now time.Time,
) (map[string]contractsupply.FirstSeenStamp, error) {
	entries := make([]firstSeenClaimEntry, 0, len(claims))
	stableToStorage := make(map[string]string, len(claims))
	seenStorage := make(map[string]struct{}, len(claims))
	hashedCount := 0
	for _, claim := range claims {
		if claim.StableKey == "" {
			continue
		}
		storageKey, hashed := SupplyChainImpactFirstSeenStorageKey(claim.StableKey)
		stableToStorage[claim.StableKey] = storageKey
		if _, ok := seenStorage[storageKey]; ok {
			continue
		}
		seenStorage[storageKey] = struct{}{}
		if hashed {
			hashedCount++
		}
		entries = append(entries, firstSeenClaimEntry{storageKey: storageKey, claim: claim})
	}
	stamps := make(map[string]contractsupply.FirstSeenStamp, len(stableToStorage))
	if len(entries) == 0 {
		return stamps, nil
	}
	if hashedCount > 0 {
		slog.InfoContext(ctx, "supply chain impact first-seen storage keys hashed",
			slog.Int("hashed_key_count", hashedCount),
		)
	}

	fallbackByStorage, err := t.resolveFirstSeenFallbacks(ctx, entries)
	if err != nil {
		return nil, err
	}

	keys := make([]string, 0, len(entries))
	ats := make([]time.Time, 0, len(entries))
	sources := make([]string, 0, len(entries))
	for _, entry := range entries {
		at, source := effectiveFirstSeenPair(entry.claim, fallbackByStorage, now)
		keys = append(keys, entry.storageKey)
		ats = append(ats, at)
		sources = append(sources, source)
	}
	if _, err := t.ExecContext(ctx, ClaimSupplyChainImpactFirstSeenQuery, keys, ats, sources); err != nil {
		return nil, fmt.Errorf("insert supply chain impact first seen: %w", err)
	}
	rows, err := t.QueryContext(ctx, ResolveSupplyChainImpactFirstSeenQuery, keys)
	if err != nil {
		return nil, fmt.Errorf("resolve supply chain impact first seen: %w", err)
	}
	defer func() { _ = rows.Close() }()
	byStorage := make(map[string]contractsupply.FirstSeenStamp, len(keys))
	for rows.Next() {
		var key string
		var at time.Time
		var source string
		if err := rows.Scan(&key, &at, &source); err != nil {
			return nil, fmt.Errorf("scan supply chain impact first seen: %w", err)
		}
		byStorage[key] = contractsupply.FirstSeenStamp{FirstSeenAt: at.UTC(), PublishSource: source}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read supply chain impact first seen: %w", err)
	}
	for stableKey, storageKey := range stableToStorage {
		if stamp, ok := byStorage[storageKey]; ok {
			stamps[stableKey] = stamp
		}
	}
	return stamps, nil
}

// resolveFirstSeenFallbacks reads every deduped fallback storage key's
// surviving stamp in one batched primary-key SELECT. It issues no statement
// when no entry carries a non-empty fallback (the zero-fallback fast path).
func (t supplyChainImpactTx) resolveFirstSeenFallbacks(ctx context.Context, entries []firstSeenClaimEntry) (map[string]contractsupply.FirstSeenStamp, error) {
	var fallbackStorageKeys []string
	seen := map[string]struct{}{}
	for _, entry := range entries {
		for _, fallback := range entry.claim.FallbackKeys {
			if fallback == "" {
				continue
			}
			storageKey, _ := SupplyChainImpactFirstSeenStorageKey(fallback)
			if _, ok := seen[storageKey]; ok {
				continue
			}
			seen[storageKey] = struct{}{}
			fallbackStorageKeys = append(fallbackStorageKeys, storageKey)
		}
	}
	if len(fallbackStorageKeys) == 0 {
		return nil, nil
	}
	rows, err := t.QueryContext(ctx, ResolveSupplyChainImpactFirstSeenQuery, fallbackStorageKeys)
	if err != nil {
		return nil, fmt.Errorf("resolve supply chain impact first seen fallbacks: %w", err)
	}
	defer func() { _ = rows.Close() }()
	byStorage := make(map[string]contractsupply.FirstSeenStamp, len(fallbackStorageKeys))
	for rows.Next() {
		var key string
		var at time.Time
		var source string
		if err := rows.Scan(&key, &at, &source); err != nil {
			return nil, fmt.Errorf("scan supply chain impact first seen fallback: %w", err)
		}
		byStorage[key] = contractsupply.FirstSeenStamp{FirstSeenAt: at.UTC(), PublishSource: source}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read supply chain impact first seen fallbacks: %w", err)
	}
	return byStorage, nil
}

// effectiveFirstSeenPair resolves the (instant, source) pair one claim
// inserts: min(valid offer, earliest fallback, now), where the winning
// side supplies both fields atomically. A valid offer at or before the
// earliest fallback keeps the claim's own pair; with no valid offer a
// fallback at or before now wins over stamping now.
func effectiveFirstSeenPair(claim contractsupply.SupplyChainImpactFirstSeenClaim, fallbackByStorage map[string]contractsupply.FirstSeenStamp, now time.Time) (time.Time, string) {
	effectiveAt := contractsupply.ResolveFirstSeenOffer(claim.OfferedAt, now)
	effectiveSource := claim.PublishSource
	var bestAt time.Time
	bestKey := ""
	bestSource := ""
	found := false
	for _, fallback := range claim.FallbackKeys {
		if fallback == "" {
			continue
		}
		storageKey, _ := SupplyChainImpactFirstSeenStorageKey(fallback)
		stamp, ok := fallbackByStorage[storageKey]
		if !ok || stamp.FirstSeenAt.IsZero() {
			continue
		}
		at := contractsupply.ResolveFirstSeenOffer(stamp.FirstSeenAt, now)
		if !found || at.Before(bestAt) || (at.Equal(bestAt) && storageKey < bestKey) {
			bestAt, bestKey, bestSource, found = at, storageKey, stamp.PublishSource, true
		}
	}
	if !found {
		return effectiveAt, effectiveSource
	}
	offerValid := !claim.OfferedAt.IsZero() && !claim.OfferedAt.After(now)
	if offerValid {
		if bestAt.Before(effectiveAt) {
			return bestAt, bestSource
		}
		return effectiveAt, effectiveSource
	}
	if !bestAt.After(effectiveAt) {
		return bestAt, bestSource
	}
	return effectiveAt, effectiveSource
}

// The offer clamp is contractsupply.ResolveFirstSeenOffer, called above:
// the production claim resolves offers exactly the way the unit-proven pure
// function does, so the two can never drift.
