// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generic_test

import (
	"context"
	"reflect"
	"strings"
	"testing"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	sharedintent "github.com/eshu-hq/eshu/go/internal/contract/intent"
	"github.com/eshu-hq/eshu/go/internal/graph"
	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/ec2"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/resource"
	edgewriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
)

// TestParityWithCloudResourceNodeWriter verifies that GenericNodeWriter
// maintains full contract parity with CloudResourceNodeWriter across batched
// GroupExecutor upserts, search.Dialect toggling, attributes stripping,
// non-clobbering scope_id semantics, sequential Execute retracts, and
// deterministic replay.
func TestParityWithCloudResourceNodeWriter(t *testing.T) {
	t.Parallel()

	refExec := &recordingGroupExecutor{}
	genExec := &recordingGroupExecutor{}

	refWriter := resource.NewCloudResourceNodeWriterWithDialect(refExec, 2, search.On)
	genWriter := generic.NewGenericNodeWriterWithDialect(genExec, 2, search.On)

	rows := []map[string]any{
		{
			"uid":           "aws:123:us-east-1:aws_s3_bucket:b1",
			"arn":           "arn:aws:s3:::b1",
			"resource_id":   "b1",
			"resource_type": "aws_s3_bucket",
			"name":          "b1",
			"scope_id":      "scope-1",
			"attributes":    map[string]any{"should_strip": true},
		},
		{
			"uid":           "aws:123:us-east-1:aws_s3_bucket:b2",
			"arn":           "arn:aws:s3:::b2",
			"resource_id":   "b2",
			"resource_type": "aws_s3_bucket",
			"name":          "b2",
			"scope_id":      "",
		},
		{
			"uid":           "aws:123:us-east-1:aws_s3_bucket:b3",
			"arn":           "arn:aws:s3:::b3",
			"resource_id":   "b3",
			"resource_type": "aws_s3_bucket",
			"name":          "b3",
			"scope_id":      "scope-1",
		},
	}

	spec := generic.NodeWriteSpec{
		Label:                   "CloudResource",
		IdentityKeys:            []string{"uid"},
		Properties:              []string{"arn", "resource_id", "resource_type", "name"},
		PropertyDefaults:        map[string]any{"arn": "", "resource_id": "", "resource_type": "", "name": ""},
		AliasIDToIdentityKey:    true,
		PreserveExistingScopeID: true,
		Phase:                   "cloud_resource",
	}
	prov := generic.Provenance{
		EvidenceSource: "reducer/aws-resources",
		TruthLevel:     generic.TruthLevelExact,
	}

	if err := refWriter.WriteCloudResourceNodes(context.Background(), rows, "reducer/aws-resources"); err != nil {
		t.Fatalf("ref WriteCloudResourceNodes() error = %v", err)
	}
	if err := genWriter.WriteNodes(context.Background(), spec, rows, prov); err != nil {
		t.Fatalf("generic WriteNodes() error = %v", err)
	}

	// Same batching & GroupExecutor dispatch count: 1 group of 2 batches (3 rows at batchSize=2).
	if len(refExec.groupCalls) != len(genExec.groupCalls) || len(refExec.groupCalls[0]) != len(genExec.groupCalls[0]) {
		t.Fatalf("group dispatch mismatch: ref=%d/%d gen=%d/%d",
			len(refExec.groupCalls), len(refExec.groupCalls[0]),
			len(genExec.groupCalls), len(genExec.groupCalls[0]))
	}
	if len(refExec.executeCalls) != 0 || len(genExec.executeCalls) != 0 {
		t.Fatalf("unexpected sequential execute calls on GroupExecutor upsert")
	}

	// Assert upsert statement clauses and metadata parity.
	refUpsert := refExec.groupCalls[0][0]
	genUpsert := genExec.groupCalls[0][0]
	if genUpsert.Operation != sourcecypher.OperationCanonicalUpsert || genUpsert.Operation != refUpsert.Operation {
		t.Fatalf("upsert Operation = %q (ref %q), want %q", genUpsert.Operation, refUpsert.Operation, sourcecypher.OperationCanonicalUpsert)
	}
	for _, want := range []string{
		"UNWIND $rows AS row",
		"MERGE (n:CloudResource {uid: row.uid})",
		"SET n.id = row.uid",
		"n.arn = row.arn",
		"n.resource_id = row.resource_id",
		"n.resource_type = row.resource_type",
		"n.name = row.name",
		"n.scope_id = CASE WHEN coalesce(row.scope_id, '') = '' THEN n.scope_id ELSE row.scope_id END",
		"n.generation_id = row.generation_id",
		"n.evidence_source = row.evidence_source",
		"n.truth_level = row.truth_level",
		"n.source_fact_id = row.source_fact_id",
		"n.rule_pack = row.rule_pack",
		"n.rule_pack_version = row.rule_pack_version",
		search.Clause("n"),
	} {
		if !strings.Contains(genUpsert.Cypher, want) {
			t.Fatalf("GenericNodeWriter upsert cypher missing %q:\n%s", want, genUpsert.Cypher)
		}
	}
	if !strings.Contains(refUpsert.Cypher, search.Clause("r")) {
		t.Fatalf("reference CloudResourceNodeWriter upsert cypher missing search clause:\n%s", refUpsert.Cypher)
	}
	if genUpsert.Parameters[sourcecypher.StatementMetadataPhaseKey] != refUpsert.Parameters[sourcecypher.StatementMetadataPhaseKey] ||
		genUpsert.Parameters[sourcecypher.StatementMetadataEntityLabelKey] != refUpsert.Parameters[sourcecypher.StatementMetadataEntityLabelKey] {
		t.Fatalf("upsert metadata mismatch: gen=(%v,%v) ref=(%v,%v)",
			genUpsert.Parameters[sourcecypher.StatementMetadataPhaseKey], genUpsert.Parameters[sourcecypher.StatementMetadataEntityLabelKey],
			refUpsert.Parameters[sourcecypher.StatementMetadataPhaseKey], refUpsert.Parameters[sourcecypher.StatementMetadataEntityLabelKey])
	}

	// Assert parameter maps across both batches, including attributes stripping,
	// provenance stamping, and explicit-nil optional provenance fields.
	refBatch0 := refExec.groupCalls[0][0].Parameters["rows"].([]map[string]any)
	genBatch0 := genExec.groupCalls[0][0].Parameters["rows"].([]map[string]any)
	refBatch1 := refExec.groupCalls[0][1].Parameters["rows"].([]map[string]any)
	genBatch1 := genExec.groupCalls[0][1].Parameters["rows"].([]map[string]any)
	if len(genBatch0) != 2 || len(refBatch0) != 2 || len(genBatch1) != 1 || len(refBatch1) != 1 {
		t.Fatalf("batch row counts mismatch: gen=[%d,%d] ref=[%d,%d], want [2,1]",
			len(genBatch0), len(genBatch1), len(refBatch0), len(refBatch1))
	}
	if _, leaked := genBatch0[0]["attributes"]; leaked {
		t.Fatal("GenericNodeWriter leaked nested attributes map into emitted row parameters")
	}
	if _, leaked := refBatch0[0]["attributes"]; leaked {
		t.Fatal("reference CloudResourceNodeWriter leaked nested attributes map into emitted row parameters")
	}
	if _, intact := rows[0]["attributes"]; !intact {
		t.Fatal("WriteNodes mutated caller input fixture by removing attributes")
	}
	for _, field := range []string{"uid", "arn", "resource_id", "resource_type", "name", generic.PropScopeID, generic.PropEvidenceSource} {
		if genBatch0[0][field] != refBatch0[0][field] {
			t.Errorf("batch0 row0[%q] = %#v, ref = %#v", field, genBatch0[0][field], refBatch0[0][field])
		}
	}
	if genBatch0[0][generic.PropTruthLevel] != string(generic.TruthLevelExact) {
		t.Errorf("batch0 row0[truth_level] = %#v, want %q", genBatch0[0][generic.PropTruthLevel], generic.TruthLevelExact)
	}
	for _, optKey := range []string{generic.PropGenerationID, generic.PropSourceFactID, generic.PropRulePack, generic.PropRulePackVersion} {
		if val, present := genBatch0[0][optKey]; !present || val != nil {
			t.Errorf("batch0 row0[%q] = (%#v, present=%v), want explicit (nil, true)", optKey, val, present)
		}
	}
	if genBatch0[1][generic.PropScopeID] != "" {
		t.Errorf("batch0 row1[scope_id] = %#v, want empty string for PreserveExistingScopeID CASE", genBatch0[1][generic.PropScopeID])
	}
	if genBatch1[0]["uid"] != refBatch1[0]["uid"] || genBatch1[0][generic.PropTruthLevel] != string(generic.TruthLevelExact) {
		t.Errorf("batch1 row0 mismatch: gen=%+v ref=%+v", genBatch1[0], refBatch1[0])
	}

	// Replay idempotency: second identical write produces byte-identical statements and parameter maps.
	genExecReplay := &recordingGroupExecutor{}
	genWriterReplay := generic.NewGenericNodeWriterWithDialect(genExecReplay, 2, search.On)
	if err := genWriterReplay.WriteNodes(context.Background(), spec, rows, prov); err != nil {
		t.Fatalf("replay WriteNodes() error = %v", err)
	}
	if !reflect.DeepEqual(genExec.groupCalls, genExecReplay.groupCalls) {
		t.Fatal("GenericNodeWriter replay did not produce identical statements and parameters")
	}

	// Retract parity: sequential Execute (never ExecuteGroup), OperationCanonicalRetract, batched UNWIND DETACH DELETE.
	if err := refWriter.RetractCloudResourceNodes(context.Background(), []string{"u1", "u2", "u3"}, "reducer/aws-resources"); err != nil {
		t.Fatalf("ref RetractCloudResourceNodes() error = %v", err)
	}
	if err := genWriter.RetractNodes(context.Background(), generic.NodeRetractSpec{
		Label:          "CloudResource",
		IdentityKeys:   []string{"uid"},
		EvidenceSource: "reducer/aws-resources",
	}, []map[string]any{{"uid": "u1"}, {"uid": "u2"}, {"uid": "u3"}}); err != nil {
		t.Fatalf("generic RetractNodes() error = %v", err)
	}
	if len(refExec.executeCalls) != len(genExec.executeCalls) || len(genExec.executeCalls) != 2 {
		t.Fatalf("retract Execute call parity mismatch: ref=%d gen=%d, want 2", len(refExec.executeCalls), len(genExec.executeCalls))
	}
	if len(genExec.groupCalls) != 1 {
		t.Fatalf("retract unexpectedly used ExecuteGroup: groupCalls=%d, want 1", len(genExec.groupCalls))
	}
	if refExec.executeCalls[0].Operation != genExec.executeCalls[0].Operation ||
		genExec.executeCalls[0].Operation != sourcecypher.OperationCanonicalRetract {
		t.Fatalf("retract Operation mismatch: ref=%q gen=%q", refExec.executeCalls[0].Operation, genExec.executeCalls[0].Operation)
	}
	for _, want := range []string{
		"UNWIND $rows AS row",
		"MATCH (n:CloudResource {uid: row.uid})",
		"WHERE n.evidence_source = $evidence_source",
		"DETACH DELETE n",
	} {
		if !strings.Contains(genExec.executeCalls[0].Cypher, want) {
			t.Fatalf("GenericNodeWriter retract cypher missing %q:\n%s", want, genExec.executeCalls[0].Cypher)
		}
	}
	if genExec.executeCalls[0].Parameters["evidence_source"] != "reducer/aws-resources" {
		t.Fatalf("retract evidence_source param = %#v, want reducer/aws-resources", genExec.executeCalls[0].Parameters["evidence_source"])
	}
	retractBatch0 := genExec.executeCalls[0].Parameters["rows"].([]map[string]any)
	retractBatch1 := genExec.executeCalls[1].Parameters["rows"].([]map[string]any)
	wantRetractBatch0 := []map[string]any{{"uid": "u1"}, {"uid": "u2"}}
	wantRetractBatch1 := []map[string]any{{"uid": "u3"}}
	if !reflect.DeepEqual(retractBatch0, wantRetractBatch0) || !reflect.DeepEqual(retractBatch1, wantRetractBatch1) {
		t.Fatalf("retract row batches mismatch: got [%+v, %+v], want [%+v, %+v]",
			retractBatch0, retractBatch1, wantRetractBatch0, wantRetractBatch1)
	}
	if !reflect.DeepEqual(retractBatch0, refExec.executeCalls[0].Parameters["rows"]) ||
		!reflect.DeepEqual(retractBatch1, refExec.executeCalls[1].Parameters["rows"]) {
		t.Fatal("retract row batches diverged from reference CloudResourceNodeWriter")
	}
}

// TestParityWithEdgeWriter verifies upsert and retract contract parity between
// GenericEdgeWriter and shared EdgeWriter for registered edge types (using
// DomainWorkloadDependency / DEPENDS_ON as the reference registered domain):
// two-MATCH no-fabrication MERGE, GroupExecutor atomic upsert batching,
// deterministic replay, and sequential Execute DELETE rel retracts.
func TestParityWithEdgeWriter(t *testing.T) {
	t.Parallel()

	refExec := &recordingGroupExecutor{}
	genExec := &recordingGroupExecutor{}
	refWriter := edgewriter.NewEdgeWriter(refExec, 2)
	genWriter := generic.NewGenericEdgeWriter(genExec, 2)

	intentRows := []sharedintent.Row{
		{IntentID: "i1", ProjectionDomain: reducercontract.DomainWorkloadDependency, RepositoryID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-1", Payload: map[string]any{"workload_id": "w1", "target_workload_id": "w2"}},
		{IntentID: "i2", ProjectionDomain: reducercontract.DomainWorkloadDependency, RepositoryID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-1", Payload: map[string]any{"workload_id": "w2", "target_workload_id": "w3"}},
		{IntentID: "i3", ProjectionDomain: reducercontract.DomainWorkloadDependency, RepositoryID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-1", Payload: map[string]any{"workload_id": "w3", "target_workload_id": "w4"}},
	}
	genericRows := []map[string]any{
		{"workload_id": "w1", "target_workload_id": "w2", "attributes": map[string]any{"strip_me": true}},
		{"workload_id": "w2", "target_workload_id": "w3"},
		{"workload_id": "w3", "target_workload_id": "w4"},
	}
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
		EvidenceSource: "finalization/workloads",
		TruthLevel:     generic.TruthLevelDerived,
	}

	if _, err := refWriter.WriteEdges(context.Background(), reducercontract.DomainWorkloadDependency, intentRows, "finalization/workloads"); err != nil {
		t.Fatalf("ref EdgeWriter.WriteEdges() error = %v", err)
	}
	if err := genWriter.WriteEdges(context.Background(), spec, genericRows, prov); err != nil {
		t.Fatalf("GenericEdgeWriter.WriteEdges() error = %v", err)
	}

	if len(refExec.groupCalls) != len(genExec.groupCalls) || len(refExec.groupCalls[0]) != len(genExec.groupCalls[0]) {
		t.Fatalf("EdgeWriter upsert group dispatch mismatch: ref=%d/%d gen=%d/%d",
			len(refExec.groupCalls), len(refExec.groupCalls[0]),
			len(genExec.groupCalls), len(genExec.groupCalls[0]))
	}
	if len(refExec.executeCalls) != 0 || len(genExec.executeCalls) != 0 {
		t.Fatalf("unexpected sequential Execute calls on GroupExecutor upsert")
	}
	if genExec.groupCalls[0][0].Operation != sourcecypher.OperationCanonicalUpsert {
		t.Fatalf("GenericEdgeWriter upsert Operation = %q, want %q", genExec.groupCalls[0][0].Operation, sourcecypher.OperationCanonicalUpsert)
	}
	for _, want := range []string{
		"UNWIND $rows AS row",
		"MATCH (source:Workload {id: row.workload_id})",
		"MATCH (target:Workload {id: row.target_workload_id})",
		"MERGE (source)-[rel:DEPENDS_ON]->(target)",
		"SET rel.scope_id = $scope_id",
		"rel.generation_id = $generation_id",
		"rel.evidence_source = $evidence_source",
		"rel.truth_level = $truth_level",
		"rel.source_fact_id = $source_fact_id",
		"rel.rule_pack = $rule_pack",
		"rel.rule_pack_version = $rule_pack_version",
	} {
		if !strings.Contains(genExec.groupCalls[0][0].Cypher, want) {
			t.Fatalf("GenericEdgeWriter cypher missing %q:\n%s", want, genExec.groupCalls[0][0].Cypher)
		}
	}
	edgeStmt0 := genExec.groupCalls[0][0]
	edgeBatch0 := edgeStmt0.Parameters["rows"].([]map[string]any)
	edgeBatch1 := genExec.groupCalls[0][1].Parameters["rows"].([]map[string]any)
	if len(edgeBatch0) != 2 || len(edgeBatch1) != 1 {
		t.Fatalf("GenericEdgeWriter batch row counts = [%d,%d], want [2,1]", len(edgeBatch0), len(edgeBatch1))
	}
	if _, leaked := edgeBatch0[0]["attributes"]; leaked {
		t.Fatal("GenericEdgeWriter leaked nested attributes map into emitted row parameters")
	}
	if edgeBatch0[0]["workload_id"] != "w1" || edgeBatch0[0]["target_workload_id"] != "w2" {
		t.Fatalf("GenericEdgeWriter batch0 row0 params mismatch: %+v", edgeBatch0[0])
	}
	if edgeStmt0.Parameters[generic.PropScopeID] != "scope-1" || edgeStmt0.Parameters[generic.PropGenerationID] != "gen-1" ||
		edgeStmt0.Parameters[generic.PropEvidenceSource] != "finalization/workloads" || edgeStmt0.Parameters[generic.PropTruthLevel] != string(generic.TruthLevelDerived) {
		t.Fatalf("GenericEdgeWriter batch0 statement provenance mismatch: %+v", edgeStmt0.Parameters)
	}
	for _, optKey := range []string{generic.PropSourceFactID, generic.PropRulePack, generic.PropRulePackVersion} {
		if val, present := edgeStmt0.Parameters[optKey]; !present || val != nil {
			t.Errorf("GenericEdgeWriter batch0 stmt.Parameters[%q] = (%#v, present=%v), want explicit (nil, true)", optKey, val, present)
		}
	}
	if edgeBatch1[0]["workload_id"] != "w3" || edgeBatch1[0]["target_workload_id"] != "w4" {
		t.Fatalf("GenericEdgeWriter batch1 row0 params mismatch: %+v", edgeBatch1[0])
	}

	// Deterministic replay parity.
	genExecReplay := &recordingGroupExecutor{}
	genWriterReplay := generic.NewGenericEdgeWriter(genExecReplay, 2)
	if err := genWriterReplay.WriteEdges(context.Background(), spec, genericRows, prov); err != nil {
		t.Fatalf("replay GenericEdgeWriter.WriteEdges() error = %v", err)
	}
	if !reflect.DeepEqual(genExec.groupCalls, genExecReplay.groupCalls) {
		t.Fatal("GenericEdgeWriter replay did not produce identical statements and parameters")
	}

	// Retract parity: sequential Execute (never ExecuteGroup), OperationCanonicalRetract, fenced DELETE rel.
	if err := refWriter.RetractEdges(context.Background(), reducercontract.DomainWorkloadDependency, intentRows, "finalization/workloads"); err != nil {
		t.Fatalf("ref EdgeWriter.RetractEdges() error = %v", err)
	}
	if err := genWriter.RetractEdges(context.Background(), generic.EdgeRetractSpec{
		SourceLabel:    "Workload",
		TargetLabel:    "Workload",
		EdgeTypes:      []string{string(edgetype.DependsOn)},
		ScopeIDs:       []string{"scope-1"},
		EvidenceSource: "finalization/workloads",
		GenerationID:   "gen-1",
	}); err != nil {
		t.Fatalf("GenericEdgeWriter.RetractEdges() error = %v", err)
	}
	if len(refExec.executeCalls) != 1 || len(genExec.executeCalls) != 1 {
		t.Fatalf("EdgeWriter retract execute count mismatch: ref=%d gen=%d", len(refExec.executeCalls), len(genExec.executeCalls))
	}
	if len(genExec.groupCalls) != 1 {
		t.Fatalf("GenericEdgeWriter retract unexpectedly used ExecuteGroup: groupCalls=%d", len(genExec.groupCalls))
	}
	if genExec.executeCalls[0].Operation != sourcecypher.OperationCanonicalRetract {
		t.Fatalf("GenericEdgeWriter retract Operation = %q, want %q", genExec.executeCalls[0].Operation, sourcecypher.OperationCanonicalRetract)
	}
	for _, want := range []string{
		"MATCH (source:Workload)-[rel:DEPENDS_ON]->(:Workload)",
		"WHERE rel.scope_id IN $scope_ids",
		"AND rel.evidence_source = $evidence_source",
		"DELETE rel",
	} {
		if !strings.Contains(genExec.executeCalls[0].Cypher, want) {
			t.Fatalf("GenericEdgeWriter retract missing %q:\n%s", want, genExec.executeCalls[0].Cypher)
		}
	}
	if strings.Contains(genExec.executeCalls[0].Cypher, "DETACH DELETE") {
		t.Fatalf("GenericEdgeWriter retract must DELETE rel only:\n%s", genExec.executeCalls[0].Cypher)
	}
	if !reflect.DeepEqual(genExec.executeCalls[0].Parameters["scope_ids"], []string{"scope-1"}) ||
		genExec.executeCalls[0].Parameters["evidence_source"] != "finalization/workloads" {
		t.Fatalf("GenericEdgeWriter retract params mismatch: %+v", genExec.executeCalls[0].Parameters)
	}
}

// TestParityWithRegisteredCloudResourceEdgeTypes verifies upsert and retract
// contract parity between GenericEdgeWriter and CloudResourceEdgeWriter
// strictly for registered edge types (such as AWS_lambda_function_uses_image).
// Open dynamic AWS_* collector relationship edges (validated by AWS_ prefix +
// [A-Za-z0-9_] charset rather than edgetype.IsRegistered) intentionally remain
// on CloudResourceEdgeWriter; GenericEdgeWriter fails closed on unregistered
// edge types.
func TestParityWithRegisteredCloudResourceEdgeTypes(t *testing.T) {
	t.Parallel()

	refExec := &recordingGroupExecutor{}
	genExec := &recordingGroupExecutor{}
	refWriter := resource.NewCloudResourceEdgeWriter(refExec, 2)
	genWriter := generic.NewGenericEdgeWriter(genExec, 2)

	rows := []map[string]any{
		{"source_uid": "s1", "target_uid": "t1", "relationship_type": "lambda_function_uses_image", "target_type": "aws_ecr_image", "resolution_mode": "arn", "attributes": map[string]any{"drop": true}},
		{"source_uid": "s2", "target_uid": "t2", "relationship_type": "lambda_function_uses_image", "target_type": "aws_ecr_image", "resolution_mode": "arn"},
		{"source_uid": "s3", "target_uid": "t3", "relationship_type": "lambda_function_uses_image", "target_type": "aws_ecr_image", "resolution_mode": "arn"},
	}
	spec := generic.EdgeWriteSpec{
		SourceLabel:        "CloudResource",
		TargetLabel:        "CloudResource",
		SourceIdentityKeys: []string{"uid"},
		TargetIdentityKeys: []string{"uid"},
		EdgeType:           string(edgetype.AWSLambdaFunctionUsesImage),
		Properties:         []string{"relationship_type", "target_type", "resolution_mode"},
	}
	prov := generic.Provenance{
		ScopeID:        "scope-1",
		GenerationID:   "gen-1",
		EvidenceSource: "reducer/aws-relationships",
		TruthLevel:     generic.TruthLevelExact,
	}

	if err := refWriter.WriteCloudResourceEdges(context.Background(), rows, "scope-1", "gen-1", "reducer/aws-relationships"); err != nil {
		t.Fatalf("ref WriteCloudResourceEdges() error = %v", err)
	}
	if err := genWriter.WriteEdges(context.Background(), spec, rows, prov); err != nil {
		t.Fatalf("generic WriteEdges() error = %v", err)
	}

	if len(refExec.groupCalls) != len(genExec.groupCalls) || len(refExec.groupCalls[0]) != len(genExec.groupCalls[0]) {
		t.Fatalf("edge upsert group dispatch mismatch: ref=%d/%d gen=%d/%d",
			len(refExec.groupCalls), len(refExec.groupCalls[0]),
			len(genExec.groupCalls), len(genExec.groupCalls[0]))
	}
	for _, want := range []string{
		"UNWIND $rows AS row",
		"MATCH (source:CloudResource {uid: row.source_uid})",
		"MATCH (target:CloudResource {uid: row.target_uid})",
		"MERGE (source)-[rel:AWS_lambda_function_uses_image]->(target)",
		"SET rel.relationship_type = row.relationship_type",
		"rel.target_type = row.target_type",
		"rel.resolution_mode = row.resolution_mode",
		"rel.scope_id = $scope_id",
		"rel.generation_id = $generation_id",
		"rel.evidence_source = $evidence_source",
		"rel.truth_level = $truth_level",
		"rel.source_fact_id = $source_fact_id",
		"rel.rule_pack = $rule_pack",
		"rel.rule_pack_version = $rule_pack_version",
	} {
		if !strings.Contains(genExec.groupCalls[0][0].Cypher, want) {
			t.Fatalf("cloud edge upsert cypher missing %q:\n%s", want, genExec.groupCalls[0][0].Cypher)
		}
	}
	cloudEdgeStmt0 := genExec.groupCalls[0][0]
	cloudEdgeBatch0 := cloudEdgeStmt0.Parameters["rows"].([]map[string]any)
	cloudEdgeBatch1 := genExec.groupCalls[0][1].Parameters["rows"].([]map[string]any)
	if len(cloudEdgeBatch0) != 2 || len(cloudEdgeBatch1) != 1 {
		t.Fatalf("cloud edge batch row counts = [%d,%d], want [2,1]", len(cloudEdgeBatch0), len(cloudEdgeBatch1))
	}
	if _, leaked := cloudEdgeBatch0[0]["attributes"]; leaked {
		t.Fatal("GenericEdgeWriter leaked nested attributes map into cloud edge row parameters")
	}
	if cloudEdgeBatch0[0]["source_uid"] != "s1" || cloudEdgeBatch0[0]["target_uid"] != "t1" ||
		cloudEdgeBatch0[0]["relationship_type"] != "lambda_function_uses_image" ||
		cloudEdgeBatch0[0]["target_type"] != "aws_ecr_image" ||
		cloudEdgeBatch0[0]["resolution_mode"] != "arn" {
		t.Fatalf("cloud edge batch0 row0 params mismatch: %+v", cloudEdgeBatch0[0])
	}
	if cloudEdgeStmt0.Parameters[generic.PropTruthLevel] != string(generic.TruthLevelExact) ||
		cloudEdgeStmt0.Parameters[generic.PropScopeID] != "scope-1" ||
		cloudEdgeStmt0.Parameters[generic.PropGenerationID] != "gen-1" ||
		cloudEdgeStmt0.Parameters[generic.PropEvidenceSource] != "reducer/aws-relationships" {
		t.Fatalf("cloud edge batch0 statement provenance mismatch: %+v", cloudEdgeStmt0.Parameters)
	}
	for _, optKey := range []string{generic.PropSourceFactID, generic.PropRulePack, generic.PropRulePackVersion} {
		if val, present := cloudEdgeStmt0.Parameters[optKey]; !present || val != nil {
			t.Errorf("cloud edge batch0 stmt.Parameters[%q] = (%#v, present=%v), want explicit (nil, true)", optKey, val, present)
		}
	}

	// Scope-fenced retract parity.
	if err := refWriter.RetractCloudResourceEdges(context.Background(), []string{"scope-1"}, "gen-1", "reducer/aws-relationships"); err != nil {
		t.Fatalf("ref RetractCloudResourceEdges() error = %v", err)
	}
	if err := genWriter.RetractEdges(context.Background(), generic.EdgeRetractSpec{
		SourceLabel:    "CloudResource",
		TargetLabel:    "CloudResource",
		EdgeTypes:      []string{string(edgetype.AWSLambdaFunctionUsesImage)},
		ScopeIDs:       []string{"scope-1"},
		EvidenceSource: "reducer/aws-relationships",
		GenerationID:   "gen-1",
	}); err != nil {
		t.Fatalf("generic RetractEdges() error = %v", err)
	}
	if len(refExec.executeCalls) != len(genExec.executeCalls) || len(genExec.executeCalls) != 1 {
		t.Fatalf("scope retract execute count mismatch: ref=%d gen=%d", len(refExec.executeCalls), len(genExec.executeCalls))
	}
	for _, want := range []string{
		"MATCH (source:CloudResource)-[rel:AWS_lambda_function_uses_image]->(:CloudResource)",
		"rel.scope_id IN $scope_ids",
		"rel.evidence_source = $evidence_source",
		"DELETE rel",
	} {
		if !strings.Contains(genExec.executeCalls[0].Cypher, want) {
			t.Fatalf("generic edge retract missing %q:\n%s", want, genExec.executeCalls[0].Cypher)
		}
	}
	if strings.Contains(genExec.executeCalls[0].Cypher, "DETACH DELETE") {
		t.Fatalf("generic edge retract must DELETE rel only:\n%s", genExec.executeCalls[0].Cypher)
	}
	if !reflect.DeepEqual(genExec.executeCalls[0].Parameters["scope_ids"], []string{"scope-1"}) ||
		genExec.executeCalls[0].Parameters["evidence_source"] != "reducer/aws-relationships" {
		t.Fatalf("generic edge retract params mismatch: %+v", genExec.executeCalls[0].Parameters)
	}

	// Anchored retract by source UIDs parity.
	if err := refWriter.RetractCloudResourceEdgesByUIDs(context.Background(), []string{"s1", "s2", "s3"}, []string{"scope-1"}, "reducer/aws-relationships"); err != nil {
		t.Fatalf("ref RetractCloudResourceEdgesByUIDs() error = %v", err)
	}
	if err := genWriter.RetractEdgesBySourceIDs(context.Background(), generic.EdgeRetractSpec{
		SourceLabel:       "CloudResource",
		EdgeTypes:         []string{string(edgetype.AWSLambdaFunctionUsesImage)},
		SourceIdentityKey: "uid",
		ScopeIDs:          []string{"scope-1"},
		EvidenceSource:    "reducer/aws-relationships",
	}, []string{"s1", "s2", "s3"}); err != nil {
		t.Fatalf("generic RetractEdgesBySourceIDs() error = %v", err)
	}
	if len(genExec.groupCalls) != 1 {
		t.Fatalf("anchored edge retract must never use ExecuteGroup: groupCalls=%d", len(genExec.groupCalls))
	}
	if len(genExec.executeCalls) != 3 || len(refExec.executeCalls) != 2 {
		t.Fatalf("anchored edge retract total execute calls mismatch: gen=%d (want 3, batched by batchSize=2) ref=%d (want 2)", len(genExec.executeCalls), len(refExec.executeCalls))
	}
	if !reflect.DeepEqual(refExec.executeCalls[1].Parameters["source_uids"], []string{"s1", "s2", "s3"}) {
		t.Fatalf("ref anchored edge retract source_uids = %v, want [s1 s2 s3]", refExec.executeCalls[1].Parameters["source_uids"])
	}
	for _, want := range []string{
		"MATCH (source:CloudResource)-[rel:AWS_lambda_function_uses_image]->()",
		"WHERE source.uid IN $source_ids",
		"AND rel.scope_id IN $scope_ids",
		"AND rel.evidence_source = $evidence_source",
		"DELETE rel",
	} {
		if !strings.Contains(genExec.executeCalls[1].Cypher, want) {
			t.Fatalf("anchored edge retract missing %q:\n%s", want, genExec.executeCalls[1].Cypher)
		}
	}
	if !reflect.DeepEqual(genExec.executeCalls[1].Parameters["source_ids"], []string{"s1", "s2"}) ||
		!reflect.DeepEqual(genExec.executeCalls[2].Parameters["source_ids"], []string{"s3"}) {
		t.Fatalf("anchored edge retract batches mismatch: batch0=%v batch1=%v",
			genExec.executeCalls[1].Parameters["source_ids"], genExec.executeCalls[2].Parameters["source_ids"])
	}

	// Explicit boundary check: open dynamic AWS_* collector edges (not in
	// edgetype) remain accepted by CloudResourceEdgeWriter and rejected
	// fail-closed by GenericEdgeWriter.
	openRows := []map[string]any{
		{"source_uid": "s1", "target_uid": "t1", "relationship_type": "USES_KMS_KEY", "target_type": "aws_kms_key", "resolution_mode": "arn"},
	}
	openRefExec := &recordingExecutor{}
	if err := resource.NewCloudResourceEdgeWriter(openRefExec, 100).WriteCloudResourceEdges(context.Background(), openRows, "scope-1", "gen-1", "reducer/aws-relationships"); err != nil {
		t.Fatalf("CloudResourceEdgeWriter rejected open dynamic AWS_ edge: %v", err)
	}
	openGenSpec := spec
	openGenSpec.EdgeType = "AWS_USES_KMS_KEY"
	if err := generic.NewGenericEdgeWriter(&recordingExecutor{}, 100).WriteEdges(context.Background(), openGenSpec, openRows, prov); err == nil {
		t.Fatal("GenericEdgeWriter accepted unregistered AWS_USES_KMS_KEY edge, want fail-closed error")
	}
}

// TestParityWithEC2InternetExposureWriter verifies that
// GenericNodePropertyWriter matches the never-create existence-gated upsert
// and scope-fenced REMOVE retract contract of EC2InternetExposureNodeWriter.
func TestParityWithEC2InternetExposureWriter(t *testing.T) {
	t.Parallel()

	refExec := &recordingGroupExecutor{}
	genExec := &recordingGroupExecutor{}
	refReader := &echoingPostureBridge{existing: map[string]bool{"i-1": true}}
	genReader := &echoingExistenceReader{existing: map[any]bool{"i-1": true}}

	refWriter := ec2.NewEC2InternetExposureNodeWriter(refExec, refReader, 500)
	genWriter := generic.NewGenericNodePropertyWriterWithExistenceReader(genExec, genReader, 500, search.On)

	rows := []map[string]any{
		{"uid": "i-1", "state": "exposed", "internet_exposed": true, "reason": "public_ip", "attributes": map[string]any{"drop": true}},
		{"uid": "i-missing", "state": "not_exposed", "internet_exposed": false, "reason": "private_subnet"},
	}
	spec := generic.NodePropertyWriteSpec{
		Label:        "CloudResource",
		IdentityKeys: []string{"uid"},
		Properties:   []string{"ec2_internet_exposure_state", "ec2_internet_exposed", "ec2_internet_exposure_reason"},
		PropertyRowKeys: map[string]string{
			"ec2_internet_exposure_state":  "state",
			"ec2_internet_exposed":         "internet_exposed",
			"ec2_internet_exposure_reason": "reason",
		},
		ProvenancePrefix: "ec2_internet_exposure_",
	}
	prov := generic.Provenance{
		ScopeID:        "scope-ec2",
		GenerationID:   "gen-1",
		EvidenceSource: "reducer/ec2-internet-exposure",
		TruthLevel:     generic.TruthLevelDerived,
	}

	if err := refWriter.WriteEC2InternetExposureNodes(context.Background(), rows, "scope-ec2", "gen-1", "reducer/ec2-internet-exposure"); err != nil {
		t.Fatalf("ref WriteEC2InternetExposureNodes() error = %v", err)
	}
	if err := genWriter.WriteNodeProperties(context.Background(), spec, rows, prov); err != nil {
		t.Fatalf("generic WriteNodeProperties() error = %v", err)
	}

	refRows := refExec.groupCalls[0][0].Parameters["rows"].([]map[string]any)
	genRows := genExec.groupCalls[0][0].Parameters["rows"].([]map[string]any)
	if len(refRows) != 1 || len(genRows) != 1 || refRows[0]["uid"] != genRows[0]["uid"] {
		t.Fatalf("existence-filter parity mismatch: ref=%+v gen=%+v", refRows, genRows)
	}
	genPropUpsert := genExec.groupCalls[0][0]
	for _, want := range []string{
		"UNWIND $rows AS row",
		"MERGE (n:CloudResource {uid: row.uid})",
		"SET n.ec2_internet_exposure_state = row.state",
		"n.ec2_internet_exposed = row.internet_exposed",
		"n.ec2_internet_exposure_reason = row.reason",
		"n.ec2_internet_exposure_scope_id = row.scope_id",
		"n.ec2_internet_exposure_generation_id = row.generation_id",
		"n.ec2_internet_exposure_evidence_source = row.evidence_source",
		"n.ec2_internet_exposure_truth_level = row.truth_level",
		"n.ec2_internet_exposure_source_fact_id = row.source_fact_id",
		"n.ec2_internet_exposure_rule_pack = row.rule_pack",
		"n.ec2_internet_exposure_rule_pack_version = row.rule_pack_version",
	} {
		if !strings.Contains(genPropUpsert.Cypher, want) {
			t.Fatalf("GenericNodePropertyWriter upsert cypher missing %q:\n%s", want, genPropUpsert.Cypher)
		}
	}
	if _, leaked := genRows[0]["attributes"]; leaked {
		t.Fatal("GenericNodePropertyWriter leaked nested attributes map into emitted row parameters")
	}
	if genRows[0]["state"] != "exposed" || genRows[0]["internet_exposed"] != true || genRows[0]["reason"] != "public_ip" ||
		genRows[0][generic.PropScopeID] != "scope-ec2" || genRows[0][generic.PropGenerationID] != "gen-1" ||
		genRows[0][generic.PropEvidenceSource] != "reducer/ec2-internet-exposure" ||
		genRows[0][generic.PropTruthLevel] != string(generic.TruthLevelDerived) {
		t.Fatalf("GenericNodePropertyWriter row0 params mismatch: %+v", genRows[0])
	}
	for _, optKey := range []string{generic.PropSourceFactID, generic.PropRulePack, generic.PropRulePackVersion} {
		if val, present := genRows[0][optKey]; !present || val != nil {
			t.Errorf("GenericNodePropertyWriter row0[%q] = (%#v, present=%v), want explicit (nil, true)", optKey, val, present)
		}
	}

	if err := refWriter.RetractEC2InternetExposureNodes(context.Background(), []string{"scope-ec2"}, "gen-1", "reducer/ec2-internet-exposure"); err != nil {
		t.Fatalf("ref RetractEC2InternetExposureNodes() error = %v", err)
	}
	if err := genWriter.RetractNodeProperties(context.Background(), generic.NodePropertyRetractSpec{
		Label:            "CloudResource",
		Properties:       spec.Properties,
		ProvenancePrefix: spec.ProvenancePrefix,
		ScopeIDs:         []string{"scope-ec2"},
		EvidenceSource:   "reducer/ec2-internet-exposure",
		GenerationID:     "gen-1",
	}); err != nil {
		t.Fatalf("generic RetractNodeProperties() error = %v", err)
	}
	if len(refExec.executeCalls) != 1 || len(genExec.executeCalls) != 1 {
		t.Fatalf("retract execute count mismatch: ref=%d gen=%d", len(refExec.executeCalls), len(genExec.executeCalls))
	}
	if refExec.executeCalls[0].Operation != sourcecypher.OperationCanonicalRetract ||
		genExec.executeCalls[0].Operation != sourcecypher.OperationCanonicalRetract {
		t.Fatal("retract Operation must be OperationCanonicalRetract")
	}
	genPropRetract := genExec.executeCalls[0]
	for _, want := range []string{
		"MATCH (n:CloudResource)",
		"WHERE n.ec2_internet_exposure_scope_id IN $scope_ids",
		"AND n.ec2_internet_exposure_evidence_source = $evidence_source",
		"REMOVE n.ec2_internet_exposure_state",
		"n.ec2_internet_exposed",
		"n.ec2_internet_exposure_reason",
		"n.ec2_internet_exposure_scope_id",
		"n.ec2_internet_exposure_generation_id",
		"n.ec2_internet_exposure_evidence_source",
		"n.ec2_internet_exposure_truth_level",
		"n.ec2_internet_exposure_source_fact_id",
		"n.ec2_internet_exposure_rule_pack",
		"n.ec2_internet_exposure_rule_pack_version",
	} {
		if !strings.Contains(genPropRetract.Cypher, want) {
			t.Fatalf("GenericNodePropertyWriter retract cypher missing %q:\n%s", want, genPropRetract.Cypher)
		}
	}
	if strings.Contains(genPropRetract.Cypher, "DELETE") {
		t.Fatalf("GenericNodePropertyWriter retract must use REMOVE only, never DELETE:\n%s", genPropRetract.Cypher)
	}
	if strings.Contains(genPropRetract.Cypher, "n.scope_id") || strings.Contains(genPropRetract.Cypher, "n.evidence_source") {
		t.Fatalf("GenericNodePropertyWriter retract must never touch unprefixed primary provenance:\n%s", genPropRetract.Cypher)
	}
	if !reflect.DeepEqual(genPropRetract.Parameters["scope_ids"], []string{"scope-ec2"}) ||
		genPropRetract.Parameters["evidence_source"] != "reducer/ec2-internet-exposure" {
		t.Fatalf("GenericNodePropertyWriter retract params mismatch: %+v", genPropRetract.Parameters)
	}
}

// TestGeneratedCypherPassesIndexKeyGuardAnalysis verifies that every Cypher
// statement emitted by GenericNodeWriter, GenericEdgeWriter, and
// GenericNodePropertyWriter is completely analyzable by
// graph.UnanalyzedIndexWrites with zero findings.
func TestGeneratedCypherPassesIndexKeyGuardAnalysis(t *testing.T) {
	t.Parallel()

	exec := &recordingExecutor{}
	nodeWriter := generic.NewGenericNodeWriterWithDialect(exec, 500, search.On)
	prov := generic.Provenance{ScopeID: "s1", GenerationID: "g1", EvidenceSource: "reducer/test", TruthLevel: generic.TruthLevelDerived}

	for _, spec := range []generic.NodeWriteSpec{
		{Label: "CloudResource", IdentityKeys: []string{"uid"}, Properties: []string{"arn", "name"}, AliasIDToIdentityKey: true, PreserveExistingScopeID: true},
		{Label: "ExternalPrincipal", IdentityKeys: []string{"uid"}, Properties: []string{"principal_kind", "principal_value"}},
		{Label: "Repository", IdentityKeys: []string{"id"}, Properties: []string{"name"}},
		{Label: "Parameter", IdentityKeys: []string{"name", "path", "function_line_number"}, Properties: []string{"type_name"}},
	} {
		row := map[string]any{"uid": "u1", "id": "r1", "name": "n1", "path": "a.go", "function_line_number": 1}
		if err := nodeWriter.WriteNodes(context.Background(), spec, []map[string]any{row}, prov); err != nil {
			t.Fatalf("WriteNodes(%s) error = %v", spec.Label, err)
		}
	}

	edgeWriter := generic.NewGenericEdgeWriter(exec, 500)
	if err := edgeWriter.WriteEdges(context.Background(), generic.EdgeWriteSpec{
		SourceLabel: "CloudResource", TargetLabel: "CloudResource",
		SourceIdentityKeys: []string{"uid"}, TargetIdentityKeys: []string{"uid"},
		EdgeType: string(edgetype.CanAssume), Properties: []string{"resolution_mode"},
	}, []map[string]any{{"source_uid": "s1", "target_uid": "t1"}}, prov); err != nil {
		t.Fatalf("WriteEdges() error = %v", err)
	}
	// Cover a relationship type with a schema property index on rel.scope_id in
	// both batch-constant and per-row provenance modes.
	if err := edgeWriter.WriteEdges(context.Background(), generic.EdgeWriteSpec{
		SourceLabel: "SecretsIAMServiceAccount", TargetLabel: "CloudResource",
		SourceIdentityKeys: []string{"uid"}, TargetIdentityKeys: []string{"uid"},
		EdgeType: string(edgetype.SecretsIamAssumesIamRole),
	}, []map[string]any{{"source_uid": "sa-1", "target_uid": "role-1"}}, prov); err != nil {
		t.Fatalf("WriteEdges(indexed rel batch-prov) error = %v", err)
	}
	if err := edgeWriter.WriteEdges(context.Background(), generic.EdgeWriteSpec{
		SourceLabel: "SecretsIAMServiceAccount", TargetLabel: "CloudResource",
		SourceIdentityKeys: []string{"uid"}, TargetIdentityKeys: []string{"uid"},
		EdgeType: string(edgetype.SecretsIamAssumesIamRole),
	}, []map[string]any{{"source_uid": "sa-1", "target_uid": "role-1", "source_fact_id": "fact-override"}}, prov); err != nil {
		t.Fatalf("WriteEdges(indexed rel row-prov) error = %v", err)
	}

	propWriter := generic.NewGenericNodePropertyWriterWithDialect(exec, 500, search.On)
	if err := propWriter.WriteNodeProperties(context.Background(), generic.NodePropertyWriteSpec{
		Label: "CloudResource", IdentityKeys: []string{"uid"},
		Properties: []string{"ec2_block_device_kms_state"}, ProvenancePrefix: "ec2_block_device_kms_",
	}, []map[string]any{{"uid": "u1", "ec2_block_device_kms_state": "encrypted"}}, prov); err != nil {
		t.Fatalf("WriteNodeProperties() error = %v", err)
	}

	for i, stmt := range exec.calls {
		if unanalyzed, _ := graph.UnanalyzedIndexWrites(stmt.Cypher); len(unanalyzed) > 0 {
			t.Errorf("statement %d has unanalyzed index writes %+v:\n%s", i, unanalyzed, stmt.Cypher)
		}
	}
}

type echoingPostureBridge struct {
	existing map[string]bool
}

func (b *echoingPostureBridge) Run(_ context.Context, _ string, params map[string]any) ([]map[string]any, error) {
	candidates, _ := params["candidate_uids"].([]any)
	rows := make([]map[string]any, 0, len(candidates))
	for _, c := range candidates {
		uid, _ := c.(string)
		if b.existing[uid] {
			rows = append(rows, map[string]any{"existing_uid": uid})
		}
	}
	return rows, nil
}
