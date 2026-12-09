// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"testing"

	k8sstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/kubernetes"
)

func dnsRecord(uid, name, recordType, alias string, targets ...string) k8sstore.DNSRecordCandidate {
	return k8sstore.DNSRecordCandidate{
		RecordUID: uid, NormalizedName: name, RecordType: recordType, AliasTarget: alias, Targets: targets,
	}
}

func ingressRow(uid string, hosts, lbHosts []string) map[string]any {
	return map[string]any{"uid": uid, "cluster_id": "c1", "hostnames": hosts, "load_balancer_hostnames": lbHosts}
}

const lbHost = "k8s-app-1.us-east-1.elb.amazonaws.com"

func dnsBridges(t *testing.T, records []k8sstore.DNSRecordCandidate, rows ...map[string]any) Bridges {
	t.Helper()
	return resolve(t, &fakeLookup{dns: records}, snapshotWith(map[string][]map[string]any{ingressLabel: rows}))
}

func TestDNSAliasPairBindsOneEdgePerRecordType(t *testing.T) {
	t.Parallel()
	got := dnsBridges(t, []k8sstore.DNSRecordCandidate{
		dnsRecord("r-a", "api.example.com", "A", "dualstack."+lbHost+"."),
		dnsRecord("r-aaaa", "api.example.com", "AAAA", "dualstack."+lbHost),
		// external-dns ownership TXT twin: same name, never a bridge.
		dnsRecord("r-txt", "api.example.com", "TXT", "", `"heritage=external-dns"`),
	}, ingressRow("ing-1", []string{"API.example.com."}, []string{lbHost}))
	// Both paths reach each pair; one edge each, under the LB target method.
	assertBridges(t, got,
		wantBridge{relExposedVia, "ing-1", "r-a", resolutionDNSRecordLBTarget},
		wantBridge{relExposedVia, "ing-1", "r-aaaa", resolutionDNSRecordLBTarget},
	)
}

func TestDNSWeightedAndSplitHorizonSetsAreAmbiguousByHostname(t *testing.T) {
	t.Parallel()
	// Two A records share (name, type): weighted members or split-horizon
	// zones. Neither has a comparable target, so neither binds.
	got := dnsBridges(t, []k8sstore.DNSRecordCandidate{
		dnsRecord("r-public", "app.example.com", "A", "", "203.0.113.10"),
		dnsRecord("r-private", "app.example.com", "A", "", "10.0.0.10"),
	}, ingressRow("ing-1", []string{"app.example.com"}, nil))
	assertBridges(t, got)
	if got.Skipped[skipAmbiguous] != 1 {
		t.Errorf("skipped = %v, want one ambiguous (name, type) group", got.Skipped)
	}
}

func TestDNSTargetDisagreementDropsTheRecordFirst(t *testing.T) {
	t.Parallel()
	// The same host is served by another cluster's balancer and by a CNAME
	// to CloudFront: both disagree with this ingress, so no edge.
	got := dnsBridges(t, []k8sstore.DNSRecordCandidate{
		dnsRecord("r-other-cluster", "shop.example.com", "A", "other-lb.us-west-2.elb.amazonaws.com"),
		dnsRecord("r-cdn", "shop.example.com", "CNAME", "", "d111.cloudfront.net."),
	}, ingressRow("ing-1", []string{"shop.example.com"}, []string{lbHost}))
	assertBridges(t, got)
	// After the disagreeing weighted member is dropped, the agreeing one binds.
	got = dnsBridges(t, []k8sstore.DNSRecordCandidate{
		dnsRecord("r-ours", "shop.example.com", "CNAME", "", lbHost+"."),
		dnsRecord("r-theirs", "shop.example.com", "CNAME", "", "other-lb.elb.amazonaws.com"),
	}, ingressRow("ing-1", []string{"shop.example.com"}, []string{lbHost}))
	assertBridges(t, got, wantBridge{relExposedVia, "ing-1", "r-ours", resolutionDNSRecordHostname})
}

func TestDNSHostnameOnlyMatchNeedsOneClaimant(t *testing.T) {
	t.Parallel()
	records := []k8sstore.DNSRecordCandidate{dnsRecord("r-1", "docs.example.com", "A", "", "198.51.100.7")}
	got := dnsBridges(t, records, ingressRow("ing-1", []string{"docs.example.com"}, nil))
	assertBridges(t, got, wantBridge{relExposedVia, "ing-1", "r-1", resolutionDNSRecordHostname})

	got = dnsBridges(t, records,
		ingressRow("ing-1", []string{"docs.example.com"}, nil),
		ingressRow("ing-2", []string{"docs.example.com"}, nil))
	assertBridges(t, got)
	if got.Skipped[skipAmbiguous] != 2 {
		t.Errorf("skipped = %v, want both claimants ambiguous", got.Skipped)
	}
}

func TestDNSSharedBalancerBindsNothingByTarget(t *testing.T) {
	t.Parallel()
	// An ingress group shares one ALB. A record pointing at it singles out no
	// object by target, and neither ingress claims its name.
	got := dnsBridges(t, []k8sstore.DNSRecordCandidate{
		dnsRecord("r-group", "group.example.com", "A", lbHost),
	}, ingressRow("ing-1", []string{"one.example.com"}, []string{lbHost}),
		ingressRow("ing-2", []string{"two.example.com"}, []string{lbHost}))
	assertBridges(t, got)
	if got.Skipped[skipAmbiguous] != 1 {
		t.Errorf("skipped = %v, want the shared-balancer record ambiguous", got.Skipped)
	}
	// A hostname match still singles one ingress out of the group.
	got = dnsBridges(t, []k8sstore.DNSRecordCandidate{
		dnsRecord("r-one", "one.example.com", "A", lbHost),
	}, ingressRow("ing-1", []string{"one.example.com"}, []string{lbHost}),
		ingressRow("ing-2", []string{"two.example.com"}, []string{lbHost}))
	assertBridges(t, got, wantBridge{relExposedVia, "ing-1", "r-one", resolutionDNSRecordHostname})
}

func TestDNSWildcardHostsAreNeverExpanded(t *testing.T) {
	t.Parallel()
	got := dnsBridges(t, []k8sstore.DNSRecordCandidate{
		dnsRecord("r-1", "a.example.com", "A", "", "198.51.100.7"),
	}, ingressRow("ing-1", []string{"*.example.com"}, nil))
	assertBridges(t, got)
}

func TestDNSLBTargetUpgradeAlsoMovesTheMatchKey(t *testing.T) {
	t.Parallel()
	// Path (a) records the pair first under the hostname; path (b) then
	// upgrades the method, and the provenance key must follow it.
	got := dnsBridges(t, []k8sstore.DNSRecordCandidate{
		dnsRecord("r-a", "api.example.com", "A", "dualstack."+lbHost+"."),
	}, ingressRow("ing-1", []string{"api.example.com"}, []string{lbHost}))
	assertBridges(t, got, wantBridge{relExposedVia, "ing-1", "r-a", resolutionDNSRecordLBTarget})
	if key := rowString(got.Rows[0], "match_key"); key != lbHost {
		t.Errorf("match_key = %q, want the load balancer target %q", key, lbHost)
	}
}

func TestDNSRecordTypeCaseDoesNotSplitAnAmbiguousGroup(t *testing.T) {
	t.Parallel()
	// The allow-list admits "a" and "A" alike; grouping must too, so two
	// address records under one name stay one ambiguous (name, type) group.
	got := dnsBridges(t, []k8sstore.DNSRecordCandidate{
		dnsRecord("r-lower", "app.example.com", "a", "", "203.0.113.10"),
		dnsRecord("r-upper", "app.example.com", "A", "", "10.0.0.10"),
	}, ingressRow("ing-1", []string{"app.example.com"}, nil))
	assertBridges(t, got)
	if got.Skipped[skipAmbiguous] != 1 {
		t.Errorf("skipped = %v, want one ambiguous A group", got.Skipped)
	}
	// Positive control: one record, lowercase type, still binds.
	got = dnsBridges(t, []k8sstore.DNSRecordCandidate{
		dnsRecord("r-lower", "app.example.com", "a", "", "203.0.113.10"),
	}, ingressRow("ing-1", []string{"app.example.com"}, nil))
	assertBridges(t, got, wantBridge{relExposedVia, "ing-1", "r-lower", resolutionDNSRecordHostname})
}
