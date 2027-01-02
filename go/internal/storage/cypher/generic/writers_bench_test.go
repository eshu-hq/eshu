// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generic_test

import (
	"context"
	"fmt"
	"testing"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	sharedintent "github.com/eshu-hq/eshu/go/internal/contract/intent"
	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/ec2"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/resource"
	edgewriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
)

const benchCorpusRows = 5000

func benchNodeRows(n int) []map[string]any {
	rows := make([]map[string]any, 0, n)
	for i := 0; i < n; i++ {
		rows = append(rows, map[string]any{
			"uid":                 fmt.Sprintf("uid-%d", i),
			"arn":                 fmt.Sprintf("arn:aws:ec2:us-east-1:111122223333:vpc/vpc-%d", i),
			"resource_id":         fmt.Sprintf("vpc-%d", i),
			"resource_type":       "aws_ec2_vpc",
			"name":                "main",
			"state":               "available",
			"account_id":          "111122223333",
			"region":              "us-east-1",
			"service_kind":        "vpc",
			"correlation_anchors": []string{fmt.Sprintf("vpc-%d", i)},
			"source_fact_id":      "fact",
			"stable_fact_key":     "key",
			"source_system":       "aws",
			"source_record_id":    "rec",
			"source_confidence":   "reported",
			"collector_kind":      "aws",
		})
	}
	return rows
}

func benchEdgeRows(n int) []map[string]any {
	rows := make([]map[string]any, 0, n)
	for i := 0; i < n; i++ {
		rows = append(rows, map[string]any{
			"source_uid":        fmt.Sprintf("src-%d", i),
			"target_uid":        fmt.Sprintf("tgt-%d", i),
			"relationship_type": "lambda_function_uses_image",
			"target_type":       "aws_ecr_image",
			"resolution_mode":   "arn",
		})
	}
	return rows
}

func benchWorkloadIntentRows(n int) []sharedintent.Row {
	rows := make([]sharedintent.Row, 0, n)
	for i := 0; i < n; i++ {
		rows = append(rows, sharedintent.Row{
			IntentID:         fmt.Sprintf("intent-%d", i),
			ProjectionDomain: reducercontract.DomainWorkloadDependency,
			ScopeID:          "scope-1",
			GenerationID:     "gen-1",
			Payload: map[string]any{
				"workload_id":        fmt.Sprintf("w-src-%d", i),
				"target_workload_id": fmt.Sprintf("w-tgt-%d", i),
			},
		})
	}
	return rows
}

func benchWorkloadGenericEdgeRows(n int) []map[string]any {
	rows := make([]map[string]any, 0, n)
	for i := 0; i < n; i++ {
		rows = append(rows, map[string]any{
			"workload_id":        fmt.Sprintf("w-src-%d", i),
			"target_workload_id": fmt.Sprintf("w-tgt-%d", i),
		})
	}
	return rows
}

func benchUIDStrings(n int) []string {
	uids := make([]string, n)
	for i := 0; i < n; i++ {
		uids[i] = fmt.Sprintf("uid-%d", i)
	}
	return uids
}

func benchUIDIdentityMaps(n int) []map[string]any {
	rows := make([]map[string]any, n)
	for i := 0; i < n; i++ {
		rows[i] = map[string]any{"uid": fmt.Sprintf("uid-%d", i)}
	}
	return rows
}

func benchPostureRows(n int) []map[string]any {
	rows := make([]map[string]any, 0, n)
	for i := 0; i < n; i++ {
		rows = append(rows, map[string]any{
			"uid":                      fmt.Sprintf("uid-%d", i),
			"state":                    "encrypted_cmk",
			"reason":                   "all_volumes_encrypted",
			"volume_count":             2,
			"encrypted_volume_count":   2,
			"unencrypted_volume_count": 0,
			"unresolved_volume_count":  0,
			"kms_key_count":            1,
			"volume_ids":               []string{"vol-1", "vol-2"},
			"kms_key_ids":              []string{"kms-1"},
			"source_fact_id":           "fact-1",
		})
	}
	return rows
}

func BenchmarkNodeUpsert_CloudResourceNodeWriter(b *testing.B) {
	rows := benchNodeRows(benchCorpusRows)
	writer := resource.NewCloudResourceNodeWriterWithDialect(noopGroupExecutor{}, 500, search.On)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := writer.WriteCloudResourceNodes(ctx, rows, "reducer/aws-resources"); err != nil {
			b.Fatalf("WriteCloudResourceNodes: %v", err)
		}
	}
}

func BenchmarkNodeUpsert_GenericNodeWriter(b *testing.B) {
	rows := benchNodeRows(benchCorpusRows)
	writer := generic.NewGenericNodeWriterWithDialect(noopGroupExecutor{}, 500, search.On)
	spec := generic.NodeWriteSpec{
		Label:        "CloudResource",
		IdentityKeys: []string{"uid"},
		Properties: []string{
			"arn", "resource_id", "resource_type", "name", "state",
			"account_id", "region", "service_kind", "correlation_anchors",
			"stable_fact_key", "source_system", "source_record_id",
			"source_confidence", "collector_kind",
		},
		AliasIDToIdentityKey:    true,
		PreserveExistingScopeID: true,
		Phase:                   "cloud_resource",
	}
	prov := generic.Provenance{
		EvidenceSource: "reducer/aws-resources",
		TruthLevel:     generic.TruthLevelExact,
	}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := writer.WriteNodes(ctx, spec, rows, prov); err != nil {
			b.Fatalf("WriteNodes: %v", err)
		}
	}
}

func BenchmarkNodeRetract_CloudResourceNodeWriter(b *testing.B) {
	uids := benchUIDStrings(benchCorpusRows)
	writer := resource.NewCloudResourceNodeWriterWithDialect(noopGroupExecutor{}, 500, search.On)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := writer.RetractCloudResourceNodes(ctx, uids, "reducer/aws-resources"); err != nil {
			b.Fatalf("RetractCloudResourceNodes: %v", err)
		}
	}
}

func BenchmarkNodeRetract_GenericNodeWriter(b *testing.B) {
	identities := benchUIDIdentityMaps(benchCorpusRows)
	writer := generic.NewGenericNodeWriterWithDialect(noopGroupExecutor{}, 500, search.On)
	spec := generic.NodeRetractSpec{
		Label:          "CloudResource",
		IdentityKeys:   []string{"uid"},
		EvidenceSource: "reducer/aws-resources",
		Phase:          "cloud_resource",
	}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := writer.RetractNodes(ctx, spec, identities); err != nil {
			b.Fatalf("RetractNodes: %v", err)
		}
	}
}

func BenchmarkEdgeUpsert_CloudResourceEdgeWriter(b *testing.B) {
	rows := benchEdgeRows(benchCorpusRows)
	writer := resource.NewCloudResourceEdgeWriter(noopGroupExecutor{}, 500)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := writer.WriteCloudResourceEdges(ctx, rows, "scope-1", "gen-1", "reducer/aws-relationships"); err != nil {
			b.Fatalf("WriteCloudResourceEdges: %v", err)
		}
	}
}

func BenchmarkEdgeUpsert_GenericEdgeWriter(b *testing.B) {
	rows := benchEdgeRows(benchCorpusRows)
	writer := generic.NewGenericEdgeWriter(noopGroupExecutor{}, 500)
	spec := generic.EdgeWriteSpec{
		SourceLabel:        "CloudResource",
		TargetLabel:        "CloudResource",
		SourceIdentityKeys: []string{"uid"},
		TargetIdentityKeys: []string{"uid"},
		EdgeType:           string(edgetype.AWSLambdaFunctionUsesImage),
		Properties:         []string{"relationship_type", "target_type", "resolution_mode"},
		Phase:              "cloud_resource_edge",
	}
	prov := generic.Provenance{
		ScopeID:        "scope-1",
		GenerationID:   "gen-1",
		EvidenceSource: "reducer/aws-relationships",
		TruthLevel:     generic.TruthLevelExact,
	}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := writer.WriteEdges(ctx, spec, rows, prov); err != nil {
			b.Fatalf("WriteEdges: %v", err)
		}
	}
}

func BenchmarkEdgeUpsert_SharedEdgeWriter(b *testing.B) {
	rows := benchWorkloadIntentRows(benchCorpusRows)
	writer := edgewriter.NewEdgeWriter(noopGroupExecutor{}, 500)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := writer.WriteEdges(ctx, reducercontract.DomainWorkloadDependency, rows, "reducer/workload"); err != nil {
			b.Fatalf("EdgeWriter.WriteEdges: %v", err)
		}
	}
}

func BenchmarkEdgeUpsert_GenericEdgeWriter_WorkloadDependency(b *testing.B) {
	rows := benchWorkloadGenericEdgeRows(benchCorpusRows)
	writer := generic.NewGenericEdgeWriter(noopGroupExecutor{}, 500)
	spec := generic.EdgeWriteSpec{
		SourceLabel:        "Workload",
		TargetLabel:        "Workload",
		SourceIdentityKeys: []string{"id"},
		TargetIdentityKeys: []string{"id"},
		SourceRowKeys:      []string{"workload_id"},
		TargetRowKeys:      []string{"target_workload_id"},
		EdgeType:           string(edgetype.DependsOn),
		Phase:              "workload_dependency",
	}
	prov := generic.Provenance{
		ScopeID:        "scope-1",
		GenerationID:   "gen-1",
		EvidenceSource: "reducer/workload",
		TruthLevel:     generic.TruthLevelDerived,
	}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := writer.WriteEdges(ctx, spec, rows, prov); err != nil {
			b.Fatalf("GenericEdgeWriter.WriteEdges: %v", err)
		}
	}
}

func BenchmarkEdgeRetractByIDs_CloudResourceEdgeWriter(b *testing.B) {
	uids := benchUIDStrings(benchCorpusRows)
	writer := resource.NewCloudResourceEdgeWriter(noopGroupExecutor{}, 500)
	scopes := []string{"scope-1"}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := writer.RetractCloudResourceEdgesByUIDs(ctx, uids, scopes, "reducer/aws-relationships"); err != nil {
			b.Fatalf("RetractCloudResourceEdgesByUIDs: %v", err)
		}
	}
}

func BenchmarkEdgeRetractByIDs_GenericEdgeWriter(b *testing.B) {
	uids := benchUIDStrings(benchCorpusRows)
	writer := generic.NewGenericEdgeWriter(noopGroupExecutor{}, 500)
	spec := generic.EdgeRetractSpec{
		SourceLabel:       "CloudResource",
		EdgeTypes:         []string{string(edgetype.AWSLambdaFunctionUsesImage)},
		SourceIdentityKey: "uid",
		ScopeIDs:          []string{"scope-1"},
		EvidenceSource:    "reducer/aws-relationships",
		Phase:             "cloud_resource_edge",
	}
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := writer.RetractEdgesBySourceIDs(ctx, spec, uids); err != nil {
			b.Fatalf("RetractEdgesBySourceIDs: %v", err)
		}
	}
}

type noopAllExistPostureReader struct{}

func (noopAllExistPostureReader) Run(_ context.Context, _ string, params map[string]any) ([]map[string]any, error) {
	if candidates, ok := params["candidate_uids"].([]any); ok {
		out := make([]map[string]any, len(candidates))
		for i, c := range candidates {
			out[i] = map[string]any{"existing_uid": c}
		}
		return out, nil
	}
	candidates, _ := params["candidate_ids"].([]any)
	out := make([]map[string]any, len(candidates))
	for i, c := range candidates {
		out[i] = map[string]any{"existing_id": c}
	}
	return out, nil
}

func BenchmarkNodePropertyUpsert_EC2InternetExposure(b *testing.B) {
	rows := make([]map[string]any, 0, benchCorpusRows)
	for i := 0; i < benchCorpusRows; i++ {
		rows = append(rows, map[string]any{
			"uid":              fmt.Sprintf("uid-%d", i),
			"state":            "exposed",
			"internet_exposed": true,
			"reason":           "public_ip",
			"source_fact_id":   "fact-1",
		})
	}
	writer := ec2.NewEC2InternetExposureNodeWriter(noopGroupExecutor{}, noopAllExistPostureReader{}, 500)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := writer.WriteEC2InternetExposureNodes(ctx, rows, "scope-1", "gen-1", "reducer/ec2-internet-exposure"); err != nil {
			b.Fatalf("WriteEC2InternetExposureNodes: %v", err)
		}
	}
}

func benchNodePropertySpec() generic.NodePropertyWriteSpec {
	return generic.NodePropertyWriteSpec{
		Label:        "CloudResource",
		IdentityKeys: []string{"uid"},
		Properties: []string{
			"ec2_block_device_kms_state",
			"ec2_block_device_kms_reason",
			"ec2_block_device_volume_count",
			"ec2_block_device_encrypted_volume_count",
			"ec2_block_device_unencrypted_volume_count",
			"ec2_block_device_unresolved_volume_count",
			"ec2_block_device_kms_key_count",
			"ec2_block_device_volume_ids",
			"ec2_block_device_kms_key_ids",
		},
		PropertyRowKeys: map[string]string{
			"ec2_block_device_kms_state":                "state",
			"ec2_block_device_kms_reason":               "reason",
			"ec2_block_device_volume_count":             "volume_count",
			"ec2_block_device_encrypted_volume_count":   "encrypted_volume_count",
			"ec2_block_device_unencrypted_volume_count": "unencrypted_volume_count",
			"ec2_block_device_unresolved_volume_count":  "unresolved_volume_count",
			"ec2_block_device_kms_key_count":            "kms_key_count",
			"ec2_block_device_volume_ids":               "volume_ids",
			"ec2_block_device_kms_key_ids":              "kms_key_ids",
		},
		ProvenancePrefix: "ec2_block_device_kms_",
		Phase:            "ec2_block_device_kms_posture",
	}
}

func benchNodePropertyProv() generic.Provenance {
	return generic.Provenance{
		ScopeID:        "scope-1",
		GenerationID:   "gen-1",
		EvidenceSource: "reducer/ec2-kms",
		TruthLevel:     generic.TruthLevelDerived,
	}
}

func BenchmarkNodePropertyUpsert_GenericNodePropertyWriter(b *testing.B) {
	rows := benchPostureRows(benchCorpusRows)
	writer := generic.NewGenericNodePropertyWriterWithDialect(noopGroupExecutor{}, 500, search.On)
	spec := benchNodePropertySpec()
	prov := benchNodePropertyProv()
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := writer.WriteNodeProperties(ctx, spec, rows, prov); err != nil {
			b.Fatalf("WriteNodeProperties: %v", err)
		}
	}
}

// BenchmarkNodePropertyUpsert_GenericNodePropertyWriter_WithExistenceReader
// matches posture node writers' exact shape (batched PostureExistenceReader
// pre-filter + GroupExecutor MERGE) for an apples-to-apples Gate 4 comparison.
func BenchmarkNodePropertyUpsert_GenericNodePropertyWriter_WithExistenceReader(b *testing.B) {
	rows := benchPostureRows(benchCorpusRows)
	writer := generic.NewGenericNodePropertyWriterWithExistenceReader(noopGroupExecutor{}, noopAllExistPostureReader{}, 500, search.On)
	spec := benchNodePropertySpec()
	prov := benchNodePropertyProv()
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := writer.WriteNodeProperties(ctx, spec, rows, prov); err != nil {
			b.Fatalf("WriteNodeProperties(existence-gated): %v", err)
		}
	}
}
