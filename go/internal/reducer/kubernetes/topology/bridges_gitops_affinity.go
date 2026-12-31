// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"maps"
	"net/url"
	"slices"
	"strings"

	environment "github.com/eshu-hq/eshu/go/internal/env/model"
	"github.com/eshu-hq/eshu/go/internal/reducer/kubernetes/objects"
)

// clusterIDFromDestinationName normalizes an Argo CD spec.destination.name
// value into its cluster name, extracting the suffix after ":cluster/" when
// the destination is an EKS cluster ARN.
func clusterIDFromDestinationName(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.EqualFold(trimmed, "in-cluster") {
		return ""
	}
	if idx := strings.LastIndex(trimmed, ":cluster/"); idx >= 0 {
		return strings.TrimSpace(trimmed[idx+len(":cluster/"):])
	}
	return trimmed
}

func normalizeServerURL(raw string) string {
	return strings.TrimRight(strings.ToLower(strings.TrimSpace(raw)), "/")
}

var cloudRegionGeoPrefixes = map[string]struct{}{
	"us": {}, "eu": {}, "ap": {}, "ca": {}, "sa": {},
	"me": {}, "af": {}, "il": {}, "cn": {}, "mx": {},
}

var cloudRegionDirections = map[string]struct{}{
	"north": {}, "south": {}, "east": {}, "west": {}, "central": {},
	"northeast": {}, "northwest": {}, "southeast": {}, "southwest": {},
}

var cloudRegionPartitions = map[string]struct{}{
	"gov": {}, "iso": {}, "isob": {}, "eusc": {},
}

// isCloudRegionSuffix reports whether raw is a cloud region suffix such as
// "us-east-1" or "us-gov-west-1" (2-letter geo prefix, optional partition
// prefix for 4-part regions, canonical compass direction token, trailing digit
// segment). Environment-tiered or non-region suffixes such as "us-prod-1",
// "eu-qa-1", "dev", or "qa-1" return false so distinct clusters never collapse
// into one another.
func isCloudRegionSuffix(raw string) bool {
	parts := strings.Split(strings.ToLower(strings.TrimSpace(raw)), "-")
	switch len(parts) {
	case 3:
		if _, ok := cloudRegionDirections[parts[1]]; !ok {
			return false
		}
	case 4:
		_, partOK := cloudRegionPartitions[parts[1]]
		_, dirOK := cloudRegionDirections[parts[2]]
		if !partOK || !dirOK {
			return false
		}
	default:
		return false
	}
	if _, ok := cloudRegionGeoPrefixes[parts[0]]; !ok {
		return false
	}
	last := parts[len(parts)-1]
	if last == "" {
		return false
	}
	for _, r := range last {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// destinationNameMatchesCluster reports whether destCluster names
// workloadCluster directly (case-insensitive) or with a trailing cloud region
// suffix (for example "spoke-b-qa-us-east-1" matching "spoke-b-qa").
func destinationNameMatchesCluster(destCluster, workloadCluster string) bool {
	dest := strings.ToLower(strings.TrimSpace(destCluster))
	target := strings.ToLower(strings.TrimSpace(workloadCluster))
	if dest == "" {
		return false
	}
	if target == "" {
		return false
	}
	if dest == target {
		return true
	}
	if suffix, ok := strings.CutPrefix(dest, target+"-"); ok && isCloudRegionSuffix(suffix) {
		return true
	}
	return false
}

// inferExternalServerClusters maps each external destination_server URL to a
// single cluster ID whenever every candidate carrying both that server URL and
// an explicit destination cluster ID/name agrees on one cluster.
func inferExternalServerClusters(candidates map[string]ArgoApplicationIdentity, sortedUIDs []string) map[string]string {
	byServer := map[string]map[string]struct{}{}
	for _, uid := range sortedUIDs {
		app := candidates[uid]
		if app.DestinationServer == "" || objects.IsInClusterDestinationServer(app.DestinationServer) {
			continue
		}
		target := app.DestinationClusterID
		if target == "" {
			target = clusterIDFromDestinationName(app.DestinationName)
		}
		if target == "" {
			continue
		}
		key := normalizeServerURL(app.DestinationServer)
		if byServer[key] == nil {
			byServer[key] = map[string]struct{}{}
		}
		byServer[key][strings.ToLower(target)] = struct{}{}
	}
	out := map[string]string{}
	for server, clusters := range byServer {
		if len(clusters) == 1 {
			for c := range clusters {
				out[server] = c
			}
		}
	}
	return out
}

func collectKnownClusterIDs(
	candidates map[string]ArgoApplicationIdentity,
	sortedUIDs []string,
	workloads []WorkloadIdentity,
) []string {
	seen := map[string]struct{}{}
	add := func(raw string) {
		if c := strings.ToLower(strings.TrimSpace(raw)); c != "" {
			seen[c] = struct{}{}
		}
	}
	for _, uid := range sortedUIDs {
		app := candidates[uid]
		add(app.ClusterID)
		add(app.DestinationClusterID)
		add(clusterIDFromDestinationName(app.DestinationName))
	}
	for _, w := range workloads {
		add(w.ClusterID)
	}
	out := slices.Sorted(maps.Keys(seen))
	// Check longer cluster IDs first so "spoke-a-dev" wins over a shorter prefix/suffix.
	slices.SortFunc(out, func(a, b string) int {
		if len(a) != len(b) {
			return len(b) - len(a)
		}
		return strings.Compare(a, b)
	})
	return out
}

// extractClusterEnvironment extracts a single canonical environment token from
// a delimited cluster identifier (for example "spoke-b-qa" -> "qa", "hub-prod" ->
// "prod", "staging-us-east-1" -> "stage"). Returns ("", false) when no known
// token appears or two different canonical environments appear.
func extractClusterEnvironment(clusterID string) (string, bool) {
	parts := strings.FieldsFunc(strings.ToLower(strings.TrimSpace(clusterID)), func(r rune) bool {
		return strings.ContainsRune("-_./", r)
	})
	matched := ""
	for _, part := range parts {
		if !environment.IsKnownToken(part) {
			continue
		}
		canonical := environment.Canonical(part)
		if matched != "" && matched != canonical {
			return "", false
		}
		matched = canonical
	}
	if matched == "" {
		return "", false
	}
	return matched, true
}

// deploymentEnvSuffixTokens limits trailing app-name/hostname environment
// conflict detection to explicit deployment-tier tokens, avoiding false
// rejections on generic service-name words such as "test", "preview", or
// "sandbox".
var deploymentEnvSuffixTokens = map[string]bool{
	"dev":         true,
	"development": true,
	"qa":          true,
	"stage":       true,
	"staging":     true,
	"prod":        true,
	"production":  true,
	"uat":         true,
	"preprod":     true,
}

func trailingEnvToken(name string) (string, bool) {
	parts := strings.FieldsFunc(strings.ToLower(strings.TrimSpace(name)), func(r rune) bool {
		return strings.ContainsRune("-_", r)
	})
	if len(parts) == 0 {
		return "", false
	}
	last := parts[len(parts)-1]
	if !deploymentEnvSuffixTokens[last] {
		return "", false
	}
	return environment.Canonical(last), true
}

func appLabelClusterAndEnv(labels map[string]string, knownClusters []string) (cluster, env string) {
	if len(labels) == 0 {
		return "", ""
	}
	for _, key := range []string{"cluster_id", "cluster", "cluster_name"} {
		if v := strings.TrimSpace(labels[key]); v != "" {
			cluster = v
			break
		}
	}
	if canonical, ok := environment.FromNamespaceLabels(labels); ok {
		env = canonical
	} else if raw := strings.TrimSpace(labels["env"]); raw != "" {
		norm := environment.Normalize(raw)
		if environment.IsKnownToken(norm) {
			env = environment.Canonical(norm)
		}
	}
	// Compound cluster-environment labels (for example environment="spoke-b-qa")
	// are not bare known tokens; extract their canonical environment token and
	// treat them as a cluster constraint when they match a known cluster or
	// carry an unambiguous environment token (so "spoke-a-qa" still rejects
	// "spoke-b-qa" even when "spoke-a-qa" is absent from knownClusters).
	for _, key := range []string{"environment", "app.kubernetes.io/environment", "env"} {
		raw := strings.ToLower(strings.TrimSpace(labels[key]))
		if raw == "" {
			continue
		}
		if environment.IsKnownToken(raw) {
			continue
		}
		extracted, hasExtracted := extractClusterEnvironment(raw)
		if hasExtracted {
			if env == "" {
				env = extracted
			}
		}
		if cluster == "" {
			if hasExtracted {
				cluster = raw
			} else {
				for _, known := range knownClusters {
					if destinationNameMatchesCluster(raw, known) {
						cluster = raw
						break
					}
				}
			}
		}
	}
	return cluster, env
}

// externalAppCompatibleWithCluster rejects an external-URL Argo CD Application
// candidate when its inferred server-to-cluster map, explicit cluster/env
// labels, trailing app-name cluster/env suffix, or destination_server hostname
// conflicts with the target workload's cluster_id. Hub cluster_id is never
// compared directly because split-hub topologies legitimately sync cross-env
// (e.g. hub-prod -> spoke-b-qa, hub-qa -> spoke-a-dev).
func externalAppCompatibleWithCluster(
	app ArgoApplicationIdentity,
	workloadCluster string,
	serverClusterMap map[string]string,
	knownClusters []string,
) bool {
	targetCluster := strings.ToLower(strings.TrimSpace(workloadCluster))
	if targetCluster == "" {
		return true
	}
	targetEnv, hasTargetEnv := extractClusterEnvironment(targetCluster)

	if mapped := serverClusterMap[normalizeServerURL(app.DestinationServer)]; mapped != "" && !destinationNameMatchesCluster(mapped, targetCluster) {
		return false
	}

	labelCluster, labelEnv := appLabelClusterAndEnv(app.Labels, knownClusters)
	if labelCluster != "" && !destinationNameMatchesCluster(labelCluster, targetCluster) {
		return false
	}
	if labelEnv != "" && hasTargetEnv && labelEnv != targetEnv {
		return false
	}

	if !argoNameCompatibleWithCluster(app.Name, targetCluster, knownClusters) {
		return false
	}

	if parsed, err := url.Parse(app.DestinationServer); err == nil {
		host := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
		if host != "" {
			matchedTarget := false
			for _, label := range strings.Split(host, ".") {
				matched := longestHostLabelCluster(label, knownClusters)
				if matched == "" {
					continue
				}
				if matched == targetCluster {
					matchedTarget = true
					continue
				}
				if !isSubordinateClusterToken(matched, targetCluster, targetEnv, hasTargetEnv) {
					return false
				}
			}
			if !matchedTarget {
				firstLabel, _, _ := strings.Cut(host, ".")
				if hostEnv, ok := trailingEnvToken(firstLabel); ok && hasTargetEnv && hostEnv != targetEnv {
					return false
				}
			}
		}
	}

	return true
}

// argoNameCompatibleWithCluster reports whether an Argo CD application name
// does not carry a conflicting cluster or deployment-tier environment suffix
// relative to workloadCluster.
func argoNameCompatibleWithCluster(argoName, workloadCluster string, knownClusters []string) bool {
	targetCluster := strings.ToLower(strings.TrimSpace(workloadCluster))
	lowerName := strings.ToLower(strings.TrimSpace(argoName))
	if targetCluster == "" {
		return true
	}
	if lowerName == "" {
		return true
	}
	targetEnv, hasTargetEnv := extractClusterEnvironment(targetCluster)
	matched := longestMatchingClusterSuffix(lowerName, knownClusters)
	if matched != "" && matched != targetCluster && !isSubordinateClusterToken(matched, targetCluster, targetEnv, hasTargetEnv) {
		return false
	}
	if matched != targetCluster {
		if appEnv, ok := trailingEnvToken(lowerName); ok && hasTargetEnv && appEnv != targetEnv {
			return false
		}
	}
	return true
}

// externalAppPinnedToCluster reports whether a compatible external-URL Argo CD
// Application carries affirmative cluster affinity for workloadCluster via an
// inferred server-to-cluster mapping, an explicit cluster/environment label,
// or an explicit -<cluster_id> / _<cluster_id> application-name suffix. Bare
// instance-label workloads on spokes may bind cross-cluster only to a pinned
// application, never to an unpinned opaque URL.
func externalAppPinnedToCluster(
	app ArgoApplicationIdentity,
	workloadCluster string,
	serverClusterMap map[string]string,
	knownClusters []string,
) bool {
	targetCluster := strings.ToLower(strings.TrimSpace(workloadCluster))
	if targetCluster == "" {
		return false
	}
	if mapped := serverClusterMap[normalizeServerURL(app.DestinationServer)]; mapped != "" && destinationNameMatchesCluster(mapped, targetCluster) {
		return true
	}
	if labelCluster, _ := appLabelClusterAndEnv(app.Labels, knownClusters); labelCluster != "" && destinationNameMatchesCluster(labelCluster, targetCluster) {
		return true
	}
	lowerName := strings.ToLower(strings.TrimSpace(app.Name))
	return lowerName != "" && hasClusterSuffix(lowerName, targetCluster)
}

func longestMatchingClusterSuffix(lowerName string, knownClusters []string) string {
	for _, c := range knownClusters {
		if hasClusterSuffix(lowerName, c) {
			return c
		}
	}
	return ""
}

func longestHostLabelCluster(label string, knownClusters []string) string {
	for _, c := range knownClusters {
		if hasClusterSuffix(label, c) || strings.HasPrefix(label, c+"-") {
			return c
		}
	}
	return ""
}

func isSubordinateClusterToken(matched, targetCluster, targetEnv string, hasTargetEnv bool) bool {
	if hasClusterSuffix(targetCluster, matched) {
		return true
	}
	if !environment.IsKnownToken(matched) {
		return false
	}
	return !deploymentEnvSuffixTokens[matched] || (hasTargetEnv && environment.Canonical(matched) == targetEnv)
}

func hasClusterSuffix(name, cluster string) bool {
	return name == cluster || strings.HasSuffix(name, "-"+cluster) || strings.HasSuffix(name, "_"+cluster)
}
