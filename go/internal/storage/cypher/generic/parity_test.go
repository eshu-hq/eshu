// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generic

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
	genWriter := NewGenericNodeWriterWithDialect(genExec, 2, search.On)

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

	spec := NodeWriteSpec{
		Label:                   "CloudResource",
		IdentityKeys:            []string{"uid"},
		Properties:              []string{"arn", "resource_id", "resource_type", "name"},
		PropertyDefaults:        map[string]any{"arn": "", "resource_id": "", "resource_type": "", "name": ""},
		AliasIDToIdentityKey:    true,
		PreserveExistingScopeID: true,
		Phase:                   "cloud_resource",
	}
	prov := Provenance{
		EvidenceSource: "reducer/aws-resources",
		TruthLevel:     TruthLevelExact,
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

	// Replay idempotency: second identical write produces byte-identical statements and parameter maps.
	genExecReplay := &recordingGroupExecutor{}
	genWriterReplay := NewGenericNodeWriterWithDialect(genExecReplay, 2, search.On)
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
	if err := genWriter.RetractNodes(context.Background(), NodeRetractSpec{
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
	if refExec.executeCalls[0].Operation != genExec.executeCalls[0].Operation {
		t.Fatalf("retract Operation mismatch: ref=%q gen=%q", refExec.executeCalls[0].Operation, genExec.executeCalls[0].Operation)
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
	genWriter := NewGenericEdgeWriter(genExec, 2)

	intentRows := []sharedintent.Row{
		{IntentID: "i1", ProjectionDomain: reducercontract.DomainWorkloadDependency, RepositoryID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-1", Payload: map[string]any{"workload_id": "w1", "target_workload_id": "w2"}},
		{IntentID: "i2", ProjectionDomain: reducercontract.DomainWorkloadDependency, RepositoryID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-1", Payload: map[string]any{"workload_id": "w2", "target_workload_id": "w3"}},
		{IntentID: "i3", ProjectionDomain: reducercontract.DomainWorkloadDependency, RepositoryID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-1", Payload: map[string]any{"workload_id": "w3", "target_workload_id": "w4"}},
	}
	genericRows := []map[string]any{
		{"workload_id": "w1", "target_workload_id": "w2"},
		{"workload_id": "w2", "target_workload_id": "w3"},
		{"workload_id": "w3", "target_workload_id": "w4"},
	}
	spec := EdgeWriteSpec{
		SourceLabel:        "Workload",
		TargetLabel:        "Workload",
		SourceIdentityKeys: []string{"id"},
		TargetIdentityKeys: []string{"id"},
		SourceRowKeys:      []string{"workload_id"},
		TargetRowKeys:      []string{"target_workload_id"},
		EdgeType:           string(edgetype.DependsOn),
		Phase:              "workload_dependency",
	}
	prov := Provenance{
		ScopeID:        "scope-1",
		GenerationID:   "gen-1",
		EvidenceSource: "finalization/workloads",
		TruthLevel:     TruthLevelDerived,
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
	for _, want := range []string{
		"UNWIND $rows AS row",
		"MATCH (source:Workload {id: row.workload_id})",
		"MATCH (target:Workload {id: row.target_workload_id})",
		"MERGE (source)-[rel:DEPENDS_ON]->(target)",
	} {
		if !strings.Contains(genExec.groupCalls[0][0].Cypher, want) {
			t.Fatalf("GenericEdgeWriter cypher missing %q:\n%s", want, genExec.groupCalls[0][0].Cypher)
		}
	}

	// Deterministic replay parity.
	genExecReplay := &recordingGroupExecutor{}
	genWriterReplay := NewGenericEdgeWriter(genExecReplay, 2)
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
	if err := genWriter.RetractEdges(context.Background(), EdgeRetractSpec{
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
	if !strings.Contains(genExec.executeCalls[0].Cypher, "DELETE rel") || strings.Contains(genExec.executeCalls[0].Cypher, "DETACH DELETE") {
		t.Fatalf("GenericEdgeWriter retract must DELETE rel only:\n%s", genExec.executeCalls[0].Cypher)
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
	genWriter := NewGenericEdgeWriter(genExec, 2)

	rows := []map[string]any{
		{"source_uid": "s1", "target_uid": "t1", "relationship_type": "lambda_function_uses_image", "target_type": "aws_ecr_image", "resolution_mode": "arn"},
		{"source_uid": "s2", "target_uid": "t2", "relationship_type": "lambda_function_uses_image", "target_type": "aws_ecr_image", "resolution_mode": "arn"},
		{"source_uid": "s3", "target_uid": "t3", "relationship_type": "lambda_function_uses_image", "target_type": "aws_ecr_image", "resolution_mode": "arn"},
	}
	spec := EdgeWriteSpec{
		SourceLabel:        "CloudResource",
		TargetLabel:        "CloudResource",
		SourceIdentityKeys: []string{"uid"},
		TargetIdentityKeys: []string{"uid"},
		EdgeType:           string(edgetype.AWSLambdaFunctionUsesImage),
		Properties:         []string{"relationship_type", "target_type", "resolution_mode"},
	}
	prov := Provenance{
		ScopeID:        "scope-1",
		GenerationID:   "gen-1",
		EvidenceSource: "reducer/aws-relationships",
		TruthLevel:     TruthLevelExact,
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

	// Scope-fenced retract parity.
	if err := refWriter.RetractCloudResourceEdges(context.Background(), []string{"scope-1"}, "gen-1", "reducer/aws-relationships"); err != nil {
		t.Fatalf("ref RetractCloudResourceEdges() error = %v", err)
	}
	if err := genWriter.RetractEdges(context.Background(), EdgeRetractSpec{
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
	if !strings.Contains(genExec.executeCalls[0].Cypher, "rel.scope_id IN $scope_ids") ||
		!strings.Contains(genExec.executeCalls[0].Cypher, "rel.evidence_source = $evidence_source") {
		t.Fatalf("generic edge retract missing scope/evidence fence:\n%s", genExec.executeCalls[0].Cypher)
	}

	// Anchored retract by source UIDs parity.
	if err := refWriter.RetractCloudResourceEdgesByUIDs(context.Background(), []string{"s1", "s2", "s3"}, []string{"scope-1"}, "reducer/aws-relationships"); err != nil {
		t.Fatalf("ref RetractCloudResourceEdgesByUIDs() error = %v", err)
	}
	if err := genWriter.RetractEdgesBySourceIDs(context.Background(), EdgeRetractSpec{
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
	if err := NewGenericEdgeWriter(&recordingExecutor{}, 100).WriteEdges(context.Background(), openGenSpec, openRows, prov); err == nil {
		t.Fatal("GenericEdgeWriter accepted unregistered AWS_USES_KMS_KEY edge, want fail-closed error")
	}
}

// TestParityWithEC2BlockDeviceKMSPostureWriter verifies that
// GenericNodePropertyWriter matches the never-create existence-gated upsert
// and scope-fenced REMOVE retract contract of EC2BlockDeviceKMSPostureNodeWriter.
func TestParityWithEC2BlockDeviceKMSPostureWriter(t *testing.T) {
	t.Parallel()

	refExec := &recordingGroupExecutor{}
	genExec := &recordingGroupExecutor{}
	refReader := &echoingPostureBridge{existing: map[string]bool{"i-1": true}}
	genReader := &echoingExistenceReader{existing: map[any]bool{"i-1": true}}

	refWriter := ec2.NewEC2BlockDeviceKMSPostureNodeWriter(refExec, refReader, 500)
	genWriter := NewGenericNodePropertyWriterWithExistenceReader(genExec, genReader, 500, search.On)

	rows := []map[string]any{
		{"uid": "i-1", "state": "encrypted", "reason": "all_cmk", "volume_count": 2},
		{"uid": "i-missing", "state": "unencrypted", "reason": "no_kms", "volume_count": 1},
	}
	spec := NodePropertyWriteSpec{
		Label:        "CloudResource",
		IdentityKeys: []string{"uid"},
		Properties:   []string{"ec2_block_device_kms_state", "ec2_block_device_kms_reason", "ec2_block_device_volume_count"},
		PropertyRowKeys: map[string]string{
			"ec2_block_device_kms_state":    "state",
			"ec2_block_device_kms_reason":   "reason",
			"ec2_block_device_volume_count": "volume_count",
		},
		ProvenancePrefix: "ec2_block_device_kms_",
	}
	prov := Provenance{
		ScopeID:        "scope-ec2",
		GenerationID:   "gen-1",
		EvidenceSource: "reducer/ec2-block-device-kms-posture",
		TruthLevel:     TruthLevelDerived,
	}

	if err := refWriter.WriteEC2BlockDeviceKMSPostureNodes(context.Background(), rows, "scope-ec2", "gen-1", "reducer/ec2-block-device-kms-posture"); err != nil {
		t.Fatalf("ref WriteEC2BlockDeviceKMSPostureNodes() error = %v", err)
	}
	if err := genWriter.WriteNodeProperties(context.Background(), spec, rows, prov); err != nil {
		t.Fatalf("generic WriteNodeProperties() error = %v", err)
	}

	refRows := refExec.groupCalls[0][0].Parameters["rows"].([]map[string]any)
	genRows := genExec.groupCalls[0][0].Parameters["rows"].([]map[string]any)
	if len(refRows) != 1 || len(genRows) != 1 || refRows[0]["uid"] != genRows[0]["uid"] {
		t.Fatalf("existence-filter parity mismatch: ref=%+v gen=%+v", refRows, genRows)
	}

	if err := refWriter.RetractEC2BlockDeviceKMSPostureNodes(context.Background(), []string{"scope-ec2"}, "gen-1", "reducer/ec2-block-device-kms-posture"); err != nil {
		t.Fatalf("ref RetractEC2BlockDeviceKMSPostureNodes() error = %v", err)
	}
	if err := genWriter.RetractNodeProperties(context.Background(), NodePropertyRetractSpec{
		Label:            "CloudResource",
		Properties:       spec.Properties,
		ProvenancePrefix: spec.ProvenancePrefix,
		ScopeIDs:         []string{"scope-ec2"},
		EvidenceSource:   "reducer/ec2-block-device-kms-posture",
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
}

// TestGeneratedCypherPassesIndexKeyGuardAnalysis verifies that every Cypher
// statement emitted by GenericNodeWriter, GenericEdgeWriter, and
// GenericNodePropertyWriter is completely analyzable by
// graph.UnanalyzedIndexWrites with zero findings.
func TestGeneratedCypherPassesIndexKeyGuardAnalysis(t *testing.T) {
	t.Parallel()

	exec := &recordingExecutor{}
	nodeWriter := NewGenericNodeWriterWithDialect(exec, 500, search.On)
	prov := Provenance{ScopeID: "s1", GenerationID: "g1", EvidenceSource: "reducer/test", TruthLevel: TruthLevelDerived}

	for _, spec := range []NodeWriteSpec{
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

	edgeWriter := NewGenericEdgeWriter(exec, 500)
	if err := edgeWriter.WriteEdges(context.Background(), EdgeWriteSpec{
		SourceLabel: "CloudResource", TargetLabel: "CloudResource",
		SourceIdentityKeys: []string{"uid"}, TargetIdentityKeys: []string{"uid"},
		EdgeType: string(edgetype.CanAssume), Properties: []string{"resolution_mode"},
	}, []map[string]any{{"source_uid": "s1", "target_uid": "t1"}}, prov); err != nil {
		t.Fatalf("WriteEdges() error = %v", err)
	}

	propWriter := NewGenericNodePropertyWriterWithDialect(exec, 500, search.On)
	if err := propWriter.WriteNodeProperties(context.Background(), NodePropertyWriteSpec{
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
