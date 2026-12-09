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
		"controller_kind", "repo_url", "path", "target_revision",
		"destination_namespace", "tracking_id", "project", "sync_status", "health_status",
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
	string(edgetype.SyncsResource):      {{GitOpsApplicationLabel, WorkloadLabel}},
}

var edgeDescriptions = map[string]string{
	string(edgetype.OwnsWorkload):       "owner_reference workload ownership edge (GraphWriter in kubernetes/topology/writer.go)",
	string(edgetype.RoutesToService):    "ingress or gateway route backend service edge (GraphWriter in kubernetes/topology/writer.go)",
	string(edgetype.SelectsPod):         "collector selector_match service-to-pod edge (GraphWriter in kubernetes/topology/writer.go)",
	string(edgetype.ScheduledOn):        "pod nodeName scheduling edge (GraphWriter in kubernetes/topology/writer.go)",
	string(edgetype.MountsPVC):          "workload persistent volume claim mount edge (GraphWriter in kubernetes/topology/writer.go)",
	string(edgetype.UsesSecretRef):      "workload, ingress, or route secret reference edge (GraphWriter in kubernetes/topology/writer.go)",
	string(edgetype.MaterializesSecret): "external secret target secret edge (GraphWriter in kubernetes/topology/writer.go)",
	string(edgetype.SyncsResource):      "Argo CD application to synced live workload edge (GraphWriter in kubernetes/topology/writer.go)",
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

// anchor-census: dynamic-label writer; label set bounded by TestInterpolatedLabelsAreAnchorLabels
func nodeUpsertCypher(label string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "UNWIND $rows AS row\nMERGE (n:%s {uid: row.uid})\nSET ", label)
	first := true
	declared, _ := declaredProperties(label)
	for _, key := range declared {
		if key == "uid" {
			continue
		}
		if !first {
			b.WriteString(",\n    ")
		}
		first = false
		fmt.Fprintf(&b, "n.%s = row.%s", key, key)
	}
	return b.String()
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
