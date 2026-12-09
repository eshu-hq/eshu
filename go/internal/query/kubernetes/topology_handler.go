// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"net/http"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// topologyRoute is a standalone declaration so scripts/verify-openapi.sh can
// resolve the HandleFunc constant.
const topologyRoute = "GET /api/v0/kubernetes/topology/{object_id}"

const (
	// TopologySectionLimit caps the neighbors each section returns.
	TopologySectionLimit = 25

	topologyGraphUnavailableMessage = "kubernetes topology requires the canonical graph"
	topologyFailedMessage           = "read kubernetes topology failed"
)

// TopologySection is one bounded neighborhood section.
type TopologySection struct {
	Neighbors []TopologyNeighbor `json:"neighbors"`
	Count     int                `json:"count"`
	Truncated bool               `json:"truncated"`
	// GrantFiltered is the exact count of distinct neighbors each hop withheld
	// under the grant, summed over the section's hops. Within a hop, a
	// neighbor any matched path admits is shown, not withheld.
	GrantFiltered int `json:"grant_filtered"`
}

// TopologyResult is the bounded live Kubernetes topology of one object.
type TopologyResult struct {
	Anchor     ResourceRow                `json:"anchor"`
	GraphLabel string                     `json:"graph_label"`
	Sections   map[string]TopologySection `json:"sections"`
	Limit      int                        `json:"section_limit"`
}

// BuildTopology reads and bounds the neighborhood of anchor under the
// request's grant. It returns the result and the omissions to attach to the
// truth envelope. A kind with no graph label yields empty sections and one
// "graph" omission. Each hop applies the grant before its own limit, so a
// section is truncated only by granted neighbors, and GrantFiltered comes from
// the graph's exact withheld counts.
func BuildTopology(r *http.Request, reader TopologyReader, anchor ResourceRow, sectionLimit int) (TopologyResult, []querycontract.TruthOmission, error) {
	result := TopologyResult{Anchor: anchor, Sections: map[string]TopologySection{}, Limit: sectionLimit}
	for _, s := range TopologySections {
		result.Sections[s] = TopologySection{Neighbors: []TopologyNeighbor{}}
	}
	label, ok := GraphLabelForKind(anchor.Kind)
	if !ok {
		return result, []querycontract.TruthOmission{{Section: "graph", Detail: "omitted", Total: 0}}, nil
	}
	result.GraphLabel = label
	read, err := reader.ReadTopology(r.Context(), label, anchor.ObjectID, grantFromRequest(r), sectionLimit+1)
	if err != nil {
		return TopologyResult{}, nil, err
	}
	held := map[string]int{}
	for _, n := range read.Neighbors {
		sec := result.Sections[n.Section]
		held[n.Section]++
		if len(sec.Neighbors) < sectionLimit {
			sec.Neighbors = append(sec.Neighbors, n)
		} else {
			sec.Truncated = true
		}
		result.Sections[n.Section] = sec
	}
	var omissions []querycontract.TruthOmission
	attrs := make([]attribute.KeyValue, 0, len(TopologySections))
	for _, name := range TopologySections {
		sec := result.Sections[name]
		sec.Count = len(sec.Neighbors)
		sec.GrantFiltered = read.Withheld[name]
		result.Sections[name] = sec
		attrs = append(attrs, attribute.Int("eshu.kubernetes_topology.grant_filtered."+name, sec.GrantFiltered))
		if sec.Truncated {
			omissions = append(omissions, querycontract.TruthOmission{Section: name, Detail: "omitted", Total: held[name]})
		}
		if sec.GrantFiltered > 0 {
			omissions = append(omissions, querycontract.TruthOmission{Section: name + ".grant_filtered", Detail: "omitted", Total: sec.GrantFiltered})
		}
	}
	trace.SpanFromContext(r.Context()).SetAttributes(attrs...)
	return result, omissions, nil
}

func (h *Handler) getTopology(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(r, telemetry.SpanQueryKubernetesTopology, topologyRoute, TopologyCapability)
	defer span.End()
	if !h.gateLiveObjects(w, r, TopologyCapability) {
		return
	}
	if h.Topology == nil {
		querycontract.WriteContractError(w, r, http.StatusServiceUnavailable, topologyGraphUnavailableMessage,
			querycontract.ErrorCodeBackendUnavailable, TopologyCapability, h.profile(), querycontract.RequiredProfile(TopologyCapability))
		return
	}
	objectID := r.PathValue("object_id")
	clusterID := querycontract.QueryParam(r, "cluster_id")
	if objectID == "" || len(objectID) > resourceFilterMaxBytes || len(clusterID) > resourceFilterMaxBytes {
		querycontract.WriteError(w, http.StatusBadRequest, "object_id is required and must be at most 512 bytes")
		return
	}
	grant := grantFromRequest(r)
	var anchors []ResourceRow
	if !grant.empty() {
		var err error
		anchors, err = h.LiveObjects.LookupLiveObjects(r.Context(), LiveObjectLookup{
			ObjectID: objectID, ClusterID: clusterID, Grant: grant, Limit: 2,
		})
		if err != nil {
			writeLiveReadFailure(w, r, err, TopologyCapability, topologyFailedMessage)
			return
		}
	}
	switch len(anchors) {
	case 0:
		querycontract.WriteContractError(w, r, http.StatusNotFound, "no live kubernetes object with this object_id is visible to the caller",
			querycontract.ErrorCodeNotFound, TopologyCapability, h.profile(), querycontract.RequiredProfile(TopologyCapability))
		return
	case 1:
	default:
		querycontract.WriteContractError(w, r, http.StatusConflict, "object_id matches live objects in more than one cluster; pass cluster_id",
			querycontract.ErrorCodeAmbiguous, TopologyCapability, h.profile(), querycontract.RequiredProfile(TopologyCapability))
		return
	}
	result, omissions, err := BuildTopology(r, h.Topology, anchors[0], TopologySectionLimit)
	if err != nil {
		writeLiveReadFailure(w, r, err, TopologyCapability, topologyFailedMessage)
		return
	}
	envelope := querycontract.BuildTruthEnvelope(h.profile(), TopologyCapability, querycontract.TruthBasisHybrid,
		"live object anchor from kubernetes_live_objects_current; neighbors from uid-anchored reads of the materialized Kubernetes topology graph, each hop with its evidence_source and resolution_method")
	envelope.Omissions = omissions
	querycontract.WriteSuccess(w, r, http.StatusOK, result, envelope)
}
