// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package objects

import (
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	pgkubernetes "github.com/eshu-hq/eshu/go/internal/storage/postgres/kubernetes"
)

// objectFactKinds are the kubernetes_live kinds that each describe one live
// object and project one kubernetes_live_objects_current row.
var objectFactKinds = []string{
	cloud.KubernetesConfigMapMetadataFactKind,
	cloud.KubernetesExternalSecretFactKind,
	cloud.KubernetesGatewayRouteFactKind,
	cloud.KubernetesGitOpsApplicationFactKind,
	cloud.KubernetesHPAFactKind,
	cloud.KubernetesIngressFactKind,
	cloud.KubernetesNamespaceFactKind,
	cloud.KubernetesNetworkPolicyFactKind,
	cloud.KubernetesNodeFactKind,
	cloud.KubernetesPDBFactKind,
	cloud.KubernetesPersistentVolumeClaimFactKind,
	cloud.KubernetesPersistentVolumeFactKind,
	cloud.KubernetesPlatformResourceFactKind,
	cloud.KubernetesPodTemplateFactKind,
	cloud.KubernetesSecretMetadataFactKind,
	cloud.KubernetesServiceFactKind,
}

// FactKinds returns every kind the projector reads: the object kinds plus
// kubernetes_live.warning, which decides snapshot completeness.
func FactKinds() []string {
	kinds := make([]string, 0, len(objectFactKinds)+1)
	kinds = append(kinds, objectFactKinds...)
	return append(kinds, cloud.KubernetesWarningFactKind)
}

// IsObjectFactKind reports whether kind projects one object row.
func IsObjectFactKind(kind string) bool {
	for _, k := range objectFactKinds {
		if k == kind {
			return true
		}
	}
	return false
}

// resourceKinds maps a GroupVersionResource resource segment to its
// Kubernetes Kind for the resources the collector observes.
var resourceKinds = map[string]string{
	"applications":           "Application",
	"applicationsets":        "ApplicationSet",
	"appprojects":            "AppProject",
	"configurations":         "Configuration",
	"cronjobs":               "CronJob",
	"daemonsets":             "DaemonSet",
	"deployments":            "Deployment",
	"ec2nodeclasses":         "EC2NodeClass",
	"externalsecrets":        "ExternalSecret",
	"grafanadashboards":      "GrafanaDashboard",
	"grafanafolders":         "GrafanaFolder",
	"grpcroutes":             "GRPCRoute",
	"helmreleases":           "HelmRelease",
	"httproutes":             "HTTPRoute",
	"jobs":                   "Job",
	"kustomizations":         "Kustomization",
	"nodepools":              "NodePool",
	"pods":                   "Pod",
	"providerconfigs":        "ProviderConfig",
	"replicasets":            "ReplicaSet",
	"replicationcontrollers": "ReplicationController",
	"secretproviderclasses":  "SecretProviderClass",
	"statefulsets":           "StatefulSet",
	"tcproutes":              "TCPRoute",
	"tlsroutes":              "TLSRoute",
	"udproutes":              "UDPRoute",
}

type platformStaticResourceRule struct {
	family        string
	exactGroups   []string
	groupSuffixes []string
}

func (r platformStaticResourceRule) allowsGroup(group string) bool {
	for _, g := range r.exactGroups {
		if group == g {
			return true
		}
	}
	for _, suffix := range r.groupSuffixes {
		if strings.HasSuffix(group, suffix) && len(group) > len(suffix) {
			return true
		}
	}
	return false
}

// platformResourceFamilies maps each of the seven static platform_resource
// GVR resource segments to its authoritative family. Any mismatch between
// payload family and GVR family, or any unmapped GVR on a non-crossplane
// family, is quarantined as input_invalid.
var platformResourceFamilies = map[string]platformStaticResourceRule{
	"appprojects":       {family: platformFamilyArgoCD, exactGroups: []string{"argoproj.io"}},
	"configurations":    {family: platformFamilyCrossplane, exactGroups: []string{"pkg.crossplane.io"}},
	"providerconfigs":   {family: platformFamilyCrossplane, exactGroups: []string{"pkg.crossplane.io"}, groupSuffixes: []string{".crossplane.io", ".upbound.io"}},
	"nodepools":         {family: platformFamilyKarpenter, exactGroups: []string{"karpenter.sh"}},
	"ec2nodeclasses":    {family: platformFamilyKarpenter, exactGroups: []string{"karpenter.k8s.aws"}},
	"grafanadashboards": {family: platformFamilyGrafana, exactGroups: []string{"grafana.integreatly.org"}},
	"grafanafolders":    {family: platformFamilyGrafana, exactGroups: []string{"grafana.integreatly.org"}},
}

// deniedDynamicPlatformResources blocks core/built-in Kubernetes resources
// from ever projecting through the dynamic Crossplane path even under a custom
// API group.
var deniedDynamicPlatformResources = map[string]struct{}{
	"clusterrolebindings":      {},
	"clusterroles":             {},
	"configmaps":               {},
	"horizontalpodautoscalers": {},
	"ingresses":                {},
	"namespaces":               {},
	"networkpolicies":          {},
	"nodes":                    {},
	"persistentvolumeclaims":   {},
	"persistentvolumes":        {},
	"poddisruptionbudgets":     {},
	"rolebindings":             {},
	"roles":                    {},
	"secrets":                  {},
	"serviceaccounts":          {},
	"services":                 {},
}

// crossplaneAWSManagedGroupSuffixes are the Upbound AWS provider API-group
// suffixes (cluster-scoped and namespaced "m" variants). Each provider service
// group is "<service>" + suffix, for example iam.aws.upbound.io.
var crossplaneAWSManagedGroupSuffixes = []string{".aws.upbound.io", ".aws.m.upbound.io"}

// isAllowedCrossplaneManagedResource reports whether a resource that
// deniedDynamicPlatformResources blocks by name is nevertheless a Crossplane
// managed resource because its API group is group-qualified to an Upbound AWS
// provider service. Today the only exception is "roles": an
// iam.aws.upbound.io (or iam.aws.m.upbound.io) Role is an AWS IAM role managed
// resource, not a Kubernetes RBAC Role. The group must be lowercase with a
// non-empty service prefix, so a bare aws.upbound.io, an empty prefix, an
// uppercase spoof, rbac.authorization.k8s.io, and every other group stay denied.
func isAllowedCrossplaneManagedResource(group, resource string) bool {
	if resource != "roles" || group != strings.ToLower(group) {
		return false
	}
	for _, suffix := range crossplaneAWSManagedGroupSuffixes {
		if prefix, ok := strings.CutSuffix(group, suffix); ok && prefix != "" {
			return true
		}
	}
	return false
}

// splitGVR parses the collector's "group/version/resource" label, where the
// core API group is spelled "core". It returns the Kubernetes apiVersion
// ("v1" for core, "apps/v1" otherwise) and the resource segment.
func splitGVR(gvr string) (apiVersion, resource string) {
	parts := strings.Split(strings.TrimSpace(gvr), "/")
	switch len(parts) {
	case 3:
		group, version := parts[0], parts[1]
		if group == "" || group == "core" {
			return version, parts[2]
		}
		return group + "/" + version, parts[2]
	case 2:
		return parts[0], parts[1]
	default:
		return "", ""
	}
}

// kindFromGVR returns the Kind for a GVR resource, or fallback when the
// resource is not a known one.
func kindFromGVR(gvr, fallback string) string {
	_, resource := splitGVR(gvr)
	if kind, ok := resourceKinds[resource]; ok {
		return kind
	}
	return fallback
}

// blockingWarning reports whether a warning reason makes the snapshot
// incomplete. Only the two reasons known not to hide objects are benign;
// any other reason, including one this build does not know, blocks pruning.
func blockingWarning(reason string) bool {
	switch strings.TrimSpace(reason) {
	case "invalid_owner_reference", "selector_ambiguous":
		return false
	default:
		return true
	}
}

type collectionWarning struct {
	clusterID     string
	reason        string
	resourceScope string
}

// partialPrunableKindScopes maps each closed, static Kubernetes Kind stored in
// kubernetes_live_objects_current to the collector resource scopes whose
// completeness is required before absent rows of that Kind may be pruned on a
// partial snapshot. Dynamic Crossplane kinds are intentionally excluded so
// they never prune on partial snapshots.
var partialPrunableKindScopes = map[string][]string{
	"Application":             {"applications"},
	"ApplicationSet":          {"applicationsets"},
	"AppProject":              {"appprojects"},
	"ConfigMap":               {"configmaps"},
	"Configuration":           {"configurations"},
	"CronJob":                 {"cronjobs"},
	"DaemonSet":               {"daemonsets"},
	"Deployment":              {"deployments"},
	"EC2NodeClass":            {"ec2nodeclasses"},
	"ExternalSecret":          {"externalsecrets"},
	"GRPCRoute":               {"grpcroutes"},
	"GrafanaDashboard":        {"grafanadashboards"},
	"GrafanaFolder":           {"grafanafolders"},
	"HTTPRoute":               {"httproutes"},
	"HelmRelease":             {"helmreleases"},
	"HorizontalPodAutoscaler": {"horizontalpodautoscalers"},
	"Ingress":                 {"ingresses"},
	"Job":                     {"jobs"},
	"Kustomization":           {"kustomizations"},
	"Namespace":               {"namespaces"},
	"NetworkPolicy":           {"networkpolicies"},
	"Node":                    {"nodes"},
	"NodePool":                {"nodepools"},
	"PersistentVolume":        {"persistentvolumes"},
	"PersistentVolumeClaim":   {"persistentvolumeclaims"},
	"Pod":                     {"pods"},
	"PodDisruptionBudget":     {"poddisruptionbudgets"},
	"ProviderConfig":          {"providerconfigs"},
	"ReplicaSet":              {"replicasets"},
	"Secret": {
		"pods", "deployments", "replicasets", "statefulsets",
		"daemonsets", "jobs", "cronjobs", "ingresses", "externalsecrets",
		"secretproviderclasses",
	},
	"SecretProviderClass": {"secretproviderclasses"},
	"Service":             {"services"},
	"StatefulSet":         {"statefulsets"},
}

// knownBareWarningScopes is the closed set of bare resource_scope tokens
// emitted by eshu-collector-kubernetes-live. Any blocking warning whose scope
// is outside this set (and not a recognized canonical GVR) fails closed and
// blocks all partial-snapshot pruning.
var knownBareWarningScopes = map[string]struct{}{
	"applications":                 {},
	"applicationsets":              {},
	"appprojects":                  {},
	"clusterrolebindings":          {},
	"clusterroles":                 {},
	"clustersecretstores":          {},
	"compositeresourcedefinitions": {},
	"configmaps":                   {},
	"configurations":               {},
	"cronjobs":                     {},
	"crossplane_claims":            {},
	"crossplane_composites":        {},
	"crossplane_managed_resources": {},
	"daemonsets":                   {},
	"deployments":                  {},
	"ec2nodeclasses":               {},
	"externalsecrets":              {},
	"gateways":                     {},
	"grafanadashboards":            {},
	"grafanafolders":               {},
	"grpcroutes":                   {},
	"helmreleases":                 {},
	"horizontalpodautoscalers":     {},
	"httproutes":                   {},
	"ingresses":                    {},
	"jobs":                         {},
	"kustomizations":               {},
	"namespaces":                   {},
	"networkpolicies":              {},
	"nodepools":                    {},
	"nodes":                        {},
	"persistentvolumeclaims":       {},
	"persistentvolumes":            {},
	"poddisruptionbudgets":         {},
	"pods":                         {},
	"providerconfigs":              {},
	"replicasets":                  {},
	"rolebindings":                 {},
	"roles":                        {},
	"secretproviderclasses":        {},
	"secretstores":                 {},
	"serviceaccounts":              {},
	"services":                     {},
	"statefulsets":                 {},
}

// knownWarningGroupResources maps canonical "<group>/<resource>" pairs (from
// SDK "<group>/<version>/<resource>" warning tokens) to their canonical bare
// collector resource_scope.
var knownWarningGroupResources = map[string]string{
	"apiextensions.crossplane.io/compositeresourcedefinitions": "compositeresourcedefinitions",
	"apps/daemonsets":                                  "daemonsets",
	"apps/deployments":                                 "deployments",
	"apps/replicasets":                                 "replicasets",
	"apps/statefulsets":                                "statefulsets",
	"argoproj.io/applications":                         "applications",
	"argoproj.io/applicationsets":                      "applicationsets",
	"argoproj.io/appprojects":                          "appprojects",
	"autoscaling/horizontalpodautoscalers":             "horizontalpodautoscalers",
	"batch/cronjobs":                                   "cronjobs",
	"batch/jobs":                                       "jobs",
	"core/configmaps":                                  "configmaps",
	"core/namespaces":                                  "namespaces",
	"core/nodes":                                       "nodes",
	"core/persistentvolumeclaims":                      "persistentvolumeclaims",
	"core/persistentvolumes":                           "persistentvolumes",
	"core/pods":                                        "pods",
	"core/serviceaccounts":                             "serviceaccounts",
	"core/services":                                    "services",
	"external-secrets.io/clustersecretstores":          "clustersecretstores",
	"external-secrets.io/externalsecrets":              "externalsecrets",
	"external-secrets.io/secretstores":                 "secretstores",
	"gateway.networking.k8s.io/gateways":               "gateways",
	"gateway.networking.k8s.io/grpcroutes":             "grpcroutes",
	"gateway.networking.k8s.io/httproutes":             "httproutes",
	"grafana.integreatly.org/grafanadashboards":        "grafanadashboards",
	"grafana.integreatly.org/grafanafolders":           "grafanafolders",
	"helm.toolkit.fluxcd.io/helmreleases":              "helmreleases",
	"karpenter.k8s.aws/ec2nodeclasses":                 "ec2nodeclasses",
	"karpenter.sh/nodepools":                           "nodepools",
	"kustomize.toolkit.fluxcd.io/kustomizations":       "kustomizations",
	"networking.k8s.io/ingresses":                      "ingresses",
	"networking.k8s.io/networkpolicies":                "networkpolicies",
	"pkg.crossplane.io/configurations":                 "configurations",
	"pkg.crossplane.io/providerconfigs":                "providerconfigs",
	"policy/poddisruptionbudgets":                      "poddisruptionbudgets",
	"rbac.authorization.k8s.io/clusterrolebindings":    "clusterrolebindings",
	"rbac.authorization.k8s.io/clusterroles":           "clusterroles",
	"rbac.authorization.k8s.io/rolebindings":           "rolebindings",
	"rbac.authorization.k8s.io/roles":                  "roles",
	"secrets-store.csi.x-k8s.io/secretproviderclasses": "secretproviderclasses",
}

func canonicalWarningScope(raw string) (string, bool) {
	scope := strings.TrimSpace(raw)
	if scope == "" {
		return "", false
	}
	if !strings.Contains(scope, "/") {
		_, ok := knownBareWarningScopes[scope]
		return scope, ok
	}
	parts := strings.Split(scope, "/")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return "", false
	}
	if canonical, ok := knownWarningGroupResources[parts[0]+"/"+parts[2]]; ok {
		return canonical, true
	}
	if parts[2] == "providerconfigs" {
		if prefix, ok := strings.CutSuffix(parts[0], ".crossplane.io"); ok && prefix != "" {
			return "providerconfigs", true
		}
		if prefix, ok := strings.CutSuffix(parts[0], ".upbound.io"); ok && prefix != "" {
			return "providerconfigs", true
		}
	}
	return "", false
}

// computePartialPruneKinds returns the sorted list of observed static
// Kubernetes kinds that are proven safe to prune on a partial cluster
// snapshot. It fails closed (returns nil) if there are no rows, no active
// blocking warning explaining why the snapshot is partial (including when only
// benign warnings such as invalid_owner_reference or selector_ambiguous are
// present), any warning naming another cluster, any blocking warning with a
// blank/unknown scope, or any blocking warning on "namespaces".
func computePartialPruneKinds(clusterID string, warnings []collectionWarning, rows []pgkubernetes.Object) []string {
	if clusterID == "" || len(rows) == 0 {
		return nil
	}
	warnedScopes := make(map[string]struct{}, len(warnings))
	for _, w := range warnings {
		if w.clusterID != clusterID {
			return nil
		}
		if !blockingWarning(w.reason) {
			continue
		}
		scope, ok := canonicalWarningScope(w.resourceScope)
		if !ok || scope == "namespaces" {
			return nil
		}
		warnedScopes[scope] = struct{}{}
	}
	if len(warnedScopes) == 0 {
		return nil
	}
	observedKinds := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		if row.Kind != "" {
			observedKinds[row.Kind] = struct{}{}
		}
	}
	var pruneKinds []string
	for kind := range observedKinds {
		requiredScopes, ok := partialPrunableKindScopes[kind]
		if !ok {
			continue
		}
		blocked := false
		for _, scope := range requiredScopes {
			if _, warned := warnedScopes[scope]; warned {
				blocked = true
				break
			}
		}
		if !blocked {
			pruneKinds = append(pruneKinds, kind)
		}
	}
	if len(pruneKinds) == 0 {
		return nil
	}
	sort.Strings(pruneKinds)
	return pruneKinds
}
