// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_neo4j_answer_truth

package rulepack_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
)

func TestBundledAWSWave0BLiveNeo4j(t *testing.T) {
	exec := openLiveRulePackBoltExecutor(t)
	ctx := context.Background()
	scopeID := "scope-wave0b-live"
	nonce := "wave0b-" + scopeID

	bucketUID := cloudUID("123456789012", "us-east-1", "aws_s3_bucket", "arn:aws:s3:::orders")
	instUID := cloudUID("123456789012", "us-east-1", "aws_ec2_instance", "i-1")
	rdsARN := "arn:aws:rds:us-east-1:123456789012:db:orders"
	rdsUID := cloudUID("123456789012", "us-east-1", "aws_rds_db_instance", rdsARN)
	roleARN := "arn:aws:iam::123456789012:role/target"
	ciARN := "arn:aws:iam::123456789012:role/ci"
	roleUID := cloudUID("123456789012", "aws-global", "aws_iam_role", roleARN)
	ciUID := cloudUID("123456789012", "aws-global", "aws_iam_role", ciARN)
	sgUID := cloudUID("123456789012", "us-east-1", "aws_ec2_security_group", "sg-1")

	exec.seedCloudResources(ctx, t, []map[string]any{
		{"uid": bucketUID, "name": "orders", "scope_id": scopeID, "evidence_source": "reducer/aws-resource", "test_nonce": nonce},
		{"uid": instUID, "name": "i-1", "scope_id": scopeID, "evidence_source": "reducer/aws-resource", "test_nonce": nonce},
		{"uid": rdsUID, "name": "orders", "scope_id": scopeID, "evidence_source": "reducer/aws-resource", "test_nonce": nonce},
		{"uid": roleUID, "name": "target", "scope_id": scopeID, "evidence_source": "reducer/aws-resource", "test_nonce": nonce},
		{"uid": ciUID, "name": "ci", "scope_id": scopeID, "evidence_source": "reducer/aws-resource", "test_nonce": nonce},
		{"uid": sgUID, "name": "sg-1", "scope_id": scopeID, "evidence_source": "reducer/aws-resource", "test_nonce": nonce},
	})
	t.Cleanup(func() {
		_ = exec.Execute(context.Background(), sourcecypher.Statement{Cypher: `MATCH (n) WHERE n.test_nonce = $nonce DETACH DELETE n`, Parameters: map[string]any{"nonce": nonce}})
		_ = exec.Execute(context.Background(), sourcecypher.Statement{Cypher: `MATCH (n:CidrBlock) WHERE n.scope_id IN $scopes DETACH DELETE n`, Parameters: map[string]any{"scopes": []string{scopeID, "scope-wave0b-b"}}})
		_ = exec.Execute(context.Background(), sourcecypher.Statement{Cypher: `MATCH (n:PrefixList) WHERE n.scope_id IN $scopes DETACH DELETE n`, Parameters: map[string]any{"scopes": []string{scopeID, "scope-wave0b-b"}}})
		_ = exec.Execute(context.Background(), sourcecypher.Statement{Cypher: `MATCH (n:SecurityGroupRule) WHERE n.scope_id IN $scopes DETACH DELETE n`, Parameters: map[string]any{"scopes": []string{scopeID, "scope-wave0b-b"}}})
		_ = exec.Execute(context.Background(), sourcecypher.Statement{Cypher: `MATCH (n:CidrBlock) WHERE n.uid IN $uids DETACH DELETE n`, Parameters: map[string]any{"uids": []string{"foreign-cidr", "strict-cidr"}}})
	})

	run := func(domain reducercontract.Domain, envs []facts.Envelope, entity string) {
		t.Helper()
		cp := loadBundledPack(t, domain)
		h := newLiveHandler(cp, exec, envs)
		published := 0
		h.PhasePublisher = wave0bPhasePublisher{n: &published}
		if _, err := h.Handle(ctx, reducercontract.Intent{
			IntentID: "live-" + string(domain), ScopeID: scopeID, GenerationID: "gen-2",
			Domain: domain, EntityKeys: []string{entity}, AttemptCount: 1,
		}); err != nil {
			t.Fatalf("%s Handle: %v", domain, err)
		}
	}

	run(reducercontract.DomainIAMCanAssumeMaterialization, []facts.Envelope{
		envFactScoped(scopeID, "gen-2", "r-target", "aws_resource", map[string]any{"account_id": "123456789012", "region": "aws-global", "resource_type": "aws_iam_role", "resource_id": roleARN, "arn": roleARN}),
		envFactScoped(scopeID, "gen-2", "r-ci", "aws_resource", map[string]any{"account_id": "123456789012", "region": "aws-global", "resource_type": "aws_iam_role", "resource_id": ciARN, "arn": ciARN}),
		envFactScoped(scopeID, "gen-2", "p-1", "aws_iam_permission", map[string]any{"principal_arn": roleARN, "policy_source": "trust", "effect": "Allow", "assume_principals": []any{ciARN}}),
	}, "aws_resource_materialization:"+scopeID)

	run(reducercontract.DomainEC2InstanceIdentityMaterialization, []facts.Envelope{
		envFactScoped(scopeID, "gen-2", "i-1", "aws_resource", map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_ec2_instance", "resource_id": "i-1", "attributes": map[string]any{"ami_id": "ami-1"}}),
	}, "ec2_instance_node_materialization:"+scopeID)

	run(reducercontract.DomainRDSPostureMaterialization, []facts.Envelope{
		envFactScoped(scopeID, "gen-2", "r-rds", "aws_resource", map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_rds_db_instance", "resource_id": rdsARN, "arn": rdsARN}),
		envFactScoped(scopeID, "gen-2", "p-rds", "rds_instance_posture", map[string]any{
			"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_rds_db_instance", "resource_id": rdsARN, "arn": rdsARN,
			"publicly_accessible": true, "storage_encrypted": true, "iam_database_authentication_enabled": true, "multi_az": true, "deletion_protection": true,
			"backup_retention_period": 7, "performance_insights_enabled": true, "performance_insights_retention_days": 7,
			"security_parameters": map[string]any{"tls_version": "TLSv1.2,TLSv1.3"},
		}),
	}, "aws_resource_materialization:"+scopeID)

	run(reducercontract.DomainS3InternetExposureMaterialization, []facts.Envelope{
		envFactScoped(scopeID, "gen-2", "b-1", "aws_resource", map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_s3_bucket", "resource_id": "arn:aws:s3:::orders", "arn": "arn:aws:s3:::orders", "name": "orders"}),
		envFactScoped(scopeID, "gen-2", "p-s3", "s3_bucket_posture", map[string]any{"bucket_name": "orders", "policy_grants_public": true, "restrict_public_buckets": false, "block_public_access_all": false}),
	}, "aws_resource_materialization:"+scopeID)

	run(reducercontract.DomainSecurityGroupCidrMaterialization, []facts.Envelope{
		envFactScoped(scopeID, "gen-2", "sg-cidr", "aws_security_group_rule", map[string]any{"account_id": "123456789012", "region": "us-east-1", "group_id": "sg-1", "direction": "ingress", "ip_protocol": "tcp", "source_kind": "cidr_ipv4", "source_value": "10.0.0.0/8"}),
		envFactScoped(scopeID, "gen-2", "sg-pl", "aws_security_group_rule", map[string]any{"account_id": "123456789012", "region": "us-east-1", "group_id": "sg-1", "direction": "ingress", "ip_protocol": "tcp", "source_kind": "prefix_list", "source_value": "pl-1234"}),
	}, "security_group_cidr_materialization:"+scopeID)

	run(reducercontract.DomainSecurityGroupRuleMaterialization, []facts.Envelope{
		envFactScoped(scopeID, "gen-2", "sg-res", "aws_resource", map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_ec2_security_group", "resource_id": "sg-1"}),
		envFactScoped(scopeID, "gen-2", "sg-rule", "aws_security_group_rule", map[string]any{
			"account_id": "123456789012", "region": "us-east-1", "group_id": "sg-1", "direction": "ingress", "ip_protocol": "tcp",
			"from_port": 443, "to_port": 443, "source_kind": "cidr_ipv4", "source_value": "10.0.0.0/8",
		}),
	}, "security_group_rule_materialization:"+scopeID)

	assertCount := func(cypher string, params map[string]any, want int64) {
		t.Helper()
		rows, err := exec.Query(ctx, cypher, params)
		if err != nil {
			t.Fatalf("query %s: %v", cypher, err)
		}
		if len(rows) != 1 || rows[0]["c"].(int64) != want {
			t.Fatalf("query %s = %v, want count %d", cypher, rows, want)
		}
	}
	assertCount(`MATCH (:CloudResource {uid: $from})-[e:CAN_ASSUME]->(:CloudResource {uid: $to}) RETURN count(e) AS c`, map[string]any{"from": ciUID, "to": roleUID}, 1)
	assertCount(`MATCH (n:CloudResource {uid: $uid}) WHERE n.ami_id = 'ami-1' RETURN count(n) AS c`, map[string]any{"uid": instUID}, 1)
	assertCount(`MATCH (n:CloudResource {uid: $uid}) WHERE n.rds_publicly_accessible = true RETURN count(n) AS c`, map[string]any{"uid": rdsUID}, 1)
	assertCount(`MATCH (n:CloudResource {uid: $uid}) WHERE n.s3_internet_exposure_state = 'exposed' RETURN count(n) AS c`, map[string]any{"uid": bucketUID}, 1)
	assertCount(`MATCH (n:CidrBlock) WHERE n.scope_id = $scope RETURN count(n) AS c`, map[string]any{"scope": scopeID}, 1)
	assertCount(`MATCH (n:PrefixList) WHERE n.scope_id = $scope RETURN count(n) AS c`, map[string]any{"scope": scopeID}, 1)
	assertCount(`MATCH (n:SecurityGroupRule) WHERE n.scope_id = $scope RETURN count(n) AS c`, map[string]any{"scope": scopeID}, 1)
	assertCount(`MATCH (n:SecurityGroupRule) WHERE n.scope_id = $scope AND n.name = 'ingress/tcp/443-443' RETURN count(n) AS c`, map[string]any{"scope": scopeID}, 1)

	// Shared CIDR, prefix-list, and rule nodes survive a second scope's run.
	cidrUID := facts.StableID("CidrBlock", map[string]any{"address_family": "ipv4", "cidr": "10.0.0.0/8"})
	prefixUID := facts.StableID("PrefixList", map[string]any{"account_id": "123456789012", "prefix_list_id": "pl-1234", "region": "us-east-1"})
	ruleUID := facts.StableID("SecurityGroupRule", map[string]any{
		"direction": "ingress", "from_port": "443", "ip_protocol": "tcp", "sg_uid": sgUID,
		"source_kind": "cidr_ipv4", "source_value": "10.0.0.0/8", "to_port": "443",
	})
	runB := func() {
		cp := loadBundledPack(t, reducercontract.DomainSecurityGroupCidrMaterialization)
		h := newLiveHandler(cp, exec, []facts.Envelope{
			envFactScoped("scope-wave0b-b", "gen-2", "sg-b", "aws_security_group_rule", map[string]any{"account_id": "123456789012", "region": "us-east-1", "source_kind": "cidr_ipv4", "source_value": "192.168.0.0/16"}),
			envFactScoped("scope-wave0b-b", "gen-2", "sg-b-pl", "aws_security_group_rule", map[string]any{"account_id": "123456789012", "region": "us-east-1", "source_kind": "prefix_list", "source_value": "pl-9999"}),
		})
		published := 0
		h.PhasePublisher = wave0bPhasePublisher{n: &published}
		if _, err := h.Handle(ctx, reducercontract.Intent{
			IntentID: "live-cidr-b", ScopeID: "scope-wave0b-b", GenerationID: "gen-2",
			Domain: cp.Domain, EntityKeys: []string{"security_group_cidr_materialization:scope-wave0b-b"}, AttemptCount: 1,
		}); err != nil {
			t.Fatalf("scope B cidr Handle: %v", err)
		}
		rulePack := loadBundledPack(t, reducercontract.DomainSecurityGroupRuleMaterialization)
		ruleHandler := newLiveHandler(rulePack, exec, []facts.Envelope{
			envFactScoped("scope-wave0b-b", "gen-2", "sg-res-b", "aws_resource", map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": "aws_ec2_security_group", "resource_id": "sg-1"}),
			envFactScoped("scope-wave0b-b", "gen-2", "sg-rule-b", "aws_security_group_rule", map[string]any{
				"account_id": "123456789012", "region": "us-east-1", "group_id": "sg-1", "direction": "egress", "ip_protocol": "tcp",
				"from_port": 80, "to_port": 80, "source_kind": "cidr_ipv4", "source_value": "192.168.0.0/16",
			}),
		})
		rulePublished := 0
		ruleHandler.PhasePublisher = wave0bPhasePublisher{n: &rulePublished}
		if _, err := ruleHandler.Handle(ctx, reducercontract.Intent{
			IntentID: "live-rule-b", ScopeID: "scope-wave0b-b", GenerationID: "gen-2",
			Domain: rulePack.Domain, EntityKeys: []string{"security_group_rule_materialization:scope-wave0b-b"}, AttemptCount: 1,
		}); err != nil {
			t.Fatalf("scope B rule Handle: %v", err)
		}
	}
	runB()
	assertCount(`MATCH (n:CidrBlock {uid: $uid}) RETURN count(n) AS c`, map[string]any{"uid": cidrUID}, 1)
	assertCount(`MATCH (n:PrefixList {uid: $uid}) RETURN count(n) AS c`, map[string]any{"uid": prefixUID}, 1)
	assertCount(`MATCH (n:SecurityGroupRule {uid: $uid}) RETURN count(n) AS c`, map[string]any{"uid": ruleUID}, 1)

	// Strict default: without AdoptLegacyUnpackedOwner the same writers leave
	// same-evidence_source legacy (rule_pack IS NULL) rows untouched. Runs on
	// fresh rows before the opt-in leg below, which then cleans them up.
	if err := exec.Execute(ctx, sourcecypher.Statement{Cypher: `
MERGE (n:CloudResource {uid: $uid})
SET n.s3_internet_exposure_scope_id = $scope,
    n.s3_internet_exposure_evidence_source = 'reducer/s3-internet-exposure',
    n.s3_internet_exposure_state = 'strict-legacy'
`, Parameters: map[string]any{"uid": rdsUID, "scope": scopeID}}); err != nil {
		t.Fatalf("seed strict legacy posture: %v", err)
	}
	if err := generic.NewGenericNodePropertyWriter(exec, 500).RetractNodeProperties(ctx, generic.NodePropertyRetractSpec{
		Label: "CloudResource", IdentityKey: "uid",
		Properties:       []string{"s3_internet_exposure_state", "s3_internet_exposed", "s3_internet_exposure_reason"},
		ProvenancePrefix: "s3_internet_exposure_", ScopeIDs: []string{scopeID},
		EvidenceSource: "reducer/s3-internet-exposure", RulePack: "s3_internet_exposure",
	}); err != nil {
		t.Fatalf("strict property retract: %v", err)
	}
	assertCount(`MATCH (n:CloudResource {uid: $uid}) WHERE n.s3_internet_exposure_state = 'strict-legacy' RETURN count(n) AS c`, map[string]any{"uid": rdsUID}, 1)

	if err := exec.Execute(ctx, sourcecypher.Statement{Cypher: `
MATCH (a:CloudResource {uid: $from}), (b:CloudResource {uid: $to})
MERGE (a)-[e:CAN_ASSUME]->(b)
SET e.scope_id = $scope, e.evidence_source = 'reducer/iam-can-assume'
REMOVE e.rule_pack
`, Parameters: map[string]any{"from": instUID, "to": bucketUID, "scope": scopeID}}); err != nil {
		t.Fatalf("seed strict legacy CAN_ASSUME: %v", err)
	}
	if err := generic.NewGenericEdgeWriter(exec, 500).RetractEdges(ctx, generic.EdgeRetractSpec{
		SourceLabel: "CloudResource", TargetLabel: "CloudResource", EdgeTypes: []string{"CAN_ASSUME"},
		ScopeIDs: []string{scopeID}, EvidenceSource: "reducer/iam-can-assume", RulePack: "iam_can_assume",
	}); err != nil {
		t.Fatalf("strict edge retract: %v", err)
	}
	assertCount(`MATCH (:CloudResource {uid: $from})-[e:CAN_ASSUME]->(:CloudResource {uid: $to}) WHERE e.evidence_source = 'reducer/iam-can-assume' AND e.rule_pack IS NULL RETURN count(e) AS c`, map[string]any{"from": instUID, "to": bucketUID}, 1)

	if err := exec.Execute(ctx, sourcecypher.Statement{Cypher: `
MERGE (n:CidrBlock {uid: $uid})
SET n.scope_id = $scope, n.evidence_source = 'reducer/security-group-endpoints', n.cidr = '192.0.2.0/24'
REMOVE n.rule_pack
`, Parameters: map[string]any{"uid": "strict-cidr", "scope": scopeID}}); err != nil {
		t.Fatalf("seed strict legacy CidrBlock: %v", err)
	}
	if err := generic.NewGenericNodeWriter(exec, 500).WriteNodes(ctx, generic.NodeWriteSpec{
		Label: "CidrBlock", IdentityKeys: []string{"uid"}, Properties: []string{"cidr", "address_family", "is_internet"},
		PreserveForeignOwner: true,
	}, []map[string]any{
		{"uid": "strict-cidr", "cidr": "192.0.2.0/25", "address_family": "ipv4", "is_internet": false},
	}, generic.Provenance{
		ScopeID: scopeID, GenerationID: "gen-2", EvidenceSource: "reducer/security-group-endpoints",
		TruthLevel: generic.TruthLevelDerived, RulePack: "security_group_cidr", RulePackVersion: "1.0.0",
	}); err != nil {
		t.Fatalf("strict write over legacy CidrBlock: %v", err)
	}
	assertCount(`MATCH (n:CidrBlock {uid: $uid}) WHERE n.rule_pack IS NULL AND n.cidr = '192.0.2.0/24' RETURN count(n) AS c`, map[string]any{"uid": "strict-cidr"}, 1)

	// Legacy rule_pack IS NULL adoption/retraction, foreign evidence_source protected.
	if err := exec.Execute(ctx, sourcecypher.Statement{Cypher: `
MERGE (n:CloudResource {uid: $uid})
SET n.scope_id = $scope, n.s3_internet_exposure_scope_id = $scope,
    n.s3_internet_exposure_evidence_source = 'reducer/s3-internet-exposure',
    n.s3_internet_exposure_state = 'legacy', n.test_nonce = $nonce
`, Parameters: map[string]any{"uid": bucketUID, "scope": scopeID, "nonce": nonce}}); err != nil {
		t.Fatalf("seed legacy posture: %v", err)
	}
	if err := exec.Execute(ctx, sourcecypher.Statement{Cypher: `
MERGE (n:CloudResource {uid: $uid})
SET n.scope_id = $scope, n.s3_internet_exposure_scope_id = $scope,
    n.s3_internet_exposure_evidence_source = 'reducer/foreign-writer',
    n.s3_internet_exposure_state = 'foreign', n.test_nonce = $nonce
`, Parameters: map[string]any{"uid": instUID, "scope": scopeID, "nonce": nonce}}); err != nil {
		t.Fatalf("seed foreign posture: %v", err)
	}
	writer := generic.NewGenericNodePropertyWriter(exec, 500)
	if err := writer.RetractNodeProperties(ctx, generic.NodePropertyRetractSpec{
		Label: "CloudResource", IdentityKey: "uid",
		Properties:       []string{"s3_internet_exposure_state", "s3_internet_exposed", "s3_internet_exposure_reason"},
		ProvenancePrefix: "s3_internet_exposure_", ScopeIDs: []string{scopeID},
		EvidenceSource: "reducer/s3-internet-exposure", RulePack: "s3_internet_exposure",
		AdoptLegacyUnpackedOwner: true,
	}); err != nil {
		t.Fatalf("legacy property retract: %v", err)
	}
	assertCount(`MATCH (n:CloudResource {uid: $uid}) WHERE n.s3_internet_exposure_state IS NULL RETURN count(n) AS c`, map[string]any{"uid": bucketUID}, 1)
	assertCount(`MATCH (n:CloudResource {uid: $uid}) WHERE n.s3_internet_exposure_state = 'foreign' RETURN count(n) AS c`, map[string]any{"uid": instUID}, 1)

	if err := exec.Execute(ctx, sourcecypher.Statement{Cypher: `
MATCH (a:CloudResource {uid: $from}), (b:CloudResource {uid: $to})
MERGE (a)-[e:CAN_ASSUME]->(b)
SET e.scope_id = $scope, e.evidence_source = 'reducer/iam-can-assume'
REMOVE e.rule_pack
`, Parameters: map[string]any{"from": ciUID, "to": roleUID, "scope": scopeID}}); err != nil {
		t.Fatalf("seed legacy CAN_ASSUME: %v", err)
	}
	if err := exec.Execute(ctx, sourcecypher.Statement{Cypher: `
MATCH (a:CloudResource {uid: $from}), (b:CloudResource {uid: $to})
MERGE (a)-[e:CAN_ASSUME {evidence_source: 'reducer/foreign-writer'}]->(b)
SET e.scope_id = $scope
REMOVE e.rule_pack
`, Parameters: map[string]any{"from": roleUID, "to": ciUID, "scope": scopeID}}); err != nil {
		t.Fatalf("seed foreign CAN_ASSUME: %v", err)
	}
	edgeWriter := generic.NewGenericEdgeWriter(exec, 500)
	if err := edgeWriter.RetractEdges(ctx, generic.EdgeRetractSpec{
		SourceLabel: "CloudResource", TargetLabel: "CloudResource", EdgeTypes: []string{"CAN_ASSUME"},
		ScopeIDs: []string{scopeID}, EvidenceSource: "reducer/iam-can-assume", RulePack: "iam_can_assume",
		AdoptLegacyUnpackedOwner: true,
	}); err != nil {
		t.Fatalf("legacy edge retract: %v", err)
	}
	assertCount(`MATCH (:CloudResource {uid: $from})-[e:CAN_ASSUME]->(:CloudResource {uid: $to}) WHERE e.evidence_source = 'reducer/iam-can-assume' RETURN count(e) AS c`, map[string]any{"from": ciUID, "to": roleUID}, 0)
	assertCount(`MATCH (:CloudResource {uid: $from})-[e:CAN_ASSUME]->(:CloudResource {uid: $to}) WHERE e.evidence_source = 'reducer/foreign-writer' RETURN count(e) AS c`, map[string]any{"from": roleUID, "to": ciUID}, 1)
	assertCount(`MATCH (:CloudResource {uid: $from})-[e:CAN_ASSUME]->(:CloudResource {uid: $to}) RETURN count(e) AS c`, map[string]any{"from": instUID, "to": bucketUID}, 0)

	if err := exec.Execute(ctx, sourcecypher.Statement{Cypher: `
MERGE (n:CidrBlock {uid: $uid})
SET n.scope_id = $scope, n.evidence_source = 'reducer/security-group-endpoints', n.cidr = '10.0.0.0/8'
REMOVE n.rule_pack
`, Parameters: map[string]any{"uid": cidrUID, "scope": scopeID}}); err != nil {
		t.Fatalf("seed legacy CidrBlock: %v", err)
	}
	if err := exec.Execute(ctx, sourcecypher.Statement{Cypher: `
MERGE (n:CidrBlock {uid: $uid})
SET n.scope_id = $scope, n.evidence_source = 'reducer/foreign-writer', n.cidr = '203.0.113.0/24'
REMOVE n.rule_pack
`, Parameters: map[string]any{"uid": "foreign-cidr", "scope": scopeID}}); err != nil {
		t.Fatalf("seed foreign CidrBlock: %v", err)
	}
	nodeWriter := generic.NewGenericNodeWriter(exec, 500)
	if err := nodeWriter.WriteNodes(ctx, generic.NodeWriteSpec{
		Label: "CidrBlock", IdentityKeys: []string{"uid"}, Properties: []string{"cidr", "address_family", "is_internet"},
		PreserveForeignOwner: true, AdoptLegacyUnpackedOwner: true,
	}, []map[string]any{
		{"uid": cidrUID, "cidr": "10.0.0.0/8", "address_family": "ipv4", "is_internet": false},
		{"uid": "foreign-cidr", "cidr": "198.51.100.0/24", "address_family": "ipv4", "is_internet": false},
	}, generic.Provenance{
		ScopeID: scopeID, GenerationID: "gen-2", EvidenceSource: "reducer/security-group-endpoints",
		TruthLevel: generic.TruthLevelDerived, RulePack: "security_group_cidr", RulePackVersion: "1.0.0",
	}); err != nil {
		t.Fatalf("adopt legacy CidrBlock: %v", err)
	}
	assertCount(`MATCH (n:CidrBlock {uid: $uid}) WHERE n.rule_pack = 'security_group_cidr' RETURN count(n) AS c`, map[string]any{"uid": cidrUID}, 1)
	assertCount(`MATCH (n:CidrBlock {uid: $uid}) WHERE n.evidence_source = 'reducer/foreign-writer' AND n.rule_pack IS NULL AND n.cidr = '203.0.113.0/24' RETURN count(n) AS c`, map[string]any{"uid": "foreign-cidr"}, 1)
}

// TestGenericNodeWriterLiveNeo4jEmptyRulePackOwnsItsRewrite runs the ownership
// guard with a NULL rule_pack on both sides, where a guard that is not NULL-safe
// evaluates to NULL and silently drops the update and the count.
func TestGenericNodeWriterLiveNeo4jEmptyRulePackOwnsItsRewrite(t *testing.T) {
	exec := openLiveRulePackBoltExecutor(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	uid := fmt.Sprintf("unpacked-cidr-%d", time.Now().UnixNano())
	packedUID := uid + "-packed"
	t.Cleanup(func() {
		_ = exec.Execute(context.Background(), sourcecypher.Statement{
			Cypher: `MATCH (n:CidrBlock) WHERE n.uid IN $uids DETACH DELETE n`, Parameters: map[string]any{"uids": []string{uid, packedUID}},
		})
	})
	write := func(uid, cidr, rulePack string) int64 {
		t.Helper()
		n, err := generic.NewGenericNodeWriter(exec, 500).WriteNodesCounted(ctx, generic.NodeWriteSpec{
			Label: "CidrBlock", IdentityKeys: []string{"uid"}, Properties: []string{"cidr"}, PreserveForeignOwner: true,
		}, []map[string]any{{"uid": uid, "cidr": cidr}}, generic.Provenance{
			ScopeID: "scope-unpacked", GenerationID: "gen-1", EvidenceSource: "reducer/unpacked-writer",
			TruthLevel: generic.TruthLevelDerived, RulePack: rulePack,
		})
		if err != nil {
			t.Fatalf("WriteNodesCounted(%s, %s): %v", uid, cidr, err)
		}
		return n
	}
	assertCIDR := func(uid, want string) {
		t.Helper()
		rows, err := exec.Query(ctx, `MATCH (n:CidrBlock {uid: $uid}) RETURN n.cidr AS cidr`, map[string]any{"uid": uid})
		if err != nil || len(rows) != 1 || rows[0]["cidr"] != want {
			t.Fatalf("CidrBlock %s = %v (err=%v), want cidr %s", uid, rows, err, want)
		}
	}

	for _, cidr := range []string{"192.0.2.0/24", "198.51.100.0/24"} {
		if n := write(uid, cidr, ""); n != 1 {
			t.Fatalf("unpacked write of %s counted %d rows, want 1", cidr, n)
		}
		assertCIDR(uid, cidr)
	}

	// The fallback must not widen ownership: a packed node stays foreign to an
	// unpacked writer with the same evidence_source.
	if n := write(packedUID, "192.0.2.0/24", "some_pack"); n != 1 {
		t.Fatalf("packed create counted %d rows, want 1", n)
	}
	if n := write(packedUID, "198.51.100.0/24", ""); n != 0 {
		t.Fatalf("unpacked write over a packed node counted %d rows, want 0", n)
	}
	assertCIDR(packedUID, "192.0.2.0/24")
}
