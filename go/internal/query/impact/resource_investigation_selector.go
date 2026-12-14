// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/impact/deployment"
	"github.com/eshu-hq/eshu/go/internal/query/impact/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/impact/reverse"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

const resourceInvestigationSelectorConcurrency = 4

var ResourceInvestigationExactSelectorPredicates = []string{
	"coalesce(n.id, '') = $selector",
	"coalesce(n.uid, '') = $selector",
	"coalesce(n.resource_id, '') = $selector",
	"coalesce(n.arn, '') = $selector",
	"coalesce(n.name, '') = $selector",
	"coalesce(n.kind, '') = $selector",
	"coalesce(n.resource_type, n.data_type, '') = $selector",
}

var ResourceInvestigationFuzzySelectorPredicates = []string{
	"coalesce(n.name, '') CONTAINS $selector",
	"coalesce(n.resource_type, n.data_type, '') CONTAINS $selector",
	"coalesce(n.arn, '') CONTAINS $selector",
	"coalesce(n.source, '') CONTAINS $selector",
	"coalesce(n.config_path, '') CONTAINS $selector",
}

// resourceInvestigationDefaultLabels includes TerraformStateResource
// (#5443) alongside TerraformResource: TerraformStateResource is the
// state-observed sibling label split off TerraformResource, so an
// untyped resource investigation covers declared, applied, and matched
// resources.
var resourceInvestigationDefaultLabels = []string{
	"CloudResource",
	"K8sResource",
	"TerraformResource",
	"TerraformStateResource",
	"TerraformDataSource",
	"TerraformModule",
	"CloudFormationResource",
	"ArgoCDApplication",
	"ArgoCDApplicationSet",
	// CrossplaneClaim is intentionally absent: a Claim is edge-only (issue
	// #5347) and stays a K8sResource node (already covered above), so a
	// CrossplaneClaim-labeled MATCH branch would always return zero rows
	// (issue #5478).
	"CrossplaneXRD",
	"FluxHelmRelease",
	"DNSRecord",
	"ContainerImage",
	"Package",
	"SBOMDocument",
	"AdvisoryGroup",
	"WorkItem",
	"DocumentationDocument",
	"SecretsIAMVaultAuthRole",
	"SecretsIAMVaultPolicy",
	"SecretsIAMSecretMetadataPath",
}

func (h *Handler) resolveResourceInvestigationTarget(
	ctx context.Context,
	req ResourceInvestigationRequest,
) (*ResourceInvestigationCandidate, map[string]any, error) {
	if h == nil || h.Neo4j == nil {
		return nil, nil, fmt.Errorf("graph backend is unavailable")
	}
	access := querycontract.RepositoryAccessFilterFromContext(ctx)
	if access.Empty() {
		return nil, resourceInvestigationEmptyGrantResolution(req), nil
	}
	started := time.Now()
	phase := "exact"
	candidates, err := h.resourceInvestigationSelectorCandidates(
		ctx,
		req,
		access,
		ResourceInvestigationExactSelectorPredicates,
	)
	if err != nil {
		return nil, nil, err
	}
	if len(candidates) == 0 && req.ResourceID == "" {
		phase = "fuzzy"
		candidates, err = h.resourceInvestigationSelectorCandidates(
			ctx,
			req,
			access,
			ResourceInvestigationFuzzySelectorPredicates,
		)
		if err != nil {
			return nil, nil, err
		}
	}
	return resourceInvestigationSelectorResolution(ctx, req, candidates, phase, time.Since(started))
}

func (h *Handler) resourceInvestigationSelectorCandidates(
	ctx context.Context,
	req ResourceInvestigationRequest,
	access querycontract.RepositoryAccessFilter,
	predicates []string,
) ([]ResourceInvestigationCandidate, error) {
	queries := resourceInvestigationSelectorCyphers(req, access, predicates)
	params := access.GraphParams(map[string]any{
		"selector":            req.selector(),
		"normalized_selector": reverse.NormalizeDNSName(req.selector()),
		"limit":               req.Limit + 1,
	})
	if req.Environment != "" {
		params["environment"] = req.Environment
	}
	rowGroups, err := runResourceInvestigationSelectorFanout(ctx, h.Neo4j, queries, params)
	if err != nil {
		return nil, fmt.Errorf("resolve resource investigation target: %w", err)
	}
	candidates := mergeResourceInvestigationCandidates(rowGroups)
	return h.filterResourceCandidatesWithDNS(ctx, access, candidates)
}

// runResourceInvestigationSelectorFanout runs each direct-label query with at
// most resourceInvestigationSelectorConcurrency graph reads in flight. It
// preserves query order, joins all query errors, and leaves result merging and
// deduplication to the caller. A context that is already canceled returns its
// error before any read starts, and a goroutine rechecks the context after it
// takes a slot: select picks at random when a free slot and a closed Done
// channel are both ready, so without the checks a canceled request would start
// a random subset of its reads (#8881).
func runResourceInvestigationSelectorFanout(
	ctx context.Context,
	graph querycontract.GraphQuery,
	queries []string,
	params map[string]any,
) ([][]map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rowGroups := make([][]map[string]any, len(queries))
	errs := make([]error, len(queries))
	semaphore := make(chan struct{}, resourceInvestigationSelectorConcurrency)
	var wg sync.WaitGroup
	for index, cypher := range queries {
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case semaphore <- struct{}{}:
				defer func() { <-semaphore }()
			case <-ctx.Done():
				errs[index] = ctx.Err()
				return
			}
			if err := ctx.Err(); err != nil {
				errs[index] = err
				return
			}
			rowGroups[index], errs[index] = graph.Run(ctx, cypher, params)
		}()
	}
	wg.Wait()
	joined := errors.Join(errs...)
	if joined != nil {
		return nil, joined
	}
	return rowGroups, nil
}

func resourceInvestigationSelectorCyphers(
	req ResourceInvestigationRequest,
	access querycontract.RepositoryAccessFilter,
	predicates []string,
) []string {
	labels := ResourceInvestigationSelectorLabels(req.ResourceType)
	queries := make([]string, 0, len(labels))
	for _, label := range labels {
		queries = append(queries, ResourceInvestigationSelectorLabelCypher(req, access, label, predicates))
	}
	return queries
}

func ResourceInvestigationSelectorLabelCypher(
	req ResourceInvestigationRequest,
	access querycontract.RepositoryAccessFilter,
	label string,
	predicates []string,
) string {
	typeClause := ""
	if label == "CloudResource" {
		typeClause = "\n  AND coalesce(n.resource_type, '') <> 'aws_appsync_api_key' AND coalesce(n.data_type, '') <> 'aws_appsync_api_key'"
	}
	if typePredicate := ResourceInvestigationTypePredicate(req.ResourceType); typePredicate != "1 = 1" {
		if typeClause != "" {
			typeClause += "\n  AND "
		} else {
			typeClause = "\n  AND "
		}
		typeClause += typePredicate
	}
	environmentClause := ""
	if req.Environment != "" {
		environmentClause = "\n  AND (coalesce(n.environment, '') = '' OR n.environment = $environment)"
	}
	predList := append([]string(nil), predicates...)
	repoExpr := "coalesce(n.repo_id, '')"
	accessClause := access.GraphPredicateOnProperty("n", "repo_id")
	if label == "DNSRecord" {
		repoExpr = "coalesce(n.owning_repo_id, n.repo_id, '')"
		if access.Scoped() {
			accessClause = " AND (" + access.GraphConditionOnProperty("n", "repo_id") + " OR " + access.GraphConditionOnProperty("n", "owning_repo_id") + " OR coalesce(n.owning_repo_id, '') = '')"
		}
		if len(predicates) > 0 && strings.Contains(predicates[0], "=") {
			predList = []string{
				"n.uid = $selector",
				"n.normalized_record_name = $normalized_selector",
				"n.record_name = $selector",
			}
		} else {
			predList = append(predList,
				"n.normalized_record_name CONTAINS $normalized_selector",
				"n.record_name CONTAINS $selector",
			)
		}
	} else if reverse.IsSupplyChainAnchorLabel(label) {
		accessClause = reverse.SupplyChainSelectorAccessClause(label, access)
		predList = reverse.SupplyChainSelectorPredicates(label, len(predicates) > 0 && strings.Contains(predicates[0], "="))
	} else if reverse.IsGoal5AnchorLabel(label) {
		accessClause = reverse.Goal5SelectorAccessClause(label, access)
		predList = reverse.Goal5SelectorPredicates(label, len(predicates) > 0 && strings.Contains(predicates[0], "="))
	}
	return fmt.Sprintf(`MATCH (n:%s)
WHERE true%s
  AND (%s)%s%s
RETURN coalesce(n.id, n.uid, n.resource_id, n.name) AS id,
       coalesce(n.uid, '') AS uid,
       n.name AS name,
       labels(n) AS labels,
       coalesce(n.resource_type, n.data_type, n.record_type, n.kind, '') AS resource_type,
       coalesce(n.provider, '') AS provider,
       coalesce(n.environment, '') AS environment,
       %s AS repo_id,
       coalesce(n.config_path, '') AS config_path,
       coalesce(n.source, '') AS source,
       coalesce(n.resource_id, '') AS resource_id,
       coalesce(n.arn, '') AS arn,
       coalesce(n.kind, '') AS resource_kind,
       coalesce(n.resource_category, '') AS resource_class
ORDER BY name, id
LIMIT $limit`,
		label,
		typeClause,
		strings.Join(predList, " OR "),
		environmentClause,
		accessClause,
		repoExpr,
	)
}

func ResourceInvestigationSelectorLabels(resourceType string) []string {
	switch resourceType {
	case "cloud", "cloud_resource":
		return []string{"CloudResource"}
	case "dns", "dns_record":
		return []string{"DNSRecord"}
	case "k8s", "k8s_resource", "kubernetes":
		return []string{"K8sResource"}
	case "terraform", "terraform_resource":
		// #5443: TerraformStateResource is the state-observed sibling label
		// split off TerraformResource; included alongside it so a resource
		// investigation covers declared, applied, and matched resources.
		return []string{"TerraformResource", "TerraformStateResource", "TerraformDataSource"}
	case "module", "terraform_module":
		return []string{"TerraformModule"}
	case "container_image", "image":
		return []string{"ContainerImage"}
	case "package":
		return []string{"Package"}
	case "sbom", "sbom_document":
		return []string{"SBOMDocument"}
	case "advisory", "advisory_group":
		return []string{"AdvisoryGroup"}
	case "work_item", "jira":
		return []string{"WorkItem"}
	case "documentation", "runbook", "confluence":
		return []string{"DocumentationDocument"}
	case "vault", "vault_role", "vault_policy", "secret_path":
		return []string{"SecretsIAMVaultAuthRole", "SecretsIAMVaultPolicy", "SecretsIAMSecretMetadataPath"}
	default:
		return resourceInvestigationDefaultLabels
	}
}

func (h *Handler) filterResourceCandidatesWithDNS(
	ctx context.Context,
	access querycontract.RepositoryAccessFilter,
	candidates []ResourceInvestigationCandidate,
) ([]ResourceInvestigationCandidate, error) {
	if !access.Scoped() {
		return candidates, nil
	}
	var nonDNS, dnsCands, supplyCands []ResourceInvestigationCandidate
	var dnsInputs []reverse.DNSCandidate
	for _, cand := range candidates {
		anchorLbl := resourceInvestigationAnchorLabel(&cand)
		if anchorLbl == "DNSRecord" {
			dnsCands = append(dnsCands, cand)
			dnsInputs = append(dnsInputs, reverse.DNSCandidate{
				ID:           cand.ID,
				UID:          cand.ID,
				Name:         cand.Name,
				RecordType:   cand.ResourceType,
				OwningRepoID: cand.RepoID,
			})
			continue
		}
		if reverse.IsSupplyChainAnchorLabel(anchorLbl) || reverse.IsGoal5AnchorLabel(anchorLbl) {
			supplyCands = append(supplyCands, cand)
			continue
		}
		nonDNS = append(nonDNS, cand)
	}
	out := filterResourceInvestigationCandidatesForAccess(nonDNS, access)
	if len(supplyCands) > 0 {
		keysByLabel := map[string][]string{}
		for _, cand := range supplyCands {
			lbl := resourceInvestigationAnchorLabel(&cand)
			keysByLabel[lbl] = append(keysByLabel[lbl], reverse.SupplyChainAnchorKey(lbl, cand.UID, cand.ID))
		}
		admitted := map[string]map[string]struct{}{}
		for lbl, keys := range keysByLabel {
			var (
				set map[string]struct{}
				err error
			)
			if reverse.IsGoal5AnchorLabel(lbl) {
				set, err = reverse.AdmittedGoal5AnchorKeys(ctx, h.Neo4j, access, lbl, keys)
			} else {
				set, err = reverse.AdmittedSupplyChainAnchorKeys(ctx, h.Neo4j, access, lbl, keys)
			}
			if err != nil {
				return nil, err
			}
			admitted[lbl] = set
		}
		for _, cand := range supplyCands {
			lbl := resourceInvestigationAnchorLabel(&cand)
			if _, ok := admitted[lbl][reverse.SupplyChainAnchorKey(lbl, cand.UID, cand.ID)]; ok {
				out = append(out, cand)
			}
		}
	}
	if len(dnsCands) > 0 {
		grantedDNS, err := reverse.FilterDNSCandidatesForAccess(ctx, h.ownershipChecker(ownership.RouteTraceResourceToCode), access, dnsInputs)
		if err != nil {
			return nil, err
		}
		allowedIDs := make(map[string]struct{}, len(grantedDNS))
		for _, d := range grantedDNS {
			allowedIDs[d.ID] = struct{}{}
		}
		for _, cand := range dnsCands {
			if cand.RepoID != "" {
				if deployment.ImpactRepoIDAllowed(cand.RepoID, access) {
					out = append(out, cand)
				}
				continue
			}
			if _, ok := allowedIDs[cand.ID]; ok {
				cand.RepoID = ""
				out = append(out, cand)
			}
		}
	}
	return out, nil
}

func resourceInvestigationLabelPredicate(resourceType string) string {
	labels := ResourceInvestigationSelectorLabels(resourceType)
	predicates := make([]string, 0, len(labels))
	for _, label := range labels {
		predicates = append(predicates, "n:"+label)
	}
	if len(predicates) == 1 {
		return predicates[0]
	}
	return "(" + strings.Join(predicates, " OR ") + ")"
}

func ResourceInvestigationTypePredicate(resourceType string) string {
	resourceTypeExpr := "toLower(coalesce(n.resource_type, n.data_type, n.kind, n.resource_category, ''))"
	switch resourceType {
	case "queue":
		return fmt.Sprintf("(%s CONTAINS 'queue' OR %s CONTAINS 'sqs')", resourceTypeExpr, resourceTypeExpr)
	case "database", "db":
		return fmt.Sprintf(
			"(%s CONTAINS 'database' OR %s CONTAINS 'db' OR %s CONTAINS 'rds' OR %s CONTAINS 'sql' OR %s CONTAINS 'postgres' OR %s CONTAINS 'mysql' OR %s CONTAINS 'dynamodb')",
			resourceTypeExpr,
			resourceTypeExpr,
			resourceTypeExpr,
			resourceTypeExpr,
			resourceTypeExpr,
			resourceTypeExpr,
			resourceTypeExpr,
		)
	default:
		return "1 = 1"
	}
}

func mergeResourceInvestigationCandidates(
	rowGroups [][]map[string]any,
) []ResourceInvestigationCandidate {
	seen := make(map[string]ResourceInvestigationCandidate)
	for _, rows := range rowGroups {
		for _, candidate := range resourceInvestigationCandidates(rows) {
			seen[resourceInvestigationCandidateKey(candidate)] = candidate
		}
	}
	candidates := make([]ResourceInvestigationCandidate, 0, len(seen))
	for _, candidate := range seen {
		candidates = append(candidates, candidate)
	}
	sort.Slice(candidates, func(i, j int) bool {
		return resourceInvestigationCandidateKey(candidates[i]) < resourceInvestigationCandidateKey(candidates[j])
	})
	return candidates
}

func resourceInvestigationCandidateKey(candidate ResourceInvestigationCandidate) string {
	return strings.Join([]string{
		candidate.Name,
		candidate.ID,
		strings.Join(candidate.Labels, ","),
		candidate.ResourceType,
		candidate.Provider,
		candidate.Environment,
		candidate.RepoID,
		candidate.ConfigPath,
		candidate.Source,
		candidate.ResourceID,
		candidate.Arn,
		candidate.ResourceKind,
		candidate.ResourceClass,
	}, "\x00")
}

// resourceInvestigationSelectorResolution records selector telemetry, applies
// the response limit, and returns the no_match, resolved, or ambiguous outcome
// determined by the untruncated candidate count.
func resourceInvestigationSelectorResolution(
	ctx context.Context, req ResourceInvestigationRequest,
	candidates []ResourceInvestigationCandidate, phase string, duration time.Duration,
) (*ResourceInvestigationCandidate, map[string]any, error) {
	totalCandidates := len(candidates)
	truncated := totalCandidates > req.Limit
	if truncated {
		candidates = candidates[:req.Limit]
	}
	ambiguous := totalCandidates > 1
	trace.SpanFromContext(ctx).SetAttributes(
		attribute.Float64("eshu.resource_investigation.selector_seconds", duration.Seconds()),
		attribute.String("eshu.resource_investigation.selector_phase", phase),
		attribute.Int("eshu.resource_investigation.selector_candidate_count", totalCandidates),
		attribute.Bool("eshu.resource_investigation.selector_ambiguous", ambiguous),
		attribute.Bool("eshu.resource_investigation.selector_truncated", truncated),
	)
	resolution := map[string]any{
		"input":         req.selector(),
		"resource_type": req.ResourceType,
		"status":        "no_match",
		"candidates":    resourceInvestigationCandidateMaps(candidates),
		"truncated":     truncated,
	}
	switch totalCandidates {
	case 0:
		return nil, resolution, nil
	case 1:
		resolution["status"] = "resolved"
		resolution["selected"] = candidates[0].Map()
		return &candidates[0], resolution, nil
	default:
		resolution["status"] = "ambiguous"
		return nil, resolution, nil
	}
}
