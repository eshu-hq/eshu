// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"fmt"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
)

const (
	// Phase names the live Kubernetes topology projection phase in statement
	// metadata.
	Phase = "kubernetes_topology"

	// EvidenceSource stamps every node and edge the topology materializer owns,
	// so scoped retracts never disturb another writer's graph state.
	EvidenceSource = "reducer/kubernetes-topology"

	// WorkloadLabel is the existing live workload label; the topology writer
	// only MATCHes it as an edge endpoint and never MERGEs or deletes it.
	WorkloadLabel = "KubernetesWorkload"
	// ServiceLabel labels live Service nodes.
	ServiceLabel = "KubernetesService"
	// IngressLabel labels live Ingress nodes.
	IngressLabel = "KubernetesIngress"
	// NodeLabel labels live cluster Node nodes.
	NodeLabel = "KubernetesNode"
	// PVCLabel labels live PersistentVolumeClaim nodes.
	PVCLabel = "KubernetesPVC"
	// SecretLabel labels metadata-only live Secret nodes.
	SecretLabel = "KubernetesSecret" // #nosec G101 -- graph edge-type/node-label constant, not a credential
	// ExternalSecretLabel labels live ExternalSecret and SecretProviderClass
	// nodes.
	ExternalSecretLabel = "KubernetesExternalSecret" // #nosec G101 -- graph edge-type/node-label constant, not a credential
	// GatewayRouteLabel labels live Gateway API route nodes.
	GatewayRouteLabel = "KubernetesGatewayRoute"
	// GitOpsApplicationLabel labels live GitOps controller application nodes.
	GitOpsApplicationLabel = "KubernetesGitOpsApplication"
	// CrossplaneResourceLabel labels live Crossplane platform/managed custom
	// resource nodes (#13461).
	CrossplaneResourceLabel = "KubernetesCrossplaneResource"
)

// nodeCommonProperties are carried by every topology node row.
var nodeCommonProperties = []string{
	"uid", "id", "cluster_id", "namespace", "name", "object_uid",
	"source_fact_id", "scope_id", "generation_id", "evidence_source",
}

// nodeLabels maps each topology label to the label-specific properties its
// upsert SETs on top of nodeCommonProperties; declaredProperties joins them.
// It stays a plain literal so the Ifá port scan can read it statically. The
// writer fills a missing key with nil so a property the object lost
// is cleared with SET prop = null, and it rejects an undeclared key so a
// Secret value or annotation can never reach the graph by accident.
var nodeLabels = map[string][]string{
	ServiceLabel: {"service_type", "cluster_ip", "selector", "load_balancer_hostnames"},
	IngressLabel: {"ingress_class", "hostnames", "load_balancer_hostnames", "tls_secret_names"},
	NodeLabel: {
		"provider_id", "instance_id", "availability_zone", "region",
		"instance_type", "nodegroup",
	},
	PVCLabel: {"storage_class", "volume_name", "phase", "csi_driver", "csi_volume_handle"},
	// SecretLabel stays metadata-only: no data, string_data, or key names.
	SecretLabel: {"secret_type", "observation_source"},
	ExternalSecretLabel: {
		"source_kind", "provider", "store_name", "store_kind",
		"target_secret_name", "remote_keys",
	},
	GatewayRouteLabel: {
		"route_kind", "gateway_class_name", "hostnames",
		"load_balancer_hostnames", "tls_secret_names",
	},
	GitOpsApplicationLabel: {
		"controller_kind", "repo_url", "source_repo_urls", "path", "target_revision",
		"destination_server", "destination_cluster_id", "destination_namespace",
		"tracking_id", "project", "sync_status", "health_status",
	},
	CrossplaneResourceLabel: {
		"kind", "api_version", "group_version_resource", "package_ref",
		"provider_ref_name", "credential_secret_name", "claim_ref_name",
		"composite_ref_name", "ready_status", "synced_status",
	},
}

// secretObservationSources is the closed set a KubernetesSecret row may carry.
var secretObservationSources = map[string]struct{}{"inferred_ref": {}, "live_metadata": {}}

// declaredProperties returns the closed property set of label, and false for
// a label outside the vocabulary.
func declaredProperties(label string) ([]string, bool) {
	extra, ok := nodeLabels[label]
	if !ok {
		return nil, false
	}
	out := make([]string, 0, len(nodeCommonProperties)+len(extra))
	out = append(out, nodeCommonProperties...)
	return append(out, extra...), true
}

// NodeLabels returns the topology node labels in sorted order.
func NodeLabels() []string {
	out := make([]string, 0, len(nodeLabels))
	for label := range nodeLabels {
		out = append(out, label)
	}
	sort.Strings(out)
	return out
}

// edgeShape is one allowed (source label, target label) pair for an edge type.
type edgeShape struct{ source, target string }

// edgeVocabulary is the closed intra-cluster edge vocabulary with the
// endpoint label pairs each type may connect. A row outside it is rejected,
// because both labels and the type are interpolated into the Cypher text.
var edgeVocabulary = map[string][]edgeShape{
	string(edgetype.OwnsWorkload):       {{WorkloadLabel, WorkloadLabel}},
	string(edgetype.RoutesToService):    {{IngressLabel, ServiceLabel}, {GatewayRouteLabel, ServiceLabel}},
	string(edgetype.SelectsPod):         {{ServiceLabel, WorkloadLabel}},
	string(edgetype.ScheduledOn):        {{WorkloadLabel, NodeLabel}},
	string(edgetype.MountsPVC):          {{WorkloadLabel, PVCLabel}},
	string(edgetype.UsesSecretRef):      {{WorkloadLabel, SecretLabel}, {IngressLabel, SecretLabel}, {GatewayRouteLabel, SecretLabel}},
	string(edgetype.MaterializesSecret): {{ExternalSecretLabel, SecretLabel}},
}

var edgeDescriptions = map[string]string{
	string(edgetype.OwnsWorkload):       "owner_reference workload ownership edge (GraphWriter in kubernetes/topology/writer.go)",
	string(edgetype.RoutesToService):    "ingress or gateway route backend service edge (GraphWriter in kubernetes/topology/writer.go)",
	string(edgetype.SelectsPod):         "collector selector_match service-to-pod edge (GraphWriter in kubernetes/topology/writer.go)",
	string(edgetype.ScheduledOn):        "pod nodeName scheduling edge (GraphWriter in kubernetes/topology/writer.go)",
	string(edgetype.MountsPVC):          "workload persistent volume claim mount edge (GraphWriter in kubernetes/topology/writer.go)",
	string(edgetype.UsesSecretRef):      "workload, ingress, or route secret reference edge (GraphWriter in kubernetes/topology/writer.go)",
	string(edgetype.MaterializesSecret): "external secret target secret edge (GraphWriter in kubernetes/topology/writer.go)",
}

// RelationshipTypes returns the closed intra-cluster edge vocabulary keyed by
// type and mapped to a short reason, for the materialized-edge family table.
func RelationshipTypes() map[string]string {
	out := make(map[string]string, len(edgeDescriptions))
	for relType, desc := range edgeDescriptions {
		out[relType] = desc
	}
	return out
}

func allowedEdge(relType, source, target string) bool {
	for _, shape := range edgeVocabulary[relType] {
		if shape.source == source && shape.target == target {
			return true
		}
	}
	return false
}

// edgeSourceLabels returns every label that sources at least one edge type,
// sorted, so retracts can anchor on each source label without a label
// disjunction.
func edgeSourceLabels() []string {
	seen := map[string]struct{}{}
	for _, shapes := range edgeVocabulary {
		for _, shape := range shapes {
			seen[shape.source] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for label := range seen {
		out = append(out, label)
	}
	sort.Strings(out)
	return out
}

// edgeAlternation is the typed [rel:A|B|...] alternation naming the whole
// vocabulary, in sorted order.
func edgeAlternation() string {
	types := make([]string, 0, len(edgeVocabulary))
	for relType := range edgeVocabulary {
		types = append(types, relType)
	}
	sort.Strings(types)
	return strings.Join(types, "|")
}

// nodeUpsertCypherByLabel holds one static Cypher upsert template per topology
// node label so every row.<key> reference is statically inspectable by the
// write-path row-key guard (go/tools/internal/goldengate/row_keys_test.go) and every
// declared property is explicitly assigned (clearing dropped properties to null).
// #nosec G101 -- static Cypher node-upsert templates for Kubernetes topology labels, not credentials
var nodeUpsertCypherByLabel = map[string]string{
	ServiceLabel: `UNWIND $rows AS row
MERGE (n:KubernetesService {uid: row.uid})
SET n.id = row.id,
    n.cluster_id = row.cluster_id,
    n.namespace = row.namespace,
    n.name = row.name,
    n.object_uid = row.object_uid,
    n.source_fact_id = row.source_fact_id,
    n.scope_id = row.scope_id,
    n.generation_id = row.generation_id,
    n.evidence_source = row.evidence_source,
    n.service_type = row.service_type,
    n.cluster_ip = row.cluster_ip,
    n.selector = row.selector,
    n.load_balancer_hostnames = row.load_balancer_hostnames`,
	IngressLabel: `UNWIND $rows AS row
MERGE (n:KubernetesIngress {uid: row.uid})
SET n.id = row.id,
    n.cluster_id = row.cluster_id,
    n.namespace = row.namespace,
    n.name = row.name,
    n.object_uid = row.object_uid,
    n.source_fact_id = row.source_fact_id,
    n.scope_id = row.scope_id,
    n.generation_id = row.generation_id,
    n.evidence_source = row.evidence_source,
    n.ingress_class = row.ingress_class,
    n.hostnames = row.hostnames,
    n.load_balancer_hostnames = row.load_balancer_hostnames,
    n.tls_secret_names = row.tls_secret_names`,
	NodeLabel: `UNWIND $rows AS row
MERGE (n:KubernetesNode {uid: row.uid})
SET n.id = row.id,
    n.cluster_id = row.cluster_id,
    n.namespace = row.namespace,
    n.name = row.name,
    n.object_uid = row.object_uid,
    n.source_fact_id = row.source_fact_id,
    n.scope_id = row.scope_id,
    n.generation_id = row.generation_id,
    n.evidence_source = row.evidence_source,
    n.provider_id = row.provider_id,
    n.instance_id = row.instance_id,
    n.availability_zone = row.availability_zone,
    n.region = row.region,
    n.instance_type = row.instance_type,
    n.nodegroup = row.nodegroup`,
	PVCLabel: `UNWIND $rows AS row
MERGE (n:KubernetesPVC {uid: row.uid})
SET n.id = row.id,
    n.cluster_id = row.cluster_id,
    n.namespace = row.namespace,
    n.name = row.name,
    n.object_uid = row.object_uid,
    n.source_fact_id = row.source_fact_id,
    n.scope_id = row.scope_id,
    n.generation_id = row.generation_id,
    n.evidence_source = row.evidence_source,
    n.storage_class = row.storage_class,
    n.volume_name = row.volume_name,
    n.phase = row.phase,
    n.csi_driver = row.csi_driver,
    n.csi_volume_handle = row.csi_volume_handle`,
	SecretLabel: `UNWIND $rows AS row
MERGE (n:KubernetesSecret {uid: row.uid})
SET n.id = row.id,
    n.cluster_id = row.cluster_id,
    n.namespace = row.namespace,
    n.name = row.name,
    n.object_uid = row.object_uid,
    n.source_fact_id = row.source_fact_id,
    n.scope_id = row.scope_id,
    n.generation_id = row.generation_id,
    n.evidence_source = row.evidence_source,
    n.secret_type = row.secret_type,
    n.observation_source = row.observation_source`,
	ExternalSecretLabel: `UNWIND $rows AS row
MERGE (n:KubernetesExternalSecret {uid: row.uid})
SET n.id = row.id,
    n.cluster_id = row.cluster_id,
    n.namespace = row.namespace,
    n.name = row.name,
    n.object_uid = row.object_uid,
    n.source_fact_id = row.source_fact_id,
    n.scope_id = row.scope_id,
    n.generation_id = row.generation_id,
    n.evidence_source = row.evidence_source,
    n.source_kind = row.source_kind,
    n.provider = row.provider,
    n.store_name = row.store_name,
    n.store_kind = row.store_kind,
    n.target_secret_name = row.target_secret_name,
    n.remote_keys = row.remote_keys`,
	GatewayRouteLabel: `UNWIND $rows AS row
MERGE (n:KubernetesGatewayRoute {uid: row.uid})
SET n.id = row.id,
    n.cluster_id = row.cluster_id,
    n.namespace = row.namespace,
    n.name = row.name,
    n.object_uid = row.object_uid,
    n.source_fact_id = row.source_fact_id,
    n.scope_id = row.scope_id,
    n.generation_id = row.generation_id,
    n.evidence_source = row.evidence_source,
    n.route_kind = row.route_kind,
    n.gateway_class_name = row.gateway_class_name,
    n.hostnames = row.hostnames,
    n.load_balancer_hostnames = row.load_balancer_hostnames,
    n.tls_secret_names = row.tls_secret_names`,
	GitOpsApplicationLabel: `UNWIND $rows AS row
MERGE (n:KubernetesGitOpsApplication {uid: row.uid})
SET n.id = row.id,
    n.cluster_id = row.cluster_id,
    n.namespace = row.namespace,
    n.name = row.name,
    n.object_uid = row.object_uid,
    n.source_fact_id = row.source_fact_id,
    n.scope_id = row.scope_id,
    n.generation_id = row.generation_id,
    n.evidence_source = row.evidence_source,
    n.controller_kind = row.controller_kind,
    n.repo_url = row.repo_url,
    n.source_repo_urls = row.source_repo_urls,
    n.path = row.path,
    n.target_revision = row.target_revision,
    n.destination_server = row.destination_server,
    n.destination_cluster_id = row.destination_cluster_id,
    n.destination_namespace = row.destination_namespace,
    n.tracking_id = row.tracking_id,
    n.project = row.project,
    n.sync_status = row.sync_status,
    n.health_status = row.health_status`,
	CrossplaneResourceLabel: `UNWIND $rows AS row
MERGE (n:KubernetesCrossplaneResource {uid: row.uid})
SET n.id = row.id,
    n.cluster_id = row.cluster_id,
    n.namespace = row.namespace,
    n.name = row.name,
    n.object_uid = row.object_uid,
    n.source_fact_id = row.source_fact_id,
    n.scope_id = row.scope_id,
    n.generation_id = row.generation_id,
    n.evidence_source = row.evidence_source,
    n.kind = row.kind,
    n.api_version = row.api_version,
    n.group_version_resource = row.group_version_resource,
    n.package_ref = row.package_ref,
    n.provider_ref_name = row.provider_ref_name,
    n.credential_secret_name = row.credential_secret_name,
    n.claim_ref_name = row.claim_ref_name,
    n.composite_ref_name = row.composite_ref_name,
    n.ready_status = row.ready_status,
    n.synced_status = row.synced_status`,
}

func nodeUpsertCypher(label string) string {
	return nodeUpsertCypherByLabel[label]
}

// edgeUpsertCypherFormat is the MATCH-MATCH-MERGE template; the verbs fill the
// source label, target label, and relationship type, all screened against
// edgeVocabulary first. Two MATCHes precede the MERGE, so a row whose endpoint
// node is absent writes nothing and never fabricates a node.
const edgeUpsertCypherFormat = `UNWIND $rows AS row
MATCH (source:%s {uid: row.source_uid})
MATCH (target:%s {uid: row.target_uid})
MERGE (source)-[rel:%s]->(target)
SET rel.resolution_method = row.resolution_method,
    rel.cluster_id = row.cluster_id,
    rel.scope_id = row.scope_id,
    rel.generation_id = row.generation_id,
    rel.evidence_source = row.evidence_source`

// CanonicalEdgeUpsertCypherFormat is the identity template the
// kubernetes_topology materialized-edge family holds.
const CanonicalEdgeUpsertCypherFormat = edgeUpsertCypherFormat

// staleEdgesCypher retracts this producer's prior-generation edges from every
// source node of one label in one cluster.
func staleEdgesCypher(label string) string {
	return fmt.Sprintf(`MATCH (s:%s {cluster_id: $cluster_id})
CALL {
  WITH s
  WITH s
  MATCH (s)-[rel:%s]->()
  WHERE rel.scope_id = $scope_id
    AND rel.evidence_source = $evidence_source
    AND coalesce(rel.generation_id, '') <> $generation_id
  DELETE rel
}`, label, edgeAlternation())
}

// staleEdgesBySourceCypher retracts prior-generation edges from the named
// source nodes only; a partial snapshot uses it so edges of unobserved
// objects survive.
func staleEdgesBySourceCypher(label string) string {
	return fmt.Sprintf(`MATCH (s:%s)
WHERE s.uid IN $uids
CALL {
  WITH s
  WITH s
  MATCH (s)-[rel:%s]->()
  WHERE rel.scope_id = $scope_id
    AND rel.evidence_source = $evidence_source
    AND coalesce(rel.generation_id, '') <> $generation_id
  DELETE rel
}`, label, edgeAlternation())
}

// staleNodesCypher removes this producer's nodes of one label that the
// current complete cluster snapshot did not refresh.
func staleNodesCypher(label string) string {
	return fmt.Sprintf(`MATCH (n:%s {cluster_id: $cluster_id})
WHERE n.evidence_source = $evidence_source
  AND coalesce(n.generation_id, '') <> $generation_id
DETACH DELETE n`, label)
}

// absentNodesCypher removes this producer's nodes of one label in clusterID
// whose uid is not in keep_uids. Used on complete snapshots so both
// prior-generation stale nodes and same-generation reopened nodes that stopped
// materializing (such as excluded ApplicationSet templates) are retracted.
func absentNodesCypher(label string) string {
	return fmt.Sprintf(`MATCH (n:%s {cluster_id: $cluster_id})
WHERE n.evidence_source = $evidence_source
  AND NOT n.uid IN $keep_uids
DETACH DELETE n`, label)
}

// RetractStaleEdgesCypher is the family's primary held retract (the
// KubernetesWorkload-anchored stale sweep).
var RetractStaleEdgesCypher = staleEdgesCypher(WorkloadLabel)

// RetractEdgeVariants returns every other held edge retract: the stale sweep
// for each remaining source label plus the by-source variant for every
// source label. Each names the whole vocabulary, so the drift guard can pin it.
func RetractEdgeVariants() []string {
	var out []string
	for _, label := range edgeSourceLabels() {
		if label != WorkloadLabel {
			out = append(out, staleEdgesCypher(label))
		}
	}
	for _, label := range edgeSourceLabels() {
		out = append(out, staleEdgesBySourceCypher(label))
	}
	return out
}
