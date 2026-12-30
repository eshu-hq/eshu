// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout

// Failing-first hermetic proof for eshu-hq/eshu#13212 Decision 1/2: a
// canonical CVE claim inherits the earliest alias stamp atomically via one
// batched fallback SELECT before the write-once INSERT, while a
// zero-fallback batch issues exactly the pre-#13212 statements.

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

// firstSeen13212ExecArgs returns the single INSERT's key/at/source arrays.
func firstSeen13212ExecArgs(t *testing.T, fakeDB *fake.ExecQueryer) ([]string, []time.Time, []string) {
	t.Helper()
	if len(fakeDB.Execs) != 1 {
		t.Fatalf("execs = %d, want 1", len(fakeDB.Execs))
	}
	if fakeDB.Execs[0].Query != ClaimSupplyChainImpactFirstSeenQuery {
		t.Fatalf("exec query = %q, want the write-once claim query", fakeDB.Execs[0].Query)
	}
	if strings.Contains(fakeDB.Execs[0].Query, "DO UPDATE") {
		t.Fatalf("claim query must stay ON CONFLICT DO NOTHING:\n%s", fakeDB.Execs[0].Query)
	}
	return fakeDB.Execs[0].Args[0].([]string), fakeDB.Execs[0].Args[1].([]time.Time), fakeDB.Execs[0].Args[2].([]string)
}

func TestClaimFirstSeenZeroFallbackFastPath13212(t *testing.T) {
	t.Parallel()
	key := "supply_chain_impact:CVE-2026-13212:CVE-2026-13212:pkg"
	now := time.Date(2026, time.December, 15, 12, 0, 0, 0, time.UTC)
	fakeDB := &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{{key, now, "ghsa"}}}}}
	tx := ViewSupplyChainImpactTx(firstSeenFakeTx{ExecQueryer: fakeDB}, nil, nil, nil, 0, 0)
	stamps, err := tx.ClaimSupplyChainImpactFirstSeen(context.Background(), []supplychaincore.SupplyChainImpactFirstSeenClaim{
		{StableKey: key, PublishSource: "ghsa"},
	}, now)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if got := stamps[key]; !got.FirstSeenAt.Equal(now) || got.PublishSource != "ghsa" {
		t.Fatalf("stamp = %+v, want (%v, ghsa)", got, now)
	}
	if len(fakeDB.Queries) != 1 {
		t.Fatalf("queries = %d, want exactly 1 resolve SELECT (zero extra SQL)", len(fakeDB.Queries))
	}
	if fakeDB.Queries[0].Query != ResolveSupplyChainImpactFirstSeenQuery {
		t.Fatalf("query = %q, want resolve query only", fakeDB.Queries[0].Query)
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
			fakeDB := &fake.ExecQueryer{QueryResponses: []fake.Rows{
				{Data: tc.fallbacks},
				{Data: [][]any{{canon, tc.wantAt, tc.wantSource}}},
			}}
			tx := ViewSupplyChainImpactTx(firstSeenFakeTx{ExecQueryer: fakeDB}, nil, nil, nil, 0, 0)
			stamps, err := tx.ClaimSupplyChainImpactFirstSeen(context.Background(), []supplychaincore.SupplyChainImpactFirstSeenClaim{
				{StableKey: canon, PublishSource: "osv", OfferedAt: tc.offeredAt, FallbackKeys: []string{aliasWithCVE, aliasNoCVE}},
			}, now)
			if err != nil {
				t.Fatalf("claim: %v", err)
			}
			if got := stamps[canon]; !got.FirstSeenAt.Equal(tc.wantAt) || got.PublishSource != tc.wantSource {
				t.Fatalf("stamp = %+v, want (%v, %q)", got, tc.wantAt, tc.wantSource)
			}
			if len(fakeDB.Queries) != 2 {
				t.Fatalf("queries = %d, want fallback SELECT + resolve SELECT", len(fakeDB.Queries))
			}
			if fakeDB.Queries[0].Query != ResolveSupplyChainImpactFirstSeenQuery || fakeDB.Queries[1].Query != ResolveSupplyChainImpactFirstSeenQuery {
				t.Fatalf("queries = %q / %q, want both the PK resolve query", fakeDB.Queries[0].Query, fakeDB.Queries[1].Query)
			}
			fbKeys := fakeDB.Queries[0].Args[0].([]string)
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

	fakeDB := &fake.ExecQueryer{QueryResponses: []fake.Rows{
		{Data: [][]any{{keyB, early, "nvd"}, {keyA, early, "ghsa"}}},
		{Data: [][]any{{canon, early, "ghsa"}}},
	}}
	tx := ViewSupplyChainImpactTx(firstSeenFakeTx{ExecQueryer: fakeDB}, nil, nil, nil, 0, 0)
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
	fakeDBOrder := &fake.ExecQueryer{QueryResponses: []fake.Rows{
		{Data: [][]any{{keyB, early, "nvd"}, {keyA, late, "ghsa"}}},
		{Data: [][]any{{canon, early, "nvd"}}},
	}}
	txOrder := ViewSupplyChainImpactTx(firstSeenFakeTx{ExecQueryer: fakeDBOrder}, nil, nil, nil, 0, 0)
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
	longStorage, hashed := SupplyChainImpactFirstSeenStorageKey(longFallback)
	if !hashed || !strings.HasPrefix(longStorage, "sha256:") {
		t.Fatalf("long fallback storage = %q hashed=%t, want sha256 digest", longStorage, hashed)
	}
	fakeDB2 := &fake.ExecQueryer{QueryResponses: []fake.Rows{
		{Data: [][]any{{longStorage, early, "ghsa"}}},
		{Data: [][]any{{canon, early, "ghsa"}}},
	}}
	tx2 := ViewSupplyChainImpactTx(firstSeenFakeTx{ExecQueryer: fakeDB2}, nil, nil, nil, 0, 0)
	stamps, err := tx2.ClaimSupplyChainImpactFirstSeen(context.Background(), []supplychaincore.SupplyChainImpactFirstSeenClaim{
		{StableKey: canon, PublishSource: "osv", FallbackKeys: []string{longFallback}},
	}, now)
	if err != nil {
		t.Fatalf("long fallback claim: %v", err)
	}
	if got := stamps[canon]; !got.FirstSeenAt.Equal(early) || got.PublishSource != "ghsa" {
		t.Fatalf("stamp = %+v, want hashed fallback (%v, ghsa)", got, early)
	}
	fbKeys := fakeDB2.Queries[0].Args[0].([]string)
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
	txQuery := ViewSupplyChainImpactTx(firstSeenFakeTx{ExecQueryer: &fake.ExecQueryer{
		QueryResponses: []fake.Rows{{FailWith: queryBoom}},
	}}, nil, nil, nil, 0, 0)
	if _, err := txQuery.ClaimSupplyChainImpactFirstSeen(context.Background(), claim, now); !errors.Is(err, queryBoom) {
		t.Fatalf("fallback query error = %v, want wrapped %v", err, queryBoom)
	}

	scanBoom := errors.New("fallback-scan-boom")
	txScan := ViewSupplyChainImpactTx(firstSeenOneShotTx{firstSeenOneShotQueryer: firstSeenOneShotQueryer{rows: &firstSeenScanErrRows{scanErr: scanBoom}}}, nil, nil, nil, 0, 0)
	if _, err := txScan.ClaimSupplyChainImpactFirstSeen(context.Background(), claim, now); !errors.Is(err, scanBoom) {
		t.Fatalf("fallback scan error = %v, want wrapped %v", err, scanBoom)
	}

	rowBoom := errors.New("fallback-rows-boom")
	txRows := ViewSupplyChainImpactTx(firstSeenFakeTx{ExecQueryer: &fake.ExecQueryer{
		QueryResponses: []fake.Rows{{IterErr: rowBoom}},
	}}, nil, nil, nil, 0, 0)
	if _, err := txRows.ClaimSupplyChainImpactFirstSeen(context.Background(), claim, now); !errors.Is(err, rowBoom) {
		t.Fatalf("fallback rows.Err() = %v, want wrapped %v", err, rowBoom)
	}
}

type firstSeenOneShotQueryer struct{ rows db.Rows }

func (q firstSeenOneShotQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("unexpected exec")
}

func (q firstSeenOneShotQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return q.rows, nil
}

type firstSeenScanErrRows struct {
	seen    bool
	scanErr error
}

func (r *firstSeenScanErrRows) Next() bool {
	if r.seen {
		return false
	}
	r.seen = true
	return true
}
func (r *firstSeenScanErrRows) Scan(...any) error { return r.scanErr }
func (r *firstSeenScanErrRows) Err() error        { return nil }
func (r *firstSeenScanErrRows) Close() error      { return nil }

type firstSeenOneShotTx struct {
	firstSeenOneShotQueryer
}

func (firstSeenOneShotTx) Commit() error   { return nil }
func (firstSeenOneShotTx) Rollback() error { return nil }
