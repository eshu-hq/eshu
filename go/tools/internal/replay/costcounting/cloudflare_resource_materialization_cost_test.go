// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package costcounting_test

import (
	"context"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	graphowner "github.com/eshu-hq/eshu/go/internal/graph/owner"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/resource"
	cloudflarecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher/cloudflare"
)

const (
	cloudflareBudgetRelPath        = "../../../../../testdata/cassettes/replayoffline/cloudflare-resource-materialization.cost-budget.json"
	cloudflareCostEvidenceSource   = "reducer/cloudflare-resource"
	cloudflareCostTestGenerationID = "gen-cloudflare-cost"
	cloudflareCostTestScopeID      = "cloudflare:cf-cost-1:global"
)

type cloudflareCostRecord struct {
	baseNode map[string]any
	propNode map[string]any
	edges    []map[string]any
}

func cloudflareCostFixtures() []cloudflareCostRecord {
	originUID := "aws-alb-origin-uid-1"
	dnsUID1 := "cloudflare:cf-cost-1:global:cloudflare_dns_record:z1/rec-1"
	dnsUID2 := "cloudflare:cf-cost-1:global:cloudflare_dns_record:z1/rec-2"
	makePair := func(dnsUID, name string) cloudflareCostRecord {
		return cloudflareCostRecord{
			baseNode: map[string]any{
				"uid":                 dnsUID,
				"arn":                 "",
				"resource_id":         name,
				"resource_type":       "cloudflare_dns_record",
				"name":                name,
				"state":               "active",
				"account_id":          "cf-cost-1",
				"region":              "global",
				"service_kind":        "dns",
				"correlation_anchors": []string{},
				"source_fact_id":      "f-" + name,
				"stable_fact_key":     "cloudflare_dns_record:" + name,
				"source_system":       "cloudflare",
				"source_record_id":    "f-" + name,
				"source_confidence":   "observed",
				"collector_kind":      "cloudflare",
				"source_order_key":    "2026-12-07T12:00:00.000000000Z|f-" + name,
			},
			propNode: map[string]any{
				"uid":                  dnsUID,
				"provider":             "cloudflare",
				"proxied":              true,
				"origin_bypass_state":  "protected",
				"origin_bypass_risk":   false,
				"origin_bypass_reason": "restricted_to_cloudflare_cidrs",
				"matched_origin_uid":   originUID,
			},
			edges: []map[string]any{
				{
					"relationship_type":    string(edgetype.FrontedBy),
					"source_uid":           originUID,
					"target_uid":           dnsUID,
					"provider":             "cloudflare",
					"account_id":           "cf-cost-1",
					"resolution_mode":      cloudflarecypher.ResolutionModeHostnameExact,
					"origin_bypass_state":  "protected",
					"origin_bypass_risk":   false,
					"origin_bypass_reason": "restricted_to_cloudflare_cidrs",
				},
				{
					"relationship_type":    string(edgetype.RoutesTo),
					"source_uid":           dnsUID,
					"target_uid":           originUID,
					"provider":             "cloudflare",
					"account_id":           "cf-cost-1",
					"resolution_mode":      cloudflarecypher.ResolutionModeHostnameExact,
					"origin_bypass_state":  "protected",
					"origin_bypass_risk":   false,
					"origin_bypass_reason": "restricted_to_cloudflare_cidrs",
				},
			},
		}
	}
	return []cloudflareCostRecord{
		makePair(dnsUID1, "app1.example.com"),
		makePair(dnsUID2, "app2.example.com"),
	}
}

func newInstrumentedCloudflareWriters(t *testing.T) (
	*graphowner.CloudResourceGatedWriter,
	*graphowner.CloudflareGraphLockedWriter,
	*groupCountingExecutor,
	*sdkmetric.ManualReader,
) {
	t.Helper()
	inst, manualReader := newManualReaderInstruments(t)
	exec := &groupCountingExecutor{}
	instrumented := &cypher.InstrumentedExecutor{Inner: exec, Instruments: inst}
	rawNodes := resource.NewCloudResourceNodeWriter(instrumented, 500)
	gatedNodes := graphowner.NewCloudResourceGatedWriter(&graphowner.Gate{}, rawNodes.WriteCloudResourceNodes)
	lockedCF := graphowner.NewCloudflareGraphLockedWriter(&graphowner.LockOnlyGate{}, cloudflarecypher.NewCloudflareGraphWriter(instrumented, 500))
	return gatedNodes, lockedCF, exec, manualReader
}

func TestCostBudget_CloudflareResourceMaterialization(t *testing.T) {
	t.Parallel()

	budget := loadBudgetFrom(t, cloudflareBudgetRelPath)
	nodeWriter, writer, exec, reader := newInstrumentedCloudflareWriters(t)

	fixtures := cloudflareCostFixtures()
	baseNodes := make([]map[string]any, 0, len(fixtures))
	propNodes := make([]map[string]any, 0, len(fixtures))
	var edges []map[string]any
	for _, f := range fixtures {
		baseNodes = append(baseNodes, f.baseNode)
		propNodes = append(propNodes, f.propNode)
		edges = append(edges, f.edges...)
	}

	ctx := context.Background()
	if err := nodeWriter.WriteCloudResourceNodes(ctx, baseNodes, cloudflareCostEvidenceSource); err != nil {
		t.Fatalf("WriteCloudResourceNodes() error = %v", err)
	}
	if err := writer.WriteCloudflareNodeProperties(ctx, propNodes, cloudflareCostTestScopeID, cloudflareCostTestGenerationID, cloudflareCostEvidenceSource); err != nil {
		t.Fatalf("WriteCloudflareNodeProperties() error = %v", err)
	}
	if err := writer.WriteCloudflareEdges(ctx, edges, cloudflareCostTestScopeID, cloudflareCostTestGenerationID, cloudflareCostEvidenceSource); err != nil {
		t.Fatalf("WriteCloudflareEdges() error = %v", err)
	}
	if err := writer.RetractStaleCloudflareEdges(ctx, cloudflareCostTestScopeID, cloudflareCostTestGenerationID, cloudflareCostEvidenceSource); err != nil {
		t.Fatalf("RetractStaleCloudflareEdges() error = %v", err)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}

	batches := collectCounter(rm, "eshu_dp_neo4j_batches_executed_total")
	maxBatches := budget.Budgets["eshu_dp_neo4j_batches_executed_total"]
	if batches == 0 || batches > maxBatches {
		t.Fatalf("eshu_dp_neo4j_batches_executed_total = %d, want in [1, %d]", batches, maxBatches)
	}
	stmts := exec.totalStatements()
	maxStmts := budget.Budgets["statements_executed"]
	if stmts == 0 || stmts > maxStmts {
		t.Fatalf("statements_executed = %d, want in [1, %d]", stmts, maxStmts)
	}
}

func TestCostBudget_CloudflareResourceMaterialization_N1_ExceedsBudget(t *testing.T) {
	t.Parallel()

	budget := loadBudgetFrom(t, cloudflareBudgetRelPath)
	nodeWriter, writer, _, reader := newInstrumentedCloudflareWriters(t)

	ctx := context.Background()
	for _, f := range cloudflareCostFixtures() {
		if err := nodeWriter.WriteCloudResourceNodes(ctx, []map[string]any{f.baseNode}, cloudflareCostEvidenceSource); err != nil {
			t.Fatalf("N+1 WriteCloudResourceNodes() error = %v", err)
		}
		if err := writer.WriteCloudflareNodeProperties(ctx, []map[string]any{f.propNode}, cloudflareCostTestScopeID, cloudflareCostTestGenerationID, cloudflareCostEvidenceSource); err != nil {
			t.Fatalf("N+1 WriteCloudflareNodeProperties() error = %v", err)
		}
		if err := writer.WriteCloudflareEdges(ctx, f.edges, cloudflareCostTestScopeID, cloudflareCostTestGenerationID, cloudflareCostEvidenceSource); err != nil {
			t.Fatalf("N+1 WriteCloudflareEdges() error = %v", err)
		}
	}
	if err := writer.RetractStaleCloudflareEdges(ctx, cloudflareCostTestScopeID, cloudflareCostTestGenerationID, cloudflareCostEvidenceSource); err != nil {
		t.Fatalf("N+1 RetractStaleCloudflareEdges() error = %v", err)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	batches := collectCounter(rm, "eshu_dp_neo4j_batches_executed_total")
	maxBatches := budget.Budgets["eshu_dp_neo4j_batches_executed_total"]
	if batches <= maxBatches {
		t.Fatalf("N+1 control batches = %d did not exceed budget %d", batches, maxBatches)
	}
}
