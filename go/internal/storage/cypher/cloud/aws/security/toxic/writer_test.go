// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package toxic

import (
	"context"
	"errors"
	"strings"
	"testing"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

type recordingToxicExecutor struct {
	execCalls  []sourcecypher.Statement
	groupCalls [][]sourcecypher.Statement
	execErr    error
	groupErr   error
}

func (e *recordingToxicExecutor) Execute(_ context.Context, stmt sourcecypher.Statement) error {
	if e.execErr != nil {
		return e.execErr
	}
	e.execCalls = append(e.execCalls, stmt)
	return nil
}

func (e *recordingToxicExecutor) ExecuteGroup(_ context.Context, stmts []sourcecypher.Statement) error {
	if e.groupErr != nil {
		return e.groupErr
	}
	e.groupCalls = append(e.groupCalls, stmts)
	return nil
}

type stubToxicReader struct {
	results    map[string][]map[string]any
	errOn      string
	calls      []string
	callParams []map[string]any
}

func (r *stubToxicReader) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	r.calls = append(r.calls, cypher)
	cp := make(map[string]any, len(params))
	for k, v := range params {
		cp[k] = v
	}
	r.callParams = append(r.callParams, cp)
	if r.errOn != "" && strings.Contains(cypher, r.errOn) {
		return nil, errors.New("boom reader")
	}
	for needle, rows := range r.results {
		if strings.Contains(cypher, needle) {
			return rows, nil
		}
	}
	return nil, nil
}

func TestWriteToxicCombinationFindingsCypherContractAndEdges(t *testing.T) {
	t.Parallel()

	exec := &recordingToxicExecutor{}
	writer := NewToxicCombinationWriter(exec, nil, 10)
	rows := []map[string]any{
		{
			"uid":                "tcf-1",
			"rule_id":            "internet_exposed_imdsv1_broad_iam",
			"finding_title":      "Internet-exposed EC2 host with IMDSv1 and broad IAM",
			"finding_severity":   "critical",
			"risk_score":         90,
			"factor_count":       3,
			"factors_json":       `[]`,
			"factor_ids":         []string{"public_exposure", "imdsv1_enabled", "broad_iam"},
			"evidence_ids":       []string{"fact-1", "fact-2"},
			"omitted_collectors": []string{"ssm"},
			"host_uid":           "aws:111122223333:us-east-1:aws_ec2_instance:i-1",
			"host_arn":           "arn:aws:ec2:us-east-1:111122223333:instance/i-1",
			"host_resource_id":   "i-1",
			"host_name":          "web-1",
			"account_id":         "111122223333",
			"region":             "us-east-1",
			"environment":        "prod",
			"scope_id":           "stale-scope",
			"generation_id":      "stale-gen",
			"evidence_source":    "stale-src",
			"involved_resources": []map[string]string{
				{"resource_uid": "aws:111122223333:us-east-1:aws_ec2_instance:i-1", "resource_role": "target_host"},
				{"resource_uid": "aws:111122223333:us-east-1:aws_elbv2_load_balancer:alb-1", "resource_role": "entry_point"},
				{"resource_uid": "aws:111122223333:us-east-1:aws_elbv2_load_balancer:alb-1", "resource_role": "entry_point"},
			},
		},
	}

	if err := writer.WriteToxicCombinationFindings(context.Background(), rows, "scope-a", "gen-2", ToxicCombinationEvidenceSource); err != nil {
		t.Fatalf("WriteToxicCombinationFindings() error = %v", err)
	}
	if len(exec.groupCalls) != 1 || len(exec.groupCalls[0]) != 2 {
		t.Fatalf("groupCalls = %#v, want 1 group of 2 statements (nodes + edges)", exec.groupCalls)
	}

	nodeStmt := exec.groupCalls[0][0]
	if nodeStmt.Operation != sourcecypher.OperationCanonicalUpsert {
		t.Fatalf("nodeStmt.Operation = %v, want upsert", nodeStmt.Operation)
	}
	for _, want := range []string{
		"UNWIND $rows AS row",
		"MERGE (f:ToxicCombinationFinding {uid: row.uid})",
		"SET f.id = row.uid",
		"f.title = row.finding_title",
		"f.severity = row.finding_severity",
	} {
		if !strings.Contains(nodeStmt.Cypher, want) {
			t.Fatalf("nodeStmt.Cypher missing %q:\n%s", want, nodeStmt.Cypher)
		}
	}
	nodeRows := nodeStmt.Parameters["rows"].([]map[string]any)
	if nodeRows[0]["scope_id"] != "scope-a" || nodeRows[0]["generation_id"] != "gen-2" || nodeRows[0]["evidence_source"] != ToxicCombinationEvidenceSource {
		t.Fatalf("node row stamps = %#v, want scope-a/gen-2/%s", nodeRows[0], ToxicCombinationEvidenceSource)
	}
	if _, hasInvolved := nodeRows[0]["involved_resources"]; hasInvolved {
		t.Fatalf("node row must strip helper key involved_resources: %#v", nodeRows[0])
	}

	edgeStmt := exec.groupCalls[0][1]
	for _, want := range []string{
		"UNWIND $rows AS row",
		"MATCH (f:ToxicCombinationFinding {uid: row.finding_uid})",
		"MATCH (r:CloudResource {uid: row.resource_uid})",
		"MERGE (f)-[rel:INVOLVES_RESOURCE]->(r)",
		"SET rel.role = row.resource_role",
	} {
		if !strings.Contains(edgeStmt.Cypher, want) {
			t.Fatalf("edgeStmt.Cypher missing %q:\n%s", want, edgeStmt.Cypher)
		}
	}
	if strings.Contains(edgeStmt.Cypher, "MERGE (r:CloudResource") || strings.Contains(edgeStmt.Cypher, "MERGE (f:ToxicCombinationFinding") {
		t.Fatalf("edgeStmt must MATCH endpoints and never fabricate nodes:\n%s", edgeStmt.Cypher)
	}
	edgeRows := edgeStmt.Parameters["rows"].([]map[string]any)
	if len(edgeRows) != 2 {
		t.Fatalf("len(edgeRows) = %d, want 2 deduplicated edges (got %#v)", len(edgeRows), edgeRows)
	}
}

func TestWriteToxicCombinationFindingsNoOpAndNilExecutor(t *testing.T) {
	t.Parallel()

	exec := &recordingToxicExecutor{}
	writer := NewToxicCombinationWriter(exec, nil, 0)
	if err := writer.WriteToxicCombinationFindings(context.Background(), nil, "s", "g", ToxicCombinationEvidenceSource); err != nil {
		t.Fatalf("empty write error = %v", err)
	}
	if len(exec.execCalls) != 0 || len(exec.groupCalls) != 0 {
		t.Fatalf("expected 0 calls for empty write, got exec=%d group=%d", len(exec.execCalls), len(exec.groupCalls))
	}

	nilWriter := NewToxicCombinationWriter(nil, nil, 0)
	err := nilWriter.WriteToxicCombinationFindings(context.Background(), []map[string]any{{"uid": "u1"}}, "s", "g", ToxicCombinationEvidenceSource)
	if err == nil {
		t.Fatal("expected error for nil executor on non-empty write")
	}
}

func TestRetractToxicCombinationFindingsAndHasScoped(t *testing.T) {
	t.Parallel()

	exec := &recordingToxicExecutor{}
	reader := &stubToxicReader{
		results: map[string][]map[string]any{
			"RETURN f.uid AS uid LIMIT 1": {{"uid": "f-1"}},
		},
	}
	writer := NewToxicCombinationWriter(exec, reader, 10)

	if err := writer.RetractToxicCombinationFindings(context.Background(), []string{"scope-a"}, "gen-2", ToxicCombinationEvidenceSource); err != nil {
		t.Fatalf("RetractToxicCombinationFindings() error = %v", err)
	}
	if len(exec.execCalls) != 2 || len(exec.groupCalls) != 0 {
		t.Fatalf("cross-gen retract must execute edge retract then node detach sequentially, got exec=%d group=%d", len(exec.execCalls), len(exec.groupCalls))
	}
	edgeRetract := exec.execCalls[0]
	if edgeRetract.Operation != sourcecypher.OperationCanonicalRetract {
		t.Fatalf("edge retract operation = %v, want OperationCanonicalRetract", edgeRetract.Operation)
	}
	for _, want := range []string{
		"MATCH (f:ToxicCombinationFinding)-[rel:INVOLVES_RESOURCE]->(:CloudResource)",
		"f.scope_id IN $scope_ids",
		"rel.scope_id IN $scope_ids",
		"rel.evidence_source = $evidence_source",
		"coalesce(rel.generation_id, '') <> $generation_id",
		"DELETE rel",
	} {
		if !strings.Contains(edgeRetract.Cypher, want) {
			t.Fatalf("edge retract cypher missing %q:\n%s", want, edgeRetract.Cypher)
		}
	}
	retract := exec.execCalls[1]
	if retract.Operation != sourcecypher.OperationCanonicalRetract {
		t.Fatalf("retract operation = %v, want OperationCanonicalRetract", retract.Operation)
	}
	for _, want := range []string{"MATCH (f:ToxicCombinationFinding)", "f.scope_id IN $scope_ids", "f.evidence_source = $evidence_source", "coalesce(f.generation_id, '') <> $generation_id", "DETACH DELETE f"} {
		if !strings.Contains(retract.Cypher, want) {
			t.Fatalf("retract cypher missing %q:\n%s", want, retract.Cypher)
		}
	}

	if err := writer.RetractScopeToxicCombinationFindings(context.Background(), []string{"scope-a"}, ToxicCombinationEvidenceSource); err != nil {
		t.Fatalf("RetractScopeToxicCombinationFindings() error = %v", err)
	}
	if len(exec.execCalls) != 3 {
		t.Fatalf("expected 3 execCalls after scope retract, got %d", len(exec.execCalls))
	}
	if strings.Contains(exec.execCalls[2].Cypher, "generation_id") {
		t.Fatalf("scope retract must not filter by generation_id:\n%s", exec.execCalls[2].Cypher)
	}

	has, err := writer.HasScopedToxicCombinationFindings(context.Background(), []string{"scope-a"}, ToxicCombinationEvidenceSource)
	if err != nil || !has {
		t.Fatalf("HasScopedToxicCombinationFindings() = %v, %v; want true, nil", has, err)
	}
	hasEmpty, err := writer.HasScopedToxicCombinationFindings(context.Background(), nil, ToxicCombinationEvidenceSource)
	if err != nil || hasEmpty {
		t.Fatalf("HasScopedToxicCombinationFindings(nil) = %v, %v; want false, nil", hasEmpty, err)
	}
}

func TestReadHostRiskSignalsAggregatesAndSkipsMissingHosts(t *testing.T) {
	t.Parallel()

	host1UID := "aws:111122223333:us-east-1:aws_ec2_instance:i-1"
	hostMissingUID := "aws:111122223333:us-east-1:aws_ec2_instance:i-missing"
	reader := &stubToxicReader{
		results: map[string][]map[string]any{
			"host.imds_v2_required AS imds_v2_required": {
				{
					"uid":                                  host1UID,
					"arn":                                  "arn:aws:ec2:us-east-1:111122223333:instance/i-1",
					"resource_id":                          "i-1",
					"name":                                 "web-1",
					"account_id":                           "111122223333",
					"region":                               "us-east-1",
					"environment":                          "prod",
					"imds_v2_required":                     false,
					"imds_http_endpoint":                   "enabled",
					"imds_http_put_hop_limit":              int64(2),
					"public_ip_associated":                 true,
					"indirectly_exposed":                   true,
					"indirect_exposure_waf_posture":        "no_waf",
					"indirect_exposure_origin_bypass_risk": true,
					"indirect_exposure_entry_point_uid":    "aws:111122223333:us-east-1:aws_elbv2_load_balancer:alb-1",
					"instance_profile_arn":                 "arn:aws:iam::111122223333:instance-profile/web",
				},
			},
			"[e:EXPOSED_VIA]": {
				{
					"host_uid":           host1UID,
					"entry_point_uid":    "aws:111122223333:us-east-1:aws_elbv2_load_balancer:alb-1",
					"entry_point_name":   "pub-alb",
					"exposure_mode":      "alb_target",
					"waf_posture":        "no_waf",
					"origin_bypass_risk": true,
					"source_fact_ids":    []any{"fact-exp-1"},
				},
			},
			"CAN_PERFORM_BROAD": {
				{
					"host_uid":        host1UID,
					"role_uid":        "aws:111122223333:global:aws_iam_role:web-role",
					"role_arn":        "arn:aws:iam::111122223333:role/web-role",
					"role_name":       "web-role",
					"wildcard_tier":   "full_admin",
					"actions":         []any{"*"},
					"conditioned":     false,
					"source_fact_ids": []any{"fact-iam-1"},
					"scope_uid":       "scope-star",
					"scope_kind":      "account",
					"service":         "*",
				},
			},
			"ALLOWS_EGRESS": {
				{
					"host_uid":       host1UID,
					"sg_uid":         "aws:111122223333:us-east-1:aws_ec2_security_group:sg-1",
					"sg_name":        "web-sg",
					"rule_uid":       "rule-egress-all",
					"ip_protocol":    "-1",
					"from_port":      int64(-1),
					"to_port":        int64(-1),
					"cidr":           "0.0.0.0/0",
					"source_fact_id": "fact-sg-1",
				},
			},
			"CAN_REACH_LATERALLY": {
				{
					"host_uid":           host1UID,
					"peer_uid":           "aws:111122223333:us-east-1:aws_rds_db_instance:db-1",
					"peer_resource_type": "aws_rds_db_instance",
					"source_fact_ids":    []any{"fact-lat-1"},
				},
			},
			"SSMHostApplication": {
				{
					"instance_id":    "i-1",
					"account_id":     "111122223333",
					"region":         "us-east-1",
					"name":           "openssl",
					"version":        "1.1.1k",
					"release":        "2.amzn2",
					"architecture":   "x86_64",
					"source_fact_id": "fact-ssm-app",
				},
				{
					"instance_id":    "i-1",
					"account_id":     "999999999999",
					"region":         "us-east-1",
					"name":           "foreign-pkg",
					"version":        "1.0",
					"source_fact_id": "fact-ssm-foreign",
				},
			},
			"SSMHostPlatform": {
				{
					"instance_id":      "i-1",
					"account_id":       "111122223333",
					"region":           "us-east-1",
					"platform_type":    "Linux",
					"platform_name":    "Amazon Linux",
					"platform_version": "2",
					"source_fact_id":   "fact-ssm-plat",
				},
			},
			"WorkloadInstance": {
				{
					"host_uid":    host1UID,
					"repo_id":     "repo-api",
					"repo_name":   "payments-api",
					"environment": "prod",
					"link_source": "workload_uses",
				},
			},
			"TerraformStateResource": {},
			"AFFECTED_BY": {
				{
					"repo_id":           "repo-api",
					"advisory_group_id": "ag-1",
					"cve_ids":           []any{"CVE-2024-9999"},
					"advisory_ids":      []any{"GHSA-xxxx"},
					"ecosystem":         "npm",
					"purl":              "pkg:npm/express@4.17.1",
				},
			},
			"DECLARES_RUNTIME": {
				{
					"repo_id":       "repo-api",
					"runtime":       "nodejs",
					"raw_spec":      "14.x",
					"spec_kind":     "major_minor",
					"version_major": int64(14),
					"version_minor": int64(0),
					"distribution":  "",
				},
			},
		},
	}

	writer := NewToxicCombinationWriter(&recordingToxicExecutor{}, reader, 10)
	signals, err := writer.ReadHostRiskSignals(context.Background(), []string{hostMissingUID, host1UID, host1UID})
	if err != nil {
		t.Fatalf("ReadHostRiskSignals() error = %v", err)
	}
	if len(signals) != 1 {
		t.Fatalf("len(signals) = %d, want 1 (missing host must not be fabricated): %+v", len(signals), signals)
	}
	got := signals[0]
	if got.UID != host1UID || got.IMDSv2Required == nil || *got.IMDSv2Required {
		t.Fatalf("unexpected host posture: %+v", got)
	}
	if len(got.ExposureEdges) != 1 || len(got.BroadIAMGrants) != 1 || len(got.UnrestrictedEgress) != 1 || got.LateralReachCount != 1 {
		t.Fatalf("expected exposure/iam/egress/lateral signals populated, got %+v", got)
	}
	if len(got.SSMApplications) != 1 || got.SSMApplications[0].Name != "openssl" {
		t.Fatalf("SSM account/region scoping failed, got apps=%+v", got.SSMApplications)
	}
	if got.SSMPlatform == nil || got.SSMPlatform.PlatformName != "Amazon Linux" {
		t.Fatalf("expected SSMPlatform, got %+v", got.SSMPlatform)
	}
	if len(got.AdvisoryGroups) != 1 || got.AdvisoryGroups[0].CVEIDs[0] != "CVE-2024-9999" {
		t.Fatalf("expected AdvisoryGroup linked via WorkloadInstance repo, got %+v", got.AdvisoryGroups)
	}
	if len(got.RuntimeDeclarations) != 1 || got.RuntimeDeclarations[0].Runtime != "nodejs" {
		t.Fatalf("expected RuntimeDeclaration linked via repo, got %+v", got.RuntimeDeclarations)
	}
	for i, q := range reader.calls {
		if strings.Contains(q, "LIMIT $lateral_row_limit") {
			if reader.callParams[i]["lateral_row_limit"] == nil {
				t.Fatalf("lateral query missing lateral_row_limit param: %s", q)
			}
		} else if strings.Contains(q, "LIMIT $row_limit") {
			if reader.callParams[i]["row_limit"] == nil {
				t.Fatalf("fan-out query missing row_limit param: %s", q)
			}
		} else if !strings.Contains(q, "UNWIND $host_uids AS host_uid") {
			t.Fatalf("unbounded read query detected in toxic reader: %s", q)
		}
	}
}
