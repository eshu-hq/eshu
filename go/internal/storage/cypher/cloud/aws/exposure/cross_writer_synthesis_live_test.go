// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_nornicdb_answer_truth

package exposure

import (
	"context"
	"fmt"
	"log/slog"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/graph"
	cypherec2 "github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/ec2"
)

// TestEC2DirectAndIndirectExposureSynthesisLive exercises
// EC2InternetExposureNodeWriter and IndirectExposureWriter against the same
// :CloudResource node in both write orders, proving dialect-safe canonical
// exposure_tier rank precedence, deduplicated open_internet_ports merging,
// and partial/full retraction semantics against a live Neo4j Bolt backend.
func TestEC2DirectAndIndirectExposureSynthesisLive(t *testing.T) {
	ctx := context.Background()
	runner := openExposureBoltRunner(t)
	if err := graph.EnsureSchema(ctx, runner, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("graph.EnsureSchema: %v", err)
	}

	const directSource = "reducer/ec2-internet-exposure"
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	directScopeA := "aws:12456001:us-east-1:ec2:" + suffix
	indirectScopeA := "aws:12456001:us-east-1:elbv2:" + suffix
	directScopeB := "aws:12456002:us-east-1:ec2:" + suffix
	indirectScopeB := "aws:12456002:us-east-1:elbv2:" + suffix
	nodeA := "aws:12456001:us-east-1:aws_ec2_instance:i-synth-a-" + suffix
	nodeB := "aws:12456002:us-east-1:aws_ec2_instance:i-synth-b-" + suffix
	albUID := "aws:12456001:us-east-1:aws_elbv2_load_balancer:alb-synth-" + suffix

	cleanup := func() {
		_ = runner.runCypher(context.Background(), `
MATCH (c:CloudResource) WHERE c.uid IN $uids DETACH DELETE c`,
			map[string]any{"uids": []string{nodeA, nodeB, albUID}})
	}
	t.Cleanup(cleanup)
	cleanup()

	if err := runner.runCypher(ctx, `
UNWIND $uids AS uid
MERGE (c:CloudResource {uid: uid})
SET c.id = uid, c.provider = 'aws'`,
		map[string]any{"uids": []string{nodeA, nodeB, albUID}},
	); err != nil {
		t.Fatalf("seed CloudResource nodes: %v", err)
	}

	directWriter := cypherec2.NewEC2InternetExposureNodeWriter(runner, runner, 2)
	indirectWriter := NewIndirectExposureWriter(runner, runner, 2)

	directRow := func(uid, tier string, ports []int64, factID string) map[string]any {
		return map[string]any{
			"uid":                 uid,
			"state":               "exposed",
			"internet_exposed":    true,
			"reason":              "public_ip_and_internet_ingress_sg",
			"exposure_tier":       tier,
			"open_internet_ports": ports,
			"source_fact_id":      factID,
		}
	}
	indirectRow := func(uid, tier string, ports []int64, factID string) map[string]any {
		return map[string]any{
			"uid":                 uid,
			"indirectly_exposed":  true,
			"state":               "indirectly_exposed",
			"reason":              "exposed_behind_alb_target",
			"entry_point_uid":     albUID,
			"hop_count":           int64(3),
			"via_uids":            []string{"lis-1", "tg-1"},
			"waf_posture":         "no_waf",
			"origin_bypass_risk":  true,
			"exposure_tier":       tier,
			"open_internet_ports": ports,
			"source_fact_id":      factID,
		}
	}

	assertCanonical := func(label, uid string, wantTier any, wantPorts []int64) {
		t.Helper()
		rows, err := runner.Run(ctx, `
MATCH (c:CloudResource {uid: $uid})
RETURN c.exposure_tier AS tier, c.open_internet_ports AS ports`,
			map[string]any{"uid": uid})
		if err != nil {
			t.Fatalf("%s: query %s: %v", label, uid, err)
		}
		if len(rows) != 1 {
			t.Fatalf("%s: expected 1 node for %s, got %+v", label, uid, rows)
		}
		if rows[0]["tier"] != wantTier {
			t.Fatalf("%s: exposure_tier = %#v, want %#v", label, rows[0]["tier"], wantTier)
		}
		if wantPorts == nil {
			if rows[0]["ports"] != nil {
				t.Fatalf("%s: open_internet_ports = %#v, want nil", label, rows[0]["ports"])
			}
			return
		}
		rawPorts, ok := rows[0]["ports"].([]any)
		if !ok {
			t.Fatalf("%s: open_internet_ports = %#v (type %T), want %v", label, rows[0]["ports"], rows[0]["ports"], wantPorts)
		}
		gotPorts := make([]int64, 0, len(rawPorts))
		for _, p := range rawPorts {
			gotPorts = append(gotPorts, p.(int64))
		}
		sort.Slice(gotPorts, func(i, j int) bool { return gotPorts[i] < gotPorts[j] })
		if !reflect.DeepEqual(gotPorts, wantPorts) {
			t.Fatalf("%s: sorted open_internet_ports = %v, want %v (raw=%v)", label, gotPorts, wantPorts, rawPorts)
		}
	}

	// Order 1: Direct first (PUBLIC-DIRECT+REACHABLE [22]), then Indirect (PUBLIC-VIA-LB+REACHABLE [443]).
	if err := directWriter.WriteEC2InternetExposureNodes(ctx, []map[string]any{
		directRow(nodeA, "PUBLIC-DIRECT+REACHABLE", []int64{22}, "f-dir-a1"),
	}, directScopeA, "gen-1", directSource); err != nil {
		t.Fatalf("WriteEC2InternetExposureNodes(nodeA) error = %v", err)
	}
	assertCanonical("order1/direct-only", nodeA, "PUBLIC-DIRECT+REACHABLE", []int64{22})

	if err := indirectWriter.WriteIndirectExposureNodes(ctx, []map[string]any{
		indirectRow(nodeA, "PUBLIC-VIA-LB+REACHABLE", []int64{443}, "f-ind-a1"),
	}, indirectScopeA, "gen-1", IndirectExposureEvidenceSource); err != nil {
		t.Fatalf("WriteIndirectExposureNodes(nodeA) error = %v", err)
	}
	assertCanonical("order1/direct+indirect", nodeA, "PUBLIC-DIRECT+REACHABLE", []int64{22, 443})

	// Retracting indirect leaves direct PUBLIC-DIRECT+REACHABLE + [22] intact.
	if err := indirectWriter.RetractScopeIndirectExposureNodes(ctx, []string{indirectScopeA}, "gen-1", IndirectExposureEvidenceSource); err != nil {
		t.Fatalf("RetractScopeIndirectExposureNodes(nodeA) error = %v", err)
	}
	assertCanonical("order1/after-indirect-retract", nodeA, "PUBLIC-DIRECT+REACHABLE", []int64{22})

	// Re-apply indirect, then retract direct -> leaves indirect PUBLIC-VIA-LB+REACHABLE + [443] intact.
	if err := indirectWriter.WriteIndirectExposureNodes(ctx, []map[string]any{
		indirectRow(nodeA, "PUBLIC-VIA-LB+REACHABLE", []int64{443}, "f-ind-a2"),
	}, indirectScopeA, "gen-2", IndirectExposureEvidenceSource); err != nil {
		t.Fatalf("WriteIndirectExposureNodes(nodeA gen-2) error = %v", err)
	}
	if err := directWriter.RetractEC2InternetExposureNodes(ctx, []string{directScopeA}, "gen-2", directSource); err != nil {
		t.Fatalf("RetractEC2InternetExposureNodes(nodeA) error = %v", err)
	}
	assertCanonical("order1/after-direct-retract", nodeA, "PUBLIC-VIA-LB+REACHABLE", []int64{443})

	// Retracting remaining indirect clears canonical exposure_tier and open_internet_ports to null.
	if err := indirectWriter.RetractIndirectExposureNodes(ctx, []string{indirectScopeA}, "gen-3", IndirectExposureEvidenceSource); err != nil {
		t.Fatalf("RetractIndirectExposureNodes(nodeA gen-3) error = %v", err)
	}
	assertCanonical("order1/after-both-retract", nodeA, nil, nil)

	// Order 2: Indirect first (PUBLIC-VIA-LB+REACHABLE [80, 443]), then Direct (PUBLIC-DIRECT+REACHABLE [22, 443]).
	if err := indirectWriter.WriteIndirectExposureNodes(ctx, []map[string]any{
		indirectRow(nodeB, "PUBLIC-VIA-LB+REACHABLE", []int64{80, 443}, "f-ind-b1"),
	}, indirectScopeB, "gen-1", IndirectExposureEvidenceSource); err != nil {
		t.Fatalf("WriteIndirectExposureNodes(nodeB) error = %v", err)
	}
	assertCanonical("order2/indirect-only", nodeB, "PUBLIC-VIA-LB+REACHABLE", []int64{80, 443})

	if err := directWriter.WriteEC2InternetExposureNodes(ctx, []map[string]any{
		directRow(nodeB, "PUBLIC-DIRECT+REACHABLE", []int64{22, 443}, "f-dir-b1"),
	}, directScopeB, "gen-1", directSource); err != nil {
		t.Fatalf("WriteEC2InternetExposureNodes(nodeB) error = %v", err)
	}
	// Overlapping port 443 must be deduplicated cleanly.
	assertCanonical("order2/indirect+direct", nodeB, "PUBLIC-DIRECT+REACHABLE", []int64{22, 80, 443})

	if err := directWriter.RetractEC2InternetExposureNodes(ctx, []string{directScopeB}, "gen-2", directSource); err != nil {
		t.Fatalf("RetractEC2InternetExposureNodes(nodeB) error = %v", err)
	}
	assertCanonical("order2/after-direct-retract", nodeB, "PUBLIC-VIA-LB+REACHABLE", []int64{80, 443})

	if err := indirectWriter.RetractScopeIndirectExposureNodes(ctx, []string{indirectScopeB}, "gen-2", IndirectExposureEvidenceSource); err != nil {
		t.Fatalf("RetractScopeIndirectExposureNodes(nodeB) error = %v", err)
	}
	assertCanonical("order2/after-both-retract", nodeB, nil, nil)
}
