// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence_test

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type flagRows struct {
	flags []bool
	at    int
}

func (r *flagRows) Next() bool { r.at++; return r.at <= len(r.flags) }

func (r *flagRows) Scan(dest ...any) error {
	*dest[0].(*bool) = r.flags[r.at-1]
	return nil
}

func (*flagRows) Err() error   { return nil }
func (*flagRows) Close() error { return nil }

type conflictFakeResult struct{}

func (conflictFakeResult) LastInsertId() (int64, error) { return 0, nil }
func (conflictFakeResult) RowsAffected() (int64, error) { return 1, nil }

func conflictTestInstruments(t *testing.T) (*telemetry.Instruments, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	inst, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	return inst, reader
}

func collectConflicts(t *testing.T, reader *sdkmetric.ManualReader) metricdata.ResourceMetrics {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	return rm
}

func newSupplyChainImpactTxForTest(tx db.Transaction, instruments *telemetry.Instruments) *winners.SupplyChainImpactTx {
	return winners.NewSupplyChainImpactTx(fanout.ViewSupplyChainImpactTx(tx, instruments, nil, nil, 0, 0))
}

var (
	planSeqScanRowsPattern     = regexp.MustCompile(`rows=([0-9]+(?:\.[0-9]+)?) loops=`)
	planSeqScanRelationPattern = regexp.MustCompile(`Seq Scan on (\S+)`)
)

func planSeqScansOwnedLeafOrRowReturningSibling(plan string, ownedLeaves ...string) bool {
	owned := make(map[string]bool, len(ownedLeaves))
	for _, leaf := range ownedLeaves {
		owned[leaf] = true
	}
	for line := range strings.Lines(plan) {
		if !strings.Contains(line, "Seq Scan on fact_records") || strings.Contains(line, "never executed") {
			continue
		}
		if match := planSeqScanRelationPattern.FindStringSubmatch(line); len(match) == 2 && owned[match[1]] {
			return true
		}
		match := planSeqScanRowsPattern.FindStringSubmatch(line)
		if len(match) != 2 {
			return true
		}
		rows, err := strconv.ParseFloat(match[1], 64)
		if err != nil || rows > 0 {
			return true
		}
	}
	return false
}
