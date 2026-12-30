// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func supportsReaderMetrics(t *testing.T) (*telemetry.Instruments, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v, want nil", err)
	}
	return inst, reader
}

// supportsReadSeries returns the eshu_dp_supply_chain_impact_supports_reads_total
// value for one reader and outcome, 0 when the series was never written.
func supportsReadSeries(t *testing.T, reader *sdkmetric.ManualReader, source, outcome string) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v, want nil", err)
	}
	var total int64
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_supply_chain_impact_supports_reads_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("reads_total data = %T, want Sum[int64]", m.Data)
			}
			for _, p := range sum.DataPoints {
				gotSource, _ := p.Attributes.Value(attribute.Key("source"))
				gotOutcome, _ := p.Attributes.Value(attribute.Key("outcome"))
				if gotSource.AsString() == source && gotOutcome.AsString() == outcome {
					total += p.Value
				}
			}
		}
	}
	return total
}

type fakeResultWithRowsAffected struct {
	rowsAffected int64
}

func (r fakeResultWithRowsAffected) LastInsertId() (int64, error) { return 0, nil }

func (r fakeResultWithRowsAffected) RowsAffected() (int64, error) { return r.rowsAffected, nil }

// captureProbeTx is a transaction that counts commits and rollbacks and
// reports two rows affected per exec, for the capture-counter proofs.
type captureProbeTx struct {
	commitErr error
	commits   int
	rollbacks int
}

func (*captureProbeTx) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return fakeResultWithRowsAffected{rowsAffected: 2}, nil
}

func (*captureProbeTx) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, errors.New("captureProbeTx runs no reads")
}

func (t *captureProbeTx) Commit() error   { t.commits++; return t.commitErr }
func (t *captureProbeTx) Rollback() error { t.rollbacks++; return nil }

type captureProbeBeginner struct{ tx *captureProbeTx }

func (b captureProbeBeginner) Begin(context.Context) (db.Transaction, error) { return b.tx, nil }

// planGuardColumns maps an arm name to the supports column its key is
// matched on.
var planGuardColumns = map[string]string{
	"package": "package_id", "repository": "repository_id", "cve": "cve_id", "advisory": "advisory_id",
}

// planNodeIndexCond returns the Index Cond line of the first plan node that
// scans index, bounded to that node.
func planNodeIndexCond(plan, index string) (cond string, found bool) {
	scan := regexp.MustCompile(`Index (?:Only )?Scan using ` + regexp.QuoteMeta(index) + ` on `)
	lines := strings.Split(plan, "\n")
	for i, line := range lines {
		if !scan.MatchString(line) {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		for _, attr := range lines[i+1:] {
			attrIndent := len(attr) - len(strings.TrimLeft(attr, " "))
			if attrIndent <= indent {
				break
			}
			if strings.HasPrefix(strings.TrimSpace(attr), "Index Cond:") {
				return strings.TrimSpace(attr), true
			}
		}
		return "", true
	}
	return "", false
}

// planGuardViolation returns "" when plan meets the guard and the reason
// it does not otherwise.
func planGuardViolation(plan string, indexes map[string]string, nextPage bool) string {
	switch {
	case strings.Contains(plan, "Seq Scan on supply_chain_impact_finding_supports"):
		return "sequential scan of the supports"
	case strings.Contains(plan, "supply_chain_impact_finding_supports_scope_generation_idx"):
		return "one probe per active scope (scope_generation index)"
	case strings.Contains(plan, "temp read=") || strings.Contains(plan, "temp written="):
		return "temp blocks written"
	case strings.Contains(plan, "CTE Scan") || strings.Contains(plan, "Storage: Disk"):
		return "the match set is materialized or spilled"
	}
	for arm, index := range indexes {
		cond, found := planNodeIndexCond(plan, index)
		if !found {
			return "the " + arm + " arm does not use its index " + index
		}
		key := regexp.MustCompile(`\b` + planGuardColumns[arm] + ` = k(?:_\d+)?\.v\b`)
		if !key.MatchString(cond) {
			return "the key is not in the Index Cond of the " + arm + " arm: " + cond
		}
		if nextPage && !strings.Contains(cond, "fact_id > ") {
			return "the cursor is not in the Index Cond of the " + arm + " arm: " + cond
		}
	}
	return ""
}

// containsSQLForTest is strings.Contains over case/whitespace-normalized
// SQL: baseline dump form differs from migration-era form in type casing
// and line wrapping, which presence assertions should not pin.
func containsSQLForTest(s, substr string) bool {
	normalize := func(x string) string {
		return strings.Join(strings.Fields(strings.ToLower(x)), " ")
	}
	return strings.Contains(normalize(s), normalize(substr))
}
