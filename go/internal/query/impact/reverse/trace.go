// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reverse

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	"github.com/eshu-hq/eshu/go/internal/query/impact/deployment"
	"github.com/eshu-hq/eshu/go/internal/query/impact/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// TraceAnchorResolveTimeout bounds start-anchor resolution for
// trace_resource_to_code so non-canonical or broad selectors fail fast instead
// of consuming the full graph request deadline (#12461).
const TraceAnchorResolveTimeout = 3 * time.Second

// ContainerImageOwnerCypher resolves repository owners (BUILT_FROM -> Repository
// or RUNS_IMAGE <- WorkloadInstance) for exact ContainerImage UIDs via the
// container_image_uid_unique index so scoped callers filter out ungranted
// images before ambiguity detection (#12461).
const ContainerImageOwnerCypher = `UNWIND $uids AS u
MATCH (img:ContainerImage {uid: u})
CALL {
  WITH img
  MATCH (img)-[:BUILT_FROM]->(r:Repository)
  RETURN r.id AS repo_id
  UNION
  WITH img
  MATCH (img)<-[:RUNS_IMAGE]-(wi:WorkloadInstance)
  WHERE coalesce(wi.repo_id, '') <> ''
  RETURN wi.repo_id AS repo_id
}
RETURN DISTINCT coalesce(img.uid, img.id, '') AS uid, repo_id
ORDER BY uid, repo_id
LIMIT $row_limit`

// ResolveTraceStartAnchor resolves trace_resource_to_code's start selector via
// bounded, indexed candidate lookup (resolveCandidates). Scoped repository
// grants are applied BEFORE ambiguity detection so ungranted cross-tenant
// candidates are never leaked and never cause false 409 conflicts. Any bare
// selector matching more than one visible resource across any supported label
// fails closed with a bounded candidate list; an unmatched or ungranted
// selector returns (nil, nil, nil) without running any traversal (#12461).
func ResolveTraceStartAnchor(
	ctx context.Context,
	graph querycontract.GraphQuery,
	checker ownership.Checker,
	access querycontract.RepositoryAccessFilter,
	startReq string,
	resolveCandidates func(context.Context) ([]deployment.ResolvedImpactAnchor, error),
) (*deployment.ResolvedImpactAnchor, []map[string]any, error) {
	if access.Empty() {
		return nil, nil, nil
	}
	if strings.TrimSpace(startReq) == "" || resolveCandidates == nil {
		return nil, nil, nil
	}
	anchorCtx, cancel := context.WithTimeout(ctx, TraceAnchorResolveTimeout)
	defer cancel()

	candidates, err := resolveCandidates(anchorCtx)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil && !errors.Is(err, querycontract.ErrGraphReadDeadline) {
			return nil, nil, fmt.Errorf("resolve trace start anchor: %w: %w", querycontract.ErrGraphReadDeadline, err)
		}
		return nil, nil, fmt.Errorf("resolve trace start anchor: %w", err)
	}
	if len(candidates) == 0 {
		return nil, nil, nil
	}

	granted, err := filterTraceAnchorCandidatesForAccess(anchorCtx, graph, checker, access, candidates)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil && !errors.Is(err, querycontract.ErrGraphReadDeadline) {
			return nil, nil, fmt.Errorf("filter trace start anchor candidates: %w: %w", querycontract.ErrGraphReadDeadline, err)
		}
		return nil, nil, fmt.Errorf("filter trace start anchor candidates: %w", err)
	}
	if len(granted) == 0 {
		if access.Scoped() {
			ownership.RecordWithheld(ctx, checker.Instruments, checker.Route, ownership.ReasonAnchorUngranted, 1)
		}
		return nil, nil, nil
	}
	if len(granted) > 1 {
		return nil, formatAmbiguousTraceCandidates(anchorCtx, graph, checker, access, startReq, granted), nil
	}
	selected := granted[0]
	return &selected, nil, nil
}

func filterTraceAnchorCandidatesForAccess(
	ctx context.Context,
	graph querycontract.GraphQuery,
	checker ownership.Checker,
	access querycontract.RepositoryAccessFilter,
	candidates []deployment.ResolvedImpactAnchor,
) ([]deployment.ResolvedImpactAnchor, error) {
	if !access.Scoped() {
		return candidates, nil
	}
	if access.Empty() {
		return nil, nil
	}

	var checkNodes []ownership.Node
	var checkIndices []int
	supplyChainKeys := map[string][]string{}
	admittedByIdx := make([]bool, len(candidates))

	for i := range candidates {
		cand := &candidates[i]
		if IsSupplyChainAnchorLabel(cand.Label) || IsKnowledgeVaultAnchorLabel(cand.Label) {
			if cand.RepoID != "" {
				admittedByIdx[i] = access.AllowsRepositoryID(cand.RepoID)
				continue
			}
			if key := cand.AnchorValue(); key != "" {
				supplyChainKeys[cand.Label] = append(supplyChainKeys[cand.Label], key)
			}
			continue
		}
		checkNodes = append(checkNodes, ownership.FromAnchor(cand))
		checkIndices = append(checkIndices, i)
	}

	if len(checkNodes) > 0 {
		verdict, err := checker.Check(ctx, access, checkNodes)
		if err != nil {
			return nil, err
		}
		for pos, idx := range checkIndices {
			if verdict.Admits(checkNodes[pos]) {
				admittedByIdx[idx] = true
			}
		}
	}

	for label, keys := range supplyChainKeys {
		var (
			admittedSet map[string]struct{}
			err         error
		)
		if IsKnowledgeVaultAnchorLabel(label) {
			admittedSet, err = AdmittedKnowledgeVaultAnchorKeys(ctx, graph, access, label, keys)
		} else {
			admittedSet, err = AdmittedSupplyChainAnchorKeys(ctx, graph, access, label, keys)
		}
		if err != nil {
			return nil, err
		}
		for i := range candidates {
			if candidates[i].Label != label || candidates[i].RepoID != "" {
				continue
			}
			if _, ok := admittedSet[candidates[i].AnchorValue()]; ok {
				admittedByIdx[i] = true
			}
		}
	}

	granted := make([]deployment.ResolvedImpactAnchor, 0, len(candidates))
	for i, cand := range candidates {
		if admittedByIdx[i] {
			granted = append(granted, cand)
		}
	}
	return granted, nil
}

func admittedContainerImageUIDs(
	ctx context.Context,
	graph querycontract.GraphQuery,
	access querycontract.RepositoryAccessFilter,
	uids []string,
) (map[string]struct{}, error) {
	if graph == nil || len(uids) == 0 {
		return nil, nil
	}
	asked := make(map[string]struct{}, len(uids))
	dedup := make([]string, 0, len(uids))
	for _, uid := range uids {
		if uid == "" {
			continue
		}
		if _, dup := asked[uid]; dup {
			continue
		}
		asked[uid] = struct{}{}
		dedup = append(dedup, uid)
	}
	if len(dedup) == 0 {
		return nil, nil
	}
	if len(dedup) > deployment.ImpactAnchorCandidateLimit {
		dedup = dedup[:deployment.ImpactAnchorCandidateLimit]
	}
	rows, err := graph.Run(ctx, buildContainerImageOwnerCypher(access), access.GraphParams(map[string]any{
		"uids":      dedup,
		"row_limit": ownership.RowLimit,
	}))
	if err != nil {
		return nil, fmt.Errorf("impact ownership check ContainerImage: %w", err)
	}
	admitted := make(map[string]struct{}, len(dedup))
	for _, row := range rows {
		uid := querycontract.StringVal(row, "uid")
		if _, ok := asked[uid]; !ok {
			continue
		}
		if owner := querycontract.StringVal(row, "repo_id"); owner != "" && access.AllowsRepositoryID(owner) {
			admitted[uid] = struct{}{}
		}
	}
	return admitted, nil
}

func formatAmbiguousTraceCandidates(
	ctx context.Context,
	graph querycontract.GraphQuery,
	checker ownership.Checker,
	access querycontract.RepositoryAccessFilter,
	startReq string,
	granted []deployment.ResolvedImpactAnchor,
) []map[string]any {
	if len(granted) > deployment.ImpactAnchorCandidateLimit {
		granted = granted[:deployment.ImpactAnchorCandidateLimit]
	}
	allDNS := true
	for _, cand := range granted {
		if cand.Label != "DNSRecord" {
			allDNS = false
			break
		}
	}
	if allDNS && graph != nil {
		if dnsCands, err := LookupDNSCandidates(ctx, graph, startReq, deployment.ImpactAnchorCandidateLimit); err == nil && len(dnsCands) > 1 {
			if dnsGranted, ferr := FilterDNSCandidatesForAccess(ctx, checker, access, dnsCands); ferr == nil && len(dnsGranted) > 1 {
				out := make([]map[string]any, 0, len(dnsGranted))
				for _, cand := range dnsGranted {
					out = append(out, cand.Map())
				}
				return out
			}
		}
	}
	out := make([]map[string]any, 0, len(granted))
	for _, cand := range granted {
		out = append(out, anchorCandidateMap(cand))
	}
	return out
}

func anchorCandidateMap(anchor deployment.ResolvedImpactAnchor) map[string]any {
	labels := anchor.Labels
	if len(labels) == 0 && anchor.Label != "" {
		labels = []string{anchor.Label}
	}
	m := querycontract.CompactStringMap(map[string]any{
		"id":      anchor.ID,
		"uid":     anchor.UID,
		"name":    anchor.Name,
		"label":   anchor.Label,
		"repo_id": anchor.RepoID,
	})
	if len(labels) > 0 {
		m["labels"] = labels
	}
	return m
}

func allCandidatesDNS(cands []map[string]any) bool {
	if len(cands) == 0 {
		return false
	}
	for _, c := range cands {
		if querycontract.StringVal(c, "label") == "DNSRecord" {
			continue
		}
		labels := querycontract.StringSliceVal(c, "labels")
		if len(labels) == 1 && labels[0] == "DNSRecord" {
			continue
		}
		return false
	}
	return true
}

// WriteTraceAmbiguousStartError writes the fail-closed 409 Conflict envelope
// when a trace_resource_to_code start selector matches multiple visible
// resources. DNS-only candidate sets keep the DNS guidance message; all other
// candidate sets direct callers to specify a canonical UID, ARN, or ID.
func WriteTraceAmbiguousStartError(w http.ResponseWriter, r *http.Request, cands []map[string]any) {
	msg := "multiple resources match start selector; specify canonical UID, ARN, or ID"
	if allCandidatesDNS(cands) {
		msg = "multiple DNS records match start selector; specify exact record UID"
	}
	querycontract.WriteErrorEnvelope(w, r, http.StatusConflict, &querycontract.ErrorEnvelope{
		Code:       querycontract.ErrorCodeAmbiguous,
		Message:    msg,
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
		stateUIDs = []string{querycontract.FirstNonEmptyString(start.UID, start.ID)}
	case "ContainerImage", "Package", "SBOMDocument", "AdvisoryGroup":
		sc, err := LoadSupplyChainTraceProvenance(ctx, graph, access, start.Label, start.AnchorValue(), limit)
		if err != nil {
			return err
		}
		mergeDomainTraceProvenance(resp, paths, limit, "supply_chain_context", sc.SupplyChainContext, sc.Workloads, sc.Paths, sc.Truncated)
		return nil
	case "WorkItem", "DocumentationDocument", "SecretsIAMVaultAuthRole", "SecretsIAMVaultPolicy", "SecretsIAMSecretMetadataPath":
		kv, err := LoadKnowledgeVaultTraceProvenance(ctx, graph, access, start.Label, start.AnchorValue(), limit)
		if err != nil {
			return err
		}
		mergeDomainTraceProvenance(resp, paths, limit, kv.ContextKey, kv.Context, kv.Workloads, kv.Paths, kv.Truncated)
		return nil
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

func mergeDomainTraceProvenance(
	resp map[string]any,
	paths *[]map[string]any,
	limit int,
	contextKey string,
	domainContext map[string]any,
	workloads []map[string]any,
	domainPaths []map[string]any,
	domainTruncated bool,
) {
	if contextKey != "" && len(domainContext) > 0 {
		resp[contextKey] = domainContext
	}
	if len(workloads) > 0 {
		resp["consuming_workloads"] = workloads
	}
	seenRepo := make(map[string]struct{}, len(*paths))
	for _, p := range *paths {
		if id := querycontract.StringVal(p, "repo_id"); id != "" {
			seenRepo[id] = struct{}{}
		}
	}
	pathTruncated := false
	for _, dp := range domainPaths {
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
	resp["truncated"] = existingTruncated || domainTruncated || pathTruncated
}
