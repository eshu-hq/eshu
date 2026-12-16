// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type firstSeenFakeTx struct {
	*fakeExecQueryer
	queryErr error
}

func (f firstSeenFakeTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	if f.queryErr != nil {
		return nil, f.queryErr
	}
	return f.fakeExecQueryer.QueryContext(ctx, query, args...)
}

func (f firstSeenFakeTx) Commit() error   { return nil }
func (f firstSeenFakeTx) Rollback() error { return nil }

type firstSeenCaptureLogHandler struct {
	mu      sync.Mutex
	records []slog.Record
}

func (h *firstSeenCaptureLogHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *firstSeenCaptureLogHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, r.Clone())
	return nil
}

func (h *firstSeenCaptureLogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *firstSeenCaptureLogHandler) WithGroup(string) slog.Handler      { return h }

func TestSupplyChainImpactFirstSeenStorageKeyBounds(t *testing.T) {
	t.Parallel()

	atLimit := "supply_chain_impact:" + strings.Repeat("a", supplyChainImpactFirstSeenInlineKeyMaxBytes-len("supply_chain_impact:"))
	if len(atLimit) != supplyChainImpactFirstSeenInlineKeyMaxBytes {
		t.Fatalf("len(atLimit) = %d, want %d", len(atLimit), supplyChainImpactFirstSeenInlineKeyMaxBytes)
	}
	got, hashed := supplyChainImpactFirstSeenStorageKey(atLimit)
	if hashed || got != atLimit {
		t.Fatalf("at-limit key = (%q, hashed=%t), want verbatim inline", got, hashed)
	}

	overLimit := atLimit + "b"
	sum := sha256.Sum256([]byte(overLimit))
	wantOver := "sha256:" + hex.EncodeToString(sum[:])
	gotOver, hashedOver := supplyChainImpactFirstSeenStorageKey(overLimit)
	if !hashedOver || gotOver != wantOver {
		t.Fatalf("over-limit key = (%q, hashed=%t), want (%q, true)", gotOver, hashedOver, wantOver)
	}
	if len(gotOver) != 71 {
		t.Fatalf("len(hashed key) = %d, want 71", len(gotOver))
	}

	prefixedShort := "sha256:short-collision-candidate"
	sumPrefixed := sha256.Sum256([]byte(prefixedShort))
	wantPrefixed := "sha256:" + hex.EncodeToString(sumPrefixed[:])
	gotPrefixed, hashedPrefixed := supplyChainImpactFirstSeenStorageKey(prefixedShort)
	if !hashedPrefixed || gotPrefixed != wantPrefixed {
		t.Fatalf("prefixed short key = (%q, hashed=%t), want (%q, true)", gotPrefixed, hashedPrefixed, wantPrefixed)
	}
}

func TestClaimSupplyChainImpactFirstSeenHashesOversizedAndDeduplicates(t *testing.T) {
	// Captures default slog output; intentionally not t.Parallel().
	capture := &firstSeenCaptureLogHandler{}
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(capture))
	t.Cleanup(func() { slog.SetDefault(prevLogger) })

	shortKey := "supply_chain_impact:CVE-2026-1:pkg:pypi/short"
	longKey := "supply_chain_impact:CVE-2026-2:" + strings.Repeat("v", 3000)
	longStorageKey, longHashed := supplyChainImpactFirstSeenStorageKey(longKey)
	if !longHashed {
		t.Fatal("expected longKey to hash")
	}

	now := time.Date(2026, time.December, 15, 21, 0, 0, 0, time.UTC)
	earlier := now.Add(-10 * time.Minute)
	fakeDB := &fakeExecQueryer{
		queryResponses: []queueFakeRows{{
			rows: [][]any{
				{shortKey, now, "nvd"},
				{longStorageKey, earlier, "osv"},
			},
		}},
	}
	tx := supplyChainImpactTx{tx: firstSeenFakeTx{fakeExecQueryer: fakeDB}}

	claims := []supplychaincore.SupplyChainImpactFirstSeenClaim{
		{StableKey: "", OfferedAt: now, PublishSource: "ignored"},
		{StableKey: shortKey, OfferedAt: now, PublishSource: "nvd"},
		{StableKey: longKey, OfferedAt: earlier, PublishSource: "osv"},
		{StableKey: longKey, OfferedAt: now, PublishSource: "late-duplicate"},
	}

	stamps, err := tx.ClaimSupplyChainImpactFirstSeen(context.Background(), claims, now)
	if err != nil {
		t.Fatalf("ClaimSupplyChainImpactFirstSeen() error = %v, want nil", err)
	}
	if len(stamps) != 2 {
		t.Fatalf("len(stamps) = %d, want 2: %#v", len(stamps), stamps)
	}
	if got := stamps[shortKey]; !got.FirstSeenAt.Equal(now) || got.PublishSource != "nvd" {
		t.Fatalf("stamps[shortKey] = %+v, want (%v, nvd)", got, now)
	}
	if got := stamps[longKey]; !got.FirstSeenAt.Equal(earlier) || got.PublishSource != "osv" {
		t.Fatalf("stamps[longKey] = %+v, want (%v, osv)", got, earlier)
	}

	if len(fakeDB.execs) != 1 || len(fakeDB.queries) != 1 {
		t.Fatalf("execs=%d queries=%d, want 1 and 1", len(fakeDB.execs), len(fakeDB.queries))
	}
	execKeys := fakeDB.execs[0].args[0].([]string)
	execAts := fakeDB.execs[0].args[1].([]time.Time)
	execSources := fakeDB.execs[0].args[2].([]string)
	if len(execKeys) != 2 || execKeys[0] != shortKey || execKeys[1] != longStorageKey {
		t.Fatalf("exec keys = %#v, want [%q %q]", execKeys, shortKey, longStorageKey)
	}
	if !execAts[1].Equal(earlier) || execSources[1] != "osv" {
		t.Fatalf("deduplicated longKey offer = (%v, %q), want first claim (%v, osv)", execAts[1], execSources[1], earlier)
	}
	queryKeys := fakeDB.queries[0].args[0].([]string)
	if len(queryKeys) != 2 || queryKeys[0] != shortKey || queryKeys[1] != longStorageKey {
		t.Fatalf("query keys = %#v, want [%q %q]", queryKeys, shortKey, longStorageKey)
	}

	var sawHashedCount int64 = -1
	for _, rec := range capture.records {
		if rec.Message == "supply chain impact first-seen storage keys hashed" {
			rec.Attrs(func(a slog.Attr) bool {
				if a.Key == "hashed_key_count" {
					sawHashedCount = a.Value.Int64()
				}
				return true
			})
		}
	}
	if sawHashedCount != 1 {
		t.Fatalf("logged hashed_key_count = %d, want 1", sawHashedCount)
	}
}

func TestClaimSupplyChainImpactFirstSeenInlineBatchEmitsNoHashedLog(t *testing.T) {
	capture := &firstSeenCaptureLogHandler{}
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(capture))
	t.Cleanup(func() { slog.SetDefault(prevLogger) })

	shortKey := "supply_chain_impact:CVE-2026-3:pkg:npm/short"
	now := time.Date(2026, time.December, 15, 21, 5, 0, 0, time.UTC)
	fakeDB := &fakeExecQueryer{
		queryResponses: []queueFakeRows{{
			rows: [][]any{{shortKey, now, "nvd"}},
		}},
	}
	tx := supplyChainImpactTx{tx: firstSeenFakeTx{fakeExecQueryer: fakeDB}}

	stamps, err := tx.ClaimSupplyChainImpactFirstSeen(context.Background(), []supplychaincore.SupplyChainImpactFirstSeenClaim{
		{StableKey: shortKey, OfferedAt: now, PublishSource: "nvd"},
	}, now)
	if err != nil {
		t.Fatalf("ClaimSupplyChainImpactFirstSeen() error = %v, want nil", err)
	}
	if len(stamps) != 1 || stamps[shortKey].PublishSource != "nvd" {
		t.Fatalf("stamps = %#v, want shortKey=nvd", stamps)
	}
	for _, rec := range capture.records {
		if rec.Message == "supply chain impact first-seen storage keys hashed" {
			t.Fatalf("inline batch unexpectedly logged hashed key message")
		}
	}
}

func TestClaimSupplyChainImpactFirstSeenEmptyAndErrors(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 15, 21, 10, 0, 0, time.UTC)
	emptyDB := &fakeExecQueryer{}
	tx := supplyChainImpactTx{tx: firstSeenFakeTx{fakeExecQueryer: emptyDB}}
	stamps, err := tx.ClaimSupplyChainImpactFirstSeen(context.Background(), []supplychaincore.SupplyChainImpactFirstSeenClaim{
		{StableKey: ""},
	}, now)
	if err != nil || len(stamps) != 0 || len(emptyDB.execs) != 0 || len(emptyDB.queries) != 0 {
		t.Fatalf("empty claims = (%#v, %v, execs=%d, queries=%d), want empty no-op", stamps, err, len(emptyDB.execs), len(emptyDB.queries))
	}

	execBoom := errors.New("exec boom")
	errExecTx := supplyChainImpactTx{tx: firstSeenFakeTx{fakeExecQueryer: &fakeExecQueryer{execErrors: []error{execBoom}}}}
	if _, err := errExecTx.ClaimSupplyChainImpactFirstSeen(context.Background(), []supplychaincore.SupplyChainImpactFirstSeenClaim{
		{StableKey: "supply_chain_impact:k1"},
	}, now); !errors.Is(err, execBoom) {
		t.Fatalf("exec error = %v, want wrapped %v", err, execBoom)
	}

	queryBoom := errors.New("query boom")
	errQueryTx := supplyChainImpactTx{tx: firstSeenFakeTx{fakeExecQueryer: &fakeExecQueryer{}, queryErr: queryBoom}}
	if _, err := errQueryTx.ClaimSupplyChainImpactFirstSeen(context.Background(), []supplychaincore.SupplyChainImpactFirstSeenClaim{
		{StableKey: "supply_chain_impact:k1"},
	}, now); !errors.Is(err, queryBoom) {
		t.Fatalf("query error = %v, want wrapped %v", err, queryBoom)
	}
}
