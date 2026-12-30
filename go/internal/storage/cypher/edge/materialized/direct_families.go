// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package materialized

import (
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/crossplane"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/image"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/security/group"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/dns"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/cloudflare"
	cypherincidentwriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/incident"
	cypherobswriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/observability"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/kubernetes/topology"
)

// multiTypeDirectMaterializedEdgeFamilies indexes the direct-materialization
// families that own more than one relationship type (#6228 split verdict).
// Membership requires a held, exactly-scoped retract: either an edge-scoped
// alternation (scope_id plus evidence_source) or a node-detach on a
// sole-creator evidence label (kind A). The drift guard pins predicate shape
// on this table per RetractKind.
// It sits beside singleTypeMaterializedEdgeFamilies rather than inside it so
// TestSingleTypeFamiliesDeclareExactlyOneType keeps its exactly-one meaning:
// a second type here is a multi-type family with its own reasoning, never a
// quiet append to the single-type premise. Each entry carries the same
// retract-contract fields (RetractKind, RetractCypher plus RetractVariants,
// IdentityCypher), and the drift guard ranges over both tables with the same
// RetractKind dispatch. The resolver consults this table only through explicit
// switch arms in ifa.MaterializedEdgeDomainEdgeTypes, following the code_calls
// precedent, so registering here never silently widens the default lookup.
var multiTypeDirectMaterializedEdgeFamilies = map[string]materializedEdgeFamily{
	// incident_routing_evidence is the multi-type evidenceNodeDetach family
	// (#6228 split verdict, kind A): three routing-slot types hanging off
	// private IncidentRoutingEvidence nodes, reaped by DETACH DELETE with the
	// edges cascading. The slot-to-type map the write path screens each row
	// against is the derivation source the drift guard reads.
	"incident_routing_evidence": {
		EdgeTypes: map[string]string{
			"HAS_INTENDED_ROUTING": "intended routing edge (IncidentRoutingEvidenceWriter in edge/writer/incident/routing.go)",
			"HAS_APPLIED_ROUTING":  "applied routing edge (IncidentRoutingEvidenceWriter in edge/writer/incident/routing.go)",
			"HAS_LIVE_ROUTING":     "live routing edge (IncidentRoutingEvidenceWriter in edge/writer/incident/routing.go)",
		},
		RetractKind:    retractKindEvidenceNodeDetach,
		RetractCypher:  cypherincidentwriter.RetractIncidentRoutingEvidenceCypher,
		IdentityCypher: cypherincidentwriter.CanonicalIncidentRoutingEvidenceUpsertCypherFormat,
	},
	// observability_coverage is a closed-vocabulary relAlternation family
	// (#6228 split verdict, kind C): five AWS_COVERS_<signal> types named in
	// both retract variants. The vocabulary the write path screens each row
	// against is the derivation source the drift guard reads.
	"observability_coverage": {
		EdgeTypes: map[string]string{
			"AWS_COVERS_alarm":           "alarm coverage edge (ObservabilityCoverageEdgeWriter in edge/writer/observability/coverage.go)",
			"AWS_COVERS_composite_alarm": "composite alarm coverage edge (ObservabilityCoverageEdgeWriter in edge/writer/observability/coverage.go)",
			"AWS_COVERS_dashboard":       "dashboard coverage edge (ObservabilityCoverageEdgeWriter in edge/writer/observability/coverage.go)",
			"AWS_COVERS_log_group":       "log group coverage edge (ObservabilityCoverageEdgeWriter in edge/writer/observability/coverage.go)",
			"AWS_COVERS_trace_sampling":  "trace sampling coverage edge (ObservabilityCoverageEdgeWriter in edge/writer/observability/coverage.go)",
		},
		RetractCypher: cypherobswriter.RetractObservabilityCoverageEdgesCypher,
		RetractVariants: []string{
			cypherobswriter.RetractObservabilityCoverageEdgesByUIDsCypher,
		},
		IdentityCypher: cypherobswriter.CanonicalObservabilityCoverageEdgeUpsertCypherFormat,
	},
	// security_group_sg_rule is a closed-vocabulary relAlternation family
	// (#6228 split verdict, kind C): ALLOWS_INGRESS and ALLOWS_EGRESS named in
	// both SG -> rule retract variants (full-scope plus ledger-anchored
	// ByUIDs). The direction vocabulary the write path screens each row
	// against is the derivation source the drift guard reads. The sibling TO
	// family (security_group_rule_endpoint) is a separate family with its own
	// single-type retract and is not covered here.
	"security_group_sg_rule": {
		EdgeTypes: map[string]string{
			"ALLOWS_INGRESS": "ingress direction edge (SecurityGroupReachabilityWriter in cloud/aws/security/group/security_reachability_edge_writer.go)",
			"ALLOWS_EGRESS":  "egress direction edge (SecurityGroupReachabilityWriter in cloud/aws/security/group/security_reachability_edge_writer.go)",
		},
		RetractCypher: group.RetractSecurityGroupSGRuleEdgesCypher,
		RetractVariants: []string{
			group.RetractSecurityGroupSGRuleEdgesByUIDsCypher,
		},
		IdentityCypher: group.CanonicalSecurityGroupSGRuleEdgeUpsertCypherFormat,
	},
	"cloud_resource_container_image": {
		EdgeTypes:      image.CloudResourceContainerImageRelationshipTypes(),
		RetractKind:    retractKindRelAlternation,
		RetractCypher:  image.RetractCloudResourceContainerImageEdgesCypher,
		IdentityCypher: image.CanonicalCloudResourceContainerImageEdgeUpsertCypherFormat,
	},
	"cloud_dns": {
		EdgeTypes:     dns.DNSRelationshipTypes(),
		RetractKind:   retractKindRelAlternation,
		RetractCypher: dns.RetractDNSRecordEdgesCypher,
		RetractVariants: []string{
			dns.RetractStaleDNSRecordEdgesCypher,
			dns.RetractDNSRecordEdgesByUIDsCypher,
		},
		IdentityCypher: dns.CanonicalDNSRecordEdgeUpsertCypherFormat,
	},
	"cloudflare_origin_edges": {
		EdgeTypes:     cloudflare.CloudflareRelationshipTypes(),
		RetractKind:   retractKindRelAlternation,
		RetractCypher: cloudflare.RetractCloudflareEdgesCypher,
		RetractVariants: []string{
			cloudflare.RetractStaleCloudflareEdgesCypher,
		},
		IdentityCypher: cloudflare.CanonicalCloudflareEdgeUpsertCypherFormat,
	},
	// crossplane_satisfied_by owns both SATISFIED_BY (K8sResource ->
	// CrossplaneXRD) and IMPLEMENTS (CrossplaneComposition -> CrossplaneXRD)
	// (#13461). Both retract variants name the full alternation with
	// scope_id and evidence_source predicates.
	"crossplane_satisfied_by": {
		EdgeTypes:       crossplane.MaterializedEdgeTypes(),
		RetractKind:     retractKindRelAlternation,
		RetractCypher:   crossplane.RetractSatisfiedByEdgesCypher,
		RetractVariants: []string{crossplane.RetractCompositionImplementsEdgesCypher},
		IdentityCypher:  crossplane.SatisfiedByEdgeUpsertCypher,
	},
	// kubernetes_topology is the closed-vocabulary relAlternation family for
	// the live intra-cluster Kubernetes edges (#12231). Every held retract
	// anchors on one source label and names the whole vocabulary, so a
	// variant per source label (stale sweep plus by-source) is held.
	"kubernetes_topology": {
		EdgeTypes:       topology.RelationshipTypes(),
		RetractKind:     retractKindRelAlternation,
		RetractCypher:   topology.RetractStaleEdgesCypher,
		RetractVariants: topology.RetractEdgeVariants(),
		IdentityCypher:  topology.CanonicalEdgeUpsertCypherFormat,
	},
	// kubernetes_topology_bridges is the closed-vocabulary relAlternation
	// family for the live Kubernetes cross-domain bridges (#12231, #13458).
	// Every held retract anchors on one source label (or inbound
	// KubernetesWorkload target for cross-cluster SYNCS_RESOURCE) and names
	// the whole bridge alternation with the scope_id plus evidence_source
	// fence, so other families' EXPOSED_VIA/DEPLOYS_FROM edges survive.
	"kubernetes_topology_bridges": {
		EdgeTypes:       topology.BridgeRelationshipTypes(),
		RetractKind:     retractKindRelAlternation,
		RetractCypher:   topology.BridgeRetractVariants()[0],
		RetractVariants: topology.BridgeRetractVariants()[1:],
		IdentityCypher:  topology.CanonicalBridgeUpsertCypherFormat,
	},
}

// MultiTypeDirectMaterializedEdgeFamilyNames returns the registered multi-type
// direct family names, so callers and tests can enumerate coverage without
// importing the table itself.
func MultiTypeDirectMaterializedEdgeFamilyNames() []string {
	out := make([]string, 0, len(multiTypeDirectMaterializedEdgeFamilies))
	for family := range multiTypeDirectMaterializedEdgeFamilies {
		out = append(out, family)
	}
	return out
}

// MultiTypeDirectMaterializedEdgeTypes returns the relationship types the named
// multi-type direct family materializes, keyed by type and mapped to a short
// reason. It fails closed like SingleTypeMaterializedEdgeTypes: an empty set
// would make the live gate assert zero edges and pass any graph vacuously.
func MultiTypeDirectMaterializedEdgeTypes(family string) (map[string]string, bool) {
	entry, ok := multiTypeDirectMaterializedEdgeFamilies[family]
	if !ok {
		return nil, false
	}
	out := make(map[string]string, len(entry.EdgeTypes))
	for edgeType, reason := range entry.EdgeTypes {
		out[edgeType] = reason
	}
	return out, true
}
