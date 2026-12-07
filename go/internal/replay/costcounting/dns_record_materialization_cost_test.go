// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package costcounting_test

import (
	"context"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher"
	dnscypher "github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/dns"
)

const (
	dnsRecordBudgetRelPath        = "../../../../testdata/cassettes/replayoffline/dns-record-materialization.cost-budget.json"
	dnsRecordCostEvidenceSource   = "reducer/dns-record-materialization"
	dnsRecordCostTestGenerationID = "gen-dns-cost"
	dnsRecordCostTestScopeID      = "aws:111122223333:us-east-1:route53"
)

type dnsCostRecord struct {
	node  map[string]any
	edges []map[string]any
}

func dnsCostFixtures() []dnsCostRecord {
	zoneUID := "aws:111122223333:global:aws_route53_hosted_zone:ZCOST"
	targetUID := "aws:111122223333:us-east-1:aws_elbv2_load_balancer:alb-cost"
	uid1 := "dns:aws:111122223333:ZCOST:api.example.com:A:"
	uid2 := "dns:aws:111122223333:ZCOST:txt.example.com:TXT:"
	return []dnsCostRecord{
		{
			node: map[string]any{
				"uid":                         uid1,
				"provider":                    "aws",
				"account_id":                  "111122223333",
				"region":                      "us-east-1",
				"hosted_zone_id":              "ZCOST",
				"hosted_zone_name":            "example.com.",
				"record_name":                 "api.example.com.",
				"normalized_record_name":      "api.example.com",
				"record_type":                 "A",
				"ttl":                         int64(300),
				"targets":                     []string{"dualstack.alb-cost.us-east-1.elb.amazonaws.com"},
				"alias_target_dns_name":       "dualstack.alb-cost.us-east-1.elb.amazonaws.com.",
				"alias_target_hosted_zone_id": "ZALB",
				"target_cloud_resource_uid":   targetUID,
				"zone_cloud_resource_uid":     zoneUID,
				"is_fingerprinted":            false,
				"owning_repo_id":              "",
			},
			edges: []map[string]any{
				{
					"relationship_type": string(edgetype.InZone),
					"source_uid":        uid1,
					"target_uid":        zoneUID,
					"provider":          "aws",
					"account_id":        "111122223333",
					"resolution_mode":   "hosted_zone_id",
				},
				{
					"relationship_type": string(edgetype.RoutesTo),
					"source_uid":        uid1,
					"target_uid":        targetUID,
					"provider":          "aws",
					"account_id":        "111122223333",
					"resolution_mode":   "alias_dns_name",
				},
			},
		},
		{
			node: map[string]any{
				"uid":                         uid2,
				"provider":                    "aws",
				"account_id":                  "111122223333",
				"region":                      "us-east-1",
				"hosted_zone_id":              "ZCOST",
				"hosted_zone_name":            "example.com.",
				"record_name":                 "txt.example.com.",
				"normalized_record_name":      "txt.example.com",
				"record_type":                 "TXT",
				"ttl":                         int64(300),
				"targets":                     []string{"v=spf1 -all"},
				"alias_target_dns_name":       "",
				"alias_target_hosted_zone_id": "",
				"target_cloud_resource_uid":   "",
				"zone_cloud_resource_uid":     zoneUID,
				"is_fingerprinted":            false,
				"owning_repo_id":              "",
			},
			edges: []map[string]any{
				{
					"relationship_type": string(edgetype.InZone),
					"source_uid":        uid2,
					"target_uid":        zoneUID,
					"provider":          "aws",
					"account_id":        "111122223333",
					"resolution_mode":   "hosted_zone_id",
				},
			},
		},
	}
}

func newInstrumentedDNSWriter(t *testing.T) (*dnscypher.Writer, *groupCountingExecutor, *sdkmetric.ManualReader) {
	t.Helper()
	inst, manualReader := newManualReaderInstruments(t)
	exec := &groupCountingExecutor{}
	instrumented := &cypher.InstrumentedExecutor{Inner: exec, Instruments: inst}
	return dnscypher.NewWriter(instrumented, 500), exec, manualReader
}

func TestCostBudget_DNSRecordMaterialization(t *testing.T) {
	t.Parallel()

	budget := loadBudgetFrom(t, dnsRecordBudgetRelPath)
	writer, exec, reader := newInstrumentedDNSWriter(t)

	fixtures := dnsCostFixtures()
	nodes := make([]map[string]any, 0, len(fixtures))
	var edges []map[string]any
	for _, f := range fixtures {
		nodes = append(nodes, f.node)
		edges = append(edges, f.edges...)
	}

	ctx := context.Background()
	if err := writer.WriteDNSRecordNodes(ctx, nodes, dnsRecordCostTestScopeID, dnsRecordCostTestGenerationID, dnsRecordCostEvidenceSource); err != nil {
		t.Fatalf("WriteDNSRecordNodes() error = %v", err)
	}
	if err := writer.WriteDNSRecordEdges(ctx, edges, dnsRecordCostTestScopeID, dnsRecordCostTestGenerationID, dnsRecordCostEvidenceSource); err != nil {
		t.Fatalf("WriteDNSRecordEdges() error = %v", err)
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

func TestCostBudget_DNSRecordMaterialization_N1_ExceedsBudget(t *testing.T) {
	t.Parallel()

	budget := loadBudgetFrom(t, dnsRecordBudgetRelPath)
	writer, _, reader := newInstrumentedDNSWriter(t)

	ctx := context.Background()
	for _, f := range dnsCostFixtures() {
		if err := writer.WriteDNSRecordNodes(ctx, []map[string]any{f.node}, dnsRecordCostTestScopeID, dnsRecordCostTestGenerationID, dnsRecordCostEvidenceSource); err != nil {
			t.Fatalf("N+1 WriteDNSRecordNodes() error = %v", err)
		}
		if err := writer.WriteDNSRecordEdges(ctx, f.edges, dnsRecordCostTestScopeID, dnsRecordCostTestGenerationID, dnsRecordCostEvidenceSource); err != nil {
			t.Fatalf("N+1 WriteDNSRecordEdges() error = %v", err)
		}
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
