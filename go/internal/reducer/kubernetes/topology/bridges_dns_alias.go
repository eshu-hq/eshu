// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"context"
	"sort"

	k8sstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/kubernetes"
)

// aliasClaim is one gateway route and the balancer DNS name its bound
// records agree on.
type aliasClaim struct {
	route *exposer
	host  string
}

// resolveDNSAliasBalancerBridges links a gateway route that reports no load
// balancer hostname of its own (an Envoy Gateway reporting only its
// ClusterIP) to the AWS balancer its DNS records alias (#12429). Every record
// path (a) bound to the route must carry an alias target, and they must all
// name one balancer; any disagreement is ambiguous. DNS is indirect
// evidence, so unlike a status hostname the cluster's AWS scope must be
// known (cluster_scope_unknown otherwise), and exactly one ELBv2 or classic
// ELB in that scope must carry the name. It runs after the DNS bridges and
// before any write, so a failed lookup still changes nothing.
func resolveDNSAliasBalancerBridges(ctx context.Context, lookup CrossScopeLookup, routeBound map[*exposer][]k8sstore.DNSRecordCandidate, scopes map[string]*awsScope, set *bridgeSet) error {
	routes := make([]*exposer, 0, len(routeBound))
	for route := range routeBound {
		routes = append(routes, route)
	}
	sort.Slice(routes, func(i, j int) bool { return routes[i].uid < routes[j].uid })
	var claims []aliasClaim
	var hosts []string
	for _, route := range routes {
		host, ok := agreedAliasTarget(routeBound[route])
		switch {
		case !ok:
			set.skip(skipAmbiguous)
		case host == "":
			// No bound record is an alias: there is no balancer reference.
		case scopes[route.cluster] == nil:
			set.skip(bridgeSkipClusterScopeUnknown)
		default:
			claims = append(claims, aliasClaim{route: route, host: host})
			hosts = append(hosts, host)
		}
	}
	if len(claims) == 0 {
		return nil
	}
	byLBHost, err := lookupLoadBalancers(ctx, lookup, sortedUnique(hosts))
	if err != nil {
		return err
	}
	for _, claim := range claims {
		scope := scopes[claim.route.cluster]
		var candidates []awsCandidate
		for _, c := range byLBHost[claim.host] {
			if inScope(c, scope) {
				candidates = append(candidates, c)
			}
		}
		row := map[string]any{"uid": claim.route.uid, "cluster_id": claim.route.cluster}
		addUnique(set, relExposedVia, gatewayRouteLabel, row, distinctUIDs(candidates), resolutionDNSAliasLoadBalancerHost, claim.host)
	}
	return nil
}

// agreedAliasTarget returns the one normalized alias target every record
// carries. It returns "" and true when no record is an alias, and false when
// the records name different targets or only some of them are aliases.
func agreedAliasTarget(records []k8sstore.DNSRecordCandidate) (string, bool) {
	agreed, missing := "", false
	for _, record := range records {
		target := normalizedDNSTarget(record.AliasTarget)
		if target == "" {
			missing = true
			continue
		}
		if agreed != "" && target != agreed {
			return "", false
		}
		agreed = target
	}
	if agreed != "" && missing {
		return "", false
	}
	return agreed, true
}
