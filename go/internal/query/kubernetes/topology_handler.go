// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"net/http"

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
	// GrantFiltered counts neighbors withheld because the caller holds no
	// grant on their scope or repository.
	GrantFiltered int `json:"grant_filtered"`
}

// TopologyResult is the bounded live Kubernetes topology of one object.
type TopologyResult struct {
	Anchor     ResourceRow                `json:"anchor"`
	GraphLabel string                     `json:"graph_label"`
	Sections   map[string]TopologySection `json:"sections"`
	Limit      int                        `json:"section_limit"`
}

// BuildTopology reads and bounds the neighborhood of anchor. It returns the
// result and the omissions to attach to the truth envelope. A kind with no
// graph label yields empty sections and one "graph" omission.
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
	neighbors, err := reader.ReadTopology(r.Context(), label, anchor.ObjectID, sectionLimit+1)
	if err != nil {
		return TopologyResult{}, nil, err
	}
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	held := map[string]int{}
	for _, n := range neighbors {
		sec := result.Sections[n.Section]
		if !neighborAllowed(access, n) {
			sec.GrantFiltered++
			result.Sections[n.Section] = sec
			continue
		}
		held[n.Section]++
		if len(sec.Neighbors) < sectionLimit {
			sec.Neighbors = append(sec.Neighbors, n)
		} else {
			sec.Truncated = true
		}
		result.Sections[n.Section] = sec
	}
	var omissions []querycontract.TruthOmission
	for _, name := range TopologySections {
		sec := result.Sections[name]
		sec.Count = len(sec.Neighbors)
		result.Sections[name] = sec
		if sec.Truncated {
			omissions = append(omissions, querycontract.TruthOmission{Section: name, Detail: "omitted", Total: held[name]})
		}
		if sec.GrantFiltered > 0 {
			omissions = append(omissions, querycontract.TruthOmission{Section: name + ".grant_filtered", Detail: "omitted", Total: sec.GrantFiltered})
		}
	}
	return result, omissions, nil
}

// neighborAllowed applies the caller's grant to a neighbor: an unscoped
// caller sees every neighbor; a scoped caller sees one whose scope_id or
// repo_id (or Repository id) is granted. A neighbor with neither fails closed.
func neighborAllowed(access querycontract.RepositoryAccessFilter, n TopologyNeighbor) bool {
	if !access.Scoped() {
		return true
	}
	if n.Label == "Repository" && access.AllowsRepositoryID(n.ID) {
		return true
	}
	return access.AllowsRepositoryID(n.ScopeID) || access.AllowsRepositoryID(n.RepoID)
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
