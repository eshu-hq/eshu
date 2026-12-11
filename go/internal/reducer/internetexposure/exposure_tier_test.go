// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package internetexposure

import (
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

func boolPtr(v bool) *bool { return &v }

func TestExposureTierPrecedenceAndPortNormalization(t *testing.T) {
	t.Parallel()

	ordered := []ExposureTier{
		ExposureTierPublicDirectReachable,
		ExposureTierPublicViaLBReachable,
		ExposureTierPublicViaLB,
		ExposureTierPublicIPNotOpen,
		ExposureTierPrivate,
		ExposureTierUnusedInRuntime,
	}
	wantLiterals := []string{
		"PUBLIC-DIRECT+REACHABLE",
		"PUBLIC-VIA-LB+REACHABLE",
		"PUBLIC-VIA-LB",
		"PUBLIC-IP-NOT-OPEN",
		"PRIVATE",
		"UNUSED_IN_RUNTIME",
	}
	for i, tier := range ordered {
		if string(tier) != wantLiterals[i] {
			t.Fatalf("tier[%d] = %q, want %q", i, tier, wantLiterals[i])
		}
		if i > 0 {
			if ExposureTierRank(ordered[i-1]) <= ExposureTierRank(tier) {
				t.Fatalf("rank(%s)=%d must exceed rank(%s)=%d",
					ordered[i-1], ExposureTierRank(ordered[i-1]), tier, ExposureTierRank(tier))
			}
			if got := HigherExposureTier(tier, ordered[i-1]); got != ordered[i-1] {
				t.Fatalf("HigherExposureTier(%s, %s) = %s, want %s", tier, ordered[i-1], got, ordered[i-1])
			}
			if got := HigherExposureTier(ordered[i-1], tier); got != ordered[i-1] {
				t.Fatalf("HigherExposureTier(%s, %s) = %s, want %s", ordered[i-1], tier, got, ordered[i-1])
			}
		}
	}
	if ExposureTierRank(ExposureTier("UNKNOWN")) != 0 || ExposureTierRank("") != 0 {
		t.Fatalf("unknown exposure tier must rank 0")
	}

	gotPorts := NormalizeOpenInternetPorts([]int{443, 80, 443, 0, -1, 65536, 22, 8080, 22})
	wantPorts := []int{22, 80, 443, 8080}
	if !reflect.DeepEqual(gotPorts, wantPorts) {
		t.Fatalf("NormalizeOpenInternetPorts = %v, want %v", gotPorts, wantPorts)
	}
	emptyPorts := NormalizeOpenInternetPorts(nil)
	if emptyPorts == nil || len(emptyPorts) != 0 {
		t.Fatalf("NormalizeOpenInternetPorts(nil) = %#v, want non-nil empty slice", emptyPorts)
	}
}

func TestDeriveEC2ExposureTierCoversAllStatesAndAmbiguity(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		input     EC2ExposureTierInput
		wantTier  ExposureTier
		wantPorts []int
		wantAmbig bool
	}{
		{
			name: "public IP with open internet SG ports",
			input: EC2ExposureTierInput{
				PublicIPAssociated:      boolPtr(true),
				DirectInternetReachable: true,
				DirectOpenInternetPorts: []int{443, 22, 443},
			},
			wantTier:  ExposureTierPublicDirectReachable,
			wantPorts: []int{22, 443},
		},
		{
			name: "direct reachable outranks indirect LB and merges ports",
			input: EC2ExposureTierInput{
				PublicIPAssociated:      boolPtr(true),
				DirectInternetReachable: true,
				DirectOpenInternetPorts: []int{22},
				IndirectExposed:         true,
				IndirectReachablePorts:  []int{443, 80},
			},
			wantTier:  ExposureTierPublicDirectReachable,
			wantPorts: []int{22, 80, 443},
		},
		{
			name: "private EC2 behind internet-facing ALB with reachable port",
			input: EC2ExposureTierInput{
				PublicIPAssociated:     boolPtr(false),
				IndirectExposed:        true,
				IndirectReachablePorts: []int{443},
			},
			wantTier:  ExposureTierPublicViaLBReachable,
			wantPorts: []int{443},
		},
		{
			name: "private EC2 behind internet-facing LB with partial reachability proof",
			input: EC2ExposureTierInput{
				PublicIPAssociated:          boolPtr(false),
				IndirectExposed:             true,
				IndirectReachablePorts:      []int{443},
				IndirectReachabilityPartial: true,
			},
			wantTier:  ExposureTierPublicViaLB,
			wantPorts: []int{443},
		},
		{
			name: "public IP but SG denies internet ingress",
			input: EC2ExposureTierInput{
				PublicIPAssociated:         boolPtr(true),
				DirectIngressRulesObserved: true,
			},
			wantTier:  ExposureTierPublicIPNotOpen,
			wantPorts: []int{},
		},
		{
			name: "private EC2 without public IP or indirect exposure",
			input: EC2ExposureTierInput{
				PublicIPAssociated: boolPtr(false),
			},
			wantTier:  ExposureTierPrivate,
			wantPorts: []int{},
		},
		{
			name: "internal-only LB backend with unknown public IP fails closed as ambiguous",
			input: EC2ExposureTierInput{
				InternalOnlyLB: true,
			},
			wantTier:  "",
			wantPorts: []int{},
			wantAmbig: true,
		},
		{
			name: "internal-only LB backend with public IP true and no SG rules fails closed as ambiguous",
			input: EC2ExposureTierInput{
				PublicIPAssociated: boolPtr(true),
				InternalOnlyLB:     true,
			},
			wantTier:  "",
			wantPorts: []int{},
			wantAmbig: true,
		},
		{
			name: "internal-only LB backend with public IP false resolves to PRIVATE",
			input: EC2ExposureTierInput{
				PublicIPAssociated: boolPtr(false),
				InternalOnlyLB:     true,
			},
			wantTier:  ExposureTierPrivate,
			wantPorts: []int{},
		},
		{
			name: "public IP true but missing SG/rule evidence fails closed as ambiguous",
			input: EC2ExposureTierInput{
				PublicIPAssociated: boolPtr(true),
			},
			wantTier:  "",
			wantPorts: []int{},
			wantAmbig: true,
		},
		{
			name:      "completely missing posture fails closed as ambiguous",
			input:     EC2ExposureTierInput{},
			wantTier:  "",
			wantPorts: []int{},
			wantAmbig: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := DeriveEC2ExposureTier(tc.input)
			if got.Tier != tc.wantTier {
				t.Fatalf("Tier = %q, want %q", got.Tier, tc.wantTier)
			}
			if !reflect.DeepEqual(got.OpenInternetPorts, tc.wantPorts) {
				t.Fatalf("OpenInternetPorts = %v, want %v", got.OpenInternetPorts, tc.wantPorts)
			}
			if got.Ambiguous != tc.wantAmbig {
				t.Fatalf("Ambiguous = %v, want %v", got.Ambiguous, tc.wantAmbig)
			}
		})
	}
}

func TestExtractEC2InternetExposureRowsPopulatesExposureTierAndOpenPorts(t *testing.T) {
	t.Parallel()

	postures := []facts.Envelope{
		ec2ExposurePostureEnvelope("f-p-open", "i-open", map[string]any{"public_ip_associated": true}),
		ec2ExposurePostureEnvelope("f-p-closed", "i-closed", map[string]any{"public_ip_associated": true}),
		ec2ExposurePostureEnvelope("f-p-priv", "i-priv", map[string]any{"public_ip_associated": false}),
		ec2ExposurePostureEnvelope("f-p-unk", "i-unk", nil),
	}
	rels := []facts.Envelope{
		ec2ExposureRelationshipEnvelope("f-r1", "ec2_network_interface_attached_to_resource", "eni-open", "i-open", "aws_ec2_instance"),
		ec2ExposureRelationshipEnvelope("f-r2", "ec2_network_interface_uses_security_group", "eni-open", "sg-open", "aws_ec2_security_group"),
		ec2ExposureRelationshipEnvelope("f-r3", "ec2_network_interface_attached_to_resource", "eni-closed", "i-closed", "aws_ec2_instance"),
		ec2ExposureRelationshipEnvelope("f-r4", "ec2_network_interface_uses_security_group", "eni-closed", "sg-closed", "aws_ec2_security_group"),
	}
	rules := []facts.Envelope{
		ec2ExposureSecurityGroupRuleEnvelope("f-sg-443", "sg-open", "ingress", true),
		{
			FactID:   "f-sg-22",
			FactKind: cloud.AWSSecurityGroupRuleFactKind,
			Payload: map[string]any{
				"account_id":     ec2ExposureAccount,
				"region":         ec2ExposureRegion,
				"group_id":       "sg-open",
				"direction":      "ingress",
				"ip_protocol":    "tcp",
				"from_port":      int32(22),
				"to_port":        int32(22),
				"source_kind":    "cidr_ipv6",
				"source_value":   "::/0",
				"is_internet":    true,
				"service_kind":   "ec2",
				"collector_kind": "aws",
			},
		},
		ec2ExposureSecurityGroupRuleEnvelope("f-sg-priv", "sg-closed", "ingress", false),
	}

	rows, tally, _, err := ExtractEC2InternetExposureRows(postures, rels, rules)
	if err != nil {
		t.Fatalf("ExtractEC2InternetExposureRows() error = %v", err)
	}
	if tally.exposureTiers[string(ExposureTierPublicDirectReachable)] != 1 ||
		tally.exposureTiers[string(ExposureTierPublicIPNotOpen)] != 1 ||
		tally.exposureTiers[string(ExposureTierPrivate)] != 1 ||
		tally.exposureTiers[""] != 0 {
		t.Fatalf("exposureTiers tally = %v, want 1 each for PUBLIC-DIRECT+REACHABLE, PUBLIC-IP-NOT-OPEN, PRIVATE and 0 empty", tally.exposureTiers)
	}

	openRow := requireEC2InternetExposureRow(t, rows, ec2ExposureUID("i-open"))
	if got := openRow["exposure_tier"]; got != string(ExposureTierPublicDirectReachable) {
		t.Fatalf("i-open exposure_tier = %v, want %s", got, ExposureTierPublicDirectReachable)
	}
	if got := openRow["open_internet_ports"]; !reflect.DeepEqual(got, []int{22, 443}) {
		t.Fatalf("i-open open_internet_ports = %v, want [22 443]", got)
	}

	closedRow := requireEC2InternetExposureRow(t, rows, ec2ExposureUID("i-closed"))
	if got := closedRow["exposure_tier"]; got != string(ExposureTierPublicIPNotOpen) {
		t.Fatalf("i-closed exposure_tier = %v, want %s", got, ExposureTierPublicIPNotOpen)
	}
	if got := closedRow["open_internet_ports"]; !reflect.DeepEqual(got, []int{}) {
		t.Fatalf("i-closed open_internet_ports = %v, want []", got)
	}

	privRow := requireEC2InternetExposureRow(t, rows, ec2ExposureUID("i-priv"))
	if got := privRow["exposure_tier"]; got != string(ExposureTierPrivate) {
		t.Fatalf("i-priv exposure_tier = %v, want %s", got, ExposureTierPrivate)
	}
	unkRow := requireEC2InternetExposureRow(t, rows, ec2ExposureUID("i-unk"))
	if got := unkRow["exposure_tier"]; got != nil {
		t.Fatalf("i-unk exposure_tier = %#v, want nil (never empty string)", got)
	}
}
