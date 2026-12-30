// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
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
	logBuf := logging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return slog.NewTextHandler(w, nil)
	})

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
	tx := newSupplyChainImpactTxForTest(firstSeenFakeTx{fakeExecQueryer: fakeDB}, nil)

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

	logOut := logBuf.String()
	if !strings.Contains(logOut, "supply chain impact first-seen storage keys hashed") || !strings.Contains(logOut, "hashed_key_count=1") {
		t.Fatalf("captured logs = %q, want hashed_key_count=1 message", logOut)
	}
}

func TestClaimSupplyChainImpactFirstSeenInlineBatchEmitsNoHashedLog(t *testing.T) {
	logBuf := logging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return slog.NewTextHandler(w, nil)
	})

	shortKey := "supply_chain_impact:CVE-2026-3:pkg:npm/short"
	now := time.Date(2026, time.December, 15, 21, 5, 0, 0, time.UTC)
	fakeDB := &fakeExecQueryer{
		queryResponses: []queueFakeRows{{
			rows: [][]any{{shortKey, now, "nvd"}},
		}},
	}
	tx := newSupplyChainImpactTxForTest(firstSeenFakeTx{fakeExecQueryer: fakeDB}, nil)

	stamps, err := tx.ClaimSupplyChainImpactFirstSeen(context.Background(), []supplychaincore.SupplyChainImpactFirstSeenClaim{
		{StableKey: shortKey, OfferedAt: now, PublishSource: "nvd"},
	}, now)
	if err != nil {
		t.Fatalf("ClaimSupplyChainImpactFirstSeen() error = %v, want nil", err)
	}
	if len(stamps) != 1 || stamps[shortKey].PublishSource != "nvd" {
		t.Fatalf("stamps = %#v, want shortKey=nvd", stamps)
	}
	if strings.Contains(logBuf.String(), "supply chain impact first-seen storage keys hashed") {
		t.Fatalf("inline batch unexpectedly logged hashed key message: %q", logBuf.String())
	}
}

func TestClaimSupplyChainImpactFirstSeenEmptyAndErrors(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 15, 21, 10, 0, 0, time.UTC)
	emptyDB := &fakeExecQueryer{}
	tx := newSupplyChainImpactTxForTest(firstSeenFakeTx{fakeExecQueryer: emptyDB}, nil)
	stamps, err := tx.ClaimSupplyChainImpactFirstSeen(context.Background(), []supplychaincore.SupplyChainImpactFirstSeenClaim{
		{StableKey: ""},
	}, now)
	if err != nil || len(stamps) != 0 || len(emptyDB.execs) != 0 || len(emptyDB.queries) != 0 {
		t.Fatalf("empty claims = (%#v, %v, execs=%d, queries=%d), want empty no-op", stamps, err, len(emptyDB.execs), len(emptyDB.queries))
	}

	execBoom := errors.New("exec boom")
	errExecTx := newSupplyChainImpactTxForTest(firstSeenFakeTx{fakeExecQueryer: &fakeExecQueryer{execErrors: []error{execBoom}}}, nil)
	if _, err := errExecTx.ClaimSupplyChainImpactFirstSeen(context.Background(), []supplychaincore.SupplyChainImpactFirstSeenClaim{
		{StableKey: "supply_chain_impact:k1"},
	}, now); !errors.Is(err, execBoom) {
		t.Fatalf("exec error = %v, want wrapped %v", err, execBoom)
	}

	queryBoom := errors.New("query boom")
	errQueryTx := newSupplyChainImpactTxForTest(firstSeenFakeTx{fakeExecQueryer: &fakeExecQueryer{}, queryErr: queryBoom}, nil)
	if _, err := errQueryTx.ClaimSupplyChainImpactFirstSeen(context.Background(), []supplychaincore.SupplyChainImpactFirstSeenClaim{
		{StableKey: "supply_chain_impact:k1"},
	}, now); !errors.Is(err, queryBoom) {
		t.Fatalf("query error = %v, want wrapped %v", err, queryBoom)
	}
}
