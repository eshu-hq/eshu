// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package group

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
)

type recordingVPCLateralReachabilityWriter struct {
	writeCalls      int
	writtenRows     []map[string]any
	writeScopeID    string
	writeGenID      string
	writeEvidence   string
	retractCalls    int
	retractScopes   []string
	retractEvidence string
	writeErr        error
	retractErr      error
}

func (w *recordingVPCLateralReachabilityWriter) WriteVPCLateralReachabilityEdges(
	_ context.Context, rows []map[string]any, scopeID, generationID, evidenceSource string,
) error {
	w.writeCalls++
	w.writtenRows = append(w.writtenRows, rows...)
	w.writeScopeID = scopeID
	w.writeGenID = generationID
	w.writeEvidence = evidenceSource
	return w.writeErr
}

func (w *recordingVPCLateralReachabilityWriter) RetractVPCLateralReachabilityEdges(
	_ context.Context, scopeIDs []string, _, evidenceSource string,
) error {
	w.retractCalls++
	w.retractScopes = append(w.retractScopes, scopeIDs...)
	w.retractEvidence = evidenceSource
	return w.retractErr
}

func lateralResourceEnv(factID, acct, region, resType, resID, arn string, attrs map[string]any, state string) facts.Envelope {
	return facts.Envelope{
		FactID:        factID,
		FactKind:      cloud.AWSResourceFactKind,
		SchemaVersion: cloud.AWSResourceSchemaVersion,
		Payload: map[string]any{
			"account_id":    acct,
			"region":        region,
			"resource_type": resType,
			"resource_id":   resID,
			"arn":           arn,
			"name":          resID,
			"state":         state,
			"attributes":    attrs,
		},
	}
}

func lateralRelationshipEnv(factID, acct, region, relType, srcID, dstID, dstType string, attrs map[string]any) facts.Envelope {
	return facts.Envelope{
		FactID:        factID,
		FactKind:      cloud.AWSRelationshipFactKind,
		SchemaVersion: cloud.AWSResourceSchemaVersion,
		Payload: map[string]any{
			"account_id":         acct,
			"region":             region,
			"relationship_type":  relType,
			"source_resource_id": srcID,
			"target_resource_id": dstID,
			"target_type":        dstType,
			"attributes":         attrs,
		},
	}
}

func lateralEC2PostureEnv(factID, acct, region, instanceID string) facts.Envelope {
	return facts.Envelope{
		FactID:        factID,
		FactKind:      cloud.EC2InstancePostureFactKind,
		SchemaVersion: cloud.EC2InstancePostureSchemaVersionV1,
		Payload: map[string]any{
			"account_id":    acct,
			"region":        region,
			"resource_type": "aws_ec2_instance",
			"instance_id":   instanceID,
			"arn":           "arn:aws:ec2:" + region + ":" + acct + ":instance/" + instanceID,
			"state":         "running",
		},
	}
}

func lateralRuleEnv(factID, groupID, dir, proto string, fromPort, toPort int32, sourceKind, sourceVal string) facts.Envelope {
	payload := sgReachabilityRulePayload(groupID, dir, proto, fromPort, toPort, sourceKind, sourceVal)
	env := sgReachabilityRuleEnvelope(payload)
	env.FactID = factID
	return env
}

func findLateralEdge(rows []map[string]any, srcUID, dstUID string) (map[string]any, bool) {
	for _, r := range rows {
		if r["source_uid"] == srcUID && r["target_uid"] == dstUID {
			return r, true
		}
	}
	return nil, false
}

func TestVPCLateralReachabilitySameVPCSGToSGRDS(t *testing.T) {
	t.Parallel()

	const acct, region = "111122223333", "us-east-1"
	envelopes := []facts.Envelope{
		lateralResourceEnv("f-vpc1", acct, region, "aws_ec2_vpc", "vpc-1", "", map[string]any{"cidr_block": "10.0.0.0/16"}, "available"),
		lateralResourceEnv("f-sg-app", acct, region, "aws_ec2_security_group", "sg-app", "", map[string]any{"vpc_id": "vpc-1"}, "active"),
		lateralResourceEnv("f-sg-db", acct, region, "aws_ec2_security_group", "sg-db", "", map[string]any{"vpc_id": "vpc-1"}, "active"),
		lateralEC2PostureEnv("f-ec2", acct, region, "i-app1"),
		lateralResourceEnv("f-eni", acct, region, "aws_ec2_network_interface", "eni-app1", "", map[string]any{"vpc_id": "vpc-1"}, "in-use"),
		lateralRelationshipEnv("f-rel-eni-ec2", acct, region, "ec2_network_interface_attached_to_resource", "eni-app1", "i-app1", "aws_ec2_instance", nil),
		lateralRelationshipEnv("f-rel-eni-sg", acct, region, "ec2_network_interface_uses_security_group", "eni-app1", "sg-app", "aws_ec2_security_group", nil),
		lateralResourceEnv("f-rds", acct, region, "aws_rds_db_instance", "arn:aws:rds:us-east-1:111122223333:db:prod-db", "arn:aws:rds:us-east-1:111122223333:db:prod-db", map[string]any{
			"vpc_id":                 "vpc-1",
			"vpc_security_group_ids": []any{"sg-db"},
		}, "available"),
		lateralRuleEnv("f-rule-eg", "sg-app", "egress", "tcp", 5432, 5432, "referenced_security_group", "sg-db"),
		lateralRuleEnv("f-rule-in", "sg-db", "ingress", "tcp", 5432, 5432, "referenced_security_group", "sg-app"),
	}

	phase1Writer := &recordingSecurityGroupReachabilityWriter{}
	lateralWriter := &recordingVPCLateralReachabilityWriter{}
	handler := SecurityGroupReachabilityMaterializationHandler{
		FactLoader:      &stubFactLoader{envelopes: envelopes},
		Writer:          phase1Writer,
		LateralWriter:   lateralWriter,
		ReadinessLookup: allKeyspacesReady(),
	}

	result, err := handler.Handle(context.Background(), securityGroupReachabilityIntent())
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if result.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("Status = %q, want succeeded", result.Status)
	}
	if lateralWriter.writeCalls != 1 || lateralWriter.writeEvidence != vpcLateralReachabilityEvidenceSource {
		t.Fatalf("lateral writeCalls=%d evidence=%q", lateralWriter.writeCalls, lateralWriter.writeEvidence)
	}

	ec2UID := cloudResourceUID(acct, region, "aws_ec2_instance", "i-app1")
	rdsUID := cloudResourceUID(acct, region, "aws_rds_db_instance", "arn:aws:rds:us-east-1:111122223333:db:prod-db")
	edge, ok := findLateralEdge(lateralWriter.writtenRows, ec2UID, rdsUID)
	if !ok {
		t.Fatalf("expected CAN_REACH_LATERALLY edge %s -> %s, got %#v", ec2UID, rdsUID, lateralWriter.writtenRows)
	}
	if edge["reachability_scope"] != "same_vpc" || edge["resolution_mode"] != "sg_vpc_topology" || edge["confidence_tier"] != "rule_evaluated" || edge["target_auth_posture"] != "unknown" {
		t.Fatalf("unexpected edge properties: %#v", edge)
	}
	if !reflect.DeepEqual(edge["protocols"], []string{"tcp"}) || !reflect.DeepEqual(edge["port_ranges"], []string{"5432"}) {
		t.Fatalf("unexpected protocols/ports: %#v", edge)
	}
	// Phase 1 Option D stays completely intact alongside Phase 2.
	if phase1Writer.sgEdgeCalls == 0 || phase1Writer.toEdgeCalls == 0 {
		t.Fatalf("Phase 1 Option D writes must stay intact")
	}
	if len(lateralWriter.writtenRows) == 0 {
		t.Fatal("lateral edge count must be non-zero so CanonicalWrites includes Phase 2")
	}
	wantWrites := len(phase1Writer.sgEdgeRows) + len(phase1Writer.toEdgeRows) + len(lateralWriter.writtenRows)
	if result.CanonicalWrites != wantWrites {
		t.Fatalf("CanonicalWrites = %d, want %d (sg=%d endpoint=%d lateral=%d)",
			result.CanonicalWrites, wantWrites,
			len(phase1Writer.sgEdgeRows), len(phase1Writer.toEdgeRows), len(lateralWriter.writtenRows))
	}
}

func TestVPCLateralReachabilityPeeredVPCOpenSearchAuthPosture(t *testing.T) {
	t.Parallel()

	const acct, region = "111122223333", "us-east-1"
	envelopes := []facts.Envelope{
		lateralResourceEnv("f-vpc1", acct, region, "aws_ec2_vpc", "vpc-1", "", map[string]any{"cidr_block": "10.1.0.0/16"}, "available"),
		lateralResourceEnv("f-vpc2", acct, region, "aws_ec2_vpc", "vpc-2", "", map[string]any{"cidr_block": "10.2.0.0/16"}, "available"),
		lateralResourceEnv("f-pcx", acct, region, "aws_vpc_peering_connection", "pcx-12", "", map[string]any{
			"requester": map[string]any{"vpc_id": "vpc-1"},
			"accepter":  map[string]any{"vpc_id": "vpc-2"},
		}, "active"),
		lateralRelationshipEnv("f-rel-pcx1", acct, region, "vpc_peering_connects_vpc", "pcx-12", "vpc-1", "aws_ec2_vpc", nil),
		lateralRelationshipEnv("f-rel-pcx2", acct, region, "vpc_peering_connects_vpc", "pcx-12", "vpc-2", "aws_ec2_vpc", nil),
		lateralResourceEnv("f-sg1", acct, region, "aws_ec2_security_group", "sg-1", "", map[string]any{"vpc_id": "vpc-1"}, "active"),
		lateralResourceEnv("f-sg2", acct, region, "aws_ec2_security_group", "sg-2", "", map[string]any{"vpc_id": "vpc-2"}, "active"),
		lateralResourceEnv("f-sg3", acct, region, "aws_ec2_security_group", "sg-3", "", map[string]any{"vpc_id": "vpc-2"}, "active"),
		lateralEC2PostureEnv("f-ec2", acct, region, "i-1"),
		lateralResourceEnv("f-eni", acct, region, "aws_ec2_network_interface", "eni-1", "", map[string]any{"vpc_id": "vpc-1"}, "in-use"),
		lateralRelationshipEnv("f-eni-ec2", acct, region, "ec2_network_interface_attached_to_resource", "eni-1", "i-1", "aws_ec2_instance", nil),
		lateralRelationshipEnv("f-eni-sg", acct, region, "ec2_network_interface_uses_security_group", "eni-1", "sg-1", "aws_ec2_security_group", nil),
		lateralResourceEnv("f-os-open", acct, region, "aws_opensearch_domain", "arn:aws:es:us-east-1:111122223333:domain/open", "arn:aws:es:us-east-1:111122223333:domain/open", map[string]any{
			"vpc_id":                    "vpc-2",
			"security_group_ids":        []any{"sg-2"},
			"advanced_security_enabled": false,
		}, "active"),
		lateralResourceEnv("f-os-fgac", acct, region, "aws_opensearch_domain", "arn:aws:es:us-east-1:111122223333:domain/locked", "arn:aws:es:us-east-1:111122223333:domain/locked", map[string]any{
			"vpc_id":                    "vpc-2",
			"security_group_ids":        []any{"sg-3"},
			"advanced_security_enabled": true,
		}, "active"),
		lateralRuleEnv("f-r1", "sg-1", "egress", "tcp", 443, 443, "cidr_ipv4", "10.2.0.0/16"),
		lateralRuleEnv("f-r2", "sg-2", "ingress", "tcp", 443, 443, "cidr_ipv4", "10.1.0.0/16"),
		lateralRuleEnv("f-r3", "sg-3", "ingress", "tcp", 443, 443, "cidr_ipv4", "10.1.0.0/16"),
	}

	lateralWriter := &recordingVPCLateralReachabilityWriter{}
	handler := SecurityGroupReachabilityMaterializationHandler{
		FactLoader:      &stubFactLoader{envelopes: envelopes},
		Writer:          &recordingSecurityGroupReachabilityWriter{},
		LateralWriter:   lateralWriter,
		ReadinessLookup: allKeyspacesReady(),
	}
	if _, err := handler.Handle(context.Background(), securityGroupReachabilityIntent()); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}

	ec2UID := cloudResourceUID(acct, region, "aws_ec2_instance", "i-1")
	openUID := cloudResourceUID(acct, region, "aws_opensearch_domain", "arn:aws:es:us-east-1:111122223333:domain/open")
	lockedUID := cloudResourceUID(acct, region, "aws_opensearch_domain", "arn:aws:es:us-east-1:111122223333:domain/locked")

	openEdge, ok := findLateralEdge(lateralWriter.writtenRows, ec2UID, openUID)
	if !ok {
		t.Fatalf("expected peering edge to OpenSearch unauthenticated domain, got %#v", lateralWriter.writtenRows)
	}
	if openEdge["target_auth_posture"] != "unauthenticated" || openEdge["reachability_scope"] != "vpc_peering" || openEdge["resolution_mode"] != "sg_peering_topology" {
		t.Fatalf("unexpected open OpenSearch edge: %#v", openEdge)
	}
	lockedEdge, ok := findLateralEdge(lateralWriter.writtenRows, ec2UID, lockedUID)
	if !ok {
		t.Fatalf("expected peering edge to OpenSearch FGAC domain")
	}
	if lockedEdge["target_auth_posture"] != "fgac_enabled" {
		t.Fatalf("target_auth_posture = %v, want fgac_enabled", lockedEdge["target_auth_posture"])
	}
}

func TestVPCLateralReachabilityTransitGatewayAndVPCEndpoint(t *testing.T) {
	t.Parallel()

	const acct, region = "111122223333", "us-east-1"
	envelopes := []facts.Envelope{
		lateralResourceEnv("f-vpc1", acct, region, "aws_ec2_vpc", "vpc-a", "", map[string]any{"cidr_block": "10.10.0.0/16"}, "available"),
		lateralResourceEnv("f-vpc2", acct, region, "aws_ec2_vpc", "vpc-b", "", map[string]any{"cidr_block": "10.20.0.0/16"}, "available"),
		lateralResourceEnv("f-tgw", acct, region, "aws_ec2_transit_gateway", "tgw-1", "", nil, "available"),
		lateralResourceEnv("f-att1", acct, region, "aws_ec2_transit_gateway_attachment", "tgw-att-1", "", map[string]any{
			"transit_gateway_id": "tgw-1", "resource_type": "vpc", "resource_id": "vpc-a",
		}, "available"),
		lateralResourceEnv("f-att2", acct, region, "aws_ec2_transit_gateway_attachment", "tgw-att-2", "", map[string]any{
			"transit_gateway_id": "tgw-1", "resource_type": "vpc", "resource_id": "vpc-b",
		}, "available"),
		lateralRelationshipEnv("f-rel-t1", acct, region, "transit_gateway_attachment_to_transit_gateway", "tgw-att-1", "tgw-1", "aws_ec2_transit_gateway", nil),
		lateralRelationshipEnv("f-rel-v1", acct, region, "transit_gateway_attachment_to_vpc", "tgw-att-1", "vpc-a", "aws_ec2_vpc", nil),
		lateralRelationshipEnv("f-rel-t2", acct, region, "transit_gateway_attachment_to_transit_gateway", "tgw-att-2", "tgw-1", "aws_ec2_transit_gateway", nil),
		lateralRelationshipEnv("f-rel-v2", acct, region, "transit_gateway_attachment_to_vpc", "tgw-att-2", "vpc-b", "aws_ec2_vpc", nil),
		lateralResourceEnv("f-vpce", acct, region, "aws_vpc_endpoint", "vpce-1", "", map[string]any{
			"vpc_id":             "vpc-a",
			"endpoint_type":      "Interface",
			"security_group_ids": []any{"sg-vpce"},
		}, "available"),
		lateralRelationshipEnv("f-rel-vpce", acct, region, "vpc_endpoint_in_vpc", "vpce-1", "vpc-a", "aws_ec2_vpc", nil),
		lateralResourceEnv("f-sga", acct, region, "aws_ec2_security_group", "sg-a", "", map[string]any{"vpc_id": "vpc-a"}, "active"),
		lateralResourceEnv("f-sgb", acct, region, "aws_ec2_security_group", "sg-b", "", map[string]any{"vpc_id": "vpc-b"}, "active"),
		lateralResourceEnv("f-sgv", acct, region, "aws_ec2_security_group", "sg-vpce", "", map[string]any{"vpc_id": "vpc-a"}, "active"),
		lateralEC2PostureEnv("f-ec2", acct, region, "i-src"),
		lateralResourceEnv("f-eni", acct, region, "aws_ec2_network_interface", "eni-src", "", map[string]any{"vpc_id": "vpc-a"}, "in-use"),
		lateralRelationshipEnv("f-eni-ec2", acct, region, "ec2_network_interface_attached_to_resource", "eni-src", "i-src", "aws_ec2_instance", nil),
		lateralRelationshipEnv("f-eni-sg", acct, region, "ec2_network_interface_uses_security_group", "eni-src", "sg-a", "aws_ec2_security_group", nil),
		lateralResourceEnv("f-cluster", acct, region, "aws_rds_db_cluster", "arn:aws:rds:us-east-1:111122223333:cluster:pg", "arn:aws:rds:us-east-1:111122223333:cluster:pg", map[string]any{
			"vpc_security_group_ids": []any{"sg-b"},
			"db_subnet_group_name":   "subgrp-b",
		}, "available"),
		lateralResourceEnv("f-subgrp", acct, region, "aws_rds_db_subnet_group", "arn:aws:rds:us-east-1:111122223333:subgrp:subgrp-b", "arn:aws:rds:us-east-1:111122223333:subgrp:subgrp-b", map[string]any{
			"vpc_id": "vpc-b",
		}, "Complete"),
		lateralRuleEnv("f-reg", "sg-a", "egress", "-1", -1, -1, "cidr_ipv4", "0.0.0.0/0"),
		lateralRuleEnv("f-rin-b", "sg-b", "ingress", "tcp", 5432, 5432, "cidr_ipv4", "10.10.0.0/16"),
		lateralRuleEnv("f-rin-v", "sg-vpce", "ingress", "tcp", 443, 443, "cidr_ipv4", "10.10.0.0/16"),
	}

	lateralWriter := &recordingVPCLateralReachabilityWriter{}
	handler := SecurityGroupReachabilityMaterializationHandler{
		FactLoader:      &stubFactLoader{envelopes: envelopes},
		Writer:          &recordingSecurityGroupReachabilityWriter{},
		LateralWriter:   lateralWriter,
		ReadinessLookup: allKeyspacesReady(),
	}
	if _, err := handler.Handle(context.Background(), securityGroupReachabilityIntent()); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}

	ec2UID := cloudResourceUID(acct, region, "aws_ec2_instance", "i-src")
	rdsClusterUID := cloudResourceUID(acct, region, "aws_rds_db_cluster", "arn:aws:rds:us-east-1:111122223333:cluster:pg")
	vpceUID := cloudResourceUID(acct, region, "aws_vpc_endpoint", "vpce-1")

	tgwEdge, ok := findLateralEdge(lateralWriter.writtenRows, ec2UID, rdsClusterUID)
	if !ok {
		t.Fatalf("expected TGW edge to RDS cluster, got %#v", lateralWriter.writtenRows)
	}
	if tgwEdge["reachability_scope"] != "transit_gateway" || tgwEdge["resolution_mode"] != "sg_tgw_topology" {
		t.Fatalf("unexpected TGW edge: %#v", tgwEdge)
	}
	vpceEdge, ok := findLateralEdge(lateralWriter.writtenRows, ec2UID, vpceUID)
	if !ok {
		t.Fatalf("expected VPC endpoint edge")
	}
	if vpceEdge["reachability_scope"] != "vpc_endpoint" || vpceEdge["resolution_mode"] != "vpc_endpoint_topology" {
		t.Fatalf("unexpected VPC endpoint edge: %#v", vpceEdge)
	}
}

func TestVPCLateralReachabilityNegativeBlockedAndAmbiguousAndEC2Hold(t *testing.T) {
	t.Parallel()

	const acct, region = "111122223333", "us-east-1"

	t.Run("blocked port and rejected peering emit zero lateral edges", func(t *testing.T) {
		envelopes := []facts.Envelope{
			lateralResourceEnv("f-vpc1", acct, region, "aws_ec2_vpc", "vpc-1", "", map[string]any{"cidr_block": "10.1.0.0/16"}, "available"),
			lateralResourceEnv("f-vpc2", acct, region, "aws_ec2_vpc", "vpc-2", "", map[string]any{"cidr_block": "10.2.0.0/16"}, "available"),
			lateralResourceEnv("f-pcx", acct, region, "aws_vpc_peering_connection", "pcx-rej", "", nil, "rejected"),
			lateralRelationshipEnv("f-p1", acct, region, "vpc_peering_connects_vpc", "pcx-rej", "vpc-1", "aws_ec2_vpc", nil),
			lateralRelationshipEnv("f-p2", acct, region, "vpc_peering_connects_vpc", "pcx-rej", "vpc-2", "aws_ec2_vpc", nil),
			lateralResourceEnv("f-sg1", acct, region, "aws_ec2_security_group", "sg-1", "", map[string]any{"vpc_id": "vpc-1"}, "active"),
			lateralResourceEnv("f-sg2", acct, region, "aws_ec2_security_group", "sg-2", "", map[string]any{"vpc_id": "vpc-2"}, "active"),
			lateralEC2PostureEnv("f-ec2", acct, region, "i-1"),
			lateralResourceEnv("f-eni", acct, region, "aws_ec2_network_interface", "eni-1", "", map[string]any{"vpc_id": "vpc-1"}, "in-use"),
			lateralRelationshipEnv("f-e1", acct, region, "ec2_network_interface_attached_to_resource", "eni-1", "i-1", "aws_ec2_instance", nil),
			lateralRelationshipEnv("f-e2", acct, region, "ec2_network_interface_uses_security_group", "eni-1", "sg-1", "aws_ec2_security_group", nil),
			lateralResourceEnv("f-rds", acct, region, "aws_rds_db_instance", "arn:aws:rds:us-east-1:111122223333:db:db2", "arn:aws:rds:us-east-1:111122223333:db:db2", map[string]any{
				"vpc_id": "vpc-2", "vpc_security_group_ids": []any{"sg-2"},
			}, "available"),
			lateralRuleEnv("f-reg", "sg-1", "egress", "tcp", 80, 80, "cidr_ipv4", "0.0.0.0/0"),
			lateralRuleEnv("f-rin", "sg-2", "ingress", "tcp", 5432, 5432, "cidr_ipv4", "0.0.0.0/0"),
		}
		lateralWriter := &recordingVPCLateralReachabilityWriter{}
		handler := SecurityGroupReachabilityMaterializationHandler{
			FactLoader:      &stubFactLoader{envelopes: envelopes},
			Writer:          &recordingSecurityGroupReachabilityWriter{},
			LateralWriter:   lateralWriter,
			ReadinessLookup: allKeyspacesReady(),
		}
		if _, err := handler.Handle(context.Background(), securityGroupReachabilityIntent()); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if len(lateralWriter.writtenRows) != 0 {
			t.Fatalf("expected 0 lateral edges for rejected peering + port mismatch, got %#v", lateralWriter.writtenRows)
		}
	})

	t.Run("unresolved vpc fails closed", func(t *testing.T) {
		envelopes := []facts.Envelope{
			lateralResourceEnv("f-sg1", acct, region, "aws_ec2_security_group", "sg-no-vpc", "", nil, "active"),
			lateralEC2PostureEnv("f-ec2", acct, region, "i-1"),
			lateralResourceEnv("f-eni", acct, region, "aws_ec2_network_interface", "eni-1", "", nil, "in-use"),
			lateralRelationshipEnv("f-e1", acct, region, "ec2_network_interface_attached_to_resource", "eni-1", "i-1", "aws_ec2_instance", nil),
			lateralRelationshipEnv("f-e2", acct, region, "ec2_network_interface_uses_security_group", "eni-1", "sg-no-vpc", "aws_ec2_security_group", nil),
			lateralRuleEnv("f-r", "sg-no-vpc", "egress", "-1", -1, -1, "cidr_ipv4", "0.0.0.0/0"),
		}
		lateralWriter := &recordingVPCLateralReachabilityWriter{}
		handler := SecurityGroupReachabilityMaterializationHandler{
			FactLoader:      &stubFactLoader{envelopes: envelopes},
			Writer:          &recordingSecurityGroupReachabilityWriter{},
			LateralWriter:   lateralWriter,
			ReadinessLookup: allKeyspacesReady(),
		}
		if _, err := handler.Handle(context.Background(), securityGroupReachabilityIntent()); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if len(lateralWriter.writtenRows) != 0 {
			t.Fatalf("expected 0 lateral edges for unresolved VPC, got %#v", lateralWriter.writtenRows)
		}
	})

	t.Run("defers when ec2InstanceNodesReady is false for ec2 lateral endpoints", func(t *testing.T) {
		envelopes := []facts.Envelope{
			lateralResourceEnv("f-vpc", acct, region, "aws_ec2_vpc", "vpc-1", "", nil, "available"),
			lateralResourceEnv("f-sg1", acct, region, "aws_ec2_security_group", "sg-1", "", map[string]any{"vpc_id": "vpc-1"}, "active"),
			lateralResourceEnv("f-sg2", acct, region, "aws_ec2_security_group", "sg-2", "", map[string]any{"vpc_id": "vpc-1"}, "active"),
			lateralEC2PostureEnv("f-ec2", acct, region, "i-1"),
			lateralResourceEnv("f-eni", acct, region, "aws_ec2_network_interface", "eni-1", "", map[string]any{"vpc_id": "vpc-1"}, "in-use"),
			lateralRelationshipEnv("f-e1", acct, region, "ec2_network_interface_attached_to_resource", "eni-1", "i-1", "aws_ec2_instance", nil),
			lateralRelationshipEnv("f-e2", acct, region, "ec2_network_interface_uses_security_group", "eni-1", "sg-1", "aws_ec2_security_group", nil),
			lateralResourceEnv("f-rds", acct, region, "aws_rds_db_instance", "arn:aws:rds:us-east-1:111122223333:db:db1", "arn:aws:rds:us-east-1:111122223333:db:db1", map[string]any{
				"vpc_id": "vpc-1", "vpc_security_group_ids": []any{"sg-2"},
			}, "available"),
			lateralRuleEnv("f-reg", "sg-1", "egress", "-1", -1, -1, "cidr_ipv4", "0.0.0.0/0"),
			lateralRuleEnv("f-rin", "sg-2", "ingress", "tcp", 5432, 5432, "cidr_ipv4", "0.0.0.0/0"),
		}
		ec2Held := func(key readiness.PhaseKey, _ readiness.Phase) (bool, bool) {
			if strings.HasPrefix(key.AcceptanceUnitID, "ec2_instance_node_materialization:") {
				return false, false
			}
			return true, true
		}
		lateralWriter := &recordingVPCLateralReachabilityWriter{}
		handler := SecurityGroupReachabilityMaterializationHandler{
			FactLoader:      &stubFactLoader{envelopes: envelopes},
			Writer:          &recordingSecurityGroupReachabilityWriter{},
			LateralWriter:   lateralWriter,
			ReadinessLookup: ec2Held,
		}
		_, err := handler.Handle(context.Background(), securityGroupReachabilityIntent())
		var notReady securityGroupReachabilityNotReadyError
		if !errors.As(err, &notReady) {
			t.Fatalf("expected securityGroupReachabilityNotReadyError when EC2 instance nodes not ready, got %v", err)
		}
		if lateralWriter.writeCalls != 0 {
			t.Fatalf("expected 0 lateral writes when EC2 nodes not ready, got %d", lateralWriter.writeCalls)
		}
	})

	t.Run("retracts prior generation without touching phase1", func(t *testing.T) {
		lateralWriter := &recordingVPCLateralReachabilityWriter{}
		handler := SecurityGroupReachabilityMaterializationHandler{
			FactLoader:           &stubFactLoader{},
			Writer:               &recordingSecurityGroupReachabilityWriter{},
			LateralWriter:        lateralWriter,
			ReadinessLookup:      allKeyspacesReady(),
			PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return true, nil },
		}
		if _, err := handler.Handle(context.Background(), securityGroupReachabilityIntent()); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if lateralWriter.retractCalls != 1 || lateralWriter.retractEvidence != vpcLateralReachabilityEvidenceSource {
			t.Fatalf("retractCalls=%d evidence=%q", lateralWriter.retractCalls, lateralWriter.retractEvidence)
		}
	})

	t.Run("reprojection is deterministic and idempotent across repeated runs", func(t *testing.T) {
		envelopes := []facts.Envelope{
			lateralResourceEnv("f-vpc", acct, region, "aws_ec2_vpc", "vpc-1", "", map[string]any{"cidr_block": "10.0.0.0/16"}, "available"),
			lateralResourceEnv("f-sg1", acct, region, "aws_ec2_security_group", "sg-1", "", map[string]any{"vpc_id": "vpc-1"}, "active"),
			lateralResourceEnv("f-sg2", acct, region, "aws_ec2_security_group", "sg-2", "", map[string]any{"vpc_id": "vpc-1"}, "active"),
			lateralEC2PostureEnv("f-ec2", acct, region, "i-1"),
			lateralResourceEnv("f-eni", acct, region, "aws_ec2_network_interface", "eni-1", "", map[string]any{"vpc_id": "vpc-1"}, "in-use"),
			lateralRelationshipEnv("f-e1", acct, region, "ec2_network_interface_attached_to_resource", "eni-1", "i-1", "aws_ec2_instance", nil),
			lateralRelationshipEnv("f-e2", acct, region, "ec2_network_interface_uses_security_group", "eni-1", "sg-1", "aws_ec2_security_group", nil),
			lateralResourceEnv("f-rds", acct, region, "aws_rds_db_instance", "arn:aws:rds:us-east-1:111122223333:db:db1", "arn:aws:rds:us-east-1:111122223333:db:db1", map[string]any{
				"vpc_id": "vpc-1", "vpc_security_group_ids": []any{"sg-2"},
			}, "available"),
			lateralRuleEnv("f-reg", "sg-1", "egress", "tcp", 5432, 5432, "cidr_ipv4", "10.0.0.0/16"),
			lateralRuleEnv("f-rin", "sg-2", "ingress", "tcp", 5432, 5432, "referenced_security_group", "sg-1"),
		}
		first := &recordingVPCLateralReachabilityWriter{}
		second := &recordingVPCLateralReachabilityWriter{}
		h1 := SecurityGroupReachabilityMaterializationHandler{
			FactLoader: &stubFactLoader{envelopes: envelopes}, Writer: &recordingSecurityGroupReachabilityWriter{}, LateralWriter: first, ReadinessLookup: allKeyspacesReady(),
		}
		h2 := SecurityGroupReachabilityMaterializationHandler{
			FactLoader: &stubFactLoader{envelopes: envelopes}, Writer: &recordingSecurityGroupReachabilityWriter{}, LateralWriter: second, ReadinessLookup: allKeyspacesReady(),
		}
		if _, err := h1.Handle(context.Background(), securityGroupReachabilityIntent()); err != nil {
			t.Fatalf("first Handle() error = %v", err)
		}
		if _, err := h2.Handle(context.Background(), securityGroupReachabilityIntent()); err != nil {
			t.Fatalf("second Handle() error = %v", err)
		}
		if len(first.writtenRows) != 1 || !reflect.DeepEqual(first.writtenRows, second.writtenRows) {
			t.Fatalf("expected identical deterministic rows across reruns: first=%#v second=%#v", first.writtenRows, second.writtenRows)
		}
	})

	t.Run("tombstoned envelopes across resource relationship rule and ec2_instance_posture emit zero edges and do not arm hasEC2Posture", func(t *testing.T) {
		envelopes := []facts.Envelope{
			{
				FactID:        "f-vpc",
				FactKind:      cloud.AWSResourceFactKind,
				SchemaVersion: cloud.AWSResourceSchemaVersion,
				IsTombstone:   true,
				Payload: map[string]any{
					"account_id": acct, "region": region, "resource_type": "aws_ec2_vpc", "resource_id": "vpc-1",
					"attributes": map[string]any{"cidr_block": "10.0.0.0/16"},
				},
			},
			{
				FactID:        "f-ec2-tomb",
				FactKind:      cloud.EC2InstancePostureFactKind,
				SchemaVersion: cloud.EC2InstancePostureSchemaVersionV1,
				IsTombstone:   true,
				Payload: map[string]any{
					"account_id": acct, "region": region, "resource_type": "aws_ec2_instance", "instance_id": "i-tomb",
				},
			},
			{
				FactID:        "f-rel-tomb",
				FactKind:      cloud.AWSRelationshipFactKind,
				SchemaVersion: cloud.AWSRelationshipSchemaVersion,
				IsTombstone:   true,
				Payload: map[string]any{
					"account_id": acct, "region": region, "relationship_type": "ec2_network_interface_attached_to_resource",
					"source_resource_id": "eni-1", "target_resource_id": "i-tomb", "target_type": "aws_ec2_instance",
				},
			},
			{
				FactID:        "f-rule-tomb",
				FactKind:      cloud.AWSSecurityGroupRuleFactKind,
				SchemaVersion: cloud.AWSSecurityGroupRuleSchemaVersion,
				IsTombstone:   true,
				Payload: map[string]any{
					"group_id": "sg-1", "direction": "egress", "protocol": "tcp",
					"from_port": 5432, "to_port": 5432, "source_type": "cidr_ipv4", "source_value": "0.0.0.0/0",
				},
			},
		}
		res, err := ExtractVPCLateralReachabilityRows(envelopes)
		if err != nil {
			t.Fatalf("ExtractVPCLateralReachabilityRows() error = %v", err)
		}
		if res.HasEC2Posture {
			t.Fatal("HasEC2Posture = true, want false when ec2_instance_posture is tombstoned")
		}
		if len(res.Rows) != 0 {
			t.Fatalf("rows = %#v, want 0 for tombstoned inputs", res.Rows)
		}
	})

	t.Run("aws_relationship preceding aws_resource yields same lateral edges plus flat peering keys", func(t *testing.T) {
		rdsARN := "arn:aws:rds:us-east-1:111122223333:db:rds-order"
		envelopes := []facts.Envelope{
			lateralRuleEnv("f-reg1", "sg-ec2", "egress", "tcp", 5432, 5432, "cidr_ipv4", "10.2.0.0/16"),
			lateralRuleEnv("f-rin2", "sg-rds", "ingress", "tcp", 5432, 5432, "cidr_ipv4", "10.1.0.0/16"),
			lateralRelationshipEnv("f-r-eni-host", acct, region, "ec2_network_interface_attached_to_resource", "eni-ec2", "i-ec2", "aws_ec2_instance", nil),
			lateralRelationshipEnv("f-r-eni-sg", acct, region, "ec2_network_interface_uses_security_group", "eni-ec2", "sg-ec2", "aws_ec2_security_group", nil),
			lateralRelationshipEnv("f-r-eni-vpc", acct, region, "ec2_network_interface_in_vpc", "eni-ec2", "vpc-a", "aws_ec2_vpc", nil),
			lateralRelationshipEnv("f-r-sg1-vpc", acct, region, "ec2_security_group_in_vpc", "sg-ec2", "vpc-a", "aws_ec2_vpc", nil),
			lateralRelationshipEnv("f-r-sg2-vpc", acct, region, "ec2_security_group_in_vpc", "sg-rds", "vpc-b", "aws_ec2_vpc", nil),
			lateralRelationshipEnv("f-r-rds-sg", acct, region, "rds_db_instance_uses_security_group", rdsARN, "sg-rds", "aws_ec2_security_group", map[string]any{"security_group_id": "sg-rds"}),
			lateralRelationshipEnv("f-r-pcx-a", acct, region, "vpc_peering_connects_vpc", "pcx-flat", "vpc-a", "aws_ec2_vpc", nil),
			lateralRelationshipEnv("f-r-pcx-b", acct, region, "vpc_peering_connects_vpc", "pcx-flat", "vpc-b", "aws_ec2_vpc", nil),
			lateralResourceEnv("f-vpca", acct, region, "aws_ec2_vpc", "vpc-a", "", map[string]any{"cidr_block": "10.1.0.0/16"}, "available"),
			lateralResourceEnv("f-vpcb", acct, region, "aws_ec2_vpc", "vpc-b", "", map[string]any{"cidr_block": "10.2.0.0/16"}, "available"),
			lateralResourceEnv("f-sga", acct, region, "aws_ec2_security_group", "sg-ec2", "", nil, "active"),
			lateralResourceEnv("f-sgb", acct, region, "aws_ec2_security_group", "sg-rds", "", nil, "active"),
			lateralEC2PostureEnv("f-ec2", acct, region, "i-ec2"),
			lateralResourceEnv("f-rds", acct, region, "aws_rds_db_instance", rdsARN, rdsARN, map[string]any{"vpc_id": "vpc-b"}, "available"),
			lateralResourceEnv("f-pcx", acct, region, "aws_vpc_peering_connection", "pcx-flat", "", map[string]any{
				"requester_vpc_id": "vpc-a",
				"accepter_vpc_id":  "vpc-b",
			}, "active"),
		}
		res, err := ExtractVPCLateralReachabilityRows(envelopes)
		if err != nil {
			t.Fatalf("ExtractVPCLateralReachabilityRows() error = %v", err)
		}
		if len(res.Rows) != 1 {
			t.Fatalf("rows = %d (%#v), want 1 cross-VPC edge despite relationships preceding resources", len(res.Rows), res.Rows)
		}

		flatOnly := []facts.Envelope{
			lateralResourceEnv("f-vpca", acct, region, "aws_ec2_vpc", "vpc-a", "", map[string]any{"cidr_block": "10.1.0.0/16"}, "available"),
			lateralResourceEnv("f-vpcb", acct, region, "aws_ec2_vpc", "vpc-b", "", map[string]any{"cidr_block": "10.2.0.0/16"}, "available"),
			lateralResourceEnv("f-sga", acct, region, "aws_ec2_security_group", "sg-ec2", "", map[string]any{"vpc_id": "vpc-a"}, "active"),
			lateralResourceEnv("f-sgb", acct, region, "aws_ec2_security_group", "sg-rds", "", map[string]any{"vpc_id": "vpc-b"}, "active"),
			lateralEC2PostureEnv("f-ec2", acct, region, "i-ec2"),
			lateralRelationshipEnv("f-e1", acct, region, "ec2_network_interface_attached_to_resource", "eni-ec2", "i-ec2", "aws_ec2_instance", nil),
			lateralRelationshipEnv("f-e2", acct, region, "ec2_network_interface_uses_security_group", "eni-ec2", "sg-ec2", "aws_ec2_security_group", nil),
			lateralResourceEnv("f-rds", acct, region, "aws_rds_db_instance", rdsARN, rdsARN, map[string]any{"vpc_id": "vpc-b", "vpc_security_group_ids": []any{"sg-rds"}}, "available"),
			lateralResourceEnv("f-pcx", acct, region, "aws_vpc_peering_connection", "pcx-flat-only", "", map[string]any{
				"requester_vpc_id": "vpc-a",
				"accepter_vpc_id":  "vpc-b",
			}, "active"),
			lateralRuleEnv("f-reg1", "sg-ec2", "egress", "tcp", 5432, 5432, "cidr_ipv4", "10.2.0.0/16"),
			lateralRuleEnv("f-rin2", "sg-rds", "ingress", "tcp", 5432, 5432, "cidr_ipv4", "10.1.0.0/16"),
		}
		flatRes, err := ExtractVPCLateralReachabilityRows(flatOnly)
		if err != nil {
			t.Fatalf("ExtractVPCLateralReachabilityRows(flatOnly) error = %v", err)
		}
		if len(flatRes.Rows) != 1 {
			t.Fatalf("flat peering rows = %d (%#v), want 1", len(flatRes.Rows), flatRes.Rows)
		}
	})

	t.Run("vpc_endpoint_type Gateway emits edge without security groups", func(t *testing.T) {
		envelopes := []facts.Envelope{
			lateralResourceEnv("f-vpc", acct, region, "aws_ec2_vpc", "vpc-1", "", map[string]any{"cidr_block": "10.0.0.0/16"}, "available"),
			lateralResourceEnv("f-sg1", acct, region, "aws_ec2_security_group", "sg-1", "", map[string]any{"vpc_id": "vpc-1"}, "active"),
			lateralEC2PostureEnv("f-ec2", acct, region, "i-1"),
			lateralResourceEnv("f-eni", acct, region, "aws_ec2_network_interface", "eni-1", "", map[string]any{"vpc_id": "vpc-1"}, "in-use"),
			lateralRelationshipEnv("f-e1", acct, region, "ec2_network_interface_attached_to_resource", "eni-1", "i-1", "aws_ec2_instance", nil),
			lateralRelationshipEnv("f-e2", acct, region, "ec2_network_interface_uses_security_group", "eni-1", "sg-1", "aws_ec2_security_group", nil),
			lateralResourceEnv("f-vpce-gw", acct, region, "aws_vpc_endpoint", "vpce-gw", "", map[string]any{
				"vpc_id": "vpc-1", "vpc_endpoint_type": "Gateway",
			}, "available"),
			lateralRuleEnv("f-reg", "sg-1", "egress", "tcp", 443, 443, "cidr_ipv4", "0.0.0.0/0"),
		}
		res, err := ExtractVPCLateralReachabilityRows(envelopes)
		if err != nil {
			t.Fatalf("ExtractVPCLateralReachabilityRows() error = %v", err)
		}
		wantSrc := cloudResourceUID(acct, region, "aws_ec2_instance", "i-1")
		wantDst := cloudResourceUID(acct, region, "aws_vpc_endpoint", "vpce-gw")
		if len(res.Rows) != 1 || res.Rows[0]["source_uid"] != wantSrc || res.Rows[0]["target_uid"] != wantDst {
			t.Fatalf("rows = %#v, want single Gateway VPCE edge %s -> %s", res.Rows, wantSrc, wantDst)
		}
	})

	t.Run("multi-ENI host VPC attribution is deterministic across repeated evaluations", func(t *testing.T) {
		envelopes := []facts.Envelope{
			lateralEC2PostureEnv("f-ec2", acct, region, "i-multi"),
			lateralResourceEnv("f-sg1", acct, region, "aws_ec2_security_group", "sg-a", "", map[string]any{"vpc_id": "vpc-a"}, "active"),
			lateralResourceEnv("f-sg2", acct, region, "aws_ec2_security_group", "sg-b", "", map[string]any{"vpc_id": "vpc-b"}, "active"),
			lateralRelationshipEnv("f-ea-h", acct, region, "ec2_network_interface_attached_to_resource", "eni-a", "i-multi", "aws_ec2_instance", nil),
			lateralRelationshipEnv("f-ea-v", acct, region, "ec2_network_interface_in_vpc", "eni-a", "vpc-a", "aws_ec2_vpc", nil),
			lateralRelationshipEnv("f-ea-s", acct, region, "ec2_network_interface_uses_security_group", "eni-a", "sg-a", "aws_ec2_security_group", nil),
			lateralRelationshipEnv("f-eb-h", acct, region, "ec2_network_interface_attached_to_resource", "eni-z", "i-multi", "aws_ec2_instance", nil),
			lateralRelationshipEnv("f-eb-v", acct, region, "ec2_network_interface_in_vpc", "eni-z", "vpc-b", "aws_ec2_vpc", nil),
			lateralRelationshipEnv("f-eb-s", acct, region, "ec2_network_interface_uses_security_group", "eni-z", "sg-b", "aws_ec2_security_group", nil),
			lateralResourceEnv("f-vpc-a", acct, region, "aws_ec2_vpc", "vpc-a", "", map[string]any{"cidr_block": "10.1.0.0/16"}, "available"),
			lateralResourceEnv("f-vpc-b", acct, region, "aws_ec2_vpc", "vpc-b", "", map[string]any{"cidr_block": "10.2.0.0/16"}, "available"),
			lateralResourceEnv("f-rds-a", acct, region, "aws_rds_db_instance", "db-a", "arn:aws:rds:us-east-1:111122223333:db:db-a", map[string]any{"vpc_id": "vpc-a", "vpc_security_group_ids": []any{"sg-a"}}, "available"),
			lateralResourceEnv("f-rds-b", acct, region, "aws_rds_db_instance", "db-b", "arn:aws:rds:us-east-1:111122223333:db:db-b", map[string]any{"vpc_id": "vpc-b", "vpc_security_group_ids": []any{"sg-b"}}, "available"),
			lateralRuleEnv("f-ra-out", "sg-a", "egress", "tcp", 5432, 5432, "cidr_ipv4", "10.1.0.0/16"),
			lateralRuleEnv("f-ra-in", "sg-a", "ingress", "tcp", 5432, 5432, "cidr_ipv4", "10.1.0.0/16"),
			lateralRuleEnv("f-rb-out", "sg-b", "egress", "tcp", 5432, 5432, "cidr_ipv4", "10.2.0.0/16"),
			lateralRuleEnv("f-rb-in", "sg-b", "ingress", "tcp", 5432, 5432, "cidr_ipv4", "10.2.0.0/16"),
		}
		first, err := ExtractVPCLateralReachabilityRows(envelopes)
		if err != nil {
			t.Fatalf("first ExtractVPCLateralReachabilityRows() error = %v", err)
		}
		for i := range 20 {
			next, err := ExtractVPCLateralReachabilityRows(envelopes)
			if err != nil {
				t.Fatalf("iteration %d error = %v", i, err)
			}
			if !reflect.DeepEqual(first.Rows, next.Rows) {
				t.Fatalf("iteration %d nondeterminism: first=%#v next=%#v", i, first.Rows, next.Rows)
			}
		}
	})
}

func TestVPCLateralReachabilityGatewayVPCEMultiENIGuard(t *testing.T) {
	t.Parallel()

	const acct, region = "111122223333", "us-east-1"

	baseEnvelopes := func() []facts.Envelope {
		return []facts.Envelope{
			lateralResourceEnv("f-vpc-a", acct, region, "aws_ec2_vpc", "vpc-a", "", map[string]any{"cidr_block": "10.1.0.0/16"}, "available"),
			lateralResourceEnv("f-vpc-b", acct, region, "aws_ec2_vpc", "vpc-b", "", map[string]any{"cidr_block": "10.2.0.0/16"}, "available"),
			lateralResourceEnv("f-sg-a", acct, region, "aws_ec2_security_group", "sg-a", "", map[string]any{"vpc_id": "vpc-a"}, "active"),
			lateralResourceEnv("f-sg-b", acct, region, "aws_ec2_security_group", "sg-b", "", map[string]any{"vpc_id": "vpc-b"}, "active"),
			lateralEC2PostureEnv("f-ec2", acct, region, "i-multi"),
			lateralRelationshipEnv("f-ea-h", acct, region, "ec2_network_interface_attached_to_resource", "eni-a", "i-multi", "aws_ec2_instance", nil),
			lateralRelationshipEnv("f-ea-v", acct, region, "ec2_network_interface_in_vpc", "eni-a", "vpc-a", "aws_ec2_vpc", nil),
			lateralRelationshipEnv("f-ea-s", acct, region, "ec2_network_interface_uses_security_group", "eni-a", "sg-a", "aws_ec2_security_group", nil),
			lateralRelationshipEnv("f-eb-h", acct, region, "ec2_network_interface_attached_to_resource", "eni-z", "i-multi", "aws_ec2_instance", nil),
			lateralRelationshipEnv("f-eb-v", acct, region, "ec2_network_interface_in_vpc", "eni-z", "vpc-b", "aws_ec2_vpc", nil),
			lateralRelationshipEnv("f-eb-s", acct, region, "ec2_network_interface_uses_security_group", "eni-z", "sg-b", "aws_ec2_security_group", nil),
			lateralResourceEnv("f-vpce-gw", acct, region, "aws_vpc_endpoint", "vpce-gw-a", "", map[string]any{
				"vpc_id":            "vpc-a",
				"vpc_endpoint_type": "Gateway",
			}, "available"),
			// Egress rule belongs to sg-b in vpc-b, NOT sg-a in vpc-a.
			lateralRuleEnv("f-reg-b", "sg-b", "egress", "tcp", 443, 443, "cidr_ipv4", "0.0.0.0/0"),
		}
	}

	t.Run("cross-VPC SG egress does not falsely project Gateway VPCE edge in vpc-a", func(t *testing.T) {
		res, err := ExtractVPCLateralReachabilityRows(baseEnvelopes())
		if err != nil {
			t.Fatalf("ExtractVPCLateralReachabilityRows() error = %v", err)
		}
		if len(res.Rows) != 0 {
			t.Fatalf("rows = %#v, want 0 when only cross-VPC sg-b has egress", res.Rows)
		}
	})

	t.Run("same-VPC sg-a egress projects Gateway VPCE edge with sg-a factID in source_fact_ids", func(t *testing.T) {
		envelopes := append(baseEnvelopes(),
			lateralRuleEnv("f-reg-a", "sg-a", "egress", "tcp", 443, 443, "cidr_ipv4", "0.0.0.0/0"),
		)
		res, err := ExtractVPCLateralReachabilityRows(envelopes)
		if err != nil {
			t.Fatalf("ExtractVPCLateralReachabilityRows() error = %v", err)
		}
		wantSrc := cloudResourceUID(acct, region, "aws_ec2_instance", "i-multi")
		wantDst := cloudResourceUID(acct, region, "aws_vpc_endpoint", "vpce-gw-a")
		edge, ok := findLateralEdge(res.Rows, wantSrc, wantDst)
		if !ok || len(res.Rows) != 1 {
			t.Fatalf("rows = %#v, want single Gateway VPCE edge %s -> %s", res.Rows, wantSrc, wantDst)
		}
		factIDs, _ := edge["source_fact_ids"].([]string)
		hasFact := func(want string) bool {
			for _, id := range factIDs {
				if id == want {
					return true
				}
			}
			return false
		}
		if !hasFact("f-sg-a") || !hasFact("f-reg-a") {
			t.Fatalf("source_fact_ids = %#v, want both f-sg-a and f-reg-a", factIDs)
		}
		if hasFact("f-sg-b") || hasFact("f-reg-b") {
			t.Fatalf("source_fact_ids = %#v, must not include cross-VPC f-sg-b or f-reg-b", factIDs)
		}
		if edge["confidence_tier"] != "gateway_egress_inferred" {
			t.Fatalf("confidence_tier = %v, want gateway_egress_inferred", edge["confidence_tier"])
		}
	})

	t.Run("narrow CIDR and SG-ref egress rules do not project Gateway VPCE edge", func(t *testing.T) {
		envelopes := append(baseEnvelopes(),
			lateralRuleEnv("f-reg-narrow", "sg-a", "egress", "tcp", 443, 443, "cidr_ipv4", "10.99.0.0/24"),
			lateralRuleEnv("f-reg-sgref", "sg-a", "egress", "tcp", 443, 443, "referenced_security_group", "sg-other"),
		)
		res, err := ExtractVPCLateralReachabilityRows(envelopes)
		if err != nil {
			t.Fatalf("ExtractVPCLateralReachabilityRows() error = %v", err)
		}
		if len(res.Rows) != 0 {
			t.Fatalf("rows = %#v, want 0 when sg-a permits only narrow CIDR or SG-ref", res.Rows)
		}
	})

	t.Run("managed prefix-list egress rule projects Gateway VPCE edge with gateway_egress_inferred", func(t *testing.T) {
		envelopes := append(baseEnvelopes(),
			lateralRuleEnv("f-reg-pl", "sg-a", "egress", "tcp", 443, 443, "prefix_list", "pl-63a5400a"),
		)
		res, err := ExtractVPCLateralReachabilityRows(envelopes)
		if err != nil {
			t.Fatalf("ExtractVPCLateralReachabilityRows() error = %v", err)
		}
		wantSrc := cloudResourceUID(acct, region, "aws_ec2_instance", "i-multi")
		wantDst := cloudResourceUID(acct, region, "aws_vpc_endpoint", "vpce-gw-a")
		edge, ok := findLateralEdge(res.Rows, wantSrc, wantDst)
		if !ok || len(res.Rows) != 1 {
			t.Fatalf("rows = %#v, want single prefix-list Gateway VPCE edge %s -> %s", res.Rows, wantSrc, wantDst)
		}
		if edge["confidence_tier"] != "gateway_egress_inferred" {
			t.Fatalf("confidence_tier = %v, want gateway_egress_inferred", edge["confidence_tier"])
		}
	})
}

func TestVPCLateralReachabilitySkippedCountsEachInvalidNodeOnce(t *testing.T) {
	t.Parallel()

	const acct, region = "111122223333", "us-east-1"
	envelopes := []facts.Envelope{
		lateralResourceEnv("f-vpc", acct, region, "aws_ec2_vpc", "vpc-1", "", map[string]any{"cidr_block": "10.0.0.0/16"}, "available"),
		lateralResourceEnv("f-sg", acct, region, "aws_ec2_security_group", "sg-1", "", map[string]any{"vpc_id": "vpc-1"}, "active"),
		lateralRuleEnv("f-reg", "sg-1", "egress", "tcp", 5432, 5432, "cidr_ipv4", "10.0.0.0/16"),
		// 3 valid EC2 hosts in vpc-1.
		lateralEC2PostureEnv("f-ec2-1", acct, region, "i-1"),
		lateralRelationshipEnv("f-e1-h", acct, region, "ec2_network_interface_attached_to_resource", "eni-1", "i-1", "aws_ec2_instance", nil),
		lateralRelationshipEnv("f-e1-v", acct, region, "ec2_network_interface_in_vpc", "eni-1", "vpc-1", "aws_ec2_vpc", nil),
		lateralRelationshipEnv("f-e1-s", acct, region, "ec2_network_interface_uses_security_group", "eni-1", "sg-1", "aws_ec2_security_group", nil),
		lateralEC2PostureEnv("f-ec2-2", acct, region, "i-2"),
		lateralRelationshipEnv("f-e2-h", acct, region, "ec2_network_interface_attached_to_resource", "eni-2", "i-2", "aws_ec2_instance", nil),
		lateralRelationshipEnv("f-e2-v", acct, region, "ec2_network_interface_in_vpc", "eni-2", "vpc-1", "aws_ec2_vpc", nil),
		lateralRelationshipEnv("f-e2-s", acct, region, "ec2_network_interface_uses_security_group", "eni-2", "sg-1", "aws_ec2_security_group", nil),
		lateralEC2PostureEnv("f-ec2-3", acct, region, "i-3"),
		lateralRelationshipEnv("f-e3-h", acct, region, "ec2_network_interface_attached_to_resource", "eni-3", "i-3", "aws_ec2_instance", nil),
		lateralRelationshipEnv("f-e3-v", acct, region, "ec2_network_interface_in_vpc", "eni-3", "vpc-1", "aws_ec2_vpc", nil),
		lateralRelationshipEnv("f-e3-s", acct, region, "ec2_network_interface_uses_security_group", "eni-3", "sg-1", "aws_ec2_security_group", nil),
		// 1 unattached RDS node (no VPC) + 1 RDS node with VPC but no SGs.
		lateralResourceEnv("f-rds-novpc", acct, region, "aws_rds_db_instance", "db-novpc", "arn:aws:rds:us-east-1:111122223333:db:db-novpc", map[string]any{}, "available"),
		lateralResourceEnv("f-rds-nosg", acct, region, "aws_rds_db_instance", "db-nosg", "arn:aws:rds:us-east-1:111122223333:db:db-nosg", map[string]any{"vpc_id": "vpc-1"}, "available"),
	}

	res, err := ExtractVPCLateralReachabilityRows(envelopes)
	if err != nil {
		t.Fatalf("ExtractVPCLateralReachabilityRows() error = %v", err)
	}
	if res.Skipped != 2 {
		t.Fatalf("Skipped = %d, want 2 (1 unattached node + 1 missing-SG node counted once each)", res.Skipped)
	}
}
