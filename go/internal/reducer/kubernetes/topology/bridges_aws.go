// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"context"
	"maps"
	"net/netip"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	k8sstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/kubernetes"
)

// AWS resource types the bridges target.
const (
	awsEC2Instance      = "aws_ec2_instance"
	awsEBSVolume        = "aws_ec2_volume"
	awsEFSFileSystem    = "aws_efs_file_system"
	awsELBv2            = "aws_elbv2_load_balancer"
	awsELB              = "aws_elb_load_balancer"
	awsSecretsManager   = "aws_secretsmanager_secret" // #nosec G101 -- resource type name, not a credential
	awsSSMParameter     = "aws_ssm_parameter"
	ebsCSIDriver        = "ebs.csi.aws.com"
	efsCSIDriver        = "efs.csi.aws.com"
	awsProvider         = "aws"
	dualstackHostPrefix = "dualstack."
)

// bridgeAWSResourceTypes are the types matched by exact key. Load balancers
// are matched by normalized DNS name through LookupAWSLoadBalancers instead.
var bridgeAWSResourceTypes = []string{
	awsEC2Instance, awsEBSVolume, awsEFSFileSystem, awsSecretsManager, awsSSMParameter,
}

// awsCandidate is one active AWS resource a bridge may target.
type awsCandidate struct {
	uid, arn, resourceType, accountID, region string
}

// awsScope is one (account, region) pair.
type awsScope struct{ accountID, region string }

// awsIndex indexes the looked-up resources by exact key and by normalized
// load balancer DNS name.
type awsIndex struct {
	byKey    map[string][]awsCandidate
	byLBHost map[string][]awsCandidate
}

func (ix awsIndex) match(keys []string, scope *awsScope, types ...string) []awsCandidate {
	allowed := map[string]struct{}{}
	for _, t := range types {
		allowed[t] = struct{}{}
	}
	var out []awsCandidate
	for _, key := range keys {
		for _, c := range ix.byKey[key] {
			if _, ok := allowed[c.resourceType]; ok && inScope(c, scope) {
				out = append(out, c)
			}
		}
	}
	return out
}

func inScope(c awsCandidate, scope *awsScope) bool {
	return scope == nil || (c.accountID == scope.accountID && c.region == scope.region)
}

// distinctUIDs returns the sorted distinct uids of candidates.
func distinctUIDs(candidates []awsCandidate) []awsCandidate {
	seen := map[string]awsCandidate{}
	for _, c := range candidates {
		seen[c.uid] = c
	}
	out := make([]awsCandidate, 0, len(seen))
	for _, uid := range slices.Sorted(maps.Keys(seen)) {
		out = append(out, seen[uid])
	}
	return out
}

// normalizeLBHost is the one load balancer hostname fold the store's SQL
// pre-filter also applies.
var normalizeLBHost = k8sstore.NormalizeLoadBalancerHost

// resolveAWSBridges resolves the AWS-targeted bridges and returns each
// cluster's AWS scope for the bridges that resolve later.
func resolveAWSBridges(ctx context.Context, lookup CrossScopeLookup, snapshot Snapshot, set *bridgeSet) (map[string]*awsScope, error) {
	keys, hosts, crossplaneARNs := awsLookupKeys(snapshot), lbLookupHosts(snapshot), crossplaneAWSARNs(snapshot)
	if len(keys) == 0 && len(hosts) == 0 && len(crossplaneARNs) == 0 {
		return nil, nil
	}
	ix := awsIndex{byKey: map[string][]awsCandidate{}, byLBHost: map[string][]awsCandidate{}}
	if len(keys) > 0 {
		envelopes, err := lookup.LookupAWSResources(ctx, keys, bridgeAWSResourceTypes)
		if err != nil {
			return nil, lookupError("aws resources", err)
		}
		for _, env := range envelopes {
			if c, resourceKeys, ok := decodeAWSCandidate(env); ok {
				for _, key := range resourceKeys {
					ix.byKey[key] = append(ix.byKey[key], c)
				}
			}
		}
	}
	byARN := map[string][]awsCandidate{}
	if len(crossplaneARNs) > 0 {
		envelopes, err := lookup.LookupAWSResourcesByARN(ctx, crossplaneARNs)
		if err != nil {
			return nil, lookupError("aws resources by arn", err)
		}
		for _, env := range envelopes {
			if c, _, ok := decodeAWSCandidate(env); ok {
				if c.arn != "" {
					byARN[c.arn] = append(byARN[c.arn], c)
				}
			}
		}
	}
	if len(hosts) > 0 {
		byLBHost, err := lookupLoadBalancers(ctx, lookup, hosts)
		if err != nil {
			return nil, err
		}
		ix.byLBHost = byLBHost
	}
	scopes := resolveNodeBridges(snapshot, ix, set)
	resolvePVCBridges(snapshot, ix, scopes, set)
	resolveLoadBalancerBridges(snapshot, ix, scopes, set)
	resolveSecretBridges(snapshot, ix, scopes, set)
	resolveCrossplaneBridges(snapshot, byARN, scopes, set)
	return scopes, nil
}

// lookupLoadBalancers reads the ELBv2 and classic ELB resources whose DNS
// name equals one of hosts and indexes them by normalized DNS name.
func lookupLoadBalancers(ctx context.Context, lookup CrossScopeLookup, hosts []string) (map[string][]awsCandidate, error) {
	envelopes, err := lookup.LookupAWSLoadBalancers(ctx, hosts)
	if err != nil {
		return nil, lookupError("aws load balancers", err)
	}
	byLBHost := map[string][]awsCandidate{}
	for _, env := range envelopes {
		c, resourceKeys, ok := decodeAWSCandidate(env)
		if !ok {
			continue
		}
		switch c.resourceType {
		case awsELBv2, awsELB:
		default:
			continue
		}
		for _, key := range resourceKeys {
			if strings.Contains(key, ".") {
				host := normalizeLBHost(key)
				byLBHost[host] = append(byLBHost[host], c)
			}
		}
	}
	return byLBHost, nil
}

// decodeAWSCandidate decodes one aws_resource fact into a bridge candidate
// plus its exact keys (arn, resource_id, correlation anchors). A malformed
// target fact is owned by the AWS domain, which quarantines it; it is simply
// not a candidate here.
func decodeAWSCandidate(env facts.Envelope) (awsCandidate, []string, bool) {
	resource, err := schemadecode.DecodeAWSResource(env)
	if err != nil {
		return awsCandidate{}, nil, false
	}
	arn := strings.TrimSpace(deref(resource.ARN))
	resourceID := strings.TrimSpace(resource.ResourceID)
	if resourceID == "" {
		resourceID = arn
	}
	if resource.ResourceType == "" || resourceID == "" {
		return awsCandidate{}, nil, false
	}
	c := awsCandidate{
		uid:          payloadcore.CloudResourceUID(resource.AccountID, resource.Region, resource.ResourceType, resourceID),
		arn:          arn,
		resourceType: resource.ResourceType,
		accountID:    resource.AccountID,
		region:       resource.Region,
	}
	return c, sortedUnique(append([]string{arn, resource.ResourceID}, resource.CorrelationAnchors...)), true
}

// lbLookupHosts collects the normalized load balancer hostnames of every
// exposing object.
func lbLookupHosts(snapshot Snapshot) []string {
	var hosts []string
	for _, label := range []string{serviceLabel, ingressLabel, gatewayRouteLabel} {
		for _, row := range snapshot.Nodes[label] {
			hosts = append(hosts, lbHostnames(row)...)
		}
	}
	return sortedUnique(hosts)
}

// lbHostnames returns the sorted, distinct, normalized load balancer
// hostnames an object's status reports. A bare IP literal is dropped: an
// Envoy Gateway can report only its ClusterIP, and neither an AWS balancer
// DNS name nor a DNS alias target is ever an IP address (#12429).
func lbHostnames(row map[string]any) []string {
	var out []string
	for _, host := range rowStrings(row, "load_balancer_hostnames") {
		host = normalizeLBHost(host)
		if host == "" {
			continue
		}
		candidate := host
		if strings.HasPrefix(candidate, "[") && strings.HasSuffix(candidate, "]") {
			candidate = candidate[1 : len(candidate)-1]
		}
		if _, err := netip.ParseAddr(candidate); err == nil {
			continue
		}
		out = append(out, host)
	}
	return sortedUnique(out)
}

// awsLookupKeys collects every exact key the AWS bridges may match.
func awsLookupKeys(snapshot Snapshot) []string {
	var keys []string
	for _, row := range snapshot.Nodes[nodeLabel] {
		keys = append(keys, rowString(row, "instance_id"))
	}
	for _, row := range snapshot.Nodes[pvcLabel] {
		if key, _ := pvcVolumeKey(row); key != "" {
			keys = append(keys, key)
		}
	}
	for _, row := range snapshot.Nodes[externalSecretLabel] {
		for _, key := range rowStrings(row, "remote_keys") {
			keys = append(keys, remoteKeyVariants(key)...)
		}
	}
	return sortedUnique(keys)
}

// pvcVolumeKey returns the AWS volume key and resource type of a claim bound
// to an EBS or EFS CSI volume. EFS handles read fs-id[:path[:fsap-id]].
func pvcVolumeKey(row map[string]any) (string, string) {
	handle := rowString(row, "csi_volume_handle")
	switch rowString(row, "csi_driver") {
	case ebsCSIDriver:
		if strings.HasPrefix(handle, "vol-") {
			return handle, awsEBSVolume
		}
	case efsCSIDriver:
		fsID, _, _ := strings.Cut(handle, ":")
		if strings.HasPrefix(fsID, "fs-") {
			return fsID, awsEFSFileSystem
		}
	}
	return "", ""
}

// remoteKeyVariants returns the exact key plus the SSM leading-slash forms.
func remoteKeyVariants(key string) []string {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil
	}
	if strings.HasPrefix(key, "arn:") {
		return []string{key}
	}
	bare := strings.TrimLeft(key, "/")
	return sortedUnique([]string{key, bare, "/" + bare})
}

// resolveNodeBridges links each Node to its EC2 instance and returns the
// AWS scope of each cluster: the single (account, region) its matched
// instances agree on. A cluster whose instances disagree has no scope.
func resolveNodeBridges(snapshot Snapshot, ix awsIndex, set *bridgeSet) map[string]*awsScope {
	seen := map[string]map[awsScope]struct{}{}
	for _, row := range snapshot.Nodes[nodeLabel] {
		instanceID := rowString(row, "instance_id")
		if instanceID == "" {
			continue
		}
		var candidates []awsCandidate
		for _, c := range ix.match([]string{instanceID}, nil, awsEC2Instance) {
			if region := rowString(row, "region"); region == "" || region == c.region {
				candidates = append(candidates, c)
			}
		}
		switch matches := distinctUIDs(candidates); len(matches) {
		case 0:
			set.skip(skipUnresolved)
		case 1:
			cluster := rowString(row, "cluster_id")
			set.add(relBackedBy, nodeLabel, rowString(row, "uid"), cloudResourceLabel, matches[0].uid,
				resolutionEC2InstanceID, instanceID, optionalString(cluster))
			if seen[cluster] == nil {
				seen[cluster] = map[awsScope]struct{}{}
			}
			seen[cluster][awsScope{matches[0].accountID, matches[0].region}] = struct{}{}
		default:
			set.skip(skipAmbiguous)
		}
	}
	scopes := map[string]*awsScope{}
	for cluster, pairs := range seen {
		if len(pairs) != 1 {
			continue
		}
		for pair := range pairs {
			scopes[cluster] = &awsScope{pair.accountID, pair.region}
		}
	}
	return scopes
}

func resolvePVCBridges(snapshot Snapshot, ix awsIndex, scopes map[string]*awsScope, set *bridgeSet) {
	for _, row := range snapshot.Nodes[pvcLabel] {
		key, resourceType := pvcVolumeKey(row)
		if key == "" {
			continue
		}
		cluster := rowString(row, "cluster_id")
		method := resolutionEBSVolumeHandle
		if resourceType == awsEFSFileSystem {
			method = resolutionEFSVolumeHandle
		}
		addUnique(set, relBackedBy, pvcLabel, row, distinctUIDs(ix.match([]string{key}, scopes[cluster], resourceType)), method, key)
	}
}

func resolveLoadBalancerBridges(snapshot Snapshot, ix awsIndex, scopes map[string]*awsScope, set *bridgeSet) {
	for _, label := range []string{serviceLabel, ingressLabel, gatewayRouteLabel} {
		for _, row := range snapshot.Nodes[label] {
			scope := scopes[rowString(row, "cluster_id")]
			for _, host := range lbHostnames(row) {
				var candidates []awsCandidate
				for _, c := range ix.byLBHost[host] {
					if inScope(c, scope) {
						candidates = append(candidates, c)
					}
				}
				addUnique(set, relExposedVia, label, row, distinctUIDs(candidates), resolutionLoadBalancerHost, host)
			}
		}
	}
}

// resolveSecretBridges links ExternalSecret remote keys to Secrets Manager
// secrets or SSM parameters. Per the #12231 arbiter ruling (Q3): a non-aws
// provider is skipped, an aws provider may match by ARN or name, and an empty
// provider (every ESO ExternalSecret) may match by exact ARN only, since a
// bare name is equally valid in Vault, GCP, or Azure. The cluster's AWS scope
// must be known and the target must sit in it.
func resolveSecretBridges(snapshot Snapshot, ix awsIndex, scopes map[string]*awsScope, set *bridgeSet) {
	for _, row := range snapshot.Nodes[externalSecretLabel] {
		provider := strings.ToLower(rowString(row, "provider"))
		if provider != "" && provider != awsProvider {
			continue
		}
		scope := scopes[rowString(row, "cluster_id")]
		for _, key := range sortedUnique(rowStrings(row, "remote_keys")) {
			isARN := strings.HasPrefix(key, "arn:")
			if provider == "" && !isARN {
				continue
			}
			if scope == nil {
				set.skip(bridgeSkipClusterScopeUnknown)
				continue
			}
			var candidates []awsCandidate
			if isARN {
				candidates = ix.match([]string{key}, scope, awsSecretsManager, awsSSMParameter)
			} else {
				candidates = append(ix.match([]string{key}, scope, awsSecretsManager),
					ix.match(remoteKeyVariants(key), scope, awsSSMParameter)...)
			}
			addUnique(set, relReadsRemoteSecret, externalSecretLabel, row, distinctUIDs(candidates), resolutionExternalSecretKey, key)
		}
	}
}

// addUnique writes the bridge when exactly one target candidate remains.
func addUnique(set *bridgeSet, relType, label string, row map[string]any, matches []awsCandidate, method, matchKey string) {
	switch len(matches) {
	case 0:
		set.skip(skipUnresolved)
	case 1:
		set.add(relType, label, rowString(row, "uid"), cloudResourceLabel, matches[0].uid, method, matchKey,
			optionalString(rowString(row, "cluster_id")))
	default:
		set.skip(skipAmbiguous)
	}
}

func isStaticCrossplaneControlPlane(cr CrossplaneResourceIdentity) bool {
	return cr.Group == "pkg.crossplane.io" || cr.Resource == "providerconfigs"
}

func isAWSARN(value string) bool {
	return strings.HasPrefix(value, "arn:aws:") ||
		strings.HasPrefix(value, "arn:aws-cn:") ||
		strings.HasPrefix(value, "arn:aws-us-gov:")
}

// arnRegion returns the region segment (index 3) of an AWS ARN
// ("arn:partition:service:region:account:resource"). Global services such as
// IAM and S3 carry an empty region segment.
func arnRegion(arn string) string {
	parts := strings.SplitN(arn, ":", 6)
	if len(parts) < 5 {
		return ""
	}
	return strings.TrimSpace(parts[3])
}

func crossplaneAWSARNs(snapshot Snapshot) []string {
	var arns []string
	for _, cr := range snapshot.Bridge.CrossplaneResources {
		if isStaticCrossplaneControlPlane(cr) {
			continue
		}
		for _, anchor := range cr.CorrelationAnchors {
			if isAWSARN(anchor) {
				arns = append(arns, anchor)
			}
		}
	}
	return sortedUnique(arns)
}

func inCrossplaneAWSScope(c awsCandidate, arn string, scope *awsScope) bool {
	if scope == nil {
		return true
	}
	if c.accountID != scope.accountID {
		return false
	}
	if c.region == scope.region || c.region == "" || strings.EqualFold(c.region, "global") || arnRegion(arn) == "" {
		return true
	}
	return false
}

// resolveCrossplaneBridges links live dynamic KubernetesCrossplaneResource
// nodes to AWS CloudResource nodes strictly by exact AWS ARN anchors (#13461).
// Static Crossplane control-plane objects (pkg.crossplane.io and
// providerconfigs) are excluded.
func resolveCrossplaneBridges(snapshot Snapshot, byARN map[string][]awsCandidate, scopes map[string]*awsScope, set *bridgeSet) {
	for _, cr := range snapshot.Bridge.CrossplaneResources {
		if isStaticCrossplaneControlPlane(cr) {
			continue
		}
		scope := scopes[cr.ClusterID]
		for _, anchor := range sortedUnique(cr.CorrelationAnchors) {
			if !isAWSARN(anchor) {
				continue
			}
			var candidates []awsCandidate
			for _, c := range byARN[anchor] {
				if inCrossplaneAWSScope(c, anchor, scope) {
					candidates = append(candidates, c)
				}
			}
			switch matches := distinctUIDs(candidates); len(matches) {
			case 0:
				set.skip(skipUnresolved)
				set.crossplaneOutcome(skipUnresolved)
			case 1:
				set.add(relBackedBy, crossplaneResourceLabel, cr.UID, cloudResourceLabel, matches[0].uid,
					resolutionCrossplaneCorrelationAnchorARN, anchor, optionalString(cr.ClusterID))
				set.crossplaneOutcome(crossplaneOutcomeLinked)
			default:
				set.skip(skipAmbiguous)
				set.crossplaneOutcome(skipAmbiguous)
			}
		}
	}
}
