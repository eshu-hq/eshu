// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	k8sstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/kubernetes"
)

const nlbARN = "arn:aws:elasticloadbalancing:us-east-1:111111111111:loadbalancer/net/gw-internal/0123456789"

func nlbResource(account, arn, dnsName string) facts.Envelope {
	return awsResource(account, testRegion, awsELBv2, arn, arn, arn, dnsName)
}

// aliasSnapshot is one cluster with a matched EC2 node (so its AWS scope is
// known) plus the given gateway routes.
func aliasSnapshot(routes ...map[string]any) Snapshot {
	return snapshotWith(map[string][]map[string]any{
		nodeLabel:         {k8sNode("n1", "i-1", testRegion)},
		gatewayRouteLabel: routes,
	})
}

func ec2Node() facts.Envelope {
	return awsResource(testAccount, testRegion, awsEC2Instance, "i-1", "", "i-1")
}

func cloudBridges(got Bridges) []map[string]any {
	var out []map[string]any
	for _, row := range got.Rows {
		if rowString(row, "target_label") == cloudResourceLabel && rowString(row, "relationship_type") == relExposedVia {
			out = append(out, row)
		}
	}
	return out
}

// TestDNSAliasBindsIPOnlyGatewayRouteToItsBalancer is the #12429 staging
// shape: an IP-only Envoy Gateway route has no balancer hostname of its own,
// but every DNS record its hostname binds aliases one NLB in the cluster's
// AWS scope, so the route is EXPOSED_VIA that NLB.
func TestDNSAliasBindsIPOnlyGatewayRouteToItsBalancer(t *testing.T) {
	t.Parallel()
	lookup := &fakeLookup{
		aws: []facts.Envelope{ec2Node(), nlbResource(testAccount, nlbARN, "GW-Internal-0123456789.elb.us-east-1.amazonaws.com")},
		dns: splitHorizon("api.example.com", nlbHost),
	}
	got := resolve(t, lookup, aliasSnapshot(routeRow("route-1", []string{"api.example.com"}, []string{"172.20.146.102"})))
	lb := cloudBridges(got)
	if len(lb) != 1 {
		t.Fatalf("cloud bridges = %v, want one route EXPOSED_VIA the NLB", lb)
	}
	row := lb[0]
	if rowString(row, "source_uid") != "route-1" || rowString(row, "source_label") != gatewayRouteLabel ||
		rowString(row, "target_key") != uidOf(testAccount, testRegion, awsELBv2, nlbARN) ||
		rowString(row, "resolution_method") != resolutionDNSAliasLoadBalancerHost ||
		rowString(row, "match_key") != nlbHost {
		t.Errorf("bridge = %v, want route-1 -> NLB via %s keyed %s", row, resolutionDNSAliasLoadBalancerHost, nlbHost)
	}
	if len(lookup.lbHosts) != 1 || lookup.lbHosts[0] != nlbHost {
		t.Errorf("load balancer lookup hosts = %v, want only the agreed alias %s", lookup.lbHosts, nlbHost)
	}
}

func TestDNSAliasBalancerBridgeFailsClosed(t *testing.T) {
	t.Parallel()
	ipOnly := routeRow("route-1", []string{"api.example.com"}, []string{"172.20.146.102"})
	otherARN := "arn:aws:elasticloadbalancing:us-east-1:111111111111:loadbalancer/net/gw-twin/99"
	for name, tc := range map[string]struct {
		aws      []facts.Envelope
		dns      []k8sstore.DNSRecordCandidate
		snapshot Snapshot
		skip     string
	}{
		"no cluster AWS scope": {
			aws:      []facts.Envelope{nlbResource(testAccount, nlbARN, nlbHost)},
			dns:      splitHorizon("api.example.com", nlbHost),
			snapshot: snapshotWith(map[string][]map[string]any{gatewayRouteLabel: {ipOnly}}),
			skip:     bridgeSkipClusterScopeUnknown,
		},
		"two in-scope balancers share the alias": {
			aws:      []facts.Envelope{ec2Node(), nlbResource(testAccount, nlbARN, nlbHost), nlbResource(testAccount, otherARN, nlbHost)},
			dns:      splitHorizon("api.example.com", nlbHost),
			snapshot: aliasSnapshot(ipOnly),
			skip:     skipAmbiguous,
		},
		"balancer in another account": {
			aws:      []facts.Envelope{ec2Node(), nlbResource("222222222222", nlbARN, nlbHost)},
			dns:      splitHorizon("api.example.com", nlbHost),
			snapshot: aliasSnapshot(ipOnly),
			skip:     skipUnresolved,
		},
		"hostnames alias different balancers": {
			aws: []facts.Envelope{ec2Node(), nlbResource(testAccount, nlbARN, nlbHost)},
			dns: []k8sstore.DNSRecordCandidate{
				dnsRecord("r-api", "api.example.com", "A", nlbHost),
				dnsRecord("r-www", "www.example.com", "A", "other-nlb.elb.us-east-1.amazonaws.com"),
			},
			snapshot: aliasSnapshot(routeRow("route-1", []string{"api.example.com", "www.example.com"}, nil)),
			skip:     skipAmbiguous,
		},
		"a bound record has no alias target": {
			aws: []facts.Envelope{ec2Node(), nlbResource(testAccount, nlbARN, nlbHost)},
			dns: []k8sstore.DNSRecordCandidate{
				dnsRecord("r-api", "api.example.com", "A", nlbHost),
				dnsRecord("r-www", "www.example.com", "CNAME", "", nlbHost),
			},
			snapshot: aliasSnapshot(routeRow("route-1", []string{"api.example.com", "www.example.com"}, nil)),
			skip:     skipAmbiguous,
		},
	} {
		got := resolve(t, &fakeLookup{aws: tc.aws, dns: tc.dns}, tc.snapshot)
		if lb := cloudBridges(got); len(lb) != 0 {
			t.Errorf("%s: cloud bridges = %v, want none", name, lb)
		}
		if got.Skipped[tc.skip] == 0 {
			t.Errorf("%s: skipped = %v, want a %s skip", name, got.Skipped, tc.skip)
		}
	}
}

func TestDNSAliasBalancerBridgeIgnoresAmbiguousOrOwnBalancerRoutes(t *testing.T) {
	t.Parallel()
	aws := []facts.Envelope{ec2Node(), nlbResource(testAccount, nlbARN, nlbHost)}
	// Two claimants bind no DNS record, so neither inherits a balancer.
	got := resolve(t, &fakeLookup{aws: aws, dns: splitHorizon("api.example.com", nlbHost)}, aliasSnapshot(
		routeRow("route-1", []string{"api.example.com"}, []string{"172.20.146.102"}),
		routeRow("route-2", []string{"api.example.com"}, nil),
	))
	if lb := cloudBridges(got); len(lb) != 0 {
		t.Errorf("multi-claimant cloud bridges = %v, want none", lb)
	}
	// A route with its own balancer hostname binds through it, not DNS.
	got = resolve(t, &fakeLookup{aws: aws, dns: splitHorizon("api.example.com", nlbHost)}, aliasSnapshot(
		routeRow("route-1", []string{"api.example.com"}, []string{nlbHost}),
	))
	lb := cloudBridges(got)
	if len(lb) != 1 || rowString(lb[0], "resolution_method") != resolutionLoadBalancerHost {
		t.Errorf("own-balancer cloud bridges = %v, want one %s bridge", lb, resolutionLoadBalancerHost)
	}
}

func TestIPLiteralBalancerAddressesAreNeverLookedUp(t *testing.T) {
	t.Parallel()
	lookup := &fakeLookup{aws: []facts.Envelope{ec2Node()}}
	got := resolve(t, lookup, snapshotWith(map[string][]map[string]any{
		nodeLabel:    {k8sNode("n1", "i-1", testRegion)},
		serviceLabel: {{"uid": "svc-1", "cluster_id": "c1", "load_balancer_hostnames": []string{"10.0.0.5", "2600:1f18::1"}}},
	}))
	if len(lookup.lbHosts) != 0 {
		t.Errorf("load balancer lookup hosts = %v, want no IP literal", lookup.lbHosts)
	}
	if got.Skipped[skipUnresolved] != 0 {
		t.Errorf("skipped = %v, want IP addresses not counted as unresolved balancers", got.Skipped)
	}
}

// TestDNSAliasBalancerLookupErrorFailsBeforeAnyBridge pins that a failed
// alias balancer read returns before any row: a swallowed error would drop
// the route's balancer edge from the desired set and retract it.
func TestDNSAliasBalancerLookupErrorFailsBeforeAnyBridge(t *testing.T) {
	t.Parallel()
	cause := errors.New("load balancer read failed")
	lookup := &fakeLookup{aws: []facts.Envelope{ec2Node()}, dns: splitHorizon("api.example.com", nlbHost), lbErr: cause}
	// The IP-only route makes the alias step the only balancer reader.
	got, err := ResolveBridges(t.Context(), lookup, aliasSnapshot(routeRow("route-1", []string{"api.example.com"}, []string{"172.20.146.102"})))
	if !errors.Is(err, cause) || len(got.Rows) != 0 {
		t.Fatalf("ResolveBridges() = %v, %v; want no rows and the wrapped lookup cause", got.Rows, err)
	}
}

func TestDNSAliasBalancerBridgeIsOrderIndependent(t *testing.T) {
	t.Parallel()
	aws := []facts.Envelope{ec2Node(), nlbResource(testAccount, nlbARN, nlbHost)}
	records := splitHorizon("api.example.com", nlbHost)
	routes := []map[string]any{
		routeRow("route-1", []string{"api.example.com"}, []string{"172.20.146.102"}),
		routeRow("route-2", []string{"www.example.com"}, nil),
	}
	records = append(records, dnsRecord("r-www", "www.example.com", "A", nlbHost))
	forward := resolve(t, &fakeLookup{aws: aws, dns: records}, aliasSnapshot(routes...))
	reversedRecords, reversedRoutes := slices.Clone(records), slices.Clone(routes)
	slices.Reverse(reversedRecords)
	slices.Reverse(reversedRoutes)
	backward := resolve(t, &fakeLookup{aws: aws, dns: reversedRecords}, aliasSnapshot(reversedRoutes...))
	if len(cloudBridges(forward)) != 2 {
		t.Fatalf("cloud bridges = %v, want both routes EXPOSED_VIA the NLB", cloudBridges(forward))
	}
	if !reflect.DeepEqual(forward, backward) {
		t.Errorf("reversed input changed the bridges:\nforward  %v\nbackward %v", forward, backward)
	}
}

func TestIPLiteralBalancerAddressesDropBracketedIPv6AndTrailingDot(t *testing.T) {
	t.Parallel()
	row := routeRow("route-ipv6", []string{"api.example.com"}, []string{
		"[::1]",
		"[::1].",
		"dualstack.[::1]",
		"[2600:1f18::1]",
		"172.20.146.102.",
		"dualstack.172.20.146.102",
	})
	if got := lbHostnames(row); len(got) != 0 {
		t.Fatalf("lbHostnames() = %v, want empty for bracketed IPv6 and trailing-dot IPv4", got)
	}
	// A half-bracketed value is not a valid bracketed IPv6 literal and must
	// not be stripped into a parseable IP address.
	unmatched := routeRow("route-unmatched", []string{"api.example.com"}, []string{"[::1"})
	if got := lbHostnames(unmatched); len(got) != 1 || got[0] != "[::1" {
		t.Fatalf("lbHostnames(unmatched) = %v, want [[::1]", got)
	}
}

func TestDNSAliasBalancerBridgeSkipsNonGatewayRoutesAndRoutesWithOwnLB(t *testing.T) {
	t.Parallel()
	classicARN := "arn:aws:elasticloadbalancing:us-east-1:111111111111:loadbalancer/classic"
	classicELB := awsResource(testAccount, testRegion, awsELB, classicARN, classicARN, classicARN, nlbHost)
	malformed := facts.Envelope{FactID: "bad-aws", FactKind: "aws_resource", Payload: map[string]any{"resource_type": 123}}
	aws := []facts.Envelope{ec2Node(), classicELB, malformed}

	// An Ingress without an own LB must NOT receive a dns_alias_load_balancer_hostname
	// bridge; only IP-only GatewayRoutes qualify.
	ingSnap := snapshotWith(map[string][]map[string]any{
		nodeLabel:    {k8sNode("n1", "i-1", testRegion)},
		ingressLabel: {ingressRow("ing-1", []string{"ing.example.com"}, nil)},
	})
	ingGot := resolve(t, &fakeLookup{aws: aws, dns: splitHorizon("ing.example.com", nlbHost)}, ingSnap)
	if got := cloudBridges(ingGot); len(got) != 0 {
		t.Fatalf("cloud bridges on Ingress = %v, want none (DNS alias LB bridge is GatewayRoute-only)", got)
	}

	// A GatewayRoute that already reports its own LB hostname must bridge only
	// via load_balancer_hostname and never trigger a second DNS-alias LB bridge.
	ownLBGot := resolve(t, &fakeLookup{aws: aws, dns: splitHorizon("gw.example.com", nlbHost)}, aliasSnapshot(
		routeRow("gw-own", []string{"gw.example.com"}, []string{nlbHost}),
	))
	ownCloud := cloudBridges(ownLBGot)
	if len(ownCloud) != 1 || ownCloud[0]["resolution_method"] != resolutionLoadBalancerHost {
		t.Fatalf("own-LB GatewayRoute cloud bridges = %v, want single %s bridge", ownCloud, resolutionLoadBalancerHost)
	}

	// An IP-only GatewayRoute aliasing a classic ELB (with malformed & EC2 rows
	// also returned) binds only the classic ELB.
	classicGot := resolve(t, &fakeLookup{aws: aws, dns: splitHorizon("classic.example.com", nlbHost)}, aliasSnapshot(
		routeRow("gw-classic", []string{"classic.example.com"}, []string{"172.20.146.102"}),
	))
	classicCloud := cloudBridges(classicGot)
	if len(classicCloud) != 1 || classicCloud[0]["resolution_method"] != resolutionDNSAliasLoadBalancerHost {
		t.Fatalf("classic ELB cloud bridges = %v, want single %s bridge", classicCloud, resolutionDNSAliasLoadBalancerHost)
	}
}
