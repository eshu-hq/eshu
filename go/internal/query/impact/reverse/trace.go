// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reverse

import (
	"context"
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	"github.com/eshu-hq/eshu/go/internal/query/impact/deployment"
	"github.com/eshu-hq/eshu/go/internal/query/impact/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// ResolveTraceStartAnchor resolves trace_resource_to_code's start token via
// legacyResolve (which indexes DNSRecord by uid/record_name/normalized_record_name as
// well as all other resource labels) and fails closed on ambiguous DNSRecord
// matches before any path traversal executes.
func ResolveTraceStartAnchor(
	ctx context.Context,
	graph querycontract.GraphQuery,
	checker ownership.Checker,
	access querycontract.RepositoryAccessFilter,
	startReq string,
	legacyResolve func() (*deployment.ResolvedImpactAnchor, error),
) (*deployment.ResolvedImpactAnchor, []map[string]any, error) {
	if access.Empty() {
		return nil, nil, nil
	}
	if legacyResolve == nil {
		return nil, nil, nil
	}
	start, err := legacyResolve()
	if err != nil || start == nil {
		return start, nil, err
	}
	if start.Label != "DNSRecord" {
		return start, nil, nil
	}
	candidates, err := LookupDNSCandidates(ctx, graph, startReq, deployment.ImpactAnchorCandidateLimit)
	if err != nil {
		return nil, nil, err
	}
	granted, err := FilterDNSCandidatesForAccess(ctx, checker, access, candidates)
	if err != nil {
		return nil, nil, err
	}
	if len(granted) == 0 {
		return nil, nil, nil
	}
	if len(granted) > 1 {
		cands := make([]map[string]any, 0, len(granted))
		for _, cand := range granted {
			cands = append(cands, cand.Map())
		}
		return nil, cands, nil
	}
	c := granted[0]
	return &deployment.ResolvedImpactAnchor{
		ID:     c.ID,
		UID:    c.UID,
		Name:   c.Name,
		Label:  "DNSRecord",
		Labels: []string{"DNSRecord"},
		RepoID: c.OwningRepoID,
	}, nil, nil
}

// WriteTraceAmbiguousDNSError writes the fail-closed 409 Conflict ambiguous-DNS error envelope.
func WriteTraceAmbiguousDNSError(w http.ResponseWriter, r *http.Request, cands []map[string]any) {
	querycontract.WriteErrorEnvelope(w, r, http.StatusConflict, &querycontract.ErrorEnvelope{
		Code:       querycontract.ErrorCodeAmbiguous,
		Message:    "multiple DNS records match start selector; specify exact record UID",
		Capability: "platform_impact.resource_to_code",
		Details:    map[string]any{"candidates": cands},
	})
}

// AttachReverseTraceProvenance loads DNS metadata/targets and structured reverse
// provenance (provisioning_repo, build_repo, consuming_workloads) onto trace_resource_to_code
// responses and merges newly discovered repository paths into paths.
func AttachReverseTraceProvenance(
	ctx context.Context,
	graph querycontract.GraphQuery,
	checker ownership.Checker,
	access querycontract.RepositoryAccessFilter,
	start *deployment.ResolvedImpactAnchor,
	limit int,
	resp map[string]any,
	paths *[]map[string]any,
) error {
	if start == nil || graph == nil {
		return nil
	}
	var cloudUIDs, stateUIDs []string
	var dnsTargets []map[string]any
	var dnsOwnerRepo string
	var dnsTruncated bool
	switch start.Label {
	case "DNSRecord":
		meta, targets, targetUIDs, dTrunc, err := ResolveDNSMetadataAndTargets(ctx, graph, checker, access, querycontract.FirstNonEmptyString(start.UID, start.ID), limit)
		if err != nil {
			return err
		}
		dnsTruncated = dTrunc
		if len(meta) > 0 {
			resp["dns_metadata"] = meta
		}
		if len(targets) > 0 {
			resp["dns_targets"] = targets
		}
		dnsTargets = targets
		cloudUIDs = targetUIDs
		dnsOwnerRepo = querycontract.StringVal(meta, "owning_repo_id")
	case "CloudResource":
		cloudUIDs = []string{querycontract.FirstNonEmptyString(start.UID, start.ID)}
	case "TerraformStateResource":
		stateUIDs = []string{start.ID}
	default:
		return nil
	}
	prov, err := LoadReverseProvenance(ctx, graph, access, cloudUIDs, stateUIDs, dnsOwnerRepo, DNSEdgeHopPrefix(dnsTargets), limit)
	if err != nil {
		return err
	}
	if len(prov.ProvisioningRepo) > 0 {
		resp["provisioning_repo"] = prov.ProvisioningRepo
	}
	if len(prov.BuildRepo) > 0 {
		resp["build_repo"] = prov.BuildRepo
	}
	if len(prov.ConsumingWorkloads) > 0 {
		resp["consuming_workloads"] = prov.ConsumingWorkloads
	}
	seenRepo := make(map[string]struct{}, len(*paths))
	for _, p := range *paths {
		if id := querycontract.StringVal(p, "repo_id"); id != "" {
			seenRepo[id] = struct{}{}
		}
	}
	pathTruncated := false
	for _, dp := range prov.DerivedPaths {
		id := querycontract.StringVal(dp, "repo_id")
		if id == "" {
			continue
		}
		if _, exists := seenRepo[id]; exists {
			continue
		}
		if limit > 0 && len(*paths) >= limit {
			pathTruncated = true
			break
		}
		seenRepo[id] = struct{}{}
		*paths = append(*paths, dp)
	}
	resp["paths"] = *paths
	resp["count"] = len(*paths)
	existingTruncated, _ := resp["truncated"].(bool)
	resp["truncated"] = existingTruncated || dnsTruncated || prov.Truncated || pathTruncated
	return nil
}

// DNSEdgeHopPrefix builds the leading ROUTES_TO/IN_ZONE hop marker for DNS-derived provenance paths.
func DNSEdgeHopPrefix(dnsTargets []map[string]any) []map[string]any {
	if len(dnsTargets) == 0 {
		return nil
	}
	edgeType := querycontract.StringVal(dnsTargets[0], "edge_type")
	if edgeType == "" {
		edgeType = string(edgetype.RoutesTo)
	}
	return []map[string]any{{"type": edgeType, "reason": "dns_target"}}
}
