// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout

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
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

type firstSeenFakeTx struct {
	*fake.ExecQueryer
	queryErr error
}

func (f firstSeenFakeTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	if f.queryErr != nil {
		return nil, f.queryErr
	}
	return f.ExecQueryer.QueryContext(ctx, query, args...)
}

func (f firstSeenFakeTx) Commit() error   { return nil }
func (f firstSeenFakeTx) Rollback() error { return nil }

func TestSupplyChainImpactFirstSeenStorageKeyBounds(t *testing.T) {
	t.Parallel()

	atLimit := "supply_chain_impact:" + strings.Repeat("a", SupplyChainImpactFirstSeenInlineKeyMaxBytes-len("supply_chain_impact:"))
	if len(atLimit) != SupplyChainImpactFirstSeenInlineKeyMaxBytes {
		t.Fatalf("len(atLimit) = %d, want %d", len(atLimit), SupplyChainImpactFirstSeenInlineKeyMaxBytes)
	}
	got, hashed := SupplyChainImpactFirstSeenStorageKey(atLimit)
	if hashed || got != atLimit {
		t.Fatalf("at-limit key = (%q, hashed=%t), want verbatim inline", got, hashed)
	}

	overLimit := atLimit + "b"
	sum := sha256.Sum256([]byte(overLimit))
	wantOver := "sha256:" + hex.EncodeToString(sum[:])
	gotOver, hashedOver := SupplyChainImpactFirstSeenStorageKey(overLimit)
	if !hashedOver || gotOver != wantOver {
		t.Fatalf("over-limit key = (%q, hashed=%t), want (%q, true)", gotOver, hashedOver, wantOver)
	}
	if len(gotOver) != 71 {
		t.Fatalf("len(hashed key) = %d, want 71", len(gotOver))
	}

	prefixedShort := "sha256:short-collision-candidate"
	sumPrefixed := sha256.Sum256([]byte(prefixedShort))
	wantPrefixed := "sha256:" + hex.EncodeToString(sumPrefixed[:])
	gotPrefixed, hashedPrefixed := SupplyChainImpactFirstSeenStorageKey(prefixedShort)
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
	longStorageKey, longHashed := SupplyChainImpactFirstSeenStorageKey(longKey)
	if !longHashed {
		t.Fatal("expected longKey to hash")
	}

	now := time.Date(2026, time.December, 15, 21, 0, 0, 0, time.UTC)
	earlier := now.Add(-10 * time.Minute)
	fakeDB := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{{
			Data: [][]any{
				{shortKey, now, "nvd"},
				{longStorageKey, earlier, "osv"},
			},
		}},
	}
	tx := ViewSupplyChainImpactTx(firstSeenFakeTx{ExecQueryer: fakeDB}, nil, nil, nil, 0, 0)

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

	if len(fakeDB.Execs) != 1 || len(fakeDB.Queries) != 1 {
		t.Fatalf("execs=%d queries=%d, want 1 and 1", len(fakeDB.Execs), len(fakeDB.Queries))
	}
	execKeys := fakeDB.Execs[0].Args[0].([]string)
	execAts := fakeDB.Execs[0].Args[1].([]time.Time)
	execSources := fakeDB.Execs[0].Args[2].([]string)
	if len(execKeys) != 2 || execKeys[0] != shortKey || execKeys[1] != longStorageKey {
		t.Fatalf("exec keys = %#v, want [%q %q]", execKeys, shortKey, longStorageKey)
	}
	if !execAts[1].Equal(earlier) || execSources[1] != "osv" {
		t.Fatalf("deduplicated longKey offer = (%v, %q), want first claim (%v, osv)", execAts[1], execSources[1], earlier)
	}
	queryKeys := fakeDB.Queries[0].Args[0].([]string)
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
	fakeDB := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{{
			Data: [][]any{{shortKey, now, "nvd"}},
		}},
	}
	tx := ViewSupplyChainImpactTx(firstSeenFakeTx{ExecQueryer: fakeDB}, nil, nil, nil, 0, 0)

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
	emptyDB := &fake.ExecQueryer{}
	tx := ViewSupplyChainImpactTx(firstSeenFakeTx{ExecQueryer: emptyDB}, nil, nil, nil, 0, 0)
	stamps, err := tx.ClaimSupplyChainImpactFirstSeen(context.Background(), []supplychaincore.SupplyChainImpactFirstSeenClaim{
		{StableKey: ""},
	}, now)
	if err != nil || len(stamps) != 0 || len(emptyDB.Execs) != 0 || len(emptyDB.Queries) != 0 {
		t.Fatalf("empty claims = (%#v, %v, execs=%d, queries=%d), want empty no-op", stamps, err, len(emptyDB.Execs), len(emptyDB.Queries))
	}

	execBoom := errors.New("exec boom")
	errExecTx := ViewSupplyChainImpactTx(firstSeenFakeTx{ExecQueryer: &fake.ExecQueryer{ExecErrors: []error{execBoom}}}, nil, nil, nil, 0, 0)
	if _, err := errExecTx.ClaimSupplyChainImpactFirstSeen(context.Background(), []supplychaincore.SupplyChainImpactFirstSeenClaim{
		{StableKey: "supply_chain_impact:k1"},
	}, now); !errors.Is(err, execBoom) {
		t.Fatalf("exec error = %v, want wrapped %v", err, execBoom)
	}

	queryBoom := errors.New("query boom")
	errQueryTx := ViewSupplyChainImpactTx(firstSeenFakeTx{ExecQueryer: &fake.ExecQueryer{}, queryErr: queryBoom}, nil, nil, nil, 0, 0)
	if _, err := errQueryTx.ClaimSupplyChainImpactFirstSeen(context.Background(), []supplychaincore.SupplyChainImpactFirstSeenClaim{
		{StableKey: "supply_chain_impact:k1"},
	}, now); !errors.Is(err, queryBoom) {
		t.Fatalf("query error = %v, want wrapped %v", err, queryBoom)
	}
}
