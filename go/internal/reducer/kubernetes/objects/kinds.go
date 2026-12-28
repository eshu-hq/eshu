// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package objects

import (
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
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
