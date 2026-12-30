// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

// Failing-first hermetic proof for eshu-hq/eshu#13212 Decision 1/2: a
// canonical CVE claim inherits the earliest alias stamp atomically via one
// batched fallback SELECT before the write-once INSERT, while a
// zero-fallback batch issues exactly the pre-#13212 statements.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
)

// firstSeen13212ExecArgs returns the single INSERT's key/at/source arrays.
func firstSeen13212ExecArgs(t *testing.T, fakeDB *fakeExecQueryer) ([]string, []time.Time, []string) {
	t.Helper()
	if len(fakeDB.execs) != 1 {
		t.Fatalf("execs = %d, want 1", len(fakeDB.execs))
	}
	if fakeDB.execs[0].query != claimSupplyChainImpactFirstSeenQuery {
		t.Fatalf("exec query = %q, want the write-once claim query", fakeDB.execs[0].query)
	}
	if strings.Contains(fakeDB.execs[0].query, "DO UPDATE") {
		t.Fatalf("claim query must stay ON CONFLICT DO NOTHING:\n%s", fakeDB.execs[0].query)
	}
	return fakeDB.execs[0].args[0].([]string), fakeDB.execs[0].args[1].([]time.Time), fakeDB.execs[0].args[2].([]string)
}

func TestClaimFirstSeenZeroFallbackFastPath13212(t *testing.T) {
	t.Parallel()
	key := "supply_chain_impact:CVE-2026-13212:CVE-2026-13212:pkg"
	now := time.Date(2026, time.December, 15, 12, 0, 0, 0, time.UTC)
	fakeDB := &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{{key, now, "ghsa"}}}}}
	tx := newSupplyChainImpactTxForTest(firstSeenFakeTx{fakeExecQueryer: fakeDB}, nil)
	stamps, err := tx.ClaimSupplyChainImpactFirstSeen(context.Background(), []supplychaincore.SupplyChainImpactFirstSeenClaim{
		{StableKey: key, PublishSource: "ghsa"},
	}, now)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if got := stamps[key]; !got.FirstSeenAt.Equal(now) || got.PublishSource != "ghsa" {
		t.Fatalf("stamp = %+v, want (%v, ghsa)", got, now)
	}
	if len(fakeDB.queries) != 1 {
		t.Fatalf("queries = %d, want exactly 1 resolve SELECT (zero extra SQL)", len(fakeDB.queries))
	}
	if fakeDB.queries[0].query != resolveSupplyChainImpactFirstSeenQuery {
		t.Fatalf("query = %q, want resolve query only", fakeDB.queries[0].query)
	}
	keys, ats, sources := firstSeen13212ExecArgs(t, fakeDB)
	if len(keys) != 1 || keys[0] != key || !ats[0].Equal(now) || sources[0] != "ghsa" {
		t.Fatalf("exec args = (%v, %v, %v), want single now/ghsa row", keys, ats, sources)
	}
}

func TestClaimFirstSeenFallbackInheritance13212(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 15, 12, 0, 0, 0, time.UTC)
	early := now.Add(-72 * time.Hour)
	late := now.Add(-48 * time.Hour)
	canon := "supply_chain_impact:CVE-2026-13212:CVE-2026-13212:pkg"
	aliasWithCVE := "supply_chain_impact:CVE-2026-13212:GHSA-aaaa:pkg"
	aliasNoCVE := "supply_chain_impact::GHSA-aaaa:pkg"

	tests := []struct {
		name       string
		fallbacks  [][]any
		offeredAt  time.Time
		wantAt     time.Time
		wantSource string
	}{
		{name: "earliest across both alias key shapes wins atomically", fallbacks: [][]any{{aliasWithCVE, late, "nvd"}, {aliasNoCVE, early, "ghsa"}}, wantAt: early, wantSource: "ghsa"},
		{name: "earlier cassette offer beats later fallback", fallbacks: [][]any{{aliasNoCVE, early, "ghsa"}}, offeredAt: early.Add(-time.Hour), wantAt: early.Add(-time.Hour), wantSource: "osv"},
		{name: "earlier fallback beats later offer", fallbacks: [][]any{{aliasNoCVE, early, "ghsa"}}, offeredAt: late, wantAt: early, wantSource: "ghsa"},
		{name: "no fallback row stamps now", fallbacks: nil, wantAt: now, wantSource: "osv"},
		{name: "zero-time fallback ignored", fallbacks: [][]any{{aliasNoCVE, time.Time{}, "ghsa"}}, wantAt: now, wantSource: "osv"},
		{name: "future fallback clamps to now and does not beat valid offer", fallbacks: [][]any{{aliasNoCVE, now.Add(time.Hour), "ghsa"}}, offeredAt: late, wantAt: late, wantSource: "osv"},
		{name: "future offer clamps to invalid so fallback at now wins", fallbacks: [][]any{{aliasNoCVE, now, "ghsa"}}, offeredAt: now.Add(time.Hour), wantAt: now, wantSource: "ghsa"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fakeDB := &fakeExecQueryer{queryResponses: []queueFakeRows{
				{rows: tc.fallbacks},
				{rows: [][]any{{canon, tc.wantAt, tc.wantSource}}},
			}}
			tx := newSupplyChainImpactTxForTest(firstSeenFakeTx{fakeExecQueryer: fakeDB}, nil)
			stamps, err := tx.ClaimSupplyChainImpactFirstSeen(context.Background(), []supplychaincore.SupplyChainImpactFirstSeenClaim{
				{StableKey: canon, PublishSource: "osv", OfferedAt: tc.offeredAt, FallbackKeys: []string{aliasWithCVE, aliasNoCVE}},
			}, now)
			if err != nil {
				t.Fatalf("claim: %v", err)
			}
			if got := stamps[canon]; !got.FirstSeenAt.Equal(tc.wantAt) || got.PublishSource != tc.wantSource {
				t.Fatalf("stamp = %+v, want (%v, %q)", got, tc.wantAt, tc.wantSource)
			}
			if len(fakeDB.queries) != 2 {
				t.Fatalf("queries = %d, want fallback SELECT + resolve SELECT", len(fakeDB.queries))
			}
			if fakeDB.queries[0].query != resolveSupplyChainImpactFirstSeenQuery || fakeDB.queries[1].query != resolveSupplyChainImpactFirstSeenQuery {
				t.Fatalf("queries = %q / %q, want both the PK resolve query", fakeDB.queries[0].query, fakeDB.queries[1].query)
			}
			fbKeys := fakeDB.queries[0].args[0].([]string)
			if len(fbKeys) != 2 || fbKeys[0] != aliasWithCVE || fbKeys[1] != aliasNoCVE {
				t.Fatalf("fallback query keys = %v, want both alias storage keys", fbKeys)
			}
			_, ats, sources := firstSeen13212ExecArgs(t, fakeDB)
			if !ats[0].Equal(tc.wantAt) || sources[0] != tc.wantSource {
				t.Fatalf("inserted pair = (%v, %q), want atomic (%v, %q)", ats[0], sources[0], tc.wantAt, tc.wantSource)
			}
		})
	}
}

// TestClaimFirstSeenFallbackTieAndHash13212 pins the deterministic tiebreak
// (storage_key ASC at equal instants) and sha256 hashing of long fallback
// keys through the same storage-key mapping as primary keys.
func TestClaimFirstSeenFallbackTieAndHash13212(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 15, 12, 0, 0, 0, time.UTC)
	early := now.Add(-72 * time.Hour)
	canon := "supply_chain_impact:CVE-2026-13213:CVE-2026-13213:pkg"
	keyB := "supply_chain_impact:CVE-2026-13213:GHSA-bbbb:pkg"
	keyA := "supply_chain_impact:CVE-2026-13213:GHSA-aaaa:pkg"

	fakeDB := &fakeExecQueryer{queryResponses: []queueFakeRows{
		{rows: [][]any{{keyB, early, "nvd"}, {keyA, early, "ghsa"}}},
		{rows: [][]any{{canon, early, "ghsa"}}},
	}}
	tx := newSupplyChainImpactTxForTest(firstSeenFakeTx{fakeExecQueryer: fakeDB}, nil)
	if _, err := tx.ClaimSupplyChainImpactFirstSeen(context.Background(), []supplychaincore.SupplyChainImpactFirstSeenClaim{
		{StableKey: canon, PublishSource: "osv", FallbackKeys: []string{keyB, keyA}},
	}, now); err != nil {
		t.Fatalf("claim: %v", err)
	}
	_, ats, sources := firstSeen13212ExecArgs(t, fakeDB)
	if !ats[0].Equal(early) || sources[0] != "ghsa" {
		t.Fatalf("tie pair = (%v, %q), want storage_key ASC winner (%v, ghsa)", ats[0], sources[0], early)
	}

	// Lexicographically smaller keyA with a later instant must not beat an
	// earlier keyB (tiebreak applies only when timestamps are equal).
	late := now.Add(-24 * time.Hour)
	fakeDBOrder := &fakeExecQueryer{queryResponses: []queueFakeRows{
		{rows: [][]any{{keyB, early, "nvd"}, {keyA, late, "ghsa"}}},
		{rows: [][]any{{canon, early, "nvd"}}},
	}}
	txOrder := newSupplyChainImpactTxForTest(firstSeenFakeTx{fakeExecQueryer: fakeDBOrder}, nil)
	if _, err := txOrder.ClaimSupplyChainImpactFirstSeen(context.Background(), []supplychaincore.SupplyChainImpactFirstSeenClaim{
		{StableKey: canon, PublishSource: "osv", FallbackKeys: []string{keyB, keyA}},
	}, now); err != nil {
		t.Fatalf("order claim: %v", err)
	}
	_, orderAts, orderSources := firstSeen13212ExecArgs(t, fakeDBOrder)
	if !orderAts[0].Equal(early) || orderSources[0] != "nvd" {
		t.Fatalf("earlier keyB pair = (%v, %q), want (%v, nvd) over later keyA", orderAts[0], orderSources[0], early)
	}

	longFallback := "supply_chain_impact:CVE-2026-13213:GHSA-long:" + strings.Repeat("v", 3000)
	longStorage, hashed := supplyChainImpactFirstSeenStorageKey(longFallback)
	if !hashed || !strings.HasPrefix(longStorage, "sha256:") {
		t.Fatalf("long fallback storage = %q hashed=%t, want sha256 digest", longStorage, hashed)
	}
	fakeDB2 := &fakeExecQueryer{queryResponses: []queueFakeRows{
		{rows: [][]any{{longStorage, early, "ghsa"}}},
		{rows: [][]any{{canon, early, "ghsa"}}},
	}}
	tx2 := newSupplyChainImpactTxForTest(firstSeenFakeTx{fakeExecQueryer: fakeDB2}, nil)
	stamps, err := tx2.ClaimSupplyChainImpactFirstSeen(context.Background(), []supplychaincore.SupplyChainImpactFirstSeenClaim{
		{StableKey: canon, PublishSource: "osv", FallbackKeys: []string{longFallback}},
	}, now)
	if err != nil {
		t.Fatalf("long fallback claim: %v", err)
	}
	if got := stamps[canon]; !got.FirstSeenAt.Equal(early) || got.PublishSource != "ghsa" {
		t.Fatalf("stamp = %+v, want hashed fallback (%v, ghsa)", got, early)
	}
	fbKeys := fakeDB2.queries[0].args[0].([]string)
	if len(fbKeys) != 1 || fbKeys[0] != longStorage {
		t.Fatalf("fallback query keys = %v, want [%s]", fbKeys, longStorage)
	}
}

func TestClaimFirstSeenFallbackErrors13212(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.December, 15, 12, 0, 0, 0, time.UTC)
	claim := []supplychaincore.SupplyChainImpactFirstSeenClaim{{
		StableKey:     "supply_chain_impact:CVE-2026-13214:CVE-2026-13214:pkg",
		PublishSource: "ghsa",
		FallbackKeys:  []string{"supply_chain_impact::GHSA-err:pkg"},
	}}

	queryBoom := errors.New("fallback-query-boom")
	txQuery := newSupplyChainImpactTxForTest(firstSeenFakeTx{fakeExecQueryer: &fakeExecQueryer{
		queryResponses: []queueFakeRows{{err: queryBoom}},
	}}, nil)
	if _, err := txQuery.ClaimSupplyChainImpactFirstSeen(context.Background(), claim, now); !errors.Is(err, queryBoom) {
		t.Fatalf("fallback query error = %v, want wrapped %v", err, queryBoom)
	}

	scanBoom := errors.New("fallback-scan-boom")
	txScan := newSupplyChainImpactTxForTest(firstSeenOneShotTx{oneShotRowsQueryer: oneShotRowsQueryer{rows: &oneShotScanErrRows{scanErr: scanBoom}}}, nil)
	if _, err := txScan.ClaimSupplyChainImpactFirstSeen(context.Background(), claim, now); !errors.Is(err, scanBoom) {
		t.Fatalf("fallback scan error = %v, want wrapped %v", err, scanBoom)
	}

	rowBoom := errors.New("fallback-rows-boom")
	txRows := newSupplyChainImpactTxForTest(firstSeenFakeTx{fakeExecQueryer: &fakeExecQueryer{
		queryResponses: []queueFakeRows{{rowErr: rowBoom}},
	}}, nil)
	if _, err := txRows.ClaimSupplyChainImpactFirstSeen(context.Background(), claim, now); !errors.Is(err, rowBoom) {
		t.Fatalf("fallback rows.Err() = %v, want wrapped %v", err, rowBoom)
	}
}

type firstSeenOneShotTx struct {
	oneShotRowsQueryer
}

func (firstSeenOneShotTx) Commit() error   { return nil }
func (firstSeenOneShotTx) Rollback() error { return nil }
