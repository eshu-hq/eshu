// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"context"
	"strings"

	k8sstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/kubernetes"
)

// bridgeDNSRecordTypes are the only record types a hostname bridges to. The
// allow-list keeps external-dns ownership TXT records, which share the host
// name, from becoming false EXPOSED_VIA edges (#12231 arbiter ruling Q1).
var bridgeDNSRecordTypes = []string{"A", "AAAA", "CNAME"}

// exposer is one live object that may be exposed by DNS.
type exposer struct {
	label, uid, cluster string
	hostnames, lbHosts  map[string]struct{}
}

// resolveDNSBridges links Ingress, GatewayRoute, and Service objects to DNS
// records under the #12231 arbiter ruling (Q1):
//
//   - Path (a), hostname: records named exactly like an object hostname are
//     grouped per record type. When the object has load balancer hostnames
//     and the record has an alias or CNAME target, a record whose target
//     disagrees is dropped first; then exactly one record must remain. A
//     record with no comparable target binds only when exactly one live
//     object claims that hostname.
//   - Path (b), load balancer target: a record whose normalized alias target
//     equals the load balancer hostname of exactly one live object binds to
//     that object. A shared load balancer (ingress group) binds nothing here.
//
// Both paths reaching one pair keep one edge, method dns_record_lb_target.
// Matching is exact string equality; wildcard hosts are never expanded.
func resolveDNSBridges(ctx context.Context, lookup CrossScopeLookup, snapshot Snapshot, set *bridgeSet) error {
	exposers, hostClaims, lbClaims := collectExposers(snapshot)
	var names, aliases []string
	for host := range hostClaims {
		names = append(names, host)
	}
	for host := range lbClaims {
		aliases = append(aliases, host, dualstackHostPrefix+host)
	}
	if len(names) == 0 && len(aliases) == 0 {
		return nil
	}
	records, err := lookup.LookupDNSRecords(ctx, sortedUnique(names), sortedUnique(aliases), bridgeDNSRecordTypes)
	if err != nil {
		return lookupError("dns records", err)
	}
	allowed := map[string]struct{}{}
	for _, recordType := range bridgeDNSRecordTypes {
		allowed[recordType] = struct{}{}
	}
	byName := map[string][]k8sstore.DNSRecordCandidate{}
	kept := records[:0:0]
	for _, record := range records {
		if _, ok := allowed[strings.ToUpper(record.RecordType)]; !ok {
			continue
		}
		kept = append(kept, record)
		byName[record.NormalizedName] = append(byName[record.NormalizedName], record)
	}
	records = kept
	for _, obj := range exposers {
		for _, host := range sortedKeys(obj.hostnames) {
			resolveHostnamePath(obj, host, byName[host], len(hostClaims[host]), set)
		}
	}
	for _, record := range records {
		if record.AliasTarget == "" {
			continue
		}
		owners := lbClaims[normalizeLBHost(record.AliasTarget)]
		switch len(owners) {
		case 0:
		case 1:
			obj := owners[0]
			set.add(relExposedVia, obj.label, obj.uid, dnsRecordLabel, record.RecordUID,
				resolutionDNSRecordLBTarget, normalizeLBHost(record.AliasTarget), optionalString(obj.cluster))
		default:
			set.skip(skipAmbiguous)
		}
	}
	return nil
}

func resolveHostnamePath(obj *exposer, host string, records []k8sstore.DNSRecordCandidate, claimants int, set *bridgeSet) {
	if len(records) == 0 {
		set.skip(skipUnresolved)
		return
	}
	byType := map[string][]k8sstore.DNSRecordCandidate{}
	for _, record := range records {
		recordType := strings.ToUpper(record.RecordType)
		byType[recordType] = append(byType[recordType], record)
	}
	for _, recordType := range sortedKeys(byType) {
		var kept []k8sstore.DNSRecordCandidate
		hostnameOnly := false
		for _, record := range byType[recordType] {
			targets := comparableTargets(record)
			if len(obj.lbHosts) > 0 && len(targets) > 0 {
				if intersects(obj.lbHosts, targets) {
					kept = append(kept, record)
				}
				continue
			}
			kept = append(kept, record)
			hostnameOnly = true
		}
		switch {
		case len(kept) == 0:
			set.skip(skipUnresolved)
		case len(kept) > 1:
			set.skip(skipAmbiguous)
		case hostnameOnly && claimants != 1:
			set.skip(skipAmbiguous)
		default:
			set.add(relExposedVia, obj.label, obj.uid, dnsRecordLabel, kept[0].RecordUID,
				resolutionDNSRecordHostname, host, optionalString(obj.cluster))
		}
	}
}

// comparableTargets returns the normalized alias target and CNAME targets a
// record points at, or nothing for an address record.
func comparableTargets(record k8sstore.DNSRecordCandidate) map[string]struct{} {
	out := map[string]struct{}{}
	if record.AliasTarget != "" {
		out[normalizeLBHost(record.AliasTarget)] = struct{}{}
	}
	if strings.EqualFold(record.RecordType, "CNAME") {
		for _, target := range record.Targets {
			if host := normalizeLBHost(target); host != "" {
				out[host] = struct{}{}
			}
		}
	}
	return out
}

func intersects(a, b map[string]struct{}) bool {
	for key := range a {
		if _, ok := b[key]; ok {
			return true
		}
	}
	return false
}

// collectExposers returns every exposing object plus, per normalized
// hostname and per normalized load balancer hostname, the objects claiming
// it. Wildcard hostnames are dropped: matching is exact, never expanded.
func collectExposers(snapshot Snapshot) ([]*exposer, map[string][]*exposer, map[string][]*exposer) {
	var exposers []*exposer
	hostClaims := map[string][]*exposer{}
	lbClaims := map[string][]*exposer{}
	for _, label := range []string{gatewayRouteLabel, ingressLabel, serviceLabel} {
		for _, row := range snapshot.Nodes[label] {
			obj := &exposer{
				label: label, uid: rowString(row, "uid"), cluster: rowString(row, "cluster_id"),
				hostnames: map[string]struct{}{}, lbHosts: map[string]struct{}{},
			}
			for _, host := range rowStrings(row, "hostnames") {
				if host = k8sstore.NormalizeHostname(host); host != "" && !strings.HasPrefix(host, "*") {
					obj.hostnames[host] = struct{}{}
				}
			}
			for _, host := range rowStrings(row, "load_balancer_hostnames") {
				if host = normalizeLBHost(host); host != "" {
					obj.lbHosts[host] = struct{}{}
				}
			}
			if len(obj.hostnames) == 0 && len(obj.lbHosts) == 0 {
				continue
			}
			exposers = append(exposers, obj)
			for host := range obj.hostnames {
				hostClaims[host] = append(hostClaims[host], obj)
			}
			for host := range obj.lbHosts {
				lbClaims[host] = append(lbClaims[host], obj)
			}
		}
	}
	return exposers, hostClaims, lbClaims
}
