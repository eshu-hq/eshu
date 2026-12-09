// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"fmt"
)

// Topology section names (#12232). Every response carries all six, empty
// when the anchor kind has no hop in that section.
const (
	SectionOwnership  = "ownership"
	SectionTraffic    = "traffic"
	SectionCompute    = "compute"
	SectionStorage    = "storage"
	SectionSecretIAM  = "secret_iam"
	SectionGitOpsCode = "gitops_code"
)

// TopologySections is the fixed section order.
var TopologySections = []string{
	SectionOwnership, SectionTraffic, SectionCompute, SectionStorage, SectionSecretIAM, SectionGitOpsCode,
}

// Graph labels the topology reads. They are compile-time constants; the
// anchor label is chosen from liveKindLabels, never from caller input.
const (
	labelWorkload       = "KubernetesWorkload"
	labelNamespace      = "KubernetesNamespace"
	labelService        = "KubernetesService"
	labelIngress        = "KubernetesIngress"
	labelNode           = "KubernetesNode"
	labelPVC            = "KubernetesPVC"
	labelSecret         = "KubernetesSecret"         // #nosec G101 -- graph node label, not a credential
	labelExternalSecret = "KubernetesExternalSecret" // #nosec G101 -- graph node label, not a credential
	labelGatewayRoute   = "KubernetesGatewayRoute"
	labelGitOpsApp      = "KubernetesGitOpsApplication"
)

// liveKindLabels maps a kubernetes_live_objects_current kind to the graph
// label whose uid equals the row's object_id. Kinds with no graph node
// (ConfigMap, HorizontalPodAutoscaler, NetworkPolicy, PodDisruptionBudget,
// PersistentVolume) are absent; their topology is the anchor alone.
var liveKindLabels = map[string]string{
	"PodTemplate": labelWorkload, "Deployment": labelWorkload, "StatefulSet": labelWorkload,
	"DaemonSet": labelWorkload, "ReplicaSet": labelWorkload, "Job": labelWorkload,
	"CronJob": labelWorkload, "Pod": labelWorkload, "ReplicationController": labelWorkload,
	"Namespace":             labelNamespace,
	"Service":               labelService,
	"Ingress":               labelIngress,
	"Node":                  labelNode,
	"PersistentVolumeClaim": labelPVC,
	"Secret":                labelSecret,
	"ExternalSecret":        labelExternalSecret, "SecretProviderClass": labelExternalSecret,
	"GatewayRoute": labelGatewayRoute, "HTTPRoute": labelGatewayRoute, "GRPCRoute": labelGatewayRoute,
	"TCPRoute": labelGatewayRoute, "TLSRoute": labelGatewayRoute, "UDPRoute": labelGatewayRoute,
	"GitOpsApplication": labelGitOpsApp, "Application": labelGitOpsApp,
	"HelmRelease": labelGitOpsApp, "Kustomization": labelGitOpsApp,
}

// GraphLabelForKind returns the graph label of a live object kind.
func GraphLabelForKind(kind string) (string, bool) {
	label, ok := liveKindLabels[kind]
	return label, ok
}

// topologyHop is one fixed neighborhood read. pattern starts at the bound
// anchor (a), names the neighbor (m) and the provenance edge (rl), and only
// expands typed relationships from the uid-anchored node, so no hop scans a
// label. path lists the edge types from anchor to neighbor.
type topologyHop struct {
	section string
	path    []string
	pattern string
	// idProperty is the neighbor identity key: uid, or id for Repository and
	// WorkloadInstance.
	idProperty string
	// resolution overrides the edge's resolution_method for property-match
	// hops that have no edge (rl is absent).
	resolution string
}

func hop(section, pattern string, path ...string) topologyHop {
	return topologyHop{section: section, path: path, pattern: pattern, idProperty: "uid"}
}

func idHop(section, pattern string, path ...string) topologyHop {
	h := hop(section, pattern, path...)
	h.idProperty = "id"
	return h
}

// namespaceHop resolves an anchor's KubernetesNamespace by its cluster_id
// index plus the namespace name; there is no namespace edge.
var namespaceHop = topologyHop{
	section: SectionOwnership, path: []string{"IN_NAMESPACE"}, idProperty: "uid",
	pattern:    "MATCH (m:KubernetesNamespace {cluster_id: a.cluster_id}) WHERE m.namespace = a.namespace",
	resolution: "namespace_name_match",
}

var exposureHops = func(prefix string, path ...string) []topologyHop {
	cloud := append(append([]string{}, path...), "EXPOSED_VIA")
	return []topologyHop{
		hop(SectionTraffic, "MATCH (a)"+prefix+"-[rl:EXPOSED_VIA]->(m:CloudResource)", cloud...),
		hop(SectionTraffic, "MATCH (a)"+prefix+"-[rl:EXPOSED_VIA]->(m:DNSRecord)", cloud...),
	}
}

// topologyHops is the closed hop table per anchor label.
var topologyHops = map[string][]topologyHop{
	labelWorkload: join(
		[]topologyHop{
			hop(SectionOwnership, "MATCH (a)-[rl:OWNS_WORKLOAD]->(m:KubernetesWorkload)", "OWNS_WORKLOAD"),
			hop(SectionOwnership, "MATCH (a)<-[rl:OWNS_WORKLOAD]-(m:KubernetesWorkload)", "~OWNS_WORKLOAD"),
			namespaceHop,
			hop(SectionTraffic, "MATCH (a)<-[rl:SELECTS_POD]-(m:KubernetesService)", "~SELECTS_POD"),
			hop(SectionTraffic, "MATCH (a)<-[:SELECTS_POD]-(:KubernetesService)<-[rl:ROUTES_TO_SERVICE]-(m:KubernetesIngress)", "~SELECTS_POD", "~ROUTES_TO_SERVICE"),
			hop(SectionTraffic, "MATCH (a)<-[:SELECTS_POD]-(:KubernetesService)<-[rl:ROUTES_TO_SERVICE]-(m:KubernetesGatewayRoute)", "~SELECTS_POD", "~ROUTES_TO_SERVICE"),
		},
		exposureHops("<-[:SELECTS_POD]-(:KubernetesService)", "~SELECTS_POD"),
		[]topologyHop{
			hop(SectionCompute, "MATCH (a)-[rl:SCHEDULED_ON]->(m:KubernetesNode)", "SCHEDULED_ON"),
			hop(SectionCompute, "MATCH (a)-[:SCHEDULED_ON]->(:KubernetesNode)-[rl:BACKED_BY]->(m:CloudResource)", "SCHEDULED_ON", "BACKED_BY"),
			hop(SectionStorage, "MATCH (a)-[rl:MOUNTS_PVC]->(m:KubernetesPVC)", "MOUNTS_PVC"),
			hop(SectionStorage, "MATCH (a)-[:MOUNTS_PVC]->(:KubernetesPVC)-[rl:BACKED_BY]->(m:CloudResource)", "MOUNTS_PVC", "BACKED_BY"),
			hop(SectionSecretIAM, "MATCH (a)-[rl:USES_SECRET_REF]->(m:KubernetesSecret)", "USES_SECRET_REF"),
			hop(SectionSecretIAM, "MATCH (a)-[:USES_SECRET_REF]->(:KubernetesSecret)<-[rl:MATERIALIZES_SECRET]-(m:KubernetesExternalSecret)", "USES_SECRET_REF", "~MATERIALIZES_SECRET"),
			hop(SectionSecretIAM, "MATCH (a)-[:USES_SECRET_REF]->(:KubernetesSecret)<-[:MATERIALIZES_SECRET]-(:KubernetesExternalSecret)-[rl:READS_REMOTE_SECRET]->(m:CloudResource)", "USES_SECRET_REF", "~MATERIALIZES_SECRET", "READS_REMOTE_SECRET"),
			hop(SectionSecretIAM, "MATCH (a)-[rl:SECRETS_IAM_USES_SERVICE_ACCOUNT]->(m:SecretsIAMServiceAccount)", "SECRETS_IAM_USES_SERVICE_ACCOUNT"),
			hop(SectionGitOpsCode, "MATCH (a)<-[rl:SYNCS_RESOURCE]-(m:KubernetesGitOpsApplication)", "~SYNCS_RESOURCE"),
			idHop(SectionGitOpsCode, "MATCH (a)<-[:SYNCS_RESOURCE]-(:KubernetesGitOpsApplication)-[rl:DEPLOYS_FROM]->(m:Repository)", "~SYNCS_RESOURCE", "DEPLOYS_FROM"),
			idHop(SectionGitOpsCode, "MATCH (a)-[rl:BINDS_LIVE_WORKLOAD]->(m:WorkloadInstance)", "BINDS_LIVE_WORKLOAD"),
			hop(SectionGitOpsCode, "MATCH (a)-[rl:RUNS_IMAGE]->(m)", "RUNS_IMAGE"),
		},
	),
	labelNamespace: {
		{
			section: SectionOwnership, path: []string{"~IN_NAMESPACE"}, idProperty: "uid", resolution: "namespace_name_match",
			pattern: "MATCH (m:KubernetesWorkload {namespace: a.namespace}) WHERE m.cluster_id = a.cluster_id",
		},
	},
	labelService: join(
		[]topologyHop{
			namespaceHop,
			hop(SectionTraffic, "MATCH (a)-[rl:SELECTS_POD]->(m:KubernetesWorkload)", "SELECTS_POD"),
			hop(SectionTraffic, "MATCH (a)<-[rl:ROUTES_TO_SERVICE]-(m:KubernetesIngress)", "~ROUTES_TO_SERVICE"),
			hop(SectionTraffic, "MATCH (a)<-[rl:ROUTES_TO_SERVICE]-(m:KubernetesGatewayRoute)", "~ROUTES_TO_SERVICE"),
		},
		exposureHops(""),
	),
	labelIngress:      routeHops(),
	labelGatewayRoute: routeHops(),
	labelNode: {
		hop(SectionCompute, "MATCH (a)-[rl:BACKED_BY]->(m:CloudResource)", "BACKED_BY"),
		hop(SectionCompute, "MATCH (a)<-[rl:SCHEDULED_ON]-(m:KubernetesWorkload)", "~SCHEDULED_ON"),
	},
	labelPVC: {
		namespaceHop,
		hop(SectionStorage, "MATCH (a)-[rl:BACKED_BY]->(m:CloudResource)", "BACKED_BY"),
		hop(SectionStorage, "MATCH (a)<-[rl:MOUNTS_PVC]-(m:KubernetesWorkload)", "~MOUNTS_PVC"),
	},
	labelSecret: {
		namespaceHop,
		hop(SectionSecretIAM, "MATCH (a)<-[rl:USES_SECRET_REF]-(m)", "~USES_SECRET_REF"),
		hop(SectionSecretIAM, "MATCH (a)<-[rl:MATERIALIZES_SECRET]-(m:KubernetesExternalSecret)", "~MATERIALIZES_SECRET"),
		hop(SectionSecretIAM, "MATCH (a)<-[:MATERIALIZES_SECRET]-(:KubernetesExternalSecret)-[rl:READS_REMOTE_SECRET]->(m:CloudResource)", "~MATERIALIZES_SECRET", "READS_REMOTE_SECRET"),
	},
	labelExternalSecret: {
		namespaceHop,
		hop(SectionSecretIAM, "MATCH (a)-[rl:MATERIALIZES_SECRET]->(m:KubernetesSecret)", "MATERIALIZES_SECRET"),
		hop(SectionSecretIAM, "MATCH (a)-[rl:READS_REMOTE_SECRET]->(m:CloudResource)", "READS_REMOTE_SECRET"),
	},
	labelGitOpsApp: {
		namespaceHop,
		idHop(SectionGitOpsCode, "MATCH (a)-[rl:DEPLOYS_FROM]->(m:Repository)", "DEPLOYS_FROM"),
		hop(SectionGitOpsCode, "MATCH (a)-[rl:SYNCS_RESOURCE]->(m:KubernetesWorkload)", "SYNCS_RESOURCE"),
		idHop(SectionGitOpsCode, "MATCH (a)-[:SYNCS_RESOURCE]->(:KubernetesWorkload)-[rl:BINDS_LIVE_WORKLOAD]->(m:WorkloadInstance)", "SYNCS_RESOURCE", "BINDS_LIVE_WORKLOAD"),
	},
}

func routeHops() []topologyHop {
	return join(
		[]topologyHop{
			namespaceHop,
			hop(SectionTraffic, "MATCH (a)-[rl:ROUTES_TO_SERVICE]->(m:KubernetesService)", "ROUTES_TO_SERVICE"),
			hop(SectionTraffic, "MATCH (a)-[:ROUTES_TO_SERVICE]->(:KubernetesService)-[rl:SELECTS_POD]->(m:KubernetesWorkload)", "ROUTES_TO_SERVICE", "SELECTS_POD"),
		},
		exposureHops(""),
		[]topologyHop{hop(SectionSecretIAM, "MATCH (a)-[rl:USES_SECRET_REF]->(m:KubernetesSecret)", "USES_SECRET_REF")},
	)
}

func join(parts ...[]topologyHop) []topologyHop {
	var out []topologyHop
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

// edgeResolution projects the resolution each edge writer stamps: topology
// and bridge edges set resolution_method, RUNS_IMAGE sets resolution_mode
// (edge/writer/kubernetes_correlation.go), and SECRETS_IAM_USES_SERVICE_ACCOUNT
// sets only confidence, which is "exact" because the secrets IAM reducer
// projects exact chains only (cloud/aws/iam/secrets_graph_writer.go).
const edgeResolution = "coalesce(rl.resolution_method, rl.resolution_mode, rl.confidence, '')"

// hopCypher renders one hop as a bounded, uid-anchored statement. The
// anchor label and pattern come from the closed tables above.
func hopCypher(anchorLabel string, h topologyHop) string {
	evidence, resolution := "rl.evidence_source", edgeResolution
	if h.resolution != "" {
		evidence, resolution = "'graph_property_match'", "'"+h.resolution+"'"
	}
	return fmt.Sprintf(`MATCH (a:%s {uid: $uid})
%s
RETURN DISTINCT m.%s AS neighbor_id, head(labels(m)) AS neighbor_label,
       m.name AS name, m.namespace AS namespace, m.cluster_id AS cluster_id,
       m.resource_type AS resource_type, m.scope_id AS scope_id, m.repo_id AS repo_id,
       %s AS evidence_source, %s AS resolution_method
ORDER BY neighbor_id
LIMIT $limit`, anchorLabel, h.pattern, h.idProperty, evidence, resolution)
}

// TopologyCypherFor returns every hop statement for anchorLabel in hop order.
// GraphTopologyReader runs exactly these statements, and the Neo4j PROFILE
// proof plans them, so the two cannot drift.
func TopologyCypherFor(anchorLabel string) []string {
	hops := topologyHops[anchorLabel]
	out := make([]string, 0, len(hops))
	for _, h := range hops {
		out = append(out, hopCypher(anchorLabel, h))
	}
	return out
}
