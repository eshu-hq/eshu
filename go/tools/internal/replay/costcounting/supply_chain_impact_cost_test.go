// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package costcounting_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	supplywinners "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
)

// supplyChainImpactBudgetRelPath is the committed cost budget for the
// supply_chain_impact scenario (C-14 issue #4367, Tier-2 Postgres cost
// slice). PostgresSupplyChainImpactWriter operates over
// []SupplyChainImpactFinding Go values, not a CanonicalMaterialization, so
// the fixture findings live inline in this file, matching the
// container_image_identity_cost_test.go convention.
var supplyChainImpactBudgetRelPath = filepath.Join(
	"..", "..", "..", "..", "..", "testdata", "cassettes", "replayoffline", "supply-chain-impact.cost-budget.json",
)

const supplyChainImpactCostIntentID = "intent-supply-chain-impact-cost"

// supplyChainImpactFixtureFindings is the deterministic input for this
// scenario: two affected_exact findings for distinct CVEs in one scope.
// WriteSupplyChainImpactFindings
// (go/internal/reducer/supplychain/writer/writer.go) now calls the shared
// reducerBatchInsertVersionedFacts bounded
// chunked bulk insert (issue #5317), so two findings fit in one 1000-row
// chunk and cost one insert round-trip. #6831 wraps that insert in a
// transaction with a conflict-domain lock before it and a superseded-finding
// retraction after it (and #7142 adds a fencing-token admission step), so one pass costs
// exactly seven write statements: lock, admission, insert, supports upsert (#10880
// PR-B1: one statement over the pass's fact ids, not per finding), winners
// dirty-key capture (#9805: one set-based INSERT per pass that changed a
// finding, not per finding), first-seen claim (#11031: one set-based INSERT
// per pass over the pass's stable fact keys, not per finding), retraction.
// The scope pass-state upsert (#10389) is now the
// fence-decision query (#10422), and #9695 adds one read inside that
// transaction (the stored-row read behind the change set); both are read
// observations, so they are outside this write budget.
func supplyChainImpactFixtureFindings() []supplychaincore.SupplyChainImpactFinding {
	row := func(id string) supplychaincore.SupplyChainImpactFinding {
		return supplychaincore.SupplyChainImpactFinding{
			CVEID:           "CVE-2026-" + id,
			AdvisoryID:      "GHSA-" + id,
			PackageID:       "npm:left-pad@" + id,
			Ecosystem:       "npm",
			PackageName:     "left-pad",
			PURL:            "pkg:npm/left-pad@" + id,
			ObservedVersion: "1.0." + id,
			Status:          supplychaincore.SupplyChainImpactAffectedExact,
			RepositoryID:    "repo:team-api",
			CanonicalWrites: 1,
		}
	}
	return []supplychaincore.SupplyChainImpactFinding{row("1"), row("2")}
}

// TestCostBudget_SupplyChainImpact is the positive cost-counting gate for the
// supply_chain_impact reducer projection. It drives the production
// PostgresSupplyChainImpactWriter.WriteSupplyChainImpactFindings over two
// findings in one scope, through a real InstrumentedDB-backed
// sdkmetric.ManualReader, then asserts
// eshu_dp_postgres_query_duration_seconds's write-attributed observation
// count is within the committed budget.
//
// WriteSupplyChainImpactFindings issues one ExecContext per pass-side write,
// so two findings cost the same as one: this scenario asserts exactly four
// write observations (conflict-domain lock, admission upsert, winners
// dirty-key capture, suppression-timeout reset; #6831, #7142, #9805). #10880
// PR-C2 removed the fact bulk insert (issue #5317) and moved the retraction
// Query-side, and the supports upsert runs Query-side with RETURNING. The
// scope pass-state fence decision (#10422) and the stored-row read (#9695)
// are read observations outside this write budget. The companion N+1
// negative control below (TestCostBudget_SupplyChainImpact_N1_ExceedsBudget)
// proves the budget still catches a per-finding regression.
func TestCostBudget_SupplyChainImpact(t *testing.T) {
	t.Parallel()

	budget := loadBudgetFrom(t, supplyChainImpactBudgetRelPath)
	fake := &postgresExecCountingQueryer{}
	db, reader := newSupplyChainImpactInstrumentedDB(t, fake)
	writer := supplychaincore.PostgresSupplyChainImpactWriter{
		DB:  supplywinners.SupplyChainImpactBeginner{Beginner: db},
		Now: func() time.Time { return time.Date(2026, time.July, 12, 12, 0, 0, 0, time.UTC) },
	}

	result, err := writer.WriteSupplyChainImpactFindings(context.Background(), supplychaincore.SupplyChainImpactWrite{
		IntentID:     supplyChainImpactCostIntentID,
		ScopeID:      "repo:team-api",
		GenerationID: "generation-supply-chain-impact-cost",
		SourceSystem: "github_dependabot",
		Cause:        "reducer/supply_chain_impact",
		FencingToken: 1,
		Findings:     supplyChainImpactFixtureFindings(),
	})
	if err != nil {
		t.Fatalf("WriteSupplyChainImpactFindings() error = %v", err)
	}
	if result.FactsWritten != 2 {
		t.Fatalf("FactsWritten = %d, want 2", result.FactsWritten)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}

	// PRIMARY assertion: read eshu_dp_postgres_query_duration_seconds's
	// write-attributed observation count off the real otel reader.
	writes := collectAttributedHistogramCount(rm, "eshu_dp_postgres_query_duration_seconds", "operation", "write")
	maxWrites := checkedBudgetLimit(t, budget, "eshu_dp_postgres_query_duration_seconds")
	if writes > maxWrites {
		t.Fatalf(
			"eshu_dp_postgres_query_duration_seconds write observations = %d exceeds budget %d "+
				"(scenario=%s): algorithmic regression detected",
			writes, maxWrites, budget.Scenario,
		)
	}
	if writes == 0 {
		t.Fatal("eshu_dp_postgres_query_duration_seconds write observations = 0: instrument not recording (false green guard)")
	}

	// SECONDARY assertion: raw ExecContext call count from the counting fake.
	execs := fake.count()
	if maxExecs, ok := budget.Budgets["statements_executed"]; ok {
		if execs > maxExecs {
			t.Fatalf(
				"statements_executed = %d exceeds budget %d (scenario=%s): too many Postgres write operations",
				execs, maxExecs, budget.Scenario,
			)
		}
		if execs == 0 {
			t.Fatal("statements_executed = 0: fake not recording (false green guard)")
		}
	}

	t.Logf(
		"scenario=%s eshu_dp_postgres_query_duration_seconds_writes=%d (budget=%d) statements_executed=%d (budget=%d)",
		budget.Scenario, writes, maxWrites, execs, budget.Budgets["statements_executed"],
	)
}

// TestCostBudget_SupplyChainImpact_N1_ExceedsBudget is the mandatory negative
// control, run through the SAME production batched dispatch as the positive
// test. It calls WriteSupplyChainImpactFindings once per fixture finding
// instead of once for the whole batch — the classic N+1 anti-pattern for a
// batched writer — and asserts the accumulated
// eshu_dp_postgres_query_duration_seconds write observation count EXCEEDS the
// committed budget.
func TestCostBudget_SupplyChainImpact_N1_ExceedsBudget(t *testing.T) {
	t.Parallel()

	budget := loadBudgetFrom(t, supplyChainImpactBudgetRelPath)
	findings := supplyChainImpactFixtureFindings()
	if len(findings) < 2 {
		t.Fatalf("N+1 control needs >=2 findings to exceed the budget; fixture has %d", len(findings))
	}

	fake := &postgresExecCountingQueryer{}
	db, reader := newSupplyChainImpactInstrumentedDB(t, fake)
	writer := supplychaincore.PostgresSupplyChainImpactWriter{
		DB:  supplywinners.SupplyChainImpactBeginner{Beginner: db},
		Now: func() time.Time { return time.Date(2026, time.July, 12, 12, 0, 0, 0, time.UTC) },
	}

	for i, finding := range findings {
		if _, err := writer.WriteSupplyChainImpactFindings(context.Background(), supplychaincore.SupplyChainImpactWrite{
			IntentID:     supplyChainImpactCostIntentID,
			ScopeID:      "repo:team-api",
			GenerationID: "generation-supply-chain-impact-cost",
			SourceSystem: "github_dependabot",
			Cause:        "reducer/supply_chain_impact",
			FencingToken: int64(i + 1),
			Findings:     []supplychaincore.SupplyChainImpactFinding{finding},
		}); err != nil {
			t.Fatalf("N+1 WriteSupplyChainImpactFindings() error = %v", err)
		}
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}

	writes := collectAttributedHistogramCount(rm, "eshu_dp_postgres_query_duration_seconds", "operation", "write")
	maxWrites := checkedBudgetLimit(t, budget, "eshu_dp_postgres_query_duration_seconds")

	if writes <= maxWrites {
		t.Fatalf(
			"N+1 negative control: eshu_dp_postgres_query_duration_seconds write observations = %d did NOT "+
				"exceed budget %d — budget is too loose to catch N+1 regressions or the negative control is "+
				"generating too few writes; tighten the budget or increase the N+1 fanout",
			writes, maxWrites,
		)
	}

	t.Logf(
		"N+1 negative control passed: eshu_dp_postgres_query_duration_seconds write observations = %d > budget %d "+
			"(N=%d findings, scenario=%s)",
		writes, maxWrites, len(findings), budget.Scenario,
	)
}

// newSupplyChainImpactInstrumentedDB wraps a transaction-capable counting
// queryer in the production InstrumentedDB shape. #6831 made the writer
// transactional (conflict-domain lock, batched upsert, superseded-finding
// retraction), so the fake must satisfy db.Beginner and return a real
// sql.Result for the retraction's RowsAffected.
func newSupplyChainImpactInstrumentedDB(
	t *testing.T,
	fake *postgresExecCountingQueryer,
) (*postgres.InstrumentedDB, *sdkmetric.ManualReader) {
	t.Helper()
	inst, reader := newManualReaderInstruments(t)
	return &postgres.InstrumentedDB{
		Inner:       fake,
		Instruments: inst,
		StoreName:   "reducer",
	}, reader
}
