// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"fmt"
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query/impact/reverse"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
)

func resourceInvestigationResponse(
	req ResourceInvestigationRequest,
	resolution map[string]any,
	selected *ResourceInvestigationCandidate,
	workloads []map[string]any,
	incomingPaths []map[string]any,
	outgoingPaths []map[string]any,
	truncated bool,
) map[string]any {
	resp := map[string]any{
		"scope": map[string]any{
			"query":         req.Query,
			"resource_id":   req.ResourceID,
			"resource_type": req.ResourceType,
			"environment":   req.Environment,
		},
		"target_resolution":  resolution,
		"workloads":          workloads,
		"workload_count":     len(workloads),
		"provisioning_paths": append(append([]map[string]any{}, incomingPaths...), outgoingPaths...),
		"source_handles":     resourceSourceHandles(selected, incomingPaths, outgoingPaths),
		"recommended_next_calls": resourceInvestigationNextCalls(
			selected,
			workloads,
			incomingPaths,
			outgoingPaths,
		),
		"missing_evidence": resourceInvestigationMissingEvidence(selected, workloads, incomingPaths, outgoingPaths),
		"limitations":      resourceInvestigationLimitations(resolution, selected, workloads, incomingPaths, outgoingPaths),
		"coverage": map[string]any{
			"query_shape":    resourceInvestigationShape(selected),
			"max_depth":      req.MaxDepth,
			"limit":          req.Limit,
			"truncated":      truncated || querycontract.BoolVal(resolution, "truncated"),
			"workload_count": len(workloads),
			"path_count":     len(incomingPaths) + len(outgoingPaths),
		},
		"limit":          req.Limit,
		"max_depth":      req.MaxDepth,
		"truncated":      truncated || querycontract.BoolVal(resolution, "truncated"),
		"source_backend": "graph",
	}
	if selected != nil {
		resp["resource"] = selected.Map()
		resp["story"] = resourceInvestigationStory(selected, workloads, incomingPaths, outgoingPaths)
	}
	if req.Environment != "" {
		resp["environment"] = req.Environment
	}
	return resp
}

// sectionRead is the request the section loaders run with: each section reads
// offset+limit rows (probing one more), so the page cut afterwards is exact and
// a full probe reports more rows (#12741). Target resolution keeps req.Limit.
func (r ResourceInvestigationRequest) sectionRead() ResourceInvestigationRequest {
	r.Limit = r.Offset + r.Limit
	return r
}

// resourceInvestigationPage is one offset page of the workload and
// provisioning-path sections; every section skips the same offset.
type resourceInvestigationPage struct {
	workloads []map[string]any
	incoming  []map[string]any
	outgoing  []map[string]any
	// consumers is the paged cloud_consumers section; set only for
	// CloudResource anchors through withCloudConsumers.
	consumers []map[string]any
	// hasCloudConsumers records verified consumers before the offset slice,
	// so a page past them still clears the usage-missing marker.
	hasCloudConsumers bool
	pager             impactSectionPager
}

// resourceInvestigationUsageMissingLimitation is the limitation text paired
// with the resource_usage_relationship_missing marker.
const resourceInvestigationUsageMissingLimitation = "resource resolved, but no workload usage relationship is materialized"

// pageResourceInvestigationSections cuts the page from section reads bounded
// by sectionRead; each saturated flag reports that its read hit the probe.
func pageResourceInvestigationSections(
	req ResourceInvestigationRequest,
	workloads, incoming, outgoing []map[string]any,
	workloadsSaturated, incomingSaturated, outgoingSaturated bool,
) resourceInvestigationPage {
	page := resourceInvestigationPage{pager: impactSectionPager{offset: req.Offset, limit: req.Limit}}
	page.workloads = page.pager.page(workloads, workloadsSaturated)
	page.incoming = page.pager.page(incoming, incomingSaturated)
	page.outgoing = page.pager.page(outgoing, outgoingSaturated)
	return page
}

// response builds the resource-investigation answer for this page and
// attaches offset continuation metadata.
func (p resourceInvestigationPage) response(
	req ResourceInvestigationRequest,
	resolution map[string]any,
	selected *ResourceInvestigationCandidate,
) map[string]any {
	resp := resourceInvestigationResponse(req, resolution, selected, p.workloads, p.incoming, p.outgoing, p.pager.hasMore)
	attachResourceInvestigationCloudConsumers(resp, p.consumers, p.hasCloudConsumers)
	attachImpactPagination(resp, p.pager.returned, req.Limit, req.Offset, p.pager.hasMore)
	return resp
}

func resourceInvestigationCandidates(rows []map[string]any) []ResourceInvestigationCandidate {
	candidates := make([]ResourceInvestigationCandidate, 0, len(rows))
	seen := map[string]struct{}{}
	for _, row := range rows {
		id := querycontract.StringVal(row, "id")
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		candidates = append(candidates, ResourceInvestigationCandidate{
			ID:            id,
			UID:           querycontract.StringVal(row, "uid"),
			Name:          querycontract.StringVal(row, "name"),
			Labels:        querycontract.StringSliceVal(row, "labels"),
			ResourceType:  querycontract.StringVal(row, "resource_type"),
			Provider:      querycontract.StringVal(row, "provider"),
			Environment:   querycontract.StringVal(row, "environment"),
			RepoID:        querycontract.StringVal(row, "repo_id"),
			ConfigPath:    querycontract.StringVal(row, "config_path"),
			Source:        querycontract.StringVal(row, "source"),
			ResourceID:    querycontract.StringVal(row, "resource_id"),
			Arn:           querycontract.StringVal(row, "arn"),
			ResourceKind:  querycontract.StringVal(row, "resource_kind"),
			ResourceClass: querycontract.StringVal(row, "resource_class"),
		})
	}
	return candidates
}

func resourceInvestigationCandidateMaps(candidates []ResourceInvestigationCandidate) []map[string]any {
	values := make([]map[string]any, 0, len(candidates))
	for _, candidate := range candidates {
		values = append(values, candidate.Map())
	}
	return values
}

func (c ResourceInvestigationCandidate) Map() map[string]any {
	return querycontract.CompactStringMap(map[string]any{
		"id":             c.ID,
		"name":           c.Name,
		"labels":         c.Labels,
		"resource_type":  c.ResourceType,
		"provider":       c.Provider,
		"environment":    c.Environment,
		"repo_id":        c.RepoID,
		"config_path":    c.ConfigPath,
		"source":         c.Source,
		"resource_id":    c.ResourceID,
		"arn":            c.Arn,
		"resource_kind":  c.ResourceKind,
		"resource_class": c.ResourceClass,
	})
}

func resourceInvestigationStory(
	resource *ResourceInvestigationCandidate,
	workloads []map[string]any,
	incomingPaths []map[string]any,
	outgoingPaths []map[string]any,
) string {
	name := resource.Name
	if name == "" {
		name = resource.ID
	}
	return fmt.Sprintf(
		"%s resolves to %s and has %d workload usage rows plus %d repository provenance paths.",
		name,
		resource.ID,
		len(workloads),
		len(incomingPaths)+len(outgoingPaths),
	)
}

func resourceSourceHandles(
	selected *ResourceInvestigationCandidate,
	incomingPaths []map[string]any,
	outgoingPaths []map[string]any,
) []map[string]any {
	handles := []map[string]any{}
	if selected != nil && selected.RepoID != "" && selected.ConfigPath != "" {
		handles = append(handles, map[string]any{"repo_id": selected.RepoID, "relative_path": selected.ConfigPath, "reason": "resource_config_path"})
	}
	for _, path := range append(append([]map[string]any{}, incomingPaths...), outgoingPaths...) {
		if repoID := querycontract.StringVal(path, "repo_id"); repoID != "" {
			handles = append(handles, map[string]any{"repo_id": repoID, "reason": "repository_path"})
		}
	}
	return handles
}

func resourceInvestigationNextCalls(
	selected *ResourceInvestigationCandidate,
	workloads []map[string]any,
	incomingPaths []map[string]any,
	outgoingPaths []map[string]any,
) []map[string]any {
	calls := []map[string]any{}
	if selected != nil {
		calls = append(calls, map[string]any{"tool": "trace_resource_to_code", "arguments": map[string]any{"start": selected.ID}})
	}
	for _, workload := range workloads {
		if name := querycontract.StringVal(workload, "workload_name"); name != "" {
			calls = append(calls, map[string]any{"tool": "trace_deployment_chain", "arguments": map[string]any{"service_name": name}})
			break
		}
	}
	for _, path := range append(append([]map[string]any{}, incomingPaths...), outgoingPaths...) {
		if repoID := querycontract.StringVal(path, "repo_id"); repoID != "" {
			calls = append(calls, map[string]any{"tool": "get_repo_context", "arguments": map[string]any{"repo_id": repoID}})
			break
		}
	}
	return calls
}

func resourceInvestigationLimitations(
	resolution map[string]any,
	selected *ResourceInvestigationCandidate,
	workloads []map[string]any,
	incomingPaths []map[string]any,
	outgoingPaths []map[string]any,
) []string {
	status := querycontract.StringVal(resolution, "status")
	switch {
	case status == "ambiguous":
		return []string{"resource name matched multiple graph nodes; rerun with resource_id from candidates"}
	case status == "no_match":
		return []string{"resource was not found in the authoritative graph"}
	case selected != nil:
		limitations := []string{"repository paths are graph provenance handles; read source files for exact line citations"}
		for _, missing := range resourceInvestigationMissingEvidence(selected, workloads, incomingPaths, outgoingPaths) {
			switch missing {
			case "resource_usage_relationship_missing":
				limitations = append(limitations, resourceInvestigationUsageMissingLimitation)
			case "repository_provenance_path_missing":
				limitations = append(limitations, "resource resolved, but no repository provenance path is materialized")
			}
		}
		return limitations
	default:
		return nil
	}
}

func resourceInvestigationMissingEvidence(
	selected *ResourceInvestigationCandidate,
	workloads []map[string]any,
	incomingPaths []map[string]any,
	outgoingPaths []map[string]any,
) []string {
	if selected == nil {
		return []string{}
	}
	missing := []string{}
	if len(workloads) == 0 {
		missing = append(missing, "resource_usage_relationship_missing")
	}
	if len(incomingPaths)+len(outgoingPaths) == 0 {
		missing = append(missing, "repository_provenance_path_missing")
	}
	return missing
}

func resourceInvestigationShape(selected *ResourceInvestigationCandidate) string {
	if selected == nil {
		return "resource_resolution_only"
	}
	return "resolved_resource_investigation"
}

func attachInvestigationReverseExtras(
	resp map[string]any,
	dnsMeta map[string]any,
	dnsTargets []map[string]any,
	prov reverse.ProvenanceResult,
) {
	if len(dnsMeta) > 0 {
		resp["dns_metadata"] = dnsMeta
	}
	if len(dnsTargets) > 0 {
		resp["dns_targets"] = dnsTargets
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
}

func (h *Handler) serveKnowledgeVaultResourceInvestigation(
	w http.ResponseWriter,
	r *http.Request,
	req ResourceInvestigationRequest,
	resolution map[string]any,
	selected *ResourceInvestigationCandidate,
	access querycontract.RepositoryAccessFilter,
	anchorLabel string,
) {
	anchorKey := querycontract.FirstNonEmptyString(selected.UID, selected.ID)
	kv, err := reverse.LoadKnowledgeVaultTraceProvenance(r.Context(), h.Neo4j, access, anchorLabel, anchorKey, req.sectionRead().Limit)
	if err != nil {
		if tracing.WriteGraphReadError(w, r, err, resourceInvestigationCapability) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, resourceInvestigationSectionsFailedMessage)
		return
	}
	page := pageResourceInvestigationSections(req, kv.Workloads, nil, kv.Paths, kv.Truncated, false, kv.Truncated)
	resp := page.response(req, resolution, selected)
	if kv.ContextKey != "" && len(kv.Context) > 0 {
		resp[kv.ContextKey] = kv.Context
	}
	prov := reverse.BuildProvenanceFromInvestigation(selected.RepoID, page.workloads, nil, page.outgoing, access)
	attachInvestigationReverseExtras(resp, nil, nil, prov)
	querycontract.WriteSuccess(w, r, http.StatusOK, resp, querycontract.BuildTruthEnvelope(
		h.profile(), resourceInvestigationCapability, querycontract.TruthBasisHybrid,
		"resolved from bounded work-item, documentation, and Vault resource resolution, workload usage, and repository provenance paths",
	))
}

// resourceInvestigationCloudEvidence is the CloudResource-only evidence read
// beside the workload and provenance-path sections. The Cypher and loaders
// live in reverse (cloud_consumers.go); these wrappers only render the
// candidate anchor and delegate.
type resourceInvestigationCloudEvidence struct {
	consumers          []map[string]any
	consumersSaturated bool
	derivedBuilds      []map[string]any
}

// loadResourceInvestigationSectionsWithCloud loads the workload and
// provenance-path sections concurrently with the CloudResource cloud
// evidence, so the handler keeps one bounded read phase.
func (h *Handler) loadResourceInvestigationSectionsWithCloud(
	ctx context.Context,
	req ResourceInvestigationRequest,
	selected *ResourceInvestigationCandidate,
	access querycontract.RepositoryAccessFilter,
) ([]map[string]any, bool, []map[string]any, bool, []map[string]any, bool, resourceInvestigationCloudEvidence, error) {
	var (
		cloudEvidence resourceInvestigationCloudEvidence
		cloudErr      error
		cloudDone     = make(chan struct{})
	)
	go func() {
		defer close(cloudDone)
		cloudEvidence, cloudErr = h.loadResourceInvestigationCloudEvidence(ctx, req, selected, access)
	}()
	workloads, workloadsTruncated, incomingPaths, incomingTruncated, outgoingPaths, outgoingTruncated, err := h.loadResourceInvestigationSections(ctx, req, selected, access)
	<-cloudDone
	if err == nil {
		err = cloudErr
	}
	return workloads, workloadsTruncated, incomingPaths, incomingTruncated, outgoingPaths, outgoingTruncated, cloudEvidence, err
}

// loadResourceInvestigationCloudEvidence reads cloud evidence for a
// CloudResource anchor through reverse.LoadCloudEvidence. Other anchor
// labels read nothing.
func (h *Handler) loadResourceInvestigationCloudEvidence(
	ctx context.Context,
	req ResourceInvestigationRequest,
	selected *ResourceInvestigationCandidate,
	access querycontract.RepositoryAccessFilter,
) (resourceInvestigationCloudEvidence, error) {
	var out resourceInvestigationCloudEvidence
	if selected == nil || resourceInvestigationAnchorLabel(selected) != "CloudResource" {
		return out, nil
	}
	anchor, params := resourceInvestigationCloudAnchor(selected)
	evidence, err := reverse.LoadCloudEvidence(ctx, h.Neo4j, anchor, params, req.Limit, access)
	if err != nil {
		return resourceInvestigationCloudEvidence{}, err
	}
	out.consumers = evidence.Consumers
	out.consumersSaturated = evidence.ConsumersSaturated
	out.derivedBuilds = evidence.DerivedBuilds
	return out, nil
}

// resourceInvestigationCloudAnchor renders the candidate anchor predicate
// and its bound params for the reverse cloud reads.
func resourceInvestigationCloudAnchor(selected *ResourceInvestigationCandidate) (string, map[string]any) {
	return ResourceInvestigationCandidateAnchor("resource", selected),
		ResourceInvestigationAnchorParams(selected, nil)
}

// withCloudConsumers pages the cloud consumer section with the same offset
// window as the workload and provenance sections, recording first whether
// verified consumers exist at all.
func (p *resourceInvestigationPage) withCloudConsumers(consumers []map[string]any, saturated bool) {
	p.hasCloudConsumers = len(consumers) > 0
	p.consumers = p.pager.page(consumers, saturated)
}

// attachResourceInvestigationCloudConsumers adds cloud_consumers and clears
// the resource_usage_relationship_missing marker (and its limitation text)
// when verified cloud consumers exist, even when the requested offset
// slices past them. With neither workloads nor cloud consumers the marker
// stays.
func attachResourceInvestigationCloudConsumers(resp map[string]any, consumers []map[string]any, hasCloudConsumers bool) {
	if !hasCloudConsumers {
		return
	}
	if len(consumers) > 0 {
		resp["cloud_consumers"] = consumers
		resp["cloud_consumer_count"] = len(consumers)
	}
	if missing, ok := resp["missing_evidence"].([]string); ok {
		kept := make([]string, 0, len(missing))
		for _, marker := range missing {
			if marker != "resource_usage_relationship_missing" {
				kept = append(kept, marker)
			}
		}
		resp["missing_evidence"] = kept
	}
	if limitations, ok := resp["limitations"].([]string); ok {
		kept := make([]string, 0, len(limitations))
		for _, limitation := range limitations {
			if limitation != resourceInvestigationUsageMissingLimitation {
				kept = append(kept, limitation)
			}
		}
		resp["limitations"] = kept
	}
}

// serveSectionedResourceInvestigation serves the default investigation
// branch: workload and provenance-path sections read concurrently with the
// CloudResource cloud evidence, then reverse provenance synthesis.
func (h *Handler) serveSectionedResourceInvestigation(
	w http.ResponseWriter,
	r *http.Request,
	req ResourceInvestigationRequest,
	resolution map[string]any,
	selected *ResourceInvestigationCandidate,
	access querycontract.RepositoryAccessFilter,
) {
	workloads, workloadsTruncated, incomingPaths, incomingTruncated, outgoingPaths, outgoingTruncated, cloudEvidence, err := h.loadResourceInvestigationSectionsWithCloud(
		r.Context(), req.sectionRead(), selected, access,
	)
	if err != nil {
		if tracing.WriteGraphReadError(w, r, err, resourceInvestigationCapability) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, resourceInvestigationSectionsFailedMessage)
		return
	}
	page := pageResourceInvestigationSections(req, workloads, incomingPaths, outgoingPaths, workloadsTruncated, incomingTruncated, outgoingTruncated)
	if resourceInvestigationAnchorLabel(selected) == "CloudResource" {
		page.withCloudConsumers(cloudEvidence.consumers, cloudEvidence.consumersSaturated)
	}
	resp := page.response(req, resolution, selected)
	prov := reverse.BuildProvenanceFromInvestigation(selected.RepoID, page.workloads, page.incoming, page.outgoing, access)
	prov = reverse.ApplyDerivedBuildRepos(prov, cloudEvidence.derivedBuilds, access)
	attachInvestigationReverseExtras(resp, nil, nil, prov)
	targetUID := querycontract.FirstNonEmptyString(selected.UID, selected.ID)
	h.attachLiveKubernetes(r.Context(), resp, selected.Labels, targetUID)
	h.attachObservabilityAndIncidents(r.Context(), resp, selected.Labels, targetUID, selected.RepoID)
	querycontract.WriteSuccess(w, r, http.StatusOK, resp, querycontract.BuildTruthEnvelope(
		h.profile(),
		resourceInvestigationCapability,
		querycontract.TruthBasisHybrid,
		"resolved from bounded resource resolution, workload usage, and repository provenance paths",
	))
}
